package character

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

func knownSkills(s State, tree int) (map[uint16]byte, error) {
	base, e := initialSkills(s)
	if e != nil {
		return nil, e
	}
	out := map[uint16]byte{}
	for _, v := range base {
		out[v.ID] = v.Level
	}
	for id, level := range s.LearnedSkills[tree] {
		if id == 0 || level == 0 {
			return nil, fmt.Errorf("invalid learned skill state")
		}
		out[id] = level
	}
	return out, nil
}

func (s *Service) effectiveSkillRanks(role storage.Character, state State, tree int) (map[uint16]byte, error) {
	return s.effectiveSkillRanksWithDiscount(role, state, tree, s.isSPDiscountActive(role, state))
}

func (s *Service) effectiveSkillRanksWithDiscount(role storage.Character, state State, tree int, discountActive bool) (map[uint16]byte, error) {
	out, err := knownSkills(state, tree)
	if err != nil {
		return nil, err
	}
	s.applyAdvancementSkillGrantsWithDiscount(role, state, out, discountActive)
	return out, nil
}

func skillOrder(state State, known map[uint16]byte) []int {
	ids := make([]int, 0, len(known))
	seen := map[uint16]bool{}
	for i := 0; i < len(state.InitialSkills); i += 3 {
		id := uint16(state.InitialSkills[i])
		ids = append(ids, int(id))
		seen[id] = true
	}
	var added []int
	for id := range known {
		if !seen[id] {
			added = append(added, int(id))
		}
	}
	sort.Ints(added)
	return append(ids, added...)
}
func (s *Service) skillRows(role storage.Character, state State, tree int) ([]protocol.LearnedSkill, error) {
	return s.skillRowsWithDiscount(role, state, tree, s.isSPDiscountActive(role, state))
}

// isCreatorSeriesSkill reports whether id is a Creator (profession 10)
// auto-granted active Series skill that must be placed on the hotbar (0..13)
// so mouse skills can be selected and cast.
func isCreatorSeriesSkill(job byte, id uint16) bool {
	if job != 10 {
		return false
	}
	switch id {
	case 250, 251, 252, 253, 255, 257, 259, 261, 265, 276, 408, 410:
		return true
	default:
		return false
	}
}

