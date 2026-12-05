package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func TestAppendPixelIntroQuestDone(t *testing.T) {
	const srcHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	w := &worldSession{
		legacyBatchPreview: true,
		account:            1,
		role: storage.Character{
			ID:            48,
			AccountID:     1,
			WireID:        48,
			ConfigVersion: srcHash,
		},
		characters: &character.Service{Store: &storage.Store{}},
		loot:       &loot.Service{Catalog: catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: srcHash}}},
		wisdom: &wisdomRuntime{
			combinedClient: true,
			pixelOpen: &pixelOpenTrial{
				source: srcHash,
				window: events.SummerAttendancePolicy{
					Enabled:  true,
					StartsAt: "2026-12-01T00:00:00Z",
					EndsAt:   "2026-12-31T00:00:00Z",
				},
			},
		},
	}

	got := w.appendPixelIntroQuestDone([]uint32{101, 202}, now)
	if !slices.Equal(got, []uint32{101, 202, pixelIntroQuestID}) {
		t.Fatalf("unexpected completed quests: %v", got)
	}
	// Idempotent when already present.
	got2 := w.appendPixelIntroQuestDone(got, now)
	if !slices.Equal(got2, []uint32{101, 202, pixelIntroQuestID}) {
		t.Fatalf("duplicate quest id inserted: %v", got2)
	}
	if _, err := protocol.CompletedQuests(got2); err != nil {
		t.Fatalf("protocol.CompletedQuests failed: %v", err)
	}

	// Merged helper includes 12447 even when spacetime is nil.
	merged, err := w.mergedCompletedQuestIDs(context.Background(), w.role, []uint32{101})
	if err != nil {
		t.Fatalf("mergedCompletedQuestIDs error: %v", err)
	}
	if !slices.Contains(merged, pixelIntroQuestID) {
		t.Fatalf("mergedCompletedQuestIDs missing %d: %v", pixelIntroQuestID, merged)
	}

	// Out-of-window does not append 12447.
	outside := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	if res := w.appendPixelIntroQuestDone([]uint32{101}, outside); !slices.Equal(res, []uint32{101}) {
		t.Fatalf("out-of-window unexpectedly added quest: %v", res)
	}
}

func TestVerifyLiveScriptPVF(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.pvf")
	if err := os.WriteFile(small, []byte("tiny"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyLiveScriptPVF(small); err == nil {
		t.Fatal("expected small file to fail verifyLiveScriptPVF")
	}
	if err := verifyLiveScriptPVF(filepath.Join(dir, "missing.pvf")); err == nil {
		t.Fatal("expected missing file to fail verifyLiveScriptPVF")
	}
	live := `D:\DNF\client\100US\DFO\Script.pvf`
	if _, err := os.Stat(live); err == nil {
		if err := verifyLiveScriptPVF(live); err != nil {
			t.Fatalf("live Script.pvf rejected: %v", err)
		}
	}
}
