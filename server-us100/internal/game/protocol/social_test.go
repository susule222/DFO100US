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

func TestExplorerClubFriendCodecs(t *testing.T) {
	// ACK 1667 trailing count byte MUST be 0 (0x1426ae40e reads count*(u8+u32))
	ack1667 := EncodeClubFriendAddAck(1, "Alice", "AliceClub", "hi", 100, 2, 1, 1)
	if ack1667[len(ack1667)-1] != 0 {
		t.Fatalf("ACK 1667 trailing pair count = %d, want 0", ack1667[len(ack1667)-1])
	}

	// NOTI 1690: 4 * (u8 order + str[<=10])
	groups := [4]ClubFriendGroupSlot{
		{Order: 0, Name: ""},
		{Order: 2, Name: "固定团"},
		{Order: 1, Name: "Friends"},
		{Order: 3, Name: ""},
	}
	n1690 := EncodeClubFriendGroupsNoti(groups)
	cur := n1690
	for i, want := range groups {
		if len(cur) < 5 {
			t.Fatalf("NOTI 1690 truncated at slot %d", i)
		}
		gotOrder := cur[0]
		gotName, tail, err := readWireString(cur[1:])
		if err != nil {
			t.Fatalf("NOTI 1690 slot %d str: %v", i, err)
		}
		if gotOrder != want.Order || gotName != want.Name {
			t.Fatalf("NOTI 1690 slot %d = (%d,%q), want (%d,%q)", i, gotOrder, gotName, want.Order, want.Name)
		}
		if len(gotName) > 10 {
			t.Fatalf("NOTI 1690 slot %d name len=%d > 10", i, len(gotName))
		}
		cur = tail
	}
	if len(cur) != 0 {
		t.Fatalf("NOTI 1690 leftover bytes: %d", len(cur))
	}

	// CMD 1675 (61 bytes) -> decode & ACK 1675
	cmd1675 := make([]byte, 61)
	cmd1675[13] = 3
	cmd1675[14] = 1
	cmd1675[15] = 0
	cmd1675[16] = 2
	copy(cmd1675[17:28], "公会")
	copy(cmd1675[28:39], "TeamA")
	decodedGroups, err := DecodeClubFriendGroupSaveRequest(cmd1675)
	if err != nil {
		t.Fatalf("DecodeClubFriendGroupSaveRequest: %v", err)
	}
	if decodedGroups[0].Order != 3 || decodedGroups[0].Name != "公会" || decodedGroups[1].Order != 1 || decodedGroups[1].Name != "TeamA" {
		t.Fatalf("DecodeClubFriendGroupSaveRequest = %+v", decodedGroups)
	}
	if !bytes.Equal(EncodeClubFriendGroupSaveAck(true, 0), []byte{1}) {
		t.Fatalf("EncodeClubFriendGroupSaveAck(true) mismatch")
	}

	// NOTI 1364 exact row layout
	n1364 := EncodeClubFriendListNoti([]ClubFriendRow{{
		ActorOrChannel: 20001,
		ServerID:       1,
		CharName:       "剑魂大佬",
		Level:          100,
		Job:            0,
		GrowType:       1,
		ChannelID:      2,
		ClubName:       "AradTeam",
		Memo:           "深渊车头",
		LastLoginUnix:  1700000000,
		SpecialFlag:    0,
		GroupID:        2,
		StatusFlag:     0,
		Extra:          0,
	}})
	if n1364[0] != 1 || binary.LittleEndian.Uint16(n1364[1:3]) != 20001 || n1364[3] != 1 {
		t.Fatalf("NOTI 1364 header mismatch: %x", n1364[:4])
	}
	charName, r, err := readWireString(n1364[4:])
	if err != nil || charName != "剑魂大佬" || len(r) < 5 {
		t.Fatalf("NOTI 1364 charName=%q err=%v", charName, err)
	}
	if r[0] != 100 || r[1] != 0 || r[2] != 1 || binary.LittleEndian.Uint16(r[3:5]) != 2 {
		t.Fatalf("NOTI 1364 stats mismatch: %x", r[:5])
	}
	clubName, r, err := readWireString(r[5:])
	memo, r, err2 := readWireString(r)
	if err != nil || err2 != nil || clubName != "AradTeam" || memo != "深渊车头" || len(r) != 11 {
		t.Fatalf("NOTI 1364 club=%q memo=%q tail=%d errs=%v,%v", clubName, memo, len(r), err, err2)
	}
	if binary.LittleEndian.Uint32(r[0:4]) != 1700000000 || r[4] != 0 || r[5] != 2 || r[6] != 0 || binary.LittleEndian.Uint32(r[7:11]) != 0 {
		t.Fatalf("NOTI 1364 trailer mismatch: %x", r)
	}

	// NOTI 1365 & NOTI 1366
	n1365 := EncodeClubFriendRequestsNoti([]ClubFriendRequestRow{{Direction: 1, ClubName: "PeerClub", Message: "你好", Timestamp: 42}})
	if n1365[0] != 1 || n1365[1] != 1 {
		t.Fatalf("NOTI 1365 header mismatch: %x", n1365[:2])
	}
	n1366 := EncodeClubFriendRemoveNoti("PeerClub")
	rmClub, rmTail, err := readWireString(n1366)
	if err != nil || rmClub != "PeerClub" || len(rmTail) != 0 {
		t.Fatalf("NOTI 1366 mismatch: %q tail=%d err=%v", rmClub, len(rmTail), err)
	}

	// CMD/ACK 1430..1437 & CMD 1530 round-trips
	if got, err := DecodeClubNameRegisterRequest(appendWireUTF8String(nil, "新冒险团", 16)); err != nil || got != "新冒险团" {
		t.Fatalf("CMD 1430 decode = %q err=%v", got, err)
	}
	if ack := EncodeClubNameRegisterAck(true, "新冒险团", 0); ack[0] != 1 {
		t.Fatalf("ACK 1430 failed: %x", ack)
	}

	cmd1431 := appendWireUTF8String(nil, "TargetClub", 16)
	cmd1431 = appendWireUTF8String(cmd1431, "求组队", 40)
	cmd1431 = append(cmd1431, 3)
	cmd1431 = appendWireUTF8String(cmd1431, "奶爸", 40)
	r1431, err := DecodeClubFriendRequest(cmd1431)
	if err != nil || r1431.ClubName != "TargetClub" || r1431.Greeting != "求组队" || r1431.GroupID != 3 || r1431.Memo != "奶爸" {
		t.Fatalf("CMD 1431 decode = %+v err=%v", r1431, err)
	}
	if ack := EncodeClubFriendRequestAck(true, "TargetClub", 3, "奶爸", 0); ack[0] != 1 {
		t.Fatalf("ACK 1431 failed: %x", ack)
	}

	cmd1432 := appendWireUTF8String(nil, "TargetClub", 16)
	cmd1432 = append(cmd1432, 2)
	cmd1432 = appendWireUTF8String(cmd1432, "好朋友", 40)
	r1432, err := DecodeClubFriendAcceptRequest(cmd1432)
	if err != nil || r1432.ClubName != "TargetClub" || r1432.GroupID != 2 || r1432.Memo != "好朋友" {
		t.Fatalf("CMD 1432 decode = %+v err=%v", r1432, err)
	}
	if ack := EncodeClubFriendAcceptAck(true, "TargetClub", 2, "好朋友", 0); ack[0] != 1 {
		t.Fatalf("ACK 1432 failed: %x", ack)
	}

	if got, err := DecodeClubFriendDeleteRequest(appendWireUTF8String(nil, "TargetClub", 16)); err != nil || got != "TargetClub" {
		t.Fatalf("CMD 1433 decode = %q err=%v", got, err)
	}
	if ack := EncodeClubFriendDeleteAck(true, "TargetClub", 0); ack[0] != 1 {
		t.Fatalf("ACK 1433 failed: %x", ack)
	}

	cmd1434 := appendWireUTF8String([]byte{4}, "TargetClub", 16)
	r1434, err := DecodeClubFriendRespondRequest(cmd1434)
	if err != nil || r1434.Action != 4 || r1434.ClubName != "TargetClub" {
		t.Fatalf("CMD 1434 decode = %+v err=%v", r1434, err)
	}
	if ack := EncodeClubFriendRespondAck(true, 4, "TargetClub", 0); ack[0] != 1 || ack[1] != 4 {
		t.Fatalf("ACK 1434 failed: %x", ack)
	}

	cmd1435 := appendWireUTF8String(nil, "TargetClub", 16)
	cmd1435 = appendWireUTF8String(cmd1435, "新备注", 40)
	cmd1435 = append(cmd1435, 1)
	r1435, err := DecodeClubFriendUpdateRequest(cmd1435)
	if err != nil || r1435.ClubName != "TargetClub" || r1435.Memo != "新备注" || r1435.GroupID != 1 {
		t.Fatalf("CMD 1435 decode = %+v err=%v", r1435, err)
	}
	if ack := EncodeClubFriendUpdateAck(true, "TargetClub", "新备注", 1, 0); ack[0] != 1 {
		t.Fatalf("ACK 1435 failed: %x", ack)
	}

	if got, err := DecodeClubFriendSearchRequest(appendWireUTF8String(nil, "剑魂大佬", 32)); err != nil || got != "剑魂大佬" {
		t.Fatalf("CMD 1436 decode = %q err=%v", got, err)
	}
	if ack := EncodeClubFriendSearchAck(false, "", ClubFriendErrNotFound); ack[0] != 0 || binary.LittleEndian.Uint16(ack[1:3]) != ClubFriendErrNotFound {
		t.Fatalf("ACK 1436 err failed: %x", ack)
	}

	cmd1437 := appendWireUTF8String(nil, "TargetClub", 16)
	cmd1437 = add16(cmd1437, 0xffff)
	cmd1437 = add16(cmd1437, 1)
	r1437, err := DecodeClubFriendActionRequest(cmd1437)
	if err != nil || r1437.ClubName != "TargetClub" || r1437.Param1 != 0xffff || r1437.Param2 != 1 {
		t.Fatalf("CMD 1437 decode = %+v err=%v", r1437, err)
	}
	if !bytes.Equal(EncodeClubFriendActionAck(true, 0), []byte{1}) {
		t.Fatalf("ACK 1437 failed")
	}

	cmd1530 := appendWireUTF8String(nil, "TargetClub", 16)
	cmd1530 = appendWireUTF8String(cmd1530, "私聊消息", 255)
	tc, tm, err := DecodeClubFriendWhisperRequest(cmd1530)
	if err != nil || tc != "TargetClub" || tm != "私聊消息" {
		t.Fatalf("CMD 1530 decode = (%q,%q) err=%v", tc, tm, err)
	}
}
