package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestSequentialClearMapSubQuest3578(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join("..", "..", "configs", "us100")

	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	dc, err := catalog.LoadDungeons(filepath.Join(dir, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression(filepath.Join(dir, "progression.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	expRules, err := progression.LoadRules(filepath.Join(dir, "rules.experience.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(dir, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(dir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "q3578.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := store.DevelopmentAccount(ctx, "q3578-tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	rawState, err := json.Marshal(character.State{
		Level:         72,
		Experience:    progCat.Thresholds[71],
		Advancement:   1,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "LuftHero",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	// Mark prerequisite 3577 completed so 3578 can be accepted.
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", "1/3577", map[string]any{
			"character_id":   role.ID,
			"quest_id":       3577,
			"config_version": qc.Source.Checksum,
			"status":         "completed",
			"completed_at":   "2026-12-20T13:41:23Z",
		})
	}); err != nil {
		t.Fatal(err)
	}

	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	awarder := &inventory.Awarder{Catalog: lootCat, Rules: bagRules}
	questSvc := &quest.Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc, Inventory: awarder}

	if _, err := questSvc.Accept(ctx, role, 3578); err != nil {
		t.Fatalf("accept 3578: %v", err)
	}
	if _, err := questSvc.Accept(ctx, role, 3607); err != nil {
		t.Fatalf("accept 3607: %v", err)
	}

	w := &worldSession{
		account:     accID,
		role:        role,
		level:       72,
		characters:  &character.Service{Store: store, Catalog: prof},
		dungeons:    &dc,
		progression: progSvc,
		quests:      questSvc,
		deathSent:   map[uint16]bool{},
	}

	// Verify Dungeon 87 resolves maze 3 (starting at 57858) for quest 3578.
	pvfPath := discoverInnerPVF(filepath.Join(dir, "dungeons.generated.json"))
	if pvfPath == "" {
		t.Skip("local inner PVF archive not present; skipping live PVF Dungeon 87 check")
	}
	resolver := newPVFDungeonResolver(pvfPath)
	if resolver == nil {
		t.Fatalf("expected resolver for %s", pvfPath)
	}
	accepted := map[uint16]bool{3578: true, 3607: true}
	overlay, err := resolver.ResolveForSelection(dc.Source, dc.Gates, 87, accepted)
	if err != nil {
		t.Fatalf("ResolveForSelection(87): %v", err)
	}
	w.dungeons = overlay
	run, err := dungeon.Select(*overlay, protocol.DungeonSelection{ID: 87, Difficulty: 0}, 72, accepted)
	if err != nil {
		t.Fatalf("dungeon.Select(87): %v", err)
	}
	if run.Room.Map != 57858 {
		t.Fatalf("expected start room 57858 for quest 3578, got map %d (maze %d)", run.Room.Map, run.Maze.Index)
	}
	run.Loaded = true
	w.activeDungeon = run

	// Monsters still alive -> ClearedRoomMaps must be empty.
	if got := run.ClearedRoomMaps(); len(got) != 0 {
		t.Fatalf("expected no cleared rooms with live monsters, got %v", got)
	}

	// Kill all combat monsters in room 0 (57858) via monsterDeathAt.
	var saw291, saw561 bool
	now := time.Now()
	for _, m := range append([]protocol.DungeonMonster(nil), run.Monsters...) {
		if m.NonCombat || m.CanPass || m.SpecialPassiveObject || dungeon.IsRidableMonster(m.Template) {
			continue
		}
		body := make([]byte, 64)
		binary.LittleEndian.PutUint32(body, uint32(m.Entity))
		binary.LittleEndian.PutUint16(body[4:], role.WireID)
		pkts, err := w.monsterDeathAt(body, now)
		if err != nil {
			t.Fatalf("monsterDeathAt(%d): %v", m.Entity, err)
		}
		for _, p := range pkts {
			if p.Kind == 0 && p.ID == 291 {
				saw291 = true
			}
			if p.Kind == 0 && p.ID == protocol.NotiQuestTriggerUpdate {
				saw561 = true
			}
		}
	}
	if !saw291 || !saw561 {
		t.Fatalf("expected both NOTI 291 and NOTI 561 on room 57858 clear, got 291=%v 561=%v", saw291, saw561)
	}

	active, err := questSvc.Active(ctx, w.role)
	if err != nil {
		t.Fatal(err)
	}
	if !questSvc.HasReadyNonFinalSequentialSubQuest(active) {
		t.Fatalf("expected HasReadyNonFinalSequentialSubQuest=true for Q3607, active=%+v", active)
	}

	// Client auto-submits 3607, then auto-accepts 3608.
	if _, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 3607, Option: 1, RewardSelection: 65535}); err != nil {
		t.Fatalf("finishQuest(3607): %v", err)
	}
	if _, err := questSvc.Accept(ctx, w.role, 3608); err != nil {
		t.Fatalf("accept 3608: %v", err)
	}

	// Jump to boss room 57866 of maze 3 and kill its boss via monsterDeathAt so
	// run.Completed() becomes true and MapClear runs through the real path.
	var bossRoom *catalog.DungeonRoom
	for i := range run.Maze.Rooms {
		if run.Maze.Rooms[i].Map == 57866 {
			bossRoom = &run.Maze.Rooms[i]
			break
		}
	}
	if bossRoom == nil {
		t.Fatal("boss room 57866 missing from Dungeon 87 maze")
	}
	bossEnt := uint16(5000)
	bossMon := protocol.DungeonMonster{Entity: bossEnt, Template: 61224, Level: 75, Rank: 3}
	run.Room = *bossRoom
	run.Visited[57866] = []protocol.DungeonMonster{bossMon}
	run.Monsters = []protocol.DungeonMonster{bossMon}
	run.Loaded = true
	w.completionSent = false
	bossBody := make([]byte, 64)
	binary.LittleEndian.PutUint32(bossBody, uint32(bossEnt))
	binary.LittleEndian.PutUint16(bossBody[4:], role.WireID)
	if _, err := w.monsterDeathAt(bossBody, now); err != nil {
		t.Fatalf("boss monsterDeathAt(57866): %v", err)
	}
	if !run.Completed() {
		if err := run.BossCheck(protocol.BossCheckRequest{Actor: role.WireID, Target: bossEnt}, role.WireID); err != nil {
			t.Fatalf("BossCheck(57866): %v", err)
		}
		if _, err := w.completeDungeon(); err != nil {
			t.Fatalf("completeDungeon(57866): %v", err)
		}
	}
	if !run.Completed() {
		t.Fatal("expected boss room 57866 clear to complete Dungeon 87")
	}

	activeAfter, err := questSvc.Active(ctx, w.role)
	if err != nil {
		t.Fatal(err)
	}
	if questSvc.HasReadyNonFinalSequentialSubQuest(activeAfter) {
		t.Fatalf("expected HasReadyNonFinalSequentialSubQuest=false when final child 3608 is ready, active=%+v", activeAfter)
	}
	progress := map[uint16]uint32{}
	for _, a := range activeAfter {
		progress[a.ID] = a.Progress
	}
	if p, ok := progress[3578]; !ok || p != 0 {
		t.Fatalf("expected parent 3578 at progress=0, got %+v", activeAfter)
	}
	if p, ok := progress[3608]; !ok || p != 0 {
		t.Fatalf("expected final child 3608 at progress=0, got %+v", activeAfter)
	}

	// Native client order: finish parent 3578 first, then final child 3608.
	if _, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 3578, Option: 1, RewardSelection: 65535}); err != nil {
		t.Fatalf("finishQuest(3578): %v", err)
	}
	if _, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 3608, Option: 1, RewardSelection: 65535}); err != nil {
		t.Fatalf("finishQuest(3608): %v", err)
	}
}
