package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dfolan/internal/catalog"
)

func TestLotusQuotaAndDeferredDeliveryAtomic(t *testing.T) {
	s, account, first, other := halloweenRewardRoles(t)
	ctx := context.Background()
	const season = "1796083200"
	day := "2026-12-01"
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	m := catalog.LegacyLotusMode{Daily: 3, Proper: 2, Max: 7, Characters: 2, Questions: 6, MoveMS: 807, ChoiceMS: 10010}
	for i := range 11 {
		op := LotusNormalMutation{Action: LotusProperClear, Now: now, Day: day, RunID: fmt.Sprintf("%032x", i)}
		for _, role := range []Character{first, other} {
			st, _, err := s.MutateLotusNormal(ctx, account, role.ID, role.ConfigVersion, season, m, op)
			if err != nil || st.Proper != uint16(min(i+1, 8)) || st.Remaining(m) != uint16(min(7, 3+(i+1)/2)) {
				t.Fatalf("deduplicated proper credit %d: %+v %v", i, st, err)
			}
		}
	}
	now, day = now.AddDate(0, 0, 1), "2026-12-02"
	oldRun := LotusNormalMutation{Action: LotusProperClear, Now: now, Day: day, RunID: fmt.Sprintf("%032x", 0)}
	if st, _, e := s.MutateLotusNormal(ctx, account, first.ID, first.ConfigVersion, season, m, oldRun); e != nil || st.Proper != 0 || st.Remaining(m) != 3 {
		t.Fatalf("settled run replay crossed day boundary: %+v %v", st, e)
	}
	owner := fmt.Sprintf("%032x", 42)
	op := LotusNormalMutation{Action: LotusBegin, Now: now, Day: day, Owner: owner}
	if _, _, err := s.MutateLotusNormal(ctx, account, first.ID, first.ConfigVersion, season, m, op); err != nil {
		t.Fatal(err)
	}
	op.Action, op.Now = LotusChoose, now.Add(time.Second)
	if _, _, err := s.MutateLotusNormal(ctx, account, other.ID, other.ConfigVersion, season, m, op); err == nil {
		t.Fatal("second character used first character's open attempt")
	}
	if st, ok, err := s.MutateLotusNormal(ctx, account, first.ID, first.ConfigVersion, season, m, op); !ok || err != nil || st.Passed != 1 {
		t.Fatalf("owned choice did not commit: %+v %t %v", st, ok, err)
	}
	for step := 2; step <= 6; step++ {
		op.Now = now.Add(time.Duration(step) * time.Second)
		if st, ok, err := s.MutateLotusNormal(ctx, account, first.ID, first.ConfigVersion, season, m, op); !ok || err != nil || st.Passed != uint8(step) || st.Tokens != uint32(min(step, 5)) {
			t.Fatalf("round %d: %+v %t %v", step, st, ok, err)
		}
	}
	awards := make([]catalog.LegacyLotusReward, 6)
	awards[5] = catalog.LegacyLotusReward{Template: 10325974, Amount: 1}
	if _, _, err := s.DeliverLotusNormalReward(ctx, account, first.ID, first.ConfigVersion, season, awards, func(Character, catalog.LegacyLotusReward) (json.RawMessage, error) {
		return nil, fmt.Errorf("full bag")
	}); err == nil {
		t.Fatal("full bag did not reject delivery")
	}
	var writes atomic.Int32
	var wg sync.WaitGroup
	for _, role := range []Character{first, other, first} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := s.DeliverLotusNormalReward(ctx, account, role.ID, role.ConfigVersion, season, awards, func(c Character, a catalog.LegacyLotusReward) (json.RawMessage, error) {
				if c.ID != first.ID || a.Template != 10325974 || a.Amount != 1 {
					t.Errorf("wrong reward delivery: %d, %+v", c.ID, a)
				}
				writes.Add(1)
				return json.RawMessage(`{"delivered":true}`), nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if writes.Load() != 1 {
		t.Fatalf("expected exactly one winning-role delivery: %d", writes.Load())
	}
	op = LotusNormalMutation{Action: LotusRead, Now: now.AddDate(0, 0, 1), Day: "2026-12-03"}
	if st, _, err := s.MutateLotusNormal(ctx, account, first.ID, first.ConfigVersion, season, m, op); err != nil || st.Proper != 0 || st.Passed != 6 ||
		st.Awarded != 0x3f || st.Tokens != 5 || st.Active.Actor != 0 || st.Remaining(m) != 0 || st.Used != 0 {
		t.Fatalf("day roll over erased rewards/progress or credited old run: %+v %v", st, err)
	}
	if _, _, err := s.OpenLotusFinalBox(ctx, account, first.ID, first.ConfigVersion, season, func(Character) (json.RawMessage, error) {
		return nil, fmt.Errorf("potion has no free slot")
	}); err == nil {
		t.Fatal("failed box bag mutation did not abort the transaction")
	}
	if st, _, err := s.MutateLotusNormal(ctx, account, first.ID, first.ConfigVersion, season, m, op); err != nil || st.Tokens != 5 || st.BoxOpened {
		t.Fatalf("failed bag mutation credited or consumed box: %+v %v", st, err)
	}
	writes.Store(0)
	var successes atomic.Int32
	for _, role := range []Character{first, other, first} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, chips, err := s.OpenLotusFinalBox(ctx, account, role.ID, role.ConfigVersion, season, func(c Character) (json.RawMessage, error) {
				writes.Add(1)
				if c.ID != first.ID || string(c.State) != `{"delivered":true}` {
					t.Errorf("incorrect box owner or prior bag state: %+v", c)
				}
				return json.RawMessage(`{"mixed_reward":true}`), nil
			})
			if err == nil {
				successes.Add(1)
				if chips != 6 {
					t.Errorf("wrong chip balance after box settlement: %d", chips)
				}
			}
		}()
	}
	wg.Wait()
	if writes.Load() != 1 || successes.Load() != 1 {
		t.Fatalf("box settlement not exactly once: writes=%d successes=%d", writes.Load(), successes.Load())
	}
}
