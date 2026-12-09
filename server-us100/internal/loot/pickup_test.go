package loot

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func TestConsolidateMaterialStacksOnEntryRelocatesMisplacedExpertPotion(t *testing.T) {
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	const fatiguePotionTpl uint32 = 50060819
	cat := catalog.LootCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: rules.Source},
		Items: map[uint32]catalog.LootItem{
			fatiguePotionTpl: {
				ID:            fatiguePotionTpl,
				Kind:          "stackable",
				StackableType: "[expert town potion]",
				StackLimit:    1000,
			},
		},
	}

	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "loot_relocate.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "relocate-potion")
	if err != nil {
		t.Fatal(err)
	}
	initialState, err := inventory.SaveBag(json.RawMessage(`{}`), inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 235, Template: fatiguePotionTpl, Amount: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "PotionFix",
		State:         initialState,
		ConfigVersion: rules.Source,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	svc := &Service{
		Store:    store,
		Catalog:  cat,
		BagRules: rules,
	}
	updated := svc.ConsolidateMaterialStacksOnEntry(ctx, role)
	gotBag, err := inventory.ReadBag(updated.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotBag.Items) != 1 || gotBag.Items[0].Template != fatiguePotionTpl || gotBag.Items[0].Slot != 65 || gotBag.Items[0].Amount != 1 {
		t.Fatalf("after entry normalization got items=%+v, want slot 65", gotBag.Items)
	}

	// Reload from DB and verify persistence & idempotency.
	persisted, err := store.LiveCharacter(account, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	persistedBag, err := inventory.ReadBag(persisted.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(persistedBag.Items) != 1 || persistedBag.Items[0].Slot != 65 {
		t.Fatalf("persisted bag=%+v, want slot 65", persistedBag.Items)
	}
	second := svc.ConsolidateMaterialStacksOnEntry(ctx, persisted)
	secondBag, err := inventory.ReadBag(second.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(secondBag.Items) != 1 || secondBag.Items[0].Slot != 65 {
		t.Fatalf("second entry bag=%+v, want slot 65", secondBag.Items)
	}
}
