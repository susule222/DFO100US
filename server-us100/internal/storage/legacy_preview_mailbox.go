package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

// LegacyPreviewMailbox owns one disposable inbox. Its source ledgers
// keep their own eligibility, issue/expiry rules and mailbox IDs.
type LegacyPreviewMailbox struct {
	Account, Role int64
	Source        string
	Summer        *SummerMailScope
	Mining        *WelcomeMiningMailScope
	Wisdom        *WisdomQuestMailScope
	Pixel         *PixelMissionMailScope
	Passes        []LegacyPassFlow
}

type LegacyPreviewMail struct {
	ID               uint64
	Event            uint16
	Template, Amount uint32
	Title, Body      string
	Created          time.Time
}

type previewMailRecord struct {
	view   LegacyPreviewMail
	pass   *passMailboxRecord
	summer *summerMailRecord
	mining *welcomeMiningMailRecord
	wisdom *wisdomQuestMailRecord
	pixel  *previewPixelMissionMail
}

func (m LegacyPreviewMailbox) sources(now time.Time) ([]passMailboxSource, bool, error) {
	if m.Account <= 0 || m.Role <= 0 || len(m.Source) != 64 || now.IsZero() ||
		(m.Summer == nil && m.Mining == nil && m.Wisdom == nil && m.Pixel == nil && len(m.Passes) == 0) {
		return nil, false, fmt.Errorf("invalid isolated mailbox owner or sources")
	}
	if s := m.Pixel; s != nil && (!s.valid() || s.Owner.Account != m.Account ||
		s.Owner.Role != m.Role || s.Owner.Source != m.Source) {
		return nil, false, fmt.Errorf("invalid isolated 617 mailbox owner or source")
	}
	if w := m.Wisdom; w != nil && (!w.valid() || w.Owner.Account != m.Account ||
		w.Owner.Role != m.Role || w.Owner.Source != m.Source) {
		return nil, false, fmt.Errorf("invalid isolated 4165 mailbox owner or source")
	}
	if w := m.Mining; w != nil {
		if !w.valid() || w.Account != m.Account || w.Role != m.Role || w.Source != m.Source {
			return nil, false, fmt.Errorf("invalid isolated 512 mailbox owner or source")
		}
	}
	var p []passMailboxSource
	if len(m.Passes) > 0 {
		if m.Passes[0].Source != m.Source {
			return nil, false, fmt.Errorf("mixed isolated mailbox source")
		}
		var err error
		p, err = passMailboxSources(m.Passes, m.Account, m.Role, now)
		if err != nil {
			return nil, false, err
		}
	}
	if w := m.Summer; w != nil {
		if w.Account != m.Account || w.Role != m.Role || w.Source != m.Source || !w.canCollect(w.Start) {
			return nil, false, fmt.Errorf("invalid isolated summer mailbox source")
		}
		active := w.canCollect(now)
		if !active && len(m.Passes) == 0 && m.Mining == nil && m.Wisdom == nil && m.Pixel == nil {
			return nil, false, fmt.Errorf("summer mailbox season has not started")
		}
		return p, active, nil
	}
	return p, false, nil
}

