package inventory

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"testing"
	"time"
)

func TestStackablesMetaLoadedAndClassified(t *testing.T) {
	count := StackableMetaCount()
	if count < 100000 {
		t.Fatalf("expected >100,000 PVF stackables loaded, got %d", count)
	}
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	if rules.QuickSlots != [2]uint16{3, 8} {
		t.Fatalf("quick_slots=%v, want [3 8]", rules.QuickSlots)
	}

	cases := []struct {
		id      uint32
		wantCat string
	}{
		{1141, "[throw]"},                  // [quest receive] -> Consumable (enum 19)
		{6515, "[throw]"},                  // [material instant item] -> Consumable (enum 47)
		{10327281, "[material]"},           // [material]
		{2610042, "[material expert job]"}, // [material expert job]
		{10165055, "[quest]"},              // [quest]
		{490706359, EmblemBagCategory},     // [avatar emblem]
		{2600474, "[throw]"},               // [unlimited town and dungeon]
		{10338234, "[throw]"},              // [booster]
		{50051600, "[throw]"},              // [creature expitem] -> Consumable (enum 37)
	}
	for _, tc := range cases {
		cat, _, known := ResolveStackableCategory(rules, nil, tc.id)
		if !known {
			t.Errorf("template %d not recognized by ResolveStackableCategory", tc.id)
			continue
		}
		if cat != tc.wantCat {
			t.Errorf("template %d resolved to %q, want %q", tc.id, cat, tc.wantCat)
		}
	}

	// Verify growth potions & level-up tickets resolved from PVF.
	for _, id := range []uint32{50020670, 50031681, 10323997} {
		bonus, dur, ok := LookupGrowthPotion(id)
		if !ok || bonus < 1.9 || dur != 30*time.Minute {
			t.Errorf("LookupGrowthPotion(%d)=(%v,%v,%v), want ~2.0,30m,true", id, bonus, dur, ok)
		}
	}
	if lv, mn, mx, ok := LookupLevelUpTicket(10327265); !ok || lv != 1 || mn != 1 || mx != 89 {
		t.Errorf("LookupLevelUpTicket(10327265)=(%d,%d,%d,%v), want 1,1,89,true", lv, mn, mx, ok)
	}
	if lv, mn, mx, ok := LookupLevelUpTicket(10327266); !ok || lv != 1 || mn != 1 || mx != 94 {
		t.Errorf("LookupLevelUpTicket(10327266)=(%d,%d,%d,%v), want 1,1,94,true", lv, mn, mx, ok)
	}
	if lv, mn, mx, ok := LookupLevelUpTicket(10327296); !ok || lv != 1 || mn != 10 || mx != 29 {
		t.Errorf("LookupLevelUpTicket(10327296)=(%d,%d,%d,%v), want 1,10,29,true", lv, mn, mx, ok)
	}
	if lv, mn, mx, ok := LookupLevelUpTicket(50005863); !ok || lv != 3 || mx != 83 {
		t.Errorf("LookupLevelUpTicket(50005863)=(%d,%d,%d,%v), want lv=3,max=83,true", lv, mn, mx, ok)
	}

	// [creature expitem] no longer routes to Space 7.
	if IsCreatureStackableTemplate(50051600) || IsCreatureStackableTemplate(10000002) {
		t.Fatal("[creature expitem] must not be classified into Space 7")
	}
	if !IsCreatureStackableTemplate(24) || !IsCreatureStackableTemplate(25) || !IsCreatureStackableTemplate(26) {
		t.Fatal("[creature]/[feed] items 24..26 must remain in Space 7")
	}
}

func TestConsumeUnlimitedAndForbidNonConsumables(t *testing.T) {
	cat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}

	// Unlimited items must succeed without decrementing Amount.
	for _, id := range []uint32{2600474, 161, 1125} {
		b := Bag{Version: "ordinary-bag-v1", Items: []BagItem{{Slot: 105, Template: id, Amount: 1}}}
		after, rem, err := b.Consume(cat, 105, id)
		if err != nil {
			t.Errorf("unlimited item %d consume failed: %v", id, err)
			continue
		}
		if rem != 1 || len(after.Items) != 1 || after.Items[0].Amount != 1 {
			t.Errorf("unlimited item %d was decremented/removed: rem=%d items=%+v", id, rem, after.Items)
		}
	}

	// Non-consumables and unopened booster boxes must be rejected on raw CMD 44.
	for _, id := range []uint32{10327281, 2610042, 10165055, 490706359, 10338234} {
		b := Bag{Version: "ordinary-bag-v1", Items: []BagItem{{Slot: 121, Template: id, Amount: 5}}}
		if _, _, err := b.ConsumeUsable(cat, 121, id); err == nil {
			t.Errorf("non-consumable item %d should be refused by raw Bag.ConsumeUsable", id)
		}
	}
}

func TestAddSplitsMultiStackAndRespectsFullBagAtomicity(t *testing.T) {
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	const tpl uint32 = 99990123
	cat := catalog.LootCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: rules.Source},
		Items: map[uint32]catalog.LootItem{
			tpl: {ID: tpl, Kind: "stackable", StackableType: "[waste]", StackLimit: 10},
		},
	}

	b := Bag{Version: "ordinary-bag-v1", Items: []BagItem{{Slot: 65, Template: tpl, Amount: 4}}}
	b, _, err = b.Add(cat, rules, tpl, 21) // 4 + 21 = 25 -> 10 + 10 + 5
	if err != nil {
		t.Fatalf("multi-stack Add failed: %v", err)
	}
	if len(b.Items) != 3 {
		t.Fatalf("expected 3 stacks, got %+v", b.Items)
	}
	total := uint32(0)
	for _, it := range b.Items {
		if it.Amount > 10 {
			t.Fatalf("stack exceeded limit 10: %+v", it)
		}
		total += it.Amount
	}
	if total != 25 {
		t.Fatalf("total=%d, want 25", total)
	}

	// Atomicity when remaining capacity cannot hold the whole award.
	full := Bag{Version: "ordinary-bag-v1"}
	for slot := uint16(65); slot <= 119; slot++ {
		full.Items = append(full.Items, BagItem{Slot: slot, Template: 6003, Amount: 1})
	}
	full.Items = append(full.Items, BagItem{Slot: 120, Template: tpl, Amount: 6})
	if _, _, err := full.Add(cat, rules, tpl, 5); err == nil {
		t.Fatal("expected atomic failure when bag lacks space for full amount")
	}
	for _, it := range full.Items {
		if it.Slot == 120 && it.Amount != 6 {
			t.Fatalf("failed Add mutated existing stack: %+v", it)
		}
	}
}

