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
	NotiAdventureClubName        uint16 = 1363 // 0x553 (0x143508550): sync Explorer Club name on select screen; empty name opens Window 0x7c2
	CmdAdventureOverview         uint16 = 1395 // 0x573 (0x141fa2c40): request/ack Explorer Club overview (u16 actor)
	CmdAdventureShopBuy          uint16 = 1406 // 0x57e (0x141fa2600): buy item from Explorer Club Shop (u8 shop, u32 item, u32 count)
	CmdAdventureClubNameSet      uint16 = 1430 // 0x596 (0x1434c73b0): set/change Explorer Club name (str)
	CmdAdventureClubNameCheck    uint16 = 1431 // 0x597 (0x143498c70): check/create Explorer Club name (str, str, u8)
	CmdAdventureClubNameValidate uint16 = 1436 // 0x59c (0x1434b9fc0): validate Explorer Club name from Window 0x7c2 (str)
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
	CmdSquadSave    uint16 = 1718 // 0x6b6 (0x141199c90): save elite squad slots (0x213 bytes)
	CmdSquadQuery   uint16 = 1810 // 0x712 (0x141199de0): query elite squad
	NotiSquadMember uint16 = 1887 // 0x75f (0x14119ab80): elite squad member update
	NotiSquadClear  uint16 = 1888 // 0x760 (0x14119ab00): clear elite squad map before sync
	NotiSquadSync   uint16 = 1889 // 0x761 (0x14119aa70): refresh Squad tab UI in window 0x199

	// Explorer Club Achievements & Main Challenge (0x140773c3f..0x140779010)
	CmdAdventureAchievementClaim   uint16 = 1982 // 0x7be (0x140777b30): claim achievement/challenge reward
	CmdAdventureMainChallengeSet   uint16 = 1983 // 0x7bf (0x1407784e0): pin/set Main Challenge on Tab 1
	NotiAdventureAchievements      uint16 = 2175 // 0x87f (0x140778540): local account achievements/challenges sync
	NotiAdventureAchievementsOther uint16 = 2176 // 0x880 (0x140778560): inspected player achievements sync
	NotiAdventureAchievementStage  uint16 = 2177 // 0x881 (0x140779010): achievement stage/point toast

	// Arad Adventure 2020 (Tab 5: 冒险 — 佣兵/冒险团出征/讨伐战, 0x140f9..0x140fb & 0x140b7..)
	CmdAradAdventureBattleStart    uint16 = 1793 // 0x701 (0x140f9f6e0): start adventure dungeon/battle
	CmdAradAdventureBattleClaim    uint16 = 1794 // 0x702 (0x140f9efd0): claim adventure battle reward
	CmdAradAdventurePartySet       uint16 = 1795 // 0x703 (0x140fa7105): set expedition/adventure party
	CmdAradAdventureFormation      uint16 = 1798 // 0x706 (0x140fa6d67): save 0x49-byte party formation
	CmdAradAdventureMercRecruit    uint16 = 1799 // 0x707 (0x140f9eee0): recruit/rename mercenary
	CmdAradAdventureModeToggle     uint16 = 1800 // 0x708 (0x140f9eb50): query/toggle adventure mode
	CmdAradAdventureAction1        uint16 = 1801 // 0x709 (0x140fa722d): mercenary summon (ruby_1/ruby_10/gold_10)
	CmdAradAdventureMercSummon     uint16 = CmdAradAdventureAction1
	CmdAradAdventureAction2        uint16 = 1802 // 0x70a (0x140f9f960): adventure cancel/action
	CmdAradAdventureRewardClaim    uint16 = 1805 // 0x70d (0x140f9f870): claim adventure reward
	CmdAradAdventureTutorial       uint16 = 1832 // 0x728 (0x140b7e77d): complete/ack adventure tutorial
	CmdAradAdventureSubjugDispatch uint16 = 1833 // 0x729 (0x140fa6f40 / 0x140f9f590): start/dispatch subjugation (0x68 bytes)
	CmdAradAdventureSubjugStop     uint16 = 1834 // 0x72a (0x140f9f7f0): stop subjugation/expedition slot
	CmdAradAdventureSubjugClaim    uint16 = 1835 // 0x72b (0x140f9f420): claim completed subjugation/expedition
	CmdAradAdventureSubjugStart    uint16 = 1836 // 0x72c (0x140f9ebb0): mercenary manage action in window 0x7f6
	CmdAradAdventureSync           uint16 = 1876 // 0x754 (0x140f9fab1): request Arad Adventure state refresh
	NotiAradAdventureTutorial      uint16 = 1873 // 0x751 (0x140b7d8d0): adventure tutorial state (u32 + u8)
	NotiAradAdventureAbilities     uint16 = 1878 // 0x756 (0x140f9fe90): ability enhancement remaining points (u32) + 4*i16 levels (12B)
	NotiAradAdventurePresets       uint16 = 1879 // 0x757 (0x140f9fcb0): preset party list (u32 count + count*0x49B)
	NotiAradAdventureCharList      uint16 = 1880 // 0x758 (0x140f9ff00): account character roster (u32 mode + u32 count + count*0x45B)
	NotiAradAdventureRegions       uint16 = 1881 // 0x759 (0x140fa0690): Arad Adventure regions, daily limit count, and 3 recommended traits per region
	NotiAradAdventureMercList      uint16 = 1882 // 0x75a (0x140fa0bd0): mercenary roster (u32 mode + u32 count + count*0x45B)
	NotiAradAdventureSummonInfo    uint16 = 1883 // 0x75b (0x140fa0b10): grow capsules, weekly gold count, first-free flag (11B)
	NotiAradAdventureNotice        uint16 = 1894 // 0x766 (0x140b7e150): adventure notice flag (u8)
	NotiAradAdventureBoard         uint16 = 1969 // 0x7b1 (0x140f9faf0): adventure/subjugation board (u32 + 0x1f50B)
	NotiAradAdventureMercs         uint16 = 1970 // 0x7b2 (0x140f9fbe0): mercenary/dungeon entrance table (0x800B)
	NotiAradAdventureRefresh       uint16 = 2039 // 0x7f7 (0x140f9fa50): server refresh trigger prompting CMD 1876
	NotiSquadDetail                uint16 = 1762 // 0x6e2 (0x14119a070): squad formation detail table (u8 + N*0x213B)

	// Legacy Arad Adventure / Expedition tab (0x142854350)
	// Note: 1438 is CmdStoryDigestUpdate (cinematics.go), NOT an Explorer Club command.
	CmdAdventureExpeditionSet  uint16 = 1452 // 0x5ac (0x142856970): party/expedition ack
	CmdAdventureExpeditionRun  uint16 = 1453 // 0x5ad (0x142855fc0): run/claim expedition
	CmdAdventureExpeditionAct  uint16 = 1460 // 0x5b4 (0x142855820): adventure action
	CmdAdventureExpeditionEnd  uint16 = 1461 // 0x5b5 (0x142855ed0): adventure end
	CmdAdventureExpeditionSync uint16 = 1700 // 0x6a4 (0x142857d90): adventure sync
)

