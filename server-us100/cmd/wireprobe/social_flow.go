package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
)

func (w *worldSession) socialServerID() byte {
	if w != nil && w.channelCtx[0] != 0 && w.channelCtx[0] < 0x66 {
		return w.channelCtx[0]
	}
	return 1
}

func (w *worldSession) socialChannelID() uint16 {
	if w != nil && w.channelCtx[1] != 0 {
		return uint16(w.channelCtx[1])
	}
	return 1
}

func (w *worldSession) lookupTownAI(actorID uint16) (*townAIPlayer, bool) {
	if w == nil || actorID == 0 || actorID == 0xffff {
		return nil, false
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.townAI.Lookup(actorID)
}

func (w *worldSession) lookupTownAIByName(name string) (*townAIPlayer, bool) {
	if w == nil {
		return nil, false
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.townAI.LookupByName(name)
}

func aiReplyText(ai *townAIPlayer, incoming string) string {
	lower := strings.ToLower(strings.TrimSpace(incoming))
	switch {
	case strings.Contains(lower, "hi") || strings.Contains(lower, "hello") || strings.Contains(lower, "hey"):
		return fmt.Sprintf("Hey! Lv.%d ready to run dungeons anytime.", ai.Level)
	case strings.Contains(lower, "party") || strings.Contains(lower, "team") || strings.Contains(lower, "go"):
		return "Sure, invite me whenever you want to run!"
	default:
		return fmt.Sprintf("Roger that! (%s Lv.%d)", ai.Name, ai.Level)
	}
}

// handleChat handles CMD 17 (0x11): echoes general/party/whisper/1vs1 chat via NOTI 12
// and generates pure-ASCII AI replies when messaging Town AI players or party AI allies.
func (w *worldSession) handleChat(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeChatRequest(p)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{{Name: "chat_ack", Kind: 1, ID: protocol.CmdChat, Payload: []byte{1}}}
	if w == nil || w.role.WireID == 0 {
		return out, nil
	}
	srvID := req.ServerID
	if srvID == 0 || srvID >= 0x66 {
		srvID = w.socialServerID()
	}
	chatType := req.Type
	if chatType >= 0x51 {
		chatType = protocol.ChatTypeGeneral
	}
	if echo, err := protocol.EncodeChatNoti(chatType, w.role.WireID, srvID, req.Message, w.role.Name); err == nil {
		echoPkt := outboundPacket{Name: "chat_echo_noti", Kind: 0, ID: protocol.NotiChat, Payload: echo}
		out = append(out, echoPkt)

		// Cross-session chat delivery for real online players.
		if w.hub != nil {
			switch chatType {
			case protocol.ChatTypeGeneral:
				for _, peer := range w.hub.AreaPeers(w) {
					w.hub.pushPackets(peer, []outboundPacket{{Name: "chat_peer_general", Kind: 0, ID: protocol.NotiChat, Payload: echo}})
				}
			case protocol.ChatTypeWhisper:
				var target *worldSession
				if req.TargetActor != 0 && req.TargetActor != w.role.WireID {
					target = w.hub.LookupByActor(req.TargetActor)
				}
				if target == nil && req.TargetName != "" {
					target = w.hub.LookupByName(req.TargetName)
				}
				if target != nil && target != w {
					w.hub.pushPackets(target, []outboundPacket{{Name: "chat_peer_whisper", Kind: 0, ID: protocol.NotiChat, Payload: echo}})
					return out, nil
				}
			case protocol.ChatTypeParty:
				if snap, ok := w.hub.PartySnapshotOf(w); ok {
					for _, peer := range snap.realSessions() {
						if peer != w {
							w.hub.pushPackets(peer, []outboundPacket{{Name: "chat_peer_party", Kind: 0, ID: protocol.NotiChat, Payload: echo}})
						}
					}
				}
			}
		}
	}

	var targetAI *townAIPlayer
	if req.TargetActor != 0 && req.TargetActor != w.role.WireID {
		targetAI, _ = w.lookupTownAI(req.TargetActor)
	}
	if targetAI == nil && req.TargetName != "" {
		targetAI, _ = w.lookupTownAIByName(req.TargetName)
	}
	if targetAI != nil {
		replyType := chatType
		if replyType == protocol.ChatTypeGeneral {
			replyType = protocol.ChatTypeWhisper
		}
		if reply, err := protocol.EncodeChatNoti(replyType, targetAI.ActorID, srvID, aiReplyText(targetAI, req.Message), targetAI.Name); err == nil {
			out = append(out, outboundPacket{Name: "chat_ai_reply", Kind: 0, ID: protocol.NotiChat, Payload: reply})
		}
		return out, nil
	}

	if chatType == protocol.ChatTypeParty {
		st := w.aiState()
		st.mu.Lock()
		var partyAI *townAIPlayer
		if st.townAI != nil && len(st.party) > 0 {
			partyAI, _ = st.townAI.Lookup(st.party[0])
		}
		st.mu.Unlock()
		if partyAI != nil {
			if reply, err := protocol.EncodeChatNoti(protocol.ChatTypeParty, partyAI.ActorID, srvID, aiReplyText(partyAI, req.Message), partyAI.Name); err == nil {
				replyPkt := outboundPacket{Name: "chat_ai_party_reply", Kind: 0, ID: protocol.NotiChat, Payload: reply}
				out = append(out, replyPkt)
				if w.hub != nil {
					if snap, ok := w.hub.PartySnapshotOf(w); ok {
						for _, peer := range snap.realSessions() {
							if peer != w {
								w.hub.pushPackets(peer, []outboundPacket{replyPkt})
							}
						}
					}
				}
			}
		}
	}
	if chatType == protocol.ChatTypeGuild {
		out = append(out, w.onGuildChatMessage(srvID, req.Message)...)
	}
	return out, nil
}

// handleFriendAdd handles CMD 290 (0x122): adds AI (or target name) to character friends
// and pushes NOTI 273 subType=1 so the friend appears online in Community (L).
func (w *worldSession) handleFriendAdd(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeFriendAddRequest(p)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{{Name: "friend_add_ack", Kind: 1, ID: protocol.CmdFriendAdd, Payload: []byte{1}}}
	if w == nil || w.role.ID == 0 {
		return out, nil
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.friends == nil {
		st.friends = make(map[uint16]string)
	}
	var ai *townAIPlayer
	if st.townAI != nil {
		if req.TargetActor != 0 {
			ai, _ = st.townAI.Lookup(req.TargetActor)
		}
		if ai == nil && req.CharName != "" {
			ai, _ = st.townAI.LookupByName(req.CharName)
		}
	}
	srv := req.ServerID
	if srv == 0 || srv >= 0x66 {
		srv = w.socialServerID()
	}
	row := protocol.FriendRow{
		ServerID:  srv,
		ChannelID: w.socialChannelID(),
		CharName:  protocol.SanitizeWireASCII(req.CharName, 32),
		Level:     1,
		Online:    1,
	}
	if ai != nil {
		st.friends[ai.ActorID] = ai.Name
		row.CharName = ai.Name
		row.Level = ai.Level
		row.Job = uint32(ai.Profession)
		row.GrowType = ai.Advancement
	} else if req.TargetActor != 0 && row.CharName != "" {
		st.friends[req.TargetActor] = row.CharName
	}
	if row.CharName != "" {
		if noti, err := protocol.EncodeFriendAddNoti([]protocol.FriendRow{row}); err == nil {
			out = append(out, outboundPacket{Name: "friend_add_noti", Kind: 0, ID: protocol.NotiFriendList, Payload: noti})
		}
	}
	return out, nil
}

// handleClubFriendAdd handles CMD 1667 (0x683): records Explorer Club friendship
// and returns ACK 1667 (exact 0x1426ae340 layout) + friendly AI whisper.
func (w *worldSession) handleClubFriendAdd(p []byte) ([]outboundPacket, error) {
	targetActor, err := protocol.DecodeClubFriendAddRequest(p)
	if err != nil {
		return nil, err
	}
	srv := w.socialServerID()
	ackPayload := protocol.EncodeClubFriendAddAck(uint16(srv), "", "", "", 1, 0, 0, 0)
	if w == nil || w.role.ID == 0 {
		return []outboundPacket{{Name: "club_friend_add_ack", Kind: 1, ID: protocol.CmdClubFriendAdd, Payload: ackPayload}}, nil
	}
	var out []outboundPacket
	if target := w.worldHub().LookupByActor(targetActor); target != nil && target != w {
		clubName := w.accountClubName(target.account, target.role.Name)
		var cs character.State
		_ = json.Unmarshal(target.role.State, &cs)
		ackPayload = protocol.EncodeClubFriendAddAck(uint16(srv), target.role.Name, clubName, "", uint32(max(target.level, 1)), target.role.Profession, uint32(cs.Advancement), 1)
		st := w.aiState()
		st.mu.Lock()
		if st.clubFriends == nil {
			st.clubFriends = make(map[uint16]string)
		}
		st.clubFriends[targetActor] = target.role.Name
		st.mu.Unlock()
		return []outboundPacket{{Name: "club_friend_add_ack", Kind: 1, ID: protocol.CmdClubFriendAdd, Payload: ackPayload}}, nil
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.clubFriends == nil {
		st.clubFriends = make(map[uint16]string)
	}
	if st.townAI != nil {
		if ai, ok := st.townAI.Lookup(targetActor); ok && ai != nil {
			st.clubFriends[ai.ActorID] = ai.Name
			ackPayload = protocol.EncodeClubFriendAddAck(uint16(srv), ai.Name, protocol.SanitizeWireASCII(ai.Name+"Club", 16), "", uint32(ai.Level), ai.Profession, uint32(ai.Advancement), 1)
			if msg, err := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, ai.ActorID, srv, "Added you as Explorer Club friend!", ai.Name); err == nil {
				out = append(out, outboundPacket{Name: "club_friend_ai_whisper", Kind: 0, ID: protocol.NotiChat, Payload: msg})
			}
		}
	}
	return append([]outboundPacket{{Name: "club_friend_add_ack", Kind: 1, ID: protocol.CmdClubFriendAdd, Payload: ackPayload}}, out...), nil
}

// handleBlacklistAdd handles CMD 118 (0x76): adds target to Community (L) blacklist
// using exact ACK 118 wire format (0x1434b8da0).
func (w *worldSession) handleBlacklistAdd(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeBlacklistAddRequest(p)
	if err != nil {
		return nil, err
	}
	if w == nil || w.role.ID == 0 {
		return []outboundPacket{{Name: "blacklist_add_ack", Kind: 1, ID: protocol.CmdBlacklistAdd, Payload: []byte{0}}}, nil
	}
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.blacklist == nil {
		st.blacklist = make(map[string]byte)
	}
	name := protocol.SanitizeWireASCII(req.CharName, 32)
	var job, level byte = 0, 1
	srv := req.ServerID
	if srv == 0 || srv >= 0x66 {
		srv = w.socialServerID()
	}
	if st.townAI != nil {
		if ai, ok := st.townAI.LookupByName(req.CharName); ok && ai != nil {
			name = ai.Name
			job = ai.Profession
			level = ai.Level
		}
	}
	st.blacklist[name] = srv
	clubName := protocol.SanitizeWireASCII(name+"Club", 16)
	if target := w.worldHub().LookupByName(req.CharName); target != nil {
		clubName = w.accountClubName(target.account, target.role.Name)
	}
	memo := protocol.SanitizeWireASCII(req.Memo, 200)
	ack := protocol.EncodeBlacklistAddAck(name, job, level, srv, clubName, memo)
	return []outboundPacket{{Name: "blacklist_add_ack", Kind: 1, ID: protocol.CmdBlacklistAdd, Payload: ack}}, nil
}

// handleSocialOp handles CMD 62 (0x3e) social remove/blacklist sync queries cleanly.
func (w *worldSession) handleSocialOp(_ []byte) ([]outboundPacket, error) {
	return []outboundPacket{{Name: "social_op_ack", Kind: 1, ID: protocol.CmdSocialOp, Payload: []byte{1, 0}}}, nil
}

// handlePvPRecord handles CMD 151 (0x97): acknowledges query and pushes an AI arena summary whisper.
func (w *worldSession) handlePvPRecord(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodePvPRecordRequest(p)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{{Name: "pvp_record_ack", Kind: 1, ID: protocol.CmdPvPRecord, Payload: []byte{1}}}
	if ai, ok := w.lookupTownAIByName(req.CharName); ok && ai != nil {
		rp := 1100 + int(ai.Level)*5
		wins := 8 + int(ai.Level)/4
		losses := 3 + int(ai.Level)%5
		summary := fmt.Sprintf("Arena record: RP %d | %dW %dL", rp, wins, losses)
		if msg, err := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, ai.ActorID, w.socialServerID(), summary, ai.Name); err == nil {
			out = append(out, outboundPacket{Name: "pvp_record_ai_whisper", Kind: 0, ID: protocol.NotiChat, Payload: msg})
		}
	}
	return out, nil
}

// handleMailSend handles CMD 135 (0x87): cleanly acknowledges compose-mail submission
// and emits a thank-you AI whisper if sent to a Town AI player.
func (w *worldSession) handleMailSend(p []byte) ([]outboundPacket, error) {
	out := []outboundPacket{{Name: "mail_send_ack", Kind: 1, ID: protocol.CmdMailSend, Payload: []byte{1}}}
	if recipient := protocol.DecodeMailSendRecipient(p); recipient != "" {
		if ai, ok := w.lookupTownAIByName(recipient); ok && ai != nil {
			if msg, err := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, ai.ActorID, w.socialServerID(), "Got your mail, thanks!", ai.Name); err == nil {
				out = append(out, outboundPacket{Name: "mail_send_ai_whisper", Kind: 0, ID: protocol.NotiChat, Payload: msg})
			}
		}
	}
	return out, nil
}

// handleExplorerClubInfo handles CMD 375 (0x177): responds with ACK 375 (0x144e52170)
// for inspecting an online player's, Town AI player's, or the local player's Explorer Club ("冒险团信息").
func (w *worldSession) handleExplorerClubInfo(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeExplorerClubInfoRequest(p)
	if err != nil {
		return nil, err
	}
	ack := protocol.ExplorerClubInfoAck{
		TargetActor: req.TargetActor,
		ClubLevel:   10,
		SubLevel:    1,
		HonorExp:    12500,
		TotalClears: 25,
	}
	if target := w.worldHub().LookupByActor(req.TargetActor); target != nil && target != w && target.characters != nil && target.characters.Store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if st, coll, lerr := loadAdventureClub(ctx, target.characters.Store, target.account, time.Now()); lerr == nil {
			ack.TargetActor = target.role.WireID
			ack.ClubLevel = byte(min(max(st.ClubLevel, 1), 50))
			ack.SubLevel = byte(1 + (st.ClubLevel % 5))
			ack.HonorExp = uint32(st.ClubExp)
			ack.TotalClears = st.ContentMastery[0]
			for _, e := range coll {
				ack.Collection = append(ack.Collection, protocol.ExplorerClubEntry{
					Job:      byte(e.Job),
					GrowType: byte(e.GrowType),
					Level:    e.Level,
					ValB:     1,
				})
			}
		}
	} else if ai, ok := w.lookupTownAI(req.TargetActor); ok && ai != nil {
		clubLv := townAIClubLevel(ai.Level)
		ack.TargetActor = ai.ActorID
		ack.ClubLevel = byte(clubLv)
		ack.SubLevel = byte(1 + (int(ai.ActorID) % 5))
		ack.HonorExp = uint32(ai.Level)*1250 + uint32(ai.Fame)
		ack.TotalClears = uint32(ai.Level)*3 + uint32(ai.ActorID%17)
		ack.Collection = []protocol.ExplorerClubEntry{{
			Job:      ai.Profession,
			GrowType: ai.Advancement,
			Level:    uint32(ai.Level),
			ValB:     1,
		}}
	} else if w != nil && w.role.ID != 0 {
		if ack.TargetActor == 0 || ack.TargetActor == 0xffff {
			ack.TargetActor = w.role.WireID
		}
		if w.characters != nil && w.characters.Store != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if st, coll, lerr := loadAdventureClub(ctx, w.characters.Store, w.account, time.Now()); lerr == nil {
				ack.ClubLevel = byte(min(max(st.ClubLevel, 1), 50))
				ack.SubLevel = byte(1 + (st.ClubLevel % 5))
				ack.HonorExp = uint32(st.ClubExp)
				ack.TotalClears = st.ContentMastery[0]
				for _, e := range coll {
					ack.Collection = append(ack.Collection, protocol.ExplorerClubEntry{
						Job:      byte(e.Job),
						GrowType: byte(e.GrowType),
						Level:    e.Level,
						ValB:     1,
					})
				}
			}
		}
		if len(ack.Collection) == 0 {
			var cs character.State
			_ = json.Unmarshal(w.role.State, &cs)
			lv := w.level
			if lv <= 0 {
				lv = cs.Level
			}
			if lv <= 0 {
				lv = 1
			}
			ack.ClubLevel = byte(max(uint32(lv)/3, 1))
			ack.HonorExp = uint32(lv) * 1000
			ack.TotalClears = uint32(lv) * 2
			ack.Collection = []protocol.ExplorerClubEntry{{
				Job:      w.role.Profession,
				GrowType: cs.Advancement,
				Level:    uint32(lv),
				ValB:     1,
			}}
		}
	}
	payload := protocol.EncodeExplorerClubInfoAck(ack)
	return []outboundPacket{{Name: "explorer_club_info_ack", Kind: 1, ID: protocol.CmdExplorerClubInfo, Payload: payload}}, nil
}

