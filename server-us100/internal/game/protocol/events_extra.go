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

	CmdEv514Valentine uint16 = 1964 // 0x7ac

	NotiEv511MusicStatus   uint16 = 2132
	NotiEv511MusicSchedule uint16 = 2133
	NotiEv615JarShop       uint16 = 2151
	NotiEv514Valentine     uint16 = 2168
	NotiEv599AttendanceWar uint16 = 2169
	NotiEv518HimanStella   uint16 = 2213
	NotiEv519PresentMintai uint16 = 2224
	NotiEv878Birthday17th  uint16 = 2270
)

// Ev511MusicFestivalStatus encodes NOTI 2132 (20 bytes, 0x1405393b0).
func Ev511MusicFestivalStatus(step, score int16, totalGauge uint32, gaugeReady byte, curBuff int16, musicState byte, arg1, arg2 uint32) []byte {
	p := make([]byte, 20)
	binary.LittleEndian.PutUint16(p[0:2], uint16(step))
	binary.LittleEndian.PutUint16(p[2:4], uint16(score))
	binary.LittleEndian.PutUint32(p[4:8], totalGauge)
	p[8] = gaugeReady
	binary.LittleEndian.PutUint16(p[9:11], uint16(curBuff))
	p[11] = musicState
	binary.LittleEndian.PutUint32(p[12:16], arg1)
	binary.LittleEndian.PutUint32(p[16:20], arg2)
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

// Ev514ValentineStatus encodes NOTI 2168 (38 bytes, 0x14048c820).
// Sequence count uses 0xff when no pending draw slots are active; unused
// lastRewards entries are filled with 0xff so the UI hides empty icons.
func Ev514ValentineStatus(dailyDraws, points uint16, dungeonProgress, seqCount byte, lastRewards [8]byte, accumClaimMask uint8) []byte {
	p := make([]byte, 38)
	binary.LittleEndian.PutUint16(p[0:2], dailyDraws)
	binary.LittleEndian.PutUint16(p[2:4], points)
	p[4] = dungeonProgress
	p[5] = seqCount
	copy(p[6:14], lastRewards[:])
	p[14] = accumClaimMask
	return p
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
func Ev615JarShopStatus(totalDraws uint32, jarCounts [3]uint32, dailyFreeUsed bool, milestoneMask uint8) []byte {
	p := make([]byte, 28)
	binary.LittleEndian.PutUint32(p[0:4], totalDraws)
	for i := 0; i < 3; i++ {
		binary.LittleEndian.PutUint32(p[4+i*4:8+i*4], jarCounts[i])
	}
	if dailyFreeUsed {
		p[16] = 1
	}
	p[17] = milestoneMask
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
