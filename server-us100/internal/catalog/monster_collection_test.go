package catalog

import (
	"path/filepath"
	"testing"
)

func TestLoadMonsterCollectionCatalog(t *testing.T) {
	cat, err := LoadMonsterCollectionCatalog(filepath.Join("..", "..", "configs", "us100", "monster_collection.generated.json"))
	if err != nil {
		t.Fatalf("LoadMonsterCollectionCatalog: %v", err)
	}
	if len(cat.Groups) != 13 {
		t.Fatalf("groups=%d want 13", len(cat.Groups))
	}
	totalRewards := 0
	for _, g := range cat.Groups {
		if len(g.Rewards) != 3 {
			t.Fatalf("group %d rewards=%d want 3", g.No, len(g.Rewards))
		}
		totalRewards += len(g.Rewards)
	}
	if totalRewards != 39 {
		t.Fatalf("rewards=%d want 39", totalRewards)
	}
	if len(cat.Collections) != 165 {
		t.Fatalf("collections=%d want 165", len(cat.Collections))
	}
	if len(cat.Pieces) != 834 {
		t.Fatalf("pieces=%d want 834", len(cat.Pieces))
	}
	if got := cat.MonsterCollectionStackableCount(); got != 1660 {
		t.Fatalf("linked_stackables=%d want 1660", got)
	}

	// Verify collection #2 uses pieceNo 6..10 (not 1..5).
	c2, ok := cat.CollectionByNo(2)
	if !ok {
		t.Fatal("missing collection 2")
	}
	req0, ok := c2.GradeReq(0)
	if !ok || req0.PieceNo != 6 || req0.RequiredCount != 10 {
		t.Fatalf("collection 2 grade 0 req = %+v (ok=%v), want piece 6 x10", req0, ok)
	}
	if _, ok := c2.GradeReq(5); ok {
		t.Fatal("collection 2 grade 5 should not be upgradeable")
	}

	// Verify Bakal Group 13 max stars = 95, milestones 30/60/95.
	g13, ok := cat.GroupByNo(13)
	if !ok {
		t.Fatal("missing group 13")
	}
	var maxStars uint32
	for _, cid := range g13.CollectionNos {
		c, ok := cat.CollectionByNo(cid)
		if !ok {
			t.Fatalf("group 13 references missing collection %d", cid)
		}
		maxStars += c.MaxGrade()
	}
	if maxStars != 95 {
		t.Fatalf("group 13 maxStars=%d want 95", maxStars)
	}
	r1, ok := g13.RewardByIndex(1)
	if !ok || r1.RequiredStars != 30 || r1.ItemID != 10337194 {
		t.Fatalf("group 13 reward 1 = %+v ok=%v", r1, ok)
	}
	r2, ok := g13.RewardByIndex(2)
	if !ok || r2.RequiredStars != 60 || r2.ItemID != 10336358 {
		t.Fatalf("group 13 reward 2 = %+v ok=%v", r2, ok)
	}
	r3, ok := g13.RewardByIndex(3)
	if !ok || r3.RequiredStars != 95 || r3.ItemID != 10336359 {
		t.Fatalf("group 13 reward 3 = %+v ok=%v", r3, ok)
	}

	// Verify stackable lookup and monster lookup.
	p1, ok := cat.PieceByStackable(10329653)
	if !ok || p1.No != 1 || p1.CollectionNo != 1 || p1.Grade != 1 {
		t.Fatalf("piece for stackable 10329653 = %+v ok=%v", p1, ok)
	}
	mc, ok := cat.CollectionByMonster(109013943)
	if !ok || mc.No != 1 {
		t.Fatalf("collection for monster 109013943 = %+v ok=%v", mc, ok)
	}
}
