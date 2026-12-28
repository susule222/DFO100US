package storage

import (
	"context"
	"dfolan/internal/db100"
	"encoding/json"
	"fmt"
	"math"
)

const accountSpace2ATable = "us224_account_space2a"

// AccountSpace2A returns persisted account-shared Space 0x2a balances
// (Arad Adventure Gems / Summon Tickets / account-inventory event currencies).
func (s *Store) AccountSpace2A(account int64) (map[uint32]uint32, error) {
	var saved map[uint32]uint32
	_, err := s.db.Get(accountSpace2ATable, idKey(account), &saved)
	if err != nil {
		return nil, err
	}
	out := make(map[uint32]uint32, len(saved))
	for k, v := range saved {
		if k != 0 && v > 0 {
			out[k] = v
		}
	}
	return out, nil
}

// UpdateAccountSpace2A atomically applies signed deltas to an account's
// shared Space 0x2a balances in one db100 transaction.
func (s *Store) UpdateAccountSpace2A(account int64, deltas map[uint32]int64) (map[uint32]uint32, error) {
	var final map[uint32]uint32
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var cur map[uint32]uint32
		if _, e := tx.Get(accountSpace2ATable, idKey(account), &cur); e != nil {
			return e
		}
		if cur == nil {
			cur = map[uint32]uint32{}
		}
		changed := false
		for tpl, delta := range deltas {
			if tpl == 0 || delta == 0 {
				continue
			}
			next := int64(cur[tpl]) + delta
			if next < 0 {
				return fmt.Errorf("insufficient account space2a item %d", tpl)
			}
			if next > math.MaxUint32 {
				return fmt.Errorf("account space2a item %d overflow", tpl)
			}
			if next == 0 {
				delete(cur, tpl)
			} else {
				cur[tpl] = uint32(next)
			}
			changed = true
		}
		if changed {
			if e := tx.Put(accountSpace2ATable, idKey(account), cur); e != nil {
				return e
			}
		}
		final = cur
		return nil
	})
	if err != nil {
		return nil, err
	}
	return final, nil
}

// MigrateCharacterSpace2A atomically extracts legacy per-character Space 0x2a
// balances into the account-shared table. When extract returns no deltas,
// nothing is written.
func (s *Store) MigrateCharacterSpace2A(
	ctx context.Context,
	account, id int64,
	extract func(Character) (json.RawMessage, map[uint32]uint32, error),
) (Character, map[uint32]uint32, error) {
	_ = ctx
	var role Character
	var final map[uint32]uint32
	err := s.db.Mutate(func(tx *db100.Tx) error {
		row, ok, e := charRowTx(tx, account, id, true)
		if e != nil {
			return e
		}
		if !ok {
			return ErrNoRows
		}
		var cur map[uint32]uint32
		if _, e := tx.Get(accountSpace2ATable, idKey(account), &cur); e != nil {
			return e
		}
		if cur == nil {
			cur = map[uint32]uint32{}
		}
		role, e = row.character()
		if e != nil {
			return e
		}
		newState, deltas, e := extract(role)
		if e != nil {
			return e
		}
		if len(deltas) == 0 {
			final = cur
			return nil
		}
		if !json.Valid(newState) {
			return fmt.Errorf("invalid migrated space2a state JSON")
		}
		for tpl, delta := range deltas {
			if tpl == 0 || delta == 0 {
				continue
			}
			if uint64(cur[tpl])+uint64(delta) > math.MaxUint32 {
				return fmt.Errorf("account space2a item %d overflow", tpl)
			}
			cur[tpl] += delta
		}
		if e := tx.Put(accountSpace2ATable, idKey(account), cur); e != nil {
			return e
		}
		row.State = newState
		if e := tx.Put("characters", idKey(id), row); e != nil {
			return e
		}
		role.State = newState
		final = cur
		return nil
	})
	if err != nil {
		return role, nil, err
	}
	return role, final, nil
}
