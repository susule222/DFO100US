package character

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/dnfpb"
	"dfolan/internal/game/protocol"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func decodeSkillInfoTreesForTest(t *testing.T, payload []byte) (level uint64, trees [2]struct {
	sp     uint64
	tp     uint64
	skills []struct {
		slot uint64
		id   uint64
		lv   uint64
		cmds []uint64
	}
}) {
	t.Helper()
	pb, err := dnfpb.UnwrapLengthPrefixed(payload, 1)
	if err != nil {
		t.Fatalf("UnwrapLengthPrefixed failed: %v", err)
	}
	treeIdx := 0
	if err := dnfpb.DecodeFields(pb, func(f dnfpb.Field) error {
		switch {
		case f.Number == 1 && f.WireType == dnfpb.WireVarint:
			level = f.Varint
		case f.Number == 2 && f.WireType == dnfpb.WireBytes:
			if treeIdx >= 2 {
				t.Fatalf("more than 2 trees in NOTI 1223")
			}
			idx := treeIdx
			treeIdx++
			return dnfpb.DecodeFields(f.Bytes, func(tf dnfpb.Field) error {
				switch {
				case tf.Number == 1 && tf.WireType == dnfpb.WireVarint:
					trees[idx].sp = tf.Varint
				case tf.Number == 2 && tf.WireType == dnfpb.WireVarint:
					trees[idx].tp = tf.Varint
				case tf.Number == 3 && tf.WireType == dnfpb.WireBytes:
					var sk struct {
						slot uint64
						id   uint64
						lv   uint64
						cmds []uint64
					}
					if err := dnfpb.DecodeFields(tf.Bytes, func(sf dnfpb.Field) error {
						switch sf.Number {
						case 1:
							sk.slot = sf.Varint
						case 2:
							sk.id = sf.Varint
						case 3:
							sk.lv = sf.Varint
						case 4:
							sk.cmds = append(sk.cmds, sf.Varint)
						}
						return nil
					}); err != nil {
						return err
					}
					trees[idx].skills = append(trees[idx].skills, sk)
				}
				return nil
			})
		}
		return nil
	}); err != nil {
		t.Fatalf("DecodeFields failed: %v", err)
	}
	if treeIdx != 2 {
		t.Fatalf("expected 2 trees in NOTI 1223, got %d", treeIdx)
	}
	return level, trees
}

func openPvPSkillTestEnv(t *testing.T, job byte, adv, awk, level byte) (*Service, *storage.Store, storage.Character) {
	t.Helper()
	ctx := context.Background()
	cat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	learn, err := LoadLearningCatalog("../../configs/us100/skills.generated.json", cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "pvp_skills.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	prof := cat.Professions[job]
	raw, err := json.Marshal(State{
		Level:              level,
		Advancement:        adv,
		Awakening:          awk,
		SkillStyleExpanded: true,
		ActiveSkillTree:    0,
		SourcePath:         prof.Path,
		SourceSHA256:       prof.RawSHA256,
		InitialSkills:      prof.InitialSkills,
		Attributes:         prof.InitialAttributes,
		SkillPoints:        [2]uint16{12000, 11000},
		TechniquePoints:    [2]uint16{40, 35},
	})
	if err != nil {
		t.Fatal(err)
	}
	role := storage.Character{
		ID:            48,
		AccountID:     1,
		Name:          "PvPSkillTest",
		Profession:    job,
		WireID:        1,
		ConfigVersion: cat.Source.Checksum,
		State:         raw,
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 1, "name": "PvPSkillTest", "profession": job,
			"wire_id": 1, "config_version": cat.Source.Checksum, "state": json.RawMessage(raw),
		})
	}); err != nil {
		t.Fatal(err)
	}
	return &Service{Store: store, Catalog: cat, Learning: learn, V224: true}, store, role
}

