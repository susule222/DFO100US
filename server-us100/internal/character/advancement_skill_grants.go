package character

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

//go:embed advancement_skill_grants.generated.json
var advancementGrantManifestJSON []byte

type advancementGrantEntry struct {
	Job         byte   `json:"job"`
	Advancement byte   `json:"advancement"`
	ID          uint16 `json:"id"`
	SHA256      string `json:"sha256"`
}

var advancementGrants = func() struct {
	source   string
	profSHA  map[byte]string
	byJobAdv map[byte]map[byte][]advancementGrantEntry
	set      map[byte]map[byte]map[uint16]string
} {
	var raw struct {
		Source           string          `json:"source"`
		ProfessionSHA256 map[byte]string `json:"profession_sha256"`
		Grants           []advancementGrantEntry
	}
	if err := json.Unmarshal(advancementGrantManifestJSON, &raw); err != nil {
		panic(fmt.Sprintf("decode advancement skill grants: %v", err))
	}
	byJobAdv := map[byte]map[byte][]advancementGrantEntry{}
	set := map[byte]map[byte]map[uint16]string{}
	for _, g := range raw.Grants {
		if byJobAdv[g.Job] == nil {
			byJobAdv[g.Job] = map[byte][]advancementGrantEntry{}
			set[g.Job] = map[byte]map[uint16]string{}
		}
		if set[g.Job][g.Advancement] == nil {
			set[g.Job][g.Advancement] = map[uint16]string{}
		}
		byJobAdv[g.Job][g.Advancement] = append(byJobAdv[g.Job][g.Advancement], g)
		set[g.Job][g.Advancement][g.ID] = g.SHA256
	}
	return struct {
		source   string
		profSHA  map[byte]string
		byJobAdv map[byte]map[byte][]advancementGrantEntry
		set      map[byte]map[byte]map[uint16]string
	}{
		source:   raw.Source,
		profSHA:  raw.ProfessionSHA256,
		byJobAdv: byJobAdv,
		set:      set,
	}
}()

const CreatorProfession byte = 10

func (s *Service) supportsAdvancementGrants(role storage.Character, state State) bool {
	if s == nil || !s.V224 || s.Learning == nil {
		return false
	}
	if role.ConfigVersion != advancementGrants.source ||
		s.Catalog.Source.Checksum != advancementGrants.source ||
		s.Learning.Source.Checksum != advancementGrants.source {
		return false
	}
	prof, ok := s.Catalog.Professions[role.Profession]
	if !ok || prof.RawSHA256 != advancementGrants.profSHA[role.Profession] || state.SourceSHA256 != prof.RawSHA256 {
		return false
	}
	maxAdv := MaxAdvancement(role.Profession)
	if maxAdv == 0 {
		return state.Advancement == 0 && state.Level >= 1
	}
	return state.Advancement >= 1 && state.Advancement <= maxAdv && state.Level >= 15
}

func (d LearningDefinition) autoGrantRank(level, adv, awk int) byte {
	return d.autoGrantRankWithDiscount(level, adv, awk, awk >= 3)
}

func (d LearningDefinition) autoGrantRankWithDiscount(level, adv, awk int, discountActive bool) byte {
	if !d.ForAdvancementAwakening(adv, awk) {
		return 0
	}
	need := d.rankNeed(1)
	if level < need {
		return 0
	}
	limit := 1
	if maxLv := d.Ints("[maximum level]"); len(maxLv) == 1 {
		limit = maxLv[0]
	}
	if gc := d.growCap(adv, awk); gc > 0 && gc < limit {
		limit = gc
	}
	if limit < 1 {
		return 0
	}
	if il := d.Ints("[interval level]"); len(il) == 1 && il[0] > 0 {
		add := 1
		if al := d.Ints("[add level per interval]"); len(al) == 1 && al[0] > 0 {
			add = al[0]
		}
		rank := 1 + ((level-need)/il[0])*add
		if rank > limit {
			rank = limit
		}
		if rank > 255 {
			rank = 255
		}
		if rank < 1 {
			return 0
		}
		return byte(rank)
	}
	if d.IsZeroCostDiscountedAwakeningSkill(adv, awk, discountActive) {
		if step := d.Ints("[required level range]"); len(step) == 1 && step[0] > 0 {
			rank := 1 + (level-need)/step[0]
			if rank > limit {
				rank = limit
			}
			if rank > 255 {
				rank = 255
			}
			if rank < 1 {
				return 0
			}
			return byte(rank)
		}
	}
	return 1
}

