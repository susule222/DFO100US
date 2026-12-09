package protocol

import (
	"encoding/binary"
	"fmt"
)

// Non-avatar equipment enchanting & Guild Insignia 4-gem socketing protocols
// verified from DFO_unpacked.exe (US v2.24.0.124):
//
// 1. Equipment / Creature Bead Enchanting — CMD 272 (0x110):
//   - Sender (0x144000dec..0x144000e63):
//       u8 beadSpace (0), u16 beadSlot, u8 targetSpace (0=Bag, 3=Worn, 7=Creature),
//       u16 targetSlot, u32 selectedCardID (10 bytes + Blowfish zero pad to 16B).
//   - ACK 272 (0x1434a7dd0..0x1434a7eff):
//       success: u8 1, u8 targetSpace, u16 targetSlot (4 bytes -> UI event 0x718)
//       failure: u8 0, u16 errCode (0x11 item error, 0x13 invalid target, 0x17 cannot enchant).
//   - Wire persistence:
//       0xb1 item row: +0x0e u32 enchantCard, +0x12 u8 enchantUpgrade (0x14391b42f / 0x14391b453).
//       ActorWornUS224: written at 0x1434eaffa / 0x1434eb5f6.
//
// 2. Guild Insignia 4-Gem Socketing — CMD 823 (0x337):
//   - Senders (0x14223e0a4..0x14223e0fa & 0x14223f658..0x14223f6b0):
//       u32 insigniaTemplate, u16 gemSlot (Space 0x25: 56..111), u32 gemTemplate,
//       u8 socketIndex (0..3) (11 bytes + Blowfish zero pad to 16B).
//   - ACK 823 (0x1434cba50..0x1434cbcd0):
//       success: u8 1 (refreshes equipment window 0x1d4 & unlocks Space 0x25)
//       failure: u8 0, u16 errCode (0x12, 0x8c, 0x114).
//   - Wire persistence (CEquipment::SetFlagGems 0x143af85a0..0x143af8690):
//       4 x u16LE offset where non-zero u16 v decodes to gemTemplate = v + 0x15f8f (89999).
//       0xb1 item row: +0x5a..+0x61 (8 bytes, copied at 0x14391b6f9 -> [decoded+0xd7] -> [CItem+0x6f6]).
//       ActorWornUS224: optional payload #2 (0x1434eb39a -> [rbp+0xf0] -> [rbp+0x8a] = 0xb1[+0x5a]).
const (
	CmdUseEnchantBead uint16 = 272 // 0x110
	CmdMountFlagGem   uint16 = 823 // 0x337

	EnchantCardRowOffset    = 0x0e // u32LE Monster Card template ID in 0xb1 row
	EnchantUpgradeRowOffset = 0x12 // u8 Enchant upgrade level in 0xb1 row

	FlagGemsRowOffset  = 0x5a  // 8 bytes (4 * u16LE) in 0xb1 row
	FlagGemSocketCount = 4     // 4 Guild Gem sockets per Insignia ([flag])
	FlagGemBaseID      = 89999 // 0x15f8f: client adds 89999 to each non-zero int16 offset
)

// EncodeFlagGems encodes up to 4 Guild Gem template IDs (90000..94209) into the
// 8-byte wire payload expected by CEquipment::SetFlagGems (0x143af85a0).
// Returns (raw, true) if at least one valid gem is encoded.
func EncodeFlagGems(gems [FlagGemSocketCount]uint32) ([FlagGemSocketCount * 2]byte, bool) {
	var out [FlagGemSocketCount * 2]byte
	var hasAny bool
	for i, id := range gems {
		if id <= FlagGemBaseID || id-FlagGemBaseID > 0x7fff {
			continue
		}
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(id-FlagGemBaseID))
		hasAny = true
	}
	return out, hasAny
}

// UseEnchantBeadRequest is the decoded CMD 272 (0x110) request payload.
type UseEnchantBeadRequest struct {
	BeadSpace      byte
	BeadSlot       uint16
	TargetSpace    byte
	TargetSlot     uint16
	SelectedCardID uint32
}

// DecodeUseEnchantBead decodes CMD 272 (10 bytes, optionally zero-padded to 16B by Blowfish).
func DecodeUseEnchantBead(p []byte) (UseEnchantBeadRequest, error) {
	if len(p) != 10 && len(p) != 16 {
		return UseEnchantBeadRequest{}, fmt.Errorf("use enchant bead requires 10 or 16 bytes, got %d", len(p))
	}
	for _, b := range p[10:] {
		if b != 0 {
			return UseEnchantBeadRequest{}, fmt.Errorf("unexpected use enchant bead trailing padding")
		}
	}
	return UseEnchantBeadRequest{
		BeadSpace:      p[0],
		BeadSlot:       binary.LittleEndian.Uint16(p[1:3]),
		TargetSpace:    p[3],
		TargetSlot:     binary.LittleEndian.Uint16(p[4:6]),
		SelectedCardID: binary.LittleEndian.Uint32(p[6:10]),
	}, nil
}

// UseEnchantBeadSuccess encodes ACK 272 success (4 bytes): u8 1, u8 targetSpace, u16LE targetSlot.
func UseEnchantBeadSuccess(targetSpace byte, targetSlot uint16) []byte {
	return add16([]byte{1, targetSpace}, targetSlot)
}

// UseEnchantBeadRefused encodes ACK 272 failure (3 bytes): u8 0, u16LE errCode.
func UseEnchantBeadRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// MountFlagGemRequest is the decoded CMD 823 (0x337) request payload.
type MountFlagGemRequest struct {
	InsigniaTemplate uint32
	GemSlot          uint16
	GemTemplate      uint32
	SocketIndex      byte
}

// DecodeMountFlagGem decodes CMD 823 (11 bytes, optionally zero-padded to 16B by Blowfish).
func DecodeMountFlagGem(p []byte) (MountFlagGemRequest, error) {
	if len(p) != 11 && len(p) != 16 {
		return MountFlagGemRequest{}, fmt.Errorf("mount flag gem requires 11 or 16 bytes, got %d", len(p))
	}
	for _, b := range p[11:] {
		if b != 0 {
			return MountFlagGemRequest{}, fmt.Errorf("unexpected mount flag gem trailing padding")
		}
	}
	return MountFlagGemRequest{
		InsigniaTemplate: binary.LittleEndian.Uint32(p[0:4]),
		GemSlot:          binary.LittleEndian.Uint16(p[4:6]),
		GemTemplate:      binary.LittleEndian.Uint32(p[6:10]),
		SocketIndex:      p[10],
	}, nil
}

// MountFlagGemSuccess encodes ACK 823 success (1 byte): u8 1.
func MountFlagGemSuccess() []byte {
	return []byte{1}
}

// MountFlagGemRefused encodes ACK 823 failure (3 bytes): u8 0, u16LE errCode.
func MountFlagGemRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}
