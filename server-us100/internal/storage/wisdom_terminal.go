package storage

import (
	"context"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

type wisdomReplayAdmissionReceipt struct {
	Dungeon uint32
	Tickets uint32
	FP      uint16
}

type wisdomReplayClearReceipt struct {
	Source  string
	Map     uint32
	Pillar  uint16
	Fixture uint16
}

const wisdomReplayClearTable = "us224_wisdom_replay_clear"

// CheckWisdomReplayPaidRun is a read-only guard before attaching a private
// room driver. Settlement checks the same receipt again inside its write.
func (s *Store) CheckWisdomReplayPaidRun(ctx context.Context, admission catalog.WisdomAdmissionSpec,
	scope events.WisdomTerminalScope,
) error {
	if !scope.Matches(admission.Source()) {
		return fmt.Errorf("invalid paid 4165 terminal scope")
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		return checkWisdomReplayPaidRun(ctx, tx, admission, scope, fmt.Sprintf("%d/%d/%s", scope.Account, scope.Role, scope.Run))
	})
}

func checkWisdomReplayPaidRun(ctx context.Context, tx *db100.Tx, admission catalog.WisdomAdmissionSpec,
	scope events.WisdomTerminalScope, key string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	row, own, err := charRowTx(tx, scope.Account, scope.Role, true)
	if err != nil {
		return err
	}
	if !own || row.ConfigVersion != scope.Source {
		return fmt.Errorf("Wisdom terminal owner or source mismatch")
	}
	var paid wisdomReplayAdmissionReceipt
	found, err := tx.Get(wisdomReplayAdmissionTable, key, &paid)
	if err != nil {
		return err
	}
	if !found || paid.Dungeon != catalog.WisdomDungeonID || paid.Tickets != admission.Tickets() || paid.FP < 1 || paid.FP > admission.Fatigue() {
		return fmt.Errorf("Wisdom terminal has no matching paid entry")
	}
	return nil
}

// CommitHistoricalWisdomReplayClear records exactly one proof-backed clear
// for the same paid run. No bag item, score, wallet credit, mail or ordinary
// quest completion is inferred from it.
func (s *Store) CommitHistoricalWisdomReplayClear(ctx context.Context, admission catalog.WisdomAdmissionSpec,
	clear events.WisdomTerminalClear,
) (bool, error) {
	return s.prepareWisdomReplayClear(ctx, admission, clear, nil)
}

// A prepare callback may stage isolated rows in the same paid-run
// transaction, but it must not send traffic or call back into the store.
func (s *Store) prepareWisdomReplayClear(ctx context.Context, admission catalog.WisdomAdmissionSpec,
	clear events.WisdomTerminalClear, prepare func(*db100.Tx, string) error,
) (bool, error) {
	scope, pillar, fixture, ok := clear.Facts()
	if !ok || pillar == fixture || !scope.Matches(admission.Source()) {
		return false, fmt.Errorf("invalid Wisdom terminal proof")
	}
	key := fmt.Sprintf("%d/%d/%s", scope.Account, scope.Role, scope.Run)
	var applied bool
	err := s.db.Mutate(func(tx *db100.Tx) error {
		if err := checkWisdomReplayPaidRun(ctx, tx, admission, scope, key); err != nil {
			return err
		}
		read := wisdomReplayClearReceipt{scope.Source, scope.Room, pillar, fixture}
		var previous wisdomReplayClearReceipt
		found, err := tx.Get(wisdomReplayClearTable, key, &previous)
		if err != nil {
			return err
		}
		if found {
			if previous != read {
				return fmt.Errorf("Wisdom terminal instance conflicts with committed clear")
			}
		} else {
			if err := tx.Put(wisdomReplayClearTable, key, read); err != nil {
				return err
			}
			applied = true
		}
		if prepare != nil {
			return prepare(tx, key)
		}
		return nil
	})
	return applied && err == nil, err
}
