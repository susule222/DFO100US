package protocol

import (
	"encoding/binary"
	"errors"
)

// US100 v2.24.0.124 Arena / PvP / APC AI Duel CMD packet IDs verified from
// DFO_unpacked.exe enum table (0x140038900..0x140042480).
const (
	CmdMakePvPRoom                     uint16 = 50   // ENUM_CMDPACKET_MAKE_PVP_ROOM
	CmdEnterPvPRoom                    uint16 = 51   // ENUM_CMDPACKET_ENTER_PVP_ROOM
	CmdSetPvPSeatState                 uint16 = 52   // ENUM_CMDPACKET_SET_PVP_SEAT_STATE
	CmdSetPvPReadyState                uint16 = 53   // ENUM_CMDPACKET_SET_PVP_READY_STATE
	CmdSetPvPTeamMode                  uint16 = 54   // ENUM_CMDPACKET_SET_PVP_TEAM_MODE
	CmdDiePvPCharacter                 uint16 = 55   // ENUM_CMDPACKET_DIE_PVP_CHARACTER
	CmdPvPTimeOut                      uint16 = 56   // ENUM_CMDPACKET_PVP_TIME_OUT
	CmdEndPvPResult                    uint16 = 57   // ENUM_CMDPACKET_END_PVP_RESULT
	CmdResPvPRank                      uint16 = 58   // ENUM_CMDPACKET_RES_PVP_RANK
	CmdSetPvPMapIndex                  uint16 = 59   // ENUM_CMDPACKET_SET_PVP_MAP_INDEX
	CmdPvPHeartBeat                    uint16 = 110  // ENUM_CMDPACKET_PVP_HEART_BEAT
	CmdPvPRequestFight                 uint16 = 112  // ENUM_CMDPACKET_PVP_REQUEST_FIGHT
	CmdPvPChannelInfo                  uint16 = 195  // ENUM_CMDPACKET_PVP_CHANNEL_INFO
	CmdRequestMatch                    uint16 = 196  // ENUM_CMDPACKET_REQUEST_MATCH
	CmdCompleteLoadPvP                 uint16 = 298  // ENUM_CMDPACKET_COMPLETE_LOAD_PVP
	CmdConnectP2PPvP                   uint16 = 299  // ENUM_CMDPACKET_CONNECT_P2P_PVP
	CmdIntegrateMatchPvPScore          uint16 = 374  // ENUM_CMDPACKET_INTEGRATE_MATCH_PVP_SCORE (0x1432d6e42 / ACK 0x144e52810)
	CmdFairPvPScore                    uint16 = 375  // ENUM_CMDPACKET_FAIR_PVP_SCORE (ACK 0x144e52170)
	CmdExpandEquipSlotFlagUpdate       uint16 = 390  // ENUM_CMDPACKET_EXPAND_EQUIPSLOT_FLAG_UPDATE (ACK 0x14348bde0)
	CmdRequestIntegratedMatching       uint16 = 512  // ENUM_CMDPACKET_REQUEST_INTEGRATED_MATCHING
	CmdCancelIntegratedMatching        uint16 = 513  // ENUM_CMDPACKET_CANCEL_INTEGRATED_MATCHING
	CmdMatchingDungeonExit             uint16 = 514  // ENUM_CMDPACKET_MATCHING_DUNGEON_EXIT
	CmdColosseumPurchaseTicket         uint16 = 518  // ENUM_CMDPACKET_REQUEST_COLOSSEUM_PURCHASE_TICKET
	CmdColosseumUpdateReward           uint16 = 519  // ENUM_CMDPACKET_REQUEST_UPDATE_COLOSSEUM_REWARD
	CmdIntegrateMatchingDirectComplete uint16 = 562  // ENUM_CMDPACKET_INTEGRATE_MATCHING_DIRECT_COMPLETE
	CmdIntegrateMatchingModeChange     uint16 = 563  // ENUM_CMDPACKET_INTEGRATED_MATCHING_MODE_CHANGE
	CmdIntegrateMatchingUserCnt        uint16 = 564  // ENUM_CMDPACKET_INTEGRATE_MATCHING_USER_COUNT
	CmdPvPDailyWinCount                uint16 = 616  // ENUM_CMDPACKET_PVP_DAILY_WIN_COUNT (ACK 0x14348dfd0)
	CmdPvPRoomForSimulation            uint16 = 635  // ENUM_CMDPACKET_PVP_ROOM_FOR_SIMULATION
	CmdPvPSeasonReward                 uint16 = 667  // ENUM_CMDPACKET_PVP_SEASON_REWARD
	CmdCheckPvPPrivateChar             uint16 = 864  // ENUM_CMDPACKET_CHECK_PVP_PRIVATE_CHARACTER
	CmdPvPMissionArcadeMode            uint16 = 873  // ENUM_CMDPACKET_PVP_MISSION_ARCADE_MODE
	CmdSetPvPUserState                 uint16 = 875  // ENUM_CMDPACKET_SET_PVP_USER_STATE
	CmdArcadePvPDataCopy               uint16 = 1260 // ENUM_CMDPACKET_ARCADE_PVP_DATA_COPY
	CmdPvPSkillTutorialComplete        uint16 = 1261 // 0x4ed (DFO.exe 0x14265b272, ackless)
	CmdAPCPvPStart                     uint16 = 1262 // ENUM_CMDPACKET_APC_PVP_START
	CmdAPCPvPDie                       uint16 = 1263 // ENUM_CMDPACKET_APC_PVP_DIE
	CmdAPCPvPTimeOut                   uint16 = 1264 // ENUM_CMDPACKET_APC_PVP_TIME_OUT
	CmdUsagePvPFatigue                 uint16 = 1265 // ENUM_CMDPACKET_USAGE_PVP_FATIGUE
	CmdPvPFatigueReward                uint16 = 1266 // ENUM_CMDPACKET_PVP_FATIGUE_REWARD
	CmdChangePvPPrivateToNormal        uint16 = 1267 // ENUM_CMDPACKET_CHANGE_PVP_PRIVATE_TO_NOMAL
	CmdArcadeModePvPRoundInfo          uint16 = 1279 // ENUM_CMDPACKET_ARCADEMODE_PVP_ROUND_INFO
	CmdPvPMissionUserData              uint16 = 1746 // ENUM_CMDPACKET_PVP_MISSION_USER_DATA (0x1433e12dc, ackless)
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
	NotiPvPMissionList             uint16 = 323  // ENUM_NOTIPACKET_PVP_MISSION_LIST (0x1433e0e60)
	NotiMatchingComplete           uint16 = 446  // ENUM_NOTIPACKET_MATCHING_COMPLETE
	NotiIntegrateMatchingUIDList   uint16 = 490  // ENUM_NOTIPACKET_INTEGRATE_MATCHING_PLAYER_UID_LIST
	NotiIntegrateMatchingComplete  uint16 = 491  // ENUM_NOTIPACKET_INTEGRATE_MATCHING_COMPLETE
	NotiIntegrateMatchingState     uint16 = 492  // ENUM_NOTIPACKET_INTEGRATE_MATCHING_STATE
	NotiIntegrateMatchingUserCount uint16 = 495  // ENUM_NOTIPACKET_INTEGRATE_MATCHING_USER_COUNT
	NotiUpdatePvPMission           uint16 = 565  // ENUM_NOTIPACKET_UPDATE_PVP_MISSION (0x1433e0fd0)
	NotiUpdateNewDailyPvPMission   uint16 = 566  // ENUM_NOTIPACKET_UPDATE_NEW_DAILY_PVP_MISSION (0x1433e0be0)
	NotiPvPColosseumContext        uint16 = 596  // ENUM_NOTIPACKET_PVP_COLOSSEUM_CONTEXT
	NotiPvPColosseumReward         uint16 = 597  // ENUM_NOTIPACKET_PVP_COLOSSEUM_REWARD
	NotiAPCMatchingData            uint16 = 1218 // ENUM_NOTIPACKET_APC_MATCHING_DATA
	NotiPvPSkillToggle             uint16 = 1221 // 0x142659150: u8 disabled (0=separate PvP skills active)
	NotiPvPSkillBinary             uint16 = 1222 // 0x142658fe0: binary PvP skill trees
	NotiPvPSkillProto              uint16 = 1223 // 0x142659180: u32 len + PB_ENUM_NOTIPACKET_SKILLINFO
	NotiPvPSkillCommands           uint16 = 1224 // 0x142658d40: PvP Dark Knight combo info (same wire format as NOTI 433)
)

