package protocol

import (
	"encoding/binary"
	"fmt"
)

// Dungeon & Life ("地下城与生活" / Ah-yi event) client->server CMDs and server->client NOTIs
// verified directly against DFO_unpacked.exe (handlers 0x140982250..0x1409be160).
const (
	CmdDNLStorageOpen      uint16 = 1892 // 0x764: companion 6-slot UI open (module 0x1409bf1e7)
	CmdDNLStorageAction    uint16 = 1893 // 0x765: companion 6-slot UI action (module 0x1409bf1e7)
	CmdDNLNPCGreeting      uint16 = 1907 // 0x773: Seria's Room Ah-yi (100001488 / 400001302) greeting
	CmdDNLBuildingInteract uint16 = 1908 // 0x774: DNL obstacle clear / area unlock
	CmdDNLProduceAction    uint16 = 1909 // 0x775: BB storage deposit/withdraw
	CmdDNLProduceCancel    uint16 = 1910 // 0x776: BB storage withdraw slot
	CmdDNLProduceClaim     uint16 = 1911 // 0x777: BB storage tier expansion
	CmdDNLNPCGift          uint16 = 1912 // 0x778: NPC intimacy gift/talk
	CmdDNLFarmAction       uint16 = 1913 // 0x779: building special skill (farm speed / archive refresh)
	CmdDNLFarmHarvest      uint16 = 1914 // 0x77a: gathering object harvest
	CmdDNLSimpleAck        uint16 = 1916 // 0x77c: simple acknowledge action
	CmdDNLVisitAction      uint16 = 1917 // 0x77d: exchange area landmark like
	CmdDNLTownList         uint16 = 1918 // 0x77e: exchange area landmark summon
	CmdDNLLikeTown         uint16 = 1919 // 0x77f: fountain prayer buff
	CmdDNLLeaveVisit       uint16 = 1920 // 0x780: fountain peace / explorer club buff
	CmdDNLBuildAction      uint16 = 1921 // 0x781: place / move / upgrade / store / re-place building or deco
	CmdDNLEnterTown        uint16 = 1922 // 0x782: enter Dungeon & Life town (136/0)
	CmdDNLCraftAction      uint16 = 1923 // 0x783: manufacture / craft action
	CmdDNLFarmCropAction   uint16 = 1924 // 0x784: farm crop plant / water / harvest (writer 0x140971f35)
	CmdDNLCraftBooster     uint16 = 1925 // 0x785: craft booster action
	CmdDNLFishingAction    uint16 = 1926 // 0x786: fishing mini-game action
	CmdDNLTutorialSave     uint16 = 1927 // 0x787: save tutorial step

	NotiDNLNPCList       uint16 = 2082 // 0x822: full NPC intimacy / tutorial state list
	NotiDNLNPCSync       uint16 = 2083 // 0x823: incremental NPC list sync (shares 0x1409aea90)
	NotiDNLLandmarkState uint16 = 2085 // 0x825: exchange area landmark state sync (0x140995e00)
	NotiDNLSealSync      uint16 = 2086 // 0x826: Dungeon & Life seal count (490023875 -> [DNLInv+0x08])
	NotiDNLThemeUnlock   uint16 = 2087 // 0x827: unlocked BG/tile/weather theme lists (0x1409af0e0)
	NotiDNLLandmarkList  uint16 = 2088 // 0x828: exchange area landmark list (0x140995ea0)
	NotiDNLOwnTown       uint16 = 2089 // 0x829: own Dungeon & Life town layout & blocks
	NotiDNLFarmCropSync  uint16 = 2090 // 0x82a: farm crop timers & status sync (0x1409712c0)
	NotiDNLVisitTown     uint16 = 2091 // 0x82b: visiting town layout (0x1409af4a0)
	NotiDNLTutorialSync  uint16 = 2092 // 0x82c: town level & param sync
	NotiDNLInventoryFull uint16 = 2094 // 0x82e: full DNL inventory (spaces 0..3)
	NotiDNLInventorySync uint16 = 2095 // 0x82f: incremental DNL inventory space sync
	NotiDNLPlayPointSync uint16 = 2096 // 0x830: Dungeon & Life play points (-> [DNLInv+0x54])

	DNLSealTemplate uint32 = 490023875
)

