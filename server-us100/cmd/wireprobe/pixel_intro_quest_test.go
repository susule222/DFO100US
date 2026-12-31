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
	now := time.Now().UTC().Truncate(time.Second)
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
					StartsAt: now.Add(-24 * time.Hour).Format(time.RFC3339),
					EndsAt:   now.Add(24 * time.Hour).Format(time.RFC3339),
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
	outside := now.Add(48 * time.Hour)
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

func TestVerifyLiveDstrDat(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.dat")
	if err := os.WriteFile(small, []byte("tiny"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyLiveDstrDat(small); err == nil {
		t.Fatal("expected small file to fail verifyLiveDstrDat")
	}
	if err := verifyLiveDstrDat(filepath.Join(dir, "missing.dat")); err == nil {
		t.Fatal("expected missing file to fail verifyLiveDstrDat")
	}
	valid := filepath.Join(dir, "valid.dat")
	if err := os.WriteFile(valid, make([]byte, 64*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyLiveDstrDat(valid); err != nil {
		t.Fatalf("expected 64 KiB file to pass verifyLiveDstrDat: %v", err)
	}
	live := `D:\DNF\client\100US\DFO\dstr.dat`
	if _, err := os.Stat(live); err == nil {
		if err := verifyLiveDstrDat(live); err != nil {
			t.Fatalf("live dstr.dat rejected: %v", err)
		}
	}
}

func TestLegacyReceiptsAcceptPatchedLiveScriptPVF(t *testing.T) {
	receiptPath := filepath.Join("..", "..", "..", "runtime", "legacy-events-batch-20261130",
		"combined-client-zh-cn-r68", "receipt.json")
	clientDir := `D:\DNF\client\100US\DFO`
	if _, err := os.Stat(receiptPath); err != nil {
		t.Skipf("paired receipt not present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(clientDir, "Script.pvf")); err != nil {
		t.Skipf("live client Script.pvf not present: %v", err)
	}
	prevDir, prevLive := legacyClientDirOverride, legacyLiveModeOverride
	defer func() {
		legacyClientDirOverride, legacyLiveModeOverride = prevDir, prevLive
	}()
	legacyClientDirOverride = clientDir

	// Live mode accepts valid live Script.pvf across Halloween, Spacetime, and Lotus receipts.
	legacyLiveModeOverride = true
	if _, err := loadHalloweenClientCalendar(receiptPath); err != nil {
		t.Fatalf("loadHalloweenClientCalendar live failed: %v", err)
	}
	if _, err := loadSpacetimeClientWindow(receiptPath); err != nil {
		t.Fatalf("loadSpacetimeClientWindow live failed: %v", err)
	}
	if err := loadLotusRankReceipt(receiptPath, "127.0.0.1:38963"); err != nil {
		t.Fatalf("loadLotusRankReceipt live failed: %v", err)
	}

	// Non-live isolated mode still enforces exact digest match.
	legacyLiveModeOverride = false
	if err := verifyLegacyReceiptScriptPVF(receiptPath, "0000000000000000000000000000000000000000000000000000000000000000", false); err == nil {
		t.Fatal("expected non-live mode to reject mismatched digest")
	}
}
