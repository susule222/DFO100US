package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func inviteAcceptMP(t *testing.T, leader, peer *worldSession) {
	t.Helper()
	inv := make([]byte, 7)
	binary.LittleEndian.PutUint16(inv[0:2], peer.role.WireID)
	inv[2] = protocol.PeerReqPartyInvite0
	if _, err := leader.handlePeerRequest(inv); err != nil {
		t.Fatalf("invite: %v", err)
	}
	acc := make([]byte, 7)
	binary.LittleEndian.PutUint16(acc[0:2], leader.role.WireID)
	acc[2] = protocol.PeerReqPartyInvite0
	if _, err := peer.handlePeerResponse(acc); err != nil {
		t.Fatalf("accept: %v", err)
	}
}

func TestPartySettlementExitSyncAndSingleAIRetryReset(t *testing.T) {
	// 1. Single human + AI party retry resets shared partyDungeonRun.
	hub1 := newWorldHub()
	lead, _, _ := makeTestMPPlayer(hub1, 701, 60, "SoloAILead", 38, 0, 100, 200)
	st := lead.aiState()
	st.mu.Lock()
	mgr := lead.ensureTownAILocked()
	pop := mgr.EnsureAreaPopulationWithConfig(38, 0, 100, 200, nil, false, nil, lead.aiPolicy().Town)
	st.mu.Unlock()
	if len(pop) < 1 {
		t.Fatalf("expected at least 1 town AI")
	}
	aiInv := make([]byte, 7)
	binary.LittleEndian.PutUint16(aiInv[0:2], pop[0].ActorID)
	aiInv[2] = protocol.PeerReqPartyInvite0
	if _, err := lead.handlePeerRequest(aiInv); err != nil {
		t.Fatalf("invite AI: %v", err)
	}

	run1 := &dungeon.Session{RunID: "run-1", Loaded: true, Dead: map[uint16]bool{}}
	lead.activeDungeon = run1
	lead.partyStartDungeonRun(run1, nil)
	pr1, ok := lead.partyRun()
	if !ok {
		t.Fatal("expected partyDungeonRun after start")
	}
	pr1.mu.Lock()
	pr1.DeadConfirmed[4096] = true
	pr1.FreeChoices[0] = 2
	pr1.mu.Unlock()

	run2 := &dungeon.Session{RunID: "run-2", Loaded: true, Dead: map[uint16]bool{}}
	lead.partySettlementExitSync(protocol.SettlementExit{State: 1, Option: 0}, run2, nil)
	pr2, ok := lead.partyRun()
	if !ok {
		t.Fatal("expected fresh partyDungeonRun after retry")
	}
	if pr2 == pr1 || pr2.Shared != run2 || pr2.DeadConfirmed[4096] || pr2.FreeChoices[0] != 0xff {
		t.Fatalf("retry did not reset partyDungeonRun cleanly: same=%v dead=%v fc=%d", pr2 == pr1, pr2.DeadConfirmed[4096], pr2.FreeChoices[0])
	}

	// Option 2 clears partyDungeonRun.
	lead.partySettlementExitSync(protocol.SettlementExit{State: 1, Option: 2}, nil, nil)
	if _, ok := lead.partyRun(); ok {
		t.Fatal("expected partyDungeonRun cleared after return-to-town")
	}

	// 2. Multi-human party: State 2 focus sync, Option 1 select dungeon, Option 2 return to town.
	hub2 := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub2, 711, 70, "MP1", 38, 0, 100, 200)
	p2, p2Got, p2Mu := makeTestMPPlayer(hub2, 712, 71, "MP2", 38, 0, 100, 200)
	inviteAcceptMP(t, p1, p2)

	ds := &dungeon.Session{RunID: "mp-exit-1", Loaded: true, Dead: map[uint16]bool{}}
	p1.activeDungeon = ds
	p1.partyStartDungeonRun(ds, nil)
	drainCaptured(p2Got, p2Mu)

	// Focus sync (State == 2) broadcasts ACK 72 to peer.
	p1.partySettlementExitSync(protocol.SettlementExit{State: 2, Option: 1}, nil, nil)
	got := drainCaptured(p2Got, p2Mu)
	if _, ok := hasCapturedID(got, 1, 72); !ok {
		t.Fatalf("expected ACK 72 focus sync on p2, got %+v", got)
	}

	// Option 1 (Select Dungeon) clears p2.activeDungeon and delivers ACK 72 + NOTI 27.
	leaderPlan := []outboundPacket{
		{Name: "dungeon_selection_sent", Kind: 0, ID: 27, Payload: make([]byte, 36)},
	}
	p1.partySettlementExitSync(protocol.SettlementExit{State: 1, Option: 1}, nil, leaderPlan)
	got = drainCaptured(p2Got, p2Mu)
	if p2.activeDungeon != nil {
		t.Fatal("expected p2.activeDungeon cleared on Option 1")
	}
	if _, ok := hasCapturedID(got, 1, 72); !ok {
		t.Fatalf("expected ACK 72 on p2 for Option 1, got %+v", got)
	}
	if _, ok := hasCapturedID(got, 0, 27); !ok {
		t.Fatalf("expected NOTI 27 on p2 for Option 1, got %+v", got)
	}

	// Option 2 (Return to Town) sends ACK 72 to p2 and clears party.Dungeon.
	ds2 := &dungeon.Session{RunID: "mp-exit-2", Loaded: true, Dead: map[uint16]bool{}}
	p1.activeDungeon = ds2
	p1.partyStartDungeonRun(ds2, nil)
	drainCaptured(p2Got, p2Mu)

	p1.partySettlementExitSync(protocol.SettlementExit{State: 1, Option: 2}, nil, nil)
	got = drainCaptured(p2Got, p2Mu)
	if _, ok := p1.partyRun(); ok {
		t.Fatal("expected party.Dungeon cleared after Option 2")
	}
	if _, ok := hasCapturedID(got, 1, 72); !ok {
		t.Fatalf("expected ACK 72 on p2 for Option 2, got %+v", got)
	}
	if _, ok := hasCapturedID(got, 0, 23); !ok {
		t.Fatalf("expected NOTI 23 town return on p2 for Option 2, got %+v", got)
	}
}

