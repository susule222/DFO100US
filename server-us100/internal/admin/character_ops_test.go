package admin

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func setupCharacterOpHarness(t *testing.T) (*Service, *storage.Store, int64, storage.Character, string) {
	t.Helper()
	ctx := context.Background()
	temp := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(temp, "ops.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "probe-ops")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(cfg, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression(filepath.Join(cfg, "progression.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progRules, err := progression.LoadRules(filepath.Join(cfg, "rules.experience.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(cfg, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	gearCat, err := inventory.LoadEquipmentCatalog(filepath.Join(cfg, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(cfg, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	questCat, err := catalog.LoadQuests(filepath.Join(cfg, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	charSvc, err := character.New(store, charsCat, character.Rules{MaxCharacters: 20, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: charsCat, Rules: progRules}
	awarder := &inventory.Awarder{Catalog: lootCat, Rules: bagRules, Equipment: gearCat}
	questSvc := &quest.Service{Store: store, Catalog: questCat, Professions: charsCat, Progression: progSvc, Inventory: awarder}

	prof := charsCat.Professions[0]
	initState, err := json.Marshal(character.State{
		Level:         1,
		Attributes:    prof.InitialAttributes,
		InitialSkills: prof.InitialSkills,
		SourcePath:    prof.Path,
		SourceSHA256:  prof.RawSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "ophero",
		Profession:    0,
		ConfigVersion: charsCat.Source.Checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		Store:       store,
		Awarder:     awarder,
		Characters:  charSvc,
		Progression: progSvc,
		Quests:      questSvc,
		Operator:    "test",
	}
	return svc, store, account, role, temp
}

func TestCharacterOpsEndToEnd(t *testing.T) {
	svc, store, account, role, temp := setupCharacterOpHarness(t)
	ctx := context.Background()
	pending := filepath.Join(temp, "pending")
	if err := os.MkdirAll(pending, 0700); err != nil {
		t.Fatal(err)
	}

	runJob := func(hexID string, op CharacterOp) OpReceipt {
		t.Helper()
		b, err := json.Marshal(op)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pending, hexID+".json"), b, 0600); err != nil {
			t.Fatal(err)
		}
		notified := int64(0)
		if err := DrainAndNotify(temp, svc, account, func(id int64) { notified = id }); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(temp, "receipts", hexID+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var env struct {
			Error     string    `json:"error"`
			OpReceipt OpReceipt `json:"op_receipt"`
		}
		if err := json.Unmarshal(raw, &env); err != nil || env.Error != "" {
			t.Fatalf("job %s failed: %s (%v)", hexID, string(raw), err)
		}
		if op.CharacterID > 0 && notified != op.CharacterID {
			t.Fatalf("expected notify %d, got %d", op.CharacterID, notified)
		}
		return env.OpReceipt
	}

	// 1. Currency: add cera + set gold
	rec := runJob("11111111111111111111111111111111", CharacterOp{
		CharacterID: role.ID, Action: "currency",
		CeraMode: "add", Cera: 50000,
		GoldMode: "set", Gold: 1234567,
		Reason: "top up",
	})
	if rec.CeraBalance != 50000 || rec.GoldAfter != 1234567 {
		t.Fatalf("unexpected currency receipt: %+v", rec)
	}
	// Idempotency replay must not double-add cera.
	recReplay := runJob("11111111111111111111111111111111", CharacterOp{
		CharacterID: role.ID, Action: "currency",
		CeraMode: "add", Cera: 50000,
		Reason: "top up replay",
	})
	if recReplay.CeraBalance != 50000 {
		t.Fatalf("cera replay mutated balance: %+v", recReplay)
	}
	cera, _ := store.AccountCera(ctx, account)
	if cera != 50000 {
		t.Fatalf("stored cera=%d, want 50000", cera)
	}

	// 2. Level + SP + TP
	tpVal := 45
	rec = runJob("22222222222222222222222222222222", CharacterOp{
		CharacterID: role.ID, Action: "level",
		Level: 100, SyncSP: true, TP: &tpVal,
		Reason: "boost 100",
	})
	if rec.Level != 100 || rec.TP != 45 || rec.SP == 0 {
		t.Fatalf("unexpected level receipt: %+v", rec)
	}

	// 3. Advancement (Swordman -> 3 Berserker) with skill reset
	rec = runJob("33333333333333333333333333333333", CharacterOp{
		CharacterID: role.ID, Action: "advancement",
		Advancement: 3, ResetSkills: true,
		Reason: "job change",
	})
	if rec.Advancement != 3 {
		t.Fatalf("unexpected advancement receipt: %+v", rec)
	}
	// Verify advanced character can still receive ApplyGain (no longer blocked by advancement != 0)
	live, _ := store.LiveCharacter(account, role.ID)
	if _, _, err := svc.Progression.ApplyGain(live, 100); err != nil {
		t.Fatalf("advanced character ApplyGain failed: %v", err)
	}

	// 4. Bag management: grant items, set amount, sort, repair, delete, clear
	g := storage.Grant{ID: "seed-item-1", AccountID: account, Character: role.ID, Reason: "seed", Operator: "test", Items: []storage.GrantItem{{Template: 10165055, Amount: 2}}}
	if _, _, err := svc.Apply(ctx, g); err != nil {
		t.Fatal(err)
	}
	g2 := storage.Grant{ID: "seed-eq-1", AccountID: account, Character: role.ID, Reason: "seed", Operator: "test", Items: []storage.GrantItem{{Template: 10018, Amount: 1}}}
	if _, _, err := svc.Apply(ctx, g2); err != nil {
		t.Fatal(err)
	}
	live, _ = store.LiveCharacter(account, role.ID)
	bag, _ := inventory.ReadBag(live.State)
	if len(bag.Items) != 1 || len(bag.Equipment) != 1 {
		t.Fatalf("unexpected initial bag: %+v", bag)
	}
	itemSlot := bag.Items[0].Slot
	eqSlot := bag.Equipment[0].Slot

	runJob("44444444444444444444444444444444", CharacterOp{
		CharacterID: role.ID, Action: "bag", Op: "set_amount", Slot: itemSlot, Amount: 25, Reason: "edit qty",
	})
	live, _ = store.LiveCharacter(account, role.ID)
	bag, _ = inventory.ReadBag(live.State)
	if bag.Items[0].Amount != 25 {
		t.Fatalf("amount not updated: %+v", bag.Items)
	}
	runJob("44444444444444444444444444444445", CharacterOp{
		CharacterID: role.ID, Action: "bag", Op: "sort", Reason: "sort bag",
	})
	runJob("44444444444444444444444444444446", CharacterOp{
		CharacterID: role.ID, Action: "bag", Op: "delete_slot", Slot: eqSlot, List: "equipment", Reason: "del eq",
	})
	live, _ = store.LiveCharacter(account, role.ID)
	bag, _ = inventory.ReadBag(live.State)
	if len(bag.Equipment) != 0 || bag.Gold != 1234567 {
		t.Fatalf("delete_slot unexpected bag: %+v", bag)
	}

	// 5. Quest management: accept, complete_objective, finish, complete_epic_to_level, abandon
	runJob("55555555555555555555555555555551", CharacterOp{
		CharacterID: role.ID, Action: "quest", Op: "accept", QuestID: 3145, Force: true, Reason: "accept",
	})
	runJob("55555555555555555555555555555552", CharacterOp{
		CharacterID: role.ID, Action: "quest", Op: "complete_objective", QuestID: 3145, Reason: "ready",
	})
	qs, _ := store.Quests(ctx, account, role.ID)
	findQ := func(list []storage.QuestState, id uint16) (storage.QuestState, bool) {
		for _, q := range list {
			if q.ID == id {
				return q, true
			}
		}
		return storage.QuestState{}, false
	}
	if q3145, ok := findQ(qs, 3145); !ok || q3145.Status != "accepted" || q3145.Progress != 0 {
		t.Fatalf("quest 3145 objective not settled: %+v", qs)
	}
	runJob("55555555555555555555555555555553", CharacterOp{
		CharacterID: role.ID, Action: "quest", Op: "finish", QuestID: 3145, Reason: "finish",
	})
	qs, _ = store.Quests(ctx, account, role.ID)
	if q3145, ok := findQ(qs, 3145); !ok || q3145.Status != "completed" {
		t.Fatalf("quest 3145 not completed: %+v", qs)
	}
	recEpic := runJob("55555555555555555555555555555554", CharacterOp{
		CharacterID: role.ID, Action: "quest", Op: "complete_epic_to_level", MaxLevel: 10, Reason: "skip epic",
	})
	if recEpic.Affected == 0 {
		t.Fatalf("expected epic quests completed, got 0")
	}
	runJob("55555555555555555555555555555555", CharacterOp{
		CharacterID: role.ID, Action: "quest", Op: "abandon", QuestID: 3145, Reason: "reset",
	})
	qs, _ = store.Quests(ctx, account, role.ID)
	for _, q := range qs {
		if q.ID == 3145 {
			t.Fatalf("quest 3145 was not abandoned")
		}
	}
}

func TestGMLevelSyncAndAwakening3ResetSyncTPAndSPDiscount(t *testing.T) {
	svc, store, account, role, _ := setupCharacterOpHarness(t)
	ctx := context.Background()

	// Level 100 with SyncSP=true and TP=nil must sync base TP to 51.
	rec, applied, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-gm-lv100-sync-tp",
		AccountID:   account,
		CharacterID: role.ID,
		Action:      "level",
		Level:       100,
		SyncSP:      true,
		Reason:      "gm boost lv100",
	})
	if err != nil || !applied {
		t.Fatalf("level 100 SyncSP failed: applied=%v err=%v", applied, err)
	}
	if rec.TP != 51 {
		t.Fatalf("expected receipt TP=51 at Lv.100, got %d", rec.TP)
	}
	live, err := store.LiveCharacter(account, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	var st character.State
	if err := json.Unmarshal(live.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.TechniquePoints != [2]uint16{51, 51} {
		t.Fatalf("expected TechniquePoints=[51 51], got %+v", st.TechniquePoints)
	}

	// Zero out TP to simulate a legacy save, then run Awakening=3 + ResetSkills=true.
	zeroTP := 0
	if _, _, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-gm-zero-tp",
		AccountID:   account,
		CharacterID: role.ID,
		Action:      "level",
		TP:          &zeroTP,
		Reason:      "zero tp",
	}); err != nil {
		t.Fatal(err)
	}
	awk3 := 3
	if _, _, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-gm-awk3-reset",
		AccountID:   account,
		CharacterID: role.ID,
		Action:      "advancement",
		Advancement: 1,
		Awakening:   &awk3,
		ResetSkills: true,
		Reason:      "gm awk3 reset",
	}); err != nil {
		t.Fatal(err)
	}
	live, err = store.LiveCharacter(account, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	var after character.State
	if err := json.Unmarshal(live.State, &after); err != nil {
		t.Fatal(err)
	}
	if after.TechniquePoints != [2]uint16{51, 51} {
		t.Fatalf("expected ResetSkills to restore TP=[51 51], got %+v", after.TechniquePoints)
	}
	if !after.SPDiscountUnlocked {
		t.Fatal("expected SPDiscountUnlocked=true after Awakening=3")
	}
}

