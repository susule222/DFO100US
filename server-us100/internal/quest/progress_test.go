package quest

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func TestSingleClearMapStartsPending(t *testing.T) {
	d := catalog.QuestDefinition{Kind: "[clear map]", ObjectiveCells: []pvf.Token{{Type: 0, Value: 76126}}}
	initial, model, e := InitialProgress(d)
	if e != nil || initial != 1 || model != SingleClearMap {
		t.Fatalf("uncompleted map became submittable: %d %s %v", initial, model, e)
	}
	d.ObjectiveCells = append(d.ObjectiveCells, pvf.Token{Type: 0, Value: 76127})
	if _, _, e = InitialProgress(d); e == nil {
		t.Fatal("unverified multiple-objective encoding accepted")
	}
}

func TestMultiSlotHuntEnemyQ3203PackingKillCreditRepairAndFinish(t *testing.T) {
	dir := filepath.Join("..", "..", "configs", "us100")
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "q3203.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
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
	gearCat, err := inventory.LoadEquipmentCatalog(filepath.Join(dir, "equipment.generated.json"), qc.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(dir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}

	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	awarder := &inventory.Awarder{Catalog: lootCat, Equipment: gearCat, Rules: bagRules}
	svc := &Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc, Inventory: awarder}

	// Verify Q3203 ("圣书") packs (4, 6, 7) into 9-bit CTriggerInfo slots.
	d3203 := qc.Quests[3203]
	wantInit := uint32(4) | (uint32(6) << 9) | (uint32(7) << 18)
	gotInit, model, err := InitialProgress(d3203)
	if err != nil || model != HuntEnemy || gotInit != wantInit {
		t.Fatalf("Q3203 InitialProgress = (%#x, %q, %v), want (%#x, %q, nil)", gotInit, model, err, wantInit, HuntEnemy)
	}
	if storage.QuestTriggerSlot(gotInit, 0) != 4 || storage.QuestTriggerSlot(gotInit, 1) != 6 || storage.QuestTriggerSlot(gotInit, 2) != 7 {
		t.Fatalf("Q3203 unpacked slots = (%d,%d,%d), want (4,6,7)",
			storage.QuestTriggerSlot(gotInit, 0), storage.QuestTriggerSlot(gotInit, 1), storage.QuestTriggerSlot(gotInit, 2))
	}

	accID, err := store.DevelopmentAccount(ctx, "q3203_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	rawState, _ := json.Marshal(character.State{
		Level:         34,
		Experience:    progCat.Thresholds[32],
		Advancement:   5,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	rawState, _ = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1", Gold: 1000})
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "BehimosTester",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}

	// Seed legacy broken DB state: Q3203 accepted with flat summed progress=17
	// (which rendered as -13/4, 6/6, 7/7 on the US100 client).
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, 3203), map[string]any{
			"character_id":   role.ID,
			"quest_id":       3203,
			"status":         "accepted",
			"progress":       17,
			"config_version": qc.Source.Checksum,
			"progress_model": HuntEnemy,
		})
	}); err != nil {
		t.Fatal(err)
	}

	// Active() must auto-repair legacy progress=17 to packed wantInit (0x1C0C04)
	// and persist the repaired value.
	active, err := svc.Active(ctx, role)
	if err != nil {
		t.Fatalf("Active() failed on legacy Q3203 row: %v", err)
	}
	if len(active) != 1 || active[0].ID != 3203 || active[0].Progress != wantInit {
		t.Fatalf("Active() = %+v, want Q3203 repaired to %#x", active, wantInit)
	}
	states, err := store.Quests(ctx, accID, role.ID)
	if err != nil || len(states) != 1 || states[0].Progress != wantInit {
		t.Fatalf("persisted Q3203 state = %+v err=%v, want %#x", states, err, wantInit)
	}

	// Simulate Dungeon 24 (White Night) kills: 5x 271 (only 4 needed), 6x 272, 7x 280.
	run := &dungeon.Session{
		RunID:      "0123456789abcdef0123456789abcdef",
		Difficulty: 0,
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 24},
		Room:       catalog.DungeonRoom{Map: 53394},
		Dead:       map[uint16]bool{},
		Unowned:    map[uint16]bool{},
	}
	killOne := func(entity uint16, template uint32) bool {
		t.Helper()
		run.Monsters = append(run.Monsters, protocol.DungeonMonster{Entity: entity, Template: template, Rank: 0})
		run.Dead[entity] = true
		changed, err := svc.MonsterKilled(ctx, role, run, entity)
		if err != nil {
			t.Fatalf("MonsterKilled(entity=%d, tpl=%d): %v", entity, template, err)
		}
		return changed
	}
	readSlots := func() (uint32, uint32, uint32, uint32) {
		t.Helper()
		a, err := svc.Active(ctx, role)
		if err != nil || len(a) != 1 {
			t.Fatalf("Active() = %+v err=%v", a, err)
		}
		p := a[0].Progress
		return p, storage.QuestTriggerSlot(p, 0), storage.QuestTriggerSlot(p, 1), storage.QuestTriggerSlot(p, 2)
	}

	ent := uint16(4096)
	for i := 0; i < 4; i++ {
		if !killOne(ent, 271) {
			t.Fatalf("expected kill %d of 271 to credit slot 0", i+1)
		}
		ent++
	}
	if _, s0, s1, s2 := readSlots(); s0 != 0 || s1 != 6 || s2 != 7 {
		t.Fatalf("after 4x 271, slots = (%d,%d,%d), want (0,6,7)", s0, s1, s2)
	}
	// 5th kill of 271 must NOT borrow from slot 1 or change progress.
	if killOne(ent, 271) {
		t.Fatal("5th kill of 271 must not decrement any slot")
	}
	ent++
	if _, s0, s1, s2 := readSlots(); s0 != 0 || s1 != 6 || s2 != 7 {
		t.Fatalf("after 5th 271, slots = (%d,%d,%d), want (0,6,7)", s0, s1, s2)
	}

	for i := 0; i < 6; i++ {
		if !killOne(ent, 272) {
			t.Fatalf("expected kill %d of 272 to credit slot 1", i+1)
		}
		ent++
	}
	if _, s0, s1, s2 := readSlots(); s0 != 0 || s1 != 0 || s2 != 7 {
		t.Fatalf("after 6x 272, slots = (%d,%d,%d), want (0,0,7)", s0, s1, s2)
	}
	// Cannot submit while slot 2 still has remaining kills.
	if err := svc.Submit(ctx, role, 3203); err != ErrObjectiveIncomplete {
		t.Fatalf("Submit before slot 2 done = %v, want ErrObjectiveIncomplete", err)
	}

	for i := 0; i < 7; i++ {
		if !killOne(ent, 280) {
			t.Fatalf("expected kill %d of 280 to credit slot 2", i+1)
		}
		ent++
	}
	if raw, s0, s1, s2 := readSlots(); raw != 0 || s0 != 0 || s1 != 0 || s2 != 0 {
		t.Fatalf("after 7x 280, progress=%#x slots=(%d,%d,%d), want 0", raw, s0, s1, s2)
	}

	// Finish Q3203 cleanly now that all 3 slots reached 0.
	fin, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 3203, Option: 1, RewardSelection: 65535})
	if err != nil || !fin.Applied {
		t.Fatalf("Finish(3203) failed: applied=%v err=%v", fin.Applied, err)
	}
}

