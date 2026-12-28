package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func (w *worldSession) socialStore() *storage.Store {
	if w != nil && w.characters != nil && w.characters.Store != nil {
		return w.characters.Store
	}
	if w != nil && w.service != nil && w.service.Store != nil {
		return w.service.Store
	}
	return nil
}

func (w *worldSession) isBlacklistedBy(owner *worldSession, senderName string) bool {
	if owner == nil || owner.role.ID == 0 {
		return false
	}
	want := strings.TrimSpace(senderName)
	if want == "" {
		return false
	}
	st := owner.aiState()
	st.mu.Lock()
	for name := range st.blacklist {
		if strings.EqualFold(strings.TrimSpace(name), want) {
			st.mu.Unlock()
			return true
		}
	}
	st.mu.Unlock()
	if store := owner.socialStore(); store != nil {
		return store.IsBlacklisted(context.Background(), owner.role.ID, want)
	}
	return false
}

type resolvedSocialTarget struct {
	charID        int64
	name          string
	job           byte
	growType      byte
	level         byte
	clubName      string
	online        bool
	isAI          bool
	onlineSession *worldSession
	ai            *townAIPlayer
	found         bool
}

func (w *worldSession) resolveSocialTarget(ctx context.Context, actorID uint16, name string) resolvedSocialTarget {
	if w == nil {
		return resolvedSocialTarget{}
	}
	hub := w.worldHub()
	// 1. Real online player
	var online *worldSession
	if actorID != 0 && actorID != 0xffff && actorID != w.role.WireID {
		online = hub.LookupByActor(actorID)
	}
	if online == nil && strings.TrimSpace(name) != "" {
		online = hub.LookupByName(name)
	}
	if online != nil && online != w && online.role.ID != 0 {
		var cs character.State
		_ = json.Unmarshal(online.role.State, &cs)
		lv := online.level
		if lv == 0 {
			lv = cs.Level
		}
		if lv == 0 {
			lv = 1
		}
		return resolvedSocialTarget{
			charID:        online.role.ID,
			name:          online.role.Name,
			job:           online.role.Profession,
			growType:      cs.Advancement,
			level:         lv,
			clubName:      w.accountClubName(online.account, online.role.Name),
			online:        true,
			onlineSession: online,
			found:         true,
		}
	}
	// 2. Town AI
	var ai *townAIPlayer
	if actorID != 0 && actorID != 0xffff {
		ai, _ = w.lookupTownAI(actorID)
	}
	if ai == nil && strings.TrimSpace(name) != "" {
		ai, _ = w.lookupTownAIByName(name)
	}
	if ai != nil {
		return resolvedSocialTarget{
			charID:   -100000 - int64(ai.ActorID),
			name:     ai.Name,
			job:      ai.Profession,
			growType: ai.Advancement,
			level:    ai.Level,
			clubName: protocol.SanitizeWireUTF8(ai.Name+"Club", 16),
			online:   true,
			isAI:     true,
			ai:       ai,
			found:    true,
		}
	}
	// 3. Offline DB character
	if store := w.socialStore(); store != nil && strings.TrimSpace(name) != "" {
		if ch, ok, err := store.LookupCharacterByName(ctx, name); err == nil && ok {
			var cs character.State
			_ = json.Unmarshal(ch.State, &cs)
			lv := cs.Level
			if lv == 0 {
				lv = 1
			}
			return resolvedSocialTarget{
				charID:   ch.ID,
				name:     ch.Name,
				job:      ch.Profession,
				growType: cs.Advancement,
				level:    lv,
				clubName: w.accountClubName(ch.AccountID, ch.Name),
				online:   false,
				found:    true,
			}
		}
	}
	return resolvedSocialTarget{}
}

func (w *worldSession) selfFriendRow(online byte) protocol.FriendRow {
	var cs character.State
	_ = json.Unmarshal(w.role.State, &cs)
	lv := w.level
	if lv == 0 {
		lv = cs.Level
	}
	if lv == 0 {
		lv = 1
	}
	return protocol.FriendRow{
		ServerID:  w.socialServerID(),
		ChannelID: w.socialChannelID(),
		CharName:  w.role.Name,
		Level:     lv,
		Job:       uint32(w.role.Profession),
		GrowType:  cs.Advancement,
		Online:    online,
	}
}

