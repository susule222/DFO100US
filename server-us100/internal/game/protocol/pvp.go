package protocol

import (
	"encoding/binary"
	"errors"
)

// US100 v2.24.0.124 Arena / PvP / APC AI Duel CMD packet IDs verified from
// DFO_unpacked.exe enum table (0x140038900..0x140042480).
const (
	CmdMakePvPRoom               uint16 = 50   // ENUM_CMDPACKET_MAKE_PVP_ROOM
	CmdEnterPvPRoom              uint16 = 51   // ENUM_CMDPACKET_ENTER_PVP_ROOM
	CmdSetPvPSeatState           uint16 = 52   // ENUM_CMDPACKET_SET_PVP_SEAT_STATE
	CmdSetPvPReadyState          uint16 = 53   // ENUM_CMDPACKET_SET_PVP_READY_STATE
	CmdSetPvPTeamMode            uint16 = 54   // ENUM_CMDPACKET_SET_PVP_TEAM_MODE
	CmdDiePvPCharacter           uint16 = 55   // ENUM_CMDPACKET_DIE_PVP_CHARACTER
	CmdPvPTimeOut                uint16 = 56   // ENUM_CMDPACKET_PVP_TIME_OUT
	CmdEndPvPResult              uint16 = 57   // ENUM_CMDPACKET_END_PVP_RESULT
	CmdResPvPRank                uint16 = 58   // ENUM_CMDPACKET_RES_PVP_RANK
	CmdSetPvPMapIndex            uint16 = 59   // ENUM_CMDPACKET_SET_PVP_MAP_INDEX
	CmdPvPHeartBeat              uint16 = 110  // ENUM_CMDPACKET_PVP_HEART_BEAT
	CmdPvPRequestFight           uint16 = 112  // ENUM_CMDPACKET_PVP_REQUEST_FIGHT
	CmdPvPChannelInfo            uint16 = 195  // ENUM_CMDPACKET_PVP_CHANNEL_INFO
	CmdRequestMatch              uint16 = 196  // ENUM_CMDPACKET_REQUEST_MATCH
	CmdCompleteLoadPvP           uint16 = 298  // ENUM_CMDPACKET_COMPLETE_LOAD_PVP
	CmdConnectP2PPvP             uint16 = 299  // ENUM_CMDPACKET_CONNECT_P2P_PVP
	CmdRequestIntegratedMatching uint16 = 512  // ENUM_CMDPACKET_REQUEST_INTEGRATED_MATCHING
	CmdCancelIntegratedMatching  uint16 = 513  // ENUM_CMDPACKET_CANCEL_INTEGRATED_MATCHING
	CmdMatchingDungeonExit       uint16 = 514  // ENUM_CMDPACKET_MATCHING_DUNGEON_EXIT
	CmdColosseumPurchaseTicket   uint16 = 518  // ENUM_CMDPACKET_REQUEST_COLOSSEUM_PURCHASE_TICKET
	CmdColosseumUpdateReward     uint16 = 519  // ENUM_CMDPACKET_REQUEST_UPDATE_COLOSSEUM_REWARD
	CmdIntegrateMatchingUserCnt  uint16 = 564  // ENUM_CMDPACKET_INTEGRATE_MATCHING_USER_COUNT
	CmdPvPRoomForSimulation      uint16 = 635  // ENUM_CMDPACKET_PVP_ROOM_FOR_SIMULATION
	CmdPvPSeasonReward           uint16 = 667  // ENUM_CMDPACKET_PVP_SEASON_REWARD
	CmdCheckPvPPrivateChar       uint16 = 864  // ENUM_CMDPACKET_CHECK_PVP_PRIVATE_CHARACTER
	CmdSetPvPUserState           uint16 = 875  // ENUM_CMDPACKET_SET_PVP_USER_STATE
	CmdArcadePvPDataCopy         uint16 = 1260 // ENUM_CMDPACKET_ARCADE_PVP_DATA_COPY
	CmdAPCPvPStart               uint16 = 1262 // ENUM_CMDPACKET_APC_PVP_START
	CmdAPCPvPDie                 uint16 = 1263 // ENUM_CMDPACKET_APC_PVP_DIE
	CmdAPCPvPTimeOut             uint16 = 1264 // ENUM_CMDPACKET_APC_PVP_TIME_OUT
	CmdUsagePvPFatigue           uint16 = 1265 // ENUM_CMDPACKET_USAGE_PVP_FATIGUE
	CmdPvPFatigueReward          uint16 = 1266 // ENUM_CMDPACKET_PVP_FATIGUE_REWARD
	CmdChangePvPPrivateToNormal  uint16 = 1267 // ENUM_CMDPACKET_CHANGE_PVP_PRIVATE_TO_NOMAL
	CmdArcadeModePvPRoundInfo    uint16 = 1279 // ENUM_CMDPACKET_ARCADEMODE_PVP_ROUND_INFO
)

