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
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	pvpRecordsTable                    = "pvp_records"
	defaultArenaRP              uint32 = protocol.DefaultPvPRP
	minArenaRP                  uint32 = 500
	maxArenaRP                  uint32 = 2500
	arenaWinGold                uint32 = 50000
	arenaLossGold               uint32 = 15000
	arenaWinStamps              uint32 = 3
	arenaLossStamps             uint32 = 1
	arenaArcadeRoundStamps      uint32 = 1
	arenaArcadeClearStamps      uint32 = 5
	arenaColosseumTicketGold    uint32 = 50000
	arenaColosseumStampTemplate uint32 = 10092947
	arenaWinRPDelta                    = 25
	arenaLossRPDelta                   = -12
	arenaDrawRPDelta                   = 5
	arenaWinPvPExp              uint32 = 2500
	arenaDrawPvPExp             uint32 = 1000
	arenaLossPvPExp             uint32 = 600
	arenaArcadeRoundPvPExp      uint32 = 800
	arenaSeasonRewardStamps     uint32 = 10
)

type arenaRecordData struct {
	RP                  uint32            `json:"rp"`
	Wins                uint32            `json:"wins"`
	Losses              uint32            `json:"losses"`
	WinStreak           uint32            `json:"win_streak"`
	PvPExp              uint32            `json:"pvp_exp"`
	Grade               byte              `json:"grade"`
	ArcadeBestRound     byte              `json:"arcade_best_round"`
	ColosseumTickets    byte              `json:"colosseum_tickets,omitempty"`
	ColosseumWins       byte              `json:"colosseum_wins,omitempty"`
	ColosseumLosses     byte              `json:"colosseum_losses,omitempty"`
	ColosseumActive     bool              `json:"colosseum_active,omitempty"`
	ColosseumPoints     uint32            `json:"colosseum_points,omitempty"`
	LastArcadeRoundKey  string            `json:"last_arcade_round_key,omitempty"`
	DailyWinDay         string            `json:"daily_win_day,omitempty"`
	DailyWins           uint32            `json:"daily_wins,omitempty"`
	SeasonRewardClaimed bool              `json:"season_reward_claimed,omitempty"`
	WeeklyPvPExp        uint32            `json:"weekly_pvp_exp,omitempty"`
	MissionDay          string            `json:"mission_day,omitempty"`
	MissionWeek         string            `json:"mission_week,omitempty"`
	MissionProgress     map[uint16]uint32 `json:"mission_progress,omitempty"`
	MissionRewarded     map[uint16]bool   `json:"mission_rewarded,omitempty"`
}

type arenaMissionDef struct {
	ID           uint16
	Grade        byte
	Goal         uint32
	RewardStamps uint32
	RewardItem   uint32
	RewardCount  uint32
	Label        string
}

// Official US100 Arena Season 6 missions from etc/missionsystem.etc, list/mission.lst,
// and pvp_mission/{daily,weekly,season}/new_*.msn.
var arenaMissionCatalog = []arenaMissionDef{
	// Daily (grade=2)
	{ID: 100, Grade: protocol.PvPMissionGradeDaily, Goal: 1, RewardStamps: 170, Label: "Daily Victory"},
	{ID: 101, Grade: protocol.PvPMissionGradeDaily, Goal: 5, RewardStamps: 150, Label: "1v1 Duel Wins"},
	{ID: 102, Grade: protocol.PvPMissionGradeDaily, Goal: 2, RewardStamps: 150, Label: "Arena Match Wins"},
	{ID: 103, Grade: protocol.PvPMissionGradeDaily, Goal: 700, RewardStamps: 100, Label: "Arena Damage"},
	// Weekly (grade=6)
	{ID: 200, Grade: protocol.PvPMissionGradeWeekly, Goal: 2400, RewardStamps: 700, Label: "Weekly Emblems"},
	{ID: 201, Grade: protocol.PvPMissionGradeWeekly, Goal: 12, RewardStamps: 600, Label: "Weekly Daily Clears"},
	{ID: 202, Grade: protocol.PvPMissionGradeWeekly, Goal: 20, RewardStamps: 600, Label: "Weekly Wins"},
	{ID: 203, Grade: protocol.PvPMissionGradeWeekly, Goal: 30, RewardStamps: 500, Label: "Weekly Kills"},
	// Season (grade=7)
	{ID: 300, Grade: protocol.PvPMissionGradeSeason, Goal: 60, RewardItem: 10337970, RewardCount: 1, Label: "Season Matches"},
	{ID: 301, Grade: protocol.PvPMissionGradeSeason, Goal: 90000, RewardItem: 10337970, RewardCount: 1, Label: "Season Damage"},
	{ID: 302, Grade: protocol.PvPMissionGradeSeason, Goal: 900, RewardItem: 10337970, RewardCount: 1, Label: "Season Wins"},
	{ID: 303, Grade: protocol.PvPMissionGradeSeason, Goal: 1800, RewardItem: 10337970, RewardCount: 1, Label: "Season Haste"},
	{ID: 304, Grade: protocol.PvPMissionGradeSeason, Goal: 10, RewardItem: 10337970, RewardCount: 1, Label: "Season Relay Wins"},
	{ID: 305, Grade: protocol.PvPMissionGradeSeason, Goal: 10, RewardItem: 10337971, RewardCount: 1, Label: "Season Non-Attack Kills"},
	{ID: 306, Grade: protocol.PvPMissionGradeSeason, Goal: 6, RewardItem: 10337966, RewardCount: 1, Label: "Season Clear All"},
}

func arenaMissionByID(id uint16) (arenaMissionDef, bool) {
	for _, m := range arenaMissionCatalog {
		if m.ID == id {
			return m, true
		}
	}
	return arenaMissionDef{}, false
}

func arenaMissionWeekKey(now time.Time) string {
	y, wk := now.ISOWeek()
	return fmt.Sprintf("%04d-W%02d", y, wk)
}

func ensureArenaMissions(rec *arenaRecordData, now time.Time) bool {
	if rec == nil {
		return false
	}
	changed := false
	if rec.MissionProgress == nil {
		rec.MissionProgress = make(map[uint16]uint32)
		changed = true
	}
	if rec.MissionRewarded == nil {
		rec.MissionRewarded = make(map[uint16]bool)
		changed = true
	}
	day := now.Format("2006-01-02")
	week := arenaMissionWeekKey(now)
	if rec.MissionDay != day {
		rec.MissionDay = day
		for _, m := range arenaMissionCatalog {
			if m.Grade == protocol.PvPMissionGradeDaily {
				delete(rec.MissionProgress, m.ID)
				delete(rec.MissionRewarded, m.ID)
			}
		}
		changed = true
	}
	if rec.MissionWeek != week {
		rec.MissionWeek = week
		for _, m := range arenaMissionCatalog {
			if m.Grade == protocol.PvPMissionGradeWeekly {
				delete(rec.MissionProgress, m.ID)
				delete(rec.MissionRewarded, m.ID)
			}
		}
		changed = true
	}
	return changed
}

func buildArenaMissionListEntries(rec arenaRecordData) []protocol.PvPMissionEntry {
	out := make([]protocol.PvPMissionEntry, 0, len(arenaMissionCatalog))
	for _, m := range arenaMissionCatalog {
		cur := rec.MissionProgress[m.ID]
		if cur > m.Goal {
			cur = m.Goal
		}
		out = append(out, protocol.PvPMissionEntry{
			MissionID: m.ID,
			CurCount:  cur,
			MaxCount:  m.Goal,
		})
	}
	return out
}

func (w *worldSession) awardArenaMissionRewards(stamps uint32, items [][2]uint32, rawFrame []byte, reason string) *outboundPacket {
	if (stamps == 0 && len(items) == 0) || w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 || w.loot == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var eventKey string
	if len(rawFrame) > 0 {
		eventKey = fmt.Sprintf("arena-mission-reward:%d:%s:%x", w.role.ID, reason, sha256.Sum256(rawFrame))
	} else {
		eventKey = fmt.Sprintf("arena-mission-reward:%d:%s:%d", w.role.ID, reason, time.Now().UnixNano())
	}
	var updRows [][protocol.CurrentItemRecordSize]byte
	saved, _, applied, err := w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-arena-mission-reward-v1", func(current storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		updRows = nil
		bag, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, nil, err
		}
		local := w.loot.Catalog
		changedSlots := map[uint16]bool{}
		addItem := func(tmpl, amt uint32) {
			if tmpl == 0 || amt == 0 {
				return
			}
			if updated, slot, aerr := bag.Add(local, w.loot.BagRules, tmpl, amt); aerr == nil {
				bag = updated
				changedSlots[slot] = true
			}
		}
		if stamps > 0 {
			addItem(arenaColosseumStampTemplate, stamps)
		}
		for _, it := range items {
			addItem(it[0], it[1])
		}
		for _, r := range bag.Rows() {
			if changedSlots[binary.LittleEndian.Uint16(r[0:2])] {
				updRows = append(updRows, r)
			}
		}
		nextState, err := inventory.SaveBag(current.State, bag)
		if err != nil {
			return nil, nil, nil, err
		}
		recJSON, _ := json.Marshal(map[string]any{"reason": reason, "stamps": stamps, "items": items})
		return nextState, recJSON, nil, nil
	})
	if err != nil || !applied || len(updRows) == 0 {
		return nil
	}
	saved.WireID = w.role.WireID
	w.role = saved
	upd, gerr := protocol.US224InventoryUpdate(updRows)
	if gerr != nil {
		return nil
	}
	return &outboundPacket{Name: "arena_mission_reward_inventory_sync", Kind: 0, ID: 14, Payload: upd}
}

