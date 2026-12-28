package protocol

import (
	"encoding/binary"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Binary-verified US100 (v2.24.0.124) social / chat / popup-menu opcodes recovered from DFO_unpacked.exe.
const (
	CmdChat             uint16 = 17   // 0x11 (0x144a50fe6 / 0x143fc0af0)
	NotiChat            uint16 = 12   // 0x0c (0x143522b40)
	CmdSocialOp         uint16 = 62   // 0x3e (0x144b41570 / ACK 0x143480f00)
	CmdBlacklistAdd     uint16 = 118  // 0x76 (0x143f77482 / ACK 0x1434b8da0)
	CmdBlacklistRemove  uint16 = 119  // 0x77 (0x143f77732 / 0x143f777b4, ACK 0x1434a4d00)
	CmdBlacklistList    uint16 = 120  // 0x78 (ACK 0x1434ba370)
	CmdMailSend         uint16 = 135  // 0x87 (ACK 0x143488670)
	CmdPvPRecord        uint16 = 151  // deprecated alias for CmdCallGuildInvite (guild.go:24); real PvP score query is CmdIntegrateMatchPvPScore (374)
	CmdFriendAdd        uint16 = 290  // 0x122 (0x143f77690 / ACK 0x14349a190)
	CmdFriendRemove     uint16 = 291  // 0x123 (0x143f778ac, ACK 0x1434a4e10)
	NotiFriendList      uint16 = 273  // 0x111 (0x143510570)
	CmdExplorerClubInfo uint16 = 375  // 0x177 (ACK 0x144e52170)
	CmdClubFriendAdd    uint16 = 1667 // 0x683 (0x144b40c40)

	// Explorer Club / Social (L) window opcodes recovered from DFO_unpacked.exe.
	CmdClubNameRegister         uint16 = 1430 // 0x596 (sender 0x141c89506 / ACK 0x1434c73b0)
	CmdClubFriendRequest        uint16 = 1431 // 0x597 (sender 0x141c8a023 / ACK 0x143498c70)
	CmdClubFriendAccept         uint16 = 1432 // 0x598 (sender 0x141c899bb / ACK 0x1434988d0)
	CmdClubFriendDelete         uint16 = 1433 // 0x599 (sender 0x141c89761 / ACK 0x143499050)
	CmdClubFriendRequestRespond uint16 = 1434 // 0x59a (sender 0x141c8bf04 / ACK 0x143499220)
	CmdClubFriendUpdate         uint16 = 1435 // 0x59b (sender 0x141c89688 / ACK 0x1434c7050)
	CmdClubFriendSearch         uint16 = 1436 // 0x59c (sender 0x141c8d536 / ACK 0x1434b9fc0)
	CmdClubFriendAction         uint16 = 1437 // 0x59d (sender 0x14228579c / ACK 0x1434a03b0)
	CmdClubFriendWhisper        uint16 = 1530 // 0x5fa (sender 0x142282afc)
	CmdClubFriendGroupSave      uint16 = 1675 // 0x68b (sender 0x14227e267 / ACK 0x143492c80)
	CmdClubFriendGroupSync      uint16 = 1676 // 0x68c (sender 0x14227d910)

	NotiClubFriendList     uint16 = 1364 // 0x554 (reader 0x1434ecc80)
	NotiClubFriendRequests uint16 = 1365 // 0x555 (reader 0x1434ed350)
	NotiClubFriendRemove   uint16 = 1366 // 0x556 (reader 0x1434ecb60)
	NotiClubFriendGroups   uint16 = 1690 // 0x69a (reader 0x143518b30)

	ChatTypeGeneral  byte = 0x01
	ChatTypeParty    byte = 0x02
	ChatTypeWhisper  byte = 0x03
	ChatTypeGuild    byte = 0x04
	ChatTypeOneOnOne byte = 0x26

	FriendErrGeneric   uint16 = 4
	FriendErrNotFound  uint16 = 7
	FriendErrDuplicate uint16 = 21
	FriendErrFull      uint16 = 90

	ClubFriendErrNotFound  uint16 = 1
	ClubFriendErrDuplicate uint16 = 2
	ClubFriendErrInvalid   uint16 = 3
	ClubFriendErrGeneric   uint16 = 159 // 0x9f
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

// SanitizeWireUTF8 preserves valid UTF-8 runes (including CJK), strips NUL and
// ASCII control characters (< 0x20), trims surrounding whitespace, and truncates
// safely on a UTF-8 rune boundary so len(out) <= maxBytes (when maxBytes > 0).
func SanitizeWireUTF8(s string, maxBytes int) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == utf8.RuneError && size == 1 {
			continue
		}
		if r == 0x00 || r < 0x20 {
			continue
		}
		b.WriteRune(r)
	}
	trimmed := strings.TrimSpace(b.String())
	if maxBytes <= 0 || len(trimmed) <= maxBytes {
		return trimmed
	}
	end := 0
	for i := 0; i < len(trimmed); {
		_, size := utf8.DecodeRuneInString(trimmed[i:])
		if i+size > maxBytes {
			break
		}
		i += size
		end = i
	}
	return strings.TrimSpace(trimmed[:end])
}

