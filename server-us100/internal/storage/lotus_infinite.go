package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const lotusInfiniteTable = "us224_lotus_infinite_candidate"
const lotusInfiniteClearTable = "us224_lotus_infinite_clear_candidate"

type LotusInfiniteMutation struct {
	Action LotusNormalAction
	Now    time.Time
	Day    string
	Owner  string
	Side   uint32
	RunID  string
	Seed   [events.LotusInfiniteQuestions]byte
}

// LotusInfiniteCursor is the trusted replay's current answer boundary. A
// native CMD681 choice carries only a side and cannot supply this cursor.
type LotusInfiniteCursor struct {
	AttemptID uint64
	Answered  uint8
}

func lotusInfiniteKey(version, season string, account int64) string {
	return version + "/" + season + "/" + idKey(account)
}

// MutateLotusInfinite is a storage API. The isolated world lab uses the
// cursor-checked PrepareLotusInfiniteReplay for popup mutations.
func (s *Store) MutateLotusInfinite(ctx context.Context, account, id int64, version, season string,
	m catalog.LegacyLotusMode, op LotusInfiniteMutation,
) (events.LotusInfiniteState, bool, bool, error) {
	return s.mutateLotusInfinite(ctx, account, id, version, season, m, op, nil, nil)
}

func creditLotusInfiniteClear(tx *db100.Tx, key, runID string, m catalog.LegacyLotusMode, st *events.LotusInfiniteState) error {
	if !validLotusID(runID) {
		return fmt.Errorf("invalid Lotus infinite dungeon receipt")
	}
	clearKey := key + "/" + runID
	if _, exists := tx.Raw(lotusInfiniteClearTable, clearKey); exists {
		return nil
	}
	return tx.Put(lotusInfiniteClearTable, clearKey, st.CreditProper(m))
}

func creditPairedLotusInfiniteClear(tx *db100.Tx, key string, m catalog.LegacyLotusMode, op LotusNormalMutation) error {
	var st events.LotusInfiniteState
	if _, err := tx.Get(lotusInfiniteTable, key, &st); err != nil {
		return err
	}
	if op.Day < st.Day {
		return fmt.Errorf("stale paired Lotus infinite activity day")
	}
	before := st
	// A dungeon receipt changes quota, not the timing of another actor's popup.
	st.MoveDay(op.Day)
	if err := creditLotusInfiniteClear(tx, key, op.RunID, m, &st); err != nil {
		return err
	}
	if st == before {
		return nil
	}
	return tx.Put(lotusInfiniteTable, key, st)
}

// PrepareLotusInfiniteReplay checks the attempt and round inside the same
// transaction that mutates them. prepare is a local encoder: it neither sends
// packets nor calls storage while the transaction is open.
func (s *Store) PrepareLotusInfiniteReplay(ctx context.Context, account, id int64, version, season string,
	m catalog.LegacyLotusMode, op LotusInfiniteMutation, cursor *LotusInfiniteCursor,
	prepare func(events.LotusInfiniteState, bool, bool) error,
) error {
	if prepare == nil || !validLotusID(op.Owner) {
		return fmt.Errorf("invalid Lotus infinite replay action or cursor")
	}
	switch op.Action {
	case LotusBegin:
		if cursor != nil {
			return fmt.Errorf("Lotus infinite start cannot carry a previous round cursor")
		}
	case LotusChoose, LotusLeave:
		if cursor == nil || cursor.AttemptID == 0 || cursor.Answered >= events.LotusInfiniteQuestions {
			return fmt.Errorf("Lotus infinite choice or leave needs a valid replay cursor")
		}
	default:
		return fmt.Errorf("unsupported Lotus infinite replay action")
	}
	_, _, _, err := s.mutateLotusInfinite(ctx, account, id, version, season, m, op, cursor, prepare)
	return err
}