func (w *worldSession) advanceArenaMissions(deltas map[uint16]uint32, baseStamps uint32, rawFrame []byte, now time.Time) []outboundPacket {
	if w == nil || (len(deltas) == 0 && baseStamps == 0) {
		return nil
	}
	rec := w.loadArenaRecord()
	recChanged := ensureArenaMissions(&rec, now)

	updatedIDs := make(map[uint16]bool)
	var rewardStamps uint32
	var rewardItems [][2]uint32
	var completedLabels []string
	var dailyClears uint32
	var seasonClears uint32

	applyDelta := func(id uint16, delta uint32) bool {
		if delta == 0 {
			return false
		}
		def, ok := arenaMissionByID(id)
		if !ok {
			return false
		}
		prev := rec.MissionProgress[id]
		if prev >= def.Goal && rec.MissionRewarded[id] {
			return false
		}
		next := prev
		if uint64(prev)+uint64(delta) >= uint64(def.Goal) {
			next = def.Goal
		} else {
			next = prev + delta
		}
		if next != prev {
			rec.MissionProgress[id] = next
			updatedIDs[id] = true
			recChanged = true
		}
		if next >= def.Goal && !rec.MissionRewarded[id] {
			rec.MissionRewarded[id] = true
			recChanged = true
			if def.RewardStamps > 0 {
				rewardStamps += def.RewardStamps
			}
			if def.RewardItem > 0 && def.RewardCount > 0 {
				rewardItems = append(rewardItems, [2]uint32{def.RewardItem, def.RewardCount})
			}
			completedLabels = append(completedLabels, def.Label)
			if def.Grade == protocol.PvPMissionGradeDaily {
				dailyClears++
			} else if def.Grade == protocol.PvPMissionGradeSeason && def.ID != 306 {
				seasonClears++
			}
			return true
		}
		return false
	}

	// Deterministic order using arenaMissionCatalog.
	for _, m := range arenaMissionCatalog {
		if d := deltas[m.ID]; d > 0 {
			applyDelta(m.ID, d)
		}
	}
	if dailyClears > 0 {
		applyDelta(201, dailyClears)
	}
	if seasonClears > 0 {
		applyDelta(306, seasonClears)
	}
	if totalStamps := baseStamps + rewardStamps; totalStamps > 0 {
		if applyDelta(200, totalStamps) {
			// Weekly 200 completed; its own reward stamps count on next cycle if needed.
		}
	}

	if recChanged {
		w.saveArenaRecord(rec)
	}
	if len(updatedIDs) == 0 && len(completedLabels) == 0 {
		return nil
	}

	entries := make([]protocol.PvPMissionEntry, 0, len(updatedIDs))
	for _, m := range arenaMissionCatalog {
		if !updatedIDs[m.ID] {
			continue
		}
		cur := rec.MissionProgress[m.ID]
		if cur > m.Goal {
			cur = m.Goal
		}
		entries = append(entries, protocol.PvPMissionEntry{
			MissionID: m.ID,
			CurCount:  cur,
			MaxCount:  m.Goal,
		})
	}
	var out []outboundPacket
	if len(entries) > 0 {
		out = append(out, outboundPacket{
			Name:    "arena_pvp_mission_update",
			Kind:    0,
			ID:      protocol.NotiUpdatePvPMission,
			Payload: protocol.EncodePvPMissionListNoti(entries),
		})
	}
	if rewardStamps > 0 || len(rewardItems) > 0 {
		reason := "clear"
		if len(completedLabels) > 0 {
			reason = fmt.Sprintf("m%d-%s", len(completedLabels), strings.ReplaceAll(strings.ToLower(completedLabels[0]), " ", "-"))
		}
		if invPkt := w.awardArenaMissionRewards(rewardStamps, rewardItems, rawFrame, reason); invPkt != nil {
			out = append(out, *invPkt)
		}
		msg := fmt.Sprintf("Arena Mission Complete! [%s]", strings.Join(completedLabels, ", "))
		if rewardStamps > 0 {
			msg += fmt.Sprintf(" +%d Stamps", rewardStamps)
		}
		if n := w.arenaNotice(msg); n != nil {
			out = append(out, *n)
		}
	}
	return out
}

// arenaRoomHub manages cross-session Free PvP & Arena rooms so players can create,
// browse, join, leave, and clean up rooms cleanly without leaking stale room state.
type arenaRoomHub struct {
	mu     sync.Mutex
	nextID uint16
	rooms  map[uint16]*arenaActiveRoom
	member map[*worldSession]uint16
}

var (
	globalArenaRoomsOnce sync.Once
	globalArenaRoomsInst *arenaRoomHub
)

func globalArenaRooms() *arenaRoomHub {
	globalArenaRoomsOnce.Do(func() {
		globalArenaRoomsInst = &arenaRoomHub{
			nextID: 1,
			rooms:  make(map[uint16]*arenaActiveRoom),
			member: make(map[*worldSession]uint16),
		}
	})
	return globalArenaRoomsInst
}

func (h *arenaRoomHub) Create(owner *worldSession, room *arenaActiveRoom) *arenaActiveRoom {
	if h == nil || room == nil {
		return room
	}
	h.LeaveSession(owner)
	h.mu.Lock()
	defer h.mu.Unlock()
	id := h.nextID
	if id == 0 {
		id = 1
	}
	h.nextID = id + 1
	if h.nextID == 0 {
		h.nextID = 1
	}
	for tries := 0; tries < 65000; tries++ {
		if _, used := h.rooms[id]; !used {
			break
		}
		id++
		if id == 0 {
			id = 1
		}
	}
	room.RoomID = id
	room.Members = []*worldSession{owner}
	room.SeatActors[0] = owner.role.WireID
	room.Seats[0] = 1
	h.rooms[id] = room
	h.member[owner] = id
	return room
}

