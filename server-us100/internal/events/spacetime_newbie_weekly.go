package events

import (
	"fmt"
	"time"
)

// NewbieWeeklyWindow uses independently established maintenance boundaries.
// The 2022 notice does not say that the maintenance cutoffs were the ordinary
// reset time. A later private server season must not stand in for this one.
type NewbieWeeklyWindow struct {
	AfterMarch22, BeforeApril19, EarnFrom, EarnUntil time.Time
}

// NewbieWeeklyFacts is a trusted, account-wide history export. An empty
// login set is meaningful only when the export's coverage is complete.
// Optimal is an independent authoritative verdict, not a level heuristic.
type NewbieWeeklyFacts struct {
	Account                     int64
	CoveredFrom, CoveredThrough time.Time
	Complete                    bool
	Logins                      []time.Time
	Clears                      []NewbieWeeklyClear
}

type NewbieWeeklyClear struct {
	Run     string
	At      time.Time
	Optimal bool
}

type NewbieWeeklyProgress struct {
	WeekStart                  time.Time
	Newbie                     bool
	LoginDays, QualifiedClears int
}

func newbieResetWeek(at time.Time) time.Time {
	x := at.UTC().Add(-9 * time.Hour)
	day := time.Date(x.Year(), x.Month(), x.Day(), 9, 0, 0, 0, time.UTC)
	delta := (int(x.Weekday()) + 7 - int(time.Tuesday)) % 7
	return day.AddDate(0, 0, -delta)
}

// EvaluateNewbieWeekly applies the account eligibility and Tuesday 09:00 UTC
// reset in the original notice. Treat the three logins as distinct reset
// days in this conservative replay; relog spam is not evidence of three
// original mission credits. Never look up or infer an optimal clear here.
func EvaluateNewbieWeekly(w NewbieWeeklyWindow, f NewbieWeeklyFacts, at time.Time) (NewbieWeeklyProgress, error) {
	const ymd = time.DateOnly
	upper := time.Date(2022, time.May, 31, 9, 0, 0, 0, time.UTC) // source box expiry
	if w.AfterMarch22.UTC().Format(ymd) != "2022-03-22" || w.BeforeApril19.UTC().Format(ymd) != "2022-04-19" ||
		w.EarnFrom.UTC().Format(ymd) != "2022-04-19" || w.EarnFrom.Before(w.BeforeApril19) ||
		!w.EarnUntil.After(w.EarnFrom) || w.EarnUntil.After(upper) || at.Before(w.EarnFrom) || !at.Before(w.EarnUntil) ||
		!f.Complete || f.Account <= 0 || f.CoveredFrom.IsZero() || f.CoveredThrough.IsZero() ||
		f.CoveredFrom.After(w.AfterMarch22) || f.CoveredThrough.Before(at) {
		return NewbieWeeklyProgress{}, fmt.Errorf("missing complete historical Newbie account or event coverage")
	}
	p := NewbieWeeklyProgress{WeekStart: newbieResetWeek(at), Newbie: true}
	from := p.WeekStart
	if from.Before(w.EarnFrom) {
		from = w.EarnFrom
	}
	days := map[string]bool{}
	for _, t := range f.Logins {
		if t.Before(f.CoveredFrom) || t.After(f.CoveredThrough) {
			return NewbieWeeklyProgress{}, fmt.Errorf("historical login outside verified coverage")
		}
		if !t.Before(w.AfterMarch22) && t.Before(w.BeforeApril19) {
			p.Newbie = false
		}
		if !t.Before(from) && !t.After(at) {
			days[t.UTC().Add(-9*time.Hour).Format(ymd)] = true
		}
	}
	p.LoginDays = len(days)
	clear := map[string]NewbieWeeklyClear{}
	for _, c := range f.Clears {
		if c.Run == "" || len(c.Run) > 128 || c.At.Before(f.CoveredFrom) || c.At.After(f.CoveredThrough) {
			return NewbieWeeklyProgress{}, fmt.Errorf("invalid historical clear receipt")
		}
		if old, ok := clear[c.Run]; ok {
			if !old.At.Equal(c.At) || old.Optimal != c.Optimal {
				return NewbieWeeklyProgress{}, fmt.Errorf("conflicting historical clear receipt")
			}
			continue
		}
		clear[c.Run] = c
		if c.Optimal && !c.At.Before(from) && !c.At.After(at) {
			p.QualifiedClears++
		}
	}
	return p, nil
}