// Exact binary struct sizes verified from DFO_unpacked.exe:
//
//	AdventurerInfo: 0x2574 bytes (0x141fa0930 + 0x141fae0e0..0x141fae604)
//	CollectionEntry: 0x34 (52) bytes (0x141fa0fe0)
//	LevelExpBlob: 0x28 (40) bytes (0x141fad500..0x141fad651)
//	DetailEntryBlob: 0x81 (129) bytes (0x141fa2da0..0x141fa2f82)
//	AradAdventureBoard: 0x1f50 (2 * 0xfa8) bytes (0x140f9faf0)
//	AradAdventureMercs: 0x800 (256 * 8) bytes (0x140f9fbe0)
//	SquadSaveBlob: 0x213 (531) bytes (0x14119bd10 / 0x1411a19ec)
const (
	AdventurerInfoBlobSize          = 0x2574
	AdventureCollectionSlotSize     = 0x34
	AdventureCollectionMaxSlots     = 100
	AdventureShopSlotCount          = 5
	AdventureShopBuyMaxEntries      = 512
	AdventureMarkerMaxSlots         = 20
	AdventureLevelExpBlobSize       = 0x28
	AdventureDetailBlobSize         = 0x81
	AradAdventureTabSize            = 0xfa8
	AradAdventureBoardSize          = 0x1f50
	AradAdventureSlotStride         = 0xc8
	AradAdventureSlotsPerTab        = 10
	AradAdventureSubjugDispatchSize = 0x68
	AradAdventurePartyBlobSize      = 0x60
	AradAdventureMercsSize          = 0x800
	AradAdventureMercRecordSize     = 0x45
	AradAdventurePresetSize         = 0x49
	AradAdventureAbilityMaxLevel    = 40
	AradAdventureRegionRecordSize   = 15
	SquadSaveBlobSize               = 0x213

	// Mercenary Summon modes (CMD 1801 u32 arg @ 0x141222df1..0x141222e48)
	AradMercSummonRuby1  uint32 = 0
	AradMercSummonRuby10 uint32 = 1
	AradMercSummonGold10 uint32 = 2

	// Mercenary Summon failure codes (ACK 1801 @ 0x141223171)
	AradMercSummonErrGeneric      uint16 = 0x0003
	AradMercSummonErrWeeklyLimit  uint16 = 0x00f6
	AradMercSummonErrInsufficient uint16 = 0x010f
)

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

// AdventureDetailEntry is one entry in the Explorer Club detail map read in
// NOTI 1331 (0x141fac42b..0x141fac47a) and ACK 1395 (0x141fa2daa..0x141fa2df9):
// u8 key + u32 len(0x81) + [0x81]byte.
type AdventureDetailEntry struct {
	Key  byte
	Data [AdventureDetailBlobSize]byte
}

// AdventureAchievementRecord carries a PVF category/objective ID, the next
// unclaimed tier (the terminal tier when complete), and cumulative progress.
type AdventureAchievementRecord struct {
	ID    uint32
	Tier  uint32
	Value uint32
}

// AdventureAchievementSnapshot is read by 0x140778580. Both arrays use
// (id, tier, value) on this path, followed by the main challenge fields.
type AdventureAchievementSnapshot struct {
	Categories         []AdventureAchievementRecord
	Objectives         []AdventureAchievementRecord
	MainChallengeID    uint32
	MainChallengeExtra uint16
}

// EncodeAdventureAchievements encodes NOTI 2175/2176 and the mandatory
// achievements trailer of ACK 1395.
func EncodeAdventureAchievements(s AdventureAchievementSnapshot) []byte {
	p := make([]byte, 0, 14+12*(len(s.Categories)+len(s.Objectives)))
	p = appendAdventureAchievementRecords(p, s.Categories)
	p = appendAdventureAchievementRecords(p, s.Objectives)
	p = add32(p, s.MainChallengeID)
	return add16(p, s.MainChallengeExtra)
}

func appendAdventureAchievementRecords(p []byte, rows []AdventureAchievementRecord) []byte {
	p = add32(p, uint32(len(rows)))
	for _, row := range rows {
		p = add32(p, row.ID)
		p = add32(p, row.Tier)
		p = add32(p, row.Value)
	}
	return p
}

