package protocol

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
)

// Verified US100 Mileage Shop post-purchase command and notification opcodes
// recovered directly from runtime/dump/DFO_unpacked.exe:
//   - CMD 100  (0x064, 0x144ab2be5): Creature Rename Card -> ACK 100 (0x1434b91c0), NOTI 101 (0x143525830)
//   - CMD 218  (0x0da, 0x143e67e80): Echo Megaphone send   -> ACK 218 (0x1434c2770), NOTI 192 (0x14350d220)
//   - CMD 219  (0x0db, 0x143e67f10): Echo Megaphone check  -> ACK 219 (0x1434c2680)
//   - CMD 451  (0x1c3, 0x143b22b10): Rare Avatar Option Change -> ACK 451 (0x1438a6620)
//   - CMD 1538 (0x602, 0x1418f5290): Equipment Texture Change -> ACK 1538 (0x1418f40b0)
//   - CMD 1647 (0x66f, 0x1417968d0): Aura Avatar Emblem Move -> ACK 1647 (0x141795f60)
const (
	CmdRenameCreature         uint16 = 100  // 0x064: ENUM_CMDPACKET_RENAME_CREATURE
	NotiRenameCreature        uint16 = 101  // 0x065: ENUM_NOTIPACKET_RENAME_CREATURE
	NotiServerMessageInfo     uint16 = 192  // 0x0c0: ENUM_NOTIPACKET_SERVER_MESSAGE_INFO
	CmdServerMessageSend      uint16 = 218  // 0x0da: ENUM_CMDPACKET_SERVER_MESSAGE_SEND
	CmdServerMessageCheck     uint16 = 219  // 0x0db: ENUM_CMDPACKET_SERVER_MESSAGE_CHECK
	CmdAvatarOptionChange     uint16 = 451  // 0x1c3: ENUM_CMDPACKET_AVATAR_OPTION_CHANGE
	CmdEquipmentTextureChange uint16 = 1538 // 0x602: ENUM_CMDPACKET_EQUIPMENT_TEXTURE_CHANGE_REQUEST
	CmdAuraAvatarEmblemMove   uint16 = 1647 // 0x66f: ENUM_CMDPACKET_AURA_AVATAR_EMBLEM_MOVE
)

// AuraAvatarEmblemMoveRequest decodes CMD 1647 (0x66f, 24 bytes = 6 * u32 LE).
type AuraAvatarEmblemMoveRequest struct {
	TicketSlot        uint16
	TicketTemplate    uint32
	SrcAvatarSlot     uint16
	SrcAvatarTemplate uint32
	DstAvatarSlot     uint16
	DstAvatarTemplate uint32
}

// DecodeAuraAvatarEmblemMove parses CMD 1647 (verified at 0x1417968d0..0x141796a58).
func DecodeAuraAvatarEmblemMove(p []byte) (AuraAvatarEmblemMoveRequest, error) {
	var r AuraAvatarEmblemMoveRequest
	if len(p) < 24 {
		return r, fmt.Errorf("aura avatar emblem move packet too short: %d", len(p))
	}
	tSlot := binary.LittleEndian.Uint32(p[0:])
	tTpl := binary.LittleEndian.Uint32(p[4:])
	sSlot := binary.LittleEndian.Uint32(p[8:])
	sTpl := binary.LittleEndian.Uint32(p[12:])
	dSlot := binary.LittleEndian.Uint32(p[16:])
	dTpl := binary.LittleEndian.Uint32(p[20:])
	if tSlot > 0xffff || sSlot > 0xffff || dSlot > 0xffff || tTpl == 0 || sTpl == 0 || dTpl == 0 || sSlot == dSlot {
		return r, fmt.Errorf("invalid aura avatar emblem move parameters")
	}
	r = AuraAvatarEmblemMoveRequest{
		TicketSlot:        uint16(tSlot),
		TicketTemplate:    tTpl,
		SrcAvatarSlot:     uint16(sSlot),
		SrcAvatarTemplate: sTpl,
		DstAvatarSlot:     uint16(dSlot),
		DstAvatarTemplate: dTpl,
	}
	return r, nil
}

// AuraAvatarEmblemMoveSuccess encodes ACK 1647 success (u8 1, verified at 0x141795f60).
func AuraAvatarEmblemMoveSuccess() []byte {
	return []byte{1}
}

// EquipmentTextureChangeRequest decodes CMD 1538 (0x602, 20 bytes padded to 24).
type EquipmentTextureChangeRequest struct {
	TargetSlot    uint16
	TargetSpace   byte // 0 = Space 0 inventory bag, 3 = Space 3 worn gear
	TargetTexture byte // 0 = Cloth, 1 = Leather, 2 = Light Armor, 3 = Heavy Armor, 4 = Plate Armor
	TicketSlot    uint32
	Mat0          uint32
	Mat1          uint32
	Mat2          uint32
}

