package character

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"sort"
)

// PvPSkillTreeState stores an isolated Arena / PvP skill tree so PvP learning,
// auto-allocate (CMD 29 mode=3), reset (CMD 483 mode=2/3), hotbar moves (CMD 28),
// and custom commands (CMD 331) never mutate PvE Tree 0 or Tree 1.
type PvPSkillTreeState struct {
	SkillPoints     uint16            `json:"skill_points,omitempty"`
	TechniquePoints uint16            `json:"technique_points,omitempty"`
	LearnedSkills   map[uint16]byte   `json:"learned_skills,omitempty"`
	SkillSlots      map[uint16]uint16 `json:"skill_slots,omitempty"`
	SkillCommands   map[uint16][]byte `json:"custom_skill_commands,omitempty"`
}

func clonePvPSkillTree(src *State) *PvPSkillTreeState {
	out := &PvPSkillTreeState{
		SkillPoints:     src.SkillPoints[0],
		TechniquePoints: src.TechniquePoints[0],
		LearnedSkills:   make(map[uint16]byte, len(src.LearnedSkills[0])),
		SkillSlots:      make(map[uint16]uint16, len(src.SkillSlots[0])),
		SkillCommands:   make(map[uint16][]byte, len(src.SkillCommands[0])),
	}
	for k, v := range src.LearnedSkills[0] {
		out.LearnedSkills[k] = v
	}
	for k, v := range src.SkillSlots[0] {
		out.SkillSlots[k] = v
	}
	for k, v := range src.SkillCommands[0] {
		out.SkillCommands[k] = append([]byte(nil), v...)
	}
	return out
}

// EnsurePvPSkills lazily initializes state.PvPSkills by cloning PvE Tree 0.
func EnsurePvPSkills(state *State) *PvPSkillTreeState {
	if state.PvPSkills == nil {
		state.PvPSkills = clonePvPSkillTree(state)
	}
	if state.PvPSkills.LearnedSkills == nil {
		state.PvPSkills.LearnedSkills = map[uint16]byte{}
	}
	if state.PvPSkills.SkillSlots == nil {
		state.PvPSkills.SkillSlots = map[uint16]uint16{}
	}
	if state.PvPSkills.SkillCommands == nil {
		state.PvPSkills.SkillCommands = map[uint16][]byte{}
	}
	return state.PvPSkills
}

func mergePvPSkillState(raw json.RawMessage, pvp *PvPSkillTreeState) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	enc, err := json.Marshal(pvp)
	if err != nil {
		return nil, err
	}
	obj["pvp_skills"] = enc
	return json.Marshal(obj)
}

func pvpViewState(state State) State {
	pvp := EnsurePvPSkills(&state)
	view := state
	view.SkillPoints[0] = pvp.SkillPoints
	view.TechniquePoints[0] = pvp.TechniquePoints
	view.LearnedSkills[0] = pvp.LearnedSkills
	view.SkillSlots[0] = pvp.SkillSlots
	view.SkillCommands[0] = pvp.SkillCommands
	view.ActiveSkillTree = 0
	return view
}

// EntryPvPSkills encodes NOTI 1223 (u32 len || PB_ENUM_NOTIPACKET_SKILLINFO)
// from the character's isolated PvP skill tree.
func (s *Service) EntryPvPSkills(role storage.Character) ([]byte, error) {
	var state State
	if e := json.Unmarshal(role.State, &state); e != nil {
		return nil, e
	}
	view := pvpViewState(state)
	preDiscount := s.precomputedSPDiscount(role)
	rows, e := s.skillRowsWithDiscount(role, view, 0, preDiscount)
	if e != nil {
		return nil, e
	}
	if s.Learning != nil {
		seen := map[uint16]bool{}
		occupied := map[uint16]bool{}
		for _, r := range rows {
			seen[r.ID] = true
			occupied[r.Slot] = true
		}
		var missing []int
		for id, d := range s.Learning.index[role.Profession] {
			if !seen[id] && d.ForAdvancementAwakening(int(view.Advancement), int(view.Awakening)) {
				missing = append(missing, int(id))
			}
		}
		sort.Ints(missing)
		for _, id := range missing {
			slot := uint16(14)
			for slot < 255 && occupied[slot] {
				slot++
			}
			if slot == 255 {
				break
			}
			occupied[slot] = true
			rows = append(rows, protocol.LearnedSkill{ID: uint16(id), Slot: slot})
		}
	}
	var trees [2]protocol.SkillTree
	trees[0] = protocol.SkillTree{
		SP:       view.SkillPoints[0],
		TP:       view.TechniquePoints[0],
		Skills:   rows,
		Commands: view.SkillCommands[0],
	}
	// protocol.SkillInfoTrees already returns u32 len || PB_ENUM_NOTIPACKET_SKILLINFO
	// (matching NOTI 19 in detail.go and NOTI 1223 at DFO.exe 0x142659236..0x142659267).
	// Do NOT wrap again with protocol.EncodePvPSkillProtoNoti.
	return protocol.SkillInfoTrees(view.Level, trees)
}

