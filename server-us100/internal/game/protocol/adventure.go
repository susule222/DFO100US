package protocol

import (
	"encoding/binary"
	"fmt"
)

// Binary-verified US100 (v2.24.0.124) Explorer Club / Adventure Group (探索者俱乐部 J) packet IDs
// recovered from DFO_unpacked.exe (0x141fa6700, 0x142854350, 0x1400090db, 0x1434d0567).
const (
	// Core Explorer Club (CAdventureManager @ 0x141fa6700)
	NotiAdventureOverview        uint16 = 1331 // 0x533 (0x141fac2c0): full AdventurerInfo + club name restore
	NotiAdventureLevelExp        uint16 = 1337 // 0x539 (0x141fad500): club level/exp + growth capsule exp update
	NotiAdventureShopToast       uint16 = 1343 // 0x53f (0x141fad890): Honor Crystal / Adventure Coin gain toast
	CmdAdventureOverview         uint16 = 1395 // 0x573 (0x141fa2c40): request/ack Explorer Club overview (u16 actor)
	CmdAdventureShopBuy          uint16 = 1406 // 0x57e (0x141fa2600): buy item from Explorer Club Shop (u8 shop, u32 item, u32 count)
	CmdAdventureClubNameSet      uint16 = 1430 // 0x596 (0x1434c73b0): set/change Explorer Club name (str)
	CmdAdventureClubNameCheck    uint16 = 1431 // 0x597 (0x143498c70): check/create Explorer Club name (str, str, u8)
	CmdAdventureCollectionQuery  uint16 = 1468 // 0x5bc (0x141fa29d0): query Character Collection group
	CmdAdventureCollectionUpdate uint16 = 1469 // 0x5bd (0x141fa4360): select/update Character Collection slot
	CmdAdventureCollectionClear  uint16 = 1470 // 0x5be (0x141fa2bc0): clear Character Collection slot
	CmdAdventureCapsuleClaim     uint16 = 1491 // 0x5d3 (0x141fa2850): claim Growth Capsule EXP (u8 count)
	CmdAdventureSpecialShopBuy   uint16 = 1803 // 0x70b (0x141fa2900): buy item from Adventure Special Shop (u32 item)
	CmdAdventureSpecialShopQuery uint16 = 1804 // 0x70c (0x1400fd0e0): open/query Adventure Special Shop
	NotiAdventureSpecialShop     uint16 = 1884 // 0x75c (0x141fad740): Adventure Special Shop state

	// Weekly Dungeon Info & Character Order (0x141faec6d / 0x141faf335)
	CmdAdventureCharOrder    uint16 = 782 // 0x30e (0x1434bf9b0): character list order sync
	CmdAdventureWeeklyConfig uint16 = 783 // 0x30f (0x141faf335): save 5 pinned weekly dungeon column IDs

	// Squad / Elite Characters (0x1400090db..0x14000914b)
	CmdSquadSave  uint16 = 1718 // 0x6b6 (0x141199c90): save elite squad slots
	CmdSquadQuery uint16 = 1810 // 0x712 (0x141199de0): query elite squad
	NotiSquadSync uint16 = 1889 // 0x761 (0x14119aa70): refresh Squad tab UI in window 0x199

	// Arad Adventure / Expedition tab (0x142854350)
	// Note: 1438 is CmdStoryDigestUpdate (cinematics.go), NOT an Explorer Club command.
	CmdAdventureExpeditionSet  uint16 = 1452 // 0x5ac (0x142856970): party/expedition ack
	CmdAdventureExpeditionRun  uint16 = 1453 // 0x5ad (0x142855fc0): run/claim expedition
	CmdAdventureExpeditionAct  uint16 = 1460 // 0x5b4 (0x142855820): adventure action
	CmdAdventureExpeditionEnd  uint16 = 1461 // 0x5b5 (0x142855ed0): adventure end
	CmdAdventureExpeditionSync uint16 = 1700 // 0x6a4 (0x142857d90): adventure sync
)

// Exact binary struct sizes verified from DFO_unpacked.exe:
//   AdventurerInfo: 0x2574 bytes (0x141fa0930 + 0x141fae0e0..0x141fae604)
//   CollectionEntry: 0x34 (52) bytes (0x141fa0fe0)
//   LevelExpBlob: 0x28 (40) bytes (0x141fad500..0x141fad651)
const (
	AdventurerInfoBlobSize      = 0x2574
	AdventureCollectionSlotSize = 0x34
	AdventureCollectionMaxSlots = 100
	AdventureShopSlotCount      = 5
	AdventureShopBuyMaxEntries  = 512
	AdventureMarkerMaxSlots     = 20
	AdventureLevelExpBlobSize   = 0x28
)

