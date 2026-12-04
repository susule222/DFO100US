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

func TestLifeTokenRoutesToSlot1AndAutoMigrates(t *testing.T) {
	c, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}

	// 1) Bag.Add routes Template 1 (stackable/coin.stk) to Space 0 Slot 1 (Bag.Coins),
	// never into the Consumable tab (65..120).
	b := Bag{Version: "ordinary-bag-v1"}
	b, slot, err := b.Add(c, rules, LifeTokenTemplate, 5)
	if err != nil {
		t.Fatalf("Bag.Add LifeToken failed: %v", err)
	}
	if slot != LifeTokenSlot {
		t.Fatalf("expected LifeToken slot %d, got %d", LifeTokenSlot, slot)
	}
	if b.Coins != 5 || len(b.Items) != 0 {
		t.Fatalf("expected Coins=5 and empty Items, got Coins=%d Items=%+v", b.Coins, b.Items)
	}

	// Overflow guard preserves bag atomicity.
	full := Bag{Version: "ordinary-bag-v1", Coins: math.MaxUint32}
	if _, _, err := full.Add(c, rules, LifeTokenTemplate, 1); err == nil {
		t.Fatalf("expected life token overflow error")
	}

	// 2) Awarder.Grant and Awarder.GrantMaterial route Template 1 cleanly even though
	// Template 1 is absent from loot.generated.json.
	awarder := &Awarder{Catalog: c, Rules: rules}
	raw := json.RawMessage(`{"level":32}`)
	raw, rec, err := awarder.Grant(raw, LifeTokenTemplate, 3)
	if err != nil {
		t.Fatalf("Awarder.Grant LifeToken failed: %v", err)
	}
	if len(rec.Slots) != 1 || rec.Slots[0] != LifeTokenSlot {
		t.Fatalf("unexpected Grant receipt slots: %+v", rec)
	}
	raw, rec, err = awarder.GrantMaterial(raw, LifeTokenTemplate, 2)
	if err != nil {
		t.Fatalf("Awarder.GrantMaterial LifeToken failed: %v", err)
	}
	if len(rec.Slots) != 1 || rec.Slots[0] != LifeTokenSlot {
		t.Fatalf("unexpected GrantMaterial receipt slots: %+v", rec)
	}
	afterGrant, err := ReadBag(raw)
	if err != nil {
		t.Fatal(err)
	}
	if afterGrant.Coins != 5 || len(afterGrant.Items) != 0 {
		t.Fatalf("expected Coins=5 and no bag items, got Coins=%d Items=%+v", afterGrant.Coins, afterGrant.Items)
	}

	// 3) ReadBag auto-migrates legacy misplaced Template 1 stacks (e.g. Character 48's
	// slot 73 {Template: 1, Amount: 5}) into Bag.Coins and emits Space 0 Slot 1 in Bag.Rows().
	legacy := json.RawMessage(`{
		"inventory": {
			"version": "ordinary-bag-v1",
			"gold": 1200,
			"items": [
				{"slot": 73, "Template": 1, "Amount": 5},
				{"slot": 65, "Template": 6003, "Amount": 2}
			]
		}
	}`)
	migrated, err := ReadBag(legacy)
	if err != nil {
		t.Fatalf("ReadBag legacy failed: %v", err)
	}
	if migrated.Coins != 5 {
		t.Fatalf("expected migrated Coins=5, got %d", migrated.Coins)
	}
	if len(migrated.Items) != 1 || migrated.Items[0].Slot != 65 || migrated.Items[0].Template != 6003 {
		t.Fatalf("expected slot 73 removed and slot 65 preserved, got %+v", migrated.Items)
	}
	rows := migrated.Rows()
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows (gold + life token + slot 65), got %d", len(rows))
	}
	wantRows := []struct {
		slot     uint16
		template uint32
		amount   uint32
	}{
		{GoldSlot, GoldTemplate, 1200},
		{LifeTokenSlot, LifeTokenTemplate, 5},
		{65, 6003, 2},
	}
	for i, want := range wantRows {
		gotSlot := binary.LittleEndian.Uint16(rows[i][0:2])
		gotTpl := binary.LittleEndian.Uint32(rows[i][2:6])
		gotAmt := binary.LittleEndian.Uint32(rows[i][6:10])
		if gotSlot != want.slot || gotTpl != want.template || gotAmt != want.amount {
			t.Fatalf("row[%d] mismatch: got (slot=%d tpl=%d amt=%d), want %+v", i, gotSlot, gotTpl, gotAmt, want)
		}
	}

	// 4) MoveStackable refuses placing ordinary items into reserved currency slots 0..2.
	for _, reserved := range []uint16{GoldSlot, LifeTokenSlot, MedalSlot} {
		if _, err := migrated.MoveStackable(rules, 65, reserved, 6003); err == nil {
			t.Fatalf("expected MoveStackable onto reserved currency slot %d to fail", reserved)
		}
	}
}