func (s *Service) skillRowsWithDiscount(role storage.Character, state State, tree int, discountActive bool) ([]protocol.LearnedSkill, error) {
	known, e := s.effectiveSkillRanksWithDiscount(role, state, tree, discountActive)
	if e != nil {
		return nil, e
	}
	prof, ok := s.Catalog.Professions[role.Profession]
	if !ok || prof.RawSHA256 != state.SourceSHA256 {
		return nil, fmt.Errorf("skill profession source mismatch")
	}
	ids := skillOrder(state, known)
	slots := map[uint16]uint16{}
	used := map[uint16]bool{}
	for _, raw := range ids {
		id := uint16(raw)
		slot := uint16(65535)
		if v, ok := state.SkillSlots[tree][id]; ok {
			slot = v
		} else if role.Profession == DarkKnightProfession {
			if len(state.SkillSlots[tree]) == 0 {
				if v, ok := darkKnightDefaultSkillSlots[id]; ok {
					slot = v
				}
			}
		} else if v, ok := prof.InitialSkillSlots[id]; ok {
			slot = v
		}
		if slot != 65535 {
			if slot >= 255 || used[slot] {
				return nil, fmt.Errorf("invalid/duplicate source skill slot")
			}
			used[slot] = true
		}
		slots[id] = slot
	}
	if role.Profession == DarkKnightProfession {
		migrateDarkKnightComboSlots(slots, used, func(id uint16) bool {
			return s.Learning == nil || s.Learning.index[role.Profession][id].Active()
		})
	}
	if role.Profession == 10 {
		hasHotbarSeries := false
		for _, raw := range ids {
			id := uint16(raw)
			if isCreatorSeriesSkill(role.Profession, id) && slots[id] < 14 {
				hasHotbarSeries = true
				break
			}
		}
		if !hasHotbarSeries {
			for _, raw := range ids {
				id := uint16(raw)
				if !isCreatorSeriesSkill(role.Profession, id) {
					continue
				}
				if slot := slots[id]; slot >= 14 && slot != 65535 {
					delete(used, slot)
					slots[id] = 65535
				}
			}
		}
	}
	// Current145c7a730 searches the first free slot at14 after the quickbar.
	// The manager allocates512 entries, while CMD28/29 use an8-bit slot index;
	//255 is the request/reply sentinel, so ordinary projected slots stop at254.
	if s.Learning != nil {
		for _, raw := range ids {
			id := uint16(raw)
			_, ok := s.Learning.index[role.Profession][id]
			if !ok {
				return nil, fmt.Errorf("learned skill missing from profession")
			}
			if slots[id] != 65535 {
				continue
			}
			startSlot := uint16(14)
			if isCreatorSeriesSkill(role.Profession, id) {
				startSlot = 0
			}
			for slot := startSlot; slot < 255; slot++ {
				if !used[slot] {
					slots[id] = slot
					used[slot] = true
					break
				}
			}
			if slots[id] == 65535 {
				return nil, fmt.Errorf("ordinary skill palette is full")
			}
		}
	}
	out := make([]protocol.LearnedSkill, 0, len(ids))
	for _, raw := range ids {
		id := uint16(raw)
		out = append(out, protocol.LearnedSkill{ID: id, Level: known[id], Slot: slots[id]})
	}
	return out, nil
}
func mergeSkillState(raw json.RawMessage, state State) (json.RawMessage, error) {
	p, e := json.Marshal(state)
	if e != nil {
		return nil, e
	}
	var old, fields map[string]json.RawMessage
	if e = json.Unmarshal(raw, &old); e != nil {
		return nil, e
	}
	if e = json.Unmarshal(p, &fields); e != nil {
		return nil, e
	}
	for k, v := range fields {
		old[k] = v
	}
	return json.Marshal(old)
}
func (s *Service) Learn(ctx context.Context, role storage.Character, key string, req protocol.SkillPurchase) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion || req.Tree > 1 {
		return role, false, fmt.Errorf("learning service/source unavailable")
	}
	role, e := s.settleTactician(ctx, role)
	if e != nil {
		return role, false, e
	}
	end, e := s.Store.TacticianEnd(role.AccountID)
	if e != nil {
		return role, false, e
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, e := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "source-skill-learning-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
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
		seen := map[uint16]bool{}
		floorState := state
		floorState.LearnedSkills = [2]map[uint16]byte{}
		floor, e := s.effectiveSkillRanksWithDiscount(current, floorState, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		level := int(state.Level)
		if end > time.Now().Unix() {
			level += 5
		}
		sp := int(state.SkillPoints[tree])
		tp := int(state.TechniquePoints[tree])
		changes := map[uint16]byte{}
		skippedAuto := 0
		var newlyLearned []uint16
		for _, v := range req.Entries {
			d, ok := s.Learning.index[current.Profession][v.ID]
			if !ok || seen[v.ID] || v.Delta == 0 || v.Refund > 1 {
				return nil, nil, fmt.Errorf("invalid job skill learning request")
			}
			if s.isUneditableAutoSkill(current, state, discountActive, v.ID, d) {
				if len(req.Entries) > 1 && v.Refund == 0 {
					seen[v.ID] = true
					skippedAuto++
					continue
				}
				return nil, nil, fmt.Errorf("cannot manually modify automatic skill rank")
			}
			seen[v.ID] = true
			effLevel := level
			target := int(known[v.ID]) + int(v.Delta)
			if v.Refund == 1 {
				target = int(known[v.ID]) - int(v.Delta)
				if target < int(floor[v.ID]) || target < 0 {
					return nil, nil, fmt.Errorf("cannot refund source initial ranks or absent skill")
				}
				for lv := int(known[v.ID]); lv > target; lv-- {
					cost, isTP, err := d.CostWithDiscount(effLevel, int(state.Advancement), int(state.Awakening), discountActive, lv, known)
					if err != nil {
						return nil, nil, err
					}
					if tree == 0 {
						delete(state.TacticianRanks[v.ID], lv)
						if len(state.TacticianRanks[v.ID]) == 0 {
							delete(state.TacticianRanks, v.ID)
						}
					}
					if isTP {
						tp += cost
						if tp > 65535 {
							return nil, nil, fmt.Errorf("TP refund overflow")
						}
						continue
					}
					sp += cost
					if sp > 65535 {
						return nil, nil, fmt.Errorf("SP refund overflow")
					}
				}
			}
			for lv := int(known[v.ID]) + 1; lv <= target; lv++ {
				cost, isTP, e := d.CostWithDiscount(effLevel, int(state.Advancement), int(state.Awakening), discountActive, lv, known)
				if e != nil {
					return nil, nil, e
				}
				if isTP {
					tp -= cost
					if tp < 0 {
						return nil, nil, fmt.Errorf("not enough TP")
					}
				} else {
					sp -= cost
					if sp < 0 {
						return nil, nil, fmt.Errorf("not enough SP")
					}
				}
				if tree == 0 && level > int(state.Level) && int(state.Level) < d.rankNeedFor(int(state.Advancement), int(state.Awakening), lv) {
					if state.TacticianRanks == nil {
						state.TacticianRanks = map[uint16]map[int]int{}
					}
					if state.TacticianRanks[v.ID] == nil {
						state.TacticianRanks[v.ID] = map[int]int{}
					}
					state.TacticianRanks[v.ID][lv] = cost
				}
			}
			if known[v.ID] == 0 && target > 0 {
				newlyLearned = append(newlyLearned, v.ID)
			}
			known[v.ID] = byte(target)
			changes[v.ID] = byte(target)
		}
		if len(changes) == 0 {
			if skippedAuto > 0 {
				return nil, nil, fmt.Errorf("cannot manually modify automatic skill rank")
			}
			return nil, nil, fmt.Errorf("empty learning request")
		}
		if state.LearnedSkills[tree] == nil {
			state.LearnedSkills[tree] = map[uint16]byte{}
		}
		for id, lv := range changes {
			if lv == 0 {
				delete(state.LearnedSkills[tree], id)
				delete(state.SkillSlots[tree], id)
			} else {
				state.LearnedSkills[tree][id] = lv
			}
		}
		postKnown, e := s.effectiveSkillRanksWithDiscount(current, state, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		for id, level := range postKnown {
			if level == 0 {
				continue
			}
			pre := s.Learning.index[current.Profession][id].Ints("[pre required skill]")
			if len(pre)%2 != 0 {
				return nil, nil, fmt.Errorf("invalid skill prerequisite")
			}
			for i := 0; i < len(pre); i += 2 {
				if int(postKnown[uint16(pre[i])]) < pre[i+1] {
					return nil, nil, fmt.Errorf("refund would invalidate learned skill prerequisite")
				}
			}
		}
		state.SkillPoints[tree] = uint16(sp)
		state.TechniquePoints[tree] = uint16(tp)
		if current.Profession == DarkKnightProfession && len(state.DarkKnightCombos[tree]) > 0 {
			state.DarkKnightCombos[tree] = pruneDarkKnightCombos(state.DarkKnightCombos[tree], postKnown)
		}
		rows, e := s.skillRowsWithDiscount(current, state, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		s.placeNewShortcuts(current.Profession, rows, newlyLearned)
		state.SkillSlots[tree] = map[uint16]uint16{}
		for _, v := range rows {
			state.SkillSlots[tree][v.ID] = v.Slot
		}
		p, e := mergeSkillState(current.State, state)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{"skills": changes, "sp": sp, "tp": tp, "source": s.Learning.Source.Checksum})
		return p, receipt, e
	})
	saved.WireID = role.WireID
	return saved, applied, e
}

