package protocol

import (
	"encoding/binary"
	"testing"
)

func TestDecodeMakePvPRoomRequest(t *testing.T) {
	name := "AI Duel"
	buf := make([]byte, 0, 32)
	buf = append(buf, 0)
	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], uint32(len(name)))
	buf = append(buf, u32[:]...)
	buf = append(buf, name...)
	var u16 [2]byte
	binary.LittleEndian.PutUint16(u16[:], 50000)
	buf = append(buf, u16[:]...)
	buf = append(buf, 0, 2, 1)

	req, err := DecodeMakePvPRoomRequest(buf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.Name != name || req.MapIndex != 50000 || req.RoomType != 2 || req.ArcadeDifficulty != 1 {
		t.Fatalf("unexpected decoded request: %+v", req)
	}
}

func TestEncodePvPRoomInfoNoti(t *testing.T) {
	var seats [8]PvPSeat
	seats[0] = PvPSeat{State: 1, ActorID: 42}
	body := EncodePvPRoomInfoNoti([]PvPRoomInfo{{
		RoomID:            1,
		UseDefaultName:    false,
		Name:              "Arena AI",
		State:             PvPRoomStateWaiting,
		HostSeat:          0,
		MapIndex:          DefaultPvPMapIndex,
		GameMode:          PvPModeArcadeAI,
		Seats:             seats,
		ExtraFlag:         0,
		ArcadeStageOrDiff: 0,
	}})
	// 2 (count) + 2 (id) + 1 (flag) + 4 (len) + 8 (name) + 1 + 1 + 2 + 1 + 24 (seats) + 1 + 4 = 51
	if len(body) != 51 {
		t.Fatalf("got len %d, want 51", len(body))
	}
	if binary.LittleEndian.Uint16(body[0:2]) != 1 {
		t.Fatalf("room count mismatch")
	}
	if binary.LittleEndian.Uint16(body[2:4]) != 1 {
		t.Fatalf("room id mismatch")
	}
	if body[4] != 0 || binary.LittleEndian.Uint32(body[5:9]) != 8 || string(body[9:17]) != "Arena AI" {
		t.Fatalf("room name encoding mismatch")
	}
	if body[17] != PvPRoomStateWaiting || body[18] != 0 || binary.LittleEndian.Uint16(body[19:21]) != DefaultPvPMapIndex || body[21] != PvPModeArcadeAI {
		t.Fatalf("room header mismatch: state=%d hostSeat=%d map=%d mode=%d", body[17], body[18], binary.LittleEndian.Uint16(body[19:21]), body[21])
	}
	if body[22] != 1 || binary.LittleEndian.Uint16(body[23:25]) != 42 {
		t.Fatalf("seat 0 mismatch")
	}
	if PvPModePractice != 6 || PracticeDefaultPvPMapIndex != 3 {
		t.Fatalf("practice constants mismatch: mode=%d defaultMap=%d", PvPModePractice, PracticeDefaultPvPMapIndex)
	}
	if PvPEmptySeatActorID != 0xffff {
		t.Fatalf("PvPEmptySeatActorID=%#x want 0xffff", PvPEmptySeatActorID)
	}
	if SanitizePvPMapIndex(0) != 0 || SanitizePvPMapIndex(7) != 7 || SanitizePvPMapIndex(8) != 0 || SanitizePvPMapIndex(50000) != 0 {
		t.Fatalf("SanitizePvPMapIndex bounds check failed")
	}
	rs := EncodePvPRoomStateNoti(7, PvPRoomStateWaiting, 0, 3, PvPModeHiddenAPC, 0)
	if len(rs) != 11 || binary.LittleEndian.Uint16(rs[0:2]) != 7 || rs[2] != PvPRoomStateWaiting || rs[3] != 0 || binary.LittleEndian.Uint16(rs[4:6]) != 3 || rs[6] != PvPModeHiddenAPC {
		t.Fatalf("EncodePvPRoomStateNoti mismatch: %x", rs)
	}
	ss := EncodePvPSeatStateNoti(7, PvPModeHiddenAPC, []PvPSeatUpdate{{SeatIdx: 0, State: 0, ActorID: PvPEmptySeatActorID}})
	if len(ss) != 8 || binary.LittleEndian.Uint16(ss[0:2]) != 7 || ss[2] != PvPModeHiddenAPC || ss[3] != 1 || ss[4] != 0 || ss[5] != 0 || binary.LittleEndian.Uint16(ss[6:8]) != PvPEmptySeatActorID {
		t.Fatalf("EncodePvPSeatStateNoti mismatch: %x", ss)
	}
	endBody := EncodeEndPvPNoti(0, 120, 2, 5000, []PvPEndPlayerResult{{
		ActorID: 42,
		Grade:   2,
		ExpGain: 120,
		Wins:    99,
		Losses:  50,
		Kills:   1,
		Deaths:  0,
		NewRP:   850,
	}})
	if len(endBody) != 11+31+15 {
		t.Fatalf("EncodeEndPvPNoti len=%d want 57", len(endBody))
	}
	if got := binary.LittleEndian.Uint32(endBody[11+2 : 11+6]); got != 1 {
		t.Fatalf("NOTI 47 row[2:6] kills=%d want 1 (must not carry ExpGain)", got)
	}
	if got := binary.LittleEndian.Uint32(endBody[11+19 : 11+23]); got != 1 {
		t.Fatalf("NOTI 47 row[19:23] kills=%d want 1 (must not carry lifetime Wins)", got)
	}
	if got := binary.LittleEndian.Uint32(endBody[11+23 : 11+27]); got != 0 {
		t.Fatalf("NOTI 47 row[23:27] deaths=%d want 0 (must not carry lifetime Losses)", got)
	}
	if got := binary.LittleEndian.Uint32(endBody[11+27 : 11+31]); got != 850 {
		t.Fatalf("NOTI 47 row[27:31] newRP=%d want 850", got)
	}
}

