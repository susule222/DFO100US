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
	"dfolan/internal/events"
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
		if !a.SeriaReturnWarp && a.Town != 90 && a.Town != 10 && len(a.Walkable) > 0 && a.Walkable[0][2] >= 120 && a.Walkable[0][3] >= 40 && townArea.Town == 0 {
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
		for bIdx := 0; bIdx < len(ai.Name); bIdx++ {
			if ai.Name[bIdx] < 0x20 || ai.Name[bIdx] > 0x7e {
				t.Fatalf("AI player name %q contains non-ASCII byte %#x", ai.Name, ai.Name[bIdx])
			}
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
		wornMap := make(map[uint16]protocol.ActorWornUS224, len(ai.Worn))
		for _, w := range ai.Worn {
			wornMap[w.Slot] = w
		}
		for _, reqSlot := range []uint16{1, 3, 4, 5, 7, 12, 14, 15, 16, 17, 18, 19, 20, 21} {
			if wornMap[reqSlot].Template == 0 {
				t.Fatalf("AI player %s (prof=%d, lv=%d) missing worn inspect item at slot %d", ai.Name, ai.Profession, ai.Level, reqSlot)
			}
		}
		addPkt, aerr := mgr.AdditionPacket(ai, [2]byte{1, 20})
		if aerr != nil || addPkt.Kind != 0 || addPkt.ID != 2 || len(addPkt.Payload) < 120 || addPkt.Payload[0] != 1 {
			t.Fatalf("AI AdditionPacket invalid: pkt=%+v err=%v", addPkt, aerr)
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

	// 0. CMD 10 reqType=0x0f (Left-click Inspect Character Info): must NOT add to party,
	//    and must return ACK 10 + NOTI 2 Mode 1 (worn gear & stats) + 11-byte NOTI 7.
	inspectReq := make([]byte, 13)
	binary.LittleEndian.PutUint16(inspectReq[0:2], pop[0].ActorID)
	inspectReq[2] = protocol.PeerReqInspect
	inspectPkts, err := w.handlePeerRequest(inspectReq)
	if err != nil {
		t.Fatalf("CMD 10 inspect failed: %v", err)
	}
	if len(inspectPkts) != 3 ||
		inspectPkts[0].Kind != 1 || inspectPkts[0].ID != 10 ||
		inspectPkts[1].Kind != 0 || inspectPkts[1].ID != 2 || inspectPkts[1].Payload[0] != 1 ||
		inspectPkts[2].Kind != 0 || inspectPkts[2].ID != protocol.NotiPeerRequest {
		t.Fatalf("CMD 10 inspect unexpected packets: %+v", inspectPkts)
	}
	noti7 := inspectPkts[2].Payload
	if len(noti7) != 11 ||
		binary.LittleEndian.Uint16(noti7[0:2]) != pop[0].ActorID ||
		noti7[2] != protocol.PeerReqInspect ||
		binary.LittleEndian.Uint16(noti7[7:9]) != 0xffff ||
		binary.LittleEndian.Uint16(noti7[9:11]) != w.role.WireID {
		t.Fatalf("NOTI 7 inspect ready payload unexpected: %x", noti7)
	}
	if w.hasAIParty() {
		t.Fatal("left-click inspect (reqType=0x0f) must not add AI to party")
	}

	// 1. CMD 12: Create Party.
	createPkts, err := w.handlePartyCreate([]byte{0})
	if err != nil || len(createPkts) != 2 || createPkts[0].ID != 12 || createPkts[1].ID != 9 {
		t.Fatalf("CMD 12 create unexpected: %+v err=%v", createPkts, err)
	}

	// 2. CMD 10: Invite 3 AI teammates (reaches max 4 members, testing both reqType 0 and 2)
	//    + verify 4th invite does not exceed 4 and verify exact NOTI 9 67+9*N layout.
	reqTypes := []byte{protocol.PeerReqPartyInvite0, protocol.PeerReqPartyInvite2, protocol.PeerReqPartyInvite0, protocol.PeerReqPartyInvite2}
	for i := 0; i < 4; i++ {
		req := make([]byte, 7)
		binary.LittleEndian.PutUint16(req[0:2], pop[i].ActorID)
		req[2] = reqTypes[i]
		pkts, err := w.handlePeerRequest(req)
		if err != nil {
			t.Fatalf("CMD 10 invite #%d failed: %v", i, err)
		}
		if i < 3 {
			if len(pkts) != 4 || pkts[0].ID != 10 || pkts[1].Kind != 0 || pkts[1].ID != protocol.NotiPartyP2PInfo || pkts[2].ID != 9 || pkts[3].ID != 8 {
				t.Fatalf("invite #%d unexpected packets: %+v", i, pkts)
			}
			wantMembers := byte(i + 2)
			noti11 := pkts[1].Payload
			if len(noti11) != 1+22*int(wantMembers) || noti11[0] != wantMembers {
				t.Fatalf("invite #%d NOTI 11 len=%d peers=%d want=%d", i, len(noti11), noti11[0], wantMembers)
			}
			wantPort := globalPartyP2P().Port()
			if wantPort == 0 {
				wantPort = dfoUDPPreferPort
			}
			for pi := 0; pi < int(wantMembers); pi++ {
				row := noti11[1+pi*22 : 1+(pi+1)*22]
				if gotPort := binary.BigEndian.Uint16(row[10:12]); gotPort != wantPort {
					t.Fatalf("invite #%d NOTI 11 peer %d udpPort=%d (BE) want=%d", i, pi, gotPort, wantPort)
				}
			}
			noti9 := pkts[2].Payload
			if len(noti9) != 52+9*int(wantMembers)+15 {
				t.Fatalf("invite #%d NOTI 9 len=%d want=%d", i, len(noti9), 52+9*int(wantMembers)+15)
			}
			if binary.LittleEndian.Uint32(noti9[13:17]) != 0 || noti9[19] != partyMaxMembers || noti9[51] != wantMembers {
				t.Fatalf("invite #%d NOTI 9 titleLen=%d capacity=%d members=%d", i, binary.LittleEndian.Uint32(noti9[13:17]), noti9[19], noti9[51])
			}
			lastRow := 52 + int(wantMembers-1)*9
			if gotActor := binary.LittleEndian.Uint16(noti9[lastRow+1 : lastRow+3]); gotActor != pop[i].ActorID {
				t.Fatalf("invite #%d NOTI 9 last slot actor=%d want=%d", i, gotActor, pop[i].ActorID)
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
	if len(noti9Payload) != 76 || noti9Payload[51] != 1 || noti9Payload[52] != 0 ||
		binary.LittleEndian.Uint16(noti9Payload[53:55]) != w.role.WireID {
		t.Fatalf("expected US100 1-member NOTI 9 (len=76, p[51]=1, slot0=%d) on AI-party dungeon entry, got len=%d p51=%d slot0=%d actor=%d",
			w.role.WireID, len(noti9Payload), noti9Payload[51], noti9Payload[52], binary.LittleEndian.Uint16(noti9Payload[53:55]))
	}
	baseCount := len(run.Monsters)
	gotCount := int(noti29Payload[18])
	if gotCount != baseCount+3 {
		t.Fatalf("NOTI 29 monster count = %d, want %d (base %d + 3 AI allies)", gotCount, baseCount+3, baseCount)
	}
	var allyEntities []uint16
	for idx := baseCount; idx < gotCount; idx++ {
		off := 19 + idx*25
		srcIdx := binary.LittleEndian.Uint32(noti29Payload[off+5 : off+9])
		ent := binary.LittleEndian.Uint16(noti29Payload[off+9 : off+11])
		rank := noti29Payload[off+16]
		team := binary.LittleEndian.Uint32(noti29Payload[off+20 : off+24])
		canPass := noti29Payload[off+24]
		if srcIdx != protocol.DynamicAIAllySourceIndex || rank != 5 || team != 0 || canPass != 1 {
			t.Fatalf("AI ally row %d invalid: source=%d rank=%d team=%d canPass=%d", idx, srcIdx, rank, team, canPass)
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
	nextBase := len(nextRun.LivingMonsters())
	if int(next29[18]) != nextBase+3 {
		t.Fatalf("next room NOTI 29 monster count = %d, want %d (must include all 3 AI party allies)", next29[18], nextBase+3)
	}
	if allies := w.aiState().allies; len(allies) != 3 || allies[allyEntities[0]] == 0 || allies[allyEntities[1]] == 0 || allies[allyEntities[2]] == 0 {
		t.Fatalf("expected 3 AI ally entity mappings (%d, %d, %d) across room transition, got %v", allyEntities[0], allyEntities[1], allyEntities[2], allies)
	}

	// 7. Leaving dungeon restores Town AI (NOTI 2 before NOTI 24), NOTI 9, and NOTI 11.
	leavePlan, err := w.leaveDungeon()
	if err != nil {
		t.Fatalf("leaveDungeon: %v", err)
	}
	w.activeDungeon = nil
	seenAIUserInfo := 0
	noti24Idx := -1
	leaveNoti11Idx := -1
	leaveNoti9Idx := -1
	var restoredParty []byte
	var restoredP2P []byte
	for idx, pkt := range leavePlan {
		if pkt.Name == "town_ai_user_info" && pkt.ID == 2 {
			seenAIUserInfo++
		}
		if pkt.Kind == 0 && pkt.ID == 24 {
			noti24Idx = idx
		}
		if pkt.Kind == 0 && pkt.ID == 9 {
			leaveNoti9Idx = idx
			restoredParty = pkt.Payload
		}
		if pkt.Kind == 0 && pkt.ID == protocol.NotiPartyP2PInfo {
			leaveNoti11Idx = idx
			restoredP2P = pkt.Payload
		}
	}
	if seenAIUserInfo == 0 || noti24Idx < 0 || leaveNoti11Idx <= noti24Idx || leaveNoti9Idx <= leaveNoti11Idx {
		t.Fatalf("expected town_ai_user_info then NOTI 24 then NOTI 11 then NOTI 9 on leaveDungeon, seen=%d noti24=%d noti11=%d noti9=%d", seenAIUserInfo, noti24Idx, leaveNoti11Idx, leaveNoti9Idx)
	}
	if len(restoredParty) != 52+9*4+15 || restoredParty[19] != partyMaxMembers || restoredParty[51] != 4 {
		t.Fatalf("expected 4-member party restored on leaveDungeon, got len=%d capacity=%d members=%d", len(restoredParty), restoredParty[19], restoredParty[51])
	}
	if len(restoredP2P) != 1+22*4 || restoredP2P[0] != 4 {
		t.Fatalf("expected 4-member NOTI 11 restored on leaveDungeon, got len=%d peers=%d", len(restoredP2P), restoredP2P[0])
	}

	// 8. CMD 166 P2P refresh, CMD 121 promote leader, CMD 14 kick by slot, CMD 13 kick + self-leave.
	p2pRefresh, err := w.handlePartyP2PRefresh(nil)
	if err != nil || len(p2pRefresh) != 1 || p2pRefresh[0].ID != protocol.NotiPartyP2PInfo || p2pRefresh[0].Payload[0] != 4 {
		t.Fatalf("CMD 166 refresh unexpected: %+v err=%v", p2pRefresh, err)
	}
	promotePlan, err := w.handlePartyPromoteLeader([]byte{1})
	if err != nil || len(promotePlan) < 3 || promotePlan[0].ID != protocol.CmdPartyLeaderChange || promotePlan[1].ID != protocol.NotiPartyP2PInfo || promotePlan[2].ID != 9 {
		t.Fatalf("CMD 121 promote unexpected: %+v err=%v", promotePlan, err)
	}
	if gotSlot0 := binary.LittleEndian.Uint16(promotePlan[2].Payload[53:55]); gotSlot0 != pop[0].ActorID {
		t.Fatalf("after promote slot 1, leader actor=%d want=%d", gotSlot0, pop[0].ActorID)
	}
	// Promote player back to slot 0 (player moved to slot 1).
	promoteBack, err := w.handlePartyPromoteLeader([]byte{1})
	if err != nil || binary.LittleEndian.Uint16(promoteBack[2].Payload[53:55]) != w.role.WireID {
		t.Fatalf("promote player back failed: %+v err=%v", promoteBack, err)
	}

	// CMD 14: kick slot 2 (pop[1]).
	kickSlotPlan, err := w.handlePartyKick([]byte{2})
	if err != nil || len(kickSlotPlan) != 4 || kickSlotPlan[0].ID != protocol.CmdPartyKick || kickSlotPlan[1].ID != 10 || kickSlotPlan[1].Payload[0] != 2 || kickSlotPlan[1].Payload[1] != 1 || kickSlotPlan[2].ID != protocol.NotiPartyP2PInfo || kickSlotPlan[3].ID != 9 || kickSlotPlan[3].Payload[51] != 3 {
		t.Fatalf("CMD 14 kick unexpected: %+v err=%v", kickSlotPlan, err)
	}

	// CMD 13: kick remaining pop[2] then self-leave disband.
	kickReq := make([]byte, 4)
	binary.LittleEndian.PutUint32(kickReq, uint32(pop[2].ActorID))
	kickPlan, err := w.handlePartyLeaveOrKick(kickReq)
	if err != nil || len(kickPlan) != 4 || kickPlan[1].ID != 10 || kickPlan[1].Payload[1] != 1 || kickPlan[2].ID != protocol.NotiPartyP2PInfo || kickPlan[3].ID != 9 || kickPlan[3].Payload[51] != 2 {
		t.Fatalf("CMD 13 kick unexpected: %+v err=%v", kickPlan, err)
	}
	leaveReq := make([]byte, 8)
	leavePartyPlan, err := w.handlePartyLeaveOrKick(leaveReq)
	if err != nil || len(leavePartyPlan) != 2 || leavePartyPlan[0].Kind != 1 || leavePartyPlan[0].ID != 13 ||
		leavePartyPlan[1].Kind != 0 || leavePartyPlan[1].ID != 9 || len(leavePartyPlan[1].Payload) != 11 ||
		leavePartyPlan[1].Payload[9] != 3 || binary.LittleEndian.Uint16(leavePartyPlan[1].Payload[4:6]) != 1 ||
		leavePartyPlan[1].Payload[6] != w.channelCtx[0] || leavePartyPlan[1].Payload[7] != w.channelCtx[1] {
		t.Fatalf("CMD 13 self leave unexpected: %+v err=%v", leavePartyPlan, err)
	}
	if w.hasTownParty() || w.hasAIParty() {
		t.Fatal("expected empty town party after CMD 13 self leave")
	}
}

func TestTownAIPopulationScalingTrimAndMovementConfig(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	walkable := [][4]int32{{40, 100, 600, 120}}
	mgr := newTownAIManager(nil, charsCat, 999)

	// 1. Scale up to 14 AI players with narrowed level bounds [70..90]
	cfg := events.TownAIPolicy{
		Enabled:          true,
		AreaPopulation:   14,
		MovementEnabled:  true,
		MaxMovingPerTick: 4,
		MinLevel:         70,
		MaxLevel:         90,
	}
	pop := mgr.EnsureAreaPopulationWithConfig(1, 1, 300, 160, walkable, false, nil, cfg)
	if len(pop) != 14 {
		t.Fatalf("population = %d, want 14", len(pop))
	}
	for _, ai := range pop {
		if ai.Level < 70 || ai.Level > 90 {
			t.Fatalf("AI %s level %d outside [70..90]", ai.Name, ai.Level)
		}
	}

	// 2. Movement respects MovementEnabled=false and MaxMovingPerTick
	if mvOff := mgr.TickMovementWithConfig(1, 1, walkable, false, nil, time.Now().Add(time.Minute), events.TownAIPolicy{Enabled: true, MovementEnabled: false, MaxMovingPerTick: 4}); len(mvOff) != 0 {
		t.Fatalf("expected 0 move packets when disabled, got %d", len(mvOff))
	}
	mvOn := mgr.TickMovementWithConfig(1, 1, walkable, false, nil, time.Now().Add(time.Minute), cfg)
	if len(mvOn) == 0 || len(mvOn) > 4 {
		t.Fatalf("expected 1..4 move packets, got %d", len(mvOn))
	}

	// 3. Lowering target to 2 preserves a recruited AI party member while trimming strangers cleanly
	partyMember := pop[10].ActorID
	cfgLow := cfg
	cfgLow.AreaPopulation = 2
	trimmed := mgr.EnsureAreaPopulationWithConfig(1, 1, 300, 160, walkable, false, []uint16{partyMember}, cfgLow)
	if len(trimmed) != 2 || trimmed[0].ActorID != partyMember {
		t.Fatalf("trimmed pop = %+v, want len=2 with party member %d first", trimmed, partyMember)
	}

	// 4. Disabling Town AI clears non-party strangers but keeps party member
	cfgOff := cfgLow
	cfgOff.Enabled = false
	onlyParty := mgr.EnsureAreaPopulationWithConfig(1, 1, 300, 160, walkable, false, []uint16{partyMember}, cfgOff)
	if len(onlyParty) != 1 || onlyParty[0].ActorID != partyMember {
		t.Fatalf("disabled Town AI pop = %+v, want only party member %d", onlyParty, partyMember)
	}
}

func TestTownAIPlayerLikeMovementAndDungeonAllies(t *testing.T) {
	if got := townMoveMotion(-40, 0); got != 2 {
		t.Fatalf("left motion = %d, want 2", got)
	}
	if got := townMoveMotion(40, 0); got != 3 {
		t.Fatalf("right motion = %d, want 3", got)
	}
	if got := townMoveMotion(0, -20); got != 4 {
		t.Fatalf("up motion = %d, want 4", got)
	}
	if got := townMoveMotion(40, 20); got != 9 {
		t.Fatalf("down-right motion = %d, want 9", got)
	}
	if got := townMoveMotion(0, 0); got != 1 {
		t.Fatalf("stop motion = %d, want 1", got)
	}

	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	walkable := [][4]int32{{40, 100, 800, 160}}
	mgr := newTownAIManager(nil, charsCat, 4242)

	// Verify non-FSM PvE autocharacter/Master template assignment covers professions and subclasses.
	if got := pickAICombatTemplate(0, 3, nil); got != 803 {
		t.Fatalf("swordman adv=3 template = %d, want 803 (auto_swordman3)", got)
	}
	if got := pickAICombatTemplate(0, 5, nil); got != 801 {
		t.Fatalf("swordman adv=5 template = %d, want 801 (wrapped auto_swordman1)", got)
	}
	if got := pickAICombatTemplate(2, 3, nil); got != 11211 {
		t.Fatalf("gunner adv=3 template = %d, want 11211 (gunnerAI_02[Master])", got)
	}
	if got := pickAICombatTemplate(4, 2, nil); got != 21210 {
		t.Fatalf("mpriest adv=2 template = %d, want 21210 (priestAI_01[Master])", got)
	}
	if got := pickAICombatTemplate(14, 1, nil); got != 71202 {
		t.Fatalf("fpriest adv=1 template = %d, want 71202 (Crusader[Master])", got)
	}
	if got := pickAICombatTemplate(14, 4, nil); got != 71211 {
		t.Fatalf("fpriest adv=4 template = %d, want 71211 (Mistress[Master])", got)
	}
	if got := pickAICombatTemplate(9, 0, nil); got != 805 {
		t.Fatalf("darkknight template = %d, want 805 (auto_darkswordman)", got)
	}

	cfg := events.TownAIPolicy{
		Enabled:          true,
		AreaPopulation:   6,
		MovementEnabled:  true,
		MaxMovingPerTick: 4,
		MinLevel:         50,
		MaxLevel:         100,
	}
	pop := mgr.EnsureAreaPopulationWithConfig(1, 2, 200, 180, walkable, false, nil, cfg)
	if len(pop) != 6 {
		t.Fatalf("pop = %d, want 6", len(pop))
	}
	p0, p1 := pop[0], pop[1]
	p0.X, p0.Y, p0.TargetX, p0.TargetY, p0.NextMoveAt = 120, 160, 120, 160, 0
	p1.X, p1.Y, p1.TargetX, p1.TargetY, p1.NextMoveAt = 140, 190, 140, 190, 0

	// Moving player far away triggers immediate party follow NOTI 22 with directional motion 2..9 & speed >= 120.
	baseTime := time.Now().Add(time.Minute)
	followPkts := mgr.TickPartyFollow(1, 2, walkable, []uint16{p0.ActorID, p1.ActorID}, 620, 180, baseTime, cfg)
	if len(followPkts) != 2 {
		t.Fatalf("expected 2 party follow packets, got %d", len(followPkts))
	}
	for _, pkt := range followPkts {
		motion := pkt.Payload[6]
		speed := binary.LittleEndian.Uint16(pkt.Payload[7:9])
		if motion < 2 || motion > 9 {
			t.Fatalf("party follow motion = %d, want 2..9", motion)
		}
		if speed < 140 {
			t.Fatalf("party follow speed = %d, want >= 140", speed)
		}
	}

	// Keep stepping until party reaches formation and emits stop frame (motion=1).
	sawStop := false
	for step := 1; step <= 12; step++ {
		pkts := mgr.TickPartyFollow(1, 2, walkable, []uint16{p0.ActorID}, 620, 180, baseTime.Add(time.Duration(step)*time.Second), cfg)
		for _, pkt := range pkts {
			if pkt.Payload[6] == 1 {
				sawStop = true
			}
		}
	}
	if !sawStop {
		t.Fatal("expected party AI to emit clean stop frame (motion=1) upon reaching player formation")
	}

	// Verify appendAIAlliesForRoom emits dynamic SourceIndex=10000 with distinct Entity IDs.
	w := &worldSession{}
	st := w.aiState()
	st.townAI = mgr
	st.party = []uint16{p0.ActorID, p1.ActorID}
	roomMonsters := w.appendAIAlliesForRoom([]protocol.DungeonMonster{
		{Entity: 100, SourceIndex: 7, SpawnX: 640},
		{Entity: 101, SourceIndex: 3, SpawnX: 180},
		{Entity: 102, SourceIndex: 1, SpawnX: 90},
	})
	if len(roomMonsters) != 5 {
		t.Fatalf("roomMonsters len = %d, want 5", len(roomMonsters))
	}
	if roomMonsters[3].SourceIndex != protocol.DynamicAIAllySourceIndex || roomMonsters[4].SourceIndex != protocol.DynamicAIAllySourceIndex {
		t.Fatalf("unexpected ally SourceIndices: [%d, %d], want [%d, %d]", roomMonsters[3].SourceIndex, roomMonsters[4].SourceIndex, protocol.DynamicAIAllySourceIndex, protocol.DynamicAIAllySourceIndex)
	}
	if roomMonsters[3].Entity == roomMonsters[4].Entity {
		t.Fatalf("expected distinct ally Entity IDs, both=%d", roomMonsters[3].Entity)
	}
	if roomMonsters[3].Template == 418 || roomMonsters[4].Template == 418 {
		t.Fatalf("expected upgraded Master/agile AIC template instead of 418, got %d / %d", roomMonsters[3].Template, roomMonsters[4].Template)
	}
}

func TestTownAIPathfindingSpacingPOIsAndDirectionalAllies(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	worldCat, err := catalog.LoadWorld(filepath.Join(conf, "world.generated.json"))
	if err != nil {
		t.Fatalf("load world: %v", err)
	}

	// 1. Hendon Myre main street vs small alcove rect: nearest boundary must beat closer tiny rect center.
	hendonWalkable := [][4]int32{
		{16, 176, 3540, 280}, // main street (center x=1786)
		{1252, 152, 145, 60}, // small doorway alcove (center x=1324, y<=212)
	}
	cx, cy := clampPointToWalkable(hendonWalkable, 1280, 310, nil)
	if cx != 1280 || cy != 310 {
		t.Fatalf("clampPointToWalkable snapped (1280, 310) into wrong rect: got (%d, %d)", cx, cy)
	}

	// 2. Multi-rect L-shaped walkable map: BFS plans a doorway waypoint inside overlap so every step stays inside walkable.
	lWalkable := [][4]int32{
		{50, 250, 400, 140},  // lower horizontal corridor
		{350, 120, 120, 160}, // vertical connector (overlap x=[350..450], y=[250..280])
		{350, 80, 400, 100},  // upper horizontal balcony (overlap y=[120..180])
	}
	path := planWalkablePath(lWalkable, 100, 320, 700, 120, nil)
	if len(path) < 2 {
		t.Fatalf("expected multi-segment BFS path across L-shaped rects, got %+v", path)
	}
	prevX, prevY := int32(100), int32(320)
	for i, wp := range path {
		if !segmentInsideWalkable(lWalkable, prevX, prevY, int32(wp[0]), int32(wp[1])) {
			t.Fatalf("BFS segment %d (%d,%d)->(%d,%d) left walkable", i, prevX, prevY, wp[0], wp[1])
		}
		prevX, prevY = int32(wp[0]), int32(wp[1])
	}

	// 3. Anti-clumping spawn, POI extraction, zero start teleport, and moving AIs always finish cleanly.
	mgr := newTownAIManager(nil, charsCat, 13579)
	if hm, ok := worldCat.Areas[catalog.AreaKey(39, 0)]; ok {
		pois := extractAreaPOIs(hm)
		if len(pois) < 2 {
			t.Fatalf("expected Hendon Myre NPC/portal POIs >= 2, got %d", len(pois))
		}
		mgr.SetAreaPOIs(39, 0, pois)
	}
	cfg := events.TownAIPolicy{
		Enabled:          true,
		AreaPopulation:   10,
		MovementEnabled:  true,
		MaxMovingPerTick: 3,
		MinLevel:         30,
		MaxLevel:         95,
	}
	pop := mgr.EnsureAreaPopulationWithConfig(39, 0, 1500, 300, hendonWalkable, false, nil, cfg)
	if len(pop) != 10 {
		t.Fatalf("pop = %d, want 10", len(pop))
	}
	for i := 0; i < len(pop); i++ {
		for j := i + 1; j < len(pop); j++ {
			dx := int32(pop[i].X) - int32(pop[j].X)
			dy := int32(pop[i].Y) - int32(pop[j].Y)
			if dx*dx+dy*dy < 24*24 {
				t.Fatalf("AI spawn %d (%d,%d) and %d (%d,%d) clumped together", i, pop[i].X, pop[i].Y, j, pop[j].X, pop[j].Y)
			}
		}
	}
	now := time.Now().Add(time.Minute)
	for _, ai := range pop {
		ai.NextMoveAt = 0
		ai.PauseUntil = 0
	}
	startSnap := make(map[uint16][2]uint16, len(pop))
	for _, ai := range pop {
		startSnap[ai.ActorID] = [2]uint16{ai.X, ai.Y}
	}
	firstTick := mgr.TickMovementWithPlayer(39, 0, hendonWalkable, false, nil, true, 1500, 300, now, cfg)
	if len(firstTick) == 0 || len(firstTick) > cfg.MaxMovingPerTick {
		t.Fatalf("firstTick packets = %d, want 1..%d", len(firstTick), cfg.MaxMovingPerTick)
	}
	var startedIDs []uint16
	for _, pkt := range firstTick {
		actor := binary.LittleEndian.Uint16(pkt.Payload[0:2])
		wx := binary.LittleEndian.Uint16(pkt.Payload[2:4])
		wy := binary.LittleEndian.Uint16(pkt.Payload[4:6])
		orig := startSnap[actor]
		if wx != orig[0] || wy != orig[1] {
			t.Fatalf("AI %d jumped on start: emitted (%d,%d), expected current (%d,%d)", actor, wx, wy, orig[0], orig[1])
		}
		startedIDs = append(startedIDs, actor)
	}
	// Advance time with a tiny MaxMovingPerTick=1 to prove already-moving AIs still finish & emit stop frames cleanly.
	cfgOne := cfg
	cfgOne.MaxMovingPerTick = 1
	stopped := make(map[uint16]bool)
	for step := 1; step <= 45; step++ {
		pkts := mgr.TickMovementWithPlayer(39, 0, hendonWalkable, false, nil, true, 1500, 300, now.Add(time.Duration(step)*300*time.Millisecond), cfgOne)
		for _, pkt := range pkts {
			if pkt.Payload[6] == 1 {
				stopped[binary.LittleEndian.Uint16(pkt.Payload[0:2])] = true
			}
		}
	}
	for _, aid := range startedIDs {
		if !stopped[aid] {
			t.Fatalf("moving AI %d was stranded and never emitted stop packet", aid)
		}
	}

	// 4. Heading-aware town party follow: walking left puts teammates to the right (+X).
	follower := pop[0]
	follower.X, follower.Y, follower.Moving, follower.NextMoveAt = 600, 300, false, 0
	mgr.TickPartyFollow(39, 0, hendonWalkable, []uint16{follower.ActorID}, 600, 300, now.Add(20*time.Second), cfg)
	followLeft := mgr.TickPartyFollow(39, 0, hendonWalkable, []uint16{follower.ActorID}, 520, 300, now.Add(21*time.Second), cfg)
	if len(followLeft) == 0 || follower.TargetX <= 520 {
		t.Fatalf("expected party follower to trail behind (+X) when player moves left, got TargetX=%d pkts=%d", follower.TargetX, len(followLeft))
	}

	// 5. Dynamic dungeon ally spawning: always uses SourceIndex=10000 (including empty rooms) and applies BasisLevel floor.
	lowAlly := pop[1]
	lowAlly.Level = 20
	w := &worldSession{}
	st := w.aiState()
	st.townAI = mgr
	st.party = []uint16{lowAlly.ActorID, pop[2].ActorID}
	roomMonsters := []protocol.DungeonMonster{
		{Entity: 100, SourceIndex: 0, Rank: 3, SpawnX: -155},
		{Entity: 101, SourceIndex: 1, Rank: 0, SpawnX: 120},
		{Entity: 102, SourceIndex: 2, Rank: 0, SpawnX: 480},
		{Entity: 103, SourceIndex: 3, Rank: 0, SpawnX: 620},
		{Entity: 104, SourceIndex: 4, Rank: 3, SpawnX: 700},
	}
	spawnedEast := w.appendAIAlliesForRoomWithContext(roomMonsters, -1, 55)
	if len(spawnedEast) != len(roomMonsters)+2 {
		t.Fatalf("spawnedEast len = %d, want %d", len(spawnedEast), len(roomMonsters)+2)
	}
	ally0 := spawnedEast[len(roomMonsters)]
	ally1 := spawnedEast[len(roomMonsters)+1]
	if ally0.SourceIndex != protocol.DynamicAIAllySourceIndex || ally1.SourceIndex != protocol.DynamicAIAllySourceIndex {
		t.Fatalf("ally SourceIndices = [%d, %d], want [%d, %d]", ally0.SourceIndex, ally1.SourceIndex, protocol.DynamicAIAllySourceIndex, protocol.DynamicAIAllySourceIndex)
	}
	if ally0.Level != 55 {
		t.Fatalf("Lv.20 ally scaled level = %d, want basisLevel 55", ally0.Level)
	}
	emptyRoom := w.appendAIAlliesForRoomWithContext(nil, 1, 70)
	if len(emptyRoom) != 2 {
		t.Fatalf("emptyRoom ally count = %d, want 2", len(emptyRoom))
	}
	for i, ally := range emptyRoom {
		if ally.SourceIndex != protocol.DynamicAIAllySourceIndex || ally.Rank != 5 || ally.Team != 0 || !ally.CanPass {
			t.Fatalf("emptyRoom ally %d invalid: %+v", i, ally)
		}
	}
	// Promoting the second AI to leader must keep entity IDs aligned with partyMembersLocked() order.
	w.role.WireID = 77
	st.leaderActor = pop[2].ActorID
	promotedRoom := w.appendAIAlliesForRoomWithContext(nil, 1, 70)
	if len(promotedRoom) != 2 || st.allies[promotedRoom[0].Entity] != pop[2].ActorID || st.allies[promotedRoom[1].Entity] != lowAlly.ActorID {
		t.Fatalf("promoted order mismatch: allies=%v want [%d, %d]", st.allies, pop[2].ActorID, lowAlly.ActorID)
	}
	st.leaderActor = 0
}

func TestPartyTownAreaWarpLeaderAutoRestoreAndPreload(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "party_warp.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	worldCat, err := catalog.LoadWorld(filepath.Join(conf, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	base, err := catalog.LoadDungeons(filepath.Join(conf, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}

	worldSvc := &world.Service{Store: store, Catalog: worldCat}
	var startArea, gateArea catalog.WorldArea
	var startX, startY, gateX, gateY uint16
	for _, a := range worldCat.Areas {
		if len(a.Walkable) == 0 || a.SeriaReturnWarp || a.Town == 90 || a.Town == 10 || a.MinimumLevel > 5 || a.Kind == "[dungeon gate]" {
			continue
		}
		sx := uint16(a.Walkable[0][0] + 10)
		sy := uint16(a.Walkable[0][1] + 10)
		srcPos := storage.WorldPosition{Town: a.Town, Area: a.Area, X: sx, Y: sy}
		if worldSvc.ValidatePosition(50, srcPos) != nil {
			continue
		}
		for _, portal := range a.Portals {
			dest, ok := worldCat.Areas[catalog.AreaKey(portal.Town, portal.Area)]
			if !ok || dest.Kind != "[dungeon gate]" || dest.Worldmap == 0 || dest.SeriaReturnWarp || len(dest.Walkable) == 0 || dest.MinimumLevel > 5 {
				continue
			}
			gx := uint16(dest.Walkable[0][0] + 10)
			gy := uint16(dest.Walkable[0][1] + 10)
			req := protocol.AreaChangeRequest{
				Town: dest.Town, Area: dest.Area, X: gx, Y: gy,
				PreviousTown: a.Town, PreviousArea: uint16(a.Area),
			}
			if _, terr := worldSvc.Transition(50, srcPos, req); terr == nil {
				startArea, gateArea = a, dest
				startX, startY, gateX, gateY = sx, sy, gx, gy
				break
			}
		}
		if gateArea.Town != 0 {
			break
		}
	}
	if gateArea.Town == 0 || startArea.Town == 0 {
		t.Fatalf("missing valid transition pair from non-gate (%+v) to gate (%+v) town area", startArea.Town, gateArea.Town)
	}

	acc, err := store.DevelopmentAccount(ctx, "warp-tester")
	if err != nil {
		t.Fatal(err)
	}
	stJSON, err := inventory.SaveBag(json.RawMessage(`{"level":50}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acc,
		Name:          "WarpLeader",
		ConfigVersion: base.Source.Checksum,
		State:         stJSON,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 105

	w := &worldSession{
		service:     worldSvc,
		account:     acc,
		flags:       [3]byte{0, 1, 1},
		dungeons:    &base,
		professions: charsCat,
		characters:  &character.Service{Store: store, Catalog: charsCat},
		channelCtx:  [2]byte{1, 20},
		gateSet:     defaultGateSet(),
	}
	w.gateSet.MinimalGate = false
	w.setLoginCipherKey(0x6B1E6000)

	if err := w.enter(role, storage.WorldPosition{Town: startArea.Town, Area: startArea.Area, X: startX, Y: startY}); err != nil {
		t.Fatal(err)
	}
	savedStart, err := store.SaveWorld(ctx, acc, role.ID, w.state, storage.WorldPosition{Town: startArea.Town, Area: startArea.Area, X: startX, Y: startY})
	if err != nil {
		t.Fatal(err)
	}
	w.state = savedStart
	pop := w.refreshTownAIForCurrentArea()
	if len(pop) < 2 {
		t.Fatalf("expected >= 2 AI players in start area, got %d", len(pop))
	}
	if _, err := w.handlePartyCreate([]byte{0}); err != nil {
		t.Fatal(err)
	}
	invReq := make([]byte, 7)
	binary.LittleEndian.PutUint16(invReq[0:2], pop[0].ActorID)
	invReq[2] = protocol.PeerReqPartyInvite0
	if _, err := w.handlePeerRequest(invReq); err != nil {
		t.Fatal(err)
	}

	// Promote AI to leader, then change town area via CMD 36 to gateArea.
	if _, err := w.handlePartyPromoteLeader([]byte{1}); err != nil {
		t.Fatal(err)
	}
	changeReq := make([]byte, 21)
	binary.LittleEndian.PutUint32(changeReq[0:4], gateArea.Town)
	binary.LittleEndian.PutUint32(changeReq[4:8], gateArea.Area)
	binary.LittleEndian.PutUint16(changeReq[8:10], gateX)
	binary.LittleEndian.PutUint16(changeReq[10:12], gateY)
	changeReq[12] = 0
	binary.LittleEndian.PutUint32(changeReq[13:17], startArea.Town)
	binary.LittleEndian.PutUint16(changeReq[17:19], uint16(startArea.Area))
	var warpSent []outboundPacket
	err = w.handle(36, changeReq, func(kind byte, id uint16, payload []byte) error {
		warpSent = append(warpSent, outboundPacket{Kind: kind, ID: id, Payload: payload})
		return nil
	}, func(map[string]any) {})
	if err != nil {
		t.Fatalf("CMD 36 handle failed: %v", err)
	}
	noti24Idx, noti11Idx, noti9Idx := -1, -1, -1
	for idx, p := range warpSent {
		if p.Kind == 0 && p.ID == 24 {
			noti24Idx = idx
		} else if p.Kind == 0 && p.ID == protocol.NotiPartyP2PInfo {
			noti11Idx = idx
		} else if p.Kind == 0 && p.ID == 9 {
			noti9Idx = idx
		}
	}
	if noti24Idx < 0 || noti11Idx <= noti24Idx || noti9Idx <= noti11Idx {
		t.Fatalf("CMD 36 must emit NOTI 24 -> NOTI 11 -> NOTI 9, got noti24=%d noti11=%d noti9=%d", noti24Idx, noti11Idx, noti9Idx)
	}

	// Opening dungeon gate automatically restores player leadership before ACK 15 / NOTI 27 and preserves AI party in PartyPreload.
	w.state.Position = storage.WorldPosition{Town: gateArea.Town, Area: gateArea.Area, X: gateX, Y: gateY}
	gatePlan, err := w.dungeonGateAt(make([]byte, 8), time.Now())
	if err != nil {
		t.Fatalf("dungeonGateAt failed: %v", err)
	}
	if w.aiState().leaderActor != 0 {
		t.Fatalf("expected AI leader to auto-reset to player (0), got %d", w.aiState().leaderActor)
	}
	var lastNoti9 []byte
	for _, p := range gatePlan {
		if p.Kind == 0 && p.ID == 9 {
			lastNoti9 = p.Payload
		}
	}
	if len(lastNoti9) < 60 || lastNoti9[51] != 2 || binary.LittleEndian.Uint16(lastNoti9[53:55]) != w.role.WireID {
		t.Fatalf("expected non-minimal gatePlan NOTI 9 to keep 2 members with player slot-0 leader, got len=%d members=%d leader=%d",
			len(lastNoti9), lastNoti9[51], binary.LittleEndian.Uint16(lastNoti9[53:55]))
	}
}

func TestPartyKickLastAIAndSelfLeavePlusSoloBootstrapCleanup(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "party_leave.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	worldCat, err := catalog.LoadWorld(filepath.Join(conf, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	base, err := catalog.LoadDungeons(filepath.Join(conf, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}

	var openArea catalog.WorldArea
	for _, a := range worldCat.Areas {
		if !a.SeriaReturnWarp && a.Town != 90 && a.Town != 10 && len(a.Walkable) > 0 && a.MinimumLevel <= 5 && a.Kind != "[dungeon gate]" {
			openArea = a
			break
		}
	}
	if len(openArea.Walkable) == 0 {
		t.Fatal("missing open area in world catalog")
	}

	acc, err := store.DevelopmentAccount(ctx, "leave-tester")
	if err != nil {
		t.Fatal(err)
	}
	stJSON, err := inventory.SaveBag(json.RawMessage(`{"level":50}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acc,
		Name:          "LeaveHero",
		ConfigVersion: base.Source.Checksum,
		State:         stJSON,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	worldSvc := &world.Service{Store: store, Catalog: worldCat}
	w := &worldSession{
		service:            worldSvc,
		account:            acc,
		flags:              [3]byte{0, 1, 1},
		dungeons:           &base,
		professions:        charsCat,
		characters:         &character.Service{Store: store, Catalog: charsCat},
		soloPartyBootstrap: true,
		channelCtx:         [2]byte{1, 10},
	}
	pos := storage.WorldPosition{Town: openArea.Town, Area: openArea.Area, X: uint16(openArea.Walkable[0][0] + 10), Y: uint16(openArea.Walkable[0][1] + 10)}
	if err := w.enter(role, pos); err != nil {
		t.Fatal(err)
	}
	saved, err := store.SaveWorld(ctx, acc, role.ID, w.state, pos)
	if err != nil {
		t.Fatal(err)
	}
	w.state = saved

	pop := w.refreshTownAIForCurrentArea()
	if len(pop) < 1 {
		t.Fatal("expected at least 1 AI player")
	}

	// 1. Invite 1 AI, then kick them via CMD 14 (reproducing live events.jsonl L1770).
	inv := make([]byte, 7)
	binary.LittleEndian.PutUint16(inv[0:2], pop[0].ActorID)
	inv[2] = protocol.PeerReqPartyInvite0
	if _, err := w.handlePeerRequest(inv); err != nil {
		t.Fatal(err)
	}
	if _, err := w.handlePartyKick([]byte{1}); err != nil {
		t.Fatal(err)
	}
	if !w.hasTownParty() || w.hasAIParty() {
		t.Fatalf("expected 1-person town party remaining after kicking last AI (inParty=%v hasAI=%v)", w.hasTownParty(), w.hasAIParty())
	}

	// 2. Click Leave Party (CMD 13 with 8 zero bytes): must emit ACK 13 + 11-byte NOTI 9 (updateType=3), NOT NOTI 10.
	leavePlan, err := w.handlePartyLeaveOrKick(make([]byte, 8))
	if err != nil {
		t.Fatal(err)
	}
	if len(leavePlan) != 2 || leavePlan[0].ID != 13 || leavePlan[1].Kind != 0 || leavePlan[1].ID != 9 ||
		len(leavePlan[1].Payload) != 11 || leavePlan[1].Payload[9] != 3 ||
		leavePlan[1].Payload[6] != 1 || leavePlan[1].Payload[7] != 10 {
		t.Fatalf("unexpected leavePlan: %+v", leavePlan)
	}
	for _, p := range leavePlan {
		if p.Kind == 0 && p.ID == 10 {
			t.Fatalf("CMD 13 self-leave must NOT send NOTI 10 (triggers '你被开除党籍了' modal)")
		}
	}
	if w.hasTownParty() || w.hasAIParty() {
		t.Fatal("expected party cleared after CMD 13 self leave")
	}

	// 3. Leaving a dungeon while solo with soloPartyBootstrap=true must disband the bootstrap party on return to town.
	w.soloPartyReady = true
	dunLeave, err := w.leaveDungeon()
	if err != nil {
		t.Fatal(err)
	}
	sawSoloDisband := false
	for _, p := range dunLeave {
		if p.Kind == 0 && p.ID == 9 && len(p.Payload) == 11 && p.Payload[9] == 3 {
			sawSoloDisband = true
		}
	}
	if !sawSoloDisband {
		t.Fatalf("expected solo_party_disbanded NOTI 9 (updateType=3) on leaveDungeon when not in town party: %+v", dunLeave)
	}
}

func TestAIPartyScenarioGateAndNextDungeonPersistence(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "ai_next_dgn.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}

	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	worldCat, err := catalog.LoadWorld(filepath.Join(conf, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	base, err := catalog.LoadDungeons(filepath.Join(conf, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}

	worldSvc := &world.Service{Store: store, Catalog: worldCat}
	var areaKeys []string
	for k := range worldCat.Areas {
		areaKeys = append(areaKeys, k)
	}
	slices.Sort(areaKeys)
	var gateArea catalog.WorldArea
	var eligibleDgnID uint32
	for _, k := range areaKeys {
		a := worldCat.Areas[k]
		if a.Kind != "[dungeon gate]" || len(a.Walkable) == 0 || a.MinimumLevel > 50 {
			continue
		}
		candPos := storage.WorldPosition{
			Town: a.Town,
			Area: a.Area,
			X:    uint16(a.Walkable[0][0] + 10),
			Y:    uint16(a.Walkable[0][1] + 10),
		}
		if worldSvc.ValidatePosition(50, candPos, world.QuestAccess{}) != nil {
			continue
		}
		for _, n := range base.Gates[a.Worldmap] {
			if def, ok := base.Dungeons[n.Dungeon]; ok && def.MinimumLevel <= 50 && n.Allows(map[uint16]string{}) {
				gateArea = a
				eligibleDgnID = n.Dungeon
				break
			}
		}
		if eligibleDgnID != 0 {
			break
		}
	}
	if eligibleDgnID == 0 {
		t.Fatal("failed to find a valid town gate area with an unconditionally eligible dungeon")
	}

	acc, err := store.DevelopmentAccount(ctx, "ai-next-dgn-tester")
	if err != nil {
		t.Fatal(err)
	}
	stJSON, err := inventory.SaveBag(json.RawMessage(`{"level":50}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acc,
		Name:          "NextDungeonHero",
		ConfigVersion: base.Source.Checksum,
		State:         stJSON,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	w := &worldSession{
		service:     worldSvc,
		account:     acc,
		flags:       [3]byte{0, 1, 1},
		dungeons:    &base,
		professions: charsCat,
		characters:  &character.Service{Store: store, Catalog: charsCat},
		channelCtx:  [2]byte{1, 20},
		gateSet:     defaultGateSet(),
	}
	w.gateSet.MinimalGate = false
	w.setLoginCipherKey(0x6B1E6000)

	pos := storage.WorldPosition{
		Town: gateArea.Town,
		Area: gateArea.Area,
		X:    uint16(gateArea.Walkable[0][0] + 10),
		Y:    uint16(gateArea.Walkable[0][1] + 10),
	}
	if err := w.enter(role, pos); err != nil {
		t.Fatal(err)
	}
	saved, err := store.SaveWorld(ctx, acc, role.ID, w.state, pos)
	if err != nil {
		t.Fatal(err)
	}
	w.state = saved
	pop := w.refreshTownAIForCurrentArea()
	if len(pop) < 1 {
		t.Fatal("expected at least 1 AI player at gate area")
	}

	inv := make([]byte, 7)
	binary.LittleEndian.PutUint16(inv[0:2], pop[0].ActorID)
	inv[2] = protocol.PeerReqPartyInvite0
	if _, err := w.handlePeerRequest(inv); err != nil {
		t.Fatal(err)
	}

	// 1. Non-zero eligible gate dungeon CMD 15 must succeed and preserve AI party NOTI 9 + NOTI 11 + NOTI 27.
	gateReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(gateReq[0:4], eligibleDgnID)
	gatePlan, err := w.dungeonGateAt(gateReq, time.Now())
	if err != nil {
		t.Fatalf("CMD 15 for eligible gate dungeon %d failed: %v", eligibleDgnID, err)
	}
	var sawNoti9, sawNoti11, sawNoti27 bool
	for _, p := range gatePlan {
		if p.Kind == 0 && p.ID == 9 && len(p.Payload) >= 60 && p.Payload[51] == 2 {
			sawNoti9 = true
		}
		if p.Kind == 0 && p.ID == protocol.NotiPartyP2PInfo {
			sawNoti11 = true
		}
		if p.Kind == 0 && p.ID == 27 {
			sawNoti27 = true
		}
	}
	if !sawNoti9 || !sawNoti11 || !sawNoti27 {
		t.Fatalf("expected NOTI 9 (2 members), NOTI 11, and NOTI 27 on non-zero CMD 15 gate, got 9=%v 11=%v 27=%v", sawNoti9, sawNoti11, sawNoti27)
	}

	// 2. Non-zero ineligible, non-tutorial dungeon ID must still be rejected.
	badReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(badReq[0:4], 999999)
	if _, err := w.dungeonGateAt(badReq, time.Now()); err == nil {
		t.Fatal("expected CMD 15 for ineligible non-tutorial dungeon 999999 to be rejected")
	}

	// 3. Entering dungeon spawns dynamic AI ally (SourceIndex=10000, Entity=40001) in NOTI 29.
	selReq := make([]byte, 32)
	binary.LittleEndian.PutUint32(selReq[0:4], eligibleDgnID)
	binary.LittleEndian.PutUint16(selReq[9:11], 65535)
	s1, p1, err := w.selectDungeon(selReq)
	if err != nil {
		t.Fatalf("first selectDungeon(%d) failed: %v", eligibleDgnID, err)
	}
	hasAllyInStartMap := func(pkts []outboundPacket) bool {
		for _, p := range pkts {
			if p.Kind == 0 && p.ID == 29 {
				// DynamicAIAllySourceIndex = 10000 = 0x10 0x27 0x00 0x00, Entity 40001 = 0x41 0x9c
				pat := []byte{0x10, 0x27, 0x00, 0x00, 0x41, 0x9c}
				for i := 0; i+len(pat) <= len(p.Payload); i++ {
					if slices.Equal(p.Payload[i:i+len(pat)], pat) {
						return true
					}
				}
			}
		}
		return false
	}
	if !hasAllyInStartMap(p1) {
		t.Fatalf("expected AI ally (SourceIndex=10000, Entity=40001) in first dungeon NOTI 29")
	}

	// 4. Retry (Option 0) and Select Another (Option 1) mirror card_flow.go and preserve AI allies into the next dungeon.
	w.activeDungeon = s1
	wRetry := *w
	wRetry.activeDungeon = nil
	wRetry.activeDungeonCatalog = nil
	s2, p2, err := wRetry.selectDungeon(selReq)
	if err != nil {
		t.Fatalf("retry selectDungeon(%d) failed: %v", eligibleDgnID, err)
	}
	if !hasAllyInStartMap(p2) {
		t.Fatalf("expected AI ally (SourceIndex=10000, Entity=40001) in retry dungeon NOTI 29")
	}
	if !wRetry.hasAIParty() || s2 == nil {
		t.Fatal("expected AI party to remain active across dungeon retry")
	}
	wNext := *w
	wNext.activeDungeon = nil
	wNext.activeDungeonCatalog = nil
	nextGatePlan, err := wNext.dungeonGateAt(gateReq, time.Now())
	if err != nil {
		t.Fatalf("select-another CMD 15(%d) failed: %v", eligibleDgnID, err)
	}
	var sawNextNoti9 bool
	for _, p := range nextGatePlan {
		if p.Kind == 0 && p.ID == 9 && len(p.Payload) >= 60 && p.Payload[51] == 2 {
			sawNextNoti9 = true
		}
	}
	if !sawNextNoti9 {
		t.Fatal("expected select-another gate plan NOTI 9 to retain 2-member AI party")
	}
}
