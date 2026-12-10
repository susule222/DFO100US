package quest

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

func setupNonEpicQuestHarness(t *testing.T) (*storage.Store, *Service, catalog.Characters, *character.ProgressionService, catalog.QuestCatalog) {
	t.Helper()
	dir := filepath.Join("..", "..", "configs", "us100")
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "non_epic_quest.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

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
	return store, svc, prof, progSvc, qc
}

func TestAllNonEpicQuestsUnblocked(t *testing.T) {
	qc, err := catalog.LoadQuests(filepath.Join("..", "..", "configs", "us100", "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	idx := BuildIndex(qc)
	// Malformed legacy [title] rows in PVF with broken objective shapes:
	// 6581/6583 ([seeking] [-7, N]), 6705/6710 ([hunt enemy] negative target), 6758 ([clear a dungeon] empty).
	malformedPVF := map[uint32]bool{
		6581: true, 6583: true, 6705: true, 6710: true, 6758: true,
	}
	blocked := map[uint32]string{}
	for _, id := range idx.Ordered {
		en := idx.Entries[id]
		if en.Grade == "[epic]" || en.Grade == "[invisible]" || len(qc.Quests[id].Pending) > 0 || malformedPVF[id] {
			continue
		}
		if en.Implemented && en.RewardUsable && en.GrowUsable && en.Unverified == "" {
			continue
		}
		// Only creature-evolution / creature-level restricted quests, quests
		// referencing removed [main quest] parents, and expired historical
		// [event] quests stay unverified.
		if en.Unverified == "[creature kind]" || en.Unverified == "[creature level]" || en.Unverified == "[main quest]" || en.Unverified == "[event]" {
			continue
		}
		blocked[id] = fmt.Sprintf("grade=%s kind=%s impl=%v reward=%v grow=%v unverified=%q",
			en.Grade, en.Kind, en.Implemented, en.RewardUsable, en.GrowUsable, en.Unverified)
	}
	if len(blocked) > 0 {
		t.Fatalf("expected all non-epic non-creature quests to be unblocked, still blocked (%d): %v", len(blocked), blocked)
	}
	for _, want := range []uint32{355, 2702, 6423, 7017, 13036, 12476, 13031, 13747} {
		en := idx.Entries[want]
		if en == nil || !en.Implemented || !en.RewardUsable || !en.GrowUsable || en.Unverified != "" {
			t.Fatalf("expected non-epic quest %d unblocked, got %+v", want, en)
		}
	}
	for _, expired := range []uint32{9644, 9649, 9700, 8568, 9590, 9690} {
		en := idx.Entries[expired]
		if en == nil || en.Unverified != "[event]" {
			t.Fatalf("expected historical event quest %d gated with [event], got %+v", expired, en)
		}
	}
}

func TestNonEpicQuestLifecycleEndToEnd(t *testing.T) {
	ctx := context.Background()
	store, svc, prof, progSvc, qc := setupNonEpicQuestHarness(t)
	accID, err := store.DevelopmentAccount(ctx, "non_epic_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	initState := character.State{
		Level:         95,
		Experience:    progSvc.Catalog.Thresholds[93],
		Advancement:   1,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}
	rawState, err := json.Marshal(initState)
	if err != nil {
		t.Fatal(err)
	}
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    500000,
		Items: []inventory.BagItem{
			{Slot: 121, Template: 3037, Amount: 200},
			{Slot: 122, Template: 3033, Amount: 100},
			{Slot: 123, Template: 3036, Amount: 100},
			{Slot: 124, Template: 50003099, Amount: 100},
		},
	}
	rawState, err = inventory.SaveBag(rawState, bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "OtherQuestsRunner",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}

	// Pre-complete prerequisite chains for Q649 (674), Q2674 (2673), Q13742 (13741).
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		for _, pre := range []uint16{674, 2673, 13741} {
			if e := tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, pre), map[string]any{
				"character_id":   role.ID,
				"quest_id":       pre,
				"config_version": qc.Source.Checksum,
				"status":         "completed",
				"completed_at":   "2026-11-28T00:00:00Z",
			}); e != nil {
				return e
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Verify Available() includes representative non-epic grades and excludes expired event quests.
	avail, err := svc.Available(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []uint32{2702, 649, 2674, 355, 3102, 13742, 6171} {
		if !slices.Contains(avail, want) {
			t.Fatalf("expected non-epic quest %d in Available(), got len=%d", want, len(avail))
		}
	}
	for _, blocked := range []uint32{9644, 9649, 9700, 8568, 9590} {
		if slices.Contains(avail, blocked) {
			t.Fatalf("expected expired event quest %d excluded from Available()", blocked)
		}
	}

	// 1. [common unique] + [exception filter]=character + [reward type]=[expert job]: Q2702.
	qs, err := svc.Accept(ctx, role, 2702)
	if err != nil {
		t.Fatalf("Accept 2702: %v", err)
	}
	if qs.Progress != 1 {
		t.Fatalf("Q2702 expected initial progress 1, got %d", qs.Progress)
	}
	if _, err := svc.RefreshLedger(ctx, role); err != nil {
		t.Fatal(err)
	}
	fin2702, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 2702, Option: 1, RewardSelection: 65535})
	if err != nil || !fin2702.Applied {
		t.Fatalf("Finish 2702 failed: err=%v applied=%v", err, fin2702.Applied)
	}
	if fin2702.Receipt.ExpertJob != 1 {
		t.Fatalf("Finish 2702 ExpertJob=%d, want 1", fin2702.Receipt.ExpertJob)
	}
	var ejState character.State
	if err := json.Unmarshal(fin2702.Role.State, &ejState); err != nil || ejState.ExpertJob != 1 {
		t.Fatalf("expected persisted State.ExpertJob=1 after 2702, got %+v err=%v", ejState.ExpertJob, err)
	}
	role = fin2702.Role

	// 2. [side] + [reward type]=[slot expansion]: Q649.
	if _, err := svc.Accept(ctx, role, 649); err != nil {
		t.Fatalf("Accept 649: %v", err)
	}
	if _, err := svc.RefreshLedger(ctx, role); err != nil {
		t.Fatal(err)
	}
	fin649, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 649, Option: 1, RewardSelection: 65535})
	if err != nil || !fin649.Applied {
		t.Fatalf("Finish 649 failed: err=%v applied=%v", err, fin649.Applied)
	}
	role = fin649.Role

	// 3. [side] + [custom multi condition] + [reward type]=[tp] (Q2674) -> [mission] [clear multi quest] (Q355).
	if qs, err := svc.Accept(ctx, role, 2674); err != nil || qs.Progress != 0 {
		t.Fatalf("Accept 2674 failed: qs=%+v err=%v", qs, err)
	}
	if _, err := svc.Accept(ctx, role, 355); err != nil {
		t.Fatalf("Accept 355: %v", err)
	}
	fin2674, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 2674, Option: 1, RewardSelection: 65535})
	if err != nil || !fin2674.Applied {
		t.Fatalf("Finish 2674 failed: err=%v applied=%v", err, fin2674.Applied)
	}
	role = fin2674.Role
	var charState character.State
	if err := json.Unmarshal(role.State, &charState); err != nil {
		t.Fatal(err)
	}
	if charState.TechniquePoints[0] < 2 || charState.TechniquePoints[1] < 2 {
		t.Fatalf("expected Q2674 to grant TP, got %+v", charState.TechniquePoints)
	}
	if _, err := svc.RefreshLedger(ctx, role); err != nil {
		t.Fatal(err)
	}
	fin355, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 355, Option: 1, RewardSelection: 65535})
	if err != nil || !fin355.Applied {
		t.Fatalf("Finish 355 after 2674 failed: err=%v applied=%v", err, fin355.Applied)
	}
	role = fin355.Role

	// 4. [side] + [account quest] + [play only]: Q3102.
	if qs, err := svc.Accept(ctx, role, 3102); err != nil || qs.Progress != 0 {
		t.Fatalf("Accept 3102 failed: qs=%+v err=%v", qs, err)
	}
	fin3102, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 3102, Option: 1, RewardSelection: 65535})
	if err != nil || !fin3102.Applied {
		t.Fatalf("Finish 3102 failed: err=%v applied=%v", err, fin3102.Applied)
	}
	role = fin3102.Role

	// 5. [side] [clear elvenmere dungeon]: Q13742.
	if _, err := svc.Accept(ctx, role, 13742); err != nil {
		t.Fatalf("Accept 13742: %v", err)
	}
	clear4130 := &dungeon.Session{
		RunID:      "000000000000000000000000000000b2",
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 4130},
		Room:       catalog.DungeonRoom{Map: 41301, Boss: true},
		Monsters:   []protocol.DungeonMonster{{Entity: 4096, Rank: 3}},
		Dead:       map[uint16]bool{4096: true},
	}
	_ = clear4130.BossCheck(protocol.BossCheckRequest{Actor: role.WireID, Target: 4096}, role.WireID)
	active, err := svc.MapClear(ctx, role, clear4130, qc.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	var ready13742 bool
	for _, q := range active {
		if q.ID == 13742 && q.Progress == 0 {
			ready13742 = true
		}
	}
	if !ready13742 {
		t.Fatalf("expected 13742 ready after dungeon clear")
	}
	fin13742, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 13742, Option: 1, RewardSelection: 65535})
	if err != nil || !fin13742.Applied {
		t.Fatalf("Finish 13742 failed: err=%v applied=%v", err, fin13742.Applied)
	}
	role = fin13742.Role

	// 6. [op hope mission] + [reward type]=[operation hope]: Q6171 grants 10307438 x60.
	if _, err := svc.Accept(ctx, role, 6171); err != nil {
		t.Fatalf("Accept 6171: %v", err)
	}
	killHope := &dungeon.Session{
		RunID:      "000000000000000000000000000000b3",
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 8523},
		Room:       catalog.DungeonRoom{Map: 85231},
		Monsters:   []protocol.DungeonMonster{{Entity: 1001, Template: 109006519}},
		Dead:       map[uint16]bool{1001: true},
	}
	if changed, err := svc.MonsterKilled(ctx, role, killHope, 1001); err != nil || !changed {
		t.Fatalf("MonsterKilled 6171 failed: changed=%v err=%v", changed, err)
	}
	fin6171, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 6171, Option: 1, RewardSelection: 65535})
	if err != nil || !fin6171.Applied {
		t.Fatalf("Finish 6171 failed: err=%v applied=%v", err, fin6171.Applied)
	}
	if len(fin6171.Receipt.Items) == 0 || fin6171.Receipt.Items[0].Template != 10307438 || fin6171.Receipt.Items[0].Amount != 60 {
		t.Fatalf("expected Q6171 reward 10307438 x60, got %+v", fin6171.Receipt.Items)
	}
	role = fin6171.Role

	// 7. [achievement] awakening quest (Q159 for Priest Grow=4, Q3427..Q158 pre-completed)
	//    and [auto daily mission] -4/-2 5-cell hunt quest (Q13036, Lv.50-53).
	var priestProf byte
	for k, v := range prof.Professions {
		if v.Job == "[priest]" {
			priestProf = k
			break
		}
	}
	priestP := prof.Professions[priestProf]
	priestState := character.State{
		Level:         50,
		Experience:    progSvc.Catalog.Thresholds[48],
		Advancement:   4,
		Awakening:     0,
		SourceSHA256:  priestP.RawSHA256,
		Attributes:    priestP.InitialAttributes,
		InitialSkills: priestP.InitialSkills,
	}
	rawPriest, _ := json.Marshal(priestState)
	rawPriest, _ = inventory.SaveBag(rawPriest, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 121, Template: 3052, Amount: 10}},
	})
	priest, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "AwakeningPriest",
		Profession:    priestProf,
		ConfigVersion: qc.Source.Checksum,
		State:         rawPriest,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", priest.ID, 158), map[string]any{
			"character_id":   priest.ID,
			"quest_id":       158,
			"config_version": qc.Source.Checksum,
			"status":         "completed",
			"completed_at":   "2026-11-28T00:00:00Z",
		})
	}); err != nil {
		t.Fatal(err)
	}
	pAvail, err := svc.Available(ctx, priest)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pAvail, 159) {
		t.Fatalf("expected [achievement] awakening quest 159 in Available(), got %v", pAvail)
	}
	if _, err := svc.Accept(ctx, priest, 159); err != nil {
		t.Fatalf("Accept 159: %v", err)
	}
	if _, err := svc.RefreshLedger(ctx, priest); err != nil {
		t.Fatal(err)
	}
	fin159, err := svc.Finish(ctx, priest, protocol.QuestSubmitRequest{ID: 159, Option: 1, RewardSelection: 65535})
	if err != nil || !fin159.Applied || fin159.Receipt.Awakening != 1 {
		t.Fatalf("Finish 159 failed: err=%v applied=%v awk=%d", err, fin159.Applied, fin159.Receipt.Awakening)
	}
	qs13036, err := svc.Accept(ctx, priest, 13036)
	if err != nil || qs13036.Progress == 0 {
		t.Fatalf("Accept 13036 failed: qs=%+v err=%v", qs13036, err)
	}
	killAny := &dungeon.Session{
		RunID:      "000000000000000000000000000000b4",
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 4130},
		Room:       catalog.DungeonRoom{Map: 41302},
		Monsters:   []protocol.DungeonMonster{{Entity: 2001, Template: 999999}},
		Dead:       map[uint16]bool{2001: true},
	}
	if changed, err := svc.MonsterKilled(ctx, priest, killAny, 2001); err != nil || !changed {
		t.Fatalf("MonsterKilled 13036 failed: changed=%v err=%v", changed, err)
	}
	activeAfterKill, err := svc.Active(ctx, priest)
	if err != nil {
		t.Fatal(err)
	}
	var after13036 uint32
	for _, q := range activeAfterKill {
		if q.ID == 13036 {
			after13036 = q.Progress
		}
	}
	if after13036 != qs13036.Progress-1 {
		t.Fatalf("expected Q13036 progress %d -> %d, got %d", qs13036.Progress, qs13036.Progress-1, after13036)
	}
}

