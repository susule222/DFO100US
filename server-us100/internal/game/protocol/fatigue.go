package protocol

import "fmt"

const (
	// CmdFatigueExpress is CMD 554 (0x22a), sent by DFO_unpacked.exe at
	// 0x143610d82/0x143610de0 (town HUD) and 0x143767615 (dungeon select)
	// when toggling FP Express ("启用2倍FP与2倍经验"): u8 enabled (0/1).
	// ACK 554 (0x1435652d0): u8(1) on success, or u8(0) + u16 errorCode on failure.
	CmdFatigueExpress uint16 = 554

	// NotiFatigueExpress is NOTI 476 (0x1dc), handled by DFO_unpacked.exe at
	// 0x143565380: u16 maxLevel, u8 mode (0=off, 1=on, 2=on+vip, 3=hidden),
	// [43]byte config (offset +33 -> [obj+0x3d] allowWithPremium,
	// offset +34 -> [obj+0x3e] allowWithoutPremium).
	NotiFatigueExpress uint16 = 476
)

// NOTI_FATIGUE 36 / US100 0x1434f7020 reads five u16 values (used, limit,
// usedMax, bonus, burn) followed by a trailing u8 flag at 0x1434f721f (11B).
func Fatigue(used, limit, usedMax uint16) ([]byte, error) {
	if limit == 0 || used > limit {
		return nil, fmt.Errorf("invalid fatigue state")
	}
	p := add16(add16(add16(nil, used), limit), usedMax)
	p = add16(add16(p, 0), 0)
	return append(p, 0), nil
}

// DecodeFatigueExpress decodes CMD 554 (0x22a): u8 enabled (0/1) + Blowfish zero pad.
func DecodeFatigueExpress(p []byte) (bool, error) {
	if len(p) != 1 && len(p) != 8 {
		return false, fmt.Errorf("fatigue express requires 1 or 8 bytes, got %d", len(p))
	}
	if p[0] > 1 {
		return false, fmt.Errorf("invalid fatigue express flag %d", p[0])
	}
	for _, b := range p[1:] {
		if b != 0 {
			return false, fmt.Errorf("unexpected fatigue express padding")
		}
	}
	return p[0] == 1, nil
}

// FatigueExpressAck encodes ACK 554 (0x22a, handler 0x1435652d0).
func FatigueExpressAck(ok bool, code uint16) []byte {
	if ok {
		return []byte{1}
	}
	return Refusal(code)
}

// FatigueExpressStatus encodes the 46-byte NOTI 476 (0x1dc, handler 0x143565380)
// FP Express state notification. Sets both [obj+0x3d] (+33) and [obj+0x3e] (+34)
// to 1 so 0x143565560 allows toggling for both Neo Premium and non-Premium players
// when Event 115 (0x73) is active in NOTI 108.
func FatigueExpressStatus(enabled bool, maxLevel uint16) []byte {
	if maxLevel == 0 {
		maxLevel = 100
	}
	var mode byte
	if enabled {
		mode = 1
	}
	p := make([]byte, 0, 46)
	p = add16(p, maxLevel)
	p = append(p, mode)
	var cfg [43]byte
	cfg[33] = 1 // [rbx+0x3d]: allow when Neo Premium Plus is active
	cfg[34] = 1 // [rbx+0x3e]: allow when Neo Premium Plus is inactive
	p = append(p, cfg[:]...)
	return p
}