// inspectMode3Packets builds the NOTI 2 Mode 3 reply for CMD 8 mode 3 ("角色信息").
// For a Town AI actor, it prepends NOTI 2 Mode 0 (BasicPacket) so the client always
// holds a initialized CUser with a valid job (0..15) before 0x14380a470 runs; for
// self-inspect it encodes Mode 3 for the local player; for unknown/stale UIDs it
// returns an empty Mode 3 list ([3, 0, 0]).
func (w *worldSession) inspectMode3Packets(uid uint16, channelCtx [2]byte) (pre []outboundPacket, payload []byte, err error) {
	payload = []byte{3, 0, 0}
	if w == nil {
		return nil, payload, nil
	}
	if target := w.worldHub().LookupByActor(uid); target != nil && target != w {
		return w.realUserInspectMode3Packet(target, channelCtx)
	}
	if ai, ok := w.lookupTownAI(uid); ok && ai != nil {
		basicPayload, berr := w.aiState().townAI.BasicPacket(ai, channelCtx)
		if berr != nil {
			return nil, nil, berr
		}
		m3Pkt, merr := w.aiState().townAI.InspectMode3Packet(ai, channelCtx)
		if merr != nil {
			return nil, nil, merr
		}
		return []outboundPacket{{
			Name:    "town_ai_inspect_basic",
			Kind:    0,
			ID:      2,
			Payload: basicPayload,
		}}, m3Pkt.Payload, nil
	}
	if (uid == w.role.WireID || uid == 0xffff) && w.role.WireID != 0 && w.role.WireID != 0xffff {
		lv := w.level
		if lv <= 0 {
			lv = 1
		}
		payload, err = protocol.UserInfoInspectMode3US224(
			w.role.WireID,
			protocol.EntryAdditionBlock{Level: uint32(lv), HonorLevel: 1, HasHonor: true},
			protocol.EntryStatBlobUS100None(),
			[2][]protocol.EntrySkill{},
			nil,
			w.accountClubName(w.account, w.role.Name),
		)
		return nil, payload, err
	}
	return nil, payload, nil
}
