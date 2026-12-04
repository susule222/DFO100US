package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

func TestLotusInfiniteCandidateRanksOwnedSettledAttempts(t *testing.T) {
	s, account, first, other := halloweenRewardRoles(t)
	ctx := context.Background()
	otherAccount, err := s.DevelopmentAccount(ctx, "lotus-infinite-second-account")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateCharacter(ctx, Character{AccountID: otherAccount, Name: "LotusRankTwo", ConfigVersion: first.ConfigVersion, State: json.RawMessage(`{}`)}, 20)
	if err != nil {
		t.Fatal(err)
	}
	const season, earlierSeason, day, next = "1796083200", "1796083100", "2026-12-01", "2026-12-02"
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	m := catalog.LegacyLotusMode{Daily: 10, Proper: 2, Max: 50, Characters: 2, Questions: 50, NPCMax: 100, MoveMS: 807, ChoiceMS: 10010}
	owner := fmt.Sprintf("%032x", 42)
	apply := func(c Character, op LotusInfiniteMutation) (events.LotusInfiniteState, bool, bool) {
		t.Helper()
		op.Day, op.Owner = day, owner
		st, correct, ended, err := s.MutateLotusInfinite(ctx, c.AccountID, c.ID, c.ConfigVersion, season, m, op)
		if err != nil {
			t.Fatal(err)
		}
		return st, correct, ended
	}
	for i := range 82 {
		for _, c := range []Character{first, other} {
			st, _, _ := apply(c, LotusInfiniteMutation{Action: LotusProperClear, Now: start, RunID: fmt.Sprintf("%032x", i)})
			if st.Proper != uint16(min(i+1, 80)) || st.Remaining(m) != uint16(min(50, 10+(i+1)/2)) {
				t.Fatalf("invalid infinite quota after receipt %d: %+v", i, st)
			}
		}
	}
	st, _, _ := apply(first, LotusInfiniteMutation{Action: LotusBegin, Now: start})
	if st.Remaining(m) != 49 || st.Best.Score != 0 || st.Score != 0 {
		t.Fatalf("unexpected start: %+v", st)
	}
	for _, invalid := range []struct {
		c     Character
		owner string
		at    time.Time
	}{{other, owner, start.Add(time.Second)}, {first, fmt.Sprintf("%032x", 43), start.Add(time.Second)}, {first, owner, start.Add(time.Millisecond)}} {
		if _, _, _, err := s.MutateLotusInfinite(ctx, account, invalid.c.ID, first.ConfigVersion, season, m, LotusInfiniteMutation{
			Action: LotusChoose, Now: invalid.at, Day: day, Owner: invalid.owner,
		}); err == nil {
			t.Fatal("accepted a different role/connection or early choice")
		}
	}
	for i := 1; i <= events.LotusInfiniteQuestions; i++ {
		st, ok, ended := apply(first, LotusInfiniteMutation{Action: LotusChoose, Now: start.Add(time.Duration(i) * time.Second)})
		if !ok || ended != (i == 50) || (!ended && st.Score != uint8(i)) || (ended && (st.Best.Score != 50 || st.Active.Actor != 0)) {
			t.Fatalf("infinite round %d: %+v ok=%t ended=%t", i, st, ok, ended)
		}
	}
	if _, _, _, err := s.MutateLotusInfinite(ctx, account, first.ID, first.ConfigVersion, season, m, LotusInfiniteMutation{
		Action: LotusChoose, Now: start.Add(time.Minute), Day: day, Owner: owner,
	}); err == nil {
		t.Fatal("accepted a choice after terminal cap")
	}
	apply(second, LotusInfiniteMutation{Action: LotusBegin, Now: start})
	apply(second, LotusInfiniteMutation{Action: LotusChoose, Now: start.Add(time.Second)})
	if st, ok, ended := apply(second, LotusInfiniteMutation{Action: LotusChoose, Now: start.Add(2 * time.Second), Side: 1}); ok || !ended || st.Best.Score != 1 {
		t.Fatalf("wrong choice failed to conclude a one-score run: %+v ok=%t ended=%t", st, ok, ended)
	}
	apply(second, LotusInfiniteMutation{Action: LotusBegin, Now: start.Add(3 * time.Second)})
	apply(second, LotusInfiniteMutation{Action: LotusChoose, Now: start.Add(4 * time.Second)})
	apply(second, LotusInfiniteMutation{Action: LotusChoose, Now: start.Add(5 * time.Second)})
	if st, _, _ := apply(second, LotusInfiniteMutation{Action: LotusLeave, Now: start.Add(6 * time.Second)}); st.Best.Score != 1 || st.Score != 0 {
		t.Fatalf("abandon updated best or left a live score: %+v", st)
	}
	apply(second, LotusInfiniteMutation{Action: LotusBegin, Now: start.Add(7 * time.Second)})
	apply(second, LotusInfiniteMutation{Action: LotusChoose, Now: start.Add(8 * time.Second)})
	timed, _, _ := apply(second, LotusInfiniteMutation{Action: LotusChoose, Now: start.Add(9 * time.Second)})
	st, _, ended := apply(second, LotusInfiniteMutation{Action: LotusRead, Now: start.Add(time.Minute)})
	if !ended || st.Best.Score != 2 || st.Active.Actor != 0 || st.Best.AchievedMS != timed.Active.ExpiryMS {
		t.Fatalf("silent client timeout did not settle at its owned deadline: %+v", st)
	}
	st, _, _, err = s.MutateLotusInfinite(ctx, account, other.ID, first.ConfigVersion, season, m, LotusInfiniteMutation{Action: LotusProperClear,
		Now: start.AddDate(0, 0, 1), Day: next, RunID: fmt.Sprintf("%032x", 0)})
	if err != nil || st.Remaining(m) != 10 || st.Best.Score != 50 || st.Best.CharacterID != first.ID {
		t.Fatalf("day rollover or duplicate receipt corrupted season best: %+v %v", st, err)
	}
	st, _, _, err = s.MutateLotusInfinite(ctx, account, other.ID, first.ConfigVersion, season, m, LotusInfiniteMutation{Action: LotusProperClear,
		Now: start.AddDate(0, 0, 1), Day: next, RunID: fmt.Sprintf("%032x", 81)})
	if err != nil || st.Proper != 0 {
		t.Fatalf("previous day's capped clear gained a fresh entry credit: %+v %v", st, err)
	}
	rows, err := s.LotusInfiniteRanking(ctx, first.ConfigVersion, season, 100)
	if err != nil || len(rows) != 2 || rows[0].CharacterID != first.ID || rows[1].CharacterID != second.ID {
		t.Fatalf("invalid ranking order: %+v %v", rows, err)
	}
	rows, err = s.LotusInfiniteRanking(ctx, first.ConfigVersion, earlierSeason, 100)
	if err != nil || len(rows) != 0 {
		t.Fatalf("ranking crossed season: %+v %v", rows, err)
	}
}