// Verified CMD 1263/1264 result codes from DFO_unpacked.exe (0x142676080):
// 0x142676223..0x14267623e emits 1 on player win and 2 on player loss or draw (0 is never emitted).
const (
	APCPvPResultWin        byte = 1
	APCPvPResultLossOrDraw byte = 2
)

// PvP game modes recognized by NOTI 41 / CNPVPArcadeSystem (0x143506c90).
// PvPModePractice is 6 (NOT 1, which is Team Match), verified at CPvPRoomWindow::Show
// (0x1437d4bf6, 0x1437d4e16, 0x1437d4e7c), PvPMap (0x142cc101d), CNRoom (0x143feb1c4),
// and PvPStage exit (0x144e541d7).
const (
	PvPModeFree      byte = 0
	PvPModePractice  byte = 6
	PvPModeHiddenAPC byte = 9
	PvPModeArcadeAI  byte = 10
)

// PvP room states verified from NOTI 42 handler (0x143506cf0) and NOTI 41 (0x143506a52).
const (
	PvPRoomStateClosed  byte = 0 // NOTI 42 deletes room (RemoveRoom, 0x143506f1d)
	PvPRoomStateWaiting byte = 1 // NOTI 41/42 waiting/idle; triggers PvPStage->ChangeState(1) after CMD 57 (0x14350700c)
	PvPRoomStatePlaying byte = 2 // NOTI 41/42 match in progress
)