// DecodeEquipmentTextureChange parses CMD 1538 (verified at 0x1418f5290..0x1418f535a).
func DecodeEquipmentTextureChange(p []byte) (EquipmentTextureChangeRequest, error) {
	var r EquipmentTextureChangeRequest
	if len(p) < 20 {
		return r, fmt.Errorf("equipment texture change packet too short: %d", len(p))
	}
	r = EquipmentTextureChangeRequest{
		TargetSlot:    binary.LittleEndian.Uint16(p[0:]),
		TargetSpace:   p[2],
		TargetTexture: p[3],
		TicketSlot:    binary.LittleEndian.Uint32(p[4:]),
		Mat0:          binary.LittleEndian.Uint32(p[8:]),
		Mat1:          binary.LittleEndian.Uint32(p[12:]),
		Mat2:          binary.LittleEndian.Uint32(p[16:]),
	}
	if r.TargetSpace != 0 && r.TargetSpace != 3 {
		return r, fmt.Errorf("unsupported equipment texture change space %d", r.TargetSpace)
	}
	if r.TargetTexture > 4 {
		return r, fmt.Errorf("invalid target armor texture %d", r.TargetTexture)
	}
	return r, nil
}

// EquipmentTextureChangeSuccess encodes ACK 1538 success (u8 1, verified at 0x1418f40b0).
func EquipmentTextureChangeSuccess() []byte {
	return []byte{1}
}

// AvatarOptionChangeRequest decodes CMD 451 (0x1c3, 13 bytes padded to 16).
// Live wire layout (verified from 0x143b22b10..0x143b22c25 & events.jsonl):
//   [0..1]  u16 TicketSlot (Space 0 bag slot)
//   [2..5]  u32 TicketTemplate
//   [6..7]  u16 AvatarSlot (Space 1 avatar inventory slot)
//   [8..11] u32 AvatarTemplate
//   [12]    u8  SelectedOption
type AvatarOptionChangeRequest struct {
	TicketSlot     uint16
	TicketTemplate uint32
	AvatarSlot     uint16
	AvatarTemplate uint32
	SelectedOption byte
}

// DecodeAvatarOptionChange parses CMD 451 (verified at 0x143b22b10..0x143b22c25).
func DecodeAvatarOptionChange(p []byte) (AvatarOptionChangeRequest, error) {
	var r AvatarOptionChangeRequest
	if len(p) < 13 {
		return r, fmt.Errorf("avatar option change packet too short: %d", len(p))
	}
	r = AvatarOptionChangeRequest{
		TicketSlot:     binary.LittleEndian.Uint16(p[0:]),
		TicketTemplate: binary.LittleEndian.Uint32(p[2:]),
		AvatarSlot:     binary.LittleEndian.Uint16(p[6:]),
		AvatarTemplate: binary.LittleEndian.Uint32(p[8:]),
		SelectedOption: p[12],
	}
	if r.AvatarTemplate == 0 || r.TicketTemplate == 0 {
		return r, fmt.Errorf("invalid avatar option change templates")
	}
	return r, nil
}

// AvatarOptionChangeSuccess encodes ACK 451 success (u8 1, u16 avatarSlot, u8 selectedOption),
// verified at DFO_unpacked.exe 0x1438a6620.
func AvatarOptionChangeSuccess(avatarSlot uint16, selectedOption byte) []byte {
	p := make([]byte, 0, 4)
	p = append(p, 1)
	p = add16(p, avatarSlot)
	return append(p, selectedOption)
}

// RenameCreatureRequest decodes CMD 100 (0x64).
type RenameCreatureRequest struct {
	CardSlot uint16
	Space    byte
	Name     string
}

// DecodeRenameCreature parses CMD 100 (verified at 0x144ab2be5..0x144ab2c4c).
func DecodeRenameCreature(p []byte) (RenameCreatureRequest, error) {
	var r RenameCreatureRequest
	if len(p) < 7 {
		return r, fmt.Errorf("rename creature packet too short: %d", len(p))
	}
	cardSlot := binary.LittleEndian.Uint16(p[0:])
	space := p[2]
	nameLen := binary.LittleEndian.Uint32(p[3:])
	if space != 7 {
		return r, fmt.Errorf("invalid rename creature card space %d", space)
	}
	if nameLen == 0 || nameLen > 29 || len(p) < 7+int(nameLen) {
		return r, fmt.Errorf("invalid creature name length %d", nameLen)
	}
	rawName := p[7 : 7+int(nameLen)]
	if bytes.IndexByte(rawName, 0) >= 0 {
		return r, fmt.Errorf("creature name contains null byte")
	}
	name := strings.TrimSpace(string(rawName))
	if name == "" {
		return r, fmt.Errorf("creature name is empty")
	}
	r = RenameCreatureRequest{
		CardSlot: cardSlot,
		Space:    space,
		Name:     name,
	}
	return r, nil
}

