package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

func TestSpacetimeFinalQuestsUseAccountStagesButRequireOwnStory(t *testing.T) {
	s, account, traveler, alt := halloweenRewardRoles(t)
	ctx := context.Background()
	const season = "1796083200"
	const intro, finale, npc, dungeon = catalog.SpacetimeIntroQuestID, catalog.SpacetimeFinalQuestID, catalog.SpacetimeTravelerNPC, catalog.SpacetimeFinalDungeon
	rules := catalog.LegacySpacetimeRules{Charge: 10, MaxEnergy: 100, UpgradeCost: 100, MaxStory: 9, StoryLimits: [3]uint32{3, 6, 9}}
	for i := uint32(0); i < 9; i++ {
		id := uint32(100002999) + i
		if i == 8 {
			id = dungeon
		}
		rules.Story = append(rules.Story, catalog.LegacySpacetimeStory{Dungeon: id})
		rules.Routes = append(rules.Routes, catalog.LegacySpacetimeRoute{ID: id, Band: "upgrade"})
	}
	call := func(c Character, q uint16, phase SpacetimeQuestOp, npcID uint32, stage uint8, grant func(Character, uint16) (json.RawMessage, error)) (events.SpacetimeQuestState, error) {
		st, _, _, e := s.MutateSpacetimeQuest(ctx, account, c.ID, c.ConfigVersion, season, rules, SpacetimeQuestRequest{Op: phase, Quest: q, NPC: npcID, Stage: stage}, grant)
		return st, e
	}
	op := SpacetimeAdmission{RunID: fmt.Sprintf("%032x", 9), DungeonID: dungeon, Stage: 3, Day: "2026-12-01", Limit: 156, Room: 14, Cost: 1,
		Now: time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)}
	admit := func(c Character, r SpacetimeAdmission) error {
		_, _, _, e := s.AdmitSpacetimeRun(ctx, account, c.ID, c.ConfigVersion, season, rules, r, nil)
		return e
	}
	commit := func(c Character, p SpacetimeMutation) (events.SpacetimeProgress, bool, error) {
		return s.CommitSpacetimeProgress(ctx, account, c.ID, c.ConfigVersion, season, rules, p)
	}
	setStory := func(c Character, steps, energy uint32) {
		t.Helper()
		key, e := spacetimeProgressKey(account, c.ID, season)
		if e != nil {
			t.Fatal(e)
		}
		if e = s.db.Mutate(func(tx *db100.Tx) error {
			return tx.Put(spacetimeCandidateProgress, key, events.SpacetimeProgress{Energy: energy, CompletedStory: steps})
		}); e != nil {
			t.Fatal(e)
		}
	}
	writeReward := func(Character, uint16) (json.RawMessage, error) { return json.RawMessage(`{"reward":"source"}`), nil }
	setStory(traveler, 8, 100)
	setStory(alt, 7, 100)
	if _, e := call(traveler, finale, SpacetimeQuestAccept, npc, 3, nil); e == nil {
		t.Fatal("final quest accepted without intro")
	}
	if e := admit(traveler, op); e == nil {
		t.Fatal("admitted without accepted finale")
	}
	if _, e := call(traveler, intro, SpacetimeQuestAccept, npc+1, 3, nil); e == nil {
		t.Fatal("accepted with wrong NPC")
	}
	if st, e := call(traveler, intro, SpacetimeQuestAccept, npc, 3, nil); e != nil || st.Intro != events.SpacetimeQuestActive {
		t.Fatalf("accept intro: %+v %v", st, e)
	}
	if _, e := call(traveler, intro, SpacetimeQuestHandIn, npc, 3, writeReward); e == nil {
		t.Fatal("intro was rewarded without the meeting")
	}
	if st, e := call(alt, intro, SpacetimeQuestMeet, npc, 3, nil); e != nil || st.Intro != events.SpacetimeQuestReady {
		t.Fatalf("account-shared intro meeting: %+v %v", st, e)
	}
	if st, e := call(traveler, intro, SpacetimeQuestHandIn, npc, 3, writeReward); e != nil || st.Intro != events.SpacetimeQuestCompleted {
		t.Fatalf("intro hand-in: %+v %v", st, e)
	}
	if _, e := call(alt, finale, SpacetimeQuestAccept, npc, 3, nil); e == nil {
		t.Fatal("alt borrowed someone else's story progress")
	}
	if _, e := call(traveler, finale, SpacetimeQuestAccept, npc, 2, nil); e == nil {
		t.Fatal("finale unlocked in stage 2")
	}
	if st, e := call(traveler, finale, SpacetimeQuestAccept, npc, 3, nil); e != nil || st.Finale != events.SpacetimeQuestActive {
		t.Fatalf("accept finale: %+v %v", st, e)
	}
	if _, e := call(traveler, finale, SpacetimeQuestAbandon, npc, 3, nil); e == nil {
		t.Fatal("source cant-giveup restriction ignored")
	}
	story := SpacetimeMutation{Kind: "story", RunID: op.RunID, DungeonID: dungeon, StoryStep: 9, Stage: 3}
	if _, _, e := commit(traveler, story); e == nil {
		t.Fatal("unpaid run completed finale")
	}
	if e := admit(alt, op); e == nil {
		t.Fatal("shared quest illegally lent stage 3 admission to alt")
	}
	tooExpensive := op
	tooExpensive.Cost = 157
	if e := admit(traveler, tooExpensive); !errors.Is(e, ErrFatigueExhausted) {
		t.Fatalf("expected atomic admission refusal, got %v", e)
	}
	if p, e := s.ReadSpacetimeProgress(account, traveler.ID, season); e != nil || p.Energy != 100 || p.CompletedStory != 8 {
		t.Fatalf("failed entry changed character state: %+v %v", p, e)
	}
	if e := admit(traveler, op); e != nil {
		t.Fatal(e)
	}
	wrong := story
	wrong.StoryStep = 8
	if _, _, e := commit(traveler, wrong); e == nil {
		t.Fatal("wrong step completed finale")
	}
	for i := 0; i < 2; i++ {
		p, changed, e := commit(traveler, story)
		if e != nil || p.CompletedStory != 9 || p.Energy != 0 || changed != (i == 0) {
			t.Fatalf("idempotent story settlement %d: %+v %t %v", i, p, changed, e)
		}
	}
	if _, e := call(alt, finale, SpacetimeQuestHandIn, npc, 3, func(Character, uint16) (json.RawMessage, error) {
		return nil, fmt.Errorf("bag full")
	}); e == nil {
		t.Fatal("failed bag write reported final reward success")
	}
	if st, e := call(traveler, 0, SpacetimeQuestRead, 0, 3, nil); e != nil || st.Finale != events.SpacetimeQuestReady {
		t.Fatalf("failed reward write consumed account entitlement: %+v %v", st, e)
	}
	var successes, calls atomic.Int32
	var wg sync.WaitGroup
	for _, c := range []Character{traveler, alt, traveler} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if st, e := call(c, finale, SpacetimeQuestHandIn, npc, 3, func(got Character, q uint16) (json.RawMessage, error) {
				calls.Add(1)
				if got.ID != c.ID || q != finale {
					t.Error("reward writer did not get the claiming character and quest")
				}
				return json.RawMessage(`{"aura_box_awarded":true}`), nil
			}); e == nil && st.Finale == events.SpacetimeQuestCompleted {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 || calls.Load() != 1 {
		t.Fatalf("finale reward was not account-once: %d success, %d bag writes", successes.Load(), calls.Load())
	}
	st, _, _, e := s.MutateSpacetimeQuest(ctx, account, traveler.ID, traveler.ConfigVersion, "1796083210", rules, SpacetimeQuestRequest{Op: SpacetimeQuestRead}, nil)
	if e != nil || st != (events.SpacetimeQuestState{}) {
		t.Fatalf("quest crossed season: %+v %v", st, e)
	}
}
