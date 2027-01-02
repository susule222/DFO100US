package main

import (
	"context"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	realActorMin   uint16 = 1
	realActorMax   uint16 = 19999
	townAIActorMax uint16 = 29998
)

func isTownAIActorID(id uint16) bool {
	return id >= townAIActorBase && id <= townAIActorMax
}

type partyMember struct {
	ActorID uint16
	IsAI    bool
	Session *worldSession // non-nil for real human players
	AI      *townAIPlayer // snapshot/owner reference for AI members
}

type pendingPartyInvite struct {
	InviterActor uint16
	PartyID      uint16
	CreatedAt    time.Time
}

type pendingGuildInvite struct {
	GuildID      uint32
	CallerCharID int64
	CallerActor  uint16
	CallerName   string
	CreatedAt    time.Time
}

type partyDungeonRun struct {
	mu            sync.Mutex
	Shared        *dungeon.Session
	Seed          uint32
	LoadedActors  map[uint16]bool
	DeadConfirmed map[uint16]bool
	SharedDrops   *loot.Session
	DropsTaken    map[uint32]bool
	FreeChoices   [4]byte
	PaidChoices   [4]byte
	PaidRewards   [4][]protocol.CardReward
	NeoExtra      [4]bool
	ResultSent    map[uint16]bool
	CompletedSent map[uint16]bool
	Selecting     bool
}

func newPartyDungeonRun(s *dungeon.Session, seed uint32) *partyDungeonRun {
	return &partyDungeonRun{
		Shared:        s,
		Seed:          seed,
		LoadedActors:  make(map[uint16]bool),
		DeadConfirmed: make(map[uint16]bool),
		DropsTaken:    make(map[uint32]bool),
		FreeChoices:   [4]byte{0xff, 0xff, 0xff, 0xff},
		PaidChoices:   [4]byte{0xff, 0xff, 0xff, 0xff},
		ResultSent:    make(map[uint16]bool),
		CompletedSent: make(map[uint16]bool),
	}
}

type multiParty struct {
	ID          uint16
	ChannelCtx  [2]byte
	Title       string
	Capacity    byte
	LootRule    byte
	MinLevel    uint16
	DungeonID   uint16
	LeaderActor uint16
	Members     []partyMember
	Dungeon     *partyDungeonRun
}

type partyMemberSnapshot struct {
	ActorID uint16
	IsAI    bool
	Session *worldSession
	AI      *townAIPlayer
}

type partySnapshot struct {
	ID          uint16
	ChannelCtx  [2]byte
	Title       string
	Capacity    byte
	LootRule    byte
	MinLevel    uint16
	DungeonID   uint16
	LeaderActor uint16
	Members     []partyMemberSnapshot
	Dungeon     *partyDungeonRun
}

func (s partySnapshot) actorIDs() []uint16 {
	ids := make([]uint16, 0, len(s.Members))
	for _, m := range s.Members {
		ids = append(ids, m.ActorID)
	}
	return ids
}

func (s partySnapshot) aiIDs() []uint16 {
	var ids []uint16
	for _, m := range s.Members {
		if m.IsAI {
			ids = append(ids, m.ActorID)
		}
	}
	return ids
}

func (s partySnapshot) realSessions() []*worldSession {
	var out []*worldSession
	for _, m := range s.Members {
		if !m.IsAI && m.Session != nil {
			out = append(out, m.Session)
		}
	}
	return out
}

func (s partySnapshot) hasAI() bool {
	for _, m := range s.Members {
		if m.IsAI {
			return true
		}
	}
	return false
}

func (s partySnapshot) slotOf(actor uint16) int {
	for i, m := range s.Members {
		if m.ActorID == actor {
			return i
		}
	}
	return -1
}

func (s partySnapshot) contains(actor uint16) bool {
	return s.slotOf(actor) >= 0
}

type activePersonalShop struct {
	OwnerWireID  uint16
	OwnerCharID  int64
	OwnerSession *worldSession
	ChannelCtx   [2]byte
	ShopType     byte
	ShopLevel    byte
	Fee          uint32
	Endurance    uint32
	TotalEarned  uint32
	TownID       uint32
	AreaID       uint32
	X            uint16
	Y            uint16
	SkinParam    byte
	Rarities     []byte
}

