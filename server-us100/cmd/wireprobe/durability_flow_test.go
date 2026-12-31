package main

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func makeRepairCMD(space byte, slot, npcIndex uint16, freeTicket, repairPass byte) []byte {
	b := make([]byte, 8)
	b[0] = space
	binary.LittleEndian.PutUint16(b[1:3], slot)
	binary.LittleEndian.PutUint16(b[3:5], npcIndex)
	b[5] = freeTicket
	b[6] = repairPass
	return b
}

func openDurabilityTestSession(t *testing.T, bag inventory.Bag) (*storage.Store, *worldSession) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "durability.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "durability-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "DurabilityHero",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	return store, &worldSession{
		account:    acctID,
		role:       role,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Catalog: lootCat, BagRules: rules},
	}
}

func reloadTestBag(t *testing.T, store *storage.Store, acctID, charID int64) inventory.Bag {
	t.Helper()
	chars, err := store.Characters(context.Background(), acctID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range chars {
		if c.ID == charID {
			bag, err := inventory.ReadBag(c.State)
			if err != nil {
				t.Fatal(err)
			}
			return bag
		}
	}
	t.Fatalf("character %d not found", charID)
	return inventory.Bag{}
}

func findWornSlot(bag inventory.Bag, slot uint16) (inventory.BagEquipment, bool) {
	for _, eq := range bag.Worn {
		if eq.Slot == slot {
			return eq, true
		}
	}
	return inventory.BagEquipment{}, false
}

func findBagSlot(bag inventory.Bag, slot uint16) (inventory.BagEquipment, bool) {
	for _, eq := range bag.Equipment {
		if eq.Slot == slot {
			return eq, true
		}
	}
	return inventory.BagEquipment{}, false
}

func TestDecreaseDurabilityFlow(t *testing.T) {
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Worn: []inventory.BagEquipment{
			{Slot: 12, Template: 101010938, Durability: 1, RentalUntil: 9999999999},
			{Slot: 13, Template: 100332587, Durability: 0},
			{Slot: 14, Template: 100080927, Durability: 40},
		},
	}
	store, w := openDurabilityTestSession(t, bag)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// Decrement coat durability 40 -> 39 (8-byte padded client payload).
	plan, err := w.handleDecreaseDurability(context.Background(), nil, []byte{14, 0, 0, 0, 0, 0, 0, 0}, now)
	if err != nil {
		t.Fatalf("handleDecreaseDurability(14) failed: %v", err)
	}
	if len(plan) != 1 || plan[0].ID != protocol.CmdDecreaseDurability || !bytes.Equal(plan[0].Payload, []byte{1, 14}) {
		t.Fatalf("unexpected ACK 48 plan: %+v", plan)
	}
	// Repeat decrement 39 -> 38.
	if _, err := w.handleDecreaseDurability(context.Background(), nil, []byte{14, 0, 0, 0, 0, 0, 0, 0}, now.Add(time.Second)); err != nil {
		t.Fatalf("second decrement failed: %v", err)
	}

	// Decrement rental weapon 1 -> 0 (item break).
	plan, err = w.handleDecreaseDurability(context.Background(), nil, []byte{12, 0, 0, 0, 0, 0, 0, 0}, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("handleDecreaseDurability(12) failed: %v", err)
	}
	if !bytes.Equal(plan[0].Payload, []byte{1, 12}) {
		t.Fatalf("unexpected weapon break payload: %x", plan[0].Payload)
	}

	// Subsequent decrement when already 0 must refuse and leave durability at 0.
	if _, err := w.handleDecreaseDurability(context.Background(), nil, []byte{12}, now.Add(3*time.Second)); err == nil {
		t.Fatal("expected refusal when durability is already 0")
	}
	// Title (0 durability) and empty slot 15 must also refuse.
	if _, err := w.handleDecreaseDurability(context.Background(), nil, []byte{13}, now.Add(4*time.Second)); err == nil {
		t.Fatal("expected refusal for 0-durability title slot")
	}
	if _, err := w.handleDecreaseDurability(context.Background(), nil, []byte{15}, now.Add(5*time.Second)); err == nil {
		t.Fatal("expected refusal for empty worn slot")
	}

	persisted := reloadTestBag(t, store, w.account, w.role.ID)
	if coat, ok := findWornSlot(persisted, 14); !ok || coat.Durability != 38 {
		t.Fatalf("expected persisted coat durability=38, got ok=%v eq=%+v", ok, coat)
	}
	if wpn, ok := findWornSlot(persisted, 12); !ok || wpn.Durability != 0 {
		t.Fatalf("expected persisted weapon durability=0, got ok=%v eq=%+v", ok, wpn)
	}
}