// IsDNLCommand reports whether cmdID belongs to the Dungeon & Life protocol.
func IsDNLCommand(cmdID uint16) bool {
	switch cmdID {
	case CmdDNLStorageOpen,
		CmdDNLStorageAction,
		CmdDNLNPCGreeting,
		CmdDNLBuildingInteract,
		CmdDNLProduceAction,
		CmdDNLProduceCancel,
		CmdDNLProduceClaim,
		CmdDNLNPCGift,
		CmdDNLFarmAction,
		CmdDNLFarmHarvest,
		CmdDNLSimpleAck,
		CmdDNLVisitAction,
		CmdDNLTownList,
		CmdDNLLikeTown,
		CmdDNLLeaveVisit,
		CmdDNLBuildAction,
		CmdDNLEnterTown,
		CmdDNLCraftAction,
		CmdDNLFarmCropAction,
		CmdDNLCraftBooster,
		CmdDNLFishingAction,
		CmdDNLTutorialSave:
		return true
	default:
		return false
	}
}

type DNLBuilding struct {
	TypeID   uint32
	X        uint32
	Y        uint32
	Level    uint32
	Extra1   uint32
	Extra2   uint32
	SealFlag byte
}

type DNLDeco struct {
	DecoID uint32
	X      uint32
	Y      uint32
	Flip   uint32
	Extra  uint32
}

type DNLFarmSlot struct {
	FieldA   byte
	FieldB   byte
	Occupied byte
}

type DNLNPCInfo struct {
	NPCID        uint32
	Level        byte
	Intimacy     uint16
	DailyDonate  byte
	P4           uint32
	P5           uint32
	Greeted      byte
	P7           uint32
	Unlocked     byte
	Subs         []byte
	TutorialStep byte
}

type DNLMission struct {
	ID       uint32
	Progress uint32
	Target   uint32
	Rewarded byte
}

type DNLTownSnapshot struct {
	OwnerID        uint32
	AreaID         uint32
	BGID           uint32
	TileID         uint32
	Skin3ID        uint32
	Buildings      []DNLBuilding
	Decos          []DNLDeco
	UnlockedBlocks []byte
	FarmTier       byte
	FarmSlots      []DNLFarmSlot
	NPCs           []DNLNPCInfo
	SealPoints     uint32
	TownLevel      uint32
	Missions       []DNLMission
	Extra          uint32
}

// DNLGreetingRequest is CMD 1907 (0x773, writer 0x1409a6f30): u32 npcID, u8 flag.
type DNLGreetingRequest struct {
	NPCID uint32
	Flag  byte
}

func DecodeDNLGreeting(p []byte) (DNLGreetingRequest, error) {
	if len(p) < 5 {
		return DNLGreetingRequest{}, fmt.Errorf("cmd 1907 requires >=5 bytes, got %d", len(p))
	}
	return DNLGreetingRequest{
		NPCID: binary.LittleEndian.Uint32(p[0:4]),
		Flag:  p[4],
	}, nil
}

// DNLTutorialSaveRequest is CMD 1927 (0x787, writer 0x1409a6e20): u32 step, u32 sub.
type DNLTutorialSaveRequest struct {
	Step uint32
	Sub  uint32
}

func DecodeDNLTutorialSave(p []byte) (DNLTutorialSaveRequest, error) {
	if len(p) < 8 {
		return DNLTutorialSaveRequest{}, fmt.Errorf("cmd 1927 requires >=8 bytes, got %d", len(p))
	}
	return DNLTutorialSaveRequest{
		Step: binary.LittleEndian.Uint32(p[0:4]),
		Sub:  binary.LittleEndian.Uint32(p[4:8]),
	}, nil
}

