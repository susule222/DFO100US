package protocol

import (
	"encoding/binary"
	"fmt"
)

// Verified US100 equipment durability & repair opcodes from DFO_unpacked.exe:
//   - CMD 48 (0x30, senders 0x143ab4b9b & 0x143aebb5c) / ACK 48 (handler 0x14347e8d0):
//     decrease worn equipment durability by 1.
//   - CMD 23 (0x17, senders 0x144911684 & 0x1449117ab) / ACK 23 (handler 0x1434b9790):
//     repair one worn/bag equipment item or all repairable equipment at an NPC.
const (
	CmdRepairEquipment    uint16 = 23
	CmdDecreaseDurability uint16 = 48

	RepairAllSlot uint16 = 0xffff
)

// DecodeDecreaseDurabilityRequest decodes CMD 48 (0x30):
//
//	[0] u8 worn slot (short frames may be zero-padded to 8 bytes by the client transport).
func DecodeDecreaseDurabilityRequest(p []byte) (byte, error) {
	if len(p) == 0 {
		return 0, fmt.Errorf("decrease durability requires at least 1 byte, got 0")
	}
	return p[0], nil
}

// DecreaseDurabilitySuccess encodes ACK 48 (0x30, handler 0x14347e8d0):
//
//	u8 ok = 1
//	u8 slot
func DecreaseDurabilitySuccess(slot byte) []byte {
	return []byte{1, slot}
}

// DecreaseDurabilityRefused encodes a failed/no-op ACK 48 (0x30, handler 0x14347e8d0):
//
//	u8 ok = 0 (client returns without decrementing durability or toasting ITEM_BREAK).
func DecreaseDurabilityRefused() []byte {
	return []byte{0}
}

// RepairEquipmentRequest is the decoded CMD 23 (0x17) payload:
//
//	[0]    u8  Space (0 for repair-all or bag equipment, 3 for worn equipment)
//	[1..2] u16 Slot (0xffff for repair-all)
//	[3..4] u16 NPCIndex
//	[5]    u8  UseFreeTicket
//	[6]    u8  UseRepairPass
type RepairEquipmentRequest struct {
	Space         byte
	Slot          uint16
	NPCIndex      uint16
	UseFreeTicket byte
	UseRepairPass byte
}

// DecodeRepairEquipmentRequest decodes CMD 23 (0x17).
func DecodeRepairEquipmentRequest(p []byte) (RepairEquipmentRequest, error) {
	var r RepairEquipmentRequest
	if len(p) < 7 {
		return r, fmt.Errorf("repair equipment requires at least 7 bytes, got %d", len(p))
	}
	r.Space = p[0]
	r.Slot = binary.LittleEndian.Uint16(p[1:3])
	r.NPCIndex = binary.LittleEndian.Uint16(p[3:5])
	r.UseFreeTicket = p[5]
	r.UseRepairPass = p[6]
	return r, nil
}

// RepairEquipmentSuccess encodes ACK 23 (0x17, handler 0x1434b9790):
//
//	u8  ok = 1
//	u32 gold (remaining character bag gold)
//	u8  space
//	u16 slot (0xffff when repairing all worn + bag equipment)
//	u16 freeTicketRem
func RepairEquipmentSuccess(gold uint32, space byte, slot uint16, freeTicketRem uint16) []byte {
	p := make([]byte, 0, 10)
	p = append(p, 1)
	p = add32(p, gold)
	p = append(p, space)
	p = add16(p, slot)
	p = add16(p, freeTicketRem)
	return p
}

// RepairEquipmentRefused encodes a failed ACK 23 (0x17, handler 0x1434b9c2a):
//
//	u8  ok = 0
//	u16 code (10=insufficient gold [0x2ef], 4=generic refusal).
func RepairEquipmentRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}
