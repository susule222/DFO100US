package character

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestBestTimePersistsAndSlowerClearDoesNotAnnounceRecord(t *testing.T) {
	raw := json.RawMessage(`{"inventory":{"gold":123},"level":5}`)
	raw, best, fresh, e := saveClearRecord(raw, 3, 60000)
	if e != nil || best != 60000 || !fresh {
		t.Fatal(best, fresh, e)
	}
	raw, best, fresh, e = saveClearRecord(raw, 3, 71000)
	if e != nil || best != 60000 || fresh {
		t.Fatal(best, fresh, e)
	}
	raw, best, fresh, e = saveClearRecord(raw, 3, 52000)
	if e != nil || best != 52000 || !fresh {
		t.Fatal(best, fresh, e)
	}
	raw, best, fresh, e = saveClearRecord(raw, 4, 99000)
	if e != nil || best != 99000 || !fresh {
		t.Fatal(best, fresh, e)
	}
	var state map[string]json.RawMessage
	json.Unmarshal(raw, &state)
	if string(state["inventory"]) != `{"gold":123}` {
		t.Fatal("inventory changed")
	}
}

func TestClearPopulatesRankAndMonsterKillExp(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "clear_kills.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	chars, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	dungCat, err := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := progression.LoadRules("../../configs/us100/rules.experience.json")
	if err != nil {
		t.Fatal(err)
	}
	svc := &ProgressionService{
		Store:       store,
		Catalog:     progCat,
		Professions: chars,
		Rules:       rules,
	}

	prof := chars.Professions[0]
	attrs := map[string]float32{}
	for k, v := range prof.BaseGrowth {
		attrs[k] = v
	}
	state, err := json.Marshal(State{
		Level:        32,
		Experience:   progCat.Thresholds[30],
		SourceSHA256: prof.RawSHA256,
		Attributes:   attrs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", idKeyForTest(42), map[string]any{
			"id":             int64(42),
			"account_id":     int64(420),
			"profession":     0,
			"wire_id":        1,
			"config_version": progCat.Source.Checksum,
			"state":          json.RawMessage(state),
		})
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(420, 42)
	if err != nil {
		t.Fatal(err)
	}

	named := protocol.DungeonMonster{Entity: 0x101b, Level: 32, Template: 50000, Rank: 0, Team: 100}
	boss := protocol.DungeonMonster{Entity: 0x103a, Level: 32, Template: 50095, Rank: 3, Team: 100}
	room := catalog.DungeonRoom{X: 0, Y: 0, Map: 53371, Boss: true}
	now := time.Unix(1795960000, 0)
	run := &dungeon.Session{
		RunID:      "00000000000000000000000000000042",
		StartedAt:  now.Add(-20 * time.Second),
		Definition: dungCat.Dungeons[22],
		Maze: catalog.DungeonMaze{
			Start: [2]byte{0, 0},
			Boss:  [2]byte{0, 0},
			Rooms: []catalog.DungeonRoom{room},
		},
		Room:     room,
		Monsters: []protocol.DungeonMonster{named, boss},
		Loaded:   true,
		Dead:     map[uint16]bool{},
		Visited:  map[uint32][]protocol.DungeonMonster{53371: {named, boss}},
	}

	if _, err := run.ConfirmDeath(uint32(named.Entity), 1, 1); err != nil {
		t.Fatal(err)
	}
	role, _, err = svc.Monster(ctx, role, run, named.Entity)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.BossCheck(protocol.BossCheckRequest{Actor: 1, Target: boss.Entity}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := run.ConfirmDeath(uint32(boss.Entity), 1, 1); err != nil {
		t.Fatal(err)
	}
	role, _, err = svc.Monster(ctx, role, run, boss.Entity)
	if err != nil {
		t.Fatal(err)
	}
	if !run.Completed() {
		t.Fatal("run not completed")
	}

	_, receipt, applied, err := svc.Clear(ctx, role, run, 50, now)
	if err != nil || !applied {
		t.Fatalf("clear failed: %v %t", err, applied)
	}
	if len(receipt.MonsterKillExp) != 2 {
		t.Fatalf("MonsterKillExp count=%d, want 2: %+v", len(receipt.MonsterKillExp), receipt.MonsterKillExp)
	}
	wantPerKill := receipt.MonsterExperience / 2
	if wantPerKill == 0 || receipt.RankExperience[2] != wantPerKill || receipt.RankExperience[3] != wantPerKill {
		t.Fatalf("rank exp=%v, want [2]=%d [3]=%d (total=%d)", receipt.RankExperience, wantPerKill, wantPerKill, receipt.MonsterExperience)
	}
	if receipt.MonsterKillExp[0] != (protocol.MonsterKillExp{Entity: uint32(named.Entity), Exp: wantPerKill}) ||
		receipt.MonsterKillExp[1] != (protocol.MonsterKillExp{Entity: uint32(boss.Entity), Exp: wantPerKill}) {
		t.Fatalf("MonsterKillExp=%+v, want entities (0x101b, 0x103a) each %d", receipt.MonsterKillExp, wantPerKill)
	}
}
