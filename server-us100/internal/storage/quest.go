package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"dfolan/internal/db100"
)

type QuestState struct {
	ID            uint16 `json:"id"`
	Status        string `json:"status"`
	Progress      uint32 `json:"progress"`
	ConfigVersion string `json:"config_version"`
	ProgressModel string `json:"progress_model"`
	CompletedAt   string `json:"completed_at,omitempty"`
}

type questRow struct {
	CharacterID   int64   `json:"character_id"`
	QuestID       int     `json:"quest_id"`
	Status        string  `json:"status"`
	Progress      int64   `json:"progress"`
	ConfigVersion string  `json:"config_version"`
	ProgressModel string  `json:"progress_model"`
	AcceptedAt    string  `json:"accepted_at"`
	CompletedAt   *string `json:"completed_at,omitempty"`
}

func questKey(id int64, qid uint16) string { return idKey(id) + "/" + strconv.Itoa(int(qid)) }

func (s *Store) MigrateQuests(ctx context.Context) error { return nil }

type QuestLinks struct {
	Parent             uint16
	Conflicts          []uint16
	AcceptConflicts    []uint16
	PrerequisiteGroups [][]uint32
	Repeatable         string
}

func (l QuestLinks) allows(status func(uint16) string, allowCompletedParent bool) bool {
	if l.Parent != 0 {
		st := status(l.Parent)
		if st != "accepted" && (!allowCompletedParent || st != "completed") {
			return false
		}
	}
	for _, conflict := range l.Conflicts {
		if status(conflict) != "" {
			return false
		}
	}
	for _, conflict := range l.AcceptConflicts {
		if status(conflict) == "accepted" {
			return false
		}
	}
	return true
}

func (l QuestLinks) Allows(status func(uint16) string) bool {
	return l.allows(status, false)
}

// AllowsFinish permits submitting an already-accepted child quest after its
// sequential parent epic quest ([quest clear] [sub type] 2) finished first.
func (l QuestLinks) AllowsFinish(status func(uint16) string) bool {
	return l.allows(status, true)
}

func checkQuestLinksWith(tx *db100.Tx, char int64, version string, links []QuestLinks, allowCompletedParent bool) error {
	for _, l := range links {
		var lookupErr error
		ok := l.allows(func(id uint16) string {
			var q questRow
			found, e := tx.Get("character_quests", questKey(char, id), &q)
			if e != nil {
				lookupErr = e
			}
			if !found {
				return ""
			}
			if q.ConfigVersion != version {
				lookupErr = fmt.Errorf("linked quest requires migration")
			}
			return q.Status
		}, allowCompletedParent)
		if lookupErr != nil {
			return lookupErr
		}
		if !ok {
			return fmt.Errorf("parent or mutually exclusive quest condition not met")
		}
	}
	return nil
}

func checkQuestLinks(tx *db100.Tx, char int64, version string, links []QuestLinks) error {
	return checkQuestLinksWith(tx, char, version, links, false)
}

func checkQuestLinksForFinish(tx *db100.Tx, char int64, version string, links []QuestLinks) error {
	return checkQuestLinksWith(tx, char, version, links, true)
}

func (s *Store) AcceptQuest(ctx context.Context, account, characterID int64, qid uint16, version string, minLevel, maxLevel uint32, prerequisites []uint32, initial uint32, model string, links ...QuestLinks) (QuestState, error) {
	out := QuestState{ID: qid, Status: "accepted", ConfigVersion: version, Progress: initial, ProgressModel: model}
	if qid == 0 || qid == 65535 || len(version) != 64 || model == "" || model == "legacy-zero" {
		return out, errors.New("invalid quest")
	}
	e := s.db.Mutate(func(tx *db100.Tx) error {
		row, ok, e := charRowTx(tx, account, characterID, false)
		if e != nil {
			return e
		}
		if !ok {
			return ErrNoRows
		}
		if e := checkQuestLinks(tx, characterID, version, links); e != nil {
			return e
		}
		var state struct {
			Level uint32 `json:"level"`
		}
		if e = json.Unmarshal(row.State, &state); e != nil {
			return e
		}
		if state.Level < minLevel || state.Level > maxLevel {
			return errors.New("quest level condition not met")
		}
		var repeatable string
		for _, l := range links {
			if l.Repeatable != "" {
				repeatable = l.Repeatable
				break
			}
		}
		var existing questRow
		found, e := tx.Get("character_quests", questKey(characterID, qid), &existing)
		if e != nil {
			return e
		}
		if found {
			if existing.Status == "completed" {
				canRepeat := repeatable == "repeat"
				if !canRepeat && repeatable == "daily" {
					now := nowStamp()
					doneDate := ""
					if existing.CompletedAt != nil {
						doneDate = *existing.CompletedAt
					}
					if len(doneDate) < 10 || len(now) < 10 || doneDate[:10] != now[:10] {
						canRepeat = true
					}
				}
				if canRepeat {
					rec := questRow{CharacterID: characterID, QuestID: int(qid), Status: "accepted", Progress: int64(initial), ConfigVersion: version, ProgressModel: model, AcceptedAt: nowStamp()}
					out.Status, out.Progress, out.ConfigVersion, out.ProgressModel = "accepted", initial, version, model
					return tx.Put("character_quests", questKey(characterID, qid), rec)
				}
			}
			out.Status, out.Progress, out.ConfigVersion, out.ProgressModel =
				existing.Status, uint32(existing.Progress), existing.ConfigVersion, existing.ProgressModel
			if out.Status != "accepted" || out.ConfigVersion != version || out.ProgressModel != model {
				return errors.New("quest is completed or requires configuration migration")
			}
			return nil
		}
		var prereqGroups [][]uint32
		for _, l := range links {
			if len(l.PrerequisiteGroups) > 0 {
				prereqGroups = l.PrerequisiteGroups
				break
			}
		}
		if len(prereqGroups) > 0 {
			groupSatisfied := false
			var firstMissing uint32
			for _, group := range prereqGroups {
				allDone := true
				for _, pre := range group {
					var prior questRow
					ok, e := tx.Get("character_quests", questKey(characterID, uint16(pre)), &prior)
					if e != nil {
						return e
					}
					if !ok || prior.Status != "completed" {
						allDone = false
						if firstMissing == 0 {
							firstMissing = pre
						}
						break
					}
				}
				if allDone {
					groupSatisfied = true
					break
				}
			}
			if !groupSatisfied {
				return fmt.Errorf("prerequisite %d incomplete", firstMissing)
			}
		} else {
			for _, pre := range prerequisites {
				var prior questRow
				ok, e := tx.Get("character_quests", questKey(characterID, uint16(pre)), &prior)
				if e != nil {
					return e
				}
				if !ok || prior.Status != "completed" {
					return fmt.Errorf("prerequisite %d incomplete", pre)
				}
			}
		}
		rec := questRow{CharacterID: characterID, QuestID: int(qid), Status: "accepted", Progress: int64(initial), ConfigVersion: version, ProgressModel: model, AcceptedAt: nowStamp()}
		return tx.Put("character_quests", questKey(characterID, qid), rec)
	})
	return out, e
}

