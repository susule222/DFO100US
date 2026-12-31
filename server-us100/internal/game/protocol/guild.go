package protocol

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// Binary-verified US100 (v2.24.0.124) Guild CMD/NOTI opcodes recovered from
// DFO_unpacked.exe (0x14a21bc40 CMD table / 0x14a217310 NOTI table).
const (
	CmdGuildMemberList            uint16 = 67   // 0x043
	CmdCallGuildCreateRight       uint16 = 68   // 0x044
	CmdCallGuildLevelUp           uint16 = 73   // 0x049
	CmdGuildInfo                  uint16 = 74   // 0x04a
	CmdRequestGuildEnter          uint16 = 75   // 0x04b
	CmdGuildMemberSecede          uint16 = 78   // 0x04e
	CmdCallMemberList             uint16 = 79   // 0x04f
	CmdGuildMemberNaming          uint16 = 125  // 0x07d
	CmdSetSubGuildMaster          uint16 = 126  // 0x07e
	CmdGuildMemberListNext        uint16 = 139  // 0x08b
	CmdGuildAllMemberList         uint16 = 140  // 0x08c
	CmdGuildAllMemberListNext     uint16 = 141  // 0x08d
	CmdCallGuildInvite            uint16 = 151  // 0x097
	CmdReplyGuildInvite           uint16 = 152  // 0x098
	CmdReqGuildSecede             uint16 = 153  // 0x099
	CmdNotifyMessageToGuild       uint16 = 154  // 0x09a
	CmdGuildMasterDelegate        uint16 = 155  // 0x09b
	CmdCheckGuildNameDouble       uint16 = 156  // 0x09c
	CmdCheckGuildAddressDouble    uint16 = 157  // 0x09d
	CmdOpenGuildCreateWindow      uint16 = 158  // 0x09e
	CmdChangeGuildName            uint16 = 179  // 0x0b3
	CmdWriteGuildMemberMemo       uint16 = 224  // 0x0e0
	CmdCheckCreateGuildAgit       uint16 = 227  // 0x0e3
	CmdCreateGuildAgit            uint16 = 228  // 0x0e4
	CmdDeleteGuildAgit            uint16 = 229  // 0x0e5
	CmdUpgradeGuildAgit           uint16 = 231  // 0x0e7
	CmdGuildCargoPushItem         uint16 = 247  // 0x0f7
	CmdGuildCargoPopItem          uint16 = 248  // 0x0f8
	CmdGuildCargoMoveItem         uint16 = 249  // 0x0f9
	CmdGuildCargo                 uint16 = 261  // 0x105
	CmdGuildCargoHistory          uint16 = 262  // 0x106
	CmdUpgradeGuildCargo          uint16 = 265  // 0x109
	CmdBreakGuild                 uint16 = 303  // 0x12f
	CmdRefreshGuildInfo           uint16 = 339  // 0x153
	CmdOpenGuildBoard             uint16 = 340  // 0x154
	CmdWriteGuildBoard            uint16 = 341  // 0x155
	CmdDeleteGuildBoardText       uint16 = 342  // 0x156
	CmdRefreshGuildBoard          uint16 = 343  // 0x157
	CmdDonateGuildFund            uint16 = 346  // 0x15a
	CmdCheckJoinGuild             uint16 = 347  // 0x15b
	CmdRequestJoinGuild           uint16 = 348  // 0x15c
	CmdCancelJoinGuild            uint16 = 349  // 0x15d
	CmdApproveJoinGuild           uint16 = 350  // 0x15e
	CmdDenyJoinGuild              uint16 = 351  // 0x15f
	CmdGuildJoinList              uint16 = 352  // 0x160
	CmdGuildAttendanceInfo        uint16 = 355  // 0x163
	CmdJoinGuildInfo              uint16 = 365  // 0x16d
	CmdCheckGuildCreatePromoteMsg uint16 = 731  // 0x2db
	CmdModifyGuildPromoteMsg      uint16 = 732  // 0x2dc
	CmdRequestGuildCreatePermit   uint16 = 733  // 0x2dd
	CmdReplyGuildCreatePermit     uint16 = 734  // 0x2de
	CmdCancelGuildCreate          uint16 = 735  // 0x2df
	CmdReqGuildInfoOfMyChars      uint16 = 736  // 0x2e0
	CmdReqGuildSearchForJoin      uint16 = 737  // 0x2e1
	CmdTodayGuildAttendanceDetail uint16 = 738  // 0x2e2
	CmdReqGuildMileageHistory     uint16 = 739  // 0x2e3
	CmdChangeGuildGrade           uint16 = 740  // 0x2e4
	CmdChangeGuildGradeName       uint16 = 741  // 0x2e5
	CmdBuyGuildContents           uint16 = 753  // 0x2f1
	CmdReqRecommendGuild          uint16 = 754  // 0x2f2
	CmdChangeGuildMark            uint16 = 779  // 0x30b
	CmdGuildContributeHistory     uint16 = 804  // 0x324
	CmdSetGuildRecommendChannel   uint16 = 824  // 0x338
	CmdSetGuildFlagAura           uint16 = 826  // 0x33a
	CmdGuildModeChangeChn         uint16 = 1232 // 0x4d0
	CmdContractOfGuild            uint16 = 1238 // 0x4d6
	CmdSearchGuildList            uint16 = 1445 // 0x5a5
	CmdRequestAccountGuildList    uint16 = 1446 // 0x5a6
	CmdGuildAllMemberGrade        uint16 = 1447 // 0x5a7
	CmdGuildAllMemberGradeNext    uint16 = 1448 // 0x5a8
	// 1449 (0x5a9) is NOT a guild command: its only sender is the quest
	// window "清关任务" path (0x14318FA67 -> CmdQuestClearByButton) and the
	// client registers no ACK 1449 handler.
	CmdGetJoinedGuildRankingInfo  uint16 = 1498 // 0x5da
	CmdSearchGuildRanking         uint16 = 1499 // 0x5db
	CmdGetGuildMemberRankingScore uint16 = 1500 // 0x5dc
	CmdCheckGuildMember           uint16 = 1657 // 0x679
	CmdGuildUpgradePopupInfo      uint16 = 1761 // 0x6e1

	NotiGuildEnter               uint16 = 58   // 0x03a (0x143520380)
	NotiGuildSecede              uint16 = 59   // 0x03b (0x1435214a0)
	NotiGuildMarkChange          uint16 = 60   // 0x03c (0x143520eb0)
	NotiGuildDismiss             uint16 = 61   // 0x03d (0x1435202a0)
	NotiGuildChatMsg             uint16 = 62   // 0x03e
	NotiGuildMemberLoginOut      uint16 = 64   // 0x040 (0x1435210b0)
	NotiGuildInfo                uint16 = 70   // 0x046 (0x143520520)
	NotiGuildCreate              uint16 = 71   // 0x047 (0x143520160)
	NotiGuildMemberInfo          uint16 = 127  // 0x07f (0x143520fd0)
	NotiChangeGuildMemberGrade   uint16 = 140  // 0x08c (0x14351af70)
	NotiGuildMessageToMember     uint16 = 141  // 0x08d (0x143521340)
	NotiCallGuildInviteToInvited uint16 = 147  // 0x093 (0x14351a7c0)
	NotiReplyGuildInviteToCaller uint16 = 148  // 0x094
	NotiGuildMasterDelegate      uint16 = 149  // 0x095
	NotiHasBeenGuildMaster       uint16 = 150  // 0x096
	NotiGuildSecedeToUser        uint16 = 151  // 0x097 (0x1435215d0)
	NotiCreateGuildAgit          uint16 = 189  // 0x0bd
	NotiDeleteGuildAgit          uint16 = 190  // 0x0be
	NotiGuildAgitInfo            uint16 = 191  // 0x0bf
	NotiGuildMemberMemo          uint16 = 197  // 0x0c5 (0x143521260)
	NotiChangeGuildNameToMembers uint16 = 218  // 0x0da (0x14351b1d0)
	NotiGuildCargo               uint16 = 237  // 0x0ed (0x14351fbe0)
	NotiBreakGuild               uint16 = 289  // 0x121
	NotiTodayGuildMember         uint16 = 307  // 0x133
	NotiJoinGuildInfo            uint16 = 308  // 0x134 (0x143521b20)
	NotiAchieveGuildAttendance   uint16 = 311  // 0x137
	NotiGuildMemberCoin          uint16 = 1714 // 0x6b2 (0x143f20c30)
	NotiPrevGuildChat            uint16 = 2081 // 0x821 (0x1435057c0)
)

