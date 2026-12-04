package events

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"dfolan/internal/catalog"
)

var (
	ErrLegacyPassClosed  = errors.New("legacy pass season is closed")
	ErrLegacyPassProfile = errors.New("character profile is not eligible for this pass")
	ErrBlitzMissionClaim = errors.New("Blitz mission EXP is not claimable")
)

// LegacyPassSeason is trusted server policy, not data from a packet or a
// historical date string in a client script. Zero-value seasons stay closed.
type LegacyPassSeason struct {
	Event        uint16
	Starts, Ends time.Time
	ResetHourUTC uint8
	WeeklyReset  time.Weekday
}

type LegacyPassPeriod struct {
	Season, Day, Week string
}

func (s LegacyPassSeason) Periods(r catalog.LegacyPassRules, now time.Time) (LegacyPassPeriod, error) {
	if s.Event != r.Event || (s.Event != 802 && s.Event != 516) || s.Starts.IsZero() || s.Ends.IsZero() ||
		now.Before(s.Starts) || !now.Before(s.Ends) || s.Ends.Sub(s.Starts) > 120*24*time.Hour ||
		s.ResetHourUTC > 23 || s.WeeklyReset < time.Sunday || s.WeeklyReset > time.Saturday ||
		(s.Event == 802 && (s.WeeklyReset != time.Tuesday || s.ResetHourUTC != 9)) {
		return LegacyPassPeriod{}, ErrLegacyPassClosed
	}
	now = now.UTC().Add(-time.Hour * time.Duration(s.ResetHourUTC))
	return LegacyPassPeriod{
		Season: strconv.FormatInt(s.Starts.Unix(), 10),
		Day:    now.Format(time.DateOnly),
		Week:   now.AddDate(0, 0, -(int(now.Weekday())-int(s.WeeklyReset)+7)%7).Format(time.DateOnly),
	}, nil
}

func (p *LegacyPassProgress) SelectBlitz(r catalog.LegacyPassRules, id int64, profession, advancement byte, when LegacyPassPeriod) error {
	if r.Event != 802 || r.Control.GrowType == nil || *r.Control.GrowType != [2]byte{profession, advancement} {
		return ErrLegacyPassProfile
	}
	if err := p.Bind(r, id); err != nil {
		return err
	}
	for _, m := range r.Missions {
		if m.Group == catalog.NewCharacterPassSeasonGroup && m.ID == 1 && m.Kind == "NewCharacPass" &&
			m.Target == 1 && m.XP == 0 && slices.Equal(m.Extra, []uint32{1, 0, 0}) {
			// The source UI calls this row “选择 Blitz Pass 角色”.
			_, err := p.CreditMission(r, id, m.Group, m.ID, when.Season, when.Week, 1)
			return err
		}
	}
	return fmt.Errorf("missing original Blitz selection mission")
}

const (
	blitzDaily      = "daily random mission"
	blitzWeekly     = "weekly random mission"
	blitzAttendance = "weekly fixed mission"
)

func blitzXPClaimGroup(group string) bool {
	return group == blitzDaily || group == blitzWeekly || group == blitzAttendance
}

// BlitzWeeklyMission applies to the assignments returned by BlitzAssignedMissions.
func (a LegacyPassAssignment) BlitzWeeklyMission() bool {
	return a.Group == blitzWeekly || a.Group == blitzAttendance
}

// BlitzAssignedMissions reads an existing roster without choosing replacements.
// The server uses group + period for credits; the client selects a tab and ID.
func (p LegacyPassProgress) BlitzAssignedMissions(when LegacyPassPeriod) ([]LegacyPassAssignment, error) {
	if when.Day == "" || when.Week == "" || when.Season == "" || p.Week > when.Week || p.RosterDay != when.Day {
		return nil, fmt.Errorf("802 mission roster not committed for this period")
	}
	out := make([]LegacyPassAssignment, 0, 8)
	for _, g := range []struct {
		name, period string
		slots        int
	}{{blitzDaily, when.Day, 3}, {blitzAttendance, when.Week, 1}, {blitzWeekly, when.Week, 4}} {
		ids := p.Assignments[g.name+"/"+g.period]
		if len(ids) != g.slots {
			return nil, fmt.Errorf("incomplete 802 mission roster for %s", g.name)
		}
		for _, id := range ids {
			if id == 0 || id > 255 {
				return nil, fmt.Errorf("invalid 802 assigned mission ID")
			}
			next := LegacyPassAssignment{Group: g.name, ID: id, Period: g.period}
			for _, a := range out {
				if a.ID == id && a.BlitzWeeklyMission() == next.BlitzWeeklyMission() {
					return nil, fmt.Errorf("duplicate 802 mission ID in a tab")
				}
			}
			out = append(out, next)
		}
	}
	return out, nil
}

