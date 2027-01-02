package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"fmt"
	"time"
)

type equipmentSession struct {
	nonce       [16]byte
	initialized bool
}

func (s *equipmentSession) handle(service *inventory.WearService, w *worldSession, p, raw []byte) ([]outboundPacket, error) {
	if service == nil || w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("equipment move requires owned character")
	}
	r, e := protocol.DecodeItemMove(p)
	if e != nil {
		return nil, e
	}
	// Personal Safe I (0x02), Personal Safe II (0x2d), and Account Vault (0x0c)
	// transfers: Bag <-> Vault, within Vault, and Vault <-> Vault.
	if protocol.IsVaultSpace(r.SourceList) || protocol.IsVaultSpace(r.DestinationList) {
		if w.vaults == nil {
			return nil, fmt.Errorf("vault service unavailable")
		}
		if !s.initialized {
			if _, e = rand.Read(s.nonce[:]); e != nil {
				return nil, e
			}
			s.initialized = true
		}
		hash := sha256.Sum256(raw)
		key := fmt.Sprintf("vaultmove:%x:%x", s.nonce, hash)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		saved, movedCount, srcRows, dstRows, err := w.vaults.MoveItem(ctx, w.role, service.BagRules, key, r)
		if err != nil {
			return nil, err
		}
		w.role = saved
		plan := []outboundPacket{
			{"vault_move_committed", 1, 19, protocol.ItemMoveSuccess(r, movedCount)},
		}
		if len(srcRows) > 0 {
			if r.SourceList == 1 {
				if bagAfter, berr := inventory.ReadBag(saved.State); berr == nil {
					if avInv, aerr := protocol.US224AvatarRestoreWithEmblems(bagAfter.AvatarCapacity(), bagAfter.AvatarRows(), bagAfter.AvatarEmblemMap()); aerr == nil {
						plan = append(plan, outboundPacket{"vault_src_avatars_restored", 0, 13, avInv})
					}
				}
			} else {
				body, err := protocol.US224InventorySpaceUpdate(r.SourceList, srcRows)
				if err != nil {
					return nil, err
				}
				plan = append(plan, outboundPacket{"vault_src_slots_updated", 0, 14, body})
			}
		}
		if r.DestinationList != r.SourceList && len(dstRows) > 0 {
			if r.DestinationList == 1 {
				if bagAfter, berr := inventory.ReadBag(saved.State); berr == nil {
					if avInv, aerr := protocol.US224AvatarRestoreWithEmblems(bagAfter.AvatarCapacity(), bagAfter.AvatarRows(), bagAfter.AvatarEmblemMap()); aerr == nil {
						plan = append(plan, outboundPacket{"vault_dst_avatars_restored", 0, 13, avInv})
					}
				}
			} else {
				body, err := protocol.US224InventorySpaceUpdate(r.DestinationList, dstRows)
				if err != nil {
					return nil, err
				}
				plan = append(plan, outboundPacket{"vault_dst_slots_updated", 0, 14, body})
			}
		}
		if (r.SourceList == 0 || r.DestinationList == 0) && (isAccountEventSpace2AItem(r.SourceItem) || isAccountEventSpace2AItem(r.DestinationItem)) {
			if bagAfter, berr := inventory.ReadBag(saved.State); berr == nil {
				if djUpd, djErr := w.space2AUpdatePayload(bagAfter, r.SourceItem, r.DestinationItem); djErr == nil {
					plan = append(plan, outboundPacket{"vault_space2a_updated", 0, 14, djUpd})
				}
			}
		}
		plan = append(plan, w.syncBuffEnhancementAfterMove(ctx, r.SourceList, r.SourceSlot, r.DestinationList, r.DestinationSlot)...)
		return plan, nil
	}
	// CMD19 carries every bag move, not only equipment. A stack moving,
	// splitting, or merging inside Space 0 belongs to the stackable path;
	// anything it does not recognise falls through to the equipment move unchanged.
	if !s.initialized {
		if _, e = rand.Read(s.nonce[:]); e != nil {
			return nil, e
		}
		s.initialized = true
	}
	stackKey := fmt.Sprintf("movestack:%x:%x", s.nonce, sha256.Sum256(raw))
	if plan, handled, e := w.moveStack(service.BagRules, stackKey, r); handled {
		return plan, e
	}
	hash := sha256.Sum256(raw)
	key := fmt.Sprintf("equipment:%x:%x", s.nonce, hash)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	saved, _, e := service.Move(ctx, w.role, key, r)
	if e != nil {
		return nil, e
	}
	b, e := inventory.ReadBag(saved.State)
	if e != nil {
		return nil, e
	}
	// US100 v2.24 ACK 19 (0x1434b3a20) only dispatches EquipSwap (0x143b149d0)
	// when SourceList is a bag (0/1/0x2b/...) and DestinationList is 3 (worn); it has
	// no branch for SourceList=3 -> DestinationList=0/1/0x2b. Normalize drag-unequip
	// replies so EquipSwap always unlocks the bag, updates CUser, and recalculates
	// character stats in real time.
	ackReq := r
	if ackReq.SourceList == 3 && (ackReq.DestinationList == 0 || ackReq.DestinationList == 1 || ackReq.DestinationList == protocol.CreatureSpace || ackReq.DestinationList == protocol.InsigniaSpace || ackReq.DestinationList == protocol.TalismanSpace) {
		ackReq.SourceList, ackReq.DestinationList = ackReq.DestinationList, ackReq.SourceList
		ackReq.SourceSlot, ackReq.DestinationSlot = ackReq.DestinationSlot, ackReq.SourceSlot
		ackReq.SourceItem, ackReq.DestinationItem = ackReq.DestinationItem, ackReq.SourceItem
	}
	plan := []outboundPacket{{"equipment_move_committed", 1, 19, protocol.ItemMoveSuccess(ackReq, 1)}}
	isCreatureMove := r.SourceList == protocol.CreatureSpace || r.DestinationList == protocol.CreatureSpace ||
		(r.SourceList == 3 && (r.SourceSlot == inventory.WornCreatureSlot || r.SourceSlot == inventory.WornCreatureSkinSlot)) ||
		(r.DestinationList == 3 && (r.DestinationSlot == inventory.WornCreatureSlot || r.DestinationSlot == inventory.WornCreatureSkinSlot))
	if isCreatureMove {
		if entries := b.CreatureInfoEntries(); len(entries) > 0 {
			plan = append(plan, outboundPacket{
				"creature_info_updated",
				0,
				protocol.NotiCreatureInfo,
				protocol.CreatureInfoList(entries),
			})
		}
	}
	isAvatarMove := r.SourceList == 1 || r.DestinationList == 1
	for _, space := range []byte{0, 1, 3, protocol.CreatureSpace, protocol.InsigniaSpace, protocol.TalismanSpace} {
		var rows [][protocol.CurrentItemRecordSize]byte
		for _, loc := range []struct {
			space byte
			slot  uint16
		}{{r.SourceList, r.SourceSlot}, {r.DestinationList, r.DestinationSlot}} {
			if loc.space != space {
				continue
			}
			// US100 v2.24 NOTI 14 (0x1435106e0) checks template == 0xffffffff (-1)
			// across spaces 0, 1, 3, 7, 0x25, and 0x2b to delete/skip an emptied slot cleanly.
			row := protocol.EmptySlotItem(loc.slot)
			if space == protocol.TalismanSpace && loc.slot >= inventory.RuneSlotStart {
				for _, rn := range b.Runes {
					if rn.Slot == loc.slot {
						row = protocol.OrdinaryItem(rn.Slot, rn.Template, rn.Amount)
						if rn.SortLocked {
							row[protocol.ItemSortLockOffset] = 1
						}
						break
					}
				}
				rows = append(rows, row)
				continue
			}
			if space == protocol.CreatureSpace && loc.slot >= inventory.CreatureItemSlotStart {
				for _, ci := range b.CreatureItems {
					if ci.Slot == loc.slot {
						row = protocol.OrdinaryItem(ci.Slot, ci.Template, ci.Amount)
						if ci.SortLocked {
							row[protocol.ItemSortLockOffset] = 1
						}
						break
					}
				}
				rows = append(rows, row)
				continue
			}
			if space == protocol.InsigniaSpace && loc.slot >= inventory.GemSlotStart {
				for _, gm := range b.Gems {
					if gm.Slot == loc.slot {
						row = protocol.OrdinaryItem(gm.Slot, gm.Template, gm.Amount)
						if gm.SortLocked {
							row[protocol.ItemSortLockOffset] = 1
						}
						break
					}
				}
				rows = append(rows, row)
				continue
			}
			items := b.Equipment
			if space == 1 {
				items = b.Avatars
			} else if space == protocol.CreatureSpace {
				if loc.slot >= inventory.ArtifactSlotStart {
					items = b.CreatureArtifacts
				} else {
					items = b.Creatures
				}
			} else if space == protocol.InsigniaSpace {
				items = b.Insignias
			} else if space == protocol.TalismanSpace {
				items = b.Talismans
			} else if space == 3 {
				if isAvatarMove || loc.slot <= 11 {
					items = b.WornAvatars
				} else {
					items = b.Worn
				}
			}
			for _, item := range items {
				if item.Slot == loc.slot {
					row = inventory.EquipmentRow(item)
					break
				}
			}
			rows = append(rows, row)
		}
		if len(rows) > 0 {
			var emblems map[uint16]protocol.AvatarEmblemSockets
			if space == 1 {
				emblems = b.AvatarEmblemMap()
			} else if space == 3 {
				emblems = b.WornAvatarEmblemMap()
			}
			body, e := protocol.US224InventorySpaceUpdateWithEmblems(space, rows, emblems)
			if e != nil {
				return nil, e
			}
			plan = append(plan, outboundPacket{"equipment_slots_updated", 0, 14, body})
		}
	}
	w.role = saved
	fameChanged := r.SourceList == 3 || r.DestinationList == 3 ||
		isEquippedRuneSlot(r.SourceList, r.SourceSlot) ||
		isEquippedRuneSlot(r.DestinationList, r.DestinationSlot)
	if fameChanged && w.role.WireID != 0 && w.role.WireID != 0xffff {
		fameBody, err := protocol.AdventurerFameUpdate(w.role.WireID, service.Catalog.AdventurerFame(saved.State))
		if err != nil {
			return nil, err
		}
		plan = append(plan, outboundPacket{"adventurer_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
	}
	// In STATE_TOWN (GameMode == 1), ACK 19 -> 0x143b149d0 explicitly skips
	// updating CUserInfo and CTownUser (0x143b15282: cmp eax, 1; je skip), and
	// NOTI 14 space 3 neither sets nor clears CTownUser once ACK 19 has already
	// mutated CUser. Re-emitting NOTI 2 mode 0 calls 0x143801610 ->
	// CTownUser::InitFromUserInfo(&tmpUserInfo) so avatars (0..11), weapon (12),
	// and title (13) update live in town on equip, swap, and unequip.
	if touchesTownVisualSlot(r) && w.activeDungeon == nil && !w.selectingDungeon && w.role.WireID != 0 && w.role.WireID != 0xffff && w.role.Name != "" {
		charSvc := w.characters
		if charSvc == nil {
			charSvc = &character.Service{Equipment: service.Catalog, Store: service.Store}
		}
		appearanceBody, err := charSvc.EntryBasicProbeWithDisguise(saved, w.channelCtx, w.disguiseType, w.disguiseIndex)
		if err != nil {
			return nil, err
		}
		plan = append(plan, outboundPacket{"town_appearance_updated", 0, 2, appearanceBody})
	}
	plan = append(plan, w.syncBuffEnhancementAfterMove(ctx, r.SourceList, r.SourceSlot, r.DestinationList, r.DestinationSlot)...)
	plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
	return plan, nil
}

func touchesTownVisualSlot(r protocol.ItemMoveRequest) bool {
	return isTownVisualWornSlot(r.SourceList, r.SourceSlot) || isTownVisualWornSlot(r.DestinationList, r.DestinationSlot)
}

func isTownVisualWornSlot(list byte, slot uint16) bool {
	return list == 3 && (slot <= 13 || slot == 26 || slot == 32)
}

func isEquippedRuneSlot(list byte, slot uint16) bool {
	return list == protocol.TalismanSpace && slot >= inventory.EquippedRuneStart && slot <= inventory.EquippedRuneEnd
}
