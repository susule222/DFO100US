package protocol

import (
	"encoding/binary"
	"fmt"
)

// Title Book wire constants verified in DFO_unpacked.exe:
//   - GetInventorySpaceByID (0x143a74bec..0x143a74c2f): spaces 0x12..0x16 (18..22) map to g_TitleBookSpaces[0..4] (0x149788e70).
//   - NOTI 345 (0x159, 0x1434edb80): Title Book quests sync (u32 count + N*(u32 qid, 3*u16 rem) + 4*u32 recent).
//   - NOTI 346 (0x15a, 0x1434ed710): Title Book unlock & grant (u32 qid, u32 tab, u32 slot, u32 itemID, u16 upgrade).
//   - CMD/ACK 404 (0x194, 0x1434c5d00): Move title from bag/worn into Title Book.
//   - CMD/ACK 405 (0x195, 0x1434c52f0): Equip title from Title Book to worn slot 13 or release to bag.
//   - CMD/ACK 409 (0x199, 0x143499480): Title Book quest progress increment.
//   - CMD/ACK 560 (0x230, 0x14258a1d0): Set/clear Title Skin animation.
const (
	TitleBookSpaceBase byte = 18 // 0x12..0x16
	TitleBookTabCount       = 5
	WornTitleSlot      uint16 = 13 // 0x0d ([title name])

	NotiTitleBookQuests uint16 = 345 // 0x159
	NotiTitleBookUnlock uint16 = 346 // 0x15a

	CmdTitleBookInsert        uint16 = 404 // 0x194
	CmdTitleBookTake          uint16 = 405 // 0x195
	CmdTitleBookQuestProgress uint16 = 409 // 0x199
	CmdTitleBookSkin          uint16 = 560 // 0x230
)

type TitleBookQuestEntry struct {
	QuestID uint32
	Rem     [3]uint16
}

type TitleBookMoveRequest struct {
	InvSpace uint32
	InvSlot  uint32
	ItemID   uint32
	TabIdx   uint32
	SlotIdx  uint32
}

type TitleBookQuestProgressRequest struct {
	QuestID uint32
	Delta   [3]uint16
}

// US224TitleBookSpaceRestore encodes NOTI 13 for Title Book storage tab 0..4 (space 18..22):
// u8 space, u16 count, count * 0xb1 bytes (0x1434fc378..0x1434fc40e).
func US224TitleBookSpaceRestore(tab byte, rows [][CurrentItemRecordSize]byte) ([]byte, error) {
	if tab >= TitleBookTabCount {
		return nil, fmt.Errorf("titlebook tab %d out of range", tab)
	}
	return us224OrdinaryList([]byte{TitleBookSpaceBase + tab}, rows)
}

// US224TitleBookSpaceUpdate encodes NOTI 14 for live updates to Title Book tab 0..4 (space 18..22).
func US224TitleBookSpaceUpdate(tab byte, rows [][CurrentItemRecordSize]byte) ([]byte, error) {
	if tab >= TitleBookTabCount {
		return nil, fmt.Errorf("titlebook tab %d out of range", tab)
	}
	return us224OrdinaryList([]byte{TitleBookSpaceBase + tab}, rows)
}

// TitleBookQuestsNoti encodes NOTI 345 (0x159, handler 0x1434edb80):
// u32 count, count * (u32 questID, u16 rem0, u16 rem1, u16 rem2), 4 * u32 recentQuestIDs.
func TitleBookQuestsNoti(entries []TitleBookQuestEntry, recent [4]uint32) []byte {
	p := make([]byte, 0, 4+len(entries)*10+16)
	p = add32(p, uint32(len(entries)))
	for _, e := range entries {
		p = add32(p, e.QuestID)
		p = add16(p, e.Rem[0])
		p = add16(p, e.Rem[1])
		p = add16(p, e.Rem[2])
	}
	for _, qid := range recent {
		p = add32(p, qid)
	}
	return p
}

// TitleBookUnlockNoti encodes NOTI 346 (0x15a, handler 0x1434ed710, 18 bytes):
// u32 questID, u32 tabIdx, u32 slotIdx, u32 itemID, u16 upgrade.
func TitleBookUnlockNoti(questID, tabIdx, slotIdx, itemID uint32, upgrade uint16) []byte {
	p := make([]byte, 0, 18)
	p = add32(p, questID)
	p = add32(p, tabIdx)
	p = add32(p, slotIdx)
	p = add32(p, itemID)
	p = add16(p, upgrade)
	return p
}