func TestLotusModesShareAccountAdmissionAndInfiniteSurvivesReset(t *testing.T) {
	s, account, first, other := halloweenRewardRoles(t)
	ctx := context.Background()
	const season, day, next = "1796083200", "2026-12-01", "2026-12-02"
	at := time.Date(2026, 12, 1, 23, 59, 56, 0, time.UTC)
	one, two := fmt.Sprintf("%032x", 1), fmt.Sprintf("%032x", 2)
	normal := catalog.LegacyLotusMode{Daily: 3, Proper: 2, Max: 7, Characters: 2, Questions: 6, NPCMax: 11, MoveMS: 807, ChoiceMS: 10010}
	infinite := catalog.LegacyLotusMode{Daily: 10, Proper: 2, Max: 50, Characters: 2, Questions: 50, NPCMax: 100, MoveMS: 807, ChoiceMS: 10010}
	normalAction := func(op LotusNormalAction, at time.Time, date string) error {
		_, _, err := s.MutateLotusNormal(ctx, account, first.ID, first.ConfigVersion, season, normal, LotusNormalMutation{Action: op, Owner: one, Day: date, Now: at})
		return err
	}
	infiniteAction := func(op LotusNormalAction, at time.Time, date string) (events.LotusInfiniteState, bool, bool, error) {
		return s.MutateLotusInfinite(ctx, account, other.ID, other.ConfigVersion, season, infinite, LotusInfiniteMutation{Action: op, Owner: two, Day: date, Now: at})
	}
	if err := normalAction(LotusBegin, at, day); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := infiniteAction(LotusBegin, at, day); err == nil {
		t.Fatal("accepted an infinite attempt while another role is playing normal")
	}
	if err := normalAction(LotusLeave, at, day); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := infiniteAction(LotusBegin, at, day); err != nil {
		t.Fatal(err)
	}
	if err := normalAction(LotusBegin, at.Add(5*time.Second), next); err == nil {
		t.Fatal("accepted a normal attempt during the live infinite round")
	}
	st, correct, ended, err := infiniteAction(LotusChoose, at.Add(5*time.Second), next)
	if err != nil || !correct || ended || st.Day != next || st.Score != 1 || st.Remaining(infinite) != 10 {
		t.Fatalf("reset lost the live attempt or debited tomorrow twice: %+v %v", st, err)
	}
	timeCutoff := st.Active.ExpiryMS
	st, correct, ended, err = infiniteAction(LotusChoose, at.Add(time.Minute), next)
	if err != nil || correct || !ended || st.Best.Score != 1 || st.Best.AchievedMS != timeCutoff {
		t.Fatalf("late submission moved rank timestamp: %+v %v", st, err)
	}
	if err := normalAction(LotusBegin, at.Add(time.Minute), next); err != nil {
		t.Fatalf("could not use normal quota after infinite finalized: %v", err)
	}
}

