package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

var ErrLegacyPassItemExpired = errors.New("original legacy pass item is expired")

// LegacyPassFlow is prepared by the trusted server from the matched activity
// bundle and an explicitly enabled server-side season. It applies no default
// schedule from the expired client EVT and is not a dispatcher.
type LegacyPassFlow struct {
	Rules  catalog.LegacyPassRules
	Season events.LegacyPassSeason
	Source string
	Items  map[uint32]catalog.LegacyPassItem
	// Optional exact-source policy for the isolated 516 Royal candidate.
	Royal *catalog.AradRoyalRules
	// The pass clock is UTC, but the raw STK expiry is a naive source
	// timestamp. The caller must set the audited source timezone.
	ExpiryZone *time.Location
}

func (f LegacyPassFlow) usableItem(id uint32, now time.Time) (catalog.LegacyPassItem, error) {
	item, ok := f.Items[id]
	if id == 0 || !ok || item.Item.ID != id || !item.Item.RewardOnly ||
		item.Item.Kind != "stackable" || item.Item.Weight != 0 || len(item.Item.Script.SHA256) != 64 {
		return item, fmt.Errorf("unverified legacy pass item %d", id)
	}
	if item.OriginalExpiry != "" {
		if f.ExpiryZone == nil {
			return item, fmt.Errorf("legacy pass item expiry timezone missing")
		}
		expiry, err := time.ParseInLocation(time.DateTime, item.OriginalExpiry, f.ExpiryZone)
		if err != nil {
			return item, fmt.Errorf("invalid original legacy pass item expiry %d: %w", id, err)
		}
		if !now.Before(expiry) {
			return item, fmt.Errorf("template %d: %w", id, ErrLegacyPassItemExpired)
		}
	}
	return item, nil
}

// ReadAradPassProgress snapshots committed progress without creating an
// account row, ticking a date, or changing an attachment. It uses the same
// source/season scope as the write and binds the read to a live account role.
func (s *Store) ReadAradPassProgress(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time) (p events.LegacyPassProgress, err error) {
	return s.readLegacyPassProgress(ctx, flow, account, actor, now, 516)
}

// ReadBlitzPassProgress only exposes an already bound, source-eligible 802
// character. It does not assign rows, auto-bind or credit another login.
func (s *Store) ReadBlitzPassProgress(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time) (events.LegacyPassProgress, error) {
	return s.readLegacyPassProgress(ctx, flow, account, actor, now, 802)
}

func (s *Store) readLegacyPassProgress(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time, event uint16) (p events.LegacyPassProgress, err error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != event {
		return p, events.ErrLegacyPassClosed
	}
	scope := legacyPassScope{account, actor, flow.Rules.Event, flow.Source, when.Season}
	key, err := scope.key()
	if err != nil {
		return p, err
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, err := scope.actorRow(tx)
		if err != nil {
			return err
		}
		if _, err := tx.Get(legacyPassTable, key, &p); err != nil {
			return err
		}
		if event == 802 {
			if p.CharacterID != actor {
				return events.ErrLegacyPassUnbound
			}
			role, err := row.character()
			if err != nil {
				return err
			}
			_, err = verifyBlitzProfile(flow.Rules, role)
			return err
		}
		return nil
	})
	if err != nil {
		return events.LegacyPassProgress{}, err
	}
	return p, nil
}

func verifyBlitzProfile(r catalog.LegacyPassRules, role Character) (byte, error) {
	var stats struct {
		Advancement byte `json:"advancement"`
	}
	if err := json.Unmarshal(role.State, &stats); err != nil {
		return 0, err
	}
	if r.Control.GrowType == nil || *r.Control.GrowType != [2]byte{role.Profession, stats.Advancement} {
		return 0, events.ErrLegacyPassProfile
	}
	return stats.Advancement, nil
}

