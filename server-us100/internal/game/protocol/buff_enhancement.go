package protocol

import (
	"encoding/binary"
	"fmt"
)

// Buff Enhancement (Switching Inventory) wire constants verified against
// DFO_unpacked.exe:
//   - CMD 1421 (0x58d, sender 0x141a01bb0, ACK 0x1419fe280): register/unregister skill or item
//   - CMD 1492 (0x5d4, sender 0x141a01b70, ACK 0x1434b6970): inspect target character buff enhancement
//   - NOTI 1360 (0x550, handler 0x1419fe720): incremental live slot bind/clear sync
//   - NOTI 1361 (0x551, handler 0x1419fef00): full login restore (skillID + slots)
//   - NOTI 1740 (0x6cc, handler 0x1419fe6b0): notice/rental flag byte at manager+0xc80
//   - NOTI 1874 (0x752, handler 0x1419fe6b0): alternate notice/rental flag byte at manager+0xc80
const (
	CmdBuffEnhancementRegister uint16 = 1421 // 0x58d
	CmdBuffEnhancementInspect  uint16 = 1492 // 0x5d4
	NotiBuffEnhancementUpdate  uint16 = 1360 // 0x550
	NotiBuffEnhancementRestore uint16 = 1361 // 0x551
	NotiBuffEnhancementNotice  uint16 = 1740 // 0x6cc
	NotiBuffEnhancementNoticeA uint16 = 1874 // 0x752

	// Sentinels verified at 0x1419fdaff..0x1419fdb0c.
	BuffSwitchSlotNone    byte   = 0x24   // 36: skill-only toggle
	BuffSwitchSpaceNone   byte   = 0x2e   // 46: unregister / empty space
	BuffSwitchInvSlotNone uint16 = 0xffff // unregister / empty slot

	// US100 item record length read by SwitchingInventory deserializer 0x143805f1e.
	buffSwitchItemWireSize = 0xb1 // 177 bytes
)

// BuffEnhancementRegisterReq is the decoded CMD 1421 (0x58d) payload.
type BuffEnhancementRegisterReq struct {
	SkillID    uint16
	SwitchSlot byte
	InvSpace   byte
	InvSlot    uint16
}

// DecodeBuffEnhancementRegister decodes CMD 1421 (0x58d, sender 0x141a01bb0):
// u16 skillID, u8 switchSlot, u8 invSpace, u16 invSlot (6+ bytes, cipher-padded allowed).
func DecodeBuffEnhancementRegister(p []byte) (BuffEnhancementRegisterReq, error) {
	if len(p) < 6 {
		return BuffEnhancementRegisterReq{}, fmt.Errorf("buff enhancement register requires >= 6 bytes, got %d", len(p))
	}
	return BuffEnhancementRegisterReq{
		SkillID:    binary.LittleEndian.Uint16(p[0:2]),
		SwitchSlot: p[2],
		InvSpace:   p[3],
		InvSlot:    binary.LittleEndian.Uint16(p[4:6]),
	}, nil
}

// BuffEnhancementRegisterSuccess encodes ACK 1421 success (0x1419fe2b5).
func BuffEnhancementRegisterSuccess() []byte {
	return []byte{1}
}

// BuffEnhancementRegisterRefused encodes ACK 1421 refusal (0x1419fe2e1..0x1419fe5a6).
func BuffEnhancementRegisterRefused(code uint16) []byte {
	return []byte{0, byte(code), byte(code >> 8)}
}

// DecodeBuffEnhancementInspect decodes CMD 1492 (0x5d4, sender 0x141a01b70):
// u16 targetActorID (2+ bytes, cipher-padded allowed).
func DecodeBuffEnhancementInspect(p []byte) (uint16, error) {
	if len(p) < 2 {
		return 0, fmt.Errorf("buff enhancement inspect requires >= 2 bytes, got %d", len(p))
	}
	return binary.LittleEndian.Uint16(p[0:2]), nil
}

