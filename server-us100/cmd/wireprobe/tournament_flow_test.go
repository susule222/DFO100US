package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
)

func buildTournamentSelectPayload(dungeonID uint32, difficulty byte) []byte {
	p := make([]byte, 32)
	binary.LittleEndian.PutUint32(p[0:4], dungeonID)
	p[4] = difficulty
	binary.LittleEndian.PutUint16(p[9:11], 0xffff)
	return p
}

func buildTournamentDeathPayload(entity uint32, killer uint16) []byte {
	p := make([]byte, 64)
	binary.LittleEndian.PutUint32(p[0:4], entity)
	binary.LittleEndian.PutUint16(p[4:6], killer)
	return p
}

func buildTournamentGatePayload(dungeonID uint32) []byte {
	p := make([]byte, 8)
	binary.LittleEndian.PutUint32(p[0:4], dungeonID)
	return p
}

func makeTestTournamentCatalog(checksum string, dungeonID, mapID uint32, kind string, pairs [][2]int32) catalog.DungeonCatalog {
	cells := []pvf.Token{
		{Type: 3, Text: "[tournament enemies]"},
		{Type: 0, Value: 1},
		{Type: 6, Text: kind},
	}
	for _, pair := range pairs {
		cells = append(cells,
			pvf.Token{Type: 0, Value: pair[0]},
			pvf.Token{Type: 0, Value: pair[1]},
		)
	}
	cells = append(cells, pvf.Token{Type: 3, Text: "[/tournament enemies]"})
	return catalog.DungeonCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: checksum},
		Dungeons: map[uint32]catalog.DungeonDefinition{
			dungeonID: {
				ID:         dungeonID,
				BasisLevel: 86,
				Tournament: true,
				Mazes: []catalog.DungeonMaze{{
					Index: 0,
					Size:  [2]byte{1, 1},
					Start: [2]byte{0, 0},
					Boss:  [2]byte{0, 0},
					Rooms: []catalog.DungeonRoom{{X: 0, Y: 0, Map: mapID, Boss: true}},
				}},
			},
		},
		Maps: map[uint32]catalog.ScriptRecord{
			mapID: {Cells: cells},
		},
	}
}

