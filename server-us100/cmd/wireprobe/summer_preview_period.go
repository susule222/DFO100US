package main

import (
	"fmt"
	"path/filepath"
	"time"

	"dfolan/internal/events"
)

const nativeSummerPreviewEntry = "live/event/kor/2021/0722_summer2021attendance/summerattendanceevent.evt"
const nativeSummerPreviewOriginal = "01120c4557aea9a61a8bd9cbb2ffdfaac5d9d0c24c2c0da50c6d148f8c2a5345"

// summerPreviewReceipt describes the two date cells read directly back from a
// paired PVF by the staging tool. It is not a server-side reward override.
type summerPreviewReceipt struct {
	Path        string `json:"path"`
	Raw         string `json:"sha256"`
	Predecessor string `json:"predecessor_entry_sha256"`
	Client      string `json:"client_sha256"`
	StartsAt    string `json:"starts_at"`
	EndsAt      string `json:"ends_at"`
	NativeStart string `json:"native_starts"`
	NativeEnd   string `json:"native_ends"`
}

type summerPreviewWindow struct {
	start, end time.Time
}

func summerPreviewTimes(p events.SummerAttendancePolicy) (start, end time.Time, ok bool) {
	startAt, err := time.Parse(time.RFC3339, p.StartsAt)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	start, end, ok = p.ActiveWindow(startAt)
	_, startOffset := start.Zone()
	_, endOffset := end.Zone()
	ok = ok && startOffset == endOffset && startOffset >= -14*3600 && startOffset <= 14*3600 &&
		startOffset%60 == 0 && start.Nanosecond() == 0 && end.Nanosecond() == 0 && end.Sub(start) <= 120*24*time.Hour
	return
}

func loadSummerPreviewWindow(receiptDir, client string, rec *summerPreviewReceipt) (summerPreviewWindow, error) {
	if rec == nil {
		return summerPreviewWindow{}, nil // older profiles still open for other opt-ins
	}
	start, end, ok := summerPreviewTimes(events.SummerAttendancePolicy{Enabled: true, StartsAt: rec.StartsAt, EndsAt: rec.EndsAt})
	if !ok || rec.Path != nativeSummerPreviewEntry || rec.Client != client || len(client) != 64 ||
		len(rec.Raw) != 64 || rec.Raw == nativeSummerPreviewOriginal || rec.Predecessor != nativeSummerPreviewOriginal ||
		rec.NativeStart != start.Format(time.DateTime) || rec.NativeEnd != end.Format(time.DateTime) {
		return summerPreviewWindow{}, fmt.Errorf("invalid 612 paired native period")
	}
	raw, err := wisdomPreviewFingerprint(filepath.Join(receiptDir, "native-summer-period.evt"))
	if err != nil || raw != rec.Raw {
		return summerPreviewWindow{}, fmt.Errorf("612 native period export does not match its receipt")
	}
	return summerPreviewWindow{start, end}, nil
}

func (w summerPreviewWindow) matches(p events.SummerAttendancePolicy) bool {
	start, end, ok := summerPreviewTimes(p)
	if !ok || !start.Equal(w.start) || !end.Equal(w.end) {
		return false
	}
	_, actual := start.Zone()
	_, verified := w.start.Zone()
	// Equal Unix seconds alone are not sufficient: 612's daily and
	// weekly boundary is 06:00 in the starting offset.
	return actual == verified
}
