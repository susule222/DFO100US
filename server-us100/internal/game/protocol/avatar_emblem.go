package protocol

import (
	"encoding/binary"
	"fmt"
)

// Avatar emblem socket wire layout verified from DFO_unpacked.exe:
//   - NOTI 13 (0x1434fc9c5) / NOTI 14 (0x1435109e5) / ActorWorn (0x1434eb03d):
//     0x143a4cd70 -> 0x144e6eda0 reads u32 byteLen followed by byteLen raw bytes
//     into a zero-initialized 30-byte (5 * 6B) stack array (0x14563c8b0).
//   - CAvatarItem::SetEmblemBytes (0x143aebc40 -> 0x1432610b0): copies 30 bytes
//     to [item+0x6a0..0x6bd] and populates [item+0x1898] with 5 entries of:
//       u16LE color  (valid values verified at 0x14391e0f5 & 0x143aebcf3..0x143aebde4)
//       u32LE emblem (0 when empty, or [avatar emblem] stackable template ID)
const (
	AvatarEmblemSocketCount = 5
	AvatarEmblemEntrySize   = 6
	AvatarEmblemTrailerSize = AvatarEmblemSocketCount * AvatarEmblemEntrySize // 30 bytes (0x1e)

	// Socket color bitmasks verified from DFO_unpacked.exe 0x1451c84da..0x1451c8d02
	// ([A socket]=0x0001 Red, [B socket]=0x0002 Yellow, [C socket]=0x0004 Green,
	//  [D socket]=0x0008 Blue, [S socket]=0x0010 Platinum, [M socket]=0xffef Multi).
	EmblemColorNone     uint16 = 0x0000
	EmblemColorRed      uint16 = 0x0001 // [A socket] Hat / Hair
	EmblemColorYellow   uint16 = 0x0002 // [B socket] Face / Breast
	EmblemColorGreen    uint16 = 0x0004 // [C socket] Coat / Pants
	EmblemColorBlue     uint16 = 0x0008 // [D socket] Waist / Shoes
	EmblemColorPlatinum uint16 = 0x0010 // [S socket] Rare Coat / Pants
	EmblemColorMulti    uint16 = 0xffef // [M socket] Skin Avatar / Aura / Rare Weapon Clone

	// CmdUseEmblem is CMD 201 (0xc9, ENUM_CMDPACKET_USE_EMBLEM).
	// Verified at DFO_unpacked.exe 0x144aefcf0..0x144af0093 (sender) and 0x1434cb170 (ACK).
	CmdUseEmblem uint16 = 201

	// CmdAddAvatarSocket is CMD 206 (0xce, ENUM_CMDPACKET_ADD_AVATAR_SOCKET).
	// Verified at DFO_unpacked.exe 0x1448e1810..0x1448e1f24 (sender) and 0x143499900 (ACK).
	CmdAddAvatarSocket uint16 = 206
)

// AvatarEmblemSocket represents one of the 5 emblem sockets on a US224 Avatar.
type AvatarEmblemSocket struct {
	Color  uint16 `json:"color,omitempty"`
	Emblem uint32 `json:"emblem,omitempty"`
}

// AvatarEmblemSockets is the fixed 5-slot emblem socket array persisted on an Avatar.
type AvatarEmblemSockets [AvatarEmblemSocketCount]AvatarEmblemSocket

// IsValidEmblemSocketColor reports whether c is one of the 6 socket color masks
// accepted by CAvatarItem::SetEmblemBytes (0x143aebcf3..0x143aebde4 & 0x14391e0f5).
func IsValidEmblemSocketColor(c uint16) bool {
	switch c {
	case EmblemColorRed, EmblemColorGreen, EmblemColorYellow, EmblemColorBlue, EmblemColorPlatinum, EmblemColorMulti:
		return true
	default:
		return false
	}
}

// HasAny reports whether at least one socket slot has a non-zero color or emblem.
func (s AvatarEmblemSockets) HasAny() bool {
	for _, slot := range s {
		if slot.Color != 0 || slot.Emblem != 0 {
			return true
		}
	}
	return false
}

