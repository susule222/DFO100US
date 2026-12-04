package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func newRoyalFixture(t *testing.T) passFlowFixture {
	t.Helper()
	dir := os.Getenv("US100_TEST_ARAD_ROYAL_SOURCE")
	if dir == "" {
		t.Skip("original 516 EVT export required")
	}
	f := newPassFlowFixture(t, 516)
	base := filepath.Join(dir, "01-newaradpassevent.evt")
	raw, err := os.ReadFile(base + ".bin")
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != catalog.AradRoyalEVTSHA256 {
		t.Fatalf("original Arad Pass EVT checksum mismatch: %v", err)
	}
	data, err := os.ReadFile(base + ".tokens.json")
	s := catalog.ScriptRecord{Path: catalog.AradRoyalEVTPath, SHA256: catalog.AradRoyalEVTSHA256}
	if err != nil || json.Unmarshal(data, &s.Cells) != nil {
		t.Fatalf("cannot read original Arad Pass typed cells: %v", err)
	}
	policy, err := catalog.ParseAradRoyalRules(s)
	if err != nil || !policy.Matches(f.flow.Rules) || policy.MaxReselections() != 1 || policy.FirstReward[3].Template != 10319255 {
		t.Fatalf("Arad Royal EVT and bundle mismatch: %+v", err)
	}
	f.flow.Royal = &policy
	return f
}

func aradRoyalPacket(selector uint32) []byte {
	p := binary.LittleEndian.AppendUint32(nil, protocol.EventIDAradPass)
	p = binary.LittleEndian.AppendUint32(p, 1)
	return binary.LittleEndian.AppendUint32(p, selector)
}

