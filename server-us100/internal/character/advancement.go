package character

import (
	"context"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
)

// CumulativeSP returns total level-up SP granted from level 1 through level.
func CumulativeSP(spByLevel map[uint16]uint16, level byte) uint16 {
	var total uint32
	for lv := uint16(1); lv <= uint16(level); lv++ {
		total += uint32(spByLevel[lv])
	}
	if total > 65535 {
		return 65535
	}
	return uint16(total)
}

// BaseTPForLevel returns the base cumulative TP granted naturally by level (1 per level from Lv.50..100).
func BaseTPForLevel(level byte) uint16 {
	if level < 50 {
		return 0
	}
	if level > 100 {
		return 51
	}
	return uint16(level - 49)
}

func baseTPForLevel(level byte) uint16 {
	return BaseTPForLevel(level)
}

// HasLearnedTPSkills reports whether either skill tree contains a learned TP skill.
func HasLearnedTPSkills(learning *LearningCatalog, job byte, state State) bool {
	if learning == nil {
		return false
	}
	jobSkills := learning.index[job]
	for tree := 0; tree < 2; tree++ {
		for id, rank := range state.LearnedSkills[tree] {
			if rank == 0 {
				continue
			}
			if d, ok := jobSkills[id]; ok && d.IsTechnique() {
				return true
			}
		}
	}
	return false
}

func (s *Service) computeTreeRefund(job byte, state State, tree int, discountActive bool, spByLevel map[uint16]uint16) (uint16, uint16, error) {
	base, err := initialSkills(state)
	if err != nil {
		return 0, 0, err
	}
	floor := map[uint16]byte{}
	for _, v := range base {
		floor[v.ID] = v.Level
	}
	var spentSP, spentTP uint32
	adv := int(state.Advancement)
	awk := int(state.Awakening)
	for id, rank := range state.LearnedSkills[tree] {
		start := int(floor[id])
		if int(rank) <= start {
			continue
		}
		if s.Learning == nil {
			continue
		}
		d, ok := s.Learning.index[job][id]
		if !ok {
			continue
		}
		isTP := d.IsTechnique()
		var prices []int
		if isTP {
			prices = d.Ints("[special purchase cost]")
		} else {
			prices = d.Ints("[purchase cost]")
		}
		if len(prices) == 0 {
			continue
		}
		isSteal := !isTP && d.IsStealSkill(adv, awk)
		stealPct, _, _ := d.stealParams()
		hasDiscount := !isTP && !isSteal && (discountActive || awk >= 3) && d.SPDiscountQuestID() > 0
		for lv := start + 1; lv <= int(rank); lv++ {
			idx := lv - 1
			if idx >= len(prices) {
				idx = len(prices) - 1
			}
			price := prices[idx]
			if price <= 0 {
				continue
			}
			if isSteal {
				price = applyStealCost(price, stealPct)
			} else if hasDiscount {
				price -= d.SPDiscountForRank(lv)
				if price < 0 {
					price = 0
				}
			}
			if price > 0 {
				if isTP {
					spentTP += uint32(price)
				} else {
					spentSP += uint32(price)
				}
			}
		}
	}
	totalSP := uint32(state.SkillPoints[tree]) + spentSP
	if spByLevel != nil {
		if cum := uint32(CumulativeSP(spByLevel, state.Level)); cum > totalSP {
			totalSP = cum
		}
	}
	if totalSP > 65535 {
		totalSP = 65535
	}
	totalTP := uint32(state.TechniquePoints[tree]) + spentTP
	if minTP := uint32(BaseTPForLevel(state.Level)); minTP > totalTP {
		totalTP = minTP
	}
	if totalTP > 65535 {
		totalTP = 65535
	}
	return uint16(totalSP), uint16(totalTP), nil
}

// ChangeAdvancement transitions a character to a subclass branch (1..MaxAdvancement),
// resetting learned skills and refunding full SP/TP for both Skill Style I & II.
func (s *Service) ChangeAdvancement(ctx context.Context, role storage.Character, key string, targetAdv byte, allowRechange bool, spByLevel map[uint16]uint16) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion {
		return role, false, fmt.Errorf("advancement service/source unavailable")
	}
	maxAdv := MaxAdvancement(role.Profession)
	if maxAdv == 0 {
		return role, false, fmt.Errorf("profession %d has no class advancement", role.Profession)
	}
	if targetAdv < 1 || targetAdv > maxAdv {
		return role, false, fmt.Errorf("invalid target advancement %d for profession %d", targetAdv, role.Profession)
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "source-class-advancement-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		if state.Level < 15 {
			return nil, nil, fmt.Errorf("level %d is below advancement requirement 15", state.Level)
		}
		if !allowRechange && state.Advancement != 0 {
			return nil, nil, fmt.Errorf("character already advanced to branch %d", state.Advancement)
		}
		if allowRechange && state.Advancement == targetAdv {
			return nil, nil, fmt.Errorf("character is already on branch %d", targetAdv)
		}
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		for tree := 0; tree < 2; tree++ {
			sp, tp, e := s.computeTreeRefund(current.Profession, state, tree, discountActive, spByLevel)
			if e != nil {
				return nil, nil, e
			}
			state.SkillPoints[tree] = sp
			state.TechniquePoints[tree] = tp
		}
		state.Advancement = targetAdv
		state.LearnedSkills = [2]map[uint16]byte{}
		state.SkillSlots = [2]map[uint16]uint16{}
		state.DarkKnightCombos = [2]map[uint16][]uint16{}
		state.TacticianRanks = nil
		ResetPvPSkillsToState(&state)
		p, e := mergeSkillState(current.State, state)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{
			"advancement": targetAdv,
			"sp":          state.SkillPoints[0],
			"tp":          state.TechniquePoints[0],
		})
		return p, receipt, e
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// ResetSkills clears all learned skills in the requested skill tree (0 or 1)
// and refunds spent SP and TP while preserving initial profession grants.
func (s *Service) ResetSkills(ctx context.Context, role storage.Character, key string, tree byte, spByLevel map[uint16]uint16) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion || tree > 1 {
		return role, false, fmt.Errorf("skill reset service/source unavailable")
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "source-skill-reset-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		sp, tp, e := s.computeTreeRefund(current.Profession, state, int(tree), discountActive, spByLevel)
		if e != nil {
			return nil, nil, e
		}
		state.SkillPoints[tree] = sp
		state.TechniquePoints[tree] = tp
		state.LearnedSkills[tree] = nil
		state.SkillSlots[tree] = nil
		state.DarkKnightCombos[tree] = nil
		if tree == 0 {
			state.TacticianRanks = nil
		}
		p, e := mergeSkillState(current.State, state)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{
			"tree": tree,
			"sp":   sp,
			"tp":   tp,
		})
		return p, receipt, e
	})
	saved.WireID = role.WireID
	return saved, applied, err
}
