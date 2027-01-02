package main

import (
	"dfolan/internal/game/protocol"
	"fmt"
	"time"
)

const partyMaxMembers = 4

func (w *worldSession) hasAIParty() bool {
	if w == nil {
		return false
	}
	if w.hub != nil {
		if snap, ok := w.hub.PartySnapshotOf(w); ok {
			return snap.hasAI()
		}
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.party) > 0
}

func (w *worldSession) hasMultiplayerParty() bool {
	if w == nil || w.hub == nil {
		return false
	}
	snap, ok := w.hub.PartySnapshotOf(w)
	if !ok {
		return false
	}
	return len(snap.realSessions()) > 1
}

func (w *worldSession) partySnapshot() (partySnapshot, bool) {
	if w == nil || w.hub == nil {
		return partySnapshot{}, false
	}
	return w.hub.PartySnapshotOf(w)
}

func (w *worldSession) partyMemberCount() int {
	if w == nil {
		return 1
	}
	if snap, ok := w.partySnapshot(); ok {
		n := len(snap.Members)
		if n < 1 {
			return 1
		}
		if n > partyMaxMembers {
			return partyMaxMembers
		}
		return n
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	n := 1 + len(st.party)
	if n > partyMaxMembers {
		return partyMaxMembers
	}
	return n
}

func (w *worldSession) partySlotOf(actor uint16) int {
	if w == nil || actor == 0 {
		return 0
	}
	if snap, ok := w.partySnapshot(); ok {
		if idx := snap.slotOf(actor); idx >= 0 {
			return idx
		}
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	for i, aid := range w.partyMembersLocked() {
		if aid == actor {
			return i
		}
	}
	return 0
}

func (w *worldSession) partyID() uint16 {
	if snap, ok := w.partySnapshot(); ok && snap.ID != 0 {
		return snap.ID
	}
	return 1
}

// dungeonEntrySoloPartyPacket builds the solo NOTI 9 sent just before NOTI 28
// when a solo player uses soloPartyBootstrap. Active AI/multiplayer parties keep
// their real 2-4 player party via townPartyRestorePackets() instead of shrinking.
func (w *worldSession) dungeonEntrySoloPartyPacket() ([]byte, error) {
	return protocol.SoloPartyInfoContext(w.role.WireID, w.channelCtx)
}

func (w *worldSession) partyContainsActor(actor uint16) bool {
	if w == nil || actor == 0 {
		return false
	}
	if snap, ok := w.partySnapshot(); ok {
		return snap.contains(actor)
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return w.partyContainsLocked(actor)
}

func (w *worldSession) hasTownParty() bool {
	if w == nil {
		return false
	}
	if snap, ok := w.partySnapshot(); ok && len(snap.Members) > 0 {
		return true
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.inParty || len(st.party) > 0
}

// partyContainsLocked checks local AI party membership while st.mu is held.
// Callers must check w.partySnapshot() BEFORE locking st.mu to preserve hub.mu -> st.mu order.
func (w *worldSession) partyContainsLocked(actor uint16) bool {
	st := w.aiState()
	for _, id := range st.party {
		if id == actor {
			return true
		}
	}
	return false
}

// partyMembersLocked orders active party members with the current leader at slot 0.
func (w *worldSession) partyMembersLocked() []uint16 {
	st := w.aiState()
	members := make([]uint16, 0, 1+len(st.party))
	if st.leaderActor != 0 && st.leaderActor != w.role.WireID {
		found := false
		for _, id := range st.party {
			if id == st.leaderActor {
				found = true
				break
			}
		}
		if found {
			members = append(members, st.leaderActor)
			members = append(members, w.role.WireID)
			for _, id := range st.party {
				if id != st.leaderActor {
					members = append(members, id)
				}
			}
			return members
		}
	}
	st.leaderActor = 0
	members = append(members, w.role.WireID)
	members = append(members, st.party...)
	return members
}

func (w *worldSession) playerPartySlotLocked() byte {
	for i, aid := range w.partyMembersLocked() {
		if aid == w.role.WireID {
			return byte(i)
		}
	}
	return 0
}

func (w *worldSession) effectiveP2PAdvertiseIP() [4]byte {
	if w != nil && w.localIP != ([4]byte{}) {
		return w.localIP
	}
	return [4]byte{127, 0, 0, 1}
}

func (w *worldSession) syncP2PPeersLocked(p2p *partyP2PResponder, members []uint16) {
	if w == nil || p2p == nil {
		return
	}
	if len(members) <= 1 || w.role.WireID == 0 {
		p2p.RemoveSession(w)
		return
	}
	var playerSlot byte
	aiPeers := make([]p2pRegisteredPeer, 0, len(members)-1)
	for i, aid := range members {
		if aid == w.role.WireID {
			playerSlot = byte(i)
			continue
		}
		aiPeers = append(aiPeers, p2pRegisteredPeer{
			Slot:      byte(i),
			ActorID:   aid,
			CipherKey: peerP2PCipherKey(aid),
			IsAI:      true,
		})
	}
	p2p.SetSessionPeersEx(w, w.role.WireID, playerSlot, w.effectivePlayerP2PCipherKey(), aiPeers)
}

func (w *worldSession) syncAndBuildP2PForSnapshot(snap partySnapshot) (outboundPacket, bool, error) {
	if w == nil || w.role.WireID == 0 {
		return outboundPacket{}, false, nil
	}
	p2p := globalPartyP2P()
	if len(snap.Members) <= 1 {
		p2p.RemoveSession(w)
		return outboundPacket{}, false, nil
	}
	var playerSlot byte
	regPeers := make([]p2pRegisteredPeer, 0, len(snap.Members)-1)
	for i, m := range snap.Members {
		if m.ActorID == w.role.WireID {
			playerSlot = byte(i)
			continue
		}
		key := peerP2PCipherKey(m.ActorID)
		if !m.IsAI && m.Session != nil {
			key = m.Session.effectivePlayerP2PCipherKey()
		}
		regPeers = append(regPeers, p2pRegisteredPeer{
			Slot:      byte(i),
			ActorID:   m.ActorID,
			CipherKey: key,
			IsAI:      m.IsAI,
			Session:   m.Session,
		})
	}
	p2p.SetSessionPeersEx(w, w.role.WireID, playerSlot, w.effectivePlayerP2PCipherKey(), regPeers)

	port := p2p.Port()
	if port == 0 {
		port = dfoUDPPreferPort
	}
	advIP := w.effectiveP2PAdvertiseIP()
	peers := make([]protocol.PartyP2PPeer, 0, len(snap.Members))
	for _, m := range snap.Members {
		key := peerP2PCipherKey(m.ActorID)
		if m.ActorID == w.role.WireID {
			key = w.effectivePlayerP2PCipherKey()
		} else if !m.IsAI && m.Session != nil {
			key = m.Session.effectivePlayerP2PCipherKey()
		}
		ip := advIP
		if !m.IsAI && m.Session != nil {
			ip = m.Session.effectiveP2PAdvertiseIP()
		}
		peers = append(peers, protocol.PartyP2PPeer{
			ActorID:    m.ActorID,
			ExternalIP: ip,
			InternalIP: ip,
			UDPPort:    port,
			CipherKey:  key,
			NATFlag:    0,
			Bandwidth:  512,
			QualityPct: 100,
		})
	}
	payload, err := protocol.PartyP2PInfo(peers)
	if err != nil {
		return outboundPacket{}, false, err
	}
	return outboundPacket{Name: "party_p2p_info", Kind: 0, ID: protocol.NotiPartyP2PInfo, Payload: payload}, true, nil
}

func (w *worldSession) buildPartyP2PInfoLocked() (outboundPacket, bool, error) {
	if w == nil || w.role.WireID == 0 {
		return outboundPacket{}, false, nil
	}
	st := w.aiState()
	members := w.partyMembersLocked()
	p2p := globalPartyP2P()
	w.syncP2PPeersLocked(p2p, members)
	if len(st.party) == 0 {
		return outboundPacket{}, false, nil
	}
	port := p2p.Port()
	if port == 0 {
		port = dfoUDPPreferPort
	}
	playerKey := w.effectivePlayerP2PCipherKey()
	advIP := w.effectiveP2PAdvertiseIP()
	peers := make([]protocol.PartyP2PPeer, 0, len(members))
	for _, aid := range members {
		key := peerP2PCipherKey(aid)
		if aid == w.role.WireID {
			key = playerKey
		}
		peers = append(peers, protocol.PartyP2PPeer{
			ActorID:    aid,
			ExternalIP: advIP,
			InternalIP: advIP,
			UDPPort:    port,
			CipherKey:  key,
			NATFlag:    0,
			Bandwidth:  512,
			QualityPct: 100,
		})
	}
	payload, err := protocol.PartyP2PInfo(peers)
	if err != nil {
		return outboundPacket{}, false, err
	}
	return outboundPacket{Name: "party_p2p_info", Kind: 0, ID: protocol.NotiPartyP2PInfo, Payload: payload}, true, nil
}

func (h *worldHub) buildPartyInfoPayload(snap partySnapshot) ([]byte, error) {
	capVal := snap.Capacity
	if capVal < byte(len(snap.Members)) {
		capVal = byte(len(snap.Members))
	}
	if capVal == 0 || capVal > partyMaxMembers {
		capVal = partyMaxMembers
	}
	return protocol.PartyInfoContext(snap.ID, snap.actorIDs(), capVal, snap.ChannelCtx)
}

func (h *worldHub) broadcastPartyState(snap partySnapshot, name string, extraPkts []outboundPacket, exclude *worldSession) []outboundPacket {
	partyPayload, err := h.buildPartyInfoPayload(snap)
	if err != nil {
		return nil
	}
	var callerOut []outboundPacket
	for _, sess := range snap.realSessions() {
		var pkts []outboundPacket
		if p2pPkt, hasP2P, perr := sess.syncAndBuildP2PForSnapshot(snap); perr == nil && hasP2P {
			pkts = append(pkts, p2pPkt)
		}
		pkts = append(pkts, outboundPacket{Name: name, Kind: 0, ID: 9, Payload: partyPayload})
		pkts = append(pkts, extraPkts...)
		if sess == exclude {
			callerOut = pkts
			continue
		}
		h.pushPackets(sess, pkts)
	}
	return callerOut
}

// broadcastPartyReorder safely updates party slots when members shift indices.
//
// In DFO_unpacked.exe, NOTI 9 (0x143501fb0) calls CParty::SetMember(slot, id)
// in ascending order slot=0..7. When a surviving member moves from slot K to
// slot J < K in a single NOTI 9, slot J binds the member and then slot K->0xffff
// clears its party pointer AND calls CUser::DestroyDungeonCharacter(0x143f035a0),
// leaving [CUser+0x698]==NULL and crashing CMD 41 (0x143d005c0) on dungeon clear.
//
// Fix: emit prePkts (e.g. NOTI 10 using pre-reorder slots) FIRST, then send an
// intermediate clear/reset NOTI 9 for the displaced suffix (or full updateType=3
// reset if the recipient itself shifted), re-send NOTI 2 Mode 0 + Mode 1 to
// recreate CCharacter, and finally emit NOTI 11 + the compacted NOTI 9.
func (h *worldHub) broadcastPartyReorder(snap partySnapshot, oldSlots map[uint16]byte, name string, prePkts []outboundPacket, postPkts []outboundPacket, exclude *worldSession) []outboundPacket {
	partyPayload, err := h.buildPartyInfoPayload(snap)
	if err != nil {
		return nil
	}
	capVal := snap.Capacity
	if capVal < byte(len(snap.Members)) {
		capVal = byte(len(snap.Members))
	}
	if capVal == 0 || capVal > partyMaxMembers {
		capVal = partyMaxMembers
	}

	moved := false
	unchangedPrefixLen := len(snap.Members)
	for i, m := range snap.Members {
		old, ok := oldSlots[m.ActorID]
		if !ok || old != byte(i) {
			moved = true
			if i < unchangedPrefixLen {
				unchangedPrefixLen = i
			}
		}
	}

	var callerOut []outboundPacket
	for _, sess := range snap.realSessions() {
		var pkts []outboundPacket
		pkts = append(pkts, prePkts...)
		if moved {
			sessSlot := snap.slotOf(sess.role.WireID)
			if sessSlot >= 0 && sessSlot < unchangedPrefixLen {
				if clearPayload, cerr := protocol.PartyInfoContext(snap.ID, snap.actorIDs()[:unchangedPrefixLen], capVal, snap.ChannelCtx); cerr == nil {
					pkts = append(pkts, outboundPacket{Name: "party_slot_clear", Kind: 0, ID: 9, Payload: clearPayload})
				}
				pkts = append(pkts, sess.memberUserInfoPacketsFor(snap.Members[unchangedPrefixLen:], sess.role.WireID)...)
			} else {
				if disbandPayload, derr := protocol.PartyDisbandInfoContext(snap.ID, snap.ChannelCtx); derr == nil {
					pkts = append(pkts, outboundPacket{Name: "party_slot_reset", Kind: 0, ID: 9, Payload: disbandPayload})
				}
				pkts = append(pkts, sess.memberUserInfoPackets(snap, sess.role.WireID)...)
			}
		}
		if p2pPkt, hasP2P, perr := sess.syncAndBuildP2PForSnapshot(snap); perr == nil && hasP2P {
			pkts = append(pkts, p2pPkt)
		}
		pkts = append(pkts, outboundPacket{Name: name, Kind: 0, ID: 9, Payload: partyPayload})
		pkts = append(pkts, postPkts...)
		if sess == exclude {
			callerOut = pkts
			continue
		}
		h.pushPackets(sess, pkts)
	}
	return callerOut
}

// syncAIPartyLevelPackets clamps any active AI teammate whose level differs
// from the player by more than 8 levels and returns NOTI 2 packets so the
// client's NOTI 27 check (0x14351ecda: maxLv - minLv <= 8) keeps the Hell
// Party button enabled.
func (w *worldSession) syncAIPartyLevelPackets() []outboundPacket {
	if w == nil || w.level == 0 {
		return nil
	}
	// Read party snapshot BEFORE locking st.mu to preserve hub.mu -> st.mu order.
	snap, hasSnap := w.partySnapshot()
	st := w.aiState()
	st.mu.Lock()
	if len(st.party) == 0 {
		st.mu.Unlock()
		return nil
	}
	mgr := w.ensureTownAILocked()
	var out []outboundPacket
	for _, aid := range st.party {
		ai, ok := mgr.Lookup(aid)
		if !ok {
			continue
		}
		diff := int(ai.Level) - int(w.level)
		if diff < -8 || diff > 8 || (w.level == 100 && ai.Level < 100) {
			ai.Level = w.level
			mgr.rebuildAILoadoutForLevel(ai)
			if payload, err := mgr.BasicPacket(ai, w.channelCtx); err == nil {
				out = append(out, outboundPacket{Name: "town_ai_level_synced", Kind: 0, ID: 2, Payload: payload})
			}
			if addPkt, err := mgr.AdditionPacket(ai, w.channelCtx); err == nil {
				out = append(out, addPkt)
			}
		}
	}
	st.mu.Unlock()
	if len(out) > 0 && hasSnap && w.hub != nil {
		for _, peer := range snap.realSessions() {
			if peer != w {
				w.hub.pushPackets(peer, out)
			}
		}
	}
	return out
}

func (w *worldSession) townPartyRestorePackets() ([]outboundPacket, error) {
	if w == nil {
		return nil, nil
	}
	if snap, ok := w.partySnapshot(); ok && len(snap.Members) > 0 {
		payload, err := w.hub.buildPartyInfoPayload(snap)
		if err != nil {
			return nil, err
		}
		var out []outboundPacket
		if p2pPkt, hasP2P, perr := w.syncAndBuildP2PForSnapshot(snap); perr != nil {
			return nil, perr
		} else if hasP2P {
			out = append(out, p2pPkt)
		}
		out = append(out, outboundPacket{Name: "party_info_restored", Kind: 0, ID: 9, Payload: payload})
		return out, nil
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.inParty && len(st.party) == 0 {
		return nil, nil
	}
	payload, err := protocol.PartyInfoContext(1, w.partyMembersLocked(), partyMaxMembers, w.channelCtx)
	if err != nil {
		return nil, err
	}
	var out []outboundPacket
	if p2pPkt, ok, perr := w.buildPartyP2PInfoLocked(); perr != nil {
		return nil, perr
	} else if ok {
		out = append(out, p2pPkt)
	}
	out = append(out, outboundPacket{Name: "party_info_restored", Kind: 0, ID: 9, Payload: payload})
	return out, nil
}

// dungeonEntryPartyRestorePackets guarantees every remote party member has a
// valid CUser + CCharacter ([CUser+0x698]) on the client before NOTI 28/29 by
// emitting idempotent NOTI 2 Mode 0 + Mode 1 frames prior to NOTI 11 + NOTI 9.
func (w *worldSession) dungeonEntryPartyRestorePackets() ([]outboundPacket, error) {
	if w == nil {
		return nil, nil
	}
	var infoPkts []outboundPacket
	if snap, ok := w.partySnapshot(); ok && len(snap.Members) > 0 {
		infoPkts = w.memberUserInfoPackets(snap, w.role.WireID)
	} else {
		st := w.aiState()
		st.mu.Lock()
		if len(st.party) > 0 {
			mgr := w.ensureTownAILocked()
			for _, aid := range st.party {
				if ai, ok := mgr.Lookup(aid); ok && ai != nil {
					if b, err := mgr.BasicPacket(ai, w.channelCtx); err == nil {
						infoPkts = append(infoPkts, outboundPacket{Name: "party_ai_basic", Kind: 0, ID: 2, Payload: b})
					}
					if a, err := mgr.AdditionPacket(ai, w.channelCtx); err == nil {
						infoPkts = append(infoPkts, a)
					}
				}
			}
		}
		st.mu.Unlock()
	}
	restorePkts, err := w.townPartyRestorePackets()
	if err != nil {
		return nil, err
	}
	if len(infoPkts) == 0 {
		return restorePkts, nil
	}
	return append(infoPkts, restorePkts...), nil
}

// promoteLegacyAIPartyLocked lifts legacy st.party / st.inParty state into the
// session's worldHub multiParty under h.mu.
func (h *worldHub) ensurePartyFromSessionLocked(w *worldSession) *multiParty {
	if w.party != nil {
		return w.party
	}
	p := h.ensurePartyLocked(w)
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.party) > 0 {
		mgr := w.ensureTownAILocked()
		for _, aid := range st.party {
			exists := false
			for _, m := range p.Members {
				if m.ActorID == aid {
					exists = true
					break
				}
			}
			if exists {
				continue
			}
			ai, _ := mgr.Lookup(aid)
			p.Members = append(p.Members, partyMember{
				ActorID: aid,
				IsAI:    true,
				AI:      ai,
			})
		}
		if st.leaderActor != 0 && !isTownAIActorID(st.leaderActor) {
			p.LeaderActor = w.role.WireID
		} else if st.leaderActor != 0 {
			for _, m := range p.Members {
				if m.ActorID == st.leaderActor {
					p.LeaderActor = st.leaderActor
					break
				}
			}
		}
	}
	return p
}

func (w *worldSession) sendPartySystemNotice(text string) {
	if w == nil || w.pushPacket == nil || w.role.WireID == 0 {
		return
	}
	if payload, err := protocol.EncodeChatNoti(protocol.ChatTypeParty, w.role.WireID, w.socialServerID(), text, "System"); err == nil {
		_ = w.pushPacket(0, protocol.NotiChat, payload)
	}
}

// handlePeerRequest handles CMD 10 (peer inspect / party invite / trade).
// Supports BOTH real online human players (via worldHub) and Town AI players (20001..29998).
func (w *worldSession) handlePeerRequest(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodePeerRequest(p)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{{Name: "peer_request_ack", Kind: 1, ID: 10, Payload: []byte{1}}}
	if w == nil || w.role.WireID == 0 || req.TargetActor == 0 || req.TargetActor == w.role.WireID {
		return out, nil
	}
	hub := w.worldHub()

	// Check real online player target first.
	if target := hub.LookupByActor(req.TargetActor); target != nil && target != w {
		switch req.Type {
		case protocol.PeerReqInspect:
			if addPkt, ok := target.realUserAdditionPacket(); ok {
				out = append(out, addPkt)
			}
			readyPayload, err := protocol.PeerRequestInspectReady(target.role.WireID, w.role.WireID)
			if err != nil {
				return nil, err
			}
			out = append(out, outboundPacket{Name: "peer_request_inspect_ready", Kind: 0, ID: protocol.NotiPeerRequest, Payload: readyPayload})
			return out, nil

		case protocol.PeerReqPartyInvite0, protocol.PeerReqPartyInvite2, protocol.PeerReqPartyJoin, protocol.PeerReqSquadInvite:
			if target.activeDungeon != nil || target.selectingDungeon || w.activeDungeon != nil ||
				w.isArenaSession() || target.isArenaSession() || w.channelCtx[1] != target.channelCtx[1] {
				return out, nil
			}
			hub.mu.Lock()
			if target.party != nil && target.party != w.party {
				hub.mu.Unlock()
				w.sendPartySystemNotice(fmt.Sprintf("%s is already in another party.", target.role.Name))
				return out, nil
			}
			party := hub.ensurePartyFromSessionLocked(w)
			capVal := party.Capacity
			if capVal == 0 || capVal > partyMaxMembers {
				capVal = partyMaxMembers
			}
			if len(party.Members) >= int(capVal) {
				hub.mu.Unlock()
				w.sendPartySystemNotice("Party is full.")
				return out, nil
			}
			alreadyIn := false
			for _, m := range party.Members {
				if m.ActorID == target.role.WireID {
					alreadyIn = true
					break
				}
			}
			if !alreadyIn {
				hub.pendingInvites[target.role.WireID] = pendingPartyInvite{
					InviterActor: w.role.WireID,
					PartyID:      party.ID,
					CreatedAt:    time.Now(),
				}
			}
			snap := snapshotPartyLocked(party)
			hub.mu.Unlock()
			if alreadyIn {
				return out, nil
			}
			invPkts := w.realUserInfoPackets()
			if invitePayload, ierr := protocol.PeerRequestPartyInvite(w.role.WireID, uint32(snap.ID), snap.MinLevel, 100, uint32(snap.DungeonID)); ierr == nil {
				invPkts = append(invPkts, outboundPacket{Name: "peer_party_invite_noti", Kind: 0, ID: protocol.NotiPeerRequest, Payload: invitePayload})
			}
			hub.pushPackets(target, invPkts)
			return out, nil

		default:
			return out, nil
		}
	}

	// Town AI player target.
	st := w.aiState()
	st.mu.Lock()
	mgr := w.ensureTownAILocked()
	ai, ok := mgr.Lookup(req.TargetActor)
	if !ok {
		st.mu.Unlock()
		return out, nil
	}
	switch req.Type {
	case protocol.PeerReqInspect:
		addPkt, err := mgr.AdditionPacket(ai, w.channelCtx)
		st.mu.Unlock()
		if err != nil {
			return nil, err
		}
		readyPayload, err := protocol.PeerRequestInspectReady(ai.ActorID, w.role.WireID)
		if err != nil {
			return nil, err
		}
		out = append(out, addPkt, outboundPacket{Name: "peer_request_inspect_ready", Kind: 0, ID: protocol.NotiPeerRequest, Payload: readyPayload})
		return out, nil

	case protocol.PeerReqTrade:
		chatPayload, err := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, ai.ActorID, w.socialServerID(), "Trade with AI is handled via Auction Hall.", ai.Name)
		st.mu.Unlock()
		if err == nil {
			out = append(out, outboundPacket{Name: "peer_trade_ai_whisper", Kind: 0, ID: protocol.NotiChat, Payload: chatPayload})
		}
		return out, nil

	case protocol.PeerReqPartyInvite0, protocol.PeerReqPartyInvite2, protocol.PeerReqPartyJoin, protocol.PeerReqSquadInvite:
		if w.isArenaSession() {
			st.mu.Unlock()
			return out, nil
		}
		if w.level > 0 {
			diff := int(ai.Level) - int(w.level)
			if diff < -8 || diff > 8 || (w.level == 100 && ai.Level < 100) {
				ai.Level = w.level
				mgr.rebuildAILoadoutForLevel(ai)
			}
		}
		addPkt, aerr := mgr.AdditionPacket(ai, w.channelCtx)
		basicPayload, berr := mgr.BasicPacket(ai, w.channelCtx)
		st.mu.Unlock()

		// Lock ordering: ALWAYS acquire hub.mu before st.mu.
		if w.hub != nil {
			w.hub.mu.Lock()
			party := w.hub.ensurePartyFromSessionLocked(w)
			for _, m := range party.Members {
				if m.ActorID == req.TargetActor {
					w.hub.mu.Unlock()
					return out, nil
				}
			}
			capVal := party.Capacity
			if capVal == 0 || capVal > partyMaxMembers {
				capVal = partyMaxMembers
			}
			if len(party.Members) >= int(capVal) {
				w.hub.mu.Unlock()
				return out, nil
			}
			party.Members = append(party.Members, partyMember{
				ActorID: req.TargetActor,
				IsAI:    true,
				AI:      ai,
			})
			snap := snapshotPartyLocked(party)
			w.hub.mu.Unlock()
			w.hub.mirrorPartyAIToSessions(snap)

			joinPayload, err := protocol.PartyJoinNotice(req.TargetActor)
			if err != nil {
				return nil, err
			}
			extra := []outboundPacket{{Name: "party_join_notice", Kind: 0, ID: 8, Payload: joinPayload}}
			if berr == nil {
				extra = append(extra, outboundPacket{Name: "party_ai_basic", Kind: 0, ID: 2, Payload: basicPayload})
			}
			if aerr == nil {
				extra = append(extra, addPkt)
			}
			callerPkts := w.hub.broadcastPartyState(snap, "party_info_updated", extra, w)
			out = append(out, callerPkts...)
			return out, nil
		}

		// Isolated session fallback (no hub attached, e.g., standalone unit tests).
		st.mu.Lock()
		defer st.mu.Unlock()
		for _, existing := range st.party {
			if existing == req.TargetActor {
				return out, nil
			}
		}
		if len(st.party)+1 >= partyMaxMembers {
			return out, nil
		}
		st.party = append(st.party, req.TargetActor)
		st.inParty = true
		w.soloPartyReady = true

		partyPayload, err := protocol.PartyInfoContext(1, w.partyMembersLocked(), partyMaxMembers, w.channelCtx)
		if err != nil {
			return nil, err
		}
		joinPayload, err := protocol.PartyJoinNotice(req.TargetActor)
		if err != nil {
			return nil, err
		}
		if p2pPkt, hasP2P, perr := w.buildPartyP2PInfoLocked(); perr != nil {
			return nil, perr
		} else if hasP2P {
			out = append(out, p2pPkt)
		}
		out = append(out,
			outboundPacket{Name: "party_info_updated", Kind: 0, ID: 9, Payload: partyPayload},
			outboundPacket{Name: "party_join_notice", Kind: 0, ID: 8, Payload: joinPayload},
		)
		if aerr == nil {
			out = append(out, addPkt)
		}
		return out, nil

	default:
		st.mu.Unlock()
		return out, nil
	}
}

// handlePeerResponse handles CMD 11 (peer accept/decline response).
func (w *worldSession) handlePeerResponse(p []byte) ([]outboundPacket, error) {
	resp, err := protocol.DecodePeerResponse(p)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{{Name: "peer_response_ack", Kind: 1, ID: 11, Payload: []byte{0, 0, 0}}}
	if w == nil || w.role.WireID == 0 || w.isArenaSession() {
		return out, nil
	}
	hub := w.worldHub()
	inv, ok := hub.TakePendingInvite(w.role.WireID, resp.TargetActor)
	if !ok {
		return out, nil
	}
	inviter := hub.LookupByActor(inv.InviterActor)
	if resp.Type == protocol.PeerReqPartyDecline || resp.Answer != 0 {
		if inviter != nil {
			inviter.sendPartySystemNotice(fmt.Sprintf("%s declined the party invite.", w.role.Name))
		}
		return out, nil
	}
	if w.activeDungeon != nil || w.selectingDungeon || inviter == nil || inviter.activeDungeon != nil ||
		w.isArenaSession() || inviter.isArenaSession() || w.channelCtx[1] != inviter.channelCtx[1] {
		return out, nil
	}

	hub.mu.Lock()
	if w.party != nil && w.party.ID != inv.PartyID {
		hub.mu.Unlock()
		return out, nil
	}
	party, exists := hub.parties[inv.PartyID]
	if !exists || party == nil {
		hub.mu.Unlock()
		return out, nil
	}
	capVal := party.Capacity
	if capVal == 0 || capVal > partyMaxMembers {
		capVal = partyMaxMembers
	}
	if len(party.Members) >= int(capVal) {
		hub.mu.Unlock()
		w.sendPartySystemNotice("Party is full.")
		return out, nil
	}
	already := false
	for _, m := range party.Members {
		if m.ActorID == w.role.WireID {
			already = true
			break
		}
	}
	if !already {
		party.Members = append(party.Members, partyMember{
			ActorID: w.role.WireID,
			IsAI:    false,
			Session: w,
		})
	}
	w.party = party
	snap := snapshotPartyLocked(party)
	hub.mu.Unlock()

	hub.mirrorPartyAIToSessions(snap)

	joinPayload, jerr := protocol.PartyJoinNotice(w.role.WireID)
	if jerr != nil {
		return nil, jerr
	}
	joinerInfos := w.realUserInfoPackets()
	otherInfos := w.memberUserInfoPackets(snap, w.role.WireID)

	partyPayload, perr := hub.buildPartyInfoPayload(snap)
	if perr != nil {
		return nil, perr
	}
	for _, sess := range snap.realSessions() {
		var pkts []outboundPacket
		if sess == w {
			pkts = append(pkts, otherInfos...)
		} else {
			pkts = append(pkts, joinerInfos...)
		}
		if p2pPkt, hasP2P, err := sess.syncAndBuildP2PForSnapshot(snap); err == nil && hasP2P {
			pkts = append(pkts, p2pPkt)
		}
		pkts = append(pkts,
			outboundPacket{Name: "party_info_updated", Kind: 0, ID: 9, Payload: partyPayload},
			outboundPacket{Name: "party_join_notice", Kind: 0, ID: 8, Payload: joinPayload},
		)
		if sess == w {
			out = append(out, pkts...)
		} else {
			hub.pushPackets(sess, pkts)
		}
	}
	return out, nil
}

// handlePartyCreate handles CMD 12 (create party / update party settings).
func (w *worldSession) handlePartyCreate(p []byte) ([]outboundPacket, error) {
	req := protocol.DecodePartyCreate(p)
	out := []outboundPacket{
		{Name: "party_create_ack", Kind: 1, ID: 12, Payload: []byte{1}},
	}
	if w == nil || w.role.WireID == 0 || w.isArenaSession() {
		return out, nil
	}
	if w.hub != nil {
		w.hub.mu.Lock()
		party := w.hub.ensurePartyFromSessionLocked(w)
		if party.LeaderActor == w.role.WireID || len(party.Members) == 1 {
			if req.Title != "" {
				party.Title = req.Title
			}
			capVal := req.Capacity
			if capVal < byte(len(party.Members)) {
				capVal = byte(len(party.Members))
			}
			if capVal == 0 || capVal > partyMaxMembers {
				capVal = partyMaxMembers
			}
			party.Capacity = capVal
			party.LootRule = req.LootRule
			party.MinLevel = req.MinLevel
			party.DungeonID = req.DungeonID
		}
		snap := snapshotPartyLocked(party)
		w.hub.mu.Unlock()
		w.hub.mirrorPartyAIToSessions(snap)
		out = append(out, w.hub.broadcastPartyState(snap, "party_info_created", nil, w)...)
		return out, nil
	}

	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.inParty = true
	w.soloPartyReady = true
	partyPayload, err := protocol.PartyInfoContext(1, w.partyMembersLocked(), req.Capacity, w.channelCtx)
	if err != nil {
		return nil, err
	}
	if p2pPkt, hasP2P, perr := w.buildPartyP2PInfoLocked(); perr != nil {
		return nil, perr
	} else if hasP2P {
		out = append(out, p2pPkt)
	}
	out = append(out, outboundPacket{Name: "party_info_created", Kind: 0, ID: 9, Payload: partyPayload})
	return out, nil
}

// RemovePartyMember removes targetActor from requester's shared party.
//   - reason == 0: voluntary leave (removed real player gets NOTI 9 updateType=3 WITHOUT NOTI 10).
//   - reason == 1: kicked (removed real player gets NOTI 10 + NOTI 9 updateType=3).
//
// Returns packets intended for requester (caller sends them in its ACK batch);
// packets for all other affected real players are pushed directly.
func (h *worldHub) RemovePartyMember(requester *worldSession, targetActor uint16, reason byte) []outboundPacket {
	if h == nil || requester == nil {
		return nil
	}
	h.mu.Lock()
	party := requester.party
	if party == nil {
		h.mu.Unlock()
		return nil
	}
	targetIdx := -1
	for i, m := range party.Members {
		if m.ActorID == targetActor {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		h.mu.Unlock()
		return nil
	}
	removed := party.Members[targetIdx]
	oldSlots := make(map[uint16]byte, len(party.Members))
	for i, m := range party.Members {
		oldSlots[m.ActorID] = byte(i)
	}
	partyID := party.ID
	partyCh := party.ChannelCtx
	party.Members = append(party.Members[:targetIdx], party.Members[targetIdx+1:]...)

	// Count remaining real human members.
	remainingHumans := 0
	firstHumanIdx := -1
	for i, m := range party.Members {
		if !m.IsAI && m.Session != nil {
			remainingHumans++
			if firstHumanIdx < 0 {
				firstHumanIdx = i
			}
		}
	}

	if !removed.IsAI && removed.Session != nil {
		removed.Session.party = nil
		removed.Session.soloPartyReady = false
	}

	var (
		disbandAll bool
		snap       partySnapshot
	)
	if remainingHumans == 0 || (reason == 0 && len(party.Members) == 1 && party.Members[0].IsAI) {
		disbandAll = true
		for _, m := range party.Members {
			if !m.IsAI && m.Session != nil {
				m.Session.party = nil
				m.Session.soloPartyReady = false
			}
		}
		snap = snapshotPartyLocked(party)
		delete(h.parties, partyID)
	} else {
		// Ensure leader is valid and prefers a real human member when one exists.
		leaderValid := false
		for _, m := range party.Members {
			if m.ActorID == party.LeaderActor && !m.IsAI {
				leaderValid = true
				break
			}
		}
		if !leaderValid && firstHumanIdx >= 0 {
			newLeader := party.Members[firstHumanIdx]
			party.Members = append(party.Members[:firstHumanIdx], party.Members[firstHumanIdx+1:]...)
			party.Members = append([]partyMember{newLeader}, party.Members...)
			party.LeaderActor = newLeader.ActorID
		}
		snap = snapshotPartyLocked(party)
	}
	h.mu.Unlock()

	// Clean up removed human session.
	var requesterOut []outboundPacket
	disbandPayload, derr := protocol.PartyDisbandInfoContext(partyID, partyCh)
	if !removed.IsAI && removed.Session != nil {
		globalPartyP2P().RemoveSession(removed.Session)
		st := removed.Session.aiState()
		st.mu.Lock()
		st.inParty = false
		st.party = nil
		st.leaderActor = 0
		st.allies = nil
		st.mu.Unlock()
		var rmPkts []outboundPacket
		if reason == 1 {
			rmPkts = append(rmPkts, outboundPacket{Name: "party_member_kicked", Kind: 0, ID: 10, Payload: protocol.PartyMemberEvent(byte(targetIdx), 1)})
		}
		if derr == nil {
			rmPkts = append(rmPkts, outboundPacket{Name: "party_disbanded", Kind: 0, ID: 9, Payload: disbandPayload})
		}
		if removed.Session == requester {
			requesterOut = rmPkts
		} else {
			h.pushPackets(removed.Session, rmPkts)
		}
	}

	if disbandAll {
		for _, m := range snap.Members {
			if !m.IsAI && m.Session != nil && m.Session != removed.Session {
				globalPartyP2P().RemoveSession(m.Session)
				st := m.Session.aiState()
				st.mu.Lock()
				st.inParty = false
				st.party = nil
				st.leaderActor = 0
				st.allies = nil
				st.mu.Unlock()
				var dPkts []outboundPacket
				if derr == nil {
					dPkts = append(dPkts, outboundPacket{Name: "party_disbanded", Kind: 0, ID: 9, Payload: disbandPayload})
				}
				if m.Session == requester {
					requesterOut = dPkts
				} else {
					h.pushPackets(m.Session, dPkts)
				}
			}
		}
		return requesterOut
	}

	h.mirrorPartyAIToSessions(snap)
	eventPkt := outboundPacket{Name: "party_member_event", Kind: 0, ID: 10, Payload: protocol.PartyMemberEvent(byte(targetIdx), reason)}
	if reason == 1 {
		eventPkt.Name = "party_member_kicked"
	}
	callerPkts := h.broadcastPartyReorder(snap, oldSlots, "party_info_updated", []outboundPacket{eventPkt}, nil, requester)
	if len(callerPkts) > 0 {
		requesterOut = append(requesterOut, callerPkts...)
	}
	return requesterOut
}

func (w *worldSession) removeAIPartyMemberLocked(idx int, slot byte, out []outboundPacket) ([]outboundPacket, error) {
	st := w.aiState()
	oldMembers := w.partyMembersLocked()
	oldSlots := make(map[uint16]byte, len(oldMembers))
	for i, aid := range oldMembers {
		oldSlots[aid] = byte(i)
	}
	removed := st.party[idx]
	st.party = append(st.party[:idx], st.party[idx+1:]...)
	if st.leaderActor == removed {
		st.leaderActor = 0
	}
	newMembers := w.partyMembersLocked()
	out = append(out, outboundPacket{Name: "party_member_kicked", Kind: 0, ID: 10, Payload: protocol.PartyMemberEvent(slot, 1)})

	moved := false
	unchangedPrefixLen := len(newMembers)
	for i, aid := range newMembers {
		old, ok := oldSlots[aid]
		if !ok || old != byte(i) {
			moved = true
			if i < unchangedPrefixLen {
				unchangedPrefixLen = i
			}
		}
	}
	if moved {
		playerSlot := -1
		for i, aid := range newMembers {
			if aid == w.role.WireID {
				playerSlot = i
				break
			}
		}
		var refreshMembers []uint16
		if playerSlot >= 0 && playerSlot < unchangedPrefixLen {
			if clearPayload, cerr := protocol.PartyInfoContext(1, newMembers[:unchangedPrefixLen], partyMaxMembers, w.channelCtx); cerr == nil {
				out = append(out, outboundPacket{Name: "party_slot_clear", Kind: 0, ID: 9, Payload: clearPayload})
			}
			refreshMembers = newMembers[unchangedPrefixLen:]
		} else {
			if disbandPayload, derr := protocol.PartyDisbandInfoContext(1, w.channelCtx); derr == nil {
				out = append(out, outboundPacket{Name: "party_slot_reset", Kind: 0, ID: 9, Payload: disbandPayload})
			}
			refreshMembers = newMembers
		}
		mgr := w.ensureTownAILocked()
		for _, aid := range refreshMembers {
			if aid == w.role.WireID {
				continue
			}
			if ai, ok := mgr.Lookup(aid); ok && ai != nil {
				if b, berr := mgr.BasicPacket(ai, w.channelCtx); berr == nil {
					out = append(out, outboundPacket{Name: "party_ai_basic", Kind: 0, ID: 2, Payload: b})
				}
				if a, aerr := mgr.AdditionPacket(ai, w.channelCtx); aerr == nil {
					out = append(out, a)
				}
			}
		}
	}

	partyPayload, err := protocol.PartyInfoContext(1, newMembers, partyMaxMembers, w.channelCtx)
	if err != nil {
		return nil, err
	}
	if p2pPkt, hasP2P, perr := w.buildPartyP2PInfoLocked(); perr != nil {
		return nil, perr
	} else if hasP2P {
		out = append(out, p2pPkt)
	}
	out = append(out, outboundPacket{Name: "party_info_updated", Kind: 0, ID: 9, Payload: partyPayload})
	return out, nil
}

// handlePartyLeaveOrKick handles CMD 13 (leave party or kick member).
func (w *worldSession) handlePartyLeaveOrKick(p []byte) ([]outboundPacket, error) {
	target, err := protocol.DecodePartyLeaveOrKick(p)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{{Name: "party_leave_ack", Kind: 1, ID: 13, Payload: []byte{1}}}
	if w == nil || w.role.WireID == 0 {
		return out, nil
	}
	if target != 0 && target != uint32(w.role.WireID) && w.activeDungeon != nil {
		w.sendPartySystemNotice("Cannot kick party members inside a dungeon.")
		return out, nil
	}
	if w.hub != nil {
		if snap, ok := w.hub.PartySnapshotOf(w); ok {
			if target == 0 || target == uint32(w.role.WireID) {
				out = append(out, w.hub.RemovePartyMember(w, w.role.WireID, 0)...)
				return out, nil
			}
			// Only leader can kick another member.
			if snap.LeaderActor != w.role.WireID {
				return out, nil
			}
			out = append(out, w.hub.RemovePartyMember(w, uint16(target), 1)...)
			return out, nil
		}
	}

	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if target == 0 || target == uint32(w.role.WireID) {
		st.inParty = false
		st.party = nil
		st.leaderActor = 0
		st.allies = nil
		w.soloPartyReady = false
		globalPartyP2P().RemoveSession(w)
		disbandPayload, err := protocol.PartyDisbandInfoContext(1, w.channelCtx)
		if err != nil {
			return nil, err
		}
		out = append(out, outboundPacket{Name: "party_disbanded", Kind: 0, ID: 9, Payload: disbandPayload})
		return out, nil
	}
	members := w.partyMembersLocked()
	var slot byte
	for i, aid := range members {
		if uint32(aid) == target {
			slot = byte(i)
			break
		}
	}
	for i, aid := range st.party {
		if uint32(aid) == target {
			return w.removeAIPartyMemberLocked(i, slot, out)
		}
	}
	return out, nil
}

// handlePartyKick handles CMD 14 (0x0e, 0x144b4071c): kick member by u8 party slot.
func (w *worldSession) handlePartyKick(p []byte) ([]outboundPacket, error) {
	slot, err := protocol.DecodePartySlotArg(p)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{{Name: "party_kick_ack", Kind: 1, ID: protocol.CmdPartyKick, Payload: []byte{1}}}
	if w == nil || w.role.WireID == 0 || w.isArenaSession() {
		return out, nil
	}
	if w.activeDungeon != nil {
		w.sendPartySystemNotice("Cannot kick party members inside a dungeon.")
		return out, nil
	}
	if w.hub != nil {
		if snap, ok := w.hub.PartySnapshotOf(w); ok {
			if snap.LeaderActor != w.role.WireID || int(slot) >= len(snap.Members) {
				return out, nil
			}
			target := snap.Members[slot].ActorID
			if target == w.role.WireID {
				return out, nil
			}
			out = append(out, w.hub.RemovePartyMember(w, target, 1)...)
			return out, nil
		}
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	members := w.partyMembersLocked()
	if int(slot) >= len(members) {
		return out, nil
	}
	target := members[slot]
	if target == w.role.WireID {
		return out, nil
	}
	for i, aid := range st.party {
		if aid == target {
			return w.removeAIPartyMemberLocked(i, slot, out)
		}
	}
	return out, nil
}

// handlePartyPromoteLeader handles CMD 121 (0x79, 0x144b4126f): promote member at u8 party slot.
func (w *worldSession) handlePartyPromoteLeader(p []byte) ([]outboundPacket, error) {
	slot, err := protocol.DecodePartySlotArg(p)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{{Name: "party_leader_ack", Kind: 1, ID: protocol.CmdPartyLeaderChange, Payload: []byte{1}}}
	if w == nil || w.role.WireID == 0 || w.isArenaSession() {
		return out, nil
	}
	if w.hub != nil {
		w.hub.mu.Lock()
		if w.party != nil {
			party := w.party
			if party.LeaderActor != w.role.WireID || int(slot) >= len(party.Members) {
				w.hub.mu.Unlock()
				return out, nil
			}
			target := party.Members[slot]
			// Do not promote AI members to leader in mixed real+human parties,
			// because AI cannot initiate CMD 15/16/45/72.
			if target.IsAI {
				w.hub.mu.Unlock()
				w.sendPartySystemNotice("AI teammates cannot be promoted to party leader.")
				return out, nil
			}
			oldSlots := make(map[uint16]byte, len(party.Members))
			for i, m := range party.Members {
				oldSlots[m.ActorID] = byte(i)
			}
			if target.ActorID != party.LeaderActor {
				party.Members = append(party.Members[:slot], party.Members[slot+1:]...)
				party.Members = append([]partyMember{target}, party.Members...)
				party.LeaderActor = target.ActorID
			}
			snap := snapshotPartyLocked(party)
			w.hub.mu.Unlock()
			w.hub.mirrorPartyAIToSessions(snap)
			out = append(out, w.hub.broadcastPartyReorder(snap, oldSlots, "party_leader_updated", nil, nil, w)...)
			return out, nil
		}
		w.hub.mu.Unlock()
	}

	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	members := w.partyMembersLocked()
	if int(slot) >= len(members) {
		return out, nil
	}
	oldLeader := members[0]
	target := members[slot]
	if target == w.role.WireID {
		st.leaderActor = 0
	} else {
		st.leaderActor = target
	}
	newMembers := w.partyMembersLocked()
	if target != oldLeader {
		if disbandPayload, derr := protocol.PartyDisbandInfoContext(1, w.channelCtx); derr == nil {
			out = append(out, outboundPacket{Name: "party_slot_reset", Kind: 0, ID: 9, Payload: disbandPayload})
		}
		mgr := w.ensureTownAILocked()
		for _, aid := range st.party {
			if ai, ok := mgr.Lookup(aid); ok && ai != nil {
				if b, berr := mgr.BasicPacket(ai, w.channelCtx); berr == nil {
					out = append(out, outboundPacket{Name: "party_ai_basic", Kind: 0, ID: 2, Payload: b})
				}
				if a, aerr := mgr.AdditionPacket(ai, w.channelCtx); aerr == nil {
					out = append(out, a)
				}
			}
		}
	}
	partyPayload, err := protocol.PartyInfoContext(1, newMembers, partyMaxMembers, w.channelCtx)
	if err != nil {
		return nil, err
	}
	if p2pPkt, hasP2P, perr := w.buildPartyP2PInfoLocked(); perr != nil {
		return nil, perr
	} else if hasP2P {
		out = append(out, p2pPkt)
	}
	out = append(out, outboundPacket{Name: "party_leader_updated", Kind: 0, ID: 9, Payload: partyPayload})
	if target != w.role.WireID && st.townAI != nil {
		if ai, ok := st.townAI.Lookup(target); ok && ai != nil {
			if msg, err := protocol.EncodeChatNoti(protocol.ChatTypeParty, ai.ActorID, w.socialServerID(), "Got lead! Ready whenever you are.", ai.Name); err == nil {
				out = append(out, outboundPacket{Name: "party_leader_chat", Kind: 0, ID: protocol.NotiChat, Payload: msg})
			}
		}
	}
	return out, nil
}

// handlePartyP2PRefresh handles CMD 166 (0xa6): re-emits NOTI 11 with live P2P addresses and quality 100.
func (w *worldSession) handlePartyP2PRefresh(_ []byte) ([]outboundPacket, error) {
	if w == nil || w.role.WireID == 0 {
		return nil, nil
	}
	if snap, ok := w.partySnapshot(); ok {
		p2pPkt, has, err := w.syncAndBuildP2PForSnapshot(snap)
		if err != nil || !has {
			return nil, err
		}
		return []outboundPacket{p2pPkt}, nil
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	p2pPkt, ok, err := w.buildPartyP2PInfoLocked()
	if err != nil || !ok {
		return nil, err
	}
	return []outboundPacket{p2pPkt}, nil
}