// DNLEnterTownRequest is CMD 1922 (0x782, writer 0x1409b38a0): u16 targetTownChannel.
func DecodeDNLEnterTown(p []byte) (uint16, error) {
	if len(p) < 2 {
		return 0, fmt.Errorf("cmd 1922 requires >=2 bytes, got %d", len(p))
	}
	return binary.LittleEndian.Uint16(p[0:2]), nil
}

// DNLBuildActionRequest is CMD 1921 (0x781, ACK handler 0x1409aba20): 37 request bytes.
type DNLBuildActionRequest struct {
	Op       uint32
	Category byte
	Fields   [8]uint32
}

func DecodeDNLBuildAction(p []byte) (DNLBuildActionRequest, error) {
	if len(p) < 37 {
		return DNLBuildActionRequest{}, fmt.Errorf("cmd 1921 requires >=37 bytes, got %d", len(p))
	}
	var req DNLBuildActionRequest
	req.Op = binary.LittleEndian.Uint32(p[0:4])
	req.Category = p[4]
	for i := 0; i < 8; i++ {
		off := 5 + i*4
		req.Fields[i] = binary.LittleEndian.Uint32(p[off : off+4])
	}
	return req, nil
}

// DNLBuildActionAck encodes ACK 1921 (0x781, handler 0x1409aba20): u8 ok=1 + 37-byte echo.
func DNLBuildActionAck(req DNLBuildActionRequest) []byte {
	p := make([]byte, 0, 38)
	p = append(p, 1)
	p = add32(p, req.Op)
	p = append(p, req.Category)
	for _, f := range req.Fields {
		p = add32(p, f)
	}
	return p
}

func appendTownSharedHeader(p []byte, s DNLTownSnapshot) []byte {
	p = add32(p, s.OwnerID)
	p = add32(p, s.AreaID)
	p = add32(p, s.BGID)
	p = add32(p, s.TileID)
	p = add32(p, s.Skin3ID)

	p = add32(p, uint32(len(s.Buildings)))
	for _, b := range s.Buildings {
		p = add32(p, b.TypeID)
		p = add32(p, b.X)
		p = add32(p, b.Y)
		p = add32(p, b.Level)
		p = add32(p, b.Extra1)
		p = add32(p, b.Extra2)
		p = append(p, b.SealFlag)
	}

	p = add32(p, uint32(len(s.Decos)))
	for _, d := range s.Decos {
		p = add32(p, d.DecoID)
		p = add32(p, d.X)
		p = add32(p, d.Y)
		p = add32(p, d.Flip)
		p = add32(p, d.Extra)
	}

	blkLen := len(s.UnlockedBlocks)
	if blkLen > 255 {
		blkLen = 255
	}
	p = append(p, byte(blkLen))
	p = append(p, s.UnlockedBlocks[:blkLen]...)

	p = append(p, s.FarmTier)
	slotLen := len(s.FarmSlots)
	if slotLen > 255 {
		slotLen = 255
	}
	p = append(p, byte(slotLen))
	for _, fs := range s.FarmSlots[:slotLen] {
		p = append(p, fs.FieldA, fs.FieldB, fs.Occupied)
	}
	return p
}

// NotiDNLOwnTownPayload encodes NOTI 2089 (0x829, handler 0x1409ae300).
func NotiDNLOwnTownPayload(s DNLTownSnapshot) []byte {
	p := make([]byte, 0, 128)
	p = appendTownSharedHeader(p, s)
	p = add32(p, s.SealPoints)
	return p
}