func appendWireString(dst []byte, s string, maxLen int) []byte {
	b := []byte(SanitizeWireASCII(s, maxLen))
	if len(b) > maxLen && maxLen > 0 {
		b = b[:maxLen]
	}
	dst = add32(dst, uint32(len(b)))
	return append(dst, b...)
}

func appendWireUTF8String(dst []byte, s string, maxBytes int) []byte {
	b := []byte(SanitizeWireUTF8(s, maxBytes))
	if maxBytes > 0 && len(b) > maxBytes {
		b = b[:maxBytes]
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
	p = appendWireUTF8String(p, message, 255)
	p = appendWireUTF8String(p, senderName, 16)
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
		p = appendWireUTF8String(p, r.CharName, 255)
		p = append(p, r.Level)
		p = add32(p, r.Job)
		p = append(p, r.GrowType, r.Online, r.Flag2, r.Flag3)
		p = add32(p, r.Extra)
	}
	return p, nil
}

// EncodeFriendAddRefused encodes a failure ACK 290 (0x14349a190):
// u8(0) + u16LE errCode (4=generic, 7=not found, 21=duplicate, 90=full).
func EncodeFriendAddRefused(errCode uint16) []byte {
	return []byte{0, byte(errCode), byte(errCode >> 8)}
}

// FriendRemoveRequest holds decoded fields from CMD 291 (0x143f778ac):
// u8 serverID + str charName.
type FriendRemoveRequest struct {
	ServerID byte
	CharName string
}

// DecodeFriendRemoveRequest decodes CMD 291 (0x143f778ac).
func DecodeFriendRemoveRequest(p []byte) (FriendRemoveRequest, error) {
	if len(p) < 5 {
		return FriendRemoveRequest{}, fmt.Errorf("friend remove request too short: %d", len(p))
	}
	name, _, err := readWireString(p[1:])
	if err != nil {
		return FriendRemoveRequest{}, fmt.Errorf("friend remove charName: %w", err)
	}
	return FriendRemoveRequest{
		ServerID: p[0],
		CharName: name,
	}, nil
}

// EncodeFriendRemoveAck encodes ACK 291 (0x1434a4e10).
func EncodeFriendRemoveAck(ok bool, errCode uint16) []byte {
	if ok {
		return []byte{1}
	}
	return []byte{0, byte(errCode), byte(errCode >> 8)}
}

// FriendRemoveRow describes one removed friend inside NOTI 273 subType=2 (0x143f74060).
type FriendRemoveRow struct {
	ServerID byte
	CharName string
}

// EncodeFriendRemoveNoti encodes NOTI 273 subType=2 (0x143f74060):
// u32(2) + u32(count) + count * (u8 serverID + str charName[<=255]).
func EncodeFriendRemoveNoti(rows []FriendRemoveRow) []byte {
	p := make([]byte, 0, 8+len(rows)*24)
	p = add32(p, 2)
	p = add32(p, uint32(len(rows)))
	for _, r := range rows {
		srv := r.ServerID
		if srv == 0 || srv >= 0x66 {
			srv = 1
		}
		p = append(p, srv)
		p = appendWireUTF8String(p, r.CharName, 255)
	}
	return p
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
	p = appendWireUTF8String(p, charName, 255)
	p = append(p, job, level, serverID)
	p = appendWireUTF8String(p, clubName, 16)
	p = appendWireUTF8String(p, memo, 255)
	return p
}