func (w *worldSession) notifyFriendOwnersOnlineStatus(ctx context.Context, online byte) {
	store := w.socialStore()
	if store == nil || w.hub == nil || w.role.ID == 0 || strings.TrimSpace(w.role.Name) == "" {
		return
	}
	owners, err := store.ListFriendOwnerCharIDs(ctx, w.role.Name)
	if err != nil || len(owners) == 0 {
		return
	}
	noti, err := protocol.EncodeFriendAddNoti([]protocol.FriendRow{w.selfFriendRow(online)})
	if err != nil {
		return
	}
	pkt := []outboundPacket{{Name: "friend_status_noti", Kind: 0, ID: protocol.NotiFriendList, Payload: noti}}
	for _, ownerID := range owners {
		if ownerID == w.role.ID {
			continue
		}
		if peer := w.hub.LookupByCharID(ownerID); peer != nil && peer != w {
			w.hub.pushPackets(peer, pkt)
		}
	}
}

// socialEntryPackets hydrates persisted friends/blacklist on town entry,
// pushes the initial friend list (NOTI 273 subType=1), and notifies online friends.
func (w *worldSession) socialEntryPackets(ctx context.Context) []outboundPacket {
	store := w.socialStore()
	if store == nil || w.role.ID == 0 {
		return nil
	}
	var out []outboundPacket
	st := w.aiState()
	// Hydrate persisted blacklist into in-memory map for fast server-side filtering.
	if bl, err := store.ListBlacklist(ctx, w.role.ID); err == nil {
		st.mu.Lock()
		if st.blacklist == nil {
			st.blacklist = make(map[string]byte, len(bl))
		}
		for _, e := range bl {
			srv := e.ServerID
			if srv == 0 || srv >= 0x66 {
				srv = w.socialServerID()
			}
			st.blacklist[e.CharName] = srv
		}
		st.mu.Unlock()
	}
	// Push persisted friends with live online status.
	if friends, err := store.ListFriends(ctx, w.role.ID); err == nil && len(friends) > 0 {
		rows := make([]protocol.FriendRow, 0, len(friends))
		st.mu.Lock()
		if st.friends == nil {
			st.friends = make(map[uint16]string, len(friends))
		}
		st.mu.Unlock()
		hub := w.worldHub()
		for _, f := range friends {
			srv := f.ServerID
			if srv == 0 || srv >= 0x66 {
				srv = w.socialServerID()
			}
			ch := w.socialChannelID()
			var online byte
			lv := f.Level
			if lv == 0 {
				lv = 1
			}
			job := uint32(f.Job)
			grow := f.GrowType
			if f.IsAI {
				online = 1
				if ai, ok := w.lookupTownAIByName(f.CharName); ok && ai != nil {
					lv = ai.Level
					job = uint32(ai.Profession)
					grow = ai.Advancement
					st.mu.Lock()
					st.friends[ai.ActorID] = ai.Name
					st.mu.Unlock()
				}
			} else if peer := hub.LookupByName(f.CharName); peer != nil {
				online = 1
				ch = peer.socialChannelID()
				if peer.level > 0 {
					lv = peer.level
				}
				job = uint32(peer.role.Profession)
				st.mu.Lock()
				st.friends[peer.role.WireID] = peer.role.Name
				st.mu.Unlock()
			}
			rows = append(rows, protocol.FriendRow{
				ServerID:  srv,
				ChannelID: ch,
				CharName:  f.CharName,
				Level:     lv,
				Job:       job,
				GrowType:  grow,
				Online:    online,
			})
		}
		if noti, err := protocol.EncodeFriendAddNoti(rows); err == nil {
			out = append(out, outboundPacket{Name: "friend_list_entry_noti", Kind: 0, ID: protocol.NotiFriendList, Payload: noti})
		}
	}
	// Notify online friends that we logged in.
	w.notifyFriendOwnersOnlineStatus(ctx, 1)
	return out
}

// onSocialDisconnect notifies online friends and guild peers before worldHub.Unregister(w).
func (w *worldSession) onSocialDisconnect(ctx context.Context) {
	if w == nil || w.role.ID == 0 {
		return
	}
	w.notifyFriendOwnersOnlineStatus(ctx, 0)
	w.onGuildDisconnect(ctx)
}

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
	case strings.Contains(lower, "hi") || strings.Contains(lower, "hello") || strings.Contains(lower, "hey") ||
		strings.Contains(lower, "你好") || strings.Contains(lower, "哈喽") || strings.Contains(lower, "在吗"):
		return fmt.Sprintf("你好！Lv.%d，随时可以一起刷图。", ai.Level)
	case strings.Contains(lower, "party") || strings.Contains(lower, "team") || strings.Contains(lower, "go") ||
		strings.Contains(lower, "组队") || strings.Contains(lower, "刷图") || strings.Contains(lower, "打团") || strings.Contains(lower, "副本"):
		return "没问题，直接组我就能进图！"
	default:
		return fmt.Sprintf("收到！(%s Lv.%d)", ai.Name, ai.Level)
	}
}

