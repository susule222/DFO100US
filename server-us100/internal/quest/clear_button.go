package quest

import (
	"context"
	"dfolan/internal/character"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
)

// ClearEligibleQuests marks eligible lower-level [epic] (and optionally
// [episode]) quests completed for the Clear Quest button ("清关任务").
//
// When targetQuestID != 0 and refers to an eligible lower-level quest, it
// completes that quest along with any incomplete eligible prerequisites and
// child quests. Otherwise (CMD 1449, CMD 1706, or non-specific targets), it
// clears all eligible lower-level epic chains currently accepted or reachable.
func (s *Service) ClearEligibleQuests(ctx context.Context, role storage.Character, targetQuestID uint16, includeEpisode bool) ([]uint16, error) {
	if s == nil || s.Store == nil {
		return nil, nil
	}
	var state character.State
	if err := json.Unmarshal(role.State, &state); err != nil {
		return nil, err
	}
	if role.ConfigVersion != s.Catalog.Source.Checksum {
		return nil, fmt.Errorf("quest clear source mismatch")
	}
	states, err := s.Store.Quests(ctx, role.AccountID, role.ID)
	if err != nil {
		return nil, err
	}
	status := make(map[uint32]string, len(states))
	for _, q := range states {
		status[uint32(q.ID)] = q.Status
	}
	job := s.Professions.Professions[role.Profession].Job
	x := s.Index()

	isClearableEntry := func(en *Entry, allowEpisode, allowSub bool) bool {
		if en == nil || en.ID == 0 || en.ID >= 40000 {
			return false
		}
		if !en.Implemented || !en.RewardUsable || !en.GrowUsable || en.Unverified != "" {
			return false
		}
		if en.MinimumLevel >= uint32(state.Level) {
			return false
		}
		if !characterEligible(en, job, state.Advancement, state.Awakening) {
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
		if isClearableEntry(ten, includeEpisode, true) && status[tid] != "completed" {
			visited := make(map[uint32]bool)
			var walkPrereqs func(id uint32)
			walkPrereqs = func(id uint32) {
				if id == 0 || id >= 40000 || visited[id] || status[id] == "completed" {
					return
				}
				visited[id] = true
				en := x.Entries[id]
				if !isClearableEntry(en, includeEpisode, true) {
					return
				}
				if len(en.PrerequisiteGroups) > 0 {
					for _, group := range en.PrerequisiteGroups {
						eligibleGroup := true
						for _, p := range group {
							if status[p] == "completed" {
								continue
							}
							if !isClearableEntry(x.Entries[p], includeEpisode, true) {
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
				if en.Links.Parent == targetQuestID || visited[uint32(q.ID)] {
					enqueue(uint32(q.ID))
				}
			}
		}
	}

	// Fallback / full lower-level clear path when nothing targeted was queued.
	if len(toClear) == 0 {
		for {
			changed := false
			for _, id := range x.Ordered {
				if status[id] == "completed" {
					continue
				}
				en := x.Entries[id]
				if !isClearableEntry(en, includeEpisode, false) {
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
			if isClearableEntry(en, includeEpisode, true) && en.Links.Parent != 0 && status[uint32(en.Links.Parent)] == "completed" {
				enqueue(qid)
			}
		}
	}

	if len(toClear) == 0 {
		return nil, nil
	}
	completed, err := s.Store.ForceCompleteQuests(ctx, role.AccountID, role.ID, toClear, s.Catalog.Source.Checksum)
	if err != nil {
		return nil, err
	}
	if _, err := s.RefreshLedger(ctx, role); err != nil {
		return completed, err
	}
	return completed, nil
}