func TestDailyQuestResetsNextDay(t *testing.T) {
	ctx := context.Background()
	store, svc, prof, progSvc, qc := setupNonEpicQuestHarness(t)
	accID, err := store.DevelopmentAccount(ctx, "daily_reset_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	rawState, _ := json.Marshal(character.State{
		Level:         50,
		Experience:    progSvc.Catalog.Thresholds[48],
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	rawState, _ = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1"})
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "DailyRunner",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}

	// Q13036 completed on an earlier UTC day must reappear in Available() and be re-acceptable.
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, 13036), map[string]any{
			"character_id":   role.ID,
			"quest_id":       13036,
			"config_version": qc.Source.Checksum,
			"progress_model": HuntMonster,
			"status":         "completed",
			"completed_at":   "2020-01-01T00:00:00Z",
		})
	}); err != nil {
		t.Fatal(err)
	}
	avail, err := svc.Available(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(avail, 13036) {
		t.Fatalf("expected yesterday's daily quest 13036 to be offered again today")
	}
	if qs, err := svc.Accept(ctx, role, 13036); err != nil || qs.Status != "accepted" || qs.Progress == 0 {
		t.Fatalf("re-Accept 13036 after daily reset failed: qs=%+v err=%v", qs, err)
	}

	// Complete today -> should NOT appear in Available() or re-accept on the same UTC day.
	if _, err := store.CompleteQuestObjective(ctx, role.AccountID, role.ID, 13036, qc.Source.Checksum, HuntMonster); err != nil {
		t.Fatal(err)
	}
	fin, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 13036, Option: 1, RewardSelection: 65535})
	if err != nil || !fin.Applied {
		t.Fatalf("Finish 13036 failed: err=%v applied=%v", err, fin.Applied)
	}
	availToday, err := svc.Available(ctx, fin.Role)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(availToday, 13036) {
		t.Fatalf("expected daily quest 13036 finished today not to be re-offered on same UTC day")
	}
	if _, err := svc.Accept(ctx, fin.Role, 13036); err == nil {
		t.Fatalf("expected same-day re-accept of daily quest 13036 to be refused")
	}
}

