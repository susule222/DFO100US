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
