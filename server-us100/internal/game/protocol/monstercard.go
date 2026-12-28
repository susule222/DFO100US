package protocol

import (
	"encoding/binary"
	"fmt"
)

// Monster Card system protocol IDs verified from DFO_unpacked.exe (US v2.24.0.124):
//   - CMD 406  (0x0196) ENUM_CMDPACKET_MONSTERCARD_BIND (Abello Compound / Bind Sphere / Special Bind)
//   - CMD 593  (0x0251) ENUM_CMDPACKET_USE_ENCHANT_STORE (Enchanter Shop / NPC direct card enchant)
//   - CMD 595  (0x0253) ENUM_CMDPACKET_UPGRADE_CARD (Abello Card Upgrade / legacy upgrade window)
//   - CMD 1928 (0x0788) ENUM_CMDPACKET_USE_PORTABLE_ENCHANT (Portable Enchanter direct card enchant)
const (
	CmdMonsterCardBind    uint16 = 406  // 0x0196 — senders 0x14180e03b/0x14241a5ef/0x14241d4ab/0x142422755, ACK 0x142412880
	CmdUseEnchantStore    uint16 = 593  // 0x0251 — sender 0x143281887, ACK 0x1434cb810
	CmdUpgradeCard        uint16 = 595  // 0x0253 — senders 0x14180e120/0x1424287ed, ACKs 0x141805270/0x142424e80
	CmdUsePortableEnchant uint16 = 1928 // 0x0788 — sender 0x143281a24, ACK 0x143282170

	MonsterCardBindNPCSlot uint16 = 0xffff
)

func checkZeroPad(p []byte, used int, label string) error {
	for _, b := range p[used:] {
		if b != 0 {
			return fmt.Errorf("unexpected %s trailing padding", label)
		}
	}
	return nil
}

func expectedBlowfishLen(n int) int {
	if n%8 == 0 {
		return n
	}
	return ((n + 7) / 8) * 8
}

// CardSlotRef identifies a (space, slot) reference in CMD 595 / CMD 593.
type CardSlotRef struct {
	Space byte
	Slot  uint16
}

// UpgradeCardRequest is the decoded CMD 595 (0x0253) request payload.
type UpgradeCardRequest struct {
	Target  CardSlotRef
	Fodders []CardSlotRef
}

// DecodeUpgradeCard parses CMD 595:
//
//	u8 targetSpace, u16LE targetSlot, u8 fodderCount (1..5),
//	fodderCount * (u8 fodderSpace, u16LE fodderSlot) [+ Blowfish zero pad].
func DecodeUpgradeCard(p []byte) (UpgradeCardRequest, error) {
	if len(p) < 7 {
		return UpgradeCardRequest{}, fmt.Errorf("upgrade card request too short: %d", len(p))
	}
	fodderCount := int(p[3])
	if fodderCount < 1 || fodderCount > 5 {
		return UpgradeCardRequest{}, fmt.Errorf("invalid upgrade card fodder count %d", fodderCount)
	}
	need := 4 + 3*fodderCount
	if len(p) != need && len(p) != expectedBlowfishLen(need) {
		return UpgradeCardRequest{}, fmt.Errorf("invalid upgrade card request length %d (need %d)", len(p), need)
	}
	if err := checkZeroPad(p, need, "upgrade card"); err != nil {
		return UpgradeCardRequest{}, err
	}
	req := UpgradeCardRequest{
		Target: CardSlotRef{
			Space: p[0],
			Slot:  binary.LittleEndian.Uint16(p[1:3]),
		},
		Fodders: make([]CardSlotRef, 0, fodderCount),
	}
	off := 4
	for i := 0; i < fodderCount; i++ {
		req.Fodders = append(req.Fodders, CardSlotRef{
			Space: p[off],
			Slot:  binary.LittleEndian.Uint16(p[off+1 : off+3]),
		})
		off += 3
	}
	return req, nil
}