// BlacklistRemoveRequest holds decoded fields from CMD 119 (0x143f77732 / 0x143f777b4).
type BlacklistRemoveRequest struct {
	CharName string
	ServerID byte
}

// DecodeBlacklistRemoveRequest decodes CMD 119: str first + u8 serverID + str second.
// The client emits the name in either first (list delete, 0x143f777b4) or second (by-name delete, 0x143f77732).
func DecodeBlacklistRemoveRequest(p []byte) (BlacklistRemoveRequest, error) {
	first, rest, err := readWireString(p)
	if err != nil {
		return BlacklistRemoveRequest{}, fmt.Errorf("blacklist remove first: %w", err)
	}
	if len(rest) < 1 {
		return BlacklistRemoveRequest{}, fmt.Errorf("blacklist remove missing serverID")
	}
	srv := rest[0]
	var second string
	if len(rest) >= 5 {
		if s, _, serr := readWireString(rest[1:]); serr == nil {
			second = s
		}
	}
	name := strings.TrimSpace(first)
	if name == "" {
		name = strings.TrimSpace(second)
	}
	return BlacklistRemoveRequest{
		CharName: name,
		ServerID: srv,
	}, nil
}

// EncodeBlacklistRemoveAck encodes ACK 119 (0x1434a4d00):
// u8(1) + u32(count) + count * str charName[<=30].
func EncodeBlacklistRemoveAck(names []string) []byte {
	p := make([]byte, 0, 5+len(names)*20)
	p = append(p, 1)
	p = add32(p, uint32(len(names)))
	for _, n := range names {
		p = appendWireUTF8String(p, n, 30)
	}
	return p
}

// BlacklistListRow describes one entry in ACK 120 (0x1434ba370).
type BlacklistListRow struct {
	CharName  string
	AddedUnix int64
	Job       byte
	Level     byte
	ServerID  byte
	ClubName  string
	Memo      string
}

// EncodeBlacklistListAck encodes ACK 120 (0x1434ba370):
// u8(1) + u16(count) + count * (str charName[<=30], u8 tm_year, u8 tm_mon, u8 tm_mday, u8 job, u8 level, u8 serverID, str clubName[<=16], str memo[<=40]).
func EncodeBlacklistListAck(rows []BlacklistListRow) []byte {
	p := make([]byte, 0, 3+len(rows)*64)
	p = append(p, 1)
	p = add16(p, uint16(len(rows)))
	for _, r := range rows {
		p = appendWireUTF8String(p, r.CharName, 30)
		ts := time.Unix(r.AddedUnix, 0)
		if r.AddedUnix <= 0 {
			ts = time.Now()
		}
		yr := ts.Year() - 1900
		if yr < 0 {
			yr = 0
		} else if yr > 255 {
			yr = 255
		}
		srv := r.ServerID
		if srv == 0 || srv >= 0x66 {
			srv = 1
		}
		p = append(p, byte(yr), byte(ts.Month()-1), byte(ts.Day()))
		p = append(p, r.Job, r.Level, srv)
		p = appendWireUTF8String(p, r.ClubName, 16)
		p = appendWireUTF8String(p, r.Memo, 40)
	}
	return p
}

// EncodeClubFriendAddAck encodes ACK 1667 (0x683, 0x1426ae340):
// u8 1 + u16 serverID + str charName + str clubName + str memo + u32 level + u8 job + u32 growType + u8 count.
// The trailing byte is a pair count (0x1426ae40e loops count times reading u8+u32), so we always write 0 to avoid underflow.
func EncodeClubFriendAddAck(serverID uint16, charName, clubName, memo string, level uint32, job byte, growType uint32, _ byte) []byte {
	p := make([]byte, 0, 32+len(charName)+len(clubName)+len(memo))
	p = append(p, 1)
	p = add16(p, serverID)
	p = appendWireUTF8String(p, charName, 128)
	p = appendWireUTF8String(p, clubName, 128)
	p = appendWireUTF8String(p, memo, 128)
	p = add32(p, level)
	p = append(p, job)
	p = add32(p, growType)
	p = append(p, 0)
	return p
}

