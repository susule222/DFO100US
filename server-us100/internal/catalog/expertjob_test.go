package catalog

import "testing"

func TestLoadExpertJobCatalog(t *testing.T) {
	cat, err := LoadExpertJobCatalog("../../configs/us100/expertjob.generated.json")
	if err != nil || cat == nil {
		t.Fatalf("expected expertjob.generated.json to load: %v", err)
	}
	if len(cat.Jobs) != 4 {
		t.Fatalf("expected 4 jobs, got %d", len(cat.Jobs))
	}
	// Animator (4)
	if r, ok := cat.FindRecipe(2600083); !ok || r.Job != ExpertJobIDAnimator || r.NeedRank != 1 {
		t.Fatalf("unexpected recipe 2600083: ok=%v %+v", ok, r)
	}
	for _, rid := range []uint32{10015514, 2600146, 2600147, 2600148} {
		r, ok := cat.FindRecipe(rid)
		if !ok || r.Job != ExpertJobIDAnimator || len(r.Inputs) == 0 || r.Output.Template == 0 {
			t.Fatalf("unexpected animator recipe %d: ok=%v %+v", rid, ok, r)
		}
	}
	recipes, rarities := cat.AutoLearnRecipesForRank(ExpertJobIDAnimator, 1)
	if len(recipes) != 1 || recipes[0] != 2600083 || len(rarities) != 0 {
		t.Fatalf("unexpected animator rank-1 auto-learn: recipes=%v rarities=%v", recipes, rarities)
	}
	// Enchanter (1) rarity recipes
	recipes, rarities = cat.AutoLearnRecipesForRank(ExpertJobIDEnchanter, 1)
	if len(recipes) != 0 || len(rarities) != 1 || rarities[0] != 0 {
		t.Fatalf("unexpected enchanter rank-1 auto-learn: recipes=%v rarities=%v", recipes, rarities)
	}
	rr, beadID, ok := cat.FindRarityRecipeByCard(3619)
	if !ok || rr.Rarity != 0 || beadID != 2600313 {
		t.Fatalf("unexpected card 3619 binding: ok=%v rr=%+v bead=%d", ok, rr, beadID)
	}
	// Rank progression
	if got := cat.RankForExp(ExpertJobIDAnimator, 0); got != 1 {
		t.Fatalf("exp 0 rank=%d want 1", got)
	}
	if got := cat.RankForExp(ExpertJobIDAnimator, 20); got != 2 {
		t.Fatalf("exp 20 rank=%d want 2", got)
	}
	if got := cat.RankForExp(ExpertJobIDAnimator, 1195); got != 11 {
		t.Fatalf("exp 1195 rank=%d want 11", got)
	}
	// Extract tools for all 3 jobs
	for _, tc := range []struct {
		tpl  uint32
		job  byte
		rank int
	}{
		{2600474, ExpertJobIDAnimator, 1},
		{2600549, ExpertJobIDAnimator, 11},
		{2600463, ExpertJobIDAlchemist, 1},
		{2600547, ExpertJobIDAlchemist, 11},
		{2600482, ExpertJobIDEnchanter, 1},
		{2600550, ExpertJobIDEnchanter, 11},
	} {
		job, tool, ok := cat.FindExtractTool(tc.tpl)
		if !ok || job != tc.job || tool.NeedRank != tc.rank {
			t.Fatalf("tool %d: ok=%v job=%d tool=%+v", tc.tpl, ok, job, tool)
		}
	}

	// P0-2: Enchanter Legendary Card (rarity 6) uses index 5 (90% at rank 10, 100% at rank 11)
	if rate, _, _ := cat.MonsterCardRateAndExp(ExpertJobIDEnchanter, 10, 6); rate != 90 {
		t.Fatalf("legendary rate at rank 10 = %d, want 90", rate)
	}
	if rate, _, _ := cat.MonsterCardRateAndExp(ExpertJobIDEnchanter, 11, 6); rate != 100 {
		t.Fatalf("legendary rate at rank 11 = %d, want 100", rate)
	}

	// P0-4: Reverse bead lookup & synthesized missing rare beads in MergeLootOverlay
	if cardID, ok := cat.FindCardByBead(10305207); !ok || cardID != 10305193 {
		t.Fatalf("FindCardByBead(10305207) = (%d, %v), want (10305193, true)", cardID, ok)
	}
	merged := cat.MergeLootOverlay(LootCatalog{})
	for _, beadID := range []uint32{10305207, 10305208, 10305217} {
		if it, ok := merged.Items[beadID]; !ok || it.Kind != "stackable" {
			t.Fatalf("MergeLootOverlay missing synthesized bead %d: %+v", beadID, it)
		}
	}

	// P1-6: Animator rarity 0..3 extraction yields base 1/2/3/4
	for rar := int32(0); rar <= 3; rar++ {
		outs, expGain, ok := cat.ResolveExtraction(ExpertJobIDAnimator, 2600474, 25, rar, []byte("seed-anim"))
		if !ok || len(outs) == 0 || outs[0].Template != 2610042 || outs[0].Count != uint32(rar+1) || expGain == 0 {
			t.Fatalf("Animator rarity %d extraction = (%+v, exp=%d, ok=%v), want tpl=2610042 qty=%d", rar, outs, expGain, ok, rar+1)
		}
	}

	// P1-9: Enchanter shop level tracks rank 1..11; Disassembler preserves persisted level
	if lvl := cat.ShopLevelForJob(ExpertJobIDEnchanter, 11, 1); lvl != 11 {
		t.Fatalf("Enchanter ShopLevelForJob rank 11 = %d, want 11", lvl)
	}
	if lvl := cat.ShopLevelForJob(ExpertJobIDDisassembler, 11, 4); lvl != 4 {
		t.Fatalf("Disassembler ShopLevelForJob persisted 4 = %d, want 4", lvl)
	}
}