func (s *Store) updateBlitzPass(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
	receipt func(events.LegacyPassPeriod) string, apply func(Character, *events.LegacyPassProgress, events.LegacyPassPeriod) error,
) (events.LegacyPassProgress, error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 802 {
		return events.LegacyPassProgress{}, events.ErrLegacyPassClosed
	}
	p, _, _, err := s.mutateLegacyPass(ctx, account, actor, flow.Source, when.Season, receipt(when), flow.Rules,
		func(role Character, p *events.LegacyPassProgress) (catalog.LegacyPassReward, error) {
			return catalog.LegacyPassReward{}, apply(role, p, when)
		}, nil)
	return p, err
}

func (s *Store) SelectBlitzPassCharacter(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time) (events.LegacyPassProgress, error) {
	return s.SelectBlitzPassRosterRole(ctx, flow, account, actor, actor, now)
}

// SelectBlitzPassRosterRole binds a server-resolved peer on the authenticated
// account. Recheck both roles and the target's current profession/advancement
// in the same transaction that fixes the season binding and first mission.
// Never pass an untrusted client selector as target; the adapter resolves it.
func (s *Store) SelectBlitzPassRosterRole(ctx context.Context, flow LegacyPassFlow, account, actor, target int64, now time.Time) (p events.LegacyPassProgress, err error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 802 {
		return p, events.ErrLegacyPassClosed
	}
	scope := legacyPassScope{account, actor, flow.Rules.Event, flow.Source, when.Season}
	key, err := scope.key()
	if err != nil {
		return p, err
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := scope.actorRow(tx); err != nil {
			return err
		}
		if _, err := tx.Get(legacyPassTable, key, &p); err != nil {
			return err
		}
		if p.CharacterID != 0 && p.CharacterID != target {
			return events.ErrLegacyPassUnbound
		}
		selectedScope := scope
		selectedScope.actor = target
		row, err := selectedScope.actorRow(tx)
		if err != nil {
			return err
		}
		role, err := row.character()
		if err != nil {
			return err
		}
		adv, err := verifyBlitzProfile(flow.Rules, role)
		if err != nil || p.CharacterID == target {
			return err // duplicate same-role confirmation neither rebinds nor redraws a roster
		}
		if err := p.SelectBlitz(flow.Rules, target, role.Profession, adv, when); err != nil {
			return err
		}
		if _, err := p.BlitzRoster(flow.Rules, account, target, when); err != nil {
			return err
		}
		return tx.Put(legacyPassTable, key, p)
	})
	if err != nil {
		return events.LegacyPassProgress{}, err
	}
	return p, nil
}

// ReadBlitzPassBinding intentionally exposes only the selection, not another
// character's missions or rewards. Unselected is zero; a deleted/ineligible
// persisted target is an error rather than a fresh selection allowance.
func (s *Store) ReadBlitzPassBinding(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time) (target int64, err error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 802 {
		return 0, events.ErrLegacyPassClosed
	}
	scope := legacyPassScope{account, actor, flow.Rules.Event, flow.Source, when.Season}
	key, err := scope.key()
	if err != nil {
		return 0, err
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := scope.actorRow(tx); err != nil {
			return err
		}
		var p events.LegacyPassProgress
		if _, err := tx.Get(legacyPassTable, key, &p); err != nil || p.CharacterID == 0 {
			return err
		}
		selectedScope := scope
		selectedScope.actor = p.CharacterID
		row, err := selectedScope.actorRow(tx)
		if err != nil {
			return err
		}
		role, err := row.character()
		if err != nil {
			return err
		}
		if _, err := verifyBlitzProfile(flow.Rules, role); err != nil {
			return err
		}
		target = p.CharacterID
		return nil
	})
	return target, err
}

func (s *Store) RecordBlitzPassLogin(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time) (events.LegacyPassProgress, error) {
	return s.updateBlitzPass(ctx, flow, account, actor, now,
		func(p events.LegacyPassPeriod) string { return fmt.Sprintf("login-%d-%s", actor, p.Day) },
		func(role Character, p *events.LegacyPassProgress, when events.LegacyPassPeriod) error {
			if _, err := verifyBlitzProfile(flow.Rules, role); err != nil {
				return err
			}
			roster, err := p.BlitzRoster(flow.Rules, account, role.ID, when)
			if err != nil {
				return err
			}
			return p.CreditBlitzLogin(flow.Rules, role.ID, when, roster)
		})
}

