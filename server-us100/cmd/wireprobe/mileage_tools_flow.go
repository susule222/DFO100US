package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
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

//go:embed equipment_texture_change.json
var equipmentTextureChangeJSON []byte

var equipmentTextureGroups = func() map[uint32][5]uint32 {
	var raw struct {
		Source string               `json:"source"`
		Groups [][5]uint32          `json:"groups"`
		Extra  map[uint32][5]uint32 `json:"extra"`
	}
	if err := json.Unmarshal(equipmentTextureChangeJSON, &raw); err != nil {
		panic(err)
	}
	out := make(map[uint32][5]uint32, len(raw.Groups)*5+len(raw.Extra))
	for _, g := range raw.Groups {
		for _, id := range g {
			if id != 0 {
				out[id] = g
			}
		}
	}
	for id, g := range raw.Extra {
		if id != 0 {
			out[id] = g
		}
	}
	return out
}()

func isEchoMegaphoneTemplate(tpl uint32) bool {
	switch tpl {
	case 10000844, // 服务器喇叭(账号绑定) - Mileage Shop
		490000105, // Echo Megaphone
		10000001,
		10000843,
		3329,
		50000006,
		2660013:
		return true
	default:
		return false
	}
}

func buildInventoryUpdateWithEmptied(bag inventory.Bag, emptied []uint16) ([]byte, error) {
	return buildInventoryUpdateWithEmptiedAndAccount(bag, emptied, nil)
}

func buildInventoryUpdateWithEmptiedAndAccount(bag inventory.Bag, emptied []uint16, touchedAcct map[uint16]uint32) ([]byte, error) {
	rows := bag.Rows()
	if len(emptied) > 0 {
		seen := make(map[uint16]bool, len(rows))
		for _, r := range rows {
			seen[binary.LittleEndian.Uint16(r[:])] = true
		}
		for _, slot := range emptied {
			if !seen[slot] {
				rows = append(rows, protocol.EmptySlotItem(slot))
				seen[slot] = true
			}
		}
		sort.Slice(rows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
		})
	}
	if len(touchedAcct) > 0 {
		rows = mergeAccountSlotSyncRows(rows, touchedAcct)
	}
	return protocol.US224InventoryUpdate(rows)
}

func consumeBagTemplateCount(items []inventory.BagItem, tpl uint32, needed uint32) ([]inventory.BagItem, []uint16, error) {
	if needed == 0 {
		return items, nil, nil
	}
	var avail uint64
	var indices []int
	for i, it := range items {
		if it.Template == tpl && it.Amount > 0 {
			avail += uint64(it.Amount)
			indices = append(indices, i)
		}
	}
	if avail < uint64(needed) {
		return items, nil, fmt.Errorf("insufficient material %d: have %d, need %d", tpl, avail, needed)
	}
	sort.Slice(indices, func(a, b int) bool {
		return items[indices[a]].Slot < items[indices[b]].Slot
	})
	out := append([]inventory.BagItem(nil), items...)
	remNeed := needed
	var emptied []uint16
	emptySet := map[int]bool{}
	for _, idx := range indices {
		if remNeed == 0 {
			break
		}
		if out[idx].Amount <= remNeed {
			remNeed -= out[idx].Amount
			emptied = append(emptied, out[idx].Slot)
			emptySet[idx] = true
		} else {
			out[idx].Amount -= remNeed
			remNeed = 0
		}
	}
	if len(emptySet) > 0 {
		filtered := make([]inventory.BagItem, 0, len(out)-len(emptySet))
		for i, it := range out {
			if !emptySet[i] {
				filtered = append(filtered, it)
			}
		}
		out = filtered
	}
	return out, emptied, nil
}

