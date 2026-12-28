package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestSortRefusesCrossTabPairs(t *testing.T) {
	if sameSortTab(0, 65, 121) {
		t.Fatal("space 0 consumable->material should be refused")
	}
	if sameSortTab(0, 121, 233) {
		t.Fatal("space 0 material->profession should be refused")
	}
	if !sameSortTab(0, 65, 120) || !sameSortTab(0, 121, 176) || !sameSortTab(0, 233, 288) {
		t.Fatal("same-tab space 0 pairs should be allowed")
	}
	if sameSortTab(protocol.CreatureSpace, 10, 170) || sameSortTab(protocol.InsigniaSpace, 10, 60) || sameSortTab(protocol.TalismanSpace, 10, 90) {
		t.Fatal("cross-tab specialized space pairs should be refused")
	}

	dir := t.TempDir()
	store, err := storage.Open(context.Background(), storage.Config{DBPath: filepath.Join(dir, "sort.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 42, "wire_id": 1, "profession": 0,
			"name": "SortTest", "config_version": "src",
			"state": map[string]any{
				"level": 100,
				"inventory": inventory.Bag{
					Version: "ordinary-bag-v1",
					Items: []inventory.BagItem{
						{Slot: 65, Template: 7740, Amount: 1},
						{Slot: 121, Template: 10327281, Amount: 1},
					},
				},
			},
		})
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	// Encode CMD 20: space=0, tab=0, count=1, pair=(65 -> 121)
	plain := make([]byte, 7)
	plain[0] = 0
	plain[1] = 0
	plain[2] = 1
	binary.LittleEndian.PutUint16(plain[3:5], 65)
	binary.LittleEndian.PutUint16(plain[5:7], 121)
	if _, _, _, err := sortInventoryWithVaults(context.Background(), store, nil, 42, role, plain, plain); err == nil {
		t.Fatal("expected sortInventoryWithVaults to refuse cross-tab pair 65->121")
	}
}

func TestUseStackableUnlimitedGrowthAndMinimalNoti14(t *testing.T) {
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store, err := storage.Open(context.Background(), storage.Config{DBPath: filepath.Join(dir, "use.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	src := rules.Source
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 42, "wire_id": 1, "profession": 0,
			"name": "UseTest", "config_version": src,
			"state": map[string]any{
				"level": 100,
				"inventory": inventory.Bag{
					Version: "ordinary-bag-v1",
					Items: []inventory.BagItem{
						{Slot: 65, Template: 2600474, Amount: 1},   // unlimited town and dungeon
						{Slot: 66, Template: 50031681, Amount: 3},  // 3x growth potion (30m)
						{Slot: 121, Template: 10327281, Amount: 9}, // unrelated material
					},
				},
			},
		})
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	lootSvc := &loot.Service{
		Store:    store,
		Catalog:  catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: src}, Items: map[uint32]catalog.LootItem{}},
		BagRules: rules,
		Rules:    loot.Rules{Model: "us100-loot-test-v1"},
	}
	w := &worldSession{
		account:    42,
		role:       role,
		loot:       lootSvc,
		characters: &character.Service{Store: store},
	}

	encodeCmd44 := func(slot uint16, tpl uint32) []byte {
		b := make([]byte, 16)
		binary.LittleEndian.PutUint16(b[0:2], slot)
		b[2] = 0
		binary.LittleEndian.PutUint32(b[3:7], 0)
		binary.LittleEndian.PutUint32(b[7:11], tpl)
		return b
	}

	// 1. Unlimited item 2600474 must succeed without decrementing Amount.
	plan, err := w.useStackable(encodeCmd44(65, 2600474), []byte("unlim-1"))
	if err != nil {
		t.Fatalf("unlimited item use failed: %v", err)
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	foundUnlim := false
	for _, it := range bag.Items {
		if it.Slot == 65 && it.Template == 2600474 && it.Amount == 1 {
			foundUnlim = true
		}
	}
	if !foundUnlim {
		t.Fatalf("unlimited item 2600474 was decremented or removed: %+v", bag.Items)
	}
	// Verify NOTI 14 contains only 1 row (touched slot 65), not full bag.
	for _, pkt := range plan {
		if pkt.ID == 14 {
			rowCount := binary.LittleEndian.Uint16(pkt.Payload[1:3])
			if rowCount != 1 {
				t.Fatalf("expected NOTI 14 with 1 touched row, got %d", rowCount)
			}
		}
	}

	// 2. Growth potion 50031681 must decrement to 2 AND apply +200% EXP buff.
	plan2, err := w.useStackable(encodeCmd44(66, 50031681), []byte("growth-1"))
	if err != nil {
		t.Fatalf("growth potion 50031681 use failed: %v", err)
	}
	var st character.State
	if err := json.Unmarshal(w.role.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.ExpBuffBonus < 2.0 {
		t.Fatalf("expected ExpBuffBonus >= 2.0 from 50031681, got %v", st.ExpBuffBonus)
	}
	for _, pkt := range plan2 {
		if pkt.ID == 14 {
			rowCount := binary.LittleEndian.Uint16(pkt.Payload[1:3])
			if rowCount != 1 {
				t.Fatalf("expected NOTI 14 with 1 touched row on growth potion, got %d", rowCount)
			}
		}
	}
}

func TestPlaceFallbackStackableRoutesByPVFMeta(t *testing.T) {
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	b := inventory.Bag{Version: "ordinary-bag-v1"}
	occ := map[uint16]bool{}
	if err := placeFallbackStackable(&b, occ, 7740, 2, rules); err != nil {
		t.Fatal(err)
	}
	if err := placeFallbackStackable(&b, occ, 2610042, 3, rules); err != nil {
		t.Fatal(err)
	}
	if err := placeFallbackStackable(&b, occ, 10165055, 1, rules); err != nil {
		t.Fatal(err)
	}
	if err := placeFallbackStackable(&b, occ, 10327281, 4, rules); err != nil {
		t.Fatal(err)
	}
	byTpl := map[uint32]inventory.BagItem{}
	for _, it := range b.Items {
		byTpl[it.Template] = it
	}
	if byTpl[7740].Slot < 65 || byTpl[7740].Slot > 120 {
		t.Fatalf("consumable 7740 misplaced at slot %d", byTpl[7740].Slot)
	}
	if byTpl[2610042].Slot < 233 || byTpl[2610042].Slot > 288 {
		t.Fatalf("profession mat 2610042 misplaced at slot %d", byTpl[2610042].Slot)
	}
	if byTpl[10165055].Slot < 177 || byTpl[10165055].Slot > 232 {
		t.Fatalf("quest item 10165055 misplaced at slot %d", byTpl[10165055].Slot)
	}
	if byTpl[10327281].Slot < 121 || byTpl[10327281].Slot > 176 {
		t.Fatalf("material 10327281 misplaced at slot %d", byTpl[10327281].Slot)
	}
}
