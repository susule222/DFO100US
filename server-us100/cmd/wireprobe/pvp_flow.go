package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	pvpRecordsTable         = "pvp_records"
	defaultArenaRP   uint32 = 800
	minArenaRP       uint32 = 500
	maxArenaRP       uint32 = 2500
	arenaWinGold     uint32 = 50000
	arenaLossGold    uint32 = 15000
	arenaWinRPDelta         = 25
	arenaLossRPDelta        = -12
	arenaDrawRPDelta        = 5
)

type arenaRecordData struct {
	RP              uint32 `json:"rp"`
	Wins            uint32 `json:"wins"`
	Losses          uint32 `json:"losses"`
	WinStreak       uint32 `json:"win_streak"`
	PvPExp          uint32 `json:"pvp_exp"`
	Grade           byte   `json:"grade"`
	ArcadeBestRound byte   `json:"arcade_best_round"`
}

type arenaActiveRoom struct {
	RoomID           uint16
	Name             string
	MapIndex         uint16
	GameMode         byte
	MaxUsers         byte
	State            byte
	ArcadeDifficulty byte
	StartedAt        time.Time
	CurrentAPCIndex  uint32
	CurrentAPCJob    uint32
	CurrentAPCGrow   byte
	CurrentAPCRP     uint32
}

type arenaSessionState struct {
	Record   arenaRecordData
	Loaded   bool
	Queued   bool
	MatchTyp byte
	SubMode  uint16
	Room     *arenaActiveRoom
}

func (w *worldSession) arenaState() *arenaSessionState {
	if w.arena == nil {
		w.arena = &arenaSessionState{}
	}
	return w.arena
}

func computePvPGrade(rp uint32, wins uint32) byte {
	switch {
	case rp >= 1800:
		return 15
	case rp >= 1600:
		return 12
	case rp >= 1400:
		return 10
	case rp >= 1200:
		return 8
	case rp >= 1050:
		return 6
	case rp >= 950:
		return 4
	case rp >= 875:
		return 3
	case rp >= 825 || wins >= 2:
		return 2
	default:
		return 1
	}
}

func (w *worldSession) loadArenaRecord() arenaRecordData {
	st := w.arenaState()
	if st.Loaded {
		return st.Record
	}
	rec := arenaRecordData{RP: defaultArenaRP, Grade: 1}
	if w != nil && w.characters != nil && w.characters.Store != nil && w.role.ID != 0 {
		var saved arenaRecordData
		if ok, err := w.characters.Store.Database().Get(pvpRecordsTable, characterOptionKey(w.account, w.role.ID), &saved); err == nil && ok {
			if saved.RP == 0 {
				saved.RP = defaultArenaRP
			}
			if saved.Grade == 0 {
				saved.Grade = computePvPGrade(saved.RP, saved.Wins)
			}
			rec = saved
		}
	}
	st.Record = rec
	st.Loaded = true
	return rec
}

func (w *worldSession) saveArenaRecord(rec arenaRecordData) {
	st := w.arenaState()
	st.Record = rec
	st.Loaded = true
	if w != nil && w.characters != nil && w.characters.Store != nil && w.role.ID != 0 {
		_ = w.characters.Store.Database().Put(pvpRecordsTable, characterOptionKey(w.account, w.role.ID), rec)
	}
}

func (r arenaRecordData) toWire() protocol.PvPRecord {
	return protocol.PvPRecord{
		Wins:      r.Wins,
		Losses:    r.Losses,
		RP:        r.RP,
		Grade:     r.Grade,
		PvPExp:    r.PvPExp,
		WinStreak: r.WinStreak,
	}
}

var swindlerPVFCache struct {
	mu            sync.Mutex
	markerPath    string
	markerModUnix int64
	scriptPath    string
	scriptSize    int64
	scriptModUnix int64
	matched       bool
}