// AdventureCollectionEntry encodes one 52-byte (0x34) Character Collection entry
// decoded by 0x141fa0fe0.
type AdventureCollectionEntry struct {
	Job       int8
	GrowType  int8
	Level     uint32
	CharID    uint32
	Name      string
	Awakening uint8
	SubLevel  uint16
	Extra     uint32
}

func EncodeAdventureCollectionEntry(e AdventureCollectionEntry) [AdventureCollectionSlotSize]byte {
	var b [AdventureCollectionSlotSize]byte
	b[0] = byte(e.Job)
	b[1] = byte(e.GrowType)
	binary.LittleEndian.PutUint32(b[4:8], e.Level)
	binary.LittleEndian.PutUint32(b[8:12], e.CharID)
	name := []byte(e.Name)
	if len(name) > 29 {
		name = name[:29]
	}
	copy(b[12:42], name)
	b[42] = e.Awakening
	subLv := e.SubLevel
	if subLv == 0 {
		subLv = uint16(e.Level)
	}
	binary.LittleEndian.PutUint16(b[44:46], subLv)
	binary.LittleEndian.PutUint32(b[48:52], e.Extra)
	return b
}

// AdventureShopBalance represents one of the 5 shop currency slots at
// AdventurerInfo+0x1498 (shopIdx 0 = Honor Crystal / 骁勇结晶, shopIdx 3 = Adventure Coin / 冒险硬币).
type AdventureShopBalance struct {
	Points uint32
	Exp    uint32
}

// AdventureShopPurchase records how many times an account has purchased an
// Explorer Club shop item (stored at AdventurerInfo+0x14c0, up to 512 pairs).
type AdventureShopPurchase struct {
	ItemTemplate uint32
	BoughtCount  uint32
}

// AdventureOverview is the full Explorer Club state payload encoded into
// NOTI 1331 (0x141fac2c0) and ACK 1395 (0x141fa2c40).
type AdventureOverview struct {
	ActorID              uint16
	CreatedDate          uint32 // YYYYMMDD
	Flags                [4]byte
	ExtraU32             uint32
	ClubName             string // max 16 bytes (0x141fa2d6f: maxLen 0x11)
	ClubLevel            uint32 // 1..50
	ClubExp              uint64
	Collection           []AdventureCollectionEntry
	Shops                [AdventureShopSlotCount]AdventureShopBalance
	Purchases            []AdventureShopPurchase
	Markers              [AdventureMarkerMaxSlots][3]byte
	GrowthCapsuleExp     uint64
	GrowthCapsuleClaimed uint32
}

// EncodeAdventurerInfoBlob builds the exact 0x2574-byte (9,588-byte) AdventurerInfo
// C++ struct read via 0x144e6eda0 in NOTI 1331 and ACK 1395.
func EncodeAdventurerInfoBlob(o AdventureOverview) []byte {
	blob := make([]byte, AdventurerInfoBlobSize)
	lvl := o.ClubLevel
	if lvl == 0 {
		lvl = 1
	}
	binary.LittleEndian.PutUint32(blob[0x0000:0x0004], lvl)
	binary.LittleEndian.PutUint64(blob[0x0008:0x0010], o.ClubExp)

	colCount := len(o.Collection)
	if colCount > AdventureCollectionMaxSlots {
		colCount = AdventureCollectionMaxSlots
	}
	binary.LittleEndian.PutUint16(blob[0x0044:0x0046], uint16(colCount))
	for i := 0; i < colCount; i++ {
		slot := EncodeAdventureCollectionEntry(o.Collection[i])
		off := 0x0048 + i*AdventureCollectionSlotSize
		copy(blob[off:off+AdventureCollectionSlotSize], slot[:])
	}

	// 5 shop balance slots at +0x1498 (shopIdx 0..4, 8 bytes each: u32 points, u32 exp).
	for i := 0; i < AdventureShopSlotCount; i++ {
		off := 0x1498 + i*8
		binary.LittleEndian.PutUint32(blob[off:off+4], o.Shops[i].Points)
		binary.LittleEndian.PutUint32(blob[off+4:off+8], o.Shops[i].Exp)
	}

	// Up to 512 shop purchase count pairs at +0x14c0 ({u32 itemTemplate, u32 boughtCount}).
	pCount := len(o.Purchases)
	if pCount > AdventureShopBuyMaxEntries {
		pCount = AdventureShopBuyMaxEntries
	}
	for i := 0; i < pCount; i++ {
		off := 0x14c0 + i*8
		binary.LittleEndian.PutUint32(blob[off:off+4], o.Purchases[i].ItemTemplate)
		binary.LittleEndian.PutUint32(blob[off+4:off+8], o.Purchases[i].BoughtCount)
	}

	// 20 collection slot markers at +0x24c0 (default index 0..19 per 0x141fae5b0).
	for i := 0; i < AdventureMarkerMaxSlots; i++ {
		off := 0x24c0 + i*3
		m := o.Markers[i]
		if m == ([3]byte{}) {
			m[0] = byte(i)
		}
		copy(blob[off:off+3], m[:])
	}

	// Growth Capsule accumulated EXP and claimed count (+0x2500, +0x2508).
	binary.LittleEndian.PutUint64(blob[0x2500:0x2508], o.GrowthCapsuleExp)
	binary.LittleEndian.PutUint32(blob[0x2508:0x250c], o.GrowthCapsuleClaimed)
	return blob
}

