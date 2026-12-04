package storage

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"

	"dfolan/internal/db100"
	"dfolan/internal/events"
)

// V2 keeps the shared simulator inventory and the upgrade that gives it
// capacity in one atomic account/season row. The remaining simulator economy
// follows that scope as a candidate rule; it does not imply native proof.
// Do not implicitly merge the never-deployed per-character V1 prototypes.
const wisdomAccountTable = "us224_wisdom_simulator_account_candidate"
const wisdomAccountLedger = "us224_wisdom_simulator_account_receipts"

type wisdomAccountRow struct {
	State   events.WisdomState
	RunRole int64
}

// MutateWisdomSimulator keeps equipment/stats and receipts scoped to source,
// season and account, but a live farming cursor belongs to exactly one
// character. The real character row is only checked for ownership. This
// method is for the isolated backend and has no wire dispatcher.
func (s *Store) MutateWisdomSimulator(ctx context.Context, account, role int64, source, season, receipt string,
	update func(*events.WisdomState) error,
) (state events.WisdomState, applied bool, err error) {
	var edit func(*db100.Tx, characterRow, *events.WisdomState) error
	if update != nil {
		edit = func(_ *db100.Tx, _ characterRow, st *events.WisdomState) error { return update(st) }
	}
	return s.mutateWisdomAccount(ctx, account, role, source, season, receipt, edit)
}

func (s *Store) mutateWisdomAccount(ctx context.Context, account, role int64, source, season, receipt string,
	update func(*db100.Tx, characterRow, *events.WisdomState) error,
) (state events.WisdomState, applied bool, err error) {
	_, err = spacetimeProgressKey(account, role, season)
	decoded, malformed := hex.DecodeString(source)
	if err != nil || malformed != nil || len(decoded) != 32 || len(receipt) > 120 || strings.Contains(receipt, "/") ||
		(update != nil && receipt == "") || (update == nil && receipt != "") {
		return state, false, fmt.Errorf("invalid Wisdom Simulator ownership or receipt")
	}
	key := source + "/" + season + "/" + idKey(account)
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		c, ok, e := charRowTx(tx, account, role, true)
		if e != nil {
			return e
		}
		if !ok || c.ConfigVersion != source {
			return fmt.Errorf("Wisdom Simulator character or source mismatch")
		}
		var row wisdomAccountRow
		if _, e = tx.Get(wisdomAccountTable, key, &row); e != nil {
			return e
		}
		if row.RunRole < 0 || (row.State.ActiveRun != nil) != (row.RunRole > 0) {
			return fmt.Errorf("invalid Wisdom Simulator active run owner")
		}
		state = row.State
		if row.RunRole != 0 && row.RunRole != role {
			state.ActiveRun = nil // a second role can read gear, not a foreign run
			if update != nil {
				return fmt.Errorf("Wisdom Simulator is active on another role")
			}
		}
		if update == nil {
			return nil
		}
		record := key + "/" + receipt
		if _, ok := tx.Raw(wisdomAccountLedger, record); ok {
			return nil
		}
		if e := update(tx, c, &state); e != nil {
			return e
		}
		row = wisdomAccountRow{State: state}
		if state.ActiveRun != nil {
			row.RunRole = role
		}
		if e := tx.Put(wisdomAccountTable, key, row); e != nil {
			return e
		}
		if e := tx.Put(wisdomAccountLedger, record, true); e != nil {
			return e
		}
		applied = true
		return nil
	})
	if err != nil {
		return events.WisdomState{}, false, err
	}
	// The receipt is consumed only on a successful write, never on a read or
	// rejected transaction.
	return state, applied, nil
}
