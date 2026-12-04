package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"dfolan/internal/events"
	"dfolan/internal/storage"
)

// legacyBatchSchedule only supplies the opt-in event clocks. It cannot
// configure live/admin commands, arbitrary reward multipliers or the store.
type legacyBatchSchedule struct {
	Kind             string                        `json:"kind"`
	SummerAttendance events.SummerAttendancePolicy `json:"summer_attendance"`
	HalloweenForest  events.SummerAttendancePolicy `json:"halloween_forest"`
	Spacetime        events.SummerAttendancePolicy `json:"spacetime"`
	Lotus            events.SummerAttendancePolicy `json:"lotus"`
	WelcomeMining    bool                          `json:"welcome_mining"`
}

func loadLegacyBatchSchedule(path string, isolated bool) (events.Policy, error) {
	p := events.Neutral()
	if path == "" {
		return p, nil
	}
	if !isolated {
		return p, fmt.Errorf("legacy batch schedule requires the disposable loopback preview")
	}
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	const max = 64 * 1024
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || len(b) > max {
		return p, fmt.Errorf("could not read the bounded legacy batch schedule: %v", err)
	}
	var cfg legacyBatchSchedule
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&cfg); err != nil || d.Decode(new(any)) != io.EOF || cfg.Kind != "us100-legacy-batch-schedule-v1" {
		return p, fmt.Errorf("invalid isolated legacy batch schedule: %v", err)
	}
	for _, w := range []struct {
		name   string
		window events.SummerAttendancePolicy
	}{{"612", cfg.SummerAttendance}, {"651", cfg.HalloweenForest}, {"513", cfg.Spacetime}, {"618", cfg.Lotus}} {
		if !w.window.Enabled && w.window.StartsAt == "" && w.window.EndsAt == "" {
			continue
		}
		start, err := time.Parse(time.RFC3339, w.window.StartsAt)
		_, end, active := w.window.ActiveWindow(start)
		if err != nil || !active || end.Sub(start) > 120*24*time.Hour {
			return p, fmt.Errorf("invalid preview window for event %s", w.name)
		}
	}
	p.SummerAttendance, p.HalloweenForest, p.Spacetime, p.Lotus = cfg.SummerAttendance, cfg.HalloweenForest, cfg.Spacetime, cfg.Lotus
	p.Extra.SeriaWelcomeEnabled = cfg.WelcomeMining
	return p, nil
}

// Called only after the main invocation has created its own preview store
// directory and validated that GM and all external listeners are absent.
func writeLegacyBatchSchedule(cfg storage.Config, p events.Policy) (string, error) {
	if !cfg.SkipSeed || filepath.Base(cfg.DBPath) != "preview.db" {
		return "", fmt.Errorf("legacy batch schedule has no disposable store")
	}
	path := filepath.Join(filepath.Dir(cfg.DBPath), "preview-activities.json")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	if err := json.NewEncoder(f).Encode(p); err != nil {
		f.Close()
		return "", err
	}
	return path, f.Close()
}

func sameLegacyPreviewFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && x.Mode().IsRegular() && y.Mode().IsRegular() && os.SameFile(x, y)
}

func validateLegacyBatchWindows(p events.Policy, wisdom *wisdomRuntime, hw *halloweenRuntime, hwReceipt string,
	st *spacetimeRuntime, stReceipt string, lotus *lotusRuntime,
) error {
	if wisdom == nil || !wisdom.combinedClient || wisdom.entry == nil {
		return fmt.Errorf("batch schedule requires the four-file combined client and historical 4165 profile")
	}
	matches := func(w events.SummerAttendancePolicy, start, end time.Time) bool {
		a, b, ok := w.ActiveWindow(start)
		return ok && a.Equal(start) && b.Equal(end)
	}
	if p.HalloweenForest.Enabled && (hw == nil || !hw.dailyCandidate ||
		!sameLegacyPreviewFile(hwReceipt, wisdom.clientReceipt) || !matches(p.HalloweenForest, hw.clientCalendar.start, hw.clientCalendar.end)) {
		return fmt.Errorf("651 preview requires the same client receipt and source calendar")
	}
	if p.Spacetime.Enabled && (st == nil || !sameLegacyPreviewFile(stReceipt, wisdom.clientReceipt) ||
		!matches(p.Spacetime, st.client.start, st.client.end)) {
		return fmt.Errorf("513 preview requires the same client receipt and source window")
	}
	if p.Lotus.Enabled && (lotus == nil || lotus.source != wisdom.source) {
		return fmt.Errorf("618 preview requires the same authored source bundle")
	}
	if p.SummerAttendance.Enabled && !wisdom.summerWindow.matches(p.SummerAttendance) {
		return fmt.Errorf("612 preview requires the native PVF window and the same fixed offset")
	}
	return nil
}