// AdventureOverviewBody encodes the shared body of NOTI 1331 (0x141fac2c0) and
// ACK 1395 (0x141fa2c40, after the leading result=1 byte).
func AdventureOverviewBody(o AdventureOverview) []byte {
	blob := EncodeAdventurerInfoBlob(o)
	nameBytes := []byte(o.ClubName)
	if len(nameBytes) > 16 {
		nameBytes = nameBytes[:16]
	}
	p := make([]byte, 0, 14+4+len(blob)+4+len(nameBytes)+9)
	p = add16(p, o.ActorID)
	p = add32(p, o.CreatedDate)
	p = append(p, o.Flags[0], o.Flags[1], o.Flags[2], o.Flags[3])
	p = add32(p, o.ExtraU32)
	// READ_BLOB (0x144e6eda0): u32 len + len bytes. Must be > 0 so 0x144f2bc60 succeeds.
	p = add32(p, uint32(len(blob)))
	p = append(p, blob...)
	// READ_STR (0x144e6eec0, maxLen=0x11): u32 len + bytes.
	p = add32(p, uint32(len(nameBytes)))
	p = append(p, nameBytes...)
	// Detail map count (u16 = 0), trailing u32, u16, u8.
	p = add16(p, 0)
	p = add32(p, 0)
	p = add16(p, 0)
	p = append(p, 0)
	return p
}

// AdventureOverviewAck encodes ACK 1395 (type=1, id=1395).
func AdventureOverviewAck(o AdventureOverview) []byte {
	body := AdventureOverviewBody(o)
	p := make([]byte, 1+len(body))
	p[0] = 1
	copy(p[1:], body)
	return p
}

// AdventureLevelExpUpdate encodes NOTI 1337 (0x141fad500): live Club Level/EXP
// and Growth Capsule EXP update.
func AdventureLevelExpUpdate(actorID uint16, clubLevel uint32, clubExp, nextLevelExp, capsuleExp uint64, capsuleClaimed uint32, flags [4]byte) []byte {
	var blob [AdventureLevelExpBlobSize]byte
	if clubLevel == 0 {
		clubLevel = 1
	}
	binary.LittleEndian.PutUint32(blob[0x00:0x04], clubLevel)
	binary.LittleEndian.PutUint64(blob[0x08:0x10], clubExp)
	binary.LittleEndian.PutUint64(blob[0x10:0x18], nextLevelExp)
	binary.LittleEndian.PutUint64(blob[0x18:0x20], capsuleExp)
	binary.LittleEndian.PutUint32(blob[0x20:0x24], capsuleClaimed)

	p := make([]byte, 0, 2+4+len(blob)+4)
	p = add16(p, actorID)
	p = add32(p, uint32(len(blob)))
	p = append(p, blob[:]...)
	p = append(p, flags[0], flags[1], flags[2], flags[3])
	return p
}

