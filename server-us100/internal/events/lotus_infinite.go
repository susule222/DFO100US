package events

import (
	"fmt"
	"time"

	"dfolan/internal/catalog"
)

const LotusInfiniteQuestions = 50

// LotusInfiniteState is the isolated candidate's rule engine. It does not
// produce or accept native leaderboard packets, grant prizes, or affect the
// normal-mode state. In particular, the native final animation needs its own
// boundary verification before this engine is advertised to the client.
type LotusInfiniteState struct {
	Day          string
	Used, Proper uint16
	Active       LotusAttempt
	Score        uint8
	Answers      [LotusInfiniteQuestions]byte
	Best         LotusInfiniteBest
	AttemptID    uint64 // monotonically increasing within the account/season
	LastResult   LotusInfiniteResult
	Closed       LotusInfiniteClosedAttempt
}

type LotusInfiniteBest struct {
	Score       uint8
	CharacterID int64
	AchievedMS  int64
}

// LotusInfiniteClosedAttempt binds a repeat of the client's terminal/leave
// message to the owner of the just-closed run. It is not a score or a wire
// field and becomes obsolete as soon as another attempt starts.
type LotusInfiniteClosedAttempt struct {
	AttemptID uint64
	Actor     int64
	Owner     string
}

type LotusInfiniteOutcome string

const (
	LotusInfinitePerfect LotusInfiniteOutcome = "perfect"
	LotusInfiniteWrong   LotusInfiniteOutcome = "wrong"
	LotusInfiniteTimeout LotusInfiniteOutcome = "timeout"
)

// LotusInfiniteResult is the latest settled attempt, not a native packet.
// It stays distinct from the season record, including when a run ties the
// existing record or scores zero. Leaving is not a settlement.
type LotusInfiniteResult struct {
	AttemptID   uint64
	CharacterID int64
	Outcome     LotusInfiniteOutcome
	Score       uint8
	FinishedMS  int64
	NewBest     bool
}

func ValidLotusInfiniteMode(m catalog.LegacyLotusMode) bool {
	return m == (catalog.LegacyLotusMode{Daily: 10, Proper: 2, Max: 50, Characters: 2, Questions: LotusInfiniteQuestions, NPCMax: 100, MoveMS: 807, ChoiceMS: 10010})
}

func (s *LotusInfiniteState) MoveDay(day string) {
	if day > s.Day {
		s.Day, s.Used, s.Proper = day, 0, 0
		// Quota resets, but an already admitted attempt may finish.
	}
}

func (s LotusInfiniteState) Remaining(m catalog.LegacyLotusMode) uint16 {
	if !ValidLotusInfiniteMode(m) {
		return 0
	}
	limit := min(m.Max, m.Daily+uint32(s.Proper)/m.Proper)
	return uint16(limit - min(limit, uint32(s.Used)))
}

func (s *LotusInfiniteState) CreditProper(m catalog.LegacyLotusMode) bool {
	if !ValidLotusInfiniteMode(m) || uint32(s.Proper) >= (m.Max-m.Daily)*m.Proper {
		return false
	}
	s.Proper++
	return true
}

func (s *LotusInfiniteState) Begin(m catalog.LegacyLotusMode, actor int64, owner string, now time.Time, bits [LotusInfiniteQuestions]byte) error {
	if actor <= 0 || len(owner) != 32 || s.Day == "" || s.Remaining(m) == 0 || s.AttemptID == ^uint64(0) ||
		(s.Active.Actor != 0 && now.UnixMilli() < s.Active.ExpiryMS) {
		return fmt.Errorf("Lotus infinite attempt is unavailable")
	}
	s.Expire(now)
	s.AttemptID++
	s.Closed = LotusInfiniteClosedAttempt{}
	for i, b := range bits {
		s.Answers[i] = b & 1
	}
	s.Used++
	s.Active = lotusAttempt(actor, owner, now, m)
	s.Score = 0
	return nil
}

func (s *LotusInfiniteState) Choose(m catalog.LegacyLotusMode, actor int64, owner string, now time.Time, side uint32) (correct, ended bool, err error) {
	if !ValidLotusInfiniteMode(m) || side > 1 || !s.owns(actor, owner) || s.Score >= LotusInfiniteQuestions || now.UnixMilli() < s.Active.NextMS {
		return false, false, fmt.Errorf("Lotus infinite choice has no matching active round")
	}
	if s.Expire(now) {
		return false, true, nil
	}
	if uint32(s.Answers[s.Score]) != side {
		s.settle(LotusInfiniteWrong, now.UnixMilli())
		return false, true, nil
	}
	s.Score++
	if s.Score == LotusInfiniteQuestions {
		s.settle(LotusInfinitePerfect, now.UnixMilli())
		return true, true, nil
	}
	s.Active = lotusAttempt(actor, owner, now, m)
	return true, false, nil
}

func (s *LotusInfiniteState) Leave(actor int64, owner string) {
	if s.owns(actor, owner) {
		s.clearAttempt() // abandoned attempt does not make a leaderboard entry
	}
}

// Expire uses the stored cutoff as the finishing time so ties are not
// reordered by reconnect latency. No reply from the old client is required.
func (s *LotusInfiniteState) Expire(now time.Time) bool {
	if s.Active.Actor <= 0 || s.Active.ExpiryMS <= 0 || now.UnixMilli() < s.Active.ExpiryMS {
		return false
	}
	s.settle(LotusInfiniteTimeout, s.Active.ExpiryMS)
	return true
}

func (s LotusInfiniteState) owns(actor int64, owner string) bool {
	return actor > 0 && owner != "" && s.Active.Actor == actor && s.Active.Owner == owner
}

func (s *LotusInfiniteState) settle(outcome LotusInfiniteOutcome, finishedMS int64) {
	// Old candidate rows have no attempt ID. Reserve the first one on the
	// first settlement of a pre-existing active attempt.
	if s.AttemptID == 0 {
		s.AttemptID = 1
	}
	newBest := s.Score > s.Best.Score
	s.LastResult = LotusInfiniteResult{
		AttemptID: s.AttemptID, CharacterID: s.Active.Actor, Outcome: outcome,
		Score: s.Score, FinishedMS: finishedMS, NewBest: newBest,
	}
	if newBest {
		s.Best = LotusInfiniteBest{s.Score, s.Active.Actor, finishedMS}
	}
	s.clearAttempt()
}

func (s *LotusInfiniteState) clearAttempt() {
	if s.AttemptID != 0 {
		s.Closed = LotusInfiniteClosedAttempt{s.AttemptID, s.Active.Actor, s.Active.Owner}
	}
	s.Active, s.Score, s.Answers = LotusAttempt{}, 0, [LotusInfiniteQuestions]byte{}
}
