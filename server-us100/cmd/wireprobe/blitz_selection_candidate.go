package main

import (
	"bytes"
	"context"
	"errors"
	"time"

	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

var errBlitzCandidateRoster = errors.New("invalid or unavailable 802 roster selection")

type blitzV224RosterRow struct {
	role storage.Character
	wire protocol.CharacterRow
}

type blitzRosterMenu struct {
	account, actor int64
	source         string
	period         events.LegacyPassPeriod
	selectAllowed  bool
	entries        []blitzSelectorEntry
}

type blitzSelectorEntry struct {
	role     int64
	eligible bool
}

// candidateBlitzRosterForV224 builds the list AND its menu from the same
// stock full mode-2 ordering. The native node constructor writes a zero-
// based normal count plus alternate count. CharacterListV224 emits only
// normal rows; cannot pass in an incremental, mixed or re-sorted roster.
// The eligibility predicate is from the trusted candidate channel policy.
func candidateBlitzRosterForV224(flow storage.LegacyPassFlow, account, actor int64, now time.Time, capacity uint16,
	rows []blitzV224RosterRow, channelAllowsSelection bool, permitted func(storage.Character) bool,
) (blitzRosterMenu, []byte, error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	grow := flow.Rules.Control.GrowType
	if err != nil || flow.Rules.Event != 802 || grow == nil || account <= 0 || actor <= 0 ||
		len(rows) == 0 || len(rows) > int(capacity) || permitted == nil {
		return blitzRosterMenu{}, nil, errBlitzCandidateRoster
	}
	menu := blitzRosterMenu{account: account, actor: actor, source: flow.Source, period: when,
		selectAllowed: channelAllowsSelection, entries: make([]blitzSelectorEntry, 0, len(rows))}
	seen := make(map[int64]bool, len(rows))
	wire := make([]protocol.CharacterRow, 0, len(rows))
	for i, row := range rows {
		c, v := row.role, row.wire
		if c.AccountID != account || c.ConfigVersion != flow.Source || c.ID <= 0 || seen[c.ID] ||
			v.Slot != uint16(i) || v.Name != c.Name || v.Profession != c.Profession || v.Advancement > 15 {
			return blitzRosterMenu{}, nil, errBlitzCandidateRoster
		}
		seen[c.ID] = true
		menu.entries = append(menu.entries, blitzSelectorEntry{c.ID, *grow == [2]byte{v.Profession, v.Advancement} && permitted(c)})
		wire = append(wire, v)
	}
	if !seen[actor] {
		return blitzRosterMenu{}, nil, errBlitzCandidateRoster
	}
	body, err := protocol.CharacterListV224(capacity, wire)
	if err != nil {
		return blitzRosterMenu{}, nil, err
	}
	return menu, body, nil
}

func (m blitzRosterMenu) matches(account, actor int64, source string, when events.LegacyPassPeriod) bool {
	return account > 0 && actor > 0 && m.account == account && m.actor == actor && m.source == source && m.period == when && len(m.entries) > 0
}

func applyCandidateBlitzSelection(ctx context.Context, store *storage.Store, flow storage.LegacyPassFlow,
	account, actor int64, now time.Time, m blitzRosterMenu, cmd uint16, payload []byte,
) (events.LegacyPassProgress, error) {
	selector, err := protocol.DecodeBlitzCharacterSelection(cmd, payload)
	if err != nil {
		return events.LegacyPassProgress{}, err
	}
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 802 || !m.matches(account, actor, flow.Source, when) || !m.selectAllowed ||
		uint64(selector) >= uint64(len(m.entries)) || !m.entries[selector].eligible {
		return events.LegacyPassProgress{}, errBlitzCandidateRoster
	}
	return store.SelectBlitzPassRosterRole(ctx, flow, account, actor, m.entries[selector].role, now)
}

// projectCandidateBlitzBinding returns only the selection word update atop
// an existing trusted, scoped 2104 view. The caller-role's level/mission
// projector remains separate, so a peer can see who was selected but does
// not gain access to that character's mission or reward state.
func projectCandidateBlitzBinding(ctx context.Context, store *storage.Store, flow storage.LegacyPassFlow,
	account, actor int64, now time.Time, m blitzRosterMenu, base legacyPassStatusBase,
) (outboundPacket, error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 802 || !m.matches(account, actor, flow.Source, when) || !base.matches(account, actor, flow.Source, when) {
		return outboundPacket{}, errBlitzCandidateRoster
	}
	var empty [protocol.NewCharacterPassStatusBytes]byte
	if bytes.Equal(base.body, empty[:]) {
		return outboundPacket{}, errBlitzCandidateRoster
	}
	s, err := protocol.DecodeNewCharacterPassStatus(base.body)
	if err != nil {
		return outboundPacket{}, err
	}
	target, err := store.ReadBlitzPassBinding(ctx, flow, account, actor, now)
	if err != nil {
		return outboundPacket{}, err
	}
	selector := uint32(protocol.BlitzNoSelector)
	if target != 0 {
		for i, row := range m.entries {
			if row.role == target {
				selector = uint32(i)
				break
			}
		}
		if selector == protocol.BlitzNoSelector {
			return outboundPacket{}, errBlitzCandidateRoster
		}
	}
	s.SetSelectedRoleNode(selector)
	out := s.Encode()
	return outboundPacket{"event_802_candidate_bound_selector", 0, protocol.NotiNewCharacterPass, out[:]}, nil
}

// projectCandidateBlitzOpen combines the proven fields for the selected
// role and limits every other role to the selection word. A full native
// template is still required; this is not a zero-frame initializer.
func projectCandidateBlitzOpen(ctx context.Context, store *storage.Store, flow storage.LegacyPassFlow,
	account, actor int64, now time.Time, m blitzRosterMenu, base legacyPassStatusBase,
) (outboundPacket, error) {
	n, err := projectCandidateBlitzBinding(ctx, store, flow, account, actor, now, m, base)
	if err != nil {
		return outboundPacket{}, err
	}
	s, err := protocol.DecodeNewCharacterPassStatus(n.Payload)
	if err != nil {
		return outboundPacket{}, err
	}
	selector := s.SelectedRoleNode()
	if selector == protocol.BlitzNoSelector || m.entries[selector].role != actor {
		return n, nil
	}
	base.body = n.Payload
	return projectCandidateBlitzPassStatus(ctx, store, flow, account, actor, now, base)
}