// PvPEmptySeatActorID is the sentinel ActorID for empty/closed PvP room seats.
// Verified in CNPVPRoomInfo::ctor (0x143fea3e9), CNPVPRoom::SetSeat (0x143fec214: cmp r8d, 0xffff),
// and CNPVPRoom::GetPlayerCount (0x143feb040).
const PvPEmptySeatActorID uint16 = 0xffff

// DefaultPvPMapIndex is the 0-based PvP map list index (0 = Random / first entry
// in the client's 8-map vector at 0x142cc5f20 / 0x149480cc0). Sending a PVF map
// ID like 50000 triggers an out-of-bounds vector abort at DFO.exe+0x2CC53F1 -> 0x3919AA0.
const (
	DefaultPvPMapIndex         uint16 = 0
	PracticeDefaultPvPMapIndex uint16 = 3 // 0x1437d4e28 / 0x142cc1032 default map for GameMode==6
	MaxPvPMapIndex             uint16 = 8
)

// SanitizePvPMapIndex clamps any out-of-range PvP map index to DefaultPvPMapIndex (0)
// so NOTI 41 / NOTI 42 never exceed the client's PvP map list bounds.
func SanitizePvPMapIndex(idx uint16) uint16 {
	if idx >= MaxPvPMapIndex {
		return DefaultPvPMapIndex
	}
	return idx
}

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
	if len(body) < 1 {
		return req, errors.New("make pvp room request truncated")
	}
	req.Flag0 = body[0]
	pos := 1
	// 0x144af5d48: when Flag0 != 0 (useDefaultName), client omits u32 nameLen + name completely.
	if req.Flag0 == 0 {
		if pos+4 > len(body) {
			return req, errors.New("make pvp room name length truncated")
		}
		nameLen := int(binary.LittleEndian.Uint32(body[pos : pos+4]))
		pos += 4
		if nameLen < 0 || pos+nameLen > len(body) {
			return req, errors.New("make pvp room name length out of range")
		}
		if nameLen > 0 {
			req.Name = string(body[pos : pos+nameLen])
			pos += nameLen
		}
	}
	if pos+2 <= len(body) {
		req.MapIndex = binary.LittleEndian.Uint16(body[pos : pos+2])
		pos += 2
	}
	if pos < len(body) {
		req.Flag1 = body[pos]
		pos++
	}
	// 0x144af5dae..0x144af5dc8: when Flag1 != 0 (hasPassword), skip u32 pwLen + password bytes.
	if req.Flag1 != 0 {
		if pos+4 > len(body) {
			return req, errors.New("make pvp room password length truncated")
		}
		pwLen := int(binary.LittleEndian.Uint32(body[pos : pos+4]))
		pos += 4
		if pwLen < 0 || pos+pwLen > len(body) {
			return req, errors.New("make pvp room password length out of range")
		}
		pos += pwLen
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
	State             byte   // 0/1=waiting (encoded as PvPRoomStateWaiting), 2=playing
	HostSeat          byte   // 0-based leader seat index ([room+0x90], 0x143506aea)
	MapIndex          uint16
	GameMode          byte // 9=Hidden APC 1v1, 10=Arcade AI Ladder, 1=Practice, 0=Free
	Seats             [8]PvPSeat
	ExtraFlag         byte
	ArcadeStageOrDiff uint32
}

