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

func TestUS100ExistingGhostbladeGetsPassiveRanksWithoutSaveMigration(t *testing.T) {
	const dir = "../../configs/us100/"
	c, err := catalog.LoadCharacters(dir + "characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	l, err := LoadLearningCatalog(dir+"skills.generated.json", c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	s := Service{Catalog: c, Learning: l, V224: true}
	p := c.Professions[0]
	st := State{
		Level: 32, Advancement: 5, InitialSkills: p.InitialSkills, SourceSHA256: p.RawSHA256,
		SkillPoints: [2]uint16{25, 2010}, LearnedSkills: [2]map[uint16]byte{{283: 1}, nil},
		SkillSlots: [2]map[uint16]uint16{{283: 7}, nil},
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	role := storage.Character{Profession: 0, ConfigVersion: c.Source.Checksum, State: raw}
	trees, err := s.entrySkillTrees(role, st)
	if err != nil {
		t.Fatal(err)
	}
	for style, tree := range trees {
		got := map[uint16]byte{}
		for _, row := range tree {
			got[row.ID] = row.Level
		}
		if got[281] != 1 || got[305] != 1 || got[295] != 0 || got[283] != byte(1-style) {
			t.Fatalf("unexpected entry ranks in style %d: %v", style, got)
		}
		rows, err := s.skillRows(role, st, style)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if (row.ID == 281 || row.ID == 305) && row.Slot < 14 {
				t.Fatalf("passive added to a shortcut: %+v", row)
			}
			if row.ID == 283 && row != (protocol.LearnedSkill{ID: 283, Slot: 7, Level: 1}) {
				t.Fatalf("existing shortcut changed: %+v", row)
			}
		}
	}
	if st.LearnedSkills[0][281] != 0 || st.LearnedSkills[0][305] != 0 || st.SkillPoints != [2]uint16{25, 2010} {
		t.Fatalf("projection mutated stored rank or SP: %+v", st)
	}
	other := role
	other.ConfigVersion = "another archive"
	if got := s.advancementSkillGrants(other, st); len(got) != 0 {
		t.Fatalf("wrong archive granted passives: %v", got)
	}
	st.Level = 14
	if got := s.advancementSkillGrants(role, st); len(got) != 0 {
		t.Fatalf("below advancement level granted passives: %v", got)
	}
}

func TestUS100GhostbladeAwakeningActiveAutoGrantAndScaling(t *testing.T) {
	const dir = "../../configs/us100/"
	ctx := context.Background()
	cat, err := catalog.LoadCharacters(dir + "characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := LoadLearningCatalog(dir+"skills.generated.json", cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "gb1a.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	acctID, err := store.DevelopmentAccount(ctx, "gb1a-tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := cat.Professions[0]
	st := State{
		Level:         50,
		Advancement:   5,
		Awakening:     1,
		InitialSkills: p0.InitialSkills,
		SourceSHA256:  p0.RawSHA256,
		SkillPoints:   [2]uint16{1000, 1000},
		LearnedSkills: [2]map[uint16]byte{{296: 1, 298: 1}, nil},
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Ghost48",
		Profession:    0,
		ConfigVersion: cat.Source.Checksum,
		State:         raw,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, Catalog: cat, Learning: tree, V224: true}

	// Verify 1st Awakening Active (ID 297, 冥夜鬼天杀) scales automatically at 5-level intervals.
	for _, tc := range []struct {
		level    byte
		wantRank byte
	}{
		{49, 0},
		{50, 1},
		{54, 1},
		{55, 2},
		{60, 3},
		{100, 11},
	} {
		probeSt := st
		probeSt.Level = tc.level
		probeRaw, _ := json.Marshal(probeSt)
		probeRole := role
		probeRole.State = probeRaw
		trees, err := svc.entrySkillTrees(probeRole, probeSt)
		if err != nil {
			t.Fatalf("level %d entrySkillTrees: %v", tc.level, err)
		}
		got := map[uint16]byte{}
		for _, r := range trees[0] {
			got[r.ID] = r.Level
		}
		if got[297] != tc.wantRank {
			t.Fatalf("level %d skill 297 rank=%d, want %d", tc.level, got[297], tc.wantRank)
		}
		if got[281] != 1 || got[305] != 1 || got[197] != 1 || got[495] != 1 || got[501] != 1 {
			t.Fatalf("level %d missing Ghostblade base grants: %v", tc.level, got)
		}
	}

	// Manual purchase/refund on auto-scaled 1A active (ID 297) must be rejected.
	for _, refund := range []byte{0, 1} {
		if _, _, err := svc.Learn(ctx, role, "gb1a-manual-297", protocol.SkillPurchase{
			Tree:    0,
			Entries: []protocol.SkillPurchaseEntry{{ID: 297, Delta: 1, Refund: refund}},
		}); err == nil {
			t.Fatalf("expected rejection for manual Learn on auto-grant 297 (refund=%d)", refund)
		}
	}

	// Verify MoveSkill onto a quickbar slot succeeds for active auto-granted skill 297.
	rows, err := svc.skillRows(role, st, 0)
	if err != nil {
		t.Fatal(err)
	}
	var slot297 uint16
	for _, r := range rows {
		if r.ID == 297 {
			slot297 = r.Slot
			break
		}
	}
	if slot297 < 14 {
		t.Fatalf("expected unplaced slot >= 14 for newly granted active 297, got %d", slot297)
	}
	moved, applied, err := svc.MoveSkill(ctx, role, "gb1a-move-297", protocol.SkillMove{Tree: 0, From: byte(slot297), To: 5})
	if err != nil || !applied {
		t.Fatalf("MoveSkill on auto-granted 1A active failed: applied=%v err=%v", applied, err)
	}
	var movedSt State
	if err := json.Unmarshal(moved.State, &movedSt); err != nil {
		t.Fatal(err)
	}
	if movedSt.SkillSlots[0][297] != 5 || movedSt.LearnedSkills[0][297] != 0 {
		t.Fatalf("unexpected moved state for 297: slot=%d learned=%d", movedSt.SkillSlots[0][297], movedSt.LearnedSkills[0][297])
	}
}

func TestUS100AllProfessionsAutoGrantsAndEntrySkillsPalette(t *testing.T) {
	const dir = "../../configs/us100/"
	ctx := context.Background()
	cat, err := catalog.LoadCharacters(dir + "characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := LoadLearningCatalog(dir+"skills.generated.json", cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	if advancementGrants.source != cat.Source.Checksum {
		t.Fatalf("manifest source mismatch: %s != %s", advancementGrants.source, cat.Source.Checksum)
	}

	// Verify every manifest digest and ensure every job/adv/awk/level projects cleanly into wire palette slots < 255.
	for job, advMap := range advancementGrants.byJobAdv {
		prof, ok := cat.Professions[job]
		if !ok {
			t.Fatalf("missing profession %d in catalog", job)
		}
		if prof.RawSHA256 != advancementGrants.profSHA[job] {
			t.Fatalf("profession %d sha mismatch", job)
		}
		for _, entries := range advMap {
			for _, g := range entries {
				d, exists := tree.index[job][g.ID]
				if !exists || d.SHA256 != g.SHA256 {
					t.Fatalf("manifest entry job=%d adv=%d id=%d digest mismatch", job, g.Advancement, g.ID)
				}
			}
		}
	}

	svc := Service{Catalog: cat, Learning: tree, V224: true}
	for job := byte(0); job <= 15; job++ {
		prof := cat.Professions[job]
		maxAdv := MaxAdvancement(job)
		startAdv := byte(1)
		if maxAdv == 0 {
			startAdv = 0
		}
		for adv := startAdv; adv <= maxAdv; adv++ {
			var found1AActive bool
			for _, g := range advancementGrants.byJobAdv[job][adv] {
				d := tree.index[job][g.ID]
				if il := d.Ints("[interval level]"); len(il) == 1 && il[0] > 0 && d.ForAdvancementAwakening(int(adv), 1) {
					found1AActive = true
					if rank50 := d.autoGrantRank(50, int(adv), 1); rank50 != 1 {
						t.Fatalf("job=%d adv=%d 1A active %d at Lv50 rank=%d, want 1", job, adv, g.ID, rank50)
					}
					if rank100 := d.autoGrantRank(100, int(adv), 1); rank100 < 2 {
						t.Fatalf("job=%d adv=%d 1A active %d at Lv100 rank=%d, want >=2", job, adv, g.ID, rank100)
					}
				}
			}
			if maxAdv > 0 && !found1AActive {
				t.Fatalf("subclass job=%d adv=%d missing 1st Awakening auto-scaling active skill", job, adv)
			}

			for awk := byte(0); awk <= 3; awk++ {
				for _, lv := range []byte{15, 50, 75, 85, 100} {
					st := State{
						Level:         lv,
						Advancement:   adv,
						Awakening:     awk,
						InitialSkills: prof.InitialSkills,
						SourceSHA256:  prof.RawSHA256,
					}
					raw, _ := json.Marshal(st)
					role := storage.Character{Profession: job, ConfigVersion: cat.Source.Checksum, State: raw}
					payload, err := svc.EntrySkills(role)
					if err != nil || len(payload) == 0 {
						t.Fatalf("EntrySkills job=%d adv=%d awk=%d lv=%d failed: %v", job, adv, awk, lv, err)
					}
					rows, err := svc.skillRows(role, st, 0)
					if err != nil {
						t.Fatalf("skillRows job=%d adv=%d awk=%d lv=%d failed: %v", job, adv, awk, lv, err)
					}
					used := map[uint16]bool{}
					for _, r := range rows {
						if r.Slot >= 255 || used[r.Slot] {
							t.Fatalf("job=%d adv=%d invalid/dup slot %d for skill %d", job, adv, r.Slot, r.ID)
						}
						used[r.Slot] = true
					}
				}
			}
		}
	}

	// Spot-check client-hardcoded, zero-SP, and Neo-replaced subclass skills across professions.
	spotCases := []struct {
		name string
		job  byte
		adv  byte
		awk  byte
		lv   byte
		paid map[uint16]byte
		want map[uint16]byte
	}{
		{"Summoner 4 spirit summons", 3, 2, 0, 15, nil, map[uint16]byte{21: 1, 22: 1, 23: 1, 24: 1}},
		{"Exorcist Baekho zero-SP", 4, 3, 0, 30, nil, map[uint16]byte{136: 1, 257: 1}},
		{"Vagabond Quintuple Strength", 11, 4, 0, 15, nil, map[uint16]byte{81: 1, 83: 1, 95: 1, 251: 1}},
		{"BattleMage 1A/2A active transform", 3, 3, 2, 85, map[uint16]byte{406: 1}, map[uint16]byte{305: 8, 83: 1, 247: 1}},
		{"BattleMage 3A replaces 1A/2A transform", 3, 3, 3, 100, nil, map[uint16]byte{305: 11, 397: 1, 83: 0, 247: 0}},
		{"Mistress 1A + prereq Flower + 0TP", 14, 4, 1, 60, nil, map[uint16]byte{77: 3, 108: 1, 259: 1}},
		{"Berserker 0SP + 0TP RecklessEx", 0, 3, 1, 55, map[uint16]byte{40: 1}, map[uint16]byte{10: 1, 248: 1, 149: 1, 85: 2}},
		{"DarkKnight 1A Awakening", 9, 0, 1, 50, nil, map[uint16]byte{263: 1}},
		{"Creator base + 1A + 3A", 10, 0, 3, 100, nil, map[uint16]byte{251: 1, 255: 1, 268: 1, 408: 1, 410: 1}},
	}
	for _, sc := range spotCases {
		prof := cat.Professions[sc.job]
		st := State{
			Level:         sc.lv,
			Advancement:   sc.adv,
			Awakening:     sc.awk,
			InitialSkills: prof.InitialSkills,
			SourceSHA256:  prof.RawSHA256,
			LearnedSkills: [2]map[uint16]byte{sc.paid, nil},
		}
		raw, _ := json.Marshal(st)
		ranks, err := svc.effectiveSkillRanks(storage.Character{Profession: sc.job, ConfigVersion: cat.Source.Checksum, State: raw}, st, 0)
		if err != nil {
			t.Fatalf("%s effectiveSkillRanks: %v", sc.name, err)
		}
		for sid, wantRank := range sc.want {
			if ranks[sid] != wantRank {
				t.Fatalf("%s skill %d rank=%d, want %d", sc.name, sid, ranks[sid], wantRank)
			}
		}
	}

	// Verify learning a paid prerequisite activates a 0-SP sub-skill and refunding it cleans it up cleanly.
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "sb_prereq.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "sb-tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := cat.Professions[0]
	sbState := State{
		Level:         50,
		Advancement:   2,
		Awakening:     1,
		InitialSkills: p0.InitialSkills,
		SourceSHA256:  p0.RawSHA256,
		SkillPoints:   [2]uint16{500, 500},
		LearnedSkills: [2]map[uint16]byte{{25: 1, 41: 1, 36: 1, 75: 1}, nil},
	}
	sbRaw, _ := json.Marshal(sbState)
	sbRole, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "SoulBender45",
		Profession:    0,
		ConfigVersion: cat.Source.Checksum,
		State:         sbRaw,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	liveSvc := Service{Store: store, Catalog: cat, Learning: tree, V224: true}
	bought, applied, err := liveSvc.Learn(ctx, sbRole, "buy-kalla-82", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 82, Delta: 1}},
	})
	if err != nil || !applied {
		t.Fatalf("buy Soul Bender skill 82 failed: applied=%v err=%v", applied, err)
	}
	var boughtSt State
	_ = json.Unmarshal(bought.State, &boughtSt)
	ranksAfterBuy, err := liveSvc.effectiveSkillRanks(bought, boughtSt, 0)
	if err != nil || ranksAfterBuy[262] != 1 {
		t.Fatalf("expected 0-SP Dark Flame Sword 262 projected after learning 82, got %d (err=%v)", ranksAfterBuy[262], err)
	}
	refunded, applied, err := liveSvc.Learn(ctx, bought, "refund-kalla-82", protocol.SkillPurchase{
		Tree:    0,
		Entries: []protocol.SkillPurchaseEntry{{ID: 82, Delta: 1, Refund: 1}},
	})
	if err != nil || !applied {
		t.Fatalf("refund Soul Bender skill 82 failed when 0-SP child 262 depended on it: applied=%v err=%v", applied, err)
	}
	var refSt State
	_ = json.Unmarshal(refunded.State, &refSt)
	ranksAfterRef, err := liveSvc.effectiveSkillRanks(refunded, refSt, 0)
	if err != nil || ranksAfterRef[262] != 0 || refSt.SkillPoints[0] != 500 {
		t.Fatalf("expected 262 cleared and SP restored to 500 after refunding 82, got rank=%d sp=%d err=%v", ranksAfterRef[262], refSt.SkillPoints[0], err)
	}
}
