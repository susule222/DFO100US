package quest

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
)

// ClearResult reports the quests completed and any idempotent character state
// upgrades (Awakening, SP discount, TP, slot expansions) applied atomically.
type ClearResult struct {
	Cleared            []uint16
	Role               storage.Character
	Awakening          byte
	SPDiscountUnlocked bool
	TP                 uint16
	SlotExpansionMask  byte
}

func questClearStateEffects(d catalog.QuestDefinition, qid uint16) (awak byte, tp uint16, slotMask byte, unlocksSPDiscount bool) {
	kind := cells(d.Script.Cells, "[reward type]")
	if len(kind) == 1 {
		switch kind[0].Text {
		case "[awakening type]":
			if len(d.RewardCells) == 1 && d.RewardCells[0].Type == 0 && d.RewardCells[0].Value > 0 && d.RewardCells[0].Value <= 3 {
				awak = byte(d.RewardCells[0].Value)
			}
		case "[tp]":
			tp = 2
		case "[slot expansion]":
			if len(d.RewardCells) == 1 && d.RewardCells[0].Type == 0 {
				slotMask = character.SlotExpansionBitForReward(d.RewardCells[0].Value)
			}
		}
	}
	if qid == 6413 || qid == 12313 {
		unlocksSPDiscount = true
	} else {
		for _, tok := range cells(d.Script.Cells, "[check skill on clear]") {
			if tok.Text == "sp discount" {
				unlocksSPDiscount = true
				break
			}
		}
	}
	return awak, tp, slotMask, unlocksSPDiscount
}

func applyQuestStateUpgrades(raw json.RawMessage, job byte, learning *character.LearningCatalog, targetAwak byte, addTP uint16, slotMask byte, unlockSPDiscount bool) (json.RawMessage, byte, bool, uint16, byte, error) {
	var st character.State
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, 0, false, 0, 0, err
	}
	var grantedAwak byte
	var grantedSPDiscount bool
	var grantedTP uint16
	var grantedSlotMask byte
	changed := false

	if targetAwak > st.Awakening {
		st.Awakening = targetAwak
		grantedAwak = targetAwak
		changed = true
	}
	if addTP > 0 {
		st.AddPvPSkillPoints(0, uint32(addTP))
		st.TechniquePoints[0] += addTP
		st.TechniquePoints[1] += addTP
		grantedTP = addTP
		changed = true
	}
	if slotMask != 0 && st.SlotExpansionMask&slotMask != slotMask {
		st.SlotExpansionMask |= slotMask
		grantedSlotMask = slotMask
		changed = true
	}
	skillsChanged := false
	if (targetAwak >= 3 || st.Awakening >= 3 || unlockSPDiscount) && !st.SPDiscountUnlocked {
		if character.ApplySPDiscountTransition(learning, job, &st) {
			grantedSPDiscount = true
			skillsChanged = true
			changed = true
		}
	} else if learning != nil && character.PruneIneligibleAwakeningSkills(learning, job, &st) {
		skillsChanged = true
		changed = true
	}
	if !changed {
		return nil, 0, false, 0, 0, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, 0, false, 0, 0, err
	}
	if grantedAwak > 0 {
		b, err := json.Marshal(st.Awakening)
		if err != nil {
			return nil, 0, false, 0, 0, err
		}
		doc["awakening"] = b
	}
	if grantedSPDiscount {
		doc["sp_discount_unlocked"] = json.RawMessage("true")
	}
	if grantedTP > 0 || skillsChanged {
		b, err := json.Marshal(st.TechniquePoints)
		if err != nil {
			return nil, 0, false, 0, 0, err
		}
		doc["technique_points"] = b
	}
	if skillsChanged {
		if b, err := json.Marshal(st.SkillPoints); err == nil {
			doc["skill_points"] = b
		}
		if b, err := json.Marshal(st.LearnedSkills); err == nil {
			doc["learned_skills"] = b
		}
		if b, err := json.Marshal(st.SkillSlots); err == nil {
			doc["skill_slots"] = b
		}
		if st.TacticianRanks == nil {
			delete(doc, "tactician_paid_ranks")
		} else if b, err := json.Marshal(st.TacticianRanks); err == nil {
			doc["tactician_paid_ranks"] = b
		}
	}
	if (grantedTP > 0 || skillsChanged) && st.PvPSkills != nil {
		if b, err := json.Marshal(st.PvPSkills); err == nil {
			doc["pvp_skills"] = b
		}
	}
	if grantedSlotMask != 0 {
		b, err := json.Marshal(st.SlotExpansionMask)
		if err != nil {
			return nil, 0, false, 0, 0, err
		}
		doc["slot_expansion_mask"] = b
	}
	updated, err := json.Marshal(doc)
	if err != nil {
		return nil, 0, false, 0, 0, err
	}
	return updated, grantedAwak, grantedSPDiscount, grantedTP, grantedSlotMask, nil
}

