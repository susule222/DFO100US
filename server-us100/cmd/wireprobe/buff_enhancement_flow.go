package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"sort"
	"sync/atomic"
	"time"
)

var buffEnhSyncSeq atomic.Uint64

func isSupportedBuffSwitchSpace(space byte) bool {
	switch space {
	case 0, 1, 2, 3, 7, 0x0c, 0x2d:
		return true
	default:
		return false
	}
}

func resolveBuffEnhancementItem(
	ctx context.Context,
	vaults *inventory.VaultService,
	role storage.Character,
	space byte,
	slot uint16,
) (template uint32, record [protocol.CurrentItemRecordSize]byte, isAvatar bool, emblems protocol.AvatarEmblemSockets, ok bool) {
	if !isSupportedBuffSwitchSpace(space) {
		return 0, record, false, emblems, false
	}
	if protocol.IsVaultSpace(space) {
		if vaults == nil {
			return 0, record, false, emblems, false
		}
		it, found, err := vaults.VaultItemAt(ctx, role, space, slot)
		if err != nil || !found {
			return 0, record, false, emblems, false
		}
		rec, av, em := inventory.VaultItemWireRecord(it)
		return it.Template, rec, av, em, true
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		return 0, record, false, emblems, false
	}
	return inventory.BagBuffItemRecord(bag, space, slot)
}

func (w *worldSession) resolveBuffEnhancementItem(
	ctx context.Context,
	role storage.Character,
	space byte,
	slot uint16,
) (uint32, [protocol.CurrentItemRecordSize]byte, bool, protocol.AvatarEmblemSockets, bool) {
	var vaults *inventory.VaultService
	if w != nil {
		vaults = w.vaults
	}
	return resolveBuffEnhancementItem(ctx, vaults, role, space, slot)
}

func buildBuffEnhancementSwitchingBlock(
	ctx context.Context,
	vaults *inventory.VaultService,
	role storage.Character,
) (uint16, []protocol.BuffEnhancementWireItem, []byte) {
	st, err := inventory.ReadBuffEnhancement(role.State)
	if err != nil {
		return 0, nil, protocol.BuffEnhancementSwitchingBlock(0, nil)
	}
	items := make([]protocol.BuffEnhancementWireItem, 0, len(st.Slots))
	for _, s := range st.Slots {
		tpl, rec, isAv, em, ok := resolveBuffEnhancementItem(ctx, vaults, role, s.InvSpace, s.InvSlot)
		if !ok {
			continue
		}
		if s.Template != 0 && tpl != s.Template {
			continue
		}
		items = append(items, protocol.BuffEnhancementWireItem{
			SwitchSlot:    s.SwitchSlot,
			InvSpace:      s.InvSpace,
			InvSlot:       s.InvSlot,
			Record:        rec,
			IsAvatar:      isAv,
			EmblemSockets: em,
		})
	}
	return st.SkillID, items, protocol.BuffEnhancementSwitchingBlock(st.SkillID, items)
}

func (w *worldSession) buildBuffEnhancementSwitchingBlock(ctx context.Context, role storage.Character, vaults *inventory.VaultService) []byte {
	_, _, blk := buildBuffEnhancementSwitchingBlock(ctx, vaults, role)
	return blk
}

// buffEnhancementRestoreOnEntry prunes any stale registered slots whose backing
// item no longer exists (or whose template changed) and builds NOTI 1361 (0x551).
func buffEnhancementRestoreOnEntry(
	ctx context.Context,
	store *storage.Store,
	vaults *inventory.VaultService,
	role storage.Character,
) (storage.Character, []byte) {
	st, err := inventory.ReadBuffEnhancement(role.State)
	if err != nil {
		return role, protocol.BuffEnhancementRestoreNoti(0, nil)
	}
	pruned, deltas, changed := inventory.PruneBuffEnhancement(st, func(space byte, slot uint16, template uint32) bool {
		tpl, _, _, _, ok := resolveBuffEnhancementItem(ctx, vaults, role, space, slot)
		if !ok {
			return false
		}
		return template == 0 || tpl == template
	})
	if changed && store != nil {
		key := fmt.Sprintf("buff_enh_entry_prune/%d/%d/%d", role.ID, time.Now().UnixNano(), buffEnhSyncSeq.Add(1))
		if saved, _, cerr := store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "us100-buff-enh-prune-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			curSt, rerr := inventory.ReadBuffEnhancement(current.State)
			if rerr != nil {
				return nil, nil, rerr
			}
			nextSt, _, _ := inventory.PruneBuffEnhancement(curSt, func(space byte, slot uint16, template uint32) bool {
				tpl, _, _, _, ok := resolveBuffEnhancementItem(ctx, vaults, current, space, slot)
				if !ok {
					return false
				}
				return template == 0 || tpl == template
			})
			nextState, serr := inventory.SaveBuffEnhancement(current.State, nextSt)
			if serr != nil {
				return nil, nil, serr
			}
			return nextState, json.RawMessage(`{"ok":true}`), nil
		}); cerr == nil {
			saved.WireID = role.WireID
			role = saved
			st = pruned
		}
	}
	_ = deltas
	restoreDeltas := make([]protocol.BuffEnhancementSlotDelta, 0, len(st.Slots))
	for _, s := range st.Slots {
		restoreDeltas = append(restoreDeltas, protocol.BuffEnhancementSlotDelta{
			Action:     1,
			SwitchSlot: s.SwitchSlot,
			InvSpace:   s.InvSpace,
			InvSlot:    s.InvSlot,
		})
	}
	return role, protocol.BuffEnhancementRestoreNoti(st.SkillID, restoreDeltas)
}