func (s *activePersonalShop) wireInfo() protocol.PersonalShopWireInfo {
	var rars []byte
	if len(s.Rarities) > 0 {
		rars = append([]byte(nil), s.Rarities...)
	}
	return protocol.PersonalShopWireInfo{
		ShopType:    s.ShopType,
		OwnerWireID: s.OwnerWireID,
		ShopLevel:   s.ShopLevel,
		TownID:      s.TownID,
		AreaID:      s.AreaID,
		X:           s.X,
		Y:           s.Y,
		Fee:         s.Fee,
		SkinParam:   s.SkinParam,
		Rarities:    rars,
	}
}

type worldHub struct {
	mu                  sync.Mutex
	byActor             map[uint16]*worldSession
	bySession           map[*worldSession]uint16
	parties             map[uint16]*multiParty
	pendingInvites      map[uint16]pendingPartyInvite
	pendingGuildInvites map[int64]pendingGuildInvite
	personalShops       map[uint16]*activePersonalShop
	dnlLandmarks        map[uint32]protocol.DNLLandmarkEntry
	nextPartyID         uint16
}

func newWorldHub() *worldHub {
	return &worldHub{
		byActor:             make(map[uint16]*worldSession),
		bySession:           make(map[*worldSession]uint16),
		parties:             make(map[uint16]*multiParty),
		pendingInvites:      make(map[uint16]pendingPartyInvite),
		pendingGuildInvites: make(map[int64]pendingGuildInvite),
		personalShops:       make(map[uint16]*activePersonalShop),
		dnlLandmarks:        make(map[uint32]protocol.DNLLandmarkEntry),
		nextPartyID:         1,
	}
}

var (
	globalHubOnce sync.Once
	globalHubInst *worldHub
)

func globalWorldHub() *worldHub {
	globalHubOnce.Do(func() {
		globalHubInst = newWorldHub()
	})
	return globalHubInst
}

func (w *worldSession) worldHub() *worldHub {
	if w != nil && w.hub != nil {
		return w.hub
	}
	return globalWorldHub()
}