func previewMailboxRecords(tx *db100.Tx, m LegacyPreviewMailbox, sources []passMailboxSource, summer bool,
	now time.Time, onlyPending bool,
) (row characterRow, found map[uint64]previewMailRecord, err error) {
	row, err = passMailboxActor(tx, m.Account, m.Role, m.Source)
	if err != nil {
		return
	}
	p, err := passMailboxRecords(tx, row, sources, now, onlyPending)
	if err != nil {
		return
	}
	found = make(map[uint64]previewMailRecord, len(p))
	for _, r := range p {
		e, award := r.entry, r.entry.Reward
		found[e.ID] = previewMailRecord{
			view: LegacyPreviewMail{e.ID, e.Event, award.Template, award.Amount, award.Title, award.Message, e.EnqueuedAt},
			pass: &r,
		}
	}
	if summer {
		_, rows, e := readSummerMailbox(tx, *m.Summer, now)
		if e != nil {
			return row, nil, e
		}
		for id, r := range rows {
			if _, exists := found[id]; exists {
				return row, nil, fmt.Errorf("overlapping preview mailbox IDs")
			}
			e := r.msg
			if onlyPending && !e.Collected.IsZero() {
				continue
			}
			found[id] = previewMailRecord{
				view:   LegacyPreviewMail{id, 612, e.Template, e.Amount, e.Title, e.Body, e.Created},
				summer: &r,
			}
		}
	}
	if m.Mining != nil {
		rows, err := readWelcomeMiningMailbox(tx, *m.Mining, now, onlyPending)
		if err != nil {
			return row, nil, err
		}
		for id, r := range rows {
			if _, exists := found[id]; exists {
				return row, nil, fmt.Errorf("overlapping preview mailbox IDs")
			}
			x := r.msg
			found[id] = previewMailRecord{
				view:   LegacyPreviewMail{id, 512, x.Template, x.Amount, x.Title, x.Body, x.Created},
				mining: &r,
			}
		}
	}
	if m.Wisdom != nil {
		rows, err := readWisdomQuestMailbox(tx, *m.Wisdom, now)
		if err != nil {
			return row, nil, err
		}
		for id, r := range rows {
			if _, exists := found[id]; exists {
				return row, nil, fmt.Errorf("overlapping preview mailbox IDs")
			}
			x := r.msg
			if !onlyPending || x.Collected.IsZero() {
				found[id] = previewMailRecord{view: LegacyPreviewMail{ID: id, Event: 4165,
					Template: catalog.WisdomStoneTemplate, Amount: x.Amount, Created: x.Created}, wisdom: &r}
			}
		}
	}
	if m.Pixel != nil {
		r, exists, err := readPreviewPixelMissionMail(tx, *m.Pixel, now)
		if err != nil {
			return row, nil, err
		}
		if exists && (!onlyPending || r.msg.Collected.IsZero()) {
			x := r.msg
			if _, exists := found[x.ID]; exists {
				return row, nil, fmt.Errorf("overlapping preview mailbox IDs")
			}
			found[x.ID] = previewMailRecord{view: LegacyPreviewMail{x.ID, 617, x.Template, x.Amount, x.Title, x.Body, x.Created}, pixel: &r}
		}
	}
	return row, found, nil
}

// ListLegacyPreviewMailbox reads all configured sources in one DB snapshot.
// A closed pass is not treated as failure and cannot hide another source.
func (s *Store) ListLegacyPreviewMailbox(ctx context.Context, m LegacyPreviewMailbox, now time.Time) ([]LegacyPreviewMail, error) {
	sources, summer, err := m.sources(now)
	if err != nil {
		return nil, err
	}
	var list []LegacyPreviewMail
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, found, err := previewMailboxRecords(tx, m, sources, summer, now, true)
		if err != nil {
			return err
		}
		for _, r := range found {
			list = append(list, r.view)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Created.Equal(list[j].Created) {
			return list[i].ID < list[j].ID
		}
		return list[i].Created.Before(list[j].Created)
	})
	return list, nil
}

// CollectLegacyPreviewMailbox writes all selected attachments and one bag
// state in a single transaction, even when CMD134 mixes source families.
// Grant/prepare callbacks are local transformations and must not call storage.
func (s *Store) CollectLegacyPreviewMailbox(ctx context.Context, m LegacyPreviewMailbox, now time.Time, ids []uint64,
	grantSummer func(Character, uint32) (json.RawMessage, error),
	grantPass func(Character, catalog.LegacyPassItem, uint32) (json.RawMessage, error),
	grantSourceStack func(Character, catalog.LootItem, uint32) (json.RawMessage, error),
	prepare func(Character) error,
) (saved Character, n int, err error) {
	if prepare == nil || m.Wisdom != nil {
		return Character{}, 0, fmt.Errorf("missing preview wallet-aware packet encoder")
	}
	return s.CollectLegacyPreviewMailboxWithWallet(ctx, m, now, ids, grantSummer, grantPass, grantSourceStack,
		func(c Character, _ *uint32) error { return prepare(c) })
}

