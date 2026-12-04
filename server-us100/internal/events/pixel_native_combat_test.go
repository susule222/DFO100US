package events

import (
	"testing"

	"dfolan/internal/catalog"
)

func TestPixelNativeStrikeUsesV224ScalarArithmetic(t *testing.T) {
	player := catalog.PixelCombatStats{Attack: 170, Defense: 50, MaxHP: 1000, Critical: 300}
	goblin := catalog.PixelCombatStats{Attack: 124, Defense: 50, MaxHP: 1040, Critical: 500}
	for _, row := range []struct {
		name         string
		crit, spread uint16
		want         uint32
		critical     bool
	}{
		{"ordinary", 301, 0, 120, false},
		{"critical_inclusive", 300, 0, 180, true},
		{"sine_variance_peak", 301, 5000, 138, false},
		// Single-precision factor rounds below 1.725; CVTTSS2SI truncates.
		{"both_rolls_are_modulo_10001", 10301, 15001, 206, true},
		{"sine_returns_to_baseline", 301, 10000, 120, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			hit, critical, err := PixelNativeStrike(player, goblin, 0.15, row.crit, row.spread)
			if err != nil || hit != row.want || critical != row.critical {
				t.Fatalf("got damage=%d critical=%t err=%v", hit, critical, err)
			}
		})
	}
	player.Attack = 20
	if hit, _, err := PixelNativeStrike(player, goblin, 0.15, 300, 5000); err != nil || hit != 1 {
		t.Fatalf("below-defense floor drifted: %d %v", hit, err)
	}
	if _, _, err := PixelNativeStrike(player, goblin, 0.15, 32768, 5000); err == nil {
		t.Fatal("accepted a value outside the native RNG width")
	}
}