func TestQuickSlotAndVaultCrossTabProtection(t *testing.T) {
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}

	// Material cannot move onto quickslot belt.
	b := Bag{Version: "ordinary-bag-v1", Items: []BagItem{
		{Slot: 121, Template: 10327281, Amount: 5},
		{Slot: 65, Template: 7740, Amount: 5},
		{Slot: 233, Template: 2610042, Amount: 5},
		{Slot: 177, Template: 10165055, Amount: 1},
		{Slot: 289, Template: 490706359, Amount: 1},
	}}
	for _, tc := range []struct {
		from uint16
		tpl  uint32
	}{
		{121, 10327281},
		{233, 2610042},
		{177, 10165055},
		{289, 490706359},
	} {
		if _, err := b.MoveStackable(rules, tc.from, 3, tc.tpl); err == nil {
			t.Errorf("non-consumable %d from slot %d was allowed onto quickslot belt", tc.tpl, tc.from)
		}
	}

	// Consumable placed on belt cannot return to Material/Quest/Profession/Emblem.
	onBelt, err := b.MoveStackable(rules, 65, 3, 7740)
	if err != nil {
		t.Fatalf("consumable failed to reach belt: %v", err)
	}
	for _, badTo := range []uint16{121, 122, 177, 233, 289} {
		if _, err := onBelt.MoveStackable(rules, 3, badTo, 7740); err == nil {
			t.Errorf("consumable on belt was allowed to drop into wrong tab slot %d", badTo)
		}
	}
	if _, err := onBelt.MoveStackable(rules, 3, 66, 7740); err != nil {
		t.Errorf("consumable on belt failed to return to consumable slot 66: %v", err)
	}

	// Vault bagSlotAcceptsItem enforces tab boundaries for known PVF stackables.
	matItem := VaultItem{Template: 10327281, Amount: 10}
	consItem := VaultItem{Template: 7740, Amount: 10}
	profItem := VaultItem{Template: 2610042, Amount: 10}
	if !bagSlotAcceptsItem(rules, nil, 121, matItem) {
		t.Fatal("material rejected from material slot 121")
	}
	if bagSlotAcceptsItem(rules, nil, 65, matItem) || bagSlotAcceptsItem(rules, nil, 3, matItem) {
		t.Fatal("material accepted in consumable or quickslot")
	}
	if bagSlotAcceptsItem(rules, nil, 121, consItem) || bagSlotAcceptsItem(rules, nil, 233, consItem) {
		t.Fatal("consumable accepted in material or profession slot")
	}
	if !bagSlotAcceptsItem(rules, nil, 3, consItem) || !bagSlotAcceptsItem(rules, nil, 65, consItem) {
		t.Fatal("consumable rejected from quickslot or consumable slot")
	}
	if bagSlotAcceptsItem(rules, nil, 65, profItem) || !bagSlotAcceptsItem(rules, nil, 233, profItem) {
		t.Fatal("profession item tab check failed")
	}
}

func TestRelocateMisplacedAndConsolidateTabStacks(t *testing.T) {
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	cat := catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: rules.Source}, Items: map[uint32]catalog.LootItem{}}

	b := Bag{
		Version: "ordinary-bag-v1",
		Items: []BagItem{
			// Duplicate 10327304 like live char 48: slot 66 amt=2, slot 67 amt=6 -> slot 66 amt=8
			{Slot: 66, Template: 10327304, Amount: 2},
			{Slot: 67, Template: 10327304, Amount: 6},
			// Misplaced material on quickslot belt slot 4 -> should move to 121
			{Slot: 4, Template: 10327281, Amount: 12},
			// Misplaced [quest receive] 1141 in quest tab 177 -> should move to consumable 65
			{Slot: 177, Template: 1141, Amount: 1},
		},
	}
	if !b.RelocateMisplacedStackables(rules, cat) {
		t.Fatal("expected misplaced items to relocate")
	}
	if !b.ConsolidateTabStacks(rules, cat) {
		t.Fatal("expected duplicate consumable stacks to consolidate")
	}
	got := map[uint32]BagItem{}
	for _, it := range b.Items {
		if _, dup := got[it.Template]; dup {
			t.Fatalf("duplicate stack remained for template %d: %+v", it.Template, b.Items)
		}
		got[it.Template] = it
	}
	if got[10327304].Slot != 66 || got[10327304].Amount != 8 {
		t.Fatalf("10327304=%+v, want slot 66 amt 8", got[10327304])
	}
	if got[10327281].Slot < 121 || got[10327281].Slot > 176 || got[10327281].Amount != 12 {
		t.Fatalf("10327281=%+v, want material slot 121..176 amt 12", got[10327281])
	}
	if got[1141].Slot < 65 || got[1141].Slot > 120 || got[1141].Amount != 1 {
		t.Fatalf("1141=%+v, want consumable slot 65..120 amt 1", got[1141])
	}
}
