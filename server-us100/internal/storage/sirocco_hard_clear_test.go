package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
)

func siroccoFixtureAudit() catalog.RaidAuctionAudit {
	return catalog.RaidAuctionAudit{
		Source: pvf.ArchiveSnapshot{Checksum: strings.Repeat("a", 64)},
		SiroccoHard: catalog.SiroccoHardClearRules{
			Script:      catalog.RaidAuctionScript{Path: "etc/raid/siroco/siroco.etc", SHA256: strings.Repeat("b", 64)},
			MemberLimit: 16, HardPartyLimit: 4,
			PhaseOneAll: []uint32{100000357, 100000358, 100000374},
			PhaseTwoAny: []uint32{100000367, 100000368, 100000369},
		},
		SirocoWeekly: catalog.RaidWeeklyAuction{
			Script: catalog.RaidAuctionScript{Path: "etc/raid/siroco/sirocoweeklybidding.etc", SHA256: strings.Repeat("c", 64)},
			Count:  []catalog.RaidCountRates{{HardSelector: 0, Pairs: [][2]uint32{{0, 90000}, {1, 10000}}}},
			Groups: []catalog.RaidWeeklyGroup{{ID: 1, Rows: []catalog.RaidWeeklyLot{{ID: 10325752, Path: "stackable/weekly.stk"}}}},
		},
	}
}

func raidTestID(n int) string { return fmt.Sprintf("%032x", n) }

func siroccoFixtureRole(t *testing.T, s *Store, n int, version string, party byte) SiroccoHardMember {
	t.Helper()
	ctx := context.Background()
	a, err := s.DevelopmentAccount(ctx, fmt.Sprintf("raid_user_%d", n))
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.CreateCharacter(ctx, Character{AccountID: a, Name: fmt.Sprintf("Raid%d", n), ConfigVersion: version, State: []byte("{}")}, 20)
	if err != nil {
		t.Fatal(err)
	}
	return SiroccoHardMember{Account: a, Character: r.ID, Party: party}
}

func siroccoMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func expectSiroccoError(t *testing.T, got, expected error) {
	t.Helper()
	if !errors.Is(got, expected) {
		t.Fatalf("got %v, want %v", got, expected)
	}
}

