package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"dfolan/internal/world"
)

func TestTownAIRosterAppearanceMovementAndSeriaRoom(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	worldCat, err := catalog.LoadWorld(filepath.Join(conf, "world.generated.json"))
	if err != nil {
		t.Fatalf("load world: %v", err)
	}
	var townArea, seriaArea catalog.WorldArea
	for _, a := range worldCat.Areas {
		if a.SeriaReturnWarp && seriaArea.Town == 0 {
			seriaArea = a
		}
		if !a.SeriaReturnWarp && len(a.Walkable) > 0 && a.Walkable[0][2] >= 120 && a.Walkable[0][3] >= 40 && townArea.Town == 0 {
			townArea = a
		}
	}
	if len(townArea.Walkable) == 0 || seriaArea.Town == 0 {
		t.Fatalf("missing expected town/seria area in world catalog")
	}

	mgr := newTownAIManager(nil, charsCat, 777)

	// 1. Verify spawning covers valid names, equipment slots, and NOTI 2 Mode 0 encoding.
	profSeen := make(map[byte]bool)
	for i := 0; i < 48; i++ {
		ai := mgr.spawnRandomAI(townArea.Town, townArea.Area, 300, 220)
		profSeen[ai.Profession] = true
		if !isValidAIName(ai.Name) {
			t.Fatalf("invalid AI player name %q", ai.Name)
		}
		if ai.Level < 20 || ai.Level > 100 {
			t.Fatalf("AI level out of range: %d", ai.Level)
		}
		slotMap := make(map[byte]uint32, len(ai.Equipment))
		for _, eq := range ai.Equipment {
			slotMap[eq.Slot] = eq.Item
		}
		if slotMap[12] == 0 {
			t.Fatalf("AI player %s (prof=%d) missing weapon at slot 12", ai.Name, ai.Profession)
		}
		for _, avSlot := range []byte{1, 3, 4, 5, 7} {
			if slotMap[avSlot] == 0 {
				t.Fatalf("AI player %s (prof=%d) missing avatar at slot %d", ai.Name, ai.Profession, avSlot)
			}
		}
		if ai.AICTemplate == 0 {
			t.Fatalf("AI player %s missing combat AICTemplate", ai.Name)
		}
	}
	if len(profSeen) < 8 {
		t.Fatalf("expected broad profession variety, got %d unique", len(profSeen))
	}

	// 2. Open town area spawns lively strangers and encodes NOTI 2 Mode 0 + NOTI 24 + NOTI 22 movement.
	fresh := newTownAIManager(nil, charsCat, 888)
	px := uint16(townArea.Walkable[0][0] + townArea.Walkable[0][2]/2)
	py := uint16(townArea.Walkable[0][1] + townArea.Walkable[0][3]/2)

	seriaPop := fresh.EnsureAreaPopulation(seriaArea.Town, seriaArea.Area, px, py, seriaArea.Walkable, true, nil)
	if len(seriaPop) != 0 {
		t.Fatalf("expected zero strangers inside Seria room, got %d", len(seriaPop))
	}

	openPop := fresh.EnsureAreaPopulation(townArea.Town, townArea.Area, px, py, townArea.Walkable, false, nil)
	if len(openPop) != townAIDefaultAreaPop {
		t.Fatalf("open town AI count = %d, want %d", len(openPop), townAIDefaultAreaPop)
	}
	infos, err := fresh.UserInfoPackets(openPop, [2]byte{1, 20})
	if err != nil || len(infos) != len(openPop) {
		t.Fatalf("UserInfoPackets failed: len=%d err=%v", len(infos), err)
	}
	for _, pkt := range infos {
		if pkt.Kind != 0 || pkt.ID != 2 || len(pkt.Payload) < 60 {
			t.Fatalf("unexpected NOTI 2 packet: %+v", pkt)
		}
	}
	areaPkt, err := fresh.AreaUsers(protocol.AreaUser{ActorServerID: 50, X: px, Y: py, Flags: [3]byte{0, 1, 1}}, openPop, townArea.Town, townArea.Area)
	if err != nil {
		t.Fatalf("AreaUsers failed: %v", err)
	}
	if gotCount := binary.LittleEndian.Uint16(areaPkt[8:10]); gotCount != uint16(1+len(openPop)) {
		t.Fatalf("NOTI 24 user count = %d, want %d", gotCount, 1+len(openPop))
	}

	// Force NextMoveAt <= now and verify NOTI 22 UserMove frames are generated within bounds.
	now := time.Now().Add(10 * time.Second)
	for _, ai := range openPop {
		ai.NextMoveAt = 0
	}
	moves := fresh.TickMovement(townArea.Town, townArea.Area, townArea.Walkable, false, nil, now)
	if len(moves) == 0 {
		t.Fatal("expected NOTI 22 UserMove packets from TickMovement")
	}
	for _, mv := range moves {
		if mv.Kind != 0 || mv.ID != protocol.NotiUserMove || len(mv.Payload) != 9 {
			t.Fatalf("invalid NOTI 22 UserMove packet: %+v", mv)
		}
	}

	// Teammates accompany player into Seria's room even though strangers are suppressed.
	partyMember := openPop[0].ActorID
	seriaWithParty := fresh.EnsureAreaPopulation(seriaArea.Town, seriaArea.Area, px, py, seriaArea.Walkable, true, []uint16{partyMember})
	if len(seriaWithParty) != 1 || seriaWithParty[0].ActorID != partyMember {
		t.Fatalf("expected party AI member %d in Seria room, got %+v", partyMember, seriaWithParty)
	}
}

