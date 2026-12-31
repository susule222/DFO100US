package protocol

import (
	"encoding/binary"
	"fmt"
)

// Safe, client-implemented US100 list/event.lst event IDs, command IDs, and
// fixed-struct status notification IDs verified against DFO_unpacked.exe.
const (
	EventIDThreeBuff             uint16 = 89
	EventIDDailyGift             uint16 = 320
	EventIDNewbieMinInfo         uint16 = 390
	EventIDNewFriendHighFive     uint16 = 413
	EventIDNewbieParty           uint16 = 502
	EventIDMusicFestival         uint16 = 511
	EventIDValentineWhiteDay     uint16 = 514
	EventIDHimanStellaNewSong    uint16 = 518
	EventIDPresentForMintai      uint16 = 519
	EventIDAttendanceWar         uint16 = 599
	EventIDJarShop               uint16 = 615
	EventIDEpicDropBuff          uint16 = 616
	EventIDWeeklyTimeAttendance  uint16 = 620
	EventIDPcRoomContractPremium uint16 = 675
	EventIDNewbieChat            uint16 = 800
	EventIDJobSupport            uint16 = 852
	EventIDDnf17thBirthday       uint16 = 878

	CmdEv320DailyGift     uint16 = 1405 // 0x57d
	CmdEv514Valentine     uint16 = 1964 // 0x7ac
	CmdEv599AttendanceWar uint16 = 1970 // 0x7b2

	NotiVariousBuffAdd     uint16 = 473  // 0x1d9 (0x14300f9d0)
	NotiVariousBuffRemove  uint16 = 474  // 0x1da (0x1430102e0)
	NotiEv320DailyGift     uint16 = 1340 // 0x53c
	NotiEv413FriendInfo    uint16 = 1610 // 0x64a (0x1415f0bc0)
	NotiEv502NewbieParty   uint16 = 1872 // 0x750 (0x140c5e8b0)
	NotiEv511MusicStatus   uint16 = 2132
	NotiEv511MusicSchedule uint16 = 2133
	NotiEv615JarShop       uint16 = 2151
	NotiEv616EpicDropBuff  uint16 = 2152 // 0x868 (0x1404dc485)
	NotiEv620WeeklyTime    uint16 = 2162 // 0x872
	NotiEv514Valentine     uint16 = 2168
	NotiEv599AttendanceWar uint16 = 2169
	NotiEv518HimanStella   uint16 = 2213
	NotiEv519PresentMintai uint16 = 2224
	NotiEv878Birthday17th  uint16 = 2270
)

// VariousBuffEntry describes one entry in NOTI 473 (0x1d9, 0x14300f9d0).
type VariousBuffEntry struct {
	BuffIndex uint32
	Param0    uint32
	Param1    uint32
	Overlap   uint32
}

// VariousBuffAdd encodes NOTI 473 (0x1d9, 1 + 16*N bytes, 0x14300f9d0).
func VariousBuffAdd(entries []VariousBuffEntry) []byte {
	if len(entries) > 255 {
		entries = entries[:255]
	}
	p := make([]byte, 1+len(entries)*16)
	p[0] = byte(len(entries))
	for i, e := range entries {
		off := 1 + i*16
		binary.LittleEndian.PutUint32(p[off:off+4], e.BuffIndex)
		binary.LittleEndian.PutUint32(p[off+4:off+8], e.Param0)
		binary.LittleEndian.PutUint32(p[off+8:off+12], e.Param1)
		binary.LittleEndian.PutUint32(p[off+12:off+16], e.Overlap)
	}
	return p
}

// VariousBuffRemove encodes NOTI 474 (0x1da, 1 + 4*N bytes, 0x1430102e0).
func VariousBuffRemove(buffIndices []uint32) []byte {
	if len(buffIndices) > 255 {
		buffIndices = buffIndices[:255]
	}
	p := make([]byte, 1+len(buffIndices)*4)
	p[0] = byte(len(buffIndices))
	for i, idx := range buffIndices {
		off := 1 + i*4
		binary.LittleEndian.PutUint32(p[off:off+4], idx)
	}
	return p
}