func TestGMMaxLevelClearThenAdvanceAssaultLifecycle(t *testing.T) {
	svc, store, account, _, _ := setupCharacterOpHarness(t)
	ctx := context.Background()
	cfg := filepath.Join("..", "..", "configs", "us100")
	learn, err := character.LoadLearningCatalog(filepath.Join(cfg, "skills.generated.json"), svc.Characters.Catalog.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	svc.Characters.Learning = learn
	svc.Characters.V224 = true
	svc.Quests.Learning = learn

	p2 := svc.Characters.Catalog.Professions[2]
	initState, err := json.Marshal(character.State{
		Level:         1,
		Attributes:    p2.InitialAttributes,
		InitialSkills: p2.InitialSkills,
		SourcePath:    p2.Path,
		SourceSHA256:  p2.RawSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "AssaultGM52",
		Profession:    2,
		ConfigVersion: svc.Characters.Catalog.Source.Checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	// Step 1: GM Level -> 100 unlocks all 3 special equip slots (0x13) and completes Q649/Q650/Q2636.
	recLv, applied, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-char52-lv100",
		AccountID:   account,
		CharacterID: role.ID,
		Action:      "level",
		Level:       100,
		SyncSP:      true,
		Reason:      "gm lv100",
	})
	if err != nil || !applied || recLv.TP != 51 {
		t.Fatalf("GM level 100 failed: rec=%+v applied=%v err=%v", recLv, applied, err)
	}
	live, err := store.LiveCharacter(account, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	var st character.State
	if err := json.Unmarshal(live.State, &st); err != nil {
		t.Fatal(err)
	}
	wantSlots := character.SlotExpansionSubEquip | character.SlotExpansionMagicStone | character.SlotExpansionEarring
	if st.SlotExpansionMask != wantSlots {
		t.Fatalf("expected SlotExpansionMask=0x%02x, got 0x%02x", wantSlots, st.SlotExpansionMask)
	}
	doneAfterLv, err := svc.Quests.Completed(ctx, live)
	if err != nil {
		t.Fatal(err)
	}
	for _, qid := range []uint32{674, 649, 675, 650, 2635, 2636} {
		if !slices.Contains(doneAfterLv, qid) {
			t.Fatalf("expected slot unlock quest %d completed after GM Lv.100", qid)
		}
	}

	// Step 2: Clear quests while still base class (adv=0, awk=0).
	if _, err := svc.Quests.ClearEligibleQuestsWithState(ctx, live, 0, false); err != nil {
		t.Fatalf("ClearEligibleQuestsWithState: %v", err)
	}

	// Step 3: GM Advance to branch 5 (Assault) + Awakening 3 + ResetSkills.
	awk3 := 3
	if _, _, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-char52-adv5-awk3",
		AccountID:   account,
		CharacterID: role.ID,
		Action:      "advancement",
		Advancement: 5,
		Awakening:   &awk3,
		ResetSkills: true,
		Reason:      "gm adv5 awk3",
	}); err != nil {
		t.Fatalf("GM adv5 awk3 failed: %v", err)
	}
	live, err = store.LiveCharacter(account, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(live.State, &st); err != nil {
		t.Fatal(err)
	}
	if !st.SPDiscountUnlocked {
		t.Fatal("expected SPDiscountUnlocked=true")
	}
	if st.TechniquePoints != [2]uint16{51, 51} {
		t.Fatalf("expected TP=[51 51], got %+v", st.TechniquePoints)
	}
	done, err := svc.Quests.Completed(ctx, live)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(done, 6413) {
		t.Fatal("expected Q6413 completed after GM Awakening=3")
	}
	if slices.Contains(done, 12313) {
		t.Fatal("must not complete conflicting Q12313 alongside Q6413")
	}
	// Available list must NOT offer redundant slot expansion, awakening <= 3, or SP discount quests.
	avail, err := svc.Quests.Available(ctx, live)
	if err != nil {
		t.Fatal(err)
	}
	idx := svc.Quests.Index()
	for _, qid := range avail {
		en := idx.Entries[qid]
		if en == nil {
			continue
		}
		if en.AwakeningReward > 0 && en.AwakeningReward <= st.Awakening {
			t.Fatalf("redundant awakening quest %d (reward=%d) still available at awk=%d", qid, en.AwakeningReward, st.Awakening)
		}
		if en.SlotExpansionReward != 0 && st.SlotExpansionMask&en.SlotExpansionReward == en.SlotExpansionReward {
			t.Fatalf("redundant slot expansion quest %d still available", qid)
		}
		if en.UnlocksSPDiscount {
			t.Fatalf("redundant SP discount quest %d still available", qid)
		}
	}

	// Step 4: Batch skill learning containing normal 378 + auto/discounted 379, 381 must succeed.
	req := protocol.SkillPurchase{
		Tree: 0,
		Entries: []protocol.SkillPurchaseEntry{
			{ID: 378, Delta: 1, Refund: 0},
			{ID: 379, Delta: 1, Refund: 0},
			{ID: 381, Delta: 1, Refund: 0},
		},
	}
	saved, applied, err := svc.Characters.Learn(ctx, live, "gm-char52-batch-learn", req)
	if err != nil || !applied {
		t.Fatalf("batch Learn after GM lifecycle failed: applied=%v err=%v", applied, err)
	}
	if resp, err := svc.Characters.LearningResponse(saved, req); err != nil || len(resp) == 0 {
		t.Fatalf("LearningResponse after GM lifecycle failed: len=%d err=%v", len(resp), err)
	}
}

func TestGMCompleteEpicToLevelRespectsOrderConflictsAndSlots(t *testing.T) {
	svc, store, account, role, _ := setupCharacterOpHarness(t)
	ctx := context.Background()

	// Add an orphaned accepted [sub] quest or check epic chain + slots at MaxLevel=100.
	rec, applied, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-epic-to-100",
		AccountID:   account,
		CharacterID: role.ID,
		Action:      "quest",
		Op:          "complete_epic_to_level",
		MaxLevel:    100,
		Reason:      "skip epic to 100",
	})
	if err != nil || !applied || rec.Affected == 0 {
		t.Fatalf("complete_epic_to_level(100) failed: rec=%+v applied=%v err=%v", rec, applied, err)
	}
	live, err := store.LiveCharacter(account, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	var st character.State
	if err := json.Unmarshal(live.State, &st); err != nil {
		t.Fatal(err)
	}
	wantSlots := character.SlotExpansionSubEquip | character.SlotExpansionMagicStone | character.SlotExpansionEarring
	if st.SlotExpansionMask != wantSlots {
		t.Fatalf("expected SlotExpansionMask=0x%02x after epic skip 100, got 0x%02x", wantSlots, st.SlotExpansionMask)
	}
	done, err := svc.Quests.Completed(ctx, live)
	if err != nil {
		t.Fatal(err)
	}
	doneSet := make(map[uint16]bool, len(done))
	for _, id := range done {
		doneSet[uint16(id)] = true
	}
	idx := svc.Quests.Index()
	for id := range doneSet {
		en := idx.Entries[uint32(id)]
		if en == nil {
			continue
		}
		for _, cid := range en.Links.Conflicts {
			if doneSet[cid] {
				t.Fatalf("mutually conflicting quests %d and %d both completed by complete_epic_to_level", id, cid)
			}
		}
	}
}

