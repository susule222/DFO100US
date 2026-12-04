package main

import (
	"context"
	"time"

	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

type aradRoyalMenuEntry struct {
	selector uint32
	role     int64
	eligible bool
}

// aradRoyalSelectionMenu is the trusted, account-scoped state for one open
// menu. The wire operand is not a role identifier. No production source for
// the opaque client menu value has been registered yet.
type aradRoyalSelectionMenu struct {
	account, actor, before int64
	source, season         string
	selectionAllowed       bool
	entries                []aradRoyalMenuEntry
}

// candidateRoyalMenuForV224 consumes the exact ordered role snapshot used to
// build a full, stock NOTI2 mode-2 list, not a new sort at confirmation time.
// The reader clears both trees (0x143801dc9), then appends stock rows to the
// normal vector. 0x141079c23 inserts selector = normalCount-1 + altCount;
// CharacterListV224 writes a zero group byte for every row, so altCount is 0.
// Other modes, augmented rosters and the real channel eligibility checks
// must not be inferred from this constructor.
func candidateRoyalMenuForV224(flow storage.LegacyPassFlow, account, actor, before int64, now time.Time,
	rows []storage.Character, permitted func(storage.Character) bool,
) (aradRoyalSelectionMenu, error) {
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 516 || account <= 0 || actor <= 0 || before < 0 ||
		len(rows) == 0 || len(rows) > 65535 || permitted == nil {
		return aradRoyalSelectionMenu{}, events.ErrAradRoyalSelection
	}
	m := aradRoyalSelectionMenu{account: account, actor: actor, before: before, source: flow.Source, season: when.Season,
		selectionAllowed: true, entries: make([]aradRoyalMenuEntry, 0, len(rows))}
	ids, hasActor := make(map[int64]bool, len(rows)), false
	for slot, role := range rows {
		if role.ID <= 0 || role.AccountID != account || role.ConfigVersion != flow.Source || ids[role.ID] {
			return aradRoyalSelectionMenu{}, events.ErrAradRoyalSelection
		}
		hasActor = hasActor || role.ID == actor
		ids[role.ID] = true
		m.entries = append(m.entries, aradRoyalMenuEntry{uint32(slot), role.ID, permitted(role)})
	}
	if !hasActor || (before != 0 && !ids[before]) {
		return aradRoyalSelectionMenu{}, events.ErrAradRoyalSelection
	}
	return m, nil
}

// projectCandidateRoyalSelector patches the only confirmed word in NOTI2217
// from the same menu and committed state. An unmapped role is not advertised
// as unselected and the unknown flags are never supplied by this function.
func projectCandidateRoyalSelector(base []byte, p events.LegacyPassProgress, m aradRoyalSelectionMenu) ([protocol.AradPassAuxBytes]byte, error) {
	a, err := protocol.DecodeAradPassAux(base)
	if err != nil {
		return [protocol.AradPassAuxBytes]byte{}, err
	}
	if p.RoyalCharacterID == 0 {
		return a.WithRoyalSelector(protocol.AradRoyalNoSelector), nil
	}
	if p.HasRoyalCharacter(p.RoyalCharacterID) {
		for _, e := range m.entries {
			if e.role == p.RoyalCharacterID && e.selector != protocol.AradRoyalNoSelector {
				return a.WithRoyalSelector(e.selector), nil
			}
		}
	}
	return [protocol.AradPassAuxBytes]byte{}, events.ErrAradRoyalSelection
}

func applyCandidateAradRoyalSelection(ctx context.Context, store *storage.Store, flow storage.LegacyPassFlow,
	account, actor int64, menu aradRoyalSelectionMenu, cmd uint16, body []byte, now time.Time,
) (events.LegacyPassProgress, error) {
	selector, err := protocol.DecodeAradRoyalSelection(cmd, body)
	if err != nil {
		return events.LegacyPassProgress{}, err
	}
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || !menu.selectionAllowed || account <= 0 || actor <= 0 || menu.account != account || menu.actor != actor ||
		menu.source != flow.Source || menu.season != when.Season {
		return events.LegacyPassProgress{}, events.ErrAradRoyalSelection
	}
	var target int64
	selectors, roles := map[uint32]bool{}, map[int64]bool{}
	for _, e := range menu.entries {
		if selectors[e.selector] || roles[e.role] || e.selector == protocol.AradRoyalNoSelector || e.role <= 0 {
			return events.LegacyPassProgress{}, events.ErrAradRoyalSelection
		}
		selectors[e.selector], roles[e.role] = true, true
		if selector == e.selector && e.eligible {
			target = e.role
		}
	}
	if target == 0 {
		return events.LegacyPassProgress{}, events.ErrAradRoyalSelection
	}
	return store.SelectRoyalAradPassCharacter(ctx, flow, account, actor, menu.before, target, now)
}
