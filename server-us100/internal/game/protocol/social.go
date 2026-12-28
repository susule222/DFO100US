package protocol

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// Binary-verified US100 (v2.24.0.124) social / chat / popup-menu opcodes recovered from DFO_unpacked.exe.
const (
	CmdChat             uint16 = 17   // 0x11 (0x144a50fe6 / 0x143fc0af0)
	NotiChat            uint16 = 12   // 0x0c (0x143522b40)
	CmdSocialOp         uint16 = 62   // 0x3e (0x144b41570 / ACK 0x143480f00)
	CmdBlacklistAdd     uint16 = 118  // 0x76 (0x143f77482 / ACK 0x1434b8da0)
	CmdMailSend         uint16 = 135  // 0x87 (ACK 0x143488670)
	CmdPvPRecord        uint16 = 151  // deprecated alias for CmdCallGuildInvite (guild.go:24); real PvP score query is CmdIntegrateMatchPvPScore (374)
	CmdFriendAdd        uint16 = 290  // 0x122 (0x143f77690 / ACK 0x14349a190)
	NotiFriendList      uint16 = 273  // 0x111 (0x143510570)
	CmdExplorerClubInfo uint16 = 375  // 0x177 (ACK 0x144e52170)
	CmdClubFriendAdd    uint16 = 1667 // 0x683 (0x144b40c40)

	ChatTypeGeneral  byte = 0x01
	ChatTypeParty    byte = 0x02
	ChatTypeWhisper  byte = 0x03
	ChatTypeGuild    byte = 0x04
	ChatTypeOneOnOne byte = 0x26
)

