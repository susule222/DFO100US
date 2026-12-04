package storage

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
)

type WisdomReplayAdmission struct {
	Run                         string
	Day                         string
	Limit                       uint16
	Worldmap, Dungeon, StartMap uint32
	Now                         time.Time
}

const wisdomReplayAdmissionTable = "us224_wisdom_replay_admission"

// AdmitHistoricalWisdomReplay is only called from the isolated replay.
// In the original dungeon at least one fatigue was required, and up to
// eight was spent on entry. Express is outside the supported historical path.
func (s *Store) AdmitHistoricalWisdomReplay(ctx context.Context, account, actor int64, spec catalog.WisdomAdmissionSpec, req WisdomReplayAdmission,
	spend func(Character, uint32) (json.RawMessage, error),
) (Character, FatigueState, error) {
	return s.admitHistoricalWisdomReplay(ctx, account, actor, spec, req, spend, nil)
}

// PrepareHistoricalWisdomEntry performs the same isolated transaction with a
// local fatigue packet encoder. The callback must not send or call storage.
func (s *Store) PrepareHistoricalWisdomEntry(ctx context.Context, account, actor int64, spec catalog.WisdomAdmissionSpec, req WisdomReplayAdmission,
	spend func(Character, uint32) (json.RawMessage, error), prepare func(FatigueState) error,
) (Character, FatigueState, error) {
	if prepare == nil {
		return Character{}, FatigueState{}, fmt.Errorf("missing Wisdom fatigue encoder")
	}
	return s.admitHistoricalWisdomReplay(ctx, account, actor, spec, req, spend, prepare)
}

func (s *Store) admitHistoricalWisdomReplay(ctx context.Context, account, actor int64, spec catalog.WisdomAdmissionSpec, req WisdomReplayAdmission,
	spend func(Character, uint32) (json.RawMessage, error), prepare func(FatigueState) error,
) (role Character, fp FatigueState, err error) {
	run, e := hex.DecodeString(req.Run)
	day, dayErr := time.Parse(time.DateOnly, req.Day)
	if spec.Source() == "" || account <= 0 || actor <= 0 || e != nil || len(run) != 16 || strings.ToLower(req.Run) != req.Run ||
		req.Now.IsZero() || dayErr != nil || day.Format(time.DateOnly) != req.Day || req.Limit == 0 || spend == nil ||
		req.Worldmap != catalog.WisdomDungeonWorldmap || req.Dungeon != catalog.WisdomDungeonID || req.StartMap != catalog.WisdomDungeonStart {
		return role, fp, fmt.Errorf("invalid historical Wisdom entry")
	}
	key := fmt.Sprintf("%d/%d/%s", account, actor, req.Run)
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, ok, err := charRowTx(tx, account, actor, true)
		if err != nil {
			return err
		}
		if !ok || row.ConfigVersion != spec.Source() {
			return fmt.Errorf("Wisdom entry role or source mismatch")
		}
		if _, seen := tx.Raw(wisdomReplayAdmissionTable, key); seen {
			return fmt.Errorf("Wisdom run already admitted")
		}
		var state struct {
			Level byte `json:"level"`
		}
		if err := json.Unmarshal(row.State, &state); err != nil || state.Level < spec.MinLevel() {
			return fmt.Errorf("Wisdom entry level not met")
		}
		var q questRow
		done, err := tx.Get("character_quests", questKey(actor, catalog.WisdomDungeonQuest), &q)
		if err != nil {
			return err
		}
		if !done || q.QuestID != int(catalog.WisdomDungeonQuest) || q.CharacterID != actor || q.ConfigVersion != spec.Source() || q.Status != "completed" {
			return fmt.Errorf("Wisdom entry quest not cleared")
		}
		var stored fatigueRow
		if _, err := tx.Get("character_fatigue", idKey(actor), &stored); err != nil {
			return err
		}
		if stored.Express || stored.Day > req.Day {
			return fmt.Errorf("unsupported Wisdom entry fatigue context")
		}
		charged := false
		fp, charged, err = consumeRoomFatigueTx(tx, account, actor, req.Day, req.Limit, req.Run, req.StartMap, spec.Fatigue(), req.Now, false)
		if err != nil {
			return err
		}
		if !charged || fp.LastCharged == 0 {
			return fmt.Errorf("Wisdom entry already charged")
		}
		role, err = row.character()
		if err != nil {
			return err
		}
		row.State, err = spend(role, spec.Tickets())
		if err != nil {
			return err
		}
		if !json.Valid(row.State) {
			return fmt.Errorf("invalid Wisdom ticket debit")
		}
		if prepare != nil {
			if err := prepare(fp.displayable()); err != nil {
				return err
			}
		}
		if err := tx.Put("characters", idKey(actor), row); err != nil {
			return err
		}
		role.State = row.State
		return tx.Put(wisdomReplayAdmissionTable, key, wisdomReplayAdmissionReceipt{req.Dungeon, spec.Tickets(), fp.LastCharged})
	})
	if err != nil {
		return Character{}, FatigueState{}, err
	}
	return role, fp.displayable(), nil
}
