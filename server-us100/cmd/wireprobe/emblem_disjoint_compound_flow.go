package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

const emblemMaxStack uint32 = 1000

// emblemCryptoRoll returns a uniform integer in [0, n) using crypto/rand.
func emblemCryptoRoll(n int) (int, error) {
	if n <= 1 {
		return 0, nil
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0, err
	}
	return int(v.Int64()), nil
}

func rollWeightedGrade(rollFn func(int) (int, error), w1, w2, w3, w4 int) (byte, error) {
	total := w1 + w2 + w3 + w4
	if total <= 0 {
		return 2, nil
	}
	r, err := rollFn(total)
	if err != nil {
		return 0, err
	}
	switch {
	case r < w1:
		return 1, nil
	case r < w1+w2:
		return 2, nil
	case r < w1+w2+w3:
		return 3, nil
	default:
		return 4, nil
	}
}

func rollEmblemFromPool(rollFn func(int) (int, error), grade byte) (uint32, error) {
	pool := inventory.EmblemPool(grade)
	if len(pool) == 0 {
		return 0, fmt.Errorf("emblem pool for grade %d is empty", grade)
	}
	idx, err := rollFn(len(pool))
	if err != nil {
		return 0, err
	}
	if idx < 0 || idx >= len(pool) {
		idx = 0
	}
	return pool[idx], nil
}

// addEmblemToBag places count units of template into the Emblem tab (Space 0
// slots 289..360), stacking onto an existing entry with room up to emblemMaxStack
// or allocating the lowest free slot.
func addEmblemToBag(bag *inventory.Bag, template, count uint32) (uint16, error) {
	if template == 0 || count == 0 {
		return 0, fmt.Errorf("invalid emblem grant %d x%d", template, count)
	}
	for i := range bag.Items {
		it := &bag.Items[i]
		if it.Slot >= inventory.EmblemSlotStart && it.Slot <= inventory.EmblemSlotEnd &&
			it.Template == template && it.Amount+count <= emblemMaxStack {
			it.Amount += count
			return it.Slot, nil
		}
	}
	occupied := make(map[uint16]bool, len(bag.Items)+len(bag.Equipment))
	for _, it := range bag.Items {
		occupied[it.Slot] = true
	}
	for _, eq := range bag.Equipment {
		occupied[eq.Slot] = true
	}
	for slot := inventory.EmblemSlotStart; slot <= inventory.EmblemSlotEnd; slot++ {
		if !occupied[slot] {
			bag.Items = append(bag.Items, inventory.BagItem{
				Slot:     slot,
				Template: template,
				Amount:   count,
			})
			return slot, nil
		}
	}
	return 0, fmt.Errorf("emblem inventory is full")
}

func avatarHasSocketedEmblem(av inventory.BagEquipment) bool {
	if av.EmblemSockets == nil {
		return false
	}
	for _, s := range *av.EmblemSockets {
		if s.Emblem != 0 {
			return true
		}
	}
	return false
}

func disjointAvatarRollWeights(isRare, hasEmblems bool) (yield int, w1, w2, w3, w4 int) {
	if isRare {
		if hasEmblems {
			return 3, 0, 35, 40, 25
		}
		return 3, 0, 55, 30, 15
	}
	if hasEmblems {
		return 2, 0, 65, 30, 5
	}
	return 2, 0, 85, 15, 0
}

func compoundEmblemRollWeights(inputGrade byte, inputCount int) (w1, w2, w3, w4 int) {
	extra := inputCount - 2
	if extra < 0 {
		extra = 0
	}
	if extra > 3 {
		extra = 3
	}
	switch inputGrade {
	case 1:
		up := 10 + extra*5 // 10% -> 25%
		return 100 - up, up, 0, 0
	case 2:
		g4 := 10 + extra*3 // 10% -> 19%
		g3 := 45 + extra*5 // 45% -> 60%
		g2 := 100 - g3 - g4
		return 0, g2, g3, g4
	case 3:
		g4 := 15 + extra*5 // 15% -> 30%
		return 0, 0, 100 - g4, g4
	default:
		return 0, 0, 0, 100
	}
}

