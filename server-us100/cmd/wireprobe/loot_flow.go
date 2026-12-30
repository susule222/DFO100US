package main

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"fmt"
	"time"
)

func (w *worldSession) pickup(p []byte) ([]outboundPacket, error) {
	if w.nativeWisdomEntryRun() {
		return w.pickupBoundWisdomTerminal(p)
	}
	if w.loot == nil || w.activeDungeon == nil {
		return nil, fmt.Errorf("pickup service/run unavailable")
	}
	r, e := protocol.DecodePickup(p)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if w.nativeHalloweenRun() {
		drop, e := w.loot.ResolvePickup(w.role, w.drops, w.activeDungeon, r)
		if e != nil {
			return nil, e
		}
		if drop.Award.Template == protocol.HalloweenCoinTemplate {
			return w.pickupHalloweenCoin(ctx, drop)
		}
	}
	saved, receipt, applied, e := w.loot.Pickup(ctx, w.role, w.drops, w.activeDungeon, r)
	if e != nil {
		return nil, e
	}
	b, e := inventory.ReadBag(saved.State)
	if e != nil {
		return nil, e
	}
	rows := b.Rows()
	if inventory.IsAccountCubeOrSoul(receipt.Award.Template) && w.loot.Store != nil && w.account != 0 {
		if mats, merr := w.loot.Store.AccountMaterials(w.account); merr == nil {
			rows = inventory.MergeAccountCubeSoulRows(rows, mats)
		}
	}
	update, e := protocol.US224InventoryUpdate(rows)
	if e != nil {
		return nil, e
	}
	plan := []outboundPacket{{"pickup_ack", 1, 43, []byte{1}}}
	// NOTI39's parser changes branch after the scene object has been removed.
	// Replaying a gold tail there would corrupt the ordinary fallback cursor.
	if applied {
		body, e := protocol.PickupConfirmed(r.Object, w.role.WireID, receipt.Destination, receipt.Award.Template == 0)
		if receipt.Award.Template == 0 {
			body, e = protocol.GoldPickupConfirmed(r.Object, w.role.WireID, receipt.Award.Amount)
		}
		if e != nil {
			return nil, e
		}
		plan = append(plan, outboundPacket{"pickup_scene_removed", 0, 39, body})
	}
	// NOTI39 applies the displayed delta first; the absolute committed balance
	// follows it, avoiding double-counting and repairing retried pickups.
	plan = append(plan, outboundPacket{"pickup_inventory_updated", 0, 14, update})
	if w.epicPiece != nil && w.epicPiece.IsEpicPiece(receipt.Award.Template) && w.loot.Store != nil && w.account != 0 {
		if mats, merr := w.loot.Store.AccountMaterials(w.account); merr == nil {
			if matBody, eerr := protocol.US224AccountMaterials(false, []protocol.AccountMaterialEntry{{
				Template: receipt.Award.Template,
				Amount:   mats[receipt.Award.Template],
			}}); eerr == nil {
				plan = append(plan, outboundPacket{"pickup_epic_pieces", 0, 1140, matBody})
			}
		}
	}
	saved.WireID = w.role.WireID
	w.role = saved
	if w.quests != nil {
		changed, err := w.quests.RefreshLedger(ctx, saved)
		if err != nil {
			return nil, err
		}
		if len(changed) > 0 {
			active, err := w.quests.Active(ctx, saved)
			if err != nil {
				return nil, err
			}
			body, err := w.mergedQuestTriggers(active)
			if err != nil {
				return nil, err
			}
			plan = append(plan, outboundPacket{"pickup_quest_triggers", 0, 291, body})
		}
	}
	if applied {
		if receipt.Award.Template > 0 {
			amt := uint16(1)
			if receipt.Award.Amount > 0 && receipt.Award.Amount <= 0xffff {
				amt = uint16(receipt.Award.Amount)
			}
			plan = append(plan, w.checkTitleBookAfterItemGet(receipt.Award.Template, amt)...)
		}
		plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
	}
	return plan, nil
}