// handleBuffEnhancementRegister handles CMD 1421 (0x58d).
func (w *worldSession) handleBuffEnhancementRegister(ctx context.Context, rawFrame, plaintext []byte) ([]outboundPacket, error) {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("world session not ready for buff enhancement register")
	}
	req, err := protocol.DecodeBuffEnhancementRegister(plaintext)
	if err != nil {
		return nil, err
	}
	var resolvedTemplate uint32
	isItemBind := req.SwitchSlot < protocol.BuffSwitchSlotNone &&
		req.InvSpace != protocol.BuffSwitchSpaceNone &&
		req.InvSlot != protocol.BuffSwitchInvSlotNone
	if isItemBind {
		if !isSupportedBuffSwitchSpace(req.InvSpace) {
			return []outboundPacket{
				{"buff_enhancement_register_refused", 1, protocol.CmdBuffEnhancementRegister, protocol.BuffEnhancementRegisterRefused(1)},
			}, nil
		}
		tpl, _, _, _, ok := w.resolveBuffEnhancementItem(ctx, w.role, req.InvSpace, req.InvSlot)
		if !ok {
			return []outboundPacket{
				{"buff_enhancement_register_refused", 1, protocol.CmdBuffEnhancementRegister, protocol.BuffEnhancementRegisterRefused(1)},
			}, nil
		}
		resolvedTemplate = tpl
	}
	eventKey := fmt.Sprintf("buff_enh/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
	saved, _, cerr := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-buff-enh-register-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		st, rerr := inventory.ReadBuffEnhancement(current.State)
		if rerr != nil {
			return nil, nil, rerr
		}
		next, _ := inventory.ApplyBuffEnhancementRegister(st, req, resolvedTemplate)
		nextState, serr := inventory.SaveBuffEnhancement(current.State, next)
		if serr != nil {
			return nil, nil, serr
		}
		receipt, merr := json.Marshal(map[string]any{
			"skill_id":    next.SkillID,
			"switch_slot": req.SwitchSlot,
			"inv_space":   req.InvSpace,
			"inv_slot":    req.InvSlot,
			"template":    resolvedTemplate,
		})
		return nextState, receipt, merr
	})
	if cerr != nil {
		return nil, cerr
	}
	saved.WireID = w.role.WireID
	w.role = saved
	return []outboundPacket{
		{"buff_enhancement_register_ack", 1, protocol.CmdBuffEnhancementRegister, protocol.BuffEnhancementRegisterSuccess()},
	}, nil
}

// handleBuffEnhancementInspect handles CMD 1492 (0x5d4).
func (w *worldSession) handleBuffEnhancementInspect(ctx context.Context, plaintext []byte) ([]outboundPacket, error) {
	if w == nil {
		return nil, fmt.Errorf("world session not ready for buff enhancement inspect")
	}
	targetActorID, err := protocol.DecodeBuffEnhancementInspect(plaintext)
	if err != nil {
		return nil, err
	}
	var target *worldSession
	if targetActorID == w.role.WireID {
		target = w
	} else if w.hub != nil {
		target = w.hub.FindSessionByActor(targetActorID)
	}
	if target == nil || target.role.ID == 0 {
		return []outboundPacket{
			{"buff_enhancement_inspect_ack", 1, protocol.CmdBuffEnhancementInspect, protocol.BuffEnhancementInspectSuccess(targetActorID, 0, nil)},
		}, nil
	}
	skillID, items, _ := buildBuffEnhancementSwitchingBlock(ctx, target.vaults, target.role)
	return []outboundPacket{
		{"buff_enhancement_inspect_ack", 1, protocol.CmdBuffEnhancementInspect, protocol.BuffEnhancementInspectSuccess(targetActorID, skillID, items)},
	}, nil
}