// ClubFriendGroupSlot describes one of the 4 customizable Explorer Club friend groups (NOTI 1690 / CMD 1675).
type ClubFriendGroupSlot struct {
	Order byte
	Name  string
}

// EncodeClubFriendGroupsNoti encodes NOTI 1690 (0x69a, 0x143518b30):
// 4 * (u8 order + str name[<=10 bytes, maxLen=0xb]).
// An empty name causes the client to populate the localized default "Group 1".."Group 4" label.
func EncodeClubFriendGroupsNoti(groups [4]ClubFriendGroupSlot) []byte {
	p := make([]byte, 0, 4*16)
	for i, g := range groups {
		order := g.Order
		name := SanitizeWireUTF8(g.Name, 10)
		if name == "" {
			order = byte(i)
		}
		p = append(p, order)
		p = appendWireUTF8String(p, name, 10)
	}
	return p
}

// ClubFriendRow describes one Explorer Club friend entry inside NOTI 1364 (0x554, 0x1434ecc80).
type ClubFriendRow struct {
	ActorOrChannel uint16
	ServerID       byte
	CharName       string
	Level          byte
	Job            byte
	GrowType       byte
	ChannelID      uint16 // >0 = online, 0 = offline
	ClubName       string
	Memo           string
	LastLoginUnix  uint32
	SpecialFlag    byte
	GroupID        byte // 0=Ungrouped, 1..4=Group 1..4
	StatusFlag     byte
	Extra          uint32
}

// EncodeClubFriendListNoti encodes NOTI 1364 (0x554, 0x1434ecc80):
// u8 count + rows matching 0x1434ece4f..0x1434ecfb9 byte-for-byte.
func EncodeClubFriendListNoti(rows []ClubFriendRow) []byte {
	cnt := len(rows)
	if cnt > 255 {
		cnt = 255
	}
	p := make([]byte, 0, 1+cnt*64)
	p = append(p, byte(cnt))
	for _, r := range rows[:cnt] {
		srv := r.ServerID
		if srv == 0 || srv >= 0x66 {
			srv = 1
		}
		p = add16(p, r.ActorOrChannel)
		p = append(p, srv)
		p = appendWireUTF8String(p, r.CharName, 29)
		p = append(p, r.Level, r.Job, r.GrowType)
		p = add16(p, r.ChannelID)
		p = appendWireUTF8String(p, r.ClubName, 16)
		p = appendWireUTF8String(p, r.Memo, 40)
		p = add32(p, r.LastLoginUnix)
		p = append(p, r.SpecialFlag, r.GroupID, r.StatusFlag)
		p = add32(p, r.Extra)
	}
	return p
}

// ClubFriendRequestRow describes one pending Explorer Club friend request inside NOTI 1365 (0x555, 0x1434ed350).
type ClubFriendRequestRow struct {
	Direction byte // 0=received, 1=sent
	ClubName  string
	Message   string
	Timestamp uint32
}

// EncodeClubFriendRequestsNoti encodes NOTI 1365 (0x555, 0x1434ed350):
// u8 count + count * (u8 direction + str clubName[<=16] + str message[<=40] + u32LE timestamp).
func EncodeClubFriendRequestsNoti(rows []ClubFriendRequestRow) []byte {
	cnt := len(rows)
	if cnt > 255 {
		cnt = 255
	}
	p := make([]byte, 0, 1+cnt*48)
	p = append(p, byte(cnt))
	for _, r := range rows[:cnt] {
		p = append(p, r.Direction)
		p = appendWireUTF8String(p, r.ClubName, 16)
		p = appendWireUTF8String(p, r.Message, 40)
		p = add32(p, r.Timestamp)
	}
	return p
}