// US100 v2.24.0.124 Arena / PvP / APC AI Duel NOTI packet IDs verified from
// DFO_unpacked.exe enum table (0x140042490..0x14004d000).
const (
	NotiPvPRoomInfo                uint16 = 41   // ENUM_NOTIPACKET_PVP_ROOM_INFO
	NotiPvPRoomState               uint16 = 42   // ENUM_NOTIPACKET_PVP_ROOM_STATE
	NotiPvPSeatState               uint16 = 43   // ENUM_NOTIPACKET_PVP_SEAT_STATE
	NotiPvPReadyState              uint16 = 44   // ENUM_NOTIPACKET_PVP_READY_STATE
	NotiStartPvP                   uint16 = 45   // ENUM_NOTIPACKET_START_PVP
	NotiDiePvPCharacter            uint16 = 46   // ENUM_NOTIPACKET_DIE_PVP_CHARACTER
	NotiEndPvP                     uint16 = 47   // ENUM_NOTIPACKET_END_PVP
	NotiPvPRecord                  uint16 = 48   // ENUM_NOTIPACKET_PVP_RECORD
	NotiCompleteLoadPvP            uint16 = 281  // ENUM_NOTIPACKET_COMPLETE_LOAD_PVP
	NotiConnectP2PPvP              uint16 = 282  // ENUM_NOTIPACKET_CONNECT_P2P_PVP
	NotiEndPvPResult               uint16 = 317  // ENUM_NOTIPACKET_END_PVP_RESULT
	NotiMatchingComplete           uint16 = 446  // ENUM_NOTIPACKET_MATCHING_COMPLETE
	NotiIntegrateMatchingUIDList   uint16 = 490  // ENUM_NOTIPACKET_INTEGRATE_MATCHING_PLAYER_UID_LIST
	NotiIntegrateMatchingComplete  uint16 = 491  // ENUM_NOTIPACKET_INTEGRATE_MATCHING_COMPLETE
	NotiIntegrateMatchingState     uint16 = 492  // ENUM_NOTIPACKET_INTEGRATE_MATCHING_STATE
	NotiIntegrateMatchingUserCount uint16 = 495  // ENUM_NOTIPACKET_INTEGRATE_MATCHING_USER_COUNT
	NotiPvPColosseumContext        uint16 = 596  // ENUM_NOTIPACKET_PVP_COLOSSEUM_CONTEXT
	NotiPvPColosseumReward         uint16 = 597  // ENUM_NOTIPACKET_PVP_COLOSSEUM_REWARD
	NotiAPCMatchingData            uint16 = 1218 // ENUM_NOTIPACKET_APC_MATCHING_DATA
)

// PvP game modes recognized by NOTI 41 / CNPVPArcadeSystem (0x143506c90).
const (
	PvPModeFree      byte = 0
	PvPModePractice  byte = 1
	PvPModeHiddenAPC byte = 9
	PvPModeArcadeAI  byte = 10
)

// DefaultPvPMapIndex is the primary US100 Arena stadium in etc/pvpmapbasicdata.etc.
const DefaultPvPMapIndex uint16 = 50000

// MakePvPRoomRequest decodes CMD 50 (0x1426745e7 / 0x14267560e / 0x14152a810).
type MakePvPRoomRequest struct {
	Flag0            byte
	Name             string
	MapIndex         uint16
	Flag1            byte
	RoomType         byte // 0=free, 1=practice, 2=hidden APC 1v1, 3=arcade AI ladder
	ArcadeDifficulty byte // 0 or 1..3
}