// isSwindlerAPCPVFInstalled checks whether etc/pvphiddenapcmatching/swindlerapcinfo.etc
// [Name List] has been populated in the live client Script.pvf. If not, NOTI 1218
// MUST report enabled=0 so DFO.exe never crashes on an empty [Name List] (0x142675699).
func isSwindlerAPCPVFInstalled() bool {
	switch strings.TrimSpace(os.Getenv("DFO_ARENA_SWINDLER_ENABLED")) {
	case "1":
		return true
	case "0":
		return false
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "..", "..", "runtime", "arena-swindler-pvf", "installed.json"))
	}
	candidates = append(candidates,
		filepath.Join("..", "runtime", "arena-swindler-pvf", "installed.json"),
		filepath.Join("runtime", "arena-swindler-pvf", "installed.json"),
		filepath.Join("..", "..", "runtime", "arena-swindler-pvf", "installed.json"),
	)
	var markerPath string
	var markerInfo os.FileInfo
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			markerPath = cand
			markerInfo = info
			break
		}
	}
	if markerPath == "" || markerInfo == nil {
		return false
	}
	raw, err := os.ReadFile(markerPath)
	if err != nil {
		return false
	}
	var marker struct {
		Installed    bool   `json:"installed"`
		ScriptPVFSHA string `json:"script_pvf_sha256"`
		ScriptPVF    string `json:"script_pvf"`
	}
	if err := json.Unmarshal(raw, &marker); err != nil || !marker.Installed || marker.ScriptPVFSHA == "" || marker.ScriptPVF == "" {
		return false
	}
	scriptInfo, err := os.Stat(marker.ScriptPVF)
	if err != nil || scriptInfo.IsDir() {
		return false
	}
	markerMod := markerInfo.ModTime().UnixNano()
	scriptMod := scriptInfo.ModTime().UnixNano()
	scriptSize := scriptInfo.Size()

	swindlerPVFCache.mu.Lock()
	if swindlerPVFCache.markerPath == markerPath &&
		swindlerPVFCache.markerModUnix == markerMod &&
		swindlerPVFCache.scriptPath == marker.ScriptPVF &&
		swindlerPVFCache.scriptSize == scriptSize &&
		swindlerPVFCache.scriptModUnix == scriptMod {
		matched := swindlerPVFCache.matched
		swindlerPVFCache.mu.Unlock()
		return matched
	}
	swindlerPVFCache.mu.Unlock()

	f, err := os.Open(marker.ScriptPVF)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	matched := strings.EqualFold(hex.EncodeToString(h.Sum(nil)), marker.ScriptPVFSHA)

	swindlerPVFCache.mu.Lock()
	swindlerPVFCache.markerPath = markerPath
	swindlerPVFCache.markerModUnix = markerMod
	swindlerPVFCache.scriptPath = marker.ScriptPVF
	swindlerPVFCache.scriptSize = scriptSize
	swindlerPVFCache.scriptModUnix = scriptMod
	swindlerPVFCache.matched = matched
	swindlerPVFCache.mu.Unlock()

	return matched
}

func arenaMatchingCounts() (uint32, []protocol.PvPModeCount) {
	modes := []protocol.PvPModeCount{
		{ModeID: 1, Count: 18},  // 1v1 Ranked (AI + Player)
		{ModeID: 2, Count: 8},   // Team
		{ModeID: 3, Count: 6},   // Relay
		{ModeID: 10, Count: 24}, // Arcade AI Ladder
	}
	var total uint32
	for _, m := range modes {
		total += m.Count
	}
	return total, modes
}

func arenaAPCTierRP(playerRP uint32) uint32 {
	switch {
	case playerRP >= 900:
		return 900
	case playerRP >= 800:
		return 800
	case playerRP >= 700:
		return 700
	default:
		return 600
	}
}

func (w *worldSession) arenaNotice(text string) *outboundPacket {
	msg, err := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, 0, w.socialServerID(), text, "Arena")
	if err != nil {
		return nil
	}
	return &outboundPacket{Name: "arena_notice", Kind: 0, ID: protocol.NotiChat, Payload: msg}
}

func (w *worldSession) arenaEntryPackets() []outboundPacket {
	rec := w.loadArenaRecord()
	total, modes := arenaMatchingCounts()
	swindlerEnabled := isSwindlerAPCPVFInstalled()
	apcRP := arenaAPCTierRP(rec.RP)

	out := []outboundPacket{
		{Name: "arena_record_entry", Kind: 0, ID: protocol.NotiPvPRecord, Payload: protocol.EncodePvPRecordNoti(rec.toWire())},
		{Name: "arena_matching_counts_entry", Kind: 0, ID: protocol.NotiIntegrateMatchingUserCount, Payload: protocol.EncodeIntegrateMatchingUserCountNoti(total, modes)},
		{Name: "arena_apc_matching_data_entry", Kind: 0, ID: protocol.NotiAPCMatchingData, Payload: protocol.EncodeAPCMatchingDataNoti(apcRP, swindlerEnabled)},
	}
	tip := fmt.Sprintf("Arena Season 6 ready! RP %d (%dW/%dL). Start RankPvP/Arcade/Practice for instant AI Duel.", rec.RP, rec.Wins, rec.Losses)
	if !swindlerEnabled {
		tip = fmt.Sprintf("Arena Season 6 ready! RP %d (%dW/%dL). RankPvP & Arcade launch instant AI Ladder Duel.", rec.RP, rec.Wins, rec.Losses)
	}
	if n := w.arenaNotice(tip); n != nil {
		out = append(out, *n)
	}
	return out
}