// EncodeClubFriendRemoveNoti encodes NOTI 1366 (0x556, 0x1434ecb60): str clubName[<=16].
func EncodeClubFriendRemoveNoti(clubName string) []byte {
	return appendWireUTF8String(nil, clubName, 16)
}

// DecodeClubNameRegisterRequest decodes CMD 1430 (0x596, 0x141c89506): str clubName.
func DecodeClubNameRegisterRequest(p []byte) (string, error) {
	name, _, err := readWireString(p)
	if err != nil {
		return "", fmt.Errorf("club name register: %w", err)
	}
	return name, nil
}

// EncodeClubNameRegisterAck encodes ACK 1430 (0x596, 0x1434c73b0).
func EncodeClubNameRegisterAck(ok bool, clubName string, errCode uint16) []byte {
	if !ok {
		return []byte{0, byte(errCode), byte(errCode >> 8)}
	}
	return appendWireUTF8String([]byte{1}, clubName, 16)
}

// ClubFriendAddReq holds decoded fields from CMD 1431 (0x597, 0x141c8a028..0x141c8a093).
type ClubFriendAddReq struct {
	ClubName string
	Greeting string
	GroupID  byte
	Memo     string
}

// DecodeClubFriendRequest decodes CMD 1431 (0x597): str clubName + str greeting + u8 groupID + str memo.
func DecodeClubFriendRequest(p []byte) (ClubFriendAddReq, error) {
	clubName, rest, err := readWireString(p)
	if err != nil {
		return ClubFriendAddReq{}, fmt.Errorf("club friend request clubName: %w", err)
	}
	greeting, rest, err := readWireString(rest)
	if err != nil {
		return ClubFriendAddReq{}, fmt.Errorf("club friend request greeting: %w", err)
	}
	if len(rest) < 1 {
		return ClubFriendAddReq{}, fmt.Errorf("club friend request missing groupID")
	}
	groupID := rest[0]
	memo := ""
	if len(rest) >= 5 {
		if m, _, merr := readWireString(rest[1:]); merr == nil {
			memo = m
		}
	}
	return ClubFriendAddReq{
		ClubName: clubName,
		Greeting: greeting,
		GroupID:  groupID,
		Memo:     memo,
	}, nil
}

// EncodeClubFriendRequestAck encodes ACK 1431 (0x597, 0x143498c70):
// u8(1) + str clubName[<=16] + u8 groupID + str memo[<=40].
func EncodeClubFriendRequestAck(ok bool, clubName string, groupID byte, memo string, errCode uint16) []byte {
	if !ok {
		return []byte{0, byte(errCode), byte(errCode >> 8)}
	}
	p := appendWireUTF8String([]byte{1}, clubName, 16)
	p = append(p, groupID)
	return appendWireUTF8String(p, memo, 40)
}

// ClubFriendAcceptReq holds decoded fields from CMD 1432 (0x598, 0x141c899c8..0x141c89a03).
type ClubFriendAcceptReq struct {
	ClubName string
	GroupID  byte
	Memo     string
}

// DecodeClubFriendAcceptRequest decodes CMD 1432 (0x598): str clubName + u8 groupID + str memo.
func DecodeClubFriendAcceptRequest(p []byte) (ClubFriendAcceptReq, error) {
	clubName, rest, err := readWireString(p)
	if err != nil {
		return ClubFriendAcceptReq{}, fmt.Errorf("club friend accept clubName: %w", err)
	}
	if len(rest) < 1 {
		return ClubFriendAcceptReq{}, fmt.Errorf("club friend accept missing groupID")
	}
	groupID := rest[0]
	memo := ""
	if len(rest) >= 5 {
		if m, _, merr := readWireString(rest[1:]); merr == nil {
			memo = m
		}
	}
	return ClubFriendAcceptReq{
		ClubName: clubName,
		GroupID:  groupID,
		Memo:     memo,
	}, nil
}

// EncodeClubFriendAcceptAck encodes ACK 1432 (0x598, 0x1434988d0):
// u8(1) + str clubName[<=16] + u8 groupID + str memo[<=40].
func EncodeClubFriendAcceptAck(ok bool, clubName string, groupID byte, memo string, errCode uint16) []byte {
	if !ok {
		return []byte{0, byte(errCode), byte(errCode >> 8)}
	}
	p := appendWireUTF8String([]byte{1}, clubName, 16)
	p = append(p, groupID)
	return appendWireUTF8String(p, memo, 40)
}

