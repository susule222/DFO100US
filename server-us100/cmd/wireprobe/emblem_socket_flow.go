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

type emblemFlowRefusal struct {
	code   uint16
	reason string
}

func (e emblemFlowRefusal) Error() string {
	return e.reason
}

type addAvatarSocketReceipt struct {
	AvatarSlot     uint16                       `json:"avatar_slot"`
	AvatarTemplate uint32                       `json:"avatar_template"`
	GeneratorSlot  uint16                       `json:"generator_slot"`
	RemainingCount uint32                       `json:"remaining_count"`
	Sockets        protocol.AvatarEmblemSockets `json:"sockets"`
}

func (w *worldSession) emblemStore() *storage.Store {
	if w == nil {
		return nil
	}
	if w.characters != nil && w.characters.Store != nil {
		return w.characters.Store
	}
	if w.loot != nil && w.loot.Store != nil {
		return w.loot.Store
	}
	return nil
}

// handleAddAvatarSocket answers US v2.24 CMD 206 (0xce, ENUM_CMDPACKET_ADD_AVATAR_SOCKET).
// Verified against DFO_unpacked.exe:
//   - Sender: AddAvatarSocketConfirmWindow (0x1448e1810..0x1448e1f24):
//       u16 avatarSlot (Space 1), u32 avatarTemplate, u16 generatorSlot (Space 0).
//   - ACK 206 (0x143499900..0x143499a84):
//       success: u8 1, u16 avatarSlot, u16 generatorSlot (client decrements generatorSlot & refreshes UI 0x362)
//       failure: u8 0, u16 errCode (0x04 invalid target, 0x11 item error, 0x16 already has sockets).
//   - Live update: NOTI 14 Space 1 (0x1435109e5 -> 0x143510a9e SetEmblemBytes) applies the new
//       30-byte (5 * 6B) emblem socket array immediately (2 * 0xffef Multi-color sockets).
func (w *worldSession) handleAddAvatarSocket(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeAddAvatarSocket(p)
	if err != nil {
		return nil, 0x04, err
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x04, fmt.Errorf("store unavailable")
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("add-avatar-socket:%d:%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var rec addAvatarSocketReceipt
	saved, applied, err := store.CommitCharacterEvent(
		ctx,
		w.role.AccountID,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"add-avatar-socket-v1",
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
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
				return nil, nil, emblemFlowRefusal{code: 0x04, reason: fmt.Sprintf("avatar slot %d template %d not found in space 1", req.AvatarSlot, req.AvatarTemplate)}
			}
			if bag.Avatars[avIdx].AvatarEmblems().HasAny() {
				return nil, nil, emblemFlowRefusal{code: 0x16, reason: fmt.Sprintf("avatar slot %d already has emblem sockets", req.AvatarSlot)}
			}
			if req.GeneratorSlot < 9 {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("invalid socket generator slot %d", req.GeneratorSlot)}
			}
			genIdx := -1
			for i := range bag.Items {
				if bag.Items[i].Slot == req.GeneratorSlot {
					genIdx = i
					break
				}
			}
			if genIdx < 0 || bag.Items[genIdx].Amount == 0 {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("socket generator missing at slot %d", req.GeneratorSlot)}
			}
			genTpl := bag.Items[genIdx].Template
			if genTpl == 0 || genTpl == 1 || inventory.IsEmblemTemplate(genTpl) {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("item %d at slot %d is not a socket generator", genTpl, req.GeneratorSlot)}
			}

			// Consume 1 generator item from Space 0.
			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			var remaining uint32
			if bag.Items[genIdx].Amount > 1 {
				bag.Items[genIdx].Amount--
				remaining = bag.Items[genIdx].Amount
			} else {
				bag.Items = append(bag.Items[:genIdx], bag.Items[genIdx+1:]...)
			}

			// Open 2 Multi-color emblem sockets (0xffef) on the target avatar.
			sockets := protocol.AvatarEmblemSockets{
				{Color: protocol.EmblemColorMulti},
				{Color: protocol.EmblemColorMulti},
			}
			bag.Avatars = append([]inventory.BagEquipment(nil), bag.Avatars...)
			bag.Avatars[avIdx].EmblemSockets = &sockets

			rawState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, serr
			}
			rec = addAvatarSocketReceipt{
				AvatarSlot:     req.AvatarSlot,
				AvatarTemplate: req.AvatarTemplate,
				GeneratorSlot:  req.GeneratorSlot,
				RemainingCount: remaining,
				Sockets:        sockets,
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
		return nil, 0x04, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x04, err
	}
	if !applied {
		// Replayed identical frame: reconstruct authoritative rows from saved bag.
		rec = addAvatarSocketReceipt{
			AvatarSlot:     req.AvatarSlot,
			AvatarTemplate: req.AvatarTemplate,
			GeneratorSlot:  req.GeneratorSlot,
		}
		for _, a := range bagAfter.Avatars {
			if a.Slot == req.AvatarSlot {
				rec.Sockets = a.AvatarEmblems()
				break
			}
		}
		for _, it := range bagAfter.Items {
			if it.Slot == req.GeneratorSlot {
				rec.RemainingCount = it.Amount
				break
			}
		}
	}

	var plan []outboundPacket
	// 1. NOTI 14 Space 1 updates the avatar's 30-byte emblem sockets before ACK 206 fires UI refresh 0x362.
	for _, a := range bagAfter.Avatars {
		if a.Slot == req.AvatarSlot {
			avUpd, uerr := protocol.US224AvatarUpdateWithEmblems(
				[][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(a)},
				map[uint16]protocol.AvatarEmblemSockets{a.Slot: a.AvatarEmblems()},
			)
			if uerr != nil {
				return nil, 0x04, uerr
			}
			plan = append(plan, outboundPacket{"add_avatar_socket_avatar_updated", 0, 14, avUpd})
			break
		}
	}
	// 2. ACK 206 success (client decrements generator slot and shows success UI).
	plan = append(plan, outboundPacket{"add_avatar_socket_ack", 1, protocol.CmdAddAvatarSocket, protocol.AddAvatarSocketSuccess(req.AvatarSlot, req.GeneratorSlot)})
	// 3. NOTI 14 Space 0 keeps generator slot authoritative.
	genRow := protocol.EmptySlotItem(req.GeneratorSlot)
	for _, it := range bagAfter.Items {
		if it.Slot == req.GeneratorSlot {
			genRow = protocol.OrdinaryItem(it.Slot, it.Template, it.Amount)
			if it.SortLocked {
				genRow[protocol.ItemSortLockOffset] = 1
			}
			break
		}
	}
	if invUpd, uerr := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{genRow}); uerr == nil {
		plan = append(plan, outboundPacket{"add_avatar_socket_inventory_updated", 0, 14, invUpd})
	}
	return plan, 0, nil
}

