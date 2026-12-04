package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dfolan/internal/events"
)

func TestSummerPreviewPeriodRejectsDriftAfterStart(t *testing.T) {
	dir := t.TempDir()
	const client = "74f5250fb3764d38b83c1a3eca8c28043c54e579382e6db7705669333063c2ea"
	stub := []byte("test-only raw EVT placeholder; real artifact exercised by combined preflight")
	rec := summerPreviewReceipt{
		Path: nativeSummerPreviewEntry, Raw: fmt.Sprintf("%x", sha256.Sum256(stub)),
		Client: client, Predecessor: nativeSummerPreviewOriginal,
		StartsAt: "2026-12-01T08:00:00+08:00", EndsAt: "2027-01-05T08:00:00+08:00",
		NativeStart: "2026-12-01 08:00:00", NativeEnd: "2027-01-05 08:00:00",
	}
	path := filepath.Join(dir, "native-summer-period.evt")
	if err := os.WriteFile(path, stub, 0600); err != nil {
		t.Fatal(err)
	}
	window, err := loadSummerPreviewWindow(dir, client, &rec)
	if err != nil || window.start.IsZero() || window.end.Sub(window.start) != 35*24*time.Hour {
		t.Fatalf("612 readback did not validate: %+v %v", window, err)
	}
	bad := rec
	bad.NativeEnd = rec.NativeStart
	if _, err := loadSummerPreviewWindow(dir, client, &bad); err == nil {
		t.Fatal("612 accepted a native date that no longer matched its signed-off clock")
	}
	if _, err := loadSummerPreviewWindow(dir, strings.Repeat("2", 64), &rec); err == nil {
		t.Fatal("612 accepted a receipt from a different PVF")
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSummerPreviewWindow(dir, client, &rec); err == nil {
		t.Fatal("612 accepted different readback bytes")
	}
	cfg := filepath.Join(dir, "test-preview.json")
	write := func(a, b string) {
		t.Helper()
		payload := fmt.Sprintf(`{"summer_attendance":{"enabled":true,"starts_at":%q,"ends_at":%q}}`, a, b)
		if err := os.WriteFile(cfg, []byte(payload), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := worldSession{eventsPath: cfg, legacyBatchPreview: true, wisdom: &wisdomRuntime{summerWindow: window}}
	write(rec.StartsAt, rec.EndsAt)
	if p := w.eventPolicy(); !p.SummerAttendance.Enabled {
		t.Fatal("612 did not honor its verified window")
	}
	write(window.start.UTC().Format(time.RFC3339), window.end.UTC().Format(time.RFC3339))
	if p := w.eventPolicy(); p.SummerAttendance != (events.SummerAttendancePolicy{}) {
		t.Fatal("612 accepted a hot edit that moves the daily and weekly reset by eight hours")
	}
	w.legacyBatchPreview = false
	if !w.eventPolicy().SummerAttendance.Enabled {
		t.Fatal("the disposable clock guard affected the ordinary configured event policy")
	}
}