// DecodeClubFriendDeleteRequest decodes CMD 1433 (0x599, 0x141c8977e..0x141c89787): str clubName.
func DecodeClubFriendDeleteRequest(p []byte) (string, error) {
	clubName, _, err := readWireString(p)
	if err != nil {
		return "", fmt.Errorf("club friend delete clubName: %w", err)
	}
	return clubName, nil
}

// EncodeClubFriendDeleteAck encodes ACK 1433 (0x599, 0x143499050): u8(1) + str clubName[<=16].
func EncodeClubFriendDeleteAck(ok bool, clubName string, errCode uint16) []byte {
	if !ok {
		return []byte{0, byte(errCode), byte(errCode >> 8)}
	}
	return appendWireUTF8String([]byte{1}, clubName, 16)
}

// ClubFriendRespondReq holds decoded fields from CMD 1434 (0x59a, 0x141c8bf09..0x141c8bf4a).
type ClubFriendRespondReq struct {
	Action   byte // 4=decline received, 5=cancel sent
	ClubName string
}

// DecodeClubFriendRespondRequest decodes CMD 1434 (0x59a): u8 action + str clubName.
func DecodeClubFriendRespondRequest(p []byte) (ClubFriendRespondReq, error) {
	if len(p) < 5 {
		return ClubFriendRespondReq{}, fmt.Errorf("club friend respond request too short: %d", len(p))
	}
	clubName, _, err := readWireString(p[1:])
	if err != nil {
		return ClubFriendRespondReq{}, fmt.Errorf("club friend respond clubName: %w", err)
	}
	return ClubFriendRespondReq{
		Action:   p[0],
		ClubName: clubName,
	}, nil
}

// EncodeClubFriendRespondAck encodes ACK 1434 (0x59a, 0x143499220): u8(1) + u8 action + str clubName[<=16].
func EncodeClubFriendRespondAck(ok bool, action byte, clubName string, errCode uint16) []byte {
	if !ok {
		return []byte{0, byte(errCode), byte(errCode >> 8)}
	}
	return appendWireUTF8String([]byte{1, action}, clubName, 16)
}

// ClubFriendUpdateReq holds decoded fields from CMD 1435 (0x59b, 0x141c8968d..0x141c896e6).
type ClubFriendUpdateReq struct {
	ClubName string
	Memo     string
	GroupID  byte
}

// DecodeClubFriendUpdateRequest decodes CMD 1435 (0x59b): str clubName + str memo + u8 groupID.
func DecodeClubFriendUpdateRequest(p []byte) (ClubFriendUpdateReq, error) {
	clubName, rest, err := readWireString(p)
	if err != nil {
		return ClubFriendUpdateReq{}, fmt.Errorf("club friend update clubName: %w", err)
	}
	memo, rest, err := readWireString(rest)
	if err != nil {
		return ClubFriendUpdateReq{}, fmt.Errorf("club friend update memo: %w", err)
	}
	if len(rest) < 1 {
		return ClubFriendUpdateReq{}, fmt.Errorf("club friend update missing groupID")
	}
	return ClubFriendUpdateReq{
		ClubName: clubName,
		Memo:     memo,
		GroupID:  rest[0],
	}, nil
}

// EncodeClubFriendUpdateAck encodes ACK 1435 (0x59b, 0x1434c7050):
// u8(1) + str clubName[<=16] + str memo[<=40] + u8 groupID.
func EncodeClubFriendUpdateAck(ok bool, clubName, memo string, groupID byte, errCode uint16) []byte {
	if !ok {
		return []byte{0, byte(errCode), byte(errCode >> 8)}
	}
	p := appendWireUTF8String([]byte{1}, clubName, 16)
	p = appendWireUTF8String(p, memo, 40)
	return append(p, groupID)
}

