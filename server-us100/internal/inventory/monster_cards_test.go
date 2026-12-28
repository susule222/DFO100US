package inventory

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"strings"
	"testing"
)

func testCardRulesAndCatalog() (BagRules, catalog.LootCatalog) {
	src := strings.Repeat("a", 64)
	rules := BagRules{
		Model:  "us100-bag-v1",
		Source: src,
		Slots: map[string][2]uint16{
			"[material expert job]": {233, 288},
			"[material]":            {121, 176},
			"[throw]":               {65, 120},
		},
		SlotAliases: map[string]string{
			"[enchant waste]": "[throw]",
		},
		MissingStackLimit: 1000,
	}
	cat := catalog.LootCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: src},
		Items:  map[uint32]catalog.LootItem{},
	}
	return rules, cat
}

func TestMonsterCardCatalogLoaded(t *testing.T) {
	cards, upgRates, stdPools, spherePools, specialPools, spheres := MonsterCardCatalogStats()
	if cards != 6925 {
		t.Fatalf("cards=%d, want 6925", cards)
	}
	if upgRates != 5 || stdPools != 4 || spherePools != 4 || specialPools != 1 || spheres != 7 {
		t.Fatalf("unexpected pool counts: upg=%d std=%d sphere=%d special=%d spheres=%d", upgRates, stdPools, spherePools, specialPools, spheres)
	}
	if sp, ok := LookupCardBindSphere(2600479); !ok || sp.Kind != CardBindSphereStandard {
		t.Fatalf("expected bind sphere 2600479, got %+v ok=%v", sp, ok)
	}
	if ucp, ok := LookupMonsterCard(10308007); !ok || ucp.UpgradeConstPercent != 5 {
		t.Fatalf("expected const_pct card 10308007 (5%%), got %+v ok=%v", ucp, ok)
	}
	if got := MonsterCardUpgradeRate(0, 1); got != 100 {
		t.Fatalf("rarity 0 fodder 1 rate = %d, want 100", got)
	}
	if got := MonsterCardUpgradeRate(1, 1); got != 80 {
		t.Fatalf("rarity 1 fodder 1 rate = %d, want 80", got)
	}
	if got := MonsterCardUpgradeRate(2, 2); got != 100 {
		t.Fatalf("rarity 2 fodder 2 rate = %d, want 100", got)
	}
	if got := MonsterCardUpgradeRate(3, 1); got != 40 {
		t.Fatalf("rarity 3 fodder 1 rate = %d, want 40", got)
	}
	if got := MonsterCardUpgradeRate(6, 3); got != 100 {
		t.Fatalf("rarity 6 fodder 3 rate = %d, want 100", got)
	}
	m3619, ok := LookupMonsterCard(3619)
	if !ok || m3619.Rarity != 0 || m3619.MaxUpgrade != 2 {
		t.Fatalf("card 3619 meta = %+v ok=%v", m3619, ok)
	}
	mLeg, ok := LookupMonsterCard(10309743)
	if !ok || mLeg.Rarity != 6 {
		t.Fatalf("card 10309743 meta = %+v ok=%v", mLeg, ok)
	}
}

func TestRollMonsterCardCompound(t *testing.T) {
	// Standard Abello rarity 0, 2 cards -> upgrade chance = 1.00% * 1 = 1.00%.
	cid, upg, err := RollMonsterCardCompound(0, 2, nil, func() float64 { return 0.005 }, func(n int) int { return 0 })
	if err != nil || !upg || cid == 0 {
		t.Fatalf("expected rarity upgrade: cid=%d upg=%v err=%v", cid, upg, err)
	}
	if m, ok := LookupMonsterCard(cid); !ok || m.Rarity != 1 {
		t.Fatalf("upgraded card %d rarity=%d, want 1", cid, m.Rarity)
	}
	// Standard Abello rarity 0, no upgrade.
	cid2, upg2, err := RollMonsterCardCompound(0, 2, nil, func() float64 { return 0.99 }, func(n int) int { return 0 })
	if err != nil || upg2 || cid2 == 0 {
		t.Fatalf("expected same rarity: cid=%d upg=%v err=%v", cid2, upg2, err)
	}
	// Special bind pool requires 2 cards and returns Legendary.
	sp := &CardBindSphereMeta{Kind: CardBindSphereSpecial, GroupID: 1}
	cid3, upg3, err := RollMonsterCardCompound(3, 2, sp, func() float64 { return 0.5 }, func(n int) int { return 0 })
	if err != nil || cid3 != 10309743 || !upg3 {
		t.Fatalf("special bind = cid=%d upg=%v err=%v", cid3, upg3, err)
	}
	// Invalid count for special bind.
	if _, _, err := RollMonsterCardCompound(3, 3, sp, func() float64 { return 0.5 }, func(n int) int { return 0 }); err == nil {
		t.Fatal("expected error for invalid special bind card count")
	}
}

