package main

import (
	"context"
	"crypto/rand"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func randomSeed() (uint32, error) {
	var seed uint32
	e := binary.Read(rand.Reader, binary.LittleEndian, &seed)
	return seed, e
}

func (w *worldSession) dungeonGate(p []byte) ([]outboundPacket, error) {
	return w.dungeonGateAt(p, time.Now())
}

func (w *worldSession) ensurePlayerIsAIPartyLeaderPlan() []outboundPacket {
	if !w.hasAIParty() {
		return nil
	}
	changed := false
	if w.hub != nil {
		w.hub.mu.Lock()
		if w.party != nil && isTownAIActorID(w.party.LeaderActor) {
			for i, m := range w.party.Members {
				if !m.IsAI && m.Session == w {
					w.party.Members = append(w.party.Members[:i], w.party.Members[i+1:]...)
					w.party.Members = append([]partyMember{m}, w.party.Members...)
					w.party.LeaderActor = w.role.WireID
					changed = true
					break
				}
			}
		}
		w.hub.mu.Unlock()
	}
	st := w.aiState()
	st.mu.Lock()
	if st.leaderActor != 0 {
		st.leaderActor = 0
		changed = true
	}
	st.mu.Unlock()
	if !changed {
		return nil
	}
	pkts, err := w.townPartyRestorePackets()
	if err != nil {
		return nil
	}
	return pkts
}

func (w *worldSession) dungeonGateAt(p []byte, now time.Time) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("dungeon gate without selected character")
	}
	if w.isArenaSession() {
		return nil, fmt.Errorf("dungeons disabled in arena channel")
	}
	w.wisdomEntryPermit = wisdomEntryPermit{}
	requested, e := protocol.DecodeDungeonGate(p)
	if e != nil {
		return nil, e
	}
	w.spacetimePermit = spacetimeGatePermit{}
	if isSpacetimeRoute(requested) {
		w.halloweenPermit = halloweenGatePermit{}
		leadReset := w.ensurePlayerIsAIPartyLeaderPlan()
		plan, err := w.openSpacetimeGate(requested, now)
		if err != nil || len(leadReset) == 0 {
			return plan, err
		}
		return append(leadReset, plan...), nil
	}
	if isHalloweenForest(requested) {
		leadReset := w.ensurePlayerIsAIPartyLeaderPlan()
		plan, err := w.openHalloweenGate(requested, now)
		if err != nil || len(leadReset) == 0 {
			return plan, err
		}
		return append(leadReset, plan...), nil
	}
	w.halloweenPermit = halloweenGatePermit{}
	if requested == catalog.PoongjinTrainingRoomID {
		if e = w.checkTownGate(); e != nil {
			return nil, e
		}
		leadReset := w.ensurePlayerIsAIPartyLeaderPlan()
		plan := w.enterSelectPlan()
		if len(leadReset) > 0 {
			return append(leadReset, plan...), nil
		}
		return plan, nil
	}
	// Post-tournament reward/end screen (CNTournamentModule state 11) sends
	// CMD 15 with u32=0 (select another dungeon) or u32=dungeonID (retry).
	if w.activeDungeon != nil && w.activeDungeon.Definition.Tournament && (requested == 0 || requested == w.activeDungeon.Definition.ID) {
		if e = w.checkTownGate(); e != nil {
			return nil, e
		}
		w.activeDungeon = nil
		w.activeDungeonCatalog = nil
		w.drops = nil
		w.deathSent = nil
		w.completionSent = false
		w.resultSent = false
		w.tournamentReward = nil
		w.resetCards()
		leadReset := w.ensurePlayerIsAIPartyLeaderPlan()
		plan := w.enterSelectPlan()
		if len(leadReset) > 0 {
			return append(leadReset, plan...), nil
		}
		return plan, nil
	}
	// The town gate sends zero. The client's own tutorial sender (146cce650)
	// supplies a source dungeon ID instead; accept that when it is this
	// character's own starting route and still owed, or when the player is at a
	// valid town gate requesting an eligible scenario/worldmap dungeon (e.g.,
	// transitioning from Dungeon 72 -> Scenario Dungeon 517).
	if requested != 0 {
		tutErr := w.authorizeTutorial(requested)
		if tutErr == nil {
			return w.enterSelectPlan(), nil
		}
		if w.checkTownGate() == nil && w.gateDungeonEligible(requested) {
			if w.gateSet.EnterSelect {
				w.primeWisdomEntryPermit(now)
			}
			leadReset := w.ensurePlayerIsAIPartyLeaderPlan()
			plan := w.enterSelectPlan()
			if len(leadReset) > 0 {
				return append(leadReset, plan...), nil
			}
			return plan, nil
		}
		return nil, tutErr
	}
	if e = w.checkTownGate(); e != nil {
		return nil, e
	}
	if w.gateSet.EnterSelect {
		w.primeWisdomEntryPermit(now)
	}
	leadReset := w.ensurePlayerIsAIPartyLeaderPlan()
	plan := w.enterSelectPlan()
	if len(leadReset) > 0 {
		return append(leadReset, plan...), nil
	}
	return plan, nil
}

func (w *worldSession) gateDungeonEligible(requested uint32) bool {
	if w == nil || w.dungeons == nil || requested == 0 {
		return false
	}
	if w.dungeons.Gates == nil {
		return true
	}
	status := map[uint16]string{}
	if w.service != nil && w.service.Store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if quests, err := w.service.Store.Quests(ctx, w.account, w.role.ID); err == nil {
			for _, q := range quests {
				if q.ConfigVersion == w.dungeons.Source.Checksum {
					status[q.ID] = q.Status
				}
			}
		}
	}
	for _, n := range w.dungeons.Gates[w.gateWorldmap()] {
		if n.Dungeon == requested && n.Allows(status) {
			return true
		}
	}
	return false
}

func (w *worldSession) checkTownGate() error {
	a, ok := w.service.Catalog.Areas[catalog.AreaKey(w.state.Position.Town, w.state.Position.Area)]
	if !ok || a.Kind != "[dungeon gate]" {
		return fmt.Errorf("source area is not a PVF dungeon gate")
	}
	return w.service.ValidatePosition(w.level, w.state.Position, w.questAccess())
}

// enterSelectPlan is the whole gate answer: the companions, ENTER_SELECT itself,
// and the party preload. Order is a gate-set switch because it is the last
// difference left against the reference whose set is otherwise identical.
//
// The reference's own comment explains why the order is load-bearing:
// "install one complete mode1 snapshot before USER_STATE changes the selector
// context" — i.e. S0/0003 is what switches the client into the select context,
// so the permission rows and the area must already be there when it arrives.
// This server has always sent 0003 first, before the rows.
func (w *worldSession) enterSelectPlan() []outboundPacket {
	parts := w.gatePackets()
	if w.gateSet.ReferenceOrder {
		// 0164 -> license/guild -> 0005 -> daily limits -> 0017 -> 0003 -> 001A -> [0009 if MinimalGate] -> 001B -> [0009]
		// In MinimalGate mode, send NOTI 9 before NOTI 27 so SelectDungeonScene's
		// SetHellPartyButtonState (0x144e4a7c0) sees GetPartyLeader() == LocalPlayer.
		plan := make([]outboundPacket, 0, 10)
		plan = append(plan, parts.gateAck...)
		plan = append(plan, parts.finishedQuests...)
		plan = append(plan, parts.license...)
		plan = append(plan, parts.guild...)
		plan = append(plan, parts.permissions...)
		plan = append(plan, parts.dailyLimits...)
		plan = append(plan, parts.area...)
		plan = append(plan, parts.userState)
		plan = append(plan, parts.udpHost)
		if w.gateSet.MinimalGate && len(parts.party) > 0 {
			plan = append(plan, parts.party...)
			plan = append(plan, parts.enterSelect...)
			return plan
		}
		plan = append(plan, parts.enterSelect...)
		plan = append(plan, parts.party...)
		return plan
	}
	// Proven order: 0003 -> 001A -> license/guild -> 0164 -> 0005 -> daily limits -> 0017 ->
	// 0009 -> 001B.
	plan := make([]outboundPacket, 0, 10)
	plan = append(plan, parts.gateAck...)
	plan = append(plan, parts.userState, parts.udpHost)
	plan = append(plan, parts.license...)
	plan = append(plan, parts.guild...)
	plan = append(plan, parts.finishedQuests...)
	plan = append(plan, parts.permissions...)
	plan = append(plan, parts.dailyLimits...)
	plan = append(plan, parts.area...)
	plan = append(plan, parts.party...)
	plan = append(plan, parts.enterSelect...)
	return plan
}

// gatePacketParts is every packet the gate can answer with, before ordering.
type gatePacketParts struct {
	gateAck        []outboundPacket
	userState      outboundPacket
	udpHost        outboundPacket
	license        []outboundPacket
	guild          []outboundPacket
	finishedQuests []outboundPacket
	permissions    []outboundPacket
	dailyLimits    []outboundPacket
	area           []outboundPacket
	party          []outboundPacket
	enterSelect    []outboundPacket
}

// enterSelectBody encodes the current gate's optional keys for NOTI27.
func (w *worldSession) enterSelectBody() []byte {
	if !w.gateSet.CandidateList {
		return protocol.EnterDungeonSelection()
	}
	ids := w.selectWorldmapDungeons()
	if len(ids) > 8 {
		// The client's reader copies these into an eight-slot stack array.
		ids = ids[:8]
	}
	short := make([]uint16, 0, len(ids))
	for _, id := range ids {
		if id > 0 && id <= 0xffff {
			short = append(short, uint16(id))
		}
	}
	body, e := protocol.EnterDungeonSelectionUS100(short)
	if e != nil {
		log.Printf("dungeon enter-select candidate list unavailable: %v", e)
		return protocol.EnterDungeonSelection()
	}
	log.Printf("dungeon enter-select candidate list: %v", short)
	return body
}

