package main

import (
	"dfolan/internal/game/protocol"
)

const partyMaxMembers = 4

func (w *worldSession) hasAIParty() bool {
	if w == nil {
		return false
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.party) > 0
}

func (w *worldSession) hasTownParty() bool {
	if w == nil {
		return false
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.inParty || len(st.party) > 0
}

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
	if st.leaderActor != 0 && st.leaderActor != w.role.WireID && w.partyContainsLocked(st.leaderActor) {
		members = append(members, st.leaderActor)
		members = append(members, w.role.WireID)
		for _, id := range st.party {
			if id != st.leaderActor {
				members = append(members, id)
			}
		}
		return members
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

func (w *worldSession) syncP2PPeersLocked(p2p *partyP2PResponder, members []uint16) {
	if w == nil || p2p == nil {
		return
	}
	if len(members) <= 1 || w.role.WireID == 0 {
		p2p.RemoveSession(w)
		return
	}
	aiPeers := make([]p2pRegisteredPeer, 0, len(members)-1)
	for i, aid := range members {
		if aid == w.role.WireID {
			continue
		}
		aiPeers = append(aiPeers, p2pRegisteredPeer{
			Slot:      byte(i),
			ActorID:   aid,
			CipherKey: peerP2PCipherKey(aid),
		})
	}
	p2p.SetSessionPeers(w, w.role.WireID, w.effectivePlayerP2PCipherKey(), aiPeers)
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
	loopback := [4]byte{127, 0, 0, 1}
	peers := make([]protocol.PartyP2PPeer, 0, len(members))
	for _, aid := range members {
		key := peerP2PCipherKey(aid)
		if aid == w.role.WireID {
			key = playerKey
		}
		peers = append(peers, protocol.PartyP2PPeer{
			ActorID:    aid,
			ExternalIP: loopback,
			InternalIP: loopback,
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

// syncAIPartyLevelPackets clamps any active AI teammate whose level differs
// from the player by more than 8 levels and returns NOTI 2 packets so the
// client's NOTI 27 check (0x14351ecda: maxLv - minLv <= 8) keeps the Hell
// Party button enabled.
func (w *worldSession) syncAIPartyLevelPackets() []outboundPacket {
	if w == nil || w.level == 0 {
		return nil
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.party) == 0 {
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
		if diff < -8 || diff > 8 {
			ai.Level = w.level
			if payload, err := mgr.BasicPacket(ai, w.channelCtx); err == nil {
				out = append(out, outboundPacket{Name: "town_ai_level_synced", Kind: 0, ID: 2, Payload: payload})
			}
		}
	}
	return out
}

func (w *worldSession) townPartyRestorePackets() ([]outboundPacket, error) {
	if w == nil {
		return nil, nil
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

// handlePeerRequest handles CMD 10 (peer inspect / party invite / trade).
//   - req.Type == 0x0f: left/right-click Inspect Character Info -> sends NOTI 2 Mode 1 + NOTI 7 without modifying party state.
//   - req.Type in {0x00, 0x02, 0x11, 0x12}: Party invite/join -> AI immediately accepts (up to 4 members) and emits NOTI 9 + NOTI 8 + NOTI 11.
//   - req.Type == 0x01: Trade request -> sends ACK 10 + polite AI whisper via NOTI 12.
func (w *worldSession) handlePeerRequest(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodePeerRequest(p)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{{Name: "peer_request_ack", Kind: 1, ID: 10, Payload: []byte{1}}}
	if w == nil || w.role.WireID == 0 || req.TargetActor == 0 || req.TargetActor == w.role.WireID {
		return out, nil
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	mgr := w.ensureTownAILocked()
	ai, ok := mgr.Lookup(req.TargetActor)
	if !ok {
		return out, nil
	}
	switch req.Type {
	case protocol.PeerReqInspect:
		addPkt, err := mgr.AdditionPacket(ai, w.channelCtx)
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
		if err == nil {
			out = append(out, outboundPacket{Name: "peer_trade_ai_whisper", Kind: 0, ID: protocol.NotiChat, Payload: chatPayload})
		}
		return out, nil

	case protocol.PeerReqPartyInvite0, protocol.PeerReqPartyInvite2, protocol.PeerReqPartyJoin, protocol.PeerReqSquadInvite:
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
		return out, nil

	default:
		return out, nil
	}
}

// handlePeerResponse handles CMD 11 (peer accept/decline response).
func (w *worldSession) handlePeerResponse(p []byte) ([]outboundPacket, error) {
	if _, err := protocol.DecodePeerResponse(p); err != nil {
		return nil, err
	}
	return []outboundPacket{{Name: "peer_response_ack", Kind: 1, ID: 11, Payload: []byte{0, 0, 0}}}, nil
}

// handlePartyCreate handles CMD 12 (create party / update party settings).
func (w *worldSession) handlePartyCreate(_ []byte) ([]outboundPacket, error) {
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.inParty = true
	w.soloPartyReady = true
	partyPayload, err := protocol.PartyInfoContext(1, w.partyMembersLocked(), partyMaxMembers, w.channelCtx)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{
		{Name: "party_create_ack", Kind: 1, ID: 12, Payload: []byte{1}},
	}
	if p2pPkt, hasP2P, perr := w.buildPartyP2PInfoLocked(); perr != nil {
		return nil, perr
	} else if hasP2P {
		out = append(out, p2pPkt)
	}
	out = append(out, outboundPacket{Name: "party_info_created", Kind: 0, ID: 9, Payload: partyPayload})
	return out, nil
}

func (w *worldSession) removeAIPartyMemberLocked(idx int, slot byte, out []outboundPacket) ([]outboundPacket, error) {
	st := w.aiState()
	removed := st.party[idx]
	st.party = append(st.party[:idx], st.party[idx+1:]...)
	if st.leaderActor == removed {
		st.leaderActor = 0
	}
	out = append(out, outboundPacket{Name: "party_member_kicked", Kind: 0, ID: 10, Payload: protocol.PartyMemberEvent(slot, 1)})
	partyPayload, err := protocol.PartyInfoContext(1, w.partyMembersLocked(), partyMaxMembers, w.channelCtx)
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
	if w == nil || w.role.WireID == 0 {
		return out, nil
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
	if w == nil || w.role.WireID == 0 {
		return out, nil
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
		st.leaderActor = 0
	} else {
		st.leaderActor = target
	}
	partyPayload, err := protocol.PartyInfoContext(1, w.partyMembersLocked(), partyMaxMembers, w.channelCtx)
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
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	p2pPkt, ok, err := w.buildPartyP2PInfoLocked()
	if err != nil || !ok {
		return nil, err
	}
	return []outboundPacket{p2pPkt}, nil
}

// appendAIAlliesForRoom appends friendly CAICharacter entities (Rank 5, Team 0, CanPass true)
// for every AI party member in the current dungeon room and records their entity->actor map.
func (w *worldSession) appendAIAlliesForRoom(monsters []protocol.DungeonMonster) []protocol.DungeonMonster {
	return w.appendAIAlliesForRoomWithContext(monsters, 1, 0)
}

func (w *worldSession) appendAIAlliesForRoomWithContext(monsters []protocol.DungeonMonster, entryDir int, basisLevel uint32) []protocol.DungeonMonster {
	if w == nil {
		return monsters
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.allies = nil
	if len(st.party) == 0 {
		return monsters
	}
	used := make(map[uint16]bool, len(monsters)+1)
	if w.role.WireID != 0 {
		used[w.role.WireID] = true
	}
	for _, m := range monsters {
		used[m.Entity] = true
	}
	out := make([]protocol.DungeonMonster, len(monsters), len(monsters)+len(st.party))
	copy(out, monsters)
	st.allies = make(map[uint16]uint16, len(st.party))

	// Fan out AI allies across safe entry-side SourceIndex slots matching the
	// entry direction instead of stacking all party APCs onto bosses or X<0 dummies.
	type slotAnchor struct {
		source uint32
		spawnX int32
		isBoss bool
	}
	seenSource := make(map[uint32]bool, len(monsters))
	var normalSafe, allSafe, allAnchors []slotAnchor
	for _, m := range monsters {
		if m.SpecialPassiveObject || seenSource[m.SourceIndex] {
			continue
		}
		seenSource[m.SourceIndex] = true
		a := slotAnchor{
			source: m.SourceIndex,
			spawnX: m.SpawnX,
			isBoss: protocol.IsBossRank(m.Rank),
		}
		allAnchors = append(allAnchors, a)
		if a.spawnX >= 0 {
			allSafe = append(allSafe, a)
			if !a.isBoss {
				normalSafe = append(normalSafe, a)
			}
		}
	}
	anchors := normalSafe
	if len(anchors) == 0 {
		anchors = allSafe
	}
	if len(anchors) == 0 {
		anchors = allAnchors
	}
	if len(anchors) > 1 {
		midX := int32(0)
		if entryDir == 0 {
			minX, maxX := anchors[0].spawnX, anchors[0].spawnX
			for _, a := range anchors[1:] {
				if a.spawnX < minX {
					minX = a.spawnX
				}
				if a.spawnX > maxX {
					maxX = a.spawnX
				}
			}
			midX = (minX + maxX) / 2
		}
		absDiff := func(a, b int32) int32 {
			if a >= b {
				return a - b
			}
			return b - a
		}
		for i := 0; i < len(anchors); i++ {
			for j := i + 1; j < len(anchors); j++ {
				swap := false
				switch {
				case entryDir > 0:
					swap = anchors[j].spawnX < anchors[i].spawnX
				case entryDir < 0:
					swap = anchors[j].spawnX > anchors[i].spawnX
				default:
					di := absDiff(anchors[i].spawnX, midX)
					dj := absDiff(anchors[j].spawnX, midX)
					swap = dj < di || (dj == di && anchors[j].spawnX < anchors[i].spawnX)
				}
				if !swap && anchors[j].spawnX == anchors[i].spawnX && anchors[j].source < anchors[i].source {
					swap = true
				}
				if swap {
					anchors[i], anchors[j] = anchors[j], anchors[i]
				}
			}
		}
	}

	var pickedX []int32
	usedAnchorIdx := make(map[int]bool, len(st.party))
	nextEntity := uint16(40001)
	for idx, aid := range st.party {
		for used[nextEntity] || nextEntity == 0 || nextEntity == 65535 {
			nextEntity++
		}
		used[nextEntity] = true
		var level byte = 50
		var tmpl uint32 = 1209
		if st.townAI != nil {
			if ai, ok := st.townAI.Lookup(aid); ok {
				if ai.Level > 0 {
					level = ai.Level
				}
				if ai.AICTemplate > 0 {
					tmpl = ai.AICTemplate
				}
			}
		}
		if basisLevel > 0 && uint32(level)+5 < basisLevel {
			capped := basisLevel
			if capped > 100 {
				capped = 100
			}
			level = byte(capped)
		}
		srcIdx := uint32(idx)
		if len(anchors) > 0 {
			chosenIdx := -1
			for aIdx, a := range anchors {
				if usedAnchorIdx[aIdx] {
					continue
				}
				farEnough := true
				for _, px := range pickedX {
					diff := a.spawnX - px
					if diff < 0 {
						diff = -diff
					}
					if diff < 50 {
						farEnough = false
						break
					}
				}
				if farEnough {
					chosenIdx = aIdx
					break
				}
			}
			if chosenIdx < 0 {
				for aIdx := range anchors {
					if !usedAnchorIdx[aIdx] {
						chosenIdx = aIdx
						break
					}
				}
			}
			if chosenIdx < 0 {
				chosenIdx = idx % len(anchors)
			}
			usedAnchorIdx[chosenIdx] = true
			srcIdx = anchors[chosenIdx].source
			pickedX = append(pickedX, anchors[chosenIdx].spawnX)
		}
		st.allies[nextEntity] = aid
		out = append(out, protocol.DungeonMonster{
			Entity:      nextEntity,
			SourceIndex: srcIdx,
			Level:       level,
			Template:    tmpl,
			Rank:        5, // CAICharacter normal APC
			Team:        0, // Friendly player team
			NonCombat:   true,
			CanPass:     true, // Keep room doors open while AI allies live
		})
	}
	return out
}