// DNLEnterTownAck encodes ACK 1922 (0x782, handler 0x1409ac8f0).
func DNLEnterTownAck(s DNLTownSnapshot) []byte {
	p := make([]byte, 0, 160)
	p = append(p, 1)
	p = appendTownSharedHeader(p, s)

	npcLen := len(s.NPCs)
	if npcLen > 255 {
		npcLen = 255
	}
	p = append(p, byte(npcLen))
	for _, n := range s.NPCs[:npcLen] {
		p = add32(p, n.NPCID)
		p = append(p, n.Level)
		p = add16(p, n.Intimacy)
	}

	p = add32(p, s.SealPoints)
	p = add32(p, s.TownLevel)

	mLen := len(s.Missions)
	if mLen > 255 {
		mLen = 255
	}
	p = append(p, byte(mLen))
	for _, m := range s.Missions[:mLen] {
		p = add32(p, m.ID)
		p = add32(p, m.Progress)
		p = add32(p, m.Target)
		p = append(p, m.Rewarded)
	}
	p = add32(p, s.Extra)
	return p
}

// NotiDNLNPCListPayload encodes NOTI 2082/2083 (0x822/0x823, handler 0x1409aea90).
func NotiDNLNPCListPayload(npcs []DNLNPCInfo) []byte {
	count := len(npcs)
	if count > 255 {
		count = 255
	}
	p := make([]byte, 0, 1+count*26)
	p = append(p, byte(count))
	for _, n := range npcs[:count] {
		p = add32(p, n.NPCID)
		p = append(p, n.Level)
		p = add16(p, n.Intimacy)
		p = append(p, n.DailyDonate)
		p = add32(p, n.P4)
		p = add32(p, n.P5)
		p = append(p, n.Greeted)
		p = add32(p, n.P7)
		p = append(p, n.Unlocked)
		subLen := len(n.Subs)
		if subLen > 255 {
			subLen = 255
		}
		p = append(p, byte(subLen))
		p = append(p, n.Subs[:subLen]...)
		p = append(p, n.TutorialStep)
	}
	return p
}

// NotiDNLTutorialSyncPayload encodes NOTI 2092 (0x82c, handler 0x1409ae9f0): u32 townLevel, u32 param.
func NotiDNLTutorialSyncPayload(townLevel, param uint32) []byte {
	p := make([]byte, 0, 8)
	p = add32(p, townLevel)
	p = add32(p, param)
	return p
}

// Simple / action-specific ACKs verified from DFO_unpacked.exe:

func DNLSimpleOK() []byte { return []byte{1} }

// DNLStorageActionAck encodes ACK 1893 (0x765, handler 0x1409bdf40): u8 ok=1 + 54 bytes (6*9 slots).
func DNLStorageActionAck() []byte {
	p := make([]byte, 55)
	p[0] = 1
	for i := 0; i < 6; i++ {
		p[1+i*9] = 0xff
	}
	return p
}

// DNLBuildingInteractAck encodes ACK 1908 (0x774, handler 0x1409ad800).
func DNLBuildingInteractAck(arg byte) []byte { return []byte{1, arg} }

// DNLProduceClaimAck encodes ACK 1911 (0x777, handler 0x140989050).
func DNLProduceClaimAck(slotPlusOne, result byte) []byte { return []byte{1, slotPlusOne, result} }

// DNLNPCGiftAck encodes ACK 1912 (0x778, handler 0x1409ad6d0): u8 ok, u32 npcID, u32 itemID, u8 lv, u16 intimacy.
func DNLNPCGiftAck(npcID, itemID uint32, level byte, intimacy uint16) []byte {
	p := make([]byte, 0, 12)
	p = append(p, 1)
	p = add32(p, npcID)
	p = add32(p, itemID)
	p = append(p, level)
	p = add16(p, intimacy)
	return p
}

// DNLFarmActionPair is one (id, state) trailing record inside ACK 1913 (0x1409adae0).
type DNLFarmActionPair struct {
	ID    uint32
	State byte
}

// DNLBuildingSkillRequest is CMD 1913 (0x779, writer 0x1409baaec): u8 op, u32 buildingID, u8 param.
type DNLBuildingSkillRequest struct {
	Op         byte
	BuildingID uint32
	Param      byte
}

