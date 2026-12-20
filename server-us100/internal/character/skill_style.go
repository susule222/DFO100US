package character

import (
	"context"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"errors"
	"fmt"
)

// Item templates for Skill Style Expansion Ticket (技能类型扩展券).
// Both are [stackable type] [etc] in US100 PVF; Style II is unlocked by
// consuming one ticket server-side and emitting the active tree byte in NOTI 2
// (0x143804240) instead of 0xff.
const (
	SkillStyleLicenseTemplate      uint32 = 821
	SkillStyleLicenseEventTemplate uint32 = 2660233
)

func IsSkillStyleLicense(tpl uint32) bool {
	return tpl == SkillStyleLicenseTemplate || tpl == SkillStyleLicenseEventTemplate
}

var (
	ErrSkillStyleAlreadyExpanded = errors.New("skill style II already unlocked")
	ErrSkillStyleNotExpanded     = errors.New("skill style II is not unlocked")
	errNoSkillStyleLicense       = errors.New("no skill style license in bag")
)

func resolveSkillTree(state State, requested byte, selected bool) (byte, error) {
	tree := requested
	if selected {
		tree = state.ActiveSkillTree
		if !state.SkillStyleExpanded || tree > 1 {
			tree = 0
		}
	}
	if tree > 1 {
		return 0, fmt.Errorf("invalid skill tree index %d", tree)
	}
	if tree == 1 && !state.SkillStyleExpanded {
		return 0, ErrSkillStyleNotExpanded
	}
	return tree, nil
}

func activeSkillTree(state State) byte {
	if state.SkillStyleExpanded && state.ActiveSkillTree == 1 {
		return 1
	}
	return 0
}

// ApplySkillStyleLicense consumes one Skill Style Expansion Ticket (821 or
// 2660233) from the character's bag and permanently unlocks Style II.
// If Style II is already unlocked or no ticket is present, it is a no-op and
// does not burn the idempotent event key.
func (s *Service) ApplySkillStyleLicense(ctx context.Context, role storage.Character) (storage.Character, uint16, uint32, bool, error) {
	if s == nil || s.Store == nil || role.ID == 0 {
		return role, 0, 0, false, nil
	}
	var preState State
	if err := json.Unmarshal(role.State, &preState); err != nil {
		return role, 0, 0, false, err
	}
	if preState.SkillStyleExpanded {
		return role, 0, 0, false, nil
	}
	preBag, err := inventory.ReadBag(role.State)
	if err != nil {
		return role, 0, 0, false, err
	}
	found := false
	for _, it := range preBag.Items {
		if IsSkillStyleLicense(it.Template) && it.Amount > 0 {
			found = true
			break
		}
	}
	if !found {
		return role, 0, 0, false, nil
	}

	var consumedSlot uint16
	var remaining uint32
	key := fmt.Sprintf("skill-style-license/%d", role.ID)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "us100-skill-style-license-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		var st State
		if e := json.Unmarshal(cur.State, &st); e != nil {
			return nil, nil, e
		}
		if st.SkillStyleExpanded {
			return nil, nil, ErrSkillStyleAlreadyExpanded
		}
		bag, e := inventory.ReadBag(cur.State)
		if e != nil {
			return nil, nil, e
		}
		idx := -1
		for i, it := range bag.Items {
			if IsSkillStyleLicense(it.Template) && it.Amount > 0 {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, nil, errNoSkillStyleLicense
		}
		tpl := bag.Items[idx].Template
		consumedSlot = bag.Items[idx].Slot
		if bag.Items[idx].Amount > 1 {
			bag.Items[idx].Amount--
			remaining = bag.Items[idx].Amount
		} else {
			bag.Items = append(bag.Items[:idx], bag.Items[idx+1:]...)
			remaining = 0
		}
		updated, e := inventory.SaveBag(cur.State, bag)
		if e != nil {
			return nil, nil, e
		}
		var obj map[string]json.RawMessage
		if e := json.Unmarshal(updated, &obj); e != nil {
			return nil, nil, e
		}
		obj["skill_style_expanded"] = json.RawMessage("true")
		obj["active_skill_tree"] = json.RawMessage("0")
		raw, e := json.Marshal(obj)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{
			"template":  tpl,
			"slot":      consumedSlot,
			"remaining": remaining,
		})
		return raw, receipt, e
	})
	if errors.Is(err, ErrSkillStyleAlreadyExpanded) || errors.Is(err, errNoSkillStyleLicense) {
		return role, 0, 0, false, nil
	}
	if err != nil {
		return role, 0, 0, false, err
	}
	saved.WireID = role.WireID
	return saved, consumedSlot, remaining, applied, nil
}

// SwitchSkillTree toggles the character's active skill tree between 0 and 1.
// Requires SkillStyleExpanded to be true.
func (s *Service) SwitchSkillTree(ctx context.Context, role storage.Character, key string, current byte) (storage.Character, byte, bool, error) {
	if s == nil || s.Store == nil || role.ID == 0 {
		return role, 0, false, fmt.Errorf("skill tree switch unavailable")
	}
	if current > 1 {
		return role, 0, false, fmt.Errorf("invalid current skill tree %d", current)
	}
	newTree := 1 - current
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "us100-skill-tree-switch-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		var st State
		if e := json.Unmarshal(cur.State, &st); e != nil {
			return nil, nil, e
		}
		if !st.SkillStyleExpanded {
			return nil, nil, ErrSkillStyleNotExpanded
		}
		var obj map[string]json.RawMessage
		if e := json.Unmarshal(cur.State, &obj); e != nil {
			return nil, nil, e
		}
		tb, e := json.Marshal(newTree)
		if e != nil {
			return nil, nil, e
		}
		obj["active_skill_tree"] = tb
		raw, e := json.Marshal(obj)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{
			"from": current,
			"to":   newTree,
		})
		return raw, receipt, e
	})
	if err != nil {
		return role, 0, false, err
	}
	saved.WireID = role.WireID
	if !applied {
		var st State
		if json.Unmarshal(saved.State, &st) == nil {
			newTree = activeSkillTree(st)
		}
	}
	return saved, newTree, applied, nil
}