func (s *Store) mutateLotusInfinite(ctx context.Context, account, id int64, version, season string,
	m catalog.LegacyLotusMode, op LotusInfiniteMutation, cursor *LotusInfiniteCursor,
	prepare func(events.LotusInfiniteState, bool, bool) error,
) (st events.LotusInfiniteState, correct, ended bool, err error) {
	normalKey, err := lotusKey(account, id, season, version)
	if err != nil || !validLotusID(version[:32]) ||
		!validLotusID(version[32:]) || !events.ValidLotusInfiniteMode(m) || op.Action > LotusProperClear || op.Now.IsZero() {
		return st, false, false, fmt.Errorf("invalid Lotus infinite state request")
	}
	if _, err = time.Parse(time.DateOnly, op.Day); err != nil {
		return st, false, false, fmt.Errorf("invalid Lotus infinite activity day")
	}
	key := lotusInfiniteKey(version, season, account)
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, ok, err := charRowTx(tx, account, id, true)
		if err != nil {
			return err
		}
		if !ok || row.ConfigVersion != version {
			return fmt.Errorf("invalid Lotus infinite character or source")
		}
		if _, err = tx.Get(lotusInfiniteTable, key, &st); err != nil {
			return err
		}
		// The original client can send action 5 again on its result/retry
		// path. This is an idempotent close of only the current closed
		// attempt, not permission to close a newer one or change the day.
		if op.Action == LotusLeave && cursor != nil && st.Active.Actor == 0 &&
			st.AttemptID == cursor.AttemptID && op.Day >= st.Day &&
			st.Closed == (events.LotusInfiniteClosedAttempt{AttemptID: cursor.AttemptID, Actor: id, Owner: op.Owner}) {
			return prepare(st, false, false)
		}
		if cursor != nil && (st.AttemptID != cursor.AttemptID || st.Score != cursor.Answered ||
			st.Active.Actor != id || st.Active.Owner != op.Owner) {
			return fmt.Errorf("stale Lotus infinite attempt, round or owner")
		}
		prev := st
		if op.Action != LotusChoose && op.Day >= st.Day {
			ended = st.Expire(op.Now)
		}
		st.MoveDay(op.Day)
		if op.Day < st.Day && op.Action != LotusRead {
			return fmt.Errorf("stale Lotus infinite activity day")
		}
		switch op.Action {
		case LotusBegin, LotusChoose, LotusLeave:
			if !validLotusID(op.Owner) {
				return fmt.Errorf("invalid Lotus infinite attempt owner")
			}
			switch op.Action {
			case LotusBegin:
				var normal events.LotusNormalState
				if _, err = tx.Get(lotusStateTable, normalKey, &normal); err != nil {
					return err
				}
				if normal.Active.Actor != 0 && op.Now.UnixMilli() < normal.Active.ExpiryMS {
					return fmt.Errorf("Lotus normal attempt is already active")
				}
				err = st.Begin(m, id, op.Owner, op.Now, op.Seed)
			case LotusChoose:
				correct, ended, err = st.Choose(m, id, op.Owner, op.Now, op.Side)
			case LotusLeave:
				st.Leave(id, op.Owner)
			}
			if err != nil {
				return err
			}
		case LotusProperClear:
			if err = creditLotusInfiniteClear(tx, key, op.RunID, m, &st); err != nil {
				return err
			}
		}
		if prepare != nil {
			if err := prepare(st, correct, ended); err != nil {
				return err
			}
		}
		if prev == st {
			return nil
		}
		return tx.Put(lotusInfiniteTable, key, st)
	})
	if err != nil {
		return events.LotusInfiniteState{}, false, false, err
	}
	return
}

// SettledLotusInfiniteAttempt reads the latest settlement only for its owning
// character, including after a reconnect. Another role may see the shared best
// on the home screen, but must not consume the previous role's round result.
// This candidate read is not a network route and does not tick/expire a run.
func (s *Store) SettledLotusInfiniteAttempt(ctx context.Context, account, id int64, version, season string, attemptID uint64) (result events.LotusInfiniteResult, found bool, err error) {
	if _, e := lotusKey(account, id, season, version); e != nil || !validLotusID(version[:32]) ||
		!validLotusID(version[32:]) || attemptID == 0 {
		return result, false, fmt.Errorf("invalid Lotus infinite settlement scope")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, ok, err := charRowTx(tx, account, id, true)
		if err != nil || !ok || row.ConfigVersion != version {
			return err
		}
		var st events.LotusInfiniteState
		if ok, err = tx.Get(lotusInfiniteTable, lotusInfiniteKey(version, season, account), &st); err != nil || !ok {
			return err
		}
		if st.LastResult.AttemptID == attemptID && st.LastResult.CharacterID == id {
			result, found = st.LastResult, true
		}
		return nil
	})
	if err != nil {
		return events.LotusInfiniteResult{}, false, err
	}
	return
}

