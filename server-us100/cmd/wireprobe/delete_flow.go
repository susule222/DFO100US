package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var errDeleteItemLocked = errors.New("cannot delete safety-locked item")

// deleteInventoryItems handles CMD 18 (0x12, ENUM_CMDPACKET_DELETE_ITEM).
//
// The US100 client pushes a transaction lock onto InvenMgr (+0x1c0) immediately
// upon sending CMD 18 (0x143b25b31) and blocks booster opening (0x144002aeb),
// moving, sorting, and further deletions until ACK 18 arrives to pop the lock
// (0x143b19a80) and close confirmation window 0x3bf.
//
// Outbound packet order: ACK 18 MUST precede NOTI 13 so InvenMgr::DeleteItems
// (0x143b194c0) still sees each target slot locally before applying the removal
// and popping the lock; NOTI 13 then silently synchronizes the authoritative bag.
func deleteInventoryItems(
	ctx context.Context,
	store *storage.Store,
	account int64,
	role storage.Character,
	rawFrame []byte,
	plaintext []byte,
) (storage.Character, []outboundPacket, byte, uint16, error) {
	saved, plan, space, code, _, _, err := deleteInventoryItemsDetailed(ctx, store, account, role, rawFrame, plaintext)
	return saved, plan, space, code, err
}

func applyDeleteSpace0Item(
	b *inventory.Bag,
	want protocol.DeleteItemEntry,
	currentMats map[uint32]uint32,
	matDeltas map[uint32]int64,
	touched2A *[]uint32,
) (uint32, error) {
	for i, it := range b.Items {
		if it.Slot == want.Slot {
			if want.Template != 0 && it.Template != want.Template {
				return 0, fmt.Errorf("slot %d holds template %d, want %d", want.Slot, it.Template, want.Template)
			}
			if it.Amount < want.Count {
				return 0, fmt.Errorf("slot %d has %d, cannot delete %d", want.Slot, it.Amount, want.Count)
			}
			if isAccountEventSpace2AItem(it.Template) {
				*touched2A = append(*touched2A, it.Template)
			}
			if it.Amount == want.Count {
				b.Items = append(b.Items[:i], b.Items[i+1:]...)
			} else {
				b.Items[i].Amount -= want.Count
			}
			return it.Template, nil
		}
	}
	for i, eq := range b.Equipment {
		if eq.Slot == want.Slot {
			if want.Template != 0 && eq.Template != want.Template {
				return 0, fmt.Errorf("equipment slot %d holds template %d, want %d", want.Slot, eq.Template, want.Template)
			}
			if want.Count != 1 {
				return 0, fmt.Errorf("equipment slot %d delete count must be 1, got %d", want.Slot, want.Count)
			}
			b.Equipment = append(b.Equipment[:i], b.Equipment[i+1:]...)
			return eq.Template, nil
		}
	}
	if acctTpl, ok := inventory.AccountCubeSoulTemplate(want.Slot); ok {
		if want.Template != 0 && want.Template != acctTpl {
			return 0, fmt.Errorf("account material slot %d holds template %d, want %d", want.Slot, acctTpl, want.Template)
		}
		if want.Count == 0 {
			return 0, fmt.Errorf("account material slot %d delete count must be positive", want.Slot)
		}
		avail := int64(currentMats[acctTpl]) + matDeltas[acctTpl]
		if avail < int64(want.Count) {
			return 0, fmt.Errorf("account material slot %d has %d, cannot delete %d", want.Slot, avail, want.Count)
		}
		matDeltas[acctTpl] -= int64(want.Count)
		return acctTpl, nil
	}
	return 0, fmt.Errorf("slot %d is empty in space 0", want.Slot)
}

