package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dfolan/internal/db100"
)

const HalloweenDailyGoal uint32 = 20
const CampfireDailyGoal uint32 = 5
const halloweenDailyTable = "us224_halloween_daily"
const halloweenDailyKills = "us224_halloween_daily_kills"

var ErrHalloweenDailyNotReady = errors.New("Halloween daily wisp mission is not ready to claim")

type HalloweenDailyState struct {
	Day     string `json:"day"`
	Wisps   uint32 `json:"wisps"`
	Claimed bool   `json:"claimed"`
	Embers  uint32 `json:"embers,omitempty"`
}

func (s *Store) HalloweenDailyProgress(account int64, season, day string) (HalloweenDailyState, error) {
	key, err := halloweenAccountKey(account, season)
	if err != nil {
		return HalloweenDailyState{}, err
	}
	if _, err = time.Parse(time.DateOnly, day); err != nil {
		return HalloweenDailyState{}, err
	}
	var state HalloweenDailyState
	if _, err = s.db.Get(halloweenDailyTable, key, &state); err != nil {
		return HalloweenDailyState{}, err
	}
	if state.Day > day {
		return HalloweenDailyState{}, fmt.Errorf("Halloween day went backwards")
	}
	if state.Day != day {
		state = HalloweenDailyState{Day: day}
	}
	return state, nil
}

// CreditHalloweenWisp accepts a caller-verified, server-spawned entity.
// The receipt does not include the day, so one death cannot be counted on
// both sides of the reset or after changing characters.
func (s *Store) CreditHalloweenWisp(ctx context.Context, account, character int64, version, season, day, run string, entity uint16) (HalloweenDailyState, error) {
	key, err := halloweenAccountKey(account, season)
	if err != nil {
		return HalloweenDailyState{}, err
	}
	if _, err = time.Parse(time.DateOnly, day); err != nil {
		return HalloweenDailyState{}, err
	}
	if run == "" || len(run) > 100 || strings.Contains(run, "/") || entity == 0 || entity == 65535 {
		return HalloweenDailyState{}, fmt.Errorf("invalid Halloween wisp receipt")
	}
	rkey := fmt.Sprintf("%s/%s/%d", key, run, entity)
	var state HalloweenDailyState
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := checkHalloweenCharacter(tx, account, character, version); err != nil {
			return err
		}
		if _, err := tx.Get(halloweenDailyTable, key, &state); err != nil {
			return err
		}
		if state.Day > day {
			return fmt.Errorf("Halloween day went backwards")
		}
		if state.Day != day {
			state = HalloweenDailyState{Day: day}
		}
		if _, seen := tx.Raw(halloweenDailyKills, rkey); seen {
			return nil
		}
		if err := tx.Put(halloweenDailyKills, rkey, true); err != nil {
			return err
		}
		if state.Wisps >= HalloweenDailyGoal || state.Claimed {
			return nil
		}
		state.Wisps++
		return tx.Put(halloweenDailyTable, key, state)
	})
	if err != nil {
		return HalloweenDailyState{}, err
	}
	return state, nil
}

// CreditCampfireEmber records one Event 157 EventObject ("余火", monster 500000292)
// dungeon encounter for the current account and day, capped at CampfireDailyGoal (5)
// and deduplicated per dungeon run ID so revisiting a room cannot double-charge.
func (s *Store) CreditCampfireEmber(ctx context.Context, account, character int64, version, season, day, run string) (HalloweenDailyState, bool, error) {
	key, err := halloweenAccountKey(account, season)
	if err != nil {
		return HalloweenDailyState{}, false, err
	}
	if _, err = time.Parse(time.DateOnly, day); err != nil {
		return HalloweenDailyState{}, false, err
	}
	if run == "" || len(run) > 100 || strings.Contains(run, "/") {
		return HalloweenDailyState{}, false, fmt.Errorf("invalid Campfire ember receipt")
	}
	rkey := fmt.Sprintf("%s/ember/%s", key, run)
	var state HalloweenDailyState
	var applied bool
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := checkHalloweenCharacter(tx, account, character, version); err != nil {
			return err
		}
		if _, err := tx.Get(halloweenDailyTable, key, &state); err != nil {
			return err
		}
		if state.Day > day {
			return fmt.Errorf("Halloween day went backwards")
		}
		if state.Day != day {
			state = HalloweenDailyState{Day: day}
		}
		if _, seen := tx.Raw(halloweenDailyKills, rkey); seen {
			return nil
		}
		if state.Embers >= CampfireDailyGoal {
			return nil
		}
		if err := tx.Put(halloweenDailyKills, rkey, true); err != nil {
			return err
		}
		state.Embers++
		applied = true
		return tx.Put(halloweenDailyTable, key, state)
	})
	if err != nil {
		return HalloweenDailyState{}, false, err
	}
	return state, applied, nil
}

// ClaimHalloweenDaily gives exactly one native entry ticket while marking
// the account daily claimed. Failed or concurrent claims cannot burn progress
// or mint a second ticket.
func (s *Store) ClaimHalloweenDaily(ctx context.Context, account, character int64, version, season, day string) (HalloweenDailyState, uint32, bool, error) {
	key, err := halloweenAccountKey(account, season)
	if err != nil {
		return HalloweenDailyState{}, 0, false, err
	}
	if _, err = time.Parse(time.DateOnly, day); err != nil {
		return HalloweenDailyState{}, 0, false, err
	}
	var state HalloweenDailyState
	var tickets uint32
	var applied bool
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := checkHalloweenCharacter(tx, account, character, version); err != nil {
			return err
		}
		if _, err := tx.Get(halloweenDailyTable, key, &state); err != nil {
			return err
		}
		if state.Day != day || state.Wisps < HalloweenDailyGoal {
			return ErrHalloweenDailyNotReady
		}
		if _, err := tx.Get(halloweenTicketsTable, key, &tickets); err != nil {
			return err
		}
		if state.Claimed {
			return nil
		}
		if tickets >= MaxHalloweenTickets {
			return fmt.Errorf("Halloween ticket balance is full")
		}
		state.Claimed = true
		tickets++
		if err := tx.Put(halloweenTicketsTable, key, tickets); err != nil {
			return err
		}
		if err := tx.Put(halloweenDailyTable, key, state); err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err != nil {
		return HalloweenDailyState{}, 0, false, err
	}
	return state, tickets, applied, nil
}
