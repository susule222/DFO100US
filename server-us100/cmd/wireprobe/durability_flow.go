package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"
)

var durabilityEventSeq atomic.Uint64

// wornRepairSkipMask mirrors DFO_unpacked.exe 0x1434b9825 (bt 0x6f82000, slot):
// skips slots with zero max durability (title=13, accessories=19..23, earring=25, creature=26).
const wornRepairSkipMask uint32 = 0x06f82000

// isFreeRepairCouponTemplate identifies Event 615/standard free equipment repair coupons.
// 50061240: [free repair equipment], 50061269: [repair coupon] (Delilah's Free Repair Coupon).
func isFreeRepairCouponTemplate(tpl uint32) bool {
	return tpl == 50061240 || tpl == 50061269
}

func (w *worldSession) resolveEquipmentMaxDurability(cat *npcShopCatalog, tpl uint32) uint16 {
	if tpl == 0 {
		return 0
	}
	if cat != nil {
		if meta, ok := cat.sellMeta(tpl); ok && meta.MaxDurability > 0 {
			return uint16(meta.MaxDurability)
		}
	}
	if w != nil && w.loot != nil && w.loot.Equipment != nil {
		if d, ok := w.loot.Equipment.Durability(tpl); ok && d > 0 {
			return d
		}
	}
	return 0
}

// calcUS100RepairPrice mirrors DFO_unpacked.exe 0x1451d0780:
//
//	cost = int(float((repairPrice * (upgrade + 5)) / 10) * 0.08415f / maxDur * (maxDur - curDur) + 0.5f)
//
// where PVF [repair price] equals (basePrice * 4) / 5 when only [price] is cataloged.
func (w *worldSession) calcUS100RepairPrice(cat *npcShopCatalog, wear *inventory.WearService, eq inventory.BagEquipment, maxDur uint16) uint32 {
	if maxDur == 0 || eq.Durability >= maxDur {
		return 0
	}
	var basePrice uint32
	if cat != nil {
		if meta, ok := cat.sellMeta(eq.Template); ok {
			basePrice = meta.Price
		}
	}
	if basePrice == 0 {
		minLv, rarity := equipmentMeta(wear, eq.Template)
		basePrice = fallbackEquipBasePrice(0, minLv, rarity)
	}
	repairPrice := (uint64(basePrice) * 4) / 5
	if repairPrice == 0 {
		return 0
	}
	upg := uint64(eq.EffectiveUpgrade())
	scaled := (repairPrice * (upg + 5)) / 10
	missing := uint32(maxDur - eq.Durability)
	const coeff float32 = 0.08415000140666962
	cost := (float32(scaled)*coeff/float32(maxDur))*float32(missing) + 0.5
	if cost < 0 {
		return 0
	}
	return uint32(cost)
}

func (w *worldSession) handleDecreaseDurability(ctx context.Context, rawFrame, plaintext []byte, now time.Time) ([]outboundPacket, error) {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("decrease durability without active character")
	}
	slot, err := protocol.DecodeDecreaseDurabilityRequest(plaintext)
	if err != nil {
		return nil, err
	}

	seq := durabilityEventSeq.Add(1)
	eventKey := fmt.Sprintf("dur_dec/%d/%d/%d/%x", w.role.ID, now.UnixNano(), seq, sha256.Sum256(rawFrame))

	var oldDur, newDur uint16
	saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-durability-decrease-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			return nil, nil, berr
		}
		found := -1
		for i, eq := range bag.Worn {
			if eq.Slot == uint16(slot) {
				found = i
				break
			}
		}
		if found < 0 {
			return nil, nil, fmt.Errorf("worn slot %d is empty", slot)
		}
		eq := bag.Worn[found]
		if eq.Durability == 0 {
			return nil, nil, fmt.Errorf("worn slot %d durability is already 0", slot)
		}
		oldDur = eq.Durability
		newDur = oldDur - 1
		eq.Durability = newDur
		bag.Worn[found] = eq

		updated, serr := inventory.SaveBag(current.State, bag)
		if serr != nil {
			return nil, nil, serr
		}
		receipt, merr := json.Marshal(map[string]any{
			"slot":     slot,
			"template": eq.Template,
			"old_dur":  oldDur,
			"new_dur":  newDur,
		})
		return updated, receipt, merr
	})
	if err != nil {
		return nil, err
	}
	if !applied {
		return nil, fmt.Errorf("duplicate durability decrease event")
	}
	saved.WireID = w.role.WireID
	w.role = saved

	return []outboundPacket{
		{Name: "decrease_durability_ack", Kind: 1, ID: protocol.CmdDecreaseDurability, Payload: protocol.DecreaseDurabilitySuccess(slot)},
	}, nil
}

