package inventory

import (
	"dfolan/internal/game/protocol"
	"encoding/json"
	"sort"
)

// BuffEnhancementSlot persists one registered slot in a character's
// Buff Enhancement (Switching Inventory) book.
type BuffEnhancementSlot struct {
	SwitchSlot byte   `json:"switch_slot"`
	InvSpace   byte   `json:"inv_space"`
	InvSlot    uint16 `json:"inv_slot"`
	Template   uint32 `json:"template,omitempty"`
}

// BuffEnhancementState persists the selected Buff Enhancement skill ID
// and registered item slots on the character's JSON state.
type BuffEnhancementState struct {
	SkillID uint16                `json:"skill_id,omitempty"`
	Slots   []BuffEnhancementSlot `json:"slots,omitempty"`
}

func normalizeBuffEnhancementState(st BuffEnhancementState) BuffEnhancementState {
	if len(st.Slots) == 0 {
		st.Slots = nil
		return st
	}
	bySwitch := make(map[byte]BuffEnhancementSlot, len(st.Slots))
	for _, s := range st.Slots {
		if s.SwitchSlot >= protocol.BuffSwitchSlotNone ||
			s.InvSpace == protocol.BuffSwitchSpaceNone ||
			s.InvSlot == protocol.BuffSwitchInvSlotNone {
			continue
		}
		bySwitch[s.SwitchSlot] = s
	}
	if len(bySwitch) == 0 {
		st.Slots = nil
		return st
	}
	out := make([]BuffEnhancementSlot, 0, len(bySwitch))
	for _, s := range bySwitch {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SwitchSlot < out[j].SwitchSlot })
	st.Slots = out
	return st
}

