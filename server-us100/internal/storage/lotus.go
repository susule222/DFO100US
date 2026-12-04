package storage

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const lotusStateTable = "us224_lotus_normal_candidate"
const lotusClearTable = "us224_lotus_normal_clear_candidate"

type LotusNormalAction uint8

const (
	LotusRead LotusNormalAction = iota
	LotusBegin
	LotusChoose
	LotusLeave
	LotusProperClear
)

type LotusNormalMutation struct {
	Action LotusNormalAction
	Now    time.Time
	Day    string
	Owner  string
	Side   uint32
	RunID  string
	Seed   [6]byte
	// InfiniteMode is set only for the paired lab's accepted dungeon clear.
	// Both quota ledgers commit or fail together.
	InfiniteMode *catalog.LegacyLotusMode
}

func lotusKey(account, id int64, season, version string) (string, error) {
	t, err := strconv.ParseInt(season, 10, 64)
	if account <= 0 || id <= 0 || len(version) != 64 || err != nil || t <= 0 || strconv.FormatInt(t, 10) != season {
		return "", fmt.Errorf("invalid Lotus actor, source or season")
	}
	return idKey(account) + "/" + season, nil
}

func validLotusID(value string) bool {
	if len(value) != 32 {
		return false
	}
	_, e := hex.DecodeString(value)
	return e == nil
}

// MutateLotusNormal persists quota, choice history and queued rewards. Once
// correct choices commit they do not depend on the bag having a free slot.
// Bonus entries accept only deduplicated settled dungeon runs, not wire args.
func (s *Store) MutateLotusNormal(ctx context.Context, account, id int64, version, season string,
	m catalog.LegacyLotusMode, op LotusNormalMutation,
) (progress events.LotusNormalState, passed bool, err error) {
	key, err := lotusKey(account, id, season, version)
	if err != nil || op.Action > LotusProperClear || op.Now.IsZero() {
		return progress, false, fmt.Errorf("invalid Lotus state request")
	}
	if _, err = time.Parse(time.DateOnly, op.Day); err != nil {
		return progress, false, fmt.Errorf("invalid Lotus day")
	}
	if op.InfiniteMode != nil && (op.Action != LotusProperClear || !events.ValidLotusInfiniteMode(*op.InfiniteMode) ||
		!validLotusID(version[:32]) || !validLotusID(version[32:])) {
		return progress, false, fmt.Errorf("invalid paired Lotus infinite credit")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		row, ok, e := charRowTx(tx, account, id, true)
		if e != nil {
			return e
		}
		if !ok || row.ConfigVersion != version {
			return fmt.Errorf("invalid Lotus character or source")
		}
		if _, e = tx.Get(lotusStateTable, key, &progress); e != nil {
			return e
		}
		before := progress
		progress.MoveDay(op.Day)
		if op.Day < progress.Day && op.Action != LotusRead {
			return fmt.Errorf("stale Lotus activity day")
		}
		switch op.Action {
		case LotusBegin, LotusChoose, LotusLeave:
			if !validLotusID(op.Owner) {
				return fmt.Errorf("invalid Lotus connection owner")
			}
			switch op.Action {
			case LotusBegin:
				var infinite events.LotusInfiniteState
				if _, e = tx.Get(lotusInfiniteTable, lotusInfiniteKey(version, season, account), &infinite); e != nil {
					return e
				}
				if infinite.Active.Actor != 0 && op.Now.UnixMilli() < infinite.Active.ExpiryMS {
					return fmt.Errorf("Lotus infinite attempt is already active")
				}
				e = progress.Begin(m, id, op.Owner, op.Now, op.Seed)
			case LotusChoose:
				passed, e = progress.Choose(m, id, op.Owner, op.Now, op.Side)
			case LotusLeave:
				progress.Leave(id, op.Owner)
			}
			if e != nil {
				return e
			}
		case LotusProperClear:
			if !validLotusID(op.RunID) {
				return fmt.Errorf("invalid Lotus dungeon receipt")
			}
			clearKey := key + "/" + op.RunID
			if _, exists := tx.Raw(lotusClearTable, clearKey); !exists {
				// Record an accepted clear even after the daily quota capped.
				// Otherwise replay after reset converts yesterday's clear
				// into a new-day entitlement.
				credited := progress.CreditProper(m)
				if e = tx.Put(lotusClearTable, clearKey, credited); e != nil {
					return e
				}
				// Do not turn an old normal-only receipt into fresh mode-2
				// credit merely by re-enabling the lab on a later day.
				if op.InfiniteMode != nil {
					if e = creditPairedLotusInfiniteClear(tx, lotusInfiniteKey(version, season, account), *op.InfiniteMode, op); e != nil {
						return e
					}
				}
			}
		}
		if before == progress {
			return nil
		}
		return tx.Put(lotusStateTable, key, progress)
	})
	if err != nil {
		return events.LotusNormalState{}, false, err
	}
	return
}