// EncodePvPRoomInfoNoti encodes NOTI 41 matching 0x143506a00..0x143506ca5.
// Bytes after name: u8 roomState ([roomInfo+0x58]), u8 hostSeat ([room+0x90]).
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
		state := r.State
		if state == PvPRoomStateClosed {
			state = PvPRoomStateWaiting
		}
		out = append(out, state, r.HostSeat)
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
// state: PvPRoomStateClosed (0=delete), PvPRoomStateWaiting (1=waiting/exit-result), PvPRoomStatePlaying (2=playing).
// hostSeat: 0-based room leader seat index ([room+0x90]).
func EncodePvPRoomStateNoti(roomID uint16, state, hostSeat byte, mapIndex uint16, gameMode byte, extra uint32) []byte {
	var b [11]byte
	binary.LittleEndian.PutUint16(b[0:2], roomID)
	b[2] = state
	b[3] = hostSeat
	binary.LittleEndian.PutUint16(b[4:6], mapIndex)
	b[6] = gameMode
	binary.LittleEndian.PutUint32(b[7:11], extra)
	return b[:]
}

// EncodeStartPvPNoti encodes NOTI 45 (0x14350f330..0x14350f583):
//
//	b[0] = chosen map slot index ([roomInfo+0x90])
//	b[1] = gameMode (room->vtable[0x20])
func EncodeStartPvPNoti(chosenMapSlot, gameMode byte) []byte {
	return []byte{chosenMapSlot, gameMode}
}

// EncodeEnterPvPRoomAck encodes ACK 51 (0x1434a8a5e..0x1434a8aa8):
//
//	u8 1 + 8 * {u8 ready, u8 team} = 17 bytes.
func EncodeEnterPvPRoomAck(seats [8][2]byte) []byte {
	var b [17]byte
	b[0] = 1
	for i := 0; i < 8; i++ {
		b[1+i*2] = seats[i][0]
		b[2+i*2] = seats[i][1]
	}
	return b[:]
}

type PvPSeatUpdate struct {
	SeatIdx byte
	State   byte
	ActorID uint16
}

// EncodePvPSeatStateNoti encodes NOTI 43 (0x143507090):
//
//	u16 roomID + u8 gameMode (room->vtable[0x20], 0x1435075bf) + u8 count + count * {u8 seatIdx, u8 state, u16 actorID}.
func EncodePvPSeatStateNoti(roomID uint16, gameMode byte, seats []PvPSeatUpdate) []byte {
	out := make([]byte, 4, 4+len(seats)*4)
	binary.LittleEndian.PutUint16(out[0:2], roomID)
	out[2] = gameMode
	out[3] = byte(len(seats))
	for _, s := range seats {
		var row [4]byte
		row[0] = s.SeatIdx
		row[1] = s.State
		binary.LittleEndian.PutUint16(row[2:4], s.ActorID)
		out = append(out, row[:]...)
	}
	return out
}

// EncodePvPReadyStateNoti encodes NOTI 44 (0x143506150): u8 seatIdx + u8 ready.
func EncodePvPReadyStateNoti(seatIdx, ready byte) []byte {
	return []byte{seatIdx, ready}
}

// EncodeCompleteLoadPvPNoti encodes NOTI 281 (0x1434f1d30): u16 actorID.
func EncodeCompleteLoadPvPNoti(actorID uint16) []byte {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[0:2], actorID)
	return b[:]
}

// EncodeConnectP2PPvPNoti encodes NOTI 282 (0x1434f2190): empty body.
func EncodeConnectP2PPvPNoti() []byte {
	return nil
}

// EncodePvPColosseumContextNoti encodes NOTI 596 (0x1435059f0): 10 bytes.
func EncodePvPColosseumContextNoti(actorID uint16, f0, f1, f2, f3 byte, f4 uint32) []byte {
	var b [10]byte
	binary.LittleEndian.PutUint16(b[0:2], actorID)
	b[2] = f0
	b[3] = f1
	b[4] = f2
	b[5] = f3
	binary.LittleEndian.PutUint32(b[6:10], f4)
	return b[:]
}