func DecodeDNLBuildingSkillAction(p []byte) (DNLBuildingSkillRequest, error) {
	if len(p) < 6 {
		return DNLBuildingSkillRequest{}, fmt.Errorf("cmd 1913 requires >=6 bytes, got %d", len(p))
	}
	return DNLBuildingSkillRequest{
		Op:         p[0],
		BuildingID: binary.LittleEndian.Uint32(p[1:5]),
		Param:      p[5],
	}, nil
}

// DNLBuildingSkillAck encodes ACK 1913 (0x779, handler 0x1409adae0).
func DNLBuildingSkillAck(op byte, buildingID uint32, param byte, pairs []DNLFarmActionPair) []byte {
	count := len(pairs)
	if count > 255 {
		count = 255
	}
	p := make([]byte, 0, 8+count*5)
	p = append(p, 1, op)
	p = add32(p, buildingID)
	p = append(p, param, byte(count))
	for _, pr := range pairs[:count] {
		p = add32(p, pr.ID)
		p = append(p, pr.State)
	}
	return p
}

// DNLFarmActionAck encodes ACK 1913 (0x779, handler 0x1409adae0) with 0 trailing pairs.
func DNLFarmActionAck(op byte, slot uint32, state byte) []byte {
	return DNLBuildingSkillAck(op, slot, state, nil)
}

// DNLFarmCropActionRequest is CMD 1924 (0x784, writer 0x140971f35): u8 op, u32 slot, u32 seedID.
type DNLFarmCropActionRequest struct {
	Op     byte
	Slot   uint32
	SeedID uint32
}

func DecodeDNLFarmCropAction(p []byte) (DNLFarmCropActionRequest, error) {
	if len(p) < 9 {
		return DNLFarmCropActionRequest{}, fmt.Errorf("cmd 1924 requires >=9 bytes, got %d", len(p))
	}
	return DNLFarmCropActionRequest{
		Op:     p[0],
		Slot:   binary.LittleEndian.Uint32(p[1:5]),
		SeedID: binary.LittleEndian.Uint32(p[5:9]),
	}, nil
}

// DNLFarmCropEntry is one planted crop record inside NOTI 2090 (0x1409712c0).
type DNLFarmCropEntry struct {
	Slot     uint32
	SeedID   uint32
	FinishAt uint32
	Watered  byte
}

// NotiDNLFarmCropSyncPayload encodes NOTI 2090 (0x82a, handler 0x1409712c0).
func NotiDNLFarmCropSyncPayload(crops []DNLFarmCropEntry) []byte {
	count := len(crops)
	if count > 255 {
		count = 255
	}
	p := make([]byte, 0, 1+count*13)
	p = append(p, byte(count))
	for _, c := range crops[:count] {
		p = add32(p, c.Slot)
		p = add32(p, c.SeedID)
		p = add32(p, c.FinishAt)
		p = append(p, c.Watered)
	}
	return p
}

// NotiDNLThemeUnlockPayload encodes NOTI 2087 (0x827, handler 0x1409af0e0):
// three u8-length-prefixed byte lists (bg, tile, weather).
func NotiDNLThemeUnlockPayload(bgs, tiles, weathers []byte) []byte {
	clamp := func(b []byte) []byte {
		if len(b) > 255 {
			return b[:255]
		}
		return b
	}
	bgs, tiles, weathers = clamp(bgs), clamp(tiles), clamp(weathers)
	p := make([]byte, 0, 3+len(bgs)+len(tiles)+len(weathers))
	p = append(p, byte(len(bgs)))
	p = append(p, bgs...)
	p = append(p, byte(len(tiles)))
	p = append(p, tiles...)
	p = append(p, byte(len(weathers)))
	p = append(p, weathers...)
	return p
}

// DNLLandmarkSummonRequest is CMD 1918 (0x77e, writer 0x140999c38): u8 flag, 3*u32, char[41] msg.
type DNLLandmarkSummonRequest struct {
	Flag    byte
	A       uint32
	B       uint32
	C       uint32
	Message [41]byte
}