func TestPvPSkillsLegacySingleTreeMigration(t *testing.T) {
	legacyJSON := `{
		"skill_points": 555,
		"technique_points": 17,
		"learned_skills": {"20": 3},
		"skill_slots": {"20": 5},
		"custom_skill_commands": {"20": [0, 4]}
	}`
	var pvp PvPSkillTreeState
	if err := json.Unmarshal([]byte(legacyJSON), &pvp); err != nil {
		t.Fatalf("legacy unmarshal failed: %v", err)
	}
	if pvp.SkillPoints[0] != 555 || pvp.TechniquePoints[0] != 17 || pvp.LearnedSkills[0][20] != 3 || pvp.SkillSlots[0][20] != 5 {
		t.Fatalf("unexpected legacy tree 0 decode: %+v", pvp)
	}
	if !pvp.legacyTree1Pending {
		t.Fatalf("expected legacyTree1Pending=true")
	}
	st := State{
		SkillPoints:     [2]uint16{9000, 8888},
		TechniquePoints: [2]uint16{50, 44},
		LearnedSkills:   [2]map[uint16]byte{{}, {8: 2}},
		SkillSlots:      [2]map[uint16]uint16{{}, {8: 3}},
		SkillCommands:   [2]map[uint16][]byte{{}, {8: {1, 4}}},
		PvPSkills:       &pvp,
	}
	got := EnsurePvPSkills(&st)
	if got.SkillPoints != [2]uint16{555, 8888} || got.TechniquePoints != [2]uint16{17, 44} {
		t.Fatalf("expected tree 1 migrated from PvE: sp=%v tp=%v", got.SkillPoints, got.TechniquePoints)
	}
	if got.LearnedSkills[1][8] != 2 || got.SkillSlots[1][8] != 3 || len(got.SkillCommands[1][8]) != 2 {
		t.Fatalf("expected tree 1 maps copied from PvE: %+v", got)
	}
	// Re-marshaling writes the new dual-tree format cleanly.
	enc, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded PvPSkillTreeState
	if err := json.Unmarshal(enc, &reloaded); err != nil {
		t.Fatal(err)
	}
	if reloaded.legacyTree1Pending || reloaded.SkillPoints != [2]uint16{555, 8888} {
		t.Fatalf("unexpected dual-tree reload: pending=%v sp=%v", reloaded.legacyTree1Pending, reloaded.SkillPoints)
	}
}

