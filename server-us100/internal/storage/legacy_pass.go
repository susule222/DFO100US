package storage

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const legacyPassTable = "us224_legacy_pass"
const legacyPassReceiptTable = "us224_legacy_pass_receipts"

type legacyPassScope struct {
	account, actor int64
	event          uint16
	source, season string
}

func (k legacyPassScope) key() (string, error) {
	dst, err := hex.DecodeString(k.source)
	if k.account <= 0 || k.actor <= 0 || err != nil || len(dst) != 32 ||
		(k.event != 516 && k.event != 802) || k.season == "" || len(k.season) > 64 || strings.Contains(k.season, "/") {
		return "", fmt.Errorf("invalid legacy pass scope")
	}
	// Each row is account-wide within its exact source, event and season.
	return fmt.Sprintf("%s/%d/%d/%s", strings.ToLower(k.source), k.account, k.event, k.season), nil
}

func (k legacyPassScope) actorRow(tx *db100.Tx) (characterRow, error) {
	row, found, err := charRowTx(tx, k.account, k.actor, true)
	if err != nil {
		return row, err
	}
	if !found {
		return row, ErrNoRows
	}
	if row.ConfigVersion != k.source {
		return row, fmt.Errorf("legacy pass source mismatch")
	}
	return row, nil
}

// MutateLegacyPass permits only an authenticated, source-matched character and
// an explicit season; the protocol adapter supplies a server-created receipt
// for credit/activation. A duplicate returns the committed state without
// rerunning the callback or producing another grant.
func (s *Store) MutateLegacyPass(
	ctx context.Context, account, characterID int64, version, season, receipt string, r catalog.LegacyPassRules,
	apply func(*events.LegacyPassProgress) (catalog.LegacyPassReward, error),
	grant func(Character, catalog.LegacyPassReward) (json.RawMessage, error),
) (progress events.LegacyPassProgress, role Character, award catalog.LegacyPassReward, err error) {
	if apply == nil {
		return progress, role, award, fmt.Errorf("missing legacy pass mutation")
	}
	return s.mutateLegacyPass(ctx, account, characterID, version, season, receipt, r,
		func(_ Character, p *events.LegacyPassProgress) (catalog.LegacyPassReward, error) {
			return apply(p)
		}, grant)
}

func (s *Store) mutateLegacyPass(
	ctx context.Context, account, characterID int64, version, season, receipt string, r catalog.LegacyPassRules,
	apply func(Character, *events.LegacyPassProgress) (catalog.LegacyPassReward, error),
	grant func(Character, catalog.LegacyPassReward) (json.RawMessage, error),
) (progress events.LegacyPassProgress, role Character, award catalog.LegacyPassReward, err error) {
	if err = ctx.Err(); err != nil {
		return
	}
	if len(receipt) > 200 || strings.Contains(receipt, "/") || apply == nil {
		err = fmt.Errorf("invalid legacy pass mutation")
		return
	}
	scope := legacyPassScope{account, characterID, r.Event, version, season}
	key, err := scope.key()
	if err != nil {
		return
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		row, e := scope.actorRow(tx)
		if e != nil {
			return e
		}
		role, e = row.character()
		if e != nil {
			return e
		}
		if _, e := tx.Get(legacyPassTable, key, &progress); e != nil {
			return e
		}
		if receipt != "" {
			if _, duplicate := tx.Raw(legacyPassReceiptTable, key+"/"+receipt); duplicate {
				return nil
			}
		}
		award, e = apply(role, &progress)
		if e != nil {
			return e
		}
		if award.Template != 0 {
			if grant == nil || award.Amount == 0 {
				return fmt.Errorf("legacy pass award missing inventory writer")
			}
			row.State, e = grant(role, award)
			if e != nil {
				return e
			}
			if !json.Valid(row.State) {
				return fmt.Errorf("invalid legacy pass inventory mutation")
			}
			if e = tx.Put("characters", idKey(characterID), row); e != nil {
				return e
			}
			role.State = row.State
		}
		if receipt != "" {
			if e = tx.Put(legacyPassReceiptTable, key+"/"+receipt, true); e != nil {
				return e
			}
		}
		return tx.Put(legacyPassTable, key, progress)
	})
	if err != nil {
		return events.LegacyPassProgress{}, Character{}, catalog.LegacyPassReward{}, err
	}
	return
}
