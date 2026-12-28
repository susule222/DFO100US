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

// DecodeSkillInit decodes CMD 483 (0x1e3): u8 tree (0/1), optional u8 mode
// (0=PvE reset, 1=PvE auto-allocate, 2=PvP reset, 3=PvP auto-allocate), and
// optional block-cipher zero padding to 8 or 16 bytes.
func DecodeSkillInit(p []byte) (tree byte, mode byte, err error) {
	switch len(p) {
	case 1, 2, 8, 16:
	default:
		return 0, 0, fmt.Errorf("invalid CMD 483 payload length %d", len(p))
	}
	if len(p) > 2 {
		if err = padding(p[2:], len(p)); err != nil {
			return 0, 0, fmt.Errorf("invalid CMD 483 tail: %w", err)
		}
	}
	tree = p[0]
	if len(p) >= 2 {
		mode = p[1]
	}
	if tree > 1 {
		return 0, 0, fmt.Errorf("invalid CMD 483 tree %d", tree)
	}
	if mode > 3 {
		return 0, 0, fmt.Errorf("invalid CMD 483 mode %d", mode)
	}
	return tree, mode, nil
}

// SkillInitSuccess encodes ACK 483 (0x1437dd780, registered via 0x143a4c5a0):
// u8 status (1=success), u8 tree, u8 autoFlag (0 shows SP reset toast; 1 sets
// g_bTriggerAutoLearn at 0x1497739c4 to run auto-allocation after NOTI 19).
func SkillInitSuccess(tree byte, autoAllocate bool) []byte {
	var autoFlag byte
	if autoAllocate {
		autoFlag = 1
	}
	return []byte{1, tree, autoFlag}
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