// appendGuildString appends a u32-length-prefixed string preserving raw UTF-8/MBCS bytes
// (only NUL bytes are stripped), truncated to maxBytes if maxBytes > 0.
func appendGuildString(dst []byte, s string, maxBytes int) []byte {
	clean := strings.ReplaceAll(s, "\x00", "")
	if maxBytes > 0 && len(clean) > maxBytes {
		clean = clean[:maxBytes]
	}
	dst = add32(dst, uint32(len(clean)))
	return append(dst, clean...)
}

// ReadGuildString reads a u32-length-prefixed string preserving raw bytes.
func ReadGuildString(p []byte) (string, []byte, error) {
	if len(p) < 4 {
		return "", nil, fmt.Errorf("short guild string header: %d", len(p))
	}
	n := int(binary.LittleEndian.Uint32(p[0:4]))
	if n < 0 || 4+n > len(p) {
		return "", nil, fmt.Errorf("invalid guild string length %d (have %d)", n, len(p)-4)
	}
	return string(p[4 : 4+n]), p[4+n:], nil
}

// GuildAckOK returns a minimal success ACK ([1]).
func GuildAckOK() []byte { return []byte{1} }

// GuildAckErr returns a failure ACK ([0, codeLo, codeHi]).
func GuildAckErr(code uint16) []byte {
	return []byte{0, byte(code), byte(code >> 8)}
}

// GuildActiveContentWire describes one active buff/content entry inside NOTI 70.
type GuildActiveContentWire struct {
	Type       byte
	ID         uint32
	Flag       byte
	ExpireUnix uint32
}