// DecodeTitleBookMove decodes CMD 404 (0x194) and CMD 405 (0x195):
// u32 invSpace, u32 invSlot, u32 itemID, u32 tabIdx, u32 slotIdx (+ Blowfish zero padding).
func DecodeTitleBookMove(p []byte) (TitleBookMoveRequest, error) {
	if len(p) != 20 && len(p) != 24 {
		return TitleBookMoveRequest{}, fmt.Errorf("titlebook move requires 20 or 24 bytes, got %d", len(p))
	}
	for _, b := range p[20:] {
		if b != 0 {
			return TitleBookMoveRequest{}, fmt.Errorf("unexpected titlebook move padding")
		}
	}
	return TitleBookMoveRequest{
		InvSpace: binary.LittleEndian.Uint32(p[0:4]),
		InvSlot:  binary.LittleEndian.Uint32(p[4:8]),
		ItemID:   binary.LittleEndian.Uint32(p[8:12]),
		TabIdx:   binary.LittleEndian.Uint32(p[12:16]),
		SlotIdx:  binary.LittleEndian.Uint32(p[16:20]),
	}, nil
}

// TitleBookMoveSuccess encodes ACK 404/405 success (17 bytes):
// u8 1, u32 invSpace, u32 invSlot, u32 tabIdx, u32 slotIdx.
func TitleBookMoveSuccess(invSpace, invSlot, tabIdx, slotIdx uint32) []byte {
	p := make([]byte, 0, 17)
	p = append(p, 1)
	p = add32(p, invSpace)
	p = add32(p, invSlot)
	p = add32(p, tabIdx)
	p = add32(p, slotIdx)
	return p
}

// TitleBookMoveRefused encodes ACK 404/405 failure (11 bytes, verified at 0x1434c601e / 0x1434c56f9):
// u8 0, u16 code, u32 invSpace, u32 tabIdx.
func TitleBookMoveRefused(code uint16, invSpace, tabIdx uint32) []byte {
	p := make([]byte, 0, 11)
	p = add16([]byte{0}, code)
	p = add32(p, invSpace)
	p = add32(p, tabIdx)
	return p
}

// DecodeTitleBookQuestProgress decodes CMD 409 (0x199, senders 0x1431b3f81 & 0x1431b42a6):
// u32 questID, u16 delta0, u16 delta1, u16 delta2 (+ Blowfish zero padding).
func DecodeTitleBookQuestProgress(p []byte) (TitleBookQuestProgressRequest, error) {
	if len(p) != 10 && len(p) != 16 {
		return TitleBookQuestProgressRequest{}, fmt.Errorf("titlebook quest progress requires 10 or 16 bytes, got %d", len(p))
	}
	for _, b := range p[10:] {
		if b != 0 {
			return TitleBookQuestProgressRequest{}, fmt.Errorf("unexpected titlebook quest progress padding")
		}
	}
	return TitleBookQuestProgressRequest{
		QuestID: binary.LittleEndian.Uint32(p[0:4]),
		Delta: [3]uint16{
			binary.LittleEndian.Uint16(p[4:6]),
			binary.LittleEndian.Uint16(p[6:8]),
			binary.LittleEndian.Uint16(p[8:10]),
		},
	}, nil
}

// TitleBookQuestProgressSuccess encodes ACK 409 success (11 bytes, handler 0x143499480):
// u8 1, u32 questID, u16 rem0, u16 rem1, u16 rem2.
func TitleBookQuestProgressSuccess(questID uint32, rem [3]uint16) []byte {
	p := make([]byte, 0, 11)
	p = append(p, 1)
	p = add32(p, questID)
	p = add16(p, rem[0])
	p = add16(p, rem[1])
	p = add16(p, rem[2])
	return p
}

// TitleBookQuestProgressRefused encodes ACK 409 failure (7 bytes, handler 0x1434994da):
// u8 0, u16 code, u32 questID.
func TitleBookQuestProgressRefused(code uint16, questID uint32) []byte {
	p := make([]byte, 0, 7)
	p = add16([]byte{0}, code)
	p = add32(p, questID)
	return p
}

// DecodeTitleBookSkin decodes CMD 560 (0x230): u32 titleItemID (+ Blowfish zero padding).
func DecodeTitleBookSkin(p []byte) (uint32, error) {
	if len(p) != 4 && len(p) != 8 {
		return 0, fmt.Errorf("titlebook skin requires 4 or 8 bytes, got %d", len(p))
	}
	for _, b := range p[4:] {
		if b != 0 {
			return 0, fmt.Errorf("unexpected titlebook skin padding")
		}
	}
	return binary.LittleEndian.Uint32(p[0:4]), nil
}

// TitleBookSkinSuccess encodes ACK 560 success (5 bytes, handler 0x14258a1d0): u8 1, u32 titleItemID.
func TitleBookSkinSuccess(titleItemID uint32) []byte {
	return add32([]byte{1}, titleItemID)
}

// TitleBookSkinRefused encodes ACK 560 failure (3 bytes): u8 0, u16 code.
func TitleBookSkinRefused(code uint16) []byte {
	return add16([]byte{0}, code)
}
