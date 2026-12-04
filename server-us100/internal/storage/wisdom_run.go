package storage

import (
	"context"
	"encoding/hex"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
)

// WisdomOwner is resolved by the server, not decoded from a client action.
type WisdomOwner struct {
	Account, Role  int64
	Source, Season string
}

// WisdomRunPeriod is supplied by the server's event clock. Advancing the period
// and committing a pickup must succeed or roll back together.
type WisdomRunPeriod struct {
	Day, Week string
}

func (s *Store) BeginWisdomRun(ctx context.Context, owner WisdomOwner, period WisdomRunPeriod, id events.WisdomRunID,
	channel uint32, now time.Time, rules catalog.LegacyWisdomRules, policy events.WisdomRunPolicy,
) (events.WisdomState, bool, error) {
	return s.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "begin-"+hex.EncodeToString(id[:]), func(state *events.WisdomState) error {
		if err := state.MovePeriod(period.Day, period.Week); err != nil {
			return err
		}
		return state.BeginRun(rules, policy, id, channel, now)
	})
}

func (s *Store) SettleWisdomRun(ctx context.Context, owner WisdomOwner, period WisdomRunPeriod, id events.WisdomRunID,
	now time.Time, rules catalog.LegacyWisdomRules,
) (events.WisdomState, bool, error) {
	return s.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "settle-"+hex.EncodeToString(id[:]), func(state *events.WisdomState) error {
		if err := state.MovePeriod(period.Day, period.Week); err != nil {
			return err
		}
		return state.SettleRun(rules, id, now)
	})
}

func (s *Store) AbortWisdomRun(ctx context.Context, owner WisdomOwner, id events.WisdomRunID) (events.WisdomState, bool, error) {
	return s.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "abort-"+hex.EncodeToString(id[:]), func(state *events.WisdomState) error {
		return state.AbortRun(id)
	})
}

// These automation methods are for an online candidate session/clock only.
// The caller owns the connection token and calls Stop on character/channel
// changes and logout; neither the token nor the run cursor is a wire input.
func (s *Store) StartWisdomAuto(ctx context.Context, who WisdomOwner, period WisdomRunPeriod, session, first events.WisdomRunID,
	channel uint32, at time.Time, rules catalog.LegacyWisdomRules, policy events.WisdomRunPolicy,
) (events.WisdomState, bool, error) {
	return s.MutateWisdomSimulator(ctx, who.Account, who.Role, who.Source, who.Season, "auto-begin-"+hex.EncodeToString(first[:]), func(st *events.WisdomState) error {
		if err := st.MovePeriod(period.Day, period.Week); err != nil {
			return err
		}
		return st.StartAutoRun(rules, policy, session, first, channel, at)
	})
}

func (s *Store) StartWisdomNative(ctx context.Context, who WisdomOwner, period WisdomRunPeriod, session, round events.WisdomRunID,
	at time.Time, rules catalog.LegacyWisdomRules, policy events.WisdomRunPolicy,
) (events.WisdomState, bool, error) {
	return s.MutateWisdomSimulator(ctx, who.Account, who.Role, who.Source, who.Season, "native-begin-"+hex.EncodeToString(round[:]), func(st *events.WisdomState) error {
		if err := st.MovePeriod(period.Day, period.Week); err != nil {
			return err
		}
		return st.StartNativeAutoRun(rules, policy, session, round, at)
	})
}

func (s *Store) AdvanceWisdomAuto(ctx context.Context, who WisdomOwner, period WisdomRunPeriod, session, current, next events.WisdomRunID,
	at time.Time, rules catalog.LegacyWisdomRules, policy events.WisdomRunPolicy,
) (events.WisdomState, bool, error) {
	return s.MutateWisdomSimulator(ctx, who.Account, who.Role, who.Source, who.Season, "auto-tick-"+hex.EncodeToString(current[:]), func(st *events.WisdomState) error {
		if err := st.MovePeriod(period.Day, period.Week); err != nil {
			return err
		}
		return st.AdvanceAutoRun(rules, policy, session, current, next, at)
	})
}

func (s *Store) StopWisdomAuto(ctx context.Context, who WisdomOwner, session, current events.WisdomRunID) (events.WisdomState, bool, error) {
	return s.MutateWisdomSimulator(ctx, who.Account, who.Role, who.Source, who.Season, "auto-stop-"+hex.EncodeToString(current[:]), func(st *events.WisdomState) error {
		return st.StopAutoRun(session, current)
	})
}

func (s *Store) PickWisdomAuto(ctx context.Context, who WisdomOwner, period WisdomRunPeriod, session, current events.WisdomRunID,
	at time.Time, rules catalog.LegacyWisdomRules,
) (events.WisdomState, uint32, catalog.WisdomItemID, bool, error) {
	return s.pickWisdomAuto(ctx, who, period, session, current, at, rules, nil)
}

// PrepareWisdomAutoPickup stages the local native replies in the same
// transaction as the drop, slivers, and mission counters. prepare is a pure
// local encoder; it must not issue packets or call back into storage.
func (s *Store) PrepareWisdomAutoPickup(ctx context.Context, who WisdomOwner, period WisdomRunPeriod, session, current events.WisdomRunID,
	at time.Time, rules catalog.LegacyWisdomRules, prepare func(events.WisdomState, uint32, catalog.WisdomItemID) error,
) (events.WisdomState, uint32, catalog.WisdomItemID, bool, error) {
	if prepare == nil {
		return events.WisdomState{}, 0, 0, false, fmt.Errorf("missing Wisdom pickup reply encoder")
	}
	return s.pickWisdomAuto(ctx, who, period, session, current, at, rules, prepare)
}

func (s *Store) pickWisdomAuto(ctx context.Context, who WisdomOwner, period WisdomRunPeriod, session, current events.WisdomRunID,
	at time.Time, rules catalog.LegacyWisdomRules, prepare func(events.WisdomState, uint32, catalog.WisdomItemID) error,
) (st events.WisdomState, slot uint32, drop catalog.WisdomItemID, applied bool, err error) {
	st, applied, err = s.MutateWisdomSimulator(ctx, who.Account, who.Role, who.Source, who.Season, "auto-pick-"+hex.EncodeToString(current[:]), func(st *events.WisdomState) error {
		if e := st.MovePeriod(period.Day, period.Week); e != nil {
			return e
		}
		var e error
		slot, drop, e = st.PickAutoRun(rules, session, current, at)
		if e == nil && prepare != nil {
			return prepare(*st, slot, drop)
		}
		return e
	})
	if err != nil || !applied {
		slot, drop = 0, 0
	}
	return
}
