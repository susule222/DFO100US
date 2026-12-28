package character

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"sort"
)

const DarkKnightProfession byte = 9

// IsDarkKnightComboSlotSkill reports whether id is one of Dark Knight's six
// combo container skills (comboset0..comboset5, IDs 118..123).
func IsDarkKnightComboSlotSkill(id uint16) bool {
	return id >= protocol.DarkKnightComboSkillMin && id <= protocol.DarkKnightComboSkillMax
}

// darkKnightDefaultSkillSlots returns the canonical hotbar layout for Dark Knight:
//   - slots 0..5  (A..H): comboset0..5 (118..123)
//   - slot  6:            backstep (169)
//   - slots 7..10 (Q..R): starter active skills (46, 5, 8, 108)
var darkKnightDefaultSkillSlots = map[uint16]uint16{
	118: 0,
	119: 1,
	120: 2,
	121: 3,
	122: 4,
	123: 5,
	169: 6,
	46:  7,
	5:   8,
	8:   9,
	108: 10,
}

func sanitizeDarkKnightComboStages(stages []uint16, known map[uint16]byte) []uint16 {
	if len(stages) == 0 || len(known) == 0 {
		return nil
	}
	seen := make(map[uint16]bool, len(stages))
	out := make([]uint16, 0, len(stages))
	for _, id := range stages {
		if id == 0 || IsDarkKnightComboSlotSkill(id) || seen[id] || known[id] == 0 {
			continue
		}
		seen[id] = true
		out = append(out, id)
		if len(out) >= protocol.DarkKnightComboMaxStages {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func pruneDarkKnightCombos(combos map[uint16][]uint16, known map[uint16]byte) map[uint16][]uint16 {
	if len(combos) == 0 {
		return nil
	}
	var out map[uint16][]uint16
	for id, stages := range combos {
		if !IsDarkKnightComboSlotSkill(id) {
			continue
		}
		cleaned := sanitizeDarkKnightComboStages(stages, known)
		if len(cleaned) == 0 {
			continue
		}
		if out == nil {
			out = make(map[uint16][]uint16)
		}
		out[id] = cleaned
	}
	return out
}

// migrateDarkKnightComboSlots moves comboset0..5 (118..123) back onto hotbar
// slots 0..5 (A..H) when a legacy save pushed any of them into >= 7 or 65535
// (matching client CSkillManager::SetSlot at 0x143efcfea, which rejects combo
// skills on slot >= 7). Displaced non-comboset skills are relocated to the
// first free slot without creating duplicates.
func migrateDarkKnightComboSlots(slots map[uint16]uint16, used map[uint16]bool, isActive func(uint16) bool) {
	needsMigration := false
	for id := protocol.DarkKnightComboSkillMin; id <= protocol.DarkKnightComboSkillMax; id++ {
		slot, ok := slots[id]
		if ok && (slot == 65535 || slot >= 7) {
			needsMigration = true
			break
		}
	}
	if !needsMigration {
		return
	}
	type displacedEntry struct {
		id   uint16
		slot uint16
	}
	var displaced []displacedEntry
	for id, slot := range slots {
		if IsDarkKnightComboSlotSkill(id) {
			if slot != 65535 {
				delete(used, slot)
			}
			continue
		}
		if slot < 6 {
			displaced = append(displaced, displacedEntry{id: id, slot: slot})
			delete(used, slot)
		}
	}
	sort.Slice(displaced, func(i, j int) bool {
		if displaced[i].slot != displaced[j].slot {
			return displaced[i].slot < displaced[j].slot
		}
		return displaced[i].id < displaced[j].id
	})
	for id := protocol.DarkKnightComboSkillMin; id <= protocol.DarkKnightComboSkillMax; id++ {
		if _, ok := slots[id]; !ok {
			continue
		}
		target := id - protocol.DarkKnightComboSkillMin
		slots[id] = target
		used[target] = true
	}
	pickFree := func(active bool) uint16 {
		if active {
			for slot := uint16(7); slot <= 12; slot++ {
				if !used[slot] {
					return slot
				}
			}
			for _, slot := range []uint16{6, 13} {
				if !used[slot] {
					return slot
				}
			}
		}
		for slot := uint16(14); slot < 255; slot++ {
			if !used[slot] {
				return slot
			}
		}
		return 65535
	}
	for _, entry := range displaced {
		free := pickFree(isActive == nil || isActive(entry.id))
		slots[entry.id] = free
		if free != 65535 {
			used[free] = true
		}
	}
}

func (s *Service) SaveDarkKnightCombos(ctx context.Context, role storage.Character, key string, req protocol.DarkKnightComboSaveRequest) (storage.Character, bool, error) {
	if s == nil || s.Store == nil || role.ID == 0 {
		return role, false, fmt.Errorf("dark knight combo save unavailable")
	}
	if role.Profession != DarkKnightProfession {
		return role, false, fmt.Errorf("character profession %d is not Dark Knight", role.Profession)
	}
	if req.Mode != 0 {
		// PvP combo edits are not persisted into the PvE character tree.
		return role, false, nil
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "us100-dk-combo-save-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		tree, e := resolveSkillTree(state, req.Tree, req.Selected)
		if e != nil {
			return nil, nil, e
		}
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		known, e := s.effectiveSkillRanksWithDiscount(current, state, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		if state.DarkKnightCombos[tree] == nil {
			state.DarkKnightCombos[tree] = map[uint16][]uint16{}
		}
		updated := map[uint16][]uint16{}
		for _, slot := range req.Slots {
			cleaned := sanitizeDarkKnightComboStages(slot.Stages, known)
			if len(cleaned) == 0 {
				delete(state.DarkKnightCombos[tree], slot.ComboSkillID)
			} else {
				state.DarkKnightCombos[tree][slot.ComboSkillID] = cleaned
			}
			updated[slot.ComboSkillID] = cleaned
		}
		if len(state.DarkKnightCombos[tree]) == 0 {
			state.DarkKnightCombos[tree] = nil
		}
		p, e := mergeSkillState(current.State, state)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{"tree": tree, "slots": updated})
		return p, receipt, e
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

func (s *Service) ClearDarkKnightCombos(ctx context.Context, role storage.Character, key string, req protocol.DarkKnightComboClearRequest) (storage.Character, bool, error) {
	if s == nil || s.Store == nil || role.ID == 0 {
		return role, false, fmt.Errorf("dark knight combo clear unavailable")
	}
	if role.Profession != DarkKnightProfession {
		return role, false, fmt.Errorf("character profession %d is not Dark Knight", role.Profession)
	}
	if req.Mode != 0 {
		return role, false, nil
	}
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "us100-dk-combo-clear-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		tree, e := resolveSkillTree(state, req.Tree, req.Selected)
		if e != nil {
			return nil, nil, e
		}
		state.DarkKnightCombos[tree] = nil
		p, e := mergeSkillState(current.State, state)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{"tree": tree, "cleared": true})
		return p, receipt, e
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// EntryDarkKnightCombos builds NOTI 433 for a Dark Knight character, pruning
// any stage referencing an unlearned or reset skill. Returns nil, nil for
// non-Dark-Knight characters.
func (s *Service) EntryDarkKnightCombos(role storage.Character, refresh bool) ([]byte, error) {
	if s == nil || role.Profession != DarkKnightProfession {
		return nil, nil
	}
	var state State
	if err := json.Unmarshal(role.State, &state); err != nil {
		return nil, err
	}
	preDiscount := s.precomputedSPDiscount(role)
	discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
	var pruned [2]map[uint16][]uint16
	for tree := 0; tree < 2; tree++ {
		if len(state.DarkKnightCombos[tree]) == 0 {
			continue
		}
		known, err := s.effectiveSkillRanksWithDiscount(role, state, tree, discountActive)
		if err != nil {
			return nil, err
		}
		pruned[tree] = pruneDarkKnightCombos(state.DarkKnightCombos[tree], known)
	}
	return protocol.DarkKnightComboInfoNoti(refresh, pruned)
}