type disjointAvatarReceipt struct {
	AvatarSlot uint16                          `json:"avatar_slot"`
	Rewards    []protocol.DisjointAvatarReward `json:"rewards"`
}

// handleDisjointAvatar answers US v2.24 CMD 202 (0xca, ENUM_CMDPACKET_DISJOINT_AVATAR).
// Packet order is critical: ACK 202 MUST precede NOTI 14 Space 1 and NOTI 14 Space 0
// because ACK 202 (0x1434a52d7) looks up avatarSlot in Space 1 before deleting it.
func (w *worldSession) handleDisjointAvatar(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	return w.handleDisjointAvatarWithRoll(p, rawFrame, emblemCryptoRoll)
}

func (w *worldSession) handleDisjointAvatarWithRoll(p, rawFrame []byte, rollFn func(int) (int, error)) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeDisjointAvatar(p)
	if err != nil {
		return nil, 0x11, err
	}
	store := w.emblemStore()
	if store == nil || w == nil || w.role.ID == 0 {
		return nil, 0x11, fmt.Errorf("disjoint avatar storage unavailable")
	}
	if rollFn == nil {
		rollFn = emblemCryptoRoll
	}

	var catalogRarity int32
	if w.characters != nil && w.characters.Equipment != nil {
		if _, rar, ok := w.characters.Equipment.Meta(req.Template); ok {
			catalogRarity = rar
		}
	}

	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("disjoint-avatar:%d:%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var rec disjointAvatarReceipt
	saved, applied, err := store.CommitCharacterEvent(
		ctx,
		w.account,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"US224-disjoint-avatar-v1",
		func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, err := inventory.ReadBag(cur.State)
			if err != nil {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: err.Error()}
			}
			avIdx := -1
			for i := range bag.Avatars {
				if bag.Avatars[i].Slot == req.Slot {
					avIdx = i
					break
				}
			}
			if avIdx < 0 {
				return nil, nil, emblemFlowRefusal{code: 0x16, reason: fmt.Sprintf("avatar missing at slot %d", req.Slot)}
			}
			av := bag.Avatars[avIdx]
			if av.Template != req.Template {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("avatar template mismatch at slot %d", req.Slot)}
			}
			if av.ItemLock != 0 {
				return nil, nil, emblemFlowRefusal{code: 0xd6, reason: "locked avatar cannot be disassembled"}
			}

			isRare := inventory.IsRareAvatarForDisjoint(av.Template, catalogRarity)
			yield, w1, w2, w3, w4 := disjointAvatarRollWeights(isRare, avatarHasSocketedEmblem(av))

			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			type rewardKey struct {
				slot uint16
				tpl  uint32
			}
			merged := make(map[rewardKey]int, yield)
			rewards := make([]protocol.DisjointAvatarReward, 0, yield)
			for i := 0; i < yield; i++ {
				grade, err := rollWeightedGrade(rollFn, w1, w2, w3, w4)
				if err != nil {
					return nil, nil, emblemFlowRefusal{code: 0x13, reason: err.Error()}
				}
				tpl, err := rollEmblemFromPool(rollFn, grade)
				if err != nil {
					return nil, nil, emblemFlowRefusal{code: 0x13, reason: err.Error()}
				}
				destSlot, err := addEmblemToBag(&bag, tpl, 1)
				if err != nil {
					return nil, nil, emblemFlowRefusal{code: 0x04, reason: err.Error()}
				}
				k := rewardKey{slot: destSlot, tpl: tpl}
				if idx, ok := merged[k]; ok {
					rewards[idx].Count++
				} else {
					merged[k] = len(rewards)
					rewards = append(rewards, protocol.DisjointAvatarReward{Slot: destSlot, Template: tpl, Count: 1})
				}
			}

			bag.Avatars = append([]inventory.BagEquipment(nil), bag.Avatars...)
			bag.Avatars = append(bag.Avatars[:avIdx], bag.Avatars[avIdx+1:]...)

			nextState, err := inventory.SaveBag(cur.State, bag)
			if err != nil {
				return nil, nil, err
			}
			rec = disjointAvatarReceipt{
				AvatarSlot: req.Slot,
				Rewards:    rewards,
			}
			outcome, err := json.Marshal(rec)
			return nextState, outcome, err
		},
	)
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, err
		}
		return nil, 0x11, err
	}
	if !applied {
		if prior, rerr := store.CharacterEventReceipt(ctx, w.account, w.role.ID, eventKey); rerr == nil && len(prior) > 0 {
			_ = json.Unmarshal(prior, &rec)
		}
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x11, err
	}
	avUpd, err := protocol.US224InventorySpaceUpdate(1, [][protocol.CurrentItemRecordSize]byte{protocol.EmptySlotItem(req.Slot)})
	if err != nil {
		return nil, 0x11, err
	}
	seenSlots := make(map[uint16]bool, len(rec.Rewards))
	slots := make([]uint16, 0, len(rec.Rewards))
	for _, r := range rec.Rewards {
		if !seenSlots[r.Slot] {
			seenSlots[r.Slot] = true
			slots = append(slots, r.Slot)
		}
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(slots))
	for _, s := range slots {
		rows = append(rows, space0RowFromBag(bagAfter, s))
	}
	invUpd, err := protocol.US224InventorySpaceUpdate(0, rows)
	if err != nil {
		return nil, 0x11, err
	}

	plan := []outboundPacket{
		{"disjoint_avatar_ack", 1, protocol.CmdDisjointAvatar, protocol.DisjointAvatarSuccess(req.Slot, rec.Rewards)},
		{"disjoint_avatar_space1_updated", 0, 14, avUpd},
		{"disjoint_avatar_emblems_updated", 0, 14, invUpd},
	}
	return plan, 0, nil
}

