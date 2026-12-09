package main

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"fmt"
	"time"
)

// moveStack answers the CMD19 moves that carry a stack rather than a piece of
// equipment: dragging a consumable onto the quick-use belt, moving/splitting a
// stack between slots, or merging two stacks of the same template. It reports
// whether it recognised the request, so the equipment path keeps every move it
// already handles.
func (w *worldSession) moveStack(rules inventory.BagRules, key string,
	r protocol.ItemMoveRequest) ([]outboundPacket, bool, error) {
	if w == nil || w.role.ID == 0 || w.loot == nil {
		return nil, false, nil
	}
	if r.SourceList != 0 || r.DestinationList != 0 {
		return nil, false, nil
	}
	b, e := inventory.ReadBag(w.role.State)
	if e != nil {
		return nil, false, nil
	}
	// The dragged stack sits in the slot the client names as the destination;
	// the source fields carry the target slot it is dropped onto.
	carries := false
	hadLock := false
	for _, v := range b.Items {
		if v.Slot == r.DestinationSlot {
			carries = true
		}
		if (v.Slot == r.DestinationSlot || v.Slot == r.SourceSlot) && v.ItemLock != 0 {
			hadLock = true
		}
	}
	if !carries {
		return nil, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	saved, receipt, _, e := w.loot.MoveStackKeyed(ctx, w.role, rules, key, r)
	if e != nil {
		return nil, true, e
	}
	updated, e := inventory.ReadBag(saved.State)
	if e != nil {
		return nil, true, e
	}
	// Emit ONLY the two touched slots with EmptySlotItem when a slot became
	// empty (e.g. merged into the target stack or moved to an empty slot).
	// Sending updated.Rows() omitted emptied slots, leaving ghost duplicates
	// on the client while also triggering unrelated NOTI 14 acquire toasts.
	hasLock := hadLock
	rowAt := func(slot uint16) [protocol.CurrentItemRecordSize]byte {
		for _, it := range updated.Items {
			if it.Slot == slot {
				if it.ItemLock != 0 {
					hasLock = true
				}
				row := protocol.OrdinaryItem(it.Slot, it.Template, it.Amount)
				if it.SortLocked {
					row[protocol.ItemSortLockOffset] = 1
				}
				return row
			}
		}
		return protocol.EmptySlotItem(slot)
	}
	rows := [][protocol.CurrentItemRecordSize]byte{
		rowAt(r.SourceSlot),
		rowAt(r.DestinationSlot),
	}
	update, e := protocol.US224InventoryUpdate(rows)
	if e != nil {
		return nil, true, e
	}
	w.role = saved
	if len(update) == 0 {
		return nil, true, fmt.Errorf("empty inventory update")
	}
	movedCount := receipt.Count
	if movedCount == 0 {
		movedCount = 1
	}
	out := []outboundPacket{
		{"stack_move_committed", 1, 19, protocol.ItemMoveSuccess(r, movedCount)},
		{"stack_move_inventory_updated", 0, 14, update},
	}
	if hasLock {
		if lockBody, lockErr := itemLocksOnEntryWithVaults(ctx, saved, w.vaults); lockErr == nil && len(lockBody) > 0 {
			out = append(out, outboundPacket{"stack_move_locks_updated", 0, 251, lockBody})
		}
	}
	return out, true, nil
}
