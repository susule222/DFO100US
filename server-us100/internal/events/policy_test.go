package events

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPolicyNeutralAndMultipliers(t *testing.T) {
	n := Neutral()
	if n.EffectiveExpMultiplier(160) != 1.0 {
		t.Fatalf("neutral exp multiplier = %v, want 1.0", n.EffectiveExpMultiplier(160))
	}
	if n.EffectiveDropMultiplier(true) != 1.0 {
		t.Fatalf("neutral drop multiplier = %v, want 1.0", n.EffectiveDropMultiplier(true))
	}
	sat := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC) // Saturday
	if got := n.EffectiveFatigueLimit(156, sat); got != 156 {
		t.Fatalf("neutral weekend fatigue = %d, want 156", got)
	}

	p := DefaultActive()
	if got := p.EffectiveExpMultiplier(0); got != 2.0 {
		t.Fatalf("default exp mult at 0 fp = %v, want 2.0", got)
	}
	if stage, pct := p.BurningStage(100); stage != 3 || pct != 75 {
		t.Fatalf("burning stage at 100 fp = (%d,%d), want (3,75)", stage, pct)
	}
	if got := p.EffectiveExpMultiplier(100); got != 3.5 {
		t.Fatalf("exp mult with 2x + burning 75%% = %v, want 3.5", got)
	}
	if got := p.EffectiveDropMultiplier(true); got != 2.4 {
		t.Fatalf("drop mult 2x + growth 1.2x = %v, want 2.4", got)
	}
	if got := p.EffectiveFatigueLimit(156, sat); got != 312 {
		t.Fatalf("weekend double fatigue = %d, want 312", got)
	}
	p.Fatigue.ZeroCost = true
	if got := p.EffectiveRoomCost(1); got != 0 {
		t.Fatalf("zero-cost room cost = %d, want 0", got)
	}
}

func TestPolicyLoadAndWeeklyCycleKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.json")
	if p, err := Load(path); err != nil || p.ExpEventEnabled {
		t.Fatalf("missing events.json should return neutral policy: %+v, %v", p, err)
	}
	raw, _ := json.Marshal(DefaultActive())
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !loaded.HellParty.Enabled || loaded.Mileage.DailyCap != 50 {
		t.Fatalf("unexpected loaded policy: %+v", loaded)
	}
	// 2026-11-27 is Friday; Tuesday anchor should be 2026-11-24.
	fri := time.Date(2026, 11, 27, 19, 0, 0, 0, time.UTC)
	mon := time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC)
	tue := time.Date(2026, 12, 1, 0, 5, 0, 0, time.UTC)
	if k := loaded.WeeklyCycleKey(fri); k != "week-2026-11-24" {
		t.Fatalf("friday cycle key = %q, want week-2026-11-24", k)
	}
	if k := loaded.WeeklyCycleKey(mon); k != "week-2026-11-24" {
		t.Fatalf("monday cycle key = %q, want week-2026-11-24", k)
	}
	if k := loaded.WeeklyCycleKey(tue); k != "week-2026-12-01" {
		t.Fatalf("tuesday cycle key = %q, want week-2026-12-01", k)
	}
}