func TestPvPSkillsResetLearnMoveSelfHealAndRefund(t *testing.T) {
	ctx := context.Background()
	svc, _, role := openPvPSkillTestEnv(t, 0, 5, 2, 91)

	// 1. Reset PvP Tree 0, then learn active skills (e.g. 20, 8) and verify hotbar auto-bind & slot persistence.
	role, _, err := svc.ResetPvPSkills(ctx, role, "pvp-reset-0", 0, nil)
	if err != nil {
		t.Fatalf("ResetPvPSkills: %v", err)
	}
	role, _, err = svc.LearnPvP(ctx, role, "pvp-learn-0", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 20, Delta: 1}, {ID: 8, Delta: 1}},
	})
	if err != nil {
		t.Fatalf("LearnPvP: %v", err)
	}
	var st State
	_ = json.Unmarshal(role.State, &st)
	if st.PvPSkills == nil || len(st.PvPSkills.SkillSlots[0]) == 0 {
		t.Fatalf("expected PvPSkills.SkillSlots[0] populated after LearnPvP")
	}
	slot20, ok := st.PvPSkills.SkillSlots[0][20]
	if !ok || slot20 >= 14 {
		t.Fatalf("expected active skill 20 auto-bound to hotbar (<14), got ok=%v slot=%d", ok, slot20)
	}
	if st.LearnedSkills[0][20] != 0 || st.LearnedSkills[0][8] != 0 {
		t.Fatalf("PvP learn leaked into PvE: %+v", st.LearnedSkills[0])
	}

	// 2. Move skill 20 to slot 6 and verify persistence + NOTI 1223 wire encoding.
	role, _, err = svc.MovePvPSkill(ctx, role, "pvp-move-20", protocol.SkillMove{Tree: 0, From: byte(slot20), To: 6})
	if err != nil {
		t.Fatalf("MovePvPSkill: %v", err)
	}
	var stAfterMove State
	_ = json.Unmarshal(role.State, &stAfterMove)
	if stAfterMove.PvPSkills.SkillSlots[0][20] != 6 {
		t.Fatalf("expected skill 20 moved to slot 6, got %d", stAfterMove.PvPSkills.SkillSlots[0][20])
	}
	// Moving from an empty slot must fail.
	if _, _, err := svc.MovePvPSkill(ctx, role, "pvp-move-empty", protocol.SkillMove{Tree: 0, From: 12, To: 13}); err == nil {
		t.Fatalf("expected error when moving from empty slot")
	}

	// 3. Refund skill 20 to 0 clears SkillSlots[0][20]; re-learning must succeed without duplicate slot error.
	role, _, err = svc.LearnPvP(ctx, role, "pvp-refund-20", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 20, Refund: 1, Delta: 1}},
	})
	if err != nil {
		t.Fatalf("refund skill 20 failed: %v", err)
	}
	var stAfterRefund State
	_ = json.Unmarshal(role.State, &stAfterRefund)
	if _, stillHas := stAfterRefund.PvPSkills.SkillSlots[0][20]; stillHas {
		t.Fatalf("expected SkillSlots[0][20] deleted after refund to 0 (learned=%d slot=%d)",
			stAfterRefund.PvPSkills.LearnedSkills[0][20], stAfterRefund.PvPSkills.SkillSlots[0][20])
	}
	role, _, err = svc.LearnPvP(ctx, role, "pvp-relearn-20", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 20, Delta: 1}},
	})
	if err != nil {
		t.Fatalf("re-learn skill 20 failed: %v", err)
	}

	// 4. Legacy broken-save self-heal: LearnedSkills populated but SkillSlots empty (like Char 48).
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(role.State, &doc)
	brokenPvP := PvPSkillTreeState{
		SkillPoints:     [2]uint16{500, 11000},
		TechniquePoints: [2]uint16{40, 35},
		LearnedSkills:   [2]map[uint16]byte{{20: 1, 8: 1, 64: 1}, {}},
		SkillSlots:      [2]map[uint16]uint16{{}, {}},
	}
	doc["pvp_skills"], _ = json.Marshal(&brokenPvP)
	brokenState, _ := json.Marshal(doc)
	if err := svc.Store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 1, "name": "PvPSkillTest", "profession": role.Profession,
			"wire_id": 1, "config_version": role.ConfigVersion, "state": json.RawMessage(brokenState),
		})
	}); err != nil {
		t.Fatal(err)
	}
	role.State = brokenState
	body, err := svc.EntryPvPSkills(role)
	if err != nil {
		t.Fatalf("EntryPvPSkills self-heal failed: %v", err)
	}
	_, trees := decodeSkillInfoTreesForTest(t, body)
	hotbarLearned := 0
	for _, sk := range trees[0].skills {
		if sk.slot < 14 && (sk.id == 20 || sk.id == 8 || sk.id == 64) {
			hotbarLearned++
		}
	}
	if hotbarLearned < 3 {
		t.Fatalf("expected legacy self-heal to bind skills 20, 8, 64 onto hotbar (<14), got %d", hotbarLearned)
	}
	if trees[1].sp != 11000 || len(trees[1].skills) == 0 {
		t.Fatalf("expected dual-tree EntryPvPSkills to populate Tree 1, got sp=%d skills=%d", trees[1].sp, len(trees[1].skills))
	}

	// 5. Moving a self-healed skill works immediately (and persists SkillSlots).
	var healedSlot20 uint64
	for _, sk := range trees[0].skills {
		if sk.id == 20 {
			healedSlot20 = sk.slot
			break
		}
	}
	if healedSlot20 >= 14 {
		t.Fatalf("expected healed skill 20 on hotbar, got slot %d", healedSlot20)
	}
	role, _, err = svc.MovePvPSkill(ctx, role, "pvp-move-healed", protocol.SkillMove{Tree: 0, From: byte(healedSlot20), To: 11})
	if err != nil {
		t.Fatalf("MovePvPSkill on healed save failed: %v", err)
	}
	var stAfterHealedMove State
	_ = json.Unmarshal(role.State, &stAfterHealedMove)
	if stAfterHealedMove.PvPSkills.SkillSlots[0][20] != 11 {
		t.Fatalf("expected healed skill 20 moved to slot 11, got %d", stAfterHealedMove.PvPSkills.SkillSlots[0][20])
	}
}