func TestMultiSlotHuntMonsterAndWildcardDungeonKills(t *testing.T) {
	dir := filepath.Join("..", "..", "configs", "us100")
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "hunt_monster.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{Store: store, Catalog: qc, Professions: prof}

	// Q3472: [hunt monster] 2x 4-cell tuples (65031:25, 70176:1) -> 25 | (1 << 9)
	init3472, m3472, err := InitialProgress(qc.Quests[3472])
	if err != nil || m3472 != HuntMonster || init3472 != (25|(1<<9)) {
		t.Fatalf("Q3472 InitialProgress = (%#x, %q, %v), want (%#x, %q, nil)", init3472, m3472, err, 25|(1<<9), HuntMonster)
	}
	// Q6115: [hunt monster] 2x 5-cell tuples (-1 any: 150, -3 boss: 3) -> 150 | (3 << 9)
	init6115, m6115, err := InitialProgress(qc.Quests[6115])
	if err != nil || m6115 != HuntMonster || init6115 != (150|(3<<9)) {
		t.Fatalf("Q6115 InitialProgress = (%#x, %q, %v), want (%#x, %q, nil)", init6115, m6115, err, 150|(3<<9), HuntMonster)
	}

	accID, err := store.DevelopmentAccount(ctx, "hm_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	rawState, _ := json.Marshal(character.State{
		Level:         90,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "HuntTester",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}

	// Accept Q6115 (2-slot normal+boss), Q3793 (wildcard dungeonID=-1, template=65736, count=3),
	// and Q2942 (cross-dungeon [hunt enemy]: dungeon 5097 slot 0 + dungeon 5098 slot 1).
	init3793, _, _ := InitialProgress(qc.Quests[3793])
	init2942, _, _ := InitialProgress(qc.Quests[2942])
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		for _, rec := range []struct {
			id    int
			prog  uint32
			model string
		}{
			{6115, init6115, HuntMonster},
			{3793, init3793, HuntMonster},
			{2942, init2942, HuntEnemy},
		} {
			if err := tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, rec.id), map[string]any{
				"character_id":   role.ID,
				"quest_id":       rec.id,
				"status":         "accepted",
				"progress":       int64(rec.prog),
				"config_version": qc.Source.Checksum,
				"progress_model": rec.model,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	run := &dungeon.Session{
		RunID:      "abcdef0123456789abcdef0123456789",
		Difficulty: 0,
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 5097},
		Room:       catalog.DungeonRoom{Map: 90001},
		Monsters: []protocol.DungeonMonster{
			{Entity: 4096, Template: 65736, Rank: 0}, // normal monster matching Q3793 (dungeon=-1) + Q6115 slot 0
			{Entity: 4097, Template: 99999, Rank: 3}, // boss monster matching Q6115 slot 0 + slot 1
		},
		Dead:    map[uint16]bool{4096: true, 4097: true},
		Unowned: map[uint16]bool{},
	}
	if changed, err := svc.MonsterKilled(ctx, role, run, 4096); err != nil || !changed {
		t.Fatalf("MonsterKilled(4096) = (%v, %v)", changed, err)
	}
	if changed, err := svc.MonsterKilled(ctx, role, run, 4097); err != nil || !changed {
		t.Fatalf("MonsterKilled(4097) = (%v, %v)", changed, err)
	}

	active, err := svc.Active(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[uint16]uint32{}
	for _, a := range active {
		byID[a.ID] = a.Progress
	}
	// Q6115: 2 combat kills decremented slot 0 (150->148), 1 boss kill decremented slot 1 (3->2).
	if s0, s1 := storage.QuestTriggerSlot(byID[6115], 0), storage.QuestTriggerSlot(byID[6115], 1); s0 != 148 || s1 != 2 {
		t.Fatalf("Q6115 slots = (%d,%d), want (148,2)", s0, s1)
	}
	// Q3793: wildcard dungeonID=-1 exact template 65736 decremented 3 -> 2.
	if byID[3793] != 2 {
		t.Fatalf("Q3793 progress = %d, want 2", byID[3793])
	}

	// Clearing dungeon 5097 must clear ONLY slot 0 of cross-dungeon Q2942, preserving slot 1 (=1).
	if _, err := store.ClearQuestObjectiveSlots(ctx, accID, role.ID, 2942, qc.Source.Checksum, HuntEnemy, 1, ObjectiveSlotTargets(qc.Quests[2942]), init2942); err != nil {
		t.Fatal(err)
	}
	active, err = svc.Active(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range active {
		if a.ID == 2942 {
			if s0, s1 := storage.QuestTriggerSlot(a.Progress, 0), storage.QuestTriggerSlot(a.Progress, 1); s0 != 0 || s1 != 1 {
				t.Fatalf("Q2942 after clearing dungeon 5097 = (%d,%d), want (0,1)", s0, s1)
			}
		}
	}
}