func DecodeMakePvPRoomRequest(body []byte) (MakePvPRoomRequest, error) {
	var req MakePvPRoomRequest
	if len(body) < 5 {
		return req, errors.New("make pvp room request truncated")
	}
	req.Flag0 = body[0]
	nameLen := int(binary.LittleEndian.Uint32(body[1:5]))
	pos := 5
	if nameLen < 0 || pos+nameLen > len(body) {
		return req, errors.New("make pvp room name length out of range")
	}
	if nameLen > 0 {
		req.Name = string(body[pos : pos+nameLen])
		pos += nameLen
	}
	if pos+2 <= len(body) {
		req.MapIndex = binary.LittleEndian.Uint16(body[pos : pos+2])
		pos += 2
	}
	if pos < len(body) {
		req.Flag1 = body[pos]
		pos++
	}
	if pos < len(body) {
		req.RoomType = body[pos]
		pos++
	}
	if pos < len(body) {
		req.ArcadeDifficulty = body[pos]
	}
	return req, nil
}

type PvPSeat struct {
	State   byte // 0=open, 1=occupied, 2=closed
	ActorID uint16
}

type PvPRoomInfo struct {
	RoomID            uint16
	UseDefaultName    bool
	Name              string // max 64 bytes when UseDefaultName is false
	MaxUsers          byte
	State             byte // 0=waiting, 1=playing
	MapIndex          uint16
	GameMode          byte // 9=Hidden APC 1v1, 10=Arcade AI Ladder, 1=Practice, 0=Free
	Seats             [8]PvPSeat
	ExtraFlag         byte
	ArcadeStageOrDiff uint32
}

// EncodePvPRoomInfoNoti encodes NOTI 41 matching 0x143506a00..0x143506ca5.
func EncodePvPRoomInfoNoti(rooms []PvPRoomInfo) []byte {
	out := make([]byte, 2, 2+len(rooms)*64)
	binary.LittleEndian.PutUint16(out[0:2], uint16(len(rooms)))
	for _, r := range rooms {
		var tmp [4]byte
		binary.LittleEndian.PutUint16(tmp[0:2], r.RoomID)
		out = append(out, tmp[0], tmp[1])
		if r.UseDefaultName {
			out = append(out, 1)
		} else {
			out = append(out, 0)
			name := r.Name
			if len(name) > 63 {
				name = name[:63]
			}
			binary.LittleEndian.PutUint32(tmp[0:4], uint32(len(name)))
			out = append(out, tmp[0:4]...)
			out = append(out, name...)
		}
		out = append(out, r.MaxUsers, r.State)
		binary.LittleEndian.PutUint16(tmp[0:2], r.MapIndex)
		out = append(out, tmp[0], tmp[1])
		out = append(out, r.GameMode)
		for i := 0; i < 8; i++ {
			out = append(out, r.Seats[i].State)
			binary.LittleEndian.PutUint16(tmp[0:2], r.Seats[i].ActorID)
			out = append(out, tmp[0], tmp[1])
		}
		out = append(out, r.ExtraFlag)
		binary.LittleEndian.PutUint32(tmp[0:4], r.ArcadeStageOrDiff)
		out = append(out, tmp[0:4]...)
	}
	return out
}

// EncodePvPRoomStateNoti encodes NOTI 42 (0x143506cf0).
func EncodePvPRoomStateNoti(roomID uint16, state, maxUsers byte, mapIndex uint16, gameMode byte, extra uint32) []byte {
	var b [11]byte
	binary.LittleEndian.PutUint16(b[0:2], roomID)
	b[2] = state
	b[3] = maxUsers
	binary.LittleEndian.PutUint16(b[4:6], mapIndex)
	b[6] = gameMode
	binary.LittleEndian.PutUint32(b[7:11], extra)
	return b[:]
}

// EncodeStartPvPNoti encodes NOTI 45 (0x14350f330).
func EncodeStartPvPNoti(gameMode, flag byte) []byte {
	return []byte{gameMode, flag}
}

// EncodeDiePvPCharacterNoti encodes NOTI 46 (0x1434f26e0).
func EncodeDiePvPCharacterNoti(seatIndex, killerSeat byte) []byte {
	return []byte{seatIndex, killerSeat}
}

type PvPEndPlayerResult struct {
	ActorID    uint16
	CharID     uint32
	Team       byte
	RPDelta    uint32
	NewRP      uint32
	ExpGain    uint32
	Wins       uint32
	Losses     uint32
	GoldReward uint32
}