func TestPvPSkillsDualTreeAndCustomCommandsIsolation(t *testing.T) {
	ctx := context.Background()
	svc, _, role := openPvPSkillTestEnv(t, 0, 1, 1, 70)

	// Learn skill 20 on PvP Tree 1 only.
	role, _, err := svc.LearnPvP(ctx, role, "pvp-t1-learn", protocol.SkillPurchase{
		Tree:    1,
		Entries: []protocol.SkillPurchaseEntry{{ID: 20, Delta: 1}},
	})
	if err != nil {
		t.Fatalf("PvP tree 1 learn failed: %v", err)
	}
	// Switch active tree to 1 and save a custom command on PvP Tree 1.
	role, newTree, _, err := svc.SwitchSkillTree(ctx, role, "sw-1", 0)
	if err != nil || newTree != 1 {
		t.Fatalf("SwitchSkillTree: tree=%d err=%v", newTree, err)
	}
	role, _, err = svc.SavePvPSkillCommands(ctx, role, "pvp-cmd-20", protocol.SkillCommands{20: {0, 4}})
	if err != nil {
		t.Fatalf("SavePvPSkillCommands failed: %v", err)
	}
	// Unlearned command must be rejected.
	if _, _, err := svc.SavePvPSkillCommands(ctx, role, "pvp-cmd-bad", protocol.SkillCommands{8: {0, 4}}); err == nil {
		t.Fatalf("expected error saving custom command for unlearned PvP skill")
	}

	var st State
	_ = json.Unmarshal(role.State, &st)
	if st.PvPSkills.LearnedSkills[1][20] != 1 || st.PvPSkills.LearnedSkills[0][20] != 0 {
		t.Fatalf("Tree 1 learn leaked into Tree 0: t0=%d t1=%d", st.PvPSkills.LearnedSkills[0][20], st.PvPSkills.LearnedSkills[1][20])
	}
	if len(st.PvPSkills.SkillCommands[1][20]) != 2 || len(st.SkillCommands[1][20]) != 0 {
		t.Fatalf("PvP command isolation failed: pvp=%v pve=%v", st.PvPSkills.SkillCommands[1], st.SkillCommands[1])
	}

	// Resetting PvP Tree 1 leaves Tree 0 and PvE intact.
	role, _, err = svc.LearnPvP(ctx, role, "pvp-t0-learn", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 8, Delta: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	role, _, err = svc.ResetPvPSkills(ctx, role, "pvp-reset-t1", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	var stAfterReset State
	_ = json.Unmarshal(role.State, &stAfterReset)
	if stAfterReset.PvPSkills.LearnedSkills[1][20] != 0 || stAfterReset.PvPSkills.LearnedSkills[0][8] != 1 {
		t.Fatalf("ResetPvPSkills(tree=1) corrupted tree 0 or failed to clear tree 1: %+v", stAfterReset.PvPSkills.LearnedSkills)
	}

	// Locked Style II must reject Tree 1 reset (persisted in DB so CommitCharacterEvent sees it).
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(role.State, &doc)
	doc["skill_style_expanded"] = json.RawMessage("false")
	lockedState, _ := json.Marshal(doc)
	if err := svc.Store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 1, "name": "PvPSkillTest", "profession": role.Profession,
			"wire_id": 1, "config_version": role.ConfigVersion, "state": json.RawMessage(lockedState),
		})
	}); err != nil {
		t.Fatal(err)
	}
	lockedRole := role
	lockedRole.State = lockedState
	if _, _, err := svc.ResetPvPSkills(ctx, lockedRole, "pvp-reset-t1-locked", 1, nil); !errors.Is(err, ErrSkillStyleNotExpanded) {
		t.Fatalf("expected ErrSkillStyleNotExpanded, got %v", err)
	}
}