// Auto-bind only newly purchased active skills. Rank upgrades never undo a
// player's existing layout; a full bar keeps the skill in its book slot.
func (s *Service) placeNewShortcuts(job byte, rows []protocol.LearnedSkill, fresh []uint16) {
	used := map[uint16]bool{}
	for _, row := range rows {
		used[row.Slot] = true
	}
	startSlot, endSlot := uint16(0), uint16(14)
	if job == DarkKnightProfession {
		// Reserve slots 0..5 (A..H) for comboset0..5 (118..123); auto-bind
		// newly learned active skills only onto Q..Y (slots 7..12).
		startSlot, endSlot = 7, 13
	}
	for _, id := range fresh {
		if job == DarkKnightProfession && IsDarkKnightComboSlotSkill(id) {
			continue
		}
		if !s.Learning.index[job][id].Active() {
			continue
		}
		for i := range rows {
			if rows[i].ID != id || rows[i].Slot < 14 {
				continue
			}
			for slot := startSlot; slot < endSlot; slot++ {
				if !used[slot] {
					delete(used, rows[i].Slot)
					rows[i].Slot = slot
					used[slot] = true
					break
				}
			}
		}
	}
}
func (s *Service) MoveSkill(ctx context.Context, role storage.Character, key string, req protocol.SkillMove) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion || req.Tree > 1 || req.From == 255 || req.To == 255 || req.From == req.To {
		return role, false, fmt.Errorf("invalid ordinary skill move")
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, e := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "source-skill-slots-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		tree, e := resolveSkillTree(state, req.Tree, req.Selected)
		if e != nil {
			return nil, nil, e
		}
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		rows, e := s.skillRowsWithDiscount(current, state, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		var from, to uint16
		slots := map[uint16]uint16{}
		for _, v := range rows {
			slots[v.ID] = v.Slot
			if v.Slot == uint16(req.From) {
				from = v.ID
			}
			if v.Slot == uint16(req.To) {
				to = v.ID
			}
		}
		if from == 0 {
			return nil, nil, fmt.Errorf("source slot is empty")
		}
		for _, id := range []uint16{from, to} {
			if id != 0 && !s.Learning.index[current.Profession][id].Active() {
				return nil, nil, fmt.Errorf("passive skill cannot occupy a shortcut")
			}
		}
		if current.Profession == DarkKnightProfession {
			if IsDarkKnightComboSlotSkill(from) && req.To >= 7 {
				return nil, nil, fmt.Errorf("dark knight combo skill must stay on slots 0..6")
			}
			if to != 0 && IsDarkKnightComboSlotSkill(to) && req.From >= 7 {
				return nil, nil, fmt.Errorf("dark knight combo skill must stay on slots 0..6")
			}
		}
		slots[from] = uint16(req.To)
		if to != 0 {
			slots[to] = uint16(req.From)
		}
		state.SkillSlots[tree] = slots
		p, e := mergeSkillState(current.State, state)
		if e != nil {
			return nil, nil, e
		}
		r, e := json.Marshal(req)
		return p, r, e
	})
	saved.WireID = role.WireID
	return saved, applied, e
}
func (s *Service) LearningResponse(role storage.Character, req protocol.SkillPurchase) ([]byte, error) {
	var state State
	if e := json.Unmarshal(role.State, &state); e != nil {
		return nil, e
	}
	tree, e := resolveSkillTree(state, req.Tree, req.Selected)
	if e != nil {
		return nil, e
	}
	discountActive := s.precomputedSPDiscount(role)
	rows, e := s.skillRowsWithDiscount(role, state, int(tree), discountActive)
	if e != nil {
		return nil, e
	}
	byID := map[uint16]protocol.LearnedSkill{}
	for _, v := range rows {
		byID[v.ID] = v
	}
	var changed []protocol.LearnedSkill
	for _, v := range req.Entries {
		row, ok := byID[v.ID]
		if !ok {
			if v.Refund == 0 && s.Learning != nil {
				if d, exists := s.Learning.index[role.Profession][v.ID]; exists && s.isUneditableAutoSkill(role, state, discountActive, v.ID, d) {
					continue
				}
			}
			if v.Refund != 1 {
				return nil, fmt.Errorf("learned response missing skill")
			}
			row = protocol.LearnedSkill{ID: v.ID, Slot: 65535}
		}
		changed = append(changed, row)
	}
	return protocol.SkillPurchaseSuccessWithMode(tree, state.SkillPoints[tree], state.TechniquePoints[tree], changed, req.Mode)
}