// EncodeEndPvPNoti encodes NOTI 47 normal branch (0x1434f3760..0x1434f3a16).
func EncodeEndPvPNoti(winTeam byte, winScore uint32, reason byte, durationSec uint32, players []PvPEndPlayerResult) []byte {
	out := make([]byte, 11, 11+len(players)*31)
	out[0] = winTeam
	binary.LittleEndian.PutUint32(out[1:5], winScore)
	out[5] = reason
	binary.LittleEndian.PutUint32(out[6:10], durationSec)
	out[10] = byte(len(players))
	for _, p := range players {
		var row [31]byte
		binary.LittleEndian.PutUint16(row[0:2], p.ActorID)
		binary.LittleEndian.PutUint32(row[2:6], p.CharID)
		row[6] = p.Team
		binary.LittleEndian.PutUint32(row[7:11], p.RPDelta)
		binary.LittleEndian.PutUint32(row[11:15], p.NewRP)
		binary.LittleEndian.PutUint32(row[15:19], p.ExpGain)
		binary.LittleEndian.PutUint32(row[19:23], p.Wins)
		binary.LittleEndian.PutUint32(row[23:27], p.Losses)
		binary.LittleEndian.PutUint32(row[27:31], p.GoldReward)
		out = append(out, row[:]...)
	}
	return out
}

// PvPRecord is sent in NOTI 48 (0x1435061d0).
type PvPRecord struct {
	Wins      uint32
	Losses    uint32
	RP        uint32
	Grade     byte
	PvPExp    uint32
	WinStreak uint32
}

func EncodePvPRecordNoti(rec PvPRecord) []byte {
	var b [21]byte
	binary.LittleEndian.PutUint32(b[0:4], rec.Wins)
	binary.LittleEndian.PutUint32(b[4:8], rec.Losses)
	binary.LittleEndian.PutUint32(b[8:12], rec.RP)
	b[12] = rec.Grade
	binary.LittleEndian.PutUint32(b[13:17], rec.PvPExp)
	binary.LittleEndian.PutUint32(b[17:21], rec.WinStreak)
	return b[:]
}

// EncodeAPCMatchingDataNoti encodes NOTI 1218 (0x142671250): u32 apcRP + u8 enabled.
func EncodeAPCMatchingDataNoti(apcRP uint32, enabled bool) []byte {
	var b [5]byte
	binary.LittleEndian.PutUint32(b[0:4], apcRP)
	if enabled {
		b[4] = 1
	}
	return b[:]
}

// EncodeMatchingCompleteNoti encodes NOTI 446 (0x143173490).
func EncodeMatchingCompleteNoti(matchType, subType byte) []byte {
	return []byte{matchType, subType}
}

// EncodeIntegrateMatchingStateNoti encodes NOTI 492 (0x1435adac0).
func EncodeIntegrateMatchingStateNoti(state byte) []byte {
	return []byte{state}
}

type PvPModeCount struct {
	ModeID uint32
	Count  uint32
}

// EncodeIntegrateMatchingUserCountNoti encodes NOTI 495 (0x141528fb0).
func EncodeIntegrateMatchingUserCountNoti(totalUsers uint32, modes []PvPModeCount) []byte {
	out := make([]byte, 5, 5+len(modes)*8)
	binary.LittleEndian.PutUint32(out[0:4], totalUsers)
	out[4] = byte(len(modes))
	for _, m := range modes {
		var row [8]byte
		binary.LittleEndian.PutUint32(row[0:4], m.ModeID)
		binary.LittleEndian.PutUint32(row[4:8], m.Count)
		out = append(out, row[:]...)
	}
	return out
}

type PvPChannelOccupancy struct {
	ChannelID uint32
	CurUsers  uint32
	MaxUsers  uint32
}

// EncodePvPChannelInfoAck encodes ACK 195 (0x1434b7850).
func EncodePvPChannelInfoAck(score uint32, channels []PvPChannelOccupancy) []byte {
	out := make([]byte, 6, 6+len(channels)*12)
	out[0] = 1
	binary.LittleEndian.PutUint32(out[1:5], score)
	out[5] = byte(len(channels))
	for _, ch := range channels {
		var row [12]byte
		binary.LittleEndian.PutUint32(row[0:4], ch.ChannelID)
		binary.LittleEndian.PutUint32(row[4:8], ch.CurUsers)
		binary.LittleEndian.PutUint32(row[8:12], ch.MaxUsers)
		out = append(out, row[:]...)
	}
	return out
}