// handleChat handles CMD 17 (0x11): echoes general/party/whisper/1vs1/guild chat via NOTI 12,
// enforces blacklist filtering, relays across online sessions, and generates AI replies.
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
	// Refuse guild chat echo when sender is not in a guild.
	if chatType == protocol.ChatTypeGuild {
		if st := w.guildStore(); st != nil {
			if _, _, inGuild, gerr := st.GetGuildByChar(context.Background(), w.role.ID); gerr != nil || !inGuild {
				return out, nil
			}
		}
	}
	if echo, err := protocol.EncodeChatNoti(chatType, w.role.WireID, srvID, req.Message, w.role.Name); err == nil {
		echoPkt := outboundPacket{Name: "chat_echo_noti", Kind: 0, ID: protocol.NotiChat, Payload: echo}
		out = append(out, echoPkt)

		// Cross-session chat delivery for real online players.
		if w.hub != nil {
			switch chatType {
			case protocol.ChatTypeGeneral:
				for _, peer := range w.hub.AreaPeers(w) {
					if w.isBlacklistedBy(peer, w.role.Name) {
						continue
					}
					w.hub.pushPackets(peer, []outboundPacket{{Name: "chat_peer_general", Kind: 0, ID: protocol.NotiChat, Payload: echo}})
				}
			case protocol.ChatTypeWhisper, protocol.ChatTypeOneOnOne:
				var target *worldSession
				if req.TargetActor != 0 && req.TargetActor != w.role.WireID {
					target = w.hub.LookupByActor(req.TargetActor)
				}
				if target == nil && req.TargetName != "" {
					target = w.hub.LookupByName(req.TargetName)
				}
				if target != nil && target != w {
					if !w.isBlacklistedBy(target, w.role.Name) && !w.isBlacklistedBy(w, target.role.Name) {
						w.hub.pushPackets(target, []outboundPacket{{Name: "chat_peer_whisper", Kind: 0, ID: protocol.NotiChat, Payload: echo}})
					}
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

// handleFriendAdd handles CMD 290 (0x122): resolves real online player, Town AI, or DB char,
// enforces self/duplicate/capacity guards, persists to storage, and pushes NOTI 273 subType=1.
func (w *worldSession) handleFriendAdd(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeFriendAddRequest(p)
	if err != nil {
		return nil, err
	}
	if w == nil || w.role.ID == 0 {
		return []outboundPacket{{Name: "friend_add_ack", Kind: 1, ID: protocol.CmdFriendAdd, Payload: []byte{1}}}, nil
	}
	cleanName := protocol.SanitizeWireUTF8(req.CharName, 32)
	if (req.TargetActor != 0 && req.TargetActor == w.role.WireID) || (cleanName != "" && strings.EqualFold(cleanName, w.role.Name)) {
		return []outboundPacket{{Name: "friend_add_refused_self", Kind: 1, ID: protocol.CmdFriendAdd, Payload: protocol.EncodeFriendAddRefused(protocol.FriendErrGeneric)}}, nil
	}
	ctx := context.Background()
	store := w.socialStore()
	resolved := w.resolveSocialTarget(ctx, req.TargetActor, cleanName)
	if store != nil && !resolved.found {
		return []outboundPacket{{Name: "friend_add_refused_notfound", Kind: 1, ID: protocol.CmdFriendAdd, Payload: protocol.EncodeFriendAddRefused(protocol.FriendErrNotFound)}}, nil
	}
	srv := req.ServerID
	if srv == 0 || srv >= 0x66 {
		srv = w.socialServerID()
	}
	row := protocol.FriendRow{
		ServerID:  srv,
		ChannelID: w.socialChannelID(),
		CharName:  cleanName,
		Level:     1,
		Online:    1,
	}
	var entry storage.FriendEntry
	if resolved.found {
		row.CharName = resolved.name
		row.Level = resolved.level
		row.Job = uint32(resolved.job)
		row.GrowType = resolved.growType
		if resolved.online {
			row.Online = 1
			if resolved.onlineSession != nil {
				row.ChannelID = resolved.onlineSession.socialChannelID()
			}
		} else {
			row.Online = 0
		}
		entry = storage.FriendEntry{
			CharID:   resolved.charID,
			CharName: resolved.name,
			ServerID: srv,
			Job:      resolved.job,
			GrowType: resolved.growType,
			Level:    resolved.level,
			IsAI:     resolved.isAI,
		}
	} else {
		entry = storage.FriendEntry{
			CharName: row.CharName,
			ServerID: srv,
			Level:    1,
		}
	}
	if row.CharName == "" {
		return []outboundPacket{{Name: "friend_add_refused_notfound", Kind: 1, ID: protocol.CmdFriendAdd, Payload: protocol.EncodeFriendAddRefused(protocol.FriendErrNotFound)}}, nil
	}
	if store != nil {
		if _, err := store.AddFriend(ctx, w.role.ID, entry); err != nil {
			errCode := protocol.FriendErrGeneric
			switch {
			case errors.Is(err, storage.ErrSocialDuplicate):
				errCode = protocol.FriendErrDuplicate
			case errors.Is(err, storage.ErrSocialFull):
				errCode = protocol.FriendErrFull
			}
			return []outboundPacket{{Name: "friend_add_refused", Kind: 1, ID: protocol.CmdFriendAdd, Payload: protocol.EncodeFriendAddRefused(errCode)}}, nil
		}
	}
	st := w.aiState()
	st.mu.Lock()
	if st.friends == nil {
		st.friends = make(map[uint16]string)
	}
	if resolved.ai != nil {
		st.friends[resolved.ai.ActorID] = resolved.ai.Name
	} else if resolved.onlineSession != nil {
		st.friends[resolved.onlineSession.role.WireID] = resolved.onlineSession.role.Name
	} else if req.TargetActor != 0 {
		st.friends[req.TargetActor] = row.CharName
	}
	st.mu.Unlock()
	out := []outboundPacket{{Name: "friend_add_ack", Kind: 1, ID: protocol.CmdFriendAdd, Payload: []byte{1}}}
	if noti, err := protocol.EncodeFriendAddNoti([]protocol.FriendRow{row}); err == nil {
		out = append(out, outboundPacket{Name: "friend_add_noti", Kind: 0, ID: protocol.NotiFriendList, Payload: noti})
	}
	return out, nil
}

// handleFriendRemove handles CMD 291 (0x123): removes friend from storage and pushes
// ACK 291 + NOTI 273 subType=2.
func (w *worldSession) handleFriendRemove(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeFriendRemoveRequest(p)
	if err != nil {
		return nil, err
	}
	if w == nil || w.role.ID == 0 {
		return []outboundPacket{{Name: "friend_remove_ack", Kind: 1, ID: protocol.CmdFriendRemove, Payload: protocol.EncodeFriendRemoveAck(true, 0)}}, nil
	}
	name := protocol.SanitizeWireUTF8(req.CharName, 32)
	srv := req.ServerID
	if srv == 0 || srv >= 0x66 {
		srv = w.socialServerID()
	}
	if store := w.socialStore(); store != nil && name != "" {
		if rm, found, _ := store.RemoveFriend(context.Background(), w.role.ID, name); found {
			name = rm.CharName
			if rm.ServerID != 0 && rm.ServerID < 0x66 {
				srv = rm.ServerID
			}
		}
	}
	st := w.aiState()
	st.mu.Lock()
	for id, fn := range st.friends {
		if strings.EqualFold(strings.TrimSpace(fn), name) {
			delete(st.friends, id)
		}
	}
	st.mu.Unlock()
	out := []outboundPacket{{Name: "friend_remove_ack", Kind: 1, ID: protocol.CmdFriendRemove, Payload: protocol.EncodeFriendRemoveAck(true, 0)}}
	if name != "" {
		out = append(out, outboundPacket{
			Name:    "friend_remove_noti",
			Kind:    0,
			ID:      protocol.NotiFriendList,
			Payload: protocol.EncodeFriendRemoveNoti([]protocol.FriendRemoveRow{{ServerID: srv, CharName: name}}),
		})
	}
	return out, nil
}

// handleClubFriendAdd handles CMD 1667 (0x683): records account-shared Explorer Club friendship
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
	ctx := context.Background()
	store := w.socialStore()
	var out []outboundPacket
	if target := w.worldHub().LookupByActor(targetActor); target != nil && target != w {
		clubName := w.accountClubName(target.account, target.role.Name)
		var cs character.State
		_ = json.Unmarshal(target.role.State, &cs)
		lv := target.level
		if lv == 0 {
			lv = cs.Level
		}
		if lv == 0 {
			lv = 1
		}
		ackPayload = protocol.EncodeClubFriendAddAck(uint16(srv), target.role.Name, clubName, "", uint32(lv), target.role.Profession, uint32(cs.Advancement), 1)
		if store != nil && w.account > 0 {
			_, _ = store.AddClubFriend(ctx, w.account, storage.ClubFriendEntry{
				AccountID: target.account,
				CharID:    target.role.ID,
				CharName:  target.role.Name,
				ClubName:  clubName,
				ServerID:  srv,
				Job:       target.role.Profession,
				GrowType:  cs.Advancement,
				Level:     lv,
			})
		}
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
			clubName := protocol.SanitizeWireUTF8(ai.Name+"Club", 16)
			ackPayload = protocol.EncodeClubFriendAddAck(uint16(srv), ai.Name, clubName, "", uint32(ai.Level), ai.Profession, uint32(ai.Advancement), 1)
			if store != nil && w.account > 0 {
				_, _ = store.AddClubFriend(ctx, w.account, storage.ClubFriendEntry{
					CharID:   -100000 - int64(ai.ActorID),
					CharName: ai.Name,
					ClubName: clubName,
					ServerID: srv,
					Job:      ai.Profession,
					GrowType: ai.Advancement,
					Level:    ai.Level,
				})
			}
			if msg, err := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, ai.ActorID, srv, "已添加你为冒险团好友！", ai.Name); err == nil {
				out = append(out, outboundPacket{Name: "club_friend_ai_whisper", Kind: 0, ID: protocol.NotiChat, Payload: msg})
			}
		}
	}
	return append([]outboundPacket{{Name: "club_friend_add_ack", Kind: 1, ID: protocol.CmdClubFriendAdd, Payload: ackPayload}}, out...), nil
}

// handleBlacklistAdd handles CMD 118 (0x76): adds target to persisted Community (L) blacklist
// using exact ACK 118 wire format (0x1434b8da0).
func (w *worldSession) handleBlacklistAdd(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeBlacklistAddRequest(p)
	if err != nil {
		return nil, err
	}
	if w == nil || w.role.ID == 0 {
		return []outboundPacket{{Name: "blacklist_add_ack", Kind: 1, ID: protocol.CmdBlacklistAdd, Payload: []byte{0, 0, 0}}}, nil
	}
	name := protocol.SanitizeWireUTF8(req.CharName, 32)
	if name == "" || strings.EqualFold(name, w.role.Name) {
		return []outboundPacket{{Name: "blacklist_add_refused", Kind: 1, ID: protocol.CmdBlacklistAdd, Payload: []byte{0, 0, 0}}}, nil
	}
	ctx := context.Background()
	srv := req.ServerID
	if srv == 0 || srv >= 0x66 {
		srv = w.socialServerID()
	}
	var job, level byte = 0, 1
	clubName := protocol.SanitizeWireUTF8(name+"Club", 16)
	var targetCharID int64
	if resolved := w.resolveSocialTarget(ctx, 0, name); resolved.found {
		name = resolved.name
		job = resolved.job
		level = resolved.level
		if resolved.clubName != "" {
			clubName = resolved.clubName
		}
		targetCharID = resolved.charID
	}
	memo := protocol.SanitizeWireUTF8(req.Memo, 200)
	if store := w.socialStore(); store != nil {
		if _, err := store.AddBlacklist(ctx, w.role.ID, storage.BlacklistEntry{
			CharID:   targetCharID,
			CharName: name,
			ServerID: srv,
			Job:      job,
			Level:    level,
			ClubName: clubName,
			Memo:     memo,
		}); err != nil {
			return []outboundPacket{{Name: "blacklist_add_refused", Kind: 1, ID: protocol.CmdBlacklistAdd, Payload: []byte{0, 0, 0}}}, nil
		}
	}
	st := w.aiState()
	st.mu.Lock()
	if st.blacklist == nil {
		st.blacklist = make(map[string]byte)
	}
	st.blacklist[name] = srv
	st.mu.Unlock()
	ack := protocol.EncodeBlacklistAddAck(name, job, level, srv, clubName, memo)
	return []outboundPacket{{Name: "blacklist_add_ack", Kind: 1, ID: protocol.CmdBlacklistAdd, Payload: ack}}, nil
}

// handleBlacklistRemove handles CMD 119 (0x77): removes target from persisted blacklist
// and returns exact ACK 119 (0x1434a4d00).
func (w *worldSession) handleBlacklistRemove(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeBlacklistRemoveRequest(p)
	if err != nil {
		return nil, err
	}
	if w == nil || w.role.ID == 0 {
		return []outboundPacket{{Name: "blacklist_remove_ack", Kind: 1, ID: protocol.CmdBlacklistRemove, Payload: protocol.EncodeBlacklistRemoveAck(nil)}}, nil
	}
	name := protocol.SanitizeWireUTF8(req.CharName, 32)
	if store := w.socialStore(); store != nil && name != "" {
		if rm, found, _ := store.RemoveBlacklist(context.Background(), w.role.ID, name); found {
			name = rm.CharName
		}
	}
	st := w.aiState()
	st.mu.Lock()
	for k := range st.blacklist {
		if strings.EqualFold(strings.TrimSpace(k), name) {
			delete(st.blacklist, k)
		}
	}
	st.mu.Unlock()
	var names []string
	if name != "" {
		names = []string{name}
	}
	return []outboundPacket{{Name: "blacklist_remove_ack", Kind: 1, ID: protocol.CmdBlacklistRemove, Payload: protocol.EncodeBlacklistRemoveAck(names)}}, nil
}

// handleBlacklistList handles CMD 120 (0x78): loads persisted blacklist and returns exact ACK 120 (0x1434ba370).
func (w *worldSession) handleBlacklistList(_ []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 {
		return []outboundPacket{{Name: "blacklist_list_ack", Kind: 1, ID: protocol.CmdBlacklistList, Payload: protocol.EncodeBlacklistListAck(nil)}}, nil
	}
	var rows []protocol.BlacklistListRow
	st := w.aiState()
	if store := w.socialStore(); store != nil {
		list, err := store.ListBlacklist(context.Background(), w.role.ID)
		if err == nil {
			rows = make([]protocol.BlacklistListRow, 0, len(list))
			st.mu.Lock()
			if st.blacklist == nil {
				st.blacklist = make(map[string]byte, len(list))
			}
			for _, e := range list {
				srv := e.ServerID
				if srv == 0 || srv >= 0x66 {
					srv = w.socialServerID()
				}
				lv := e.Level
				if lv == 0 {
					lv = 1
				}
				st.blacklist[e.CharName] = srv
				rows = append(rows, protocol.BlacklistListRow{
					CharName:  e.CharName,
					AddedUnix: e.AddedUnix,
					Job:       e.Job,
					Level:     lv,
					ServerID:  srv,
					ClubName:  e.ClubName,
					Memo:      e.Memo,
				})
			}
			st.mu.Unlock()
		}
	} else {
		st.mu.Lock()
		for name, srv := range st.blacklist {
			rows = append(rows, protocol.BlacklistListRow{
				CharName: name,
				Level:    1,
				ServerID: srv,
			})
		}
		st.mu.Unlock()
	}
	return []outboundPacket{{Name: "blacklist_list_ack", Kind: 1, ID: protocol.CmdBlacklistList, Payload: protocol.EncodeBlacklistListAck(rows)}}, nil
}

// handleSocialOp handles CMD 62 (0x3e) social remove/blacklist sync queries cleanly.
func (w *worldSession) handleSocialOp(_ []byte) ([]outboundPacket, error) {
	return []outboundPacket{{Name: "social_op_ack", Kind: 1, ID: protocol.CmdSocialOp, Payload: []byte{1, 0}}}, nil
}

// handlePvPRecord handles CMD 151 (0x97, ENUM_CMDPACKET_CALL_GUILD_INVITE).
// Historically misidentified as a PvP record query; the real PvP score query is CMD 374.
func (w *worldSession) handlePvPRecord(_ []byte) ([]outboundPacket, error) {
	return []outboundPacket{{Name: "guild_invite_call_ack", Kind: 1, ID: protocol.CmdCallGuildInvite, Payload: []byte{1}}}, nil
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