// EncodeTrailer encodes the US224 length-prefixed avatar emblem socket trailer:
// u32(0) when empty, or u32(30) + 5 * (u16LE color, u32LE emblemTemplate).
func (s AvatarEmblemSockets) EncodeTrailer() []byte {
	if !s.HasAny() {
		return add32(nil, 0)
	}
	out := make([]byte, 4+AvatarEmblemTrailerSize)
	binary.LittleEndian.PutUint32(out[0:4], AvatarEmblemTrailerSize)
	for i, slot := range s {
		off := 4 + i*AvatarEmblemEntrySize
		binary.LittleEndian.PutUint16(out[off:off+2], slot.Color)
		binary.LittleEndian.PutUint32(out[off+2:off+6], slot.Emblem)
	}
	return out
}

// US224AvatarRestoreWithEmblems encodes NOTI 13 space 1 (Avatar Inventory) with
// per-slot 30-byte emblem socket trailers.
func US224AvatarRestoreWithEmblems(capacity uint16, rows [][CurrentItemRecordSize]byte, emblems map[uint16]AvatarEmblemSockets) ([]byte, error) {
	if capacity == 0 {
		capacity = 280
	}
	return us224AvatarList(add16([]byte{1}, capacity), rows, emblems)
}

// US224AvatarUpdateWithEmblems encodes NOTI 14 space 1 (Avatar Inventory update)
// with per-slot 30-byte emblem socket trailers.
func US224AvatarUpdateWithEmblems(rows [][CurrentItemRecordSize]byte, emblems map[uint16]AvatarEmblemSockets) ([]byte, error) {
	return us224AvatarList([]byte{1}, rows, emblems)
}

// US224WornRestoreWithEmblems encodes NOTI 13 space 3 (Worn Inventory) with
// per-slot 30-byte emblem socket trailers on avatar slots 0..11.
func US224WornRestoreWithEmblems(rows [][CurrentItemRecordSize]byte, emblems map[uint16]AvatarEmblemSockets) ([]byte, error) {
	return us224WornList(rows, emblems)
}

// US224WornUpdateWithEmblems encodes NOTI 14 space 3 (Worn Inventory update)
// with per-slot 30-byte emblem socket trailers on avatar slots 0..11.
func US224WornUpdateWithEmblems(rows [][CurrentItemRecordSize]byte, emblems map[uint16]AvatarEmblemSockets) ([]byte, error) {
	return us224WornList(rows, emblems)
}

// US224InventorySpaceUpdateWithEmblems encodes NOTI 14 for any space, passing
// per-slot avatar emblem trailers for Space 1 and Space 3.
func US224InventorySpaceUpdateWithEmblems(space byte, rows [][CurrentItemRecordSize]byte, emblems map[uint16]AvatarEmblemSockets) ([]byte, error) {
	if space == 1 {
		return US224AvatarUpdateWithEmblems(rows, emblems)
	}
	if space == 3 {
		return US224WornUpdateWithEmblems(rows, emblems)
	}
	return US224InventorySpaceUpdate(space, rows)
}

// AddAvatarSocketRequest is the decoded CMD 206 (0xce) request payload:
// u16 avatarSlot (Space 1), u32 avatarTemplate, u16 generatorSlot (Space 0).
// Verified at DFO_unpacked.exe 0x1448e1ead..0x1448e1f24.
type AddAvatarSocketRequest struct {
	AvatarSlot     uint16
	AvatarTemplate uint32
	GeneratorSlot  uint16
}

// DecodeAddAvatarSocket decodes CMD 206 (8 bytes, optionally padded to 16 bytes by Blowfish).
func DecodeAddAvatarSocket(p []byte) (AddAvatarSocketRequest, error) {
	if len(p) != 8 && len(p) != 16 {
		return AddAvatarSocketRequest{}, fmt.Errorf("add avatar socket requires 8 or 16 bytes, got %d", len(p))
	}
	for _, b := range p[8:] {
		if b != 0 {
			return AddAvatarSocketRequest{}, fmt.Errorf("unexpected add avatar socket trailing padding")
		}
	}
	return AddAvatarSocketRequest{
		AvatarSlot:     binary.LittleEndian.Uint16(p[0:2]),
		AvatarTemplate: binary.LittleEndian.Uint32(p[2:6]),
		GeneratorSlot:  binary.LittleEndian.Uint16(p[6:8]),
	}, nil
}

