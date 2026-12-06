package inventory

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"encoding/json"
	"math"
	"testing"
)

func TestBagAtomicCapacityAndPreservesState(t *testing.T) {
	c, e := catalog.LoadLoot("../../configs/loot.next25.json")
	if e != nil {
		t.Fatal(e)
	}
	rules, e := LoadBagRules("../../configs/inventory.compat90.json")
	if e != nil {
		t.Fatal(e)
	}
	var id uint32
	for k, v := range c.Items {
		if v.StackableType == "[throw]" {
			id = k
			break
		}
	}
	if id == 0 {
		t.Fatal("missing real source throwable")
	}
	raw := json.RawMessage(`{"future_field":{"keep":true},"level":3,"experience":2490}`)
	b, e := ReadBag(raw)
	if e != nil {
		t.Fatal(e)
	}
	b, slot, e := b.Add(c, rules, id, 1)
	if e != nil || slot != 65 {
		t.Fatal(slot, e)
	}
	b, slot, e = b.Add(c, rules, id, 2)
	if e != nil || slot != 65 || b.Items[0].Amount != 3 {
		t.Fatal(b, e)
	}
	b, _, e = b.Add(c, rules, 0, 34)
	if e != nil {
		t.Fatal(e)
	}
	saved, e := SaveBag(raw, b)
	if e != nil {
		t.Fatal(e)
	}
	var fields map[string]json.RawMessage
	json.Unmarshal(saved, &fields)
	if string(fields["future_field"]) != `{"keep":true}` || string(fields["experience"]) != "2490" {
		t.Fatal("unrelated state lost")
	}
	restored, e := ReadBag(saved)
	if e != nil || restored.Gold != 34 || len(restored.Items) != 1 {
		t.Fatal(restored, e)
	}
	full := Bag{Version: "ordinary-bag-v1", Gold: math.MaxUint32}
	for n := 65; n <= 120; n++ {
		full.Items = append(full.Items, BagItem{Slot: uint16(n), Template: id, Amount: rules.MissingStackLimit})
	}
	before, _ := json.Marshal(full)
	if _, _, e = full.Add(c, rules, id, 1); e == nil {
		t.Fatal("full bag awarded")
	}
	if _, _, e = full.Add(c, rules, 0, 1); e == nil {
		t.Fatal("gold overflow accepted")
	}
	after, _ := json.Marshal(full)
	if string(before) != string(after) {
		t.Fatal("failed grant mutated bag")
	}
}

func TestMaterialStackingAbove1000AndConsolidation(t *testing.T) {
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	cat := catalog.LootCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: rules.Source},
		Items: map[uint32]catalog.LootItem{
			10307438: {ID: 10307438, Kind: "stackable", StackableType: "[material]", StackLimit: 0},
			99990001: {ID: 99990001, Kind: "stackable", StackableType: "[material]", StackLimit: 1000},
		},
	}

	// 1. Material with omitted PVF [stack limit] (StackLimit==0, e.g. Abyss Fragment 10307438)
	// must stack past 1000 (660 + 500 = 1160 in one slot).
	b := Bag{
		Version: "ordinary-bag-v1",
		Items:   []BagItem{{Slot: 155, Template: 10307438, Amount: 660, SortLocked: true}},
	}
	b, slot, err := b.Add(cat, rules, 10307438, 500)
	if err != nil || slot != 155 || len(b.Items) != 1 || b.Items[0].Amount != 1160 {
		t.Fatalf("expected 660+500 Abyss Fragments to stack in slot 155 as 1160, got slot=%d items=%+v err=%v", slot, b.Items, err)
	}

	// 2. Explicit StackLimit (1000): adding 500 onto 660 must top up 660->1000 and spill only 160.
	b2 := Bag{
		Version: "ordinary-bag-v1",
		Items:   []BagItem{{Slot: 121, Template: 99990001, Amount: 660}},
	}
	b2, _, err = b2.Add(cat, rules, 99990001, 500)
	if err != nil || len(b2.Items) != 2 || b2.Items[0].Amount != 1000 || b2.Items[1].Amount != 160 {
		t.Fatalf("expected partial stack top-up (1000 + 160), got items=%+v err=%v", b2.Items, err)
	}

	// 3. ConsolidateMaterialStacks merges legacy split 660 + 500 (10307438) and 800 + 300 (50052385).
	legacy := Bag{
		Version: "ordinary-bag-v1",
		Items: []BagItem{
			{Slot: 155, Template: 10307438, Amount: 660, SortLocked: true},
			{Slot: 156, Template: 10307438, Amount: 500, SortLocked: true},
			{Slot: 174, Template: 50052385, Amount: 800, SortLocked: true},
			{Slot: 125, Template: 50052385, Amount: 300},
		},
	}
	if !legacy.ConsolidateMaterialStacks(rules, cat) {
		t.Fatal("expected legacy duplicate material stacks to consolidate")
	}
	if len(legacy.Items) != 2 {
		t.Fatalf("expected 2 consolidated material stacks, got %+v", legacy.Items)
	}
	got := map[uint32]BagItem{}
	for _, it := range legacy.Items {
		got[it.Template] = it
	}
	if got[10307438].Slot != 155 || got[10307438].Amount != 1160 || !got[10307438].SortLocked {
		t.Fatalf("unexpected 10307438 after consolidation: %+v", got[10307438])
	}
	if got[50052385].Slot != 174 || got[50052385].Amount != 1100 || !got[50052385].SortLocked {
		t.Fatalf("unexpected 50052385 after consolidation: %+v", got[50052385])
	}
	if legacy.ConsolidateMaterialStacks(rules, cat) {
		t.Fatal("second consolidation should be a no-op")
	}
}