func TestExpiredEventQuestsFilteredFromAvailableAcceptAndActive(t *testing.T) {
	ctx := context.Background()
	store, svc, prof, progSvc, qc := setupNonEpicQuestHarness(t)
	accID, err := store.DevelopmentAccount(ctx, "expired_event_filter_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	rawState, _ := json.Marshal(character.State{
		Level:         50,
		Experience:    progSvc.Catalog.Thresholds[48],
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	rawState, _ = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1"})
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "LegacySaveRole",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}

	// Pre-complete 13741 and accept valid quest 13742.
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		if e := tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, 13741), map[string]any{
			"character_id":   role.ID,
			"quest_id":       13741,
			"config_version": qc.Source.Checksum,
			"status":         "completed",
			"completed_at":   "2026-11-28T00:00:00Z",
		}); e != nil {
			return e
		}
		for _, legacyID := range []uint32{9644, 9649, 9700} {
			initial, model, e := InitialProgress(qc.Quests[legacyID])
			if e != nil {
				return e
			}
			if e := tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, legacyID), map[string]any{
				"character_id":   role.ID,
				"quest_id":       legacyID,
				"config_version": qc.Source.Checksum,
				"progress_model": model,
				"progress":       initial,
				"status":         "accepted",
			}); e != nil {
				return e
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Accept(ctx, role, 13742); err != nil {
		t.Fatalf("Accept 13742: %v", err)
	}

	avail, err := svc.Available(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	for _, blocked := range []uint32{9644, 9649, 9700, 8568, 9590, 9690} {
		if slices.Contains(avail, blocked) {
			t.Fatalf("expected expired event quest %d excluded from Available()", blocked)
		}
	}

	for _, blocked := range []uint16{9644, 9649, 9700} {
		if _, err := svc.Accept(ctx, role, blocked); err == nil {
			t.Fatalf("expected Accept(%d) to reject expired [event] quest", blocked)
		}
	}

	active, err := svc.Active(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	var found13742 bool
	for _, q := range active {
		if q.ID == 13742 {
			found13742 = true
		}
		if q.ID == 9644 || q.ID == 9649 || q.ID == 9700 {
			t.Fatalf("expected legacy expired event quest %d filtered from Active(), got %+v", q.ID, active)
		}
	}
	if !found13742 {
		t.Fatalf("expected valid accepted quest 13742 in Active(), got %+v", active)
	}
}

func TestExpertJobQuestPersistsAndBackfillsEntryBasicProbe(t *testing.T) {
	ctx := context.Background()
	store, svc, prof, progSvc, qc := setupNonEpicQuestHarness(t)
	accID, err := store.DevelopmentAccount(ctx, "expert_job_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	initState := character.State{
		Level:         25,
		Experience:    progSvc.Catalog.Thresholds[23],
		Advancement:   1,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}
	rawState, _ := json.Marshal(initState)
	rawState, _ = inventory.SaveBag(rawState, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 121, Template: 3037, Amount: 200}},
	})
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "AnimatorFresh",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	// 1. Finishing Q2712 (Animator) sets Receipt.ExpertJob=4 and persists State.ExpertJob=4.
	if _, err := svc.Accept(ctx, role, 2712); err != nil {
		t.Fatalf("Accept 2712: %v", err)
	}
	if _, err := svc.RefreshLedger(ctx, role); err != nil {
		t.Fatal(err)
	}
	fin2712, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 2712, Option: 1, RewardSelection: 65535})
	if err != nil || !fin2712.Applied || fin2712.Receipt.ExpertJob != 4 {
		t.Fatalf("Finish 2712 failed: err=%v applied=%v expertJob=%d", err, fin2712.Applied, fin2712.Receipt.ExpertJob)
	}
	var st character.State
	if err := json.Unmarshal(fin2712.Role.State, &st); err != nil || st.ExpertJob != 4 || st.ExpertJobExp != 0 {
		t.Fatalf("expected State.ExpertJob=4 ExpertJobExp=0, got %d/%d err=%v", st.ExpertJob, st.ExpertJobExp, err)
	}

	// 2. Legacy character with State.ExpertJob=0 and completed quest 2712 gets ExpertJob=4 in EntryBasicProbe.
	legacy, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "LegacyAnim",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	legacy.WireID = 11
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", legacy.ID, 2712), map[string]any{
			"character_id":   legacy.ID,
			"quest_id":       2712,
			"config_version": qc.Source.Checksum,
			"status":         "completed",
			"completed_at":   "2026-11-29T12:28:52Z",
		})
	}); err != nil {
		t.Fatal(err)
	}
	charSvc := &character.Service{Store: store, Catalog: prof}
	noti2, err := charSvc.EntryBasicProbe(legacy, [2]byte{1, 10})
	if err != nil {
		t.Fatal(err)
	}
	if got := noti2[201+len(legacy.Name)]; got != 4 {
		t.Fatalf("legacy EntryBasicProbe expertJob at %d = %d, want 4", 201+len(legacy.Name), got)
	}
	if gotExp := binary.LittleEndian.Uint32(noti2[202+len(legacy.Name) : 206+len(legacy.Name)]); gotExp != 0 {
		t.Fatalf("legacy EntryBasicProbe expertJobExp = %d, want 0", gotExp)
	}
}