func TestPvPDarkKnightCombosAndCopy(t *testing.T) {
	ctx := context.Background()
	svc, _, role := openPvPSkillTestEnv(t, DarkKnightProfession, 0, 0, 70)

	// Save PvP combo chain on comboset0 (118) using starter active skills (46, 5).
	role, _, err := svc.SavePvPDarkKnightCombos(ctx, role, "pvp-dk-save", protocol.DarkKnightComboSaveRequest{
		Tree: 0,
		Mode: 2,
		Slots: []protocol.DarkKnightComboSlot{
			{ComboSkillID: 118, Stages: []uint16{46, 5}},
		},
	})
	if err != nil {
		t.Fatalf("SavePvPDarkKnightCombos failed: %v", err)
	}
	var st State
	_ = json.Unmarshal(role.State, &st)
	if len(st.DarkKnightCombos[0][118]) != 0 {
		t.Fatalf("PvP DK combo leaked into PvE: %+v", st.DarkKnightCombos[0])
	}
	if len(st.PvPSkills.DarkKnightCombos[0][118]) != 2 {
		t.Fatalf("expected PvP DK combo saved, got %+v", st.PvPSkills.DarkKnightCombos[0])
	}
	// Verify EntryPvPDarkKnightCombos wire payload encodes comboset0 (118) cleanly.
	noti, err := svc.EntryPvPDarkKnightCombos(role, true)
	if err != nil || len(noti) < 10 || noti[0] != 1 || noti[1] != 2 || noti[2] != 0 || noti[3] != 1 {
		t.Fatalf("unexpected EntryPvPDarkKnightCombos wire header: %x err=%v", noti, err)
	}
	if gotID := binary.LittleEndian.Uint16(noti[4:6]); gotID != 118 {
		t.Fatalf("expected combo skill 118, got %d", gotID)
	}

	// Verify moving comboset0 (118) to slot >= 7 is rejected in PvP too.
	if _, _, err := svc.MovePvPSkill(ctx, role, "pvp-dk-bad-move", protocol.SkillMove{Tree: 0, From: 0, To: 7}); err == nil {
		t.Fatalf("expected error moving DK comboset0 to slot >= 7")
	}

	// Clear PvP combo leaves PvE untouched.
	role, _, err = svc.ClearPvPDarkKnightCombos(ctx, role, "pvp-dk-clear", protocol.DarkKnightComboClearRequest{Tree: 0, Mode: 2})
	if err != nil {
		t.Fatalf("ClearPvPDarkKnightCombos failed: %v", err)
	}
	var stAfterClear State
	_ = json.Unmarshal(role.State, &stAfterClear)
	if len(stAfterClear.PvPSkills.DarkKnightCombos[0]) != 0 {
		t.Fatalf("expected PvP DK combos cleared, got %+v", stAfterClear.PvPSkills.DarkKnightCombos[0])
	}

	// Save PvE combo on Tree 1, then CopyPvEToPvPSkills copies both trees and combos.
	role, _, err = svc.SaveDarkKnightCombos(ctx, role, "pve-dk-save-t1", protocol.DarkKnightComboSaveRequest{
		Tree: 1,
		Mode: 0,
		Slots: []protocol.DarkKnightComboSlot{
			{ComboSkillID: 119, Stages: []uint16{5, 8}},
		},
	})
	if err != nil {
		t.Fatalf("SaveDarkKnightCombos failed: %v", err)
	}
	role, _, err = svc.CopyPvEToPvPSkills(ctx, role, "pvp-copy-dk")
	if err != nil {
		t.Fatalf("CopyPvEToPvPSkills failed: %v", err)
	}
	var stAfterCopy State
	_ = json.Unmarshal(role.State, &stAfterCopy)
	if len(stAfterCopy.PvPSkills.DarkKnightCombos[1][119]) != 2 {
		t.Fatalf("expected CopyPvEToPvPSkills to copy Tree 1 DK combo, got %+v", stAfterCopy.PvPSkills.DarkKnightCombos[1])
	}
}

