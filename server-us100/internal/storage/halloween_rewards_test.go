package storage

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func halloweenRewardRoles(t *testing.T) (*Store, int64, Character, Character) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, Config{DBPath: filepath.Join(t.TempDir(), "halloween-rewards.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := s.DevelopmentAccount(ctx, "halloween-reward-test")
	if err != nil {
		t.Fatal(err)
	}
	create := func(name string) Character {
		c, err := s.CreateCharacter(ctx,
			Character{AccountID: account, Name: name, ConfigVersion: strings.Repeat("a", 64), State: json.RawMessage(`{}`)}, 20)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	return s, account, create("HallOne"), create("HallTwo")
}

func TestHalloweenDailyWispReceiptsAndAccountClaim(t *testing.T) {
	ctx := context.Background()
	s, account, one, two := halloweenRewardRoles(t)
	const season, day, next = "1796083200", "2026-12-01", "2026-12-02"
	if _, _, _, err := s.ClaimHalloweenDaily(ctx, account, one.ID, one.ConfigVersion, season, day); !errors.Is(err, ErrHalloweenDailyNotReady) {
		t.Fatalf("premature claim = %v", err)
	}
	for i := uint16(1); i <= 20; i++ {
		for _, role := range []Character{one, two} {
			st, err := s.CreditHalloweenWisp(ctx, account, role.ID, role.ConfigVersion, season, day, "run", i)
			if err != nil || st.Wisps != uint32(i) || st.Claimed {
				t.Fatalf("credit %d = %+v, %v", i, st, err)
			}
		}
	}
	var wg sync.WaitGroup
	var granted atomic.Int32
	for _, role := range []Character{one, two} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, tickets, applied, err := s.ClaimHalloweenDaily(ctx, account, role.ID, role.ConfigVersion, season, day)
			if err != nil || !st.Claimed || tickets != 1 {
				t.Errorf("claim = %+v, %d, %t, %v", st, tickets, applied, err)
			}
			if applied {
				granted.Add(1)
			}
		}()
	}
	wg.Wait()
	if granted.Load() != 1 {
		t.Fatalf("ticket grants = %d", granted.Load())
	}
	st, err := s.CreditHalloweenWisp(ctx, account, one.ID, one.ConfigVersion, season, next, "run", 1)
	if err != nil || st.Day != next || st.Wisps != 0 || st.Claimed {
		t.Fatalf("prior day replay after reset = %+v, %v", st, err)
	}
}

func TestHalloweenExchangeSharesSeasonCurrencyAndRollsBackBagFailure(t *testing.T) {
	ctx := context.Background()
	s, account, one, two := halloweenRewardRoles(t)
	const season = "1796083200"
	check := func(wantCoin, wantUse uint32) {
		t.Helper()
		state, err := s.HalloweenExchangeBalance(account, season)
		if err != nil || state.Coins != wantCoin || state.Counts["season"][10338097] != wantUse {
			t.Fatalf("exchange state = %+v, %v", state, err)
		}
	}
	if _, _, err := s.CreditHalloweenBossCoin(ctx, account, one.ID, one.ConfigVersion, season, "forest", 99); err == nil {
		t.Fatal("coin from an unbilled run accepted")
	}
	if _, _, err := s.CreditHalloweenTicket(ctx, account, season, "seed"); err != nil {
		t.Fatal(err)
	}
	if _, spent, err := s.SpendHalloweenTicket(ctx, account, season, "forest"); err != nil || !spent {
		t.Fatal(spent, err)
	}
	for i := range 2 {
		if n, applied, err := s.CreditHalloweenBossCoin(ctx, account, one.ID, one.ConfigVersion, season, "forest", 99); n != 10 || applied != (i == 0) || err != nil {
			t.Fatal(n, applied, err)
		}
	}
	check(10, 0)
	order := HalloweenExchangeOrder{Template: 10338097, Quantity: 1, UnitPrice: 3, Maximum: 1, Cycle: "season", Receipt: "first-payment"}
	full := errors.New("bag full")
	if _, _, _, err := s.CommitHalloweenExchange(ctx, account, two.ID, two.ConfigVersion, season, order,
		func(Character, uint32) (json.RawMessage, error) { return nil, full }); !errors.Is(err, full) {
		t.Fatalf("full bag error = %v", err)
	}
	check(10, 0)
	var used int
	grant := func(role Character, remaining uint32) (json.RawMessage, error) {
		used++
		if role.ID != two.ID || remaining != 7 {
			t.Fatalf("wrong recipient %d or balance %d", role.ID, remaining)
		}
		return json.RawMessage(`{"exchange":"committed"}`), nil
	}
	for i := range 2 {
		role, st, applied, err := s.CommitHalloweenExchange(ctx, account, two.ID, two.ConfigVersion, season, order, grant)
		if err != nil || applied != (i == 0) || st.Coins != 7 || !strings.Contains(string(role.State), "committed") {
			t.Fatal(role, st, applied, err)
		}
	}
	if used != 1 {
		t.Fatalf("duplicate exchange calls = %d", used)
	}
	order.Receipt = "another-character"
	if _, _, _, err := s.CommitHalloweenExchange(ctx, account, one.ID, one.ConfigVersion, season, order, grant); !errors.Is(err, ErrHalloweenExchangeLimit) {
		t.Fatalf("shared limit error = %v", err)
	}
	check(7, 1)
	state, err := s.HalloweenExchangeBalance(account, "1797984000")
	if err != nil || state.Coins != 0 || len(state.Counts) != 0 {
		t.Fatalf("currency/limits leaked across seasons: %+v, %v", state, err)
	}
}
