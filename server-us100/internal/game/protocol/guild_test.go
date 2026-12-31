package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestGuildCodecsAndUserInfoFields(t *testing.T) {
	// Verify NOTI 2 Mode 0 preserves UTF-8/MBCS guild name and zero-default stability.
	base := EntryBasicProbe{
		ActorServerID: 1,
		Context:       [2]byte{1, 1},
		Character: CharacterRow{
			Name:       "Hero",
			Profession: 0,
			Level:      50,
		},
	}
	zeroBytes, err := UserInfoBasicProbe(base)
	if err != nil {
		t.Fatalf("UserInfoBasicProbe zero: %v", err)
	}
	withGuild := base
	withGuild.GuildID = 42
	withGuild.GuildName = "阿拉德先锋"
	withGuild.GuildMark = 0x00020003
	withGuild.GuildRight = 1
	guildBytes, err := UserInfoBasicProbe(withGuild)
	if err != nil {
		t.Fatalf("UserInfoBasicProbe guild: %v", err)
	}
	if len(guildBytes) != len(zeroBytes)+len("阿拉德先锋") {
		t.Fatalf("guild mode0 len=%d want=%d", len(guildBytes), len(zeroBytes)+len("阿拉德先锋"))
	}
	if !bytes.Contains(guildBytes, []byte("阿拉德先锋")) {
		t.Fatalf("expected raw UTF-8 guild name preserved in NOTI 2 Mode 0")
	}

	// NOTI 70
	noti70 := EncodeGuildInfoNoti(GuildInfoWire{
		Name:       "阿拉德先锋",
		Level:      10,
		MaxMembers: 100,
		MaxGrade:   6,
		Notice:     "欢迎加入公会",
		MyGrade:    0,
		Mark:       0x00010002,
		Fund:       300000,
		PromoteMsg: "Daily runs!",
		MasterName: "Hero",
		GradePerms: [6]uint32{0xFFFF, 0x7FFF, 0x00FF, 0x000F, 0x0003, 0x0001},
		GradeNames: [6]string{"Guild Master", "Vice Master", "Senior", "Member", "Newbie", "Guest"},
		ActiveContents: []GuildActiveContentWire{
			{Type: 1, ID: 3, Flag: 1, ExpireUnix: 1700000000},
		},
		Mileage:    5000,
		ExpCur:     200,
		ExpMax:     1000,
		CreateUnix: 1699999999,
	})
	gName, rest, err := ReadGuildString(noti70)
	if err != nil || gName != "阿拉德先锋" {
		t.Fatalf("NOTI 70 name=%q err=%v", gName, err)
	}
	if rest[0] != 10 || binary.LittleEndian.Uint16(rest[2:4]) != 100 || rest[4] != 6 {
		t.Fatalf("NOTI 70 header mismatch: %x", rest[:6])
	}

	// NOTI 71, 127, 58, 59, 60, 64, 140, 141, 197, 218, 308, 1714, 2081
	if p := EncodeGuildCreateNoti(7, "TestGuild"); binary.LittleEndian.Uint32(p[:4]) != 7 {
		t.Fatalf("NOTI 71 id mismatch")
	}
	if p := EncodeGuildMemberInfoNoti(2); len(p) != 1 || p[0] != 2 {
		t.Fatalf("NOTI 127 mismatch: %x", p)
	}
	if p := EncodeGuildEnterNoti(7, 1, "G", "C"); len(p) != 8+4+1+4+1 {
		t.Fatalf("NOTI 58 len=%d", len(p))
	}
	if p := EncodeGuildSecedeNoti(7, 1, 1, "G", "C"); len(p) != 9+4+1+4+1 {
		t.Fatalf("NOTI 59 len=%d", len(p))
	}
	if p := EncodeGuildMarkChangeNoti(7); len(p) != 4 {
		t.Fatalf("NOTI 60 len=%d", len(p))
	}
	if p := EncodeGuildMemberLoginOutNoti(1, 1, 1, 0, "Hero"); len(p) != 4+4+4 {
		t.Fatalf("NOTI 64 len=%d", len(p))
	}
	if p := EncodeGuildMemberGradeNoti(3); len(p) != 1 || p[0] != 3 {
		t.Fatalf("NOTI 140 mismatch")
	}
	if p := EncodeGuildNoticeNoti("Hi"); len(p) != 6 {
		t.Fatalf("NOTI 141 len=%d", len(p))
	}
	if p := EncodeGuildMemberMemoNoti("Hero", "Main"); len(p) != 16 {
		t.Fatalf("NOTI 197 len=%d", len(p))
	}
	if p := EncodeGuildRenameNoti("NewG"); len(p) != 8 {
		t.Fatalf("NOTI 218 len=%d", len(p))
	}
	if p := EncodeJoinGuildInfoNoti(false, 0, "", "", 0, 0, 0, ""); len(p) != 1 || p[0] != 0 {
		t.Fatalf("NOTI 308 empty mismatch")
	}
	if p := EncodeJoinGuildInfoNoti(true, 1, "G", "M", 10, 5, 0, "P"); p[0] != 1 {
		t.Fatalf("NOTI 308 non-empty mismatch")
	}
	if p := EncodeGuildMemberCoinNoti(55); binary.LittleEndian.Uint32(p) != 55 {
		t.Fatalf("NOTI 1714 mismatch")
	}
	if p := EncodePrevGuildChatNoti([]string{"hello", "world"}); len(p) != 1+2*0x3e8 || p[0] != 2 {
		t.Fatalf("NOTI 2081 len=%d", len(p))
	}

	// ACK 140/141, 1447/1448, 1445, 737, 754, 736, 347, 348, 349, 350, 351, 352, 153, 738, 753
	ack140 := EncodeGuildAllMemberListAck(1, "Hero", 100, []GuildMemberRowWire{{CharID: 1, CharName: "Hero", GradeName: "GM", Level: 100, Online: 1}})
	if ack140[0] != 1 || len(ack140) < 40 {
		t.Fatalf("ACK 140 invalid len=%d", len(ack140))
	}
	ack1447 := EncodeGuildAllMemberGradeAck(true, 1, 1, []GuildMemberGradeRowWire{{ServerID: 1, CharName: "Hero", Grade: 0, Job: 1, Online: 1}})
	ack1448 := EncodeGuildAllMemberGradeAck(false, 1, 1, []GuildMemberGradeRowWire{{ServerID: 1, CharName: "Hero", Grade: 0, Job: 1, Online: 1}})
	if len(ack1447) != len(ack1448)+2 {
		t.Fatalf("ACK 1447/1448 len delta=%d want=2", len(ack1447)-len(ack1448))
	}
	if p := EncodeSearchGuildListAck(1, 0, []GuildSearchRowWire{{GuildID: 1, Level: 10, Name: "G", MasterName: "M"}}); p[0] != 1 || p[6] != 1 {
		t.Fatalf("ACK 1445 mismatch")
	}
	if p := EncodeGuildSearchForJoinAck(GuildSearchDetailWire{
		GuildID:        1,
		Name:           "阿拉德先锋",
		MemberCount:    4,
		PromoteMsg:     "活跃PVE公会",
		WeeklyVisitors: 3,
		Tags:           []byte{1, 2},
		MasterName:     "先锋雷克斯",
		Level:          25,
		Mark:           0x00010002,
		CreateUnix:     1700000000,
		MaxMembers:     100,
	}); p[0] != 1 {
		t.Fatalf("ACK 737 mismatch")
	} else {
		rest := p[1:]
		if binary.LittleEndian.Uint32(rest[:4]) != 1 {
			t.Fatalf("ACK 737 guildID mismatch")
		}
		name, rest, err := ReadGuildString(rest[4:])
		if err != nil || name != "阿拉德先锋" {
			t.Fatalf("ACK 737 name=%q err=%v", name, err)
		}
		if binary.LittleEndian.Uint16(rest[:2]) != 4 {
			t.Fatalf("ACK 737 memberCount mismatch")
		}
		promo, rest, err := ReadGuildString(rest[2:])
		if err != nil || promo != "活跃PVE公会" {
			t.Fatalf("ACK 737 promoteMsg=%q err=%v", promo, err)
		}
		if binary.LittleEndian.Uint32(rest[:4]) != 3 {
			t.Fatalf("ACK 737 weeklyVisitors mismatch")
		}
		if rest[4] != 2 || rest[5] != 1 || rest[6] != 2 {
			t.Fatalf("ACK 737 tags mismatch: %x", rest[4:7])
		}
		master, rest, err := ReadGuildString(rest[7:])
		if err != nil || master != "先锋雷克斯" {
			t.Fatalf("ACK 737 masterName=%q err=%v", master, err)
		}
		if rest[0] != 25 || binary.LittleEndian.Uint32(rest[1:5]) != 0x00010002 {
			t.Fatalf("ACK 737 level/mark mismatch: %x", rest[:5])
		}
		createLo := binary.LittleEndian.Uint32(rest[5:9])
		createHi := binary.LittleEndian.Uint32(rest[9:13])
		maxMem := binary.LittleEndian.Uint32(rest[13:17])
		if createLo != 1700000000 || createHi != 0 || maxMem != 100 || len(rest) != 21 {
			t.Fatalf("ACK 737 tail mismatch: lo=%d hi=%d max=%d len=%d", createLo, createHi, maxMem, len(rest))
		}
	}
	if p := EncodeAccountGuildListAck(nil, nil); len(p) != 3 || p[0] != 1 || p[1] != 0 || p[2] != 0 {
		t.Fatalf("ACK 1446 empty=%x want=010000", p)
	}
	if p := EncodeAccountGuildListAck(
		[]GuildSearchRowWire{{GuildID: 1, Level: 25, Mark: 0x102, MemberCount: 4, JoinMode: 0, Name: "G", MasterName: "M", PromoteMsg: "P"}},
		[]AccountGuildCharRowWire{{GuildID: 1, CharName: "Hero"}},
	); p[0] != 1 || p[1] != 1 {
		t.Fatalf("ACK 1446 non-empty header mismatch: %x", p)
	} else {
		// Guild entry: 4+1+4+2+4 + (4+1) + (4+1) + (4+1) = 30 bytes (NO trailing score u32!)
		charCntOff := 2 + 30
		if p[charCntOff] != 1 || binary.LittleEndian.Uint32(p[charCntOff+1:charCntOff+5]) != 1 {
			t.Fatalf("ACK 1446 char list offset mismatch: %x", p[charCntOff:])
		}
	}
	if p := EncodeRequestGuildEnterAck(1, 7, "Star"); p[0] != 1 || binary.LittleEndian.Uint16(p[1:3]) != 1 || binary.LittleEndian.Uint32(p[3:7]) != 7 {
		t.Fatalf("ACK 75 mismatch: %x", p)
	}
	if p := EncodeSetSubGuildMasterAck(1, 1, "Ally", 1); p[0] != 1 || p[1] != 1 || p[2] != 1 || p[len(p)-1] != 1 {
		t.Fatalf("ACK 126 mismatch: %x", p)
	}
	if p := EncodeGuildMileageHistoryAck([]GuildMileageHistoryRowWire{{Timestamp: 123, CharName: "Hero", Action: 5, ContentID: 13, MileageDelta: 1000}}); len(p) != 5+0x30 {
		t.Fatalf("ACK 739 len=%d want=%d", len(p), 5+0x30)
	} else {
		rec := p[5:]
		if binary.LittleEndian.Uint32(rec[0x00:0x04]) != 123 || rec[0x22] != 5 || binary.LittleEndian.Uint32(rec[0x24:0x28]) != 13 || binary.LittleEndian.Uint32(rec[0x28:0x2c]) != 1000 {
			t.Fatalf("ACK 739 record mismatch: %x", rec)
		}
	}
	if p := EncodeReplyGuildInviteToCallerNoti(1, "Bob"); p[0] != 1 || binary.LittleEndian.Uint32(p[1:5]) != 3 {
		t.Fatalf("NOTI 148 mismatch: %x", p)
	}
	if p := EncodeGuildMasterDelegateNoti("Alice"); binary.LittleEndian.Uint32(p[:4]) != 5 {
		t.Fatalf("NOTI 149 mismatch: %x", p)
	}
	if p := EncodeRecommendGuildAck([]GuildRecommendRowWire{{GuildID: 1, Name: "G", PromoteMsg: "P"}}); p[0] != 1 || p[1] != 1 {
		t.Fatalf("ACK 754 mismatch")
	}
	if p := EncodeGuildInfoOfMyCharsAck([]MyCharGuildRowWire{{CharName: "Hero", GuildName: "G", Grade: 0}}); p[0] != 1 || p[1] != 1 {
		t.Fatalf("ACK 736 mismatch")
	}
	if p := EncodeCheckJoinGuildAck("G", "M", 10, 5, 0); p[0] != 1 {
		t.Fatalf("ACK 347 mismatch")
	}
	if p := EncodeRequestJoinGuildAck(1, "G", "M", 5, 0); p[0] != 1 {
		t.Fatalf("ACK 348 mismatch")
	}
	if p := EncodeCancelJoinGuildAck(1); len(p) != 6 || p[0] != 1 {
		t.Fatalf("ACK 349 mismatch")
	}
	if p := EncodeApproveJoinGuildAck(10, 1); len(p) != 6 {
		t.Fatalf("ACK 350 mismatch")
	}
	if p := EncodeDenyJoinGuildAck(10, 1, "Foo"); p[0] != 1 {
		t.Fatalf("ACK 351 mismatch")
	}
	if p := EncodeGuildJoinListAck([]GuildJoinApplicantWire{{CharID: 10, CharName: "Foo", Level: 50}}); p[0] != 1 {
		t.Fatalf("ACK 352 mismatch")
	}
	if p := EncodeGuildSecedeAck(1, "G", 1, "Foo"); p[0] != 1 || p[1] != 1 {
		t.Fatalf("ACK 153 mismatch")
	}
	if p := EncodeTodayAttendanceDetailAck([]string{"Hero"}); p[0] != 1 || binary.LittleEndian.Uint16(p[1:3]) != 1 {
		t.Fatalf("ACK 738 mismatch")
	}
	if p := EncodeBuyGuildContentsAck(1, 13); len(p) != 6 || p[0] != 1 || p[1] != 1 || binary.LittleEndian.Uint32(p[2:6]) != 13 {
		t.Fatalf("ACK 753 mismatch: %x", p)
	}

	// Ranking ACKs: exact struct sizes (0x44, 0x74, 0x7c)
	if p := EncodeGuildRankingSearchAck(1, 1, []GuildRankingEntryWire{{GuildID: 1, Rank: 1, Score: 999, Level: 25, MasterName: "A", GuildName: "G", MemberCount: 5}}); len(p) != 6+0x44 {
		t.Fatalf("ACK 1499 len=%d want=%d", len(p), 6+0x44)
	}
	if p := EncodeJoinedGuildRankingAck(1, 1, 999); len(p) != 1+0x74 {
		t.Fatalf("ACK 1498 len=%d want=%d", len(p), 1+0x74)
	}
	if p := EncodeMemberRankingScoreAck(100, 50, 10); len(p) != 1+0x7c {
		t.Fatalf("ACK 1500 len=%d want=%d", len(p), 1+0x7c)
	}

	// Cargo ACKs & NOTI
	item := OrdinaryItem(0, 3037, 10)
	if p := EncodeGuildCargoAck(8, [][CurrentItemRecordSize]byte{item}); len(p) != 7+0xb1 {
		t.Fatalf("ACK 261 len=%d want=%d", len(p), 7+0xb1)
	}
	if p := EncodeGuildCargoNoti(8, [][CurrentItemRecordSize]byte{item}); len(p) != 6+0xb1 {
		t.Fatalf("NOTI 237 len=%d want=%d", len(p), 6+0xb1)
	}
	if p := EncodeGuildCargoPushAck(0, 9, 5, 0); len(p) != 10 {
		t.Fatalf("ACK 247 len=%d", len(p))
	}
	if p := EncodeGuildCargoPopAck(0, 0, 9, 5); len(p) != 10 {
		t.Fatalf("ACK 248 len=%d", len(p))
	}
	if p := EncodeGuildCargoMoveAck(0, 1); len(p) != 5 {
		t.Fatalf("ACK 249 len=%d", len(p))
	}
	if p := EncodeGuildCargoHistoryAck([]GuildCargoHistoryRowWire{{Timestamp: 777, Action: 1, ItemID: 3037, Amount: 5, CharName: "Hero"}}); len(p) != 5+0x39 {
		t.Fatalf("ACK 262 len=%d want=%d", len(p), 5+0x39)
	} else {
		rec := p[5:]
		if binary.LittleEndian.Uint32(rec[0x00:0x04]) != 777 || rec[0x04] != 1 || string(rec[0x05:0x09]) != "Hero" || binary.LittleEndian.Uint32(rec[0x23:0x27]) != 3037 || binary.LittleEndian.Uint32(rec[0x27:0x2b]) != 5 {
			t.Fatalf("ACK 262 record offsets mismatch: %x", rec)
		}
	}
	if p := EncodeGuildModeChangeAck([7]byte{1, 0, 0, 0, 0, 0, 0}); len(p) != 8 {
		t.Fatalf("ACK 1232 len=%d", len(p))
	}
	if p := EncodeGuildContractAck(1, 1700000000); len(p) != 1+0x19 {
		t.Fatalf("ACK 1238 len=%d", len(p))
	}
}
