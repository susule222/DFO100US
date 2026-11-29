package protocol

import (
	"encoding/binary"
	"fmt"
)

// Verified US100 NPC shop opcodes from DFO_unpacked.exe:
//   - CMD 21  (0x15, sender 0x144909d30..0x14490a235) / ACK 21  (handler 0x14349cc90): buy item from NPC shop
//   - CMD 22  (0x16, senders 0x144917ae0 & 0x144917c9b) / ACK 22 (handler 0x1434c22c0): single & batch sell items to NPC shop
//   - CMD 309 (0x135, sender 0x14315deef) / NOTI 292 (0x124, handler 0x143507fe0): query & push NPC shop buyback list
//   - CMD 310 (0x136, senders 0x144909eea & 0x14490a4f0) / ACK 310 (handler 0x1434b8650): buy back sold item from NPC shop
//   - CMD 707 (0x2c3, sender 0x14314eee0..0x14314ef1a) / ACK 707 (handler 0x1434c4590): query NPC shop purchase limits
const (
	CmdNPCShopBuy          uint16 = 21
	CmdNPCShopSell         uint16 = 22
	NotiNPCShopBuybackList uint16 = 292
	CmdNPCShopBuybackList  uint16 = 309
	CmdNPCShopBuyback      uint16 = 310
	CmdNPCShopLimits       uint16 = 707
)

// NPCShopBuyRequest is the decoded CMD 21 (0x15) payload sent at 0x14490a1c8..0x14490a235:
//   [0..3]   u32 ItemTemplate
//   [4..7]   u32 Quantity
//   [8..11]  u32 ShopID
//   [12..15] u32 NPCID
//   [16]     u8  TabIndex
type NPCShopBuyRequest struct {
	ItemTemplate uint32
	Quantity     uint32
	ShopID       uint32
	NPCID        uint32
	TabIndex     byte
}

func DecodeNPCShopBuyRequest(p []byte) (NPCShopBuyRequest, error) {
	var r NPCShopBuyRequest
	if len(p) < 17 {
		return r, fmt.Errorf("npc shop buy requires at least 17 bytes, got %d", len(p))
	}
	r.ItemTemplate = binary.LittleEndian.Uint32(p[0:4])
	r.Quantity = binary.LittleEndian.Uint32(p[4:8])
	r.ShopID = binary.LittleEndian.Uint32(p[8:12])
	r.NPCID = binary.LittleEndian.Uint32(p[12:16])
	r.TabIndex = p[16]
	return r, nil
}

// NPCShopMaterialUpdate updates the client's remaining stack count of one
// material item consumed during an NPC shop purchase (0x14349ce86..0x14349d0f8).
// Remaining == 0 removes the item from its inventory space.
type NPCShopMaterialUpdate struct {
	Template  uint32
	Remaining uint32
}

// NPCShopBuySuccess encodes ACK 21 (0x15, handler 0x14349cc90):
//   - u8  ok = 1
//   - u32 gold (primary bag gold, [0x143b1eb80]+0x98)
//   - u32 gold2 (secondary currency, [0x143b1eb60]+0x98)
//   - u32 reserved (0)
//   - u32 point (shop point / mileage counter at 0x14349cf56)
//   - 0xb1 bytes: US224 inventory row of the bought item
//   - u8  len(materials)
//   - len(materials) * (u32 template, u32 remaining)
func NPCShopBuySuccess(gold, gold2, reserved, point uint32, row [CurrentItemRecordSize]byte, materials []NPCShopMaterialUpdate) ([]byte, error) {
	const rowSize = 0xb1
	if len(materials) > 255 {
		return nil, fmt.Errorf("too many material updates: %d", len(materials))
	}
	for _, tail := range row[rowSize:] {
		if tail != 0 {
			return nil, fmt.Errorf("unsupported US224 item tail in NPCShopBuySuccess")
		}
	}
	p := make([]byte, 0, 1+16+rowSize+1+len(materials)*8)
	p = append(p, 1)
	p = add32(p, gold)
	p = add32(p, gold2)
	p = add32(p, reserved)
	p = add32(p, point)
	p = append(p, row[:rowSize]...)
	p = append(p, byte(len(materials)))
	for _, m := range materials {
		p = add32(p, m.Template)
		p = add32(p, m.Remaining)
	}
	return p, nil
}