func TestPvPRecordAndAPCMatchingEncoders(t *testing.T) {
	rec := EncodePvPRecordNoti(PvPRecord{Wins: 3, Losses: 1, RP: 850, Grade: 2, PvPExp: 120, WinStreak: 2})
	if len(rec) != 21 {
		t.Fatalf("record len=%d want 21", len(rec))
	}
	if binary.LittleEndian.Uint32(rec[8:12]) != 120 || rec[12] != 2 || binary.LittleEndian.Uint32(rec[13:17]) != 850 || binary.LittleEndian.Uint32(rec[17:21]) != PvPWarmUpGames {
		t.Fatalf("record field mismatch (fallback playCount): %x", rec)
	}
	recExplicit := EncodePvPRecordNoti(PvPRecord{Wins: 8, Losses: 5, RP: 1025, Grade: 3, PvPExp: 30000, WinStreak: 0, PlayCount: 13})
	if binary.LittleEndian.Uint32(recExplicit[17:21]) != 13 {
		t.Fatalf("record explicit playCount mismatch: %d want 13", binary.LittleEndian.Uint32(recExplicit[17:21]))
	}
	fair := EncodeFairPvPScoreAck(7, PvPRecord{Wins: 3, Losses: 1, RP: 850, Grade: 2, PvPExp: 120, WinStreak: 2})
	if len(fair) != 71 || fair[0] != 1 || binary.LittleEndian.Uint16(fair[1:3]) != 7 || fair[4] != 1 ||
		binary.LittleEndian.Uint32(fair[7:11]) != 3 || binary.LittleEndian.Uint32(fair[11:15]) != 1 ||
		fair[15] != 2 || binary.LittleEndian.Uint32(fair[18:22]) != 850 ||
		binary.LittleEndian.Uint32(fair[22:26]) != 120 || binary.LittleEndian.Uint32(fair[26:30]) != PvPWarmUpGames ||
		binary.LittleEndian.Uint32(fair[30:34]) != 2 || fair[62] != 0 ||
		binary.LittleEndian.Uint32(fair[63:67]) != 850 || binary.LittleEndian.Uint32(fair[67:71]) != PvPWarmUpGames {
		t.Fatalf("EncodeFairPvPScoreAck mismatch (len=%d): %x", len(fair), fair)
	}
	apc := EncodeAPCMatchingDataNoti(800, true)
	if len(apc) != 5 || binary.LittleEndian.Uint32(apc[0:4]) != 800 || apc[4] != 1 {
		t.Fatalf("apc matching data mismatch: %x", apc)
	}
	ackZero := EncodeRequestIntegratedMatchingAck(0, 0)
	if len(ackZero) != 12 || ackZero[0] != 1 {
		t.Fatalf("integrated matching zero ack mismatch: %x", ackZero)
	}
	ackMode := EncodeRequestIntegratedMatchingAck(1, 2)
	if len(ackMode) != 4 || ackMode[0] != 1 || ackMode[1] != 1 || binary.LittleEndian.Uint16(ackMode[2:4]) != 2 {
		t.Fatalf("integrated matching mode ack mismatch: %x", ackMode)
	}
	chAck := EncodePvPChannelInfoAck(900, []PvPChannelOccupancy{{ChannelID: 71, CurUsers: 12, MaxUsers: 300}})
	if len(chAck) != 18 || chAck[0] != 1 || binary.LittleEndian.Uint32(chAck[1:5]) != 900 || chAck[5] != 1 {
		t.Fatalf("channel info ack mismatch: %x", chAck)
	}
}

