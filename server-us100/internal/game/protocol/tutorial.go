package protocol

import (
	"encoding/binary"
	"fmt"
)

type TutorialChange struct {
	Index     byte
	Completed bool
}

// CMD143 sender 146cc7275..72b2 writes u8 operation(0), u32 index,
// u8 completed, followed by slot3 padding. This records UI guide progress,
// not a dungeon-clear result or a reward claim.
func DecodeTutorialChange(p []byte) (TutorialChange, error) {
	var out TutorialChange
	if len(p) < 6 || p[0] != 0 || p[5] > 1 {
		return out, fmt.Errorf("unsupported tutorial change")
	}
	index := binary.LittleEndian.Uint32(p[1:])
	if index >= 101 {
		return out, fmt.Errorf("tutorial index outside native array")
	}
	if e := padding(p[6:], 16); e != nil {
		return out, e
	}
	out.Index = byte(index)
	out.Completed = p[5] == 1
	return out, nil
}

// Native success handler 146cc6e80 reads an optional reward count. This
// presentation-only acknowledgement has zero rewards; no tutorial completion
// or dungeon rewards are invented by persisting a watched guide.
func TutorialChangeSaved() []byte { return []byte{1, 0} }

const (
	// CmdGuideFlagUpdate (0x590, senders 0x141c37250 [kind=0] and 0x14197553e
	// [kind=1]) reports that the character has viewed a guide or in-dungeon
	// skill tutorial banner (e.g. kind=1, index=89/0x59 for Ghostblade buff
	// guide). ACK 1424 (0x141c1f314) binds no-op handler 0x1400fd0e0 after the
	// universal ACK u8 status byte.
	CmdGuideFlagUpdate uint16 = 1424

	// NotiGuideFlags (0x552, registered at 0x141c1f2f8 -> 0x141c202a0 ->
	// 0x141c2ac50) pushes a fixed 0x160-byte (352-byte) guide state snapshot on
	// character entry. Offset +0x08 holds a u64 bitmask for kind=0 guide IDs
	// [0, 57) and offset +0x120..+0x15F holds a 64-byte LSB-first bitset
	// unpacked by 0x1419751d0 -> 0x145206be0 into g_seenSkillGuide[512] at
	// 0x14974ba90 (checked by 0x141975022 before showing skill guide banners).
	NotiGuideFlags uint16 = 1362

	GuidePayloadBytes  = 0x160 // 352 bytes read via PacketBuf::get_bytes
	GuideBitmaskOffset = 0x08  // u64 bitmask for kind=0 guide flags [0, 57)
	GuideMaxKind0ID    = 0x39  // 57 (loop upper bound at 0x141c2afea)
	SkillGuideOffset   = 0x120 // 64-byte LSB-first bitset for kind=1 flags [0, 512)
	SkillGuideBytes    = 0x40  // 64 bytes
	SkillGuideMaxID    = 0x200 // 512 (bounds check at 0x141975536)
)

type GuideFlagUpdate struct {
	Kind  byte
	Index uint32
}

// DecodeGuideFlagUpdate decodes CMD 1424 (0x590): u8 kind (0 or 1), u32 index,
// followed by cipher block padding (8-byte slot 10 alignment).
func DecodeGuideFlagUpdate(p []byte) (GuideFlagUpdate, error) {
	var out GuideFlagUpdate
	if len(p) < 5 {
		return out, fmt.Errorf("short guide flag update")
	}
	kind := p[0]
	idx := binary.LittleEndian.Uint32(p[1:5])
	switch kind {
	case 0:
		if idx >= GuideMaxKind0ID {
			return out, fmt.Errorf("guide flag index %d out of range [0,%d)", idx, GuideMaxKind0ID)
		}
	case 1:
		if idx >= SkillGuideMaxID {
			return out, fmt.Errorf("skill guide index %d out of range [0,%d)", idx, SkillGuideMaxID)
		}
	default:
		return out, fmt.Errorf("unsupported guide flag kind %d", kind)
	}
	if e := padding(p[5:], 8); e != nil {
		return out, e
	}
	out.Kind = kind
	out.Index = idx
	return out, nil
}

// GuideFlagUpdateAck encodes ACK 1424 (0x590): universal success byte 1.
func GuideFlagUpdateAck() []byte { return []byte{1} }

// GuideFlagsPayload encodes NOTI 1362 (0x552): 0x160-byte (352-byte) guide
// snapshot with kind=0 u64 bitmask at +0x08 and kind=1 64-byte LSB-first
// skill-guide bitset at +0x120..+0x15F.
func GuideFlagsPayload(kind0Mask uint64, skillGuideMask []byte) []byte {
	p := make([]byte, GuidePayloadBytes)
	binary.LittleEndian.PutUint64(p[GuideBitmaskOffset:GuideBitmaskOffset+8], kind0Mask)
	if len(skillGuideMask) > 0 {
		n := len(skillGuideMask)
		if n > SkillGuideBytes {
			n = SkillGuideBytes
		}
		copy(p[SkillGuideOffset:SkillGuideOffset+n], skillGuideMask[:n])
	}
	return p
}
