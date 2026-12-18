package main

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"testing"
)

func TestDeleteItemThenOpenAbyssFragmentBox50081632(t *testing.T) {
	// Reproduces the live Character 48 sequence:
	//   1. CMD 18 deletes slot 80 (template 50, Character Safe Upgrade Kit) -> ACK 18 must
	//      precede NOTI 13 so the client pops its InvenMgr transaction lock.
	//   2. CMD 160 opens slot 81 (50081632, 深渊碎片箱 (500)) -> grants 500x 10307438 in Materials.
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 80, Template: 50, Amount: 1},
		{Slot: 81, Template: 50081632, Amount: 1},
	})
	liveCmd18, err := hex.DecodeString("0e00000010001a0808011050183220012000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	saved, plan, space, code, err := deleteInventoryItems(
		context.Background(), s, 42, role, []byte("raw-delete-80"), liveCmd18,
	)
	if err != nil {
		t.Fatalf("deleteInventoryItems failed: err=%v code=%d", err, code)
	}
	if space != 0 || code != 0 {
		t.Fatalf("unexpected space=%d code=%d", space, code)
	}
	if len(plan) < 2 || plan[0].ID != protocol.CmdDeleteItem || plan[0].Kind != 1 || plan[1].ID != 13 || plan[1].Kind != 0 {
		t.Fatalf("expected ACK 18 before NOTI 13, got %+v", plan)
	}
	bag, err := inventory.ReadBag(saved.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Items) != 1 || bag.Items[0].Slot != 81 || bag.Items[0].Template != 50081632 {
		t.Fatalf("expected slot 80 deleted and slot 81 preserved, got %+v", bag.Items)
	}

	// Now open 50081632 (深渊碎片箱 (500)) in slot 81.
	saved2, plan2, box, award, qty, applied, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, saved, []byte("raw-open-50081632"), cmd160Plain(81, 1, 0), nil,
	)
	if err != nil {
		t.Fatalf("openBoosterBox 50081632 failed: %v", err)
	}
	if !applied || box != 50081632 || award != 10307438 || qty != 500 {
		t.Fatalf("unexpected open result applied=%v box=%d award=%d qty=%d", applied, box, award, qty)
	}
	if len(plan2) < 2 || plan2[0].ID != 160 || plan2[1].ID != 13 {
		t.Fatalf("expected ACK 160 + NOTI 13, got %+v", plan2)
	}
	bag2, err := inventory.ReadBag(saved2.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag2.Items) != 1 || bag2.Items[0].Template != 10307438 || bag2.Items[0].Amount != 500 {
		t.Fatalf("expected 500x 10307438 Abyss Fragments, got %+v", bag2.Items)
	}
	if bag2.Items[0].Slot < 121 || bag2.Items[0].Slot > 176 {
		t.Fatalf("expected Abyss Fragments in materials tab (121..176), got slot %d", bag2.Items[0].Slot)
	}
}