// SanitizeWireASCII enforces printable 7-bit ASCII for strings rendered by the
// CP437 US100 client so UTF-8 bytes never trigger mojibake.
func SanitizeWireASCII(s string, maxLen int) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0x20 && r <= 0x7e {
			b.WriteByte(byte(r))
		} else {
			b.WriteByte(' ')
		}
		if maxLen > 0 && b.Len() >= maxLen {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func appendWireString(dst []byte, s string, maxLen int) []byte {
	b := []byte(SanitizeWireASCII(s, maxLen))
	if len(b) > maxLen && maxLen > 0 {
		b = b[:maxLen]
	}
	dst = add32(dst, uint32(len(b)))
	return append(dst, b...)
}

func readWireString(p []byte) (string, []byte, error) {
	if len(p) < 4 {
		return "", nil, fmt.Errorf("short wire string length header: %d", len(p))
	}
	n := int(binary.LittleEndian.Uint32(p[0:4]))
	if n < 0 || 4+n > len(p) {
		return "", nil, fmt.Errorf("invalid wire string length %d (have %d)", n, len(p)-4)
	}
	return string(p[4 : 4+n]), p[4+n:], nil
}

// ChatRequest holds decoded fields from CMD 17 (0x144a50fe6 / 0x143fc0af0).
type ChatRequest struct {
	Type        byte
	TargetActor uint16
	Param       uint32
	Message     string
	TargetName  string
	ServerID    byte
}

// DecodeChatRequest decodes CMD 17:
// u8 chatType + u16 targetActor + u32 param + str message [+ str targetName [+ u8 serverID]].
func DecodeChatRequest(p []byte) (ChatRequest, error) {
	if len(p) < 7 {
		return ChatRequest{}, fmt.Errorf("chat request too short: %d", len(p))
	}
	msg, rest, err := readWireString(p[7:])
	if err != nil {
		return ChatRequest{}, fmt.Errorf("chat message: %w", err)
	}
	req := ChatRequest{
		Type:        p[0],
		TargetActor: binary.LittleEndian.Uint16(p[1:3]),
		Param:       binary.LittleEndian.Uint32(p[3:7]),
		Message:     msg,
	}
	if len(rest) >= 4 {
		if targetName, tail, err := readWireString(rest); err == nil {
			req.TargetName = targetName
			rest = tail
		}
	}
	if len(rest) >= 1 {
		req.ServerID = rest[0]
	}
	return req, nil
}

// EncodeChatNoti encodes NOTI 12 (0x143522b40):
// u8 chatType (<0x51) + u16 LE senderActor + u8 serverID (<0x66) + str message + str senderName.
func EncodeChatNoti(chatType byte, senderActor uint16, serverID byte, message, senderName string) ([]byte, error) {
	if chatType >= 0x51 {
		return nil, fmt.Errorf("invalid chatType 0x%02x (>=0x51)", chatType)
	}
	if serverID >= 0x66 {
		serverID = 1
	}
	p := make([]byte, 0, 16+len(message)+len(senderName))
	p = append(p, chatType)
	p = add16(p, senderActor)
	p = append(p, serverID)
	p = appendWireString(p, message, 255)
	p = appendWireString(p, senderName, 16)
	return p, nil
}

// FriendAddRequest holds decoded fields from CMD 290 (0x143f77690).
type FriendAddRequest struct {
	TargetActor uint16
	ServerID    byte
	CharName    string
}

// DecodeFriendAddRequest decodes CMD 290: u16 targetActor + u8 serverID + str charName.
func DecodeFriendAddRequest(p []byte) (FriendAddRequest, error) {
	if len(p) < 7 {
		return FriendAddRequest{}, fmt.Errorf("friend add request too short: %d", len(p))
	}
	name, _, err := readWireString(p[3:])
	if err != nil {
		return FriendAddRequest{}, fmt.Errorf("friend add charName: %w", err)
	}
	return FriendAddRequest{
		TargetActor: binary.LittleEndian.Uint16(p[0:2]),
		ServerID:    p[2],
		CharName:    name,
	}, nil
}

// FriendRow encodes one entry inside NOTI 273 subType 1 (0x143f76a10).
type FriendRow struct {
	ServerID  byte
	ChannelID uint16
	CharName  string
	Level     byte
	Job       uint32
	GrowType  byte
	Online    byte
	Flag2     byte
	Flag3     byte
	Extra     uint32
}

// EncodeFriendAddNoti encodes NOTI 273 subType 1 (0x143510570 / 0x143f73870):
// u32 subType (1) + u32 count + rows.
func EncodeFriendAddNoti(rows []FriendRow) ([]byte, error) {
	p := make([]byte, 0, 8+len(rows)*32)
	p = add32(p, 1)
	p = add32(p, uint32(len(rows)))
	for _, r := range rows {
		srv := r.ServerID
		if srv >= 0x66 {
			srv = 1
		}
		p = append(p, srv)
		p = add16(p, r.ChannelID)
		p = appendWireString(p, r.CharName, 255)
		p = append(p, r.Level)
		p = add32(p, r.Job)
		p = append(p, r.GrowType, r.Online, r.Flag2, r.Flag3)
		p = add32(p, r.Extra)
	}
	return p, nil
}

// BlacklistAddRequest holds decoded fields from CMD 118 (0x143f77482).
type BlacklistAddRequest struct {
	CharName string
	ServerID byte
	Memo     string
}

// DecodeBlacklistAddRequest decodes CMD 118: str charName + u8 serverID + str memo.
func DecodeBlacklistAddRequest(p []byte) (BlacklistAddRequest, error) {
	name, rest, err := readWireString(p)
	if err != nil {
		return BlacklistAddRequest{}, fmt.Errorf("blacklist charName: %w", err)
	}
	if len(rest) < 1 {
		return BlacklistAddRequest{}, fmt.Errorf("blacklist request missing serverID")
	}
	req := BlacklistAddRequest{
		CharName: name,
		ServerID: rest[0],
	}
	if len(rest) >= 5 {
		if memo, _, err := readWireString(rest[1:]); err == nil {
			req.Memo = memo
		}
	}
	return req, nil
}

// EncodeBlacklistAddAck encodes ACK 118 (0x1434b8da0):
// u8 1 + str charName + u8 job + u8 level + u8 serverID + str clubName + str memo.
func EncodeBlacklistAddAck(charName string, job, level, serverID byte, clubName, memo string) []byte {
	if serverID >= 0x66 {
		serverID = 1
	}
	p := make([]byte, 0, 24+len(charName)+len(clubName)+len(memo))
	p = append(p, 1)
	p = appendWireString(p, charName, 255)
	p = append(p, job, level, serverID)
	p = appendWireString(p, clubName, 16)
	p = appendWireString(p, memo, 255)
	return p
}

// EncodeClubFriendAddAck encodes ACK 1667 (0x683, 0x1426ae340):
// u8 1 + u16 serverID + str charName + str clubName + str memo + u32 level + u8 job + u32 growType + u8 online.
func EncodeClubFriendAddAck(serverID uint16, charName, clubName, memo string, level uint32, job byte, growType uint32, online byte) []byte {
	p := make([]byte, 0, 32+len(charName)+len(clubName)+len(memo))
	p = append(p, 1)
	p = add16(p, serverID)
	p = appendWireString(p, charName, 128)
	p = appendWireString(p, clubName, 128)
	p = appendWireString(p, memo, 128)
	p = add32(p, level)
	p = append(p, job)
	p = add32(p, growType)
	p = append(p, online)
	return p
}

// PvPRecordRequest holds decoded fields from CMD 151 (0x144b4f9a0).
type PvPRecordRequest struct {
	ServerID byte
	CharName string
}

// DecodePvPRecordRequest decodes CMD 151: u8 serverID + str charName.
func DecodePvPRecordRequest(p []byte) (PvPRecordRequest, error) {
	if len(p) < 5 {
		return PvPRecordRequest{}, fmt.Errorf("pvp record request too short: %d", len(p))
	}
	name, _, err := readWireString(p[1:])
	if err != nil {
		return PvPRecordRequest{}, fmt.Errorf("pvp record charName: %w", err)
	}
	return PvPRecordRequest{
		ServerID: p[0],
		CharName: name,
	}, nil
}

// DecodeClubFriendAddRequest decodes CMD 1667 (0x144b40c40): u16 targetActor.
func DecodeClubFriendAddRequest(p []byte) (uint16, error) {
	if len(p) < 2 {
		return 0, fmt.Errorf("club friend request too short: %d", len(p))
	}
	return binary.LittleEndian.Uint16(p[0:2]), nil
}

// DecodeMailSendRecipient best-effort extracts the recipient character name from CMD 135.
func DecodeMailSendRecipient(p []byte) string {
	for _, off := range []int{0, 1, 2, 4} {
		if off+4 > len(p) {
			break
		}
		n := int(binary.LittleEndian.Uint32(p[off : off+4]))
		if n > 0 && n <= 32 && off+4+n <= len(p) {
			s := string(p[off+4 : off+4+n])
			clean := SanitizeWireASCII(s, 32)
			if len(clean) == n {
				return clean
			}
		}
	}
	return ""
}

// ExplorerClubInfoRequest holds decoded fields from CMD 375 (0x177).
type ExplorerClubInfoRequest struct {
	TargetActor uint16
	QueryType   byte
	ServerID    byte
	Param       uint32
}

// DecodeExplorerClubInfoRequest decodes CMD 375:
// u16 targetActor [+ u8 queryType + u8 serverID + u32 param].
func DecodeExplorerClubInfoRequest(p []byte) (ExplorerClubInfoRequest, error) {
	if len(p) < 2 {
		return ExplorerClubInfoRequest{}, fmt.Errorf("explorer club info request too short: %d", len(p))
	}
	req := ExplorerClubInfoRequest{
		TargetActor: binary.LittleEndian.Uint16(p[0:2]),
	}
	if len(p) >= 3 {
		req.QueryType = p[2]
	}
	if len(p) >= 4 {
		req.ServerID = p[3]
	}
	if len(p) >= 8 {
		req.Param = binary.LittleEndian.Uint32(p[4:8])
	}
	return req, nil
}

// ExplorerClubEntry encodes one character entry inside ACK 375 (0x144e52170).
type ExplorerClubEntry struct {
	Job      byte
	GrowType byte
	Level    uint32
	ValB     uint32
	ValC     uint32
}

// ExplorerClubInfoAck encodes ACK 375 (0x144e52170) for "冒险团信息".
type ExplorerClubInfoAck struct {
	TargetActor   uint16
	ClubLevel     byte
	SubLevel      byte
	HonorExp      uint32
	TotalClears   uint32
	Badge1        byte
	Badge2        byte
	Badge3        byte
	SummaryStats  [4]uint32
	DetailedStats [7]uint32
	Collection    []ExplorerClubEntry
	Tail          [2]uint32
}

// EncodeExplorerClubInfoAck encodes ACK 375 (0x144e52170):
// u8(1) + u16LE targetActor + u8 clubMode(3) + u8 hasDetail(1) + u8 clubLevel +
// u8 subLevel + u32LE honorExp + u32LE totalClears + 3*u8 badges + 4*u32LE summary +
// 7*u32LE detailed + u8 count + entries*(u8 job + u8 growType + 3*u32LE) + 2*u32LE tail.
func EncodeExplorerClubInfoAck(a ExplorerClubInfoAck) []byte {
	clubLv := a.ClubLevel
	if clubLv == 0 {
		clubLv = 1
	}
	cnt := len(a.Collection)
	if cnt > 255 {
		cnt = 255
	}
	p := make([]byte, 0, 71+cnt*14)
	p = append(p, 1)
	p = add16(p, a.TargetActor)
	p = append(p, 3, 1, clubLv, a.SubLevel)
	p = add32(p, a.HonorExp)
	p = add32(p, a.TotalClears)
	p = append(p, a.Badge1, a.Badge2, a.Badge3)
	for _, v := range a.SummaryStats {
		p = add32(p, v)
	}
	for _, v := range a.DetailedStats {
		p = add32(p, v)
	}
	p = append(p, byte(cnt))
	for _, e := range a.Collection[:cnt] {
		p = append(p, e.Job, e.GrowType)
		p = add32(p, e.Level)
		p = add32(p, e.ValB)
		p = add32(p, e.ValC)
	}
	p = add32(p, a.Tail[0])
	p = add32(p, a.Tail[1])
	return p
}