func TestRepairEquipmentFlow(t *testing.T) {
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    5,
		Worn: []inventory.BagEquipment{
			{Slot: 12, Template: 101010938, Durability: 40}, // max 45
			{Slot: 13, Template: 100332587, Durability: 0},  // title, max 0
			{Slot: 14, Template: 100080927, Durability: 30}, // max 40
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: 100090716, Durability: 40}, // max 60
		},
	}
	store, w := openDurabilityTestSession(t, bag)
	now := time.Date(2026, 12, 10, 12, 5, 0, 0, time.UTC)

	// Insufficient gold must refuse with code 10 and leave gold/durability untouched.
	_, code, err := w.handleRepairEquipment(context.Background(), nil, nil, makeRepairCMD(3, 14, 1, 0, 0), now)
	if err == nil || code != 10 {
		t.Fatalf("expected code=10 refusal, got code=%d err=%v", code, err)
	}

	// Grant enough gold to test single repair and repair all.
	_, _, err = store.CommitCharacterEvent(context.Background(), w.account, w.role.ID, w.role.ConfigVersion, "grant-gold", "test", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, e := inventory.ReadBag(c.State)
		if e != nil {
			return nil, nil, e
		}
		b.Gold = 50000
		upd, e := inventory.SaveBag(c.State, b)
		return upd, json.RawMessage(`{}`), e
	})
	if err != nil {
		t.Fatal(err)
	}

	// Single worn item repair: slot 14 (100080927: 30 -> 40).
	cat := loadNPCShopCatalog()
	coatCost := w.calcUS100RepairPrice(cat, nil, bag.Worn[2], 40)
	if coatCost == 0 {
		t.Fatal("expected non-zero coat repair cost")
	}
	plan, code, err := w.handleRepairEquipment(context.Background(), nil, nil, makeRepairCMD(3, 14, 1, 0, 0), now.Add(time.Second))
	if err != nil || code != 0 {
		t.Fatalf("single repair failed: code=%d err=%v", code, err)
	}
	wantSingle := protocol.RepairEquipmentSuccess(50000-coatCost, 3, 14, 0)
	if !bytes.Equal(plan[0].Payload, wantSingle) {
		t.Fatalf("single repair ACK = %x, want %x", plan[0].Payload, wantSingle)
	}

	// Repair all: slot 12 (40 -> 45) + bag slot 9 (40 -> 60).
	wpnCost := w.calcUS100RepairPrice(cat, nil, bag.Worn[0], 45)
	bagCoatCost := w.calcUS100RepairPrice(cat, nil, bag.Equipment[0], 60)
	plan, code, err = w.handleRepairEquipment(context.Background(), nil, nil, makeRepairCMD(0, protocol.RepairAllSlot, 1, 0, 0), now.Add(2*time.Second))
	if err != nil || code != 0 {
		t.Fatalf("repair all failed: code=%d err=%v", code, err)
	}
	expectedGold := 50000 - coatCost - wpnCost - bagCoatCost
	wantAll := protocol.RepairEquipmentSuccess(expectedGold, 0, protocol.RepairAllSlot, 0)
	if !bytes.Equal(plan[0].Payload, wantAll) {
		t.Fatalf("repair all ACK = %x, want %x", plan[0].Payload, wantAll)
	}

	persisted := reloadTestBag(t, store, w.account, w.role.ID)
	if persisted.Gold != expectedGold {
		t.Fatalf("persisted gold = %d, want %d", persisted.Gold, expectedGold)
	}
	if coat, ok := findWornSlot(persisted, 14); !ok || coat.Durability != 40 {
		t.Fatalf("worn slot 14 durability = %d, want 40", coat.Durability)
	}
	if wpn, ok := findWornSlot(persisted, 12); !ok || wpn.Durability != 45 {
		t.Fatalf("worn slot 12 durability = %d, want 45", wpn.Durability)
	}
	if title, ok := findWornSlot(persisted, 13); !ok || title.Durability != 0 {
		t.Fatalf("worn title durability = %d, want 0", title.Durability)
	}
	if bagEq, ok := findBagSlot(persisted, 9); !ok || bagEq.Durability != 60 {
		t.Fatalf("bag slot 9 durability = %d, want 60", bagEq.Durability)
	}
}