func (w *worldSession) buildPvPRoomInfo(room *arenaActiveRoom) protocol.PvPRoomInfo {
	var seats [8]protocol.PvPSeat
	seats[0] = protocol.PvPSeat{State: 1, ActorID: w.role.WireID}
	for i := 1; i < len(seats); i++ {
		if i < int(room.MaxUsers) {
			seats[i] = protocol.PvPSeat{State: 0, ActorID: 0}
		} else {
			seats[i] = protocol.PvPSeat{State: 2, ActorID: 0}
		}
	}
	var arcadeIdx uint32
	if room.GameMode == protocol.PvPModeArcadeAI && room.ArcadeDifficulty > 0 {
		arcadeIdx = uint32(room.ArcadeDifficulty - 1)
	}
	return protocol.PvPRoomInfo{
		RoomID:            room.RoomID,
		UseDefaultName:    false,
		Name:              room.Name,
		MaxUsers:          room.MaxUsers,
		State:             room.State,
		MapIndex:          room.MapIndex,
		GameMode:          room.GameMode,
		Seats:             seats,
		ExtraFlag:         0,
		ArcadeStageOrDiff: arcadeIdx,
	}
}

func (w *worldSession) awardArenaGold(amount uint32, reason string) *outboundPacket {
	if amount == 0 || w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var afterGold uint32
	eventKey := fmt.Sprintf("arena-reward:%d:%s:%d", w.role.ID, reason, time.Now().UnixNano())
	saved, _, applied, err := w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-arena-reward-v1", func(current storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		bag, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, nil, err
		}
		if uint64(bag.Gold)+uint64(amount) > math.MaxUint32 {
			bag.Gold = math.MaxUint32
		} else {
			bag.Gold += amount
		}
		afterGold = bag.Gold
		nextState, err := inventory.SaveBag(current.State, bag)
		if err != nil {
			return nil, nil, nil, err
		}
		recJSON, _ := json.Marshal(map[string]any{"reason": reason, "gold": amount})
		return nextState, recJSON, nil, nil
	})
	if err != nil || !applied {
		return nil
	}
	saved.WireID = w.role.WireID
	w.role = saved
	upd, gerr := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{
		protocol.OrdinaryItem(inventory.GoldSlot, inventory.GoldTemplate, afterGold),
	})
	if gerr != nil {
		return nil
	}
	return &outboundPacket{Name: "arena_reward_gold_sync", Kind: 0, ID: 14, Payload: upd}
}

func applyArenaRPDelta(cur uint32, delta int) uint32 {
	next := int(cur) + delta
	if next < int(minArenaRP) {
		next = int(minArenaRP)
	}
	if next > int(maxArenaRP) {
		next = int(maxArenaRP)
	}
	return uint32(next)
}

func (w *worldSession) handleMakePvPRoom(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeMakePvPRoomRequest(p)
	if err != nil {
		// Fall back to default Arcade AI Duel room if client sends a short payload.
		req = protocol.MakePvPRoomRequest{Name: "AI Duel", MapIndex: protocol.DefaultPvPMapIndex, RoomType: 3, ArcadeDifficulty: 1}
	}
	mapIdx := req.MapIndex
	if mapIdx == 0 {
		mapIdx = protocol.DefaultPvPMapIndex
	}
	mode := protocol.PvPModeFree
	maxUsers := byte(8)
	switch req.RoomType {
	case 1:
		mode = protocol.PvPModePractice
		maxUsers = 2
	case 2:
		if isSwindlerAPCPVFInstalled() {
			mode = protocol.PvPModeHiddenAPC
		} else {
			mode = protocol.PvPModeArcadeAI
		}
		maxUsers = 2
	case 3:
		mode = protocol.PvPModeArcadeAI
		maxUsers = 2
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "AI Duel"
	}
	diff := req.ArcadeDifficulty
	if mode == protocol.PvPModeArcadeAI && diff == 0 {
		diff = 1
	}
	room := &arenaActiveRoom{
		RoomID:           1,
		Name:             name,
		MapIndex:         mapIdx,
		GameMode:         mode,
		MaxUsers:         maxUsers,
		State:            0,
		ArcadeDifficulty: diff,
		StartedAt:        time.Now(),
	}
	w.arenaState().Room = room
	w.arenaState().Queued = false
	info := w.buildPvPRoomInfo(room)
	return []outboundPacket{
		{Name: "pvp_make_room_ack", Kind: 1, ID: protocol.CmdMakePvPRoom, Payload: []byte{1}},
		{Name: "pvp_room_info", Kind: 0, ID: protocol.NotiPvPRoomInfo, Payload: protocol.EncodePvPRoomInfoNoti([]protocol.PvPRoomInfo{info})},
	}, nil
}