// AdventureShopToast encodes NOTI 1343 (0x141fad890): chat notification when
// earning Honor Crystals (shopIdx=0) or Adventure Coins (shopIdx=3).
func AdventureShopToast(oldPoint, newPoint uint32, shopIdx byte) []byte {
	p := make([]byte, 0, 9)
	p = add32(p, oldPoint)
	p = add32(p, newPoint)
	p = append(p, shopIdx)
	return p
}

type AdventureSpecialShopItem struct {
	ItemTemplate uint32
	BoughtCount  uint32
	ShopIdx      uint32
}

// AdventureSpecialShopState encodes NOTI 1884 (0x141fad740).
func AdventureSpecialShopState(enabled bool, points uint32, items []AdventureSpecialShopItem) []byte {
	p := make([]byte, 0, 12+len(items)*12)
	var flag uint32
	if enabled {
		flag = 1
	}
	p = add32(p, flag)
	p = add32(p, points)
	p = add32(p, uint32(len(items)))
	for _, it := range items {
		p = add32(p, it.ItemTemplate)
		p = add32(p, it.BoughtCount)
		p = add32(p, it.ShopIdx)
	}
	return p
}

func encodeAdventureString(s string, maxLen int) []byte {
	b := []byte(s)
	if len(b) > maxLen {
		b = b[:maxLen]
	}
	p := add32(make([]byte, 0, 4+len(b)), uint32(len(b)))
	return append(p, b...)
}

func decodeAdventureString(p []byte) (string, []byte, error) {
	if len(p) < 4 {
		return "", nil, fmt.Errorf("short adventure string header: %d", len(p))
	}
	n := int(binary.LittleEndian.Uint32(p[0:4]))
	if n < 0 || 4+n > len(p) {
		return "", nil, fmt.Errorf("invalid adventure string length %d (have %d)", n, len(p)-4)
	}
	return string(p[4 : 4+n]), p[4+n:], nil
}

// AdventureClubNameAck encodes ACK 1430 (0x1434c73b0): u8 1 + length-prefixed club name (<=16B).
func AdventureClubNameAck(name string) []byte {
	return append([]byte{1}, encodeAdventureString(name, 16)...)
}

// AdventureClubNameCheckAck encodes ACK 1431 (0x143498c70): u8 1 + club name + u8 flag.
func AdventureClubNameCheckAck(name string, flag byte) []byte {
	p := append([]byte{1}, encodeAdventureString(name, 16)...)
	return append(p, flag)
}

type AdventureCollectionGroup struct {
	GroupID byte
	Entries []AdventureCollectionEntry
}

// AdventureCollectionQueryAck encodes ACK 1468 (0x141fa29d0).
func AdventureCollectionQueryAck(groups []AdventureCollectionGroup) []byte {
	if len(groups) > 255 {
		groups = groups[:255]
	}
	p := []byte{1, byte(len(groups))}
	for _, g := range groups {
		entries := g.Entries
		if len(entries) > 255 {
			entries = entries[:255]
		}
		p = append(p, g.GroupID, byte(len(entries)))
		for _, e := range entries {
			slot := EncodeAdventureCollectionEntry(e)
			p = append(p, slot[:]...)
		}
	}
	return p
}

// AdventureCollectionUpdateAck encodes ACK 1469 (0x141fa4360): u8 1 + blob(3B) + blob(52B).
func AdventureCollectionUpdateAck(marker [3]byte, entry AdventureCollectionEntry) []byte {
	slot := EncodeAdventureCollectionEntry(entry)
	p := make([]byte, 0, 1+4+3+4+len(slot))
	p = append(p, 1)
	p = add32(p, 3)
	p = append(p, marker[0], marker[1], marker[2])
	p = add32(p, uint32(len(slot)))
	p = append(p, slot[:]...)
	return p
}

// DecodeAdventureShopBuy decodes CMD 1406 (0x141fae6dc): u8 shopIdx, u32 itemID, u32 count.
func DecodeAdventureShopBuy(p []byte) (shopIdx byte, itemID, count uint32, err error) {
	if len(p) < 9 {
		return 0, 0, 0, fmt.Errorf("short CMD 1406 payload: %d", len(p))
	}
	return p[0], binary.LittleEndian.Uint32(p[1:5]), binary.LittleEndian.Uint32(p[5:9]), nil
}

