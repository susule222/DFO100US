package main

import (
	"context"
	"encoding/binary"
	"strings"
	"testing"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
)

func setupMonsterCardWorld(t *testing.T, bag inventory.Bag) *worldSession {
	t.Helper()
	if bag.Version == "" {
		bag.Version = "ordinary-bag-v1"
	}
	ws, store := newEmblemTestWorldSession(t, bag)
	src := strings.Repeat("a", 64)
	rules := inventory.BagRules{
		Model:          "us100-bag-v1",
		Source:         src,
		EquipmentSlots: [2]uint16{9, 64},
		Slots: map[string][2]uint16{
			"[throw]":               {65, 120},
			"[material]":            {121, 176},
			"[material expert job]": {233, 288},
		},
		SlotAliases: map[string]string{
			"[enchant waste]": "[throw]",
		},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: src},
		Items:  map[uint32]catalog.LootItem{},
	}
	ws.loot = &loot.Service{
		Store:    store,
		BagRules: rules,
		Catalog:  lootCat,
	}
	return ws
}

func makeUpgradeCardFrame(target uint16, fodders ...uint16) []byte {
	p := make([]byte, 4+3*len(fodders))
	p[0] = 0
	binary.LittleEndian.PutUint16(p[1:3], target)
	p[3] = byte(len(fodders))
	for i, f := range fodders {
		off := 4 + 3*i
		p[off] = 0
		binary.LittleEndian.PutUint16(p[off+1:off+3], f)
	}
	return p
}

func makeCardBindFrame(bindSlot uint16, cards ...uint16) []byte {
	p := make([]byte, 3+2*len(cards))
	binary.LittleEndian.PutUint16(p[0:2], bindSlot)
	p[2] = byte(len(cards))
	for i, c := range cards {
		binary.LittleEndian.PutUint16(p[3+2*i:5+2*i], c)
	}
	return p
}

