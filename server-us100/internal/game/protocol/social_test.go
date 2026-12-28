package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestSocialCodecsAndASCIISanitizer(t *testing.T) {
	if got := SanitizeWireASCII("Hi 测试 Friend!", 32); got != "Hi    Friend!" {
		t.Fatalf("SanitizeWireASCII = %q", got)
	}

	// CMD 17 -> NOTI 12
	var cmd17 []byte
	cmd17 = append(cmd17, ChatTypeOneOnOne)
	cmd17 = add16(cmd17, 20001)
	cmd17 = add32(cmd17, 0)
	cmd17 = appendWireString(cmd17, "hello silent", 255)
	cmd17 = appendWireString(cmd17, "Silent92", 16)
	cmd17 = append(cmd17, 1)
	chatReq, err := DecodeChatRequest(cmd17)
	if err != nil {
		t.Fatalf("DecodeChatRequest: %v", err)
	}
	if chatReq.Type != ChatTypeOneOnOne || chatReq.TargetActor != 20001 || chatReq.Message != "hello silent" || chatReq.TargetName != "Silent92" || chatReq.ServerID != 1 {
		t.Fatalf("DecodeChatRequest = %+v", chatReq)
	}
	noti12, err := EncodeChatNoti(ChatTypeWhisper, 20001, 1, "Hi there!", "Silent92")
	if err != nil {
		t.Fatalf("EncodeChatNoti: %v", err)
	}
	if noti12[0] != ChatTypeWhisper || binary.LittleEndian.Uint16(noti12[1:3]) != 20001 || noti12[3] != 1 {
		t.Fatalf("NOTI 12 header mismatch: %x", noti12)
	}
	msg, rest, err := readWireString(noti12[4:])
	if err != nil || msg != "Hi there!" {
		t.Fatalf("NOTI 12 msg=%q err=%v", msg, err)
	}
	sender, tail, err := readWireString(rest)
	if err != nil || sender != "Silent92" || len(tail) != 0 {
		t.Fatalf("NOTI 12 sender=%q tail=%d err=%v", sender, len(tail), err)
	}

	// CMD 290 -> NOTI 273
	cmd290 := append(add16(nil, 20001), 1)
	cmd290 = appendWireString(cmd290, "Silent92", 32)
	fReq, err := DecodeFriendAddRequest(cmd290)
	if err != nil || fReq.TargetActor != 20001 || fReq.ServerID != 1 || fReq.CharName != "Silent92" {
		t.Fatalf("DecodeFriendAddRequest = %+v err=%v", fReq, err)
	}
	noti273, err := EncodeFriendAddNoti([]FriendRow{{
		ServerID:  1,
		ChannelID: 2,
		CharName:  "Silent92",
		Level:     75,
		Job:       3,
		GrowType:  1,
		Online:    1,
	}})
	if err != nil {
		t.Fatalf("EncodeFriendAddNoti: %v", err)
	}
	if binary.LittleEndian.Uint32(noti273[0:4]) != 1 || binary.LittleEndian.Uint32(noti273[4:8]) != 1 {
		t.Fatalf("NOTI 273 subType/count mismatch: %x", noti273[:8])
	}
	if noti273[8] != 1 || binary.LittleEndian.Uint16(noti273[9:11]) != 2 {
		t.Fatalf("NOTI 273 row srv/ch mismatch: %x", noti273[8:11])
	}

	// CMD 118 -> ACK 118
	cmd118 := appendWireString(nil, "Silent92", 32)
	cmd118 = append(cmd118, 1)
	cmd118 = appendWireString(cmd118, "spammer", 64)
	blReq, err := DecodeBlacklistAddRequest(cmd118)
	if err != nil || blReq.CharName != "Silent92" || blReq.ServerID != 1 || blReq.Memo != "spammer" {
		t.Fatalf("DecodeBlacklistAddRequest = %+v err=%v", blReq, err)
	}
	ack118 := EncodeBlacklistAddAck("Silent92", 2, 75, 1, "Silent92Club", "spammer")
	if ack118[0] != 1 || !bytes.Contains(ack118, []byte("Silent92Club")) {
		t.Fatalf("ACK 118 unexpected: %x", ack118)
	}

	// CMD 151 & CMD 1667 & CMD 135
	cmd151 := appendWireString([]byte{1}, "Silent92", 32)
	pvpReq, err := DecodePvPRecordRequest(cmd151)
	if err != nil || pvpReq.ServerID != 1 || pvpReq.CharName != "Silent92" {
		t.Fatalf("DecodePvPRecordRequest = %+v err=%v", pvpReq, err)
	}
	if actor, err := DecodeClubFriendAddRequest([]byte{0x21, 0x4e}); err != nil || actor != 0x4e21 {
		t.Fatalf("DecodeClubFriendAddRequest = %d err=%v", actor, err)
	}
	mailPayload := appendWireString([]byte{1}, "Silent92", 32)
	if got := DecodeMailSendRecipient(mailPayload); got != "Silent92" {
		t.Fatalf("DecodeMailSendRecipient = %q, want Silent92", got)
	}

	// CMD 375 (live capture 40 4e 01 08 ff ff ff ff) -> ACK 375
	liveCmd375 := []byte{0x40, 0x4e, 0x01, 0x08, 0xff, 0xff, 0xff, 0xff}
	clubReq, err := DecodeExplorerClubInfoRequest(liveCmd375)
	if err != nil {
		t.Fatalf("DecodeExplorerClubInfoRequest: %v", err)
	}
	if clubReq.TargetActor != 20032 || clubReq.QueryType != 1 || clubReq.ServerID != 8 || clubReq.Param != 0xffffffff {
		t.Fatalf("DecodeExplorerClubInfoRequest = %+v", clubReq)
	}
	ack375 := EncodeExplorerClubInfoAck(ExplorerClubInfoAck{
		TargetActor: 20032,
		ClubLevel:   33,
		SubLevel:    2,
		HonorExp:    140420,
		TotalClears: 305,
		Collection: []ExplorerClubEntry{
			{Job: 2, GrowType: 1, Level: 100, ValB: 1, ValC: 0},
		},
	})
	if want := 71 + 14; len(ack375) != want {
		t.Fatalf("ACK 375 len=%d want=%d", len(ack375), want)
	}
	if ack375[0] != 1 || binary.LittleEndian.Uint16(ack375[1:3]) != 20032 || ack375[3] != 3 || ack375[4] != 1 || ack375[5] != 33 {
		t.Fatalf("ACK 375 header unexpected: %x", ack375[:16])
	}
	if ack375[62] != 1 || ack375[63] != 2 || ack375[64] != 1 || binary.LittleEndian.Uint32(ack375[65:69]) != 100 {
		t.Fatalf("ACK 375 collection entry unexpected: %x", ack375[62:77])
	}
}

