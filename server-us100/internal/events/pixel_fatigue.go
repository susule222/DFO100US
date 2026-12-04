package events

import (
	"fmt"
	"math"
	"time"

	"dfolan/internal/catalog"
)

// PixelFatigue is activity state, not DNF character fatigue. The candidate
// caps recovery at the source daily baseline; native overflow is not known.
type PixelFatigue struct {
	Day      string
	Left     uint16
	TotalEXP uint64 // activity-only; never writes ordinary character EXP
}

const PixelFatiguePotionRecovery uint16 = 156

func ValidPixelFatigueRules(r catalog.LegacyPixelRules) bool {
	return r.DailyRecovery == uint32(PixelFatiguePotionRecovery) && r.Fatigue == [3]uint32{3, 0, 0}
}

func (s *PixelFatigue) MoveDay(r catalog.LegacyPixelRules, day string) error {
	if _, err := time.Parse(time.DateOnly, day); err != nil || day < s.Day ||
		!ValidPixelFatigueRules(r) || s.Left > uint16(r.DailyRecovery) {
		return fmt.Errorf("invalid Pixel Warrior fatigue period or rules")
	}
	if day > s.Day {
		s.Day, s.Left = day, uint16(r.DailyRecovery)
	}
	return nil
}

func (s *PixelFatigue) CreditPotion(r catalog.LegacyPixelRules, recovery uint16) error {
	if s.Day == "" || !ValidPixelFatigueRules(r) || recovery != PixelFatiguePotionRecovery ||
		s.Left >= uint16(r.DailyRecovery) {
		return fmt.Errorf("Pixel Warrior fatigue recovery is unavailable")
	}
	s.Left = uint16(min(r.DailyRecovery, uint32(s.Left)+uint32(recovery)))
	return nil
}

// SpendKill takes no client-provided cost or count. The persisted caller
// must supply a server-validated gameplay receipt for an actual kill.
func (s *PixelFatigue) SpendKill(r catalog.LegacyPixelRules) error {
	if s.Day == "" || !ValidPixelFatigueRules(r) || uint32(s.Left) > r.DailyRecovery ||
		uint32(s.Left) < r.Fatigue[0] {
		return fmt.Errorf("Pixel Warrior fatigue is insufficient")
	}
	s.Left -= uint16(r.Fatigue[0])
	return nil
}

// PixelLevelProgress turns the isolated cumulative settlement counter into
// a level plus its within-level numerator. The original UI looks up the
// EXP denominator by current level, not by account or ordinary role level.
// At the last authored level, clamp the rendering copy without rewriting
// TotalEXP or inventing level 301.
func (s PixelFatigue) LevelProgress(r catalog.LegacyPixelRules) (level uint16, xp uint32, err error) {
	if len(r.LevelXP) != 300 {
		return 0, 0, fmt.Errorf("invalid Pixel Warrior level table")
	}
	for i, cost := range r.LevelXP {
		if cost == 0 || cost > math.MaxInt32 || i > 0 && cost <= r.LevelXP[i-1] {
			return 0, 0, fmt.Errorf("invalid Pixel Warrior EXP at level %d", i+1)
		}
	}
	total := s.TotalEXP
	for i, cost := range r.LevelXP[:len(r.LevelXP)-1] {
		if total < uint64(cost) {
			return uint16(i + 1), uint32(total), nil
		}
		total -= uint64(cost)
	}
	return uint16(len(r.LevelXP)), uint32(min(total, uint64(r.LevelXP[len(r.LevelXP)-1]))), nil
}