// RenameCreatureSuccess encodes ACK 100 success (u8 1, u16 cardSlot, u8 space),
// verified at DFO_unpacked.exe 0x1434b91c0.
func RenameCreatureSuccess(cardSlot uint16, space byte) []byte {
	p := make([]byte, 0, 4)
	p = append(p, 1)
	p = add16(p, cardSlot)
	return append(p, space)
}

// RenameCreatureNoti encodes NOTI 101 (u16 wireID, u32 nameLen + nameBytes),
// verified at DFO_unpacked.exe 0x143525830..0x1435259bb.
func RenameCreatureNoti(wireID uint16, name string) []byte {
	nameBytes := []byte(name)
	if len(nameBytes) > 29 {
		nameBytes = nameBytes[:29]
	}
	p := make([]byte, 0, 6+len(nameBytes))
	p = add16(p, wireID)
	p = add32(p, uint32(len(nameBytes)))
	return append(p, nameBytes...)
}

// DecodeServerMessageCheck parses CMD 219 (0xdb, u8 megaphoneType).
func DecodeServerMessageCheck(p []byte) (byte, error) {
	if len(p) < 1 {
		return 0, fmt.Errorf("server message check packet too short: %d", len(p))
	}
	return p[0], nil
}

// ServerMessageCheckSuccess encodes ACK 219 success (u8 1, u8 megaphoneType).
func ServerMessageCheckSuccess(megaphoneType byte) []byte {
	return []byte{1, megaphoneType}
}

// ServerMessageCheckFailure encodes ACK 219 failure (u8 0, u16 errCode, u8 megaphoneType),
// verified at DFO_unpacked.exe 0x1434c2680.
func ServerMessageCheckFailure(code uint16, megaphoneType byte) []byte {
	return append(Refusal(code), megaphoneType)
}

// ServerMessageSendRequest decodes CMD 218 (0xda).
type ServerMessageSendRequest struct {
	Type     byte
	Message  string
	CharName string
}

// DecodeServerMessageSend parses CMD 218 (verified at 0x143e67e80..0x143e67f0d).
func DecodeServerMessageSend(p []byte) (ServerMessageSendRequest, error) {
	var r ServerMessageSendRequest
	if len(p) < 9 {
		return r, fmt.Errorf("server message send packet too short: %d", len(p))
	}
	msgType := p[0]
	msgLen := binary.LittleEndian.Uint32(p[1:])
	if msgLen == 0 || msgLen > 256 || len(p) < 5+int(msgLen)+4 {
		return r, fmt.Errorf("invalid server message length %d", msgLen)
	}
	msgBytes := p[5 : 5+int(msgLen)]
	if bytes.IndexByte(msgBytes, 0) >= 0 {
		return r, fmt.Errorf("server message contains null byte")
	}
	off := 5 + int(msgLen)
	charLen := binary.LittleEndian.Uint32(p[off:])
	if charLen > 64 || len(p) < off+4+int(charLen) {
		return r, fmt.Errorf("invalid server message char name length %d", charLen)
	}
	charBytes := p[off+4 : off+4+int(charLen)]
	if bytes.IndexByte(charBytes, 0) >= 0 {
		return r, fmt.Errorf("server message char name contains null byte")
	}
	r = ServerMessageSendRequest{
		Type:     msgType,
		Message:  string(msgBytes),
		CharName: string(charBytes),
	}
	return r, nil
}

// ServerMessageSendSuccess encodes ACK 218 success (u8 1, u8 0),
// verified at DFO_unpacked.exe 0x1434c2770.
func ServerMessageSendSuccess() []byte {
	return []byte{1, 0}
}

// ServerMessageInfoNoti encodes NOTI 192 (0xc0, u8 mode=1, u8 count=1,
// u8 megaphoneType, u32 msgLen+msg, u32 charNameLen+charName),
// verified at DFO_unpacked.exe 0x14350d220..0x14350d305.
func ServerMessageInfoNoti(megaphoneType byte, message, charName string) []byte {
	msgBytes := []byte(message)
	if len(msgBytes) > 256 {
		msgBytes = msgBytes[:256]
	}
	charBytes := []byte(charName)
	if len(charBytes) > 64 {
		charBytes = charBytes[:64]
	}
	p := make([]byte, 0, 11+len(msgBytes)+len(charBytes))
	p = append(p, 1, 1, megaphoneType)
	p = add32(p, uint32(len(msgBytes)))
	p = append(p, msgBytes...)
	p = add32(p, uint32(len(charBytes)))
	return append(p, charBytes...)
}
