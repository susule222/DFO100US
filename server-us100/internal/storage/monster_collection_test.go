package storage

import (
	"context"
	"dfolan/internal/catalog"
	"errors"
	"path/filepath"
	"testing"
)

func TestMonsterCollectionPersistence(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	store, err := Open(ctx, Config{DBPath: filepath.Join(dir, "test.db")})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	cat, err := catalog.LoadMonsterCollectionCatalog(filepath.Join("..", "..", "configs", "us100", "monster_collection.generated.json"))
	if err != nil {
		t.Fatalf("LoadMonsterCollectionCatalog: %v", err)
	}

	// Initially empty
	rec, err := store.LoadMonsterCollection(ctx, 1001)
	if err != nil {
		t.Fatalf("LoadMonsterCollection: %v", err)
	}
	if len(rec.Grades) != 0 || len(rec.Pieces) != 0 || len(rec.ClaimedRewards) != 0 {
		t.Fatalf("expected empty record, got %+v", rec)
	}

	// Mutate pieces, grade, reward
	_, err = store.MutateMonsterCollection(ctx, 1001, func(r *MonsterCollectionRecord) error {
		added, capped := r.AddPiece(1, MonsterPieceMaxStack+5)
		if added != MonsterPieceMaxStack || !capped {
			t.Fatalf("cap check failed: added=%d capped=%v", added, capped)
		}
		if _, capped2 := r.AddPiece(1, 1); !capped2 {
			t.Fatal("expected capped=true when already at max")
		}
		r.Pieces[2] = 0 // should be pruned
		r.Pieces[6] = 10
		r.Grades[1] = 3
		if !r.MarkRewardClaimed(1, 3) || !r.MarkRewardClaimed(1, 1) {
			t.Fatal("MarkRewardClaimed failed")
		}
		if r.MarkRewardClaimed(1, 1) {
			t.Fatal("duplicate MarkRewardClaimed should return false")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("MutateMonsterCollection: %v", err)
	}

	// Rollback on error
	sentinel := errors.New("abort")
	_, err = store.MutateMonsterCollection(ctx, 1001, func(r *MonsterCollectionRecord) error {
		r.Grades[1] = 5
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}

	// Reload and verify
	reloaded, err := store.LoadMonsterCollection(ctx, 1001)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Grades[1] != 3 || reloaded.Pieces[1] != MonsterPieceMaxStack || reloaded.Pieces[6] != 10 {
		t.Fatalf("unexpected reloaded state: %+v", reloaded)
	}
	if _, exists := reloaded.Pieces[2]; exists {
		t.Fatal("expected zero piece count to be pruned")
	}
	if got := reloaded.ClaimedRewards[1]; len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("unexpected claimed rewards: %v", got)
	}

	entries := AllMonsterCollectionEntries(reloaded, cat)
	if len(entries) != 2 || entries[0].CollectionNo != 1 || entries[1].CollectionNo != 2 {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	rewards := AllMonsterCollectionRewardEntries(reloaded)
	if len(rewards) != 1 || rewards[0].GroupNo != 1 || len(rewards[0].Claimed) != 2 {
		t.Fatalf("unexpected rewards: %+v", rewards)
	}
}