func TestPvPSkillsLifecycleSync(t *testing.T) {
	ctx := context.Background()
	svc, _, role := openPvPSkillTestEnv(t, 0, 1, 0, 49)

	// Initialize PvP tree with learned skill 20.
	role, _, err := svc.LearnPvP(ctx, role, "pvp-life-learn", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 20, Delta: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var before State
	_ = json.Unmarshal(role.State, &before)
	pvpSPBefore := before.PvPSkills.SkillPoints
	pvpTPBefore := before.PvPSkills.TechniquePoints

	// 1. Level up from 49 -> 50 via ProgressionService.ApplyGain credits SP & TP to PvPSkills too.
	progCat, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	ps := &ProgressionService{Catalog: progCat, Professions: svc.Catalog, Rules: progression.Rules{LevelCap: 100}}
	// Seed valid cumulative experience floor for Lv.49.
	var expDoc map[string]json.RawMessage
	_ = json.Unmarshal(role.State, &expDoc)
	expDoc["experience"], _ = json.Marshal(progCat.Thresholds[47])
	role.State, _ = json.Marshal(expDoc)
	gain := progCat.Thresholds[48] - progCat.Thresholds[47]
	if gain == 0 {
		gain = 1
	}
	role, adv, err := ps.ApplyGain(role, gain)
	if err != nil {
		t.Fatalf("ApplyGain failed: %v", err)
	}
	var afterGain State
	_ = json.Unmarshal(role.State, &afterGain)
	if adv.Level != 50 {
		t.Fatalf("expected level 50, got %d", adv.Level)
	}
	if afterGain.PvPSkills.SkillPoints[0] != pvpSPBefore[0]+uint16(adv.SkillPointGain) ||
		afterGain.PvPSkills.SkillPoints[1] != pvpSPBefore[1]+uint16(adv.SkillPointGain) {
		t.Fatalf("PvPSkills SP did not gain %d: before=%v after=%v", adv.SkillPointGain, pvpSPBefore, afterGain.PvPSkills.SkillPoints)
	}
	if afterGain.PvPSkills.TechniquePoints[0] != pvpTPBefore[0]+1 ||
		afterGain.PvPSkills.TechniquePoints[1] != pvpTPBefore[1]+1 {
		t.Fatalf("PvPSkills TP did not gain 1 at Lv.50: before=%v after=%v", pvpTPBefore, afterGain.PvPSkills.TechniquePoints)
	}

	// 2. ChangeAdvancement resets PvPSkills cleanly (no omitempty retention trap).
	role, _, err = svc.ChangeAdvancement(ctx, role, "adv-change-2", 2, true, progCat.SkillPoints)
	if err != nil {
		t.Fatalf("ChangeAdvancement failed: %v", err)
	}
	var afterAdv State
	_ = json.Unmarshal(role.State, &afterAdv)
	if afterAdv.PvPSkills == nil || len(afterAdv.PvPSkills.LearnedSkills[0]) != 0 || afterAdv.PvPSkills.SkillPoints[0] != afterAdv.SkillPoints[0] {
		t.Fatalf("expected PvPSkills reset after ChangeAdvancement: pvp=%+v pveSP=%v", afterAdv.PvPSkills, afterAdv.SkillPoints)
	}
}

func TestPvPSkillsLegacyApplyGainNoDoubleCreditTree1(t *testing.T) {
	svc, _, role := openPvPSkillTestEnv(t, 0, 1, 0, 49)
	progCat, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	ps := &ProgressionService{Catalog: progCat, Professions: svc.Catalog, Rules: progression.Rules{LevelCap: 100}}

	// Inject a legacy single-tree pvp_skills object alongside PvE Tree 1 totals (11000 SP, 35 TP).
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(role.State, &doc)
	doc["experience"], _ = json.Marshal(progCat.Thresholds[47])
	doc["pvp_skills"] = json.RawMessage(`{"skill_points":500,"technique_points":10,"learned_skills":{"20":1},"skill_slots":{"20":2}}`)
	role.State, _ = json.Marshal(doc)

	gain := progCat.Thresholds[48] - progCat.Thresholds[47]
	if gain == 0 {
		gain = 1
	}
	updated, adv, err := ps.ApplyGain(role, gain)
	if err != nil {
		t.Fatalf("ApplyGain failed: %v", err)
	}
	var after State
	_ = json.Unmarshal(updated.State, &after)
	if after.PvPSkills == nil {
		t.Fatal("expected PvPSkills preserved")
	}
	wantTree0SP := uint16(500) + uint16(adv.SkillPointGain)
	wantTree1SP := uint16(11000) + uint16(adv.SkillPointGain)
	if after.PvPSkills.SkillPoints != [2]uint16{wantTree0SP, wantTree1SP} {
		t.Fatalf("legacy Tree 1 SP miscredited: got %v want [%d %d]", after.PvPSkills.SkillPoints, wantTree0SP, wantTree1SP)
	}
	if after.PvPSkills.TechniquePoints != [2]uint16{11, 36} {
		t.Fatalf("legacy Tree 1 TP miscredited: got %v want [11 36]", after.PvPSkills.TechniquePoints)
	}
}

func TestPvPSkillsTacticianExpirySettlement(t *testing.T) {
	ctx := context.Background()
	svc, store, role := openPvPSkillTestEnv(t, 0, 0, 0, 8)
	setEnd := func(end int64) {
		t.Helper()
		if err := store.Database().Mutate(func(tx *db100.Tx) error {
			return tx.Put("us224_account_premium", "1", map[byte]int64{27: end})
		}); err != nil {
			t.Fatal(err)
		}
	}
	setEnd(time.Now().Unix() + 600)
	req := protocol.SkillPurchase{Tree: 0, Entries: []protocol.SkillPurchaseEntry{{ID: 58, Delta: 1}, {ID: 65, Delta: 1}}}
	got, applied, err := svc.LearnPvP(ctx, role, "pvp-tact-learn", req)
	if err != nil || !applied {
		t.Fatalf("LearnPvP with Tactician contract failed: applied=%v err=%v", applied, err)
	}
	var st State
	_ = json.Unmarshal(got.State, &st)
	if st.PvPSkills == nil || st.PvPSkills.LearnedSkills[0][58] != 1 || st.PvPSkills.LearnedSkills[0][65] != 1 || len(st.PvPSkills.TacticianRanks) != 2 {
		t.Fatalf("expected PvP Tactician ranks recorded: %+v", st.PvPSkills)
	}
	if st.LearnedSkills[0][58] != 0 || len(st.TacticianRanks) != 0 {
		t.Fatalf("PvP Tactician learn leaked into PvE: learned=%+v tact=%+v", st.LearnedSkills[0], st.TacticianRanks)
	}

	// Expire Tactician contract -> settleTactician must refund PvP SP and clear over-level PvP skills.
	setEnd(time.Now().Unix() - 1)
	settled, err := svc.settleTactician(ctx, got)
	if err != nil {
		t.Fatalf("settleTactician failed: %v", err)
	}
	var after State
	_ = json.Unmarshal(settled.State, &after)
	if after.PvPSkills == nil || after.PvPSkills.SkillPoints[0] != 12000 ||
		after.PvPSkills.LearnedSkills[0][58] != 0 || after.PvPSkills.LearnedSkills[0][65] != 0 ||
		len(after.PvPSkills.TacticianRanks) != 0 {
		t.Fatalf("PvP Tactician expiry settlement failed: %+v", after.PvPSkills)
	}
}

func TestEntryPvPSkillsBinaryWireFormat(t *testing.T) {
	ctx := context.Background()
	svc, _, role := openPvPSkillTestEnv(t, 0, 5, 2, 91)

	role, _, err := svc.ResetPvPSkills(ctx, role, "bin-reset", 0, nil)
	if err != nil {
		t.Fatalf("ResetPvPSkills failed: %v", err)
	}
	role, _, err = svc.LearnPvP(ctx, role, "bin-learn", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 20, Delta: 1}, {ID: 8, Delta: 1}},
	})
	if err != nil {
		t.Fatalf("LearnPvP failed: %v", err)
	}
	var st State
	if err := json.Unmarshal(role.State, &st); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	if st.PvPSkills == nil {
		t.Fatalf("expected PvPSkills initialized")
	}

	raw, err := svc.EntryPvPSkillsBinary(role)
	if err != nil {
		t.Fatalf("EntryPvPSkillsBinary failed: %v", err)
	}
	if len(raw) < 10 {
		t.Fatalf("NOTI 1222 payload too short: %d", len(raw))
	}

	pos := 0
	var learnedCount [2]int
	for tree := 0; tree < 2; tree++ {
		if pos >= len(raw) {
			t.Fatalf("truncated tree %d count", tree)
		}
		cnt := int(raw[pos])
		pos++
		if pos+cnt*4 > len(raw) {
			t.Fatalf("truncated tree %d entries: pos=%d cnt=%d len=%d", tree, pos, cnt, len(raw))
		}
		for i := 0; i < cnt; i++ {
			slot := raw[pos]
			sid := uint16(raw[pos+1]) | uint16(raw[pos+2])<<8
			lv := raw[pos+3]
			pos += 4
			if slot > 254 || sid == 0 {
				t.Fatalf("invalid tree %d entry[%d]: slot=%d sid=%d lv=%d", tree, i, slot, sid, lv)
			}
			if lv > 0 {
				learnedCount[tree]++
			}
		}
	}
	if pos+8 != len(raw) {
		t.Fatalf("expected exact 8-byte SP/TP footer: pos=%d len=%d", pos, len(raw))
	}
	sp0 := uint16(raw[pos]) | uint16(raw[pos+1])<<8
	sp1 := uint16(raw[pos+2]) | uint16(raw[pos+3])<<8
	tp0 := uint16(raw[pos+4]) | uint16(raw[pos+5])<<8
	tp1 := uint16(raw[pos+6]) | uint16(raw[pos+7])<<8
	if sp0 != st.PvPSkills.SkillPoints[0] || sp1 != st.PvPSkills.SkillPoints[1] ||
		tp0 != st.PvPSkills.TechniquePoints[0] || tp1 != st.PvPSkills.TechniquePoints[1] {
		t.Fatalf("SP/TP footer mismatch: got (%d,%d,%d,%d) want (%d,%d,%d,%d)",
			sp0, sp1, tp0, tp1,
			st.PvPSkills.SkillPoints[0], st.PvPSkills.SkillPoints[1],
			st.PvPSkills.TechniquePoints[0], st.PvPSkills.TechniquePoints[1])
	}
	if learnedCount[0] == 0 {
		t.Fatalf("expected non-zero learned skills in tree 0")
	}
}

