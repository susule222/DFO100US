package catalog

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// PixelCombatStats follows the four adjacent actor operands beginning at
// +0xB44. The strike calculator reads attack, defense and critical directly;
// the death handler uses the third operand as the HP ceiling.
type PixelCombatStats struct {
	Attack, Defense, MaxHP, Critical uint32
}

// Prove that the configured event includes the three original revive
// intervals. The isolated starter keeps the longest (90s) as a fail-closed
// restart bound, not an assertion about native class/tier selection or UI.
func ParsePixelStarterKOHold(event ScriptRecord) (time.Duration, error) {
	p, err := miniGameNums(event.Cells, "character revive time", 6)
	if err != nil || event.Path != pixelEVT+"legendofbitsevent.evt" ||
		event.SHA256 != "7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6" ||
		!slices.Equal(p, []uint32{0, 90000, 1, 60000, 2, 30000}) {
		return 0, fmt.Errorf("unverified Pixel revive-time source")
	}
	return time.Duration(p[1]) * time.Millisecond, nil
}

type PixelStarterCombat struct {
	stats     PixelCombatStats
	variance  float32
	playerBox [2]uint32
}

func (c PixelStarterCombat) Parameters() (PixelCombatStats, float32, [2]uint32, bool) {
	return c.stats, c.variance, c.playerBox, c.stats == (PixelCombatStats{170, 50, 1000, 300}) &&
		math.Float32bits(c.variance) == 0x3e19999a && c.playerBox == [2]uint32{90, 90}
}

// ParsePixelStarterCombat binds only the male default actor's level-1,
// untrained stats, with the stock club and no other equipment.
func ParsePixelStarterCombat(env, actor, weapon ScriptRecord) (PixelStarterCombat, error) {
	if env.Path != pixelEVT+"environment.evt" || env.SHA256 != "a23c91c2b9298d34ea98d0b58232e8878f1aa709ee8f389228c1665d99c6db95" ||
		actor.Path != pixelEVT+"character/male_01.evt" || actor.SHA256 != "6354312567e1c6b87e245805bdef786b5df5d0f46d543be3910a12ab78fa3c57" ||
		weapon.Path != pixelEVT+"item/equipment/weapon_01.evt" || weapon.SHA256 != "0f0b7c53734809720fb349469213510b11a68ef96f69c615109896a29e6e8723" {
		return PixelStarterCombat{}, fmt.Errorf("unverified starter combat sources")
	}
	grades, err := miniGameBlocks(actor.Cells, "grade")
	if err != nil || len(grades) == 0 || len(grades[0]) == 0 || grades[0][0].Type != 0 || grades[0][0].Value != 0 {
		return PixelStarterCombat{}, fmt.Errorf("missing default Pixel actor grade")
	}
	base, err := miniGameNums(grades[0], "status", 4)
	box, boxErr := miniGameNums(grades[0], "attack range", 2)
	stat, statErr := miniGameBlocks(weapon.Cells, "stat")
	if err != nil || !slices.Equal(base, []uint32{100, 50, 1000, 300}) || boxErr != nil ||
		!slices.Equal(box, []uint32{90, 90}) || statErr != nil || len(stat) != 1 || len(stat[0]) != 2 {
		return PixelStarterCombat{}, fmt.Errorf("unexpected Pixel starter combat grade or item stats")
	}
	attack, attackErr := miniGameNum(stat[0], "atk")
	scale, scaleErr := miniGameCells(env.Cells, "damage distribution scale", 1)
	if attackErr != nil || attack != 70 || scaleErr != nil || scale[0].Type != 2 || uint32(scale[0].Value) != 0x3e19999a {
		return PixelStarterCombat{}, fmt.Errorf("unverified Pixel starter attack or variance")
	}
	return PixelStarterCombat{
		stats: PixelCombatStats{base[0] + attack, base[1], base[2], base[3]}, variance: math.Float32frombits(uint32(scale[0].Value)),
		playerBox: [2]uint32{box[0], box[1]},
	}, nil
}
