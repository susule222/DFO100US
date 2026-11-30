package protocol

import (
	"encoding/binary"
	"fmt"
)

// Binary-verified US100 (v2.24.0.124) Class Advancement & Skill Reset command IDs.
const (
	CmdSkillInit              uint16 = 483  // 0x1e3 (0x1437f9169 / ACK 0x1437dd780): ENUM_CMDPACKET_SKILL_INIT
	CmdUseRightChangeGrowType uint16 = 494  // 0x1ee (0x142267520 / ACK 0x14225c010): ENUM_CMDPACKET_USE_RIGHT_OF_CHANGE_GROW_TYPE
	CmdReGrowupChange         uint16 = 777  // 0x309 (0x14226918f / ACK 0x14225bc20): ENUM_CMDPACKET_RE_GROWUP_CHANGE
	CmdChangeGrowType         uint16 = 1880 // 0x758 (0x14226925b / ACK 0x143488860): ENUM_CMDPACKET_CHANGE_GROW_TYPE
)

// DecodeSkillInit decodes CMD 483 (0x1e3): u8 tree, optional u8 mode.
func DecodeSkillInit(p []byte) (tree byte, mode byte, err error) {
	if len(p) < 1 || len(p) > 2 {
		return 0, 0, fmt.Errorf("invalid CMD 483 payload length %d", len(p))
	}
	tree = p[0]
	if len(p) >= 2 {
		mode = p[1]
	}
	return tree, mode, nil
}

// SkillInitSuccess encodes ACK 483 (0x1437dd780): u8 tree, u8 silentFlag (0 shows SP reset toast).
func SkillInitSuccess(tree byte) []byte {
	return []byte{tree, 0}
}

// DecodeChangeGrowType decodes CMD 1880 (0x758). The native sender writes 14
// bytes with targetAdv at offset 13. The gateway receives them zero-padded to
// 16 by AES; direct callers may pass the unpadded struct or just the branch.
func DecodeChangeGrowType(p []byte) (byte, error) {
	switch len(p) {
	case 16:
		if err := padding(p[14:], 16); err != nil {
			return 0, fmt.Errorf("invalid CMD 1880 tail: %w", err)
		}
		return p[13], nil
	case 14:
		return p[13], nil
	case 1:
		return p[0], nil
	default:
		return 0, fmt.Errorf("invalid CMD 1880 payload length %d", len(p))
	}
}

// ChangeGrowTypeSuccess encodes ACK 1880. The CMD dispatcher reads the leading
// success byte before calling 0x143488860, which needs no additional fields.
func ChangeGrowTypeSuccess() []byte {
	return []byte{1}
}

// DecodeReGrowupChange decodes CMD 777 (0x309): 15-byte struct with targetAdv at 13, flag at 14 (or 2-byte raw).
func DecodeReGrowupChange(p []byte) (targetAdv byte, flag byte, err error) {
	switch len(p) {
	case 15:
		return p[13], p[14], nil
	case 2:
		return p[0], p[1], nil
	default:
		return 0, 0, fmt.Errorf("invalid CMD 777 payload length %d", len(p))
	}
}

// ReGrowupChangeSuccess encodes ACK 777 (0x14225bc20): u32 errorCode (0=ok) + u8 targetAdv.
func ReGrowupChangeSuccess(targetAdv byte) []byte {
	out := make([]byte, 5)
	binary.LittleEndian.PutUint32(out[0:4], 0)
	out[4] = targetAdv
	return out
}

// DecodeUseRightChangeGrowType decodes CMD 494 (0x1ee): u16 slot, u8 targetAdv, optional trailing byte.
func DecodeUseRightChangeGrowType(p []byte) (slot uint16, targetAdv byte, err error) {
	if len(p) < 3 || len(p) > 4 {
		return 0, 0, fmt.Errorf("invalid CMD 494 payload length %d", len(p))
	}
	return binary.LittleEndian.Uint16(p[0:2]), p[2], nil
}

// UseRightChangeGrowTypeSuccess encodes ACK 494 (0x14225c010): empty body on status=1.
func UseRightChangeGrowTypeSuccess() []byte {
	return nil
}
