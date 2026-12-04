package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
)

func TestWisdomSourceRunTimelineAndAtomicPickup(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("Wisdom source combat bundle not supplied")
	}
	data, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Rules catalog.LegacyWisdomRules `json:"wisdom_simulator"`
	}
	if err := json.Unmarshal(data, &source); err != nil {
		t.Fatal(err)
	}
	rules := source.Rules
	if len(rules.Sets) != 35 || len(rules.Items) != 170 || rules.FieldDrop.Scale != 10000 ||
		rules.FieldDrop.Weights != ([3]uint32{9799, 200, 1}) || rules.FieldDrop.RawTail != ([3]uint32{3, 3, 3}) {
		t.Fatalf("missing or wrong combat source, found %d sets, %d items and %+v", len(rules.Sets), len(rules.Items), rules.FieldDrop)
	}
	mkID := func() events.WisdomRunID {
		t.Helper()
		id, err := events.NewWisdomRunID()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	const season = "1796083200"
	ctx := context.Background()
	s, account, first, second := halloweenRewardRoles(t)
	owner := WisdomOwner{account, first.ID, first.ConfigVersion, season}
	other := WisdomOwner{account, second.ID, second.ConfigVersion, season}
	wrongSeason := WisdomOwner{account, first.ID, first.ConfigVersion, "1796169600"}
	start := time.Date(2026, 12, 1, 23, 59, 50, 0, time.UTC)
	before := WisdomRunPeriod{"2026-12-01", "2026-12-01"}
	after := WisdomRunPeriod{"2026-12-02", "2026-12-01"}
	id, next := mkID(), mkID()
	policy := events.WisdomRunPolicy{SliversPerBreak: 2} // Explicit isolated test denomination, not the raw EVT value 3.
	if _, applied, err := s.BeginWisdomRun(ctx, owner, before, id, 0, start, rules, events.WisdomRunPolicy{}); err == nil || applied {
		t.Fatal("allowed simulator farming without approved payout policy")
	}
	if _, applied, err := s.BeginWisdomRun(ctx, owner, before, id, 4, start, rules, policy); err == nil || applied {
		t.Fatal("allowed an unknown simulator channel")
	}
	active, applied, err := s.BeginWisdomRun(ctx, owner, before, id, 0, start, rules, policy)
	if err != nil || !applied || active.ActiveRun == nil || active.Slivers != 0 || len(active.ActiveRun.HitDamage) != 9 {
		t.Fatalf("isolated run start: applied=%t %v %+v", applied, err, active)
	}
	if again, applied, err := s.BeginWisdomRun(ctx, owner, before, id, 2, start.Add(time.Second), rules, policy); err != nil ||
		applied || again.ActiveRun == nil || again.ActiveRun.Channel != 0 || !again.ActiveRun.Start.Equal(start) {
		t.Fatal("replayed start changed the selected channel or started another run")
	}
	if _, applied, err := s.BeginWisdomRun(ctx, owner, before, next, 1, start.Add(time.Second), rules, policy); err == nil || applied {
		t.Fatal("accepted a second concurrent run for the same owner")
	}
	for _, point := range []struct {
		ms    int
		phase events.WisdomRunPhase
		hp    uint32
	}{
		{3999, events.WisdomMoving, 900}, {4000, events.WisdomFighting, 900}, {5000, events.WisdomFighting, 800},
		{12999, events.WisdomFighting, 100}, {13000, events.WisdomPicking, 0}, {14999, events.WisdomPicking, 0},
		{15000, events.WisdomReady, 0},
	} {
		at := start.Add(time.Duration(point.ms) * time.Millisecond)
		phase, hp := active.ActiveRun.Progress(at)
		if phase != point.phase || hp != point.hp {
			t.Fatalf("%d ms: phase=%d HP=%d", point.ms, phase, hp)
		}
	}
	ready := start.Add(15 * time.Second)
	if _, applied, err := s.SettleWisdomRun(ctx, owner, after, id, ready.Add(-time.Millisecond), rules); err == nil || applied {
		t.Fatal("credited a pickup before the animation deadline")
	}
	stored, _, err := s.MutateWisdomSimulator(ctx, account, first.ID, first.ConfigVersion, season, "", nil)
	if err != nil || stored.Day != before.Day || stored.Slivers != 0 || stored.ActiveRun == nil {
		t.Fatalf("early pickup advanced day or overwrote state: %+v, %v", stored, err)
	}
	for _, key := range []WisdomOwner{other, wrongSeason} {
		if _, applied, err := s.SettleWisdomRun(ctx, key, after, id, ready, rules); err == nil || applied {
			t.Fatal("foreign owner accepted the run receipt")
		}
	}
	type reply struct {
		state   events.WisdomState
		applied bool
		err     error
	}
	replies := make(chan reply, 8)
	for range 8 {
		go func() {
			st, applied, err := s.SettleWisdomRun(ctx, owner, after, id, ready, rules)
			replies <- reply{st, applied, err}
		}()
	}
	commits := 0
	for range 8 {
		got := <-replies
		if got.err != nil || got.state.Slivers != 2 || got.state.ActiveRun != nil || got.state.Day != after.Day ||
			got.state.Inventory[0] != active.ActiveRun.Drop {
			t.Fatalf("wrong committed state or rerolled/repeated result: %+v", got)
		}
		if got.applied {
			commits++
		}
	}
	if commits != 1 {
		t.Fatalf("settlement committed %d times", commits)
	}
	if _, applied, err := s.BeginWisdomRun(ctx, owner, after, next, 1, ready, rules, policy); err != nil || !applied {
		t.Fatalf("could not start a new run after settlement: %v", err)
	}
	if _, applied, err := s.AbortWisdomRun(ctx, owner, next); err != nil || !applied {
		t.Fatalf("could not abort the next run: %v", err)
	}
	if _, applied, err := s.SettleWisdomRun(ctx, owner, after, next, ready.Add(time.Minute), rules); err == nil || applied {
		t.Fatal("settled an aborted run")
	}
	unchanged, err := s.LiveCharacter(account, first.ID)
	if err != nil || !bytes.Equal(unchanged.State, first.State) {
		t.Fatal("simulator pickup changed real character inventory")
	}
}