func exerciseSiroccoHandoff(t *testing.T, audit catalog.RaidAuctionAudit) {
	t.Helper()
	ctx := context.Background()
	cfg := Config{DBPath: filepath.Join(t.TempDir(), "raid.db"), SkipSeed: true}
	s, err := Open(ctx, cfg)
	siroccoMust(t, err)
	t.Cleanup(s.Close)
	a := siroccoFixtureRole(t, s, 1, audit.Source.Checksum, 0)
	b := siroccoFixtureRole(t, s, 2, audit.Source.Checksum, 1)
	outsider := siroccoFixtureRole(t, s, 3, audit.Source.Checksum, 1)
	incompatible := siroccoFixtureRole(t, s, 4, strings.Repeat("d", 64), 2)
	run := raidTestID(1)
	expectSiroccoError(t, s.RegisterSiroccoHardRaid(ctx, run, audit, []SiroccoHardMember{a, incompatible}), ErrSiroccoMember)
	siroccoMust(t, s.RegisterSiroccoHardRaid(ctx, run, audit, []SiroccoHardMember{b, a}))
	siroccoMust(t, s.RegisterSiroccoHardRaid(ctx, run, audit, []SiroccoHardMember{a, b})) // normalized roster order
	expectSiroccoError(t, s.RegisterSiroccoHardRaid(ctx, run, audit, []SiroccoHardMember{a, outsider}), ErrSiroccoReplay)
	_, err = s.SiroccoHardSettlementFor(ctx, run, a.Account, a.Character)
	expectSiroccoError(t, err, ErrNoRows)

	earlyBoss := SiroccoHardEncounter{Run: run, ID: raidTestID(2), Dungeon: 100000367, Party: a.Party}
	expectSiroccoError(t, s.RegisterSiroccoHardEncounter(ctx, earlyBoss, a.Account, a.Character), ErrSiroccoPhase)
	normalBoss := earlyBoss
	normalBoss.Dungeon = 100000269 // normal Sirocco: not a hard raid trigger
	expectSiroccoError(t, s.RegisterSiroccoHardEncounter(ctx, normalBoss, a.Account, a.Character), ErrSiroccoPhase)

	for i, dungeon := range []uint32{100000374, 100000357, 100000358} {
		e := SiroccoHardEncounter{Run: run, ID: raidTestID(10 + i), Dungeon: dungeon, Party: a.Party}
		receipt := raidTestID(20 + i)
		_, err := s.CommitSiroccoHardClear(ctx, e, a.Account, a.Character, receipt, nil)
		expectSiroccoError(t, err, ErrSiroccoPhase) // client/ordinary clear without server assignment
		expectSiroccoError(t, s.RegisterSiroccoHardEncounter(ctx, e, b.Account, b.Character), ErrSiroccoMember)
		siroccoMust(t, s.RegisterSiroccoHardEncounter(ctx, e, a.Account, a.Character))
		_, err = s.CommitSiroccoHardClear(ctx, e, b.Account, b.Character, receipt, nil)
		expectSiroccoError(t, err, ErrSiroccoMember)
		if i == 1 {
			_, err = s.CommitSiroccoHardClear(ctx, e, a.Account, a.Character, raidTestID(20), nil)
			expectSiroccoError(t, err, ErrSiroccoReplay)
		}
		got, err := s.CommitSiroccoHardClear(ctx, e, a.Account, a.Character, receipt, nil)
		siroccoMust(t, err)
		want := byte(1)
		if i == 2 {
			want = 2
		}
		if got.NextPhase != want || got.Final != nil {
			t.Fatalf("phase-one clear %d: %+v", dungeon, got)
		}
		replay, err := s.CommitSiroccoHardClear(ctx, e, a.Account, a.Character, receipt, nil)
		siroccoMust(t, err)
		if !reflect.DeepEqual(replay, got) {
			t.Fatal("clear retry changed original receipt")
		}
	}
	expectSiroccoError(t, s.RegisterSiroccoHardEncounter(ctx, normalBoss, a.Account, a.Character), ErrSiroccoPhase)
	_, err = s.SiroccoHardSettlementFor(ctx, run, b.Account, b.Character)
	expectSiroccoError(t, err, ErrNoRows)
	siroccoMust(t, s.RegisterSiroccoHardEncounter(ctx, earlyBoss, a.Account, a.Character))
	alt := SiroccoHardEncounter{Run: run, ID: raidTestID(3), Dungeon: 100000368, Party: b.Party}
	siroccoMust(t, s.RegisterSiroccoHardEncounter(ctx, alt, b.Account, b.Character))
	_, err = s.CommitSiroccoHardClear(ctx, alt, outsider.Account, outsider.Character, raidTestID(30), nil)
	expectSiroccoError(t, err, ErrSiroccoMember)
	_, err = s.CommitSiroccoHardClear(ctx, earlyBoss, a.Account, a.Character, raidTestID(30), &SiroccoWeeklyNomination{Group: 1, Template: 3166})
	expectSiroccoError(t, err, ErrSiroccoPrize)
	_, err = s.SiroccoHardSettlementFor(ctx, run, a.Account, a.Character)
	expectSiroccoError(t, err, ErrNoRows)

	// The entire in-instance progression and the two admissions have to
	// survive losing the first process/cache before a legitimate terminal.
	s.Close()
	s2, err := Open(ctx, cfg)
	siroccoMust(t, err)
	defer s2.Close()
	prize := &SiroccoWeeklyNomination{Group: 1, Template: 10325752}
	type finalAttempt struct {
		entry  SiroccoHardEncounter
		member SiroccoHardMember
		ID     string
		got    SiroccoHardResult
		err    error
	}
	attempts := []*finalAttempt{{entry: earlyBoss, member: a, ID: raidTestID(30)}, {entry: alt, member: b, ID: raidTestID(31)}}
	var wg sync.WaitGroup
	for _, x := range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x.got, x.err = s2.CommitSiroccoHardClear(ctx, x.entry, x.member.Account, x.member.Character, x.ID, prize)
		}()
	}
	wg.Wait()
	var winner *finalAttempt
	for _, x := range attempts {
		if x.err == nil {
			if winner != nil {
				t.Fatal("two hard final rooms produced settlement")
			}
			winner = x
		} else {
			expectSiroccoError(t, x.err, ErrSiroccoPhase)
		}
	}
	if winner == nil || winner.got.NextPhase != 3 || winner.got.Final == nil ||
		winner.got.Final.FinalDungeon != winner.entry.Dungeon || winner.got.Final.WeeklyLot == nil ||
		winner.got.Final.WeeklyLot.Item.ID != prize.Template {
		t.Fatalf("wrong hard final result: %+v", winner)
	}
	if k := s2.Database().Keys(siroccoWeeklyOutbox); len(k) != 1 || k[0] != run {
		t.Fatalf("want exactly one durable handoff, got %v", k)
	}
	_, err = s2.CommitSiroccoHardClear(ctx, winner.entry, winner.member.Account, winner.member.Character, winner.ID, nil)
	expectSiroccoError(t, err, ErrSiroccoReplay)
	x, err := s2.CommitSiroccoHardClear(ctx, winner.entry, winner.member.Account, winner.member.Character, winner.ID, prize)
	siroccoMust(t, err)
	if !reflect.DeepEqual(x, winner.got) {
		t.Fatal("repeating the accepted clear changed its result")
	}
	out, err := s2.SiroccoHardSettlementFor(ctx, run, b.Account, b.Character)
	siroccoMust(t, err)
	if !reflect.DeepEqual(out, *x.Final) || !reflect.DeepEqual(out.Roster, []SiroccoHardMember{a, b}) {
		t.Fatalf("participant did not read the same handoff and frozen roster: %+v", out)
	}
	_, err = s2.SiroccoHardSettlementFor(ctx, run, outsider.Account, outsider.Character)
	expectSiroccoError(t, err, ErrSiroccoMember)

	// Second server instance cannot reattach the first instance's room.
	run2 := raidTestID(90)
	siroccoMust(t, s2.RegisterSiroccoHardRaid(ctx, run2, audit, []SiroccoHardMember{b}))
	e := winner.entry
	e.Run, e.Party = run2, b.Party
	expectSiroccoError(t, s2.RegisterSiroccoHardEncounter(ctx, e, b.Account, b.Character), ErrSiroccoReplay)
	for i, dungeon := range []uint32{100000357, 100000358, 100000374, 100000369} {
		e := SiroccoHardEncounter{Run: run2, ID: raidTestID(50 + i), Dungeon: dungeon, Party: b.Party}
		siroccoMust(t, s2.RegisterSiroccoHardEncounter(ctx, e, b.Account, b.Character))
		if i == 0 {
			_, err := s2.CommitSiroccoHardClear(ctx, e, b.Account, b.Character, winner.ID, nil)
			expectSiroccoError(t, err, ErrSiroccoReplay)
		}
		got, err := s2.CommitSiroccoHardClear(ctx, e, b.Account, b.Character, raidTestID(60+i), nil)
		siroccoMust(t, err)
		if i == 3 && (got.Final == nil || got.Final.WeeklyLot != nil || got.NextPhase != 3) {
			t.Fatalf("no-lot final fabricated an auction item: %+v", got)
		}
	}
}

func TestSiroccoHardClearHandoff(t *testing.T) {
	exerciseSiroccoHandoff(t, siroccoFixtureAudit())
}

func TestSiroccoHardClearHandoffFromPVF(t *testing.T) {
	source := os.Getenv("DFOLAN_SIROCCO_TEST_PVF")
	if source == "" {
		t.Skip("set DFOLAN_SIROCCO_TEST_PVF to the local source archive")
	}
	a, err := pvf.LoadArchive(pvf.Options{Path: source, MaxBytes: 1024 * 1024 * 1024})
	siroccoMust(t, err)
	audit, err := catalog.ImportRaidAuctionAudit(a)
	siroccoMust(t, err)
	t.Logf("using source PVF %s; hard phases require all %v and any of %v", audit.Source.Checksum, audit.SiroccoHard.PhaseOneAll, audit.SiroccoHard.PhaseTwoAny)
	exerciseSiroccoHandoff(t, audit)
}