func unlockTestRoyal(t *testing.T, f passFlowFixture, c storage.Character, now time.Time, track uint8) {
	t.Helper()
	when, err := f.flow.Season.Periods(f.flow.Rules, now)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = f.store.MutateLegacyPass(context.Background(), f.account, c.ID, f.flow.Source, when.Season, "", f.flow.Rules,
		func(p *events.LegacyPassProgress) (catalog.LegacyPassReward, error) {
			return catalog.LegacyPassReward{}, p.Unlock(f.flow.Rules, track)
		}, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func TestAradRoyalNativeSelectorAndHistoricalProperClear(t *testing.T) {
	f := newRoyalFixture(t)
	ctx := context.Background()
	a, b, c := f.role(t, "RoyalA", 0, 4), f.role(t, "RoyalB", 1, 4), f.role(t, "RoyalC", 1, 4)
	foreignAccount, err := f.store.DevelopmentAccount(ctx, "royal-foreign")
	if err != nil {
		t.Fatal(err)
	}
	other := f
	other.account = foreignAccount
	foreign := other.role(t, "ForeignRole", 1, 4)
	other = f
	other.flow.Source = fmt.Sprintf("%064x", 42)
	wrongSource := other.role(t, "MismatchedSource", 1, 4)
	now := f.flow.Season.Starts.Add(time.Hour)
	when, _ := f.flow.Season.Periods(f.flow.Rules, now)
	menu := aradRoyalSelectionMenu{
		account: f.account, actor: a.ID, source: f.flow.Source, season: when.Season, selectionAllowed: true,
		entries: []aradRoyalMenuEntry{{47, a.ID, true}, {79, b.ID, true}, {0, c.ID, true}, {555, foreign.ID, true}, {556, wrongSource.ID, true}},
	}
	selectRole := func(m aradRoyalSelectionMenu, selector uint32) (events.LegacyPassProgress, error) {
		return applyCandidateAradRoyalSelection(ctx, f.store, f.flow, f.account, a.ID, m, 681, aradRoyalPacket(selector), now)
	}
	unlockTestRoyal(t, f, a, now, 1)
	if _, err := selectRole(menu, 47); !errors.Is(err, events.ErrAradRoyalEntitlement) {
		t.Fatalf("Plus unlocked Royal: %v", err)
	}
	unlockTestRoyal(t, f, a, now, events.AradRoyalTrack)
	snapshot := f.store.Database().Revision()
	bad := menu
	bad.selectionAllowed = false
	if _, err := selectRole(bad, 47); !errors.Is(err, events.ErrAradRoyalSelection) {
		t.Fatal("closed channel selected a Royal character")
	}
	bad = menu
	bad.entries = []aradRoyalMenuEntry{{47, a.ID, false}}
	if _, err := selectRole(bad, 47); !errors.Is(err, events.ErrAradRoyalSelection) {
		t.Fatal("ineligible Royal character was selected")
	}
	bad.entries = []aradRoyalMenuEntry{{47, a.ID, true}, {47, b.ID, true}}
	if _, err := selectRole(bad, 47); !errors.Is(err, events.ErrAradRoyalSelection) {
		t.Fatal("ambiguous selector accepted")
	}
	for _, wireID := range []uint32{999, uint32(a.ID), 555, 556} {
		if _, err := selectRole(menu, wireID); err == nil {
			t.Fatalf("unverified or foreign selector %d was accepted", wireID)
		}
	}
	if f.store.Database().Revision() != snapshot {
		t.Fatal("rejected selection changed the database")
	}
	p, err := selectRole(menu, 47)
	if err != nil || p.RoyalCharacterID != a.ID || p.RoyalReselections != 0 || p.CharacterID != 0 {
		t.Fatalf("first Royal selection: %+v %v", p, err)
	}
	snapshot = f.store.Database().Revision()
	if _, err := selectRole(menu, 47); err != nil || f.store.Database().Revision() != snapshot {
		t.Fatal("same native intent consumed a reselection")
	}
	if _, err := selectRole(menu, 79); !errors.Is(err, events.ErrAradRoyalSelection) {
		t.Fatal("stale menu used the reselection allowance")
	}
	clear := events.LegacyPassClear{DungeonID: 1234, Proper: true}
	entry := catalog.AradRoyalMissionGroup + "/" + when.Season + "/1"
	record := func(actor int64, id string, v events.LegacyPassClear) (events.LegacyPassProgress, error) {
		return f.store.RecordRoyalAradPassClear(ctx, f.flow, f.account, actor, now, id, v)
	}
	if _, err = record(b.ID, "foreign-clear", clear); !errors.Is(err, events.ErrLegacyPassUnbound) {
		t.Fatal("non-selected teammate credited the Royal mission")
	}
	if p, err = record(a.ID, "improper", events.LegacyPassClear{DungeonID: clear.DungeonID, Scenario: true}); err != nil || p.Missions[entry].Count != 0 {
		t.Fatal("non-proper clear credited the Royal mission")
	}
	for i := range 99 {
		p, err = record(a.ID, fmt.Sprintf("run-%d", i), clear)
		if err != nil || p.Missions[entry].Count != uint32(i+1) || p.XP != 0 {
			t.Fatalf("wrong Royal clear at run %d: %+v %v", i, p.Missions, err)
		}
	}
	if len(p.Assignments) != 0 {
		t.Fatal("Royal-only play sequestered the normal weekly mission slots")
	}
	change := menu
	change.before = a.ID
	if p, err = selectRole(change, 79); err != nil || p.RoyalCharacterID != b.ID || p.RoyalReselections != 1 {
		t.Fatalf("first Royal reselection denied: %+v %v", p, err)
	}
	if _, err := selectRole(menu, 47); !errors.Is(err, events.ErrAradRoyalSelection) {
		t.Fatal("replayed initial confirmation overrode the newer binding")
	}
	if _, err := record(a.ID, "run-0", clear); !errors.Is(err, events.ErrLegacyPassUnbound) {
		t.Fatal("previous Royal character accepted after switching")
	}
	if p, err = record(b.ID, "run-0", clear); err != nil || p.Missions[entry].Count != 99 {
		t.Fatal("same settled run credited again across a role switch")
	}
	if p, err = record(b.ID, "hundredth", clear); err != nil || !p.Missions[entry].Awarded || p.XP != 600 || p.WeeklyXP != 600 {
		t.Fatalf("100 authored clears did not grant 600 EXP once: %+v %v", p, err)
	}
	if p, err = record(b.ID, "hundredth", clear); err != nil || p.XP != 600 {
		t.Fatal("repeated completion awarded extra EXP")
	}
	change.before = b.ID
	if _, err := selectRole(change, 0); !errors.Is(err, events.ErrAradRoyalSelection) {
		t.Fatal("a second Royal character change succeeded")
	}
	for _, role := range []storage.Character{a, b} {
		live, err := f.store.LiveCharacter(f.account, role.ID)
		if err != nil || !bytes.Equal(live.State, role.State) {
			t.Fatal("selection or mission automatically changed ordinary inventory")
		}
	}
}

func TestAradRoyalConcurrentReselectionAndPolicyGate(t *testing.T) {
	f := newRoyalFixture(t)
	ctx := context.Background()
	a, b, c := f.role(t, "RoyalStart", 0, 4), f.role(t, "RoyalNext", 1, 4), f.role(t, "RoyalAlternate", 1, 4)
	now := f.flow.Season.Starts.Add(time.Hour)
	unlockTestRoyal(t, f, a, now, events.AradRoyalTrack)
	selectRole := func(flow storage.LegacyPassFlow, before, target int64, at time.Time) (events.LegacyPassProgress, error) {
		return f.store.SelectRoyalAradPassCharacter(ctx, flow, f.account, a.ID, before, target, at)
	}
	bad := f.flow
	bad.Royal = nil
	if _, err := selectRole(bad, 0, a.ID, now); !errors.Is(err, events.ErrLegacyPassClosed) {
		t.Fatal("selection opened without proven policy")
	}
	bad = f.flow
	bad.Rules.WeeklyEarnedXP++
	if _, err := selectRole(bad, 0, a.ID, now); !errors.Is(err, events.ErrLegacyPassClosed) {
		t.Fatal("mutated rules passed source verification")
	}
	if _, err := selectRole(f.flow, 0, a.ID, f.flow.Season.Ends); !errors.Is(err, events.ErrLegacyPassClosed) {
		t.Fatal("selection opened after the historical end")
	}
	if _, err := selectRole(f.flow, 0, a.ID, now); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	out := make(chan error, 2)
	for _, id := range []int64{b.ID, c.ID} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := selectRole(f.flow, a.ID, id, now)
			if err == nil && (p.RoyalCharacterID != id || p.RoyalReselections != 1) {
				err = fmt.Errorf("invalid winning reselection %+v", p)
			}
			out <- err
		}()
	}
	wg.Wait()
	close(out)
	var successful, rejected int
	for err := range out {
		switch {
		case err == nil:
			successful++
		case errors.Is(err, events.ErrAradRoyalSelection):
			rejected++
		default:
			t.Fatal(err)
		}
	}
	if successful != 1 || rejected != 1 {
		t.Fatal("Royal selection allowance was not atomic")
	}
}

