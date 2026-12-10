package inventory

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"math"
	"path/filepath"
	"testing"
)

func TestAdventureGemRoutesToSpace2AAndAutoMigrates(t *testing.T) {
	c, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}

	// 1) Bag.Add routes all 6 Arad Adventure Gems & Mercenary Summon Tickets into
	// Space 0x2a (Bag.Space2A) and never into Space 0 Materials/Consumables.
	b := Bag{Version: "ordinary-bag-v1"}
	for idx, tpl := range AradAdventureSpace2ATemplates {
		wantSlot := AradAdventureSpace2ASlotStart + uint16(idx)
		var slot uint16
		b, slot, err = b.Add(c, rules, tpl, 3)
		if err != nil {
			t.Fatalf("Bag.Add(%d) failed: %v", tpl, err)
		}
		if slot != wantSlot {
			t.Fatalf("Bag.Add(%d) slot=%d, want %d", tpl, slot, wantSlot)
		}
		if b.Space2A[tpl] != 3 {
			t.Fatalf("Bag.Space2A[%d]=%d, want 3", tpl, b.Space2A[tpl])
		}
	}
	if len(b.Items) != 0 {
		t.Fatalf("expected Space 0 Items empty, got %+v", b.Items)
	}

	// Overflow guard preserves caller's Bag.Space2A map immutably.
	overflowBag := Bag{
		Version: "ordinary-bag-v1",
		Space2A: map[uint32]uint32{10316361: math.MaxUint32},
	}
	if _, _, err := overflowBag.Add(c, rules, 10316361, 1); err == nil {
		t.Fatalf("expected Space 0x2a overflow error")
	}
	if overflowBag.Space2A[10316361] != math.MaxUint32 {
		t.Fatalf("overflow mutated Space2A map")
	}

	// 2) Awarder.Grant and Awarder.GrantMaterial route 10316361 cleanly even when
	// absent from loot.generated.json.
	awarder := &Awarder{Catalog: c, Rules: rules}
	raw := json.RawMessage(`{"level":37}`)
	raw, rec, err := awarder.Grant(raw, 10316361, 2)
	if err != nil {
		t.Fatalf("Awarder.Grant(10316361) failed: %v", err)
	}
	if len(rec.Slots) != 1 || rec.Slots[0] != 2 {
		t.Fatalf("unexpected Grant receipt: %+v", rec)
	}
	raw, rec, err = awarder.GrantMaterial(raw, 10316361, 1)
	if err != nil {
		t.Fatalf("Awarder.GrantMaterial(10316361) failed: %v", err)
	}
	if len(rec.Slots) != 1 || rec.Slots[0] != 2 {
		t.Fatalf("unexpected GrantMaterial receipt: %+v", rec)
	}
	afterGrant, err := ReadBag(raw)
	if err != nil {
		t.Fatal(err)
	}
	if afterGrant.Space2A[10316361] != 3 || len(afterGrant.Items) != 0 {
		t.Fatalf("expected Space2A[10316361]=3 and empty Items, got Space2A=%+v Items=%+v", afterGrant.Space2A, afterGrant.Items)
	}

	// 3) ReadBag auto-migrates Character 48's misplaced slot 156 Adventure Gem
	// ({slot: 156, Template: 10316361, Amount: 1}) out of Materials tab into Space 0x2a
	// while keeping ordinary materials (slots 154, 155) untouched.
	legacy := json.RawMessage(`{
		"inventory": {
			"version": "ordinary-bag-v1",
			"gold": 10121924,
			"coins": 5,
			"items": [
				{"slot": 154, "Template": 490021192, "Amount": 50, "sort_locked": true},
				{"slot": 155, "Template": 10307438, "Amount": 1160, "sort_locked": true},
				{"slot": 156, "Template": 10316361, "Amount": 1}
			]
		}
	}`)
	migrated, err := ReadBag(legacy)
	if err != nil {
		t.Fatalf("ReadBag legacy failed: %v", err)
	}
	if migrated.Space2A[10316361] != 1 {
		t.Fatalf("expected migrated Space2A[10316361]=1, got %+v", migrated.Space2A)
	}
	if len(migrated.Items) != 2 {
		t.Fatalf("expected slot 156 stripped and 2 materials preserved, got %+v", migrated.Items)
	}
	for _, row := range migrated.Rows() {
		slot := binary.LittleEndian.Uint16(row[0:2])
		tpl := binary.LittleEndian.Uint32(row[2:6])
		if slot == 156 || tpl == 10316361 {
			t.Fatalf("Space 0 Bag.Rows must not include Adventure Gem (slot=%d tpl=%d)", slot, tpl)
		}
	}
}