// DeliverLotusNormalReward atomically consumes a queued entitlement and
// writes the winning character's bag. Full bags and simultaneous requests
// cannot lose or duplicate the source reward.
func (s *Store) DeliverLotusNormalReward(ctx context.Context, account, id int64, version, season string,
	r []catalog.LegacyLotusReward, grant func(Character, catalog.LegacyLotusReward) (json.RawMessage, error),
) (role Character, changed bool, err error) {
	key, err := lotusKey(account, id, season, version)
	if err != nil || len(r) != events.LotusNormalRounds || grant == nil {
		return role, false, fmt.Errorf("invalid Lotus reward source")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		row, ok, e := charRowTx(tx, account, id, true)
		if e != nil {
			return e
		}
		if !ok || row.ConfigVersion != version {
			return fmt.Errorf("invalid Lotus reward character or source")
		}
		var progress events.LotusNormalState
		if _, e := tx.Get(lotusStateTable, key, &progress); e != nil {
			return e
		}
		slot, ready := progress.Pending(id)
		if !ready {
			return nil
		}
		role, e = row.character()
		if e != nil {
			return e
		}
		row.State, e = grant(role, r[slot])
		if e != nil {
			return e
		}
		if !json.Valid(row.State) {
			return fmt.Errorf("invalid Lotus reward inventory state")
		}
		if e = tx.Put("characters", idKey(id), row); e != nil {
			return e
		}
		progress.Awarded |= 1 << slot
		if e = tx.Put(lotusStateTable, key, progress); e != nil {
			return e
		}
		role.State, changed = row.State, true
		return nil
	})
	if err != nil {
		return Character{}, false, err
	}
	return
}

// OpenLotusFinalBox couples the character bag debit and Pixel potion with
// the account-space chip grant. The original winner can settle at most once
// per season, even after a reconnect or a competing item-use request.
func (s *Store) OpenLotusFinalBox(ctx context.Context, account, id int64, version, season string,
	open func(Character) (json.RawMessage, error),
) (role Character, chips uint32, err error) {
	key, err := lotusKey(account, id, season, version)
	if err != nil || open == nil {
		return role, 0, fmt.Errorf("invalid Lotus box settlement")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		row, ok, e := charRowTx(tx, account, id, true)
		if e != nil || !ok || row.ConfigVersion != version {
			if e != nil {
				return e
			}
			return fmt.Errorf("Lotus final box owner or source mismatch")
		}
		var st events.LotusNormalState
		if _, e = tx.Get(lotusStateTable, key, &st); e != nil {
			return e
		}
		const final = events.LotusNormalRounds - 1
		if st.Passed != events.LotusNormalRounds || st.Awarded != 0x3f || st.AwardTo[final] != id || st.BoxOpened || st.Tokens > 5 {
			return fmt.Errorf("Lotus final box is not an unopened reward owned by this actor")
		}
		role, e = row.character()
		if e != nil {
			return e
		}
		row.State, e = open(role)
		if e != nil {
			return e
		}
		if !json.Valid(row.State) {
			return fmt.Errorf("invalid Lotus box bag update")
		}
		if e = tx.Put("characters", idKey(id), row); e != nil {
			return e
		}
		st.BoxOpened, st.Tokens = true, st.Tokens+1
		if e = tx.Put(lotusStateTable, key, st); e != nil {
			return e
		}
		role.State, chips = row.State, st.Tokens
		return nil
	})
	if err != nil {
		return Character{}, 0, err
	}
	return
}