// ClearEligibleQuests marks eligible [epic] (and optionally [episode]) quests
// completed for the Clear Quest button ("清关任务") and the quick-clear / skip
// buttons, applying idempotent quest state upgrades (such as Awakening tier).
func (s *Service) ClearEligibleQuests(ctx context.Context, role storage.Character, targetQuestID uint16, includeEpisode bool) ([]uint16, error) {
	res, err := s.ClearEligibleQuestsWithState(ctx, role, targetQuestID, includeEpisode)
	return res.Cleared, err
}

// ClearEligibleQuestsWithState marks eligible quests completed atomically and
// reconciles Awakening, SP discount, TP (newly cleared only), and slot
// expansions on the character row.
func (s *Service) ClearEligibleQuestsWithState(ctx context.Context, role storage.Character, targetQuestID uint16, includeEpisode bool) (ClearResult, error) {
	out := ClearResult{Role: role}
	if s == nil || s.Store == nil {
		return out, nil
	}
	var state character.State
	if err := json.Unmarshal(role.State, &state); err != nil {
		return out, err
	}
	if role.ConfigVersion != s.Catalog.Source.Checksum {
		return out, fmt.Errorf("quest clear source mismatch")
	}
	states, err := s.Store.Quests(ctx, role.AccountID, role.ID)
	if err != nil {
		return out, err
	}
	status := make(map[uint32]string, len(states))
	for _, q := range states {
		status[uint32(q.ID)] = q.Status
	}
	job := s.Professions.Professions[role.Profession].Job
	x := s.Index()
	curAwak := state.Awakening

	isClearableEntry := func(en *Entry, allowEpisode, allowSub, allowCurrentLevel bool) bool {
		if en == nil || en.ID == 0 || en.ID >= 40000 {
			return false
		}
		// Keep the character-filter gates (Unverified / GrowUsable) so a quest
		// belonging to another job or grow type is never cleared.
		if !en.GrowUsable || en.Unverified != "" || en.Repeatable != "" {
			return false
		}
		lvl := uint32(state.Level)
		if allowCurrentLevel {
			if en.MinimumLevel > lvl {
				return false
			}
		} else if en.MinimumLevel >= lvl {
			return false
		}
		if !characterEligible(en, job, state.Advancement, curAwak) {
			return false
		}
		switch en.Grade {
		case "[epic]":
			return true
		case "[episode]":
			return allowEpisode
		case "[sub]":
			return allowSub
		default:
			return false
		}
	}

	var toClear []storage.ForceCompleteQuestSpec
	queued := make(map[uint32]bool)

	var enqueue func(id uint32)
	enqueue = func(id uint32) {
		if id == 0 || id >= 40000 || status[id] == "completed" || queued[id] {
			return
		}
		en := x.Entries[id]
		if en == nil {
			return
		}
		queued[id] = true
		status[id] = "completed"
		if en.AwakeningReward > curAwak {
			curAwak = en.AwakeningReward
		}
		toClear = append(toClear, storage.ForceCompleteQuestSpec{
			ID:    uint16(id),
			Model: en.Model,
		})
		if en.Model == ClearNamedQuest {
			if d, ok := s.Catalog.Quests[id]; ok {
				for _, ref := range d.ObjectiveCells {
					childID := uint32(ref.Value)
					if childID > 0 && childID < 40000 && status[childID] != "completed" {
						enqueue(childID)
					}
				}
			}
		}
	}

	// Targeted path: clear the specific quest plus eligible incomplete
	// prerequisites and any accepted child quests linked to it.
	if targetQuestID != 0 {
		tid := uint32(targetQuestID)
		ten := x.Entries[tid]
		if isClearableEntry(ten, includeEpisode, true, true) && status[tid] != "completed" {
			visited := make(map[uint32]bool)
			var walkPrereqs func(id uint32)
			walkPrereqs = func(id uint32) {
				if id == 0 || id >= 40000 || visited[id] || status[id] == "completed" {
					return
				}
				visited[id] = true
				en := x.Entries[id]
				if !isClearableEntry(en, includeEpisode, true, true) {
					return
				}
				if len(en.PrerequisiteGroups) > 0 {
					for _, group := range en.PrerequisiteGroups {
						eligibleGroup := true
						for _, p := range group {
							if status[p] == "completed" {
								continue
							}
							if !isClearableEntry(x.Entries[p], includeEpisode, true, true) {
								eligibleGroup = false
								break
							}
						}
						if eligibleGroup {
							for _, p := range group {
								walkPrereqs(p)
							}
							break
						}
					}
				} else {
					for _, p := range en.Prerequisites {
						walkPrereqs(p)
					}
				}
				enqueue(id)
			}
			walkPrereqs(tid)
			// Also clear any currently accepted child quests whose parent is this target or in its cleared ancestry.
			for _, q := range states {
				if q.Status != "accepted" {
					continue
				}
				en := x.Entries[uint32(q.ID)]
				if en == nil {
					continue
				}
				if isClearableEntry(en, includeEpisode, true, true) &&
					(en.Links.Parent == targetQuestID || (en.Links.Parent != 0 && visited[uint32(en.Links.Parent)])) {
					enqueue(uint32(q.ID))
				}
			}
		}
	}

	// Full lower-level clear path (CMD 1449 only). A targeted request that
	// matched nothing must not escalate into clearing every lower-level chain.
	if targetQuestID == 0 {
		for {
			changed := false
			for _, id := range x.Ordered {
				if status[id] == "completed" {
					continue
				}
				en := x.Entries[id]
				if !isClearableEntry(en, includeEpisode, false, false) {
					continue
				}
				if !en.Links.Allows(func(qid uint16) string { return status[uint32(qid)] }) {
					continue
				}
				if status[id] == "accepted" || prerequisitesSatisfied(en, status) {
					enqueue(id)
					changed = true
				}
			}
			if !changed {
				break
			}
		}
		// Clean up any orphaned accepted [sub] quests whose parent is now completed.
		for _, q := range states {
			if q.Status != "accepted" {
				continue
			}
			qid := uint32(q.ID)
			if status[qid] == "completed" {
				continue
			}
			en := x.Entries[qid]
			if isClearableEntry(en, includeEpisode, true, false) && en.Links.Parent != 0 && status[uint32(en.Links.Parent)] == "completed" {
				enqueue(qid)
			}
		}
	}

	var targetAwak byte
	var addTP uint16
	var slotMask byte
	var unlockSPDiscount bool
	// Reconcile idempotent rewards from already-completed quests (never double-grant TP).
	for _, q := range states {
		if q.Status != "completed" {
			continue
		}
		d, ok := s.Catalog.Quests[uint32(q.ID)]
		if !ok {
			continue
		}
		aw, _, sm, sd := questClearStateEffects(d, q.ID)
		if aw > targetAwak {
			targetAwak = aw
		}
		slotMask |= sm
		if sd {
			unlockSPDiscount = true
		}
	}
	for _, spec := range toClear {
		d, ok := s.Catalog.Quests[uint32(spec.ID)]
		if !ok {
			continue
		}
		aw, tp, sm, sd := questClearStateEffects(d, spec.ID)
		if aw > targetAwak {
			targetAwak = aw
		}
		addTP += tp
		slotMask |= sm
		if sd {
			unlockSPDiscount = true
		}
	}

	var updateFn func(current storage.Character) (json.RawMessage, error)
	if targetAwak > state.Awakening || addTP > 0 || (slotMask != 0 && state.SlotExpansionMask&slotMask != slotMask) || ((targetAwak >= 3 || state.Awakening >= 3 || unlockSPDiscount) && !state.SPDiscountUnlocked) {
		updateFn = func(current storage.Character) (json.RawMessage, error) {
			next, gAw, gSD, gTP, gSM, uerr := applyQuestStateUpgrades(current.State, current.Profession, s.Learning, targetAwak, addTP, slotMask, unlockSPDiscount)
			if uerr != nil {
				return nil, uerr
			}
			out.Awakening = gAw
			out.SPDiscountUnlocked = gSD
			out.TP = gTP
			out.SlotExpansionMask = gSM
			return next, nil
		}
	}
	if len(toClear) == 0 && updateFn == nil {
		return out, nil
	}
	completed, updatedRole, err := s.Store.ForceCompleteQuestsWithState(ctx, role.AccountID, role.ID, toClear, s.Catalog.Source.Checksum, updateFn)
	if err != nil {
		return out, err
	}
	updatedRole.WireID = role.WireID
	out.Cleared = completed
	out.Role = updatedRole
	if _, err := s.RefreshLedger(ctx, updatedRole); err != nil {
		return out, err
	}
	return out, nil
}