func TestPartySharedCardSnapshotHandlesCollisions(t *testing.T) {
	hub := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub, 801, 80, "Col1", 38, 0, 100, 200)
	p2, _, _ := makeTestMPPlayer(hub, 802, 81, "Col2", 38, 0, 100, 200)
	inviteAcceptMP(t, p1, p2)

	ds := &dungeon.Session{RunID: "mp-col-1", Loaded: true}
	p1.activeDungeon = ds
	p1.cardPlan = &loot.CardPlan{Run: ds.RunID}
	p2.cardPlan = p1.cardPlan
	p1.partyStartDungeonRun(ds, nil)

	// Both humans record card index 1 on both free and paid rows.
	p1.partyRecordCardPick(0, 1, nil, false)
	p2.partyRecordCardPick(0, 1, nil, false)
	p1.partyRecordCardPick(1, 1, []protocol.CardReward{{Template: 100, Amount: 1}}, false)
	p2.partyRecordCardPick(1, 1, []protocol.CardReward{{Template: 200, Amount: 1}}, false)

	snap, err := p1.partySharedCardSnapshot(1, 1, false, nil)
	if err != nil {
		t.Fatalf("partySharedCardSnapshot: %v", err)
	}
	off := 1
	var freeOwners, paidOwners [8]byte
	for i := 0; i < 8; i++ {
		freeOwners[i] = snap[off]
		paidOwners[i] = snap[off+1]
		pc := snap[off+2]
		off += 3 + int(pc)*8 + 1
	}
	// Slot 0 keeps card 1; slot 1 is placed in lowest open card (0) without clobbering slot 0.
	if freeOwners[1] != 0 || freeOwners[0] != 1 {
		t.Fatalf("free collision not resolved: %v", freeOwners)
	}
	if paidOwners[1] != 0 || paidOwners[0] != 1 {
		t.Fatalf("paid collision not resolved: %v", paidOwners)
	}
}