func TestVaultWithdrawLegacyAdventureGemCreditsSpace2A(t *testing.T) {
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	vaultRules := VaultRules{
		SourceSHA256:  rules.Source,
		InitialSlots:  24,
		VerifiedSlots: []uint16{8, 24, 40},
	}
	path := filepath.Join(t.TempDir(), "vault-advgem.db")
	store, err := storage.Open(context.Background(), storage.Config{DBPath: path, SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	legacyVaultItems, err := MarshalVaultItems([]VaultItem{
		{Slot: 0, Template: 10316361, Amount: 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = store.Database().Mutate(func(tx *db100.Tx) error {
		if err := tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 42, "wire_id": 1, "profession": 0,
			"config_version": rules.Source,
			"state": map[string]any{
				"inventory": Bag{
					Version: "ordinary-bag-v1",
					Space2A: map[uint32]uint32{10316361: 2},
				},
			},
		}); err != nil {
			return err
		}
		return tx.Put("character_vaults", "48", map[string]any{
			"character_id":   48,
			"slots":          24,
			"config_version": rules.Source,
			"items":          legacyVaultItems,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	svc := &VaultService{Store: store, Rules: vaultRules}

	saved, moved, _, dstRows, err := svc.MoveItem(context.Background(), role, rules, "mv-legacy-advgem", protocol.ItemMoveRequest{
		SourceList:      protocol.PersonalVaultSpace,
		SourceSlot:      0,
		SourceItem:      10316361,
		DestinationList: 0,
		DestinationSlot: 156,
		Count:           4,
	})
	if err != nil {
		t.Fatalf("withdraw legacy Adventure Gem failed: %v", err)
	}
	if moved != 4 {
		t.Fatalf("expected moved=4, got %d", moved)
	}
	bagAfter, err := ReadBag(saved.State)
	if err != nil {
		t.Fatal(err)
	}
	if bagAfter.Space2A[10316361] != 6 || len(bagAfter.Items) != 0 {
		t.Fatalf("expected Space2A[10316361]=6 and empty Space 0 Items, got Space2A=%+v Items=%+v", bagAfter.Space2A, bagAfter.Items)
	}
	if len(dstRows) != 1 || binary.LittleEndian.Uint16(dstRows[0][0:2]) != 156 || binary.LittleEndian.Uint32(dstRows[0][2:6]) != 0xffffffff {
		t.Fatalf("expected Space 0 dstRow to clear slot 156, got %d rows", len(dstRows))
	}
}

func TestExtendedEventCurrenciesMigrateToSpace2ASlots8To10(t *testing.T) {
	legacy := json.RawMessage(`{
		"inventory": {
			"version": "ordinary-bag-v1",
			"items": [
				{"slot": 125, "Template": 50009379, "Amount": 45},
				{"slot": 126, "Template": 10335315, "Amount": 100},
				{"slot": 127, "Template": 50061226, "Amount": 10},
				{"slot": 128, "Template": 50061818, "Amount": 4},
				{"slot": 154, "Template": 490021192, "Amount": 5}
			]
		}
	}`)
	migrated, err := ReadBag(legacy)
	if err != nil {
		t.Fatalf("ReadBag legacy failed: %v", err)
	}
	if slot, ok := AradAdventureSpace2ASlot(50061818); !ok || slot != 11 {
		t.Fatalf("AradAdventureSpace2ASlot(50061818) = (%d, %v), want (11, true)", slot, ok)
	}
	if slot, ok := AradAdventureSpace2ASlot(50009127); !ok || slot != 12 {
		t.Fatalf("AradAdventureSpace2ASlot(50009127) = (%d, %v), want (12, true)", slot, ok)
	}
	if slot, ok := AradAdventureSpace2ASlot(50009126); !ok || slot != 13 {
		t.Fatalf("AradAdventureSpace2ASlot(50009126) = (%d, %v), want (13, true)", slot, ok)
	}
	want := map[uint32]uint32{
		10335315: 100, // slot 8
		50061226: 10,  // slot 9
		50009379: 45,  // slot 10
		50061818: 4,   // slot 11
	}
	for tpl, amt := range want {
		if migrated.Space2A[tpl] != amt {
			t.Fatalf("Space2A[%d]=%d, want %d", tpl, migrated.Space2A[tpl], amt)
		}
	}
	if len(migrated.Items) != 1 || migrated.Items[0].Template != 490021192 {
		t.Fatalf("expected only ordinary item 490021192 left in Space 0 Items, got %+v", migrated.Items)
	}
}