// ClaimBlitzPassMissionXP applies the bound actor's action against the same
// server-selected period that generated the view. A repeated request returns
// no grant; the mission flag and EXP commit together in the account row.
func (s *Store) ClaimBlitzPassMissionXP(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
	expected events.LegacyPassPeriod, weekly bool, id uint32,
) (events.LegacyPassProgress, uint32, error) {
	var gain uint32
	p, err := s.updateBlitzPass(ctx, flow, account, actor, now,
		func(events.LegacyPassPeriod) string { return "" },
		func(role Character, p *events.LegacyPassProgress, when events.LegacyPassPeriod) error {
			if when != expected {
				return events.ErrBlitzMissionClaim
			}
			if _, err := verifyBlitzProfile(flow.Rules, role); err != nil {
				return err
			}
			var err error
			gain, err = p.ClaimBlitzMissionXP(flow.Rules, actor, when, weekly, id)
			return err
		})
	if err != nil {
		return events.LegacyPassProgress{}, 0, err
	}
	return p, gain, nil
}

// ActivateBlitzPass consumes the one exact original pass permit. Its account
// entitlement may precede character selection. The adapter reads inventory
// inside this transaction, and a repeated activation can't spend another copy.
func (s *Store) ActivateBlitzPass(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
	consume func(Character, catalog.LegacyPassItem) (json.RawMessage, error),
) (progress events.LegacyPassProgress, activated bool, err error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 802 {
		return progress, false, events.ErrLegacyPassClosed
	}
	templates := flow.Rules.PassTemplates
	if consume == nil || !slices.Equal(templates, []uint32{10327821, 0, 0}) {
		return progress, false, fmt.Errorf("unverified Blitz permit roster")
	}
	permit, err := flow.usableItem(templates[0], now)
	if err != nil {
		return progress, false, err
	}
	scope := legacyPassScope{account, actor, 802, flow.Source, when.Season}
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
		if _, e = tx.Get(legacyPassTable, key, &progress); e != nil || progress.Tracks&(1<<1) != 0 {
			return e
		}
		ch, e := row.character()
		if e != nil {
			return e
		}
		if e = progress.Unlock(flow.Rules, 1); e != nil {
			return e
		}
		raw, e := consume(ch, permit)
		if e != nil {
			return e
		}
		if !json.Valid(raw) {
			return fmt.Errorf("invalid Blitz permit inventory mutation")
		}
		row.State = raw
		if e = tx.Put("characters", idKey(actor), row); e != nil {
			return e
		}
		if e = tx.Put(legacyPassTable, key, progress); e != nil {
			return e
		}
		activated = true
		return nil
	})
	if err != nil {
		return events.LegacyPassProgress{}, false, err
	}
	return
}

// RecordBlitzPassClear consumes a trusted settlement fact, never a client
// packet. Actor is the bound pass character and runID is server-owned.
func (s *Store) RecordBlitzPassClear(ctx context.Context, flow LegacyPassFlow, account, actor int64,
	now time.Time, runID string, clear events.LegacyPassClear,
) (events.LegacyPassProgress, error) {
	if runID == "" || len(runID) > 128 || strings.Contains(runID, "/") {
		return events.LegacyPassProgress{}, fmt.Errorf("invalid Blitz settled run receipt")
	}
	return s.updateBlitzPass(ctx, flow, account, actor, now,
		func(_ events.LegacyPassPeriod) string { return fmt.Sprintf("clear-%d-%s", actor, runID) },
		func(role Character, p *events.LegacyPassProgress, when events.LegacyPassPeriod) error {
			if _, err := verifyBlitzProfile(flow.Rules, role); err != nil {
				return err
			}
			roster, err := p.BlitzRoster(flow.Rules, account, role.ID, when)
			if err != nil {
				return err
			}
			return p.CreditDungeonClear(flow.Rules, role.ID, roster, when.Week, clear)
		})
}