func (w *worldSession) handleAPCPvPStart(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeAPCPvPStartRequest(p)
	if err == nil {
		st := w.arenaState()
		if st.Room == nil {
			st.Room = &arenaActiveRoom{RoomID: 1, Name: "AI Duel", MapIndex: protocol.DefaultPvPMapIndex, GameMode: protocol.PvPModeHiddenAPC, MaxUsers: 2, State: 1}
		}
		st.Room.State = 1
		st.Room.StartedAt = time.Now()
		st.Room.CurrentAPCIndex = req.AICharIndex
		st.Room.CurrentAPCJob = req.Job
		st.Room.CurrentAPCGrow = req.GrowType
		st.Room.CurrentAPCRP = req.BaseRP
	}
	return []outboundPacket{{Name: "apc_pvp_start_ack", Kind: 1, ID: protocol.CmdAPCPvPStart, Payload: []byte{1}}}, nil
}

func (w *worldSession) handleAPCPvPEnd(cmdID uint16, p []byte) ([]outboundPacket, error) {
	var res protocol.APCPvPResultRequest
	if decoded, err := protocol.DecodeAPCPvPResultRequest(p); err == nil {
		res = decoded
	}
	rec := w.loadArenaRecord()
	var winTeam byte
	var rpDelta int
	var expGain, goldReward uint32
	outcome := "Draw"
	switch res.ResultCode {
	case 0: // Player win
		winTeam = 0
		rpDelta = arenaWinRPDelta
		expGain = 120
		goldReward = arenaWinGold
		rec.Wins++
		rec.WinStreak++
		outcome = "Victory"
	case 1: // Player loss
		winTeam = 1
		rpDelta = arenaLossRPDelta
		expGain = 40
		goldReward = arenaLossGold
		rec.Losses++
		rec.WinStreak = 0
		outcome = "Defeat"
	default: // Draw
		winTeam = 2
		rpDelta = arenaDrawRPDelta
		expGain = 60
		goldReward = arenaLossGold
		outcome = "Draw"
	}
	rec.RP = applyArenaRPDelta(rec.RP, rpDelta)
	rec.PvPExp += expGain
	rec.Grade = computePvPGrade(rec.RP, rec.Wins)
	w.saveArenaRecord(rec)
	goldPkt := w.awardArenaGold(goldReward, strings.ToLower(outcome))

	var duration uint32 = 30
	if st := w.arenaState(); st.Room != nil && !st.Room.StartedAt.IsZero() {
		if d := uint32(time.Since(st.Room.StartedAt).Seconds()); d > 0 && d < 3600 {
			duration = d
		}
		st.Room.State = 0
	}
	endNoti := protocol.EncodeEndPvPNoti(winTeam, 1, res.ResultCode, duration, []protocol.PvPEndPlayerResult{{
		ActorID:    w.role.WireID,
		CharID:     uint32(w.role.ID),
		Team:       0,
		RPDelta:    uint32(rpDelta),
		NewRP:      rec.RP,
		ExpGain:    expGain,
		Wins:       rec.Wins,
		Losses:     rec.Losses,
		GoldReward: goldReward,
	}})
	swindlerEnabled := isSwindlerAPCPVFInstalled()
	out := []outboundPacket{
		{Name: "apc_pvp_end_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
		{Name: "pvp_end_noti", Kind: 0, ID: protocol.NotiEndPvP, Payload: endNoti},
		{Name: "pvp_record_update", Kind: 0, ID: protocol.NotiPvPRecord, Payload: protocol.EncodePvPRecordNoti(rec.toWire())},
		{Name: "pvp_end_result_noti", Kind: 0, ID: protocol.NotiEndPvPResult, Payload: nil},
		{Name: "apc_matching_data_refresh", Kind: 0, ID: protocol.NotiAPCMatchingData, Payload: protocol.EncodeAPCMatchingDataNoti(arenaAPCTierRP(rec.RP), swindlerEnabled)},
	}
	if goldPkt != nil {
		out = append(out, *goldPkt)
	}
	if winTeam == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out = append(out, w.onAdventurePvPWin(ctx, time.Now())...)
	}
	if n := w.arenaNotice(fmt.Sprintf("AI Duel %s! RP %+d -> %d | %dW/%dL | +%d Gold", outcome, rpDelta, rec.RP, rec.Wins, rec.Losses, goldReward)); n != nil {
		out = append(out, *n)
	}
	return out, nil
}

