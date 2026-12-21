package storage

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"dfolan/internal/db100"
)

// CommitCharacterTransfer atomically updates two live characters on the same
// account under the database write lock, recording an idempotency receipt under
// fromID/key in character_events. Only fromID's ConfigVersion is validated.
func (s *Store) CommitCharacterTransfer(
	ctx context.Context,
	account, fromID, toID int64,
	version, key, model string,
	apply func(from, to Character) (fromState, toState, outcome json.RawMessage, err error),
) (from, to Character, applied bool, err error) {
	decoded, e := hex.DecodeString(version)
	if e != nil || len(decoded) != 32 || fromID == 0 || toID == 0 || fromID == toID ||
		key == "" || len(key) > 200 || model == "" || len(model) > 100 || apply == nil {
		return from, to, false, fmt.Errorf("invalid character transfer")
	}
	e = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		fromRow, ok, e := charRowTx(tx, account, fromID, true)
		if e != nil {
			return e
		}
		if !ok {
			return ErrNoRows
		}
		if fromRow.ConfigVersion != version {
			return fmt.Errorf("character transfer source mismatch")
		}
		toRow, ok, e := charRowTx(tx, account, toID, true)
		if e != nil {
			return e
		}
		if !ok {
			return ErrNoRows
		}
		var prior eventRow
		found, e := tx.Get("character_events", eventKey(fromID, key), &prior)
		if e != nil {
			return e
		}
		if found {
			if prior.Model != model {
				return fmt.Errorf("character event model mismatch")
			}
			from, e = fromRow.character()
			if e != nil {
				return e
			}
			to, e = toRow.character()
			return e
		}
		from, e = fromRow.character()
		if e != nil {
			return e
		}
		to, e = toRow.character()
		if e != nil {
			return e
		}
		fromState, toState, outcome, e := apply(from, to)
		if e != nil {
			return e
		}
		if !json.Valid(fromState) || !json.Valid(toState) || !json.Valid(outcome) {
			return fmt.Errorf("invalid transfer JSON")
		}
		rec := eventRow{
			CharacterID:   fromID,
			EventKey:      key,
			ConfigVersion: version,
			Model:         model,
			Outcome:       outcome,
			CreatedAt:     nowStamp(),
		}
		if e = tx.Put("character_events", eventKey(fromID, key), rec); e != nil {
			return e
		}
		fromRow.State = fromState
		toRow.State = toState
		if e = tx.Put("characters", idKey(fromID), fromRow); e != nil {
			return e
		}
		if e = tx.Put("characters", idKey(toID), toRow); e != nil {
			return e
		}
		from.State = fromState
		to.State = toState
		applied = true
		return nil
	})
	if e != nil {
		return from, to, false, e
	}
	return from, to, applied, nil
}
