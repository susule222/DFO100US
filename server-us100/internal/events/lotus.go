package events

import (
	"fmt"
	"time"

	"dfolan/internal/catalog"
)

const LotusNormalRounds = 6

// LotusNormalState belongs to an account/season. A live round additionally
// belongs to the character and connection that started it. The candidate's
// attempts and answer generation are local server rules, not retail captures.
type LotusNormalState struct {
	Day          string
	Used, Proper uint16
	Tokens       uint32 // native account inventory, not a character material slot
	Passed       uint8
	Known        [LotusNormalRounds]uint8 // bit per side already selected
	Answer       [LotusNormalRounds]uint8 // server-only, never sent directly
	Seeded       bool
	Active       LotusAttempt
	AwardTo      [LotusNormalRounds]int64
	Awarded      uint8 // delivery bits; eligibility is recorded before delivery
	BoxOpened    bool
}

type LotusAttempt struct {
	Actor            int64
	Owner            string
	NextMS, ExpiryMS int64
}

func (s *LotusNormalState) MoveDay(day string) {
	if day > s.Day {
		s.Day, s.Used, s.Proper, s.Active = day, 0, 0, LotusAttempt{}
	}
}

func (s LotusNormalState) Remaining(m catalog.LegacyLotusMode) uint16 {
	if m.Proper == 0 || m.Max > 65535 || s.Passed >= LotusNormalRounds {
		return 0
	}
	limit := min(m.Max, m.Daily+uint32(s.Proper)/m.Proper)
	return uint16(limit - min(limit, uint32(s.Used)))
}

func (s *LotusNormalState) CreditProper(m catalog.LegacyLotusMode) bool {
	if m.Proper == 0 || m.Max <= m.Daily || m.Max > 65535 || s.Passed >= LotusNormalRounds ||
		uint32(s.Proper) >= (m.Max-m.Daily)*m.Proper || s.Proper == 65535 {
		return false
	}
	s.Proper++
	return true
}

// VisibleNormal sends only sides known from actual submitted choices. On a
// failed round the candidate reveals the other side on the next attempt; no
// untouched future answer is exposed. The two flag bytes are native UI fields.
func (s LotusNormalState) VisibleNormal() (sides [6]byte, marks [6][2]bool) {
	for i, mask := range s.Known {
		if mask == 0 {
			continue
		}
		sides[i] = s.Answer[i]
		marks[i] = [2]bool{mask&1 != 0, mask&2 != 0}
	}
	return
}

func lotusAttempt(actor int64, owner string, now time.Time, m catalog.LegacyLotusMode) LotusAttempt {
	stamp := now.UnixMilli()
	// The client performs the original 807ms movement and 10010ms choice
	// interval, plus scene transitions. Allow animation/network grace without
	// treating the client's clock as a source of progress.
	return LotusAttempt{actor, owner, stamp + int64(m.MoveMS), stamp + int64(m.MoveMS) + int64(m.ChoiceMS) + 10_000}
}

func (s *LotusNormalState) Begin(m catalog.LegacyLotusMode, actor int64, owner string, now time.Time, answer [6]byte) error {
	if actor <= 0 || len(owner) != 32 || s.Day == "" || s.Passed >= LotusNormalRounds ||
		m.Questions != LotusNormalRounds || m.Characters != 2 || s.Remaining(m) == 0 || m.MoveMS == 0 || m.ChoiceMS == 0 {
		return fmt.Errorf("Lotus normal attempt is unavailable")
	}
	if s.Active.Actor != 0 && now.UnixMilli() < s.Active.ExpiryMS {
		return fmt.Errorf("Lotus round is already active")
	}
	if !s.Seeded {
		for i, bit := range answer {
			s.Answer[i] = bit & 1
		}
		s.Seeded = true
	}
	s.Used++
	s.Active = lotusAttempt(actor, owner, now, m)
	return nil
}

func (s *LotusNormalState) Choose(m catalog.LegacyLotusMode, actor int64, owner string, now time.Time, side uint32) (bool, error) {
	if side > 1 || s.Passed >= LotusNormalRounds || !s.Seeded || !s.owns(actor, owner) || now.UnixMilli() < s.Active.NextMS {
		return false, fmt.Errorf("Lotus choice has no matching active round")
	}
	idx := s.Passed
	if now.UnixMilli() >= s.Active.ExpiryMS {
		s.Active = LotusAttempt{}
		return false, nil // native failure animation, no answer mark or award
	}
	s.Known[idx] |= 1 << side
	if uint32(s.Answer[idx]) != side {
		s.Active = LotusAttempt{}
		return false, nil
	}
	if idx < LotusNormalRounds-1 {
		// The first five rewards are one account material each. The source
		// item has [stack in account inventory] 1, so credit it here.
		s.Tokens++
		s.Awarded |= 1 << idx
	} else {
		s.AwardTo[idx] = actor
	}
	s.Passed++
	if s.Passed == LotusNormalRounds {
		s.Active = LotusAttempt{}
	} else {
		s.Active = lotusAttempt(actor, owner, now, m)
	}
	return true, nil
}

func (s *LotusNormalState) Leave(actor int64, owner string) {
	if s.owns(actor, owner) {
		s.Active = LotusAttempt{}
	}
}

func (s LotusNormalState) owns(actor int64, owner string) bool {
	return actor > 0 && owner != "" && s.Active.Actor == actor && s.Active.Owner == owner
}

func (s LotusNormalState) Pending(actor int64) (int, bool) {
	for i, id := range s.AwardTo {
		if id != 0 && id == actor && i < int(s.Passed) && s.Awarded&(1<<i) == 0 {
			return i, true
		}
	}
	return 0, false
}