// RecordAradPassClear applies only explicitly assigned, current pass rows
// from a server plan. The historical 516 assignment/alternate policy isn't
// inferred from the [mission change level] scalar.
func (s *Store) RecordAradPassClear(ctx context.Context, flow LegacyPassFlow, account, actor int64,
	now time.Time, runID string, plan []events.LegacyPassAssignment, clear events.LegacyPassClear,
) (events.LegacyPassProgress, error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 516 {
		return events.LegacyPassProgress{}, events.ErrLegacyPassClosed
	}
	if runID == "" || len(runID) > 128 || strings.Contains(runID, "/") || len(plan) == 0 {
		return events.LegacyPassProgress{}, fmt.Errorf("invalid Arad Pass settlement or empty mission plan")
	}
	p, _, _, err := s.mutateLegacyPass(ctx, account, actor, flow.Source, when.Season,
		fmt.Sprintf("clear-%d-%s", actor, runID), flow.Rules,
		func(role Character, p *events.LegacyPassProgress) (catalog.LegacyPassReward, error) {
			if p.Week > when.Week || p.RosterDay > when.Day {
				return catalog.LegacyPassReward{}, fmt.Errorf("stale Arad Pass settlement period")
			}
			current := map[string][]uint32{}
			for _, m := range plan {
				if m.Group != "normal mission" && m.Group != "normal alter mission" && m.Group != catalog.AradRoyalMissionGroup {
					return catalog.LegacyPassReward{}, fmt.Errorf("unknown Arad Pass mission group")
				}
				period := when.Week
				if m.Group == catalog.AradRoyalMissionGroup {
					// Royal tasks use the separate selected-role route. A
					// normal weekly plan must never install Royal candidates.
					return catalog.LegacyPassReward{}, fmt.Errorf("unexpected Royal mission in the normal plan")
				}
				if m.Period != period || slices.Contains(current[m.Group+"/"+period], m.ID) {
					return catalog.LegacyPassReward{}, fmt.Errorf("stale or duplicate Arad Pass mission")
				}
				current[m.Group+"/"+period] = append(current[m.Group+"/"+period], m.ID)
			}
			if p.Assignments == nil {
				p.Assignments = map[string][]uint32{}
			}
			for _, group := range []string{"normal mission", "normal alter mission"} {
				key := group + "/" + when.Week
				selected := current[key]
				slices.Sort(selected)
				if previous, ok := p.Assignments[key]; ok && !slices.Equal(previous, selected) {
					return catalog.LegacyPassReward{}, fmt.Errorf("Arad Pass mission plan changed midweek")
				}
				p.Assignments[key] = selected
			}
			p.RosterDay = when.Day
			return catalog.LegacyPassReward{}, p.CreditDungeonClear(flow.Rules, role.ID, plan, when.Week, clear)
		}, nil)
	return p, err
}

// LegacyPassRewardMail preserves the source localization keys and grant.
// This is a durable candidate outbox, not a stand-in for a native mail packet.
type LegacyPassRewardMail struct {
	Event       uint16
	Recipient   int64
	Reward      catalog.LegacyPassReward
	EnqueuedAt  time.Time
	CollectedAt time.Time `json:"collected_at,omitempty"`
}

const legacyPassOutbox = "us224_legacy_pass_candidate_mail"

func legacyPassMailScope(flow LegacyPassFlow, account, actor int64, now time.Time, track, slot uint32,
) (legacyPassScope, string, string, error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil {
		return legacyPassScope{}, "", "", err
	}
	scope := legacyPassScope{account, actor, flow.Rules.Event, flow.Source, when.Season}
	key, err := scope.key()
	if err != nil || track > 2 || slot == 0 {
		return legacyPassScope{}, "", "", events.ErrLegacyPassClaim
	}
	return scope, key, fmt.Sprintf("%s/%d/%d", key, track, slot), nil
}

