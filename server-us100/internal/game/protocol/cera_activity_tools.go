package protocol

import (
	"encoding/binary"
	"fmt"
)

// CERA Cash Shop Event tab tool command IDs verified from DFO_unpacked.exe
// (g_cmdPacketNames at 0x140038970 / 0x14a21bc40):
//   - CMD 338 (0x152): ENUM_CMDPACKET_USE_LIMIT_CUBE (590005808 Title Change Ticket)
//   - CMD 549 (0x225): ENUM_CMDPACKET_CARGO_TRANSPORT_ITEM (590704239 Transcendent Stone [Avatar])
//   - CMD 874 (0x36a): ENUM_CMDPACKET_TRANSFORMATION_ITEM (590005879 Creature / 590005906 Aura Change Ticket)
const (
	CmdUseLimitCube       uint16 = 338
	CmdCargoTransportItem uint16 = 549
	CmdTransformationItem uint16 = 874

	// RandomTitleEnchantRowOffset is the 4-byte random title enchant pair inside
	// a US224 0xb1 item row: +0x56 u16 index, +0x58 u16 subIndex
	// (verified at DFO_unpacked.exe 0x14391b6f0 -> [item+0xd3], 0x143aa248c/0x143aa24a2).
	RandomTitleEnchantRowOffset = 0x56
)

const (
	// US100 client character slot bounds verified from DFO_unpacked.exe:
	//   - Base slots = 23 (0x1410a9c3e / 0x1410a9dac)
	//   - Max purchasable slots = 77 (0x143a735b0)
	//   - Max total character slots = 100
	DefaultUS100BaseCharacterSlots     = 23
	MaxUS100PurchasableCharacterSlots = 77
	MaxUS100TotalCharacterSlots       = 100
)

// AvatarInventoryExpandNoti encodes NOTI 66 (0x42) subType 15 (0x000f), verified at
// DFO_unpacked.exe 0x1434efac2 -> 0x14398b010:
//
//	u16 subType=15, u16 expandedAvatarSlots (client capacity = 120 + expandedAvatarSlots).
func AvatarInventoryExpandNoti(expandedAvatarSlots uint16) []byte {
	return add16(add16(nil, 15), expandedAvatarSlots)
}

// CharacterSlotExpandNoti encodes NOTI 66 (0x42) subType 8 (0x0008), verified at
// DFO_unpacked.exe 0x1434ef2f5 -> 0x1434ef948 -> 0x1410a9bb0:
//
//	u16 subType=8, u8 totalCharacterSlots (clamped <= 255; max 100 on US100).
func CharacterSlotExpandNoti(totalSlots byte) []byte {
	return append(add16(nil, 8), totalSlots)
}

// UseLimitCubeRequest is CMD 338 (0x152, sender 0x1449d8be6..0x1449d8cb5):
//
//	u16 cubeSlot, u32 cubeTemplate, u16 targetSlot.
type UseLimitCubeRequest struct {
	CubeSlot     uint16
	CubeTemplate uint32
	TargetSlot   uint16
}

// DecodeUseLimitCube decodes CMD 338 (8 bytes + optional Blowfish zero padding).
func DecodeUseLimitCube(p []byte) (UseLimitCubeRequest, error) {
	if len(p) != 8 && len(p) != 16 {
		return UseLimitCubeRequest{}, fmt.Errorf("use limit cube requires 8 or 16 bytes, got %d", len(p))
	}
	for _, b := range p[8:] {
		if b != 0 {
			return UseLimitCubeRequest{}, fmt.Errorf("unexpected use limit cube padding")
		}
	}
	return UseLimitCubeRequest{
		CubeSlot:     binary.LittleEndian.Uint16(p[0:2]),
		CubeTemplate: binary.LittleEndian.Uint32(p[2:6]),
		TargetSlot:   binary.LittleEndian.Uint16(p[6:8]),
	}, nil
}

// UseLimitCubeSuccess encodes ACK 338 (0x152, handler 0x1434cbed0..0x1434cc160):
//
//	u8 1 (ok), u8 0 (normal branch), u32 resultItemID, u16 resultSlot,
//	u32 resultCount, u8 isSpecial, u32 extraItemID=0, u16 extraSlot=0, u32 extraCount=0.
func UseLimitCubeSuccess(resultItemID uint32, resultSlot uint16, resultCount uint32, isSpecial bool) []byte {
	out := make([]byte, 23)
	out[0] = 1
	out[1] = 0 // normal branch (0x1434cc009)
	binary.LittleEndian.PutUint32(out[2:6], resultItemID)
	binary.LittleEndian.PutUint16(out[6:8], resultSlot)
	binary.LittleEndian.PutUint32(out[8:12], resultCount)
	if isSpecial {
		out[12] = 1
	}
	return out
}