// handleAuraAvatarEmblemMove answers US v2.24 CMD 1647 (0x66f, 590704704).
func (w *worldSession) handleAuraAvatarEmblemMove(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.role.ID == 0 {
		return nil, 0x04, fmt.Errorf("emblem move requires owned character")
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x04, fmt.Errorf("store unavailable")
	}
	req, err := protocol.DecodeAuraAvatarEmblemMove(p)
	if err != nil {
		return nil, 0x04, err
	}
	frameHash := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("aura-emblem-move1647/%d/%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var emptied []uint16
	var srcAv, dstAv inventory.BagEquipment
	var bagAfter inventory.Bag

	saved, applied, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-aura-emblem-move-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			return nil, nil, berr
		}
		srcIdx, dstIdx := -1, -1
		for i := range bag.Avatars {
			if bag.Avatars[i].Slot == req.SrcAvatarSlot {
				srcIdx = i
			}
			if bag.Avatars[i].Slot == req.DstAvatarSlot {
				dstIdx = i
			}
		}
		if srcIdx < 0 || bag.Avatars[srcIdx].Template != req.SrcAvatarTemplate {
			return nil, nil, emblemFlowRefusal{code: 0x04, reason: fmt.Sprintf("source avatar slot %d template %d not found", req.SrcAvatarSlot, req.SrcAvatarTemplate)}
		}
		if dstIdx < 0 || bag.Avatars[dstIdx].Template != req.DstAvatarTemplate {
			return nil, nil, emblemFlowRefusal{code: 0x04, reason: fmt.Sprintf("target avatar slot %d template %d not found", req.DstAvatarSlot, req.DstAvatarTemplate)}
		}
		itemsAfter, _, ticketRem, cerr := consumeBagItemOne(bag.Items, req.TicketSlot, req.TicketTemplate)
		if cerr != nil {
			return nil, nil, emblemFlowRefusal{code: 0x11, reason: cerr.Error()}
		}
		if ticketRem == 0 {
			emptied = append(emptied, req.TicketSlot)
		}

		srcSockets := bag.Avatars[srcIdx].AvatarEmblems()
		type movedEmblem struct {
			color  uint16
			emblem uint32
		}
		var moved []movedEmblem
		for i := range srcSockets {
			if srcSockets[i].Emblem != 0 {
				c := srcSockets[i].Color
				if !protocol.IsValidEmblemSocketColor(c) {
					c = protocol.EmblemColorMulti
				}
				moved = append(moved, movedEmblem{color: c, emblem: srcSockets[i].Emblem})
				srcSockets[i].Emblem = 0
			}
		}
		if len(moved) == 0 {
			return nil, nil, emblemFlowRefusal{code: 0xd6, reason: fmt.Sprintf("source avatar slot %d has no socketed emblems", req.SrcAvatarSlot)}
		}

		dstSockets := bag.Avatars[dstIdx].AvatarEmblems()
		if !dstSockets.HasAny() {
			for i := 0; i < len(moved) && i < protocol.AvatarEmblemSocketCount; i++ {
				dstSockets[i].Color = moved[i].color
			}
		}
		mIdx := 0
		for i := 0; i < protocol.AvatarEmblemSocketCount && mIdx < len(moved); i++ {
			if dstSockets[i].Color != protocol.EmblemColorNone {
				dstSockets[i].Emblem = moved[mIdx].emblem
				mIdx++
			}
		}
		for i := 0; i < protocol.AvatarEmblemSocketCount && mIdx < len(moved); i++ {
			if dstSockets[i].Color == protocol.EmblemColorNone {
				dstSockets[i].Color = moved[mIdx].color
				dstSockets[i].Emblem = moved[mIdx].emblem
				mIdx++
			}
		}

		bag.Avatars = append([]inventory.BagEquipment(nil), bag.Avatars...)
		bag.Avatars[srcIdx].EmblemSockets = &srcSockets
		bag.Avatars[dstIdx].EmblemSockets = &dstSockets
		bag.Items = itemsAfter

		srcAv = bag.Avatars[srcIdx]
		dstAv = bag.Avatars[dstIdx]
		bagAfter = bag

		rawState, serr := inventory.SaveBag(current.State, bag)
		if serr != nil {
			return nil, nil, serr
		}
		receipt, merr := json.Marshal(map[string]any{
			"ticket_slot": req.TicketSlot,
			"src_slot":    req.SrcAvatarSlot,
			"dst_slot":    req.DstAvatarSlot,
			"moved":       len(moved),
		})
		return rawState, receipt, merr
	})
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x04, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	if !applied {
		var berr error
		bagAfter, berr = inventory.ReadBag(saved.State)
		if berr != nil {
			return nil, 0x04, berr
		}
		for _, a := range bagAfter.Avatars {
			if a.Slot == req.SrcAvatarSlot {
				srcAv = a
			}
			if a.Slot == req.DstAvatarSlot {
				dstAv = a
			}
		}
		hasTicket := false
		for _, it := range bagAfter.Items {
			if it.Slot == req.TicketSlot {
				hasTicket = true
				break
			}
		}
		if !hasTicket {
			emptied = []uint16{req.TicketSlot}
		}
	}

	avUpd, uerr := protocol.US224AvatarUpdateWithEmblems(
		[][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(srcAv), inventory.EquipmentRow(dstAv)},
		map[uint16]protocol.AvatarEmblemSockets{
			srcAv.Slot: srcAv.AvatarEmblems(),
			dstAv.Slot: dstAv.AvatarEmblems(),
		},
	)
	if uerr != nil {
		return nil, 0x04, uerr
	}
	invUpd, ierr := buildInventoryUpdateWithEmptied(bagAfter, emptied)
	if ierr != nil {
		return nil, 0x04, ierr
	}
	return []outboundPacket{
		{"aura_emblem_move_avatars_updated", 0, 14, avUpd},
		{"aura_emblem_move_ack", 1, protocol.CmdAuraAvatarEmblemMove, protocol.AuraAvatarEmblemMoveSuccess()},
		{"aura_emblem_move_inventory_updated", 0, 14, invUpd},
	}, 0, nil
}