// GuildInfoWire carries all fields consumed by NOTI 70 (0x143520520).
type GuildInfoWire struct {
	Name             string
	Level            byte
	SubLevel         byte
	MaxMembers       uint16
	MaxGrade         byte
	Notice           string
	MyGrade          byte
	HasEmblem        byte
	Flag31           byte
	Mark             uint32
	Fund             uint32
	PromoteMsg       string
	RecommendChannel uint16
	MasterName       string
	GradePerms       [6]uint32
	GradeNames       [6]string
	ActiveContents   []GuildActiveContentWire
	Mileage          uint32
	JoinMode         byte
	ExpCur           uint32
	ExpMax           uint32
	FlagAura1        uint32
	FlagAura2        uint32
	GuildSpec        uint16
	BeginnerFlag     byte
	RecommendChByte  byte
	ScoreOrFund      uint32
	Flag60           byte
	CreateUnix       uint32
}

// EncodeGuildInfoNoti encodes NOTI 70 (0x143520520).
func EncodeGuildInfoNoti(g GuildInfoWire) []byte {
	p := make([]byte, 0, 512)
	p = appendGuildString(p, g.Name, 0x31)
	maxMembers := g.MaxMembers
	if maxMembers == 0 {
		maxMembers = 100
	}
	maxGrade := g.MaxGrade
	if maxGrade == 0 {
		maxGrade = 6
	}
	p = append(p, g.Level, g.SubLevel)
	p = add16(p, maxMembers)
	p = append(p, maxGrade)
	p = appendGuildString(p, g.Notice, 0xff)
	p = append(p, g.MyGrade, g.HasEmblem, g.Flag31)
	p = add32(p, g.Mark)
	p = add32(p, g.Fund)
	p = appendGuildString(p, g.PromoteMsg, 0x3ff)
	p = add16(p, g.RecommendChannel)
	p = appendGuildString(p, g.MasterName, 0xff)

	var grades [0xa8]byte
	for i := 0; i < 6; i++ {
		off := i * 0x1c
		binary.LittleEndian.PutUint32(grades[off:off+4], g.GradePerms[i])
		gn := strings.ReplaceAll(g.GradeNames[i], "\x00", "")
		if len(gn) > 23 {
			gn = gn[:23]
		}
		copy(grades[off+4:off+0x1c], gn)
	}
	p = append(p, grades[:]...)

	contents := g.ActiveContents
	if len(contents) > 255 {
		contents = contents[:255]
	}
	p = append(p, byte(len(contents)))
	for _, c := range contents {
		p = append(p, c.Type)
		p = add32(p, c.ID)
		p = append(p, c.Flag)
		p = add32(p, c.ExpireUnix)
	}
	p = add32(p, g.Mileage)
	p = append(p, g.JoinMode)
	p = add32(p, g.ExpCur)
	p = add32(p, g.ExpMax)
	p = add32(p, g.FlagAura1)
	p = add32(p, g.FlagAura2)
	p = add16(p, g.GuildSpec)
	p = append(p, g.BeginnerFlag)
	p = append(p, g.RecommendChByte)
	p = add32(p, g.ScoreOrFund)
	p = append(p, g.Flag60)
	p = add32(p, g.CreateUnix)
	return p
}

// EncodeGuildCreateNoti encodes NOTI 71 (0x143520160): u32 guildID + str guildName (<=0x31).
func EncodeGuildCreateNoti(guildID uint32, name string) []byte {
	return appendGuildString(add32(nil, guildID), name, 0x31)
}

// EncodeGuildMemberInfoNoti encodes NOTI 127 (0x143520fd0): u8 myGrade.
func EncodeGuildMemberInfoNoti(grade byte) []byte { return []byte{grade} }

// EncodeGuildEnterNoti encodes NOTI 58 (0x143520380).
func EncodeGuildEnterNoti(guildID, charID uint32, guildName, charName string) []byte {
	p := add32(add32(nil, guildID), charID)
	p = appendGuildString(p, guildName, 0x1e)
	return appendGuildString(p, charName, 0x1e)
}

// EncodeGuildSecedeNoti encodes NOTI 59 (0x1435214a0).
func EncodeGuildSecedeNoti(guildID, charID uint32, reason byte, guildName, charName string) []byte {
	p := append(add32(add32(nil, guildID), charID), reason)
	p = appendGuildString(p, guildName, 0x1e)
	return appendGuildString(p, charName, 0x1e)
}

// EncodeGuildMarkChangeNoti encodes NOTI 60 (0x143520eb0).
func EncodeGuildMarkChangeNoti(guildID uint32) []byte { return add32(nil, guildID) }

// EncodeGuildMemberLoginOutNoti encodes NOTI 64 (0x1435210b0).
func EncodeGuildMemberLoginOutNoti(online, serverID, channelID, flag byte, charName string) []byte {
	return appendGuildString([]byte{online, serverID, channelID, flag}, charName, 0x1f)
}

// EncodeGuildMemberGradeNoti encodes NOTI 140 (0x14351af70).
func EncodeGuildMemberGradeNoti(newGrade byte) []byte { return []byte{newGrade} }

