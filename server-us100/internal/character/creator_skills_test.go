package character

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"testing"
)

func setupCreatorSkillService(t *testing.T, level, awakening byte) (context.Context, *Service, storage.Character) {
	t.Helper()
	ctx := context.Background()
	dir := filepath.Join("..", "..", "configs", "us100")
	cat, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	tree, err := LoadLearningCatalog(filepath.Join(dir, "skills.generated.json"), cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "creator_skills.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	svc := &Service{Store: store, Catalog: cat, Learning: tree, V224: true}
	acc, err := store.DevelopmentAccount(ctx, "creator_test")
	if err != nil {
		t.Fatal(err)
	}
	prof := cat.Professions[10]
	st := State{
		Level:           level,
		Advancement:     0,
		Awakening:       awakening,
		SkillPoints:     [2]uint16{20000, 20000},
		TechniquePoints: [2]uint16{51, 51},
		Attributes:      prof.InitialAttributes,
		InitialSkills:   prof.InitialSkills,
		SourcePath:      prof.Path,
		SourceSHA256:    prof.RawSHA256,
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acc,
		Name:          "CreatorTest",
		Profession:    10,
		ConfigVersion: cat.Source.Checksum,
		State:         raw,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 13
	return ctx, svc, role
}

func TestCreatorAllSkillsLearnRefundResetAndHotbarAcrossAwakenings(t *testing.T) {
	seriesByAwak := map[byte][]uint16{
		0: {250, 251, 252, 253, 255},
		1: {250, 251, 252, 253, 255, 276, 257, 265, 259, 261},
		2: {250, 251, 252, 253, 255, 276, 257, 265, 259, 261},
		3: {250, 251, 252, 253, 255, 276, 257, 265, 259, 261, 408, 410},
	}
	learnableByAwak := map[byte][]uint16{
		0: {131, 132, 133, 134, 135, 136, 137, 138, 248, 249, 267, 272, 275, 34, 70, 71, 72, 94, 139, 256, 269},
		1: {258, 260, 262, 266, 273, 274, 277, 278, 279, 280},
		2: {281, 282, 283},
		3: {407, 409, 411},
	}
	for _, awk := range []byte{0, 1, 2, 3} {
		ctx, svc, role := setupCreatorSkillService(t, 100, awk)
		var st State
		if err := json.Unmarshal(role.State, &st); err != nil {
			t.Fatal(err)
		}
		rows, err := svc.skillRows(role, st, 0)
		if err != nil {
			t.Fatalf("awk=%d skillRows: %v", awk, err)
		}
		byID := map[uint16]protocol.LearnedSkill{}
		for _, r := range rows {
			byID[r.ID] = r
		}
		for _, sid := range seriesByAwak[awk] {
			row, ok := byID[sid]
			if !ok || row.Level == 0 {
				t.Fatalf("awk=%d expected Creator series skill %d auto-granted, got %+v", awk, sid, row)
			}
			if row.Slot >= 14 {
				t.Fatalf("awk=%d expected Creator series skill %d on hotbar (0..13), got slot %d", awk, sid, row.Slot)
			}
		}

		// Verify moving a Series skill via CMD 28 persists across skillRows.
		moved, _, err := svc.MoveSkill(ctx, role, "move-251", protocol.SkillMove{Tree: 0, From: byte(byID[251].Slot), To: 13})
		if err != nil {
			t.Fatalf("awk=%d MoveSkill(251 -> 13): %v", awk, err)
		}
		role = moved
		var movedSt State
		_ = json.Unmarshal(role.State, &movedSt)
		movedRows, err := svc.skillRows(role, movedSt, 0)
		if err != nil {
			t.Fatal(err)
		}
		foundMoved := false
		for _, r := range movedRows {
			if r.ID == 251 && r.Slot == 13 {
				foundMoved = true
			}
		}
		if !foundMoved {
			t.Fatalf("awk=%d expected moved Creator series skill 251 to stay at slot 13", awk)
		}

		// Learn core/awakening/TP skills for this awakening stage.
		var entries []protocol.SkillPurchaseEntry
		for _, id := range learnableByAwak[awk] {
			entries = append(entries, protocol.SkillPurchaseEntry{ID: id, Delta: 1, Refund: 0})
		}
		// At Awakening 3, 262 is zero-SP auto-scaled; verify learning 407/409/411 succeeds.
		learned, _, err := svc.Learn(ctx, role, "learn-all", protocol.SkillPurchase{Tree: 0, Entries: entries})
		if err != nil {
			t.Fatalf("awk=%d Learn failed: %v", awk, err)
		}
		if payload, err := svc.EntrySkills(learned); err != nil || len(payload) == 0 {
			t.Fatalf("awk=%d EntrySkills failed: %v", awk, err)
		}
		if payload, err := svc.EntryAddition(learned); err != nil || len(payload) == 0 {
			t.Fatalf("awk=%d EntryAddition failed: %v", awk, err)
		}
		// Verify ResetSkills restores full SP and TP.
		reset, _, err := svc.ResetSkills(ctx, learned, "reset-all", 0, nil)
		if err != nil {
			t.Fatalf("awk=%d ResetSkills failed: %v", awk, err)
		}
		var resetSt State
		_ = json.Unmarshal(reset.State, &resetSt)
		if resetSt.SkillPoints[0] != 20000 || resetSt.TechniquePoints[0] != 51 {
			t.Fatalf("awk=%d ResetSkills did not restore SP/TP: sp=%d tp=%d", awk, resetSt.SkillPoints[0], resetSt.TechniquePoints[0])
		}
	}
}

func TestCreatorAwakening2To3PrunesObsoleteSkillsAndRefundsSP(t *testing.T) {
	ctx, svc, role := setupCreatorSkillService(t, 100, 2)
	// Learn 281, 282, 283 (2A-only Lv.95/100 skills) plus 262, 273, 274 (SP-discounted at 3A).
	role, _, err := svc.Learn(ctx, role, "learn-2a", protocol.SkillPurchase{
		Tree: 0,
		Entries: []protocol.SkillPurchaseEntry{
			{ID: 281, Delta: 1},
			{ID: 282, Delta: 1},
			{ID: 283, Delta: 1},
			{ID: 262, Delta: 2},
			{ID: 273, Delta: 2},
			{ID: 274, Delta: 2},
		},
	})
	if err != nil {
		t.Fatalf("learn 2A skills: %v", err)
	}
	var st State
	if err := json.Unmarshal(role.State, &st); err != nil {
		t.Fatal(err)
	}
	spBefore := st.SkillPoints[0]
	if spBefore >= 20000 {
		t.Fatalf("expected SP spent learning 2A skills, got %d", spBefore)
	}

	// Transition Awakening 2 -> 3.
	st.Awakening = 3
	if !ApplySPDiscountTransition(svc.Learning, role.Profession, &st) {
		t.Fatal("expected ApplySPDiscountTransition to report changed=true")
	}
	for _, obsoleteID := range []uint16{281, 282, 283} {
		if _, ok := st.LearnedSkills[0][obsoleteID]; ok {
			t.Fatalf("expected obsolete 2A skill %d pruned at Awakening 3", obsoleteID)
		}
	}
	if _, ok := st.LearnedSkills[0][262]; ok {
		t.Fatalf("expected zero-SP auto-scaled 262 removed from LearnedSkills at Awakening 3")
	}
	if st.SkillPoints[0] <= spBefore {
		t.Fatalf("expected SP refunded during 2A->3A transition: before=%d after=%d", spBefore, st.SkillPoints[0])
	}
	ranks, err := svc.effectiveSkillRanks(role, st, 0)
	if err != nil {
		t.Fatal(err)
	}
	if ranks[262] != 4 {
		t.Fatalf("expected Creator 2A active 262 auto-scaled to rank 4, got %d", ranks[262])
	}
	if ranks[408] != 1 || ranks[410] != 1 {
		t.Fatalf("expected Creator 3A Series skills 408 and 410 auto-granted, got 408=%d 410=%d", ranks[408], ranks[410])
	}
	if raw, err := json.Marshal(st); err != nil {
		t.Fatal(err)
	} else {
		role.State = raw
	}
	if _, err := svc.Store.ApplyAdminOp(ctx, storage.AdminOpRequest{
		ID:          "persist-awk3",
		AccountID:   role.AccountID,
		CharacterID: role.ID,
		Operator:    "test",
		Reason:      "persist awakening 3 transition",
		Request:     json.RawMessage(`{"action":"test"}`),
	}, func(_ *storage.AdminTx, _ *storage.Character) (json.RawMessage, json.RawMessage, error) {
		return role.State, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatalf("persist awk3: %v", err)
	}
	// Verify 407, 409, 411 are now learnable at Awakening 3.
	if _, _, err := svc.Learn(ctx, role, "learn-3a", protocol.SkillPurchase{
		Tree: 0,
		Entries: []protocol.SkillPurchaseEntry{
			{ID: 407, Delta: 1},
			{ID: 409, Delta: 1},
			{ID: 411, Delta: 1},
		},
	}); err != nil {
		t.Fatalf("expected 407/409/411 learnable at Awakening 3: %v", err)
	}
}

func TestCreatorLegacySeriesSkillsMigratedToHotbar(t *testing.T) {
	_, svc, role := setupCreatorSkillService(t, 100, 0)
	var st State
	if err := json.Unmarshal(role.State, &st); err != nil {
		t.Fatal(err)
	}
	// Legacy save with all Creator Series skills persisted off-hotbar (>= 14).
	st.SkillSlots[0] = map[uint16]uint16{
		250: 14, 251: 15, 252: 16, 253: 17, 255: 18,
	}
	rows, err := svc.skillRows(role, st, 0)
	if err != nil {
		t.Fatalf("skillRows(legacy): %v", err)
	}
	byID := map[uint16]protocol.LearnedSkill{}
	used := map[uint16]uint16{}
	for _, r := range rows {
		if prev, dup := used[r.Slot]; dup && r.Slot != 65535 {
			t.Fatalf("duplicate slot %d shared by %d and %d", r.Slot, prev, r.ID)
		}
		used[r.Slot] = r.ID
		byID[r.ID] = r
	}
	for _, sid := range []uint16{250, 251, 252, 253, 255} {
		if byID[sid].Slot >= 14 {
			t.Fatalf("legacy Creator series skill %d stayed at slot %d, want 0..13", sid, byID[sid].Slot)
		}
	}

	// If at least one Series skill is already on 0..13, preserve another moved to 20.
	baseSlots := map[uint16]uint16{}
	for _, r := range rows {
		if r.ID == 250 || r.ID == 252 || r.ID == 253 || r.ID == 255 {
			baseSlots[r.ID] = r.Slot
		}
	}
	baseSlots[251] = 20
	st.SkillSlots[0] = baseSlots
	rows2, err := svc.skillRows(role, st, 0)
	if err != nil {
		t.Fatalf("skillRows(mixed): %v", err)
	}
	for _, r := range rows2 {
		if r.ID == 251 && r.Slot != 20 {
			t.Fatalf("expected Creator series skill 251 preserved at slot 20, got %d", r.Slot)
		}
	}
}