func TestPartyLifecycleAndDungeonAICombat(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "party_combat.db"), SkipSeed: true})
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
	if a, ok := worldCat.Areas[catalog.AreaKey(38, 2)]; ok && a.Worldmap != 0 && len(a.Walkable) > 0 {
		gateArea = a
		for _, node := range base.Gates[a.Worldmap] {
			if d, ok := base.Dungeons[node.Dungeon]; ok && !d.NoFatigue && !d.Tutorial && !d.IsLostLand() && node.Allows(nil) {
				if s, err := dungeon.Select(base, protocol.DungeonSelection{ID: node.Dungeon}, 50, nil); err == nil && len(s.Maze.Rooms) > 1 && len(s.LivingMonsters()) > 0 {
					dungeonID = node.Dungeon
					break
				}
			}
		}
	}
	if dungeonID == 0 {
		for _, a := range worldCat.Areas {
			if a.Worldmap == 0 || len(a.Walkable) == 0 || a.MinimumLevel > 5 {
				continue
			}
			for _, node := range base.Gates[a.Worldmap] {
				if d, ok := base.Dungeons[node.Dungeon]; ok && !d.NoFatigue && !d.Tutorial && !d.IsLostLand() && node.Allows(nil) {
					if s, err := dungeon.Select(base, protocol.DungeonSelection{ID: node.Dungeon}, 50, nil); err == nil && len(s.Maze.Rooms) > 1 && len(s.LivingMonsters()) > 0 {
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
	}
	if dungeonID == 0 {
		t.Fatal("failed to locate test dungeon with monsters and neighbors")
	}

	acc, err := store.DevelopmentAccount(ctx, "party-tester")
	if err != nil {
		t.Fatal(err)
	}
	stJSON, err := inventory.SaveBag(json.RawMessage(`{"level":50}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acc,
		Name:          "PartyLeader",
		ConfigVersion: base.Source.Checksum,
		State:         stJSON,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 101

	worldSvc := &world.Service{Store: store, Catalog: worldCat}
	w := &worldSession{
		service:     worldSvc,
		account:     acc,
		flags:       [3]byte{0, 1, 1},
		dungeons:    &base,
		professions: charsCat,
		characters:  &character.Service{Store: store, Catalog: charsCat},
		quests:      nil,
		channelCtx:  [2]byte{1, 20},
	}
	// Clear gate requirement in test so any picked dungeon can enter cleanly from gateArea.
	w.dungeons.Gates = nil
	spawnX := uint16(gateArea.Walkable[0][0] + 10)
	spawnY := uint16(gateArea.Walkable[0][1] + 10)
	if err := w.enter(role, storage.WorldPosition{Town: gateArea.Town, Area: gateArea.Area, X: spawnX, Y: spawnY}); err != nil {
		t.Fatal(err)
	}
	// world.Service.Enter may start a fresh character in Seria's Room; walk to the open gate area.
	savedGate, err := store.SaveWorld(ctx, acc, role.ID, w.state, storage.WorldPosition{Town: gateArea.Town, Area: gateArea.Area, X: spawnX, Y: spawnY})
	if err != nil {
		t.Fatal(err)
	}
	w.state = savedGate

	pop := w.refreshTownAIForCurrentArea()
	if len(pop) < 4 {
		t.Fatalf("expected >=4 Town AI actors in gate area, got %d", len(pop))
	}

	// 1. CMD 12: Create Party.
	createPkts, err := w.handlePartyCreate([]byte{0})
	if err != nil || len(createPkts) != 2 || createPkts[0].ID != 12 || createPkts[1].ID != 9 {
		t.Fatalf("CMD 12 create unexpected: %+v err=%v", createPkts, err)
	}

	// 2. CMD 10: Invite 3 AI teammates (reaches max 4 members) + verify 4th invite does not exceed 4.
	for i := 0; i < 4; i++ {
		req := make([]byte, 7)
		binary.LittleEndian.PutUint16(req[0:2], pop[i].ActorID)
		req[2] = 2
		pkts, err := w.handlePeerRequest(req)
		if err != nil {
			t.Fatalf("CMD 10 invite #%d failed: %v", i, err)
		}
		if i < 3 {
			if len(pkts) != 3 || pkts[0].ID != 10 || pkts[1].ID != 9 || pkts[2].ID != 8 {
				t.Fatalf("invite #%d unexpected packets: %+v", i, pkts)
			}
			wantMembers := byte(i + 2)
			if pkts[1].Payload[47] != wantMembers || pkts[1].Payload[15] != 4 {
				t.Fatalf("invite #%d NOTI 9 members=%d cap=%d", i, pkts[1].Payload[47], pkts[1].Payload[15])
			}
		} else {
			// Full at 4 members -> returns ACK 10 only.
			if len(pkts) != 1 || pkts[0].ID != 10 {
				t.Fatalf("expected 4th AI invite to stay capped at 4 members, got %+v", pkts)
			}
		}
	}

	// 3. CMD 11: Peer response ACKs cleanly.
	respPkts, err := w.handlePeerResponse([]byte{0x21, 0x4e, 2, 1, 0, 0, 0})
	if err != nil || len(respPkts) != 1 || respPkts[0].ID != 11 {
		t.Fatalf("CMD 11 unexpected: %+v err=%v", respPkts, err)
	}

	// 4. Enter dungeon with active AI party (Party == 1 must normalize, solo NOTI 9 emitted before NOTI 28,
	//    and NOTI 29 StartMapUS100 includes 3 friendly CAICharacter allies).
	w.selectingDungeon = true
	sel := make([]byte, 24)
	binary.LittleEndian.PutUint32(sel[0:4], dungeonID)
	binary.LittleEndian.PutUint16(sel[9:11], 1) // Party ID 1 -> normalized
	run, selPlan, err := w.selectDungeonAt(sel, time.Now())
	if err != nil {
		t.Fatalf("selectDungeonAt failed: %v", err)
	}
	w.activeDungeon = run
	w.selectingDungeon = false
	if _, lerr := w.finishDungeonLoading(make([]byte, 16)); lerr != nil {
		t.Fatalf("finishDungeonLoading failed: %v", lerr)
	}

	var noti9Payload, noti29Payload []byte
	noti9Idx, noti28Idx := -1, -1
	for idx, pkt := range selPlan {
		if pkt.Kind == 0 && pkt.ID == 9 {
			noti9Idx = idx
			noti9Payload = pkt.Payload
		}
		if pkt.Kind == 0 && pkt.ID == 28 {
			noti28Idx = idx
		}
		if pkt.Kind == 0 && pkt.ID == 29 {
			noti29Payload = pkt.Payload
		}
	}
	if noti9Idx < 0 || noti28Idx < 0 || noti9Idx > noti28Idx {
		t.Fatalf("expected solo NOTI 9 before NOTI 28 on dungeon entry, noti9=%d noti28=%d", noti9Idx, noti28Idx)
	}
	if len(noti9Payload) != 72 || noti9Payload[47] != 1 {
		t.Fatalf("expected solo 1-member NOTI 9 on dungeon entry to avoid UDP P2P hang, got len=%d count=%d", len(noti9Payload), noti9Payload[47])
	}
	baseCount := len(run.Monsters)
	gotCount := int(noti29Payload[18])
	if gotCount != baseCount+3 {
		t.Fatalf("NOTI 29 monster count = %d, want %d (base %d + 3 AI allies)", gotCount, baseCount+3, baseCount)
	}
	var allyEntities []uint16
	for idx := baseCount; idx < gotCount; idx++ {
		off := 19 + idx*25
		ent := binary.LittleEndian.Uint16(noti29Payload[off+9 : off+11])
		rank := noti29Payload[off+16]
		team := binary.LittleEndian.Uint32(noti29Payload[off+20 : off+24])
		canPass := noti29Payload[off+24]
		if rank != 5 || team != 0 || canPass != 1 {
			t.Fatalf("AI ally row %d invalid: rank=%d team=%d canPass=%d", idx, rank, team, canPass)
		}
		allyEntities = append(allyEntities, ent)
	}
	if len(allyEntities) != 3 {
		t.Fatalf("expected 3 AI ally entities, got %v", allyEntities)
	}

	// 5. Combat accounting: AI ally death is ignored; enemies killed by AI ally are credited to player!
	nowCombat := time.Now()
	allyDeathReq := make([]byte, 64)
	binary.LittleEndian.PutUint32(allyDeathReq[0:4], uint32(allyEntities[0]))
	binary.LittleEndian.PutUint16(allyDeathReq[4:6], 999)
	if dp, derr := w.monsterDeathAt(allyDeathReq, nowCombat); derr != nil || len(dp) != 0 {
		t.Fatalf("expected AI ally death to be ignored cleanly, got pkts=%d err=%v", len(dp), derr)
	}
	for _, targetMonster := range run.LivingMonsters() {
		killByAllyReq := make([]byte, 64)
		binary.LittleEndian.PutUint32(killByAllyReq[0:4], uint32(targetMonster.Entity))
		binary.LittleEndian.PutUint16(killByAllyReq[4:6], allyEntities[1])
		if _, kerr := w.monsterDeathAt(killByAllyReq, nowCombat); kerr != nil {
			t.Fatalf("enemy death killed by AI ally failed: %v", kerr)
		}
	}

	// 6. Room move spawns friendly AI allies in the newly entered room too.
	var nextPos [2]byte
	foundNext := false
	for _, rm := range run.Maze.Rooms {
		dx := int(rm.X) - int(run.Maze.Start[0])
		dy := int(rm.Y) - int(run.Maze.Start[1])
		if dx < 0 {
			dx = -dx
		}
		if dy < 0 {
			dy = -dy
		}
		if dx+dy == 1 {
			nextPos = [2]byte{rm.X, rm.Y}
			foundNext = true
			break
		}
	}
	if !foundNext {
		t.Fatalf("no adjacent room found near start %v", run.Maze.Start)
	}
	moveReq := make([]byte, 144)
	moveReq[0], moveReq[1] = nextPos[0], nextPos[1]
	nextRun, movePlan, merr := w.moveDungeonRoom(moveReq)
	if merr != nil {
		t.Fatalf("moveDungeonRoom: %v", merr)
	}
	w.activeDungeon = nextRun
	var next29 []byte
	for _, pkt := range movePlan {
		if pkt.Kind == 0 && pkt.ID == 29 {
			next29 = pkt.Payload
		}
	}
	if int(next29[18]) != len(nextRun.LivingMonsters())+3 {
		t.Fatalf("next room NOTI 29 monster count = %d, want %d", next29[18], len(nextRun.LivingMonsters())+3)
	}

	// 7. Leaving dungeon restores Town AI (NOTI 2 before NOTI 24) and multi-member Party HUD (NOTI 9).
	leavePlan, err := w.leaveDungeon()
	if err != nil {
		t.Fatalf("leaveDungeon: %v", err)
	}
	w.activeDungeon = nil
	seenAIUserInfo := 0
	noti24Idx := -1
	var restoredParty []byte
	for idx, pkt := range leavePlan {
		if pkt.Name == "town_ai_user_info" && pkt.ID == 2 {
			seenAIUserInfo++
		}
		if pkt.Kind == 0 && pkt.ID == 24 {
			noti24Idx = idx
		}
		if pkt.Kind == 0 && pkt.ID == 9 {
			restoredParty = pkt.Payload
		}
	}
	if seenAIUserInfo == 0 || noti24Idx < 0 {
		t.Fatalf("expected town_ai_user_info before NOTI 24 on leaveDungeon, seen=%d noti24=%d", seenAIUserInfo, noti24Idx)
	}
	if len(restoredParty) == 0 || restoredParty[47] != 4 {
		t.Fatalf("expected 4-member party restored on leaveDungeon, got len=%d members=%d", len(restoredParty), restoredParty[47])
	}

	// 8. CMD 13: Kick 2nd teammate then self-leave disband.
	kickReq := make([]byte, 4)
	binary.LittleEndian.PutUint32(kickReq, uint32(pop[1].ActorID))
	kickPlan, err := w.handlePartyLeaveOrKick(kickReq)
	if err != nil || len(kickPlan) != 3 || kickPlan[1].ID != 10 || kickPlan[1].Payload[1] != 1 || kickPlan[2].ID != 9 || kickPlan[2].Payload[47] != 3 {
		t.Fatalf("CMD 13 kick unexpected: %+v err=%v", kickPlan, err)
	}
	leaveReq := make([]byte, 4)
	leavePartyPlan, err := w.handlePartyLeaveOrKick(leaveReq)
	if err != nil || len(leavePartyPlan) != 2 || leavePartyPlan[1].ID != 10 || leavePartyPlan[1].Payload[0] != 0 || leavePartyPlan[1].Payload[1] != 0 {
		t.Fatalf("CMD 13 self leave unexpected: %+v err=%v", leavePartyPlan, err)
	}
	if w.hasAIParty() {
		t.Fatal("expected empty AI party after self leave")
	}
}