func deleteInventoryItemsDetailed(
	ctx context.Context,
	store *storage.Store,
	account int64,
	role storage.Character,
	rawFrame []byte,
	plaintext []byte,
) (storage.Character, []outboundPacket, byte, uint16, []protocol.DeleteItemEntry, bool, error) {
	req, err := protocol.DecodeDeleteItems(plaintext)
	if err != nil {
		return role, nil, 0, 0x11, nil, false, err
	}
	if req.Space != 0 && req.Space != 1 && req.Space != protocol.CreatureSpace && req.Space != protocol.InsigniaSpace && req.Space != protocol.TalismanSpace {
		return role, nil, req.Space, 0x11, nil, false, fmt.Errorf("unsupported delete inventory space %d", req.Space)
	}

	deleted := make([]protocol.DeletedItem, 0, len(req.Items))
	resolvedItems := make([]protocol.DeleteItemEntry, 0, len(req.Items))
	key := fmt.Sprintf("delete18/%d/%x", role.ID, sha256.Sum256(rawFrame))
	now := time.Now().Unix()
	var touched2A []uint32

	saved, _, applied, err := store.CommitCharacterEventWithMaterialDeltas(ctx, account, role.ID, role.ConfigVersion, key, "US224-item-delete-v1", func(current storage.Character, currentMats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		touched2A = touched2A[:0]
		resolvedItems = resolvedItems[:0]
		b, e := inventory.ReadBag(current.State)
		if e != nil {
			return nil, nil, nil, e
		}
		lockedSlots := make(map[uint16]bool)
		for _, lk := range b.LockedItemEntries(now) {
			if lk.Space == req.Space {
				lockedSlots[lk.Slot] = true
			}
		}

		matDeltas := map[uint32]int64{}
		batch := make([]protocol.DeletedItem, 0, len(req.Items))
		for _, want := range req.Items {
			if lockedSlots[want.Slot] {
				return nil, nil, nil, fmt.Errorf("%w: slot %d", errDeleteItemLocked, want.Slot)
			}
			resolvedTpl := want.Template
			switch req.Space {
			case 0:
				tpl, derr := applyDeleteSpace0Item(&b, want, currentMats, matDeltas, &touched2A)
				if derr != nil {
					return nil, nil, nil, derr
				}
				resolvedTpl = tpl
			case 1:
				removed := false
				for i, av := range b.Avatars {
					if av.Slot == want.Slot {
						if want.Template != 0 && av.Template != want.Template {
							return nil, nil, nil, fmt.Errorf("avatar slot %d holds template %d, want %d", want.Slot, av.Template, want.Template)
						}
						b.Avatars = append(b.Avatars[:i], b.Avatars[i+1:]...)
						removed = true
						break
					}
				}
				if !removed {
					return nil, nil, nil, fmt.Errorf("avatar slot %d is empty", want.Slot)
				}
			case protocol.CreatureSpace:
				removed := false
				for i, cr := range b.Creatures {
					if cr.Slot == want.Slot {
						if want.Template != 0 && cr.Template != want.Template {
							return nil, nil, nil, fmt.Errorf("creature slot %d holds template %d, want %d", want.Slot, cr.Template, want.Template)
						}
						b.Creatures = append(b.Creatures[:i], b.Creatures[i+1:]...)
						removed = true
						break
					}
				}
				if !removed {
					for i, ca := range b.CreatureArtifacts {
						if ca.Slot == want.Slot {
							if want.Template != 0 && ca.Template != want.Template {
								return nil, nil, nil, fmt.Errorf("creature artifact slot %d holds template %d, want %d", want.Slot, ca.Template, want.Template)
							}
							b.CreatureArtifacts = append(b.CreatureArtifacts[:i], b.CreatureArtifacts[i+1:]...)
							removed = true
							break
						}
					}
				}
				if !removed {
					for i, ci := range b.CreatureItems {
						if ci.Slot == want.Slot {
							if want.Template != 0 && ci.Template != want.Template {
								return nil, nil, nil, fmt.Errorf("creature item slot %d holds template %d, want %d", want.Slot, ci.Template, want.Template)
							}
							if ci.Amount < want.Count {
								return nil, nil, nil, fmt.Errorf("creature item slot %d has %d, cannot delete %d", want.Slot, ci.Amount, want.Count)
							}
							if ci.Amount == want.Count {
								b.CreatureItems = append(b.CreatureItems[:i], b.CreatureItems[i+1:]...)
							} else {
								b.CreatureItems[i].Amount -= want.Count
							}
							removed = true
							break
						}
					}
				}
				if !removed {
					return nil, nil, nil, fmt.Errorf("creature space slot %d is empty", want.Slot)
				}
			case protocol.InsigniaSpace:
				removed := false
				for i, ins := range b.Insignias {
					if ins.Slot == want.Slot {
						if want.Template != 0 && ins.Template != want.Template {
							return nil, nil, nil, fmt.Errorf("insignia slot %d holds template %d, want %d", want.Slot, ins.Template, want.Template)
						}
						b.Insignias = append(b.Insignias[:i], b.Insignias[i+1:]...)
						removed = true
						break
					}
				}
				if !removed {
					for i, gm := range b.Gems {
						if gm.Slot == want.Slot {
							if want.Template != 0 && gm.Template != want.Template {
								return nil, nil, nil, fmt.Errorf("gem slot %d holds template %d, want %d", want.Slot, gm.Template, want.Template)
							}
							if gm.Amount < want.Count {
								return nil, nil, nil, fmt.Errorf("gem slot %d has %d, cannot delete %d", want.Slot, gm.Amount, want.Count)
							}
							if gm.Amount == want.Count {
								b.Gems = append(b.Gems[:i], b.Gems[i+1:]...)
							} else {
								b.Gems[i].Amount -= want.Count
							}
							removed = true
							break
						}
					}
				}
				if !removed {
					return nil, nil, nil, fmt.Errorf("insignia/gem slot %d is empty", want.Slot)
				}
			case protocol.TalismanSpace:
				removed := false
				for i, tl := range b.Talismans {
					if tl.Slot == want.Slot {
						if want.Template != 0 && tl.Template != want.Template {
							return nil, nil, nil, fmt.Errorf("talisman slot %d holds template %d, want %d", want.Slot, tl.Template, want.Template)
						}
						b.Talismans = append(b.Talismans[:i], b.Talismans[i+1:]...)
						removed = true
						break
					}
				}
				if !removed {
					for i, rn := range b.Runes {
						if rn.Slot == want.Slot {
							if want.Template != 0 && rn.Template != want.Template {
								return nil, nil, nil, fmt.Errorf("rune slot %d holds template %d, want %d", want.Slot, rn.Template, want.Template)
							}
							if rn.Amount < want.Count {
								return nil, nil, nil, fmt.Errorf("rune slot %d has %d, cannot delete %d", want.Slot, rn.Amount, want.Count)
							}
							if rn.Amount > want.Count {
								b.Runes[i].Amount -= want.Count
							} else {
								b.Runes = append(b.Runes[:i], b.Runes[i+1:]...)
							}
							removed = true
							break
						}
					}
				}
				if !removed {
					return nil, nil, nil, fmt.Errorf("talisman/rune slot %d is empty", want.Slot)
				}
			}
			entry := want
			entry.Template = resolvedTpl
			resolvedItems = append(resolvedItems, entry)
			batch = append(batch, protocol.DeletedItem{
				Slot:       want.Slot,
				Count:      want.Count,
				DeleteType: want.DeleteType,
			})
		}
		if req.Space == 1 {
			b.PruneMissingCloneAppearances()
		}

		state, e := inventory.SaveBag(current.State, b)
		if e != nil {
			return nil, nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{"space": req.Space, "items": batch})
		return state, receipt, matDeltas, e
	})
	if err != nil {
		code := uint16(0x11)
		if errors.Is(err, errDeleteItemLocked) {
			code = 0x13
		}
		return role, nil, req.Space, code, nil, false, err
	}

	for _, want := range req.Items {
		deleted = append(deleted, protocol.DeletedItem{
			Slot:       want.Slot,
			Count:      want.Count,
			DeleteType: want.DeleteType,
		})
	}

	bag, err := inventory.ReadBag(saved.State)
	if err != nil {
		return saved, nil, req.Space, 0x11, nil, applied, err
	}
	var invRestore []byte
	switch req.Space {
	case 0:
		invRestore, err = space0RestorePayload(store, account, bag)
	case 1:
		invRestore, err = protocol.US224AvatarRestoreWithEmblems(bag.AvatarCapacity(), bag.AvatarRows(), bag.AvatarEmblemMap())
	case protocol.CreatureSpace:
		invRestore, err = protocol.US224CreatureRestore(bag.CreatureRows())
	case protocol.InsigniaSpace:
		invRestore, err = protocol.US224InsigniaRestore(bag.InsigniaRows())
	case protocol.TalismanSpace:
		invRestore, err = protocol.US224TalismanRestore(bag.TalismanRows())
	}
	if err != nil {
		return saved, nil, req.Space, 0x11, nil, applied, err
	}

	saved.WireID = role.WireID
	plan := []outboundPacket{
		{"delete_items_ack", 1, protocol.CmdDeleteItem, protocol.DeleteItemsSuccess(req.Space, deleted)},
	}
	if req.Space == protocol.CreatureSpace {
		if entries := bag.CreatureInfoEntries(); len(entries) > 0 {
			plan = append(plan, outboundPacket{"delete_creature_info_restored", 0, protocol.NotiCreatureInfo, protocol.CreatureInfoList(entries)})
		}
	}
	plan = append(plan, outboundPacket{"delete_inventory_restored", 0, 13, invRestore})
	if locks := bag.LockedItemEntries(now); len(locks) > 0 {
		if lockBody, lockErr := protocol.ItemLockListNoti(locks); lockErr == nil {
			plan = append(plan, outboundPacket{"item_locks_restored", 0, protocol.NotiItemLockList, lockBody})
		}
	}
	if req.Space == 0 {
		prevBag, _ := inventory.ReadBag(role.State)
		touched := append(touched2A, space2ADeltaTemplates(prevBag, bag)...)
		var acctSpace2A map[uint32]uint32
		if store != nil && account != 0 {
			acctSpace2A, _ = store.AccountSpace2A(account)
		}
		if djUpd, djErr := danjiSpaceUpdatePayloadForWithAccount(bag, acctSpace2A, touched...); djErr == nil {
			plan = append(plan, outboundPacket{"delete_space2a_updated", 0, 14, djUpd})
		}
	}
	return saved, plan, req.Space, 0, resolvedItems, applied, nil
}

func wornCloneAppearanceChanged(prevState, nextState json.RawMessage) bool {
	prevBag, err := inventory.ReadBag(prevState)
	if err != nil {
		return false
	}
	nextBag, err := inventory.ReadBag(nextState)
	if err != nil {
		return false
	}
	prevClones := make(map[uint16]uint32, len(prevBag.WornAvatars))
	for _, av := range prevBag.WornAvatars {
		if av.CloneTemplate != 0 {
			prevClones[av.Slot] = av.CloneTemplate
		}
	}
	nextClones := make(map[uint16]uint32, len(nextBag.WornAvatars))
	for _, av := range nextBag.WornAvatars {
		if av.CloneTemplate != 0 {
			nextClones[av.Slot] = av.CloneTemplate
		}
	}
	if len(prevClones) != len(nextClones) {
		return true
	}
	for slot, tmpl := range prevClones {
		if nextClones[slot] != tmpl {
			return true
		}
	}
	return false
}