// LotusInfiniteRanking returns only the best for each participating account
// in an isolated source/season. The sort is stable across repeated reads and
// reconnects; the internal account ID and answer bytes are not returned.
func (s *Store) LotusInfiniteRanking(ctx context.Context, version, season string, limit int) ([]events.LotusInfiniteBest, error) {
	rows, err := s.lotusInfiniteRankRows(ctx, version, season, limit)
	if err != nil {
		return nil, err
	}
	out := make([]events.LotusInfiniteBest, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.best)
	}
	return out, nil
}

type lotusInfiniteRankRow struct {
	account int64
	best    events.LotusInfiniteBest
}

func (s *Store) lotusInfiniteRankRows(ctx context.Context, version, season string, limit int) ([]lotusInfiniteRankRow, error) {
	if _, e := lotusKey(1, 1, season, version); e != nil || !validLotusID(version[:32]) ||
		!validLotusID(version[32:]) || limit < 1 || limit > 100 {
		return nil, fmt.Errorf("invalid Lotus infinite ranking scope")
	}
	prefix := version + "/" + season + "/"
	rows := make([]lotusInfiniteRankRow, 0, limit)
	var err error
	s.db.Each(lotusInfiniteTable, func(key string, raw json.RawMessage) bool {
		if err = ctx.Err(); err != nil {
			return false
		}
		if !strings.HasPrefix(key, prefix) {
			return true
		}
		accountPart := strings.TrimPrefix(key, prefix)
		account, e := strconv.ParseInt(accountPart, 10, 64)
		if e != nil || account <= 0 || strconv.FormatInt(account, 10) != accountPart {
			err = fmt.Errorf("invalid persisted Lotus ranking owner")
			return false
		}
		var st events.LotusInfiniteState
		if err = json.Unmarshal(raw, &st); err != nil {
			return false
		}
		b := st.Best
		if b.Score > 0 && b.Score <= events.LotusInfiniteQuestions && b.CharacterID > 0 && b.AchievedMS > 0 {
			rows = append(rows, lotusInfiniteRankRow{account, b})
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(aRow, bRow lotusInfiniteRankRow) int {
		a, b := aRow.best, bRow.best
		if a.Score != b.Score {
			return int(b.Score) - int(a.Score)
		}
		if a.AchievedMS != b.AchievedMS {
			if a.AchievedMS < b.AchievedMS {
				return -1
			}
			return 1
		}
		if a.CharacterID < b.CharacterID {
			return -1
		}
		if a.CharacterID > b.CharacterID {
			return 1
		}
		return 0
	})
	return rows[:min(len(rows), limit)], nil
}

// LotusPublicRank is the three JSON columns from eventrankingsystem.etc.
// It deliberately omits connection, character/account IDs and time.
type LotusPublicRank struct {
	Rank          int    `json:"rank"`
	AdventureName string `json:"adventureName"`
	Stage         uint8  `json:"stage"`
}

func (s *Store) LotusPublicRanking(ctx context.Context, version, season string, exactName string) ([]LotusPublicRank, error) {
	rows, err := s.lotusInfiniteRankRows(ctx, version, season, 100)
	if err != nil {
		return nil, err
	}
	out := make([]LotusPublicRank, 0, len(rows))
	rank := 0
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var club struct {
			Name    string `json:"club_name"`
			NameRaw []byte `json:"club_name_raw"`
		}
		found, err := s.db.Get("adventure_club_v224", idKey(row.account), &club)
		if err != nil {
			return nil, err
		}
		clubName := club.Name
		if len(club.NameRaw) > 0 {
			clubName = string(club.NameRaw)
		}
		// Nameless accounts are not public, and are never represented by
		// another identifier or a guessed name.
		if !found || clubName == "" {
			continue
		}
		rank++
		if exactName != "" && clubName != exactName {
			continue
		}
		out = append(out, LotusPublicRank{Rank: rank, AdventureName: clubName, Stage: row.best.Score})
	}
	return out, nil
}