// BuffEnhancementSlotDelta is one entry in NOTI 1360 (0x550) or NOTI 1361 (0x551).
// Action == 1 binds/updates the live item at (InvSpace, InvSlot);
// Action == 0 clears SwitchSlot.
type BuffEnhancementSlotDelta struct {
	Action     byte
	SwitchSlot byte
	InvSpace   byte
	InvSlot    uint16
}

// BuffEnhancementUpdateNoti encodes NOTI 1360 (0x550, handler 0x1419fe720):
// u8 count, then count * (u8 action, u8 switchSlot, u8 invSpace, u16 invSlot).
func BuffEnhancementUpdateNoti(entries []BuffEnhancementSlotDelta) []byte {
	if len(entries) > 255 {
		entries = entries[:255]
	}
	p := make([]byte, 1, 1+len(entries)*5)
	p[0] = byte(len(entries))
	for _, e := range entries {
		p = append(p, e.Action, e.SwitchSlot, e.InvSpace)
		p = add16(p, e.InvSlot)
	}
	return p
}

// BuffEnhancementRestoreNoti encodes NOTI 1361 (0x551, handler 0x1419fef00):
// u16 skillID + BuffEnhancementUpdateNoti(entries).
func BuffEnhancementRestoreNoti(skillID uint16, entries []BuffEnhancementSlotDelta) []byte {
	upd := BuffEnhancementUpdateNoti(entries)
	p := make([]byte, 0, 2+len(upd))
	p = add16(p, skillID)
	p = append(p, upd...)
	return p
}

// BuffEnhancementWireItem is one serialized entry in the switching inventory
// block parsed by 0x143805c40 (used in NOTI 2 mode 1 and ACK 1492).
type BuffEnhancementWireItem struct {
	SwitchSlot    byte
	InvSpace      byte
	InvSlot       uint16
	Record        [CurrentItemRecordSize]byte
	IsAvatar      bool
	EmblemSockets AvatarEmblemSockets
}

// BuffEnhancementSwitchingBlock encodes the switching inventory section read
// by DFO_unpacked.exe 0x143805c40:
//   - u16 skillID
//   - u8 count
//   - count * (u8 switchSlot, u8 invSpace, u16 invSlot, [0xb1]byte record,
//     optional avatar trailers read by 0x143a4cd70 & 0x143a4cdb0)
func BuffEnhancementSwitchingBlock(skillID uint16, entries []BuffEnhancementWireItem) []byte {
	if len(entries) > 255 {
		entries = entries[:255]
	}
	p := make([]byte, 0, 3+len(entries)*(4+buffSwitchItemWireSize))
	p = add16(p, skillID)
	p = append(p, byte(len(entries)))
	for _, e := range entries {
		p = append(p, e.SwitchSlot, e.InvSpace)
		p = add16(p, e.InvSlot)
		p = append(p, e.Record[:buffSwitchItemWireSize]...)
		// 0x143a4cd70 and 0x143a4cdb0 read two length-prefixed trailers for
		// space 1 (avatars), space 0x21, or space 3 when item is an avatar.
		if e.InvSpace == 1 || e.InvSpace == 0x21 || (e.InvSpace == 3 && e.IsAvatar) {
			if e.EmblemSockets.HasAny() {
				p = append(p, e.EmblemSockets.EncodeTrailer()...)
			} else {
				p = add32(p, 0)
			}
			p = add32(p, 0)
		}
	}
	return p
}

// BuffEnhancementInspectSuccess encodes ACK 1492 (0x5d4, handler 0x1434b6970):
// u8 1, u16 targetActorID + BuffEnhancementSwitchingBlock(skillID, entries).
func BuffEnhancementInspectSuccess(targetActorID, skillID uint16, entries []BuffEnhancementWireItem) []byte {
	blk := BuffEnhancementSwitchingBlock(skillID, entries)
	p := make([]byte, 0, 3+len(blk))
	p = append(p, 1)
	p = add16(p, targetActorID)
	p = append(p, blk...)
	return p
}