// EncodeGuildNoticeNoti encodes NOTI 141 (0x143521340).
func EncodeGuildNoticeNoti(notice string) []byte { return appendGuildString(nil, notice, 0xff) }

// EncodeCallGuildInviteNoti encodes NOTI 147 (0x14351a7c0):
// str guildName(<=0x31) + str callerName(<=0x7f) + str promoteMsg(<=0xff) +
// u32 guildID + u16 memberCount + u8 tagCount(0) + u32 callerCharID +
// str clubName(<=0x2f) + u32 guildLevel + u32 mark + u32(0) + u32(0).
func EncodeCallGuildInviteNoti(guildID uint32, guildName, callerName, promoteMsg string, memberCount uint16, callerCharID uint32, clubName string, guildLevel, mark uint32) []byte {
	p := make([]byte, 0, 128+len(guildName)+len(callerName)+len(promoteMsg)+len(clubName))
	p = appendGuildString(p, guildName, 0x31)
	p = appendGuildString(p, callerName, 0x7f)
	p = appendGuildString(p, promoteMsg, 0xff)
	p = add32(p, guildID)
	p = add16(p, memberCount)
	p = append(p, 0) // tagCount
	p = add32(p, callerCharID)
	p = appendGuildString(p, clubName, 0x2f)
	p = add32(p, guildLevel)
	p = add32(p, mark)
	p = add32(p, 0)
	p = add32(p, 0)
	return p
}

// EncodeReplyGuildInviteToCallerNoti encodes NOTI 148 (0x143525a90): u8 accepted + str targetName (<=0x31).
func EncodeReplyGuildInviteToCallerNoti(accepted byte, targetName string) []byte {
	return appendGuildString([]byte{accepted}, targetName, 0x31)
}

// EncodeGuildMasterDelegateNoti encodes NOTI 149 (0x143520f40): str newMasterName (<=0x31).
func EncodeGuildMasterDelegateNoti(newMasterName string) []byte {
	return appendGuildString(nil, newMasterName, 0x31)
}

// EncodeGuildMemberMemoNoti encodes NOTI 197 (0x143521260).
func EncodeGuildMemberMemoNoti(charName, memo string) []byte {
	return appendGuildString(appendGuildString(nil, charName, 0x3f), memo, 0x3f)
}

// EncodeGuildRenameNoti encodes NOTI 218 (0x14351b1d0).
func EncodeGuildRenameNoti(newName string) []byte { return appendGuildString(nil, newName, 0x31) }

// EncodeJoinGuildInfoNoti encodes NOTI 308 (0x143521b20).
func EncodeJoinGuildInfoNoti(hasPending bool, guildID uint32, guildName, masterName string, memberCount, level uint32, joinMode byte, promoteMsg string) []byte {
	if !hasPending {
		return []byte{0}
	}
	p := add32([]byte{1}, guildID)
	p = appendGuildString(p, guildName, 0x1ff)
	p = appendGuildString(p, masterName, 0x1ff)
	p = add32(p, memberCount)
	p = add32(p, level)
	p = append(p, joinMode)
	return appendGuildString(p, promoteMsg, 0xff)
}

// EncodeGuildMemberCoinNoti encodes NOTI 1714 (0x143f20c30).
func EncodeGuildMemberCoinNoti(coins uint32) []byte { return add32(nil, coins) }

// EncodePrevGuildChatNoti encodes NOTI 2081 (0x1435057c0): u8 count (<=20) + count * 0x3e8.
func EncodePrevGuildChatNoti(messages []string) []byte {
	if len(messages) > 20 {
		messages = messages[len(messages)-20:]
	}
	p := make([]byte, 1+len(messages)*0x3e8)
	p[0] = byte(len(messages))
	for i, m := range messages {
		off := 1 + i*0x3e8
		b := strings.ReplaceAll(m, "\x00", "")
		if len(b) > 0x3e7 {
			b = b[:0x3e7]
		}
		copy(p[off:], b)
	}
	return p
}

// GuildMemberRowWire matches one member row consumed by ACK 140/141 (0x1434ae07a..0x1434ae227).
type GuildMemberRowWire struct {
	CharID        uint32
	CharName      string
	GradeName     string
	ChannelID     uint16
	ServerID      byte
	Online        byte
	Flag2D        byte
	Flag25        byte
	Flag2E        byte
	Job           byte
	GrowType      byte
	Level         byte
	LastLoginUnix uint32
	Raw4          [4]byte
	Grade         byte
	Memo          string
	Flag26        byte
	SecGrow       byte
	Flag21        byte
	Flag22        byte
	TotalPoint    uint32
	WeekPoint     uint32
	TodayPoint    uint32
	Flag23        byte
}

