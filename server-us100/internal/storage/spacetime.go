package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const spacetimeCandidateProgress = "us224_spacetime_candidate_progress"
const spacetimeCandidateReceipts = "us224_spacetime_candidate_receipts"

type SpacetimeMutation struct {
	Kind      string
	RunID     string
	DungeonID uint32
	StoryStep uint32
	Stage     uint8
}

type SpacetimeAdmission struct {
	RunID     string
	DungeonID uint32
	Stage     uint8
	Day       string
	Limit     uint16
	Room      uint32
	Cost      uint16
	Now       time.Time
}

func spacetimeProgressKey(account, character int64, season string) (string, error) {
	start, err := strconv.ParseInt(season, 10, 64)
	if err != nil || start <= 0 || strconv.FormatInt(start, 10) != season || account <= 0 || character <= 0 {
		return "", fmt.Errorf("invalid spacetime season or ownership")
	}
	return fmt.Sprintf("%d/%d/%s", account, character, season), nil
}

func (s *Store) ReadSpacetimeProgress(account, character int64, season string) (events.SpacetimeProgress, error) {
	key, err := spacetimeProgressKey(account, character, season)
	var state events.SpacetimeProgress
	if err != nil {
		return state, err
	}
	_, err = s.db.Get(spacetimeCandidateProgress, key, &state)
	return state, err
}

// AdmitSpacetimeRun commits the entry cost and native admission receipt as one
// transaction. A normal entry spends a ticket; an upgraded entry spends energy.
// The ticket callback edits the exact locked character row and performs no I/O.
func (s *Store) AdmitSpacetimeRun(ctx context.Context, account, character int64, version, season string,
	rules catalog.LegacySpacetimeRules, op SpacetimeAdmission, spendTicket func(Character) (json.RawMessage, error),
) (state events.SpacetimeProgress, role Character, fp FatigueState, err error) {
	key, err := spacetimeProgressKey(account, character, season)
	mode := spacetimeMode(rules, op.DungeonID)
	if err != nil || mode == "" || len(op.RunID) != 32 || strings.Contains(op.RunID, "/") || len(version) != 64 {
		return state, role, fp, fmt.Errorf("invalid spacetime admission")
	}
	receipt := key + "/" + mode + "/" + op.RunID
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		row, found, e := charRowTx(tx, account, character, true)
		if e != nil {
			return e
		}
		if !found || row.ConfigVersion != version {
			return fmt.Errorf("spacetime character ownership or source mismatch")
		}
		if _, exists := tx.Raw(spacetimeCandidateReceipts, receipt); exists {
			return fmt.Errorf("spacetime run already admitted")
		}
		if _, e = tx.Get(spacetimeCandidateProgress, key, &state); e != nil {
			return e
		}
		role, e = row.character()
		if e != nil {
			return e
		}
		paid := SpacetimeMutation{Kind: mode, RunID: op.RunID, DungeonID: op.DungeonID, Stage: op.Stage}
		if mode == "upgrade" {
			if e = state.AuthorizeSpacetimeRoute(rules, op.Stage, op.DungeonID); e != nil {
				return e
			}
			if op.DungeonID == catalog.SpacetimeFinalDungeon {
				q, _, qe := readSpacetimeQuestTx(tx, account, character, season, version)
				if qe != nil {
					return qe
				}
				if !q.CanEnterFinale(state, rules, op.Stage) {
					return fmt.Errorf("Spacetime finale requires active quest 12602 and this character's story progress")
				}
			}
			if e = state.SpendSpacetimeUpgrade(rules); e != nil {
				return e
			}
		} else {
			if spendTicket == nil {
				return fmt.Errorf("spacetime ticket writer unavailable")
			}
			row.State, e = spendTicket(role)
			if e != nil {
				return e
			}
			if !json.Valid(row.State) {
				return fmt.Errorf("invalid spacetime ticket debit")
			}
			if e = tx.Put("characters", idKey(character), row); e != nil {
				return e
			}
			role.State = row.State
		}
		var charged bool
		fp, charged, e = consumeRoomFatigueTx(tx, account, character, op.Day, op.Limit, op.RunID, op.Room, op.Cost, op.Now, true)
		if e != nil {
			return e
		}
		if !charged {
			return fmt.Errorf("spacetime fatigue admission already exists")
		}
		if e = tx.Put(spacetimeCandidateProgress, key, state); e != nil {
			return e
		}
		return tx.Put(spacetimeCandidateReceipts, receipt, paid)
	})
	if err != nil {
		return events.SpacetimeProgress{}, Character{}, FatigueState{}, err
	}
	return state, role, fp.displayable(), nil
}