// handleEquipmentTextureChange answers US v2.24 CMD 1538 (0x602) for both
// [M] Single-use Retexturizer (10334101) and NPC Armor Retexturization.
func (w *worldSession) handleEquipmentTextureChange(wear *inventory.WearService, p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.role.ID == 0 {
		return nil, 0x04, fmt.Errorf("texture change requires owned character")
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x04, fmt.Errorf("store unavailable")
	}
	req, err := protocol.DecodeEquipmentTextureChange(p)
	if err != nil {
		return nil, 0x04, err
	}
	frameHash := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("texture-change1538/%d/%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var emptied []uint16
	touchedAcct := map[uint16]uint32{}
	var updatedEquip inventory.BagEquipment
	var bagAfter inventory.Bag

	saved, finalMats, applied, err := store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-equip-texture-change-v1", func(current storage.Character, acctMats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		emptied = nil
		touchedAcct = map[uint16]uint32{}
		matDeltas := map[uint32]int64{}

		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			return nil, nil, nil, berr
		}
		var targetList []inventory.BagEquipment
		if req.TargetSpace == 0 {
			targetList = append([]inventory.BagEquipment(nil), bag.Equipment...)
		} else {
			targetList = append([]inventory.BagEquipment(nil), bag.Worn...)
		}
		eqIdx := findEquipmentIndex(targetList, req.TargetSlot, 0)
		if eqIdx < 0 {
			return nil, nil, nil, fmt.Errorf("equipment not found at space %d slot %d", req.TargetSpace, req.TargetSlot)
		}
		eq := targetList[eqIdx]
		if eq.ItemLock != 0 {
			return nil, nil, nil, fmt.Errorf("locked equipment cannot change texture")
		}
		group, ok := equipmentTextureGroups[eq.Template]
		if !ok {
			return nil, nil, nil, fmt.Errorf("equipment %d does not support texture conversion", eq.Template)
		}
		newTpl := group[req.TargetTexture]
		if newTpl == 0 || newTpl == eq.Template {
			return nil, nil, nil, fmt.Errorf("invalid target texture %d for equipment %d", req.TargetTexture, eq.Template)
		}

		if req.TicketSlot != 0xffffffff {
			if req.TicketSlot > 0xffff {
				return nil, nil, nil, fmt.Errorf("invalid ticket slot %d", req.TicketSlot)
			}
			tSlot := uint16(req.TicketSlot)
			for _, it := range bag.Items {
				if it.Slot == tSlot && it.Amount > 0 && it.ItemLock != 0 {
					return nil, nil, nil, fmt.Errorf("locked ticket cannot be consumed")
				}
			}
			itemsAfter, _, rem, cerr := consumeBagItemOne(bag.Items, tSlot, 0)
			if cerr != nil {
				return nil, nil, nil, cerr
			}
			bag.Items = itemsAfter
			if rem == 0 {
				emptied = append(emptied, tSlot)
			}
		} else {
			// NPC retexturization cost from etc/equipmenttexturechange.etc.
			const npcGoldCost uint32 = 500000
			if bag.Gold < npcGoldCost {
				return nil, nil, nil, fmt.Errorf("insufficient gold for texture change")
			}
			scrapByTexture := [5]uint32{3137, 3141, 3146, 3160, 3150}
			itemsAfter, e1, cerr := consumeBagTemplateCount(bag.Items, scrapByTexture[req.TargetTexture], 80)
			if cerr != nil {
				return nil, nil, nil, cerr
			}
			emptied = append(emptied, e1...)

			secTpl, secQty := inventory.LegendarySoulID, uint32(1)
			if req.Mat2 == 10327281 {
				secTpl, secQty = 10327281, 250
			}
			if inventory.IsAccountCubeOrSoul(secTpl) {
				if acctMats[secTpl] < secQty {
					return nil, nil, nil, fmt.Errorf("insufficient material %d: have %d, need %d", secTpl, acctMats[secTpl], secQty)
				}
				matDeltas[secTpl] = -int64(secQty)
				if slot, ok := inventory.AccountCubeSoulSlot(secTpl); ok {
					touchedAcct[slot] = acctMats[secTpl] - secQty
				}
			} else {
				var e2 []uint16
				itemsAfter, e2, cerr = consumeBagTemplateCount(itemsAfter, secTpl, secQty)
				if cerr != nil {
					return nil, nil, nil, cerr
				}
				emptied = append(emptied, e2...)
			}
			bag.Items = itemsAfter
			bag.Gold -= npcGoldCost
		}

		oldTpl := eq.Template
		eq.Template = newTpl
		targetList[eqIdx] = eq
		if req.TargetSpace == 0 {
			bag.Equipment = targetList
		} else {
			bag.Worn = targetList
		}
		updatedEquip = eq
		bagAfter = bag

		rawState, serr := inventory.SaveBag(current.State, bag)
		if serr != nil {
			return nil, nil, nil, serr
		}
		receipt, merr := json.Marshal(map[string]any{
			"space":        req.TargetSpace,
			"slot":         req.TargetSlot,
			"old_template": oldTpl,
			"new_template": newTpl,
			"texture":      req.TargetTexture,
			"ticket_slot":  req.TicketSlot,
		})
		return rawState, receipt, matDeltas, merr
	})
	if err != nil {
		return nil, 0x04, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	if !applied {
		var berr error
		bagAfter, berr = inventory.ReadBag(saved.State)
		if berr != nil {
			return nil, 0x04, berr
		}
		var list []inventory.BagEquipment
		if req.TargetSpace == 0 {
			list = bagAfter.Equipment
		} else {
			list = bagAfter.Worn
		}
		if idx := findEquipmentIndex(list, req.TargetSlot, 0); idx >= 0 {
			updatedEquip = list[idx]
		}
		if req.TicketSlot == 0xffffffff && req.Mat2 != 10327281 {
			if slot, ok := inventory.AccountCubeSoulSlot(inventory.LegendarySoulID); ok {
				touchedAcct[slot] = finalMats[inventory.LegendarySoulID]
			}
		}
	}

	invUpd, ierr := buildInventoryUpdateWithEmptiedAndAccount(bagAfter, emptied, touchedAcct)
	if ierr != nil {
		return nil, 0x04, ierr
	}
	plan := []outboundPacket{
		{"texture_change_inventory_updated", 0, 14, invUpd},
	}
	if req.TargetSpace == 3 && updatedEquip.Template != 0 {
		if upd3, werr := protocol.US224WornUpdate([][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(updatedEquip)}); werr == nil {
			plan = append(plan, outboundPacket{"texture_change_worn_updated", 0, 14, upd3})
		}
		if wear != nil && wear.Catalog != nil && saved.WireID != 0 && saved.WireID != 0xffff {
			if fameBody, ferr := protocol.AdventurerFameUpdate(saved.WireID, wear.Catalog.AdventurerFame(saved.State)); ferr == nil {
				plan = append(plan, outboundPacket{"texture_change_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
			}
		}
		plan = append(plan, statusRecalcPacket("texture_change_status_recalculated"))
	}
	plan = append(plan, outboundPacket{"texture_change_ack", 1, protocol.CmdEquipmentTextureChange, protocol.EquipmentTextureChangeSuccess()})
	return plan, 0, nil
}

// handleAvatarOptionChange answers US v2.24 CMD 451 (0x1c3) for
// [M] Rare Avatar Option Change Cube (10307650).
func (w *worldSession) handleAvatarOptionChange(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.role.ID == 0 {
		return nil, 0x04, fmt.Errorf("avatar option change requires owned character")
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x04, fmt.Errorf("store unavailable")
	}
	req, err := protocol.DecodeAvatarOptionChange(p)
	if err != nil {
		return nil, 0x11, err
	}
	frameHash := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("avatar-opt451/%d/%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var emptied []uint16
	var updatedAv inventory.BagEquipment
	var bagAfter inventory.Bag

	saved, applied, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-avatar-option-change-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			return nil, nil, berr
		}
		avIdx := -1
		for i := range bag.Avatars {
			if bag.Avatars[i].Slot == req.AvatarSlot {
				avIdx = i
				break
			}
		}
		if avIdx < 0 || bag.Avatars[avIdx].Template != req.AvatarTemplate {
			return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("avatar slot %d template %d not found", req.AvatarSlot, req.AvatarTemplate)}
		}
		itemsAfter, _, rem, cerr := consumeBagItemOne(bag.Items, req.TicketSlot, req.TicketTemplate)
		if cerr != nil {
			return nil, nil, emblemFlowRefusal{code: 0x11, reason: cerr.Error()}
		}
		if rem == 0 {
			emptied = append(emptied, req.TicketSlot)
		}

		bag.Avatars = append([]inventory.BagEquipment(nil), bag.Avatars...)
		bag.Avatars[avIdx].Durability = uint16(req.SelectedOption)
		bag.Items = itemsAfter
		updatedAv = bag.Avatars[avIdx]
		bagAfter = bag

		rawState, serr := inventory.SaveBag(current.State, bag)
		if serr != nil {
			return nil, nil, serr
		}
		receipt, merr := json.Marshal(map[string]any{
			"avatar_slot":     req.AvatarSlot,
			"avatar_template": req.AvatarTemplate,
			"ticket_slot":     req.TicketSlot,
			"selected_option": req.SelectedOption,
		})
		return rawState, receipt, merr
	})
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x11, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	if !applied {
		var berr error
		bagAfter, berr = inventory.ReadBag(saved.State)
		if berr != nil {
			return nil, 0x11, berr
		}
		for _, a := range bagAfter.Avatars {
			if a.Slot == req.AvatarSlot {
				updatedAv = a
				break
			}
		}
		hasTicket := false
		for _, it := range bagAfter.Items {
			if it.Slot == req.TicketSlot {
				hasTicket = true
				break
			}
		}
		if !hasTicket {
			emptied = []uint16{req.TicketSlot}
		}
	}

	avUpd, uerr := protocol.US224AvatarUpdateWithEmblems(
		[][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(updatedAv)},
		map[uint16]protocol.AvatarEmblemSockets{updatedAv.Slot: updatedAv.AvatarEmblems()},
	)
	if uerr != nil {
		return nil, 0x11, uerr
	}
	invUpd, ierr := buildInventoryUpdateWithEmptied(bagAfter, emptied)
	if ierr != nil {
		return nil, 0x11, ierr
	}
	return []outboundPacket{
		{"avatar_option_avatar_updated", 0, 14, avUpd},
		{"avatar_option_change_ack", 1, protocol.CmdAvatarOptionChange, protocol.AvatarOptionChangeSuccess(req.AvatarSlot, req.SelectedOption)},
		{"avatar_option_inventory_updated", 0, 14, invUpd},
	}, 0, nil
}