// RequestIntegratedMatching is sent in CMD 512 (0x143173ad0).
type RequestIntegratedMatching struct {
	MatchType byte
	SubMode   uint16
	Flags     [5]byte
	Extra     uint32
}

func DecodeRequestIntegratedMatching(body []byte) (RequestIntegratedMatching, error) {
	var req RequestIntegratedMatching
	if len(body) < 3 {
		return req, errors.New("integrated matching request truncated")
	}
	req.MatchType = body[0]
	req.SubMode = binary.LittleEndian.Uint16(body[1:3])
	pos := 3
	for i := 0; i < len(req.Flags) && pos < len(body); i++ {
		req.Flags[i] = body[pos]
		pos++
	}
	if pos+4 <= len(body) {
		req.Extra = binary.LittleEndian.Uint32(body[pos : pos+4])
	}
	return req, nil
}

// EncodeRequestIntegratedMatchingAck encodes ACK 512 (0x143172060).
func EncodeRequestIntegratedMatchingAck(matchType byte, subMode uint16) []byte {
	if matchType == 0 && subMode == 0 {
		var b [12]byte
		b[0] = 1
		return b[:]
	}
	var b [4]byte
	b[0] = 1
	b[1] = matchType
	binary.LittleEndian.PutUint16(b[2:4], subMode)
	return b[:]
}

// APCPvPStartRequest is sent in CMD 1262 (0x142674f90).
type APCPvPStartRequest struct {
	AICharIndex uint32
	Job         uint32
	GrowType    byte
	BaseRP      uint32
}

func DecodeAPCPvPStartRequest(body []byte) (APCPvPStartRequest, error) {
	var req APCPvPStartRequest
	if len(body) < 13 {
		return req, errors.New("apc pvp start request truncated")
	}
	req.AICharIndex = binary.LittleEndian.Uint32(body[0:4])
	req.Job = binary.LittleEndian.Uint32(body[4:8])
	req.GrowType = body[8]
	req.BaseRP = binary.LittleEndian.Uint32(body[9:13])
	return req, nil
}

// APCPvPResultRequest is sent in CMD 1263 & CMD 1264 via 0x142676080.
type APCPvPResultRequest struct {
	ResultCode      byte // 0=player win, 1=player lose, 2=draw
	APCHPPercent    byte
	PlayerHPPercent byte
	BonusFlag       byte
	APCRP           uint32
}

func DecodeAPCPvPResultRequest(body []byte) (APCPvPResultRequest, error) {
	var req APCPvPResultRequest
	if len(body) < 8 {
		return req, errors.New("apc pvp result request truncated")
	}
	req.ResultCode = body[0]
	req.APCHPPercent = body[1]
	req.PlayerHPPercent = body[2]
	req.BonusFlag = body[3]
	req.APCRP = binary.LittleEndian.Uint32(body[4:8])
	return req, nil
}

// ArcadeRoundInfoRequest is sent in CMD 1279 (0x14267197d / 0x142675096).
type ArcadeRoundInfoRequest struct {
	WinFlag     byte
	AICharIndex uint32
	RoundNum    byte
	MaxRound    byte
	ElapsedSec  uint32
	CoinsUsed   byte
	HPFlag      byte
}

func DecodeArcadeRoundInfoRequest(body []byte) (ArcadeRoundInfoRequest, error) {
	var req ArcadeRoundInfoRequest
	if len(body) < 7 {
		return req, errors.New("arcade round info request truncated")
	}
	req.WinFlag = body[0]
	req.AICharIndex = binary.LittleEndian.Uint32(body[1:5])
	req.RoundNum = body[5]
	req.MaxRound = body[6]
	if len(body) >= 11 {
		req.ElapsedSec = binary.LittleEndian.Uint32(body[7:11])
	}
	if len(body) >= 12 {
		req.CoinsUsed = body[11]
	}
	if len(body) >= 13 {
		req.HPFlag = body[12]
	}
	return req, nil
}
