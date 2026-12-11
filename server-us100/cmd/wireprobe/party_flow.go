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

func (w *worldSession) partyMembersLocked() []uint16 {
	st := w.aiState()
	members := make([]uint16, 0, 1+len(st.party))
	members = append(members, w.role.WireID)
	members = append(members, st.party...)
	return members
}

func (w *worldSession) townPartyRestorePacket() (outboundPacket, bool, error) {
	if w == nil {
		return outboundPacket{}, false, nil
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.party) == 0 {
		return outboundPacket{}, false, nil
	}
	payload, err := protocol.PartyInfoContext(1, w.partyMembersLocked(), partyMaxMembers, w.channelCtx)
	if err != nil {
		return outboundPacket{}, false, err
	}
	return outboundPacket{Name: "party_info_restored", Kind: 0, ID: 9, Payload: payload}, true, nil
}

// handlePeerRequest handles CMD 10 (party / peer request).
// When targeting a Town AI player, the AI immediately accepts and joins the party (up to 4 members).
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
	if _, ok := mgr.Lookup(req.TargetActor); !ok {
		return out, nil
	}
	for _, existing := range st.party {
		if existing == req.TargetActor {
			return out, nil
		}
	}
	if len(st.party)+1 >= partyMaxMembers {
		return out, nil
	}
	st.party = append(st.party, req.TargetActor)
	w.soloPartyReady = true

	partyPayload, err := protocol.PartyInfoContext(1, w.partyMembersLocked(), partyMaxMembers, w.channelCtx)
	if err != nil {
		return nil, err
	}
	joinPayload, err := protocol.PartyJoinNotice(req.TargetActor)
	if err != nil {
		return nil, err
	}
	out = append(out,
		outboundPacket{Name: "party_info_updated", Kind: 0, ID: 9, Payload: partyPayload},
		outboundPacket{Name: "party_join_notice", Kind: 0, ID: 8, Payload: joinPayload},
	)
	return out, nil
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
	w.soloPartyReady = true
	partyPayload, err := protocol.PartyInfoContext(1, w.partyMembersLocked(), partyMaxMembers, w.channelCtx)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{
		{Name: "party_create_ack", Kind: 1, ID: 12, Payload: []byte{1}},
		{Name: "party_info_created", Kind: 0, ID: 9, Payload: partyPayload},
	}, nil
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
		st.party = nil
		st.allies = nil
		w.soloPartyReady = false
		out = append(out, outboundPacket{Name: "party_member_left", Kind: 0, ID: 10, Payload: protocol.PartyMemberEvent(0, 0)})
		return out, nil
	}
	for i, aid := range st.party {
		if uint32(aid) == target {
			slot := byte(i + 1)
			st.party = append(st.party[:i], st.party[i+1:]...)
			out = append(out, outboundPacket{Name: "party_member_kicked", Kind: 0, ID: 10, Payload: protocol.PartyMemberEvent(slot, 1)})
			partyPayload, err := protocol.PartyInfoContext(1, w.partyMembersLocked(), partyMaxMembers, w.channelCtx)
			if err != nil {
				return nil, err
			}
			out = append(out, outboundPacket{Name: "party_info_updated", Kind: 0, ID: 9, Payload: partyPayload})
			return out, nil
		}
	}
	return out, nil
}

// appendAIAlliesForRoom appends friendly CAICharacter entities (Rank 5, Team 0, CanPass true)
// for every AI party member in the current dungeon room and records their entity->actor map.
func (w *worldSession) appendAIAlliesForRoom(monsters []protocol.DungeonMonster) []protocol.DungeonMonster {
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

	nextEntity := uint16(40001)
	for _, aid := range st.party {
		for used[nextEntity] || nextEntity == 0 || nextEntity == 65535 {
			nextEntity++
		}
		used[nextEntity] = true
		var level byte = 50
		var tmpl uint32 = 418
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
		st.allies[nextEntity] = aid
		out = append(out, protocol.DungeonMonster{
			Entity:    nextEntity,
			Level:     level,
			Template:  tmpl,
			Rank:      5, // CAICharacter normal APC
			Team:      0, // Friendly player team
			NonCombat: true,
			CanPass:   true, // Keep room doors open while AI allies live
		})
	}
	return out
}
