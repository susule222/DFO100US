package storage

import (
	"encoding/json"
	"fmt"

	"dfolan/internal/db100"
)

const explorerAchievementTable = "us224_explorer_achievement_claims"

// ExplorerAchievementClaims stores the last claimed tier per account, not the
// computed progress. Old adventure-club coin claims are intentionally separate.
type ExplorerAchievementClaims struct {
	Objectives map[uint32]uint32 `json:"objectives,omitempty"`
	Categories map[uint32]uint32 `json:"categories,omitempty"`
}

func (s *Store) ExplorerAchievementClaims(account int64) (ExplorerAchievementClaims, error) {
	var claims ExplorerAchievementClaims
	_, err := s.db.Get(explorerAchievementTable, idKey(account), &claims)
	return claims, err
}

// CommitExplorerAchievement commits the account claim and optional item
// delivery together. The callback runs under the DB lock, without calling
// storage again. A nil state means no inventory change.
func (s *Store) CommitExplorerAchievement(account, characterID int64, apply func(Character, *ExplorerAchievementClaims) (json.RawMessage, error)) (Character, error) {
	var saved Character
	err := s.db.Mutate(func(tx *db100.Tx) error {
		row, ok, err := charRowTx(tx, account, characterID, true)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNoRows
		}
		saved, err = row.character()
		if err != nil {
			return err
		}
		key := idKey(account)
		var claims ExplorerAchievementClaims
		if _, err := tx.Get(explorerAchievementTable, key, &claims); err != nil {
			return err
		}
		state, err := apply(saved, &claims)
		if err != nil {
			return err
		}
		if state != nil {
			if !json.Valid(state) {
				return fmt.Errorf("invalid achievement reward state")
			}
			row.State = state
			if err := tx.Put("characters", idKey(characterID), row); err != nil {
				return err
			}
			saved.State = state
		}
		return tx.Put(explorerAchievementTable, key, claims)
	})
	return saved, err
}
