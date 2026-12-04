package storage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

type LegacyPassMailboxEntry struct {
	ID uint64
	LegacyPassRewardMail
}

type passMailboxSource struct {
	key   string
	scope legacyPassScope
	flow  LegacyPassFlow
}

type passMailboxRecord struct {
	key   string
	flow  LegacyPassFlow
	entry LegacyPassMailboxEntry
}

func passMailboxSources(flows []LegacyPassFlow, account, actor int64, now time.Time) ([]passMailboxSource, error) {
	if len(flows) == 0 || len(flows) > 2 || flows[0].Source == "" || account <= 0 || actor <= 0 {
		return nil, fmt.Errorf("invalid pass mailbox sources")
	}
	out := make([]passMailboxSource, 0, len(flows))
	seen := make(map[uint16]bool, len(flows))
	for _, f := range flows {
		event := f.Rules.Event
		if seen[event] || (event != 516 && event != 802) || f.Source != flows[0].Source {
			return nil, fmt.Errorf("invalid or mixed pass mailbox source")
		}
		seen[event] = true
		// A structurally valid, but inactive, pass cannot prevent access to
		// another pass in a shared inbox. Bad configuration still fails closed.
		if _, _, _, err := legacyPassMailScope(f, account, actor, f.Season.Starts, 0, 1); err != nil {
			return nil, err
		}
		if now.Before(f.Season.Starts) || !now.Before(f.Season.Ends) {
			continue
		}
		keyScope, key, _, err := legacyPassMailScope(f, account, actor, now, 0, 1)
		if err != nil {
			return nil, err
		}
		out = append(out, passMailboxSource{key, keyScope, f})
	}
	return out, nil
}

func passMailboxRecords(tx *db100.Tx, row characterRow, sources []passMailboxSource, now time.Time,
	onlyPending bool,
) (map[uint64]passMailboxRecord, error) {
	found := map[uint64]passMailboxRecord{}
	for _, src := range sources {
		var progress events.LegacyPassProgress
		exists, err := tx.Get(legacyPassTable, src.key, &progress)
		if err != nil {
			return nil, err
		}
		if !exists || (src.scope.event == 802 && progress.CharacterID != src.scope.actor) {
			continue
		}
		if src.scope.event == 802 {
			role, err := row.character()
			if err != nil {
				return nil, err
			}
			if _, err := verifyBlitzProfile(src.flow.Rules, role); err != nil {
				return nil, err
			}
		}
		for _, award := range src.flow.Rules.Rewards {
			claim := fmt.Sprintf("%d/%d", award.Track, award.Slot)
			key := src.key + "/" + claim
			var mail LegacyPassRewardMail
			exists, err := tx.Get(legacyPassOutbox, key, &mail)
			if err != nil {
				return nil, err
			}
			if !exists || mail.Recipient != src.scope.actor || (onlyPending && !mail.CollectedAt.IsZero()) {
				continue
			}
			if !mail.matches(src.scope, award, now) || !progress.Claims[claim] {
				return nil, fmt.Errorf("pass attachment and reward mark disagree")
			}
			if onlyPending {
				if _, err := src.flow.usableItem(award.Template, now); err != nil {
					if errors.Is(err, ErrLegacyPassItemExpired) {
						continue
					}
					return nil, err
				}
			}
			sum := sha256.Sum256([]byte(fmt.Sprintf("pass-mailbox-v1/%s/%d", key, src.scope.actor)))
			id := binary.LittleEndian.Uint64(sum[:8]) & 0x7fffffffffffffff
			if id == 0 || found[id].key != "" {
				return nil, fmt.Errorf("ambiguous pass mailbox ID")
			}
			found[id] = passMailboxRecord{key, src.flow, LegacyPassMailboxEntry{id, mail}}
		}
	}
	return found, nil
}

func passMailboxActor(tx *db100.Tx, account, actor int64, source string) (characterRow, error) {
	return (legacyPassScope{account: account, actor: actor, source: source}).actorRow(tx)
}

// ListLegacyPassMailbox is the validated owner view behind CMD96. It does
// not serialize NOTI97, create original mail rows, or add to inventory.
func (s *Store) ListLegacyPassMailbox(ctx context.Context, flows []LegacyPassFlow, account, actor int64, now time.Time,
) (entries []LegacyPassMailboxEntry, err error) {
	sources, err := passMailboxSources(flows, account, actor, now)
	if err != nil {
		return nil, err
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, err := passMailboxActor(tx, account, actor, flows[0].Source)
		if err != nil {
			return err
		}
		found, err := passMailboxRecords(tx, row, sources, now, true)
		if err != nil {
			return err
		}
		for _, r := range found {
			entries = append(entries, r.entry)
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].EnqueuedAt.Equal(entries[j].EnqueuedAt) {
				return entries[i].ID < entries[j].ID
			}
			return entries[i].EnqueuedAt.Before(entries[j].EnqueuedAt)
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// PrepareLegacyPassMailboxCollection commits the whole requested batch or
// none, using only the authenticated actor's source outbox and a local bag
// adapter. prepare must not call storage or emit packets.
func (s *Store) PrepareLegacyPassMailboxCollection(ctx context.Context, flows []LegacyPassFlow,
	account, actor int64, now time.Time, ids []uint64,
	grant func(Character, catalog.LegacyPassItem, uint32) (json.RawMessage, error),
	prepare func(Character) error,
) (saved Character, collected int, err error) {
	sources, err := passMailboxSources(flows, account, actor, now)
	if err != nil || len(sources) == 0 || grant == nil || prepare == nil || len(ids) == 0 || len(ids) > 64 {
		return Character{}, 0, events.ErrLegacyPassClaim
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, err := passMailboxActor(tx, account, actor, flows[0].Source)
		if err != nil {
			return err
		}
		saved, err = row.character()
		if err != nil {
			return err
		}
		found, err := passMailboxRecords(tx, row, sources, now, false)
		if err != nil {
			return err
		}
		seen := make(map[uint64]bool, len(ids))
		for _, id := range ids {
			r, exists := found[id]
			if !exists || seen[id] {
				return events.ErrLegacyPassClaim
			}
			seen[id] = true
			if !r.entry.CollectedAt.IsZero() {
				continue
			}
			award := r.entry.Reward
			item, err := r.flow.usableItem(award.Template, now)
			if err != nil {
				return err
			}
			next, err := grant(saved, item, award.Amount)
			if err != nil {
				return fmt.Errorf("pass attachment bag write rejected: %w", err)
			}
			if !json.Valid(next) {
				return fmt.Errorf("invalid pass attachment inventory state")
			}
			saved.State = next
			r.entry.CollectedAt = now.UTC()
			if err := tx.Put(legacyPassOutbox, r.key, r.entry.LegacyPassRewardMail); err != nil {
				return err
			}
			collected++
		}
		if err := prepare(saved); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if collected == 0 {
			return nil
		}
		row.State = saved.State
		return tx.Put("characters", idKey(actor), row)
	})
	if err != nil {
		return Character{}, 0, err
	}
	return
}