// CopyPvEToPvPSkills clones the character's active PvE skill tree into PvPSkills (CMD 1260).
func (s *Service) CopyPvEToPvPSkills(ctx context.Context, role storage.Character, key string) (storage.Character, bool, error) {
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "pvp-skill-copy-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		srcIdx := 0
		if state.SkillStyleExpanded && state.ActiveSkillTree == 1 {
			srcIdx = 1
		}
		pvp := &PvPSkillTreeState{
			SkillPoints:     state.SkillPoints[srcIdx],
			TechniquePoints: state.TechniquePoints[srcIdx],
			LearnedSkills:   make(map[uint16]byte, len(state.LearnedSkills[srcIdx])),
			SkillSlots:      make(map[uint16]uint16, len(state.SkillSlots[srcIdx])),
			SkillCommands:   make(map[uint16][]byte, len(state.SkillCommands[srcIdx])),
		}
		for k, v := range state.LearnedSkills[srcIdx] {
			pvp.LearnedSkills[k] = v
		}
		for k, v := range state.SkillSlots[srcIdx] {
			pvp.SkillSlots[k] = v
		}
		for k, v := range state.SkillCommands[srcIdx] {
			pvp.SkillCommands[k] = append([]byte(nil), v...)
		}
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		return p, json.RawMessage(`{"copied":true}`), nil
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// LearnPvP applies CMD 29 purchases/refunds strictly inside state.PvPSkills.
func (s *Service) LearnPvP(ctx context.Context, role storage.Character, key string, r protocol.SkillPurchase) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion || len(r.Entries) == 0 {
		return role, false, fmt.Errorf("pvp skill learning service/source unavailable")
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "pvp-skill-learn-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		pvp := EnsurePvPSkills(&state)
		view := pvpViewState(state)
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		known, e := s.effectiveSkillRanksWithDiscount(current, view, 0, discountActive)
		sp, tp := int(pvp.SkillPoints), int(pvp.TechniquePoints)
		for _, v := range r.Entries {
			d, ok := s.Learning.index[current.Profession][v.ID]
			if !ok {
				return nil, nil, fmt.Errorf("unknown pvp skill %d", v.ID)
			}
			cur := int(known[v.ID])
			target := cur + int(v.Delta)
			if v.Refund == 1 {
				target = cur - int(v.Delta)
				if target < 0 {
					return nil, nil, fmt.Errorf("cannot refund below zero")
				}
				for lv := cur; lv > target; lv-- {
					cost, isTP, cerr := d.CostWithDiscount(int(state.Level), int(state.Advancement), int(state.Awakening), discountActive, lv, known)
					if cerr != nil {
						return nil, nil, cerr
					}
					if isTP {
						tp += cost
					} else {
						sp += cost
					}
				}
			} else {
				for lv := cur + 1; lv <= target; lv++ {
					cost, isTP, cerr := d.CostWithDiscount(int(state.Level), int(state.Advancement), int(state.Awakening), discountActive, lv, known)
					if cerr != nil {
						return nil, nil, cerr
					}
					if isTP {
						if tp-cost < 0 {
							return nil, nil, fmt.Errorf("not enough PvP TP")
						}
						tp -= cost
					} else {
						if sp-cost < 0 {
							return nil, nil, fmt.Errorf("not enough PvP SP")
						}
						sp -= cost
					}
				}
			}
			known[v.ID] = byte(target)
			if target == 0 {
				delete(pvp.LearnedSkills, v.ID)
			} else {
				pvp.LearnedSkills[v.ID] = byte(target)
			}
		}
		if sp > 65535 {
			sp = 65535
		}
		if tp > 65535 {
			tp = 65535
		}
		pvp.SkillPoints = uint16(sp)
		pvp.TechniquePoints = uint16(tp)
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		return p, json.RawMessage(`{"pvp":true}`), nil
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// LearningResponsePvP encodes ACK 29 for the isolated PvP skill tree.
func (s *Service) LearningResponsePvP(role storage.Character, r protocol.SkillPurchase) ([]byte, error) {
	var state State
	if e := json.Unmarshal(role.State, &state); e != nil {
		return nil, e
	}
	view := pvpViewState(state)
	rows, e := s.skillRowsWithDiscount(role, view, 0, s.precomputedSPDiscount(role))
	if e != nil {
		return nil, e
	}
	byID := make(map[uint16]protocol.LearnedSkill, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	var out []protocol.LearnedSkill
	for _, v := range r.Entries {
		if row, ok := byID[v.ID]; ok {
			out = append(out, row)
		} else {
			out = append(out, protocol.LearnedSkill{ID: v.ID, Level: 0, Slot: 255})
		}
	}
	return protocol.SkillPurchaseSuccess(0, view.SkillPoints[0], view.TechniquePoints[0], out)
}

// ResetPvPSkills clears learned skills strictly inside state.PvPSkills and refunds PvP SP/TP.
func (s *Service) ResetPvPSkills(ctx context.Context, role storage.Character, key string, spByLevel map[uint16]uint16) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion {
		return role, false, fmt.Errorf("pvp skill reset service/source unavailable")
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "pvp-skill-reset-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		pvp := EnsurePvPSkills(&state)
		view := pvpViewState(state)
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		sp, tp, e := s.computeTreeRefund(current.Profession, view, 0, discountActive, spByLevel)
		if e != nil {
			return nil, nil, e
		}
		pvp.SkillPoints = sp
		pvp.TechniquePoints = tp
		pvp.LearnedSkills = map[uint16]byte{}
		pvp.SkillSlots = map[uint16]uint16{}
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		receipt, _ := json.Marshal(map[string]any{"pvp": true, "sp": sp, "tp": tp})
		return p, receipt, nil
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// MovePvPSkill swaps hotbar/book slots strictly inside state.PvPSkills.
func (s *Service) MovePvPSkill(ctx context.Context, role storage.Character, key string, r protocol.SkillMove) (storage.Character, bool, error) {
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "pvp-skill-move-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		pvp := EnsurePvPSkills(&state)
		from, to := uint16(r.From), uint16(r.To)
		var fromID, toID uint16
		for id, slot := range pvp.SkillSlots {
			if slot == from {
				fromID = id
			} else if slot == to {
				toID = id
			}
		}
		if fromID != 0 {
			pvp.SkillSlots[fromID] = to
		}
		if toID != 0 {
			pvp.SkillSlots[toID] = from
		}
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		return p, json.RawMessage(`{"pvp":true}`), nil
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// SavePvPSkillCommands saves custom command keys strictly inside state.PvPSkills.
func (s *Service) SavePvPSkillCommands(ctx context.Context, role storage.Character, key string, r protocol.SkillCommands) (storage.Character, bool, error) {
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "pvp-skill-commands-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		pvp := EnsurePvPSkills(&state)
		for id, keys := range r {
			if len(keys) == 0 {
				delete(pvp.SkillCommands, id)
			} else {
				pvp.SkillCommands[id] = append([]byte(nil), keys...)
			}
		}
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		return p, json.RawMessage(`{"pvp":true}`), nil
	})
	saved.WireID = role.WireID
	return saved, applied, err
}
