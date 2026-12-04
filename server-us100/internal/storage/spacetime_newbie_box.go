package storage

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

type SpacetimeNewbieWeeklyGoal uint8

const (
	SpacetimeNewbieLogins SpacetimeNewbieWeeklyGoal = 1
	SpacetimeNewbieClears SpacetimeNewbieWeeklyGoal = 2
)

const spacetimeNewbieWeeklyLedger = "us224_spacetime_newbie_weekly_replay"

// PrepareSpacetimeNewbieWeeklyBox is an offline historical replay operation.
// No dispatcher accepts a history file, an account label, or an optimal flag
// from a client. The original 2022 expiry is not rebased to the preview.
func (s *Store) PrepareSpacetimeNewbieWeeklyBox(ctx context.Context, account, role int64, source string,
	window events.NewbieWeeklyWindow, facts events.NewbieWeeklyFacts, now time.Time, goal SpacetimeNewbieWeeklyGoal,
	script catalog.ScriptRecord, prepare func(Character, catalog.LootItem) (json.RawMessage, error),
) (saved Character, made bool, err error) {
	box, itemErr := catalog.ParseSpacetimeNewbieWeeklyBox(script)
	progress, factsErr := events.EvaluateNewbieWeekly(window, facts, now)
	digest, hexErr := hex.DecodeString(source)
	if itemErr != nil || factsErr != nil || hexErr != nil || len(digest) != 32 || prepare == nil ||
		account <= 0 || account != facts.Account || role <= 0 || !progress.Newbie ||
		!((goal == SpacetimeNewbieLogins && progress.LoginDays >= 3) ||
			(goal == SpacetimeNewbieClears && progress.QualifiedClears >= 30)) {
		return Character{}, false, fmt.Errorf("Newbie weekly box has no trusted historical entitlement")
	}
	key := fmt.Sprintf("%s/%s/%d/%d", source, idKey(account), progress.WeekStart.Unix(), goal)
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		c, ok, err := charRowTx(tx, account, role, true)
		if err != nil || !ok || c.ConfigVersion != source {
			return fmt.Errorf("Newbie weekly recipient is not on the paired source")
		}
		saved, err = c.character()
		if err != nil {
			return err
		}
		if _, exists := tx.Raw(spacetimeNewbieWeeklyLedger, key); exists {
			return nil
		}
		c.State, err = prepare(saved, box.Item)
		if err != nil || !json.Valid(c.State) {
			return fmt.Errorf("could not stage Newbie weekly box: %v", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := tx.Put("characters", idKey(role), c); err != nil {
			return err
		}
		if err := tx.Put(spacetimeNewbieWeeklyLedger, key, role); err != nil {
			return err
		}
		saved.State, made = c.State, true
		return nil
	})
	if err != nil {
		return Character{}, false, err
	}
	return
}