// NPCShopBuyRefused encodes a failed ACK 21 (0x15, handler 0x14349dd8b):
//   u8 ok=0, u16 code (4=insufficient funds/material, 10=bag full, 14=limit reached).
func NPCShopBuyRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// DecodeNPCShopLimitsRequest decodes CMD 707 (0x2c3, sender 0x14314eee0): u32 npcID.
func DecodeNPCShopLimitsRequest(p []byte) (uint32, error) {
	if len(p) < 4 {
		return 0, fmt.Errorf("npc shop limits requires at least 4 bytes, got %d", len(p))
	}
	return binary.LittleEndian.Uint32(p[0:4]), nil
}

// NPCShopLimitCount is one (itemTemplate, boughtCount) pair in ACK 707.
type NPCShopLimitCount struct {
	Template uint32
	Count    uint32
}

// NPCShopLimitsSuccess encodes ACK 707 (0x2c3, handler 0x1434c4590):
//   u8 ok=1, followed by 4 count-prefixed lists of (u32 template, u32 boughtCount):
//   charAccum, acctAccum, charPeriodic, acctPeriodic.
func NPCShopLimitsSuccess(charAccum, acctAccum, charPeriodic, acctPeriodic []NPCShopLimitCount) []byte {
	lists := [][]NPCShopLimitCount{charAccum, acctAccum, charPeriodic, acctPeriodic}
	total := 1 + 4*4
	for _, l := range lists {
		total += len(l) * 8
	}
	p := make([]byte, 0, total)
	p = append(p, 1)
	for _, l := range lists {
		p = add32(p, uint32(len(l)))
		for _, item := range l {
			p = add32(p, item.Template)
			p = add32(p, item.Count)
		}
	}
	return p
}

// NPCShopSellItem is one inventory entry requested for sale in CMD 22 (0x16).
// Both single-item sell (0x144917ae0) and multi-item quick/batch sell (0x144917c9b)
// serialize each entry as: u8 Space, u16 Slot, u32 Amount, u32 Tag.
type NPCShopSellItem struct {
	Space  byte
	Slot   uint16
	Amount uint32
	Tag    uint32
}

// NPCShopSellRequest is the decoded CMD 22 (0x16) payload:
//
//	[0..3]  u32 NPCID
//	[4..7]  u32 ShopID (or 0xffffffff)
//	[8]     u8  Count
//	[9..]   Count * 11-byte NPCShopSellItem entries
type NPCShopSellRequest struct {
	NPCID  uint32
	ShopID uint32
	Items  []NPCShopSellItem
}

func DecodeNPCShopSellRequest(p []byte) (NPCShopSellRequest, error) {
	var r NPCShopSellRequest
	if len(p) < 9 {
		return r, fmt.Errorf("npc shop sell requires at least 9 bytes, got %d", len(p))
	}
	r.NPCID = binary.LittleEndian.Uint32(p[0:4])
	r.ShopID = binary.LittleEndian.Uint32(p[4:8])
	count := int(p[8])
	if count == 0 {
		return r, fmt.Errorf("npc shop sell has zero items")
	}
	need := 9 + count*11
	if len(p) < need {
		return r, fmt.Errorf("npc shop sell with %d item(s) requires %d bytes, got %d", count, need, len(p))
	}
	r.Items = make([]NPCShopSellItem, 0, count)
	off := 9
	for i := 0; i < count; i++ {
		r.Items = append(r.Items, NPCShopSellItem{
			Space:  p[off],
			Slot:   binary.LittleEndian.Uint16(p[off+1 : off+3]),
			Amount: binary.LittleEndian.Uint32(p[off+3 : off+7]),
			Tag:    binary.LittleEndian.Uint32(p[off+7 : off+11]),
		})
		off += 11
	}
	return r, nil
}