func (h *worldHub) FindSessionByActor(actorID uint16) *worldSession {
	if h == nil || actorID == 0 || actorID == 0xffff {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.byActor[actorID]
}

func parseIPv4OrLoopback(addr net.Addr) [4]byte {
	loopback := [4]byte{127, 0, 0, 1}
	if addr == nil {
		return loopback
	}
	switch a := addr.(type) {
	case *net.TCPAddr:
		if v4 := a.IP.To4(); v4 != nil && !v4.IsUnspecified() {
			return [4]byte{v4[0], v4[1], v4[2], v4[3]}
		}
	case *net.UDPAddr:
		if v4 := a.IP.To4(); v4 != nil && !v4.IsUnspecified() {
			return [4]byte{v4[0], v4[1], v4[2], v4[3]}
		}
	default:
		host, _, err := net.SplitHostPort(addr.String())
		if err == nil {
			if ip := net.ParseIP(host); ip != nil {
				if v4 := ip.To4(); v4 != nil && !v4.IsUnspecified() {
					return [4]byte{v4[0], v4[1], v4[2], v4[3]}
				}
			}
		}
	}
	return loopback
}

func (h *worldHub) allocateActorLocked(preferred uint16) uint16 {
	if preferred >= realActorMin && preferred <= realActorMax {
		if _, used := h.byActor[preferred]; !used {
			return preferred
		}
	}
	for id := realActorMin; id <= realActorMax; id++ {
		if _, used := h.byActor[id]; !used {
			return id
		}
	}
	return preferred
}

func (h *worldHub) allocPartyIDLocked() uint16 {
	for tries := 0; tries < 65000; tries++ {
		id := h.nextPartyID
		h.nextPartyID++
		if h.nextPartyID == 0 || h.nextPartyID >= 65000 {
			h.nextPartyID = 1
		}
		if id == 0 {
			continue
		}
		if _, used := h.parties[id]; !used {
			return id
		}
	}
	return 1
}

// Register adds w to the hub with a guaranteed unique active WireID in 1..19999.
// If w was already registered, its previous slot is replaced cleanly.
// Any stale session belonging to the same account or character on another channel
// socket is evicted and closed to prevent dual-live race conditions on channel switch.
func (h *worldHub) Register(w *worldSession) uint16 {
	if h == nil || w == nil || w.role.ID == 0 {
		return 0
	}
	var stale []*worldSession
	h.mu.Lock()
	for other, oldID := range h.bySession {
		if other == nil || other == w {
			continue
		}
		if (w.account > 0 && other.account == w.account) || other.role.ID == w.role.ID {
			delete(h.bySession, other)
			if h.byActor[oldID] == other {
				delete(h.byActor, oldID)
			}
			delete(h.pendingInvites, oldID)
			stale = append(stale, other)
		}
	}
	if old, ok := h.bySession[w]; ok {
		if old == w.role.WireID && h.byActor[old] == w {
			h.mu.Unlock()
			for _, other := range stale {
				globalArenaRooms().LeaveSession(other)
				if other.conn != nil {
					_ = other.conn.Close()
				}
			}
			return old
		}
		delete(h.byActor, old)
		delete(h.bySession, w)
	}
	assigned := h.allocateActorLocked(w.role.WireID)
	w.role.WireID = assigned
	w.hub = h
	h.byActor[assigned] = w
	h.bySession[w] = assigned
	h.mu.Unlock()
	for _, other := range stale {
		globalArenaRooms().LeaveSession(other)
		if other.conn != nil {
			_ = other.conn.Close()
		}
	}
	return assigned
}

// ChannelUserCount returns the live number of online characters connected to channelID.
func (h *worldHub) ChannelUserCount(channelID uint32) uint32 {
	if h == nil || channelID == 0 {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var n uint32
	for s := range h.bySession {
		if s != nil && s.role.ID > 0 && uint32(s.channelCtx[1]) == channelID {
			n++
		}
	}
	return n
}

func (h *worldHub) LookupByActor(actor uint16) *worldSession {
	if h == nil || actor == 0 || actor == 0xffff {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.byActor[actor]
}

func (h *worldHub) LookupByName(name string) *worldSession {
	if h == nil {
		return nil
	}
	target := strings.TrimSpace(name)
	if target == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.bySessionMapLocked() {
		if strings.EqualFold(s.role.Name, target) {
			return s
		}
	}
	return nil
}

func (h *worldHub) LookupByCharID(charID int64) *worldSession {
	if h == nil || charID <= 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.bySessionMapLocked() {
		if s.role.ID == charID {
			return s
		}
	}
	return nil
}

// NotifyNewMail pushes NOTI 99 to an online character immediately when a new mail arrives.
func (h *worldHub) NotifyNewMail(charID int64, unreadCount int) {
	target := h.LookupByCharID(charID)
	if target == nil {
		return
	}
	h.pushPackets(target, []outboundPacket{{
		Name:    "mailbox_new_mail_notify",
		Kind:    0,
		ID:      protocol.NotiNewMail,
		Payload: protocol.NewMailNotify(unreadCount),
	}})
}

func (h *worldHub) bySessionMapLocked() map[uint16]*worldSession {
	return h.byActor
}

func (h *worldHub) AreaPeers(w *worldSession) []*worldSession {
	if h == nil || w == nil || w.role.ID == 0 {
		return nil
	}
	town, area := w.state.Position.Town, w.state.Position.Area
	ch := w.channelCtx
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*worldSession
	for _, other := range h.byActor {
		if other == nil || other == w || other.role.ID == 0 {
			continue
		}
		if other.channelCtx != ch {
			continue
		}
		if other.activeDungeon != nil || other.selectingDungeon {
			continue
		}
		if other.state.Position.Town == town && other.state.Position.Area == area {
			out = append(out, other)
		}
	}
	return out
}

func (h *worldHub) AreaPeersAt(exclude *worldSession, ch [2]byte, town, area uint32) []*worldSession {
	if h == nil || town == 0 || town == 136 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*worldSession
	for _, other := range h.byActor {
		if other == nil || other == exclude || other.role.ID == 0 {
			continue
		}
		if other.channelCtx != ch {
			continue
		}
		if other.activeDungeon != nil || other.selectingDungeon {
			continue
		}
		if other.state.Position.Town == town && other.state.Position.Area == area {
			out = append(out, other)
		}
	}
	return out
}

func (h *worldHub) AllOnlinePeers(exclude *worldSession) []*worldSession {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*worldSession
	for _, other := range h.byActor {
		if other == nil || other == exclude || other.role.ID == 0 {
			continue
		}
		out = append(out, other)
	}
	return out
}

func (h *worldHub) PartySnapshotOf(w *worldSession) (partySnapshot, bool) {
	if h == nil || w == nil {
		return partySnapshot{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if w.party == nil {
		return partySnapshot{}, false
	}
	return snapshotPartyLocked(w.party), true
}

func snapshotPartyLocked(p *multiParty) partySnapshot {
	snap := partySnapshot{
		ID:          p.ID,
		ChannelCtx:  p.ChannelCtx,
		Title:       p.Title,
		Capacity:    p.Capacity,
		LootRule:    p.LootRule,
		MinLevel:    p.MinLevel,
		DungeonID:   p.DungeonID,
		LeaderActor: p.LeaderActor,
		Members:     make([]partyMemberSnapshot, len(p.Members)),
		Dungeon:     p.Dungeon,
	}
	for i, m := range p.Members {
		snap.Members[i] = partyMemberSnapshot{
			ActorID: m.ActorID,
			IsAI:    m.IsAI,
			Session: m.Session,
			AI:      m.AI,
		}
	}
	return snap
}

func (h *worldHub) ensurePartyLocked(leader *worldSession) *multiParty {
	if leader.party != nil {
		return leader.party
	}
	pid := h.allocPartyIDLocked()
	p := &multiParty{
		ID:          pid,
		ChannelCtx:  leader.channelCtx,
		Capacity:    partyMaxMembers,
		LeaderActor: leader.role.WireID,
		Members: []partyMember{
			{ActorID: leader.role.WireID, IsAI: false, Session: leader},
		},
	}
	h.parties[pid] = p
	leader.party = p
	return p
}

func (h *worldHub) mirrorPartyAIToSessions(snap partySnapshot) {
	aiIDs := snap.aiIDs()
	inParty := len(snap.Members) > 0
	for _, sess := range snap.realSessions() {
		st := sess.aiState()
		st.mu.Lock()
		if len(aiIDs) > 0 {
			mgr := sess.ensureTownAILocked()
			for _, m := range snap.Members {
				if m.IsAI && m.AI != nil {
					mgr.RegisterSharedPartyAI(m.AI)
				}
			}
			st.party = append([]uint16(nil), aiIDs...)
		} else {
			st.party = nil
		}
		st.inParty = inParty
		if snap.LeaderActor != sess.role.WireID && isTownAIActorID(snap.LeaderActor) {
			st.leaderActor = snap.LeaderActor
		} else {
			st.leaderActor = 0
		}
		sess.soloPartyReady = inParty
		st.mu.Unlock()
	}
}

func (h *worldHub) SetPendingInvite(targetActor uint16, inv pendingPartyInvite) {
	if h == nil || targetActor == 0 {
		return
	}
	inv.CreatedAt = time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pendingInvites[targetActor] = inv
}

func (h *worldHub) TakePendingInvite(targetActor, expectedInviter uint16) (pendingPartyInvite, bool) {
	if h == nil || targetActor == 0 {
		return pendingPartyInvite{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	inv, ok := h.pendingInvites[targetActor]
	if !ok {
		return pendingPartyInvite{}, false
	}
	if expectedInviter != 0 && inv.InviterActor != expectedInviter {
		return pendingPartyInvite{}, false
	}
	if time.Since(inv.CreatedAt) > 2*time.Minute {
		delete(h.pendingInvites, targetActor)
		return pendingPartyInvite{}, false
	}
	delete(h.pendingInvites, targetActor)
	return inv, true
}

func (h *worldHub) ClearPendingInvite(targetActor uint16) {
	if h == nil || targetActor == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.pendingInvites, targetActor)
}

func (h *worldHub) SetPendingGuildInvite(targetCharID int64, inv pendingGuildInvite) {
	if h == nil || targetCharID <= 0 {
		return
	}
	inv.CreatedAt = time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pendingGuildInvites == nil {
		h.pendingGuildInvites = make(map[int64]pendingGuildInvite)
	}
	h.pendingGuildInvites[targetCharID] = inv
}

func (h *worldHub) TakePendingGuildInvite(targetCharID int64) (pendingGuildInvite, bool) {
	if h == nil || targetCharID <= 0 {
		return pendingGuildInvite{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	inv, ok := h.pendingGuildInvites[targetCharID]
	if !ok {
		return pendingGuildInvite{}, false
	}
	delete(h.pendingGuildInvites, targetCharID)
	if time.Since(inv.CreatedAt) > 5*time.Minute {
		return pendingGuildInvite{}, false
	}
	return inv, true
}

func (h *worldHub) OpenPersonalShop(s *activePersonalShop) protocol.PersonalShopWireInfo {
	if h == nil || s == nil || s.OwnerWireID == 0 {
		return protocol.PersonalShopWireInfo{}
	}
	cp := *s
	if len(s.Rarities) > 0 {
		cp.Rarities = append([]byte(nil), s.Rarities...)
	}
	h.mu.Lock()
	if h.personalShops == nil {
		h.personalShops = make(map[uint16]*activePersonalShop)
	}
	h.personalShops[cp.OwnerWireID] = &cp
	info := cp.wireInfo()
	h.mu.Unlock()
	return info
}

func (h *worldHub) ClosePersonalShop(ownerWireID uint16) (*activePersonalShop, bool) {
	if h == nil || ownerWireID == 0 {
		return nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.personalShops[ownerWireID]
	if !ok {
		return nil, false
	}
	delete(h.personalShops, ownerWireID)
	cp := *s
	if len(s.Rarities) > 0 {
		cp.Rarities = append([]byte(nil), s.Rarities...)
	}
	return &cp, true
}

func (h *worldHub) GetPersonalShop(ownerWireID uint16) (*activePersonalShop, bool) {
	if h == nil || ownerWireID == 0 {
		return nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.personalShops[ownerWireID]
	if !ok {
		return nil, false
	}
	cp := *s
	if len(s.Rarities) > 0 {
		cp.Rarities = append([]byte(nil), s.Rarities...)
	}
	return &cp, true
}

func (h *worldHub) UpdatePersonalShopStats(ownerWireID uint16, newEndurance, earnedDelta uint32) (uint32, bool) {
	if h == nil || ownerWireID == 0 {
		return 0, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.personalShops[ownerWireID]
	if !ok {
		return 0, false
	}
	s.Endurance = newEndurance
	s.TotalEarned += earnedDelta
	return s.TotalEarned, true
}

func (h *worldHub) ShopsInTown(ch [2]byte, townID, areaID uint32, excludeWireID uint16) []protocol.PersonalShopWireInfo {
	if h == nil || townID == 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []protocol.PersonalShopWireInfo
	for id, s := range h.personalShops {
		if s == nil || id == excludeWireID {
			continue
		}
		if s.ChannelCtx == ch && s.TownID == townID && s.AreaID == areaID && s.Endurance > 0 {
			out = append(out, s.wireInfo())
		}
	}
	return out
}

func (h *worldHub) BroadcastTownPacket(exclude *worldSession, ch [2]byte, townID, areaID uint32, pkt outboundPacket) {
	if h == nil || townID == 0 {
		return
	}
	peers := h.AreaPeersAt(exclude, ch, townID, areaID)
	if len(peers) == 0 {
		return
	}
	pkts := []outboundPacket{pkt}
	for _, peer := range peers {
		h.pushPackets(peer, pkts)
	}
}

func (h *worldHub) Unregister(w *worldSession) {
	if h == nil || w == nil {
		return
	}
	globalArenaRooms().LeaveSession(w)
	if w.role.ID > 0 {
		globalRaidLobby().leave(w.role.ID)
	}
	var (
		actorID         uint16
		oldTown         uint32
		oldArea         uint32
		oldCh           [2]byte
		hasParty        bool
		closedShop      *activePersonalShop
		landmarkRemoved bool
		landmarkEntries []protocol.DNLLandmarkEntry
		landmarkIDs     []uint32
		landmarkPeers   []*worldSession
	)
	h.mu.Lock()
	id, ok := h.bySession[w]
	if ok {
		actorID = id
		delete(h.bySession, w)
		if h.byActor[id] == w {
			delete(h.byActor, id)
		}
		delete(h.pendingInvites, id)
	} else {
		actorID = w.role.WireID
	}
	oldTown = w.state.Position.Town
	oldArea = w.state.Position.Area
	oldCh = w.channelCtx
	if w.party != nil {
		hasParty = true
	}
	if w.role.ID > 0 {
		delete(h.pendingGuildInvites, w.role.ID)
	}
	if actorID != 0 {
		if s, found := h.personalShops[actorID]; found {
			cp := *s
			closedShop = &cp
			delete(h.personalShops, actorID)
		}
		for ownerKey, lm := range h.dnlLandmarks {
			if lm.ActorID == actorID || (w.role.ID > 0 && ownerKey == uint32(w.role.ID)) {
				delete(h.dnlLandmarks, ownerKey)
				landmarkRemoved = true
			}
		}
		if landmarkRemoved {
			landmarkEntries, landmarkIDs = h.snapshotDNLLandmarksLocked()
			for _, other := range h.byActor {
				if other == nil || other == w || other.role.ID == 0 {
					continue
				}
				if other.state.Position.Town == 150 {
					landmarkPeers = append(landmarkPeers, other)
				}
			}
		}
	}
	h.mu.Unlock()

	if landmarkRemoved && len(landmarkPeers) > 0 {
		pkts := []outboundPacket{
			{"dnl_landmark_list_sync", 0, protocol.NotiDNLLandmarkList, protocol.NotiDNLLandmarkListPayload(landmarkEntries)},
			{"dnl_landmark_state_sync", 0, protocol.NotiDNLLandmarkState, protocol.NotiDNLLandmarkStatePayload(landmarkIDs, 1, 1)},
		}
		for _, peer := range landmarkPeers {
			h.pushPackets(peer, pkts)
		}
	}

	if closedShop != nil {
		h.BroadcastTownPacket(w, closedShop.ChannelCtx, closedShop.TownID, closedShop.AreaID, outboundPacket{
			Name:    "personal_shop_closed",
			Kind:    0,
			ID:      protocol.NotiPersonalShopClosed,
			Payload: protocol.NotiPersonalShopClosedPayload(closedShop.OwnerWireID),
		})
	}
	if hasParty && actorID != 0 {
		h.RemovePartyMember(w, actorID, 0)
	}
	if actorID != 0 && oldTown != 0 {
		h.BroadcastAreaLeave(w, actorID, oldCh, oldTown, oldArea)
	}
	globalPartyP2P().RemoveSession(w)
}

func (h *worldHub) snapshotDNLLandmarksLocked() ([]protocol.DNLLandmarkEntry, []uint32) {
	if len(h.dnlLandmarks) == 0 {
		return nil, nil
	}
	ids := make([]uint32, 0, len(h.dnlLandmarks))
	for ownerID := range h.dnlLandmarks {
		ids = append(ids, ownerID)
	}
	// Deterministic ordering by ownerID.
	for i := 1; i < len(ids); i++ {
		for j := i; j > 0 && ids[j] < ids[j-1]; j-- {
			ids[j], ids[j-1] = ids[j-1], ids[j]
		}
	}
	entries := make([]protocol.DNLLandmarkEntry, 0, len(ids))
	for _, ownerID := range ids {
		entries = append(entries, h.dnlLandmarks[ownerID])
	}
	return entries, ids
}

// UpsertDNLLandmark records or updates an exchange-area (Town 150) landmark and returns the aggregated list.
func (h *worldHub) UpsertDNLLandmark(ownerID uint32, entry protocol.DNLLandmarkEntry) ([]protocol.DNLLandmarkEntry, []uint32) {
	if h == nil {
		return []protocol.DNLLandmarkEntry{entry}, []uint32{ownerID}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dnlLandmarks == nil {
		h.dnlLandmarks = make(map[uint32]protocol.DNLLandmarkEntry)
	}
	h.dnlLandmarks[ownerID] = entry
	return h.snapshotDNLLandmarksLocked()
}

// RemoveDNLLandmarkByActor removes any exchange-area landmark owned by actorID.
func (h *worldHub) RemoveDNLLandmarkByActor(actorID uint16) ([]protocol.DNLLandmarkEntry, []uint32, bool) {
	if h == nil || actorID == 0 {
		return nil, nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	removed := false
	for ownerID, entry := range h.dnlLandmarks {
		if entry.ActorID == actorID {
			delete(h.dnlLandmarks, ownerID)
			removed = true
		}
	}
	if !removed {
		return nil, nil, false
	}
	entries, ids := h.snapshotDNLLandmarksLocked()
	return entries, ids, true
}

// SnapshotDNLLandmarks returns all active Town 150 landmarks.
func (h *worldHub) SnapshotDNLLandmarks() ([]protocol.DNLLandmarkEntry, []uint32) {
	if h == nil {
		return nil, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.snapshotDNLLandmarksLocked()
}

// BroadcastTown pushes packets to all sessions currently in townID (optionally excluding one session).
func (h *worldHub) BroadcastTown(exclude *worldSession, townID uint32, pkts []outboundPacket) {
	if h == nil || townID == 0 || len(pkts) == 0 {
		return
	}
	h.mu.Lock()
	var targets []*worldSession
	for _, other := range h.byActor {
		if other == nil || other == exclude || other.role.ID == 0 {
			continue
		}
		if other.state.Position.Town == townID {
			targets = append(targets, other)
		}
	}
	h.mu.Unlock()
	for _, t := range targets {
		h.pushPackets(t, pkts)
	}
}

func (h *worldHub) pushPackets(target *worldSession, pkts []outboundPacket) {
	if target == nil || target.pushPacket == nil || len(pkts) == 0 {
		return
	}
	for _, pkt := range pkts {
		if err := target.pushPacket(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
			return
		}
	}
}

func (w *worldSession) realUserBasicPacket() (outboundPacket, bool) {
	if w == nil || w.role.ID == 0 || w.role.WireID == 0 || w.role.WireID == 0xffff {
		return outboundPacket{}, false
	}
	if w.characters != nil {
		if payload, err := w.characters.EntryBasicProbeWithDisguise(w.role, w.channelCtx, w.disguiseType, w.disguiseIndex); err == nil {
			return outboundPacket{Name: "real_peer_basic", Kind: 0, ID: 2, Payload: payload}, true
		}
	}
	if len(w.cachedBasic) > 0 {
		return outboundPacket{Name: "real_peer_basic", Kind: 0, ID: 2, Payload: w.cachedBasic}, true
	}
	return outboundPacket{}, false
}

func (w *worldSession) realUserAdditionPacket() (outboundPacket, bool) {
	if w == nil || w.role.ID == 0 || w.role.WireID == 0 || w.role.WireID == 0xffff {
		return outboundPacket{}, false
	}
	if w.characters != nil {
		switchingBlock := w.buildBuffEnhancementSwitchingBlock(context.Background(), w.role, w.vaults)
		if payload, err := w.characters.EntryAdditionStatsWithSwitchingUS100(w.role, switchingBlock); err == nil {
			return outboundPacket{Name: "real_peer_addition", Kind: 0, ID: 2, Payload: payload}, true
		}
		if payload, err := w.characters.EntryAddition(w.role); err == nil {
			return outboundPacket{Name: "real_peer_addition", Kind: 0, ID: 2, Payload: payload}, true
		}
	}
	if len(w.cachedAddition) > 0 {
		return outboundPacket{Name: "real_peer_addition", Kind: 0, ID: 2, Payload: w.cachedAddition}, true
	}
	return outboundPacket{}, false
}

func (w *worldSession) realUserInfoPackets() []outboundPacket {
	var out []outboundPacket
	if b, ok := w.realUserBasicPacket(); ok {
		out = append(out, b)
	}
	if a, ok := w.realUserAdditionPacket(); ok {
		out = append(out, a)
	}
	return out
}

func (w *worldSession) realPeerUserInfoPackets() []outboundPacket {
	if w == nil || w.hub == nil {
		return nil
	}
	peers := w.hub.AreaPeers(w)
	if len(peers) == 0 {
		return nil
	}
	out := make([]outboundPacket, 0, len(peers)*2)
	for _, peer := range peers {
		out = append(out, peer.realUserInfoPackets()...)
	}
	return out
}

func (w *worldSession) realPeerAreaUsers() []protocol.AreaUser {
	if w == nil || w.hub == nil {
		return nil
	}
	peers := w.hub.AreaPeers(w)
	if len(peers) == 0 {
		return nil
	}
	out := make([]protocol.AreaUser, 0, len(peers))
	for _, peer := range peers {
		pos := peer.state.Position
		out = append(out, protocol.AreaUser{
			ActorServerID: peer.role.WireID,
			X:             pos.X,
			Y:             pos.Y,
			Flags:         peer.flags,
		})
	}
	return out
}

func (h *worldHub) BroadcastAreaEnter(w *worldSession) {
	if h == nil || w == nil || w.role.ID == 0 || w.role.WireID == 0 {
		return
	}
	peers := h.AreaPeers(w)
	if len(peers) == 0 {
		return
	}
	pkts := w.realUserInfoPackets()
	if ua, err := w.userAreaPayload(); err == nil {
		pkts = append(pkts, outboundPacket{Name: "real_peer_enter_area", Kind: 0, ID: 23, Payload: ua})
	}
	for _, peer := range peers {
		h.pushPackets(peer, pkts)
	}
}

func (h *worldHub) BroadcastAreaLeave(exclude *worldSession, actorID uint16, ch [2]byte, oldTown, oldArea uint32) {
	if h == nil || actorID == 0 || actorID == 0xffff || oldTown == 0 {
		return
	}
	peers := h.AreaPeersAt(exclude, ch, oldTown, oldArea)
	if len(peers) == 0 {
		return
	}
	leavePayload, err := protocol.UserArea(0, 0, protocol.AreaUser{ActorServerID: actorID})
	if err != nil {
		return
	}
	pkt := []outboundPacket{{Name: "real_peer_leave_area", Kind: 0, ID: 23, Payload: leavePayload}}
	for _, peer := range peers {
		h.pushPackets(peer, pkt)
	}
}

func (h *worldHub) BroadcastTownMove(w *worldSession, x, y uint16, motion byte, speed uint16) {
	if h == nil || w == nil || w.role.ID == 0 || w.role.WireID == 0 {
		return
	}
	peers := h.AreaPeers(w)
	if len(peers) == 0 {
		return
	}
	payload, err := protocol.UserMove(w.role.WireID, x, y, motion, speed)
	if err != nil {
		return
	}
	pkt := []outboundPacket{{Name: "real_peer_move", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}}
	for _, peer := range peers {
		h.pushPackets(peer, pkt)
	}
}

func (w *worldSession) memberUserInfoPackets(snap partySnapshot, excludeActor uint16) []outboundPacket {
	return w.memberUserInfoPacketsFor(snap.Members, excludeActor)
}

func (w *worldSession) memberUserInfoPacketsFor(members []partyMemberSnapshot, excludeActor uint16) []outboundPacket {
	var out []outboundPacket
	for _, m := range members {
		if m.ActorID == excludeActor {
			continue
		}
		if !m.IsAI && m.Session != nil {
			out = append(out, m.Session.realUserInfoPackets()...)
		} else if m.IsAI {
			st := w.aiState()
			st.mu.Lock()
			mgr := w.ensureTownAILocked()
			ai := m.AI
			if ai == nil {
				if looked, ok := mgr.Lookup(m.ActorID); ok {
					ai = looked
				}
			}
			if ai != nil {
				if b, err := mgr.BasicPacket(ai, w.channelCtx); err == nil {
					out = append(out, outboundPacket{Name: "party_ai_basic", Kind: 0, ID: 2, Payload: b})
				}
				if a, err := mgr.AdditionPacket(ai, w.channelCtx); err == nil {
					out = append(out, a)
				}
			}
			st.mu.Unlock()
		}
	}
	return out
}

func (w *worldSession) realUserInspectMode3Packet(target *worldSession, channelCtx [2]byte) (pre []outboundPacket, payload []byte, err error) {
	if target == nil || target.role.WireID == 0 || target.role.WireID == 0xffff {
		return nil, []byte{3, 0, 0}, nil
	}
	if b, ok := target.realUserBasicPacket(); ok {
		pre = append(pre, b)
	}
	if a, ok := target.realUserAdditionPacket(); ok {
		pre = append(pre, a)
	}
	lv := target.level
	if lv <= 0 {
		lv = 1
	}
	payload, err = protocol.UserInfoInspectMode3US224(
		target.role.WireID,
		protocol.EntryAdditionBlock{Level: uint32(lv), HonorLevel: 1, HasHonor: true},
		protocol.EntryStatBlobUS100None(),
		[2][]protocol.EntrySkill{},
		nil,
		w.accountClubName(target.account, target.role.Name),
	)
	if err != nil {
		return nil, nil, err
	}
	_ = channelCtx
	return pre, payload, nil
}