// AdventureOverview is the full Explorer Club state payload encoded into
// NOTI 1331 (0x141fac2c0) and ACK 1395 (0x141fa2c40).
type AdventureOverview struct {
	ActorID              uint16
	CreatedDate          uint32 // YYYYMMDD
	Flags                [4]byte
	ExtraU32             uint32
	ClubName             string // max 16 bytes (0x141fa2d6f: maxLen 0x11)
	ClubLevel            uint32 // 1..60
	ClubExp              uint64
	ConsecutiveLoginDays uint32    // AdventurerInfo+0x0014 -> [rsi+0x140]
	ContentMastery       [7]uint32 // 0=OptDungeon, 1=Arena, 2=Fiend, 3=Prey, 4=Sirocco, 5=Ozma, 6=Extra
	Collection           []AdventureCollectionEntry
	CollectionServer     byte
	Shops                [AdventureShopSlotCount]AdventureShopBalance
	Purchases            []AdventureShopPurchase
	Markers              [AdventureMarkerMaxSlots][3]byte
	MarkerClears         [AdventureMarkerMaxSlots]uint32
	GrowthCapsuleExp     uint64
	GrowthCapsuleClaimed uint32
	ExtraStat            uint32 // AdventurerInfo+0x2570 -> [rsi+0x1c8]
	DetailEntries        []AdventureDetailEntry
	HonorRankID          uint32 // trailing u32 -> [rsi+0x1c4]
	EmblemFrame          uint16 // trailing u16 -> [rsi+0x1c0]
	EmblemType           byte   // trailing u8  -> [rsi+0x1c2]
	Achievements         AdventureAchievementSnapshot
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

	// Tab 1 Basic Info: Content Mastery counts (0x141cbf750..0x141cbf8b0) &
	// Consecutive Login Days (0x141ccc37f: [rbx+0x140] == AdventurerInfo+0x14).
	binary.LittleEndian.PutUint32(blob[0x0010:0x0014], o.ContentMastery[0]) // Optimal Dungeon Clears -> +0x13c
	binary.LittleEndian.PutUint32(blob[0x0014:0x0018], o.ConsecutiveLoginDays)
	binary.LittleEndian.PutUint32(blob[0x0020:0x0024], o.ContentMastery[2]) // Fiend War -> +0x14c
	binary.LittleEndian.PutUint32(blob[0x0024:0x0028], o.ContentMastery[3]) // Prey-Isys Raid -> +0x150
	binary.LittleEndian.PutUint32(blob[0x002c:0x0030], o.ContentMastery[1]) // Arena / PvP -> +0x158

	colCount := len(o.Collection)
	if colCount > AdventureCollectionMaxSlots {
		colCount = AdventureCollectionMaxSlots
	}
	binary.LittleEndian.PutUint16(blob[0x0044:0x0046], uint16(colCount))
	for i := 0; i < colCount; i++ {
		slot := encodeAdventureCollectionRepresentative(o.Collection[i], o.CollectionServer)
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

	// 20 slot markers / weekly dungeon descriptors at +0x24c0 (default index 0..19 per 0x141fae5b0).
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

	// Content Mastery 4..6 (Sirocco, Ozma, 7th) at +0x2510, +0x2514, +0x251c.
	binary.LittleEndian.PutUint32(blob[0x2510:0x2514], o.ContentMastery[4])
	binary.LittleEndian.PutUint32(blob[0x2514:0x2518], o.ContentMastery[5])
	binary.LittleEndian.PutUint32(blob[0x251c:0x2520], o.ContentMastery[6])

	// 20 weekly dungeon clear counters paired with Markers at +0x2520..+0x256f (0x141fa31a6..0x141fa35c1).
	for i := 0; i < AdventureMarkerMaxSlots; i++ {
		off := 0x2520 + i*4
		binary.LittleEndian.PutUint32(blob[off:off+4], o.MarkerClears[i])
	}
	binary.LittleEndian.PutUint32(blob[0x2570:0x2574], o.ExtraStat)
	return blob
}

// AdventureOverviewBody encodes NOTI 1331 (0x141fac2c0) and the prefix of
// ACK 1395 (0x141fa2c40, after the leading result=1 byte).
func AdventureOverviewBody(o AdventureOverview) []byte {
	blob := EncodeAdventurerInfoBlob(o)
	nameBytes := []byte(o.ClubName)
	if len(nameBytes) > 16 {
		nameBytes = nameBytes[:16]
	}
	detailCount := len(o.DetailEntries)
	if detailCount > 255 {
		detailCount = 255
	}
	p := make([]byte, 0, 14+4+len(blob)+4+len(nameBytes)+2+detailCount*(1+4+AdventureDetailBlobSize)+7)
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
	// Detail map: u16 count + count*(u8 key + u32 0x81 + [0x81]byte).
	p = add16(p, uint16(detailCount))
	for i := 0; i < detailCount; i++ {
		e := o.DetailEntries[i]
		p = append(p, e.Key)
		p = add32(p, AdventureDetailBlobSize)
		p = append(p, e.Data[:]...)
	}
	// Trailing fields read at 0x141fa2f9b..0x141fa2fb4 / 0x141fac603..0x141fac61c:
	// u32 HonorRankID ([rsi+0x1c4]), u16 EmblemFrame ([rsi+0x1c0]), u8 EmblemType ([rsi+0x1c2]).
	p = add32(p, o.HonorRankID)
	p = add16(p, o.EmblemFrame)
	p = append(p, o.EmblemType)
	return p
}

// AdventureOverviewAck encodes ACK 1395 (type=1, id=1395, 0x141fa2c40):
//
//	u8 1 + AdventureOverviewBody(o) + EncodeAdventureAchievements(o.Achievements).
//
// Note: ACK 1395 invokes 0x140778580(cl=0) at 0x141fa3c95 immediately after reading
// AdventureOverviewBody; omitting the Achievements trailer triggers CMD 217 overflow.
func AdventureOverviewAck(o AdventureOverview) []byte {
	body := AdventureOverviewBody(o)
	ach := EncodeAdventureAchievements(o.Achievements)
	p := make([]byte, 0, 1+len(body)+len(ach))
	p = append(p, 1)
	p = append(p, body...)
	p = append(p, ach...)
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

// AdventureSpecialShopItem encodes one Gabriel's Secret Shop item triple in NOTI 1884 (0x141fad740):
// wire order: u32 itemTemplate -> +0x00, u32 boughtCount -> +0x0c, u32 cost -> +0x08.
type AdventureSpecialShopItem struct {
	ItemTemplate uint32
	BoughtCount  uint32
	Cost         uint32
}

// AdventureSpecialShopState encodes NOTI 1884 (0x141fad740):
// u32 enabled, u32 usedCount ([mgr+0x594]), u32 count, count*(u32 item, u32 bought, u32 cost).
func AdventureSpecialShopState(enabled bool, usedCount uint32, items []AdventureSpecialShopItem) []byte {
	p := make([]byte, 0, 12+len(items)*12)
	var flag uint32
	if enabled {
		flag = 1
	}
	p = add32(p, flag)
	p = add32(p, usedCount)
	p = add32(p, uint32(len(items)))
	for _, it := range items {
		p = add32(p, it.ItemTemplate)
		p = add32(p, it.BoughtCount)
		p = add32(p, it.Cost)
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

// AdventureClubNameInit encodes NOTI 1363 (0x143508550): length-prefixed club name (<=16B) + renameFlag u8.
func AdventureClubNameInit(name string, renameFlag byte) []byte {
	return append(encodeAdventureString(name, 16), renameFlag)
}

// AdventureClubNameAck encodes ACK 1430 (0x1434c73b0): u8 1 + length-prefixed club name (<=16B).
func AdventureClubNameAck(name string) []byte {
	return append([]byte{1}, encodeAdventureString(name, 16)...)
}

// AdventureClubNameCheckAck encodes ACK 1431 (0x143498c70):
// u8 1 + str(<=16B) name + u8 flag + str(<=40B) extra.
func AdventureClubNameCheckAck(name string, flag byte) []byte {
	p := append([]byte{1}, encodeAdventureString(name, 16)...)
	p = append(p, flag)
	return append(p, encodeAdventureString("", 40)...)
}

// AdventureClubNameValidateAck encodes ACK 1436 (0x1434b9fc0): u8 1 + length-prefixed club name (<=16B).
func AdventureClubNameValidateAck(name string) []byte {
	return append([]byte{1}, encodeAdventureString(name, 16)...)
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

// DecodeAdventureClubNameValidate decodes CMD 1436 (0x141c8d526): u32 len + bytes.
func DecodeAdventureClubNameValidate(p []byte) (string, error) {
	name, _, err := decodeAdventureString(p)
	return name, err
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

// AdventureExpeditionSyncNoti encodes NOTI 1700 (0x1428546c8 -> 0x142857d90):
// Kind 0 (no status byte), single u8 state.
func AdventureExpeditionSyncNoti(state byte) []byte {
	return []byte{state}
}

// AdventureExpeditionSyncAck is kept for compatibility; callers must emit
// NOTI 1700 (Kind 0) with AdventureExpeditionSyncNoti instead.
func AdventureExpeditionSyncAck(state byte) []byte {
	return []byte{state}
}

// DecodeAdventureAchievementClaim decodes CMD 1982:
// u32 mode (1=subcategory Claim-All via AllReceiveButton at 0x140ade187/0x140ade3f5,
// 2=single objective claim via RewardButton at 0x140ade2d8/0x140ade6f0), u32 target ID,
// or the same with eight zero bytes for the observed block padding convention.
func DecodeAdventureAchievementClaim(p []byte) (mode, targetID uint32, err error) {
	if len(p) != 8 && (len(p) != 16 || binary.LittleEndian.Uint64(p[8:16]) != 0) {
		return 0, 0, fmt.Errorf("invalid CMD 1982 payload length or padding: %d", len(p))
	}
	mode, targetID = binary.LittleEndian.Uint32(p[:4]), binary.LittleEndian.Uint32(p[4:8])
	if (mode != 1 && mode != 2) || targetID == 0 {
		return 0, 0, fmt.Errorf("invalid CMD 1982 mode or target: %d/%d", mode, targetID)
	}
	return mode, targetID, nil
}

// AdventureAchievementClaimAck encodes ACK 1982. Both category and objective
// arrays use (id, tier, value) matching NOTI 2175 (0x140777e7c..0x14077822c).
// No snapshot trailer.
func AdventureAchievementClaimAck(categories, objectives []AdventureAchievementRecord) []byte {
	p := make([]byte, 1, 9+12*(len(categories)+len(objectives)))
	p[0] = 1
	p = appendAdventureAchievementRecords(p, categories)
	return appendAdventureAchievementRecords(p, objectives)
}

// DecodeAdventureMainChallengeSet decodes CMD 1983 (0x7bf, 0x140536b97): u32 challengeID.
func DecodeAdventureMainChallengeSet(p []byte) (uint32, error) {
	if len(p) < 4 {
		return 0, fmt.Errorf("short CMD 1983 payload: %d", len(p))
	}
	return binary.LittleEndian.Uint32(p[0:4]), nil
}

// AdventureMainChallengeSetAck encodes ACK 1983 (0x7bf, 0x1407784e0): u8 1 + u32 challengeID.
func AdventureMainChallengeSetAck(challengeID uint32) []byte {
	p := make([]byte, 1, 5)
	p[0] = 1
	return add32(p, challengeID)
}

// AdventureAchievementStageNoti encodes NOTI 2177 (0x881, 0x140779010): u16 a, u16 b.
func AdventureAchievementStageNoti(a, b uint16) []byte {
	p := make([]byte, 0, 4)
	p = add16(p, a)
	p = add16(p, b)
	return p
}

// AradAdventureSlotState describes one 0xc8-byte (200-byte) slot inside one
// 0xfa8-byte tab of NOTI 1969 (0x140f9faf0 / 0x140fa3270 / 0x140fa7260).
// Slot array starts at tab + 0x08 (matched at slot+0x08 = tab+0x10 by 0x140fa32bf).
//
// Client remaining-time calculation (0x140fa3920, called by tile UI 0x140c54446 and
// battle detail UI 0x140b719e8):
//
//	remain = (EndTime - RewardCnt - GetServerTime()) + (Extra - GetServerTime())
//
// Both UI tickers (0x140c563ea / 0x140b72986) decrement remain by 1 every 500ms (0x1f4,
// 2x online speed). Setting EndTime = Extra = endUnix and RewardCnt = 0 yields
// remain = 2*(endUnix - now), counting down with zero drift and hitting 00:00:00 at endUnix.
// Completed expiry check (0x140c5289c) compares GetServerTime() - EndTime >= 86400.
type AradAdventureSlotState struct {
	AreaID             uint32                           // slot+0x08 (= tab+0x10): conquer dungeonID (30001..30014)
	StartTime          uint32                           // slot+0x0c (= tab+0x14): unix start sec
	EndTime            uint32                           // slot+0x10 (= tab+0x18): unix end sec (0x140fa3920 arg3 & 0x140c5289c)
	RewardCnt          uint32                           // slot+0x14 (= tab+0x1c): reduce sec subtracted in 0x140fa3920 (arg4)
	Extra              uint32                           // slot+0x18 (= tab+0x20): online-accel end/anchor unix sec in 0x140fa3920 (arg5)
	ClearStatus        uint32                           // slot+0x1c (= tab+0x24): 0=normal, 2=cleared/hidden
	PartyPower         uint32                           // slot+0x20 (= tab+0x28): power score for grade calc
	ClearCount         uint32                           // slot+0x28 (= tab+0x30): clears (unlocks boss prerequisite)
	Traits             [5]uint32                        // slot+0x30..0x43 (= tab+0x38..0x4b): 3 named / 5 boss traits
	State              uint32                           // slot+0x44 (= tab+0x4c): 0=idle, 1=running, 2=completed/claimable
	Parties            [AradAdventurePartyBlobSize]byte // slot+0x48..0xa7 (= tab+0x50..0xaf): 2x4x12B party slots
	SpecialRewardID    uint32                           // slot+0xa8 (= tab+0xb0): special bonus item template (0x140c57624, SPECIAL frame)
	SpecialRewardCount uint32                           // slot+0xac (= tab+0xb4): special bonus item count (0x140c5762f)
	BaseRewardIDs      [3]uint32                        // slot+0xb0..0xbb (= tab+0xb8..0xc3): up to 3 guaranteed reward item templates (0x140c57560)
	BaseRewardCounts   [3]uint32                        // slot+0xbc..0xc7 (= tab+0xc4..0xcf): corresponding guaranteed reward counts (0x140c57567)
}

// AradAdventureClientRemainSeconds mirrors the client's 0x140fa3920 remaining-time
// formula for a subjugation slot: (EndTime - RewardCnt - now) + (Extra - now).
func AradAdventureClientRemainSeconds(slot AradAdventureSlotState, serverNow uint32) int32 {
	return int32(slot.EndTime-slot.RewardCnt-serverNow) + int32(slot.Extra-serverNow)
}

// AradAdventureTabState describes one 0xfa8-byte tab in NOTI 1969 (tab 1=Oculus, tab 2=MtRangeOfExile).
type AradAdventureTabState struct {
	TabID uint32 // +0x00 (matched by 0x140fa3288)
	Slots [AradAdventureSlotsPerTab]AradAdventureSlotState
}

// EncodeAradAdventureBoard encodes NOTI 1969 (0x7b1, 0x140f9faf0):
//
//	u32 activeTabID (stored at [mgr+0x30f4]: 0=unlocked/selectable, 1=Oculus, 2=MtRangeOfExile) + 2 * 0xfa8-byte tab structs (= 8020 bytes total).
func EncodeAradAdventureBoard(activeTabID uint32, tabs [2]AradAdventureTabState) []byte {
	p := make([]byte, 4+AradAdventureBoardSize)
	binary.LittleEndian.PutUint32(p[0:4], activeTabID)
	for t := 0; t < 2; t++ {
		base := 4 + t*AradAdventureTabSize
		tabID := tabs[t].TabID
		if tabID == 0 {
			tabID = uint32(t + 1)
		}
		binary.LittleEndian.PutUint32(p[base:base+4], tabID)
		for s := 0; s < AradAdventureSlotsPerTab; s++ {
			st := tabs[t].Slots[s]
			if st.AreaID == 0 {
				continue
			}
			// Slot array begins at tab + 0x08, stride 0xc8 (0x140fa32f1 / 0x140fa6214).
			slotBase := base + 0x08 + s*AradAdventureSlotStride
			binary.LittleEndian.PutUint32(p[slotBase+0x08:slotBase+0x0c], st.AreaID)
			binary.LittleEndian.PutUint32(p[slotBase+0x0c:slotBase+0x10], st.StartTime)
			binary.LittleEndian.PutUint32(p[slotBase+0x10:slotBase+0x14], st.EndTime)
			binary.LittleEndian.PutUint32(p[slotBase+0x14:slotBase+0x18], st.RewardCnt)
			binary.LittleEndian.PutUint32(p[slotBase+0x18:slotBase+0x1c], st.Extra)
			binary.LittleEndian.PutUint32(p[slotBase+0x1c:slotBase+0x20], st.ClearStatus)
			binary.LittleEndian.PutUint32(p[slotBase+0x20:slotBase+0x24], st.PartyPower)
			binary.LittleEndian.PutUint32(p[slotBase+0x28:slotBase+0x2c], st.ClearCount)
			for i := 0; i < 5; i++ {
				off := slotBase + 0x30 + i*4
				binary.LittleEndian.PutUint32(p[off:off+4], st.Traits[i])
			}
			binary.LittleEndian.PutUint32(p[slotBase+0x44:slotBase+0x48], st.State)
			copy(p[slotBase+0x48:slotBase+0xa8], st.Parties[:])
			binary.LittleEndian.PutUint32(p[slotBase+0xa8:slotBase+0xac], st.SpecialRewardID)
			binary.LittleEndian.PutUint32(p[slotBase+0xac:slotBase+0xb0], st.SpecialRewardCount)
			for i := 0; i < 3; i++ {
				binary.LittleEndian.PutUint32(p[slotBase+0xb0+i*4:slotBase+0xb4+i*4], st.BaseRewardIDs[i])
				binary.LittleEndian.PutUint32(p[slotBase+0xbc+i*4:slotBase+0xc0+i*4], st.BaseRewardCounts[i])
			}
		}
	}
	return p
}

// EncodeAradAdventureMercs encodes NOTI 1970 (0x7b2, 0x140f9fbe0): exact 0x800 (2048) bytes.
func EncodeAradAdventureMercs(entries [][2]uint32) []byte {
	p := make([]byte, AradAdventureMercsSize)
	for i, e := range entries {
		if i >= AradAdventureMercsSize/8 {
			break
		}
		off := i * 8
		binary.LittleEndian.PutUint32(p[off:off+4], e[0])
		binary.LittleEndian.PutUint32(p[off+4:off+8], e[1])
	}
	return p
}

// AradAdventureBattleClaimAck encodes ACK 1794 (0x702, 0x140f9efd0):
// Note: ACK 1799 (0x140f9eee0) reads 0 body bytes (status byte only).
//
//	u8 1 + u8 a + u8 b + u32 v1 + u32 v2 + u32 v3 + u32 v4 (19 bytes).
func AradAdventureBattleClaimAck(a, b byte, v1, v2, v3, v4 uint32) []byte {
	p := make([]byte, 0, 19)
	p = append(p, 1, a, b)
	p = add32(p, v1)
	p = add32(p, v2)
	p = add32(p, v3)
	p = add32(p, v4)
	return p
}

// AradAdventureRewardClaimAck encodes ACK 1805 (0x70d, 0x140f9f870): u8 1 + u32 value.
func AradAdventureRewardClaimAck(val uint32) []byte {
	p := make([]byte, 1, 5)
	p[0] = 1
	return add32(p, val)
}

// AradAdventureTutorialNoti encodes NOTI 1873 (0x751, 0x140b7d8d0): u32 id + u8 flag.
func AradAdventureTutorialNoti(id uint32, flag byte) []byte {
	p := add32(make([]byte, 0, 5), id)
	return append(p, flag)
}

// AradAdventureNoticeNoti encodes NOTI 1894 (0x766, 0x140b7e150): u8 flag.
func AradAdventureNoticeNoti(flag byte) []byte {
	return []byte{flag}
}

// DecodeAradAdventureSubjugDispatch decodes CMD 1833 (0x729, 0x140fa6f40, 0x68 bytes):
// u32 conquerID, u32 dungeonID, [0x60]byte party slots.
func DecodeAradAdventureSubjugDispatch(p []byte) (conquerID, dungeonID uint32, parties [AradAdventurePartyBlobSize]byte, err error) {
	if len(p) < AradAdventureSubjugDispatchSize {
		return 0, 0, parties, fmt.Errorf("short CMD 1833 payload: %d", len(p))
	}
	conquerID = binary.LittleEndian.Uint32(p[0:4])
	dungeonID = binary.LittleEndian.Uint32(p[4:8])
	copy(parties[:], p[8:8+AradAdventurePartyBlobSize])
	return conquerID, dungeonID, parties, nil
}

// DecodeAradAdventureBattleStart decodes CMD 1793 (0x701, 0x140b77bd8):
// u32 regionID, u32 dungeonID, u32 mode, ...
func DecodeAradAdventureBattleStart(p []byte) (regionID, dungeonID, mode uint32, err error) {
	if len(p) < 12 {
		return 0, 0, 0, fmt.Errorf("short CMD 1793 payload: %d", len(p))
	}
	return binary.LittleEndian.Uint32(p[0:4]), binary.LittleEndian.Uint32(p[4:8]), binary.LittleEndian.Uint32(p[8:12]), nil
}

// DecodeAradAdventureBattleEnd decodes CMD 1794 (0x702, 0x140b77a50): u32 result (1=win, 0=defeat).
func DecodeAradAdventureBattleEnd(p []byte) (result uint32, ok bool) {
	if len(p) < 4 {
		return 1, false
	}
	return binary.LittleEndian.Uint32(p[0:4]), true
}

// DecodeAradAdventureAbility decodes CMD 1795 (0x703, 0x140fa7104 / 0x140fa7156):
// u32 abilityIdx (0..3 or 4=reset), u32 targetLevel (or u16 0 on reset).
func DecodeAradAdventureAbility(p []byte) (abilityIdx, targetLevel uint32, err error) {
	if len(p) < 4 {
		return 0, 0, fmt.Errorf("short CMD 1795 payload: %d", len(p))
	}
	abilityIdx = binary.LittleEndian.Uint32(p[0:4])
	if len(p) >= 8 {
		targetLevel = binary.LittleEndian.Uint32(p[4:8])
	} else if len(p) >= 6 {
		targetLevel = uint32(binary.LittleEndian.Uint16(p[4:6]))
	}
	return abilityIdx, targetLevel, nil
}

// AradAdventureAbilityAck encodes ACK 1795 (0x703, 0x140f9f4f0): u8 1 + u32 abilityIdx.
func AradAdventureAbilityAck(abilityIdx uint32) []byte {
	p := make([]byte, 1, 5)
	p[0] = 1
	return add32(p, abilityIdx)
}

// DecodeAradAdventureMercFeed decodes CMD 1802 (0x70a, 0x140fa6dc0):
// u8 memberType, u32 id, u32 mercUID, u32 count.
func DecodeAradAdventureMercFeed(p []byte) (memberType byte, id, mercUID, count uint32, err error) {
	if len(p) < 13 {
		return 0, 0, 0, 0, fmt.Errorf("short CMD 1802 payload: %d", len(p))
	}
	return p[0], binary.LittleEndian.Uint32(p[1:5]), binary.LittleEndian.Uint32(p[5:9]), binary.LittleEndian.Uint32(p[9:13]), nil
}

// DecodeAradAdventureSubjugPair decodes CMD 1834 / CMD 1835 (0x140fa7085 / 0x140fa6ec1):
// u32 tabID, u32 areaID.
func DecodeAradAdventureSubjugPair(p []byte) (tabID, areaID uint32, err error) {
	if len(p) < 8 {
		return 0, 0, fmt.Errorf("short subjugation pair payload: %d", len(p))
	}
	return binary.LittleEndian.Uint32(p[0:4]), binary.LittleEndian.Uint32(p[4:8]), nil
}

// DecodeAradAdventureSubjugStart decodes CMD 1836 (0x72c, 0x140fa71bd):
// u8 tabID, u32 areaID, u32 durationOrMode.
func DecodeAradAdventureSubjugStart(p []byte) (tabID byte, areaID, mode uint32, err error) {
	if len(p) < 9 {
		return 0, 0, 0, fmt.Errorf("short CMD 1836 payload: %d", len(p))
	}
	return p[0], binary.LittleEndian.Uint32(p[1:5]), binary.LittleEndian.Uint32(p[5:9]), nil
}

// DecodeSquadSave decodes CMD 1718 (0x6b6, 0x14119bd10 / 0x1411a19ec, 0x213 bytes):
//
//	[+0x10..+0x12]: u8[3] isAPC (1 = APC slot, 0 = account character slot)
//	[+0x17..+0x22]: u32[3] apcID (when isAPC[i] == 1)
//	[+0x27..+0x32]: u32[3] charSlotIdx (when isAPC[i] == 0, 0xFFFFFFFF = empty)
//
// Returns primary (character slots) and secondary (APC slots) ready for NOTI 1889.
func DecodeSquadSave(p []byte) (charSlots, apcSlots []SquadSlot, err error) {
	if len(p) < 0x33 {
		return nil, nil, fmt.Errorf("short CMD 1718 payload: %d", len(p))
	}
	// Reject silent 0xFF truncation for out-of-range APC or character indices.
	for i := 0; i < 3; i++ {
		slotType := uint16(i + 1)
		isAPC := p[0x10+i]
		apcID := binary.LittleEndian.Uint32(p[0x17+i*4 : 0x1b+i*4])
		charIdx := binary.LittleEndian.Uint32(p[0x27+i*4 : 0x2b+i*4])
		if isAPC != 0 && apcID > 0 {
			if apcID > 0xFF {
				return nil, nil, fmt.Errorf("invalid squad apc id %d", apcID)
			}
			apcSlots = append(apcSlots, SquadSlot{SlotIdx: byte(apcID), SlotType: slotType})
		} else if isAPC == 0 && charIdx != 0xFFFFFFFF {
			if charIdx > 0xFF {
				return nil, nil, fmt.Errorf("invalid squad char index %d", charIdx)
			}
			charSlots = append(charSlots, SquadSlot{SlotIdx: byte(charIdx), SlotType: slotType})
		}
	}
	return charSlots, apcSlots, nil
}

// SquadMemberNoti encodes NOTI 1887 (0x75f, 0x14119ab80): u16 slotIdx (3 = reset/default).
func SquadMemberNoti(slotIdx uint16) []byte {
	return add16(make([]byte, 0, 2), slotIdx)
}

// DecodeAdventureCharOrder decodes CMD 782 (0x30e, 0x141faec6d):
// u8 mode, u8 flag, u8 count + count * (u32 len + bytes).
func DecodeAdventureCharOrder(p []byte) (mode, flag byte, names []string, err error) {
	if len(p) < 3 {
		return 0, 0, nil, fmt.Errorf("short CMD 782 payload: %d", len(p))
	}
	mode, flag, count := p[0], p[1], int(p[2])
	rest := p[3:]
	names = make([]string, 0, count)
	for i := 0; i < count && len(rest) >= 4; i++ {
		s, next, derr := decodeAdventureString(rest)
		if derr != nil {
			break
		}
		names = append(names, s)
		rest = next
	}
	return mode, flag, names, nil
}

// DecodeAradAdventureMercSummon decodes CMD 1801 (0x709, 0x140fa7220):
// u32 summonType (0=ruby_1, 1=ruby_10, 2=gold_10), Blowfish-padded on the wire.
func DecodeAradAdventureMercSummon(p []byte) (uint32, error) {
	if len(p) < 4 {
		return 0, fmt.Errorf("short CMD 1801 payload: %d", len(p))
	}
	return binary.LittleEndian.Uint32(p[0:4]), nil
}

// AradMercSummonResult represents one 17-byte entry in ACK 1801 (0x140f9ec60).
type AradMercSummonResult struct {
	MercUID     uint32
	Grade       uint32
	Job         uint32
	GrowType    uint32
	IsDuplicate bool
}

// EncodeAradAdventureMercSummonAck encodes ACK 1801 (0x709, 0x140f9ec60):
// u8 1 + u32 count + count * (u32 mercUID, u32 grade, u32 job, u32 growType, u8 isDuplicate).
func EncodeAradAdventureMercSummonAck(results []AradMercSummonResult) []byte {
	p := make([]byte, 1, 5+len(results)*17)
	p[0] = 1
	p = add32(p, uint32(len(results)))
	for _, r := range results {
		p = add32(p, r.MercUID)
		p = add32(p, r.Grade)
		p = add32(p, r.Job)
		p = add32(p, r.GrowType)
		var dup byte
		if r.IsDuplicate {
			dup = 1
		}
		p = append(p, dup)
	}
	return p
}

// AradMercRecord encodes one 0x45-byte (69-byte) mercenary or character record in NOTI 1880/1882.
type AradMercRecord struct {
	ServerFlag    byte
	CharID        uint32
	MercUID       uint32
	Name          string
	Grade         uint32
	Job           int8
	GrowType      int8
	Level         uint32
	Exp           uint32
	CombatPower   uint32
	PromoteTier   uint32 // offset +0x3d: highest claimed 10-level reward milestone (RewardedLevel: 0,10,20,30,40,50) read by 0x141207360 & 0x141207e80
	CooldownUntil uint32
}

// EncodeAradAdventureMercList encodes NOTI 1880 / NOTI 1882 (0x758 / 0x75a):
// u32 mode (0=full replace, 1=incremental add/update) + u32 count + count * 0x45 bytes.
func EncodeAradAdventureMercList(mode uint32, mercs []AradMercRecord) []byte {
	p := make([]byte, 0, 8+len(mercs)*AradAdventureMercRecordSize)
	p = add32(p, mode)
	p = add32(p, uint32(len(mercs)))
	for _, m := range mercs {
		var rec [AradAdventureMercRecordSize]byte
		rec[0] = m.ServerFlag
		binary.LittleEndian.PutUint32(rec[1:5], m.CharID)
		binary.LittleEndian.PutUint32(rec[5:9], m.MercUID)
		name := []byte(m.Name)
		if len(name) > 29 {
			name = name[:29]
		}
		copy(rec[9:39], name)
		binary.LittleEndian.PutUint32(rec[0x27:0x2b], m.Grade)
		rec[0x2b] = byte(m.Job)
		rec[0x2c] = byte(m.GrowType)
		lvl := m.Level
		if lvl == 0 {
			lvl = 1
		}
		binary.LittleEndian.PutUint32(rec[0x2d:0x31], lvl)
		binary.LittleEndian.PutUint32(rec[0x31:0x35], m.Exp)
		binary.LittleEndian.PutUint32(rec[0x35:0x39], m.CombatPower)
		binary.LittleEndian.PutUint32(rec[0x3d:0x41], m.PromoteTier)
		binary.LittleEndian.PutUint32(rec[0x41:0x45], m.CooldownUntil)
		p = append(p, rec[:]...)
	}
	return p
}

// EncodeAradAdventureSummonInfo encodes NOTI 1883 (0x75b, 0x140fa0b10), exact 11 bytes:
// u32 growCapsules, u32 weeklyGoldPickCount, u8 tutorialFlag, u8 firstFreeUsed, u8 connectRewardClaimed.
func EncodeAradAdventureSummonInfo(growCapsules, weeklyGoldCount uint32, tutorialDone, firstFreeUsed, connectRewardClaimed bool) []byte {
	var b [11]byte
	binary.LittleEndian.PutUint32(b[0:4], growCapsules)
	binary.LittleEndian.PutUint32(b[4:8], weeklyGoldCount)
	if tutorialDone {
		b[8] = 1
	}
	if firstFreeUsed {
		b[9] = 1
	}
	if connectRewardClaimed {
		b[10] = 1
	}
	return b[:]
}

// AradAdventureRegionState encodes one 15-byte region entry in NOTI 1881 (0x759, 0x140fa0690).
type AradAdventureRegionState struct {
	RegionID         uint32
	NormalClearStage uint32
	HardClearStage   uint32
	Traits           [3]byte
}

// EncodeAradAdventureRegions encodes NOTI 1881 (0x759, 0x140fa0690):
// u32 limitRegionID ([mgr+0x8a0]), u32 limitDailyCleared ([mgr+0x8a4]),
// u32 normalOpenRegionID ([mgr+0x8a8], compared against worldDef.regionIDs[0] in 0x140fa1f40),
// u32 hardOpenRegionID ([mgr+0x8ac], compared against worldDef.regionIDs[0] in 0x140fa1f40),
// u32 count, followed by count * (u32 regionID, u32 normalClear, u32 hardClear, u8 trait0..2).
func EncodeAradAdventureRegions(limitRegionID, limitDailyCleared, normalOpenRegionID, hardOpenRegionID uint32, regions []AradAdventureRegionState) []byte {
	p := make([]byte, 0, 20+len(regions)*AradAdventureRegionRecordSize)
	p = add32(p, limitRegionID)
	p = add32(p, limitDailyCleared)
	p = add32(p, normalOpenRegionID)
	p = add32(p, hardOpenRegionID)
	p = add32(p, uint32(len(regions)))
	for _, r := range regions {
		p = add32(p, r.RegionID)
		p = add32(p, r.NormalClearStage)
		p = add32(p, r.HardClearStage)
		p = append(p, r.Traits[0], r.Traits[1], r.Traits[2])
	}
	return p
}

// EncodeAradAdventureAbilities encodes NOTI 1878 (0x756, 0x140f9fe90), exact 12 bytes:
// u32 availPoints ([mgr+0x7c0]) + 4*u16 abilityLevels ([mgr+0x7c4..0x7d0]).
func EncodeAradAdventureAbilities(availPoints uint32, levels [4]uint32) []byte {
	p := make([]byte, 12)
	binary.LittleEndian.PutUint32(p[0:4], availPoints)
	for i := 0; i < 4; i++ {
		lv := levels[i]
		if lv > AradAdventureAbilityMaxLevel {
			lv = AradAdventureAbilityMaxLevel
		}
		binary.LittleEndian.PutUint16(p[4+i*2:6+i*2], uint16(lv))
	}
	return p
}

// EncodeAradAdventurePresets encodes NOTI 1879 (0x757, 0x140f9fcb0):
// u32 count + count * 0x49 bytes (u32 index + 21B name + 48B 4*12B slots).
func EncodeAradAdventurePresets(presets [][AradAdventurePresetSize]byte) []byte {
	p := make([]byte, 0, 4+len(presets)*AradAdventurePresetSize)
	p = add32(p, uint32(len(presets)))
	for i, slot := range presets {
		var entry [AradAdventurePresetSize]byte
		copy(entry[:], slot[:])
		binary.LittleEndian.PutUint32(entry[0:4], uint32(i))
		p = append(p, entry[:]...)
	}
	return p
}

// DecodeAradAdventurePresetRename decodes CMD 1799 (0x707, 0x14121d6b9):
// u32 presetIdx + u32 nameLen + nameBytes.
func DecodeAradAdventurePresetRename(p []byte) (presetIdx uint32, name string, err error) {
	if len(p) < 8 {
		return 0, "", fmt.Errorf("short CMD 1799 payload: %d", len(p))
	}
	presetIdx = binary.LittleEndian.Uint32(p[0:4])
	name, _, err = decodeAdventureString(p[4:])
	if err != nil {
		return 0, "", err
	}
	return presetIdx, name, nil
}

// DecodeAradAdventureCharQuery decodes CMD 1800 (0x708, 0x140fa6549): u8 serverID.
func DecodeAradAdventureCharQuery(p []byte) byte {
	if len(p) < 1 {
		return 0
	}
	return p[0]
}