func TestQuest355AlbertStealSkillSoloPvE(t *testing.T) {
	ctx := context.Background()
	store, svc, prof, progSvc, qc := setupNonEpicQuestHarness(t)
	accID, err := store.DevelopmentAccount(ctx, "albert_355_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	initState := character.State{
		Level:         35,
		Experience:    progSvc.Catalog.Thresholds[33],
		Advancement:   5,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}
	rawState, err := json.Marshal(initState)
	if err != nil {
		t.Fatal(err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "Lv35Ghostblade",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}

	avail, err := svc.Available(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(avail, 355) {
		t.Fatalf("expected Q355 in Lv.35 Available()")
	}

	qs, err := svc.Accept(ctx, role, 355)
	if err != nil {
		t.Fatalf("Accept 355: %v", err)
	}
	if qs.Progress != 1 || qs.ProgressModel != ClearNamedQuest {
		t.Fatalf("Accept 355 unexpected state: %+v", qs)
	}

	// RefreshLedger must settle Q355 immediately because its child Q2674 lives
	// in n_quest/pvp/ (Town 10 Fair_PVP, unreachable in solo PvE).
	advanced, err := svc.RefreshLedger(ctx, role)
	if err != nil {
		t.Fatalf("RefreshLedger: %v", err)
	}
	if !slices.Contains(advanced, 355) {
		t.Fatalf("expected RefreshLedger to advance Q355, got %v", advanced)
	}

	active, err := svc.Active(ctx, role)
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if len(active) != 1 || active[0].ID != 355 || active[0].Progress != 0 {
		t.Fatalf("expected active Q355 with progress=0, got %+v", active)
	}

	fin, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 355, Option: 1, RewardSelection: 65535})
	if err != nil || !fin.Applied {
		t.Fatalf("Finish 355 failed: err=%v applied=%v", err, fin.Applied)
	}
	if fin.Receipt.Gold == 0 {
		t.Fatalf("expected non-zero gold reward for Q355, got %+v", fin.Receipt)
	}

	// Non-PvP ClearNamedQuest (Q3146 -> 3157, 3054) must remain strictly gated.
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", fin.Role.ID, 4873), map[string]any{
			"character_id":   fin.Role.ID,
			"quest_id":       4873,
			"config_version": qc.Source.Checksum,
			"status":         "completed",
			"completed_at":   "2026-12-04T00:00:00Z",
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Accept(ctx, fin.Role, 3146); err != nil {
		t.Fatalf("Accept 3146: %v", err)
	}
	adv2, err := svc.RefreshLedger(ctx, fin.Role)
	if err != nil {
		t.Fatalf("RefreshLedger 3146: %v", err)
	}
	if slices.Contains(adv2, 3146) {
		t.Fatalf("non-PvP ClearNamedQuest Q3146 must not auto-settle without children completed")
	}
}