func (w *worldSession) handleRepairEquipment(ctx context.Context, wear *inventory.WearService, rawFrame, plaintext []byte, now time.Time) ([]outboundPacket, uint16, error) {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil, 4, fmt.Errorf("repair equipment without active character")
	}
	req, err := protocol.DecodeRepairEquipmentRequest(plaintext)
	if err != nil {
		return nil, 4, err
	}

	var vipFreeRepair bool
	if req.UseRepairPass != 0 {
		if active, perr := w.characters.Store.ActivePremiumKinds(w.account, now); perr == nil && active[storage.VIPContractKind] {
			vipFreeRepair = true
		}
	}

	cat := loadNPCShopCatalog()
	seq := durabilityEventSeq.Add(1)
	eventKey := fmt.Sprintf("npc_repair/%d/%d/%d/%x", w.role.ID, now.UnixNano(), seq, sha256.Sum256(rawFrame))

	var (
		refuseCode         uint16
		afterGold          uint32
		totalCost          uint64
		repaired           int
		usedCoupon         bool
		consumedCouponSlot uint16
		freeTicketRem      uint16
		afterBag           inventory.Bag
	)
	saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-npc-repair-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			refuseCode = 4
			return nil, nil, berr
		}
		if req.UseRepairPass != 0 && !vipFreeRepair {
			refuseCode = 4
			return nil, nil, fmt.Errorf("free repair ticket/pass not active")
		}
		if req.UseFreeTicket != 0 {
			couponIdx := -1
			for i := range bag.Items {
				if isFreeRepairCouponTemplate(bag.Items[i].Template) && bag.Items[i].Amount > 0 {
					couponIdx = i
					break
				}
			}
			if couponIdx < 0 {
				refuseCode = 4
				return nil, nil, fmt.Errorf("free repair ticket/pass not active")
			}
			consumedCouponSlot = bag.Items[couponIdx].Slot
			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			if bag.Items[couponIdx].Amount > 1 {
				bag.Items[couponIdx].Amount--
			} else {
				bag.Items = append(bag.Items[:couponIdx], bag.Items[couponIdx+1:]...)
			}
			var rem uint64
			for _, it := range bag.Items {
				if isFreeRepairCouponTemplate(it.Template) {
					rem += uint64(it.Amount)
				}
			}
			if rem > 0xffff {
				rem = 0xffff
			}
			freeTicketRem = uint16(rem)
			usedCoupon = true
		}

		totalCost = 0
		repaired = 0

		repairOne := func(eq *inventory.BagEquipment) {
			maxDur := w.resolveEquipmentMaxDurability(cat, eq.Template)
			if maxDur == 0 || eq.Durability >= maxDur {
				return
			}
			totalCost += uint64(w.calcUS100RepairPrice(cat, wear, *eq, maxDur))
			eq.Durability = maxDur
			repaired++
		}

		if req.Slot == protocol.RepairAllSlot {
			for i := range bag.Worn {
				s := bag.Worn[i].Slot
				if s <= 26 && (wornRepairSkipMask&(1<<s)) != 0 {
					continue
				}
				repairOne(&bag.Worn[i])
			}
			for i := range bag.Equipment {
				if bag.Equipment[i].Slot < 3 {
					continue
				}
				repairOne(&bag.Equipment[i])
			}
		} else {
			switch req.Space {
			case 0:
				found := false
				for i := range bag.Equipment {
					if bag.Equipment[i].Slot == req.Slot {
						repairOne(&bag.Equipment[i])
						found = true
						break
					}
				}
				if !found {
					refuseCode = 4
					return nil, nil, fmt.Errorf("repair bag slot %d is empty", req.Slot)
				}
			case 3:
				found := false
				for i := range bag.Worn {
					if bag.Worn[i].Slot == req.Slot {
						repairOne(&bag.Worn[i])
						found = true
						break
					}
				}
				if !found {
					refuseCode = 4
					return nil, nil, fmt.Errorf("repair worn slot %d is empty", req.Slot)
				}
			default:
				refuseCode = 4
				return nil, nil, fmt.Errorf("unsupported repair inventory space %d", req.Space)
			}
		}

		if vipFreeRepair || usedCoupon {
			totalCost = 0
		}
		if uint64(bag.Gold) < totalCost {
			refuseCode = 10
			return nil, nil, fmt.Errorf("insufficient gold for repair: have %d need %d", bag.Gold, totalCost)
		}
		bag.Gold -= uint32(totalCost)
		afterGold = bag.Gold
		afterBag = bag

		updated, serr := inventory.SaveBag(current.State, bag)
		if serr != nil {
			refuseCode = 4
			return nil, nil, serr
		}
		receipt, merr := json.Marshal(map[string]any{
			"space":      req.Space,
			"slot":       req.Slot,
			"npc_index":  req.NPCIndex,
			"repaired":   repaired,
			"gold_cost":  totalCost,
			"after_gold": afterGold,
		})
		return updated, receipt, merr
	})
	if err != nil {
		if refuseCode == 0 {
			refuseCode = 4
		}
		return nil, refuseCode, err
	}
	if !applied {
		return nil, 4, fmt.Errorf("duplicate repair equipment event")
	}
	saved.WireID = w.role.WireID
	w.role = saved

	plan := []outboundPacket{
		{Name: "repair_equipment_ack", Kind: 1, ID: protocol.CmdRepairEquipment, Payload: protocol.RepairEquipmentSuccess(afterGold, req.Space, req.Slot, freeTicketRem)},
	}
	if usedCoupon {
		if upd, uerr := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{space0RowFromBag(afterBag, consumedCouponSlot)}); uerr == nil {
			plan = append(plan, outboundPacket{Name: "repair_coupon_inventory_updated", Kind: 0, ID: 14, Payload: upd})
		}
	}
	return plan, 0, nil
}