// UpgradeCardSuccess encodes ACK 595 success (0x141805270 & 0x142424e80):
//
//	u8(1), u8(upgraded), u32LE(cardTemplate), u8(newUpgrade), u8(prevUpgrade).
//
// Client computes delta = newUpgrade - prevUpgrade at 0x141805422..0x14180542e.
func UpgradeCardSuccess(upgraded bool, cardTemplate uint32, newUpgrade, prevUpgrade byte) []byte {
	var okByte byte
	if upgraded {
		okByte = 1
	}
	out := make([]byte, 8)
	out[0] = 1
	out[1] = okByte
	binary.LittleEndian.PutUint32(out[2:6], cardTemplate)
	out[6] = newUpgrade
	out[7] = prevUpgrade
	return out
}

// UpgradeCardRefused encodes ACK 595 failure: u8(0), u16LE(errCode).
func UpgradeCardRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// MonsterCardBindRequest is the decoded CMD 406 (0x0196) request payload.
type MonsterCardBindRequest struct {
	BindItemSlot uint16
	CardSlots    []uint16
}

// DecodeMonsterCardBind parses CMD 406:
//
//	u16LE bindItemSlot (0xffff for Abello NPC), u8 cardCount (2..5),
//	cardCount * u16LE cardSlot [+ Blowfish zero pad].
func DecodeMonsterCardBind(p []byte) (MonsterCardBindRequest, error) {
	if len(p) < 7 {
		return MonsterCardBindRequest{}, fmt.Errorf("monster card bind request too short: %d", len(p))
	}
	cardCount := int(p[2])
	if cardCount < 2 || cardCount > 5 {
		return MonsterCardBindRequest{}, fmt.Errorf("invalid monster card bind count %d", cardCount)
	}
	need := 3 + 2*cardCount
	if len(p) != need && len(p) != expectedBlowfishLen(need) {
		return MonsterCardBindRequest{}, fmt.Errorf("invalid monster card bind request length %d (need %d)", len(p), need)
	}
	if err := checkZeroPad(p, need, "monster card bind"); err != nil {
		return MonsterCardBindRequest{}, err
	}
	req := MonsterCardBindRequest{
		BindItemSlot: binary.LittleEndian.Uint16(p[0:2]),
		CardSlots:    make([]uint16, 0, cardCount),
	}
	off := 3
	for i := 0; i < cardCount; i++ {
		req.CardSlots = append(req.CardSlots, binary.LittleEndian.Uint16(p[off:off+2]))
		off += 2
	}
	return req, nil
}

// MonsterCardBindResult is one output row in ACK 406.
type MonsterCardBindResult struct {
	Slot     uint16
	Template uint32
	Amount   uint32
	Upgrade  byte
}

// MonsterCardBindSuccess encodes ACK 406 success (0x142412880..0x142413595):
//
//	u8(1), u16LE(bindItemSlot),
//	u8(len(consumedSlots)), consumedSlots*u16LE,
//	u8(len(results)), results*(u16LE slot, u32LE template, u32LE amount, u8 upgrade),
//	u8(isUpgradedRarity).
//
// MUST be sent BEFORE NOTI 14 so the client can read consumed card metadata.
func MonsterCardBindSuccess(bindItemSlot uint16, consumedSlots []uint16, results []MonsterCardBindResult, upgradedRarity bool) []byte {
	out := make([]byte, 0, 5+2*len(consumedSlots)+11*len(results))
	out = append(out, 1)
	out = add16(out, bindItemSlot)
	out = append(out, byte(len(consumedSlots)))
	for _, sl := range consumedSlots {
		out = add16(out, sl)
	}
	out = append(out, byte(len(results)))
	for _, res := range results {
		out = add16(out, res.Slot)
		out = add32(out, res.Template)
		out = add32(out, res.Amount)
		out = append(out, res.Upgrade)
	}
	if upgradedRarity {
		out = append(out, 1)
	} else {
		out = append(out, 0)
	}
	return out
}

// MonsterCardBindRefused encodes ACK 406 failure: u8(0), u16LE(errCode).
func MonsterCardBindRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// UsePortableEnchantRequest is the decoded CMD 1928 (0x0788) request payload.
type UsePortableEnchantRequest struct {
	SlotA        uint32
	SlotB        uint32
	PortableSlot uint32
}