func (m LegacyPassRewardMail) matches(scope legacyPassScope, award catalog.LegacyPassReward, now time.Time) bool {
	return m.Recipient == scope.actor && m.Event == scope.event && m.Reward == award &&
		!m.EnqueuedAt.IsZero() && !now.Before(m.EnqueuedAt) &&
		(m.CollectedAt.IsZero() || (!m.CollectedAt.Before(m.EnqueuedAt) && !now.Before(m.CollectedAt)))
}

func enqueueLegacyPassMail(tx *db100.Tx, flow LegacyPassFlow, scope legacyPassScope, p *events.LegacyPassProgress,
	mailKey string, now time.Time, track, slot uint32,
) (LegacyPassRewardMail, error) {
	award, err := p.Claim(flow.Rules, scope.actor, track, slot)
	if err != nil {
		return LegacyPassRewardMail{}, err
	}
	if award.Title == "" || award.Message == "" {
		return LegacyPassRewardMail{}, fmt.Errorf("legacy reward mail text keys are missing")
	}
	if _, err := flow.usableItem(award.Template, now); err != nil {
		return LegacyPassRewardMail{}, err
	}
	mail := LegacyPassRewardMail{Event: scope.event, Recipient: scope.actor, Reward: award, EnqueuedAt: now.UTC()}
	return mail, tx.Put(legacyPassOutbox, mailKey, mail)
}

func (s *Store) EnqueueLegacyPassReward(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
	track, slot uint32,
) (mail LegacyPassRewardMail, created bool, err error) {
	scope, key, mailKey, err := legacyPassMailScope(flow, account, actor, now, track, slot)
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
		if scope.event == 802 {
			role, e := row.character()
			if e != nil {
				return e
			}
			if _, e = verifyBlitzProfile(flow.Rules, role); e != nil {
				return e
			}
		}
		exists, e := tx.Get(legacyPassOutbox, mailKey, &mail)
		if e != nil {
			return e
		}
		if exists {
			idx := slices.IndexFunc(flow.Rules.Rewards, func(r catalog.LegacyPassReward) bool {
				return r.Track == track && r.Slot == slot
			})
			if idx < 0 || !mail.matches(scope, flow.Rules.Rewards[idx], now) {
				return events.ErrLegacyPassClaim
			}
			return nil // same actor can recover the same committed mail on retry
		}
		var p events.LegacyPassProgress
		if _, e = tx.Get(legacyPassTable, key, &p); e != nil {
			return e
		}
		if mail, e = enqueueLegacyPassMail(tx, flow, scope, &p, mailKey, now, track, slot); e != nil {
			return e
		}
		if e = tx.Put(legacyPassTable, key, p); e != nil {
			return e
		}
		created = true
		return nil
	})
	if err != nil {
		return LegacyPassRewardMail{}, false, err
	}
	return
}

// EnqueueAradPassClaims applies one candidate CMD680 intent. A non-zero
// native index is a displayed level, not the source's compact slot. An
// aggregate intent is confined to one track. All new claim flags and their
// outbox rows commit together. Rows claimed by a different character on
// this account aren't reassigned, disclosed, or queued again.
//
// This is not the wire dispatcher. Until status and native mailbox delivery
// are available, callers must not turn this transaction into a client ACK.
func (s *Store) EnqueueAradPassClaims(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
	track, level uint32,
) ([]LegacyPassRewardMail, int, error) {
	if flow.Rules.Event != 516 {
		return nil, 0, events.ErrLegacyPassClaim
	}
	return s.enqueueLegacyPassClaims(ctx, flow, account, actor, now, track, level, nil)
}