// ReconcileCompletedRewards ensures that any character with already-completed
// Awakening, SP-discount, or slot-expansion quests has the corresponding flags
// reflected in character.State and obsolete awakening skills pruned/refunded.
// TP is intentionally never granted here so reconciliation is strictly idempotent.
func (s *Service) ReconcileCompletedRewards(ctx context.Context, role storage.Character) (storage.Character, bool, error) {
	if s == nil || s.Store == nil || role.ID <= 0 || role.ConfigVersion != s.Catalog.Source.Checksum {
		return role, false, nil
	}
	var state character.State
	if err := json.Unmarshal(role.State, &state); err != nil {
		return role, false, err
	}
	states, err := s.Store.Quests(ctx, role.AccountID, role.ID)
	if err != nil {
		return role, false, err
	}
	var targetAwak byte
	var slotMask byte
	var unlockSPDiscount bool
	for _, q := range states {
		if q.Status != "completed" {
			continue
		}
		d, ok := s.Catalog.Quests[uint32(q.ID)]
		if !ok {
			continue
		}
		aw, _, sm, sd := questClearStateEffects(d, q.ID)
		if aw > targetAwak {
			targetAwak = aw
		}
		slotMask |= sm
		if sd {
			unlockSPDiscount = true
		}
	}
	needsBaseTP := s.Learning != nil && state.Level >= 50 && state.TechniquePoints == [2]uint16{0, 0} && !character.HasLearnedTPSkills(s.Learning, role.Profession, state)
	var addTP uint16
	if needsBaseTP {
		addTP = character.BaseTPForLevel(state.Level)
	}
	needsCheck := targetAwak > state.Awakening ||
		(slotMask != 0 && state.SlotExpansionMask&slotMask != slotMask) ||
		((targetAwak >= 3 || state.Awakening >= 3 || unlockSPDiscount) && !state.SPDiscountUnlocked) ||
		addTP > 0
	if !needsCheck && s.Learning != nil {
		probe := state
		for i := range 2 {
			if len(state.LearnedSkills[i]) > 0 {
				cp := make(map[uint16]byte, len(state.LearnedSkills[i]))
				for k, v := range state.LearnedSkills[i] {
					cp[k] = v
				}
				probe.LearnedSkills[i] = cp
			}
			if len(state.SkillSlots[i]) > 0 {
				cp := make(map[uint16]uint16, len(state.SkillSlots[i]))
				for k, v := range state.SkillSlots[i] {
					cp[k] = v
				}
				probe.SkillSlots[i] = cp
			}
		}
		if len(state.TacticianRanks) > 0 {
			cp := make(map[uint16]map[int]int, len(state.TacticianRanks))
			for k, m := range state.TacticianRanks {
				sub := make(map[int]int, len(m))
				for rk, cost := range m {
					sub[rk] = cost
				}
				cp[k] = sub
			}
			probe.TacticianRanks = cp
		}
		if character.PruneIneligibleAwakeningSkills(s.Learning, role.Profession, &probe) {
			needsCheck = true
		}
	}
	if !needsCheck {
		return role, false, nil
	}
	changed := false
	_, updatedRole, err := s.Store.ForceCompleteQuestsWithState(ctx, role.AccountID, role.ID, nil, s.Catalog.Source.Checksum, func(current storage.Character) (json.RawMessage, error) {
		next, _, _, _, _, uerr := applyQuestStateUpgrades(current.State, current.Profession, s.Learning, targetAwak, addTP, slotMask, unlockSPDiscount)
		if uerr != nil {
			return nil, uerr
		}
		if len(next) > 0 {
			changed = true
		}
		return next, nil
	})
	if err != nil {
		return role, false, err
	}
	updatedRole.WireID = role.WireID
	return updatedRole, changed, nil
}
