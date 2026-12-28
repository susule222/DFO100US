package quest

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
)

func setupClearButtonHarness(t *testing.T, level byte, completed []uint16) (context.Context, *storage.Store, *Service, storage.Character) {
	t.Helper()
	dir := filepath.Join("..", "..", "configs", "us100")
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "clear_button.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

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

	accID, err := store.DevelopmentAccount(ctx, "clear_btn_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	var initExp uint64
	if idx := int(level) - 2; idx >= 0 && idx < len(progCat.Thresholds) {
		initExp = progCat.Thresholds[idx]
	}
	rawState, err := json.Marshal(character.State{
		Level:         level,
		Experience:    initExp,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1", Gold: 1000})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "ClearHero",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}

	if len(completed) > 0 {
		specs := make([]storage.ForceCompleteQuestSpec, 0, len(completed))
		for _, qid := range completed {
			model := SingleMeetNPC
			if en := svc.Index().Entries[uint32(qid)]; en != nil && en.Model != "" {
				model = en.Model
			}
			specs = append(specs, storage.ForceCompleteQuestSpec{ID: qid, Model: model})
		}
		if _, err := store.ForceCompleteQuests(ctx, role.AccountID, role.ID, specs, qc.Source.Checksum); err != nil {
			t.Fatal(err)
		}
	}
	return ctx, store, svc, role
}

func TestReachRangeNPCWideProximityQ3672(t *testing.T) {
	ctx, _, svc, role := setupClearButtonHarness(t, 86, []uint16{3670, 3671})

	st, err := svc.Accept(ctx, role, 3672)
	if err != nil {
		t.Fatalf("accept Q3672: %v", err)
	}
	if st.Progress == 0 {
		t.Fatalf("expected Q3672 initial progress > 0, got 0")
	}

	// Simulate standing on Hendon Myre (39/0) road at (1043, 252) next to NPC 15 (Board.npc at (838, 156)).
	// dx = 205 > old ProximityRadius (180), but <= ReachRangeNPCRadius (260).
	pos := storage.WorldPosition{Town: 39, Area: 0, X: 1043, Y: 252}
	locate := func(npc uint32) ([2]uint16, bool) {
		if npc == 15 {
			return [2]uint16{838, 156}, true
		}
		return [2]uint16{}, false
	}
	advanced, err := svc.ProximityProgress(ctx, role, pos, locate)
	if err != nil {
		t.Fatalf("ProximityProgress: %v", err)
	}
	if !slices.Contains(advanced, 3672) {
		t.Fatalf("expected Q3672 to advance at (1043,252) near NPC 15 (838,156), got %v", advanced)
	}

	fin, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 3672, Option: 1, RewardSelection: 65535})
	if err != nil {
		t.Fatalf("Finish(3672): %v", err)
	}
	if !fin.Applied {
		t.Fatalf("expected Finish(3672) Applied=true")
	}

	avail, err := svc.Available(ctx, fin.Role)
	if err != nil {
		t.Fatalf("Available: %v", err)
	}
	if !slices.Contains(avail, 3673) {
		t.Fatalf("expected Q3673 to unlock after completing Q3672")
	}
}

func TestClearEligibleQuestsTargetedAndFull(t *testing.T) {
	ctx, _, svc, role := setupClearButtonHarness(t, 86, []uint16{3670, 3671})

	// Accept Q3672 (Lv.80 epic) and clear specifically via targeted path.
	if _, err := svc.Accept(ctx, role, 3672); err != nil {
		t.Fatalf("accept Q3672: %v", err)
	}
	cleared, err := svc.ClearEligibleQuests(ctx, role, 3672, false)
	if err != nil {
		t.Fatalf("ClearEligibleQuests(3672): %v", err)
	}
	if !slices.Contains(cleared, 3672) {
		t.Fatalf("expected targeted clear to include Q3672, got %v", cleared)
	}

	done, err := svc.Completed(ctx, role)
	if err != nil {
		t.Fatalf("Completed: %v", err)
	}
	if !slices.Contains(done, 3672) {
		t.Fatalf("expected Q3672 in Completed list")
	}

	// Verify no quest with MinimumLevel >= 86 was cleared by targeted clear.
	idx := svc.Index()
	for _, qid := range done {
		if en := idx.Entries[qid]; en != nil && en.MinimumLevel >= 86 {
			t.Fatalf("unexpected Lv.%d quest %d cleared for Lv.86 character", en.MinimumLevel, qid)
		}
	}

	// Full fallback clear (targetQuestID = 0) should clear reachable Lv.<86 epic quests (like Q3673)
	// and never clear any Lv.>=86 quest.
	fullCleared, err := svc.ClearEligibleQuests(ctx, role, 0, false)
	if err != nil {
		t.Fatalf("ClearEligibleQuests(0): %v", err)
	}
	if len(fullCleared) == 0 {
		t.Fatalf("expected full clear to complete reachable lower-level epic quests")
	}
	if !slices.Contains(fullCleared, 3673) {
		t.Fatalf("expected full clear to complete Q3673 (Lv.80 epic), cleared=%d", len(fullCleared))
	}
	doneAfter, err := svc.Completed(ctx, role)
	if err != nil {
		t.Fatalf("Completed after full clear: %v", err)
	}
	for _, qid := range doneAfter {
		if en := idx.Entries[qid]; en != nil && en.MinimumLevel >= 86 {
			t.Fatalf("full clear unexpectedly completed Lv.%d quest %d", en.MinimumLevel, qid)
		}
	}
}

func TestCreatorClearEligibleQuestsGrantsAwakening1AndReconciles(t *testing.T) {
	dir := filepath.Join("..", "..", "configs", "us100")
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "creator_clear.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	learn, err := character.LoadLearningCatalog(filepath.Join(dir, "skills.generated.json"), qc.Source.Checksum)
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
	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	svc := &Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc, Learning: learn}

	accID, err := store.DevelopmentAccount(ctx, "creator_clear_tester")
	if err != nil {
		t.Fatal(err)
	}
	p10 := prof.Professions[10]
	rawState, err := json.Marshal(character.State{
		Level:         100,
		Experience:    progCat.Thresholds[98],
		Advancement:   0,
		Awakening:     0,
		SourceSHA256:  p10.RawSHA256,
		Attributes:    p10.InitialAttributes,
		InitialSkills: p10.InitialSkills,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1", Gold: 1000})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "Creator124",
		Profession:    10,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Full clear on a fresh Lv.100 Creator clears Q3424 and grants Awakening = 1.
	res, err := svc.ClearEligibleQuestsWithState(ctx, role, 0, false)
	if err != nil {
		t.Fatalf("ClearEligibleQuestsWithState: %v", err)
	}
	if !slices.Contains(res.Cleared, 3424) {
		t.Fatalf("expected Creator 1A quest Q3424 cleared, cleared=%d", len(res.Cleared))
	}
	if res.Awakening != 1 {
		t.Fatalf("expected granted Awakening=1, got %d", res.Awakening)
	}
	var after character.State
	if err := json.Unmarshal(res.Role.State, &after); err != nil {
		t.Fatal(err)
	}
	if after.Awakening != 1 {
		t.Fatalf("expected persisted Awakening=1, got %d", after.Awakening)
	}

	// 2. Simulate legacy broken save (Q3424 already completed, Awakening reset to 0).
	role2, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "CreatorLegacy",
		Profession:    10,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ForceCompleteQuests(ctx, accID, role2.ID, []storage.ForceCompleteQuestSpec{{ID: 3424, Model: SingleClearMap}}, qc.Source.Checksum); err != nil {
		t.Fatal(err)
	}
	healed, changed, err := svc.ReconcileCompletedRewards(ctx, role2)
	if err != nil {
		t.Fatalf("ReconcileCompletedRewards: %v", err)
	}
	if !changed {
		t.Fatal("expected ReconcileCompletedRewards to heal legacy Creator Awakening=0 -> 1")
	}
	var healedSt character.State
	if err := json.Unmarshal(healed.State, &healedSt); err != nil {
		t.Fatal(err)
	}
	if healedSt.Awakening != 1 {
		t.Fatalf("expected healed Awakening=1, got %d", healedSt.Awakening)
	}
	// Running again must be a no-op (idempotent).
	if _, changedAgain, err := svc.ReconcileCompletedRewards(ctx, healed); err != nil || changedAgain {
		t.Fatalf("expected idempotent reconcile, got changed=%v err=%v", changedAgain, err)
	}
}

func TestClearEligibleQuestsRespectsConflictsAndReconcilesTPAndSPDiscount(t *testing.T) {
	dir := filepath.Join("..", "..", "configs", "us100")
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "clear_conflict_reconcile.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	learn, err := character.LoadLearningCatalog(filepath.Join(dir, "skills.generated.json"), qc.Source.Checksum)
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
	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	svc := &Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc, Learning: learn}

	accID, err := store.DevelopmentAccount(ctx, "conflict_reconcile_tester")
	if err != nil {
		t.Fatal(err)
	}
	p2 := prof.Professions[2]
	rawState, err := json.Marshal(character.State{
		Level:         100,
		Experience:    progCat.Thresholds[98],
		Advancement:   5,
		Awakening:     3,
		SourceSHA256:  p2.RawSHA256,
		Attributes:    p2.InitialAttributes,
		InitialSkills: p2.InitialSkills,
		// Legacy broken state: Awakening=3 but SPDiscountUnlocked=false and TP=[0,0].
	})
	if err != nil {
		t.Fatal(err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1", Gold: 1000})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "LegacyAwk3",
		Profession:    2,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}

	// 1. ReconcileCompletedRewards heals missing SPDiscountUnlocked and 0 TP on Awk=3 Lv.100 save.
	healed, changed, err := svc.ReconcileCompletedRewards(ctx, role)
	if err != nil || !changed {
		t.Fatalf("expected ReconcileCompletedRewards to heal legacy Awk=3 0-TP save: changed=%v err=%v", changed, err)
	}
	var st character.State
	if err := json.Unmarshal(healed.State, &st); err != nil {
		t.Fatal(err)
	}
	if !st.SPDiscountUnlocked {
		t.Fatal("expected SPDiscountUnlocked=true after reconcile")
	}
	if st.TechniquePoints != [2]uint16{51, 51} {
		t.Fatalf("expected TechniquePoints=[51 51] after reconcile, got %+v", st.TechniquePoints)
	}
	// Idempotent on second call.
	if _, changed2, err := svc.ReconcileCompletedRewards(ctx, healed); err != nil || changed2 {
		t.Fatalf("expected idempotent second reconcile, got changed=%v err=%v", changed2, err)
	}

	// 2. Full clear never completes two mutually conflicting quests at once.
	res, err := svc.ClearEligibleQuestsWithState(ctx, healed, 0, false)
	if err != nil {
		t.Fatalf("ClearEligibleQuestsWithState: %v", err)
	}
	done, err := svc.Completed(ctx, res.Role)
	if err != nil {
		t.Fatal(err)
	}
	doneSet := make(map[uint16]bool, len(done))
	for _, id := range done {
		doneSet[uint16(id)] = true
	}
	idx := svc.Index()
	for id := range doneSet {
		en := idx.Entries[uint32(id)]
		if en == nil {
			continue
		}
		for _, cid := range en.Links.Conflicts {
			if doneSet[cid] {
				t.Fatalf("mutually conflicting quests %d and %d were both completed", id, cid)
			}
		}
	}
}