type useEmblemReceipt struct {
	AvatarSpace    byte                         `json:"avatar_space"`
	AvatarSlot     uint16                       `json:"avatar_slot"`
	AvatarTemplate uint32                       `json:"avatar_template"`
	AckEntries     []protocol.UseEmblemAckEntry `json:"ack_entries"`
}

// handleUseEmblem answers US v2.24 CMD 201 (0xc9, ENUM_CMDPACKET_USE_EMBLEM).
// Verified against DFO_unpacked.exe:
//   - Sender: UseEmblemWindow::Send (0x144aefcf0..0x144af0093):
//       u8 avatarSpace (1=Space 1 Avatar Bag, 3=Space 3 Worn), u16 avatarSlot, u32 avatarTemplate,
//       u8 count, count * (u16 emblemSlot, u32 emblemTemplate, u8 socketIndex).
//   - ACK 201 (0x1434cb170..0x1434cb7b5):
//       success: u8 1, u8 count, count * (u16 emblemSlot, u32 remainingAmount)
//       failure: u8 0, u16 errCode (0x04 invalid target, 0x11 item error, 0xd6 emblem mismatch).
func (w *worldSession) handleUseEmblem(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeUseEmblem(p)
	if err != nil {
		return nil, 0x04, err
	}
	if req.AvatarSpace != 1 && req.AvatarSpace != 3 {
		return nil, 0x04, fmt.Errorf("unsupported emblem target space %d", req.AvatarSpace)
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x04, fmt.Errorf("store unavailable")
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("use-emblem:%d:%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var rec useEmblemReceipt
	saved, applied, err := store.CommitCharacterEvent(
		ctx,
		w.role.AccountID,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"use-emblem-v1",
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, berr := inventory.ReadBag(current.State)
			if berr != nil {
				return nil, nil, berr
			}

			var targetList *[]inventory.BagEquipment
			if req.AvatarSpace == 1 {
				bag.Avatars = append([]inventory.BagEquipment(nil), bag.Avatars...)
				targetList = &bag.Avatars
			} else {
				bag.WornAvatars = append([]inventory.BagEquipment(nil), bag.WornAvatars...)
				targetList = &bag.WornAvatars
			}
			avIdx := -1
			for i := range *targetList {
				if (*targetList)[i].Slot == req.AvatarSlot {
					avIdx = i
					break
				}
			}
			if avIdx < 0 || (*targetList)[avIdx].Template != req.AvatarTemplate {
				return nil, nil, emblemFlowRefusal{code: 0x04, reason: fmt.Sprintf("avatar space %d slot %d template %d not found", req.AvatarSpace, req.AvatarSlot, req.AvatarTemplate)}
			}

			sockets := (*targetList)[avIdx].AvatarEmblems()
			usedSocket := map[byte]bool{}
			needBySlot := map[uint16]uint32{}
			tplBySlot := map[uint16]uint32{}
			for _, entry := range req.Entries {
				if int(entry.SocketIndex) >= protocol.AvatarEmblemSocketCount {
					return nil, nil, emblemFlowRefusal{code: 0x04, reason: fmt.Sprintf("invalid socket index %d", entry.SocketIndex)}
				}
				if usedSocket[entry.SocketIndex] {
					return nil, nil, emblemFlowRefusal{code: 0x04, reason: fmt.Sprintf("duplicate socket index %d", entry.SocketIndex)}
				}
				usedSocket[entry.SocketIndex] = true
				if !protocol.IsValidEmblemSocketColor(sockets[entry.SocketIndex].Color) {
					return nil, nil, emblemFlowRefusal{code: 0x04, reason: fmt.Sprintf("avatar slot %d has no open socket at index %d", req.AvatarSlot, entry.SocketIndex)}
				}
				if !inventory.IsEmblemTemplate(entry.EmblemTemplate) {
					return nil, nil, emblemFlowRefusal{code: 0xd6, reason: fmt.Sprintf("template %d is not an avatar emblem", entry.EmblemTemplate)}
				}
				if prevTpl, ok := tplBySlot[entry.EmblemSlot]; ok && prevTpl != entry.EmblemTemplate {
					return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("conflicting emblem templates at slot %d", entry.EmblemSlot)}
				}
				tplBySlot[entry.EmblemSlot] = entry.EmblemTemplate
				needBySlot[entry.EmblemSlot]++
			}

			// Verify emblem stacks in Space 0 and compute post-consumption amounts.
			itemIdxBySlot := map[uint16]int{}
			for i, it := range bag.Items {
				itemIdxBySlot[it.Slot] = i
			}
			remainingBySlot := map[uint16]uint32{}
			for slot, need := range needBySlot {
				idx, ok := itemIdxBySlot[slot]
				if !ok || bag.Items[idx].Template != tplBySlot[slot] || bag.Items[idx].Amount < need {
					return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("insufficient emblem %d at slot %d (need %d)", tplBySlot[slot], slot, need)}
				}
				remainingBySlot[slot] = bag.Items[idx].Amount - need
			}

			// Apply emblem placements to avatar sockets.
			for _, entry := range req.Entries {
				sockets[entry.SocketIndex].Emblem = entry.EmblemTemplate
			}
			(*targetList)[avIdx].EmblemSockets = &sockets

			// Consume emblem stacks from Space 0.
			nextItems := make([]inventory.BagItem, 0, len(bag.Items))
			for _, it := range bag.Items {
				if rem, touched := remainingBySlot[it.Slot]; touched {
					if rem > 0 {
						it.Amount = rem
						nextItems = append(nextItems, it)
					}
					continue
				}
				nextItems = append(nextItems, it)
			}
			bag.Items = nextItems

			rawState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, serr
			}
			ackEntries := make([]protocol.UseEmblemAckEntry, 0, len(req.Entries))
			seenAck := map[uint16]bool{}
			for _, entry := range req.Entries {
				if seenAck[entry.EmblemSlot] {
					continue
				}
				seenAck[entry.EmblemSlot] = true
				ackEntries = append(ackEntries, protocol.UseEmblemAckEntry{
					EmblemSlot:      entry.EmblemSlot,
					RemainingAmount: remainingBySlot[entry.EmblemSlot],
				})
			}
			rec = useEmblemReceipt{
				AvatarSpace:    req.AvatarSpace,
				AvatarSlot:     req.AvatarSlot,
				AvatarTemplate: req.AvatarTemplate,
				AckEntries:     ackEntries,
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
		return nil, 0x04, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x04, err
	}
	if !applied {
		// Reconstruct ACK entries from saved bag for idempotent replay.
		seenAck := map[uint16]bool{}
		ackEntries := make([]protocol.UseEmblemAckEntry, 0, len(req.Entries))
		for _, entry := range req.Entries {
			if seenAck[entry.EmblemSlot] {
				continue
			}
			seenAck[entry.EmblemSlot] = true
			var rem uint32
			for _, it := range bagAfter.Items {
				if it.Slot == entry.EmblemSlot {
					rem = it.Amount
					break
				}
			}
			ackEntries = append(ackEntries, protocol.UseEmblemAckEntry{
				EmblemSlot:      entry.EmblemSlot,
				RemainingAmount: rem,
			})
		}
		rec.AckEntries = ackEntries
	}

	var plan []outboundPacket
	// 1. NOTI 14 Space 1 or Space 3 updates the avatar's socketed emblems live.
	var targetSlice []inventory.BagEquipment
	if req.AvatarSpace == 1 {
		targetSlice = bagAfter.Avatars
	} else {
		targetSlice = bagAfter.WornAvatars
	}
	for _, a := range targetSlice {
		if a.Slot == req.AvatarSlot {
			avUpd, uerr := protocol.US224InventorySpaceUpdateWithEmblems(
				req.AvatarSpace,
				[][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(a)},
				map[uint16]protocol.AvatarEmblemSockets{a.Slot: a.AvatarEmblems()},
			)
			if uerr != nil {
				return nil, 0x04, uerr
			}
			plan = append(plan, outboundPacket{"use_emblem_avatar_updated", 0, 14, avUpd})
			break
		}
	}
	// 2. ACK 201 success.
	plan = append(plan, outboundPacket{"use_emblem_ack", 1, protocol.CmdUseEmblem, protocol.UseEmblemSuccess(rec.AckEntries)})
	// 3. NOTI 14 Space 0 updates consumed emblem stacks.
	rows0 := make([][protocol.CurrentItemRecordSize]byte, 0, len(rec.AckEntries))
	for _, ae := range rec.AckEntries {
		row := protocol.EmptySlotItem(ae.EmblemSlot)
		for _, it := range bagAfter.Items {
			if it.Slot == ae.EmblemSlot {
				row = protocol.OrdinaryItem(it.Slot, it.Template, it.Amount)
				if it.SortLocked {
					row[protocol.ItemSortLockOffset] = 1
				}
				break
			}
		}
		rows0 = append(rows0, row)
	}
	sort.Slice(rows0, func(i, j int) bool {
		return binary.LittleEndian.Uint16(rows0[i][:]) < binary.LittleEndian.Uint16(rows0[j][:])
	})
	if len(rows0) > 0 {
		if upd0, uerr := protocol.US224InventoryUpdate(rows0); uerr == nil {
			plan = append(plan, outboundPacket{"use_emblem_inventory_updated", 0, 14, upd0})
		}
	}
	if req.AvatarSpace == 3 {
		plan = append(plan, statusRecalcPacket("use_emblem_status_recalculated"))
	}
	return plan, 0, nil
}
