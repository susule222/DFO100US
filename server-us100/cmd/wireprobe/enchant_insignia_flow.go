package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

type useEnchantBeadReceipt struct {
	BeadSlot                uint16 `json:"bead_slot"`
	BeadTemplate            uint32 `json:"bead_template"`
	TargetSpace             byte   `json:"target_space"`
	TargetSlot              uint16 `json:"target_slot"`
	TargetTemplate          uint32 `json:"target_template"`
	EnchantCard             uint32 `json:"enchant_card,omitempty"`
	RandomTitleEnchantIndex uint16 `json:"random_title_enchant_index,omitempty"`
	RandomTitleEnchantSub   uint16 `json:"random_title_enchant_sub,omitempty"`
}

// handleUseEnchantBead answers US v2.24 CMD 272 (0x110, Equipment / Creature Bead Enchanting).
// Verified against DFO_unpacked.exe:
//   - Sender (0x144000dec..0x144000e63):
//     u8 beadSpace (0), u16 beadSlot, u8 targetSpace (0=Bag, 3=Worn, 7=Creature),
//     u16 targetSlot, u32 selectedCardID.
//   - ACK 272 (0x1434a7dd0..0x1434a7eff):
//     success: u8 1, u8 targetSpace, u16 targetSlot (triggers UI event 0x718)
//     failure: u8 0, u16 errCode (0x11 item error, 0x13 invalid target, 0x17 cannot enchant).
func (w *worldSession) handleUseEnchantBead(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeUseEnchantBead(p)
	if err != nil {
		return nil, 0x13, err
	}
	if req.BeadSpace != 0 || req.BeadSlot < 9 {
		return nil, 0x11, fmt.Errorf("invalid enchant bead location space=%d slot=%d", req.BeadSpace, req.BeadSlot)
	}
	if req.TargetSpace != 0 && req.TargetSpace != 3 && req.TargetSpace != protocol.CreatureSpace {
		return nil, 0x13, fmt.Errorf("unsupported enchant target space %d", req.TargetSpace)
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x11, fmt.Errorf("store unavailable")
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("use-enchant-bead:%d:%x", w.role.ID, frameHash[:12])
	seed := binary.LittleEndian.Uint64(frameHash[:8])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var rec useEnchantBeadReceipt
	saved, _, err := store.CommitCharacterEvent(
		ctx,
		w.role.AccountID,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"use-enchant-bead-v1",
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, berr := inventory.ReadBag(current.State)
			if berr != nil {
				return nil, nil, berr
			}

			// Locate the enchant bead stack in Space 0.
			beadIdx := -1
			for i := range bag.Items {
				if bag.Items[i].Slot == req.BeadSlot {
					beadIdx = i
					break
				}
			}
			if beadIdx < 0 || bag.Items[beadIdx].Amount == 0 {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("enchant bead missing at slot %d", req.BeadSlot)}
			}
			beadTpl := bag.Items[beadIdx].Template
			isRandomTitle := inventory.IsRandomTitleBeadTemplate(beadTpl)
			var cardID uint32
			if !isRandomTitle {
				var ok bool
				cardID, ok = inventory.ResolveBeadEnchantCard(beadTpl, req.SelectedCardID, seed)
				if (!ok || cardID == 0) && w.expertJob != nil {
					cardID, ok = w.expertJob.FindCardByBead(beadTpl)
				}
				if !ok || cardID == 0 {
					return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("item %d at slot %d is not a valid enchant bead", beadTpl, req.BeadSlot)}
				}
			}

			// Locate the target equipment / title / creature.
			var targetList *[]inventory.BagEquipment
			switch req.TargetSpace {
			case 0:
				bag.Equipment = append([]inventory.BagEquipment(nil), bag.Equipment...)
				targetList = &bag.Equipment
			case 3:
				bag.Worn = append([]inventory.BagEquipment(nil), bag.Worn...)
				targetList = &bag.Worn
			case protocol.CreatureSpace:
				bag.Creatures = append([]inventory.BagEquipment(nil), bag.Creatures...)
				targetList = &bag.Creatures
			}
			targetIdx := -1
			for i := range *targetList {
				if (*targetList)[i].Slot == req.TargetSlot {
					targetIdx = i
					break
				}
			}
			if targetIdx < 0 {
				return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("enchant target missing at space=%d slot=%d", req.TargetSpace, req.TargetSlot)}
			}
			targetItem := &(*targetList)[targetIdx]
			if req.TargetSpace == 3 && (targetItem.Slot < 12 || targetItem.Slot > inventory.WornCreatureSlot) {
				return nil, nil, emblemFlowRefusal{code: 0x17, reason: fmt.Sprintf("worn slot %d cannot be enchanted", targetItem.Slot)}
			}

			var rteIdx, rteSub uint16
			if isRandomTitle {
				var rteErr uint16
				rteIdx, rteSub, rteErr, _ = inventory.ResolveRandomTitleEnchant(beadTpl, targetItem.Template, seed)
				if rteErr != 0 || rteIdx == 0 || rteSub == 0 {
					if rteErr == 0 {
						rteErr = 0x17
					}
					return nil, nil, emblemFlowRefusal{code: rteErr, reason: fmt.Sprintf("random title bead %d cannot enchant item %d", beadTpl, targetItem.Template)}
				}
				targetItem.RandomTitleEnchantIndex = rteIdx
				targetItem.RandomTitleEnchantSub = rteSub
			} else {
				// Apply enchant card (propagating Monster Card / Bead upgrade level) and consume 1 bead.
				targetItem.EnchantCard = cardID
				targetItem.EnchantUpgrade = bag.Items[beadIdx].Upgrade
			}

			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			if bag.Items[beadIdx].Amount > 1 {
				bag.Items[beadIdx].Amount--
			} else {
				bag.Items = append(bag.Items[:beadIdx], bag.Items[beadIdx+1:]...)
			}

			rawState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, serr
			}
			rec = useEnchantBeadReceipt{
				BeadSlot:                req.BeadSlot,
				BeadTemplate:            beadTpl,
				TargetSpace:             req.TargetSpace,
				TargetSlot:              req.TargetSlot,
				TargetTemplate:          targetItem.Template,
				EnchantCard:             cardID,
				RandomTitleEnchantIndex: rteIdx,
				RandomTitleEnchantSub:   rteSub,
			}
			receiptJSON, merr := json.Marshal(rec)
			if merr != nil {
				return nil, nil, merr
			}
			return rawState, receiptJSON, nil
		},
	)
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x13, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x13, err
	}

	beadRow := protocol.EmptySlotItem(req.BeadSlot)
	for _, it := range bagAfter.Items {
		if it.Slot == req.BeadSlot {
			beadRow = inventory.BagItemRow(it)
			break
		}
	}

	var plan []outboundPacket
	switch req.TargetSpace {
	case 0:
		rows0 := [][protocol.CurrentItemRecordSize]byte{beadRow}
		for _, eq := range bagAfter.Equipment {
			if eq.Slot == req.TargetSlot {
				rows0 = append(rows0, inventory.EquipmentRow(eq))
				break
			}
		}
		sort.Slice(rows0, func(i, j int) bool {
			return binary.LittleEndian.Uint16(rows0[i][:]) < binary.LittleEndian.Uint16(rows0[j][:])
		})
		upd0, uerr := protocol.US224InventoryUpdate(rows0)
		if uerr != nil {
			return nil, 0x13, uerr
		}
		plan = append(plan, outboundPacket{"use_enchant_bead_inventory_updated", 0, 14, upd0})
		plan = append(plan, outboundPacket{"use_enchant_bead_ack", 1, protocol.CmdUseEnchantBead, protocol.UseEnchantBeadSuccess(req.TargetSpace, req.TargetSlot)})
	case 3:
		for _, eq := range bagAfter.Worn {
			if eq.Slot == req.TargetSlot {
				upd3, uerr := protocol.US224WornUpdateWithEmblems([][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(eq)}, bagAfter.WornAvatarEmblemMap())
				if uerr != nil {
					return nil, 0x13, uerr
				}
				plan = append(plan, outboundPacket{"use_enchant_bead_worn_updated", 0, 14, upd3})
				break
			}
		}
		plan = append(plan, outboundPacket{"use_enchant_bead_ack", 1, protocol.CmdUseEnchantBead, protocol.UseEnchantBeadSuccess(req.TargetSpace, req.TargetSlot)})
		if upd0, uerr := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{beadRow}); uerr == nil {
			plan = append(plan, outboundPacket{"use_enchant_bead_inventory_updated", 0, 14, upd0})
		}
		plan = append(plan, statusRecalcPacket("use_enchant_bead_status_recalculated"))
		if w.characters != nil && w.characters.Equipment != nil && saved.WireID != 0 && saved.WireID != 0xffff {
			if fameBody, ferr := protocol.AdventurerFameUpdate(saved.WireID, w.characters.Equipment.AdventurerFame(saved.State)); ferr == nil {
				plan = append(plan, outboundPacket{"use_enchant_bead_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
			}
		}
	case protocol.CreatureSpace:
		for _, cr := range bagAfter.Creatures {
			if cr.Slot == req.TargetSlot {
				upd7, uerr := protocol.US224CreatureUpdate([][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(cr)})
				if uerr != nil {
					return nil, 0x13, uerr
				}
				plan = append(plan, outboundPacket{"use_enchant_bead_creature_updated", 0, 14, upd7})
				break
			}
		}
		plan = append(plan, outboundPacket{"use_enchant_bead_ack", 1, protocol.CmdUseEnchantBead, protocol.UseEnchantBeadSuccess(req.TargetSpace, req.TargetSlot)})
		if upd0, uerr := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{beadRow}); uerr == nil {
			plan = append(plan, outboundPacket{"use_enchant_bead_inventory_updated", 0, 14, upd0})
		}
	}
	return plan, 0, nil
}

