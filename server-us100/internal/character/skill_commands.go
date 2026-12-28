package character

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
)

// Applies custom skill commands to the active skill tree (0 by default, or 1
// when Style II is unlocked and active). Preferences carry no grants and can
// never alter levels, points or hotbar slots.
func (s *Service) SaveSkillCommands(ctx context.Context, role storage.Character, key string, rows protocol.SkillCommands) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion {
		return role, false, fmt.Errorf("skill command source mismatch")
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, e := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "us100-skill-commands-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(cur.State, &state); e != nil {
			return nil, nil, e
		}
		tree := int(activeSkillTree(state))
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		known, e := s.effectiveSkillRanksWithDiscount(cur, state, tree, discountActive)
		if e != nil {
			return nil, nil, e
		}
		if state.SkillCommands[tree] == nil {
			state.SkillCommands[tree] = make(map[uint16][]byte)
		}
		for id, keys := range rows {
			d, ok := s.Learning.index[cur.Profession][id]
			if !ok || !d.Active() || known[id] == 0 || !protocol.ValidSkillCommand(keys) {
				return nil, nil, fmt.Errorf("invalid or unlearned command skill %d", id)
			}
			if len(keys) == 0 {
				delete(state.SkillCommands[tree], id)
			} else {
				state.SkillCommands[tree][id] = append([]byte(nil), keys...)
			}
		}
		// Mutate only this preference; no re-encoding of unrelated state.
		var obj map[string]json.RawMessage
		if e = json.Unmarshal(cur.State, &obj); e != nil {
			return nil, nil, e
		}
		obj["custom_skill_commands"], e = json.Marshal(state.SkillCommands)
		if e != nil {
			return nil, nil, e
		}
		raw, e := json.Marshal(obj)
		return raw, json.RawMessage("{}"), e
	})
	saved.WireID = role.WireID
	return saved, applied, e
}