// EncodePvPColosseumRewardNoti encodes NOTI 597 (0x143505ae0): u32 count + count*12B.
func EncodePvPColosseumRewardNoti(rows [][3]uint32) []byte {
	out := make([]byte, 4, 4+len(rows)*12)
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(rows)))
	for _, r := range rows {
		var row [12]byte
		binary.LittleEndian.PutUint32(row[0:4], r[0])
		binary.LittleEndian.PutUint32(row[4:8], r[1])
		binary.LittleEndian.PutUint32(row[8:12], r[2])
		out = append(out, row[:]...)
	}
	return out
}

// DecodeIntegrateMatchPvPScoreRequest decodes CMD 374 (0x1432d6e32): u16 targetActor.
func DecodeIntegrateMatchPvPScoreRequest(body []byte) (uint16, error) {
	if len(body) < 2 {
		return 0, errors.New("integrate match pvp score request truncated")
	}
	return binary.LittleEndian.Uint16(body[0:2]), nil
}

// EncodeIntegrateMatchPvPScoreAck encodes ACK 374 (0x144e52810..0x144e52a3e):
//
//	u8 1 + 68 bytes = 69 bytes total.
func EncodeIntegrateMatchPvPScoreAck(targetActor uint16, rec PvPRecord) []byte {
	var b [69]byte
	b[0] = 1
	binary.LittleEndian.PutUint16(b[1:3], targetActor)
	// Mode 1v1 W/L/D at payload +2/+6/+10 (b[3:15])
	binary.LittleEndian.PutUint32(b[3:7], rec.Wins)
	binary.LittleEndian.PutUint32(b[7:11], rec.Losses)
	// Overall RP/W/L/WinStreak/PvPExp at payload +50/+54/+58/+62/+64 (b[51:69])
	binary.LittleEndian.PutUint32(b[51:55], rec.RP)
	binary.LittleEndian.PutUint32(b[55:59], rec.Wins)
	binary.LittleEndian.PutUint32(b[59:63], rec.Losses)
	binary.LittleEndian.PutUint16(b[63:65], uint16(min(rec.WinStreak, 0xffff)))
	binary.LittleEndian.PutUint32(b[65:69], rec.PvPExp)
	return b[:]
}

// EncodePvPSkillToggleNoti encodes NOTI 1221 (0x142659150): 0 = separate PvP skills enabled.
func EncodePvPSkillToggleNoti(disabled byte) []byte {
	return []byte{disabled}
}

// EncodePvPSkillBinaryNoti encodes NOTI 1222 (0x142658fe0):
// initializes PvPSkillMgr (allocating pvp_sm before NOTI 1223 runs), populates
// both binary PvP skill trees, and sets PvP SP/TP counters (+0x20..+0x2c) and
// active tree = 0 (+0x1c).
// Wire format verified from DFO.exe (0x142658fe0..0x142659143):
//
//	for tree = 0..1: u8 count, then count * (u8 slot, u16 LE skill_id, u8 level)
//	followed by: u16 LE sp0, u16 LE sp1, u16 LE tp0, u16 LE tp1
func EncodePvPSkillBinaryNoti(trees [2]SkillTree) []byte {
	var out []byte
	for i := 0; i < 2; i++ {
		entries := make([]LearnedSkill, 0, len(trees[i].Skills))
		for _, s := range trees[i].Skills {
			if s.ID == 0 || s.Slot > 254 {
				continue
			}
			entries = append(entries, s)
			if len(entries) == 255 {
				break
			}
		}
		out = append(out, byte(len(entries)))
		for _, s := range entries {
			out = append(out, byte(s.Slot))
			out = binary.LittleEndian.AppendUint16(out, s.ID)
			out = append(out, s.Level)
		}
	}
	out = binary.LittleEndian.AppendUint16(out, trees[0].SP)
	out = binary.LittleEndian.AppendUint16(out, trees[1].SP)
	out = binary.LittleEndian.AppendUint16(out, trees[0].TP)
	out = binary.LittleEndian.AppendUint16(out, trees[1].TP)
	return out
}