// EncodeGuildAllMemberListAck encodes ACK 140/141 (0x1434adf70).
func EncodeGuildAllMemberListAck(guildID uint32, masterName string, maxMembers uint16, members []GuildMemberRowWire) []byte {
	p := add32([]byte{1}, guildID)
	p = appendGuildString(p, masterName, 0x1e)
	if maxMembers == 0 {
		maxMembers = 100
	}
	p = add16(p, maxMembers)
	p = add16(p, uint16(len(members)))
	for _, m := range members {
		p = add32(p, m.CharID)
		p = appendGuildString(p, m.CharName, 0x1e)
		p = appendGuildString(p, m.GradeName, 0x14)
		p = add16(p, m.ChannelID)
		p = append(p, m.ServerID, m.Online, m.Flag2D, m.Flag25, m.Flag2E, m.Job, m.GrowType, m.Level)
		p = add32(p, m.LastLoginUnix)
		p = append(p, m.Raw4[:]...)
		p = append(p, m.Grade)
		p = appendGuildString(p, m.Memo, 0x1e)
		p = append(p, m.Flag26, m.SecGrow, m.Flag21, m.Flag22)
		p = add32(p, m.TotalPoint)
		p = add32(p, m.WeekPoint)
		p = add32(p, m.TodayPoint)
		p = append(p, m.Flag23)
	}
	return add32(p, 0)
}

// GuildMemberGradeRowWire describes one entry in ACK 1447/1448 (0x1434add00).
type GuildMemberGradeRowWire struct {
	ServerID byte
	CharName string
	Grade    byte
	Job      byte
	Online   byte
}

// EncodeGuildAllMemberGradeAck encodes ACK 1447 (is1447=true) or ACK 1448 (is1447=false).
func EncodeGuildAllMemberGradeAck(is1447 bool, guildID uint32, totalCount uint16, rows []GuildMemberGradeRowWire) []byte {
	p := add32([]byte{1}, guildID)
	if is1447 {
		p = add16(p, totalCount)
	}
	p = add16(p, uint16(len(rows)))
	for _, r := range rows {
		p = append(p, r.ServerID)
		p = appendGuildString(p, r.CharName, 0x31)
		p = append(p, r.Grade, r.Job, r.Online)
	}
	return p
}

// GuildSearchRowWire describes one guild row in ACK 1445 (0x1412e4920).
type GuildSearchRowWire struct {
	GuildID     uint32
	Level       byte
	Mark        uint32
	MemberCount uint16
	JoinMode    uint32
	Name        string
	MasterName  string
	PromoteMsg  string
	Score       uint32
}

// EncodeSearchGuildListAck encodes ACK 1445 (0x1412e4920).
func EncodeSearchGuildListAck(totalCount uint32, page byte, rows []GuildSearchRowWire) []byte {
	if len(rows) > 255 {
		rows = rows[:255]
	}
	p := append(add32([]byte{1}, totalCount), page, byte(len(rows)))
	for _, r := range rows {
		p = add32(p, r.GuildID)
		p = append(p, r.Level)
		p = add32(p, r.Mark)
		p = add16(p, r.MemberCount)
		p = add32(p, r.JoinMode)
		p = appendGuildString(p, r.Name, 0xff)
		p = appendGuildString(p, r.MasterName, 0xff)
		p = appendGuildString(p, r.PromoteMsg, 0xff)
		p = add32(p, r.Score)
	}
	return p
}

// EncodeRequestGuildEnterAck encodes ACK 75 (0x14348eb30):
// u8 1 + u16 channelOrServerID + u32 guildID + str guildName (<=0x1e).
func EncodeRequestGuildEnterAck(channelID uint16, guildID uint32, guildName string) []byte {
	p := add16([]byte{1}, channelID)
	p = add32(p, guildID)
	return appendGuildString(p, guildName, 0x1e)
}

// EncodeSetSubGuildMasterAck encodes ACK 126 (0x1434c2f80):
// u8 1 + u8 flag1 + u8 grade + str charName (<=0x1ff) + u8 gradeIdx.
func EncodeSetSubGuildMasterAck(flag1, grade byte, charName string, gradeIdx byte) []byte {
	p := []byte{1, flag1, grade}
	p = appendGuildString(p, charName, 0x1ff)
	return append(p, gradeIdx)
}

// GuildMileageHistoryRowWire packs into the 0x30-byte record consumed by ACK 739 (0x1434bfdc0 / 0x1429f0920).
type GuildMileageHistoryRowWire struct {
	Timestamp    uint32
	CharName     string
	Action       byte // 5=earn/donate, 7=buy, default 0x0b
	ContentID    uint32
	MileageDelta uint32
}

// EncodeGuildMileageHistoryAck encodes ACK 739 (0x1434bfdc0): u8 1 + u32 count + count * 0x30.
func EncodeGuildMileageHistoryAck(rows []GuildMileageHistoryRowWire) []byte {
	p := add32([]byte{1}, uint32(len(rows)))
	for _, r := range rows {
		var rec [0x30]byte
		binary.LittleEndian.PutUint32(rec[0x00:0x04], r.Timestamp)
		cn := strings.ReplaceAll(r.CharName, "\x00", "")
		if len(cn) > 29 {
			cn = cn[:29]
		}
		copy(rec[0x04:0x22], cn)
		act := r.Action
		if act == 0 {
			act = 0x0b
		}
		rec[0x22] = act
		binary.LittleEndian.PutUint32(rec[0x24:0x28], r.ContentID)
		binary.LittleEndian.PutUint32(rec[0x28:0x2c], r.MileageDelta)
		p = append(p, rec[:]...)
	}
	return p
}