func (h *arenaRoomHub) Join(sess *worldSession, roomID uint16) (*arenaActiveRoom, []*worldSession, bool) {
	if h == nil || sess == nil || roomID == 0 {
		return nil, nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	room, ok := h.rooms[roomID]
	if !ok || room == nil || room.State != 0 || room.GameMode != protocol.PvPModeFree {
		return nil, nil, false
	}
	for _, m := range room.Members {
		if m == sess {
			return room, append([]*worldSession(nil), room.Members...), true
		}
	}
	if len(room.Members) >= int(room.MaxUsers) {
		return nil, nil, false
	}
	seatIdx := -1
	for i := 0; i < int(room.MaxUsers) && i < 8; i++ {
		if room.Seats[i] == 0 {
			seatIdx = i
			break
		}
	}
	if seatIdx < 0 {
		return nil, nil, false
	}
	room.Seats[seatIdx] = 1
	room.SeatActors[seatIdx] = sess.role.WireID
	room.Members = append(room.Members, sess)
	h.member[sess] = roomID
	return room, append([]*worldSession(nil), room.Members...), true
}

func (h *arenaRoomHub) LeaveSession(sess *worldSession) {
	if h == nil || sess == nil {
		return
	}
	h.mu.Lock()
	rid, ok := h.member[sess]
	if !ok {
		h.mu.Unlock()
		return
	}
	delete(h.member, sess)
	room := h.rooms[rid]
	var peers []*worldSession
	var info *protocol.PvPRoomInfo
	if room != nil {
		for i := 0; i < 8; i++ {
			if room.SeatActors[i] == sess.role.WireID && sess.role.WireID != 0 {
				room.Seats[i] = 0
				room.SeatActors[i] = 0
				room.Ready[i] = 0
			}
		}
		kept := room.Members[:0]
		for _, m := range room.Members {
			if m != sess {
				kept = append(kept, m)
			}
		}
		room.Members = kept
		if len(room.Members) == 0 {
			delete(h.rooms, rid)
		} else {
			peers = append([]*worldSession(nil), room.Members...)
			built := buildPvPRoomInfoFromRoom(room, room.Members[0].role.WireID)
			info = &built
		}
	}
	h.mu.Unlock()
	if info != nil && len(peers) > 0 {
		pkt := outboundPacket{Name: "pvp_room_member_left", Kind: 0, ID: protocol.NotiPvPRoomInfo, Payload: protocol.EncodePvPRoomInfoNoti([]protocol.PvPRoomInfo{*info})}
		for _, p := range peers {
			globalWorldHub().pushPackets(p, []outboundPacket{pkt})
		}
	}
}

func (h *arenaRoomHub) PeersOf(sess *worldSession) []*worldSession {
	if h == nil || sess == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	rid, ok := h.member[sess]
	if !ok {
		return nil
	}
	room := h.rooms[rid]
	if room == nil {
		return nil
	}
	var out []*worldSession
	for _, m := range room.Members {
		if m != nil && m != sess {
			out = append(out, m)
		}
	}
	return out
}

func (h *arenaRoomHub) Broadcast(sess *worldSession, pkts []outboundPacket) {
	if len(pkts) == 0 {
		return
	}
	for _, peer := range h.PeersOf(sess) {
		globalWorldHub().pushPackets(peer, pkts)
	}
}

type arenaActiveRoom struct {
	RoomID           uint16
	Name             string
	MapIndex         uint16
	GameMode         byte
	MaxUsers         byte
	State            byte
	TeamMode         byte
	Seats            [8]byte
	SeatActors       [8]uint16
	Ready            [8]byte
	Members          []*worldSession
	ArcadeDifficulty byte
	StartedAt        time.Time
	CurrentAPCIndex  uint32
	CurrentAPCJob    uint32
	CurrentAPCGrow   byte
	CurrentAPCRP     uint32
	MissionClaimed   bool
	ReportedDamage   uint32
}

type arenaSessionState struct {
	Record       arenaRecordData
	Loaded       bool
	Queued       bool
	MatchTyp     byte
	SubMode      uint16
	HasLastMap   bool
	LastMapIndex uint16
	Room         *arenaActiveRoom
}

func (w *worldSession) arenaState() *arenaSessionState {
	if w.arena == nil {
		w.arena = &arenaSessionState{}
	}
	return w.arena
}

func computePvPGradeFromExp(pvpExp uint32) byte {
	return protocol.PvPGradeFromExp(pvpExp)
}

func (w *worldSession) loadArenaRecord() arenaRecordData {
	st := w.arenaState()
	if st.Loaded {
		return st.Record
	}
	rec := arenaRecordData{RP: defaultArenaRP, PvPExp: 0, Grade: 0}
	if w != nil && w.characters != nil && w.characters.Store != nil && w.role.ID != 0 {
		var saved arenaRecordData
		if ok, err := w.characters.Store.Database().Get(pvpRecordsTable, characterOptionKey(w.account, w.role.ID), &saved); err == nil && ok {
			if saved.RP == 0 {
				saved.RP = defaultArenaRP
			}
			saved.Grade = computePvPGradeFromExp(saved.PvPExp)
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
		PlayCount: protocol.PvPRankedPlayCount(r.Wins, r.Losses),
	}
}

func arenaRefusal(cmdID uint16) []outboundPacket {
	return []outboundPacket{{Name: "arena_refused", Kind: 1, ID: cmdID, Payload: []byte{0, 1, 0}}}
}

func (w *worldSession) arenaMatchAllowed() bool {
	return w != nil && w.role.ID != 0 && w.isArenaSession() && w.activeDungeon == nil && !w.hasTownParty()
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
	rp := playerRP
	if rp < 600 {
		return 600
	}
	if rp > maxArenaRP {
		rp = maxArenaRP
	}
	// DFO.exe (0x142675304..0x142675325) uses strict `>` (`jg`) against 900, 800, 700.
	// Bump exact boundary values by 1 so tier 700/800/900 are reachable while keeping true RP > 900.
	if rp == 700 || rp == 800 || rp == 900 {
		return rp + 1
	}
	return rp
}

func pickRandomPvPMapIndex(st *arenaSessionState) uint16 {
	n := int(protocol.MaxPvPMapIndex)
	if n <= 1 {
		return protocol.DefaultPvPMapIndex
	}
	if st != nil && st.HasLastMap && int(st.LastMapIndex) < n {
		pick := uint16(rand.Intn(n - 1))
		if pick >= st.LastMapIndex {
			pick++
		}
		st.LastMapIndex = pick
		return pick
	}
	pick := uint16(rand.Intn(n))
	if st != nil {
		st.HasLastMap = true
		st.LastMapIndex = pick
	}
	return pick
}

func (w *worldSession) arenaNotice(text string) *outboundPacket {
	msg, err := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, 0, w.socialServerID(), text, "Arena")
	if err != nil {
		return nil
	}
	return &outboundPacket{Name: "arena_notice", Kind: 0, ID: protocol.NotiChat, Payload: msg}
}

func (w *worldSession) townPvPRecordPacket() outboundPacket {
	rec := w.loadArenaRecord()
	return outboundPacket{Name: "town_pvp_record_entry", Kind: 0, ID: protocol.NotiPvPRecord, Payload: protocol.EncodePvPRecordNoti(rec.toWire())}
}

func (w *worldSession) arenaEntryPackets() []outboundPacket {
	rec := w.loadArenaRecord()
	if ensureArenaMissions(&rec, time.Now()) {
		w.saveArenaRecord(rec)
	}
	total, modes := arenaMatchingCounts()
	swindlerEnabled := isSwindlerAPCPVFInstalled()
	apcRP := arenaAPCTierRP(rec.RP)

	out := []outboundPacket{
		{Name: "arena_record_entry", Kind: 0, ID: protocol.NotiPvPRecord, Payload: protocol.EncodePvPRecordNoti(rec.toWire())},
		{Name: "arena_matching_counts_entry", Kind: 0, ID: protocol.NotiIntegrateMatchingUserCount, Payload: protocol.EncodeIntegrateMatchingUserCountNoti(total, modes)},
		{Name: "arena_apc_matching_data_entry", Kind: 0, ID: protocol.NotiAPCMatchingData, Payload: protocol.EncodeAPCMatchingDataNoti(apcRP, swindlerEnabled)},
		{Name: "arena_pvp_mission_list_entry", Kind: 0, ID: protocol.NotiPvPMissionList, Payload: protocol.EncodePvPMissionListNoti(buildArenaMissionListEntries(rec))},
		{Name: "arena_pvp_skill_toggle", Kind: 0, ID: protocol.NotiPvPSkillToggle, Payload: protocol.EncodePvPSkillToggleNoti(0)},
	}
	if w != nil && w.characters != nil && w.role.ID != 0 {
		if pvpBinBody, err := w.characters.EntryPvPSkillsBinary(w.role); err == nil && len(pvpBinBody) > 0 {
			out = append(out, outboundPacket{Name: "arena_pvp_skills_binary_entry", Kind: 0, ID: protocol.NotiPvPSkillBinary, Payload: pvpBinBody})
		}
		if pvpSkillBody, err := w.characters.EntryPvPSkills(w.role); err == nil && len(pvpSkillBody) > 0 {
			out = append(out, outboundPacket{Name: "arena_pvp_skills_entry", Kind: 0, ID: protocol.NotiPvPSkillProto, Payload: pvpSkillBody})
		}
		out = appendPvPDarkKnightCombos(out, w.characters, w.role)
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

func arcadeExtraOfRoom(room *arenaActiveRoom) uint32 {
	if room != nil && room.GameMode == protocol.PvPModeArcadeAI && room.ArcadeDifficulty > 0 {
		return uint32(room.ArcadeDifficulty - 1)
	}
	return 0
}

func wireRoomState(room *arenaActiveRoom) byte {
	if room != nil && room.State != 0 {
		return protocol.PvPRoomStatePlaying
	}
	return protocol.PvPRoomStateWaiting
}

func buildPvPRoomInfoFromRoom(room *arenaActiveRoom, fallbackActor uint16) protocol.PvPRoomInfo {
	var seats [8]protocol.PvPSeat
	seats[0] = protocol.PvPSeat{State: 1, ActorID: fallbackActor}
	if room.SeatActors[0] != 0 {
		seats[0].ActorID = room.SeatActors[0]
	}
	for i := 1; i < len(seats); i++ {
		if room.SeatActors[i] != 0 {
			seats[i] = protocol.PvPSeat{State: 1, ActorID: room.SeatActors[i]}
		} else if room.Seats[i] == 2 || i >= int(room.MaxUsers) {
			seats[i] = protocol.PvPSeat{State: 2, ActorID: protocol.PvPEmptySeatActorID}
		} else {
			seats[i] = protocol.PvPSeat{State: 0, ActorID: protocol.PvPEmptySeatActorID}
		}
	}
	return protocol.PvPRoomInfo{
		RoomID:            room.RoomID,
		UseDefaultName:    false,
		Name:              room.Name,
		State:             wireRoomState(room),
		HostSeat:          0,
		MapIndex:          protocol.SanitizePvPMapIndex(room.MapIndex),
		GameMode:          room.GameMode,
		Seats:             seats,
		ExtraFlag:         0,
		ArcadeStageOrDiff: arcadeExtraOfRoom(room),
	}
}

func (w *worldSession) arenaReturnToTownPackets() []outboundPacket {
	var out []outboundPacket
	if w.role.WireID != 0 {
		if state, err := protocol.UserState(w.role.WireID, protocol.UserStateTown); err == nil {
			out = append(out, outboundPacket{Name: "arena_return_town_state", Kind: 0, ID: 3, Payload: state})
		}
		if ua, err := w.userAreaPayload(); err == nil {
			out = append(out, outboundPacket{Name: "arena_return_town_user_area", Kind: 0, ID: 23, Payload: ua})
		}
		out = append(out, w.realPeerUserInfoPackets()...)
		if area, err := w.areaPayload(); err == nil {
			out = append(out, outboundPacket{Name: "arena_return_town_area_users", Kind: 0, ID: 24, Payload: area})
		}
	}
	rec := w.loadArenaRecord()
	out = append(out,
		outboundPacket{Name: "arena_return_matching_state_idle", Kind: 0, ID: protocol.NotiIntegrateMatchingState, Payload: protocol.EncodeIntegrateMatchingStateNoti(0)},
		outboundPacket{Name: "arena_return_pvp_record", Kind: 0, ID: protocol.NotiPvPRecord, Payload: protocol.EncodePvPRecordNoti(rec.toWire())},
	)
	return out
}

func (w *worldSession) leaveArenaRoomPackets(seatHint byte, includeReturnToTown bool) []outboundPacket {
	var out []outboundPacket
	st := w.arenaState()
	if r := st.Room; r != nil {
		leaveSeat := byte(0)
		if seatHint < 8 && (r.SeatActors[seatHint] == w.role.WireID || w.role.WireID == 0) {
			leaveSeat = seatHint
		} else {
			for i := byte(0); i < 8; i++ {
				if r.SeatActors[i] == w.role.WireID && w.role.WireID != 0 {
					leaveSeat = i
					break
				}
			}
		}
		roomID := r.RoomID
		gameMode := r.GameMode
		mapIdx := protocol.SanitizePvPMapIndex(r.MapIndex)
		extra := arcadeExtraOfRoom(r)
		roomEmpty := len(r.Members) <= 1

		globalArenaRooms().LeaveSession(w)
		st.Room = nil
		st.Queued = false

		out = append(out, outboundPacket{
			Name:    "pvp_leave_seat_noti",
			Kind:    0,
			ID:      protocol.NotiPvPSeatState,
			Payload: protocol.EncodePvPSeatStateNoti(roomID, gameMode, []protocol.PvPSeatUpdate{{SeatIdx: leaveSeat, State: 0, ActorID: protocol.PvPEmptySeatActorID}}),
		})
		if roomEmpty {
			out = append(out, outboundPacket{
				Name:    "pvp_room_closed_noti",
				Kind:    0,
				ID:      protocol.NotiPvPRoomState,
				Payload: protocol.EncodePvPRoomStateNoti(roomID, protocol.PvPRoomStateClosed, 0, mapIdx, gameMode, extra),
			})
		}
	}
	if includeReturnToTown {
		out = append(out, w.arenaReturnToTownPackets()...)
	}
	return out
}

func (w *worldSession) buildPvPRoomInfo(room *arenaActiveRoom) protocol.PvPRoomInfo {
	return buildPvPRoomInfoFromRoom(room, w.role.WireID)
}

func (w *worldSession) awardArenaItems(gold, stamps uint32, rawFrame []byte, reason string) *outboundPacket {
	if (gold == 0 && stamps == 0) || w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var eventKey string
	if len(rawFrame) > 0 {
		eventKey = fmt.Sprintf("arena-reward:%d:%s:%x", w.role.ID, reason, sha256.Sum256(rawFrame))
	} else {
		var startNano int64
		if st := w.arenaState(); st.Room != nil && !st.Room.StartedAt.IsZero() {
			startNano = st.Room.StartedAt.UnixNano()
		}
		eventKey = fmt.Sprintf("arena-reward:%d:%s:%d", w.role.ID, reason, startNano)
	}
	var updRows [][protocol.CurrentItemRecordSize]byte
	saved, _, applied, err := w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-arena-reward-v2", func(current storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		bag, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, nil, err
		}
		if gold > 0 {
			if uint64(bag.Gold)+uint64(gold) > math.MaxUint32 {
				bag.Gold = math.MaxUint32
			} else {
				bag.Gold += gold
			}
			updRows = append(updRows, protocol.OrdinaryItem(inventory.GoldSlot, inventory.GoldTemplate, bag.Gold))
		}
		if stamps > 0 && w.loot != nil {
			local := w.loot.Catalog
			if updated, slot, aerr := bag.Add(local, w.loot.BagRules, arenaColosseumStampTemplate, stamps); aerr == nil {
				bag = updated
				for _, r := range bag.Rows() {
					if binary.LittleEndian.Uint16(r[0:2]) == slot {
						updRows = append(updRows, r)
						break
					}
				}
			}
		}
		nextState, err := inventory.SaveBag(current.State, bag)
		if err != nil {
			return nil, nil, nil, err
		}
		recJSON, _ := json.Marshal(map[string]any{"reason": reason, "gold": gold, "stamps": stamps})
		return nextState, recJSON, nil, nil
	})
	if err != nil || !applied || len(updRows) == 0 {
		return nil
	}
	saved.WireID = w.role.WireID
	w.role = saved
	upd, gerr := protocol.US224InventoryUpdate(updRows)
	if gerr != nil {
		return nil
	}
	return &outboundPacket{Name: "arena_reward_inventory_sync", Kind: 0, ID: 14, Payload: upd}
}