func TestPvPSkillsRejectTPPurchaseEchoModeAndExplicitCommandTree(t *testing.T) {
	ctx := context.Background()
	svc, store, role := openPvPSkillTestEnv(t, 0, 2, 1, 70)

	// 1. Learning a TP technique skill (161: basicattackupex.skl) in PvP must be rejected.
	if _, _, err := svc.LearnPvP(ctx, role, "pvp-tp-reject", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 161, Delta: 1}},
	}); err == nil {
		t.Fatalf("expected LearnPvP to reject TP technique skill 161")
	}

	// 1b. Batch PvP learn containing a normal skill (8) + TP skill (161) skips 161 and builds ACK 29 cleanly.
	{
		batchReq := protocol.SkillPurchase{
			Tree: 0,
			Mode: 3,
			Entries: []protocol.SkillPurchaseEntry{
				{ID: 8, Delta: 1},
				{ID: 161, Delta: 1},
			},
		}
		batchSaved, _, err := svc.LearnPvP(ctx, role, "pvp-batch-skip-tp", batchReq)
		if err != nil {
			t.Fatalf("batch LearnPvP skipping TP skill failed: %v", err)
		}
		batchAck, err := svc.LearningResponsePvP(batchSaved, batchReq)
		if err != nil || len(batchAck) < 10 || batchAck[len(batchAck)-3] != 3 {
			t.Fatalf("LearningResponsePvP after skipped TP skill failed: ack=%x err=%v", batchAck, err)
		}
	}

	// 2. Refunding an existing TP skill cloned from PvE must remain allowed.
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(role.State, &doc)
	doc["learned_skills"] = json.RawMessage(`[{"161":1},{}]`)
	withTP, _ := json.Marshal(doc)
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 1, "name": "PvPSkillTest", "profession": role.Profession,
			"wire_id": 1, "config_version": role.ConfigVersion, "state": json.RawMessage(withTP),
		})
	}); err != nil {
		t.Fatal(err)
	}
	role.State = withTP
	role, _, err := svc.LearnPvP(ctx, role, "pvp-tp-refund", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 161, Refund: 1, Delta: 1}},
	})
	if err != nil {
		t.Fatalf("expected LearnPvP refund of cloned TP skill 161 to succeed, got %v", err)
	}

	// 3. LearningResponsePvP echoes r.Mode (3 = PvP auto-allocate) in ACK 29 tail[0].
	req := protocol.SkillPurchase{
		Tree:    0,
		Mode:    3,
		Entries: []protocol.SkillPurchaseEntry{{ID: 20, Delta: 1}},
	}
	role, _, err = svc.LearnPvP(ctx, role, "pvp-mode-echo", req)
	if err != nil {
		t.Fatalf("LearnPvP mode=3 failed: %v", err)
	}
	ack, err := svc.LearningResponsePvP(role, req)
	if err != nil {
		t.Fatalf("LearningResponsePvP failed: %v", err)
	}
	if len(ack) < 3 || ack[len(ack)-3] != 3 || ack[len(ack)-2] != 0 || ack[len(ack)-1] != 0 {
		t.Fatalf("expected ACK 29 tail [03 00 00], got %x", ack)
	}

	// 4. SavePvPSkillCommandsTree(..., 0, ...) writes to PvP Tree 0 even when PvE ActiveSkillTree == 1.
	role, newTree, _, err := svc.SwitchSkillTree(ctx, role, "pvp-cmd-sw1", 0)
	if err != nil || newTree != 1 {
		t.Fatalf("SwitchSkillTree: tree=%d err=%v", newTree, err)
	}
	role, _, err = svc.SavePvPSkillCommandsTree(ctx, role, "pvp-cmd-explicit-t0", 0, protocol.SkillCommands{20: {0, 4}})
	if err != nil {
		t.Fatalf("SavePvPSkillCommandsTree(0) failed: %v", err)
	}
	var after State
	_ = json.Unmarshal(role.State, &after)
	if len(after.PvPSkills.SkillCommands[0][20]) != 2 || len(after.PvPSkills.SkillCommands[1][20]) != 0 {
		t.Fatalf("expected custom command saved to PvP Tree 0 only, got t0=%v t1=%v",
			after.PvPSkills.SkillCommands[0], after.PvPSkills.SkillCommands[1])
	}
}