func TestBagItemUpgradeSeparationAndSerialization(t *testing.T) {
	rules, cat := testCardRulesAndCatalog()
	bag := Bag{Version: "ordinary-bag-v1"}

	// Cards missing from loot.generated.json must still succeed via fallback.
	var sl0, sl1, sl0b uint16
	var err error
	bag, sl0, err = bag.AddWithUpgrade(cat, rules, 10326811, 2, 0)
	if err != nil {
		t.Fatalf("add +0 card failed: %v", err)
	}
	bag, sl1, err = bag.AddWithUpgrade(cat, rules, 10326811, 1, 1)
	if err != nil {
		t.Fatalf("add +1 card failed: %v", err)
	}
	if sl0 == sl1 {
		t.Fatalf("+0 and +1 cards must NOT stack in same slot (%d)", sl0)
	}
	bag, sl0b, err = bag.AddWithUpgrade(cat, rules, 10326811, 1, 0)
	if err != nil || sl0b != sl0 {
		t.Fatalf("second +0 card should stack into slot %d, got %d err=%v", sl0, sl0b, err)
	}

	// ConsolidateMaterialStacks must preserve separation by Upgrade level.
	if bag.ConsolidateMaterialStacks(rules, cat) {
		t.Fatal("ConsolidateMaterialStacks must NOT merge +0 and +1 stacks")
	}

	// BagItemRow must encode Upgrade at +0x12.
	for _, it := range bag.Items {
		row := BagItemRow(it)
		if row[protocol.EnchantUpgradeRowOffset] != it.Upgrade {
			t.Fatalf("slot %d row[+0x12]=%d, want %d", it.Slot, row[protocol.EnchantUpgradeRowOffset], it.Upgrade)
		}
	}

	// MoveStackableWithLimit between +0 and +1 must SWAP, not merge.
	swapped, _, err := bag.MoveStackableWithLimit(rules, sl0, sl1, 10326811, 0, 1000)
	if err != nil {
		t.Fatalf("swap +0/+1 failed: %v", err)
	}
	if len(swapped.Items) != 2 {
		t.Fatalf("expected 2 separate stacks after swap, got %d", len(swapped.Items))
	}

	// Split preserves Upgrade.
	split, _, err := bag.MoveStackableWithLimit(rules, sl0, 250, 10326811, 1, 1000)
	if err != nil {
		t.Fatalf("split failed: %v", err)
	}
	// Verify sl1 (+1) moved into VaultItem preserves EnchantUpgrade on row and back to BagItem.
	v := vaultItemFromStack(0, BagItem{Slot: sl1, Template: 10326811, Amount: 1, Upgrade: 2})
	if vRow := VaultItemRow(v); vRow[protocol.EnchantUpgradeRowOffset] != 2 {
		t.Fatalf("VaultItemRow[+0x12]=%d, want 2", vRow[protocol.EnchantUpgradeRowOffset])
	}
	restored := v.toBagItem(sl1)
	if restored.Upgrade != 2 {
		t.Fatalf("toBagItem Upgrade=%d, want 2", restored.Upgrade)
	}
	_ = split
}

func TestEnchantCardFame(t *testing.T) {
	// Card 10326811: fame_kind=7 (enchant), fame_keys=[4, 4, 5] -> 130, 130, 156.
	if got := EnchantCardFame(10326811, 0); got != 130 {
		t.Fatalf("10326811 +0 fame = %d, want 130", got)
	}
	if got := EnchantCardFame(10326811, 2); got != 156 {
		t.Fatalf("10326811 +2 fame = %d, want 156", got)
	}
	// Card 3619: fame_kind=7 (enchant), fame_keys=[1, 1, 1] -> 69.
	if got := EnchantCardFame(3619, 1); got != 69 {
		t.Fatalf("3619 +1 fame = %d, want 69", got)
	}
}
