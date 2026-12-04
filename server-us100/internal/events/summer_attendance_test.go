package events

import "testing"

func TestSummerAttendanceReanchorPreservesClaims(t *testing.T) {
	old := SummerAttendanceState{Day: "2026-12-08", Week: "week-2026-12-08", ClaimedToday: true,
		WeeklyDays: 4, TotalDays: 8, Milestones: 1, OnlineSeconds: 1800}
	if err := old.RollOver("2026-12-08"); err != nil || old.Week != "week-2026-12-03" || old.WeeklyDays != 4 || !old.ClaimedToday {
		t.Fatalf("same-day old label reanchoring reopened claim: %+v %v", old, err)
	}
	if err := old.RollOver("2026-12-09"); err != nil || old.WeeklyDays != 4 || old.ClaimedToday {
		t.Fatalf("Wednesday reset the prior weekly claims: %+v %v", old, err)
	}
	if err := old.RollOver("2026-12-10"); err != nil || old.WeeklyDays != 0 || old.TotalDays != 8 || old.Milestones != 1 {
		t.Fatalf("Thursday reset or preserved wrong counters: %+v %v", old, err)
	}
}
