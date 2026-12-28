package character

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"testing"
)

func setupDarkKnightHarness(t *testing.T, level byte, savedSlots map[uint16]uint16, learned map[uint16]byte) (context.Context, *storage.Store, *Service, storage.Character) {
	t.Helper()
	ctx := context.Background()
	c, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	l, err := LoadLearningCatalog("../../configs/us100/skills.generated.json", c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "dk.db")
	store, err := storage.Open(ctx, storage.Config{DBPath: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	prof := c.Professions[DarkKnightProfession]
	st := State{
		Level:           level,
		SkillPoints:     [2]uint16{15000, 15000},
		TechniquePoints: [2]uint16{51, 51},
		InitialSkills:   prof.InitialSkills,
		SourcePath:      prof.Path,
		SourceSHA256:    prof.RawSHA256,
	}
	if savedSlots != nil {
		st.SkillSlots[0] = savedSlots
	}
	if learned != nil {
		st.LearnedSkills[0] = learned
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	err = store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "50", map[string]any{
			"id":             50,
			"account_id":     42,
			"wire_id":        12,
			"profession":     DarkKnightProfession,
			"config_version": c.Source.Checksum,
			"state":          json.RawMessage(raw),
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(42, 50)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{Store: store, Catalog: c, Learning: l, V224: true}
	return ctx, store, svc, role
}

func TestDarkKnightDefaultAndMigratedSlots(t *testing.T) {
	_, _, svc, role := setupDarkKnightHarness(t, 100, nil, nil)
	var st State
	if err := json.Unmarshal(role.State, &st); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.skillRows(role, st, 0)
	if err != nil {
		t.Fatalf("skillRows(default): %v", err)
	}
	slotOf := map[uint16]uint16{}
	used := map[uint16]uint16{}
	rankOf := map[uint16]byte{}
	for _, r := range rows {
		if prev, dup := used[r.Slot]; dup && r.Slot != 65535 {
			t.Fatalf("duplicate slot %d shared by %d and %d", r.Slot, prev, r.ID)
		}
		used[r.Slot] = r.ID
		slotOf[r.ID] = r.Slot
		rankOf[r.ID] = r.Level
	}
	for id := uint16(118); id <= 123; id++ {
		if slotOf[id] != id-118 {
			t.Fatalf("default comboset %d slot = %d, want %d", id, slotOf[id], id-118)
		}
	}
	if slotOf[169] != 6 {
		t.Fatalf("default backstep slot = %d, want 6", slotOf[169])
	}
	for _, want := range []struct {
		id, slot uint16
	}{{46, 7}, {5, 8}, {8, 9}, {108, 10}} {
		if slotOf[want.id] != want.slot {
			t.Fatalf("default starter %d slot = %d, want %d", want.id, slotOf[want.id], want.slot)
		}
	}
	// Verify auto-granted passives 506, 502, 503 at Lv.100.
	for _, pid := range []uint16{506, 502, 503} {
		if rankOf[pid] != 1 {
			t.Fatalf("expected auto-granted passive %d rank 1 at Lv.100, got %d", pid, rankOf[pid])
		}
	}

	// Simulate broken legacy char 50 layout (118,120..123 pushed to 15..19, 119 at 3).
	legacy := map[uint16]uint16{
		169: 0, 46: 1, 5: 2, 119: 3, 108: 4, 175: 5, 8: 7,
		118: 15, 120: 16, 121: 17, 122: 18, 123: 19,
	}
	_, _, svc2, role2 := setupDarkKnightHarness(t, 100, legacy, map[uint16]byte{175: 10})
	var st2 State
	if err := json.Unmarshal(role2.State, &st2); err != nil {
		t.Fatal(err)
	}
	rows2, err := svc2.skillRows(role2, st2, 0)
	if err != nil {
		t.Fatalf("skillRows(legacy): %v", err)
	}
	slotOf2 := map[uint16]uint16{}
	used2 := map[uint16]uint16{}
	for _, r := range rows2 {
		if prev, dup := used2[r.Slot]; dup && r.Slot != 65535 {
			t.Fatalf("legacy migration duplicate slot %d shared by %d and %d", r.Slot, prev, r.ID)
		}
		used2[r.Slot] = r.ID
		slotOf2[r.ID] = r.Slot
	}
	for id := uint16(118); id <= 123; id++ {
		if slotOf2[id] != id-118 {
			t.Fatalf("migrated comboset %d slot = %d, want %d", id, slotOf2[id], id-118)
		}
	}

	// Simulate a save where comboset0 (118) sits at slot 7 (still on bar 0..13,
	// but rejected by client CSkillManager::SetSlot at 0x143efcfea).
	slot7Layout := map[uint16]uint16{
		118: 7, 119: 1, 120: 2, 121: 3, 122: 4, 123: 5,
		169: 6, 46: 0, 5: 8, 8: 9, 108: 10,
	}
	_, _, svc3, role3 := setupDarkKnightHarness(t, 100, slot7Layout, nil)
	var st3 State
	if err := json.Unmarshal(role3.State, &st3); err != nil {
		t.Fatal(err)
	}
	rows3, err := svc3.skillRows(role3, st3, 0)
	if err != nil {
		t.Fatalf("skillRows(slot7): %v", err)
	}
	slotOf3 := map[uint16]uint16{}
	used3 := map[uint16]uint16{}
	for _, r := range rows3 {
		if prev, dup := used3[r.Slot]; dup && r.Slot != 65535 {
			t.Fatalf("slot7 migration duplicate slot %d shared by %d and %d", r.Slot, prev, r.ID)
		}
		used3[r.Slot] = r.ID
		slotOf3[r.ID] = r.Slot
	}
	for id := uint16(118); id <= 123; id++ {
		if slotOf3[id] != id-118 {
			t.Fatalf("slot7-migrated comboset %d slot = %d, want %d", id, slotOf3[id], id-118)
		}
	}
}

func TestDarkKnightComboSlotBoundsOnMoveSkill(t *testing.T) {
	ctx, _, svc, role := setupDarkKnightHarness(t, 100, nil, nil)

	// Moving comboset0 (118, slot 0) to slot 7 or swapping slot 7 -> slot 0 must fail.
	if _, _, err := svc.MoveSkill(ctx, role, "dk:move:0-7", protocol.SkillMove{Tree: 0, From: 0, To: 7}); err == nil {
		t.Fatal("expected MoveSkill(118 from 0 -> 7) to fail")
	}
	if _, _, err := svc.MoveSkill(ctx, role, "dk:move:7-0", protocol.SkillMove{Tree: 0, From: 7, To: 0}); err == nil {
		t.Fatal("expected MoveSkill(46 from 7 -> 0 swapping 118) to fail")
	}

	// Moving/swapping within slots 0..6 must succeed.
	swapped, _, err := svc.MoveSkill(ctx, role, "dk:move:0-1", protocol.SkillMove{Tree: 0, From: 0, To: 1})
	if err != nil {
		t.Fatalf("MoveSkill(0 -> 1): %v", err)
	}
	moved6, _, err := svc.MoveSkill(ctx, swapped, "dk:move:0-6", protocol.SkillMove{Tree: 0, From: 0, To: 6})
	if err != nil {
		t.Fatalf("MoveSkill(0 -> 6): %v", err)
	}
	var st State
	if err := json.Unmarshal(moved6.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.SkillSlots[0][118] != 1 || st.SkillSlots[0][119] != 6 || st.SkillSlots[0][169] != 0 {
		t.Fatalf("unexpected slots after valid combo moves: 118=%d 119=%d 169=%d",
			st.SkillSlots[0][118], st.SkillSlots[0][119], st.SkillSlots[0][169])
	}
}

func TestDarkKnightPlaceNewShortcutsSkipsComboSlots(t *testing.T) {
	_, _, svc, role := setupDarkKnightHarness(t, 100, nil, nil)
	var st State
	if err := json.Unmarshal(role.State, &st); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.skillRows(role, st, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Ensure 118..123 remain on 0..5 and newly learned skill 20 (wave) lands on 7..12.
	rows = append(rows, protocol.LearnedSkill{ID: 20, Level: 1, Slot: 40})
	svc.placeNewShortcuts(DarkKnightProfession, rows, []uint16{20, 118})
	for _, r := range rows {
		if r.ID == 20 && (r.Slot < 7 || r.Slot > 12) {
			t.Fatalf("new active skill 20 bound to slot %d, want 7..12", r.Slot)
		}
		if r.ID == 118 && r.Slot != 0 {
			t.Fatalf("comboset0 118 moved to %d, want 0", r.Slot)
		}
	}
}

func TestDarkKnightComboSaveClearAndReset(t *testing.T) {
	ctx, store, svc, role := setupDarkKnightHarness(t, 100, nil, map[uint16]byte{20: 1, 64: 1})

	// Save combo with valid learned skills, duplicate, unlearned skill 999, and comboset 119.
	saved, applied, err := svc.SaveDarkKnightCombos(ctx, role, "dk:save:1", protocol.DarkKnightComboSaveRequest{
		Tree: 0,
		Mode: 0,
		Slots: []protocol.DarkKnightComboSlot{
			{ComboSkillID: 118, Stages: []uint16{5, 8, 5, 119, 999, 20, 64, 46}},
			{ComboSkillID: 119, Stages: nil},
		},
	})
	if err != nil || !applied {
		t.Fatalf("SaveDarkKnightCombos: applied=%v err=%v", applied, err)
	}
	noti, err := svc.EntryDarkKnightCombos(saved, true)
	if err != nil {
		t.Fatalf("EntryDarkKnightCombos: %v", err)
	}
	// Expect refresh=1, trees=2, tree0 has 1 slot: 118 with [5, 8, 20, 64, 46], tree1 empty.
	wantNoti := []byte{
		1, 2,
		0, 1,
		118, 0, 5, 5, 0, 8, 0, 20, 0, 64, 0, 46, 0,
		1, 0,
	}
	if !bytes.Equal(noti, wantNoti) {
		t.Fatalf("NOTI 433 =\n  %x\nwant\n  %x", noti, wantNoti)
	}

	// PvP mode 2 is a no-op and does not overwrite PvE combos.
	pvpSaved, pvpApplied, err := svc.SaveDarkKnightCombos(ctx, saved, "dk:save:pvp", protocol.DarkKnightComboSaveRequest{
		Tree: 0, Mode: 2, Slots: []protocol.DarkKnightComboSlot{{ComboSkillID: 118, Stages: nil}},
	})
	if err != nil || pvpApplied {
		t.Fatalf("PvP SaveDarkKnightCombos: applied=%v err=%v", pvpApplied, err)
	}
	noti2, _ := svc.EntryDarkKnightCombos(pvpSaved, true)
	if !bytes.Equal(noti2, wantNoti) {
		t.Fatalf("PvP mode modified PvE combos: %x", noti2)
	}

	// Clear combos via CMD 502.
	cleared, _, err := svc.ClearDarkKnightCombos(ctx, saved, "dk:clear:1", protocol.DarkKnightComboClearRequest{Tree: 0, Mode: 0})
	if err != nil {
		t.Fatalf("ClearDarkKnightCombos: %v", err)
	}
	emptyNoti, err := svc.EntryDarkKnightCombos(cleared, true)
	if err != nil {
		t.Fatal(err)
	}
	wantEmpty := []byte{1, 2, 0, 0, 1, 0}
	if !bytes.Equal(emptyNoti, wantEmpty) {
		t.Fatalf("after clear NOTI 433 = %x, want %x", emptyNoti, wantEmpty)
	}

	// Re-save and verify ResetSkills clears DarkKnightCombos.
	resaved, _, err := svc.SaveDarkKnightCombos(ctx, cleared, "dk:save:2", protocol.DarkKnightComboSaveRequest{
		Tree: 0, Mode: 0, Slots: []protocol.DarkKnightComboSlot{{ComboSkillID: 118, Stages: []uint16{5, 8}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	reset, _, err := svc.ResetSkills(ctx, resaved, "dk:reset:1", 0, nil)
	if err != nil {
		t.Fatalf("ResetSkills: %v", err)
	}
	afterReset, _ := store.LiveCharacter(42, 50)
	var stReset State
	if err := json.Unmarshal(afterReset.State, &stReset); err != nil {
		t.Fatal(err)
	}
	if len(stReset.DarkKnightCombos[0]) != 0 {
		t.Fatalf("expected combos cleared after ResetSkills, got %+v", stReset.DarkKnightCombos[0])
	}
	_ = reset
}