// Ev511MusicFestivalStatus encodes NOTI 2132 (20 bytes, 0x1405393b0).
// Field layout mapped to Event511 (+0x1a0..+0x1b4 & music schedule):
//
//	[0:2]   int16  step (preparation progress 0..20; >=15 unlocks Lv2 buffs)
//	[2:4]   int16  selectedBuff (active daily buff slot 0 or 1..14)
//	[4:8]   uint32 usedBuffMask (weekly bitmask of selected buff slots, bit slot)
//	[8]     uint8  encoreRight (1 = Encore weekly reset enabled)
//	[9:11]  int16  buffUseCount (dungeon runs used on cooldown buff, 0..30)
//	[11]    uint8  musicState (1 = active)
//	[12:16] uint32 serverTime
//	[16:20] uint32 curTime
func Ev511MusicFestivalStatus(step, selectedBuff int16, usedBuffMask uint32, encoreRight byte, buffUseCount int16, musicState byte, serverTime, curTime uint32) []byte {
	p := make([]byte, 20)
	binary.LittleEndian.PutUint16(p[0:2], uint16(step))
	binary.LittleEndian.PutUint16(p[2:4], uint16(selectedBuff))
	binary.LittleEndian.PutUint32(p[4:8], usedBuffMask)
	p[8] = encoreRight
	binary.LittleEndian.PutUint16(p[9:11], uint16(buffUseCount))
	p[11] = musicState
	binary.LittleEndian.PutUint32(p[12:16], serverTime)
	binary.LittleEndian.PutUint32(p[16:20], curTime)
	return p
}

// Ev511MusicFestivalSchedule encodes NOTI 2133 (9 bytes, 0x140539580).
func Ev511MusicFestivalSchedule(musicState byte, arg1, arg2 uint32) []byte {
	p := make([]byte, 9)
	p[0] = musicState
	binary.LittleEndian.PutUint32(p[1:5], arg1)
	binary.LittleEndian.PutUint32(p[5:9], arg2)
	return p
}

// Ev514ValentineStatus encodes NOTI 2168 (38 bytes, 0x14048c820 / 0x14067d170).
// p[4] holds remainingDaily (5..0; 0 shows "All gifts received for today!"),
// p[5] holds remainingClears (2..1, or 0 when remainingDaily == 0), p[6:22]
// holds drawn reward indices (0xff = unused), and p[22:30] marks claimed
// emoticons (1 byte per slot) expanded from accumClaimMask.
func Ev514ValentineStatus(dailyDraws, points uint16, remainingDaily, remainingClears byte, lastRewards [8]byte, accumClaimMask uint8) []byte {
	p := make([]byte, 38)
	binary.LittleEndian.PutUint16(p[0:2], dailyDraws)
	binary.LittleEndian.PutUint16(p[2:4], points)
	p[4] = remainingDaily
	p[5] = remainingClears
	for i := 6; i < 22; i++ {
		p[i] = 0xff
	}
	copy(p[6:14], lastRewards[:])
	for i := 0; i < 8; i++ {
		if (accumClaimMask & (1 << i)) != 0 {
			p[22+i] = 1
		}
	}
	return p
}

// DecodeEv599AttendanceWarCommand decodes CMD 1970 (0x7b2, 17B+ body).
// Wire layout from 0x140422800 / 0x140422870: u32 kind at [13:17] (0=daily 30m, 1=weekday 60m).
func DecodeEv599AttendanceWarCommand(p []byte) (kind uint32, err error) {
	if len(p) < 17 {
		return 0, fmt.Errorf("CMD 1970 payload too short: %d", len(p))
	}
	return binary.LittleEndian.Uint32(p[13:17]), nil
}