func TestDecodeAPCPvPPackets(t *testing.T) {
	startBuf := make([]byte, 13)
	binary.LittleEndian.PutUint32(startBuf[0:4], 1296)
	binary.LittleEndian.PutUint32(startBuf[4:8], 0)
	startBuf[8] = 2
	binary.LittleEndian.PutUint32(startBuf[9:13], 800)
	st, err := DecodeAPCPvPStartRequest(startBuf)
	if err != nil || st.AICharIndex != 1296 || st.GrowType != 2 || st.BaseRP != 800 {
		t.Fatalf("start decode mismatch: %+v err=%v", st, err)
	}

	resBuf := []byte{0, 0, 75, 1, 0x20, 0x03, 0, 0}
	res, err := DecodeAPCPvPResultRequest(resBuf)
	if err != nil || res.ResultCode != 0 || res.PlayerHPPercent != 75 || res.APCRP != 800 {
		t.Fatalf("result decode mismatch: %+v err=%v", res, err)
	}

	rndBuf := make([]byte, 13)
	rndBuf[0] = 1
	binary.LittleEndian.PutUint32(rndBuf[1:5], 1201)
	rndBuf[5] = 5 // MaxRound
	rndBuf[6] = 2 // RoundNum (1-based)
	binary.LittleEndian.PutUint32(rndBuf[7:11], 45)
	rndBuf[11] = 0
	rndBuf[12] = 1 // WinFlag
	rnd, err := DecodeArcadeRoundInfoRequest(rndBuf)
	if err != nil || rnd.EventType != 1 || rnd.WinFlag != 1 || rnd.AICharIndex != 1201 || rnd.RoundNum != 2 || rnd.MaxRound != 5 || rnd.ElapsedSec != 45 {
		t.Fatalf("round decode mismatch: %+v err=%v", rnd, err)
	}
}