// DecodeUsePortableEnchant parses CMD 1928 (sender 0x143281a24..0x143281a70):
//
//	u32LE slotA, u32LE slotB, u32LE portableSlot (12 bytes, padded to 16B).
func DecodeUsePortableEnchant(p []byte) (UsePortableEnchantRequest, error) {
	if len(p) != 12 && len(p) != 16 {
		return UsePortableEnchantRequest{}, fmt.Errorf("invalid portable enchant request length %d", len(p))
	}
	if err := checkZeroPad(p, 12, "portable enchant"); err != nil {
		return UsePortableEnchantRequest{}, err
	}
	return UsePortableEnchantRequest{
		SlotA:        binary.LittleEndian.Uint32(p[0:4]),
		SlotB:        binary.LittleEndian.Uint32(p[4:8]),
		PortableSlot: binary.LittleEndian.Uint32(p[8:12]),
	}, nil
}

// PortableEnchantTarget describes one target updated by ACK 1928.
type PortableEnchantTarget struct {
	Slot   uint16
	Space  byte
	Amount uint32
}

// UsePortableEnchantSuccess encodes ACK 1928 success (0x143282170..0x1432822d4):
//
//	u8(1), u8(len(targets)), targets*(u16LE slot, u8 space, u32LE amount).
func UsePortableEnchantSuccess(targets []PortableEnchantTarget) []byte {
	out := make([]byte, 0, 2+7*len(targets))
	out = append(out, 1, byte(len(targets)))
	for _, t := range targets {
		out = add16(out, t.Slot)
		out = append(out, t.Space)
		out = add32(out, t.Amount)
	}
	return out
}

// UsePortableEnchantRefused encodes ACK 1928 failure: u8(0), u16LE(errCode).
func UsePortableEnchantRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// UseEnchantStoreRequest is the decoded CMD 593 (0x0251) request payload.
type UseEnchantStoreRequest struct {
	ShopOwnerWireID uint16
	Fee             uint32
	Items           []CardSlotRef
}

// DecodeUseEnchantStore parses CMD 593 (sender 0x143281887..0x143281998):
//
//	u16LE shopOwnerWireID, u32LE fee, u8 itemCount, itemCount*(u8 space, u16LE slot).
func DecodeUseEnchantStore(p []byte) (UseEnchantStoreRequest, error) {
	if len(p) < 10 {
		return UseEnchantStoreRequest{}, fmt.Errorf("use enchant store request too short: %d", len(p))
	}
	cnt := int(p[6])
	if cnt < 2 || cnt > 4 {
		return UseEnchantStoreRequest{}, fmt.Errorf("invalid use enchant store item count %d", cnt)
	}
	need := 7 + 3*cnt
	if len(p) != need && len(p) != expectedBlowfishLen(need) {
		return UseEnchantStoreRequest{}, fmt.Errorf("invalid use enchant store request length %d (need %d)", len(p), need)
	}
	if err := checkZeroPad(p, need, "use enchant store"); err != nil {
		return UseEnchantStoreRequest{}, err
	}
	req := UseEnchantStoreRequest{
		ShopOwnerWireID: binary.LittleEndian.Uint16(p[0:2]),
		Fee:             binary.LittleEndian.Uint32(p[2:6]),
		Items:           make([]CardSlotRef, 0, cnt),
	}
	off := 7
	for i := 0; i < cnt; i++ {
		req.Items = append(req.Items, CardSlotRef{
			Space: p[off],
			Slot:  binary.LittleEndian.Uint16(p[off+1 : off+3]),
		})
		off += 3
	}
	return req, nil
}

// UseEnchantStoreSuccess encodes ACK 593 success (0x1434cb810..0x1434cb922):
//
//	u8(1), u8(successBool), u32LE(cardTemplate), u8(cardUpgrade),
//	u32LE(fee), u32LE(shopEndurance), u32LE(shopLevel).
func UseEnchantStoreSuccess(ok bool, cardTemplate uint32, cardUpgrade byte, fee, shopEndurance, shopLevel uint32) []byte {
	out := make([]byte, 0, 19)
	out = append(out, 1)
	if ok {
		out = append(out, 1)
	} else {
		out = append(out, 0)
	}
	out = add32(out, cardTemplate)
	out = append(out, cardUpgrade)
	out = add32(out, fee)
	out = add32(out, shopEndurance)
	out = add32(out, shopLevel)
	return out
}

// UseEnchantStoreRefused encodes ACK 593 failure: u8(0), u16LE(errCode).
func UseEnchantStoreRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}
