package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"dfolan/internal/db100"
	"dfolan/internal/events"
)

// UpdateSummerAttendance shares progress across the account. A claim and its
// inventory add commit together, including when two characters try to claim
// concurrently. A failed bag add leaves the complete activity state retryable.
// clearRun identifies a settled, server-owned dungeon run, never a wire value.
func (s *Store) UpdateSummerAttendance(
	ctx context.Context, account, id int64, version, season, day, clearRun string,
	change func(*events.SummerAttendanceState, bool) (template uint32, creditedClear bool),
	grant func(Character, uint32) (json.RawMessage, error),
) (progress events.SummerAttendanceState, role Character, template uint32, err error) {
	return s.updateSummerAttendance(ctx, account, id, version, season, day, clearRun, change, grant, time.Time{})
}

// QueueSummerAttendanceMail records the claim and its source mail in one
// isolated transaction; the character bag is only written on collection.
func (s *Store) QueueSummerAttendanceMail(ctx context.Context, scope SummerMailScope, day string, now time.Time,
	change func(*events.SummerAttendanceState, bool) (uint32, bool),
) (events.SummerAttendanceState, uint32, error) {
	if !scope.validAt(now) || day != events.SummerAttendanceDay(scope.Start, now) {
		return events.SummerAttendanceState{}, 0, fmt.Errorf("invalid summer mail claim scope")
	}
	st, _, template, err := s.updateSummerAttendance(ctx, scope.Account, scope.Role, scope.Source,
		events.SummerSeasonKey(scope.Start), day, "", change, nil, now)
	return st, template, err
}

func (s *Store) updateSummerAttendance(
	ctx context.Context, account, id int64, version, season, day, clearRun string,
	change func(*events.SummerAttendanceState, bool) (template uint32, creditedClear bool),
	grant func(Character, uint32) (json.RawMessage, error), queuedAt time.Time,
) (progress events.SummerAttendanceState, role Character, template uint32, err error) {
	if err = ctx.Err(); err != nil {
		return
	}
	if account <= 0 || id <= 0 || season == "" || version == "" || change == nil {
		err = fmt.Errorf("invalid summer attendance mutation")
		return
	}
	const table = "us224_summer_attendance"
	const clearTable = "us224_summer_attendance_clears"
	key := idKey(account) + "/" + season
	err = s.db.Mutate(func(tx *db100.Tx) error {
		row, ok, e := charRowTx(tx, account, id, true)
		if e != nil {
			return e
		}
		if !ok {
			return ErrNoRows
		}
		if row.ConfigVersion != version {
			return fmt.Errorf("summer attendance source mismatch")
		}
		if _, e := tx.Get(table, key, &progress); e != nil {
			return e
		}
		before := progress
		if e := progress.RollOver(day); e != nil {
			return e
		}
		clearKey := key + "/" + clearRun
		cleared := false
		if clearRun != "" {
			_, cleared = tx.Raw(clearTable, clearKey)
		}
		var credited bool
		beforeClaim := progress
		template, credited = change(&progress, clearRun != "" && !cleared)
		if template != 0 && !queuedAt.IsZero() {
			if err := stageSummerMail(tx, account, id, version, season, day, queuedAt, beforeClaim, progress, template); err != nil {
				return err
			}
		} else if template != 0 {
			if grant == nil {
				return fmt.Errorf("summer attendance reward requires an inventory writer")
			}
			role, e = row.character()
			if e != nil {
				return e
			}
			row.State, e = grant(role, template)
			if e != nil {
				return e
			}
			if !json.Valid(row.State) {
				return fmt.Errorf("invalid summer attendance inventory state")
			}
			if e = tx.Put("characters", idKey(id), row); e != nil {
				return e
			}
			role.State = row.State
		}
		if credited && clearRun != "" && !cleared {
			if e := tx.Put(clearTable, clearKey, true); e != nil {
				return e
			}
		}
		if progress == before {
			return nil
		}
		return tx.Put(table, key, progress)
	})
	if err != nil {
		return events.SummerAttendanceState{}, Character{}, 0, err
	}
	return
}

// SummerAttendance reads a snapshot without changing dates or game data.
func (s *Store) SummerAttendance(account int64, start time.Time) (progress events.SummerAttendanceState, err error) {
	_, err = s.db.Get("us224_summer_attendance", idKey(account)+"/"+events.SummerSeasonKey(start), &progress)
	return
}