// UseLimitCubeRefused encodes ACK 338 failure: u8 0, u16 errCode.
func UseLimitCubeRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// TransformationItemRequest is CMD 874 (0x36a, senders 0x140d9cbd5 / 0x140ea415d / 0x1438d03ec):
//
//	u8 targetSpace (0=Bag, 1=Avatar/Aura, 7=Creature), u16 targetSlot,
//	u32 targetTemplate, u16 ticketSlot, u8 option (0xff=default).
type TransformationItemRequest struct {
	TargetSpace    byte
	TargetSlot     uint16
	TargetTemplate uint32
	TicketSlot     uint16
	Option         byte
}

// DecodeTransformationItem decodes CMD 874 (10 bytes + optional Blowfish zero padding).
func DecodeTransformationItem(p []byte) (TransformationItemRequest, error) {
	if len(p) != 10 && len(p) != 16 {
		return TransformationItemRequest{}, fmt.Errorf("transformation item requires 10 or 16 bytes, got %d", len(p))
	}
	for _, b := range p[10:] {
		if b != 0 {
			return TransformationItemRequest{}, fmt.Errorf("unexpected transformation item padding")
		}
	}
	return TransformationItemRequest{
		TargetSpace:    p[0],
		TargetSlot:     binary.LittleEndian.Uint16(p[1:3]),
		TargetTemplate: binary.LittleEndian.Uint32(p[3:7]),
		TicketSlot:     binary.LittleEndian.Uint16(p[7:9]),
		Option:         p[9],
	}, nil
}

// TransformationItemSuccess encodes ACK 874 (0x36a, handler 0x1434c6620..0x1434c69af):
//
//	u8 1 (ok), u8 0 (isPopup=0), u8 targetSpace, u16 targetSlot, u8 extraFlag.
func TransformationItemSuccess(targetSpace byte, targetSlot uint16, extraFlag byte) []byte {
	out := make([]byte, 6)
	out[0] = 1
	out[1] = 0
	out[2] = targetSpace
	binary.LittleEndian.PutUint16(out[3:5], targetSlot)
	out[5] = extraFlag
	return out
}

// TransformationItemRefused encodes ACK 874 failure: u8 0, u16 errCode.
func TransformationItemRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// CargoTransportItemRequest is CMD 549 (0x225, senders 0x1425d9546 / 0x143603467):
//
//	u16 stoneSlot, u16 targetSlot, u8 targetSpace (0=bag equipment->account vault, 1=avatar/creature, 2=TransAndReseal transfer to roster index), u32 targetArg.
type CargoTransportItemRequest struct {
	StoneSlot   uint16
	TargetSlot  uint16
	TargetSpace byte
	TargetArg   uint32
}

// DecodeCargoTransportItem decodes CMD 549 (9 bytes + optional Blowfish zero padding).
func DecodeCargoTransportItem(p []byte) (CargoTransportItemRequest, error) {
	if len(p) != 9 && len(p) != 16 {
		return CargoTransportItemRequest{}, fmt.Errorf("cargo transport item requires 9 or 16 bytes, got %d", len(p))
	}
	for _, b := range p[9:] {
		if b != 0 {
			return CargoTransportItemRequest{}, fmt.Errorf("unexpected cargo transport item padding")
		}
	}
	return CargoTransportItemRequest{
		StoneSlot:   binary.LittleEndian.Uint16(p[0:2]),
		TargetSlot:  binary.LittleEndian.Uint16(p[2:4]),
		TargetSpace: p[4],
		TargetArg:   binary.LittleEndian.Uint32(p[5:9]),
	}, nil
}

// CargoTransportItemSuccess encodes ACK 549 (0x225, handler 0x1435fe730..0x1435ff5bd):
//
//	u8 1 (ok), u16 stoneSlot, u16 targetSlot, u16 remainingStoneCount,
//	u16 destAccountVaultSlot, u8 targetSpace.
func CargoTransportItemSuccess(stoneSlot, targetSlot, remainingStoneCount, destAccountVaultSlot uint16, targetSpace byte) []byte {
	out := make([]byte, 10)
	out[0] = 1
	binary.LittleEndian.PutUint16(out[1:3], stoneSlot)
	binary.LittleEndian.PutUint16(out[3:5], targetSlot)
	binary.LittleEndian.PutUint16(out[5:7], remainingStoneCount)
	binary.LittleEndian.PutUint16(out[7:9], destAccountVaultSlot)
	out[9] = targetSpace
	return out
}

// CargoTransportItemRefused encodes ACK 549 failure: u8 0, u16 errCode.
func CargoTransportItemRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}