// AccountGuildCharRowWire describes one character-guild binding in ACK 1446 (0x1412e012a).
type AccountGuildCharRowWire struct {
	GuildID  uint32
	CharName string
}

// EncodeAccountGuildListAck encodes ACK 1446 (0x1412dfb30):
// u8 1 + u8 guildCount + guildCount*{u32 id, u8 lv, u32 mark, u16 members, u32 joinMode, str name, str master, str promote}
// + u8 charCount + charCount*{u32 guildID, str charName}.
// Unlike ACK 1445, ACK 1446 does NOT include a trailing u32 score per guild row.
func EncodeAccountGuildListAck(guilds []GuildSearchRowWire, chars []AccountGuildCharRowWire) []byte {
	if len(guilds) > 255 {
		guilds = guilds[:255]
	}
	if len(chars) > 255 {
		chars = chars[:255]
	}
	p := []byte{1, byte(len(guilds))}
	for _, r := range guilds {
		p = add32(p, r.GuildID)
		p = append(p, r.Level)
		p = add32(p, r.Mark)
		p = add16(p, r.MemberCount)
		p = add32(p, r.JoinMode)
		p = appendGuildString(p, r.Name, 0xff)
		p = appendGuildString(p, r.MasterName, 0xff)
		p = appendGuildString(p, r.PromoteMsg, 0xff)
	}
	p = append(p, byte(len(chars)))
	for _, c := range chars {
		p = add32(p, c.GuildID)
		p = appendGuildString(p, c.CharName, 0xff)
	}
	return p
}

// GuildSearchDetailWire describes one guild returned by ACK 737 (0x1434c0150).
type GuildSearchDetailWire struct {
	GuildID        uint32
	Name           string
	MemberCount    uint16
	PromoteMsg     string
	WeeklyVisitors uint32
	Tags           []byte
	MasterName     string
	Level          byte
	Mark           uint32
	CreateUnix     uint64
	MaxMembers     uint32
	ExtraRank      uint32
}

// EncodeGuildSearchForJoinAck encodes ACK 737 (0x1434c0150).
// Binary-verified order from DFO_unpacked.exe (0x1434c0150):
// u8 ok(1), u32 id, str name, u16 memberCount, str promoteMsg,
// u32 weeklyVisitors, u8 tagCount + tagCount*u8, str masterName,
// u8 level, u32 mark, u32 createUnixLo, u32 createUnixHi,
// u32 maxMembers, u32 extraRank.
func EncodeGuildSearchForJoinAck(g GuildSearchDetailWire) []byte {
	p := add32([]byte{1}, g.GuildID)
	p = appendGuildString(p, g.Name, 0xff)
	p = add16(p, g.MemberCount)
	p = appendGuildString(p, g.PromoteMsg, 0xff)
	p = add32(p, g.WeeklyVisitors)
	tags := g.Tags
	if len(tags) > 255 {
		tags = tags[:255]
	}
	p = append(p, byte(len(tags)))
	p = append(p, tags...)
	p = appendGuildString(p, g.MasterName, 0xff)
	p = append(p, g.Level)
	p = add32(p, g.Mark)
	p = add32(p, uint32(g.CreateUnix))
	p = add32(p, uint32(g.CreateUnix>>32))
	p = add32(p, g.MaxMembers)
	return add32(p, g.ExtraRank)
}

// GuildRecommendRowWire describes one entry in ACK 754 (0x1434c0660).
type GuildRecommendRowWire struct {
	GuildID    uint32
	Name       string
	PromoteMsg string
}

// EncodeRecommendGuildAck encodes ACK 754 (0x1434c0660).
func EncodeRecommendGuildAck(rows []GuildRecommendRowWire) []byte {
	if len(rows) > 255 {
		rows = rows[:255]
	}
	p := []byte{1, byte(len(rows))}
	for _, r := range rows {
		p = add32(p, r.GuildID)
		p = appendGuildString(p, r.Name, 0x7f)
		p = appendGuildString(p, r.PromoteMsg, 0x7f)
	}
	return p
}

// MyCharGuildRowWire describes one character-guild entry in ACK 736 (0x1434bfa60).
type MyCharGuildRowWire struct {
	CharName  string
	GuildName string
	Grade     byte
}

// EncodeGuildInfoOfMyCharsAck encodes ACK 736 (0x1434bfa60).
func EncodeGuildInfoOfMyCharsAck(rows []MyCharGuildRowWire) []byte {
	if len(rows) > 255 {
		rows = rows[:255]
	}
	p := []byte{1, byte(len(rows))}
	for _, r := range rows {
		p = appendGuildString(p, r.CharName, 0xff)
		p = appendGuildString(p, r.GuildName, 0xff)
		p = append(p, r.Grade)
	}
	return p
}

// EncodeCheckJoinGuildAck encodes ACK 347 (0x1434a0860).
func EncodeCheckJoinGuildAck(guildName, masterName string, memberCount, level uint32, joinMode byte) []byte {
	p := appendGuildString([]byte{1}, guildName, 0x1ff)
	p = appendGuildString(p, masterName, 0x1ff)
	p = add32(p, memberCount)
	p = add32(p, level)
	return append(p, joinMode)
}