// DecodeClubFriendSearchRequest decodes CMD 1436 (0x59c, 0x141c8d53b..0x141c8d559): str query.
func DecodeClubFriendSearchRequest(p []byte) (string, error) {
	query, _, err := readWireString(p)
	if err != nil {
		return "", fmt.Errorf("club friend search query: %w", err)
	}
	return query, nil
}

// EncodeClubFriendSearchAck encodes ACK 1436 (0x59c, 0x1434b9fc0): u8(1) + str clubName[<=16].
func EncodeClubFriendSearchAck(ok bool, clubName string, errCode uint16) []byte {
	if !ok {
		return []byte{0, byte(errCode), byte(errCode >> 8)}
	}
	return appendWireUTF8String([]byte{1}, clubName, 16)
}

// ClubFriendActionReq holds decoded fields from CMD 1437 (0x59d, 0x1422857a1..0x1422857ee).
type ClubFriendActionReq struct {
	ClubName string
	Param1   uint16
	Param2   uint16
}

// DecodeClubFriendActionRequest decodes CMD 1437 (0x59d): str clubName + u16 param1 + u16 param2.
func DecodeClubFriendActionRequest(p []byte) (ClubFriendActionReq, error) {
	clubName, rest, err := readWireString(p)
	if err != nil {
		return ClubFriendActionReq{}, fmt.Errorf("club friend action clubName: %w", err)
	}
	var req ClubFriendActionReq
	req.ClubName = clubName
	if len(rest) >= 2 {
		req.Param1 = binary.LittleEndian.Uint16(rest[0:2])
	}
	if len(rest) >= 4 {
		req.Param2 = binary.LittleEndian.Uint16(rest[2:4])
	}
	return req, nil
}

// EncodeClubFriendActionAck encodes ACK 1437 (0x59d, 0x1434a03b0): u8(1) or u8(0) + u16LE errCode.
func EncodeClubFriendActionAck(ok bool, errCode uint16) []byte {
	if !ok {
		return []byte{0, byte(errCode), byte(errCode >> 8)}
	}
	return []byte{1}
}

// DecodeClubFriendWhisperRequest decodes CMD 1530 (0x5fa, 0x142282b01..0x142282b3e): str target + str msg.
func DecodeClubFriendWhisperRequest(p []byte) (targetClubName, message string, err error) {
	target, rest, err := readWireString(p)
	if err != nil {
		return "", "", fmt.Errorf("club friend whisper target: %w", err)
	}
	msg, _, err := readWireString(rest)
	if err != nil {
		return "", "", fmt.Errorf("club friend whisper message: %w", err)
	}
	return target, msg, nil
}

// DecodeClubFriendGroupSaveRequest decodes CMD 1675 (0x68b, 0x14227e1bd..0x14227e27d):
// 61-byte (0x3d) buffer where orders are at p[13..16] and 11-byte NUL-terminated UTF-8 names are at p[17+i*11 : 17+(i+1)*11].
func DecodeClubFriendGroupSaveRequest(p []byte) ([4]ClubFriendGroupSlot, error) {
	var groups [4]ClubFriendGroupSlot
	if len(p) < 61 {
		return groups, fmt.Errorf("club friend group save too short: %d (want >=61)", len(p))
	}
	for i := 0; i < 4; i++ {
		raw := p[17+i*11 : 17+(i+1)*11]
		end := len(raw)
		for j, b := range raw {
			if b == 0 {
				end = j
				break
			}
		}
		groups[i] = ClubFriendGroupSlot{
			Order: p[13+i],
			Name:  SanitizeWireUTF8(string(raw[:end]), 10),
		}
	}
	return groups, nil
}

// EncodeClubFriendGroupSaveAck encodes ACK 1675 (0x68b, 0x143492c80): u8(1) or u8(0) + u16LE errCode.
func EncodeClubFriendGroupSaveAck(ok bool, errCode uint16) []byte {
	if !ok {
		return []byte{0, byte(errCode), byte(errCode >> 8)}
	}
	return []byte{1}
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
		if n > 0 && n <= 48 && off+4+n <= len(p) {
			s := string(p[off+4 : off+4+n])
			if !utf8.ValidString(s) {
				continue
			}
			clean := SanitizeWireUTF8(s, 48)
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