func TestMoveStackableMergesSameMaterialTemplate(t *testing.T) {
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	b := Bag{
		Version: "ordinary-bag-v1",
		Items: []BagItem{
			{Slot: 155, Template: 10307438, Amount: 660, SortLocked: true},
			{Slot: 156, Template: 10307438, Amount: 500},
		},
	}
	merged, moved, err := b.MoveStackableWithLimit(rules, 156, 155, 10307438, 0, 0)
	if err != nil || moved != 500 {
		t.Fatalf("MoveStackableWithLimit merge failed: moved=%d err=%v", moved, err)
	}
	if len(merged.Items) != 1 || merged.Items[0].Slot != 155 || merged.Items[0].Amount != 1160 || !merged.Items[0].SortLocked {
		t.Fatalf("expected single merged stack 1160 at slot 155, got %+v", merged.Items)
	}
}

func TestExpertTownPotionRoutedAndRelocatedToConsumables(t *testing.T) {
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	if got := rules.SlotAliases["[expert town potion]"]; got != "[throw]" {
		t.Fatalf("slot_aliases[[expert town potion]]=%q, want [throw]", got)
	}
	const (
		fatiguePotionTpl uint32 = 50060819
		profMatTpl       uint32 = 2610042
	)
	cat := catalog.LootCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: rules.Source},
		Items: map[uint32]catalog.LootItem{
			fatiguePotionTpl: {ID: fatiguePotionTpl, Kind: "stackable", StackableType: "[expert town potion]", StackLimit: 1000},
			profMatTpl:       {ID: profMatTpl, Kind: "stackable", StackableType: "[material expert job]", StackLimit: 0},
		},
	}

	// 1. Fresh Add puts [expert town potion] in Consumables (65..120) and [material expert job] in Profession (233..288).
	b := Bag{Version: "ordinary-bag-v1"}
	b, slot, err := b.Add(cat, rules, fatiguePotionTpl, 1)
	if err != nil || slot < 65 || slot > 120 {
		t.Fatalf("Add(50060819) slot=%d err=%v, want 65..120", slot, err)
	}
	b, matSlot, err := b.Add(cat, rules, profMatTpl, 3)
	if err != nil || matSlot < 233 || matSlot > 288 {
		t.Fatalf("Add(2610042) slot=%d err=%v, want 233..288", matSlot, err)
	}

	// 2. RelocateMisplacedExpertPotions moves a single misplaced [expert town potion] from 235 to 65
	// preserving SortLocked/ItemLock/UnlockAt, while leaving genuine [material expert job] items untouched.
	legacy := Bag{
		Version: "ordinary-bag-v1",
		Items: []BagItem{
			{Slot: 233, Template: profMatTpl, Amount: 5},
			{Slot: 235, Template: fatiguePotionTpl, Amount: 2, SortLocked: true, ItemLock: 1, UnlockAt: 1796500000},
		},
	}
	if !legacy.RelocateMisplacedExpertPotions(rules, cat) {
		t.Fatal("expected single misplaced [expert town potion] to relocate")
	}
	if legacy.RelocateMisplacedExpertPotions(rules, cat) {
		t.Fatal("second relocation call should be a no-op")
	}
	byTpl := map[uint32]BagItem{}
	for _, it := range legacy.Items {
		byTpl[it.Template] = it
	}
	if got := byTpl[profMatTpl]; got.Slot != 233 || got.Amount != 5 {
		t.Fatalf("profession material disturbed: %+v", got)
	}
	if got := byTpl[fatiguePotionTpl]; got.Slot != 65 || got.Amount != 2 || !got.SortLocked || got.ItemLock != 1 || got.UnlockAt != 1796500000 {
		t.Fatalf("relocated fatigue potion=%+v, want slot 65 with preserved lock state", got)
	}

	// 3. RelocateMisplacedExpertPotions merges into an existing consumable stack up to StackLimit.
	mergeBag := Bag{
		Version: "ordinary-bag-v1",
		Items: []BagItem{
			{Slot: 70, Template: fatiguePotionTpl, Amount: 995},
			{Slot: 235, Template: fatiguePotionTpl, Amount: 8, SortLocked: true},
		},
	}
	if !mergeBag.RelocateMisplacedExpertPotions(rules, cat) {
		t.Fatal("expected partial merge + move")
	}
	if len(mergeBag.Items) != 2 {
		t.Fatalf("expected 2 stacks (1000 + 3), got %+v", mergeBag.Items)
	}
	var sum uint32
	for _, it := range mergeBag.Items {
		if it.Slot < 65 || it.Slot > 120 {
			t.Fatalf("expected both stacks in 65..120, got %+v", it)
		}
		sum += it.Amount
	}
	if sum != 1003 {
		t.Fatalf("sum=%d, want 1003", sum)
	}

	// 4. Full consumable tab leaves misplaced potion untouched without data loss.
	fullBag := Bag{Version: "ordinary-bag-v1"}
	for slot := uint16(65); slot <= 120; slot++ {
		fullBag.Items = append(fullBag.Items, BagItem{Slot: slot, Template: 6003, Amount: 1})
	}
	fullBag.Items = append(fullBag.Items, BagItem{Slot: 235, Template: fatiguePotionTpl, Amount: 1})
	if fullBag.RelocateMisplacedExpertPotions(rules, cat) {
		t.Fatal("full consumable tab should leave misplaced item untouched")
	}
	found := false
	for _, it := range fullBag.Items {
		if it.Template == fatiguePotionTpl && it.Slot == 235 && it.Amount == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("misplaced item lost when consumable tab full: %+v", fullBag.Items)
	}
}
