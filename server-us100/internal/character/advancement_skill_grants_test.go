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

func TestUS100Awakening3AutoGrants2AActiveAndAppliesSPDiscountAllProfessions(t *testing.T) {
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
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "awk3_2a.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "awk3-tester")
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, Catalog: cat, Learning: tree, V224: true}

	// 1. Chaos (Job 12, Adv 2): ID 105 (黑曜之眸：亚丁降临) scales automatically at Awk=3,
	//    while staying manually purchasable at Awk=2 (200 SP for Lv.1, 100 SP for Lv.2+).
	p12 := cat.Professions[12]
	chaosBase := State{
		Level:         100,
		Advancement:   2,
		Awakening:     3,
		InitialSkills: p12.InitialSkills,
		SourceSHA256:  p12.RawSHA256,
		SkillPoints:   [2]uint16{2000, 2000},
	}
	for _, tc := range []struct {
		level    byte
		wantRank byte
	}{
		{84, 0},
		{85, 1},
		{89, 1},
		{90, 2},
		{94, 2},
		{95, 3},
		{99, 3},
		{100, 4},
	} {
		st := chaosBase
		st.Level = tc.level
		raw, _ := json.Marshal(st)
		ranks, err := svc.effectiveSkillRanks(storage.Character{Profession: 12, ConfigVersion: cat.Source.Checksum, State: raw}, st, 0)
		if err != nil {
			t.Fatalf("chaos lv=%d effectiveSkillRanks: %v", tc.level, err)
		}
		if ranks[105] != tc.wantRank {
			t.Fatalf("chaos lv=%d awk=3 skill 105 rank=%d, want %d", tc.level, ranks[105], tc.wantRank)
		}
	}

	chaosRaw, _ := json.Marshal(chaosBase)
	chaosRole, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "ChaosAwk3",
		Profession:    12,
		ConfigVersion: cat.Source.Checksum,
		State:         chaosRaw,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	// Manual Learn/Refund on 105 must be rejected at Awakening 3.
	for _, refund := range []byte{0, 1} {
		if _, _, err := svc.Learn(ctx, chaosRole, "chaos-manual-105", protocol.SkillPurchase{
			Tree:    0,
			Entries: []protocol.SkillPurchaseEntry{{ID: 105, Delta: 1, Refund: refund}},
		}); err == nil {
			t.Fatalf("expected rejection for manual Learn on auto-granted 2A active 105 at Awk=3 (refund=%d)", refund)
		}
	}
	// MoveSkill onto quickbar succeeds for auto-granted 2A active 105.
	rows, err := svc.skillRows(chaosRole, chaosBase, 0)
	if err != nil {
		t.Fatal(err)
	}
	var slot105 uint16
	for _, r := range rows {
		if r.ID == 105 {
			slot105 = r.Slot
			break
		}
	}
	if slot105 < 14 {
		t.Fatalf("expected unplaced slot >= 14 for newly granted 105, got %d", slot105)
	}
	moved, applied, err := svc.MoveSkill(ctx, chaosRole, "chaos-move-105", protocol.SkillMove{Tree: 0, From: byte(slot105), To: 6})
	if err != nil || !applied {
		t.Fatalf("MoveSkill on auto-granted 105 failed: applied=%v err=%v", applied, err)
	}
	var movedSt State
	_ = json.Unmarshal(moved.State, &movedSt)
	if movedSt.SkillSlots[0][105] != 6 || movedSt.LearnedSkills[0][105] != 0 {
		t.Fatalf("unexpected moved state for 105: slot=%d learned=%d", movedSt.SkillSlots[0][105], movedSt.LearnedSkills[0][105])
	}

	// Verify discounted SP on 1A passive (87: 45-15=30) and 2A passive (102: 80-35=45) at Awk=3.
	boughtPassives, applied, err := svc.Learn(ctx, moved, "chaos-buy-87-102", protocol.SkillPurchase{
		Tree: 0,
		Entries: []protocol.SkillPurchaseEntry{
			{ID: 87, Delta: 1},
			{ID: 102, Delta: 1},
		},
	})
	if err != nil || !applied {
		t.Fatalf("buy discounted 87+102 at Awk=3 failed: applied=%v err=%v", applied, err)
	}
	var bpSt State
	_ = json.Unmarshal(boughtPassives.State, &bpSt)
	if bpSt.SkillPoints[0] != 2000-30-45 {
		t.Fatalf("Awk=3 SP after 87(30)+102(45) = %d, want %d", bpSt.SkillPoints[0], 2000-30-45)
	}
	// ResetSkills must refund exact discounted SP (no SP inflation).
	resetRole, applied, err := svc.ResetSkills(ctx, boughtPassives, "chaos-reset-awk3", 0, nil)
	if err != nil || !applied {
		t.Fatalf("ResetSkills at Awk=3 failed: applied=%v err=%v", applied, err)
	}
	var rsSt State
	_ = json.Unmarshal(resetRole.State, &rsSt)
	if rsSt.SkillPoints[0] != 2000 {
		t.Fatalf("ResetSkills refunded SP to %d, want 2000", rsSt.SkillPoints[0])
	}

	// 2. Verify Awk=2 charges full undiscounted SP (87=45, 102=80, 105=200/100) and
	//    ApplySPDiscountTransition refunds exact discounts (500 + 75 + 175 = 750 SP)
	//    and keeps 105 hotbar slot while removing 105 from LearnedSkills.
	awk2State := State{
		Level:         100,
		Advancement:   2,
		Awakening:     2,
		InitialSkills: p12.InitialSkills,
		SourceSHA256:  p12.RawSHA256,
		SkillPoints:   [2]uint16{2000, 2000},
	}
	awk2Raw, _ := json.Marshal(awk2State)
	awk2Role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "ChaosAwk2",
		Profession:    12,
		ConfigVersion: cat.Source.Checksum,
		State:         awk2Raw,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	boughtAwk2, applied, err := svc.Learn(ctx, awk2Role, "chaos-awk2-buy", protocol.SkillPurchase{
		Tree: 0,
		Entries: []protocol.SkillPurchaseEntry{
			{ID: 87, Delta: 5},
			{ID: 102, Delta: 5},
			{ID: 105, Delta: 4},
		},
	})
	if err != nil || !applied {
		t.Fatalf("buy 87/102/105 at Awk=2 failed: applied=%v err=%v", applied, err)
	}
	var a2St State
	_ = json.Unmarshal(boughtAwk2.State, &a2St)
	// 87: 5*45 = 225; 102: 5*80 = 400; 105: 200 + 3*100 = 500; total = 1125 -> remaining 875.
	if a2St.SkillPoints[0] != 2000-1125 {
		t.Fatalf("Awk=2 SP after 87(5)+102(5)+105(4) = %d, want %d", a2St.SkillPoints[0], 2000-1125)
	}
	savedSlot105 := a2St.SkillSlots[0][105]
	if !ApplySPDiscountTransition(tree, 12, &a2St) {
		t.Fatal("expected ApplySPDiscountTransition to return true")
	}
	if a2St.SkillPoints[0] != 2000-1125+750 {
		t.Fatalf("SP after discount transition = %d, want %d", a2St.SkillPoints[0], 2000-1125+750)
	}
	if a2St.LearnedSkills[0][105] != 0 || a2St.SkillSlots[0][105] != savedSlot105 {
		t.Fatalf("expected 105 removed from LearnedSkills with slot %d preserved, got learned=%d slot=%d", savedSlot105, a2St.LearnedSkills[0][105], a2St.SkillSlots[0][105])
	}
	transRaw, _ := json.Marshal(a2St)
	transRanks, err := svc.effectiveSkillRanks(storage.Character{Profession: 12, ConfigVersion: cat.Source.Checksum, State: transRaw}, a2St, 0)
	if err != nil || transRanks[105] != 4 {
		t.Fatalf("expected 105 projected at rank 4 after transition, got %d (err=%v)", transRanks[105], err)
	}

	// 3. Verify across ALL 16 professions × all valid advancements at Lv.100, Awk=3:
	//    every zero-cost discounted 2A active auto-grants to rank >= 4 (including DK 255 & Creator 262),
	//    Battle Mage 247 stays 0 at Awk=3, and EntrySkills fits in wire slots < 255.
	for job := byte(0); job <= 15; job++ {
		prof := cat.Professions[job]
		maxAdv := MaxAdvancement(job)
		startAdv := byte(1)
		if maxAdv == 0 {
			startAdv = 0
		}
		for adv := startAdv; adv <= maxAdv; adv++ {
			st := State{
				Level:         100,
				Advancement:   adv,
				Awakening:     3,
				InitialSkills: prof.InitialSkills,
				SourceSHA256:  prof.RawSHA256,
			}
			raw, _ := json.Marshal(st)
			role := storage.Character{Profession: job, ConfigVersion: cat.Source.Checksum, State: raw}
			ranks, err := svc.effectiveSkillRanks(role, st, 0)
			if err != nil {
				t.Fatalf("job=%d adv=%d effectiveSkillRanks: %v", job, adv, err)
			}
			var found2AActive bool
			prereqMap := map[uint16]byte{}
			for id, d := range tree.index[job] {
				if !d.IsZeroCostDiscountedAwakeningSkill(int(adv), 3, true) {
					continue
				}
				found2AActive = true
				pre := d.Ints("[pre required skill]")
				if len(pre) > 0 && len(pre)%2 == 0 {
					for i := 0; i < len(pre); i += 2 {
						pid := uint16(pre[i])
						if prereqMap[pid] < byte(pre[i+1]) {
							prereqMap[pid] = byte(pre[i+1])
						}
					}
					continue
				}
				want := byte(4)
				if gc := d.growCap(int(adv), 3); gc > 0 && gc < int(want) {
					want = byte(gc)
				}
				if ranks[id] < want {
					t.Fatalf("job=%d adv=%d 2A active %d (%s) at Lv100 Awk3 rank=%d, want >=%d", job, adv, id, d.Path, ranks[id], want)
				}
			}
			if !found2AActive {
				t.Fatalf("job=%d adv=%d missing zero-cost discounted 2A active at Awk=3", job, adv)
			}
			// Verify prerequisite-gated 2A actives (e.g. M/F Spitfire 116/165, DK 255, Creator 262)
			// auto-grant once their prerequisite is satisfied.
			if len(prereqMap) > 0 {
				stPre := st
				stPre.LearnedSkills = [2]map[uint16]byte{prereqMap, nil}
				rawPre, _ := json.Marshal(stPre)
				rolePre := storage.Character{Profession: job, ConfigVersion: cat.Source.Checksum, State: rawPre}
				ranksPre, err := svc.effectiveSkillRanks(rolePre, stPre, 0)
				if err != nil {
					t.Fatalf("job=%d adv=%d effectiveSkillRanks(with prereqs): %v", job, adv, err)
				}
				for id, d := range tree.index[job] {
					if !d.IsZeroCostDiscountedAwakeningSkill(int(adv), 3, true) {
						continue
					}
					want := byte(4)
					if gc := d.growCap(int(adv), 3); gc > 0 && gc < int(want) {
						want = byte(gc)
					}
					if ranksPre[id] < want {
						t.Fatalf("job=%d adv=%d prereq-gated 2A active %d (%s) at Lv100 Awk3 rank=%d, want >=%d", job, adv, id, d.Path, ranksPre[id], want)
					}
				}
				if job == 9 && ranksPre[255] != 4 {
					t.Fatalf("DarkKnight 2A active 255 rank=%d, want 4", ranksPre[255])
				}
			}
			if job == 3 && adv == 3 && ranks[247] != 0 {
				t.Fatalf("BattleMage avatar skill 247 must stay 0 at Awk=3, got %d", ranks[247])
			}
			if job == 10 && ranks[262] != 4 {
				t.Fatalf("Creator 2A active 262 rank=%d, want 4", ranks[262])
			}
			if payload, err := svc.EntrySkills(role); err != nil || len(payload) == 0 {
				t.Fatalf("EntrySkills job=%d adv=%d Awk=3 failed: %v", job, adv, err)
			}
		}
	}
}