func (s *Store) CollectLegacyPreviewMailboxWithWallet(ctx context.Context, m LegacyPreviewMailbox, now time.Time, ids []uint64,
	grantSummer func(Character, uint32) (json.RawMessage, error),
	grantPass func(Character, catalog.LegacyPassItem, uint32) (json.RawMessage, error),
	grantSourceStack func(Character, catalog.LootItem, uint32) (json.RawMessage, error),
	prepare func(Character, *uint32) error,
) (saved Character, n int, err error) {
	sources, summer, err := m.sources(now)
	if err != nil || len(ids) < 1 || len(ids) > 64 || prepare == nil ||
		(summer && grantSummer == nil) || (len(sources) > 0 && grantPass == nil) || ((m.Mining != nil || m.Pixel != nil) && grantSourceStack == nil) {
		return Character{}, 0, fmt.Errorf("invalid preview attachment request")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, found, err := previewMailboxRecords(tx, m, sources, summer, now, false)
		if err != nil {
			return err
		}
		saved, err = row.character()
		if err != nil {
			return err
		}
		seen := make(map[uint64]bool, len(ids))
		var stones *uint32
		bagChanged := false
		for _, id := range ids {
			r, ok := found[id]
			if !ok || seen[id] {
				return events.ErrLegacyPassClaim
			}
			seen[id] = true
			var next json.RawMessage
			var table, key string
			var record any
			if p := r.pass; p != nil {
				if !p.entry.CollectedAt.IsZero() {
					continue
				}
				item, err := p.flow.usableItem(r.view.Template, now)
				if err != nil {
					return err
				}
				next, err = grantPass(saved, item, r.view.Amount)
				if err != nil {
					return err
				}
				p.entry.CollectedAt = now.UTC()
				table, key, record = legacyPassOutbox, p.key, p.entry.LegacyPassRewardMail
			} else if a := r.summer; a != nil {
				if !a.msg.Collected.IsZero() {
					continue
				}
				next, err = grantSummer(saved, r.view.Template)
				if err != nil {
					return err
				}
				a.msg.Collected = now.UTC()
				table, key, record = summerMailTable, a.key, a.msg
			} else if a := r.mining; a != nil {
				if !a.msg.Collected.IsZero() {
					continue
				}
				item, ok := m.Mining.Items.Item(a.msg.Template)
				if !ok {
					return fmt.Errorf("512 attachment item does not match the paired PVF")
				}
				next, err = grantSourceStack(saved, item, a.msg.Amount)
				if err != nil {
					return err
				}
				a.msg.Collected = now.UTC()
				table, key, record = welcomeMiningOutbox, a.key, a.msg
			} else if a := r.pixel; a != nil {
				if !a.msg.Collected.IsZero() {
					continue
				}
				next, err = grantSourceStack(saved, a.item, a.msg.Amount)
				if err != nil {
					return err
				}
				a.msg.Collected = now.UTC()
				table, key, record = pixelMissionMailTable, a.key, a.msg
			} else if a := r.wisdom; a != nil {
				balance, collected, err := collectWisdomQuestAttachment(tx, *m.Wisdom, *a, now)
				if err != nil {
					return err
				}
				stones = &balance
				if collected {
					n++
				}
				continue
			} else {
				return fmt.Errorf("unknown preview mail source")
			}
			if !json.Valid(next) {
				return fmt.Errorf("invalid preview attachment bag state")
			}
			if err = tx.Put(table, key, record); err != nil {
				return err
			}
			saved.State = next
			bagChanged = true
			n++
		}
		if err := prepare(saved, stones); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil || !bagChanged {
			return err
		}
		row.State = saved.State
		return tx.Put("characters", idKey(m.Role), row)
	})
	if err != nil {
		return Character{}, 0, err
	}
	return
}