func (w *worldSession) chargeArenaGold(cost uint32, rawFrame []byte, reason string) (*outboundPacket, bool) {
	if cost == 0 {
		return nil, true
	}
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	eventKey := fmt.Sprintf("arena-charge:%d:%s:%x", w.role.ID, reason, sha256.Sum256(rawFrame))
	if len(rawFrame) == 0 {
		eventKey = fmt.Sprintf("arena-charge:%d:%s:%d", w.role.ID, reason, time.Now().UnixNano())
	}
	var afterGold uint32
	var insufficient bool
	saved, _, applied, err := w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-arena-charge-v1", func(current storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		bag, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, nil, err
		}
		if bag.Gold < cost {
			insufficient = true
			return nil, nil, nil, fmt.Errorf("insufficient gold")
		}
		bag.Gold -= cost
		afterGold = bag.Gold
		nextState, err := inventory.SaveBag(current.State, bag)
		if err != nil {
			return nil, nil, nil, err
		}
		return nextState, json.RawMessage(`{}`), nil, nil
	})
	if err != nil || insufficient || !applied {
		return nil, false
	}
	saved.WireID = w.role.WireID
	w.role = saved
	upd, gerr := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{
		protocol.OrdinaryItem(inventory.GoldSlot, inventory.GoldTemplate, afterGold),
	})
	if gerr != nil {
		return nil, true
	}
	return &outboundPacket{Name: "arena_gold_charge_sync", Kind: 0, ID: 14, Payload: upd}, true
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

func isBlankOrGarbledRoomName(name string) bool {
	if name == "" {
		return true
	}
	for _, r := range name {
		if r != '?' {
			return false
		}
	}
	return true
}

func (w *worldSession) handleMakePvPRoom(p []byte) ([]outboundPacket, error) {
	return w.handleMakePvPRoomWithAck(protocol.CmdMakePvPRoom, p)
}

func (w *worldSession) handleMakePvPRoomWithAck(ackID uint16, p []byte) ([]outboundPacket, error) {
	if !w.arenaMatchAllowed() {
		return arenaRefusal(ackID), nil
	}
	req, err := protocol.DecodeMakePvPRoomRequest(p)
	if err != nil {
		// Preserve Free PvP mode rather than silently converting malformed requests to Arcade AI.
		req = protocol.MakePvPRoomRequest{Name: "Arena Room", MapIndex: protocol.DefaultPvPMapIndex, RoomType: 0}
	}
	mapIdx := protocol.SanitizePvPMapIndex(req.MapIndex)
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
	if mode == protocol.PvPModePractice && req.MapIndex == 0 {
		mapIdx = protocol.PracticeDefaultPvPMapIndex
	} else if (mode == protocol.PvPModeHiddenAPC || mode == protocol.PvPModeArcadeAI) && req.MapIndex == 0 {
		mapIdx = pickRandomPvPMapIndex(w.arenaState())
	}
	name := strings.TrimSpace(req.Name)
	if isBlankOrGarbledRoomName(name) {
		if mode == protocol.PvPModePractice {
			name = "Practice"
		} else {
			name = "Arena Room"
		}
	}
	diff := req.ArcadeDifficulty
	if mode == protocol.PvPModeArcadeAI && diff == 0 {
		diff = 1
	}
	room := globalArenaRooms().Create(w, &arenaActiveRoom{
		Name:             name,
		MapIndex:         mapIdx,
		GameMode:         mode,
		MaxUsers:         maxUsers,
		State:            0,
		TeamMode:         1,
		ArcadeDifficulty: diff,
		StartedAt:        time.Now(),
	})
	w.arenaState().Room = room
	w.arenaState().Queued = false
	info := w.buildPvPRoomInfo(room)
	return []outboundPacket{
		{Name: "pvp_make_room_ack", Kind: 1, ID: ackID, Payload: []byte{1}},
		{Name: "pvp_room_info", Kind: 0, ID: protocol.NotiPvPRoomInfo, Payload: protocol.EncodePvPRoomInfoNoti([]protocol.PvPRoomInfo{info})},
	}, nil
}

func (w *worldSession) handleAPCPvPStart(p []byte) ([]outboundPacket, error) {
	if !w.arenaMatchAllowed() {
		return arenaRefusal(protocol.CmdAPCPvPStart), nil
	}
	req, err := protocol.DecodeAPCPvPStartRequest(p)
	if err == nil {
		st := w.arenaState()
		if st.Room == nil {
			st.Room = &arenaActiveRoom{RoomID: 1, Name: "AI Duel", MapIndex: protocol.DefaultPvPMapIndex, GameMode: protocol.PvPModeHiddenAPC, MaxUsers: 2, State: 1}
		}
		st.Room.State = 1
		st.Room.StartedAt = time.Now()
		st.Room.MissionClaimed = false
		st.Room.ReportedDamage = 0
		st.Room.CurrentAPCIndex = req.AICharIndex
		st.Room.CurrentAPCJob = req.Job
		st.Room.CurrentAPCGrow = req.GrowType
		st.Room.CurrentAPCRP = req.BaseRP
	}
	return []outboundPacket{{Name: "apc_pvp_start_ack", Kind: 1, ID: protocol.CmdAPCPvPStart, Payload: []byte{1}}}, nil
}