func TestOpenAbyssFragmentBoxStacksPast1000AndDragMergeClearsSourceSlot(t *testing.T) {
	// 1. Opening 50081632 (500x Abyss Fragments) when 660 already exist in slot 155
	// must stack directly to 1160 in slot 155 instead of creating a second stack.
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 81, Template: 50081632, Amount: 1},
		{Slot: 155, Template: 10307438, Amount: 660, SortLocked: true},
	})
	saved, _, box, award, qty, applied, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-open-50081632-stack"), cmd160Plain(81, 1, 0), nil,
	)
	if err != nil || !applied || box != 50081632 || award != 10307438 || qty != 500 {
		t.Fatalf("openBoosterBox failed: applied=%v box=%d award=%d qty=%d err=%v", applied, box, award, qty, err)
	}
	bag, err := inventory.ReadBag(saved.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Items) != 1 || bag.Items[0].Slot != 155 || bag.Items[0].Template != 10307438 || bag.Items[0].Amount != 1160 {
		t.Fatalf("expected single stacked 1160x 10307438 in slot 155, got %+v", bag.Items)
	}

	// 2. Dragging a split stack (slot 156, 500x) onto slot 155 (660x) via moveStack
	// must merge to 1160 at slot 155 AND send EmptySlotItem(156) in NOTI 14 so
	// no ghost duplicate remains on the client.
	s2, svc2, role2 := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 155, Template: 10307438, Amount: 660, SortLocked: true},
		{Slot: 156, Template: 10307438, Amount: 500, SortLocked: true},
	})
	svc2.Store = s2
	w := &worldSession{role: role2, loot: svc2}
	req := protocol.ItemMoveRequest{
		SourceList:      0,
		SourceSlot:      155,
		SourceItem:      10307438,
		DestinationList: 0,
		DestinationSlot: 156,
		DestinationItem: 10307438,
	}
	plan, handled, err := w.moveStack(svc2.BagRules, "movestack:nonce:frame1", req)
	if err != nil || !handled || len(plan) != 2 || plan[0].ID != 19 || plan[1].ID != 14 {
		t.Fatalf("moveStack failed: handled=%v plan=%+v err=%v", handled, plan, err)
	}
	afterBag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterBag.Items) != 1 || afterBag.Items[0].Slot != 155 || afterBag.Items[0].Amount != 1160 {
		t.Fatalf("expected merged 1160 at slot 155 after drag, got %+v", afterBag.Items)
	}
	// Verify NOTI 14 carries exactly 2 rows: slot 155 (10307438 x 1160) and slot 156 (EmptySlotItem 0xffffffff).
	noti14 := plan[1].Payload
	if len(noti14) != 3+2*177 || noti14[0] != 0 || noti14[1] != 2 || noti14[2] != 0 {
		t.Fatalf("unexpected NOTI 14 header/len: len=%d hdr=%x", len(noti14), noti14[:3])
	}
	// Row 1 (slot 156) must have template 0xffffffff (EmptySlotItem).
	row1 := noti14[3+177:]
	if row1[0] != 156 || row1[1] != 0 || row1[2] != 0xff || row1[3] != 0xff || row1[4] != 0xff || row1[5] != 0xff {
		t.Fatalf("expected EmptySlotItem for emptied slot 156, got %x", row1[:10])
	}
	_ = s2
}

func TestDeleteItemPartialStackAndRefusal(t *testing.T) {
	s, _, role := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 65, Template: 1113, Amount: 5},
	})
	// Build CMD 18 deleting 2 of 5 from slot 65 (0x41), template 1113 (0x0459 -> varint d9 08).
	// PB: f2=0 (10 00), f3={f1=1(08 01), f2=65(10 41), f3=1113(18 d9 08), f4=2(20 02)} (1a 09 08 01 10 41 18 d9 08 20 02), f4=0 (20 00) -> 15 bytes
	raw, err := hex.DecodeString("0f00000010001a090801104118d908200220000000000000")
	if err != nil {
		t.Fatal(err)
	}
	saved, _, _, _, err := deleteInventoryItems(
		context.Background(), s, 42, role, []byte("raw-partial-65"), raw,
	)
	if err != nil {
		t.Fatalf("partial delete failed: %v", err)
	}
	bag, _ := inventory.ReadBag(saved.State)
	if len(bag.Items) != 1 || bag.Items[0].Amount != 3 {
		t.Fatalf("expected 3 remaining after deleting 2 of 5, got %+v", bag.Items)
	}

	// Deleting more than available must refuse cleanly.
	rawOver, _ := hex.DecodeString("0f00000010001a090801104118d908200420000000000000")
	_, _, _, code, err := deleteInventoryItems(
		context.Background(), s, 42, saved, []byte("raw-over-65"), rawOver,
	)
	if err == nil || code == 0 {
		t.Fatalf("expected refusal when deleting more than held, got err=%v code=%d", err, code)
	}
}