func TestPvPMissionPacketCodecs(t *testing.T) {
	entries := []PvPMissionEntry{
		{MissionID: 100, CurCount: 1, MaxCount: 1},
		{MissionID: 1, CurCount: 2, MaxCount: 5, Repeatable: true, ClearCount: 3},
	}
	raw := EncodePvPMissionListNoti(entries)
	// 1 + 10 (non-repeatable) + 14 (repeatable) = 25 bytes
	if len(raw) != 25 || raw[0] != 2 {
		t.Fatalf("EncodePvPMissionListNoti unexpected len/count: len=%d raw=%x", len(raw), raw)
	}
	if binary.LittleEndian.Uint16(raw[1:3]) != 100 ||
		binary.LittleEndian.Uint32(raw[3:7]) != 1 ||
		binary.LittleEndian.Uint32(raw[7:11]) != 1 {
		t.Fatalf("entry 0 mismatch: %x", raw[1:11])
	}
	if binary.LittleEndian.Uint16(raw[11:13]) != 1 ||
		binary.LittleEndian.Uint32(raw[13:17]) != 2 ||
		binary.LittleEndian.Uint32(raw[17:21]) != 5 ||
		binary.LittleEndian.Uint32(raw[21:25]) != 3 {
		t.Fatalf("entry 1 mismatch: %x", raw[11:25])
	}

	raw566 := EncodeUpdateNewDailyPvPMissionNoti(PvPMissionGradeDaily, entries[:1])
	if len(raw566) != 12 || raw566[0] != PvPMissionGradeDaily || raw566[1] != 1 {
		t.Fatalf("EncodeUpdateNewDailyPvPMissionNoti mismatch: %x", raw566)
	}

	req := make([]byte, 1+2*6)
	req[0] = 2
	binary.LittleEndian.PutUint16(req[1:3], PvPMissionStatAttackDamageSum)
	binary.LittleEndian.PutUint32(req[3:7], 700)
	binary.LittleEndian.PutUint16(req[7:9], PvPMissionStatGetHasteSum)
	binary.LittleEndian.PutUint32(req[9:13], 15)
	stats, err := DecodePvPMissionUserDataRequest(req)
	if err != nil || len(stats) != 2 || stats[0].StatType != 0x20 || stats[0].Value != 700 || stats[1].StatType != 0x23 || stats[1].Value != 15 {
		t.Fatalf("DecodePvPMissionUserDataRequest mismatch: stats=%+v err=%v", stats, err)
	}
	if _, err := DecodePvPMissionUserDataRequest([]byte{1, 0x20, 0x00}); err == nil {
		t.Fatalf("expected truncated error for short CMD 1746 body")
	}
	if _, err := DecodePvPMissionUserDataRequest(nil); err == nil {
		t.Fatalf("expected error for empty CMD 1746 body")
	}
}

func TestUserInfoBasicProbeEncodesPvPRPAndPlayCount(t *testing.T) {
	p, err := UserInfoBasicProbe(EntryBasicProbe{
		ActorServerID: 42,
		PvPGrade:      3,
		PvPRP:         1125,
		PvPPlayCount:  14,
		GuildID:       99,
		Character:     CharacterRow{Name: "A", Level: 100},
	})
	if err != nil {
		t.Fatalf("UserInfoBasicProbe: %v", err)
	}
	// tailStart follows 138 fixed bytes + name(1) + job/grow/lvl/pvpGrade/0(5) + eqCount(1).
	tailStart := 138 + 1 + 5 + 1
	if got := p[138+1+3]; got != 3 {
		t.Fatalf("PvPGrade=%d want 3", got)
	}
	if got := binary.LittleEndian.Uint32(p[tailStart+8 : tailStart+12]); got != 1125 {
		t.Fatalf("PvPRP=%d want 1125", got)
	}
	if got := binary.LittleEndian.Uint32(p[tailStart+12 : tailStart+16]); got != 14 {
		t.Fatalf("PvPPlayCount=%d want 14", got)
	}
	if got := binary.LittleEndian.Uint32(p[tailStart+17 : tailStart+21]); got != 99 {
		t.Fatalf("GuildID=%d want 99", got)
	}
}