func (w *worldSession) handleAPCPvPEnd(cmdID uint16, p []byte) ([]outboundPacket, error) {
	return w.handleAPCPvPEndWithFrame(cmdID, p, p)
}

func (w *worldSession) handleAPCPvPEndWithFrame(cmdID uint16, rawFrame, p []byte) ([]outboundPacket, error) {
	if !w.arenaMatchAllowed() {
		return arenaRefusal(cmdID), nil
	}
	st := w.arenaState()
	if st.Room == nil || st.Room.State != 1 {
		return arenaRefusal(cmdID), nil
	}
	res, err := protocol.DecodeAPCPvPResultRequest(p)
	if err != nil {
		return arenaRefusal(cmdID), nil
	}
	rec := w.loadArenaRecord()
	var winSeat byte
	var rpDelta int
	var expGain, goldReward, stampReward uint32
	outcome := "Draw"
	// Verified from DFO_unpacked.exe (0x142676223..0x14267623e):
	//   body[0] == 1 -> Player Victory
	//   body[0] == 2 -> Player Loss or Draw (distinguished by equal non-zero HP%)
	today := time.Now().Format("2006-01-02")
	switch {
	case res.ResultCode == protocol.APCPvPResultWin:
		winSeat = 0
		rpDelta = arenaWinRPDelta
		expGain = arenaWinPvPExp
		goldReward = arenaWinGold
		stampReward = arenaWinStamps
		rec.Wins++
		rec.WinStreak++
		rec.WeeklyPvPExp += expGain
		if rec.DailyWinDay != today {
			rec.DailyWinDay = today
			rec.DailyWins = 0
		}
		rec.DailyWins++
		if rec.ColosseumActive {
			rec.ColosseumWins++
			rec.ColosseumPoints += 100
		}
		outcome = "Victory"
	case res.ResultCode == protocol.APCPvPResultLossOrDraw && res.PlayerHPPercent == res.APCHPPercent && res.PlayerHPPercent > 0:
		winSeat = 2
		rpDelta = arenaDrawRPDelta
		expGain = arenaDrawPvPExp
		goldReward = arenaLossGold
		stampReward = arenaLossStamps
		outcome = "Draw"
	default:
		winSeat = 1
		rpDelta = arenaLossRPDelta
		expGain = arenaLossPvPExp
		goldReward = arenaLossGold
		stampReward = arenaLossStamps
		rec.Losses++
		rec.WinStreak = 0
		if rec.ColosseumActive {
			rec.ColosseumLosses++
		}
		outcome = "Defeat"
	}
	rec.RP = applyArenaRPDelta(rec.RP, rpDelta)
	rec.PvPExp += expGain
	rec.Grade = computePvPGradeFromExp(rec.PvPExp)
	st.Room.State = 0
	w.saveArenaRecord(rec)

	invPkt := w.awardArenaItems(goldReward, stampReward, rawFrame, strings.ToLower(outcome))
	var kills, deaths uint32
	switch winSeat {
	case 0:
		kills = 1
	case 1:
		deaths = 1
	}
	endNoti := protocol.EncodeEndPvPNoti(winSeat, expGain, rec.Grade, rec.PvPExp, []protocol.PvPEndPlayerResult{{
		ActorID:    w.role.WireID,
		CharID:     uint32(w.role.ID),
		Team:       0,
		Grade:      rec.Grade,
		RPDelta:    uint32(rpDelta),
		NewRP:      rec.RP,
		ExpGain:    expGain,
		Wins:       rec.Wins,
		Losses:     rec.Losses,
		Kills:      kills,
		Deaths:     deaths,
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
	if invPkt != nil {
		out = append(out, *invPkt)
	}
	missionDeltas := map[uint16]uint32{300: 1}
	if winSeat == 0 {
		missionDeltas[100] = 1
		missionDeltas[101] = 1
		missionDeltas[102] = 1
		missionDeltas[202] = 1
		missionDeltas[203] = 1
		missionDeltas[302] = 1
		missionDeltas[304] = 1
	}
	if st.Room.ReportedDamage == 0 {
		dmg := uint32(150)
		if winSeat == 0 {
			dmg = 350
		}
		missionDeltas[103] = dmg
		missionDeltas[301] = dmg
	}
	out = append(out, w.advanceArenaMissions(missionDeltas, stampReward, rawFrame, time.Now())...)
	if winSeat == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out = append(out, w.onAdventurePvPWin(ctx, time.Now())...)
		out = append(out, w.checkTitleBookServerConditions(ctx)...)
	}
	if n := w.arenaNotice(fmt.Sprintf("AI Duel %s! RP %+d -> %d | %dW/%dL | +%d Gold", outcome, rpDelta, rec.RP, rec.Wins, rec.Losses, goldReward)); n != nil {
		out = append(out, *n)
	}
	return out, nil
}

func (w *worldSession) handleArcadeRoundInfo(p []byte) ([]outboundPacket, error) {
	return w.handleArcadeRoundInfoWithFrame(p, p)
}

func (w *worldSession) handleArcadeRoundInfoWithFrame(rawFrame, p []byte) ([]outboundPacket, error) {
	if !w.arenaMatchAllowed() {
		return arenaRefusal(protocol.CmdArcadeModePvPRoundInfo), nil
	}
	st := w.arenaState()
	if st.Room == nil {
		return arenaRefusal(protocol.CmdArcadeModePvPRoundInfo), nil
	}
	req, err := protocol.DecodeArcadeRoundInfoRequest(p)
	if err != nil {
		return arenaRefusal(protocol.CmdArcadeModePvPRoundInfo), nil
	}
	// 0x142675050: EventType == 0 is round start / abort — acknowledge without mutating record.
	if req.EventType == 0 {
		return []outboundPacket{{Name: "arcade_round_info_ack", Kind: 1, ID: protocol.CmdArcadeModePvPRoundInfo, Payload: []byte{1}}}, nil
	}
	// DFO.exe (0x1426751d0 / 0x142675260) always sends CMD 1279 (MaxRound=0)
	// right before CMD 1263/1264 in Hidden APC 1v1 (GameMode=9). Do not mutate
	// record or grant rewards here so Hidden APC matches are settled once by CMD 1263/1264.
	if st.Room.GameMode == protocol.PvPModeHiddenAPC || req.MaxRound == 0 {
		return []outboundPacket{{Name: "arcade_round_info_ack", Kind: 1, ID: protocol.CmdArcadeModePvPRoundInfo, Payload: []byte{1}}}, nil
	}
	roundKey := fmt.Sprintf("%d:%d", st.Room.StartedAt.UnixNano(), req.RoundNum)
	rec := w.loadArenaRecord()
	if rec.LastArcadeRoundKey == roundKey {
		return []outboundPacket{
			{Name: "arcade_round_info_ack", Kind: 1, ID: protocol.CmdArcadeModePvPRoundInfo, Payload: []byte{1}},
			{Name: "pvp_record_after_round", Kind: 0, ID: protocol.NotiPvPRecord, Payload: protocol.EncodePvPRecordNoti(rec.toWire())},
		}, nil
	}
	rec.LastArcadeRoundKey = roundKey
	var invPkt *outboundPacket
	won := req.WinFlag == 1
	if won {
		rec.Wins++
		rec.WinStreak++
		rec.RP = applyArenaRPDelta(rec.RP, 5)
		rec.PvPExp += arenaArcadeRoundPvPExp
		if req.RoundNum > rec.ArcadeBestRound {
			rec.ArcadeBestRound = req.RoundNum
		}
		rec.Grade = computePvPGradeFromExp(rec.PvPExp)
		w.saveArenaRecord(rec)
		invPkt = w.awardArenaItems(10000, arenaArcadeRoundStamps, rawFrame, fmt.Sprintf("arcade-r%d", req.RoundNum))
	} else {
		rec.Losses++
		rec.WinStreak = 0
		w.saveArenaRecord(rec)
	}
	out := []outboundPacket{
		{Name: "arcade_round_info_ack", Kind: 1, ID: protocol.CmdArcadeModePvPRoundInfo, Payload: []byte{1}},
		{Name: "pvp_record_after_round", Kind: 0, ID: protocol.NotiPvPRecord, Payload: protocol.EncodePvPRecordNoti(rec.toWire())},
	}
	if invPkt != nil {
		out = append(out, *invPkt)
	}
	if won {
		out = append(out, w.advanceArenaMissions(map[uint16]uint32{
			100: 1, 102: 1, 202: 1, 203: 1, 300: 1, 302: 1, 103: 200, 301: 200,
		}, arenaArcadeRoundStamps, rawFrame, time.Now())...)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out = append(out, w.onAdventurePvPWin(ctx, time.Now())...)
		out = append(out, w.checkTitleBookServerConditions(ctx)...)
	}
	return out, nil
}

func (w *worldSession) handleRequestIntegratedMatching(p []byte) ([]outboundPacket, error) {
	if !w.arenaMatchAllowed() {
		return arenaRefusal(protocol.CmdRequestIntegratedMatching), nil
	}
	var req protocol.RequestIntegratedMatching
	if decoded, err := protocol.DecodeRequestIntegratedMatching(p); err == nil {
		req = decoded
	}
	// Query branch (0, 0): return 12-byte ACK only without spawning a room.
	if req.MatchType == 0 && req.SubMode == 0 {
		return []outboundPacket{
			{Name: "integrated_matching_query_ack", Kind: 1, ID: protocol.CmdRequestIntegratedMatching, Payload: protocol.EncodeRequestIntegratedMatchingAck(0, 0)},
		}, nil
	}
	st := w.arenaState()
	st.Queued = true
	st.MatchTyp = req.MatchType
	st.SubMode = req.SubMode

	// Do NOT emit unsolicited NOTI 41 / NOTI 446 here: DFO.exe only populates
	// CNPVPArcadeSystem opponent state when the client itself initiates CMD 50
	// (Hidden APC RoomType=2 via TriggerHiddenAPC 0x1426752f0, or Arcade RoomType=3).
	// Emitting NOTI 41 from CMD 512 traps DFO.exe permanently on the dimmed State 4 screen.
	out := []outboundPacket{
		{Name: "integrated_matching_ack", Kind: 1, ID: protocol.CmdRequestIntegratedMatching, Payload: protocol.EncodeRequestIntegratedMatchingAck(req.MatchType, req.SubMode)},
		{Name: "integrated_matching_state", Kind: 0, ID: protocol.NotiIntegrateMatchingState, Payload: protocol.EncodeIntegrateMatchingStateNoti(1)},
	}
	if n := w.arenaNotice("Matching queued. For instant solo duel, use RankPvP (1v1) or Arcade mode."); n != nil {
		out = append(out, *n)
	}
	return out, nil
}

func (w *worldSession) handleCancelIntegratedMatching(_ []byte) ([]outboundPacket, error) {
	if !w.arenaMatchAllowed() {
		return arenaRefusal(protocol.CmdCancelIntegratedMatching), nil
	}
	w.arenaState().Queued = false
	return []outboundPacket{
		{Name: "cancel_integrated_matching_ack", Kind: 1, ID: protocol.CmdCancelIntegratedMatching, Payload: []byte{1}},
		{Name: "integrated_matching_state_cancel", Kind: 0, ID: protocol.NotiIntegrateMatchingState, Payload: protocol.EncodeIntegrateMatchingStateNoti(0)},
	}, nil
}

func (w *worldSession) livePvPChannelCounts() []protocol.PvPChannelOccupancy {
	var ch71, ch72 uint32
	if w != nil && w.hub != nil {
		w.hub.mu.Lock()
		for sess := range w.hub.bySession {
			if sess == nil || sess.role.ID == 0 {
				continue
			}
			switch sess.channelType {
			case 8:
				ch71++
			case 13:
				ch72++
			}
		}
		w.hub.mu.Unlock()
	} else if w != nil && w.role.ID != 0 {
		switch w.channelType {
		case 8:
			ch71 = 1
		case 13:
			ch72 = 1
		}
	}
	return []protocol.PvPChannelOccupancy{
		{ChannelID: 71, CurUsers: ch71, MaxUsers: 300},
		{ChannelID: 72, CurUsers: ch72, MaxUsers: 300},
	}
}

func (w *worldSession) handlePvPChannelInfo(_ []byte) ([]outboundPacket, error) {
	rec := w.loadArenaRecord()
	return []outboundPacket{
		{
			Name:    "pvp_channel_info_ack",
			Kind:    1,
			ID:      protocol.CmdPvPChannelInfo,
			Payload: protocol.EncodePvPChannelInfoAck(rec.RP, w.livePvPChannelCounts()),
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

// handleIntegrateMatchPvPScore handles CMD 374 (0x1432d6e42 / ACK 0x144e52810).
func (w *worldSession) handleIntegrateMatchPvPScore(p []byte) ([]outboundPacket, error) {
	targetActor, err := protocol.DecodeIntegrateMatchPvPScoreRequest(p)
	if err != nil {
		return arenaRefusal(protocol.CmdIntegrateMatchPvPScore), nil
	}
	rec := w.loadArenaRecord().toWire()
	if targetActor == 0 {
		targetActor = w.role.WireID
	} else if peer := w.worldHub().LookupByActor(targetActor); peer != nil && peer != w {
		rec = peer.loadArenaRecord().toWire()
	} else if ai, ok := w.lookupTownAI(targetActor); ok && ai != nil {
		aiExp := uint32(ai.Level) * 2500
		aiWins := uint32(8 + int(ai.Level)/4)
		aiLosses := uint32(3 + int(ai.Level)%5)
		rec = protocol.PvPRecord{
			Wins:      aiWins,
			Losses:    aiLosses,
			RP:        uint32(1100 + int(ai.Level)*5),
			PvPExp:    aiExp,
			Grade:     protocol.PvPGradeFromExp(aiExp),
			WinStreak: uint32(ai.ActorID % 5),
			PlayCount: protocol.PvPRankedPlayCount(aiWins, aiLosses),
		}
	}
	return []outboundPacket{
		{Name: "integrate_match_pvp_score_ack", Kind: 1, ID: protocol.CmdIntegrateMatchPvPScore, Payload: protocol.EncodeIntegrateMatchPvPScoreAck(targetActor, rec)},
	}, nil
}

func (w *worldSession) handlePvPSimpleAck(cmdID uint16, p []byte) ([]outboundPacket, error) {
	return w.handlePvPSimpleAckWithFrame(cmdID, p, p)
}

func (w *worldSession) handlePvPSimpleAckWithFrame(cmdID uint16, rawFrame, p []byte) ([]outboundPacket, error) {
	if cmdID == protocol.CmdPvPSkillTutorialComplete {
		return nil, nil
	}
	if cmdID == protocol.CmdArcadePvPDataCopy {
		// DFO.exe sends CMD 1260 from both Arena and normal towns (0x14265adc7)
		// with no ACK 1260 handler. Outside Arena, emit only NOTI 1222 so
		// PvPSkillMgr is updated without overwriting pve_sm via NOTI 1223.
		if w != nil && w.characters != nil && w.role.ID != 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			key := fmt.Sprintf("pvp-copy:%d:%x", w.role.ID, sha256.Sum256(rawFrame))
			if saved, _, err := w.characters.CopyPvEToPvPSkills(ctx, w.role, key); err == nil {
				saved.WireID = w.role.WireID
				w.role = saved
				if w.isArenaSession() {
					if out, serr := appendPvPSkillSyncPackets(nil, w, w.characters, saved, "pvp_skills_copied_noti"); serr == nil && len(out) > 0 {
						out = append(out, statusRecalcPacket("pvp_skills_copied_status_recalculated"))
						return out, nil
					}
				} else if binBody, berr := w.characters.EntryPvPSkillsBinary(saved); berr == nil && len(binBody) > 0 {
					return []outboundPacket{{Name: "pvp_skills_copied_binary_noti", Kind: 0, ID: protocol.NotiPvPSkillBinary, Payload: binBody}}, nil
				}
			}
		}
		return nil, nil
	}

	ackless := cmdID == protocol.CmdSetPvPSeatState ||
		cmdID == protocol.CmdSetPvPTeamMode ||
		cmdID == protocol.CmdSetPvPMapIndex ||
		cmdID == protocol.CmdCompleteLoadPvP ||
		cmdID == protocol.CmdConnectP2PPvP ||
		cmdID == protocol.CmdIntegrateMatchingDirectComplete ||
		cmdID == protocol.CmdIntegrateMatchingModeChange ||
		cmdID == protocol.CmdPvPMissionArcadeMode ||
		cmdID == protocol.CmdPvPMissionUserData

	if !w.arenaMatchAllowed() {
		if ackless {
			return nil, nil
		}
		return arenaRefusal(cmdID), nil
	}

	switch cmdID {
	case protocol.CmdEnterPvPRoom:
		st := w.arenaState()
		var roomID uint16
		if len(p) >= 2 {
			roomID = binary.LittleEndian.Uint16(p[:2])
		}
		var room *arenaActiveRoom
		var joinedPeers []*worldSession
		if roomID > 0 {
			if joined, peers, ok := globalArenaRooms().Join(w, roomID); ok {
				room = joined
				joinedPeers = peers
			}
		}
		if room == nil {
			room = globalArenaRooms().Create(w, &arenaActiveRoom{
				Name:             "AI Duel",
				MapIndex:         protocol.DefaultPvPMapIndex,
				GameMode:         protocol.PvPModeArcadeAI,
				MaxUsers:         2,
				TeamMode:         1,
				ArcadeDifficulty: 1,
				StartedAt:        time.Now(),
			})
		}
		st.Room = room
		var seatPairs [8][2]byte
		for i := 0; i < 8; i++ {
			seatPairs[i] = [2]byte{room.Ready[i], byte(i % 2)}
		}
		info := w.buildPvPRoomInfo(room)
		roomInfoPkt := outboundPacket{Name: "pvp_enter_room_info", Kind: 0, ID: protocol.NotiPvPRoomInfo, Payload: protocol.EncodePvPRoomInfoNoti([]protocol.PvPRoomInfo{info})}
		for _, peer := range joinedPeers {
			if peer != nil && peer != w {
				globalWorldHub().pushPackets(peer, []outboundPacket{roomInfoPkt})
			}
		}
		return []outboundPacket{
			{Name: "pvp_enter_room_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeEnterPvPRoomAck(seatPairs)},
			roomInfoPkt,
		}, nil

	case protocol.CmdRequestMatch:
		var roomID uint32
		if r := w.arenaState().Room; r != nil {
			roomID = uint32(r.RoomID)
		}
		return []outboundPacket{
			{Name: "pvp_request_match_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeRequestMatchAck(0, roomID)},
		}, nil

	case protocol.CmdFairPvPScore:
		targetActor := w.role.WireID
		if len(p) >= 2 {
			if reqActor := binary.LittleEndian.Uint16(p[:2]); reqActor != 0 {
				targetActor = reqActor
			}
		}
		rec := w.loadArenaRecord().toWire()
		if peer := w.worldHub().LookupByActor(targetActor); peer != nil && peer != w {
			rec = peer.loadArenaRecord().toWire()
		}
		return []outboundPacket{
			{Name: "fair_pvp_score_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeFairPvPScoreAck(targetActor, rec)},
		}, nil

	case protocol.CmdExpandEquipSlotFlagUpdate:
		flag := byte(0)
		if len(p) >= 1 {
			flag = p[0]
		}
		return []outboundPacket{
			{Name: "expand_equip_slot_flag_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeExpandEquipSlotFlagAck(flag)},
		}, nil

	case protocol.CmdPvPDailyWinCount:
		rec := w.loadArenaRecord()
		today := time.Now().Format("2006-01-02")
		dailyWins := uint32(0)
		if rec.DailyWinDay == today {
			dailyWins = rec.DailyWins
		}
		return []outboundPacket{
			{Name: "pvp_daily_win_count_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodePvPDailyWinCountAck(dailyWins)},
		}, nil

	case protocol.CmdChangePvPPrivateToNormal:
		return []outboundPacket{
			{Name: "pvp_private_to_normal_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeChangePvPPrivateToNormalAck(0)},
		}, nil

	case protocol.CmdMatchingDungeonExit:
		st := w.arenaState()
		out := []outboundPacket{
			{Name: "pvp_matching_exit_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
		}
		if st.Room != nil {
			out = append(out, w.leaveArenaRoomPackets(0xff, true)...)
		} else {
			st.Queued = false
			out = append(out, outboundPacket{Name: "pvp_matching_exit_state_idle", Kind: 0, ID: protocol.NotiIntegrateMatchingState, Payload: protocol.EncodeIntegrateMatchingStateNoti(0)})
		}
		return out, nil

	case protocol.CmdPvPSeasonReward:
		rec := w.loadArenaRecord()
		out := []outboundPacket{
			{Name: "pvp_season_reward_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
		}
		if !rec.SeasonRewardClaimed {
			rec.SeasonRewardClaimed = true
			w.saveArenaRecord(rec)
			if invPkt := w.awardArenaItems(0, arenaSeasonRewardStamps, rawFrame, "season-reward"); invPkt != nil {
				out = append(out, *invPkt)
			}
		}
		return out, nil

	case protocol.CmdSetPvPSeatState:
		if len(p) >= 2 && w.arenaState().Room != nil {
			seatIdx, openState := p[0], p[1]
			if openState == 0xFE {
				return w.leaveArenaRoomPackets(seatIdx, true), nil
			}
			if seatIdx < 8 {
				r := w.arenaState().Room
				r.Seats[seatIdx] = openState
				actorID := r.SeatActors[seatIdx]
				if actorID == 0 {
					actorID = protocol.PvPEmptySeatActorID
				}
				seatNoti := outboundPacket{
					Name:    "pvp_seat_state_noti",
					Kind:    0,
					ID:      protocol.NotiPvPSeatState,
					Payload: protocol.EncodePvPSeatStateNoti(r.RoomID, r.GameMode, []protocol.PvPSeatUpdate{{SeatIdx: seatIdx, State: openState, ActorID: actorID}}),
				}
				globalArenaRooms().Broadcast(w, []outboundPacket{seatNoti})
				return []outboundPacket{seatNoti}, nil
			}
		}
		return nil, nil

	case protocol.CmdSetPvPReadyState:
		ready := byte(0)
		if len(p) >= 1 {
			ready = p[0]
		}
		if w.arenaState().Room != nil {
			w.arenaState().Room.Ready[0] = ready
		}
		return []outboundPacket{
			{Name: "pvp_ready_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
			{Name: "pvp_ready_noti", Kind: 0, ID: protocol.NotiPvPReadyState, Payload: protocol.EncodePvPReadyStateNoti(0, ready)},
		}, nil

	case protocol.CmdSetPvPTeamMode:
		if r := w.arenaState().Room; r != nil {
			if len(p) >= 1 {
				r.TeamMode = p[0]
			}
			seats := []protocol.PvPSeatUpdate{{SeatIdx: 0, State: 1, ActorID: w.role.WireID}}
			return []outboundPacket{
				{Name: "pvp_team_mode_seat_noti", Kind: 0, ID: protocol.NotiPvPSeatState, Payload: protocol.EncodePvPSeatStateNoti(r.RoomID, r.GameMode, seats)},
				{Name: "pvp_team_mode_state_noti", Kind: 0, ID: protocol.NotiPvPRoomState, Payload: protocol.EncodePvPRoomStateNoti(r.RoomID, wireRoomState(r), 0, protocol.SanitizePvPMapIndex(r.MapIndex), r.GameMode, arcadeExtraOfRoom(r))},
			}, nil
		}
		return nil, nil

	case protocol.CmdSetPvPMapIndex:
		if r := w.arenaState().Room; r != nil {
			if len(p) >= 2 {
				rawIdx := binary.LittleEndian.Uint16(p[:2])
				sanitized := protocol.SanitizePvPMapIndex(rawIdx)
				if r.GameMode == protocol.PvPModePractice && sanitized == 0 && rawIdx >= protocol.MaxPvPMapIndex {
					sanitized = protocol.PracticeDefaultPvPMapIndex
				}
				r.MapIndex = sanitized
			}
			if r.GameMode == protocol.PvPModePractice {
				// Practice Start transitions PvPStage to State 10 purely client-side,
				// leaving r.State == 0. Emitting NOTI 42 (state=1) here triggers an
				// unsolicited CMD 53 (ready=0) and/or kicks the player back to State 1.
				return nil, nil
			}
			return []outboundPacket{
				{Name: "pvp_map_state_noti", Kind: 0, ID: protocol.NotiPvPRoomState, Payload: protocol.EncodePvPRoomStateNoti(r.RoomID, wireRoomState(r), 0, protocol.SanitizePvPMapIndex(r.MapIndex), r.GameMode, arcadeExtraOfRoom(r))},
			}, nil
		}
		return nil, nil

	case protocol.CmdCompleteLoadPvP:
		mode := protocol.PvPModeArcadeAI
		mapIdx := protocol.DefaultPvPMapIndex
		if r := w.arenaState().Room; r != nil {
			r.State = 1
			r.StartedAt = time.Now()
			r.ReportedDamage = 0
			mode = r.GameMode
			mapIdx = protocol.SanitizePvPMapIndex(r.MapIndex)
		}
		return []outboundPacket{
			{Name: "pvp_complete_load_noti", Kind: 0, ID: protocol.NotiCompleteLoadPvP, Payload: protocol.EncodeCompleteLoadPvPNoti(w.role.WireID)},
			{Name: "pvp_start_noti", Kind: 0, ID: protocol.NotiStartPvP, Payload: protocol.EncodeStartPvPNoti(byte(mapIdx), mode)},
		}, nil

	case protocol.CmdConnectP2PPvP:
		return []outboundPacket{
			{Name: "pvp_connect_p2p_noti", Kind: 0, ID: protocol.NotiConnectP2PPvP, Payload: protocol.EncodeConnectP2PPvPNoti()},
		}, nil

	case protocol.CmdDiePvPCharacter, protocol.CmdPvPTimeOut:
		deadSeat := byte(1)
		killerSeat := byte(0)
		if len(p) >= 1 && p[0] < 8 {
			deadSeat = p[0]
			if deadSeat == 0 {
				killerSeat = 1
			}
		}
		out := []outboundPacket{
			{Name: "pvp_die_or_timeout_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
			{Name: "pvp_die_noti", Kind: 0, ID: protocol.NotiDiePvPCharacter, Payload: protocol.EncodeDiePvPCharacterNoti(deadSeat, killerSeat)},
		}
		if r := w.arenaState().Room; r != nil && r.State == 1 {
			r.State = 0
			rec := w.loadArenaRecord()
			winSeat := killerSeat
			var rpDelta int
			var expGain, goldReward, stampReward uint32
			if r.GameMode != protocol.PvPModePractice {
				today := time.Now().Format("2006-01-02")
				if winSeat == 0 {
					rpDelta = arenaWinRPDelta
					expGain = arenaWinPvPExp
					goldReward = arenaWinGold
					stampReward = arenaWinStamps
					rec.Wins++
					rec.WinStreak++
					rec.WeeklyPvPExp += expGain
					if rec.DailyWinDay != today {
						rec.DailyWinDay = today
						rec.DailyWins = 0
					}
					rec.DailyWins++
				} else {
					rpDelta = arenaLossRPDelta
					expGain = arenaLossPvPExp
					goldReward = arenaLossGold
					stampReward = arenaLossStamps
					rec.Losses++
					rec.WinStreak = 0
				}
				rec.RP = applyArenaRPDelta(rec.RP, rpDelta)
				rec.PvPExp += expGain
				rec.Grade = computePvPGradeFromExp(rec.PvPExp)
				w.saveArenaRecord(rec)
			}
			var kills, deaths uint32
			switch winSeat {
			case 0:
				kills = 1
			case 1:
				deaths = 1
			}
			out = append(out,
				outboundPacket{Name: "pvp_end_noti", Kind: 0, ID: protocol.NotiEndPvP, Payload: protocol.EncodeEndPvPNoti(winSeat, expGain, rec.Grade, rec.PvPExp, []protocol.PvPEndPlayerResult{{
					ActorID:    w.role.WireID,
					CharID:     uint32(w.role.ID),
					Grade:      rec.Grade,
					RPDelta:    uint32(rpDelta),
					ExpGain:    expGain,
					Wins:       rec.Wins,
					Losses:     rec.Losses,
					Kills:      kills,
					Deaths:     deaths,
					NewRP:      rec.RP,
					GoldReward: goldReward,
				}})},
				outboundPacket{Name: "pvp_record_update", Kind: 0, ID: protocol.NotiPvPRecord, Payload: protocol.EncodePvPRecordNoti(rec.toWire())},
				outboundPacket{Name: "pvp_end_result_noti", Kind: 0, ID: protocol.NotiEndPvPResult, Payload: nil},
			)
			if r.GameMode != protocol.PvPModePractice {
				if invPkt := w.awardArenaItems(goldReward, stampReward, rawFrame, "free-pvp-end"); invPkt != nil {
					out = append(out, *invPkt)
				}
				missionDeltas := map[uint16]uint32{300: 1}
				if winSeat == 0 {
					missionDeltas[100] = 1
					missionDeltas[101] = 1
					missionDeltas[102] = 1
					missionDeltas[202] = 1
					missionDeltas[203] = 1
					missionDeltas[302] = 1
					missionDeltas[304] = 1
				}
				if r.ReportedDamage == 0 {
					dmg := uint32(150)
					if winSeat == 0 {
						dmg = 350
					}
					missionDeltas[103] = dmg
					missionDeltas[301] = dmg
				}
				out = append(out, w.advanceArenaMissions(missionDeltas, stampReward, rawFrame, time.Now())...)
			}
		}
		return out, nil

	case protocol.CmdEndPvPResult:
		out := []outboundPacket{
			{Name: "pvp_end_result_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
		}
		if r := w.arenaState().Room; r != nil {
			r.State = 0
			if r.GameMode == protocol.PvPModeHiddenAPC || r.GameMode == protocol.PvPModeArcadeAI || w.channelType == 8 {
				// Do not emit NOTI 42 (PvPRoomStateWaiting=1) before leaving:
				// DFO.exe Noti42 calls PvPStage::SetState(1,0) -> GetPvPRoomUI()->Show(true),
				// and neither SetMyRoom(NULL) nor PvPStage::OnLeave hides that window.
				out = append(out, w.leaveArenaRoomPackets(0xff, true)...)
			} else {
				mapIdx := protocol.SanitizePvPMapIndex(r.MapIndex)
				extra := arcadeExtraOfRoom(r)
				waitingNoti := outboundPacket{
					Name:    "pvp_end_result_room_waiting",
					Kind:    0,
					ID:      protocol.NotiPvPRoomState,
					Payload: protocol.EncodePvPRoomStateNoti(r.RoomID, protocol.PvPRoomStateWaiting, 0, mapIdx, r.GameMode, extra),
				}
				out = append(out, waitingNoti)
				globalArenaRooms().Broadcast(w, []outboundPacket{waitingNoti})
				rec := w.loadArenaRecord()
				out = append(out, outboundPacket{Name: "pvp_end_result_record", Kind: 0, ID: protocol.NotiPvPRecord, Payload: protocol.EncodePvPRecordNoti(rec.toWire())})
			}
		} else {
			out = append(out, w.arenaReturnToTownPackets()...)
		}
		return out, nil

	case protocol.CmdColosseumPurchaseTicket:
		goldPkt, ok := w.chargeArenaGold(arenaColosseumTicketGold, rawFrame, "colosseum-ticket")
		if !ok {
			return arenaRefusal(cmdID), nil
		}
		rec := w.loadArenaRecord()
		if rec.ColosseumTickets < 255 {
			rec.ColosseumTickets++
		}
		rec.ColosseumActive = true
		w.saveArenaRecord(rec)
		out := []outboundPacket{
			{Name: "colosseum_purchase_ticket_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
			{Name: "colosseum_context_noti", Kind: 0, ID: protocol.NotiPvPColosseumContext, Payload: protocol.EncodePvPColosseumContextNoti(w.role.WireID, 1, rec.ColosseumWins, rec.ColosseumLosses, rec.ColosseumTickets, rec.ColosseumPoints)},
		}
		if goldPkt != nil {
			out = append(out, *goldPkt)
		}
		return out, nil

	case protocol.CmdColosseumUpdateReward:
		rec := w.loadArenaRecord()
		var active byte
		if rec.ColosseumActive {
			active = 1
		}
		rows := [][3]uint32{{arenaColosseumStampTemplate, uint32(max(int(rec.ColosseumWins), 1)), 0}}
		return []outboundPacket{
			{Name: "colosseum_update_reward_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
			{Name: "colosseum_context_noti", Kind: 0, ID: protocol.NotiPvPColosseumContext, Payload: protocol.EncodePvPColosseumContextNoti(w.role.WireID, active, rec.ColosseumWins, rec.ColosseumLosses, rec.ColosseumTickets, rec.ColosseumPoints)},
			{Name: "colosseum_reward_noti", Kind: 0, ID: protocol.NotiPvPColosseumReward, Payload: protocol.EncodePvPColosseumRewardNoti(rows)},
		}, nil

	case protocol.CmdIntegrateMatchingDirectComplete:
		st := w.arenaState()
		if st.Queued && st.Room != nil {
			info := w.buildPvPRoomInfo(st.Room)
			return []outboundPacket{
				{Name: "integrated_matching_direct_complete", Kind: 0, ID: protocol.NotiMatchingComplete, Payload: protocol.EncodeMatchingCompleteNoti(st.MatchTyp, byte(st.SubMode))},
				{Name: "pvp_direct_match_room", Kind: 0, ID: protocol.NotiPvPRoomInfo, Payload: protocol.EncodePvPRoomInfoNoti([]protocol.PvPRoomInfo{info})},
			}, nil
		}
		return nil, nil

	case protocol.CmdIntegrateMatchingModeChange:
		if len(p) >= 3 {
			st := w.arenaState()
			st.MatchTyp = p[0]
			st.SubMode = binary.LittleEndian.Uint16(p[1:3])
		}
		return nil, nil

	case protocol.CmdPvPMissionArcadeMode:
		r := w.arenaState().Room
		if r == nil || r.MissionClaimed {
			return nil, nil
		}
		r.MissionClaimed = true
		var out []outboundPacket
		if invPkt := w.awardArenaItems(0, arenaArcadeClearStamps, rawFrame, "arcade-mission-clear"); invPkt != nil {
			out = append(out, *invPkt)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out = append(out, w.checkTitleBookServerConditions(ctx)...)
		return out, nil

	case protocol.CmdPvPMissionUserData:
		stats, err := protocol.DecodePvPMissionUserDataRequest(p)
		if err != nil || len(stats) == 0 {
			return nil, nil
		}
		deltas := make(map[uint16]uint32)
		r := w.arenaState().Room
		if r != nil && r.GameMode == protocol.PvPModePractice {
			return nil, nil
		}
		for _, stat := range stats {
			if stat.Value == 0 {
				continue
			}
			switch stat.StatType {
			case protocol.PvPMissionStatAttackDamageSum:
				deltas[103] += stat.Value
				deltas[301] += stat.Value
				if r != nil {
					r.ReportedDamage += stat.Value
				}
			case protocol.PvPMissionStatGetHasteSum:
				deltas[303] += stat.Value
			case protocol.PvPMissionStatKillByNoneAttack:
				deltas[305] += stat.Value
			}
		}
		return w.advanceArenaMissions(deltas, 0, rawFrame, time.Now()), nil

	case protocol.CmdCheckPvPPrivateChar:
		return []outboundPacket{{Name: "pvp_check_private_char_ack", Kind: 1, ID: cmdID, Payload: []byte{1, 0}}}, nil

	case protocol.CmdPvPRequestFight:
		out := []outboundPacket{
			{Name: "pvp_request_fight_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
		}
		if r := w.arenaState().Room; r != nil && r.GameMode != protocol.PvPModePractice {
			r.State = 1
			r.StartedAt = time.Now()
			r.ReportedDamage = 0
			out = append(out, outboundPacket{
				Name:    "pvp_request_fight_start_noti",
				Kind:    0,
				ID:      protocol.NotiStartPvP,
				Payload: protocol.EncodeStartPvPNoti(byte(protocol.SanitizePvPMapIndex(r.MapIndex)), r.GameMode),
			})
		}
		return out, nil

	case protocol.CmdPvPRoomForSimulation:
		return w.handleMakePvPRoomWithAck(cmdID, p)

	default:
		return []outboundPacket{{Name: fmt.Sprintf("pvp_cmd_%d_ack", cmdID), Kind: 1, ID: cmdID, Payload: []byte{1}}}, nil
	}
}