func (w *worldSession) persistBuffEnhancement(ctx context.Context, model string, next inventory.BuffEnhancementState) bool {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return false
	}
	key := fmt.Sprintf("%s/%d/%d/%d", model, w.role.ID, time.Now().UnixNano(), buffEnhSyncSeq.Add(1))
	saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		nextState, serr := inventory.SaveBuffEnhancement(current.State, next)
		if serr != nil {
			return nil, nil, serr
		}
		return nextState, json.RawMessage(`{"ok":true}`), nil
	})
	if err != nil || !applied {
		return false
	}
	saved.WireID = w.role.WireID
	w.role = saved
	return true
}

// syncBuffEnhancementAfterMove remaps registered Buff Enhancement slots affected
// by a CMD 19 move/swap/vault transfer and returns NOTI 1360 if any moved.
func (w *worldSession) syncBuffEnhancementAfterMove(ctx context.Context, srcSpace byte, srcSlot uint16, dstSpace byte, dstSlot uint16) []outboundPacket {
	if w == nil || w.role.ID == 0 {
		return nil
	}
	st, err := inventory.ReadBuffEnhancement(w.role.State)
	if err != nil || len(st.Slots) == 0 {
		return nil
	}
	next, deltas, changed := inventory.ApplyBuffEnhancementMove(st, srcSpace, srcSlot, dstSpace, dstSlot)
	if !changed {
		return nil
	}
	if !w.persistBuffEnhancement(ctx, "buff_enh_move", next) {
		return nil
	}
	return []outboundPacket{
		{"buff_enhancement_move_sync", 0, protocol.NotiBuffEnhancementUpdate, protocol.BuffEnhancementUpdateNoti(deltas)},
	}
}

type buffItemFingerprint struct {
	Template uint32
	Body     [0xb1 - 2]byte
	Emblems  protocol.AvatarEmblemSockets
}

func makeBuffItemFingerprint(tpl uint32, rec [protocol.CurrentItemRecordSize]byte, em protocol.AvatarEmblemSockets) buffItemFingerprint {
	var fp buffItemFingerprint
	fp.Template = tpl
	copy(fp.Body[:], rec[2:0xb1])
	fp.Emblems = em
	return fp
}

func collectSpaceFingerprints(
	space byte,
	bagState json.RawMessage,
	vaultItems []inventory.VaultItem,
) map[uint16]buffItemFingerprint {
	out := map[uint16]buffItemFingerprint{}
	if protocol.IsVaultSpace(space) {
		for _, it := range vaultItems {
			if it.Template == 0 || it.Template == 0xffffffff {
				continue
			}
			rec, _, em := inventory.VaultItemWireRecord(it)
			out[it.Slot] = makeBuffItemFingerprint(it.Template, rec, em)
		}
		return out
	}
	bag, err := inventory.ReadBag(bagState)
	if err != nil {
		return out
	}
	switch space {
	case 0:
		for _, it := range bag.Equipment {
			if it.Template != 0 && it.Template != 0xffffffff {
				out[it.Slot] = makeBuffItemFingerprint(it.Template, inventory.EquipmentRow(it), protocol.AvatarEmblemSockets{})
			}
		}
	case 1:
		for _, it := range bag.Avatars {
			if it.Template != 0 && it.Template != 0xffffffff {
				out[it.Slot] = makeBuffItemFingerprint(it.Template, inventory.EquipmentRow(it), it.AvatarEmblems())
			}
		}
	case 7:
		for _, it := range bag.Creatures {
			if it.Template != 0 && it.Template != 0xffffffff {
				out[it.Slot] = makeBuffItemFingerprint(it.Template, inventory.EquipmentRow(it), protocol.AvatarEmblemSockets{})
			}
		}
	}
	return out
}