func TestTournamentFlowFullLifecycleAndAwakeningQuest(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join("..", "..", "configs", "us100")

	wc, err := catalog.LoadWorld(filepath.Join(dir, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	dc, err := catalog.LoadDungeons(filepath.Join(dir, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(dir, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := loot.Parse(lootCat)
	if err != nil {
		t.Fatal(err)
	}
	dropRules, err := loot.LoadRules(filepath.Join(dir, "rules.drop.json"))
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(dir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(filepath.Join(dir, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}

	// Build a minimal quest catalog with Q5163 ([clear map] 95265) and Q5165 ([clear map] 95266)
	// or load the real catalog if it contains them.
	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := qc.Quests[5163]; !ok {
		t.Fatal("expected Q5163 in us100 quests.generated.json")
	}

	// Find a dungeon gate area in world catalog (prefer Town 11 Area 2 = shonan_tournament.map)
	var gatePos storage.WorldPosition
	pickPos := func(a catalog.WorldArea) storage.WorldPosition {
		if len(a.Walkable) > 0 {
			r := a.Walkable[0]
			return storage.WorldPosition{
				Town: a.Town,
				Area: a.Area,
				X:    uint16(r[0] + r[2]/2),
				Y:    uint16(r[1] + r[3]/2),
			}
		}
		return storage.WorldPosition{Town: a.Town, Area: a.Area, X: 100, Y: 100}
	}
	if a, ok := wc.Areas[catalog.AreaKey(11, 2)]; ok && a.Kind == "[dungeon gate]" {
		gatePos = pickPos(a)
	} else {
		for _, a := range wc.Areas {
			if a.Kind == "[dungeon gate]" && len(a.Walkable) > 0 {
				gatePos = pickPos(a)
				break
			}
		}
	}

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "tournament.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	accID, err := store.DevelopmentAccount(ctx, "tournament_tester")
	if err != nil {
		t.Fatal(err)
	}
	rawState, err := inventory.SaveBag(json.RawMessage(`{"level":86}`), inventory.Bag{Version: "ordinary-bag-v1", Gold: 10000})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "Blade86",
		Profession:    0,
		ConfigVersion: dc.Source.Checksum,
		State:         rawState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	// Complete Q3616 prerequisite for Town 11 Area 2 (shonan_tournament.map)
	if _, err := store.AcceptQuest(ctx, accID, role.ID, 3616, wc.Source.Checksum, 1, 200, nil, 1, quest.SingleClearMap); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompleteQuestObjective(ctx, accID, role.ID, 3616, wc.Source.Checksum, quest.SingleClearMap); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitQuestReward(ctx, accID, role.ID, 3616, wc.Source.Checksum, quest.SingleClearMap, "test-prereq", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
		return c.State, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	// Insert accepted Q5163 (2nd Awakening step 3: [clear map] 95265)
	if _, err := store.AcceptQuest(ctx, accID, role.ID, 5163, dc.Source.Checksum, 1, 200, nil, 1, quest.SingleClearMap); err != nil {
		t.Fatal(err)
	}

	// Build tournament catalog overlay containing D123 (95265), D124 (95266), and D122 (17102)
	pairs := [][2]int32{
		{56048, 900}, {56047, 300}, {56461, 900}, {56043, 900},
		{59022, 600}, {56463, 600}, {59024, 300}, {56046, 300},
		{59021, 900}, {59020, 600}, {56458, 600}, {56041, 300},
		{56040, 300}, {56465, 300}, {59027, 300},
	}
	tCat := makeTestTournamentCatalog(dc.Source.Checksum, 123, 95265, "[monster]", pairs)
	tCat.Gates = map[uint32][]catalog.GateNode{
		0: {{Dungeon: 123}},
	}
	// Copy real D123/D124/D122 via PVF resolver if present on this machine to double-check ParseDungeon sets Tournament=true
	if pvfRes := newPVFDungeonResolver("", filepath.Join("..", "..", "..", "runtime")); pvfRes != nil {
		if overlay, err := pvfRes.ResolveForSelection(dc.Source, dc.Gates, 123, map[uint16]bool{5163: true}); err == nil {
			if d123, ok := overlay.Dungeons[123]; !ok || !d123.Tournament {
				t.Fatalf("expected real PVF dungeon 123 to have Tournament=true, got %+v", d123)
			}
			if pool, _ := dungeon.ParseTournamentEnemies(overlay.Maps[95265]); len(pool) < 15 {
				t.Fatalf("expected real PVF map 95265 to have >= 15 tournament enemies, got %d", len(pool))
			}
			tCat = *overlay
			if tCat.Gates == nil {
				tCat.Gates = map[uint32][]catalog.GateNode{}
			}
		}
		if overlay124, err := pvfRes.ResolveForSelection(dc.Source, dc.Gates, 124, nil); err == nil {
			if d124, ok := overlay124.Dungeons[124]; !ok || !d124.Tournament {
				t.Fatalf("expected real PVF dungeon 124 to have Tournament=true, got %+v", d124)
			}
			if pool, _ := dungeon.ParseTournamentEnemies(overlay124.Maps[95266]); len(pool) < 15 {
				t.Fatalf("expected real PVF map 95266 to have >= 15 tournament enemies, got %d", len(pool))
			}
		}
		if overlay122, err := pvfRes.ResolveForSelection(dc.Source, dc.Gates, 122, nil); err == nil {
			if d122, ok := overlay122.Dungeons[122]; !ok || !d122.Tournament {
				t.Fatalf("expected real PVF dungeon 122 to have Tournament=true, got %+v", d122)
			}
			if pool, _ := dungeon.ParseTournamentEnemies(overlay122.Maps[17102]); len(pool) < 15 {
				t.Fatalf("expected real PVF map 17102 to have >= 15 tournament enemies, got %d", len(pool))
			}
		}
	}

	// Ensure gate allows D123 at the test gate worldmap
	ws := &worldSession{
		service:    &world.Service{Catalog: wc, Store: store},
		account:    accID,
		role:       role,
		level:      86,
		state:      storage.WorldState{Position: gatePos},
		dungeons:   &tCat,
		characters: &character.Service{Store: store},
		quests:     &quest.Service{Catalog: qc, Store: store},
		loot: &loot.Service{
			Store:     store,
			Catalog:   lootCat,
			Tables:    tables,
			Rules:     dropRules,
			Equipment: eqCat,
			BagRules:  bagRules,
		},
	}
	wm := ws.gateWorldmap()
	if tCat.Gates == nil {
		tCat.Gates = map[uint32][]catalog.GateNode{}
	}
	tCat.Gates[wm] = append(tCat.Gates[wm], catalog.GateNode{Dungeon: 123})

	// 1. selectDungeon must emit ACK 16, NOTI 372, NOTI 373 — and NOT NOTI 28 / NOTI 29
	sess, plan, err := ws.selectDungeon(buildTournamentSelectPayload(123, 2))
	if err != nil {
		t.Fatalf("selectDungeon(123) failed: %v", err)
	}
	ws.activeDungeon = sess
	var gotAck16, got372, got373, got28, got29 bool
	for _, pkt := range plan {
		switch pkt.ID {
		case 16:
			if pkt.Kind == 1 {
				gotAck16 = true
			}
		case protocol.NotiTournamentInfo:
			got372 = true
			if len(pkt.Payload) != 260 {
				t.Fatalf("NOTI 372 payload len = %d want 260", len(pkt.Payload))
			}
		case protocol.NotiTournamentMapInfo:
			got373 = true
			if len(pkt.Payload) != 15 {
				t.Fatalf("NOTI 373 payload len = %d want 15", len(pkt.Payload))
			}
			if binary.LittleEndian.Uint32(pkt.Payload[8:12]) != 95265 {
				t.Fatalf("NOTI 373 map = %d want 95265", binary.LittleEndian.Uint32(pkt.Payload[8:12]))
			}
			if pkt.Payload[12] != 0 {
				t.Fatalf("NOTI 373 monsterCount = %d want 0", pkt.Payload[12])
			}
		case 28:
			if pkt.Kind == 0 {
				got28 = true
			}
		case 29:
			if pkt.Kind == 0 {
				got29 = true
			}
		}
	}
	if !gotAck16 || !got372 || !got373 || got28 || got29 {
		t.Fatalf("selectDungeon packets mismatch: ack16=%v 372=%v 373=%v 28=%v 29=%v", gotAck16, got372, got373, got28, got29)
	}
	seenRounds := map[uint32]bool{}
	for _, r := range sess.TournamentRounds {
		seenRounds[r.Template] = true
	}
	if len(seenRounds) != 4 {
		t.Fatalf("expected 4 distinct round opponents in D123, got %+v", sess.TournamentRounds)
	}

	// 2. finishDungeonLoading (CMD 37) must NOT complete the dungeon prematurely
	loadPlan, err := ws.finishDungeonLoading(make([]byte, 16))
	if err != nil {
		t.Fatalf("finishDungeonLoading failed: %v", err)
	}
	if ws.activeDungeon.Completed() {
		t.Fatal("tournament completed on CMD 37")
	}
	for _, pkt := range loadPlan {
		if pkt.ID == protocol.NotiTournamentClearReward || pkt.ID == 31 {
			t.Fatalf("unexpected clear packet on CMD 37: %s (%d)", pkt.Name, pkt.ID)
		}
	}

	// 3. Killing rounds 0..2 (entities 4096..4098) returns ACK 39 + NOTI 38, no NOTI 374 yet
	for r := 0; r < 3; r++ {
		dPlan, err := ws.monsterDeath(buildTournamentDeathPayload(uint32(4096+r), role.WireID))
		if err != nil {
			t.Fatalf("round %d monsterDeath failed: %v", r, err)
		}
		var ack39, noti38 bool
		for _, pkt := range dPlan {
			if pkt.Kind == 1 && pkt.ID == 39 {
				ack39 = true
			}
			if pkt.Kind == 0 && pkt.ID == 38 {
				noti38 = true
			}
			if pkt.ID == protocol.NotiTournamentClearReward || pkt.ID == 31 {
				t.Fatalf("unexpected clear packet after round %d: %s (%d)", r, pkt.Name, pkt.ID)
			}
		}
		if !ack39 || !noti38 {
			t.Fatalf("round %d missing ack39/noti38: %+v", r, dPlan)
		}
	}

	// 4. Killing final round 3 (entity 4099) completes tournament, settles Q5163, emits NOTI 374 (NOT NOTI 31)
	finalPlan, err := ws.monsterDeath(buildTournamentDeathPayload(4099, role.WireID))
	if err != nil {
		t.Fatalf("final round monsterDeath failed: %v", err)
	}
	if !ws.activeDungeon.Completed() {
		t.Fatal("tournament did not complete after final round")
	}
	var got374, got31, got291 bool
	for _, pkt := range finalPlan {
		if pkt.Kind == 0 && pkt.ID == protocol.NotiTournamentClearReward {
			got374 = true
			if len(pkt.Payload) != 88 || pkt.Payload[0] != protocol.TournamentRankWin ||
				binary.LittleEndian.Uint32(pkt.Payload[1:5]) == 0 ||
				pkt.Payload[5] != 0 || pkt.Payload[6] != 4 || pkt.Payload[47] != 4 {
				t.Fatalf("NOTI 374 layout mismatch: len=%d payload=%x", len(pkt.Payload), pkt.Payload)
			}
		}
		if pkt.Kind == 0 && pkt.ID == 31 {
			got31 = true
		}
		if pkt.Kind == 0 && pkt.ID == 291 {
			got291 = true
		}
	}
	if !got374 || got31 {
		t.Fatalf("final round packets mismatch: got374=%v got31=%v", got374, got31)
	}
	// Verify Q5163 map-clear progress settled in storage
	qs, err := store.Quests(ctx, accID, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got291 {
		t.Fatal("expected NOTI 291 (map_clear_quest_triggers) for Q5163 after tournament clear")
	}
	found5163 := false
	for _, q := range qs {
		if q.ID == 5163 {
			found5163 = true
			if q.Progress != 0 {
				t.Fatalf("expected Q5163 progress 0 after clearing map 95265, got %d", q.Progress)
			}
		}
	}
	if !found5163 {
		t.Fatal("Q5163 record missing after tournament clear")
	}

	// 5. CMD 449 reward select state ACK
	stPlan, err := ws.tournamentRewardSelectState(make([]byte, 8))
	if err != nil {
		t.Fatalf("tournamentRewardSelectState failed: %v", err)
	}
	if len(stPlan) != 1 || stPlan[0].Kind != 1 || stPlan[0].ID != protocol.CmdTournamentRewardSelectState || len(stPlan[0].Payload) != 9 {
		t.Fatalf("unexpected ACK 449: %+v", stPlan)
	}

	// 6. CMD 450 normal card pick (index 1) and special card pick (index 2)
	nPlan, err := ws.tournamentRewardSelect([]byte{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	if err != nil {
		t.Fatalf("normal card select failed: %v", err)
	}
	var gotAck450, gotInv14 bool
	for _, pkt := range nPlan {
		if pkt.Kind == 1 && pkt.ID == protocol.CmdTournamentRewardSelect {
			gotAck450 = true
			want := []byte{1, 4, 0xFF, 0, 0xFF, 0xFF, 4, 0xFF, 0xFF, 0xFF, 0xFF}
			if string(pkt.Payload) != string(want) {
				t.Fatalf("normal ACK 450 = %x want %x", pkt.Payload, want)
			}
		}
		if pkt.Kind == 0 && pkt.ID == 14 {
			gotInv14 = true
		}
	}
	if !gotAck450 || !gotInv14 {
		t.Fatalf("normal reward pick missing ack450=%v inv14=%v", gotAck450, gotInv14)
	}

	spPlan, err := ws.tournamentRewardSelect([]byte{1, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	if err != nil {
		t.Fatalf("special card select failed: %v", err)
	}
	if spPlan[0].Kind != 1 || spPlan[0].ID != protocol.CmdTournamentRewardSelect {
		t.Fatalf("unexpected special ACK 450: %+v", spPlan[0])
	}
	wantSp := []byte{1, 4, 0xFF, 0, 0xFF, 0xFF, 4, 0xFF, 0xFF, 0, 0xFF}
	if string(spPlan[0].Payload) != string(wantSp) {
		t.Fatalf("special ACK 450 = %x want %x", spPlan[0].Payload, wantSp)
	}

	// 7. Post-tournament CMD 15 (exit/select another dungeon with 0, and retry with 123)
	if _, err := ws.dungeonGate(buildTournamentGatePayload(0)); err != nil {
		t.Fatalf("post-tournament CMD 15 (0) failed: %v", err)
	}
	if ws.activeDungeon != nil || ws.tournamentReward != nil {
		t.Fatal("post-tournament CMD 15 (0) did not clear tournament state")
	}
	// Retry flow
	ws.activeDungeon = sess
	if _, err := ws.dungeonGate(buildTournamentGatePayload(123)); err != nil {
		t.Fatalf("post-tournament CMD 15 (123 retry) failed: %v", err)
	}
	if ws.activeDungeon != nil {
		t.Fatal("post-tournament CMD 15 (123) did not clear tournament state")
	}
}

func TestTournamentSettlementExitOptions(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join("..", "..", "configs", "us100")

	wc, err := catalog.LoadWorld(filepath.Join(dir, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	dc, err := catalog.LoadDungeons(filepath.Join(dir, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(dir, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := loot.Parse(lootCat)
	if err != nil {
		t.Fatal(err)
	}
	dropRules, err := loot.LoadRules(filepath.Join(dir, "rules.drop.json"))
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(dir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(filepath.Join(dir, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}

	var gatePos storage.WorldPosition
	pickPos := func(a catalog.WorldArea) storage.WorldPosition {
		if len(a.Walkable) > 0 {
			r := a.Walkable[0]
			return storage.WorldPosition{
				Town: a.Town,
				Area: a.Area,
				X:    uint16(r[0] + r[2]/2),
				Y:    uint16(r[1] + r[3]/2),
			}
		}
		return storage.WorldPosition{Town: a.Town, Area: a.Area, X: 100, Y: 100}
	}
	if a, ok := wc.Areas[catalog.AreaKey(11, 2)]; ok && a.Kind == "[dungeon gate]" {
		gatePos = pickPos(a)
	} else {
		for _, a := range wc.Areas {
			if a.Kind == "[dungeon gate]" && len(a.Walkable) > 0 {
				gatePos = pickPos(a)
				break
			}
		}
	}

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "tournament_exit.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := store.DevelopmentAccount(ctx, "tournament_exit_tester")
	if err != nil {
		t.Fatal(err)
	}
	rawState, err := inventory.SaveBag(json.RawMessage(`{"level":86}`), inventory.Bag{Version: "ordinary-bag-v1", Gold: 10000})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "ExitBlade",
		Profession:    0,
		ConfigVersion: dc.Source.Checksum,
		State:         rawState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	// Complete Q3616 prerequisite for Town 11 Area 2.
	if _, err := store.AcceptQuest(ctx, accID, role.ID, 3616, wc.Source.Checksum, 1, 200, nil, 1, quest.SingleClearMap); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompleteQuestObjective(ctx, accID, role.ID, 3616, wc.Source.Checksum, quest.SingleClearMap); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitQuestReward(ctx, accID, role.ID, 3616, wc.Source.Checksum, quest.SingleClearMap, "test-prereq", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
		return c.State, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}

	pairs := [][2]int32{
		{56048, 900}, {56047, 300}, {56461, 900}, {56043, 900},
		{59022, 600}, {56463, 600}, {59024, 300}, {56046, 300},
		{59021, 900}, {59020, 600}, {56458, 600}, {56041, 300},
		{56040, 300}, {56465, 300}, {59027, 300},
	}
	tCat := makeTestTournamentCatalog(dc.Source.Checksum, 123, 95265, "[monster]", pairs)
	ws := &worldSession{
		service:    &world.Service{Catalog: wc, Store: store},
		account:    accID,
		role:       role,
		level:      86,
		state:      storage.WorldState{Position: gatePos},
		dungeons:   &tCat,
		characters: &character.Service{Store: store},
		quests:     &quest.Service{Catalog: qc, Store: store},
		loot: &loot.Service{
			Store:     store,
			Catalog:   lootCat,
			Tables:    tables,
			Rules:     dropRules,
			Equipment: eqCat,
			BagRules:  bagRules,
		},
		gateSet: gateSetOptions{
			MinimalGate:    true,
			ReferenceOrder: true,
			GateAck:        true,
			EnterSelect:    true,
			PartyPreload:   true,
		},
	}
	wm := ws.gateWorldmap()
	tCat.Gates = map[uint32][]catalog.GateNode{wm: {{Dungeon: 123, Quest: -1}}}

	enterAndComplete := func(diff byte) {
		ws.activeDungeon = nil
		ws.completionSent = false
		ws.resultSent = false
		ws.tournamentReward = nil
		sess, _, err := ws.selectDungeon(buildTournamentSelectPayload(123, diff))
		if err != nil {
			t.Fatalf("selectDungeon failed: %v", err)
		}
		ws.activeDungeon = sess
		if _, err := ws.finishDungeonLoading(make([]byte, 16)); err != nil {
			t.Fatalf("finishDungeonLoading failed: %v", err)
		}
	}
	finishAllRounds := func() {
		for r := 0; r < 4; r++ {
			if _, err := ws.monsterDeath(buildTournamentDeathPayload(uint32(4096+r), role.WireID)); err != nil {
				t.Fatalf("round %d monsterDeath failed: %v", r, err)
			}
		}
		if !ws.activeDungeon.Completed() {
			t.Fatal("expected tournament completed")
		}
	}
	cmd72 := func(state, opt byte) []byte {
		p := make([]byte, 16)
		p[0] = state
		p[1] = opt
		p[2] = 1
		return p
	}

	// 1. CMD 72 before completion must be refused.
	enterAndComplete(2)
	if _, _, err := ws.settlementExit(cmd72(1, 2)); err == nil {
		t.Fatal("expected CMD 72 before tournament completion to fail")
	}

	// Finish all 4 rounds so NOTI 374 populates ws.tournamentReward.
	finishAllRounds()

	// 2. State=2 (focus cursor highlight) returns settlement_focus_ack.
	pending, focusPlan, err := ws.settlementExit(cmd72(2, 2))
	if err != nil || pending != nil || len(focusPlan) != 1 || focusPlan[0].Name != "settlement_focus_ack" || focusPlan[0].Kind != 1 || focusPlan[0].ID != 72 {
		t.Fatalf("CMD 72 State=2 unexpected: pending=%v plan=%+v err=%v", pending, focusPlan, err)
	}

	// 3. Option=2 (返回城镇 F12) AFTER CMD 450 returns ACK 72 + NOTI 3/23/24 with no duplicate grant.
	if _, err := ws.tournamentRewardSelect([]byte{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}); err != nil {
		t.Fatalf("CMD 450 normal pick failed: %v", err)
	}
	pending, townPlan, err := ws.settlementExit(cmd72(1, 2))
	if err != nil || pending != nil {
		t.Fatalf("CMD 72 Option=2 after pick failed: pending=%v err=%v", pending, err)
	}
	var gotAck72, gotNoti3, gotNoti23, gotNoti24, gotInv14 bool
	for _, p := range townPlan {
		switch {
		case p.Name == "settlement_exit_ack" && p.Kind == 1 && p.ID == 72:
			gotAck72 = true
		case p.Kind == 0 && p.ID == 3:
			gotNoti3 = true
		case p.Kind == 0 && p.ID == 23:
			gotNoti23 = true
		case p.Kind == 0 && p.ID == 24:
			gotNoti24 = true
		case p.Kind == 0 && p.ID == 14:
			gotInv14 = true
		}
	}
	if !gotAck72 || !gotNoti3 || !gotNoti23 || !gotNoti24 || gotInv14 {
		t.Fatalf("Option=2 after pick mismatch: ack72=%v noti3=%v noti23=%v noti24=%v inv14=%v", gotAck72, gotNoti3, gotNoti23, gotNoti24, gotInv14)
	}

	// 4. Option=2 (返回城镇 F12) BEFORE CMD 450 auto-grants normal card 0 (NOTI 14) before ACK 72 + town return.
	enterAndComplete(2)
	finishAllRounds()
	trBefore := ws.tournamentReward
	pending, autoPlan, err := ws.settlementExit(cmd72(1, 2))
	if err != nil || pending != nil {
		t.Fatalf("CMD 72 Option=2 before pick failed: pending=%v err=%v", pending, err)
	}
	invIdx, ackIdx := -1, -1
	for i, p := range autoPlan {
		if p.Kind == 0 && p.ID == 14 && invIdx < 0 {
			invIdx = i
		}
		if p.Name == "settlement_exit_ack" && p.Kind == 1 && p.ID == 72 && ackIdx < 0 {
			ackIdx = i
		}
	}
	if invIdx < 0 || ackIdx <= invIdx {
		t.Fatalf("expected NOTI 14 auto-grant before settlement_exit_ack, got invIdx=%d ackIdx=%d", invIdx, ackIdx)
	}
	if trBefore == nil || !trBefore.normalDone || trBefore.normalPicked[0] != 0 {
		t.Fatalf("expected normal card 0 marked picked, got %+v", trBefore)
	}
	if ws.tournamentReward != nil {
		t.Fatalf("expected leaveDungeon to clear ws.tournamentReward, got %+v", ws.tournamentReward)
	}

	// 5. Option=0 (再次挑战 F10) returns new pending session with preserved Difficulty + ACK 16 + NOTI 372 + NOTI 373.
	pending, retryPlan, err := ws.settlementExit(cmd72(1, 0))
	if err != nil || pending == nil {
		t.Fatalf("CMD 72 Option=0 retry failed: pending=%v err=%v", pending, err)
	}
	if pending.Definition.ID != 123 || pending.Difficulty != 2 {
		t.Fatalf("retry session mismatch: id=%d diff=%d want 123/2", pending.Definition.ID, pending.Difficulty)
	}
	var rAck72, rAck16, r372, r373 bool
	for _, p := range retryPlan {
		switch {
		case p.Name == "settlement_exit_ack" && p.Kind == 1 && p.ID == 72:
			rAck72 = true
		case p.Kind == 1 && p.ID == 16:
			rAck16 = true
		case p.Kind == 0 && p.ID == protocol.NotiTournamentInfo:
			r372 = true
		case p.Kind == 0 && p.ID == protocol.NotiTournamentMapInfo:
			r373 = true
		}
	}
	if !rAck72 || !rAck16 || !r372 || !r373 {
		t.Fatalf("Option=0 retry packets mismatch: ack72=%v ack16=%v 372=%v 373=%v", rAck72, rAck16, r372, r373)
	}

	// 6. Option=1 (选择其他地下城 F11) returns ACK 72 + ACK 15 + NOTI 27.
	pending, selectPlan, err := ws.settlementExit(cmd72(1, 1))
	if err != nil || pending != nil {
		t.Fatalf("CMD 72 Option=1 select-another failed: pending=%v err=%v", pending, err)
	}
	var sAck72, sAck15, s27 bool
	for _, p := range selectPlan {
		switch {
		case p.Name == "settlement_exit_ack" && p.Kind == 1 && p.ID == 72:
			sAck72 = true
		case p.Kind == 1 && p.ID == 15:
			sAck15 = true
		case p.Kind == 0 && p.ID == 27:
			s27 = true
		}
	}
	if !sAck72 || !sAck15 || !s27 {
		t.Fatalf("Option=1 select-another packets mismatch: ack72=%v ack15=%v 27=%v", sAck72, sAck15, s27)
	}
}