// EncodePvPSkillProtoNoti encodes NOTI 1223 (0x142659180): u32 len || PB_ENUM_NOTIPACKET_SKILLINFO.
// Note: skillInfoPB must be raw protobuf bytes WITHOUT a length prefix.
// SkillInfoTrees already returns length-prefixed bytes and must not be passed here.
func EncodePvPSkillProtoNoti(skillInfoPB []byte) []byte {
	out := make([]byte, 4+len(skillInfoPB))
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(skillInfoPB)))
	copy(out[4:], skillInfoPB)
	return out
}

// EncodeDiePvPCharacterNoti encodes NOTI 46 (0x1434f26e0).
func EncodeDiePvPCharacterNoti(seatIndex, killerSeat byte) []byte {
	return []byte{seatIndex, killerSeat}
}

type PvPEndPlayerResult struct {
	ActorID    uint16
	CharID     uint32
	Team       byte
	Grade      byte
	RPDelta    uint32
	NewRP      uint32
	ExpGain    uint32
	Wins       uint32
	Losses     uint32
	Kills      uint32
	Deaths     uint32
	GoldReward uint32
}

// EncodeEndPvPNoti encodes NOTI 47 normal branch (0x1434f3760..0x1434f3fd6):
//
//	11B header + N*31B player rows + 15B mandatory trailer (extraCount=0).
//
// Header byte 5 and row byte 6 carry PvP Grade (0..22), written into [userInfo+0x314].
// row[2:6] is read at 0x1434f39cf -> 0x144b7af10 (normal/1v1/HiddenAPC/Arcade) and drawn
// in the Kills column (0x144b817e6 -> DrawNumber 0x144fbeb10, max 1 digit = 9).
// row[19:23] and row[23:27] carry match Kills/Deaths for GameMode 4/5 (0x1434f3a4d -> 0x144b7ae20).
func EncodeEndPvPNoti(winSeat byte, winScore uint32, localGrade byte, localPvPExp uint32, players []PvPEndPlayerResult) []byte {
	out := make([]byte, 11, 11+len(players)*31+15)
	out[0] = winSeat
	binary.LittleEndian.PutUint32(out[1:5], winScore)
	out[5] = localGrade
	binary.LittleEndian.PutUint32(out[6:10], localPvPExp)
	out[10] = byte(len(players))
	for _, p := range players {
		var row [31]byte
		binary.LittleEndian.PutUint16(row[0:2], p.ActorID)
		binary.LittleEndian.PutUint32(row[2:6], p.Kills)
		row[6] = p.Grade
		// row[7:19] read & unused in normal branch (0x1434f39e9..0x1434f39fb)
		binary.LittleEndian.PutUint32(row[19:23], p.Kills)
		binary.LittleEndian.PutUint32(row[23:27], p.Deaths)
		binary.LittleEndian.PutUint32(row[27:31], p.NewRP)
		out = append(out, row[:]...)
	}
	// Mandatory 15-byte trailer (0x1434f3c3f..0x1434f3f6d):
	// u16(0), u16(0xffff no MVP notice), u32(0), u8(0), u8(0xff), u32(0), u8(0 extraCount).
	var trailer [15]byte
	binary.LittleEndian.PutUint16(trailer[2:4], 0xffff)
	trailer[9] = 0xff
	out = append(out, trailer[:]...)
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
	PlayCount uint32
}

const (
	DefaultPvPRP   uint32 = 800
	PvPWarmUpGames uint32 = 10 // etc/MatchingMode.etc [warm up games]
)

// PvPRankedPlayCount returns the season ranked play count sent to [userInfo+0x32c].
// Ensures at least PvPWarmUpGames (10) so Season 8 RP rank badges/names/glows and
// relay matching are unlocked immediately and never revert to "入门" (unranked).
func PvPRankedPlayCount(wins, losses uint32) uint32 {
	total := wins + losses
	if total < PvPWarmUpGames {
		return PvPWarmUpGames
	}
	return total
}

// PvPGradeFromExp maps cumulative PvP EXP to its 0-based grade (0..22) per
// etc/newfairpvp/newfairpvpgrade.etc [CharacterExpertGrade].
var pvpExpertGradeThresholds = [23]uint32{
	0, 5000, 15000, 30000, 50000, 80000, 125000, 185000, 275000, 395000,
	545000, 725000, 935000, 1175000, 1445000, 1745000, 2075000, 2435000,
	2825000, 3245000, 4095000, 5095000, 6345000,
}