func TestMonsterDeathAtRemapsAIKillerWithoutDeadlock(t *testing.T) {
	hub := newWorldHub()
	lead, _, _ := makeTestMPPlayer(hub, 901, 90, "KillLead", 38, 0, 100, 200)
	st := lead.aiState()
	st.mu.Lock()
	mgr := lead.ensureTownAILocked()
	pop := mgr.EnsureAreaPopulationWithConfig(38, 0, 100, 200, nil, false, nil, lead.aiPolicy().Town)
	st.mu.Unlock()
	if len(pop) < 1 {
		t.Fatal("expected town AI")
	}
	aiID := pop[0].ActorID
	aiInv := make([]byte, 7)
	binary.LittleEndian.PutUint16(aiInv[0:2], aiID)
	aiInv[2] = protocol.PeerReqPartyInvite0
	if _, err := lead.handlePeerRequest(aiInv); err != nil {
		t.Fatalf("invite AI: %v", err)
	}

	boss := protocol.DungeonMonster{Entity: 4096, Level: 5, Template: 1001, Rank: 3, Team: 100}
	room := catalog.DungeonRoom{X: 0, Y: 0, Map: 9001, Boss: true}
	ds := &dungeon.Session{
		RunID:      "kill-remap-1",
		Definition: catalog.DungeonDefinition{ID: 1},
		Maze:       catalog.DungeonMaze{Start: [2]byte{0, 0}, Boss: [2]byte{0, 0}, Rooms: []catalog.DungeonRoom{room}},
		Room:       room,
		Monsters:   []protocol.DungeonMonster{boss},
		Loaded:     true,
		Dead:       map[uint16]bool{},
		Visited:    map[uint32][]protocol.DungeonMonster{9001: {boss}},
	}
	lead.activeDungeon = ds

	// Concurrent party snapshot reads + monsterDeathAt should never deadlock.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_, _ = hub.PartySnapshotOf(lead)
		}
	}()
	// Encode minimal passive/unowned CMD 39 (112B) killed by aiID.
	req := make([]byte, 112)
	binary.LittleEndian.PutUint16(req[0:2], 13099) // non-monster entity
	binary.LittleEndian.PutUint16(req[2:4], aiID)
	_, _ = lead.monsterDeathAt(req, ds.StartedAt)
	wg.Wait()
}

func TestPartyClearDungeonRunIfEmptyPreservesActivePeer(t *testing.T) {
	hub := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub, 951, 95, "StayLead", 38, 0, 100, 200)
	p2, _, _ := makeTestMPPlayer(hub, 952, 96, "LeavePeer", 38, 0, 100, 200)
	inviteAcceptMP(t, p1, p2)

	ds := &dungeon.Session{RunID: "mp-cmd42-1", Loaded: true, Dead: map[uint16]bool{}}
	p1.activeDungeon = ds
	p1.partyStartDungeonRun(ds, nil)

	// p2 leaves early via CMD 42 while p1 is still in the dungeon -> party.Dungeon stays alive.
	p2.partyClearDungeonRunIfEmpty()
	p2.activeDungeon = nil
	if _, ok := p1.partyRun(); !ok {
		t.Fatal("expected party.Dungeon preserved while p1 is still inside dungeon")
	}

	// p1 then also leaves via CMD 42 -> no other real member active -> party.Dungeon cleared.
	p1.partyClearDungeonRunIfEmpty()
	p1.activeDungeon = nil
	if _, ok := p1.partyRun(); ok {
		t.Fatal("expected party.Dungeon cleared once last real member left")
	}
}

