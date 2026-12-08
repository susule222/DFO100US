package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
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
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"dfolan/internal/world"
)

func TestCampfireEmberDailyEncountersCountdownAndReset(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(work, "campfire.db"), SkipSeed: true})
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
	lootData, err := catalog.LoadLoot(filepath.Join(conf, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}

	// Pick a real ordinary fatigue-consuming dungeon with a normal combat start room (e.g. Dungeon 26).
	var ordinary uint32
	var level byte
	var ids []uint32
	for id := range base.Dungeons {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		d := base.Dungeons[id]
		if id >= 100000000 || d.BasisLevel < 17 || d.BasisLevel > 100 || d.MinimumLevel > d.BasisLevel || d.NoFatigue || d.Tutorial || d.IsLostLand() || d.DungeonType != "" {
			continue
		}
		s, err := dungeon.Select(base, protocol.DungeonSelection{ID: id}, byte(d.BasisLevel), nil)
		if err == nil && !s.Room.Boss && len(s.Room.LayeredMaps) == 0 && s.EnemyAICount == 0 &&
			slices.ContainsFunc(s.Monsters, func(m protocol.DungeonMonster) bool {
				return !m.NonCombat && m.Rank == 0 && m.Team == 100 && m.SourceIndex < uint32(len(s.Monsters))
			}) {
			ordinary = id
			// Deliberately test a character > BasisLevel+5 (like Lv38 in Dungeon 26) to verify
			// Campfire Ember spawns in ordinary Lv17+ dungeons on the Lv100 server.
			level = byte(min(100, d.BasisLevel+8))
			break
		}
	}
	if ordinary == 0 {
		t.Fatal("no ordinary dungeon available for Campfire Ember test")
	}

	account, err := store.DevelopmentAccount(ctx, "campfire-tester")
	if err != nil {
		t.Fatal(err)
	}
	stJSON, err := inventory.SaveBag(json.RawMessage(`{"level":40}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "EmberHero",
		ConfigVersion: base.Source.Checksum,
		State:         stJSON,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	pol := events.Neutral()
	pol.HalloweenForest = events.SummerAttendancePolicy{
		Enabled:  true,
		StartsAt: start.Format(time.RFC3339),
		EndsAt:   end.Format(time.RFC3339),
	}
	polBytes, _ := json.Marshal(pol)
	policyPath := filepath.Join(work, "events.json")
	if err := os.WriteFile(policyPath, polBytes, 0600); err != nil {
		t.Fatal(err)
	}

	hw := &halloweenRuntime{
		catalog:        catalog.DungeonCatalog{Source: base.Source},
		dailyCandidate: true,
		wispTemplate:   catalog.LegacyHalloweenWispTemplate,
	}
	w := &worldSession{
		account:    account,
		role:       role,
		level:      level,
		eventsPath: policyPath,
		characters: &character.Service{Store: store},
		dungeons:   &base,
		halloween:  hw,
		loot:       &loot.Service{Store: store, Catalog: lootData},
	}

	day1 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	// 1. Initial town sync reports 0 used (client renders 5/5) and secondary=0.
	initPkts := w.halloweenDailySync(day1)
	if len(initPkts) != 1 || initPkts[0].ID != protocol.NotiNPCReturnItemStatus {
		t.Fatalf("unexpected initial sync: %+v", initPkts)
	}
	if initPkts[0].Payload[0] != 0 || initPkts[0].Payload[1] != 0 {
		t.Fatalf("expected primary=0 secondary=0, got %x", initPkts[0].Payload)
	}

	// 2. Five runs on day 1 spawn 500000292 once per run and decrement 5/5 -> 4/5 -> ... -> 0/5.
	for k := uint32(1); k <= storage.CampfireDailyGoal; k++ {
		run, err := dungeon.Select(base, protocol.DungeonSelection{ID: ordinary}, level, nil)
		if err != nil {
			t.Fatal(err)
		}
		pkts := w.addCampfireEmber(run, day1)
		if len(pkts) != 1 || pkts[0].ID != protocol.NotiNPCReturnItemStatus {
			t.Fatalf("run %d: expected NOTI 1334 on ember spawn, got %+v", k, pkts)
		}
		if pkts[0].Payload[0] != byte(k) || pkts[0].Payload[1] != 1 {
			t.Fatalf("run %d: expected primary=%d secondary=1, got %x", k, k, pkts[0].Payload)
		}
		idx := slices.IndexFunc(run.Monsters, func(m protocol.DungeonMonster) bool {
			return m.CampfireEmber && m.Template == campfireEmberTemplate
		})
		if idx < 0 {
			t.Fatalf("run %d: Campfire Ember 500000292 not spawned in room", k)
		}
		ember := run.Monsters[idx]
		if !ember.NonCombat || ember.Team != 0 || !ember.CanPass {
			t.Fatalf("run %d: expected NonCombat CanPass friendly fixture, got %+v", k, ember)
		}
		// Must encode cleanly in NOTI 29 StartMapUS100.
		if _, err := protocol.StartMapUS100(protocol.StartMapState{Position: run.Maze.Start, Seed: 1, Map: run.Room.Map, Monsters: run.Monsters}); err != nil {
			t.Fatalf("run %d: StartMapUS100 rejected ember fixture: %v", k, err)
		}
		// Re-calling on the same run must be a no-op.
		if dup := w.addCampfireEmber(run, day1); len(dup) != 0 {
			t.Fatalf("run %d: duplicate ember spawn on same run: %+v", k, dup)
		}
		// Simulate client self-destruct CMD 39 (killer=0xFFFF) when player picks up the ember buff.
		w.activeDungeon, w.deathSent, w.completionSent = run, map[uint16]bool{}, false
		run.Loaded = true
		body := make([]byte, 64)
		binary.LittleEndian.PutUint32(body, uint32(ember.Entity))
		binary.LittleEndian.PutUint16(body[4:], 0xffff)
		deathPkts, err := w.monsterDeathAt(body, day1)
		if err != nil || len(deathPkts) < 2 || deathPkts[0].ID != 39 || deathPkts[1].ID != 38 {
			t.Fatalf("run %d: ember self-destruct CMD 39 failed: %+v %v", k, deathPkts, err)
		}
		w.activeDungeon = nil
	}

	// 3. Sixth run on the same day must NOT spawn another ember (daily cap 5/5 exhausted).
	run6, err := dungeon.Select(base, protocol.DungeonSelection{ID: ordinary}, level, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pkts := w.addCampfireEmber(run6, day1); len(pkts) != 0 {
		t.Fatalf("6th run unexpectedly spawned ember: %+v", pkts)
	}
	if slices.ContainsFunc(run6.Monsters, func(m protocol.DungeonMonster) bool { return m.Template == campfireEmberTemplate }) {
		t.Fatal("6th run unexpectedly added 500000292 to room")
	}
	// Town sync after exhausting 5/5 reports primary=5, secondary=0 (extinguished gray 0/5 orb).
	townExhausted := w.halloweenDailySync(day1)
	if len(townExhausted) != 1 || townExhausted[0].Payload[0] != 5 || townExhausted[0].Payload[1] != 0 {
		t.Fatalf("expected primary=5 secondary=0 in town, got %+v", townExhausted)
	}

	// 4. Next day resets daily encounters back to 0 (5/5) and allows spawning again.
	day2 := day1.Add(24 * time.Hour)
	runNextDay, err := dungeon.Select(base, protocol.DungeonSelection{ID: ordinary}, level, nil)
	if err != nil {
		t.Fatal(err)
	}
	nextPkts := w.addCampfireEmber(runNextDay, day2)
	if len(nextPkts) != 1 || nextPkts[0].Payload[0] != 1 || nextPkts[0].Payload[1] != 1 {
		t.Fatalf("day 2 reset failed: expected primary=1 secondary=1, got %+v", nextPkts)
	}
}

func TestCampfireEmberDungeon36Map91461CanPassAndInRoomSpawn(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(work, "campfire36.db"), SkipSeed: true})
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
	lootData, err := catalog.LoadLoot(filepath.Join(conf, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "campfire36-tester")
	if err != nil {
		t.Fatal(err)
	}
	stJSON, err := inventory.SaveBag(json.RawMessage(`{"level":45}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "UnderfootHero",
		ConfigVersion: base.Source.Checksum,
		State:         stJSON,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 11

	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	pol := events.Neutral()
	pol.HalloweenForest = events.SummerAttendancePolicy{
		Enabled:  true,
		StartsAt: start.Format(time.RFC3339),
		EndsAt:   end.Format(time.RFC3339),
	}
	polBytes, _ := json.Marshal(pol)
	policyPath := filepath.Join(work, "events.json")
	if err := os.WriteFile(policyPath, polBytes, 0600); err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    account,
		role:       role,
		level:      45,
		eventsPath: policyPath,
		characters: &character.Service{Store: store},
		dungeons:   &base,
		halloween: &halloweenRuntime{
			catalog:        catalog.DungeonCatalog{Source: base.Source},
			dailyCandidate: true,
			wispTemplate:   catalog.LegacyHalloweenWispTemplate,
		},
		loot: &loot.Service{Store: store, Catalog: lootData},
	}

	accepted := map[uint16]bool{3247: true}
	run, err := dungeon.Select(base, protocol.DungeonSelection{ID: 36}, 45, accepted)
	if err != nil {
		t.Fatal(err)
	}
	if run.Room.Map != 91461 {
		t.Fatalf("expected Quest 3247 start map 91461, got %d", run.Room.Map)
	}
	if run.EventMonsterPosCount == 0 {
		t.Fatalf("expected Map 91461 to expose [event monster position] entries")
	}
	if len(run.Monsters) == 0 || run.Monsters[0].SpawnX >= 0 {
		t.Fatalf("expected Map 91461 monster #0 to start off-screen (SpawnX < 0), got %+v", run.Monsters)
	}

	day1 := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	pkts := w.addCampfireEmber(run, day1)
	if len(pkts) != 1 || pkts[0].ID != protocol.NotiNPCReturnItemStatus {
		t.Fatalf("expected NOTI 1334 on ember spawn, got %+v", pkts)
	}
	emberIdx := slices.IndexFunc(run.Monsters, func(m protocol.DungeonMonster) bool {
		return m.CampfireEmber && m.Template == campfireEmberTemplate
	})
	if emberIdx < 0 {
		t.Fatal("Campfire Ember 500000292 not spawned in Map 91461")
	}
	ember := run.Monsters[emberIdx]
	if !ember.CanPass || ember.SourceIndex != 10000 {
		t.Fatalf("expected CanPass=true and SourceIndex=10000 on ember, got %+v", ember)
	}

	wirePkt, err := protocol.StartMapUS100(protocol.StartMapState{
		Position: run.Maze.Start,
		Seed:     1,
		Map:      run.Room.Map,
		Monsters: run.Monsters,
	})
	if err != nil {
		t.Fatalf("StartMapUS100 failed: %v", err)
	}
	const monsterListHeader = 19
	const monsterRowSize = 25
	if len(wirePkt) < monsterListHeader+len(run.Monsters)*monsterRowSize {
		t.Fatalf("unexpected NOTI 29 payload length: %d", len(wirePkt))
	}
	for i, m := range run.Monsters {
		row := wirePkt[monsterListHeader+i*monsterRowSize : monsterListHeader+(i+1)*monsterRowSize]
		wantByte := byte(0)
		if i == emberIdx {
			wantByte = 1
		}
		if row[monsterRowSize-1] != wantByte {
			t.Fatalf("monster %d (template=%d): NOTI 29 trailing CanPass byte = %d, want %d", i, m.Template, row[monsterRowSize-1], wantByte)
		}
	}

	run.Loaded = true
	for _, m := range run.Monsters {
		if !m.NonCombat {
			if ok, err := run.ConfirmDeath(uint32(m.Entity), role.WireID, role.WireID); err != nil || !ok {
				t.Fatalf("ConfirmDeath(%d) failed: ok=%t err=%v", m.Entity, ok, err)
			}
		}
	}
	if !run.RoomCleared() {
		t.Fatal("expected Map 91461 to report RoomCleared after combat monsters died while CanPass ember remained alive")
	}
	var adjPos [2]byte
	foundAdj := false
	for _, r := range run.Maze.Rooms {
		dx := int(r.X) - int(run.Room.X)
		dy := int(r.Y) - int(run.Room.Y)
		if dx*dx+dy*dy == 1 {
			adjPos = [2]byte{r.X, r.Y}
			foundAdj = true
			break
		}
	}
	if !foundAdj {
		t.Fatal("no adjacent room found in Dungeon 36 maze")
	}
	moved, err := run.Move(base, adjPos)
	if err != nil {
		t.Fatalf("Move to adjacent room %v failed while CanPass ember stayed alive: %v", adjPos, err)
	}
	if [2]byte{moved.Room.X, moved.Room.Y} != adjPos {
		t.Fatalf("moved room mismatch: got (%d,%d), want %v", moved.Room.X, moved.Room.Y, adjPos)
	}

	// Verify fallback when a map lacks [event monster position]: picks an on-screen anchor (SpawnX >= 0).
	runFallback, err := dungeon.Select(base, protocol.DungeonSelection{ID: 36}, 45, accepted)
	if err != nil {
		t.Fatal(err)
	}
	runFallback.EventMonsterPosCount = 0
	day2 := day1.Add(24 * time.Hour)
	if pkts := w.addCampfireEmber(runFallback, day2); len(pkts) != 1 {
		t.Fatalf("expected ember spawn on fallback run, got %+v", pkts)
	}
	fbIdx := slices.IndexFunc(runFallback.Monsters, func(m protocol.DungeonMonster) bool {
		return m.CampfireEmber && m.Template == campfireEmberTemplate
	})
	if fbIdx < 0 {
		t.Fatal("fallback ember not spawned")
	}
	fbEmber := runFallback.Monsters[fbIdx]
	if !fbEmber.CanPass || fbEmber.SourceIndex >= 10000 {
		t.Fatalf("expected fallback CanPass=true and SourceIndex < 10000, got %+v", fbEmber)
	}
	if runFallback.Monsters[fbEmber.SourceIndex].SpawnX < 0 {
		t.Fatalf("fallback picked off-screen anchor %d (SpawnX=%d)", fbEmber.SourceIndex, runFallback.Monsters[fbEmber.SourceIndex].SpawnX)
	}
}

func TestCampfireEmberSelectDungeonEmitsNoti28EventObject(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(work, "campfire_noti28.db"), SkipSeed: true})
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
	lootData, err := catalog.LoadLoot(filepath.Join(conf, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Clear worldmap gate rules on this local copy so selectDungeonAt can enter Dungeon 36 directly from a synthetic gate area.
	base.Gates = nil
	wc := catalog.WorldCatalog{
		Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(41, 2): {
				Town:     41,
				Area:     2,
				Kind:     "[dungeon gate]",
				Walkable: [][4]int32{{0, 0, 1000, 1000}},
			},
		},
	}

	account, err := store.DevelopmentAccount(ctx, "campfire-noti28-tester")
	if err != nil {
		t.Fatal(err)
	}
	stJSON, err := inventory.SaveBag(json.RawMessage(`{"level":45}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "Noti28Hero",
		ConfigVersion: base.Source.Checksum,
		State:         stJSON,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 12
	if _, err := store.AcceptQuest(ctx, account, role.ID, 3247, base.Source.Checksum, 1, 100, nil, 0, "seek-n-0-0"); err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	pol := events.Neutral()
	pol.HalloweenForest = events.SummerAttendancePolicy{
		Enabled:  true,
		StartsAt: start.Format(time.RFC3339),
		EndsAt:   end.Format(time.RFC3339),
	}
	polBytes, _ := json.Marshal(pol)
	policyPath := filepath.Join(work, "events.json")
	if err := os.WriteFile(policyPath, polBytes, 0600); err != nil {
		t.Fatal(err)
	}

	w := &worldSession{
		account:    account,
		role:       role,
		level:      45,
		eventsPath: policyPath,
		characters: &character.Service{Store: store},
		service:    &world.Service{Catalog: wc, Store: store},
		dungeons:   &base,
		halloween: &halloweenRuntime{
			catalog:        catalog.DungeonCatalog{Source: base.Source},
			dailyCandidate: true,
			wispTemplate:   catalog.LegacyHalloweenWispTemplate,
		},
		loot: &loot.Service{Store: store, Catalog: lootData},
	}
	w.state.Position = storage.WorldPosition{Town: 41, Area: 2, X: 100, Y: 100}

	sel := make([]byte, 17)
	binary.LittleEndian.PutUint32(sel[0:], 36)
	day := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	findNoti28 := func(plan []outboundPacket) []byte {
		for _, p := range plan {
			if p.Kind == 0 && p.ID == 28 {
				return p.Payload
			}
		}
		return nil
	}

	// Runs 1..5 spawn the Campfire Ember and emit 47-byte NOTI 28 carrying {500000292, startRoom}.
	for k := uint32(1); k <= storage.CampfireDailyGoal; k++ {
		run, plan, err := w.selectDungeonAt(sel, day)
		if err != nil {
			t.Fatalf("run %d selectDungeonAt: %v", k, err)
		}
		if !run.CampfireSpawned {
			t.Fatalf("run %d: expected CampfireSpawned=true", k)
		}
		noti28 := findNoti28(plan)
		if len(noti28) != 47 {
			t.Fatalf("run %d: NOTI 28 len = %d, want 47", k, len(noti28))
		}
		if noti28[29] != 1 {
			t.Fatalf("run %d: NOTI 28 event object count = %d, want 1", k, noti28[29])
		}
		if gotIdx := binary.LittleEndian.Uint32(noti28[30:34]); gotIdx != campfireEmberTemplate {
			t.Fatalf("run %d: NOTI 28 event object index = %d, want %d", k, gotIdx, campfireEmberTemplate)
		}
		if noti28[34] != run.Maze.Start[0] || noti28[35] != run.Maze.Start[1] {
			t.Fatalf("run %d: NOTI 28 event object room = (%d,%d), want %v", k, noti28[34], noti28[35], run.Maze.Start)
		}
		w.activeDungeon = nil
	}

	// Run 6 (daily cap exhausted) does NOT spawn the ember and emits the standard 41-byte NOTI 28.
	run6, plan6, err := w.selectDungeonAt(sel, day)
	if err != nil {
		t.Fatalf("run 6 selectDungeonAt: %v", err)
	}
	if run6.CampfireSpawned {
		t.Fatal("run 6 unexpectedly set CampfireSpawned=true")
	}
	noti28 := findNoti28(plan6)
	if len(noti28) != 41 || noti28[29] != 0 {
		t.Fatalf("run 6: expected 41-byte NOTI 28 with 0 event objects, got len=%d count=%d", len(noti28), noti28[29])
	}
}