// AddAvatarSocketSuccess encodes ACK 206 success (5 bytes), verified at DFO_unpacked.exe 0x143499941..0x143499a19:
// u8 1, u16 avatarSlot (Space 1), u16 generatorSlot (Space 0).
func AddAvatarSocketSuccess(avatarSlot, generatorSlot uint16) []byte {
	return add16(add16([]byte{1}, avatarSlot), generatorSlot)
}

// AddAvatarSocketRefused encodes ACK 206 failure (3 bytes), verified at DFO_unpacked.exe 0x143499a1b..0x143499a68:
// u8 0, u16 errCode (0x04 invalid target, 0x11 item error, 0x16 already has sockets).
func AddAvatarSocketRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// UseEmblemEntry is one emblem placement inside CMD 201 (0xc9).
type UseEmblemEntry struct {
	EmblemSlot     uint16
	EmblemTemplate uint32
	SocketIndex    byte
}

// UseEmblemRequest is the decoded CMD 201 (0xc9, ENUM_CMDPACKET_USE_EMBLEM) request payload:
// u8 avatarSpace (1=Avatar Bag, 3=Worn), u16 avatarSlot, u32 avatarTemplate,
// u8 count, count * (u16 emblemSlot, u32 emblemTemplate, u8 socketIndex).
// Verified at DFO_unpacked.exe 0x144aeffd8..0x144af008e.
type UseEmblemRequest struct {
	AvatarSpace    byte
	AvatarSlot     uint16
	AvatarTemplate uint32
	Entries        []UseEmblemEntry
}

// DecodeUseEmblem decodes CMD 201 (8 + count*7 bytes, plus zero Blowfish 8-byte block padding).
func DecodeUseEmblem(p []byte) (UseEmblemRequest, error) {
	if len(p) < 8 {
		return UseEmblemRequest{}, fmt.Errorf("use emblem requires at least 8 bytes, got %d", len(p))
	}
	count := int(p[7])
	if count == 0 || count > AvatarEmblemSocketCount {
		return UseEmblemRequest{}, fmt.Errorf("invalid use emblem count %d", count)
	}
	need := 8 + count*7
	if len(p) < need {
		return UseEmblemRequest{}, fmt.Errorf("use emblem truncated: need %d bytes, got %d", need, len(p))
	}
	if len(p)-need >= 8 {
		return UseEmblemRequest{}, fmt.Errorf("unexpected use emblem length %d for count %d", len(p), count)
	}
	for _, b := range p[need:] {
		if b != 0 {
			return UseEmblemRequest{}, fmt.Errorf("unexpected use emblem trailing padding")
		}
	}
	entries := make([]UseEmblemEntry, count)
	for i := 0; i < count; i++ {
		off := 8 + i*7
		entries[i] = UseEmblemEntry{
			EmblemSlot:     binary.LittleEndian.Uint16(p[off : off+2]),
			EmblemTemplate: binary.LittleEndian.Uint32(p[off+2 : off+6]),
			SocketIndex:    p[off+6],
		}
	}
	return UseEmblemRequest{
		AvatarSpace:    p[0],
		AvatarSlot:     binary.LittleEndian.Uint16(p[1:3]),
		AvatarTemplate: binary.LittleEndian.Uint32(p[3:7]),
		Entries:        entries,
	}, nil
}

// UseEmblemAckEntry describes one updated emblem slot in ACK 201.
type UseEmblemAckEntry struct {
	EmblemSlot      uint16
	RemainingAmount uint32
}

// UseEmblemSuccess encodes ACK 201 success, verified at DFO_unpacked.exe 0x1434cb517..0x1434cb58e:
// u8 1, u8 count, count * (u16 emblemSlot, u32 remainingAmount).
func UseEmblemSuccess(entries []UseEmblemAckEntry) []byte {
	out := make([]byte, 2+len(entries)*6)
	out[0] = 1
	out[1] = byte(len(entries))
	for i, e := range entries {
		off := 2 + i*6
		binary.LittleEndian.PutUint16(out[off:off+2], e.EmblemSlot)
		binary.LittleEndian.PutUint32(out[off+2:off+6], e.RemainingAmount)
	}
	return out
}

// UseEmblemRefused encodes ACK 201 failure (3 bytes), verified at DFO_unpacked.exe 0x1434cb76a..0x1434cb78d:
// u8 0, u16 errCode (0x04 invalid target, 0x11 item error, 0xd6 emblem mismatch).
func UseEmblemRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}