func TestUS100AssaultBatchLearnSkipsAutoSkillsWhileSingleRejects(t *testing.T) {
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
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "assault_batch.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	acctID, err := store.DevelopmentAccount(ctx, "assault-batch-tester")
	if err != nil {
		t.Fatal(err)
	}
	p2 := cat.Professions[2]
	st := State{
		Level:              100,
		Advancement:        5,
		Awakening:          3,
		SPDiscountUnlocked: true,
		InitialSkills:      p2.InitialSkills,
		SourceSHA256:       p2.RawSHA256,
		SkillPoints:        [2]uint16{14670, 14670},
		TechniquePoints:    [2]uint16{51, 51},
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Assault52",
		Profession:    2,
		ConfigVersion: cat.Source.Checksum,
		State:         raw,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, Catalog: cat, Learning: tree, V224: true}

	// Single-entry manual edit on auto/discounted skills (379 companion, 381 2A active) must still be rejected.
	for _, autoID := range []uint16{379, 381} {
		if _, _, err := svc.Learn(ctx, role, "assault-single-auto", protocol.SkillPurchase{
			Tree:    0,
			Entries: []protocol.SkillPurchaseEntry{{ID: autoID, Delta: 1, Refund: 0}},
		}); err == nil {
			t.Fatalf("expected single-entry rejection for auto skill %d", autoID)
		}
	}

	// Batch containing normal skill 378 plus auto skills 379, 381, 502, 503 must succeed cleanly.
	req := protocol.SkillPurchase{
		Tree: 0,
		Entries: []protocol.SkillPurchaseEntry{
			{ID: 378, Delta: 1, Refund: 0},
			{ID: 379, Delta: 1, Refund: 0},
			{ID: 381, Delta: 1, Refund: 0},
			{ID: 502, Delta: 1, Refund: 0},
			{ID: 503, Delta: 1, Refund: 0},
		},
	}
	saved, applied, err := svc.Learn(ctx, role, "assault-batch-mixed", req)
	if err != nil || !applied {
		t.Fatalf("batch Learn failed: applied=%v err=%v", applied, err)
	}
	var after State
	if err := json.Unmarshal(saved.State, &after); err != nil {
		t.Fatal(err)
	}
	if after.LearnedSkills[0][378] != 1 {
		t.Fatalf("expected skill 378 learned rank 1, got %d", after.LearnedSkills[0][378])
	}
	for _, autoID := range []uint16{379, 381, 502, 503} {
		if after.LearnedSkills[0][autoID] != 0 {
			t.Fatalf("expected auto skill %d not stored in LearnedSkills, got %d", autoID, after.LearnedSkills[0][autoID])
		}
	}
	if resp, err := svc.LearningResponse(saved, req); err != nil || len(resp) == 0 {
		t.Fatalf("LearningResponse for mixed batch failed: len=%d err=%v", len(resp), err)
	}
}
