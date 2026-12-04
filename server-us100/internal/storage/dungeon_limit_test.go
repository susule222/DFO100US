package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"dfolan/internal/db100"
)

func TestDungeonDailyEntryPersistenceAndRollover(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, Config{DBPath: filepath.Join(t.TempDir(), "limit.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err = store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "1", map[string]any{"id": 1, "account_id": 1, "wire_id": 1, "name": "hero"})
	}); err != nil {
		t.Fatal(err)
	}

	used, err := store.LoadDungeonDailyUsed(ctx, 1, 1, 4000, "2026-11-29")
	if err != nil || used != 0 {
		t.Fatalf("initial used=%d err=%v, want 0 nil", used, err)
	}

	used, err = store.ConsumeDungeonDailyEntry(ctx, 1, 1, 4000, "2026-11-29", 1)
	if err != nil || used != 1 {
		t.Fatalf("first consume used=%d err=%v, want 1 nil", used, err)
	}

	used, err = store.LoadDungeonDailyUsed(ctx, 1, 1, 4000, "2026-11-29")
	if err != nil || used != 1 {
		t.Fatalf("same-day load used=%d err=%v, want 1 nil", used, err)
	}

	// Backwards clock must not grant a fresh entry.
	if _, err = store.ConsumeDungeonDailyEntry(ctx, 1, 1, 4000, "2026-11-28", 1); !errors.Is(err, ErrDungeonDailyLimitReached) {
		t.Fatalf("backwards day error=%v, want ErrDungeonDailyLimitReached", err)
	}

	// Exhausted on same day.
	if _, err = store.ConsumeDungeonDailyEntry(ctx, 1, 1, 4000, "2026-11-29", 1); !errors.Is(err, ErrDungeonDailyLimitReached) {
		t.Fatalf("second consume error=%v, want ErrDungeonDailyLimitReached", err)
	}

	// New day resets to 0/1 and allows entry again.
	used, err = store.LoadDungeonDailyUsed(ctx, 1, 1, 4000, "2026-11-30")
	if err != nil || used != 0 {
		t.Fatalf("next-day load used=%d err=%v, want 0 nil", used, err)
	}
	used, err = store.ConsumeDungeonDailyEntry(ctx, 1, 1, 4000, "2026-11-30", 1)
	if err != nil || used != 1 {
		t.Fatalf("next-day consume used=%d err=%v, want 1 nil", used, err)
	}
}