// NPCShopSoldItem is one removed/decremented slot echoed back in ACK 22 (0x16).
type NPCShopSoldItem struct {
	Space  byte
	Slot   uint16
	Amount uint32
}

// NPCShopSellSuccess encodes ACK 22 (0x16, handler 0x1434c22c0):
//
//	u8  ok = 1
//	u32 newGold
//	u32 len(sold)
//	len(sold) * (u8 Space, u16 Slot, u32 Amount)
func NPCShopSellSuccess(newGold uint32, sold []NPCShopSoldItem) []byte {
	p := make([]byte, 0, 1+8+len(sold)*7)
	p = append(p, 1)
	p = add32(p, newGold)
	p = add32(p, uint32(len(sold)))
	for _, it := range sold {
		p = append(p, it.Space)
		p = add16(p, it.Slot)
		p = add32(p, it.Amount)
	}
	return p
}

// NPCShopSellRefused encodes a failed ACK 22 (0x16, handler 0x1434c25f9):
//
//	u8  ok = 0
//	u16 code (0xeb=cannot sell item [dstr 0x7bde], 0x3c=personal shop open [0x53f], 0x16/0x04=generic error).
func NPCShopSellRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}

// NPCShopBuybackEntry is one sold item entry in NOTI 292 (0x124, handler 0x143507fe0).
type NPCShopBuybackEntry struct {
	Price uint32
	Row   [CurrentItemRecordSize]byte
}

// NPCShopBuybackList encodes NOTI 292 (0x124, handler 0x143507fe0):
//
//	u8 count
//	count * (u32 price + 0xb1-byte US224 item row)
func NPCShopBuybackList(entries []NPCShopBuybackEntry) ([]byte, error) {
	const rowSize = 0xb1
	if len(entries) > 255 {
		return nil, fmt.Errorf("too many buyback entries: %d", len(entries))
	}
	p := make([]byte, 0, 1+len(entries)*(4+rowSize))
	p = append(p, byte(len(entries)))
	for _, e := range entries {
		for _, tail := range e.Row[rowSize:] {
			if tail != 0 {
				return nil, fmt.Errorf("unsupported US224 item tail in NPCShopBuybackList")
			}
		}
		p = add32(p, e.Price)
		p = append(p, e.Row[:rowSize]...)
	}
	return p, nil
}

// NPCShopBuybackRequest is the decoded CMD 310 (0x136, senders 0x144909eea & 0x14490a4f0):
//
//	[0]    u8  Index (0-based index into the NOTI 292 buyback list)
//	[1..4] u32 NPCID
type NPCShopBuybackRequest struct {
	Index byte
	NPCID uint32
}

func DecodeNPCShopBuybackRequest(p []byte) (NPCShopBuybackRequest, error) {
	var r NPCShopBuybackRequest
	if len(p) < 5 {
		return r, fmt.Errorf("npc shop buyback requires at least 5 bytes, got %d", len(p))
	}
	r.Index = p[0]
	r.NPCID = binary.LittleEndian.Uint32(p[1:5])
	return r, nil
}

// NPCShopBuybackSuccess encodes ACK 310 (0x136, handler 0x1434b8650):
//
//	u8  ok = 1
//	u16 targetSlot
func NPCShopBuybackSuccess(slot uint16) []byte {
	return add16([]byte{1}, slot)
}

// NPCShopBuybackRefused encodes a failed ACK 310 (0x136, handler 0x1434b8925):
//
//	u8  ok = 0
//	u16 code (3=unknown item [0xb48d], 4=bag full [0xb48c], 0x46=insufficient gold [0xb48b]).
func NPCShopBuybackRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}
