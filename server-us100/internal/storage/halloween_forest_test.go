package storage

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
)

func TestHalloweenTicketsScopeAndConcurrentReceipts(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, Config{DBPath: filepath.Join(t.TempDir(), "halloween.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	const season = "1796083200"
	assertBalance := func(account int64, key string, want uint32) {
		t.Helper()
		got, err := s.HalloweenTicketBalance(account, key)
		if got != want || err != nil {
			t.Fatalf("balance for %d/%s = %d, %v; want %d", account, key, got, err, want)
		}
	}
	for i := range 2 {
		got, applied, err := s.CreditHalloweenTicket(ctx, 1, season, "original-claim")
		if got != 1 || applied != (i == 0) || err != nil {
			t.Fatalf("credit balance=%d applied=%t err=%v", got, applied, err)
		}
	}
	assertBalance(1, season, 1)
	assertBalance(2, season, 0)
	assertBalance(1, "1797984000", 0)

	type result struct {
		count   uint32
		applied bool
		err     error
	}
	out := make(chan result, 3)
	var group sync.WaitGroup
	for _, run := range []string{"run-a", "run-a", "run-b"} {
		group.Add(1)
		go func(id string) {
			defer group.Done()
			n, ok, err := s.SpendHalloweenTicket(ctx, 1, season, id)
			out <- result{n, ok, err}
		}(run)
	}
	group.Wait()
	close(out)
	var spent int
	for r := range out {
		if r.applied {
			if r.err != nil || r.count != 0 {
				t.Fatalf("unexpected committed spend: %+v", r)
			}
			spent++
		}
	}
	if spent != 1 {
		t.Fatalf("one account ticket produced %d paid runs", spent)
	}
	assertBalance(1, season, 0)
}