func (w *worldSession) handleArcadeRoundInfo(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeArcadeRoundInfoRequest(p)
	rec := w.loadArenaRecord()
	var goldPkt *outboundPacket
	if err == nil && req.WinFlag == 1 {
		rec.Wins++
		rec.WinStreak++
		rec.RP = applyArenaRPDelta(rec.RP, 5)
		rec.PvPExp += 35
		if req.RoundNum > rec.ArcadeBestRound {
			rec.ArcadeBestRound = req.RoundNum
		}
		rec.Grade = computePvPGrade(rec.RP, rec.Wins)
		w.saveArenaRecord(rec)
		goldPkt = w.awardArenaGold(10000, fmt.Sprintf("arcade-r%d", req.RoundNum))
	} else if err == nil && req.WinFlag == 0 {
		rec.Losses++
		rec.WinStreak = 0
		w.saveArenaRecord(rec)
	}
	out := []outboundPacket{
		{Name: "arcade_round_info_ack", Kind: 1, ID: protocol.CmdArcadeModePvPRoundInfo, Payload: []byte{1}},
		{Name: "pvp_record_after_round", Kind: 0, ID: protocol.NotiPvPRecord, Payload: protocol.EncodePvPRecordNoti(rec.toWire())},
	}
	if goldPkt != nil {
		out = append(out, *goldPkt)
	}
	if err == nil && req.WinFlag == 1 {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out = append(out, w.onAdventurePvPWin(ctx, time.Now())...)
	}
	return out, nil
}

func (w *worldSession) handleRequestIntegratedMatching(p []byte) ([]outboundPacket, error) {
	var req protocol.RequestIntegratedMatching
	if decoded, err := protocol.DecodeRequestIntegratedMatching(p); err == nil {
		req = decoded
	}
	st := w.arenaState()
	st.Queued = true
	st.MatchTyp = req.MatchType
	st.SubMode = req.SubMode

	// Immediately match the player against an AI Duelist using Arcade AI Ladder
	// mode (gameMode=10), which draws from ArcadeInfo.etc's 40+ AI classes and
	// never depends on SwindlerApcInfo.etc.
	room := &arenaActiveRoom{
		RoomID:           1,
		Name:             "AI Ranked Duel",
		MapIndex:         protocol.DefaultPvPMapIndex,
		GameMode:         protocol.PvPModeArcadeAI,
		MaxUsers:         2,
		State:            0,
		ArcadeDifficulty: 1,
		StartedAt:        time.Now(),
	}
	st.Room = room
	info := w.buildPvPRoomInfo(room)

	out := []outboundPacket{
		{Name: "integrated_matching_ack", Kind: 1, ID: protocol.CmdRequestIntegratedMatching, Payload: protocol.EncodeRequestIntegratedMatchingAck(req.MatchType, req.SubMode)},
		{Name: "integrated_matching_state", Kind: 0, ID: protocol.NotiIntegrateMatchingState, Payload: protocol.EncodeIntegrateMatchingStateNoti(1)},
		{Name: "integrated_matching_complete", Kind: 0, ID: protocol.NotiMatchingComplete, Payload: protocol.EncodeMatchingCompleteNoti(req.MatchType, byte(req.SubMode))},
		{Name: "pvp_ai_match_room", Kind: 0, ID: protocol.NotiPvPRoomInfo, Payload: protocol.EncodePvPRoomInfoNoti([]protocol.PvPRoomInfo{info})},
	}
	if n := w.arenaNotice("AI Duelist found! Entering Arena..."); n != nil {
		out = append(out, *n)
	}
	return out, nil
}

func (w *worldSession) handleCancelIntegratedMatching(_ []byte) ([]outboundPacket, error) {
	w.arenaState().Queued = false
	return []outboundPacket{
		{Name: "cancel_integrated_matching_ack", Kind: 1, ID: protocol.CmdCancelIntegratedMatching, Payload: []byte{1}},
	}, nil
}

