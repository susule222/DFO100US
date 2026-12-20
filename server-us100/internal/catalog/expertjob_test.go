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
}
