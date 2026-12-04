package events

import (
	"fmt"
	"math"

	"dfolan/internal/catalog"
)

// PixelNativeStrike models the V224 arithmetic at 0x140462010, after a
// trusted scene has found a hit. Rolls are outputs of a local 15-bit RNG,
// not request arguments. Isolate each float32 operation as the client does.
func PixelNativeStrike(attacker, defender catalog.PixelCombatStats, scale float32, critRoll, spreadRoll uint16) (damage uint32, critical bool, err error) {
	if attacker.Attack > 1<<24 || defender.Defense > 1<<24 || attacker.Critical > 10000 ||
		math.Float32bits(scale) != 0x3e19999a || critRoll > 32767 || spreadRoll > 32767 {
		return 0, false, fmt.Errorf("invalid source Pixel hit operands")
	}
	critical = uint32(critRoll%10001) <= attacker.Critical
	angle := float32(float32(spreadRoll%10001) * math.Float32frombits(0x39a4b5bd))
	variation := float32(float32(math.Sin(float64(angle))) * scale)
	factor := float32(1 + variation)
	if critical {
		factor = float32(factor * 1.5)
	}
	v := float32(float32(int32(attacker.Attack)-int32(defender.Defense)) * factor)
	return uint32(max(v, 1)), critical, nil
}
