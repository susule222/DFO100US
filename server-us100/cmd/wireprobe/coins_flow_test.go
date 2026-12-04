package main

import (
	"context"
	"dfolan/internal/inventory"
	"encoding/binary"
	"testing"
)

func TestOpenLifeTokenBooster50007818CreditsSpace0Slot1(t *testing.T) {
	// Reproduces Character 48's live booster opening (box 50007818 at slot 73 -> 5x Template 1)
	// plus coin_general.stk (box 42 -> 1x Template 1).
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 73, Template: 50007818, Amount: 1},
		{Slot: 74, Template: 42, Amount: 1},
	})

	saved, plan, box, award, qty, applied, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-50007818"), cmd160Plain(73, 1, 0), nil,
	)
	if err != nil {
		t.Fatalf("openBoosterBox 50007818 failed: %v", err)
	}
	if !applied || box != 50007818 || award != inventory.LifeTokenTemplate || qty != 5 {
		t.Fatalf("unexpected open result applied=%v box=%d award=%d qty=%d", applied, box, award, qty)
	}
	bag, err := inventory.ReadBag(saved.State)
	if err != nil {
		t.Fatal(err)
	}
	if bag.Coins != 5 {
		t.Fatalf("expected Coins=5 after opening 50007818, got %d", bag.Coins)
	}
	for _, it := range bag.Items {
		if it.Template == inventory.LifeTokenTemplate {
			t.Fatalf("Life Token must not remain in Consumable tab: %+v", bag.Items)
		}
	}

	// Verify NOTI 13 Space 0 restore carries {Slot: 1, Template: 1, Amount: 5} and omits slot 73.
	var noti13 []byte
	for _, pkt := range plan {
		if pkt.Kind == 0 && pkt.ID == 13 && len(pkt.Payload) >= 5 && pkt.Payload[0] == 0 {
			noti13 = pkt.Payload
		}
	}
	if len(noti13) == 0 {
		t.Fatalf("missing NOTI 13 space 0 restore in plan: %+v", plan)
	}
	rowCount := int(binary.LittleEndian.Uint16(noti13[3:5]))
	const rowSize = 0xb1
	if len(noti13) != 5+rowCount*rowSize {
		t.Fatalf("unexpected NOTI 13 length %d for %d rows", len(noti13), rowCount)
	}
	foundSlot1 := false
	for i := 0; i < rowCount; i++ {
		row := noti13[5+i*rowSize : 5+(i+1)*rowSize]
		slot := binary.LittleEndian.Uint16(row[0:2])
		tpl := binary.LittleEndian.Uint32(row[2:6])
		amt := binary.LittleEndian.Uint32(row[6:10])
		if slot == 73 {
			t.Fatalf("consumed slot 73 should not appear in NOTI 13 (tpl=%d amt=%d)", tpl, amt)
		}
		if slot == inventory.LifeTokenSlot && tpl == inventory.LifeTokenTemplate && amt == 5 {
			foundSlot1 = true
		}
	}
	if !foundSlot1 {
		t.Fatalf("expected Space 0 Slot 1 (Life Token x5) in NOTI 13")
	}

	// Open box 42 (coin_general.stk) and confirm Coins accumulates to 6.
	saved2, _, _, _, _, applied2, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, saved, []byte("raw-42"), cmd160Plain(74, 1, 0), nil,
	)
	if err != nil || !applied2 {
		t.Fatalf("openBoosterBox 42 failed: applied=%v err=%v", applied2, err)
	}
	bag2, err := inventory.ReadBag(saved2.State)
	if err != nil {
		t.Fatal(err)
	}
	if bag2.Coins != 6 || len(bag2.Items) != 0 {
		t.Fatalf("expected Coins=6 and empty Items after opening box 42, got Coins=%d Items=%+v", bag2.Coins, bag2.Items)
	}
}