// handleRenameCreature answers US v2.24 CMD 100 (0x64) for Creature Rename Card (25).
func (w *worldSession) handleRenameCreature(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.role.ID == 0 {
		return nil, 0x04, fmt.Errorf("rename creature requires owned character")
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x04, fmt.Errorf("store unavailable")
	}
	req, err := protocol.DecodeRenameCreature(p)
	if err != nil {
		return nil, 1, err
	}
	frameHash := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("rename-creature100/%d/%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	saved, _, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-rename-creature-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			return nil, nil, berr
		}
		petIdx := -1
		for i := range bag.Worn {
			if bag.Worn[i].Slot == inventory.WornCreatureSlot {
				petIdx = i
				break
			}
		}
		if petIdx < 0 {
			return nil, nil, emblemFlowRefusal{code: 0x9f, reason: "no equipped creature to rename"}
		}
		itemsAfter, cardTpl, rem, cerr := consumeBagItemOne(bag.CreatureItems, req.CardSlot, 25)
		if cerr != nil {
			return nil, nil, emblemFlowRefusal{code: 0x04, reason: cerr.Error()}
		}
		bag.Worn = append([]inventory.BagEquipment(nil), bag.Worn...)
		bag.Worn[petIdx].CreatureName = req.Name
		bag.CreatureItems = itemsAfter

		rawState, serr := inventory.SaveBag(current.State, bag)
		if serr != nil {
			return nil, nil, serr
		}
		receipt, merr := json.Marshal(map[string]any{
			"card_slot":     req.CardSlot,
			"card_template": cardTpl,
			"remaining":     rem,
			"creature_id":   bag.Worn[petIdx].CreatureID,
			"new_name":      req.Name,
		})
		return rawState, receipt, merr
	})
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x04, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	plan := []outboundPacket{
		{"rename_creature_ack", 1, protocol.CmdRenameCreature, protocol.RenameCreatureSuccess(req.CardSlot, req.Space)},
		{"rename_creature_noti", 0, protocol.NotiRenameCreature, protocol.RenameCreatureNoti(saved.WireID, req.Name)},
	}
	if ciPayload, cerr := inventory.CreatureInfoPayload(saved.State); cerr == nil && len(ciPayload) > 0 {
		plan = append(plan, outboundPacket{"creature_info_updated", 0, protocol.NotiCreatureInfo, ciPayload})
	}
	if crInv, cerr := inventory.CreaturePayload(saved.State); cerr == nil {
		plan = append(plan, outboundPacket{"creature_inventory_restored", 0, 13, crInv})
	}
	return plan, 0, nil
}