func PvPGradeFromExp(pvpExp uint32) byte {
	var grade byte
	for i := 1; i < len(pvpExpertGradeThresholds); i++ {
		if pvpExp >= pvpExpertGradeThresholds[i] {
			grade = byte(i)
		} else {
			break
		}
	}
	return grade
}

// EncodePvPRecordNoti encodes NOTI 48 (0x1435061d0..0x143506611):
//
//	b[0:4]   u32 Wins
//	b[4:8]   u32 Losses
//	b[8:12]  u32 PvPExp    -> actor->vtable[0x1b68] (SetPvPExp, 0x143d524d0)
//	b[12]    u8  Grade     -> [userInfo+0x314] (0..22)
//	b[13:17] u32 RP        -> [userInfo+0x324] (town) / vtable[0x1b88] (arena)
//	b[17:21] u32 PlayCount -> [userInfo+0x32c] (compared against [warm up games]=10)
func EncodePvPRecordNoti(rec PvPRecord) []byte {
	var b [21]byte
	playCount := rec.PlayCount
	if playCount == 0 {
		playCount = PvPRankedPlayCount(rec.Wins, rec.Losses)
	}
	binary.LittleEndian.PutUint32(b[0:4], rec.Wins)
	binary.LittleEndian.PutUint32(b[4:8], rec.Losses)
	binary.LittleEndian.PutUint32(b[8:12], rec.PvPExp)
	b[12] = rec.Grade
	binary.LittleEndian.PutUint32(b[13:17], rec.RP)
	binary.LittleEndian.PutUint32(b[17:21], playCount)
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

// ArcadeRoundInfoRequest is sent in CMD 1279 (0x14267196d / 0x142675050).
type ArcadeRoundInfoRequest struct {
	EventType   byte // body[0]: 1=round end, 0=round start/abort
	AICharIndex uint32
	MaxRound    byte // body[5]
	RoundNum    byte // body[6] (1-based)
	ElapsedSec  uint32
	CoinsUsed   byte
	WinFlag     byte // body[12]: 1=win, 0=loss
}

func DecodeArcadeRoundInfoRequest(body []byte) (ArcadeRoundInfoRequest, error) {
	var req ArcadeRoundInfoRequest
	if len(body) < 7 {
		return req, errors.New("arcade round info request truncated")
	}
	req.EventType = body[0]
	req.AICharIndex = binary.LittleEndian.Uint32(body[1:5])
	req.MaxRound = body[5]
	req.RoundNum = body[6]
	if len(body) >= 11 {
		req.ElapsedSec = binary.LittleEndian.Uint32(body[7:11])
	}
	if len(body) >= 12 {
		req.CoinsUsed = body[11]
	}
	if len(body) >= 13 {
		req.WinFlag = body[12]
	}
	return req, nil
}

// EncodeRequestMatchAck encodes ACK 196 (0x1434bd720): u8 ok + u8 status + u32 roomID = 6 bytes.
func EncodeRequestMatchAck(status byte, roomID uint32) []byte {
	var b [6]byte
	b[0] = 1
	b[1] = status
	binary.LittleEndian.PutUint32(b[2:6], roomID)
	return b[:]
}

// EncodeFairPvPScoreAck encodes ACK 375 (0x144e52170..0x144e52590): 71 bytes with b[4]=1 (hasExtended).
func EncodeFairPvPScoreAck(actorID uint16, rec PvPRecord) []byte {
	var b [71]byte
	playCount := rec.PlayCount
	if playCount == 0 {
		playCount = PvPRankedPlayCount(rec.Wins, rec.Losses)
	}
	b[0] = 1
	binary.LittleEndian.PutUint16(b[1:3], actorID)
	b[3] = 0
	b[4] = 1
	b[5] = 0
	b[6] = 0
	binary.LittleEndian.PutUint32(b[7:11], rec.Wins)
	binary.LittleEndian.PutUint32(b[11:15], rec.Losses)
	b[15] = rec.Grade
	b[16] = 0
	b[17] = 0
	binary.LittleEndian.PutUint32(b[18:22], rec.RP)
	binary.LittleEndian.PutUint32(b[22:26], rec.PvPExp)
	binary.LittleEndian.PutUint32(b[26:30], playCount)
	binary.LittleEndian.PutUint32(b[30:34], rec.WinStreak)
	// b[34:62]: 7 zero u32 extended counters
	b[62] = 0 // job-record count
	binary.LittleEndian.PutUint32(b[63:67], rec.RP)
	binary.LittleEndian.PutUint32(b[67:71], playCount)
	return b[:]
}

// EncodeExpandEquipSlotFlagAck encodes ACK 390 (0x14348bde0): u8 ok + u8 flag = 2 bytes.
func EncodeExpandEquipSlotFlagAck(flag byte) []byte {
	return []byte{1, flag}
}

// EncodePvPDailyWinCountAck encodes ACK 616 (0x14348dfd0): u8 ok + u32 dailyWins = 5 bytes.
func EncodePvPDailyWinCountAck(dailyWins uint32) []byte {
	var b [5]byte
	b[0] = 1
	binary.LittleEndian.PutUint32(b[1:5], dailyWins)
	return b[:]
}

// EncodeChangePvPPrivateToNormalAck encodes ACK 1267 (0x143488aa0): u8 ok + u8 count = 2 bytes.
func EncodeChangePvPPrivateToNormalAck(count byte) []byte {
	return []byte{1, count}
}

// PvP mission grades and CMD 1746 stat types verified from DFO_unpacked.exe
// (0x14591fa44..0x14591fd48, 0x145920cb8..0x145920f48, 0x1433e0e60, 0x1433e0fd0).
const (
	PvPMissionGradeRepeatable byte = 1
	PvPMissionGradeDaily      byte = 2
	PvPMissionGradeWeekly     byte = 6
	PvPMissionGradeSeason     byte = 7

	PvPMissionStatAttackDamageSum  uint16 = 0x20
	PvPMissionStatGetHasteSum      uint16 = 0x23
	PvPMissionStatKillByNoneAttack uint16 = 0x24
)

// PvPMissionEntry represents one entry in NOTI 323 / NOTI 565 / NOTI 566.
// ClearCount is ONLY encoded when Repeatable is true ([missionDef + 0xc] == 1).
type PvPMissionEntry struct {
	MissionID  uint16
	CurCount   uint32
	MaxCount   uint32
	Repeatable bool
	ClearCount uint32
}

// EncodePvPMissionListNoti encodes NOTI 323 (0x1433e0e60) and NOTI 565 (0x1433e0fd0).
func EncodePvPMissionListNoti(entries []PvPMissionEntry) []byte {
	n := len(entries)
	if n > 255 {
		n = 255
	}
	out := make([]byte, 1, 1+n*14)
	out[0] = byte(n)
	for i := 0; i < n; i++ {
		e := entries[i]
		var buf [14]byte
		binary.LittleEndian.PutUint16(buf[0:2], e.MissionID)
		binary.LittleEndian.PutUint32(buf[2:6], e.CurCount)
		binary.LittleEndian.PutUint32(buf[6:10], e.MaxCount)
		if e.Repeatable {
			binary.LittleEndian.PutUint32(buf[10:14], e.ClearCount)
			out = append(out, buf[:14]...)
		} else {
			out = append(out, buf[:10]...)
		}
	}
	return out
}

// EncodeUpdateNewDailyPvPMissionNoti encodes NOTI 566 (0x1433e0be0): u8 grade + NOTI 323 body.
func EncodeUpdateNewDailyPvPMissionNoti(grade byte, entries []PvPMissionEntry) []byte {
	list := EncodePvPMissionListNoti(entries)
	out := make([]byte, 1+len(list))
	out[0] = grade
	copy(out[1:], list)
	return out
}

// PvPMissionUserStat represents one (u16 statType, u32 value) pair from CMD 1746.
type PvPMissionUserStat struct {
	StatType uint16
	Value    uint32
}

// DecodePvPMissionUserDataRequest decodes CMD 1746 (0x1433e12dc).
func DecodePvPMissionUserDataRequest(body []byte) ([]PvPMissionUserStat, error) {
	if len(body) < 1 {
		return nil, errors.New("pvp mission user data truncated")
	}
	count := int(body[0])
	if 1+count*6 > len(body) {
		return nil, errors.New("pvp mission user data entries truncated")
	}
	out := make([]PvPMissionUserStat, count)
	pos := 1
	for i := 0; i < count; i++ {
		out[i] = PvPMissionUserStat{
			StatType: binary.LittleEndian.Uint16(body[pos : pos+2]),
			Value:    binary.LittleEndian.Uint32(body[pos+2 : pos+6]),
		}
		pos += 6
	}
	return out, nil
}