func TestPartyKickMiddleMemberPreventsSlotShiftCharacterDestruction(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "party_kick_shift.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	conf := filepath.Join("..", "..", "configs", "us100")
	base, err := catalog.LoadDungeons(filepath.Join(conf, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	worldCat, err := catalog.LoadWorld(filepath.Join(conf, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}

	var gateArea catalog.WorldArea
	var dungeonID uint32
	var ids []uint32
	for id := range base.Dungeons {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, a := range worldCat.Areas {
		if a.Worldmap == 0 || len(a.Walkable) == 0 || a.MinimumLevel > 5 {
			continue
		}
		for _, node := range base.Gates[a.Worldmap] {
			if d, ok := base.Dungeons[node.Dungeon]; ok && !d.NoFatigue && !d.Tutorial && !d.IsLostLand() && node.Allows(nil) {
				if s, err := dungeon.Select(base, protocol.DungeonSelection{ID: node.Dungeon}, 50, nil); err == nil && len(s.Maze.Rooms) > 0 && len(s.LivingMonsters()) > 0 {
					gateArea = a
					dungeonID = node.Dungeon
					break
				}
			}
		}
		if dungeonID != 0 {
			break
		}
	}
	if dungeonID == 0 {
		t.Fatal("failed to locate test dungeon")
	}

	acc, err := store.DevelopmentAccount(ctx, "kick-shift-tester")
	if err != nil {
		t.Fatal(err)
	}
	stJSON, err := inventory.SaveBag(json.RawMessage(`{"level":50}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acc,
		Name:          "KickLead",
		ConfigVersion: base.Source.Checksum,
		State:         stJSON,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	hub := newWorldHub()
	w := &worldSession{
		service:     &world.Service{Store: store, Catalog: worldCat},
		account:     acc,
		flags:       [3]byte{0, 1, 1},
		dungeons:    &base,
		professions: charsCat,
		characters:  &character.Service{Store: store, Catalog: charsCat},
		role:        role,
		level:       50,
		channelCtx:  [2]byte{1, 10},
		hub:         hub,
	}
	w.dungeons.Gates = nil
	spawnX := uint16(gateArea.Walkable[0][0] + 10)
	spawnY := uint16(gateArea.Walkable[0][1] + 10)
	if err := w.enter(role, storage.WorldPosition{Town: gateArea.Town, Area: gateArea.Area, X: spawnX, Y: spawnY}); err != nil {
		t.Fatal(err)
	}
	w.role.WireID = 10
	hub.Register(w)
	t.Cleanup(func() { hub.Unregister(w) })

	saved, err := w.service.Store.SaveWorld(ctx, acc, role.ID, w.state, storage.WorldPosition{
		Town: gateArea.Town, Area: gateArea.Area, X: spawnX, Y: spawnY,
	})
	if err != nil {
		t.Fatal(err)
	}
	w.state = saved
	st := w.aiState()
	st.mu.Lock()
	st.townAI = newTownAIManager(nil, charsCat, 42)
	pop := st.townAI.EnsureAreaPopulationWithConfig(gateArea.Town, gateArea.Area, spawnX, spawnY, gateArea.Walkable, false, nil, w.aiPolicy().Town)
	st.mu.Unlock()
	if len(pop) < 3 {
		t.Fatalf("expected at least 3 town AI players, got %d", len(pop))
	}

	inviteAI := func(aid uint16) {
		t.Helper()
		req := make([]byte, 7)
		binary.LittleEndian.PutUint16(req[0:2], aid)
		req[2] = protocol.PeerReqPartyInvite0
		if _, err := w.handlePeerRequest(req); err != nil {
			t.Fatalf("invite AI %d: %v", aid, err)
		}
	}
	ai1, ai2, ai3 := pop[0].ActorID, pop[1].ActorID, pop[2].ActorID
	inviteAI(ai1)
	inviteAI(ai2)

	// 1. Kick middle slot 1 (ai1) while ai2 is at slot 2 -> shifts ai2 from slot 2 to slot 1.
	kickPlan, err := w.handlePartyKick([]byte{1})
	if err != nil {
		t.Fatalf("handlePartyKick slot 1: %v", err)
	}
	if len(kickPlan) != 7 {
		t.Fatalf("expected 7 packets on middle-slot kick, got %d: %+v", len(kickPlan), kickPlan)
	}
	if kickPlan[0].Kind != 1 || kickPlan[0].ID != protocol.CmdPartyKick {
		t.Fatalf("pkt[0] want ACK 14, got %+v", kickPlan[0])
	}
	if kickPlan[1].Kind != 0 || kickPlan[1].ID != 10 || kickPlan[1].Payload[0] != 1 || kickPlan[1].Payload[1] != 1 {
		t.Fatalf("pkt[1] want NOTI 10 (slot=1, reason=1) before NOTI 9, got %+v", kickPlan[1])
	}
	if kickPlan[2].Kind != 0 || kickPlan[2].ID != 9 || kickPlan[2].Name != "party_slot_clear" ||
		kickPlan[2].Payload[51] != 1 || binary.LittleEndian.Uint16(kickPlan[2].Payload[53:55]) != w.role.WireID {
		t.Fatalf("pkt[2] want party_slot_clear prefix [player], got %+v", kickPlan[2])
	}
	if kickPlan[3].Kind != 0 || kickPlan[3].ID != 2 || kickPlan[3].Name != "party_ai_basic" ||
		binary.LittleEndian.Uint16(kickPlan[3].Payload[132:134]) != ai2 {
		t.Fatalf("pkt[3] want NOTI 2 mode 0 for ai2=%#x, got %+v", ai2, kickPlan[3])
	}
	if kickPlan[4].Kind != 0 || kickPlan[4].ID != 2 || kickPlan[4].Name != "town_ai_addition" {
		t.Fatalf("pkt[4] want NOTI 2 mode 1 for ai2, got %+v", kickPlan[4])
	}
	if kickPlan[5].Kind != 0 || kickPlan[5].ID != protocol.NotiPartyP2PInfo {
		t.Fatalf("pkt[5] want NOTI 11, got %+v", kickPlan[5])
	}
	if kickPlan[6].Kind != 0 || kickPlan[6].ID != 9 || kickPlan[6].Name != "party_info_updated" ||
		kickPlan[6].Payload[51] != 2 ||
		binary.LittleEndian.Uint16(kickPlan[6].Payload[53:55]) != w.role.WireID ||
		binary.LittleEndian.Uint16(kickPlan[6].Payload[62:64]) != ai2 {
		t.Fatalf("pkt[6] want final NOTI 9 [player, ai2], got %+v", kickPlan[6])
	}

	// 2. Kick LAST slot 1 (ai2) out of 2 members -> NO member shifted, no redundant clear/refresh!
	kickLastPlan, err := w.handlePartyKick([]byte{1})
	if err != nil {
		t.Fatalf("handlePartyKick last slot: %v", err)
	}
	if len(kickLastPlan) != 3 ||
		kickLastPlan[0].ID != protocol.CmdPartyKick ||
		kickLastPlan[1].ID != 10 || kickLastPlan[1].Payload[0] != 1 || kickLastPlan[1].Payload[1] != 1 ||
		kickLastPlan[2].ID != 9 || kickLastPlan[2].Name != "party_info_updated" || kickLastPlan[2].Payload[51] != 1 {
		t.Fatalf("expected compact [ACK14, NOTI10, NOTI9] for last-slot kick, got %+v", kickLastPlan)
	}

	// 3. Re-invite ai2 (slot 1) and ai3 (slot 2), enter dungeon via selectDungeonAt,
	//    and verify NOTI 2 Mode 0 + Mode 1 for BOTH ai2 and ai3 appear BEFORE NOTI 28/29.
	inviteAI(ai2)
	inviteAI(ai3)
	w.selectingDungeon = true
	sel := make([]byte, 24)
	binary.LittleEndian.PutUint32(sel[0:4], dungeonID)
	binary.LittleEndian.PutUint16(sel[9:11], 1)
	_, selPlan, err := w.selectDungeonAt(sel, time.Now())
	if err != nil {
		t.Fatalf("selectDungeonAt failed: %v", err)
	}
	noti28Idx := -1
	basicSeen := map[uint16]bool{}
	additionCount := 0
	for i, pkt := range selPlan {
		if pkt.Kind == 0 && pkt.ID == 28 && noti28Idx < 0 {
			noti28Idx = i
		}
		if noti28Idx < 0 && pkt.Kind == 0 && pkt.ID == 2 {
			if pkt.Name == "party_ai_basic" && len(pkt.Payload) >= 134 {
				basicSeen[binary.LittleEndian.Uint16(pkt.Payload[132:134])] = true
			}
			if pkt.Name == "town_ai_addition" {
				additionCount++
			}
		}
	}
	if noti28Idx < 0 || !basicSeen[ai2] || !basicSeen[ai3] || additionCount < 2 {
		t.Fatalf("expected NOTI 2 Mode 0+1 for both ai2(%#x) and ai3(%#x) before NOTI 28 (idx=%d), basicSeen=%v additions=%d", ai2, ai3, noti28Idx, basicSeen, additionCount)
	}
}

func TestMultiplayerLeaderLeaveResetsAndRefreshesRemainingMembers(t *testing.T) {
	hub := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub, 961, 110, "OldLead", 38, 0, 100, 200)
	p2, p2Got, p2Mu := makeTestMPPlayer(hub, 962, 111, "NewLead", 38, 0, 100, 200)
	inviteAcceptMP(t, p1, p2)

	st := p1.aiState()
	st.mu.Lock()
	mgr := p1.ensureTownAILocked()
	pop := mgr.EnsureAreaPopulationWithConfig(38, 0, 100, 200, nil, false, nil, p1.aiPolicy().Town)
	st.mu.Unlock()
	if len(pop) < 1 {
		t.Fatal("expected at least 1 town AI")
	}
	aiID := pop[0].ActorID
	aiInv := make([]byte, 7)
	binary.LittleEndian.PutUint16(aiInv[0:2], aiID)
	aiInv[2] = protocol.PeerReqPartyInvite0
	if _, err := p1.handlePeerRequest(aiInv); err != nil {
		t.Fatalf("invite AI: %v", err)
	}
	drainCaptured(p2Got, p2Mu)

	// Leader p1 leaves (slot 0) -> p2 shifts 1->0 and AI shifts 2->1!
	if _, err := p1.handlePartyLeaveOrKick(make([]byte, 8)); err != nil {
		t.Fatalf("p1 leave: %v", err)
	}
	got := drainCaptured(p2Got, p2Mu)
	var noti10Idx, resetIdx, basicIdx, addIdx, p2pIdx, final9Idx = -1, -1, -1, -1, -1, -1
	var final9Payload []byte
	for i, pkt := range got {
		if pkt.Kind == 0 && pkt.ID == 10 && noti10Idx < 0 {
			noti10Idx = i
		}
		if pkt.Kind == 0 && pkt.ID == 9 && len(pkt.Payload) == 11 && pkt.Payload[9] == 3 && resetIdx < 0 {
			resetIdx = i
		}
		if pkt.Kind == 0 && pkt.ID == 2 && len(pkt.Payload) >= 134 && binary.LittleEndian.Uint16(pkt.Payload[132:134]) == aiID {
			if basicIdx < 0 {
				basicIdx = i
			}
		} else if pkt.Kind == 0 && pkt.ID == 2 && basicIdx >= 0 && addIdx < 0 {
			addIdx = i
		}
		if pkt.Kind == 0 && pkt.ID == protocol.NotiPartyP2PInfo {
			p2pIdx = i
		}
		if pkt.Kind == 0 && pkt.ID == 9 && len(pkt.Payload) > 11 {
			final9Idx = i
			final9Payload = pkt.Payload
		}
	}
	if noti10Idx < 0 || resetIdx <= noti10Idx || basicIdx <= resetIdx || addIdx <= basicIdx || p2pIdx <= addIdx || final9Idx <= p2pIdx {
		t.Fatalf("unexpected leader-leave reorder sequence for p2: noti10=%d reset=%d basic=%d add=%d p2p=%d final9=%d (total=%d)",
			noti10Idx, resetIdx, basicIdx, addIdx, p2pIdx, final9Idx, len(got))
	}
	if final9Payload[51] != 2 ||
		binary.LittleEndian.Uint16(final9Payload[53:55]) != p2.role.WireID ||
		binary.LittleEndian.Uint16(final9Payload[62:64]) != aiID {
		t.Fatalf("final NOTI 9 mismatch: count=%d slot0=%d slot1=%d",
			final9Payload[51],
			binary.LittleEndian.Uint16(final9Payload[53:55]),
			binary.LittleEndian.Uint16(final9Payload[62:64]))
	}
}