func TestAradRoyalV224RosterSelectorAndReadback(t *testing.T) {
	f := newRoyalFixture(t)
	ctx := context.Background()
	_ = f.role(t, "RoyalRosterA", 0, 4)
	b := f.role(t, "RoyalRosterB", 1, 4)
	c := f.role(t, "RoyalRosterC", 1, 4)
	now := f.flow.Season.Starts.Add(time.Hour)
	unlockTestRoyal(t, f, b, now, events.AradRoyalTrack)
	roles, err := f.store.Characters(ctx, f.account)
	if err != nil || len(roles) != 3 {
		t.Fatalf("cannot read exact ordered roster: %v", err)
	}
	var rows []protocol.CharacterRow
	for i, role := range roles {
		rows = append(rows, protocol.CharacterRow{Slot: uint16(i), Name: role.Name, Profession: role.Profession, Level: 100})
	}
	list, err := protocol.CharacterListV224(20, rows)
	if err != nil || list[0] != 2 || binary.LittleEndian.Uint16(list[13:]) != uint16(len(roles)) {
		t.Fatalf("unexpected stock NOTI2: %v", err)
	}
	for i, off := 0, 15; i < len(roles); i++ {
		n := int(binary.LittleEndian.Uint32(list[off+2:]))
		if string(list[off+6:off+6+n]) != roles[i].Name || binary.LittleEndian.Uint16(list[off:]) != uint16(i) || list[off+6+n+74] != 0 {
			t.Fatalf("row %d did not stay in stock V224 list order/group", i)
		}
		off += 95 + n
	}
	m, err := candidateRoyalMenuForV224(f.flow, f.account, b.ID, 0, now, roles, func(role storage.Character) bool { return role.ID != c.ID })
	if err != nil {
		t.Fatal(err)
	}
	base := []byte{0x11, 0x22, 0x33, 0x44, 99, 0, 0, 0, 8, 9}
	assertProjection := func(p events.LegacyPassProgress, menu aradRoyalSelectionMenu, want uint32) {
		t.Helper()
		out, err := projectCandidateRoyalSelector(base, p, menu)
		if err != nil || !bytes.Equal(out[:4], base[:4]) || !bytes.Equal(out[8:], base[8:]) || binary.LittleEndian.Uint32(out[4:]) != want {
			t.Fatalf("wrong NOTI2217 +4 projection for slot %d: %x %v", want, out, err)
		}
	}
	assertProjection(events.LegacyPassProgress{}, m, protocol.AradRoyalNoSelector)
	if _, err := applyCandidateAradRoyalSelection(ctx, f.store, f.flow, f.account, b.ID, m, 681, aradRoyalPacket(2), now); !errors.Is(err, events.ErrAradRoyalSelection) {
		t.Fatal("stock roster mapping exposed an ineligible third row")
	}
	p, err := applyCandidateAradRoyalSelection(ctx, f.store, f.flow, f.account, b.ID, m, 681, aradRoyalPacket(1), now)
	if err != nil || p.RoyalCharacterID != b.ID || p.RoyalCharacterID == 1 {
		t.Fatalf("wire selector was treated as a database ID: %+v %v", p, err)
	}
	assertProjection(p, m, 1)
	m.entries = m.entries[:1]
	if _, err := projectCandidateRoyalSelector(base, p, m); !errors.Is(err, events.ErrAradRoyalSelection) {
		t.Fatal("absent committed role was spuriously advertised as unselected")
	}
}