// Ev620WeeklyTimeStatus encodes NOTI 2162 (8 bytes, 0x14048cdd0).
func Ev620WeeklyTimeStatus(onlineSec uint32, claimedThisWeek, unlockedStages, claimedMask byte) []byte {
	p := make([]byte, 8)
	binary.LittleEndian.PutUint32(p[0:4], onlineSec)
	p[4] = claimedThisWeek
	p[5] = unlockedStages
	p[6] = claimedMask
	return p
}

// Ev320DailyGiftStatus encodes NOTI 1340 (1 byte, 0x1406c5ce3).
func Ev320DailyGiftStatus(claimed bool) []byte {
	if claimed {
		return []byte{1}
	}
	return []byte{0}
}

// DecodeEv514ValentineCommand decodes CMD 1964 (0x7ac, 18B+ body).
// Wire layout from 0x14067c7d5 / 0x14067c8e1: u32 action at [13:17], u8 arg at [17].
func DecodeEv514ValentineCommand(p []byte) (action uint32, arg byte, err error) {
	if len(p) < 18 {
		return 0, 0, fmt.Errorf("CMD 1964 payload too short: %d", len(p))
	}
	return binary.LittleEndian.Uint32(p[13:17]), p[17], nil
}

// Ev518HimanStellaStatus encodes NOTI 2213 (128 bytes = 32 * uint32, 0x14048b510).
func Ev518HimanStellaStatus(purchased [32]uint32) []byte {
	p := make([]byte, 128)
	for i, v := range purchased {
		binary.LittleEndian.PutUint32(p[i*4:i*4+4], v)
	}
	return p
}

// Ev519PresentMintaiStatus encodes NOTI 2224 (72 bytes = 9*u32 progress + 9*u32 made, 0x140304130).
func Ev519PresentMintaiStatus(progress, made [9]uint32) []byte {
	p := make([]byte, 72)
	for i := 0; i < 9; i++ {
		binary.LittleEndian.PutUint32(p[i*4:i*4+4], progress[i])
		binary.LittleEndian.PutUint32(p[36+i*4:40+i*4], made[i])
	}
	return p
}

// Ev599AttendanceWarStatus encodes NOTI 2169 (14 bytes, 0x140422240).
// Passing dayOfWeek = -1 instructs the client to resolve weekday locally.
func Ev599AttendanceWarStatus(dailyProgress, onlineSec uint32, claimedDaily, claimedWeekday bool, dayOfWeek int32) []byte {
	p := make([]byte, 14)
	binary.LittleEndian.PutUint32(p[0:4], dailyProgress)
	binary.LittleEndian.PutUint32(p[4:8], onlineSec)
	if claimedDaily {
		p[8] = 1
	}
	if claimedWeekday {
		p[9] = 1
	}
	binary.LittleEndian.PutUint32(p[10:14], uint32(dayOfWeek))
	return p
}

// Ev615JarShopStatus encodes NOTI 2151 (28 bytes, 0x1404dd050).
// Layout copied into Event615 +0xf8..+0x114:
//
//	[0:16]  [4]uint32 jarDrawnMask (Jar 0 unlimited stays 0; Jars 1..3 bitmask of drawn item indices)
//	[16]    uint8     dailyFreeUsed (0=free draw available, 1=used)
//	[17:20]           3 zero pad bytes
//	[20:24] uint32    totalDraws (paid draw count for 5/15/30/45/60 milestones)
//	[24:28] uint32    milestoneMask (bit 0..4 = milestone claimed)
func Ev615JarShopStatus(jarDrawnMask [4]uint32, dailyFreeUsed bool, totalDraws, milestoneMask uint32) []byte {
	p := make([]byte, 28)
	for i := 0; i < 4; i++ {
		binary.LittleEndian.PutUint32(p[i*4:i*4+4], jarDrawnMask[i])
	}
	if dailyFreeUsed {
		p[16] = 1
	}
	binary.LittleEndian.PutUint32(p[20:24], totalDraws)
	binary.LittleEndian.PutUint32(p[24:28], milestoneMask)
	return p
}

