package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

func (s *Store) editAradRoyal(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
	apply func(*db100.Tx, legacyPassScope, string, events.LegacyPassPeriod, *events.LegacyPassProgress) (bool, error),
) (p events.LegacyPassProgress, err error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 516 || flow.Royal == nil || !flow.Royal.Matches(flow.Rules) {
		return p, events.ErrLegacyPassClosed
	}
	scope := legacyPassScope{account, actor, 516, flow.Source, when.Season}
	key, err := scope.key()
	if err != nil {
		return p, err
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := scope.actorRow(tx); err != nil {
			return err
		}
		if _, err := tx.Get(legacyPassTable, key, &p); err != nil {
			return err
		}
		if p.Week > when.Week || p.RosterDay > when.Day {
			return fmt.Errorf("stale Royal pass period")
		}
		changed, err := apply(tx, scope, key, when, &p)
		if err != nil || !changed {
			return err
		}
		return tx.Put(legacyPassTable, key, p)
	})
	if err != nil {
		return events.LegacyPassProgress{}, err
	}
	return p, nil
}

// SelectRoyalAradPassCharacter only accepts IDs resolved server-side from an
// eligible roster and an expected prior binding taken from the same menu.
// Both roles' ownership and source are checked under the pass row mutation.
func (s *Store) SelectRoyalAradPassCharacter(ctx context.Context, flow LegacyPassFlow, account, actor, before, target int64,
	now time.Time,
) (events.LegacyPassProgress, error) {
	return s.editAradRoyal(ctx, flow, account, actor, now,
		func(tx *db100.Tx, scope legacyPassScope, _ string, _ events.LegacyPassPeriod, p *events.LegacyPassProgress) (bool, error) {
			scope.actor = target
			if _, err := scope.actorRow(tx); err != nil {
				return false, err
			}
			return p.SelectAradRoyal(*flow.Royal, before, target)
		})
}

// RecordRoyalAradPassClear is a narrow transactional settlement sink, not a
// packet handler. Do not call it for uncommitted settlements, simulated
// activity clears, or rank-only missions. The stable run ID is deduplicated
// at account level, so reselection cannot replay a previously credited run.
func (s *Store) RecordRoyalAradPassClear(ctx context.Context, flow LegacyPassFlow, account, actor int64,
	now time.Time, runID string, clear events.LegacyPassClear,
) (events.LegacyPassProgress, error) {
	if runID == "" || len(runID) > 128 || strings.Contains(runID, "/") || clear.DungeonID == 0 {
		return events.LegacyPassProgress{}, fmt.Errorf("invalid Royal settled run receipt")
	}
	return s.editAradRoyal(ctx, flow, account, actor, now,
		func(tx *db100.Tx, _ legacyPassScope, key string, when events.LegacyPassPeriod, p *events.LegacyPassProgress) (bool, error) {
			if !p.HasRoyalCharacter(actor) {
				return false, events.ErrLegacyPassUnbound
			}
			receipt := key + "/royal-clear-" + runID
			if _, exists := tx.Raw(legacyPassReceiptTable, receipt); exists {
				return false, nil
			}
			if !clear.Proper {
				return false, tx.Put(legacyPassReceiptTable, receipt, true)
			}
			if _, err := p.CreditMission(flow.Rules, actor, catalog.AradRoyalMissionGroup, 1, when.Season, when.Week, 1); err != nil {
				return false, err
			}
			return true, tx.Put(legacyPassReceiptTable, receipt, true)
		})
}