func TestGMAdvancementWithoutResetPreservesPvPSkills(t *testing.T) {
	svc, store, account, role, _ := setupCharacterOpHarness(t)
	ctx := context.Background()
	learn, err := character.LoadLearningCatalog(filepath.Join("..", "..", "configs", "us100", "skills.generated.json"), svc.Characters.Catalog.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	svc.Characters.Learning = learn

	// Raise level to 60 without syncing TP, then establish isolated PvP skill state with zero TP.
	zeroTP := 0
	if _, _, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-pvp-keep-lvl60",
		AccountID:   account,
		CharacterID: role.ID,
		Action:      "level",
		Level:       60,
		SyncSP:      true,
		TP:          &zeroTP,
	}); err != nil {
		t.Fatalf("level 60 op failed: %v", err)
	}
	live, err := store.LiveCharacter(account, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	live, _, err = svc.Characters.LearnPvP(ctx, live, "pvp-learn-before-gm-adv", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 20, Delta: 1}},
	})
	if err != nil {
		t.Fatalf("LearnPvP failed: %v", err)
	}

	// Advancement with ResetSkills=false must backfill zero TP without wiping PvPSkills.
	awk := 1
	if _, _, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-pvp-keep-adv1",
		AccountID:   account,
		CharacterID: role.ID,
		Action:      "advancement",
		Advancement: 1,
		Awakening:   &awk,
		ResetSkills: false,
	}); err != nil {
		t.Fatalf("advancement op failed: %v", err)
	}
	after, err := store.LiveCharacter(account, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	var st character.State
	if err := json.Unmarshal(after.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.PvPSkills == nil || st.PvPSkills.LearnedSkills[0][20] != 1 {
		t.Fatalf("GM advancement(ResetSkills=false) wiped PvPSkills: %+v", st.PvPSkills)
	}
	wantTP := character.BaseTPForLevel(60)
	if st.TechniquePoints != [2]uint16{wantTP, wantTP} || st.PvPSkills.TechniquePoints != [2]uint16{wantTP, wantTP} {
		t.Fatalf("expected TP backfilled to %d for PvE and PvP, got pve=%v pvp=%v", wantTP, st.TechniquePoints, st.PvPSkills.TechniquePoints)
	}
}