func TestHandleUpgradeCardFlows(t *testing.T) {
	// 1. Single card upgrade success (+0 -> +1 in place).
	w := setupMonsterCardWorld(t, inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 235, Template: 10326811, Amount: 1, Upgrade: 0}, // Unique, max 2
			{Slot: 236, Template: 3600, Amount: 1, Upgrade: 0},     // Unique fodder
		},
	})
	p := makeUpgradeCardFrame(235, 236)
	plan, code, err := w.handleUpgradeCardWithRand(context.Background(), p, append([]byte{1}, p...), func(int) int { return 0 })
	if err != nil || code != 0 {
		t.Fatalf("upgrade failed: code=%d err=%v", code, err)
	}
	if len(plan) != 2 || plan[0].ID != 14 || plan[1].ID != protocol.CmdUpgradeCard {
		t.Fatalf("expected [NOTI 14, ACK 595], got %+v", plan)
	}
	ack := plan[1].Payload
	if ack[0] != 1 || ack[1] != 1 || binary.LittleEndian.Uint32(ack[2:6]) != 10326811 || ack[6] != 1 || ack[7] != 0 {
		t.Fatalf("unexpected ACK 595 payload: %x", ack)
	}
	bag, _ := inventory.ReadBag(w.role.State)
	if len(bag.Items) != 1 || bag.Items[0].Slot != 235 || bag.Items[0].Upgrade != 1 {
		t.Fatalf("unexpected bag after single upgrade: %+v", bag.Items)
	}

	// 2. Stacked card upgrade with same-slot fodder splits +1 into a new slot.
	w2 := setupMonsterCardWorld(t, inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 235, Template: 3619, Amount: 3, Upgrade: 0}, // Common, max 2, 100% rate
		},
	})
	p2 := makeUpgradeCardFrame(235, 235)
	plan2, code, err := w2.handleUpgradeCardWithRand(context.Background(), p2, append([]byte{2}, p2...), func(int) int { return 0 })
	if err != nil || code != 0 || len(plan2) != 2 {
		t.Fatalf("stack upgrade failed: code=%d err=%v", code, err)
	}
	bag2, _ := inventory.ReadBag(w2.role.State)
	var foundBase, foundUpg bool
	for _, it := range bag2.Items {
		if it.Slot == 235 && it.Amount == 1 && it.Upgrade == 0 {
			foundBase = true
		}
		if it.Slot != 235 && it.Template == 3619 && it.Amount == 1 && it.Upgrade == 1 {
			foundUpg = true
		}
	}
	if !foundBase || !foundUpg {
		t.Fatalf("expected remaining +0 and split +1 card, got %+v", bag2.Items)
	}

	// 3. Upgrade failure consumes fodder and preserves prevUpgrade == newUpgrade.
	w3 := setupMonsterCardWorld(t, inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 235, Template: 10326811, Amount: 1, Upgrade: 1},
			{Slot: 236, Template: 3600, Amount: 1, Upgrade: 0},
		},
	})
	p3 := makeUpgradeCardFrame(235, 236)
	plan3, code, err := w3.handleUpgradeCardWithRand(context.Background(), p3, append([]byte{3}, p3...), func(int) int { return 99 })
	if err != nil || code != 0 {
		t.Fatalf("expected handled failure roll, got code=%d err=%v", code, err)
	}
	ack3 := plan3[1].Payload
	if ack3[0] != 1 || ack3[1] != 0 || ack3[6] != 1 || ack3[7] != 1 {
		t.Fatalf("unexpected failed upgrade ACK 595: %x", ack3)
	}

	// 4. Universal [monster card upgrade const percent] fodder (10308007, r=2, ucp=5%) on Unique card (r=3).
	w4 := setupMonsterCardWorld(t, inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 235, Template: 10326811, Amount: 1, Upgrade: 0}, // Unique (r=3)
			{Slot: 236, Template: 10308007, Amount: 1, Upgrade: 0}, // Rare (r=2) with ucp=5%
		},
	})
	p4 := makeUpgradeCardFrame(235, 236)
	plan4, code, err := w4.handleUpgradeCardWithRand(context.Background(), p4, append([]byte{9}, p4...), func(int) int { return 4 }) // roll 4 < 5 -> success
	if err != nil || code != 0 || plan4[1].Payload[1] != 1 {
		t.Fatalf("const_pct fodder upgrade failed: code=%d err=%v ack=%x", code, err, plan4)
	}
	w5 := setupMonsterCardWorld(t, inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 235, Template: 10326811, Amount: 1, Upgrade: 0},
			{Slot: 236, Template: 10308007, Amount: 1, Upgrade: 0},
		},
	})
	p5 := makeUpgradeCardFrame(235, 236)
	plan5, code, err := w5.handleUpgradeCardWithRand(context.Background(), p5, append([]byte{10}, p5...), func(int) int { return 5 }) // roll 5 >= 5 -> fail
	if err != nil || code != 0 || plan5[1].Payload[1] != 0 {
		t.Fatalf("const_pct fodder expected fail at roll=5: code=%d err=%v ack=%x", code, err, plan5)
	}
}

func TestHandleMonsterCardBindOrderAndEffects(t *testing.T) {
	// Duplicate slot from stacked Common card 3619 (amount 2 -> slots [235, 235]).
	w := setupMonsterCardWorld(t, inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 235, Template: 3619, Amount: 2, Upgrade: 0},
		},
	})
	p := makeCardBindFrame(protocol.MonsterCardBindNPCSlot, 235, 235)
	plan, code, err := w.handleMonsterCardBindWithRand(
		context.Background(),
		p,
		append([]byte{4}, p...),
		func() float64 { return 0.001 }, // force upgrade 0 -> 1
		func(int) int { return 0 },
	)
	if err != nil || code != 0 {
		t.Fatalf("card bind failed: code=%d err=%v", code, err)
	}
	// CRITICAL: ACK 406 MUST be sent BEFORE NOTI 14!
	if len(plan) != 2 || plan[0].ID != protocol.CmdMonsterCardBind || plan[1].ID != 14 {
		t.Fatalf("expected [ACK 406, NOTI 14] ordering, got [%d, %d]", plan[0].ID, plan[1].ID)
	}
	ack := plan[0].Payload
	if ack[0] != 1 || ack[len(ack)-1] != 1 {
		t.Fatalf("expected upgraded rarity flag=1 in ACK 406, got %x", ack)
	}
	bag, _ := inventory.ReadBag(w.role.State)
	if len(bag.Items) != 1 || bag.Items[0].Amount != 1 {
		t.Fatalf("expected 1 resulting card in bag, got %+v", bag.Items)
	}
	m, ok := inventory.LookupMonsterCard(bag.Items[0].Template)
	if !ok || m.Rarity != 1 {
		t.Fatalf("expected upgraded rarity 1 result card, got %d (ok=%v)", bag.Items[0].Template, ok)
	}
}