// syncBuffEnhancementAfterSort computes oldSlot -> newSlot remapping inside
// space after CMD 20 sort, prunes any unresolved slot, persists, and emits NOTI 1360.
func (w *worldSession) syncBuffEnhancementAfterSort(
	ctx context.Context,
	prevState json.RawMessage,
	prevVaultItems []inventory.VaultItem,
	space byte,
) []outboundPacket {
	if w == nil || w.role.ID == 0 || !isSupportedBuffSwitchSpace(space) {
		return nil
	}
	st, err := inventory.ReadBuffEnhancement(w.role.State)
	if err != nil || len(st.Slots) == 0 {
		return nil
	}
	hasSpaceSlot := false
	for _, s := range st.Slots {
		if s.InvSpace == space {
			hasSpaceSlot = true
			break
		}
	}
	if !hasSpaceSlot {
		return nil
	}

	var afterVaultItems []inventory.VaultItem
	if protocol.IsVaultSpace(space) && w.vaults != nil {
		afterVaultItems, _ = w.vaults.VaultItemsInSpace(ctx, w.role, space)
	}
	beforeFP := collectSpaceFingerprints(space, prevState, prevVaultItems)
	afterFP := collectSpaceFingerprints(space, w.role.State, afterVaultItems)
	afterSlots := make([]uint16, 0, len(afterFP))
	for sl := range afterFP {
		afterSlots = append(afterSlots, sl)
	}
	sort.Slice(afterSlots, func(i, j int) bool { return afterSlots[i] < afterSlots[j] })

	usedNew := map[uint16]bool{}
	remap := map[uint16]uint16{}
	for _, s := range st.Slots {
		if s.InvSpace != space {
			continue
		}
		oldFP, ok := beforeFP[s.InvSlot]
		if !ok {
			continue
		}
		// Exact fingerprint match first (keeps same slot if unchanged).
		if curFP, same := afterFP[s.InvSlot]; same && !usedNew[s.InvSlot] && curFP == oldFP {
			usedNew[s.InvSlot] = true
			remap[s.InvSlot] = s.InvSlot
			continue
		}
		matched := false
		for _, newSlot := range afterSlots {
			if usedNew[newSlot] {
				continue
			}
			if afterFP[newSlot] == oldFP {
				usedNew[newSlot] = true
				remap[s.InvSlot] = newSlot
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		// Fallback: first unmatched item with matching template.
		for _, newSlot := range afterSlots {
			if usedNew[newSlot] {
				continue
			}
			if afterFP[newSlot].Template == oldFP.Template {
				usedNew[newSlot] = true
				remap[s.InvSlot] = newSlot
				break
			}
		}
	}

	next, deltas, remapChanged := inventory.ApplyBuffEnhancementSlotRemap(st, space, remap)
	pruned, pruneDeltas, pruneChanged := inventory.PruneBuffEnhancement(next, func(sp byte, sl uint16, tpl uint32) bool {
		gotTpl, _, _, _, ok := w.resolveBuffEnhancementItem(ctx, w.role, sp, sl)
		if !ok {
			return false
		}
		return tpl == 0 || gotTpl == tpl
	})
	if !remapChanged && !pruneChanged {
		return nil
	}
	if pruneChanged {
		next = pruned
		deltas = append(deltas, pruneDeltas...)
	}
	if !w.persistBuffEnhancement(ctx, "buff_enh_sort", next) {
		return nil
	}
	return []outboundPacket{
		{"buff_enhancement_sort_sync", 0, protocol.NotiBuffEnhancementUpdate, protocol.BuffEnhancementUpdateNoti(deltas)},
	}
}

// pruneBuffEnhancementAndNotify drops any registered Buff Enhancement slot whose
// backing item no longer exists (after delete, sell, or disassemble) and emits NOTI 1360.
func (w *worldSession) pruneBuffEnhancementAndNotify(ctx context.Context) []outboundPacket {
	if w == nil || w.role.ID == 0 {
		return nil
	}
	st, err := inventory.ReadBuffEnhancement(w.role.State)
	if err != nil || len(st.Slots) == 0 {
		return nil
	}
	next, deltas, changed := inventory.PruneBuffEnhancement(st, func(space byte, slot uint16, template uint32) bool {
		gotTpl, _, _, _, ok := w.resolveBuffEnhancementItem(ctx, w.role, space, slot)
		if !ok {
			return false
		}
		return template == 0 || gotTpl == template
	})
	if !changed {
		return nil
	}
	if !w.persistBuffEnhancement(ctx, "buff_enh_prune", next) {
		return nil
	}
	return []outboundPacket{
		{"buff_enhancement_prune_sync", 0, protocol.NotiBuffEnhancementUpdate, protocol.BuffEnhancementUpdateNoti(deltas)},
	}
}
