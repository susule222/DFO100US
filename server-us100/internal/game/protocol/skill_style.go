package protocol

import "fmt"

// CmdSkillTreeSwitch (0x104): CUser::SwitchSkillTree (0x143d3f0a0) sends the
// currently active tree index (0 or 1). ACK 260 (0x14349f940) returns:
//   - success: u8(1), u8(newTree) (0xff -> tree 0)
//   - failure: u8(0), u16(code) (0x13 -> DSTR 0xb40a, 1 -> DSTR 0xb40c)
const CmdSkillTreeSwitch uint16 = 260

const (
	SkillTreeSwitchErrGeneric    uint16 = 1
	SkillTreeSwitchErrNotAllowed uint16 = 0x13
)

func DecodeSkillTreeSwitch(p []byte) (byte, error) {
	if len(p) < 1 {
		return 0, fmt.Errorf("short skill tree switch request")
	}
	if p[0] > 1 {
		return 0, fmt.Errorf("invalid skill tree index %d", p[0])
	}
	for _, b := range p[1:] {
		if b != 0 {
			return 0, fmt.Errorf("nonzero skill tree switch padding")
		}
	}
	return p[0], nil
}

func SkillTreeSwitchSuccess(newTree byte) []byte {
	if newTree > 1 {
		newTree = 0
	}
	return []byte{1, newTree}
}

func SkillTreeSwitchRefusal(code uint16) []byte {
	return add16([]byte{0}, code)
}