func TestEnchantUpgradePropagation(t *testing.T) {
	// 1. CMD 272 (bead / card enchant) propagates BagItem.Upgrade -> EnchantUpgrade.
	w1 := setupMonsterCardWorld(t, inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 235, Template: 10326811, Amount: 1, Upgrade: 2},
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 10, Template: 100000, Durability: 30},
		},
	})
	p272 := make([]byte, 16)
	p272[0] = 0
	binary.LittleEndian.PutUint16(p272[1:3], 235)
	p272[3] = 0
	binary.LittleEndian.PutUint16(p272[4:6], 10)
	_, code, err := w1.handleUseEnchantBead(p272, append([]byte{5}, p272...))
	if err != nil || code != 0 {
		t.Fatalf("handleUseEnchantBead failed: code=%d err=%v", code, err)
	}
	bag1, _ := inventory.ReadBag(w1.role.State)
	if bag1.Equipment[0].EnchantCard != 10326811 || bag1.Equipment[0].EnchantUpgrade != 2 {
		t.Fatalf("expected EnchantCard=10326811 EnchantUpgrade=2, got %+v", bag1.Equipment[0])
	}

	// 2. CMD 593 (enchant store) deducts fee and propagates Upgrade.
	w2 := setupMonsterCardWorld(t, inventory.Bag{
		Gold: 10000,
		Items: []inventory.BagItem{
			{Slot: 235, Template: 10326811, Amount: 1, Upgrade: 2},
		},
		Worn: []inventory.BagEquipment{
			{Slot: 14, Template: 100001, Durability: 30},
		},
	})
	p593 := make([]byte, 16)
	binary.LittleEndian.PutUint16(p593[0:2], 99)
	binary.LittleEndian.PutUint32(p593[2:6], 2500)
	p593[6] = 2
	p593[7] = 3
	binary.LittleEndian.PutUint16(p593[8:10], 14)
	p593[10] = 0
	binary.LittleEndian.PutUint16(p593[11:13], 235)
	plan593, code, err := w2.handleUseEnchantStore(context.Background(), p593, append([]byte{6}, p593...))
	if err != nil || code != 0 || len(plan593) == 0 {
		t.Fatalf("handleUseEnchantStore failed: code=%d err=%v", code, err)
	}
	bag2, _ := inventory.ReadBag(w2.role.State)
	if bag2.Gold != 7500 || bag2.Worn[0].EnchantCard != 10326811 || bag2.Worn[0].EnchantUpgrade != 2 {
		t.Fatalf("unexpected state after CMD 593: gold=%d worn=%+v", bag2.Gold, bag2.Worn[0])
	}

	// 3. CMD 1928 (portable enchant) propagates Upgrade.
	w3 := setupMonsterCardWorld(t, inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 70, Template: 2600000, Amount: 1},
			{Slot: 235, Template: 10326811, Amount: 1, Upgrade: 1},
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 10, Template: 100000, Durability: 30},
		},
	})
	p1928 := make([]byte, 16)
	binary.LittleEndian.PutUint32(p1928[0:4], 10)
	binary.LittleEndian.PutUint32(p1928[4:8], 235)
	binary.LittleEndian.PutUint32(p1928[8:12], 70)
	_, code, err = w3.handleUsePortableEnchant(context.Background(), p1928, append([]byte{7}, p1928...))
	if err != nil || code != 0 {
		t.Fatalf("handleUsePortableEnchant failed: code=%d err=%v", code, err)
	}
	bag3, _ := inventory.ReadBag(w3.role.State)
	if bag3.Equipment[0].EnchantCard != 10326811 || bag3.Equipment[0].EnchantUpgrade != 1 {
		t.Fatalf("expected EnchantCard=10326811 EnchantUpgrade=1, got %+v", bag3.Equipment[0])
	}
}