// CommitSpacetimeProgress is the isolated candidate state engine. Its caller
// is responsible for the eligible-clear, native-route admission and completion
// checks; the client story slot is never used as a cleared dungeon.
// The candidate keys progress by character/season until source ownership
// semantics are independently established.
func (s *Store) CommitSpacetimeProgress(ctx context.Context, account, character int64, version, season string,
	rules catalog.LegacySpacetimeRules, op SpacetimeMutation) (events.SpacetimeProgress, bool, error) {
	var state events.SpacetimeProgress
	key, err := spacetimeProgressKey(account, character, season)
	if err != nil || len(op.RunID) != 32 || strings.Contains(op.RunID, "/") {
		return state, false, fmt.Errorf("invalid spacetime receipt identity")
	}
	if op.Kind != "charge" && op.Kind != "story" {
		return state, false, fmt.Errorf("unknown spacetime state mutation")
	}
	receipt := key + "/" + op.Kind + "/" + op.RunID
	applied := false
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		row, ok, e := charRowTx(tx, account, character, true)
		if e != nil {
			return e
		}
		if !ok || len(version) != 64 || row.ConfigVersion != version {
			return fmt.Errorf("spacetime character ownership or source mismatch")
		}
		if _, e := tx.Get(spacetimeCandidateProgress, key, &state); e != nil {
			return e
		}
		var prior SpacetimeMutation
		found, e := tx.Get(spacetimeCandidateReceipts, receipt, &prior)
		if e != nil {
			return e
		}
		if found {
			if prior != op {
				return fmt.Errorf("conflicting spacetime receipt")
			}
			return nil
		}
		switch op.Kind {
		case "charge":
			if spacetimeMode(rules, op.DungeonID) != "normal" {
				return fmt.Errorf("only normal Spacetime routes can charge upgrade energy")
			}
			var paidRun SpacetimeMutation
			paid, readErr := tx.Get(spacetimeCandidateReceipts, key+"/normal/"+op.RunID, &paidRun)
			if readErr != nil {
				return readErr
			}
			if !paid || paidRun.Kind != "normal" || paidRun.DungeonID != op.DungeonID || paidRun.Stage != op.Stage {
				return fmt.Errorf("Spacetime normal clear has no matching ticket debit")
			}
			e = state.ChargeSpacetime(rules)
		case "story":
			var paidRun SpacetimeMutation
			paid, readErr := tx.Get(spacetimeCandidateReceipts, key+"/upgrade/"+op.RunID, &paidRun)
			if readErr != nil {
				return readErr
			}
			if !paid || paidRun.DungeonID != op.DungeonID || paidRun.Stage != op.Stage {
				return fmt.Errorf("spacetime story route has no matching upgrade debit")
			}
			if op.DungeonID == catalog.SpacetimeFinalDungeon {
				q, qKey, qe := readSpacetimeQuestTx(tx, account, character, season, version)
				if qe != nil {
					return qe
				}
				if op.StoryStep != catalog.SpacetimeFinalStoryStep || !q.CanEnterFinale(state, rules, op.Stage) {
					return fmt.Errorf("Spacetime finale clear cannot complete quest 12602")
				}
				q.Finale = events.SpacetimeQuestReady
				if e = tx.Put(spacetimeQuestTable, qKey, q); e != nil {
					return e
				}
			}
			e = state.CompleteSpacetimeStory(rules, op.Stage, op.StoryStep, op.DungeonID)
		}
		if e != nil {
			return e
		}
		if e := tx.Put(spacetimeCandidateProgress, key, state); e != nil {
			return e
		}
		if e := tx.Put(spacetimeCandidateReceipts, receipt, op); e != nil {
			return e
		}
		applied = true
		return nil
	})
	if err != nil {
		return events.SpacetimeProgress{}, false, err
	}
	return state, applied, nil
}

func spacetimeMode(rules catalog.LegacySpacetimeRules, dungeon uint32) string {
	for _, r := range rules.Routes {
		if r.ID == dungeon {
			return r.Band
		}
	}
	return ""
}
