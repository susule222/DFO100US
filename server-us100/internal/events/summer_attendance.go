package events

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

// SummerAttendancePolicy is a separately scheduled, opt-in revival. Keep the
// same start timestamp when extending the end; the start identifies the season.
type SummerAttendancePolicy struct {
	Enabled  bool   `json:"enabled"`
	StartsAt string `json:"starts_at"`
	EndsAt   string `json:"ends_at"`
}

func (p SummerAttendancePolicy) ActiveWindow(now time.Time) (start, end time.Time, ok bool) {
	if !p.Enabled {
		return
	}
	var err error
	if start, err = time.Parse(time.RFC3339, p.StartsAt); err != nil {
		return
	}
	if end, err = time.Parse(time.RFC3339, p.EndsAt); err != nil {
		return
	}
	// The client calendar encodes signed, 32-bit Unix seconds.
	ok = start.Unix() > 0 && end.Unix() <= math.MaxInt32 && end.After(start) &&
		!now.Before(start) && now.Before(end)
	return
}

func SummerSeasonKey(start time.Time) string { return strconv.FormatInt(start.Unix(), 10) }

const (
	summerResetHour     = 6 // Original 612 calendar: Thursday 06:00 weekly reset.
	SummerTargetSeconds = 1800
	SummerClearSeconds  = 60
	SummerWeeklyLimit   = 4
	SummerTotalLimit    = 16
	SummerDailyBox      = 10323957
)

// SummerAttendanceDay uses the offset explicitly chosen for the event season,
// not the server host time zone or the unrelated Weekly Dungeon reset. The
// native calendar does not give a time zone for its 06:00 reset inscription.
func SummerAttendanceDay(seasonStart, now time.Time) string {
	_, offset := seasonStart.Zone()
	seasonClock := time.FixedZone("Summer attendance", offset)
	return now.In(seasonClock).Add(-summerResetHour * time.Hour).Format(time.DateOnly)
}

func summerAttendanceWeek(day time.Time) string {
	return (Policy{WeeklyDungeon: WeeklyDungeonPolicy{ResetWeekday: int(time.Thursday)}}).WeeklyCycleKey(day)
}

// The native script lists 4/8/12/16 days and original account-bound boxes.
var summerMilestoneBoxes = [...]uint32{10323961, 10323961, 10323962, 10323962}

type SummerAttendanceState struct {
	Day             string `json:"day"`
	Week            string `json:"week"`
	OnlineSeconds   uint32 `json:"online_seconds"`
	ProperClears    uint32 `json:"proper_clears"`
	CreditedThrough int64  `json:"credited_through"`
	ClaimedToday    bool   `json:"claimed_today"`
	WeeklyDays      byte   `json:"weekly_days"`
	TotalDays       byte   `json:"total_days"`
	Milestones      uint32 `json:"milestones"`
}

func (s *SummerAttendanceState) RollOver(day string) error {
	d, err := time.Parse(time.DateOnly, day)
	if err != nil || day < s.Day {
		return fmt.Errorf("invalid or stale summer attendance day")
	}
	week := summerAttendanceWeek(d)
	if s.Day != day {
		if prev, err := time.Parse(time.DateOnly, s.Day); err == nil && summerAttendanceWeek(prev) != week {
			s.WeeklyDays = 0
		}
		s.Day = day
		s.OnlineSeconds, s.ProperClears = 0, 0
		s.ClaimedToday = false
	}
	// Re-anchor any pre-candidate account row without refunding claims merely
	// because its old Tuesday label differs. Only a new activity week resets.
	s.Week = week
	return nil
}

func (s SummerAttendanceState) EligibleSeconds() uint64 {
	return uint64(s.OnlineSeconds) + uint64(s.ProperClears)*SummerClearSeconds
}

func (s *SummerAttendanceState) AddOnline(from, until time.Time) {
	if s.ClaimedToday || s.WeeklyDays >= SummerWeeklyLimit || s.TotalDays >= SummerTotalLimit || s.EligibleSeconds() >= SummerTargetSeconds {
		return
	}
	// The account watermark prevents overlapping simultaneous characters from
	// earning the same wall-clock seconds twice.
	a, b := from.Unix(), until.Unix()
	if a < s.CreditedThrough {
		a = s.CreditedThrough
	}
	if b <= a {
		return
	}
	s.CreditedThrough = b
	s.OnlineSeconds += uint32(min(b-a, int64(SummerTargetSeconds)-int64(s.EligibleSeconds())))
}

func (s *SummerAttendanceState) AddProperClear() bool {
	if s.ClaimedToday || s.WeeklyDays >= SummerWeeklyLimit || s.TotalDays >= SummerTotalLimit || s.EligibleSeconds() >= SummerTargetSeconds {
		return false
	}
	s.ProperClears++
	return true
}

func (s *SummerAttendanceState) ClaimDaily() uint32 {
	if s.ClaimedToday || s.WeeklyDays >= SummerWeeklyLimit || s.TotalDays >= SummerTotalLimit || s.EligibleSeconds() < SummerTargetSeconds {
		return 0
	}
	s.ClaimedToday = true
	s.WeeklyDays++
	s.TotalDays++
	return SummerDailyBox
}

func (s *SummerAttendanceState) ClaimMilestone(index uint32) uint32 {
	if index >= uint32(len(summerMilestoneBoxes)) || uint32(s.TotalDays) < 4*(index+1) || s.Milestones&(1<<index) != 0 {
		return 0
	}
	s.Milestones |= 1 << index
	return summerMilestoneBoxes[index]
}