func TestLettersFromUnknownScenarioAndNormalClearNoDoubleCount(t *testing.T) {
	ctx := context.Background()
	store, svc, prof, progSvc, qc := setupNonEpicQuestHarness(t)
	accID, err := store.DevelopmentAccount(ctx, "letters_unknown_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	newLv47 := func(name string, slot int) storage.Character {
		st := character.State{
			Level:         47,
			Experience:    progSvc.Catalog.Thresholds[45],
			Advancement:   5,
			SourceSHA256:  p0.RawSHA256,
			Attributes:    p0.InitialAttributes,
			InitialSkills: p0.InitialSkills,
		}
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		raw, err = inventory.SaveBag(raw, inventory.Bag{Version: "ordinary-bag-v1"})
		if err != nil {
			t.Fatal(err)
		}
		c, err := store.CreateCharacter(ctx, storage.Character{
			AccountID:     accID,
			Name:          name,
			Profession:    0,
			ConfigVersion: qc.Source.Checksum,
			State:         raw,
		}, slot)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	role := newLv47("ScenarioGhost47", 17)
	qs3921, err := svc.Accept(ctx, role, 3921)
	if err != nil {
		t.Fatalf("Accept 3921: %v", err)
	}
	if qs3921.Progress != 2 || qs3921.ProgressModel != HuntMonster {
		t.Fatalf("Accept 3921 unexpected state: %+v", qs3921)
	}
	qs2948, err := svc.Accept(ctx, role, 2948)
	if err != nil {
		t.Fatalf("Accept 2948: %v", err)
	}
	if qs2948.Progress != 2 || qs2948.ProgressModel != HuntMonster {
		t.Fatalf("Accept 2948 unexpected state: %+v", qs2948)
	}

	findProgress := func(active []protocol.ActiveQuest, id uint16) uint32 {
		for _, q := range active {
			if q.ID == id {
				return q.Progress
			}
		}
		t.Fatalf("quest Q%d missing from active list %+v", id, active)
		return 0
	}

	// Scenario clear #1 in Golden Mine (Q3259): spawns boss 66417 instead of 65026.
	scenRun1 := &dungeon.Session{
		RunID:      "00000000000000000000000000000c01",
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 153},
		Maze:       catalog.DungeonMaze{Quest: 3259},
		Room:       catalog.DungeonRoom{Map: 70100, Boss: true},
		Monsters:   []protocol.DungeonMonster{{Entity: 4096, Template: 66417, Rank: 3}},
		Dead:       map[uint16]bool{4096: true},
	}
	if err := scenRun1.BossCheck(protocol.BossCheckRequest{Actor: role.WireID, Target: 4096}, role.WireID); err != nil {
		t.Fatalf("BossCheck scenRun1: %v", err)
	}
	if changed, err := svc.MonsterKilled(ctx, role, scenRun1, 4096); err != nil || changed {
		t.Fatalf("MonsterKilled 66417 unexpected changed=%v err=%v", changed, err)
	}
	active, err := svc.MapClear(ctx, role, scenRun1, qc.Source.Checksum)
	if err != nil {
		t.Fatalf("MapClear scenRun1: %v", err)
	}
	if got := findProgress(active, 3921); got != 1 {
		t.Fatalf("Q3921 progress after scenRun1 = %d, want 1", got)
	}
	// Duplicate MapClear on the same RunID must remain idempotent.
	active, err = svc.MapClear(ctx, role, scenRun1, qc.Source.Checksum)
	if err != nil {
		t.Fatalf("duplicate MapClear scenRun1: %v", err)
	}
	if got := findProgress(active, 3921); got != 1 {
		t.Fatalf("Q3921 progress after duplicate scenRun1 = %d, want 1", got)
	}

	// Scenario clear #2 in Golden Mine (Q3260): clears via passive object without killing 65026.
	scenRun2 := &dungeon.Session{
		RunID:      "00000000000000000000000000000c02",
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 153},
		Maze:       catalog.DungeonMaze{Quest: 3260},
		Room:       catalog.DungeonRoom{Map: 70107, Boss: true},
	}
	if !scenRun2.CompletePassiveBossRoom() {
		t.Fatalf("CompletePassiveBossRoom scenRun2 failed")
	}
	active, err = svc.MapClear(ctx, role, scenRun2, qc.Source.Checksum)
	if err != nil {
		t.Fatalf("MapClear scenRun2: %v", err)
	}
	if got := findProgress(active, 3921); got != 0 {
		t.Fatalf("Q3921 progress after scenRun2 = %d, want 0", got)
	}
	fin3921, err := svc.Finish(ctx, role, protocol.QuestSubmitRequest{ID: 3921, Option: 1, RewardSelection: 0})
	if err != nil || !fin3921.Applied {
		t.Fatalf("Finish 3921 failed: err=%v applied=%v", err, fin3921.Applied)
	}
	var gotHalidom bool
	for _, it := range fin3921.Receipt.Items {
		if it.Template == 101010775 {
			gotHalidom = true
		}
	}
	if !gotHalidom {
		t.Fatalf("expected Q3921 Swordman Halidom reward 101010775, got %+v", fin3921.Receipt.Items)
	}
	role = fin3921.Role

	// Scenario clear in Charnak Ridge (D40, Q3283) must decrement Q2948 even if
	// RecordQuestDungeonClear was already recorded on the same RunID.
	scenRun3 := &dungeon.Session{
		RunID:      "00000000000000000000000000000c03",
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 40},
		Maze:       catalog.DungeonMaze{Quest: 3283},
		Room:       catalog.DungeonRoom{Map: 92010, Boss: true},
		Monsters:   []protocol.DungeonMonster{{Entity: 4096, Template: 50085, Rank: 3}},
		Dead:       map[uint16]bool{4096: true},
	}
	if err := scenRun3.BossCheck(protocol.BossCheckRequest{Actor: role.WireID, Target: 4096}, role.WireID); err != nil {
		t.Fatalf("BossCheck scenRun3: %v", err)
	}
	if _, err := store.RecordQuestDungeonClear(ctx, role.AccountID, role.ID, scenRun3.RunID, scenRun3.Definition.ID, qc.Source.Checksum, ClearDungeon, nil); err != nil {
		t.Fatalf("pre-record ClearDungeon ledger: %v", err)
	}
	active, err = svc.MapClear(ctx, role, scenRun3, qc.Source.Checksum)
	if err != nil {
		t.Fatalf("MapClear scenRun3: %v", err)
	}
	if got := findProgress(active, 2948); got != 1 {
		t.Fatalf("Q2948 progress after scenRun3 = %d, want 1", got)
	}

	// Normal clear in Golden Mine killing exact boss 65026 must decrement only once
	// (MonsterKilled credits 2 -> 1; MapClear skips fallback via HasKilledTemplate).
	roleB := newLv47("NormalGhost47", 18)
	if _, err := svc.Accept(ctx, roleB, 3921); err != nil {
		t.Fatalf("Accept 3921 roleB: %v", err)
	}
	normalRun := &dungeon.Session{
		RunID:      "00000000000000000000000000000c04",
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 153},
		Maze:       catalog.DungeonMaze{Quest: 0},
		Room:       catalog.DungeonRoom{Map: 58863, Boss: true},
		Monsters:   []protocol.DungeonMonster{{Entity: 4096, Template: 65026, Rank: 3}},
		Dead:       map[uint16]bool{4096: true},
	}
	if err := normalRun.BossCheck(protocol.BossCheckRequest{Actor: roleB.WireID, Target: 4096}, roleB.WireID); err != nil {
		t.Fatalf("BossCheck normalRun: %v", err)
	}
	if changed, err := svc.MonsterKilled(ctx, roleB, normalRun, 4096); err != nil || !changed {
		t.Fatalf("MonsterKilled 65026 roleB failed: changed=%v err=%v", changed, err)
	}
	activeB, err := svc.MapClear(ctx, roleB, normalRun, qc.Source.Checksum)
	if err != nil {
		t.Fatalf("MapClear normalRun roleB: %v", err)
	}
	if got := findProgress(activeB, 3921); got != 1 {
		t.Fatalf("Q3921 normal clear double-counted: progress=%d, want 1", got)
	}
}