func TestVaultWithdrawLegacyLifeTokenCreditsCoinsAndProtectsCurrencySlots(t *testing.T) {
	rules, err := LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	vaultRules := VaultRules{
		SourceSHA256:  rules.Source,
		InitialSlots:  24,
		VerifiedSlots: []uint16{8, 24, 40},
	}
	path := filepath.Join(t.TempDir(), "vault-coin.db")
	store, err := storage.Open(context.Background(), storage.Config{DBPath: path, SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	legacyVaultItems, err := MarshalVaultItems([]VaultItem{
		{Slot: 0, Template: LifeTokenTemplate, Amount: 4},
		{Slot: 1, Template: 6003, Amount: 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = store.Database().Mutate(func(tx *db100.Tx) error {
		if err := tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 42, "wire_id": 1, "profession": 0,
			"config_version": rules.Source,
			"state": map[string]any{
				"inventory": Bag{Version: "ordinary-bag-v1", Coins: 2},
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

	// Refuses moving ordinary item from vault into reserved currency slot 1.
	_, _, _, _, err = svc.MoveItem(context.Background(), role, rules, "mv-bad-slot1", protocol.ItemMoveRequest{
		SourceList:      protocol.PersonalVaultSpace,
		SourceSlot:      1,
		SourceItem:      6003,
		DestinationList: 0,
		DestinationSlot: LifeTokenSlot,
		Count:           10,
	})
	if err == nil {
		t.Fatalf("expected vault move into reserved LifeTokenSlot to be refused")
	}

	// Withdrawing legacy Template 1 from vault credits Bag.Coins and updates Slot 1.
	saved, moved, _, dstRows, err := svc.MoveItem(context.Background(), role, rules, "mv-legacy-coin", protocol.ItemMoveRequest{
		SourceList:      protocol.PersonalVaultSpace,
		SourceSlot:      0,
		SourceItem:      LifeTokenTemplate,
		DestinationList: 0,
		DestinationSlot: 73,
		Count:           4,
	})
	if err != nil {
		t.Fatalf("withdraw legacy LifeToken failed: %v", err)
	}
	if moved != 4 {
		t.Fatalf("expected moved=4, got %d", moved)
	}
	bagAfter, err := ReadBag(saved.State)
	if err != nil {
		t.Fatal(err)
	}
	if bagAfter.Coins != 6 || len(bagAfter.Items) != 0 {
		t.Fatalf("expected Coins=6 and no slot 73 item, got Coins=%d Items=%+v", bagAfter.Coins, bagAfter.Items)
	}
	foundEmpty73 := false
	foundCoinSlot1 := false
	for _, row := range dstRows {
		slot := binary.LittleEndian.Uint16(row[0:2])
		tpl := binary.LittleEndian.Uint32(row[2:6])
		amt := binary.LittleEndian.Uint32(row[6:10])
		if slot == 73 && tpl == 0xffffffff {
			foundEmpty73 = true
		}
		if slot == LifeTokenSlot && tpl == LifeTokenTemplate && amt == 6 {
			foundCoinSlot1 = true
		}
	}
	if !foundEmpty73 || !foundCoinSlot1 {
		t.Fatalf("expected dstRows to clear slot 73 and update slot 1 to 6, got %d rows", len(dstRows))
	}
}