func DecodeDNLLandmarkSummon(p []byte) (DNLLandmarkSummonRequest, error) {
	if len(p) < 13 {
		return DNLLandmarkSummonRequest{}, fmt.Errorf("cmd 1918 requires >=13 bytes, got %d", len(p))
	}
	req := DNLLandmarkSummonRequest{
		Flag: p[0],
		A:    binary.LittleEndian.Uint32(p[1:5]),
		B:    binary.LittleEndian.Uint32(p[5:9]),
		C:    binary.LittleEndian.Uint32(p[9:13]),
	}
	if len(p) > 13 {
		copy(req.Message[:], p[13:])
	}
	return req, nil
}

// NotiDNLLandmarkStatePayload encodes NOTI 2085 (0x825, handler 0x140995e00).
func NotiDNLLandmarkStatePayload(ids []uint32, flagA, flagB byte) []byte {
	count := len(ids)
	if count > 255 {
		count = 255
	}
	p := make([]byte, 0, 3+count*4)
	p = append(p, byte(count))
	for _, id := range ids[:count] {
		p = add32(p, id)
	}
	p = append(p, flagA, flagB)
	return p
}

// DNLLandmarkEntry is one active landmark record inside NOTI 2088 (0x140995ea0).
type DNLLandmarkEntry struct {
	ActorID uint16
	F1      uint32
	F2      uint32
	F3      uint32
	F4      uint32
	F5      uint32
	Mode    byte
	F6      uint32
	F7      byte
	Message [41]byte
}

// NotiDNLLandmarkListPayload encodes NOTI 2088 (0x828, handler 0x140995ea0).
func NotiDNLLandmarkListPayload(entries []DNLLandmarkEntry) []byte {
	p := make([]byte, 0, 4+len(entries)*69)
	p = add32(p, uint32(len(entries)))
	for _, e := range entries {
		p = add16(p, e.ActorID)
		p = add32(p, e.F1)
		p = add32(p, e.F2)
		p = add32(p, e.F3)
		p = add32(p, e.F4)
		p = add32(p, e.F5)
		p = append(p, e.Mode)
		p = add32(p, e.F6)
		p = append(p, e.F7)
		p = append(p, e.Message[:]...)
	}
	return p
}

// NotiDNLVisitTownPayload encodes NOTI 2091 (0x82b, handler 0x1409af4a0):
// OwnerID..UnlockedBlocks (same layout as appendTownSharedHeader without FarmTier/FarmSlots/SealPoints).
func NotiDNLVisitTownPayload(s DNLTownSnapshot) []byte {
	p := make([]byte, 0, 128)
	p = add32(p, s.OwnerID)
	p = add32(p, s.AreaID)
	p = add32(p, s.BGID)
	p = add32(p, s.TileID)
	p = add32(p, s.Skin3ID)
	p = add32(p, uint32(len(s.Buildings)))
	for _, b := range s.Buildings {
		p = add32(p, b.TypeID)
		p = add32(p, b.X)
		p = add32(p, b.Y)
		p = add32(p, b.Level)
		p = add32(p, b.Extra1)
		p = add32(p, b.Extra2)
		p = append(p, b.SealFlag)
	}
	p = add32(p, uint32(len(s.Decos)))
	for _, d := range s.Decos {
		p = add32(p, d.DecoID)
		p = add32(p, d.X)
		p = add32(p, d.Y)
		p = add32(p, d.Flip)
		p = add32(p, d.Extra)
	}
	blkLen := len(s.UnlockedBlocks)
	if blkLen > 255 {
		blkLen = 255
	}
	p = append(p, byte(blkLen))
	p = append(p, s.UnlockedBlocks[:blkLen]...)
	return p
}

// DNLFarmHarvestAck encodes ACK 1914 (0x77a, handler 0x1409ad4b0).
func DNLFarmHarvestAck(a, b, c byte) []byte { return []byte{1, a, b, c} }

