package character

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestUS100AllProfessionsAwakeningFreeAndTPSkills(t *testing.T) {
	cat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := LoadLearningCatalog("../../configs/us100/skills.generated.json", cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}

	var regularChecked, awkChecked, tpChecked, freeChecked int
	for job := byte(0); job <= 15; job++ {
		rows := tree.index[job]
		if len(rows) == 0 {
			t.Fatalf("missing skills for profession %d", job)
		}
		maxAdv := int(MaxAdvancement(job))
		for adv := 0; adv <= maxAdv; adv++ {
			for id, d := range rows {
				if !d.validType() {
					continue
				}
				if len(d.Ints("[growtype maximum level]")) == 0 && len(d.Ints("[awakening maximum level]")) == 0 {
					continue
				}
				if len(d.Ints("[purchase cost]")) == 0 && len(d.Ints("[special purchase cost]")) == 0 {
					continue
				}
				for awk := 0; awk <= 3; awk++ {
					if !d.ForAdvancementAwakening(adv, awk) {
						continue
					}
					known := map[uint16]byte{}
					pre := d.Ints("[pre required skill]")
					for i := 0; i+1 < len(pre); i += 2 {
						known[uint16(pre[i])] = byte(pre[i+1])
					}
					need := d.rankNeedFor(adv, awk, 1)
					if need > 120 {
						t.Fatalf("job=%d adv=%d awk=%d skill=%d unexpected rankNeed=%d", job, adv, awk, id, need)
					}
					if _, isTP, cerr := d.CostWithAwakening(need, adv, awk, 1, known); cerr != nil {
						t.Fatalf("job=%d adv=%d awk=%d skill=%d (%s) CostWithAwakening failed: %v", job, adv, awk, id, d.Path, cerr)
					} else if isTP {
						tpChecked++
					} else if awk > 0 && !d.ForAdvancement(adv) {
						awkChecked++
					} else {
						regularChecked++
					}
					if len(d.Ints("[required level]")) == 0 {
						freeChecked++
					}
				}
			}
		}
	}
	if regularChecked == 0 || awkChecked == 0 || tpChecked == 0 || freeChecked == 0 {
		t.Fatalf("incomplete coverage: regular=%d awk=%d tp=%d free=%d", regularChecked, awkChecked, tpChecked, freeChecked)
	}

	// Spot-check critical cases: 1A/2A/3A Male Slayer, 5th subclass Ghostblade, empty-[type] Avenger/SwiftMaster, no-req Fighter passive.
	checks := []struct {
		job  byte
		adv  int
		awk  int
		lv   int
		id   uint16
		want bool
	}{
		{0, 1, 0, 50, 86, false},
		{0, 1, 1, 50, 86, true},
		{0, 1, 3, 100, 114, true},
		{0, 5, 2, 95, 323, true},
		{0, 5, 3, 100, 344, true},
		{4, 4, 2, 80, 253, true},
		{4, 4, 3, 100, 299, true},
		{8, 4, 2, 80, 139, true},
		{1, 1, 0, 15, 35, true},
		{9, 0, 3, 100, 1, true}, // Dark Knight valid at adv=0
	}
	for _, tc := range checks {
		d, ok := tree.index[tc.job][tc.id]
		if !ok {
			if tc.job == 9 {
				continue
			}
			t.Fatalf("missing spot skill job=%d id=%d", tc.job, tc.id)
		}
		got := d.ForAdvancementAwakening(tc.adv, tc.awk)
		if got != tc.want {
			t.Fatalf("spot job=%d adv=%d awk=%d id=%d ForAdvancementAwakening=%v, want %v", tc.job, tc.adv, tc.awk, tc.id, got, tc.want)
		}
		if tc.want {
			known := map[uint16]byte{}
			pre := d.Ints("[pre required skill]")
			for i := 0; i+1 < len(pre); i += 2 {
				known[uint16(pre[i])] = byte(pre[i+1])
			}
			if _, _, err := d.CostWithAwakening(tc.lv, tc.adv, tc.awk, 1, known); err != nil {
				t.Fatalf("spot job=%d id=%d CostWithAwakening error: %v", tc.job, tc.id, err)
			}
		}
	}
}