// DecodeAdventureClubNameSet decodes CMD 1430 (0x141c89506): u32 len + bytes.
func DecodeAdventureClubNameSet(p []byte) (string, error) {
	name, _, err := decodeAdventureString(p)
	return name, err
}

// DecodeAdventureClubNameCheck decodes CMD 1431 (0x141c8a023): str name, str ?, u8 ?.
func DecodeAdventureClubNameCheck(p []byte) (string, error) {
	name, _, err := decodeAdventureString(p)
	return name, err
}

// DecodeAdventureCollectionQuery decodes CMD 1468 (0x141fadedc): u8 group, u8 slot.
func DecodeAdventureCollectionQuery(p []byte) (group, slot byte, err error) {
	if len(p) < 2 {
		return 0, 0, fmt.Errorf("short CMD 1468 payload: %d", len(p))
	}
	return p[0], p[1], nil
}

// DecodeAdventureCollectionUpdate decodes CMD 1469 (0x141fae04b): u8 group, u32 charID, u8 slot, u8 flag.
func DecodeAdventureCollectionUpdate(p []byte) (group byte, charID uint32, slot, flag byte, err error) {
	if len(p) < 7 {
		return 0, 0, 0, 0, fmt.Errorf("short CMD 1469 payload: %d", len(p))
	}
	return p[0], binary.LittleEndian.Uint32(p[1:5]), p[5], p[6], nil
}

// DecodeAdventureCollectionClear decodes CMD 1470 (0x141fadf8f): u8 group, u8 slot.
func DecodeAdventureCollectionClear(p []byte) (group, slot byte, err error) {
	if len(p) < 2 {
		return 0, 0, fmt.Errorf("short CMD 1470 payload: %d", len(p))
	}
	return p[0], p[1], nil
}

// DecodeAdventureCapsuleClaim decodes CMD 1491 (0x141fae75e): u8 count.
func DecodeAdventureCapsuleClaim(p []byte) (byte, error) {
	if len(p) < 1 {
		return 0, fmt.Errorf("short CMD 1491 payload: %d", len(p))
	}
	return p[0], nil
}

// DecodeAdventureSpecialShopBuy decodes CMD 1803 (0x141fae67c): u32 itemID.
func DecodeAdventureSpecialShopBuy(p []byte) (uint32, error) {
	if len(p) < 4 {
		return 0, fmt.Errorf("short CMD 1803 payload: %d", len(p))
	}
	return binary.LittleEndian.Uint32(p[0:4]), nil
}

// DecodeAdventureWeeklyConfig decodes CMD 783 (0x141faf345): 5 weekly dungeon column IDs.
func DecodeAdventureWeeklyConfig(p []byte) ([5]byte, error) {
	var cols [5]byte
	if len(p) < 5 {
		return cols, fmt.Errorf("short CMD 783 payload: %d", len(p))
	}
	copy(cols[:], p[:5])
	return cols, nil
}

// SquadSlot represents one slot entry read by NOTI 1889 (0x1411a03d0).
type SquadSlot struct {
	SlotIdx  byte
	SlotType uint16 // 1..3 valid, 0 clears
}

// SquadSyncPayload encodes NOTI 1889 (0x14119aa70 -> 0x1411a03d0):
// u8 count1 + count1*(u8 idx, u16 type) + u8 count2 + count2*(u8 idx, u16 type).
func SquadSyncPayload(primary, secondary []SquadSlot) []byte {
	if len(primary) > 255 {
		primary = primary[:255]
	}
	if len(secondary) > 255 {
		secondary = secondary[:255]
	}
	p := make([]byte, 0, 2+len(primary)*3+len(secondary)*3)
	p = append(p, byte(len(primary)))
	for _, s := range primary {
		p = append(p, s.SlotIdx)
		p = add16(p, s.SlotType)
	}
	p = append(p, byte(len(secondary)))
	for _, s := range secondary {
		p = append(p, s.SlotIdx)
		p = add16(p, s.SlotType)
	}
	return p
}

// AdventureExpeditionRunAck encodes ACK 1453 (0x142855fc0): u8 1 + u32 value.
func AdventureExpeditionRunAck(val uint32) []byte {
	p := make([]byte, 1, 5)
	p[0] = 1
	return add32(p, val)
}

// AdventureExpeditionSyncAck encodes ACK 1700 (0x142857d90): u8 1 + u8 state.
func AdventureExpeditionSyncAck(state byte) []byte {
	return []byte{1, state}
}