func TestBattlePassScheduleResolveWindow(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 12, 7, 15, 30, 0, 0, loc)
	defStart := int32(100)
	defEnd := int32(200)

	// Disabled falls back to default.
	sOff := BattlePassSchedule{Enabled: false, DurationDays: 60}
	if gs, ge := sOff.ResolveWindow(now, defStart, defEnd); gs != defStart || ge != defEnd {
		t.Fatalf("disabled ResolveWindow = (%d,%d), want (%d,%d)", gs, ge, defStart, defEnd)
	}

	// Relative duration days anchors to dayStart and end-of-day 23:59:59 so remaining days equals DurationDays.
	sDays := BattlePassSchedule{Enabled: true, DurationDays: 45}
	gs, ge := sDays.ResolveWindow(now, defStart, defEnd)
	wantStart := int32(time.Date(2026, 12, 5, 0, 0, 0, 0, loc).Unix())
	wantEnd := int32(time.Date(2027, 1, 21, 23, 59, 59, 0, loc).Unix())
	if gs != wantStart || ge != wantEnd {
		t.Fatalf("duration ResolveWindow = (%d,%d), want (%d,%d)", gs, ge, wantStart, wantEnd)
	}
	if remDays := (int64(ge) - now.Unix()) / 86400; remDays != 45 {
		t.Fatalf("remaining days = %d, want 45", remDays)
	}

	// Explicit YYYY-MM-DD dates use 00:00:00 and 23:59:59 in now's location.
	sDate := BattlePassSchedule{Enabled: true, StartsAt: "2026-12-01", EndsAt: "2027-02-01"}
	gs, ge = sDate.ResolveWindow(now, defStart, defEnd)
	if gs != int32(time.Date(2026, 12, 1, 0, 0, 0, 0, loc).Unix()) ||
		ge != int32(time.Date(2027, 2, 1, 23, 59, 59, 0, loc).Unix()) {
		t.Fatalf("date-only ResolveWindow = (%d,%d)", gs, ge)
	}

	// Invalid range falls back safely to defaults.
	sBad := BattlePassSchedule{Enabled: true, StartsAt: "2027-02-01", EndsAt: "2026-12-01"}
	if gs, ge := sBad.ResolveWindow(now, defStart, defEnd); gs != defStart || ge != defEnd {
		t.Fatalf("invalid date ResolveWindow = (%d,%d), want defaults", gs, ge)
	}
}

func TestPolicyStatCacheReloadAndDelete(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.json")
	aiPath := filepath.Join(dir, "ai_policy.json")

	p1 := DefaultActive()
	p1.ExpMultiplier = 2.0
	raw1, _ := json.Marshal(p1)
	if err := os.WriteFile(path, raw1, 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-5 * time.Second)
	_ = os.Chtimes(path, past, past)

	got, err := Load(path)
	if err != nil || got.ExpMultiplier != 2.0 {
		t.Fatalf("initial Load = (%v, %v)", got.ExpMultiplier, err)
	}
	// Hit cache (no read/parse):
	got, err = Load(path)
	if err != nil || got.ExpMultiplier != 2.0 {
		t.Fatalf("cached Load = (%v, %v)", got.ExpMultiplier, err)
	}

	// Modify file content with same byte length and newer mtime -> must reload cleanly.
	p2 := p1
	p2.ExpMultiplier = 3.5
	raw2, _ := json.Marshal(p2)
	if err := os.WriteFile(path, raw2, 0600); err != nil {
		t.Fatal(err)
	}
	newer := past.Add(2 * time.Second)
	_ = os.Chtimes(path, newer, newer)
	got, err = Load(path)
	if err != nil || got.ExpMultiplier != 3.5 {
		t.Fatalf("reloaded Load = (%v, %v), want 3.5", got.ExpMultiplier, err)
	}

	// Remove file -> cache invalidated, returns Neutral().
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	got, err = Load(path)
	if err != nil || got.ExpEventEnabled {
		t.Fatalf("removed Load = (%+v, %v), want Neutral", got, err)
	}

	// Verify AIPolicy cache reload as well.
	a1 := DefaultAIPolicy()
	a1.Auction.TargetListings = 1234
	araw, _ := json.Marshal(a1)
	if err := os.WriteFile(aiPath, araw, 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(aiPath, past, past)
	agot, err := LoadAIPolicy(aiPath)
	if err != nil || agot.Auction.TargetListings != 1234 {
		t.Fatalf("initial LoadAIPolicy = (%d, %v)", agot.Auction.TargetListings, err)
	}
	a1.Auction.TargetListings = 4321
	araw2, _ := json.Marshal(a1)
	if err := os.WriteFile(aiPath, araw2, 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(aiPath, newer, newer)
	agot, err = LoadAIPolicy(aiPath)
	if err != nil || agot.Auction.TargetListings != 4321 {
		t.Fatalf("reloaded LoadAIPolicy = (%d, %v), want 4321", agot.Auction.TargetListings, err)
	}
}

func BenchmarkLoadAIPolicy_Cached(b *testing.B) {
	path := filepath.Join(b.TempDir(), "ai_policy.json")
	raw, _ := json.Marshal(DefaultAIPolicy())
	if err := os.WriteFile(path, raw, 0600); err != nil {
		b.Fatal(err)
	}
	past := time.Now().Add(-5 * time.Second)
	_ = os.Chtimes(path, past, past)
	if _, err := LoadAIPolicy(path); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := LoadAIPolicy(path); err != nil {
			b.Fatal(err)
		}
	}
}
