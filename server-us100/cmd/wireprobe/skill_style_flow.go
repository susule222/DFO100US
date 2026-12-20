package main

import (
	"context"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"sort"
)

func (w *worldSession) skillStyleUpdatePackets(saved storage.Character, consumedSlot uint16, remaining uint32) []outboundPacket {
	if w == nil {
		return nil
	}
	var plan []outboundPacket
	if b, err := inventory.ReadBag(saved.State); err == nil {
		rows := b.Rows()
		if remaining == 0 {
			rows = append(rows, protocol.EmptySlotItem(consumedSlot))
			sort.Slice(rows, func(i, j int) bool {
				return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
			})
		}
		if update, err := protocol.US224InventoryUpdate(rows); err == nil {
			plan = append(plan, outboundPacket{"skill_style_inventory_updated", 0, 14, update})
		}
	}
	if w.characters != nil && w.activeDungeon == nil && !w.selectingDungeon && saved.WireID != 0 && saved.WireID != 0xffff && saved.Name != "" {
		if basic, err := w.characters.EntryBasicProbe(saved, w.channelCtx); err == nil {
			plan = append(plan, outboundPacket{"skill_style_userinfo_updated", 0, 2, basic})
		}
	}
	return plan
}

// skillStyleLicensePackets consumes one Skill Style Expansion Ticket (821 or
// 2660233) if present and Style II is still locked, updating w.role and
// returning the NOTI 14 + NOTI 2 refresh packets.
func (w *worldSession) skillStyleLicensePackets(ctx context.Context) []outboundPacket {
	if w == nil || w.characters == nil || w.role.ID == 0 {
		return nil
	}
	saved, slot, remaining, applied, err := w.characters.ApplySkillStyleLicense(ctx, w.role)
	if err != nil || !applied {
		return nil
	}
	saved.WireID = w.role.WireID
	w.role = saved
	return w.skillStyleUpdatePackets(saved, slot, remaining)
}

func (w *worldSession) tryUseSkillStyleLicense(ctx context.Context, r protocol.UseStackableRequest) ([]outboundPacket, error) {
	if w.characters == nil {
		return nil, character.ErrSkillStyleNotExpanded
	}
	saved, slot, remaining, applied, err := w.characters.ApplySkillStyleLicense(ctx, w.role)
	if err != nil {
		return nil, err
	}
	if !applied {
		return nil, character.ErrSkillStyleAlreadyExpanded
	}
	saved.WireID = w.role.WireID
	w.role = saved
	ack, err := protocol.UseStackableSuccess(r)
	if err != nil {
		return nil, err
	}
	plan := []outboundPacket{{"item_use_ack", 1, 44, ack}}
	plan = append(plan, w.skillStyleUpdatePackets(saved, slot, remaining)...)
	return plan, nil
}