// ClaimBlitzMissionXP grants only a completed row already assigned in the
// current period. The command carries neither a count nor an amount of EXP.
func (p *LegacyPassProgress) ClaimBlitzMissionXP(r catalog.LegacyPassRules, actor int64, when LegacyPassPeriod, weekly bool, id uint32) (uint32, error) {
	if r.Event != 802 || !p.owns(r, actor) {
		return 0, ErrLegacyPassUnbound
	}
	if len(r.Levels) == 0 || p.XP >= r.Levels[len(r.Levels)-1].XP {
		return 0, ErrBlitzMissionClaim
	}
	assignments, err := p.BlitzAssignedMissions(when)
	if err != nil {
		return 0, err
	}
	for _, a := range assignments {
		if a.ID != id || weekly != a.BlitzWeeklyMission() {
			continue
		}
		for _, m := range r.Missions {
			if m.Group != a.Group || m.ID != id || m.Target == 0 || m.XP == 0 {
				continue
			}
			k := fmt.Sprintf("%s/%s/%d", a.Group, a.Period, id)
			current := p.Missions[k]
			if current.Count != m.Target || current.Awarded {
				return 0, ErrBlitzMissionClaim
			}
			if p.Week != when.Week {
				p.Week, p.WeeklyXP = when.Week, 0
			}
			gain := p.awardMissionXP(r, m.XP, &current)
			if !current.Awarded {
				return 0, ErrBlitzMissionClaim
			}
			p.Missions[k] = current
			return gain, nil
		}
	}
	return 0, ErrBlitzMissionClaim
}

// BlitzRoster selects the current roster once per account and period. Taking
// up to the native reader's 3 daily and 5 weekly slots is a candidate choice;
// the original random/alternate mission policy is not inferred by this code.
func (p *LegacyPassProgress) BlitzRoster(r catalog.LegacyPassRules, account, role int64, period LegacyPassPeriod) ([]LegacyPassAssignment, error) {
	if r.Event != 802 || !p.owns(r, role) || account <= 0 {
		return nil, ErrLegacyPassUnbound
	}
	if period.Day == "" || period.Week == "" || period.Season == "" || p.Week > period.Week || p.RosterDay > period.Day {
		return nil, fmt.Errorf("invalid or stale Blitz roster period")
	}
	if p.Assignments == nil {
		p.Assignments = map[string][]uint32{}
	}
	var out []LegacyPassAssignment
	for _, entry := range []struct {
		group, window string
		count         int
	}{
		{blitzDaily, period.Day, 3}, {blitzAttendance, period.Week, 1}, {blitzWeekly, period.Week, 4},
	} {
		key := entry.group + "/" + entry.window
		pool := map[uint32][32]byte{}
		var ids []uint32
		for _, m := range r.Missions {
			if m.Group != entry.group {
				continue
			}
			if _, duplicate := pool[m.ID]; m.ID == 0 || duplicate {
				return nil, fmt.Errorf("invalid Blitz mission roster %s", entry.group)
			}
			ids = append(ids, m.ID)
			pool[m.ID] = sha256.Sum256([]byte(fmt.Sprintf("%d/%s/%s/%d", account, period.Season, key, m.ID)))
		}
		if len(ids) < entry.count {
			return nil, fmt.Errorf("incomplete Blitz mission pool %s", entry.group)
		}
		assigned, ok := p.Assignments[key]
		if !ok {
			slices.SortFunc(ids, func(a, b uint32) int {
				x, y := pool[a], pool[b]
				if c := bytes.Compare(x[:], y[:]); c != 0 {
					return c
				}
				if a < b {
					return -1
				}
				return 1
			})
			assigned = ids[:entry.count]
			p.Assignments[key] = assigned
		}
		if len(assigned) != entry.count {
			return nil, fmt.Errorf("invalid persisted Blitz roster %s", entry.group)
		}
		for _, id := range assigned {
			if _, ok := pool[id]; !ok {
				return nil, fmt.Errorf("persisted Blitz roster references unknown mission %d", id)
			}
			out = append(out, LegacyPassAssignment{Group: entry.group, ID: id, Period: entry.window})
		}
	}
	for _, m := range r.Missions {
		if m.Group == catalog.NewCharacterPassSeasonGroup {
			out = append(out, LegacyPassAssignment{Group: m.Group, ID: m.ID, Period: period.Season})
		}
	}
	p.RosterDay = period.Day
	return out, nil
}

// CreditBlitzLogin is called at most once per day by a server receipt.
// Unlike a client timer, reconnecting doesn't add additional attendance.
func (p *LegacyPassProgress) CreditBlitzLogin(r catalog.LegacyPassRules, role int64, period LegacyPassPeriod, roster []LegacyPassAssignment) error {
	for _, a := range roster {
		if a.Group == blitzAttendance && a.ID == 1 && a.Period == period.Week {
			for _, m := range r.Missions {
				if m.Group == a.Group && m.ID == a.ID && m.Kind == "Attendance" {
					_, err := p.CreditMission(r, role, a.Group, a.ID, a.Period, period.Week, 1)
					return err
				}
			}
		}
	}
	return fmt.Errorf("missing Blitz weekly attendance mission")
}