// PrepareAradPassClaims encodes a candidate response from the exact proposed
// commit, before any claim or attachment is durable. prepare must be a local
// encoder: it must not send packets or call storage while the transaction is
// open. No live mailbox is implied by this operation.
func (s *Store) PrepareAradPassClaims(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
	track, level uint32, prepare func(events.LegacyPassProgress) error,
) ([]LegacyPassRewardMail, int, error) {
	if flow.Rules.Event != 516 || prepare == nil {
		return nil, 0, fmt.Errorf("invalid Arad Pass response encoder scope")
	}
	return s.enqueueLegacyPassClaims(ctx, flow, account, actor, now, track, level, prepare)
}

// PrepareBlitzPassClaims fixes this season's bound receiver and prepares the
// projected UI from the same pending transaction. Native mail is not
// implemented; the outbox is only for isolated replay.
func (s *Store) PrepareBlitzPassClaims(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
	track, level uint32, prepare func(events.LegacyPassProgress) error,
) ([]LegacyPassRewardMail, int, error) {
	if flow.Rules.Event != 802 || prepare == nil {
		return nil, 0, fmt.Errorf("invalid Blitz Pass response encoder scope")
	}
	return s.enqueueLegacyPassClaims(ctx, flow, account, actor, now, track, level, prepare)
}

func (s *Store) enqueueLegacyPassClaims(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
	track, level uint32, prepare func(events.LegacyPassProgress) error,
) (out []LegacyPassRewardMail, created int, err error) {
	blitz := flow.Rules.Event == 802
	if (!blitz && flow.Rules.Event != 516) || track > 2 || (track == 2 && (blitz || level != 0)) {
		return nil, 0, events.ErrLegacyPassClaim
	}
	scope, key, _, err := legacyPassMailScope(flow, account, actor, now, track, 1)
	if err != nil {
		return nil, 0, err
	}
	seen := map[uint32]bool{}
	var rows []catalog.LegacyPassReward
	for _, award := range flow.Rules.Rewards {
		if award.Track != track || (level != 0 && award.Level != level) {
			continue
		}
		if seen[award.Slot] || award.Slot == 0 || award.Level == 0 || (blitz && (award.Slot != award.Level || award.Level > 40)) ||
			award.Template == 0 || award.Amount == 0 || award.Title == "" || award.Message == "" {
			return nil, 0, events.ErrLegacyPassClaim
		}
		seen[award.Slot] = true
		rows = append(rows, award)
	}
	if len(rows) == 0 || (level != 0 && len(rows) != 1) {
		return nil, 0, events.ErrLegacyPassClaim
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, err := scope.actorRow(tx)
		if err != nil {
			return err
		}
		var p events.LegacyPassProgress
		if _, err := tx.Get(legacyPassTable, key, &p); err != nil {
			return err
		}
		if blitz {
			if p.CharacterID != actor {
				return events.ErrLegacyPassUnbound
			}
			role, err := row.character()
			if err != nil {
				return err
			}
			if _, err := verifyBlitzProfile(flow.Rules, role); err != nil {
				return err
			}
		}
		if track != 0 && p.Tracks&(1<<track) == 0 {
			return events.ErrLegacyPassClaim
		}
		currentLevel := p.Level(flow.Rules)
		for _, award := range rows {
			if award.Level > currentLevel {
				continue
			}
			mailKey := fmt.Sprintf("%s/%d/%d", key, track, award.Slot)
			var mail LegacyPassRewardMail
			exists, err := tx.Get(legacyPassOutbox, mailKey, &mail)
			if err != nil {
				return err
			}
			if exists {
				owner := scope
				owner.actor = mail.Recipient
				if owner.actor <= 0 || (blitz && owner.actor != actor) || !mail.matches(owner, award, now) ||
					!p.Claims[fmt.Sprintf("%d/%d", track, award.Slot)] {
					return fmt.Errorf("inconsistent %d pass claim and outbox", flow.Rules.Event)
				}
				if owner.actor == actor {
					out = append(out, mail)
				}
				continue
			}
			mail, err = enqueueLegacyPassMail(tx, flow, scope, &p, mailKey, now, track, award.Slot)
			if err != nil {
				return err
			}
			created++
			out = append(out, mail)
		}
		if len(out) == 0 {
			return events.ErrLegacyPassClaim
		}
		if prepare != nil {
			snapshot := p
			snapshot.Claims = maps.Clone(p.Claims)
			snapshot.Missions = maps.Clone(p.Missions)
			snapshot.Assignments = maps.Clone(p.Assignments)
			for key, ids := range snapshot.Assignments {
				snapshot.Assignments[key] = slices.Clone(ids)
			}
			if err := prepare(snapshot); err != nil {
				return err
			}
		}
		if created == 0 {
			return nil
		}
		return tx.Put(legacyPassTable, key, p)
	})
	if err != nil {
		return nil, 0, err
	}
	return out, created, nil
}