func TestLotusInfiniteLatestSettlementSurvivesRestart(t *testing.T) {
	s, account, first, other := halloweenRewardRoles(t)
	ctx := context.Background()
	const season, day, owner = "1796083200", "2026-12-01", "00112233445566778899aabbccddeeff"
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	mode := catalog.LegacyLotusMode{Daily: 10, Proper: 2, Max: 50, Characters: 2, Questions: 50, NPCMax: 100, MoveMS: 807, ChoiceMS: 10010}
	apply := func(actor Character, action LotusNormalAction, at time.Time, side uint32) (events.LotusInfiniteState, bool, bool) {
		t.Helper()
		st, correct, ended, err := s.MutateLotusInfinite(ctx, account, actor.ID, actor.ConfigVersion, season, mode,
			LotusInfiniteMutation{Action: action, Now: at, Day: day, Owner: owner, Side: side})
		if err != nil {
			t.Fatal(err)
		}
		return st, correct, ended
	}
	lookup := func(who Character, id uint64, want events.LotusInfiniteResult) {
		t.Helper()
		got, found, err := s.SettledLotusInfiniteAttempt(ctx, who.AccountID, who.ID, who.ConfigVersion, season, id)
		if err != nil || found != (want.AttemptID != 0) || got != want {
			t.Fatalf("attempt %d from role %d: %+v found=%t err=%v, want %+v", id, who.ID, got, found, err, want)
		}
	}
	empty := events.LotusInfiniteResult{}
	perfect := func(actor Character, at time.Time, id uint64, isNew bool) (events.LotusInfiniteBest, events.LotusInfiniteResult) {
		t.Helper()
		st, _, _ := apply(actor, LotusBegin, at, 0)
		if st.AttemptID != id {
			t.Fatalf("wrong attempt generation: %d, want %d", st.AttemptID, id)
		}
		for i := 1; i <= events.LotusInfiniteQuestions; i++ {
			var correct, ended bool
			st, correct, ended = apply(actor, LotusChoose, at.Add(time.Duration(i)*time.Second), 0)
			if !correct || ended != (i == events.LotusInfiniteQuestions) {
				t.Fatalf("round %d: correct=%t ended=%t", i, correct, ended)
			}
		}
		want := events.LotusInfiniteResult{AttemptID: id, CharacterID: actor.ID, Outcome: events.LotusInfinitePerfect,
			Score: 50, FinishedMS: at.Add(50 * time.Second).UnixMilli(), NewBest: isNew}
		if st.LastResult != want || st.Active.Actor != 0 || st.Score != 0 || st.Answers != [events.LotusInfiniteQuestions]byte{} {
			t.Fatalf("invalid full settlement: %+v", st)
		}
		return st.Best, want
	}
	best, firstResult := perfect(first, start, 1, true)
	path := s.db.Path()
	s.Close()
	var err error
	s, err = Open(ctx, Config{DBPath: path, SkipSeed: true, RequireExisting: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	lookup(first, 1, firstResult)
	lookup(other, 1, empty)
	if _, _, _, err := s.MutateLotusInfinite(ctx, account, first.ID, first.ConfigVersion, season, mode,
		LotusInfiniteMutation{Action: LotusChoose, Now: start.Add(time.Minute), Day: day, Owner: owner}); err == nil {
		t.Fatal("replayed the last answer after restart")
	}
	lookup(first, 1, firstResult)
	if _, found, err := s.SettledLotusInfiniteAttempt(ctx, account+1, first.ID, first.ConfigVersion, season, 1); err != nil || found {
		t.Fatalf("receipt crossed account: found=%t err=%v", found, err)
	}
	tiedBest, tie := perfect(other, start.Add(time.Minute), 2, false)
	if tiedBest != best {
		t.Fatalf("a later tie changed the first record: %+v vs %+v", tiedBest, best)
	}
	lookup(first, 1, empty)
	lookup(other, 2, tie)
	apply(first, LotusBegin, start.Add(2*time.Minute), 0)
	apply(first, LotusLeave, start.Add(2*time.Minute+time.Second), 0)
	lookup(first, 3, empty)
	lookup(other, 2, tie)
	begin := start.Add(3 * time.Minute)
	apply(first, LotusBegin, begin, 0)
	st, correct, ended := apply(first, LotusChoose, begin.Add(time.Second), 1)
	wrong := events.LotusInfiniteResult{AttemptID: 4, CharacterID: first.ID, Outcome: events.LotusInfiniteWrong, FinishedMS: begin.Add(time.Second).UnixMilli()}
	if correct || !ended || st.Best != best || st.LastResult != wrong {
		t.Fatalf("a wrong answer changed the record or lost the zero-score result: %+v", st)
	}
	lookup(first, 4, wrong)
	begin = start.Add(4 * time.Minute)
	apply(first, LotusBegin, begin, 0)
	st, _, _ = apply(first, LotusChoose, begin.Add(time.Second), 0)
	cutoff := st.Active.ExpiryMS
	st, correct, ended = apply(first, LotusChoose, time.UnixMilli(cutoff), 1)
	timeout := events.LotusInfiniteResult{AttemptID: 5, CharacterID: first.ID, Outcome: events.LotusInfiniteTimeout, Score: 1, FinishedMS: cutoff}
	if correct || !ended || st.Best != best || st.LastResult != timeout {
		t.Fatalf("timeout lost to an incorrect selection at the exact cutoff: %+v", st)
	}
	lookup(first, 5, timeout)
}

func TestLotusInfinitePreReceiptActiveRowGetsFirstSettlement(t *testing.T) {
	s, account, first, _ := halloweenRewardRoles(t)
	ctx := context.Background()
	const season, day, owner = "1796083200", "2026-12-01", "00112233445566778899aabbccddeeff"
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cutoff := start.Add(time.Minute).UnixMilli()
	key := lotusInfiniteKey(first.ConfigVersion, season, account)
	if err := s.db.Mutate(func(tx *db100.Tx) error {
		return tx.Put(lotusInfiniteTable, key, map[string]any{
			"Day": day, "Used": 1, "Score": 7,
			"Active": events.LotusAttempt{Actor: first.ID, Owner: owner, NextMS: start.UnixMilli(), ExpiryMS: cutoff},
		})
	}); err != nil {
		t.Fatal(err)
	}
	mode := catalog.LegacyLotusMode{Daily: 10, Proper: 2, Max: 50, Characters: 2, Questions: 50, NPCMax: 100, MoveMS: 807, ChoiceMS: 10010}
	st, _, ended, err := s.MutateLotusInfinite(ctx, account, first.ID, first.ConfigVersion, season, mode,
		LotusInfiniteMutation{Action: LotusBegin, Now: start.Add(2 * time.Minute), Day: day, Owner: owner})
	want := events.LotusInfiniteResult{AttemptID: 1, CharacterID: first.ID, Outcome: events.LotusInfiniteTimeout, Score: 7, FinishedMS: cutoff, NewBest: true}
	if err != nil || !ended || st.AttemptID != 2 || st.LastResult != want || st.Active.Actor != first.ID || st.Score != 0 {
		t.Fatalf("old candidate attempt did not settle before replacement: %+v ended=%t err=%v", st, ended, err)
	}
}