// DNLVisitActionAck encodes ACK 1917 (0x77d, handler 0x140995610).
func DNLVisitActionAck(a byte, b uint16, c byte) []byte {
	p := make([]byte, 0, 5)
	p = append(p, 1, a)
	p = add16(p, b)
	p = append(p, c)
	return p
}

// DNLTownListAck encodes ACK 1918 (0x77e, handler 0x140995480): u8 ok + 4*u32.
func DNLTownListAck(a, b, c, d uint32) []byte {
	p := make([]byte, 0, 17)
	p = append(p, 1)
	p = add32(p, a)
	p = add32(p, b)
	p = add32(p, c)
	p = add32(p, d)
	return p
}

// DNLLikeTownAck encodes ACK 1919 (0x77f, handler 0x140994ec0).
func DNLLikeTownAck(res byte) []byte { return []byte{1, res} }

// DNLCraftActionAck encodes ACK 1923 (0x783, handler 0x140988d20).
func DNLCraftActionAck(a, b uint32) []byte {
	p := make([]byte, 0, 9)
	p = append(p, 1)
	p = add32(p, a)
	p = add32(p, b)
	return p
}

// DNLCraftBoosterAck encodes ACK 1925 (0x785, handler 0x140989010).
func DNLCraftBoosterAck(a, b, c uint32) []byte {
	p := make([]byte, 0, 13)
	p = append(p, 1)
	p = add32(p, a)
	p = add32(p, b)
	p = add32(p, c)
	return p
}

// DNLFishingActionAck encodes ACK 1926 (0x786, handler 0x140982250): u8 ok + 3*u32.
func DNLFishingActionAck(a, b, c uint32) []byte {
	p := make([]byte, 0, 13)
	p = append(p, 1)
	p = add32(p, a)
	p = add32(p, b)
	p = add32(p, c)
	return p
}

// DNLFishingStartAck encodes ACK 1926 for Mode=1 (start fishing -> opens minigame UI 0x489):
// u8 ok=1, u32 actionRes=0, u32 param2=0, u32 subMode=1, u32 target (17 bytes total).
func DNLFishingStartAck(target uint32) []byte {
	p := make([]byte, 0, 17)
	p = append(p, 1)
	p = add32(p, 0)
	p = add32(p, 0)
	p = add32(p, 1)
	p = add32(p, target)
	return p
}

// DNLFishingCatchAck encodes ACK 1926 for Mode=2 success (0x14098262e -> 0x140981460):
// u8 ok=1, u32 actionRes=1, u32 param2=0, u32 subMode=1, u32 fishID, u32 size (21 bytes total).
func DNLFishingCatchAck(fishID, size uint32) []byte {
	p := make([]byte, 0, 21)
	p = append(p, 1)
	p = add32(p, 1)
	p = add32(p, 0)
	p = add32(p, 1)
	p = add32(p, fishID)
	p = add32(p, size)
	return p
}

// DNLFishingFailAck encodes ACK 1926 for Mode=2 fail/cancel (0x1409825f3 -> 0x140981400):
// u8 ok=1, u32 actionRes=1, u32 param2=0, u32 subMode=2, u32 itemID (17 bytes total).
func DNLFishingFailAck(itemID uint32) []byte {
	p := make([]byte, 0, 17)
	p = append(p, 1)
	p = add32(p, 1)
	p = add32(p, 0)
	p = add32(p, 2)
	p = add32(p, itemID)
	return p
}

// NotiDNLSealPayload encodes NOTI 2086 (0x826, handler 0x140989160): u32 sealCount.
func NotiDNLSealPayload(sealCount uint32) []byte {
	return add32(make([]byte, 0, 4), sealCount)
}

// NotiDNLPlayPointPayload encodes NOTI 2096 (0x830, handler 0x140989480): u32 playPoint.
func NotiDNLPlayPointPayload(playPoint uint32) []byte {
	return add32(make([]byte, 0, 4), playPoint)
}