// ReadBuffEnhancement reads the "buff_enhancement" object from character State JSON.
func ReadBuffEnhancement(raw json.RawMessage) (BuffEnhancementState, error) {
	if len(raw) == 0 {
		return BuffEnhancementState{}, nil
	}
	var env struct {
		BuffEnhancement BuffEnhancementState `json:"buff_enhancement"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return BuffEnhancementState{}, err
	}
	return normalizeBuffEnhancementState(env.BuffEnhancement), nil
}

// SaveBuffEnhancement writes the normalized "buff_enhancement" object onto
// character State JSON while preserving all other top-level fields.
func SaveBuffEnhancement(raw json.RawMessage, st BuffEnhancementState) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if len(raw) == 0 {
		obj = map[string]json.RawMessage{}
	} else if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	st = normalizeBuffEnhancementState(st)
	if st.SkillID == 0 && len(st.Slots) == 0 {
		delete(obj, "buff_enhancement")
	} else {
		enc, err := json.Marshal(st)
		if err != nil {
			return nil, err
		}
		obj["buff_enhancement"] = enc
	}
	return json.Marshal(obj)
}

// ApplyBuffEnhancementRegister applies one CMD 1421 (0x58d) update.
// Returns the updated normalized state and whether anything changed.
func ApplyBuffEnhancementRegister(st BuffEnhancementState, req protocol.BuffEnhancementRegisterReq, resolvedTemplate uint32) (BuffEnhancementState, bool) {
	before := normalizeBuffEnhancementState(st)
	next := BuffEnhancementState{
		SkillID: before.SkillID,
		Slots:   append([]BuffEnhancementSlot(nil), before.Slots...),
	}
	switch {
	case req.SwitchSlot == protocol.BuffSwitchSlotNone:
		// Skill-only toggle (e.g. L366: 2201 24 2e ffff).
		next.SkillID = req.SkillID
	case req.InvSpace == protocol.BuffSwitchSpaceNone || req.InvSlot == protocol.BuffSwitchInvSlotNone:
		// Unregister one switch slot without clearing other slots.
		kept := next.Slots[:0]
		for _, s := range next.Slots {
			if s.SwitchSlot == req.SwitchSlot {
				continue
			}
			kept = append(kept, s)
		}
		next.Slots = kept
		if req.SkillID != 0 {
			next.SkillID = req.SkillID
		}
	default:
		// Register/replace item at SwitchSlot, deduplicating same physical item.
		kept := next.Slots[:0]
		for _, s := range next.Slots {
			if s.SwitchSlot == req.SwitchSlot || (s.InvSpace == req.InvSpace && s.InvSlot == req.InvSlot) {
				continue
			}
			kept = append(kept, s)
		}
		kept = append(kept, BuffEnhancementSlot{
			SwitchSlot: req.SwitchSlot,
			InvSpace:   req.InvSpace,
			InvSlot:    req.InvSlot,
			Template:   resolvedTemplate,
		})
		next.Slots = kept
		if req.SkillID != 0 {
			next.SkillID = req.SkillID
		}
	}
	next = normalizeBuffEnhancementState(next)
	return next, !buffEnhancementEqual(before, next)
}

// ApplyBuffEnhancementMove swaps/remaps registered items affected by a CMD 19
// move between (srcSpace, srcSlot) and (dstSpace, dstSlot).
func ApplyBuffEnhancementMove(st BuffEnhancementState, srcSpace byte, srcSlot uint16, dstSpace byte, dstSlot uint16) (BuffEnhancementState, []protocol.BuffEnhancementSlotDelta, bool) {
	if srcSpace == dstSpace && srcSlot == dstSlot {
		return normalizeBuffEnhancementState(st), nil, false
	}
	before := normalizeBuffEnhancementState(st)
	if len(before.Slots) == 0 {
		return before, nil, false
	}
	next := BuffEnhancementState{
		SkillID: before.SkillID,
		Slots:   append([]BuffEnhancementSlot(nil), before.Slots...),
	}
	var deltas []protocol.BuffEnhancementSlotDelta
	for i := range next.Slots {
		s := &next.Slots[i]
		switch {
		case s.InvSpace == srcSpace && s.InvSlot == srcSlot:
			s.InvSpace = dstSpace
			s.InvSlot = dstSlot
			deltas = append(deltas, protocol.BuffEnhancementSlotDelta{
				Action:     1,
				SwitchSlot: s.SwitchSlot,
				InvSpace:   s.InvSpace,
				InvSlot:    s.InvSlot,
			})
		case s.InvSpace == dstSpace && s.InvSlot == dstSlot:
			s.InvSpace = srcSpace
			s.InvSlot = srcSlot
			deltas = append(deltas, protocol.BuffEnhancementSlotDelta{
				Action:     1,
				SwitchSlot: s.SwitchSlot,
				InvSpace:   s.InvSpace,
				InvSlot:    s.InvSlot,
			})
		}
	}
	if len(deltas) == 0 {
		return before, nil, false
	}
	return normalizeBuffEnhancementState(next), deltas, true
}

// ApplyBuffEnhancementSlotRemap updates registered slots inside one inventory
// space after a CMD 20 sort using remap[oldSlot] -> newSlot.
func ApplyBuffEnhancementSlotRemap(st BuffEnhancementState, space byte, remap map[uint16]uint16) (BuffEnhancementState, []protocol.BuffEnhancementSlotDelta, bool) {
	before := normalizeBuffEnhancementState(st)
	if len(before.Slots) == 0 || len(remap) == 0 {
		return before, nil, false
	}
	next := BuffEnhancementState{
		SkillID: before.SkillID,
		Slots:   append([]BuffEnhancementSlot(nil), before.Slots...),
	}
	var deltas []protocol.BuffEnhancementSlotDelta
	for i := range next.Slots {
		s := &next.Slots[i]
		if s.InvSpace != space {
			continue
		}
		newSlot, ok := remap[s.InvSlot]
		if !ok || newSlot == s.InvSlot {
			continue
		}
		s.InvSlot = newSlot
		deltas = append(deltas, protocol.BuffEnhancementSlotDelta{
			Action:     1,
			SwitchSlot: s.SwitchSlot,
			InvSpace:   s.InvSpace,
			InvSlot:    s.InvSlot,
		})
	}
	if len(deltas) == 0 {
		return before, nil, false
	}
	return normalizeBuffEnhancementState(next), deltas, true
}

// PruneBuffEnhancement drops any registered slot where exists returns false
// and emits Action=0 clear deltas for NOTI 1360.
func PruneBuffEnhancement(st BuffEnhancementState, exists func(space byte, slot uint16, template uint32) bool) (BuffEnhancementState, []protocol.BuffEnhancementSlotDelta, bool) {
	before := normalizeBuffEnhancementState(st)
	if len(before.Slots) == 0 {
		return before, nil, false
	}
	var kept []BuffEnhancementSlot
	var deltas []protocol.BuffEnhancementSlotDelta
	for _, s := range before.Slots {
		if exists(s.InvSpace, s.InvSlot, s.Template) {
			kept = append(kept, s)
			continue
		}
		deltas = append(deltas, protocol.BuffEnhancementSlotDelta{
			Action:     0,
			SwitchSlot: s.SwitchSlot,
			InvSpace:   protocol.BuffSwitchSpaceNone,
			InvSlot:    protocol.BuffSwitchInvSlotNone,
		})
	}
	if len(deltas) == 0 {
		return before, nil, false
	}
	next := BuffEnhancementState{
		SkillID: before.SkillID,
		Slots:   kept,
	}
	return normalizeBuffEnhancementState(next), deltas, true
}

func buffEnhancementEqual(a, b BuffEnhancementState) bool {
	if a.SkillID != b.SkillID || len(a.Slots) != len(b.Slots) {
		return false
	}
	for i := range a.Slots {
		if a.Slots[i] != b.Slots[i] {
			return false
		}
	}
	return true
}

// BagBuffItemRecord locates an equippable/avatar/creature item registered in
// Buff Enhancement across bag spaces 0, 1, 3, and 7 and builds its wire row.
func BagBuffItemRecord(b Bag, space byte, slot uint16) (template uint32, record [protocol.CurrentItemRecordSize]byte, isAvatar bool, emblems protocol.AvatarEmblemSockets, ok bool) {
	switch space {
	case 0:
		for _, item := range b.Equipment {
			if item.Slot == slot && item.Template != 0 && item.Template != 0xffffffff {
				return item.Template, EquipmentRow(item), false, protocol.AvatarEmblemSockets{}, true
			}
		}
	case 1:
		for _, item := range b.Avatars {
			if item.Slot == slot && item.Template != 0 && item.Template != 0xffffffff {
				return item.Template, EquipmentRow(item), true, item.AvatarEmblems(), true
			}
		}
	case 3:
		if slot <= 11 {
			for _, item := range b.WornAvatars {
				if item.Slot == slot && item.Template != 0 && item.Template != 0xffffffff {
					return item.Template, EquipmentRow(item), true, item.AvatarEmblems(), true
				}
			}
			return 0, record, false, protocol.AvatarEmblemSockets{}, false
		}
		for _, item := range b.Worn {
			if item.Slot == slot && item.Template != 0 && item.Template != 0xffffffff {
				return item.Template, EquipmentRow(item), false, protocol.AvatarEmblemSockets{}, true
			}
		}
	case 7:
		for _, item := range b.Creatures {
			if item.Slot == slot && item.Template != 0 && item.Template != 0xffffffff {
				return item.Template, EquipmentRow(item), false, protocol.AvatarEmblemSockets{}, true
			}
		}
	}
	return 0, record, false, protocol.AvatarEmblemSockets{}, false
}