func TestWisdomAutoContinuesOnlyForOwningSession(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("Wisdom source combat bundle not supplied")
	}
	data, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Rules catalog.LegacyWisdomRules `json:"wisdom_simulator"`
	}
	if err := json.Unmarshal(data, &source); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, account, first, second := halloweenRewardRoles(t)
	owner := WisdomOwner{account, first.ID, first.ConfigVersion, "1796083200"}
	other := WisdomOwner{account, second.ID, second.ConfigVersion, owner.Season}
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	period := WisdomRunPeriod{"2026-12-01", "2026-12-01"}
	policy := events.WisdomRunPolicy{SliversPerBreak: 2}
	session, foreign := events.WisdomRunID{1}, events.WisdomRunID{2}
	a, b, c := events.WisdomRunID{3}, events.WisdomRunID{4}, events.WisdomRunID{5}
	r := source.Rules
	if st, applied, err := s.StartWisdomAuto(ctx, owner, period, session, a, 1, start, r, policy); err != nil || !applied ||
		st.ActiveRun == nil || st.ActiveRun.ID != a || st.ActiveRun.AutoOwner != session || st.Slivers != 0 {
		t.Fatalf("automatic start invalid: %+v %t %v", st, applied, err)
	}
	if st, _, err := s.MutateWisdomSimulator(ctx, other.Account, other.Role, other.Source, other.Season, "", nil); err != nil || st.ActiveRun != nil {
		t.Fatal("another character could see a live farming cursor")
	}
	if _, applied, err := s.StartWisdomAuto(ctx, other, period, foreign, b, 1, start, r, policy); err == nil || applied {
		t.Fatal("same account could start a second farming cursor on another character")
	}
	late := start.Add(15 * time.Minute)
	for _, check := range []struct {
		who WisdomOwner
		key events.WisdomRunID
		at  time.Time
	}{{owner, foreign, late}, {other, session, late}, {owner, session, start.Add(time.Second)}} {
		if _, applied, err := s.AdvanceWisdomAuto(ctx, check.who, period, check.key, a, b, check.at, r, policy); err == nil || applied {
			t.Fatal("wrong role, connection or early clock advanced a pillar")
		}
	}
	if _, applied, err := s.SettleWisdomRun(ctx, owner, period, a, late, r); err == nil || applied {
		t.Fatal("manual pickup bypassed the automatic session")
	}
	if st, applied, err := s.AdvanceWisdomAuto(ctx, owner, period, session, a, b, late, r, policy); err != nil || !applied ||
		st.Slivers != 2 || st.ActiveRun == nil || !st.ActiveRun.Start.Equal(late) || st.ActiveRun.Channel != 1 || st.ActiveRun.ID != b {
		t.Fatalf("background tick failed or simulated unobserved rounds: %+v %t %v", st, applied, err)
	}
	if st, applied, err := s.AdvanceWisdomAuto(ctx, owner, period, session, a, c, late, r, policy); err != nil || applied ||
		st.Slivers != 2 || st.ActiveRun == nil || st.ActiveRun.ID != b {
		t.Fatal("duplicate tick credited or rerolled a pillar")
	}
	if _, applied, err := s.StopWisdomAuto(ctx, owner, foreign, b); err == nil || applied {
		t.Fatal("wrong session stopped the active pillar")
	}
	if st, applied, err := s.StopWisdomAuto(ctx, owner, session, b); err != nil || !applied || st.ActiveRun != nil || st.Slivers != 2 {
		t.Fatalf("automation did not stop cleanly: %+v %t %v", st, applied, err)
	}
	if _, applied, err := s.AdvanceWisdomAuto(ctx, owner, period, session, b, c, late.Add(time.Minute), r, policy); err == nil || applied {
		t.Fatal("settled a pillar after ending its world session")
	}
	if st, applied, err := s.StartWisdomAuto(ctx, other, period, foreign, c, 2, late.Add(time.Minute), r, policy); err != nil ||
		!applied || st.Slivers != 2 || st.ActiveRun == nil || st.ActiveRun.Channel != 2 || st.ActiveRun.AutoOwner != foreign {
		t.Fatal("character switch did not start cleanly with the shared simulator state")
	}
	if got, err := s.LiveCharacter(account, first.ID); err != nil || !bytes.Equal(got.State, first.State) {
		t.Fatal("automatic farming wrote the live bag")
	}
}