// DNLInventoryEntry is one item record inside NOTI 2094/2095.
type DNLInventoryEntry struct {
	ItemID  uint32
	SlotIdx byte
	Count   uint32
	Param1  uint32
	Param2  uint32
	Extra6  [6]uint32 // only emitted when SpaceType == 3
}

// DNLInventorySpace is one DNLInventory container (0=bag, 1=BB storage, 2=recipes, 3=queue).
type DNLInventorySpace struct {
	SpaceType   uint32
	TierPlusOne byte
	Items       []DNLInventoryEntry
}

func appendDNLInventorySpace(p []byte, sp DNLInventorySpace) []byte {
	p = add32(p, sp.SpaceType)
	p = append(p, sp.TierPlusOne)
	p = add32(p, uint32(len(sp.Items)))
	for _, it := range sp.Items {
		p = add32(p, it.ItemID)
		p = append(p, it.SlotIdx)
		p = add32(p, it.Count)
		p = add32(p, it.Param1)
		p = add32(p, it.Param2)
		if sp.SpaceType == 3 {
			for _, ex := range it.Extra6 {
				p = add32(p, ex)
			}
		}
	}
	return p
}

// NotiDNLInventoryFullPayload encodes NOTI 2094 (0x82e, handler 0x1409891b0).
func NotiDNLInventoryFullPayload(spaces []DNLInventorySpace) []byte {
	p := make([]byte, 0, 64)
	p = add32(p, uint32(len(spaces)))
	for _, sp := range spaces {
		p = appendDNLInventorySpace(p, sp)
	}
	return p
}

// NotiDNLInventorySyncPayload encodes NOTI 2095 (0x82f, handler 0x1409894d0).
func NotiDNLInventorySyncPayload(sp DNLInventorySpace) []byte {
	return appendDNLInventorySpace(make([]byte, 0, 32), sp)
}

// DNLStorageMoveRequest is CMD 1909 (0x775, writer 0x14098bb9a): u8 slotIdx, u32 itemID, u32 count, u8 flag.
type DNLStorageMoveRequest struct {
	SlotIdx byte
	ItemID  uint32
	Count   uint32
	Flag    byte
}

func DecodeDNLStorageMove(p []byte) (DNLStorageMoveRequest, error) {
	if len(p) < 10 {
		return DNLStorageMoveRequest{}, fmt.Errorf("cmd 1909 requires >=10 bytes, got %d", len(p))
	}
	return DNLStorageMoveRequest{
		SlotIdx: p[0],
		ItemID:  binary.LittleEndian.Uint32(p[1:5]),
		Count:   binary.LittleEndian.Uint32(p[5:9]),
		Flag:    p[9],
	}, nil
}

// DNLFishingActionRequest decodes CMD 1926 (0x786, writers 0x140982da8 / 0x140982e7f).
type DNLFishingActionRequest struct {
	A      uint32
	B      uint32
	RodID  uint32
	BaitID uint32
	C      uint32
	Mode   uint32
}

func DecodeDNLFishingAction(p []byte) (DNLFishingActionRequest, error) {
	if len(p) < 12 {
		return DNLFishingActionRequest{}, fmt.Errorf("cmd 1926 requires >=12 bytes, got %d", len(p))
	}
	req := DNLFishingActionRequest{
		A:     binary.LittleEndian.Uint32(p[0:4]),
		B:     binary.LittleEndian.Uint32(p[4:8]),
		RodID: binary.LittleEndian.Uint32(p[8:12]),
	}
	if len(p) >= 16 {
		req.BaitID = binary.LittleEndian.Uint32(p[12:16])
	}
	if len(p) >= 20 {
		req.C = binary.LittleEndian.Uint32(p[16:20])
	}
	if len(p) >= 24 {
		req.Mode = binary.LittleEndian.Uint32(p[20:24])
	}
	return req, nil
}