// gatePackets builds the packets that accompany ENTER_SELECT when the dungeon
// gate is used: the actor's USER_STATE, the finished-quest list, the dungeon
// permission rows (what marks dungeons as selectable), and the optional packets
// in gate_set.go.
func (w *worldSession) gatePackets() gatePacketParts {
	// Minimal answer: what the 2026-09-18 06:24 run sent and the only retained
	// session where the selection screen opened. See gate_set.go's MinimalGate.
	if w.gateSet.MinimalGate {
		parts := gatePacketParts{}
		if w.gateSet.GateAck {
			parts.gateAck = []outboundPacket{{"dungeon_gate_ack", 1, 15, []byte{1}}}
		}
		if w.gateSet.EnterSelect {
			parts.enterSelect = []outboundPacket{{"dungeon_selection_sent", 0, 27, w.enterSelectBody()}}
		}
		parts.permissions = w.sourceGatePermissions()
		parts.dailyLimits = w.gateDailyLimits(time.Now())
		if w.gateSet.PartyPreload {
			// Populate solo/AI party info before NOTI 27 so SelectDungeonScene's
			// SetHellPartyButtonState (0x144e4a854) and OnClickHellButton
			// (0x144e3d65f) see GetPartyLeader() == LocalPlayer.
			if w.hasAIParty() {
				if pkts, e := w.townPartyRestorePackets(); e != nil {
					log.Printf("dungeon enter-select AI party preload unavailable: %v", e)
				} else {
					parts.party = pkts
				}
			} else if w.role.WireID != 0 && w.role.WireID != 0xffff {
				if party, e := protocol.SoloPartyInfoContext(w.role.WireID, w.channelCtx); e != nil {
					log.Printf("dungeon enter-select party preload unavailable: %v", e)
				} else {
					w.soloPartyReady = true
					parts.party = []outboundPacket{{"dungeon_party_preloaded", 0, 9, party}}
				}
			}
			// Sync any out-of-range AI teammate levels (maxLv - minLv <= 8) so
			// NOTI 27 (0x14351ecda) keeps the Hell Party button enabled.
			if w.hasAIParty() {
				parts.party = append(w.syncAIPartyLevelPackets(), parts.party...)
			}
		}
		return parts
	}
	// The two license-dungeon packets (S0/02FD, S0/02FE) used to be sent for
	// every gate. The reference sends them only when the gate's worldmap is the
	// Dark Elf Ruins license worldmap — "select_worldmap_id ==
	// LICENSE_DUNGEON_WORLDMAP_ID and ..." — so for this gate (GranFloris,
	// worldmap 2) they were never part of the set. They are now derived from the
	// area instead of sent unconditionally, and likewise S0/02E6 for the guild
	// dungeon worldmap.
	parts := gatePacketParts{
		userState: outboundPacket{"dungeon_select_user_state", 0, 3, protocol.EnterSelectUserStateUS(w.role.WireID, byte(w.gateSet.EnterSelectState))},
		udpHost:   outboundPacket{"dungeon_udp_host_unavailable", 0, 26, protocol.UdpHostUnavailableUS()},
	}
	if w.gateSet.EnterSelect {
		parts.enterSelect = []outboundPacket{{"dungeon_selection_sent", 0, 27, w.enterSelectBody()}}
	} else {
		log.Printf("dungeon gate: enter_select disabled by the gate set; sending companions only")
	}
	if gate := w.gateWorldmap(); gate == licenseDungeonWorldmap {
		parts.license = []outboundPacket{
			{"dungeon_license_clear_info", 0, 766, protocol.LicenseDungeonClearInfoUS()},
			{"dungeon_license_permissions", 0, 765, protocol.LicenseDungeonPermissionUS()}}
	}
	if gate := w.gateWorldmap(); gate == guildDungeonWorldmap {
		parts.guild = []outboundPacket{{"dungeon_guild_repeat_bonus", 0, 742, protocol.GuildDungeonRepeatBonusUS()}}
	}
	if w.quests != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		ids, e := w.quests.Completed(ctx, w.role)
		cancel()
		if e != nil {
			log.Printf("dungeon enter-select finished quests unavailable: %v", e)
		} else if p, e := protocol.ClearQuestListUS(ids); e != nil {
			log.Printf("dungeon enter-select 0164 encode failed: %v", e)
		} else {
			parts.finishedQuests = []outboundPacket{{"dungeon_clear_quests_sent", 0, 356, p}}
		}
	}
	// The permission rows must include the dungeons of THIS gate's map screen.
	// The reference records what happens otherwise — "Stage3 live: SilverCrown
	// town=1 area=2 dungeon-gate -> worldmap 21 Abnova, nodes 144..149 (+2009).
	// Sending only 1..32 yields empty Abnova UI" — and this server used to send
	// the tutorial set, which belongs to a different map screen entirely.
	//
	// The list is the union of the gate's own map screen and the whole source
	// dungeon index. The broad tail is not decoration: the selection screen last
	// opened when this list was the whole 2729-entry source table, and narrowing
	// it to one screen's ids is one of the two things that changed since.
	// Sending both covers the screen that needs its own nodes and the behaviour
	// that was observed working. Order does not matter on the wire — the client
	// keeps the highest state per dungeon — so the rows are sorted before they
	// are encoded, which is also why the sort below is not a bug.
	rows := make([]protocol.DungeonPermissionRow, 0, 64)
	states := characterDungeonClearStates(w.role.State)
	seen := map[uint32]bool{}
	add := func(id uint32) {
		if id == 0 || seen[id] {
			return
		}
		seen[id] = true
		state := byte(1)
		if unlocked := states[id]; unlocked > state && unlocked <= 5 {
			state = unlocked
		}
		rows = append(rows, protocol.DungeonPermissionRow{ID: id, State: state})
	}
	worldmap := w.selectWorldmapDungeons()
	for _, id := range worldmap {
		add(id)
	}
	if w.service != nil {
		for _, d := range w.service.Catalog.Dungeons {
			add(d.ID)
		}
	}
	if len(rows) == 0 && w.tutorialDungeons != nil {
		ids := make([]uint32, 0, len(w.tutorialDungeons.Dungeons))
		for id := range w.tutorialDungeons.Dungeons {
			if id != 0 {
				ids = append(ids, uint32(id))
			}
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, id := range ids {
			add(id)
		}
	}
	if len(rows) == 0 && w.dungeons != nil {
		for id := range w.dungeons.Dungeons {
			if id != 0 {
				add(uint32(id))
				break
			}
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	if w.dungeons != nil && w.dungeons.Gates != nil {
		parts.permissions = w.sourceGatePermissions()
		rows = nil
	}
	if len(rows) > 0 {
		p, e := protocol.DungeonPermissionUS(rows)
		if e != nil {
			log.Printf("dungeon permission encode failed: %v", e)
		} else {
			parts.permissions = []outboundPacket{{"dungeon_permission_sent", 0, 5, p}}
		}
	}
	parts.dailyLimits = w.gateDailyLimits(time.Now())
	// USER_AREA with area = 0xFF is what the reference sends between the
	// permission rows and ENTER_SELECT, and it documents it as the signal that
	// raises the dungeon selection screen: "Force area 0xFF for select UI (doc:
	// critical signal)". The actor keeps its real town position and the ordinary
	// leave path restores the real area.
	p := w.state.Position
	if w.gateSet.UserAreaSelect {
		if ua, e := protocol.UserArea(p.Town, 0xff, protocol.AreaUser{ActorServerID: w.role.WireID, X: p.X, Y: p.Y, Flags: w.flags}); e != nil {
			log.Printf("dungeon enter-select user area 0017 unavailable: %v", e)
		} else {
			parts.area = []outboundPacket{{"dungeon_select_user_area", 0, 23, ua}}
		}
	}
	if w.gateSet.PartyPreload {
		// S0/0009 with dungeon_id 0: the reference sends it while the selection
		// UI is up so the local party slot is already warm. When grouped with AI,
		// preserve the active AI party roster instead of overwriting it with solo NOTI 9.
		if w.hasAIParty() {
			if pkts, e := w.townPartyRestorePackets(); e != nil {
				log.Printf("dungeon enter-select AI party preload unavailable: %v", e)
			} else {
				parts.party = append(w.syncAIPartyLevelPackets(), pkts...)
			}
		} else if party, e := protocol.SoloPartyInfoContext(w.role.WireID, w.channelCtx); e != nil {
			log.Printf("dungeon enter-select party preload unavailable: %v", e)
		} else {
			parts.party = []outboundPacket{{"dungeon_party_preloaded", 0, 9, party}}
		}
	}
	return parts
}

// gateWorldmap is the map screen this character's current gate opens (zero when
// the area is not a gate or the catalog has no worldmap for it).
func (w *worldSession) gateWorldmap() uint32 {
	if w == nil || w.service == nil {
		return 0
	}
	area, ok := w.service.Catalog.Areas[catalog.AreaKey(w.state.Position.Town, w.state.Position.Area)]
	if !ok {
		return 0
	}
	return area.Worldmap
}

// selectWorldmapDungeons returns the dungeon ids of the map screen this
// character is standing at. The gate area names its worldmap in the town
// script ("`[dungeon gate]` 2"), and each worldmap script lists its own
// dungeons, both imported into the world catalog.
func (w *worldSession) selectWorldmapDungeons() []uint32 {
	if w == nil || w.service == nil {
		return nil
	}
	area, ok := w.service.Catalog.Areas[catalog.AreaKey(w.state.Position.Town, w.state.Position.Area)]
	if !ok || area.Worldmap == 0 {
		return nil
	}
	if w.dungeons != nil && w.dungeons.Gates != nil {
		var ids []uint32
		for _, row := range w.sourceGateRows() {
			ids = append(ids, row.ID)
		}
		return ids
	}
	return w.service.Catalog.Worldmaps[strconv.FormatUint(uint64(area.Worldmap), 10)]
}

func (w *worldSession) sourceGateRows() []protocol.DungeonPermissionRow {
	if w.dungeons == nil || w.dungeons.Gates == nil || w.service == nil || w.service.Store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	quests, e := w.service.Store.Quests(ctx, w.account, w.role.ID)
	if e != nil {
		log.Printf("gate eligibility: %v", e)
		return nil
	}
	status := map[uint16]string{}
	for _, q := range quests {
		if q.ConfigVersion == w.dungeons.Source.Checksum {
			status[q.ID] = q.Status
		}
	}
	rows := gateRowsWithResolverFilter(w.dungeons, w.dungeonPVF, w.gateWorldmap(), w.level, status, w.isPVFAllowedDungeon)
	states := characterDungeonClearStates(w.role.State)
	for i := range rows {
		if unlocked := states[rows[i].ID]; unlocked > rows[i].State && unlocked <= 5 {
			rows[i].State = unlocked
		}
	}
	if w.wisdomEntryOffered() && status[catalog.WisdomDungeonQuest] == "completed" &&
		!slices.ContainsFunc(rows, func(r protocol.DungeonPermissionRow) bool { return r.ID == catalog.WisdomDungeonID }) {
		state := byte(1)
		if unlocked := states[catalog.WisdomDungeonID]; unlocked > state && unlocked <= 5 {
			state = unlocked
		}
		rows = append(rows, protocol.DungeonPermissionRow{ID: catalog.WisdomDungeonID, State: state})
		sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	}
	return rows
}

func characterDungeonClearStates(raw json.RawMessage) map[uint32]byte {
	if len(raw) == 0 {
		return nil
	}
	var payload struct {
		DungeonClearStates map[string]byte `json:"dungeon_clear_states"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || len(payload.DungeonClearStates) == 0 {
		return nil
	}
	out := make(map[uint32]byte, len(payload.DungeonClearStates))
	for k, v := range payload.DungeonClearStates {
		if id, err := strconv.ParseUint(k, 10, 32); err == nil && id > 0 && v > 1 {
			out[uint32(id)] = v
		}
	}
	return out
}

func (w *worldSession) sourceGatePermissions() []outboundPacket {
	if w.dungeons == nil || w.dungeons.Gates == nil {
		return nil
	}
	body, e := protocol.DungeonPermissionUS(w.sourceGateRows())
	if e != nil {
		return nil
	}
	return []outboundPacket{{"dungeon_gate_permissions", 0, 5, body}}
}

const forgottenLandDungeonID uint32 = 4000

func dungeonDailyLimit(id uint32) uint16 {
	if id == forgottenLandDungeonID {
		return 1
	}
	return 0
}

func (w *worldSession) dailyLimitDay(now time.Time) string {
	if w != nil && w.fatigue != nil {
		return w.fatigue.Day(now)
	}
	local := now.In(time.Local)
	if local.Hour() < 6 {
		local = local.AddDate(0, 0, -1)
	}
	return local.Format("2006-01-02")
}

func (w *worldSession) gateDailyLimits(now time.Time) []outboundPacket {
	if w == nil {
		return nil
	}
	ids := w.selectWorldmapDungeons()
	if len(ids) == 0 {
		return nil
	}
	day := w.dailyLimitDay(now)
	seen := map[uint32]bool{}
	var out []outboundPacket
	for _, id := range ids {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		limit := dungeonDailyLimit(id)
		if limit == 0 {
			continue
		}
		var used uint16
		if w.service != nil && w.service.Store != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			u, err := w.service.Store.LoadDungeonDailyUsed(ctx, w.account, w.role.ID, id, day)
			cancel()
			if err != nil {
				log.Printf("daily dungeon limit lookup (%d): %v", id, err)
				continue
			}
			used = u
		}
		remain := byte(0)
		if used < limit {
			r := limit - used
			if r > 255 {
				r = 255
			}
			remain = byte(r)
		}
		out = append(out, outboundPacket{
			Name:    "dungeon_daily_enter_count",
			Kind:    0,
			ID:      protocol.NotiDungeonDailyEnterCount,
			Payload: protocol.DungeonDailyEnterCount(id, remain, remain),
		})
	}
	return out
}

func gateRows(c *catalog.DungeonCatalog, gate uint32, level byte, status map[uint16]string) []protocol.DungeonPermissionRow {
	return gateRowsWithResolver(c, nil, gate, level, status)
}

func (w *worldSession) isPVFAllowedDungeon(id uint32) bool {
	if isSpacetimeRoute(id) || isHalloweenForest(id) {
		return false
	}
	if id == catalog.WisdomDungeonID && w.useIsolatedWisdomPreview() {
		return false
	}
	return true
}

func gateRowsWithResolver(c *catalog.DungeonCatalog, resolver *pvfDungeonResolver, gate uint32, level byte, status map[uint16]string) []protocol.DungeonPermissionRow {
	return gateRowsWithResolverFilter(c, resolver, gate, level, status, func(id uint32) bool {
		return !isSpecialIsolatedDungeon(id)
	})
}

func gateRowsWithResolverFilter(c *catalog.DungeonCatalog, resolver *pvfDungeonResolver, gate uint32, level byte, status map[uint16]string, allowPVF func(uint32) bool) []protocol.DungeonPermissionRow {
	var rows []protocol.DungeonPermissionRow
	seen := map[uint32]bool{}
	for _, n := range c.Gates[gate] {
		if seen[n.Dungeon] || !n.Allows(status) {
			continue
		}
		d, ok := c.Dungeons[n.Dungeon]
		if !ok && resolver != nil && allowPVF(n.Dungeon) {
			d, ok = resolver.LookupDefinition(n.Dungeon)
		}
		if !ok || d.Tutorial || d.MinimumLevel > uint32(level) {
			continue
		}
		if _, err := dungeon.EntryMaze(d, func(id uint16) bool { return status[id] == "accepted" }); err != nil {
			continue
		}
		seen[n.Dungeon] = true
		rows = append(rows, protocol.DungeonPermissionRow{ID: n.Dungeon, State: 1})
	}
	return rows
}

// startAllowedDungeon starts the dungeon this character is permitted to enter,
// without waiting for SELECT_DUNGEON. The US client moves the actor into the
// dungeon transition on its own after the selection packet set and then waits
// for the room data, so the select body is synthesised here (17-byte Stage3
// layout with the neutral difficulty/option fields).
func (w *worldSession) startAllowedDungeon() (*dungeon.Session, []outboundPacket, error) {
	id := w.allowedDungeonID()
	if id == 0 {
		return nil, nil, fmt.Errorf("no permitted dungeon for this character")
	}
	body := make([]byte, 17)
	binary.LittleEndian.PutUint32(body[0:], id)
	body[8] = 0xff // sso helper byte, as observed in the client's own select
	return w.selectDungeon(body)
}

// allowedDungeonID is this character's own starting-route dungeon when one is
// still owed, and otherwise the lowest catalog dungeon this character's level
// is actually allowed into.
//
// It used to take the lowest id in the tutorial dungeon set, which is a table
// of every job's route rather than this character's. That returned 7110 for a
// character whose route is a different dungeon, so the automatic start was
// refused by authorizeTutorial and the client was left in the dungeon
// transition with nothing behind it — the archived 20:35 session shows exactly
// that: "dungeon 7110 is not this character's source starting route".
//
// The catalog fallback used to ignore the level gate as well, and the lowest
// catalog dungeon here requires level 55, so a level 1 character got
// "dungeon minimum level not met" from the selection domain instead.
func (w *worldSession) allowedDungeonID() uint32 {
	if w.tutorials != nil && w.tutorialDungeons != nil {
		if route, _, _, _, e := w.tutorialRoute(); e == nil && route != 0 {
			if _, ok := w.tutorialDungeons.Dungeons[route]; ok && w.authorizeTutorial(route) == nil {
				return route
			}
		}
	}
	if w.dungeons != nil {
		best := uint32(0)
		for id, d := range w.dungeons.Dungeons {
			if id <= 0 || uint32(w.level) < d.MinimumLevel {
				continue
			}
			if best == 0 || uint32(id) < best {
				best = uint32(id)
			}
		}
		return best
	}
	return 0
}

func (w *worldSession) selectDungeon(p []byte) (*dungeon.Session, []outboundPacket, error) {
	return w.selectDungeonAt(p, time.Now())
}

func (w *worldSession) selectDungeonAt(p []byte, now time.Time) (*dungeon.Session, []outboundPacket, error) {
	if w == nil || w.dungeons == nil || w.role.ID == 0 {
		return nil, nil, fmt.Errorf("dungeon catalog or character unavailable")
	}
	if w.isArenaSession() {
		return nil, nil, fmt.Errorf("dungeons disabled in arena channel")
	}
	if w.activeDungeon != nil {
		return nil, nil, fmt.Errorf("dungeon entry already active")
	}
	permit := w.wisdomEntryPermit
	w.wisdomEntryPermit = wisdomEntryPermit{}
	r, e := protocol.DecodeDungeonSelection(p)
	if e != nil {
		return nil, nil, e
	}
	if r.ID == catalog.WisdomDungeonID && w.useIsolatedWisdomPreview() {
		w.halloweenPermit, w.spacetimePermit = halloweenGatePermit{}, spacetimeGatePermit{}
		return w.selectWisdomEntry(r, permit, now)
	}
	if isSpacetimeRoute(r.ID) {
		w.halloweenPermit = halloweenGatePermit{}
		return w.selectSpacetimeDungeon(r, now)
	}
	w.spacetimePermit = spacetimeGatePermit{}
	if isHalloweenForest(r.ID) {
		return w.selectHalloweenDungeon(r, now)
	}
	w.halloweenPermit = halloweenGatePermit{}
	// A starting route names its own dungeon and has no town gate to stand
	// at, so it is resolved before the ordinary gate check.
	if w.tutorialDungeons != nil {
		if _, ok := w.tutorialDungeons.Dungeons[r.ID]; ok {
			return w.selectTutorial(r.ID)
		}
	}
	if e := w.checkTownGate(); e != nil {
		return nil, nil, e
	}
	if (w.soloPartyReady || w.hasAIParty() || w.hasTownParty()) && r.Party == 1 {
		// This connection owns the bootstrap/AI/shared party. The dungeon engine
		// domain runs with local party validation; never normalize arbitrary party IDs.
		r.Party = 65535
	}
	if w.hasAIParty() && !w.hasMultiplayerParty() {
		st := w.aiState()
		st.mu.Lock()
		st.leaderActor = 0
		st.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	quests, e := w.service.Store.Quests(ctx, w.account, w.role.ID)
	if e != nil {
		return nil, nil, e
	}
	accepted := map[uint16]bool{}
	status := map[uint16]string{}
	for _, q := range quests {
		if q.ConfigVersion == w.dungeons.Source.Checksum {
			status[q.ID] = q.Status
		}
		if q.Status == "accepted" && q.ConfigVersion == w.dungeons.Source.Checksum {
			accepted[q.ID] = true
		}
	}
	if w.dungeons.Gates != nil {
		permitted := r.ID == catalog.PoongjinTrainingRoomID
		for _, n := range w.dungeons.Gates[w.gateWorldmap()] {
			if n.Dungeon == r.ID && n.Allows(status) {
				permitted = true
				break
			}
		}
		if !permitted {
			return nil, nil, fmt.Errorf("dungeon %d not eligible at worldmap %d for current quests", r.ID, w.gateWorldmap())
		}
	}
	hellRequested := r.Mode2 == 1 || r.Mode2 == 7
	pvfAccepted := accepted
	if hellRequested && r.SSO == 0 {
		// Scenario mazes carry [escape hell] 1; prefer the Quest==0 maze's maps.
		pvfAccepted = nil
	}
	selectCat := w.dungeons
	if _, ok := w.dungeons.Dungeons[r.ID]; !ok && w.dungeonPVF != nil && w.isPVFAllowedDungeon(r.ID) {
		overlay, err := w.dungeonPVF.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, r.ID, pvfAccepted)
		if err != nil && hellRequested && r.SSO == 0 {
			overlay, err = w.dungeonPVF.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, r.ID, accepted)
		}
		if err != nil {
			return nil, nil, err
		}
		selectCat = overlay
	}
	s, e := dungeon.Select(*selectCat, r, w.level, accepted)
	if e != nil {
		return nil, nil, e
	}
	if w.fatigue != nil && w.fatigue.EffectiveRoomCost(s.Definition.NoFatigue) > 0 {
		fp, err := w.fatigue.State(ctx, w.account, w.role.ID, time.Now())
		if err != nil {
			return nil, nil, err
		}
		if fp.Used >= fp.Limit {
			return nil, nil, storage.ErrFatigueExhausted
		}
	}
	var seed uint32
	if e = binary.Read(rand.Reader, binary.LittleEndian, &seed); e != nil {
		return nil, nil, e
	}
	var campfirePackets []outboundPacket
	if r.ID != catalog.PoongjinTrainingRoomID && !s.Definition.Tournament {
		if s.HellMode {
			s.AssignHellParty(seed)
		}
		if s.HasHellRoom && !s.IsDedicatedHellDungeon() {
			if sealMapID, ok := s.Definition.SealDoorMapIndex(s.Maze.Index); ok && sealMapID != 0 {
				if _, exists := selectCat.Maps[sealMapID]; !exists && w.dungeonPVF != nil {
					if rec, err := w.dungeonPVF.lookupMap(sealMapID); err == nil {
						copied := *selectCat
						copied.Maps = make(map[uint32]catalog.ScriptRecord, len(selectCat.Maps)+1)
						for k, v := range selectCat.Maps {
							copied.Maps[k] = v
						}
						copied.Maps[sealMapID] = rec
						selectCat = &copied
					}
				}
				s.ApplyHellSealDoorMap(*selectCat)
			}
		}
		w.addHalloweenWisp(s, now)
		campfirePackets = w.addCampfireEmber(s, now)
	}
	var partyPkts []outboundPacket
	if w.hasAIParty() || w.hasMultiplayerParty() {
		partyPkts, e = w.dungeonEntryPartyRestorePackets()
		if e != nil {
			return nil, nil, e
		}
	} else if w.soloPartyBootstrap {
		party, err := w.dungeonEntrySoloPartyPacket()
		if err != nil {
			return nil, nil, err
		}
		partyPkts = []outboundPacket{{"solo_party_initialized", 0, 9, party}}
	}
	var bodyPkts []outboundPacket
	if s.Definition.Tournament {
		var rounds [4][]protocol.TournamentRoundEnemy
		for i := 0; i < 4; i++ {
			rounds[i] = []protocol.TournamentRoundEnemy{s.TournamentRounds[i]}
		}
		tInfo, terr := protocol.TournamentInfo(protocol.TournamentInfoState{
			DungeonID:  r.ID,
			Difficulty: r.Difficulty,
			TeamSize:   1,
			Bracket:    s.TournamentBracket,
			Rounds:     rounds,
		})
		if terr != nil {
			return nil, nil, terr
		}
		tMap, terr := protocol.TournamentMapInfo(protocol.TournamentMapInfoState{
			Position: s.Maze.Start,
			Seed:     seed,
			Map:      s.Room.Map,
		})
		if terr != nil {
			return nil, nil, terr
		}
		bodyPkts = append(bodyPkts,
			outboundPacket{"tournament_info_sent", 0, protocol.NotiTournamentInfo, tInfo},
			outboundPacket{"tournament_map_info_sent", 0, protocol.NotiTournamentMapInfo, tMap},
		)
	} else {
		if s.NeedsHellPillar() {
			s.EnsureHellPartyWave(seed)
		}
		start, err := protocol.StartMapUS100(protocol.StartMapState{Position: s.Maze.Start, Seed: seed, Map: s.Room.Map, IsHellRoom: s.HellRoomFlag(), HellDifficulty: s.HellDifficultyFlag(), Monsters: s.Monsters})
		if err != nil {
			return nil, nil, err
		}
		var eventObjects []protocol.DungeonEventObject
		if s.CampfireSpawned {
			eventObjects = []protocol.DungeonEventObject{{ObjectIndex: campfireEmberTemplate, Room: s.Maze.Start}}
		}
		bodyPkts = append(bodyPkts,
			outboundPacket{"dungeon_info_sent", 0, 28, protocol.DungeonInfo(protocol.DungeonInfoState{ID: r.ID, Difficulty: r.Difficulty, Maze: s.Maze.Index, Boss: s.Maze.Boss, HasRandomHell: s.HasHellRoom, RandomHell: s.HellRoom, EventObjects: eventObjects})},
			outboundPacket{"dungeon_start_map_sent", 0, 29, start},
		)
		bodyPkts = append(bodyPkts, campfirePackets...)
	}
	// Charge Hell tickets and daily entry limits only after all route, party,
	// and packet-encoding checks have succeeded so failures never consume tickets.
	hellTicketPackets, peerTicketPkts, err := w.chargePartyHellEntryTickets(ctx, s, r, now)
	if err != nil {
		return nil, nil, err
	}
	var dailyLimitPackets []outboundPacket
	if limit := dungeonDailyLimit(r.ID); limit > 0 {
		remain := byte(0)
		if w.service != nil && w.service.Store != nil {
			used, err := w.service.Store.ConsumeDungeonDailyEntry(ctx, w.account, w.role.ID, r.ID, w.dailyLimitDay(time.Now()), limit)
			if err != nil {
				return nil, nil, err
			}
			if used < limit {
				diff := limit - used
				if diff > 255 {
					diff = 255
				}
				remain = byte(diff)
			}
		}
		dailyLimitPackets = []outboundPacket{{
			Name:    "dungeon_daily_enter_count",
			Kind:    0,
			ID:      protocol.NotiDungeonDailyEnterCount,
			Payload: protocol.DungeonDailyEnterCount(r.ID, remain, remain),
		}}
	}
	w.pendingPeerHellTickets = peerTicketPkts
	w.setTownAIView(false, 0, 0)
	w.clearDisguiseState()
	w.dungeonStatusSynced = false
	w.tournamentReward = nil
	plan := []outboundPacket{{"dungeon_select_ack", 1, 16, protocol.DungeonSelectAckUS100()}}
	plan = append(plan, partyPkts...)
	plan = append(plan, hellTicketPackets...)
	plan = append(plan, dailyLimitPackets...)
	plan = append(plan, bodyPkts...)
	if selectCat != w.dungeons {
		w.activeDungeonCatalog = selectCat
	} else {
		w.activeDungeonCatalog = nil
	}
	return s, plan, nil
}

func (w *worldSession) finishDungeonLoading(p []byte) ([]outboundPacket, error) {
	// v2.24 writes two zero uint32s in CMD37 (143925210). The transport
	// decrypts the whole 16-byte block, including the eight padding bytes.
	if len(p) != 16 {
		return nil, fmt.Errorf("unexpected loading record length")
	}
	for _, b := range p {
		if b != 0 {
			return nil, fmt.Errorf("unsupported loading option")
		}
	}
	if w == nil || w.activeDungeon == nil {
		return nil, fmt.Errorf("loading without dungeon session")
	}
	state, e := protocol.UserState(w.role.WireID, protocol.UserStateDungeon)
	if e != nil {
		return nil, e
	}
	plan := []outboundPacket{{"dungeon_loading_ack", 1, 37, []byte{1}}, {"dungeon_actor_state", 0, 3, state}}
	if w.hasAIParty() || w.hasMultiplayerParty() {
		var memberIDs []uint16
		if snap, ok := w.partySnapshot(); ok {
			for _, m := range snap.Members {
				if m.ActorID != w.role.WireID {
					memberIDs = append(memberIDs, m.ActorID)
				}
			}
		} else {
			st := w.aiState()
			st.mu.Lock()
			memberIDs = append([]uint16(nil), st.party...)
			st.mu.Unlock()
		}
		for _, aid := range memberIDs {
			if aiState, err := protocol.UserState(aid, protocol.UserStateDungeon); err == nil {
				plan = append(plan, outboundPacket{"dungeon_ai_actor_state", 0, 3, aiState})
			}
		}
	}
	plan = append(plan, outboundPacket{"dungeon_loading_complete", 0, 30, protocol.DungeonLoaded()})
	if w.progression != nil {
		p, err := character.ExperiencePayload(w.role)
		if err != nil {
			return nil, err
		}
		plan = append(plan, outboundPacket{"dungeon_experience_restored", 0, 37, p})
	}
	if !w.dungeonStatusSynced {
		w.dungeonStatusSynced = true
		plan = append(plan, statusRecalcPacket("dungeon_entry_status_recalculated"))
	}
	if w.fatigue != nil && !w.nativeSpacetimeRun() && !w.nativeWisdomEntryRun() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		fp, charged, creatureUpdate, e := w.chargeDungeonRoomFatigue(ctx, time.Now())
		if e != nil {
			return nil, e
		}
		p, e := protocol.Fatigue(fp.Used, fp.Limit, fp.UsedMax)
		if e != nil {
			return nil, e
		}
		plan = append(plan, outboundPacket{"dungeon_fatigue_updated", 0, 36, p})
		if creatureUpdate != nil {
			plan = append(plan, *creatureUpdate)
		}
		if charged && fp.LastCharged > 0 {
			plan = append(plan, w.onInteractiveEventFatigue(time.Now(), fp.LastCharged)...)
		}
	}
	w.activeDungeon.MarkLoaded()
	if completed, err := w.completeDungeon(); err != nil {
		return nil, err
	} else if len(completed) > 0 {
		plan = append(plan, completed...)
	}
	return plan, nil
}

func (w *worldSession) leaveDungeon() ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("leave dungeon without selected character")
	}
	// Leaving the starting route settles it, whichever exit is taken, and
	// lands the character at the town position the source route names.
	if w.inTutorial {
		if e := w.settleTutorialReturn(); e != nil {
			return nil, e
		}
	}
	// Town state remains the last owned, persisted origin throughout the run.
	ua, e := w.userAreaPayload()
	if e != nil {
		return nil, e
	}
	pos := w.state.Position
	st := w.aiState()
	st.mu.Lock()
	st.allies = nil
	// Keep Town AI movement ticker paused until the caller flushes the return
	// batch (NOTI 23 -> aiInfos -> NOTI 24); main.go re-enables viewActive after writeBatchLocked.
	st.viewActive = false
	st.viewTown, st.viewArea = pos.Town, pos.Area
	st.playerX, st.playerY = pos.X, pos.Y
	if st.townAI != nil {
		st.townAI.DelayNextArrival(time.Now().Add(4 * time.Second).UnixMilli())
	}
	st.mu.Unlock()
	aiInfos, e := w.townAIUserInfoPackets()
	if e != nil {
		return nil, e
	}
	area, e := w.areaPayload()
	if e != nil {
		return nil, e
	}
	state, e := protocol.UserState(w.role.WireID, protocol.UserStateTown)
	if e != nil {
		return nil, e
	}
	w.dungeonStatusSynced = false
	w.halloweenPermit = halloweenGatePermit{}
	w.halloweenRunSeason = ""
	w.spacetimePermit, w.spacetimeRunSeason = spacetimeGatePermit{}, ""
	w.spacetimeRunStage = 0
	w.stopWisdomNativeArcadeTap()
	w.wisdomEntryPermit, w.wisdomEntryRun = wisdomEntryPermit{}, ""
	w.wisdomTerminalPickup, w.wisdomTerminalArcade = nil, nil
	w.tournamentReward = nil
	plan := []outboundPacket{{"dungeon_leave_ack", 1, 42, []byte{1}}, {"town_actor_state", 0, 3, state}}
	if w.hasAIParty() {
		st.mu.Lock()
		aiIDs := append([]uint16(nil), st.party...)
		st.mu.Unlock()
		for _, aid := range aiIDs {
			if aiState, err := protocol.UserState(aid, protocol.UserStateTown); err == nil {
				plan = append(plan, outboundPacket{"town_ai_actor_state", 0, 3, aiState})
			}
		}
	}
	plan = append(plan, outboundPacket{"dungeon_return_area", 0, 23, ua})
	plan = append(plan, w.realPeerUserInfoPackets()...)
	plan = append(plan, aiInfos...)
	plan = append(plan, outboundPacket{"dungeon_return_users", 0, 24, area})
	if w.pendingAppearanceSync && w.characters != nil && w.role.WireID != 0 && w.role.WireID != 0xffff && w.role.Name != "" {
		w.pendingAppearanceSync = false
		if appearanceBody, aerr := w.characters.EntryBasicProbe(w.role, w.channelCtx); aerr == nil {
			plan = append(plan, outboundPacket{"dungeon_return_appearance_updated", 0, 2, appearanceBody})
		}
		if skillsBody, serr := w.characters.EntrySkills(w.role); serr == nil {
			plan = append(plan, outboundPacket{"dungeon_return_awakening_skills_updated", 0, 19, skillsBody})
			plan = appendDarkKnightCombos(plan, w.characters, w.role)
		}
	}
	if partyPkts, perr := w.townPartyRestorePackets(); perr != nil {
		return nil, perr
	} else if len(partyPkts) > 0 {
		plan = append(plan, partyPkts...)
	} else if (w.soloPartyBootstrap || w.soloPartyReady) && w.role.WireID != 0 && w.role.WireID != 0xffff {
		w.soloPartyReady = false
		if disband, derr := protocol.PartyDisbandInfoContext(1, w.channelCtx); derr == nil {
			plan = append(plan, outboundPacket{Name: "solo_party_disbanded", Kind: 0, ID: 9, Payload: disband})
		}
	}
	if w.activeDungeon != nil && w.activeDungeon.CampfireSpawned {
		plan = append(plan, w.halloweenDailySync(time.Now())...)
	}
	return plan, nil
}

func (w *worldSession) returnFromDungeonSelection(p []byte) ([]outboundPacket, error) {
	if len(p) != 0 || !w.selectingDungeon || w.activeDungeon != nil {
		return nil, fmt.Errorf("return requires owned dungeon selection")
	}
	plan, e := w.leaveDungeon()
	if e != nil {
		return nil, e
	}
	plan[0] = outboundPacket{"dungeon_selection_return", 0, 132, protocol.DungeonSelectionReturn()}
	return plan, nil
}
func isSoftQuestDropError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "bag category is full") ||
		strings.Contains(msg, "exceeds stack limit") ||
		strings.Contains(msg, "overflow")
}

func (w *worldSession) grantDirectQuestDrops(ctx context.Context, dropKey string, drops []quest.QuestDropAward, invPacketName string) ([]outboundPacket, error) {
	if w == nil || w.loot == nil || len(drops) == 0 {
		return nil, nil
	}
	awards := make([]loot.Award, 0, len(drops))
	for _, d := range drops {
		if d.Template == 0 || d.Amount == 0 {
			continue
		}
		awards = append(awards, loot.Award{Template: d.Template, Amount: d.Amount})
	}
	if len(awards) == 0 {
		return nil, nil
	}
	saved, applied, err := w.loot.AwardQuestItems(ctx, w.role, dropKey, awards)
	if err != nil {
		if isSoftQuestDropError(err) {
			return nil, nil
		}
		return nil, err
	}
	if !applied {
		return nil, nil
	}
	saved.WireID = w.role.WireID
	w.role = saved
	var plan []outboundPacket
	if b, err := inventory.ReadBag(saved.State); err == nil {
		rows := b.Rows()
		if w.loot.Store != nil && w.account != 0 {
			if mats, merr := w.loot.Store.AccountMaterials(w.account); merr == nil {
				rows = inventory.MergeAccountCubeSoulRows(rows, mats)
			}
		}
		if update, err := protocol.US224InventoryUpdate(rows); err == nil {
			plan = append(plan, outboundPacket{invPacketName, 0, 14, update})
		}
	}
	if w.quests != nil {
		if settled, err := w.quests.RefreshLedger(ctx, saved); err == nil && len(settled) > 0 {
			if active, err := w.quests.Active(ctx, saved); err == nil {
				if payload, err := w.mergedQuestTriggers(active); err == nil {
					plan = append(plan, outboundPacket{"pickup_quest_triggers", 0, 291, payload})
				}
			}
		}
	}
	return plan, nil
}

func (w *worldSession) monsterDeath(p []byte) ([]outboundPacket, error) {
	return w.monsterDeathAt(p, time.Now())
}

func (w *worldSession) ensureDropSession() error {
	if w.drops != nil && w.drops.Run == w.activeDungeon.RunID {
		return nil
	}
	if w.nativeHalloweenRun() {
		drops, err := w.halloweenLootSession()
		if err != nil {
			return err
		}
		w.drops = drops
		return nil
	}
	// Drops span every job's gear at every level by design; that
	// breadth is a feature, not a bug, so the pool is not narrowed
	// to what this character can wear.
	w.drops = loot.NewSession(w.loot.Catalog, w.loot.Tables, w.loot.Rules, w.loot.Equipment, w.activeDungeon.RunID, w.account, w.role.ID, w.role.WireID)
	w.drops.EpicPieces = w.loot.EpicPieces
	w.drops.WishEpics = epicWishDropTemplates(w.role.State)
	rule, ruleErr := loot.LoadAbyss(w.loot.AbyssPath, w.loot.Equipment)
	if ruleErr == nil && (rule == nil || w.loot.Catalog.Items[rule.Template].Kind != "stackable") {
		w.drops.Abyss = rule
	}
	if gd, gdErr := loot.LoadGlobalDrop(w.loot.GlobalDropPath, w.loot.Equipment, w.loot.Catalog); gdErr == nil {
		w.drops.GlobalDrop = gd
	}
	ev := w.eventPolicy()
	var activeContracts map[byte]bool
	if w.characters != nil {
		activeContracts, _ = w.characters.Store.ActivePremiumKinds(w.account, time.Now())
	}
	w.drops.DropMultiplier = ev.EffectiveDropMultiplier(activeContracts[storage.GrowthContractKind])
	w.drops.GoldMultiplier = ev.EffectiveGoldMultiplier()
	w.drops.UnstableRiftActive = ev.Contracts.UnstableRiftBonus && activeContracts[unstableRiftContractKind]
	if ev.HellParty.Enabled {
		hp := ev.HellParty
		w.drops.HellParty = &hp
	}
	return nil
}

func (w *worldSession) monsterDeathAt(p []byte, now time.Time) ([]outboundPacket, error) {
	if w.activeDungeon == nil {
		return nil, fmt.Errorf("death without active run")
	}
	if w.nativeWisdomEntryRun() {
		return w.confirmWisdomCombatDeath(p)
	}
	r, e := protocol.DecodeMonsterDeath(p)
	if e != nil {
		return nil, e
	}
	// Compute hub membership BEFORE locking st.mu to preserve hub.mu -> st.mu lock order.
	inParty := w.partyContainsActor(r.Killer)
	st := w.aiState()
	st.mu.Lock()
	if _, isAlly := st.allies[uint16(r.Entity)]; isAlly {
		delete(st.allies, uint16(r.Entity))
		st.mu.Unlock()
		return nil, nil
	}
	if _, isAllyKiller := st.allies[r.Killer]; isAllyKiller || inParty {
		r.Killer = w.role.WireID
	}
	st.mu.Unlock()
	if r.Entity > 0 && r.Entity < 65535 && w.partyTryDedupeMonsterDeath(uint16(r.Entity)) {
		return []outboundPacket{{"monster_death_ack", 1, 39, []byte{1}}}, nil
	}
	// v2.24 reports the authored self-destructing passive object by template
	// (13099), killer FFFF. It is not a spawned monster entity and pays no
	// monster XP, drops, or room-clear credit.
	if r.Entity == 13099 && r.Killer == 65535 && w.mirkwoodRoom(76131) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return w.sceneObjectDeath(ctx)
	}
	// Destroying the Hell Gate Pillar (30528 / 16012 / 16013 / 16057) in an active
	// Hell Party room is reported via CMD 39 (either Killer=0xFFFF or player WireID);
	// acknowledge cleanly and roll a one-time pickable pillar drop burst when loot is active.
	if w.activeDungeon.IsHellRoom() && w.activeDungeon.IsHellPillarTemplate(r.Entity) && !w.activeDungeon.HasMonster(uint16(r.Entity)) {
		if r.Killer == 65535 || r.Killer == w.role.WireID {
			w.activeDungeon.MarkHellPillarBroken(w.activeDungeon.Room.Map)
			plan := []outboundPacket{{"monster_death_ack", 1, 39, []byte{1}}}
			if w.loot != nil && !w.nativeSpacetimeRun() && !w.activeDungeon.Definition.Tournament {
				var rows []protocol.SceneDrop
				var err error
				partyRun, hasPartyRun := w.partyRun()
				if hasPartyRun {
					partyRun.mu.Lock()
				}
				if err = w.ensureDropSession(); err == nil {
					if w.activeDungeon.Definition.IsGuidanceOfWisdom() {
						rows, err = w.drops.GuidancePillarBurst(w.activeDungeon)
					} else {
						rows, err = w.drops.HellPillarBreak(w.activeDungeon, r.Entity)
					}
				}
				if hasPartyRun {
					partyRun.mu.Unlock()
				}
				if err != nil {
					return nil, err
				}
				if len(rows) > 0 {
					body, err := protocol.MonsterDeathDrops(uint16(r.Entity), rows)
					if err != nil {
						return nil, err
					}
					plan = append(plan, outboundPacket{"monster_death_confirmed", 0, 38, body})
					w.partyBroadcastHellPillarDrops(uint16(r.Entity))
				}
			}
			if w.activeDungeon.CompleteGuidancePillarBossRoom() {
				donePkts, err := w.completeDungeon()
				if err != nil {
					return nil, err
				}
				plan = append(plan, donePkts...)
			}
			return plan, nil
		}
	}
	// General destructible passive object deaths (CMD 39 with Entity=templateID,
	// Killer=0xFFFF, e.g. 80458 in Q3205, 80456 in Q3210, 80454 in Q3446, 8824
	// in Q3519): not a spawned monster entity, so acknowledge cleanly, credit
	// matching [hunt enemy] type-3 quests, and complete passive-object-only
	// scenario boss rooms.
	if r.Killer == 65535 && (r.Entity >= 65535 || !w.activeDungeon.HasMonster(uint16(r.Entity))) {
		if seq, ok := w.activeDungeon.ConfirmPassiveObjectDeath(r.Entity, r.Killer); ok {
			plan := []outboundPacket{{"monster_death_ack", 1, 39, []byte{1}}}
			var credited bool
			if w.quests != nil && !w.nativeLegacyDungeonRun() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				changed, err := w.quests.PassiveObjectDestroyed(ctx, w.role, w.activeDungeon, r.Entity, seq)
				if err != nil {
					cancel()
					return nil, err
				}
				credited = changed
				if changed {
					if _, rerr := w.quests.RefreshLedger(ctx, w.role); rerr != nil {
						cancel()
						return nil, rerr
					}
					active, err := w.quests.Active(ctx, w.role)
					if err != nil {
						cancel()
						return nil, err
					}
					qpkts, err := w.questTriggerPackets("hunt_quest_triggers", active)
					if err != nil {
						cancel()
						return nil, err
					}
					plan = append(plan, qpkts...)
				}
				if w.loot != nil {
					passiveDrops, err := w.quests.QuestDropsForPassiveObject(ctx, w.role, w.activeDungeon, r.Entity, uint32(seq))
					if err != nil {
						cancel()
						return nil, err
					}
					if len(passiveDrops) > 0 {
						dropKey := fmt.Sprintf("passive-quest-drop:%s:%d:%d:%d", w.activeDungeon.RunID, w.activeDungeon.Room.Map, r.Entity, seq)
						qpkts, err := w.grantDirectQuestDrops(ctx, dropKey, passiveDrops, "passive_quest_drop_inventory")
						if err != nil {
							cancel()
							return nil, err
						}
						plan = append(plan, qpkts...)
					}
				}
				cancel()
			}
			if !w.nativeLegacyDungeonRun() && (w.activeDungeon.CompleteDestroyObjectCondition() ||
				((credited || (w.quests != nil && w.quests.HasPassiveObjectTarget(w.activeDungeon, r.Entity))) && w.activeDungeon.CompletePassiveBossRoom())) {
				completed, err := w.completeDungeon()
				if err != nil {
					return nil, err
				}
				plan = append(plan, completed...)
			}
			return plan, nil
		}
	}
	if w.nativeSpacetimeRun() && w.activeDungeon.Room.Boss && r.Killer != 65535 && r.Killer != w.role.WireID {
		// Live US100 clients report CMD 39 with Killer=player WireID (not 0xFFFF) when the
		// Spacetime sandglass terminal fixture is destroyed; only reject foreign killers.
		fixture := w.spacetime.fixtures[w.activeDungeon.Definition.ID]
		for _, m := range w.activeDungeon.Monsters {
			if uint32(m.Entity) == r.Entity && m.Template == fixture {
				return nil, fmt.Errorf("Spacetime terminal is destroyed by its native sandglass script")
			}
		}
	}
	if _, e = w.activeDungeon.ConfirmDeath(r.Entity, r.Killer, w.role.WireID); e != nil {
		return nil, e
	}
	if w.nativeSpacetimeRun() {
		w.activeDungeon.CompleteScriptedTerminal(w.spacetime.fixtures[w.activeDungeon.Definition.ID], 109083376)
	}
	if spawnSeason := halloweenWispInRoom(w.activeDungeon, uint16(r.Entity)); spawnSeason != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return w.finishHalloweenWispDeath(ctx, spawnSeason, uint16(r.Entity), now)
	}
	if campfireEmberInRoom(w.activeDungeon, uint16(r.Entity)) {
		return w.finishCampfireEmberDeath(uint16(r.Entity))
	}
	// A monster the boss took with it is confirmed dead so the room can
	// clear, but it was not killed by this character: it pays no drops and
	// no experience. Both are skipped rather than rolled and discarded, so
	// nothing is charged against the run's drop budget either.
	unowned := w.activeDungeon.Unowned[uint16(r.Entity)]
	hasSourceMonster := w.activeDungeon.HasMonster(uint16(r.Entity))
	plan := []outboundPacket{{"monster_death_ack", 1, 39, []byte{1}}}
	if w.quests != nil && hasSourceMonster && !w.nativeLegacyDungeonRun() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		changed, err := w.quests.MonsterKilled(ctx, w.role, w.activeDungeon, uint16(r.Entity))
		if err != nil {
			return nil, err
		}
		if changed {
			if _, rerr := w.quests.RefreshLedger(ctx, w.role); rerr != nil {
				return nil, rerr
			}
			active, err := w.quests.Active(ctx, w.role)
			if err != nil {
				return nil, err
			}
			qpkts, err := w.questTriggerPackets("hunt_quest_triggers", active)
			if err != nil {
				return nil, err
			}
			plan = append(plan, qpkts...)
		}
	}
	if !w.deathSent[uint16(r.Entity)] {
		body := protocol.MonsterDeathConfirmed(uint16(r.Entity))
		if w.nativeSpacetimeRun() && w.spacetime.terminalDrops != nil {
			rows, err := w.spacetimeTerminalDrops(uint16(r.Entity))
			if err != nil {
				return nil, err
			}
			if len(rows) > 0 {
				body, err = protocol.MonsterDeathDrops(uint16(r.Entity), rows)
				if err != nil {
					return nil, err
				}
			}
		}
		isDynamicHellEnemy := w.activeDungeon.IsHellRoom() && w.activeDungeon.DynamicEntities != nil && w.activeDungeon.DynamicEntities[uint16(r.Entity)]
		guidanceDummyBurst := false
		if w.loot != nil && !unowned && (hasSourceMonster || isDynamicHellEnemy) && !w.nativeSpacetimeRun() && !w.activeDungeon.Definition.Tournament {
			partyRun, hasPartyRun := w.partyRun()
			if hasPartyRun {
				partyRun.mu.Lock()
			}
			var rows []protocol.SceneDrop
			err := w.ensureDropSession()
			if err == nil {
				rows, err = w.drops.Death(w.activeDungeon, uint16(r.Entity))
			}
			if hasPartyRun {
				partyRun.mu.Unlock()
			}
			if err != nil {
				return nil, err
			}
			body, err = protocol.MonsterDeathDrops(uint16(r.Entity), rows)
			if err != nil {
				return nil, err
			}
		} else if w.loot != nil && isDynamicHellEnemy && w.activeDungeon.Definition.IsGuidanceOfWisdom() && w.activeDungeon.Room.Boss && w.activeDungeon.HasEmbeddedHellPillar() && w.activeDungeon.RoomCleared() && unowned {
			partyRun, hasPartyRun := w.partyRun()
			if hasPartyRun {
				partyRun.mu.Lock()
			}
			var rows []protocol.SceneDrop
			err := w.ensureDropSession()
			if err == nil {
				rows, err = w.drops.GuidancePillarBurst(w.activeDungeon)
			}
			if hasPartyRun {
				partyRun.mu.Unlock()
			}
			if err != nil {
				return nil, err
			}
			if len(rows) > 0 {
				body, err = protocol.MonsterDeathDrops(uint16(r.Entity), rows)
				if err != nil {
					return nil, err
				}
				guidanceDummyBurst = true
			}
			w.activeDungeon.MarkHellPillarBroken(w.activeDungeon.Room.Map)
		}
		if w.activeDungeon.Definition.IsGuidanceOfWisdom() && w.activeDungeon.Room.Boss && w.activeDungeon.HasEmbeddedHellPillar() && w.activeDungeon.RoomCleared() && w.activeDungeon.HellPillarBroken[w.activeDungeon.Room.Map] {
			w.activeDungeon.CompleteGuidancePillarBossRoom()
		}
		plan = append(plan, outboundPacket{"monster_death_confirmed", 0, 38, body})
		if guidanceDummyBurst {
			// Record peer death dedupe without forwarding leader's own Guidance drops,
			// then roll each real peer's independent GuidancePillarBurst.
			w.partyBroadcastMonsterDeath(uint16(r.Entity), nil, unowned, hasSourceMonster)
			w.partyBroadcastHellPillarDrops(uint16(r.Entity))
		} else {
			w.partyBroadcastMonsterDeath(uint16(r.Entity), body, unowned, hasSourceMonster)
		}
		if w.loot != nil && w.quests != nil && !unowned && hasSourceMonster && !w.nativeSpacetimeRun() && !w.nativeLegacyDungeonRun() {
			qctx, qcancel := context.WithTimeout(context.Background(), 5*time.Second)
			questDrops, qdErr := w.quests.QuestDropsForKill(qctx, w.role, w.activeDungeon, uint16(r.Entity), nil)
			if qdErr != nil {
				qcancel()
				return nil, qdErr
			}
			if len(questDrops) > 0 {
				dropKey := fmt.Sprintf("monster-quest-drop:%s:%d:%d", w.activeDungeon.RunID, w.activeDungeon.Room.Map, r.Entity)
				qpkts, qErr := w.grantDirectQuestDrops(qctx, dropKey, questDrops, "monster_quest_drop_inventory")
				qcancel()
				if qErr != nil {
					return nil, qErr
				}
				plan = append(plan, qpkts...)
			} else {
				qcancel()
			}
		}
	}
	if w.progression != nil && !unowned && hasSourceMonster && !w.nativeLegacyDungeonRun() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		previousLevel := w.level
		saved, _, err := w.progression.Monster(ctx, w.role, w.activeDungeon, uint16(r.Entity))
		cancel()
		if err != nil {
			return nil, err
		}
		// Preserve the current scene identity; storage's wire column is a
		// durable roster identity rather than a new scene allocation.
		saved.WireID = w.role.WireID
		p, err := character.ExperiencePayload(saved)
		if err != nil {
			return nil, err
		}
		w.role = saved
		w.level = p[0]
		plan = append(plan, outboundPacket{"monster_experience_updated", 0, 37, p})
		if w.level > previousLevel {
			if w.characters != nil {
				if skillsBody, serr := w.characters.EntrySkills(w.role); serr == nil {
					plan = append(plan, outboundPacket{"monster_levelup_skills_updated", 0, 19, skillsBody})
					plan = appendDarkKnightCombos(plan, w.characters, w.role)
				}
			}
			plan = append(plan, w.onInteractiveEventLevelUp(time.Now())...)
		}
		if w.quests != nil && w.level != previousLevel {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			available, err := w.availableQuestPayload(ctx)
			cancel()
			if err != nil {
				return nil, err
			}
			plan = append(plan, outboundPacket{"level_available_quests", 0, 21, available})
		}
	}
	if !unowned && hasSourceMonster && !w.nativeLegacyDungeonRun() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		plan = append(plan, w.onActivityKill(ctx)...)
		cancel()
	}
	if mcDynHell := w.activeDungeon.IsHellRoom() && w.activeDungeon.DynamicEntities != nil && w.activeDungeon.DynamicEntities[uint16(r.Entity)]; !unowned && (hasSourceMonster || mcDynHell) && !w.nativeLegacyDungeonRun() && !w.activeDungeon.Definition.Tournament {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		plan = append(plan, w.onMonsterCollectionKill(ctx, uint16(r.Entity), mcDynHell)...)
		cancel()
	}
	if !w.activeDungeon.Completed() && w.activeDungeon.RoomCleared() && w.quests != nil && w.dungeons != nil && !w.nativeLegacyDungeonRun() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		active, changed, err := w.quests.SettleClearedRoomMaps(ctx, w.role, w.activeDungeon, w.dungeons.Source.Checksum)
		cancel()
		if err != nil {
			return nil, err
		}
		if changed {
			qpkts, err := w.questTriggerPackets("room_clear_quest_triggers", active)
			if err != nil {
				return nil, err
			}
			plan = append(plan, qpkts...)
		}
	}
	completed, err := w.completeDungeon()
	if err != nil {
		return nil, err
	}
	return append(plan, completed...), nil
}

func (w *worldSession) bossCheck(p []byte) ([]outboundPacket, error) {
	if w.nativeWisdomEntryRun() {
		return nil, fmt.Errorf("Wisdom preview requires the original pillar settlement")
	}
	r, err := protocol.DecodeBossCheck(p)
	if err != nil {
		return nil, err
	}
	if w.partyContainsActor(r.Actor) {
		r.Actor = w.role.WireID
	}
	if w.activeDungeon != nil && w.activeDungeon.Completed() {
		return w.completeDungeon()
	}
	if err = w.activeDungeon.BossCheck(r, w.role.WireID); err != nil {
		return nil, err
	}
	return w.completeDungeon()
}

func (w *worldSession) completeDungeon() ([]outboundPacket, error) {
	if !w.activeDungeon.Completed() || w.completionSent {
		return nil, nil
	}
	var plan []outboundPacket
	if w.quests != nil && w.dungeons != nil && !w.nativeLegacyDungeonRun() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		stage := false
		if w.mirkwoodRoom(76136) {
			var err error
			stage, err = w.storyChild(ctx, 3054)
			if err != nil {
				return nil, err
			}
		}
		active, err := w.quests.MapClear(ctx, w.role, w.activeDungeon, w.dungeons.Source.Checksum)
		if err != nil {
			return nil, err
		}
		qpkts, err := w.questTriggerPackets("map_clear_quest_triggers", active)
		if err != nil {
			return nil, err
		}
		plan = append(plan, qpkts...)
		if stage {
			more, err := w.settleStoryChild(ctx, 3054)
			if err != nil {
				return nil, err
			}
			plan = append(plan, more...)
		}
	}
	if w.activeDungeon.Definition.Tournament {
		rewardPkt, err := w.tournamentClearRewardPacket()
		if err != nil {
			return nil, err
		}
		plan = append(plan, rewardPkt)
	} else {
		// Normal bosses require a matching target acknowledgment. The scripted
		// Lorien finale has no boss entity; do not invent one for the client.
		if target := w.activeDungeon.CompletionTarget(); target != 0 {
			body, err := protocol.BossCheckConfirmed(target)
			if err != nil {
				return nil, err
			}
			plan = append(plan, outboundPacket{"boss_check_confirmed", 0, 115, body})
		}
		plan = append(plan, outboundPacket{"dungeon_clear_enabled", 0, 31, protocol.DungeonClearEnabled()})
	}
	if w.activeDungeon != nil {
		plan = append(plan, w.checkTitleBookAfterDungeonClear(w.activeDungeon.Definition.ID)...)
	}
	return plan, nil
}
func (w *worldSession) moveDungeonRoom(p []byte) (*dungeon.Session, []outboundPacket, error) {
	if w.activeDungeon == nil || w.dungeons == nil {
		return nil, nil, fmt.Errorf("room transition without active run")
	}
	if w.wisdomTerminalSettled() {
		return nil, nil, fmt.Errorf("settled Wisdom terminal must exit to town, not reopen a room")
	}
	moveReq, e := protocol.DecodeMoveDungeonRoomRequest(p)
	if e != nil {
		return nil, nil, e
	}
	xy := moveReq.Target
	if w.hasMultiplayerParty() && w.activeDungeon.Room.X == xy[0] && w.activeDungeon.Room.Y == xy[1] && !moveReq.Layered {
		// Another real party member already transitioned the shared dungeon into this room.
		return nil, []outboundPacket{{"dungeon_move_ack", 1, 45, []byte{1}}}, nil
	}
	wisdomMove := w.nativeWisdomEntryRun()
	source := w.dungeons
	if w.nativeHalloweenRun() {
		source = &w.halloween.catalog
	} else if w.nativeSpacetimeRun() {
		source = &w.spacetime.catalog
	} else if wisdomMove {
		if e := w.checkWisdomPaidArrivalMove(xy); e != nil {
			return nil, nil, e
		}
		source = &w.wisdom.entry.catalog
	} else if w.activeDungeonCatalog != nil && w.activeDungeonCatalog.Dungeons[w.activeDungeon.Definition.ID].ID != 0 {
		source = w.activeDungeonCatalog
	}
	if moveReq.Layered && xy == [2]byte{w.activeDungeon.Room.X, w.activeDungeon.Room.Y} {
		var nextMapID uint32
		if w.activeDungeon.LayerStep < len(w.activeDungeon.Room.LayeredMaps) {
			nextMapID = w.activeDungeon.Room.LayeredMaps[w.activeDungeon.LayerStep]
		} else if w.activeDungeon.LayerStep > 0 {
			for _, r := range w.activeDungeon.Maze.Rooms {
				if [2]byte{r.X, r.Y} == xy {
					nextMapID = r.Map
					break
				}
			}
		}
		if nextMapID != 0 {
			if _, ok := source.Maps[nextMapID]; !ok && w.dungeonPVF != nil {
				if rec, err := w.dungeonPVF.lookupMap(nextMapID); err == nil {
					cloned := *source
					mapsCopy := make(map[uint32]catalog.ScriptRecord, len(source.Maps)+1)
					for k, v := range source.Maps {
						mapsCopy[k] = v
					}
					mapsCopy[nextMapID] = rec
					cloned.Maps = mapsCopy
					source = &cloned
				}
			}
		}
	}
	next, e := w.activeDungeon.MoveWithMode(*source, xy, moveReq.Layered)
	if e != nil {
		return nil, nil, e
	}
	if wisdomMove && (next.RunID != w.wisdomEntryRun || next.Room.Map != catalog.WisdomDungeonBoss || !next.Room.Boss) {
		return nil, nil, fmt.Errorf("paid Wisdom route did not reach the pinned terminal map")
	}
	var campfirePackets []outboundPacket
	if _, seen := w.activeDungeon.Visited[next.Room.Map]; !seen {
		now := time.Now()
		w.addHalloweenWisp(next, now)
		campfirePackets = w.addCampfireEmber(next, now)
	}
	var seed uint32
	if e = binary.Read(rand.Reader, binary.LittleEndian, &seed); e != nil {
		return nil, nil, e
	}
	// Every room uses the US100 layout. Returning to an already-visited cleared
	// room emits the 16-byte revisit body (flag=0 -> 0x1434e2c5f -> 0x1434e32ad
	// -> 0x143b6494e) so the client reuses its cached CMap instead of rebuilding
	// it and re-firing [basic action] [LIMIT] 1 triggers. Fresh rooms and
	// revisits that still have live combat monsters, an unbroken Hell pillar, or
	// detached Path B Hell wave actors continue to send flag=1.
	var layerMode byte
	var revisit bool
	_, alreadyVisited := w.activeDungeon.Visited[next.Room.Map]
	if next.LayerStep > w.activeDungeon.LayerStep {
		layerMode = 1
	} else if next.LayerStep < w.activeDungeon.LayerStep && next.Room.X == w.activeDungeon.Room.X && next.Room.Y == w.activeDungeon.Room.Y {
		layerMode = 2
		revisit = alreadyVisited
	} else if alreadyVisited {
		// Re-entering a previously visited room whose normal combat monsters are
		// cleared must use Revisit=true (16-byte NOTI 29, flag=0 -> 0x1434e2c5f ->
		// 0x1434e32ad -> 0x143b6494e) so the client reuses its cached CMap instead
		// of recreating it and re-firing [basic action] [LIMIT] 1 triggers (e.g.,
		// Anton Strongleg 310023.act `[DUNGEON SYMBOL SET] Strongleg 0`, which
		// otherwise resets Strongleg back to 0 and keeps dummy_barr 61226 sealed).
		// Keep flag=1 only when living normal combat monsters still need spawning,
		// an unbroken Hell pillar still needs to spawn, or a Path B (non-embedded)
		// Hell room still has living wave actors that must respawn detached.
		normalAlive := false
		for _, m := range next.LivingMonsters() {
			if !m.SpecialPassiveObject && !m.NonCombat && !m.CanPass && !dungeon.IsRidableMonster(m.Template) {
				normalAlive = true
				break
			}
		}
		needsHellSpawn := next.NeedsHellPillar() && !(next.HellSpawned[next.Room.Map] && next.HellPillarBroken[next.Room.Map])
		pathBHellWaveAlive := next.IsHellRoom() && !next.HasEmbeddedHellPillar() && next.HellPillarBroken[next.Room.Map] && len(next.LivingMonsters()) > 0
		if !normalAlive && !needsHellSpawn && !pathBHellWaveAlive {
			revisit = true
		}
	}
	var monsters []protocol.DungeonMonster
	if !revisit {
		if next.NeedsHellPillar() {
			next.EnsureHellPartyWave(seed)
		}
		// Party AI teammates are real CUserCharac players transferred natively
		// by MoveObjectsToNextRoom Loop 1; send only dungeon room monsters.
		monsters = next.LivingMonsters()
		// If a Path B Hell pillar was already broken before leaving this room,
		// respawn surviving wave actors unlocked so they are not trapped inside a pillar.
		if next.IsHellRoom() && !next.HasEmbeddedHellPillar() && next.HellPillarBroken[next.Room.Map] {
			detached := make([]protocol.DungeonMonster, len(monsters))
			copy(detached, monsters)
			for i := range detached {
				if detached[i].SpecialPassiveObject {
					detached[i].SpecialPassiveObject = false
					detached[i].SpecialPassiveObjectIndex = 0
					detached[i].HellWave = 0
				}
			}
			monsters = detached
		}
	}
	body, e := protocol.StartMapUS100(protocol.StartMapState{Position: xy, LayerMode: layerMode, Revisit: revisit, IsHellRoom: next.HellRoomFlag(), HellDifficulty: next.HellDifficultyFlag(), Seed: seed, Map: next.Room.Map, Monsters: monsters})
	if e != nil {
		return nil, nil, e
	}
	plan := []outboundPacket{{"dungeon_move_ack", 1, 45, []byte{1}}, {"dungeon_next_map_sent", 0, 29, body}}
	plan = append(plan, campfirePackets...)
	return next, plan, nil
}

func (w *worldSession) toggleFatigueExpress(ctx context.Context, p []byte, now time.Time) ([]outboundPacket, bool, error) {
	if w == nil || w.role.ID == 0 || w.fatigue == nil {
		return nil, false, fmt.Errorf("fatigue express requires active character and fatigue service")
	}
	if w.activeDungeon != nil {
		return nil, false, fmt.Errorf("cannot toggle fatigue express inside an active dungeon")
	}
	enabled, err := protocol.DecodeFatigueExpress(p)
	if err != nil {
		return nil, false, err
	}
	fp, err := w.fatigue.SetExpress(ctx, w.account, w.role.ID, enabled, now)
	if err != nil {
		return nil, false, err
	}
	return []outboundPacket{
		{"fatigue_express_ack", 1, protocol.CmdFatigueExpress, protocol.FatigueExpressAck(true, 0)},
		{"fatigue_express_updated", 0, protocol.NotiFatigueExpress, protocol.FatigueExpressStatus(fp.Express, 100)},
	}, fp.Express, nil
}

func dungeonSelectRefusalCode(err error) uint16 {
	if errors.Is(err, storage.ErrFatigueExhausted) {
		return protocol.DungeonSelectErrFatigue
	}
	if errors.Is(err, ErrHellTicketInsufficient) {
		return protocol.DungeonSelectErrMaterial
	}
	if err == nil {
		return protocol.DungeonSelectErrIneligible
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "daily"):
		return protocol.DungeonSelectErrDailyLimit
	case strings.Contains(lower, "ticket") || strings.Contains(lower, "material") || strings.Contains(lower, "stone"):
		return protocol.DungeonSelectErrMaterial
	case strings.Contains(lower, "level"):
		return protocol.DungeonSelectErrLevelTooLow
	default:
		return protocol.DungeonSelectErrIneligible
	}
}

func (w *worldSession) dungeonSelectRefusalPlan(err error) []outboundPacket {
	code := dungeonSelectRefusalCode(err)
	slot := byte(0)
	var ticketErr *hellTicketInsufficientError
	if errors.As(err, &ticketErr) {
		slot = ticketErr.slot
	}
	var plan []outboundPacket
	needPartyBootstrap := code == protocol.DungeonSelectErrFatigue ||
		(code == protocol.DungeonSelectErrMaterial && w != nil && !w.soloPartyReady && !w.hasAIParty())
	if needPartyBootstrap && w != nil && w.role.WireID != 0 && w.role.WireID != 65535 {
		// MinimalGate omits NOTI 9 during CMD 15, leaving client party slot 0 NULL
		// on fresh logins; send SoloPartyInfoContext first so ACK 16 (0x16, slot 0)
		// resolves the local character and displays DSTR 49061.
		if party, perr := protocol.SoloPartyInfoContext(w.role.WireID, w.channelCtx); perr == nil {
			plan = append(plan, outboundPacket{
				Name:    "dungeon_fatigue_party_bootstrap",
				Kind:    0,
				ID:      9,
				Payload: party,
			})
		}
	}
	return append(plan, outboundPacket{
		Name:    "dungeon_select_refused",
		Kind:    1,
		ID:      16,
		Payload: protocol.DungeonSelectRefused(code, slot),
	})
}