func (s *Store) AbandonQuest(ctx context.Context, account, characterID int64, qid uint16) error {
	return s.db.Mutate(func(tx *db100.Tx) error {
		if _, ok, e := charRowTx(tx, account, characterID, false); e != nil {
			return e
		} else if !ok {
			return errors.New("quest is not active for this character")
		}
		var r questRow
		key := questKey(characterID, qid)
		found, e := tx.Get("character_quests", key, &r)
		if e != nil {
			return e
		}
		if !found || r.Status != "accepted" {
			return errors.New("quest is not active for this character")
		}
		tx.Delete("character_quests", key)
		return nil
	})
}

// ForceCompleteQuestSpec names a quest to mark completed atomically via the
// Clear Quest button without granting combat or item-settlement side effects.
type ForceCompleteQuestSpec struct {
	ID    uint16
	Model string
}

// ForceCompleteQuests marks each specified quest completed inside a single
// transaction, skipping entries that are already completed or duplicated.
// Returns the quest IDs that transitioned to completed.
func (s *Store) ForceCompleteQuests(ctx context.Context, account, characterID int64, specs []ForceCompleteQuestSpec, version string) ([]uint16, error) {
	completed, _, err := s.ForceCompleteQuestsWithState(ctx, account, characterID, specs, version, nil)
	return completed, err
}

// ForceCompleteQuestsWithState marks each specified quest completed and
// optionally updates the character's JSON state atomically in one transaction.
// When specs is empty and updateState is non-nil, only the state update runs.
func (s *Store) ForceCompleteQuestsWithState(ctx context.Context, account, characterID int64, specs []ForceCompleteQuestSpec, version string, updateState func(current Character) (json.RawMessage, error)) ([]uint16, Character, error) {
	if len(specs) == 0 && updateState == nil {
		return nil, Character{}, nil
	}
	var completed []uint16
	var outRole Character
	err := s.db.Mutate(func(tx *db100.Tx) error {
		crow, ok, e := charRowTx(tx, account, characterID, true)
		if e != nil {
			return e
		} else if !ok {
			return ErrNoRows
		}
		stamp := nowStamp()
		seen := make(map[uint16]bool, len(specs))
		for _, spec := range specs {
			if spec.ID == 0 || seen[spec.ID] {
				continue
			}
			seen[spec.ID] = true
			key := questKey(characterID, spec.ID)
			var existing questRow
			found, e := tx.Get("character_quests", key, &existing)
			if e != nil {
				return e
			}
			if found && existing.Status == "completed" {
				continue
			}
			acceptedAt := existing.AcceptedAt
			if acceptedAt == "" {
				acceptedAt = stamp
			}
			rec := questRow{
				CharacterID:   characterID,
				QuestID:       int(spec.ID),
				Status:        "completed",
				Progress:      0,
				ConfigVersion: version,
				ProgressModel: spec.Model,
				AcceptedAt:    acceptedAt,
				CompletedAt:   &stamp,
			}
			if e := tx.Put("character_quests", key, rec); e != nil {
				return e
			}
			completed = append(completed, spec.ID)
		}
		role, e := crow.character()
		if e != nil {
			return e
		}
		if updateState != nil {
			newState, e := updateState(role)
			if e != nil {
				return e
			}
			if len(newState) > 0 {
				if !json.Valid(newState) {
					return errors.New("invalid updated character state")
				}
				crow.State = newState
				if e := tx.Put("characters", idKey(crow.ID), crow); e != nil {
					return e
				}
				role.State = newState
			}
		}
		outRole = role
		return nil
	})
	return completed, outRole, err
}

// DeleteCharacterQuests removes the specified quest rows (accepted or completed)
// for a character inside one transaction. Used by ExpertJob give-up ([clear quests]).
func (s *Store) DeleteCharacterQuests(ctx context.Context, account, characterID int64, questIDs []uint16) error {
	if len(questIDs) == 0 {
		return nil
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if _, ok, e := charRowTx(tx, account, characterID, false); e != nil {
			return e
		} else if !ok {
			return ErrNoRows
		}
		for _, qid := range questIDs {
			tx.Delete("character_quests", questKey(characterID, qid))
		}
		return nil
	})
}