// EncodeRequestJoinGuildAck encodes ACK 348 (0x1434bd510).
func EncodeRequestJoinGuildAck(guildID uint32, guildName, masterName string, level uint32, joinMode byte) []byte {
	p := add32([]byte{1}, guildID)
	p = appendGuildString(p, guildName, 0x1ff)
	p = appendGuildString(p, masterName, 0x1ff)
	p = add32(p, level)
	return append(p, joinMode)
}

// EncodeCancelJoinGuildAck encodes ACK 349 (0x144a4aa00).
func EncodeCancelJoinGuildAck(guildID uint32) []byte {
	return append(add32([]byte{1}, guildID), 0)
}

// EncodeApproveJoinGuildAck encodes ACK 350 (0x14349a200).
func EncodeApproveJoinGuildAck(charID uint32, serverID byte) []byte {
	return append(add32([]byte{1}, charID), serverID)
}

// EncodeDenyJoinGuildAck encodes ACK 351 (0x144a4b290).
func EncodeDenyJoinGuildAck(charID uint32, serverID byte, charName string) []byte {
	p := append(add32([]byte{1}, charID), serverID)
	return appendGuildString(p, charName, 0x7f)
}

// GuildJoinApplicantWire describes one pending applicant in ACK 352 (0x1434b0990).
type GuildJoinApplicantWire struct {
	CharID      uint32
	CharName    string
	Job         byte
	GrowType    byte
	Level       byte
	SecGrow     byte
	Intro       string
	RequestUnix uint32
	ServerID    byte
	Online      byte
}

// EncodeGuildJoinListAck encodes ACK 352 (0x1434b0990).
func EncodeGuildJoinListAck(rows []GuildJoinApplicantWire) []byte {
	p := add32([]byte{1}, uint32(len(rows)))
	for _, r := range rows {
		p = add32(p, r.CharID)
		p = appendGuildString(p, r.CharName, 0x1ff)
		p = append(p, r.Job, r.GrowType, r.Level, r.SecGrow)
		p = appendGuildString(p, r.Intro, 0x1ff)
		p = add32(p, r.RequestUnix)
		p = append(p, r.ServerID, r.Online)
	}
	return p
}

// EncodeGuildSecedeAck encodes ACK 153 (0x1434bfed0).
func EncodeGuildSecedeAck(reason byte, guildName string, serverID byte, charName string) []byte {
	p := appendGuildString([]byte{1, reason}, guildName, 0x31)
	p = append(p, serverID)
	return appendGuildString(p, charName, 0x31)
}

// EncodeTodayAttendanceDetailAck encodes ACK 738 (0x1434929c0).
func EncodeTodayAttendanceDetailAck(names []string) []byte {
	p := add16([]byte{1}, uint16(len(names)))
	for _, n := range names {
		p = appendGuildString(p, n, 0x7f)
	}
	return p
}

// EncodeBuyGuildContentsAck encodes ACK 753 (0x14349c9f0): u8 1 + u8 flag + u32 contentID.
func EncodeBuyGuildContentsAck(flag byte, contentID uint32) []byte {
	return add32([]byte{1, flag}, contentID)
}

// GuildRankingEntryWire matches the 0x44-byte record consumed by ACK 1499 (0x14348f520 / 0x143f2b2e0).
type GuildRankingEntryWire struct {
	GuildID     uint32
	Rank        uint32
	Score       uint32
	IsMyGuild   byte
	Level       uint32
	MasterName  string
	GuildName   string
	MemberCount uint16
}

// EncodeGuildRankingSearchAck encodes ACK 1499 (0x14348f520).
func EncodeGuildRankingSearchAck(rankType byte, totalPages uint16, rows []GuildRankingEntryWire) []byte {
	p := []byte{1, rankType}
	p = add16(p, totalPages)
	p = add16(p, uint16(len(rows)))
	for _, r := range rows {
		var rec [0x44]byte
		binary.LittleEndian.PutUint32(rec[0x00:0x04], r.GuildID)
		binary.LittleEndian.PutUint32(rec[0x04:0x08], r.Rank)
		binary.LittleEndian.PutUint32(rec[0x08:0x0c], r.Score)
		rec[0x0c] = r.IsMyGuild
		binary.LittleEndian.PutUint32(rec[0x10:0x14], r.Level)
		mn := strings.ReplaceAll(r.MasterName, "\x00", "")
		if len(mn) > 14 {
			mn = mn[:14]
		}
		copy(rec[0x14:0x23], mn)
		gn := strings.ReplaceAll(r.GuildName, "\x00", "")
		if len(gn) > 28 {
			gn = gn[:28]
		}
		copy(rec[0x23:0x40], gn)
		binary.LittleEndian.PutUint16(rec[0x40:0x42], r.MemberCount)
		p = append(p, rec[:]...)
	}
	return p
}

