package events

import (
	"fmt"
	"time"

	"dfolan/internal/catalog"
)

// PixelMedicine is the isolated battle-vitals slice, not normal character
// HP, inventory, or fatigue. Tier is the server's verified building tier;
// no CMD681 request carries that value.
type PixelMedicine struct {
	Tier          uint8
	HP, MaxHP     uint32
	Stock         uint16
	NextRefillMS  int64
	LastChangedMS int64
}

func StartPixelMedicine(r catalog.PixelMedicineRules, tier uint8, hp, maxHP uint32, stock uint16,
	now time.Time,
) (PixelMedicine, error) {
	if !r.MatchesStock() || tier >= uint8(len(r.Capacity)) || maxHP == 0 || hp > maxHP ||
		stock > r.Capacity[tier] || now.UnixMilli() <= 0 {
		return PixelMedicine{}, fmt.Errorf("invalid Pixel battle medicine seed")
	}
	return PixelMedicine{
		Tier: tier, HP: hp, MaxHP: maxHP, Stock: stock,
		NextRefillMS:  now.Add(time.Duration(r.RefillSeconds) * time.Second).UnixMilli(),
		LastChangedMS: now.UnixMilli(),
	}, nil
}

// ApplyPotion consumes one isolated operation. Refill is one bottle at the
// threshold, not unbounded offline catch-up; that timing policy remains a
// candidate choice. Use must come from an alive, injured battle actor.
func (s *PixelMedicine) ApplyPotion(r catalog.PixelMedicineRules, refill bool, localItem uint16, now time.Time) error {
	if !r.MatchesStock() || int(s.Tier) >= len(r.Capacity) || s.MaxHP == 0 || s.HP > s.MaxHP ||
		s.Stock > r.Capacity[s.Tier] || s.NextRefillMS <= 0 || s.LastChangedMS <= 0 || now.UnixMilli() < s.LastChangedMS {
		return fmt.Errorf("invalid Pixel medicine state or clock")
	}
	if refill {
		if localItem != 0 || s.Stock == r.Capacity[s.Tier] || now.UnixMilli() < s.NextRefillMS {
			return fmt.Errorf("Pixel potion refill is not ready")
		}
		s.Stock++
		s.NextRefillMS = now.Add(time.Duration(r.RefillSeconds) * time.Second).UnixMilli()
	} else {
		if localItem != r.LocalItem || s.Stock == 0 || s.HP == 0 || s.HP == s.MaxHP {
			return fmt.Errorf("Pixel potion cannot be used on this actor or item")
		}
		s.Stock--
		s.HP += min(r.Heal[s.Tier], s.MaxHP-s.HP)
	}
	s.LastChangedMS = now.UnixMilli()
	return nil
}