// Ev616EpicDropBuffStatus encodes NOTI 2152 (32 bytes, 0x868, 0x1404dc485).
// Layout copied into Event616 +0xe4..+0x103:
//
//	[0:12]  [6]uint16 counts (remaining activation counts indexed by buffType 1..5)
//	[12:24]           12 zero bytes
//	[24]    uint8     activeBuff (0=none, 1..5=selected buff)
//	[25:28]           3 zero pad bytes
//	[28:32] uint32    partSet (selected epic part set index for buffType 5)
func Ev616EpicDropBuffStatus(counts [6]uint16, activeBuff uint8, partSet uint32) []byte {
	p := make([]byte, 32)
	for i := 0; i < 6; i++ {
		binary.LittleEndian.PutUint16(p[i*2:i*2+2], counts[i])
	}
	p[24] = activeBuff
	binary.LittleEndian.PutUint32(p[28:32], partSet)
	return p
}

// Ev878Birthday17thStatus encodes NOTI 2270 (164 bytes, 0x1403033b0).
// Layout: 4B header + 20 * 8B slots (u32 progress at +0, u8 claimed at +4, 3B pad).
func Ev878Birthday17thStatus(header uint32, progress [20]uint32, claimed [20]bool) []byte {
	p := make([]byte, 164)
	binary.LittleEndian.PutUint32(p[0:4], header)
	for i := 0; i < 20; i++ {
		off := 4 + i*8
		binary.LittleEndian.PutUint32(p[off:off+4], progress[i])
		if claimed[i] {
			p[off+4] = 1
		}
	}
	return p
}

// Ev413FriendInfo encodes NOTI 1610 (16 bytes, 0x64a, handler 0x1415f0bc0):
//
//	[0:4]   uint32 val0 (stored at obj+0x20)
//	[4:8]   uint32 val1 (stored at obj+0x28)
//	[8:12]  int32  cap0 (stored at obj+0x24; -1 keeps current/default)
//	[12:16] int32  cap1 (stored at obj+0x2c; -1 keeps script default 20/50)
func Ev413FriendInfo(val0, val1 uint32, cap0, cap1 int32) []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint32(p[0:4], val0)
	binary.LittleEndian.PutUint32(p[4:8], val1)
	binary.LittleEndian.PutUint32(p[8:12], uint32(cap0))
	binary.LittleEndian.PutUint32(p[12:16], uint32(cap1))
	return p
}

// Ev502NewbiePartyStatus encodes NOTI 1872 (19 bytes, 0x750, handler 0x140c5e8b0):
//
//	[0]     uint8  userFlag (0/2 -> both coins get weekly limit 300; 1 -> newbie/old split)
//	[1:5]   uint32 coin0 (Warm Greetings 50009127, weekly acquired count 0..300)
//	[5:9]   uint32 coin1 (Budding Sprout 50009126, weekly acquired count 0..300)
//	[9:13]  uint32 weeklyLogin (days logged in this week, target 3)
//	[13:17] uint32 weeklyDungeon (proper dungeon clears this week, target 30)
//	[17]    uint8  loginClaimed (0/1)
//	[18]    uint8  dungeonClaimed (0/1)
func Ev502NewbiePartyStatus(userFlag byte, coin0, coin1, weeklyLogin, weeklyDungeon uint32, loginClaimed, dungeonClaimed bool) []byte {
	p := make([]byte, 19)
	p[0] = userFlag
	binary.LittleEndian.PutUint32(p[1:5], coin0)
	binary.LittleEndian.PutUint32(p[5:9], coin1)
	binary.LittleEndian.PutUint32(p[9:13], weeklyLogin)
	binary.LittleEndian.PutUint32(p[13:17], weeklyDungeon)
	if loginClaimed {
		p[17] = 1
	}
	if dungeonClaimed {
		p[18] = 1
	}
	return p
}
