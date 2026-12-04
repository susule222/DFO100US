package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func stockBlitzSelectPayload(selector uint32) []byte {
	p := binary.LittleEndian.AppendUint32(nil, protocol.EventIDNewCharacterPass)
	p = binary.LittleEndian.AppendUint32(p, 1)
	return binary.LittleEndian.AppendUint32(p, selector)
}

func blitzTestRoster(roles ...storage.Character) []blitzV224RosterRow {
	rows := make([]blitzV224RosterRow, 0, len(roles))
	for i, c := range roles {
		rows = append(rows, blitzV224RosterRow{role: c,
			wire: protocol.CharacterRow{Slot: uint16(i), Name: c.Name, Profession: c.Profession, Advancement: 5, Level: 100}})
	}
	return rows
}

func TestBlitzV224RosterSelectionAndScopedOpenReadback(t *testing.T) {
	f := newPassFlowFixture(t, 802)
	ctx := context.Background()
	caller := f.role(t, "BlitzRosterA", 0, 5)
	target := f.role(t, "BlitzRosterB", 2, 5)
	other := f.role(t, "BlitzRosterC", 2, 5)
	staleProfile := f.role(t, "BlitzRosterD", 2, 4)
	now := f.flow.Season.Starts.Add(10 * time.Hour)
	when, _ := f.flow.Season.Periods(f.flow.Rules, now)
	rows := blitzTestRoster(caller, target, other, staleProfile)
	permit := func(role storage.Character) bool { return role.ID != other.ID }
	menu, wire, err := candidateBlitzRosterForV224(f.flow, f.account, caller.ID, now, 20, rows, true, permit)
	if err != nil || len(wire) < 15 || wire[0] != 2 || binary.LittleEndian.Uint16(wire[13:15]) != uint16(len(rows)) {
		t.Fatalf("wrong full NOTI2 input for the selection snapshot: %v", err)
	}
	for i, off := 0, 15; i < len(rows); i++ {
		n := int(binary.LittleEndian.Uint32(wire[off+2:]))
		if binary.LittleEndian.Uint16(wire[off:]) != uint16(i) || string(wire[off+6:off+6+n]) != rows[i].role.Name ||
			wire[off+6+n+74] != 0 || menu.entries[i].role != rows[i].role.ID {
			t.Fatalf("selector %d was not derived from the exact normal group row", i)
		}
		off += 95 + n
	}
	base := legacyPassStatusBase{f.account, caller.ID, f.flow.Source, when, bytes.Repeat([]byte{0x73}, protocol.NewCharacterPassStatusBytes)}
	expectBinding := func(m blitzRosterMenu, base legacyPassStatusBase, who int64, want uint32) {
		t.Helper()
		rev := f.store.Database().Revision()
		n, err := projectCandidateBlitzOpen(ctx, f.store, f.flow, f.account, who, now, m, base)
		if err != nil || n.Kind != 0 || n.ID != protocol.NotiNewCharacterPass || len(n.Payload) != protocol.NewCharacterPassStatusBytes ||
			binary.LittleEndian.Uint32(n.Payload[23:27]) != want || !bytes.Equal(n.Payload[:23], base.body[:23]) ||
			!bytes.Equal(n.Payload[27:], base.body[27:]) || f.store.Database().Revision() != rev {
			t.Fatalf("other-role preview should only patch the selector: want %08x: %v", want, err)
		}
	}
	expectBinding(menu, base, caller.ID, protocol.BlitzNoSelector)
	apply := func(m blitzRosterMenu, at time.Time, selector uint32) (events.LegacyPassProgress, error) {
		return applyCandidateBlitzSelection(ctx, f.store, f.flow, f.account, caller.ID, at, m, 681, stockBlitzSelectPayload(selector))
	}
	for _, selector := range []uint32{0, 2, 4, uint32(target.ID), protocol.BlitzNoSelector} {
		if _, err := apply(menu, now, selector); err == nil {
			t.Fatalf("invalid, blocked or database ID selector %d was accepted", selector)
		}
	}
	if _, err := apply(menu, now, 3); !errors.Is(err, events.ErrLegacyPassProfile) {
		t.Fatalf("roster snapshot bypassed the persisted growth type: %v", err)
	}
	blocked := menu
	blocked.selectAllowed = false
	if _, err := apply(blocked, now, 1); err == nil {
		t.Fatal("selection on a disallowed channel")
	}
	if _, err := apply(menu, now.AddDate(0, 0, 1), 1); err == nil {
		t.Fatal("stale roster across a day boundary")
	}
	p, err := apply(menu, now, 1)
	mission := catalog.NewCharacterPassSeasonGroup + "/" + when.Season + "/1"
	if err != nil || p.CharacterID != target.ID || p.XP != 0 || !p.Missions[mission].Awarded ||
		len(p.Assignments["daily random mission/"+when.Day]) != 3 {
		t.Fatalf("stock selector 1 did not atomically bind the right role: %+v %v", p, err)
	}
	expectBinding(menu, base, caller.ID, 1)
	if _, err := f.store.ReadBlitzPassProgress(ctx, f.flow, f.account, caller.ID, now); !errors.Is(err, events.ErrLegacyPassUnbound) {
		t.Fatal("selecting role saw the bound peer's private pass status")
	}
	sameRevision := f.store.Database().Revision()
	if p, err := apply(menu, now, 1); err != nil || !p.Missions[mission].Awarded || f.store.Database().Revision() != sameRevision {
		t.Fatal("replayed selection wrote a second mission or rerolled its assignment")
	}
	allowed, _, err := candidateBlitzRosterForV224(f.flow, f.account, caller.ID, now, 20, rows, true, func(storage.Character) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply(allowed, now, 2); !errors.Is(err, events.ErrLegacyPassUnbound) {
		t.Fatal("second role replaced the committed season selection")
	}
	incomplete, _, err := candidateBlitzRosterForV224(f.flow, f.account, caller.ID, now, 20, rows[:1], true, permit)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := projectCandidateBlitzOpen(ctx, f.store, f.flow, f.account, caller.ID, now, incomplete, base); err == nil || n.ID != 0 {
		t.Fatal("missing bound role was reported as unselected")
	}
	targetMenu, _, err := candidateBlitzRosterForV224(f.flow, f.account, target.ID, now, 20, rows, true, permit)
	if err != nil {
		t.Fatal(err)
	}
	boundBase := base
	boundBase.actor = target.ID
	boundBase.body = bytes.Clone(base.body)
	setBlitzFixtureMissionRows(boundBase.body, p, when)
	n, err := projectCandidateBlitzOpen(ctx, f.store, f.flow, f.account, target.ID, now, targetMenu, boundBase)
	if err != nil || n.ID != 2104 || binary.LittleEndian.Uint32(n.Payload[23:27]) != 1 ||
		binary.LittleEndian.Uint16(n.Payload[1:3]) != 1 || binary.LittleEndian.Uint32(n.Payload[273:277]) != 1 ||
		binary.LittleEndian.Uint32(n.Payload[277:281]) != 1 {
		t.Fatalf("bound-role projection did not combine selector + main + mission state: %v", err)
	}
	if n, err := projectCandidateBlitzOpen(ctx, f.store, f.flow, f.account, target.ID, now, targetMenu, base); err == nil || n.ID != 0 {
		t.Fatal("different role's opaque template was accepted")
	}
}

func TestBlitzTwoRosterConfirmationsBindExactlyOneRole(t *testing.T) {
	f := newPassFlowFixture(t, 802)
	ctx := context.Background()
	a, b := f.role(t, "BlitzRosterRaceA", 2, 5), f.role(t, "BlitzRosterRaceB", 2, 5)
	foreignAccount, err := f.store.DevelopmentAccount(ctx, "blitz-roster-foreign")
	if err != nil {
		t.Fatal(err)
	}
	foreignFixture := f
	foreignFixture.account = foreignAccount
	foreign := foreignFixture.role(t, "BlitzForeign", 2, 5)
	now := f.flow.Season.Starts.Add(10 * time.Hour)
	permit := func(storage.Character) bool { return true }
	if _, _, err := candidateBlitzRosterForV224(f.flow, f.account, a.ID, now, 20, blitzTestRoster(a, foreign), true, permit); err == nil {
		t.Fatal("foreign account entered the candidate roster")
	}
	if _, err := f.store.SelectBlitzPassRosterRole(ctx, f.flow, f.account, a.ID, foreign.ID, now); err == nil {
		t.Fatal("foreign account bypassed the roster transaction")
	}
	m, _, err := candidateBlitzRosterForV224(f.flow, f.account, a.ID, now, 20, blitzTestRoster(a, b), true, permit)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := range uint32(2) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := applyCandidateBlitzSelection(ctx, f.store, f.flow, f.account, a.ID, now, m, 681, stockBlitzSelectPayload(i))
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	var accepted, rejected int
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, events.ErrLegacyPassUnbound):
			rejected++
		default:
			t.Fatal(err)
		}
	}
	bound, err := f.store.ReadBlitzPassBinding(ctx, f.flow, f.account, a.ID, now)
	if accepted != 1 || rejected != 1 || err != nil || (bound != a.ID && bound != b.ID) {
		t.Fatalf("single season binding not atomic: %d/%d target=%d err=%v", accepted, rejected, bound, err)
	}
}