type compoundEmblemReceipt struct {
	ConsumedSlots  []uint16 `json:"consumed_slots"`
	DestSlot       uint16   `json:"dest_slot"`
	ResultTemplate uint32   `json:"result_template"`
	ResultCount    uint32   `json:"result_count"`
}

// handleCompoundEmblem answers US v2.24 CMD 256 (0x100, ENUM_CMDPACKET_COMPOUND_EMBLEM).
// Packet order is critical: ACK 256 MUST precede NOTI 14 Space 0 because ACK 256
// (0x143f603be) decrements the local input slots and 0x143f5fef0 only displays the result.
func (w *worldSession) handleCompoundEmblem(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	return w.handleCompoundEmblemWithRoll(p, rawFrame, emblemCryptoRoll)
}

func (w *worldSession) handleCompoundEmblemWithRoll(p, rawFrame []byte, rollFn func(int) (int, error)) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeCompoundEmblem(p)
	if err != nil {
		return nil, 0x13, err
	}
	store := w.emblemStore()
	if store == nil || w == nil || w.role.ID == 0 {
		return nil, 0x04, fmt.Errorf("compound emblem storage unavailable")
	}
	if rollFn == nil {
		rollFn = emblemCryptoRoll
	}

	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("compound-emblem:%d:%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var rec compoundEmblemReceipt
	saved, applied, err := store.CommitCharacterEvent(
		ctx,
		w.account,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"US224-compound-emblem-v1",
		func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, err := inventory.ReadBag(cur.State)
			if err != nil {
				return nil, nil, emblemFlowRefusal{code: 0x04, reason: err.Error()}
			}

			type slotNeed struct {
				template uint32
				count    uint32
			}
			needs := make(map[uint16]slotNeed, len(req.Inputs))
			var commonGrade byte
			for i, in := range req.Inputs {
				if in.Slot < inventory.EmblemSlotStart || in.Slot > inventory.EmblemSlotEnd {
					return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("slot %d outside emblem tab", in.Slot)}
				}
				grade := inventory.EmblemGrade(in.Template)
				if grade == 0 {
					return nil, nil, emblemFlowRefusal{code: 0x07, reason: fmt.Sprintf("template %d is not a valid emblem", in.Template)}
				}
				if i == 0 {
					commonGrade = grade
				} else if grade != commonGrade {
					return nil, nil, emblemFlowRefusal{code: 0xd9, reason: "compound emblems must share the same grade"}
				}
				if prev, ok := needs[in.Slot]; ok {
					if prev.template != in.Template {
						return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("conflicting templates in slot %d", in.Slot)}
					}
					prev.count++
					needs[in.Slot] = prev
				} else {
					needs[in.Slot] = slotNeed{template: in.Template, count: 1}
				}
			}

			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			consumedSlots := make([]uint16, 0, len(needs))
			for slot := range needs {
				consumedSlots = append(consumedSlots, slot)
			}
			sort.Slice(consumedSlots, func(i, j int) bool { return consumedSlots[i] < consumedSlots[j] })

			for _, slot := range consumedSlots {
				need := needs[slot]
				idx := -1
				for i := range bag.Items {
					if bag.Items[i].Slot == slot {
						idx = i
						break
					}
				}
				if idx < 0 || bag.Items[idx].Template != need.template || bag.Items[idx].ItemLock != 0 || bag.Items[idx].Amount < need.count {
					return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("emblem missing, locked, or insufficient at slot %d", slot)}
				}
			}

			w1, w2, w3, w4 := compoundEmblemRollWeights(commonGrade, len(req.Inputs))
			outGrade, err := rollWeightedGrade(rollFn, w1, w2, w3, w4)
			if err != nil {
				return nil, nil, emblemFlowRefusal{code: 0x04, reason: err.Error()}
			}
			outTemplate, err := rollEmblemFromPool(rollFn, outGrade)
			if err != nil {
				return nil, nil, emblemFlowRefusal{code: 0x04, reason: err.Error()}
			}

			// Consume input emblems (removing entries that reach 0).
			kept := make([]inventory.BagItem, 0, len(bag.Items))
			for _, it := range bag.Items {
				if need, ok := needs[it.Slot]; ok {
					if it.Amount > need.count {
						it.Amount -= need.count
						kept = append(kept, it)
					}
					continue
				}
				kept = append(kept, it)
			}
			bag.Items = kept

			destSlot, err := addEmblemToBag(&bag, outTemplate, 1)
			if err != nil {
				return nil, nil, emblemFlowRefusal{code: 0x04, reason: err.Error()}
			}

			nextState, err := inventory.SaveBag(cur.State, bag)
			if err != nil {
				return nil, nil, err
			}
			rec = compoundEmblemReceipt{
				ConsumedSlots:  consumedSlots,
				DestSlot:       destSlot,
				ResultTemplate: outTemplate,
				ResultCount:    1,
			}
			outcome, err := json.Marshal(rec)
			return nextState, outcome, err
		},
	)
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, err
		}
		return nil, 0x04, err
	}
	if !applied {
		if prior, rerr := store.CharacterEventReceipt(ctx, w.account, w.role.ID, eventKey); rerr == nil && len(prior) > 0 {
			_ = json.Unmarshal(prior, &rec)
		}
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x04, err
	}
	seenSlots := make(map[uint16]bool, len(rec.ConsumedSlots)+1)
	updateSlots := make([]uint16, 0, len(rec.ConsumedSlots)+1)
	for _, s := range rec.ConsumedSlots {
		if !seenSlots[s] {
			seenSlots[s] = true
			updateSlots = append(updateSlots, s)
		}
	}
	if rec.DestSlot != 0 && !seenSlots[rec.DestSlot] {
		updateSlots = append(updateSlots, rec.DestSlot)
	}
	sort.Slice(updateSlots, func(i, j int) bool { return updateSlots[i] < updateSlots[j] })
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(updateSlots))
	for _, s := range updateSlots {
		rows = append(rows, space0RowFromBag(bagAfter, s))
	}
	invUpd, err := protocol.US224InventorySpaceUpdate(0, rows)
	if err != nil {
		return nil, 0x04, err
	}

	plan := []outboundPacket{
		{"compound_emblem_ack", 1, protocol.CmdCompoundEmblem, protocol.CompoundEmblemSuccess([]protocol.CompoundEmblemResult{{Template: rec.ResultTemplate, Count: rec.ResultCount}})},
		{"compound_emblem_inventory_updated", 0, 14, invUpd},
	}
	return plan, 0, nil
}