// PendingLegacyPassRewards reads the authenticated character's uncollected
// outbox rows using only author-defined keys. It doesn't consume mail and
// never returns a reward addressed to a different character on the account.
// The existing candidate season gate also applies to this read.
func (s *Store) PendingLegacyPassRewards(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
) (out []LegacyPassRewardMail, err error) {
	scope, key, _, err := legacyPassMailScope(flow, account, actor, now, 0, 1)
	if err != nil {
		return nil, err
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := scope.actorRow(tx); err != nil {
			return err
		}
		for _, award := range flow.Rules.Rewards {
			var mail LegacyPassRewardMail
			found, err := tx.Get(legacyPassOutbox, fmt.Sprintf("%s/%d/%d", key, award.Track, award.Slot), &mail)
			if err != nil {
				return err
			}
			if !found || mail.Recipient != actor || !mail.CollectedAt.IsZero() {
				continue
			}
			if !mail.matches(scope, award, now) {
				return fmt.Errorf("inconsistent pending legacy pass reward")
			}
			out = append(out, mail)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CollectLegacyPassReward applies a pending attachment and mailbox receipt
// in one transaction. A full bag does not mark the attachment collected.
func (s *Store) CollectLegacyPassReward(ctx context.Context, flow LegacyPassFlow, account, actor int64, now time.Time,
	track, slot uint32, grant func(Character, catalog.LegacyPassItem, uint32) (json.RawMessage, error),
) (out Character, collected bool, err error) {
	scope, _, mailKey, err := legacyPassMailScope(flow, account, actor, now, track, slot)
	if err != nil || grant == nil {
		return Character{}, false, events.ErrLegacyPassClaim
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		row, e := scope.actorRow(tx)
		if e != nil {
			return e
		}
		var mail LegacyPassRewardMail
		found, e := tx.Get(legacyPassOutbox, mailKey, &mail)
		if e != nil {
			return e
		}
		idx := slices.IndexFunc(flow.Rules.Rewards, func(r catalog.LegacyPassReward) bool {
			return r.Track == track && r.Slot == slot
		})
		if !found || idx < 0 || !mail.matches(scope, flow.Rules.Rewards[idx], now) ||
			mail.Reward.Template == 0 || mail.Reward.Amount == 0 {
			return events.ErrLegacyPassClaim
		}
		out, e = row.character()
		if e != nil || !mail.CollectedAt.IsZero() {
			return e
		}
		if scope.event == 802 {
			if _, e = verifyBlitzProfile(flow.Rules, out); e != nil {
				return e
			}
		}
		item, e := flow.usableItem(mail.Reward.Template, now)
		if e != nil {
			return e
		}
		next, e := grant(out, item, mail.Reward.Amount)
		if e != nil {
			return e
		}
		if !json.Valid(next) {
			return fmt.Errorf("invalid legacy pass inventory mutation")
		}
		row.State, out.State = next, next
		if e = tx.Put("characters", idKey(actor), row); e != nil {
			return e
		}
		mail.CollectedAt = now.UTC()
		if e = tx.Put(legacyPassOutbox, mailKey, mail); e != nil {
			return e
		}
		collected = true
		return nil
	})
	if err != nil {
		return Character{}, false, err
	}
	return
}