func TestUS100ChangeAdvancementTPStyleIIAndReset(t *testing.T) {
	ctx := context.Background()
	cat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := LoadLearningCatalog("../../configs/us100/skills.generated.json", cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	prog, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	if prog.Source.Checksum != cat.Source.Checksum {
		t.Fatalf("progression checksum mismatch")
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "adv.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	prof := cat.Professions[0]
	fullSP := CumulativeSP(prog.SkillPoints, 60)
	initState := State{
		Level:           60,
		SkillPoints:     [2]uint16{fullSP - 40, fullSP},
		TechniquePoints: [2]uint16{11, 11},
		Advancement:     0,
		Awakening:          1,
		SkillStyleExpanded: true,
		Attributes:         prof.InitialAttributes,
		InitialSkills:   prof.InitialSkills,
		LearnedSkills:   [2]map[uint16]byte{{1: 2}, nil},
		SourcePath:      prof.Path,
		SourceSHA256:    prof.RawSHA256,
	}
	raw, _ := json.Marshal(initState)
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "1", map[string]any{
			"id":             1,
			"account_id":     1,
			"wire_id":        1,
			"name":           "tester",
			"profession":     0,
			"config_version": cat.Source.Checksum,
			"state":          json.RawMessage(raw),
		})
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, Catalog: cat, Learning: tree}

	// First advancement: 0 -> 1 (Weapon Master)
	saved, applied, err := svc.ChangeAdvancement(ctx, role, "adv-0-1", 1, false, prog.SkillPoints)
	if err != nil || !applied {
		t.Fatalf("first advancement failed: %v (applied=%v)", err, applied)
	}
	var st State
	if err := json.Unmarshal(saved.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.Advancement != 1 || st.SkillPoints[0] != fullSP || len(st.LearnedSkills[0]) != 0 {
		t.Fatalf("unexpected state after advancement: adv=%d sp=%d learned=%v", st.Advancement, st.SkillPoints[0], st.LearnedSkills[0])
	}

	// Duplicate non-rechange should fail; re-change 1 -> 5 (Ghostblade) should succeed.
	if _, _, err := svc.ChangeAdvancement(ctx, saved, "adv-dup-fail", 2, false, prog.SkillPoints); err == nil {
		t.Fatal("expected first-advancement gate when already advanced")
	}
	saved, applied, err = svc.ChangeAdvancement(ctx, saved, "adv-1-5", 5, true, prog.SkillPoints)
	if err != nil || !applied {
		t.Fatalf("re-advancement to 5 failed: %v", err)
	}

	// Pick fixed non-starter skills from the pinned PVF: the previous map walk
	// could choose Disjoint Item, which the character already has at rank 7.
	const spSkillID = 289 // Lv25 Ghostblade bluefightingspirit.skl: 25 SP.
	const tpSkillID = 161 // Lv50 basicattackupex.skl: 1 TP.

	// Learn on Skill Style II (Tree == 1) for both SP and TP skills.
	saved, applied, err = svc.Learn(ctx, saved, "learn-style2", protocol.SkillPurchase{
		Tree:    1,
		Entries: []protocol.SkillPurchaseEntry{{ID: spSkillID, Delta: 1}, {ID: tpSkillID, Delta: 1}},
	})
	if err != nil || !applied {
		t.Fatalf("Style II Learn (SP+TP) failed: %v", err)
	}
	if err := json.Unmarshal(saved.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.LearnedSkills[1][spSkillID] != 1 || st.LearnedSkills[1][tpSkillID] != 1 || st.SkillPoints != [2]uint16{fullSP, fullSP - 25} || st.TechniquePoints != [2]uint16{11, 10} {
		t.Fatalf("Style II points/skills not updated: sp=%v tp=%v learned=%v", st.SkillPoints, st.TechniquePoints, st.LearnedSkills[1])
	}

	// Reset Style II (CMD 483) and verify SP/TP refunded cleanly while Tree 0 stays intact.
	saved, applied, err = svc.ResetSkills(ctx, saved, "reset-style2", 1, prog.SkillPoints)
	if err != nil || !applied {
		t.Fatalf("ResetSkills(tree=1) failed: %v", err)
	}
	if err := json.Unmarshal(saved.State, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.LearnedSkills[1]) != 0 || st.SkillPoints[1] != fullSP || st.TechniquePoints[1] != 11 {
		t.Fatalf("unexpected state after Style II reset: sp=%v tp=%v learned=%v", st.SkillPoints, st.TechniquePoints, st.LearnedSkills[1])
	}

	// Reject Gaiden (job=9 Dark Knight) and under-level character.
	dk := saved
	dk.Profession = 9
	if _, _, err := svc.ChangeAdvancement(ctx, dk, "dk-fail", 1, false, prog.SkillPoints); err == nil {
		t.Fatal("expected Dark Knight advancement rejection")
	}
	underSt := initState
	underSt.Level = 14
	underRaw, _ := json.Marshal(underSt)
	under := saved
	under.State = underRaw
	if _, _, err := svc.ChangeAdvancement(ctx, under, "lv14-fail", 1, false, prog.SkillPoints); err == nil {
		t.Fatal("expected Lv 14 advancement rejection")
	}
}