func TestSocialUTF8AndCommunityCodecs(t *testing.T) {
	// UTF-8 preservation in chat, friend, blacklist, mail
	noti12, err := EncodeChatNoti(ChatTypeWhisper, 100, 1, "你好，一起刷图吗？", "剑魂小哥")
	if err != nil {
		t.Fatalf("EncodeChatNoti UTF8: %v", err)
	}
	msg, rest, err := readWireString(noti12[4:])
	if err != nil || msg != "你好，一起刷图吗？" {
		t.Fatalf("NOTI 12 UTF8 msg=%q err=%v", msg, err)
	}
	sender, tail, err := readWireString(rest)
	if err != nil || sender != "剑魂小哥" || len(tail) != 0 {
		t.Fatalf("NOTI 12 UTF8 sender=%q tail=%d err=%v", sender, len(tail), err)
	}

	if got := SanitizeWireUTF8("测试\x00\x07中文", 6); got != "测试" {
		t.Fatalf("SanitizeWireUTF8 rune boundary truncation = %q, want 测试", got)
	}

	noti273, err := EncodeFriendAddNoti([]FriendRow{{
		ServerID: 1, ChannelID: 3, CharName: "红眼大佬", Level: 100, Job: 0, GrowType: 1, Online: 1,
	}})
	if err != nil {
		t.Fatalf("EncodeFriendAddNoti UTF8: %v", err)
	}
	fn, _, err := readWireString(noti273[11:])
	if err != nil || fn != "红眼大佬" {
		t.Fatalf("NOTI 273 UTF8 name=%q err=%v", fn, err)
	}

	blAck := EncodeBlacklistAddAck("坏人", 1, 88, 1, "公会名", "广告号")
	bn, brest, err := readWireString(blAck[1:])
	if err != nil || bn != "坏人" || len(brest) < 3 {
		t.Fatalf("ACK 118 UTF8 name=%q err=%v", bn, err)
	}
	if !bytes.Contains(blAck, []byte("广告号")) {
		t.Fatalf("ACK 118 missing UTF8 memo")
	}

	mailUTF8 := appendWireUTF8String([]byte{1}, "奶爸", 48)
	if got := DecodeMailSendRecipient(mailUTF8); got != "奶爸" {
		t.Fatalf("DecodeMailSendRecipient UTF8 = %q, want 奶爸", got)
	}

	// ACK 290 refusal
	ref := EncodeFriendAddRefused(FriendErrDuplicate)
	if len(ref) != 3 || ref[0] != 0 || binary.LittleEndian.Uint16(ref[1:3]) != FriendErrDuplicate {
		t.Fatalf("EncodeFriendAddRefused = %x", ref)
	}

	// CMD/ACK 291 & NOTI 273 subType=2
	cmd291 := appendWireUTF8String([]byte{2}, "旧好友", 32)
	rmReq, err := DecodeFriendRemoveRequest(cmd291)
	if err != nil || rmReq.ServerID != 2 || rmReq.CharName != "旧好友" {
		t.Fatalf("DecodeFriendRemoveRequest = %+v err=%v", rmReq, err)
	}
	if !bytes.Equal(EncodeFriendRemoveAck(true, 0), []byte{1}) {
		t.Fatalf("EncodeFriendRemoveAck(true) mismatch")
	}
	rmErr := EncodeFriendRemoveAck(false, FriendErrDuplicate)
	if len(rmErr) != 3 || rmErr[0] != 0 || binary.LittleEndian.Uint16(rmErr[1:3]) != FriendErrDuplicate {
		t.Fatalf("EncodeFriendRemoveAck(false) mismatch: %x", rmErr)
	}
	rmNoti := EncodeFriendRemoveNoti([]FriendRemoveRow{{ServerID: 2, CharName: "旧好友"}})
	if binary.LittleEndian.Uint32(rmNoti[0:4]) != 2 || binary.LittleEndian.Uint32(rmNoti[4:8]) != 1 || rmNoti[8] != 2 {
		t.Fatalf("NOTI 273 subType=2 header mismatch: %x", rmNoti[:9])
	}
	rmName, rmTail, err := readWireString(rmNoti[9:])
	if err != nil || rmName != "旧好友" || len(rmTail) != 0 {
		t.Fatalf("NOTI 273 subType=2 name=%q tail=%d err=%v", rmName, len(rmTail), err)
	}

	// CMD 119 both sender variants + ACK 119
	var cmd119a []byte
	cmd119a = appendWireUTF8String(cmd119a, "BlackA", 32)
	cmd119a = append(cmd119a, 3)
	cmd119a = appendWireUTF8String(cmd119a, "", 32)
	reqA, err := DecodeBlacklistRemoveRequest(cmd119a)
	if err != nil || reqA.CharName != "BlackA" || reqA.ServerID != 3 {
		t.Fatalf("DecodeBlacklistRemoveRequest variant A = %+v err=%v", reqA, err)
	}
	var cmd119b []byte
	cmd119b = appendWireUTF8String(cmd119b, "", 32)
	cmd119b = append(cmd119b, 0)
	cmd119b = appendWireUTF8String(cmd119b, "BlackB", 32)
	reqB, err := DecodeBlacklistRemoveRequest(cmd119b)
	if err != nil || reqB.CharName != "BlackB" || reqB.ServerID != 0 {
		t.Fatalf("DecodeBlacklistRemoveRequest variant B = %+v err=%v", reqB, err)
	}
	ack119 := EncodeBlacklistRemoveAck([]string{"BlackA", "黑名单"})
	if ack119[0] != 1 || binary.LittleEndian.Uint32(ack119[1:5]) != 2 {
		t.Fatalf("ACK 119 header mismatch: %x", ack119[:5])
	}
	n1, r1, err := readWireString(ack119[5:])
	n2, r2, err2 := readWireString(r1)
	if err != nil || err2 != nil || n1 != "BlackA" || n2 != "黑名单" || len(r2) != 0 {
		t.Fatalf("ACK 119 names=%q,%q tail=%d errs=%v,%v", n1, n2, len(r2), err, err2)
	}

	// ACK 120 exact layout (tm_year/tm_mon/tm_mday + job/level/serverID + clubName + memo)
	ack120 := EncodeBlacklistListAck([]BlacklistListRow{{
		CharName:  "Spammer",
		AddedUnix: 1767225600, // 2026-01-01 00:00:00 UTC (in local tz >= 2025-12-31)
		Job:       5,
		Level:     99,
		ServerID:  2,
		ClubName:  "BadClub",
		Memo:      "刷屏",
	}})
	if ack120[0] != 1 || binary.LittleEndian.Uint16(ack120[1:3]) != 1 {
		t.Fatalf("ACK 120 header mismatch: %x", ack120[:3])
	}
	blName, blTail, err := readWireString(ack120[3:])
	if err != nil || blName != "Spammer" || len(blTail) < 6 {
		t.Fatalf("ACK 120 name=%q tail=%d err=%v", blName, len(blTail), err)
	}
	if blTail[0] < 125 || blTail[1] > 11 || blTail[2] < 1 || blTail[2] > 31 {
		t.Fatalf("ACK 120 date bytes invalid: %v", blTail[:3])
	}
	if blTail[3] != 5 || blTail[4] != 99 || blTail[5] != 2 {
		t.Fatalf("ACK 120 job/level/srv mismatch: %v", blTail[3:6])
	}
	club, memoTail, err := readWireString(blTail[6:])
	memo, endTail, err2 := readWireString(memoTail)
	if err != nil || err2 != nil || club != "BadClub" || memo != "刷屏" || len(endTail) != 0 {
		t.Fatalf("ACK 120 club=%q memo=%q tail=%d errs=%v,%v", club, memo, len(endTail), err, err2)
	}

	// NOTI 147 CallGuildInviteToInvited
	n147 := EncodeCallGuildInviteNoti(1001, "AradVanguard", "Leader", "Welcome!", 12, 500, "MyClub", 25, 0x00010002)
	gn, t1, err := readWireString(n147)
	cn, t2, err2 := readWireString(t1)
	pm, t3, err3 := readWireString(t2)
	if err != nil || err2 != nil || err3 != nil || gn != "AradVanguard" || cn != "Leader" || pm != "Welcome!" {
		t.Fatalf("NOTI 147 strings mismatch: %q %q %q", gn, cn, pm)
	}
	if binary.LittleEndian.Uint32(t3[0:4]) != 1001 || binary.LittleEndian.Uint16(t3[4:6]) != 12 || t3[6] != 0 || binary.LittleEndian.Uint32(t3[7:11]) != 500 {
		t.Fatalf("NOTI 147 fields mismatch: %x", t3[:11])
	}
	cl, t4, err4 := readWireString(t3[11:])
	if err4 != nil || cl != "MyClub" || len(t4) != 16 {
		t.Fatalf("NOTI 147 club=%q tail=%d err=%v", cl, len(t4), err4)
	}
	if binary.LittleEndian.Uint32(t4[0:4]) != 25 || binary.LittleEndian.Uint32(t4[4:8]) != 0x00010002 {
		t.Fatalf("NOTI 147 lv/mark mismatch: %x", t4)
	}
}
