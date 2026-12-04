package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"dfolan/internal/catalog"
)

func TestSpacetimeAdmissionCostsShareTransaction(t *testing.T) {
	s, account, role, _ := halloweenRewardRoles(t)
	ctx := context.Background()
	const season = "1796083200"
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	r := catalog.LegacySpacetimeRules{Charge: 10, MaxEnergy: 100, UpgradeCost: 100, MaxStory: 1, StoryLimits: [3]uint32{1, 1, 1},
		Routes: []catalog.LegacySpacetimeRoute{{ID: 100002990, Band: "normal"}, {ID: 100002999, Band: "upgrade"}},
		Story:  []catalog.LegacySpacetimeStory{{Dungeon: 100002999}},
	}
	admit := func(op SpacetimeAdmission, spend func(Character) (json.RawMessage, error)) error {
		_, _, _, err := s.AdmitSpacetimeRun(ctx, account, role.ID, role.ConfigVersion, season, r, op, spend)
		return err
	}
	spend := func(Character) (json.RawMessage, error) { return json.RawMessage(`{"ticket_spent":true}`), nil }
	op := SpacetimeAdmission{RunID: fmt.Sprintf("%032x", 1), DungeonID: 100002990, Stage: 1, Day: "2026-12-01", Limit: 7, Room: 4, Cost: 8, Now: now}
	if err := admit(op, spend); !errors.Is(err, ErrFatigueExhausted) {
		t.Fatalf("underfunded admission: %v", err)
	}
	if saved, err := s.LiveCharacter(account, role.ID); err != nil || string(saved.State) != `{}` {
		t.Fatalf("ticket was lost on fatigue rejection: %s %v", saved.State, err)
	}
	op.Limit = 16
	if err := admit(op, spend); err != nil {
		t.Fatal(err)
	}
	if err := admit(op, spend); err == nil {
		t.Fatal("duplicate admission did not refuse")
	}
	if fp, err := s.LoadFatigueAt(ctx, account, role.ID, op.Day, op.Limit, now); err != nil || fp.Used != 8 {
		t.Fatalf("committed fatigue = %+v, %v", fp, err)
	}
	if saved, err := s.LiveCharacter(account, role.ID); err != nil || string(saved.State) != `{"ticket_spent":true}` {
		t.Fatalf("paid ticket not persisted: %s %v", saved.State, err)
	}
	mutate := func(m SpacetimeMutation) (uint32, uint32, error) {
		p, _, err := s.CommitSpacetimeProgress(ctx, account, role.ID, role.ConfigVersion, season, r, m)
		return p.Energy, p.CompletedStory, err
	}
	charge := SpacetimeMutation{Kind: "charge", RunID: op.RunID, DungeonID: op.DungeonID, Stage: op.Stage}
	bad := charge
	bad.DungeonID = 7
	if _, _, e := mutate(bad); e == nil {
		t.Fatal("ordinary unrelated route charged Spacetime energy")
	}
	bad = charge
	bad.RunID = fmt.Sprintf("%032x", 88)
	if _, _, e := mutate(bad); e == nil {
		t.Fatal("unpaid normal Spacetime run charged energy")
	}
	for i := 1; i <= 10; i++ {
		op.RunID, op.Limit = fmt.Sprintf("%032x", i), 80
		if i > 1 {
			if err := admit(op, spend); err != nil {
				t.Fatal(err)
			}
		}
		charge.RunID = op.RunID
		for range 2 {
			if energy, _, err := mutate(charge); err != nil || energy != uint32(i*10) {
				t.Fatalf("charge %d: %d %v", i, energy, err)
			}
		}
	}
	op.RunID, op.DungeonID, op.Limit = fmt.Sprintf("%032x", 12), 100002999, 87
	if err := admit(op, nil); !errors.Is(err, ErrFatigueExhausted) {
		t.Fatalf("upgrade admission with insufficient fatigue: %v", err)
	}
	if p, err := s.ReadSpacetimeProgress(account, role.ID, season); err != nil || p.Energy != 100 {
		t.Fatalf("upgrade energy lost on failure: %+v %v", p, err)
	}
	story := SpacetimeMutation{Kind: "story", RunID: op.RunID, DungeonID: op.DungeonID, StoryStep: 1, Stage: op.Stage}
	if _, _, err := mutate(story); err == nil {
		t.Fatal("unpaid run progressed story")
	}
	op.Limit = 88
	if err := admit(op, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if energy, completed, err := mutate(story); err != nil || energy != 0 || completed != 1 {
			t.Fatalf("story completion %d/%d: %v", energy, completed, err)
		}
	}
}