type mountFlagGemReceipt struct {
	InsigniaSpace    byte   `json:"insignia_space"`
	InsigniaSlot     uint16 `json:"insignia_slot"`
	InsigniaTemplate uint32 `json:"insignia_template"`
	GemSlot          uint16 `json:"gem_slot"`
	GemTemplate      uint32 `json:"gem_template"`
	SocketIndex      byte   `json:"socket_index"`
}

// handleMountFlagGem answers US v2.24 CMD 823 (0x337, Guild Insignia 4-Gem Socketing).
// Verified against DFO_unpacked.exe:
//   - Senders (0x14223e0a4 & 0x14223f658):
//     u32 insigniaTemplate, u16 gemSlot (Space 0x25: 56..111), u32 gemTemplate, u8 socketIndex (0..3).
//   - ACK 823 (0x1434cba50):
//     success: u8 1 (refreshes equipment window 0x1d4 & unlocks Space 0x25)
//     failure: u8 0, u16 errCode (0x12 invalid target, 0x8c invalid socket, 0x114 missing gem).
func (w *worldSession) handleMountFlagGem(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeMountFlagGem(p)
	if err != nil {
		return nil, 0x12, err
	}
	if req.SocketIndex >= protocol.FlagGemSocketCount {
		return nil, 0x8c, fmt.Errorf("invalid flag gem socket index %d", req.SocketIndex)
	}
	if req.GemSlot < inventory.GemSlotStart || req.GemSlot > inventory.GemSlotEnd {
		return nil, 0x114, fmt.Errorf("invalid flag gem slot %d", req.GemSlot)
	}
	if !inventory.IsFlagGemTemplate(req.GemTemplate) {
		return nil, 0x114, fmt.Errorf("template %d is not a guild flag gem", req.GemTemplate)
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x12, fmt.Errorf("store unavailable")
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("mount-flag-gem:%d:%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var rec mountFlagGemReceipt
	saved, applied, err := store.CommitCharacterEvent(
		ctx,
		w.role.AccountID,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"mount-flag-gem-v1",
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, berr := inventory.ReadBag(current.State)
			if berr != nil {
				return nil, nil, berr
			}

			// Locate the gem stack in Space 0x25 (slots 56..111).
			gemIdx := -1
			for i := range bag.Gems {
				if bag.Gems[i].Slot == req.GemSlot {
					gemIdx = i
					break
				}
			}
			if gemIdx < 0 || bag.Gems[gemIdx].Template != req.GemTemplate || bag.Gems[gemIdx].Amount == 0 {
				return nil, nil, emblemFlowRefusal{code: 0x114, reason: fmt.Sprintf("flag gem %d missing at slot %d", req.GemTemplate, req.GemSlot)}
			}

			// Locate target Insignia: check Worn slot 31 first, then Space 0x25 Insignia tab (0..55).
			var insSpace byte
			var insSlot uint16
			wornIdx := -1
			for i := range bag.Worn {
				if bag.Worn[i].Slot == inventory.WornInsigniaSlot && bag.Worn[i].Template == req.InsigniaTemplate {
					wornIdx = i
					break
				}
			}
			if wornIdx >= 0 {
				bag.Worn = append([]inventory.BagEquipment(nil), bag.Worn...)
				bag.Worn[wornIdx].FlagGems[req.SocketIndex] = req.GemTemplate
				insSpace = 3
				insSlot = bag.Worn[wornIdx].Slot
			} else {
				bagIdx := -1
				for i := range bag.Insignias {
					if bag.Insignias[i].Template == req.InsigniaTemplate {
						bagIdx = i
						break
					}
				}
				if bagIdx < 0 {
					return nil, nil, emblemFlowRefusal{code: 0x12, reason: fmt.Sprintf("insignia %d not found in worn slot 31 or space 0x25", req.InsigniaTemplate)}
				}
				bag.Insignias = append([]inventory.BagEquipment(nil), bag.Insignias...)
				bag.Insignias[bagIdx].FlagGems[req.SocketIndex] = req.GemTemplate
				insSpace = protocol.InsigniaSpace
				insSlot = bag.Insignias[bagIdx].Slot
			}

			// Consume 1 gem from Space 0x25.
			bag.Gems = append([]inventory.BagItem(nil), bag.Gems...)
			if bag.Gems[gemIdx].Amount > 1 {
				bag.Gems[gemIdx].Amount--
			} else {
				bag.Gems = append(bag.Gems[:gemIdx], bag.Gems[gemIdx+1:]...)
			}

			rawState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, serr
			}
			rec = mountFlagGemReceipt{
				InsigniaSpace:    insSpace,
				InsigniaSlot:     insSlot,
				InsigniaTemplate: req.InsigniaTemplate,
				GemSlot:          req.GemSlot,
				GemTemplate:      req.GemTemplate,
				SocketIndex:      req.SocketIndex,
			}
			receiptJSON, merr := json.Marshal(rec)
			if merr != nil {
				return nil, nil, merr
			}
			return rawState, receiptJSON, nil
		},
	)
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x12, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x12, err
	}
	if !applied {
		// Reconstruct target space/slot for idempotent replay.
		rec.InsigniaTemplate = req.InsigniaTemplate
		rec.GemSlot = req.GemSlot
		rec.GemTemplate = req.GemTemplate
		rec.SocketIndex = req.SocketIndex
		for _, wItem := range bagAfter.Worn {
			if wItem.Slot == inventory.WornInsigniaSlot && wItem.Template == req.InsigniaTemplate {
				rec.InsigniaSpace = 3
				rec.InsigniaSlot = wItem.Slot
				break
			}
		}
		if rec.InsigniaSpace == 0 {
			for _, ins := range bagAfter.Insignias {
				if ins.Template == req.InsigniaTemplate {
					rec.InsigniaSpace = protocol.InsigniaSpace
					rec.InsigniaSlot = ins.Slot
					break
				}
			}
		}
	}

	gemRow := protocol.EmptySlotItem(req.GemSlot)
	for _, g := range bagAfter.Gems {
		if g.Slot == req.GemSlot {
			gemRow = protocol.OrdinaryItem(g.Slot, g.Template, g.Amount)
			if g.SortLocked {
				gemRow[protocol.ItemSortLockOffset] = 1
			}
			break
		}
	}

	var plan []outboundPacket
	if rec.InsigniaSpace == 3 {
		for _, wItem := range bagAfter.Worn {
			if wItem.Slot == rec.InsigniaSlot {
				upd3, uerr := protocol.US224WornUpdateWithEmblems([][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(wItem)}, bagAfter.WornAvatarEmblemMap())
				if uerr != nil {
					return nil, 0x12, uerr
				}
				plan = append(plan, outboundPacket{"mount_flag_gem_worn_updated", 0, 14, upd3})
				break
			}
		}
		if upd25, uerr := protocol.US224InsigniaUpdate([][protocol.CurrentItemRecordSize]byte{gemRow}); uerr == nil {
			plan = append(plan, outboundPacket{"mount_flag_gem_space25_updated", 0, 14, upd25})
		}
		plan = append(plan, outboundPacket{"mount_flag_gem_ack", 1, protocol.CmdMountFlagGem, protocol.MountFlagGemSuccess()})
		plan = append(plan, statusRecalcPacket("mount_flag_gem_status_recalculated"))
	} else {
		rows25 := [][protocol.CurrentItemRecordSize]byte{gemRow}
		for _, ins := range bagAfter.Insignias {
			if ins.Slot == rec.InsigniaSlot {
				rows25 = append(rows25, inventory.EquipmentRow(ins))
				break
			}
		}
		sort.Slice(rows25, func(i, j int) bool {
			return binary.LittleEndian.Uint16(rows25[i][:]) < binary.LittleEndian.Uint16(rows25[j][:])
		})
		upd25, uerr := protocol.US224InsigniaUpdate(rows25)
		if uerr != nil {
			return nil, 0x12, uerr
		}
		plan = append(plan, outboundPacket{"mount_flag_gem_space25_updated", 0, 14, upd25})
		plan = append(plan, outboundPacket{"mount_flag_gem_ack", 1, protocol.CmdMountFlagGem, protocol.MountFlagGemSuccess()})
	}
	return plan, 0, nil
}