// isSPDiscountActive is pure (no DB/lock access) so it is safe inside db100 transactions.
func (s *Service) isSPDiscountActive(_ storage.Character, state State) bool {
	return state.Awakening >= 3 || state.SPDiscountUnlocked
}

// precomputedSPDiscount checks the persisted flags plus legacy Q6413/Q12313
// completion and MUST only be called outside any db100 transaction lock.
func (s *Service) precomputedSPDiscount(role storage.Character) bool {
	var state State
	if len(role.State) > 0 {
		_ = json.Unmarshal(role.State, &state)
	}
	if state.Awakening >= 3 || state.SPDiscountUnlocked {
		return true
	}
	if s == nil || s.Store == nil || role.ID <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	quests, err := s.Store.Quests(ctx, role.AccountID, role.ID)
	if err != nil {
		return false
	}
	for _, q := range quests {
		if q.Status == "completed" && (q.ID == 6413 || q.ID == 12313) {
			return true
		}
	}
	return false
}

func (s *Service) applyAdvancementSkillGrants(role storage.Character, state State, known map[uint16]byte) {
	s.applyAdvancementSkillGrantsWithDiscount(role, state, known, s.isSPDiscountActive(role, state))
}

func (s *Service) applyAdvancementSkillGrantsWithDiscount(role storage.Character, state State, known map[uint16]byte, discountActive bool) {
	if !s.supportsAdvancementGrants(role, state) {
		return
	}
	entries := advancementGrants.byJobAdv[role.Profession][state.Advancement]
	// Resolve prerequisite chains among projected grants up to 4 passes.
	for pass := 0; pass < 4; pass++ {
		changed := false
		for _, g := range entries {
			d, ok := s.Learning.index[role.Profession][g.ID]
			if !ok || d.SHA256 != g.SHA256 {
				continue
			}
			pre := d.Ints("[pre required skill]")
			if len(pre)%2 != 0 {
				continue
			}
			met := true
			for i := 0; i < len(pre); i += 2 {
				if int(known[uint16(pre[i])]) < pre[i+1] {
					met = false
					break
				}
			}
			if !met {
				continue
			}
			rank := d.autoGrantRank(int(state.Level), int(state.Advancement), int(state.Awakening))
			if rank > known[g.ID] {
				known[g.ID] = rank
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	if (role.Profession == DarkKnightProfession || role.Profession == CreatorProfession) && s.Learning != nil {
		for _, id := range []uint16{506, 502, 503} {
			d, ok := s.Learning.index[role.Profession][id]
			if !ok {
				continue
			}
			if int(state.Level) >= d.rankNeed(1) && known[id] < 1 {
				known[id] = 1
			}
		}
	}
	if !(discountActive || state.Awakening >= 3 || state.SPDiscountUnlocked) || s.Learning == nil {
		return
	}
	jobSkills := s.Learning.index[role.Profession]
	var ids []int
	for id, d := range jobSkills {
		if d.IsZeroCostDiscountedAwakeningSkill(int(state.Advancement), int(state.Awakening), true) {
			ids = append(ids, int(id))
		}
	}
	sort.Ints(ids)
	for pass := 0; pass < 2; pass++ {
		changed := false
		for _, rawID := range ids {
			id := uint16(rawID)
			d := jobSkills[id]
			pre := d.Ints("[pre required skill]")
			if len(pre)%2 != 0 {
				continue
			}
			met := true
			for i := 0; i < len(pre); i += 2 {
				if int(known[uint16(pre[i])]) < pre[i+1] {
					met = false
					break
				}
			}
			if !met {
				continue
			}
			rank := d.autoGrantRankWithDiscount(int(state.Level), int(state.Advancement), int(state.Awakening), true)
			if rank > known[id] {
				known[id] = rank
				changed = true
			}
		}
		if !changed {
			break
		}
	}
}

func (s *Service) advancementSkillGrants(role storage.Character, state State) []protocol.EntrySkill {
	if !s.supportsAdvancementGrants(role, state) {
		return nil
	}
	known := map[uint16]byte{}
	initRanks := map[uint16]byte{}
	if base, err := initialSkills(state); err == nil {
		for _, v := range base {
			known[v.ID] = v.Level
			initRanks[v.ID] = v.Level
		}
	}
	s.applyAdvancementSkillGrants(role, state, known)
	var out []protocol.EntrySkill
	seen := map[uint16]bool{}
	for _, g := range advancementGrants.byJobAdv[role.Profession][state.Advancement] {
		if seen[g.ID] {
			continue
		}
		if r := known[g.ID]; r > initRanks[g.ID] {
			seen[g.ID] = true
			out = append(out, protocol.EntrySkill{ID: g.ID, Level: r})
		}
	}
	if s.isSPDiscountActive(role, state) && s.Learning != nil {
		for id, d := range s.Learning.index[role.Profession] {
			if seen[id] || !d.IsZeroCostDiscountedAwakeningSkill(int(state.Advancement), int(state.Awakening), true) {
				continue
			}
			if r := known[id]; r > initRanks[id] {
				seen[id] = true
				out = append(out, protocol.EntrySkill{ID: id, Level: r})
			}
		}
	}
	if (role.Profession == DarkKnightProfession || role.Profession == CreatorProfession) && s.Learning != nil {
		for _, id := range []uint16{506, 502, 503} {
			if seen[id] {
				continue
			}
			if r := known[id]; r > initRanks[id] {
				seen[id] = true
				out = append(out, protocol.EntrySkill{ID: id, Level: r})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func allIntsZero(vals []int) bool {
	for _, v := range vals {
		if v != 0 {
			return false
		}
	}
	return true
}

func (s *Service) isUneditableAutoSkill(role storage.Character, state State, discountActive bool, id uint16, d LearningDefinition) bool {
	if il := d.Ints("[interval level]"); len(il) > 0 {
		return true
	}
	if d.IsTechnique() {
		spc := d.Ints("[special purchase cost]")
		if len(spc) > 0 && allIntsZero(spc) {
			return true
		}
	} else {
		pc := d.Ints("[purchase cost]")
		if len(pc) == 0 || allIntsZero(pc) {
			return true
		}
		if d.IsZeroCostDiscountedAwakeningSkill(int(state.Advancement), int(state.Awakening), discountActive) {
			return true
		}
	}
	return s != nil && s.V224 && advancementGrants.set[role.Profession][state.Advancement][id] == d.SHA256
}

// PruneIneligibleAwakeningSkills removes learned skills that are no longer
// eligible for the character's current (advancement, awakening) tier (for
// example, obsolete 2A-only Lv.95/100 realization skills after 3A), refunding
// their paid SP/TP back to each skill tree and clearing their slot bindings.
// If state.PvPSkills is initialized, both PvP skill trees are pruned in sync.
func PruneIneligibleAwakeningSkills(learning *LearningCatalog, job byte, state *State) bool {
	if state == nil || learning == nil {
		return false
	}
	if state.PvPSkills != nil {
		EnsurePvPSkills(state)
	}
	floor := map[uint16]byte{}
	if base, err := initialSkills(*state); err == nil {
		for _, v := range base {
			floor[v.ID] = v.Level
		}
	}
	adv := int(state.Advancement)
	awk := int(state.Awakening)
	discountActive := awk >= 3 || state.SPDiscountUnlocked
	prunePair := func(
		skillPoints, techPoints *[2]uint16,
		learned *[2]map[uint16]byte,
		slots *[2]map[uint16]uint16,
		combos *[2]map[uint16][]uint16,
		tactRanks *map[uint16]map[int]int,
	) bool {
		changed := false
		for tree := 0; tree < 2; tree++ {
			treeLearned := learned[tree]
			if len(treeLearned) == 0 {
				continue
			}
			var refundSP, refundTP uint32
			var toRemove []uint16
			for id, rank := range treeLearned {
				d, ok := learning.index[job][id]
				if !ok || d.ForAdvancementAwakening(adv, awk) {
					continue
				}
				isTP := d.IsTechnique()
				var prices []int
				if isTP {
					prices = d.Ints("[special purchase cost]")
				} else {
					prices = d.Ints("[purchase cost]")
				}
				if len(prices) > 0 {
					isSteal := !isTP && d.IsStealSkill(adv, awk)
					stealPct, _, _ := d.stealParams()
					hasDiscount := !isTP && !isSteal && discountActive && d.SPDiscountQuestID() > 0
					start := int(floor[id])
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
								refundTP += uint32(price)
							} else {
								refundSP += uint32(price)
							}
						}
					}
				}
				toRemove = append(toRemove, id)
			}
			if len(toRemove) == 0 {
				continue
			}
			changed = true
			if refundSP > 0 {
				nextSP := uint32(skillPoints[tree]) + refundSP
				if nextSP > 65535 {
					nextSP = 65535
				}
				skillPoints[tree] = uint16(nextSP)
			}
			if refundTP > 0 {
				nextTP := uint32(techPoints[tree]) + refundTP
				if nextTP > 65535 {
					nextTP = 65535
				}
				techPoints[tree] = uint16(nextTP)
			}
			for _, id := range toRemove {
				delete(learned[tree], id)
				delete(slots[tree], id)
				if tree == 0 && tactRanks != nil && *tactRanks != nil {
					delete(*tactRanks, id)
					if len(*tactRanks) == 0 {
						*tactRanks = nil
					}
				}
			}
			if job == DarkKnightProfession && len(combos[tree]) > 0 {
				known := map[uint16]byte{}
				for id, lv := range floor {
					known[id] = lv
				}
				for id, lv := range learned[tree] {
					known[id] = lv
				}
				combos[tree] = pruneDarkKnightCombos(combos[tree], known)
			}
		}
		return changed
	}
	changed := prunePair(&state.SkillPoints, &state.TechniquePoints, &state.LearnedSkills, &state.SkillSlots, &state.DarkKnightCombos, &state.TacticianRanks)
	if state.PvPSkills != nil {
		if prunePair(&state.PvPSkills.SkillPoints, &state.PvPSkills.TechniquePoints, &state.PvPSkills.LearnedSkills, &state.PvPSkills.SkillSlots, &state.PvPSkills.DarkKnightCombos, &state.PvPSkills.TacticianRanks) {
			changed = true
		}
	}
	return changed
}

// ApplySPDiscountTransition unlocks Q6413/Q12313 SP discounts on state, refunds
// previously paid SP for discounted skills across both skill trees, and removes
// zero-cost discounted 2nd Awakening active skills from LearnedSkills while
// preserving their hotbar Slot assignments. It also prunes any obsolete skills
// ineligible at the character's current awakening stage (including PvPSkills).
func ApplySPDiscountTransition(learning *LearningCatalog, job byte, state *State) bool {
	if state == nil {
		return false
	}
	if state.PvPSkills != nil {
		EnsurePvPSkills(state)
	}
	if state.SPDiscountUnlocked {
		return PruneIneligibleAwakeningSkills(learning, job, state)
	}
	state.SPDiscountUnlocked = true
	if learning == nil {
		return true
	}
	floor := map[uint16]byte{}
	if base, err := initialSkills(*state); err == nil {
		for _, v := range base {
			floor[v.ID] = v.Level
		}
	}
	awk := int(state.Awakening)
	if awk < 2 {
		awk = 2
	}
	adv := int(state.Advancement)
	applyPair := func(
		skillPoints *[2]uint16,
		learned *[2]map[uint16]byte,
		tactRanks *map[uint16]map[int]int,
	) {
		for tree := 0; tree < 2; tree++ {
			treeLearned := learned[tree]
			if len(treeLearned) == 0 {
				continue
			}
			var refund uint32
			var toRemove []uint16
			for id, rank := range treeLearned {
				d, ok := learning.index[job][id]
				if !ok || d.IsTechnique() || d.SPDiscountQuestID() == 0 || d.IsStealSkill(adv, awk) {
					continue
				}
				pc := d.Ints("[purchase cost]")
				if len(pc) == 0 {
					continue
				}
				start := int(floor[id])
				for lv := start + 1; lv <= int(rank); lv++ {
					idx := lv - 1
					if idx >= len(pc) {
						idx = len(pc) - 1
					}
					basePrice := pc[idx]
					if basePrice <= 0 {
						continue
					}
					disc := d.SPDiscountForRank(lv)
					if disc > basePrice {
						disc = basePrice
					}
					if disc > 0 {
						refund += uint32(disc)
					}
				}
				if d.IsZeroCostDiscountedAwakeningSkill(adv, awk, true) {
					toRemove = append(toRemove, id)
				}
			}
			if refund > 0 {
				nextSP := uint32(skillPoints[tree]) + refund
				if nextSP > 65535 {
					nextSP = 65535
				}
				skillPoints[tree] = uint16(nextSP)
			}
			for _, id := range toRemove {
				delete(learned[tree], id)
				if tree == 0 && tactRanks != nil && *tactRanks != nil {
					delete(*tactRanks, id)
					if len(*tactRanks) == 0 {
						*tactRanks = nil
					}
				}
			}
		}
	}
	applyPair(&state.SkillPoints, &state.LearnedSkills, &state.TacticianRanks)
	if state.PvPSkills != nil {
		applyPair(&state.PvPSkills.SkillPoints, &state.PvPSkills.LearnedSkills, &state.PvPSkills.TacticianRanks)
	}
	PruneIneligibleAwakeningSkills(learning, job, state)
	return true
}