func TestEvent615FreeRepairCoupons(t *testing.T) {
	cat := loadNPCShopCatalog()
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    1000,
		Items: []inventory.BagItem{
			{Slot: 70, Template: 50061240, Amount: 1}, // [free repair equipment]
			{Slot: 71, Template: 50061269, Amount: 1}, // [repair coupon]
		},
		Worn: []inventory.BagEquipment{
			{Slot: 12, Template: 101010938, Durability: 10}, // max 45
			{Slot: 14, Template: 100080927, Durability: 5},  // max 40
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: 100080927, Durability: 1}, // max 40
		},
	}
	store, w := openDurabilityTestSession(t, bag)
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	// 1. Free repair via CMD 23 (UseFreeTicket=1) consumes 50061240, keeps gold=1000, reports freeTicketRem=1.
	plan, code, err := w.handleRepairEquipment(context.Background(), nil, nil, makeRepairCMD(0, protocol.RepairAllSlot, 1, 1, 0), now)
	if err != nil || code != 0 {
		t.Fatalf("free ticket repair failed: code=%d err=%v", code, err)
	}
	wantAck := protocol.RepairEquipmentSuccess(1000, 0, protocol.RepairAllSlot, 1)
	if !bytes.Equal(plan[0].Payload, wantAck) {
		t.Fatalf("free ticket ACK = %x, want %x", plan[0].Payload, wantAck)
	}
	if len(plan) < 2 || plan[1].ID != 14 {
		t.Fatalf("expected NOTI 14 coupon update after free ticket repair, got %+v", plan)
	}
	persisted := reloadTestBag(t, store, w.account, w.role.ID)
	if persisted.Gold != 1000 || len(persisted.Items) != 1 || persisted.Items[0].Template != 50061269 {
		t.Fatalf("unexpected bag after free ticket repair: gold=%d items=%+v", persisted.Gold, persisted.Items)
	}
	if wpn, ok := findWornSlot(persisted, 12); !ok || wpn.Durability != w.resolveEquipmentMaxDurability(cat, 101010938) {
		t.Fatalf("worn weapon not repaired by free ticket: %+v", wpn)
	}
	// 2. Direct CMD 507 consumption of 50061269 repairs damaged gear and emits space 3 NOTI 14.
	persisted.Worn[0].Durability = 12
	updatedState, _ := inventory.SaveBag(w.role.State, persisted)
	w.role, _, err = store.CommitCharacterEvent(context.Background(), w.account, w.role.ID, w.role.ConfigVersion, "seed-dmg", "test", func(storage.Character) (json.RawMessage, json.RawMessage, error) {
		return updatedState, json.RawMessage(`{}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd507 := make([]byte, 16)
	binary.LittleEndian.PutUint16(cmd507[0:2], 71)
	cmd507[2] = 0
	binary.LittleEndian.PutUint32(cmd507[3:7], 0)
	binary.LittleEndian.PutUint32(cmd507[7:11], 0)
	plan507, err := w.useStackableActionAt(cmd507, []byte("use-50061269"), now.Add(time.Second))
	if err != nil {
		t.Fatalf("useStackableAction(50061269) failed: %v", err)
	}
	var gotWorn14 bool
	for _, p := range plan507 {
		if p.Name == "repair_coupon_worn_updated" && p.ID == 14 {
			gotWorn14 = true
		}
	}
	if !gotWorn14 {
		t.Fatalf("expected repair_coupon_worn_updated NOTI 14, got %+v", plan507)
	}
	after := reloadTestBag(t, store, w.account, w.role.ID)
	if len(after.Items) != 0 {
		t.Fatalf("expected 50061269 consumed, got %+v", after.Items)
	}
	if wpn, ok := findWornSlot(after, 12); !ok || wpn.Durability != w.resolveEquipmentMaxDurability(cat, 101010938) {
		t.Fatalf("worn weapon not repaired by CMD 507 50061269: %+v", wpn)
	}
}