func (w *worldSession) handlePvPChannelInfo(_ []byte) ([]outboundPacket, error) {
	rec := w.loadArenaRecord()
	return []outboundPacket{
		{
			Name: "pvp_channel_info_ack",
			Kind: 1,
			ID:   protocol.CmdPvPChannelInfo,
			Payload: protocol.EncodePvPChannelInfoAck(rec.RP, []protocol.PvPChannelOccupancy{
				{ChannelID: 71, CurUsers: 12, MaxUsers: 300},
				{ChannelID: 72, CurUsers: 6, MaxUsers: 300},
			}),
		},
	}, nil
}

func (w *worldSession) handleIntegrateMatchingUserCount(_ []byte) ([]outboundPacket, error) {
	total, modes := arenaMatchingCounts()
	return []outboundPacket{
		{Name: "integrate_matching_user_count_ack", Kind: 1, ID: protocol.CmdIntegrateMatchingUserCnt, Payload: []byte{1}},
		{Name: "integrate_matching_user_count_noti", Kind: 0, ID: protocol.NotiIntegrateMatchingUserCount, Payload: protocol.EncodeIntegrateMatchingUserCountNoti(total, modes)},
	}, nil
}

func (w *worldSession) handlePvPSimpleAck(cmdID uint16, p []byte) ([]outboundPacket, error) {
	switch cmdID {
	case protocol.CmdEnterPvPRoom:
		st := w.arenaState()
		if st.Room == nil {
			st.Room = &arenaActiveRoom{RoomID: 1, Name: "AI Duel", MapIndex: protocol.DefaultPvPMapIndex, GameMode: protocol.PvPModeArcadeAI, MaxUsers: 2, ArcadeDifficulty: 1, StartedAt: time.Now()}
		}
		info := w.buildPvPRoomInfo(st.Room)
		return []outboundPacket{
			{Name: "pvp_enter_room_ack", Kind: 1, ID: cmdID, Payload: []byte{1, 0, 0}},
			{Name: "pvp_enter_room_info", Kind: 0, ID: protocol.NotiPvPRoomInfo, Payload: protocol.EncodePvPRoomInfoNoti([]protocol.PvPRoomInfo{info})},
		}, nil
	case protocol.CmdSetPvPMapIndex:
		if len(p) >= 2 && w.arenaState().Room != nil {
			w.arenaState().Room.MapIndex = binary.LittleEndian.Uint16(p[:2])
		}
		return []outboundPacket{{Name: "pvp_map_index_ack", Kind: 1, ID: cmdID, Payload: []byte{1}}}, nil
	case protocol.CmdCompleteLoadPvP:
		mode := protocol.PvPModeArcadeAI
		if r := w.arenaState().Room; r != nil {
			mode = r.GameMode
		}
		return []outboundPacket{
			{Name: "pvp_complete_load_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
			{Name: "pvp_start_noti", Kind: 0, ID: protocol.NotiStartPvP, Payload: protocol.EncodeStartPvPNoti(mode, 1)},
		}, nil
	case protocol.CmdDiePvPCharacter, protocol.CmdPvPTimeOut:
		return []outboundPacket{
			{Name: "pvp_die_or_timeout_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
			{Name: "pvp_die_noti", Kind: 0, ID: protocol.NotiDiePvPCharacter, Payload: protocol.EncodeDiePvPCharacterNoti(1, 0)},
		}, nil
	case protocol.CmdEndPvPResult:
		return []outboundPacket{
			{Name: "pvp_end_result_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
			{Name: "pvp_end_result_noti", Kind: 0, ID: protocol.NotiEndPvPResult, Payload: nil},
		}, nil
	case protocol.CmdCheckPvPPrivateChar:
		return []outboundPacket{{Name: "pvp_check_private_char_ack", Kind: 1, ID: cmdID, Payload: []byte{1, 0}}}, nil
	case protocol.CmdArcadePvPDataCopy:
		var ack [17]byte
		ack[0] = 1
		return []outboundPacket{{Name: "arcade_pvp_data_copy_ack", Kind: 1, ID: cmdID, Payload: ack[:]}}, nil
	case protocol.CmdPvPRoomForSimulation:
		return w.handleMakePvPRoom(p)
	default:
		return []outboundPacket{{Name: fmt.Sprintf("pvp_cmd_%d_ack", cmdID), Kind: 1, ID: cmdID, Payload: []byte{1}}}, nil
	}
}
