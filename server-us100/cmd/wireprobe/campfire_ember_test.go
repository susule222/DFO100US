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
		if !ember.NonCombat || ember.Team != 0 {
			t.Fatalf("run %d: expected NonCombat friendly fixture, got %+v", k, ember)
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