func TestDeleteAccountCubeSlot367FromAccountMaterials(t *testing.T) {
	ctx := context.Background()
	s, _, role := setupBoosterTestStore(t, nil)

	savedSeed, _, _, err := s.CommitCharacterEventWithMaterials(ctx, 42, role.ID, role.ConfigVersion, "seed-3037", "test-seed", func(curRole storage.Character) (json.RawMessage, json.RawMessage, map[uint32]uint32, error) {
		return curRole.State, json.RawMessage(`{"ok":true}`), map[uint32]uint32{inventory.ClearCubeFragmentID: 100}, nil
	})
	if err != nil {
		t.Fatalf("seed account materials: %v", err)
	}

	// Live CMD 18 capture: space=0, delete_type=2, slot=367, template=3037, count=2.
	liveCubeDelete, err := hex.DecodeString("1000000010001a0a080210ef0218dd172002200000000000")
	if err != nil {
		t.Fatal(err)
	}
	saved, plan, space, code, deletedItems, applied, err := deleteInventoryItemsDetailed(
		ctx, s, 42, savedSeed, []byte("raw-delete-367"), liveCubeDelete,
	)
	if err != nil {
		t.Fatalf("deleteInventoryItemsDetailed(slot 367) failed: err=%v code=%d", err, code)
	}
	if !applied || space != 0 || code != 0 {
		t.Fatalf("unexpected result applied=%v space=%d code=%d", applied, space, code)
	}
	if len(deletedItems) != 1 || deletedItems[0].Template != inventory.ClearCubeFragmentID || deletedItems[0].DeleteType != 2 || deletedItems[0].Count != 2 {
		t.Fatalf("unexpected deletedItems: %+v", deletedItems)
	}
	if len(plan) < 2 || plan[0].ID != protocol.CmdDeleteItem || plan[1].ID != 13 {
		t.Fatalf("expected ACK 18 + NOTI 13, got %+v", plan)
	}
	mats, err := s.AccountMaterials(42)
	if err != nil {
		t.Fatal(err)
	}
	if mats[inventory.ClearCubeFragmentID] != 98 {
		t.Fatalf("AccountMaterials[3037] = %d, want 98", mats[inventory.ClearCubeFragmentID])
	}
	// Verify NOTI 13 (5-byte header + 177B rows) contains slot 367 with updated count 98.
	noti13 := plan[1].Payload
	rowCount := int(binary.LittleEndian.Uint16(noti13[3:5]))
	found367 := false
	for i := 0; i < rowCount; i++ {
		off := 5 + i*0xb1
		slot := binary.LittleEndian.Uint16(noti13[off : off+2])
		tpl := binary.LittleEndian.Uint32(noti13[off+2 : off+6])
		cnt := binary.LittleEndian.Uint32(noti13[off+6 : off+10])
		if slot == 367 && tpl == inventory.ClearCubeFragmentID && cnt == 98 {
			found367 = true
		}
	}
	if !found367 {
		t.Fatalf("expected NOTI 13 to carry slot 367=3037x98")
	}

	// Idempotent replay with the same raw frame must return applied=false and NOT deduct again.
	_, _, _, _, _, replayApplied, err := deleteInventoryItemsDetailed(
		ctx, s, 42, saved, []byte("raw-delete-367"), liveCubeDelete,
	)
	if err != nil || replayApplied {
		t.Fatalf("expected idempotent replay applied=false err=nil, got applied=%v err=%v", replayApplied, err)
	}
	mats, _ = s.AccountMaterials(42)
	if mats[inventory.ClearCubeFragmentID] != 98 {
		t.Fatalf("replay mutated AccountMaterials[3037] to %d, want 98", mats[inventory.ClearCubeFragmentID])
	}

	// Over-deletion must be refused cleanly without touching balance.
	overCubeDelete, _ := hex.DecodeString("1000000010001a0a080210ef0218dd172063200000000000") // count=99 > 98
	_, _, _, refuseCode, _, _, err := deleteInventoryItemsDetailed(
		ctx, s, 42, saved, []byte("raw-delete-367-over"), overCubeDelete,
	)
	if err == nil || refuseCode == 0 {
		t.Fatalf("expected refusal when over-deleting slot 367, got err=%v code=%d", err, refuseCode)
	}
}