// EncodeJoinedGuildRankingAck encodes ACK 1498 (0x1434ac8d0): u8 1 + 0x74 bytes.
func EncodeJoinedGuildRankingAck(guildID, rank, score uint32) []byte {
	var rec [0x74]byte
	binary.LittleEndian.PutUint32(rec[0x00:0x04], guildID)
	binary.LittleEndian.PutUint32(rec[0x04:0x08], rank)
	binary.LittleEndian.PutUint32(rec[0x08:0x0c], score)
	binary.LittleEndian.PutUint32(rec[0x70:0x74], rank)
	return append([]byte{1}, rec[:]...)
}

// EncodeMemberRankingScoreAck encodes ACK 1500 (0x1412ffa70): u8 1 + 0x7c bytes.
func EncodeMemberRankingScoreAck(totalScore, weekScore, todayScore uint32) []byte {
	var rec [0x7c]byte
	binary.LittleEndian.PutUint32(rec[0x18:0x1c], totalScore)
	binary.LittleEndian.PutUint32(rec[0x28:0x2c], weekScore)
	binary.LittleEndian.PutUint32(rec[0x40:0x44], todayScore)
	binary.LittleEndian.PutUint32(rec[0x78:0x7c], totalScore)
	return append([]byte{1}, rec[:]...)
}

// EncodeGuildCargoAck encodes ACK 261 (0x1434ae490): u8 1 + u32 capacity + u16 count + count * 0xb1.
func EncodeGuildCargoAck(capacity uint32, rows [][CurrentItemRecordSize]byte) []byte {
	const rowSize = 0xb1
	p := add16(add32([]byte{1}, capacity), uint16(len(rows)))
	for _, r := range rows {
		p = append(p, r[:rowSize]...)
	}
	return p
}

// EncodeGuildCargoNoti encodes NOTI 237 (0x14351fbe0): u32 capacity + u16 count + count * 0xb1.
func EncodeGuildCargoNoti(capacity uint32, rows [][CurrentItemRecordSize]byte) []byte {
	const rowSize = 0xb1
	p := add16(add32(nil, capacity), uint16(len(rows)))
	for _, r := range rows {
		p = append(p, r[:rowSize]...)
	}
	return p
}

// EncodeGuildCargoPushAck encodes ACK 247 (0x1434afe90).
func EncodeGuildCargoPushAck(invSpace byte, invSlot uint16, amount uint32, cargoSlot uint16) []byte {
	p := []byte{1, invSpace}
	p = add16(p, invSlot)
	p = add32(p, amount)
	return add16(p, cargoSlot)
}

// EncodeGuildCargoPopAck encodes ACK 248 (0x1434af390).
func EncodeGuildCargoPopAck(cargoSlot uint16, invSpace byte, invSlot uint16, amount uint32) []byte {
	p := add16([]byte{1}, cargoSlot)
	p = append(p, invSpace)
	p = add16(p, invSlot)
	return add32(p, amount)
}

// EncodeGuildCargoMoveAck encodes ACK 249 (0x1434aefa0).
func EncodeGuildCargoMoveAck(srcSlot, dstSlot uint16) []byte {
	return add16(add16([]byte{1}, srcSlot), dstSlot)
}

// GuildCargoHistoryRowWire packs into the 0x39-byte record read by ACK 262 (0x1434aea50).
type GuildCargoHistoryRowWire struct {
	Action    byte
	ItemID    uint32
	Amount    uint32
	Timestamp uint32
	CharName  string
}

// EncodeGuildCargoHistoryAck encodes ACK 262 (0x1434aea50 / UI renderer 0x144a3bbe0).
// Binary-verified 0x39-byte record layout:
//
//	+0x00 u32 Timestamp
//	+0x04 u8  Action (1=push, 2=pop, 3=move, 4=upgrade)
//	+0x05 char[30] CharName (NUL-terminated, max 29 bytes)
//	+0x23 u32 ItemID
//	+0x27 u32 Amount
//	+0x2b [14]byte sub-struct (zeroed)
func EncodeGuildCargoHistoryAck(rows []GuildCargoHistoryRowWire) []byte {
	p := add32([]byte{1}, uint32(len(rows)))
	for _, r := range rows {
		var rec [0x39]byte
		binary.LittleEndian.PutUint32(rec[0x00:0x04], r.Timestamp)
		rec[0x04] = r.Action
		cn := strings.ReplaceAll(r.CharName, "\x00", "")
		if len(cn) > 29 {
			cn = cn[:29]
		}
		copy(rec[0x05:0x23], cn)
		binary.LittleEndian.PutUint32(rec[0x23:0x27], r.ItemID)
		binary.LittleEndian.PutUint32(rec[0x27:0x2b], r.Amount)
		p = append(p, rec[:]...)
	}
	return p
}

// EncodeGuildModeChangeAck encodes ACK 1232 (0x142213cd0): u8 1 + 7 bytes.
func EncodeGuildModeChangeAck(flags [7]byte) []byte {
	return append([]byte{1}, flags[:]...)
}

// EncodeGuildContractAck encodes ACK 1238 (0x14268f780): u8 1 + 0x19 bytes.
func EncodeGuildContractAck(active byte, expireUnix uint32) []byte {
	var rec [0x19]byte
	rec[0] = active
	binary.LittleEndian.PutUint32(rec[1:5], expireUnix)
	return append([]byte{1}, rec[:]...)
}