// handleServerMessageCheck answers US v2.24 CMD 219 (0xdb) for Echo Megaphones.
func (w *worldSession) handleServerMessageCheck(p []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("server message check requires owned character")
	}
	msgType, err := protocol.DecodeServerMessageCheck(p)
	if err != nil {
		return nil, err
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		return []outboundPacket{{"server_message_check_refused", 1, protocol.CmdServerMessageCheck, protocol.ServerMessageCheckFailure(4, msgType)}}, nil
	}
	found := false
	for _, it := range bag.Items {
		if it.Amount > 0 && isEchoMegaphoneTemplate(it.Template) {
			found = true
			break
		}
	}
	if !found {
		return []outboundPacket{{"server_message_check_refused", 1, protocol.CmdServerMessageCheck, protocol.ServerMessageCheckFailure(4, msgType)}}, nil
	}
	return []outboundPacket{
		{"server_message_check_ack", 1, protocol.CmdServerMessageCheck, protocol.ServerMessageCheckSuccess(msgType)},
	}, nil
}

// handleServerMessageSend answers US v2.24 CMD 218 (0xda) and emits NOTI 192 (0xc0).
func (w *worldSession) handleServerMessageSend(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.role.ID == 0 {
		return nil, 0x04, fmt.Errorf("server message send requires owned character")
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x04, fmt.Errorf("store unavailable")
	}
	req, err := protocol.DecodeServerMessageSend(p)
	if err != nil {
		return nil, 0x04, err
	}
	frameHash := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("server-msg218/%d/%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var emptied []uint16
	var bagAfter inventory.Bag

	saved, applied, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-server-message-send-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			return nil, nil, berr
		}
		targetIdx := -1
		for i, it := range bag.Items {
			if it.Amount == 0 || !isEchoMegaphoneTemplate(it.Template) {
				continue
			}
			if targetIdx < 0 {
				targetIdx = i
			} else if it.Template == 10000844 && bag.Items[targetIdx].Template != 10000844 {
				targetIdx = i
			} else if it.Template == bag.Items[targetIdx].Template && it.Slot < bag.Items[targetIdx].Slot {
				targetIdx = i
			}
		}
		if targetIdx < 0 {
			return nil, nil, emblemFlowRefusal{code: 0x04, reason: "no echo megaphone in bag"}
		}
		usedSlot := bag.Items[targetIdx].Slot
		usedTpl := bag.Items[targetIdx].Template
		itemsAfter, _, rem, cerr := consumeBagItemOne(bag.Items, usedSlot, usedTpl)
		if cerr != nil {
			return nil, nil, emblemFlowRefusal{code: 0x04, reason: cerr.Error()}
		}
		if rem == 0 {
			emptied = append(emptied, usedSlot)
		}
		bag.Items = itemsAfter
		bagAfter = bag

		rawState, serr := inventory.SaveBag(current.State, bag)
		if serr != nil {
			return nil, nil, serr
		}
		receipt, merr := json.Marshal(map[string]any{
			"slot":      usedSlot,
			"template":  usedTpl,
			"remaining": rem,
			"type":      req.Type,
			"message":   req.Message,
		})
		return rawState, receipt, merr
	})
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x04, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	if !applied {
		var berr error
		bagAfter, berr = inventory.ReadBag(saved.State)
		if berr != nil {
			return nil, 0x04, berr
		}
	}

	invUpd, ierr := buildInventoryUpdateWithEmptied(bagAfter, emptied)
	if ierr != nil {
		return nil, 0x04, ierr
	}
	senderName := req.CharName
	if senderName == "" {
		senderName = saved.Name
	}
	return []outboundPacket{
		{"server_message_send_ack", 1, protocol.CmdServerMessageSend, protocol.ServerMessageSendSuccess()},
		{"server_message_inventory_updated", 0, 14, invUpd},
		{"server_message_info_noti", 0, protocol.NotiServerMessageInfo, protocol.ServerMessageInfoNoti(req.Type, req.Message, senderName)},
	}, 0, nil
}
