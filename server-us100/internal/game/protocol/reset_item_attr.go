package protocol

import (
	"encoding/binary"
	"fmt"
)

// CmdResetItemAttr is CMD 81 (0x51, ENUM_CMDPACKET_RESET_ITEM_ATTR), verified from
// DFO_unpacked.exe:
//   - NPC TransAndReseal window sender: 0x1425d944f (mode=1, space=0, materialSlot=0)
//   - Item right-click beeswax sender: 0x143b2d742 (mode=0, space=0 or 3, materialSlot=<slot>)
//   - ACK handler: 0x1434c0cc0
const (
	CmdResetItemAttr uint16 = 81

	// EquipmentSealedRowOffset is the byte offset of the isSealed flag inside a
	// US224 0xb1 equipment row (verified at 0x1434fc780..0x1434fc966).
	EquipmentSealedRowOffset = 0x0d
)

// ResetItemAttrRequest is CMD 81 (0x51):
//
//	u16 slot, u32 template, u8 space, u16 materialSlot, u16 mode (11 bytes + optional Blowfish zero padding).
type ResetItemAttrRequest struct {
	Slot         uint16
	Template     uint32
	Space        byte
	MaterialSlot uint16
	Mode         uint16
}

// DecodeResetItemAttr decodes CMD 81 (11 bytes + optional Blowfish zero padding to 16 bytes).
func DecodeResetItemAttr(p []byte) (ResetItemAttrRequest, error) {
	if len(p) != 11 && len(p) != 16 {
		return ResetItemAttrRequest{}, fmt.Errorf("reset item attr requires 11 or 16 bytes, got %d", len(p))
	}
	for _, b := range p[11:] {
		if b != 0 {
			return ResetItemAttrRequest{}, fmt.Errorf("unexpected reset item attr padding")
		}
	}
	return ResetItemAttrRequest{
		Slot:         binary.LittleEndian.Uint16(p[0:2]),
		Template:     binary.LittleEndian.Uint32(p[2:6]),
		Space:        p[6],
		MaterialSlot: binary.LittleEndian.Uint16(p[7:9]),
		Mode:         binary.LittleEndian.Uint16(p[9:11]),
	}, nil
}

// ResetItemAttrSuccess encodes ACK 81 (0x51, handler 0x1434c0cc0):
//
//	u8 1 (ok), u16 materialSlot, u32 materialRemaining, u16 type (1="item has been resealed").
func ResetItemAttrSuccess(materialSlot uint16, materialRemaining uint32, typ uint16) []byte {
	out := make([]byte, 9)
	out[0] = 1
	binary.LittleEndian.PutUint16(out[1:3], materialSlot)
	binary.LittleEndian.PutUint32(out[3:7], materialRemaining)
	binary.LittleEndian.PutUint16(out[7:9], typ)
	return out
}

// ResetItemAttrRefused encodes ACK 81 failure: u8 0, u16 errCode.
func ResetItemAttrRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}
