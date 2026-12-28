package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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
	accountID     int64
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
	return w.resolveSocialTargetByQuery(ctx, actorID, name)
}

func (w *worldSession) resolveSocialTargetByQuery(ctx context.Context, actorID uint16, query string) resolvedSocialTarget {
	if w == nil {
		return resolvedSocialTarget{}
	}
	want := strings.TrimSpace(query)
	hub := w.worldHub()
	// 1. Real online player (by actorID, char name, or club name)
	var online *worldSession
	if actorID != 0 && actorID != 0xffff && actorID != w.role.WireID {
		online = hub.LookupByActor(actorID)
	}
	if online == nil && want != "" {
		online = hub.LookupByName(want)
	}
	if online == nil && want != "" && hub != nil {
		for _, peer := range hub.AllOnlinePeers(w) {
			if peer == nil || peer == w || peer.role.ID == 0 {
				continue
			}
			cn := w.accountClubName(peer.account, peer.role.Name)
			if cn != "" && strings.EqualFold(strings.TrimSpace(cn), want) {
				online = peer
				break
			}
		}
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
			accountID:     online.account,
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
	// 2. Town AI (by actorID, char name, or club name)
	var ai *townAIPlayer
	if actorID != 0 && actorID != 0xffff {
		ai, _ = w.lookupTownAI(actorID)
	}
	if ai == nil && want != "" {
		ai, _ = w.lookupTownAIByName(want)
	}
	if ai == nil && want != "" {
		st := w.aiState()
		st.mu.Lock()
		if st.townAI != nil {
			for _, cand := range st.townAI.byID {
				if cand == nil {
					continue
				}
				cn := protocol.SanitizeWireUTF8(cand.Name+"Club", 16)
				if cn != "" && strings.EqualFold(cn, want) {
					ai = cand
					break
				}
			}
		}
		st.mu.Unlock()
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
	// 3. Offline DB character (by char name, then by adventureClubTable club name)
	if store := w.socialStore(); store != nil && want != "" {
		if ch, ok, err := store.LookupCharacterByName(ctx, want); err == nil && ok {
			var cs character.State
			_ = json.Unmarshal(ch.State, &cs)
			lv := cs.Level
			if lv == 0 {
				lv = 1
			}
			return resolvedSocialTarget{
				accountID: ch.AccountID,
				charID:    ch.ID,
				name:      ch.Name,
				job:       ch.Profession,
				growType:  cs.Advancement,
				level:     lv,
				clubName:  w.accountClubName(ch.AccountID, ch.Name),
				online:    false,
				found:     true,
			}
		}
		var matchedAcct int64
		var matchedClub string
		myKey := adventureClubKey(w.account)
		store.Database().Each(adventureClubTable, func(k string, raw json.RawMessage) bool {
			if k == myKey {
				return true
			}
			var rec struct {
				ClubName    string `json:"club_name"`
				ClubNameRaw []byte `json:"club_name_raw"`
			}
			if json.Unmarshal(raw, &rec) != nil {
				return true
			}
			cn := rec.ClubName
			if len(rec.ClubNameRaw) > 0 {
				cn = string(rec.ClubNameRaw)
			}
			if cn != "" && strings.EqualFold(strings.TrimSpace(cn), want) {
				if id, perr := strconv.ParseInt(k, 10, 64); perr == nil && id > 0 {
					matchedAcct = id
					matchedClub = cn
					return false
				}
			}
			return true
		})
		if matchedAcct > 0 {
			chars, err := store.Characters(ctx, matchedAcct)
			if err == nil && len(chars) > 0 {
				best := chars[0]
				var bestLv byte
				var bestGrow byte
				for _, ch := range chars {
					var cs character.State
					_ = json.Unmarshal(ch.State, &cs)
					lv := cs.Level
					if lv == 0 {
						lv = 1
					}
					if lv > bestLv {
						best = ch
						bestLv = lv
						bestGrow = cs.Advancement
					}
				}
				return resolvedSocialTarget{
					accountID: matchedAcct,
					charID:    best.ID,
					name:      best.Name,
					job:       best.Profession,
					growType:  bestGrow,
					level:     bestLv,
					clubName:  matchedClub,
					online:    false,
					found:     true,
				}
			}
		}
	}
	return resolvedSocialTarget{}
}

func (w *worldSession) isSelfClubQuery(query string) bool {
	want := strings.TrimSpace(query)
	if want == "" || w == nil {
		return false
	}
	if w.role.Name != "" && strings.EqualFold(want, strings.TrimSpace(w.role.Name)) {
		return true
	}
	myClub := strings.TrimSpace(w.accountClubName(w.account, w.role.Name))
	if myClub != "" && strings.EqualFold(want, myClub) {
		return true
	}
	return false
}

func (w *worldSession) selfClubFriendRowFor(groupID byte, memo string, online bool) protocol.ClubFriendRow {
	var cs character.State
	_ = json.Unmarshal(w.role.State, &cs)
	lv := w.level
	if lv == 0 {
		lv = cs.Level
	}
	if lv == 0 {
		lv = 1
	}
	var chID uint16
	if online {
		chID = w.socialChannelID()
		if chID == 0 {
			chID = 1
		}
	}
	return protocol.ClubFriendRow{
		ActorOrChannel: w.role.WireID,
		ServerID:       w.socialServerID(),
		CharName:       w.role.Name,
		Level:          lv,
		Job:            w.role.Profession,
		GrowType:       cs.Advancement,
		ChannelID:      chID,
		ClubName:       w.accountClubName(w.account, w.role.Name),
		Memo:           memo,
		LastLoginUnix:  uint32(time.Now().Unix()),
		GroupID:        groupID,
	}
}

func (w *worldSession) resolveClubFriendRow(f storage.ClubFriendEntry) protocol.ClubFriendRow {
	srv := f.ServerID
	if srv == 0 || srv >= 0x66 {
		srv = w.socialServerID()
	}
	lv := f.Level
	if lv == 0 {
		lv = 1
	}
	row := protocol.ClubFriendRow{
		ServerID:      srv,
		CharName:      f.CharName,
		Level:         lv,
		Job:           f.Job,
		GrowType:      f.GrowType,
		ClubName:      f.ClubName,
		Memo:          f.Memo,
		LastLoginUnix: uint32(f.AddedUnix),
		GroupID:       f.GroupID,
	}
	if row.LastLoginUnix == 0 {
		row.LastLoginUnix = uint32(time.Now().Unix())
	}
	if f.IsAI {
		row.ChannelID = w.socialChannelID()
		if row.ChannelID == 0 {
			row.ChannelID = 1
		}
		if ai, ok := w.lookupTownAIByName(f.CharName); ok && ai != nil {
			row.ActorOrChannel = ai.ActorID
			row.Level = ai.Level
			row.Job = ai.Profession
			row.GrowType = ai.Advancement
		}
		return row
	}
	if hub := w.worldHub(); hub != nil {
		var peer *worldSession
		if f.AccountID > 0 {
			for _, cand := range hub.AllOnlinePeers(w) {
				if cand != nil && cand.account == f.AccountID {
					peer = cand
					break
				}
			}
		}
		if peer == nil && f.CharName != "" {
			peer = hub.LookupByName(f.CharName)
		}
		if peer == nil && f.ClubName != "" {
			for _, cand := range hub.AllOnlinePeers(w) {
				if cand == nil {
					continue
				}
				if strings.EqualFold(strings.TrimSpace(w.accountClubName(cand.account, cand.role.Name)), strings.TrimSpace(f.ClubName)) {
					peer = cand
					break
				}
			}
		}
		if peer != nil {
			var cs character.State
			_ = json.Unmarshal(peer.role.State, &cs)
			row.ActorOrChannel = peer.role.WireID
			row.CharName = peer.role.Name
			row.Job = peer.role.Profession
			row.GrowType = cs.Advancement
			if peer.level > 0 {
				row.Level = peer.level
			}
			row.ChannelID = peer.socialChannelID()
			if row.ChannelID == 0 {
				row.ChannelID = 1
			}
			row.LastLoginUnix = uint32(time.Now().Unix())
		}
	}
	return row
}

func (w *worldSession) clubFriendRequestsNotiPacket(ctx context.Context, accountID int64) []outboundPacket {
	store := w.socialStore()
	if store == nil || accountID <= 0 {
		return nil
	}
	reqs, err := store.ListClubFriendRequests(ctx, accountID)
	if err != nil {
		return nil
	}
	rows := make([]protocol.ClubFriendRequestRow, 0, len(reqs))
	for _, r := range reqs {
		rows = append(rows, protocol.ClubFriendRequestRow{
			Direction: r.Direction,
			ClubName:  r.ClubName,
			Message:   r.Message,
			Timestamp: uint32(r.CreatedUnix),
		})
	}
	return []outboundPacket{{
		Name:    "club_friend_requests_noti",
		Kind:    0,
		ID:      protocol.NotiClubFriendRequests,
		Payload: protocol.EncodeClubFriendRequestsNoti(rows),
	}}
}

func (w *worldSession) buildClubFriendSyncPackets(ctx context.Context) []outboundPacket {
	var groups [4]protocol.ClubFriendGroupSlot
	for i := range groups {
		groups[i] = protocol.ClubFriendGroupSlot{Order: byte(i)}
	}
	store := w.socialStore()
	if store != nil && w != nil && w.account > 0 {
		if stored, err := store.GetClubFriendGroups(ctx, w.account); err == nil {
			for i := 0; i < 4; i++ {
				groups[i] = protocol.ClubFriendGroupSlot{
					Order: stored[i].Order,
					Name:  stored[i].Name,
				}
			}
		}
	}
	out := []outboundPacket{{
		Name:    "club_friend_groups_noti",
		Kind:    0,
		ID:      protocol.NotiClubFriendGroups,
		Payload: protocol.EncodeClubFriendGroupsNoti(groups),
	}}
	if store != nil && w != nil && w.account > 0 {
		var rows []protocol.ClubFriendRow
		if friends, err := store.ListClubFriends(ctx, w.account); err == nil {
			rows = make([]protocol.ClubFriendRow, 0, len(friends))
			st := w.aiState()
			st.mu.Lock()
			if st.clubFriends == nil {
				st.clubFriends = make(map[uint16]string, len(friends))
			}
			st.mu.Unlock()
			for _, f := range friends {
				r := w.resolveClubFriendRow(f)
				rows = append(rows, r)
				if r.ActorOrChannel != 0 {
					st.mu.Lock()
					st.clubFriends[r.ActorOrChannel] = r.CharName
					st.mu.Unlock()
				}
			}
		}
		out = append(out, outboundPacket{
			Name:    "club_friend_list_noti",
			Kind:    0,
			ID:      protocol.NotiClubFriendList,
			Payload: protocol.EncodeClubFriendListNoti(rows),
		})
		out = append(out, w.clubFriendRequestsNotiPacket(ctx, w.account)...)
	}
	return out
}

func (w *worldSession) notifyClubFriendOwnersOnlineStatus(ctx context.Context, online bool) {
	store := w.socialStore()
	if store == nil || w.hub == nil || w.account <= 0 || w.role.ID == 0 {
		return
	}
	myClub := w.accountClubName(w.account, w.role.Name)
	if myClub == "" {
		return
	}
	owners, err := store.ListClubFriendOwnerAccountIDs(ctx, myClub)
	if err != nil || len(owners) == 0 {
		return
	}
	ownerSet := make(map[int64]struct{}, len(owners))
	for _, oid := range owners {
		if oid != w.account {
			ownerSet[oid] = struct{}{}
		}
	}
	if len(ownerSet) == 0 {
		return
	}
	for _, peer := range w.hub.AllOnlinePeers(w) {
		if peer == nil {
			continue
		}
		if _, ok := ownerSet[peer.account]; !ok {
			continue
		}
		var groupID byte
		var memo string
		if list, lerr := store.ListClubFriends(ctx, peer.account); lerr == nil {
			for _, f := range list {
				if strings.EqualFold(strings.TrimSpace(f.ClubName), strings.TrimSpace(myClub)) {
					groupID = f.GroupID
					memo = f.Memo
					break
				}
			}
		}
		row := w.selfClubFriendRowFor(groupID, memo, online)
		w.hub.pushPackets(peer, []outboundPacket{{
			Name:    "club_friend_status_noti",
			Kind:    0,
			ID:      protocol.NotiClubFriendList,
			Payload: protocol.EncodeClubFriendListNoti([]protocol.ClubFriendRow{row}),
		}})
	}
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
// pushes the initial friend list (NOTI 273 subType=1), Explorer Club friend groups/list/requests
// (NOTI 1690/1364/1365 so Combobox_Group is never empty), and notifies online friends.
func (w *worldSession) socialEntryPackets(ctx context.Context) []outboundPacket {
	var out []outboundPacket
	// Always push Explorer Club friend groups (NOTI 1690) so SocialWindow Combobox_Group is populated
	// even before any friend is added (prevents NULL deref crash at DFO.exe+0xFB763).
	out = append(out, w.buildClubFriendSyncPackets(ctx)...)
	store := w.socialStore()
	if store == nil || w.role.ID == 0 {
		return out
	}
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
	w.notifyClubFriendOwnersOnlineStatus(ctx, true)
	return out
}

// onSocialDisconnect notifies online friends and guild peers before worldHub.Unregister(w).
func (w *worldSession) onSocialDisconnect(ctx context.Context) {
	if w == nil || w.role.ID == 0 {
		return
	}
	w.notifyFriendOwnersOnlineStatus(ctx, 0)
	w.notifyClubFriendOwnersOnlineStatus(ctx, false)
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
// and returns ACK 1667 (exact 0x1426ae340 layout, trailing count=0) + NOTI 1364 + friendly AI whisper.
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
		ackPayload = protocol.EncodeClubFriendAddAck(uint16(srv), target.role.Name, clubName, "", uint32(lv), target.role.Profession, uint32(cs.Advancement), 0)
		entry := storage.ClubFriendEntry{
			AccountID: target.account,
			CharID:    target.role.ID,
			CharName:  target.role.Name,
			ClubName:  clubName,
			ServerID:  srv,
			Job:       target.role.Profession,
			GrowType:  cs.Advancement,
			Level:     lv,
			AddedUnix: time.Now().Unix(),
		}
		if store != nil && w.account > 0 {
			_, _ = store.AddClubFriend(ctx, w.account, entry)
		}
		st := w.aiState()
		st.mu.Lock()
		if st.clubFriends == nil {
			st.clubFriends = make(map[uint16]string)
		}
		st.clubFriends[targetActor] = target.role.Name
		st.mu.Unlock()
		row := w.resolveClubFriendRow(entry)
		return []outboundPacket{
			{Name: "club_friend_add_ack", Kind: 1, ID: protocol.CmdClubFriendAdd, Payload: ackPayload},
			{Name: "club_friend_list_noti", Kind: 0, ID: protocol.NotiClubFriendList, Payload: protocol.EncodeClubFriendListNoti([]protocol.ClubFriendRow{row})},
		}, nil
	}
	st := w.aiState()
	st.mu.Lock()
	var ai *townAIPlayer
	if st.clubFriends == nil {
		st.clubFriends = make(map[uint16]string)
	}
	if st.townAI != nil {
		if foundAI, ok := st.townAI.Lookup(targetActor); ok && foundAI != nil {
			ai = foundAI
			st.clubFriends[ai.ActorID] = ai.Name
		}
	}
	st.mu.Unlock()
	if ai != nil {
		clubName := protocol.SanitizeWireUTF8(ai.Name+"Club", 16)
		ackPayload = protocol.EncodeClubFriendAddAck(uint16(srv), ai.Name, clubName, "", uint32(ai.Level), ai.Profession, uint32(ai.Advancement), 0)
		entry := storage.ClubFriendEntry{
			CharID:    -100000 - int64(ai.ActorID),
			CharName:  ai.Name,
			ClubName:  clubName,
			ServerID:  srv,
			Job:       ai.Profession,
			GrowType:  ai.Advancement,
			Level:     ai.Level,
			IsAI:      true,
			AddedUnix: time.Now().Unix(),
		}
		if store != nil && w.account > 0 {
			_, _ = store.AddClubFriend(ctx, w.account, entry)
		}
		row := w.resolveClubFriendRow(entry)
		out = append(out, outboundPacket{
			Name:    "club_friend_list_noti",
			Kind:    0,
			ID:      protocol.NotiClubFriendList,
			Payload: protocol.EncodeClubFriendListNoti([]protocol.ClubFriendRow{row}),
		})
		if msg, err := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, ai.ActorID, srv, "已添加你为冒险团好友！", ai.Name); err == nil {
			out = append(out, outboundPacket{Name: "club_friend_ai_whisper", Kind: 0, ID: protocol.NotiChat, Payload: msg})
		}
	}
	return append([]outboundPacket{{Name: "club_friend_add_ack", Kind: 1, ID: protocol.CmdClubFriendAdd, Payload: ackPayload}}, out...), nil
}

// handleClubFriendGroupSync handles CMD 1676 (0x68c): pushes NOTI 1690 (groups), NOTI 1364 (friends), and NOTI 1365 (requests).
func (w *worldSession) handleClubFriendGroupSync(_ []byte) ([]outboundPacket, error) {
	return w.buildClubFriendSyncPackets(context.Background()), nil
}

// handleClubFriendGroupSave handles CMD 1675 (0x68b): persists 4 group orders/names and pushes ACK 1675 + NOTI 1690.
func (w *worldSession) handleClubFriendGroupSave(p []byte) ([]outboundPacket, error) {
	slots, err := protocol.DecodeClubFriendGroupSaveRequest(p)
	if err != nil {
		return nil, err
	}
	var entries [4]storage.ClubFriendGroupEntry
	for i := 0; i < 4; i++ {
		entries[i] = storage.ClubFriendGroupEntry{
			Order: slots[i].Order,
			Name:  slots[i].Name,
		}
	}
	if store := w.socialStore(); store != nil && w != nil && w.account > 0 {
		if serr := store.SaveClubFriendGroups(context.Background(), w.account, entries); serr != nil {
			return []outboundPacket{{
				Name:    "club_friend_group_save_ack",
				Kind:    1,
				ID:      protocol.CmdClubFriendGroupSave,
				Payload: protocol.EncodeClubFriendGroupSaveAck(false, protocol.ClubFriendErrGeneric),
			}}, nil
		}
	}
	return []outboundPacket{
		{Name: "club_friend_group_save_ack", Kind: 1, ID: protocol.CmdClubFriendGroupSave, Payload: protocol.EncodeClubFriendGroupSaveAck(true, 0)},
		{Name: "club_friend_groups_noti", Kind: 0, ID: protocol.NotiClubFriendGroups, Payload: protocol.EncodeClubFriendGroupsNoti(slots)},
	}, nil
}

// handleClubNameRegister handles CMD 1430 (0x596): registers/updates Explorer Club name and returns ACK 1430.
func (w *worldSession) handleClubNameRegister(p []byte) ([]outboundPacket, error) {
	rawName, err := protocol.DecodeClubNameRegisterRequest(p)
	if err != nil {
		return nil, err
	}
	clubName := protocol.SanitizeWireUTF8(rawName, 16)
	if clubName == "" || !isValidClubName(clubName) {
		return []outboundPacket{{
			Name:    "club_name_register_ack",
			Kind:    1,
			ID:      protocol.CmdClubNameRegister,
			Payload: protocol.EncodeClubNameRegisterAck(false, "", protocol.ClubFriendErrInvalid),
		}}, nil
	}
	store := w.socialStore()
	if store != nil && w != nil && w.account > 0 {
		if taken, _ := isClubNameTakenByOtherAccount(store, w.account, clubName); taken {
			return []outboundPacket{{
				Name:    "club_name_register_ack",
				Kind:    1,
				ID:      protocol.CmdClubNameRegister,
				Payload: protocol.EncodeClubNameRegisterAck(false, "", protocol.ClubFriendErrDuplicate),
			}}, nil
		}
		ctx := context.Background()
		st, _, _ := loadAdventureClub(ctx, store, w.account, time.Now())
		st.Initialized = true
		st.ClubName = clubName
		st.ClubNameRaw = []byte(clubName)
		if serr := saveAdventureClub(store, w.account, st); serr != nil {
			return []outboundPacket{{
				Name:    "club_name_register_ack",
				Kind:    1,
				ID:      protocol.CmdClubNameRegister,
				Payload: protocol.EncodeClubNameRegisterAck(false, "", protocol.ClubFriendErrGeneric),
			}}, nil
		}
	}
	return []outboundPacket{{
		Name:    "club_name_register_ack",
		Kind:    1,
		ID:      protocol.CmdClubNameRegister,
		Payload: protocol.EncodeClubNameRegisterAck(true, clubName, 0),
	}}, nil
}

// handleClubFriendSearch handles CMD 1436 (0x59c): resolves a player/club by char name or Explorer Club name.
func (w *worldSession) handleClubFriendSearch(p []byte) ([]outboundPacket, error) {
	query, err := protocol.DecodeClubFriendSearchRequest(p)
	if err != nil {
		return nil, err
	}
	cleanQuery := protocol.SanitizeWireUTF8(query, 32)
	if cleanQuery == "" || w.isSelfClubQuery(cleanQuery) {
		return []outboundPacket{{
			Name:    "club_friend_search_ack",
			Kind:    1,
			ID:      protocol.CmdClubFriendSearch,
			Payload: protocol.EncodeClubFriendSearchAck(false, "", protocol.ClubFriendErrNotFound),
		}}, nil
	}
	resolved := w.resolveSocialTargetByQuery(context.Background(), 0, cleanQuery)
	if !resolved.found || resolved.clubName == "" {
		return []outboundPacket{{
			Name:    "club_friend_search_ack",
			Kind:    1,
			ID:      protocol.CmdClubFriendSearch,
			Payload: protocol.EncodeClubFriendSearchAck(false, "", protocol.ClubFriendErrNotFound),
		}}, nil
	}
	return []outboundPacket{{
		Name:    "club_friend_search_ack",
		Kind:    1,
		ID:      protocol.CmdClubFriendSearch,
		Payload: protocol.EncodeClubFriendSearchAck(true, resolved.clubName, 0),
	}}, nil
}

// handleClubFriendRequest handles CMD 1431 (0x597): sends or immediately completes an Explorer Club friend request.
func (w *worldSession) handleClubFriendRequest(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeClubFriendRequest(p)
	if err != nil {
		return nil, err
	}
	cleanQuery := protocol.SanitizeWireUTF8(req.ClubName, 32)
	greeting := protocol.SanitizeWireUTF8(req.Greeting, 40)
	memo := protocol.SanitizeWireUTF8(req.Memo, 40)
	groupID := req.GroupID
	if groupID > 4 {
		groupID = 0
	}
	if cleanQuery == "" || w.isSelfClubQuery(cleanQuery) {
		return []outboundPacket{{
			Name:    "club_friend_request_ack",
			Kind:    1,
			ID:      protocol.CmdClubFriendRequest,
			Payload: protocol.EncodeClubFriendRequestAck(false, "", 0, "", protocol.ClubFriendErrNotFound),
		}}, nil
	}
	ctx := context.Background()
	store := w.socialStore()
	resolved := w.resolveSocialTargetByQuery(ctx, 0, cleanQuery)
	if !resolved.found || resolved.clubName == "" {
		return []outboundPacket{{
			Name:    "club_friend_request_ack",
			Kind:    1,
			ID:      protocol.CmdClubFriendRequest,
			Payload: protocol.EncodeClubFriendRequestAck(false, "", 0, "", protocol.ClubFriendErrNotFound),
		}}, nil
	}
	targetClub := protocol.SanitizeWireUTF8(resolved.clubName, 16)
	srv := w.socialServerID()
	now := time.Now().Unix()

	// Duplicate guard
	if store != nil && w.account > 0 {
		if existing, lerr := store.ListClubFriends(ctx, w.account); lerr == nil {
			for _, f := range existing {
				if strings.EqualFold(strings.TrimSpace(f.ClubName), targetClub) ||
					(resolved.name != "" && strings.EqualFold(strings.TrimSpace(f.CharName), strings.TrimSpace(resolved.name))) {
					return []outboundPacket{{
						Name:    "club_friend_request_ack",
						Kind:    1,
						ID:      protocol.CmdClubFriendRequest,
						Payload: protocol.EncodeClubFriendRequestAck(false, "", 0, "", protocol.ClubFriendErrDuplicate),
					}}, nil
				}
			}
		}
	}

	// Blacklist guard (online peer or offline DB recipient)
	if (resolved.onlineSession != nil && w.isBlacklistedBy(resolved.onlineSession, w.role.Name)) ||
		(store != nil && resolved.charID > 0 && store.IsBlacklisted(ctx, resolved.charID, w.role.Name)) {
		return []outboundPacket{{
			Name:    "club_friend_request_ack",
			Kind:    1,
			ID:      protocol.CmdClubFriendRequest,
			Payload: protocol.EncodeClubFriendRequestAck(false, "", 0, "", protocol.ClubFriendErrGeneric),
		}}, nil
	}

	// Real online player: handshake via NOTI 1365 (or auto-accept mutual pending request)
	if peer := resolved.onlineSession; peer != nil && peer != w && store != nil && w.account > 0 && peer.account > 0 {
		myClub := protocol.SanitizeWireUTF8(w.accountClubName(w.account, w.role.Name), 16)
		// Check if peer already sent a request to us
		if incoming, found, _ := store.RemoveClubFriendRequest(ctx, w.account, 0, targetClub); found {
			_, _, _ = store.RemoveClubFriendRequest(ctx, peer.account, 1, myClub)
			myEntry := storage.ClubFriendEntry{
				AccountID: peer.account,
				CharID:    peer.role.ID,
				CharName:  peer.role.Name,
				ClubName:  targetClub,
				ServerID:  srv,
				Job:       resolved.job,
				GrowType:  resolved.growType,
				Level:     resolved.level,
				GroupID:   groupID,
				Memo:      memo,
				AddedUnix: now,
			}
			_, _ = store.AddClubFriend(ctx, w.account, myEntry)
			var selfCS character.State
			_ = json.Unmarshal(w.role.State, &selfCS)
			selfLv := w.level
			if selfLv == 0 {
				selfLv = selfCS.Level
			}
			if selfLv == 0 {
				selfLv = 1
			}
			peerEntry := storage.ClubFriendEntry{
				AccountID: w.account,
				CharID:    w.role.ID,
				CharName:  w.role.Name,
				ClubName:  myClub,
				ServerID:  peer.socialServerID(),
				Job:       w.role.Profession,
				GrowType:  selfCS.Advancement,
				Level:     selfLv,
				GroupID:   incoming.GroupID,
				Memo:      incoming.Memo,
				AddedUnix: now,
			}
			_, _ = store.AddClubFriend(ctx, peer.account, peerEntry)
			out := []outboundPacket{
				{Name: "club_friend_request_ack", Kind: 1, ID: protocol.CmdClubFriendRequest, Payload: protocol.EncodeClubFriendRequestAck(true, targetClub, groupID, memo, 0)},
				{Name: "club_friend_list_noti", Kind: 0, ID: protocol.NotiClubFriendList, Payload: protocol.EncodeClubFriendListNoti([]protocol.ClubFriendRow{w.resolveClubFriendRow(myEntry)})},
			}
			out = append(out, w.clubFriendRequestsNotiPacket(ctx, w.account)...)
			peerOut := []outboundPacket{
				{Name: "club_friend_list_noti", Kind: 0, ID: protocol.NotiClubFriendList, Payload: protocol.EncodeClubFriendListNoti([]protocol.ClubFriendRow{w.selfClubFriendRowFor(incoming.GroupID, incoming.Memo, true)})},
			}
			peerOut = append(peerOut, peer.clubFriendRequestsNotiPacket(ctx, peer.account)...)
			w.worldHub().pushPackets(peer, peerOut)
			return out, nil
		}
		_ = store.UpsertClubFriendRequest(ctx, w.account, storage.ClubFriendRequestEntry{
			Direction:   1,
			AccountID:   peer.account,
			CharID:      peer.role.ID,
			CharName:    peer.role.Name,
			ClubName:    targetClub,
			Message:     greeting,
			GroupID:     groupID,
			Memo:        memo,
			CreatedUnix: now,
		})
		_ = store.UpsertClubFriendRequest(ctx, peer.account, storage.ClubFriendRequestEntry{
			Direction:   0,
			AccountID:   w.account,
			CharID:      w.role.ID,
			CharName:    w.role.Name,
			ClubName:    myClub,
			Message:     greeting,
			CreatedUnix: now,
		})
		out := []outboundPacket{{
			Name:    "club_friend_request_ack",
			Kind:    1,
			ID:      protocol.CmdClubFriendRequest,
			Payload: protocol.EncodeClubFriendRequestAck(true, targetClub, groupID, memo, 0),
		}}
		out = append(out, w.clubFriendRequestsNotiPacket(ctx, w.account)...)
		if peerPkts := peer.clubFriendRequestsNotiPacket(ctx, peer.account); len(peerPkts) > 0 {
			w.worldHub().pushPackets(peer, peerPkts)
		}
		return out, nil
	}

	// Town AI or offline DB character: immediately add to Explorer Club friends
	entry := storage.ClubFriendEntry{
		AccountID: resolved.accountID,
		CharID:    resolved.charID,
		CharName:  resolved.name,
		ClubName:  targetClub,
		ServerID:  srv,
		Job:       resolved.job,
		GrowType:  resolved.growType,
		Level:     resolved.level,
		GroupID:   groupID,
		IsAI:      resolved.isAI,
		Memo:      memo,
		AddedUnix: now,
	}
	if store != nil && w.account > 0 {
		if _, aerr := store.AddClubFriend(ctx, w.account, entry); aerr != nil {
			errCode := protocol.ClubFriendErrGeneric
			if errors.Is(aerr, storage.ErrSocialDuplicate) {
				errCode = protocol.ClubFriendErrDuplicate
			}
			return []outboundPacket{{
				Name:    "club_friend_request_ack",
				Kind:    1,
				ID:      protocol.CmdClubFriendRequest,
				Payload: protocol.EncodeClubFriendRequestAck(false, "", 0, "", errCode),
			}}, nil
		}
	}
	row := w.resolveClubFriendRow(entry)
	out := []outboundPacket{
		{Name: "club_friend_request_ack", Kind: 1, ID: protocol.CmdClubFriendRequest, Payload: protocol.EncodeClubFriendRequestAck(true, targetClub, groupID, memo, 0)},
		{Name: "club_friend_list_noti", Kind: 0, ID: protocol.NotiClubFriendList, Payload: protocol.EncodeClubFriendListNoti([]protocol.ClubFriendRow{row})},
	}
	if resolved.ai != nil {
		st := w.aiState()
		st.mu.Lock()
		if st.clubFriends == nil {
			st.clubFriends = make(map[uint16]string)
		}
		st.clubFriends[resolved.ai.ActorID] = resolved.ai.Name
		st.mu.Unlock()
		if msg, merr := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, resolved.ai.ActorID, srv, "已添加你为冒险团好友！", resolved.ai.Name); merr == nil {
			out = append(out, outboundPacket{Name: "club_friend_ai_whisper", Kind: 0, ID: protocol.NotiChat, Payload: msg})
		}
	}
	return out, nil
}

// handleClubFriendAccept handles CMD 1432 (0x598): accepts a pending Explorer Club friend request.
func (w *worldSession) handleClubFriendAccept(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeClubFriendAcceptRequest(p)
	if err != nil {
		return nil, err
	}
	targetClub := protocol.SanitizeWireUTF8(req.ClubName, 16)
	memo := protocol.SanitizeWireUTF8(req.Memo, 40)
	groupID := req.GroupID
	if groupID > 4 {
		groupID = 0
	}
	if targetClub == "" || w == nil || w.account <= 0 {
		return []outboundPacket{{
			Name:    "club_friend_accept_ack",
			Kind:    1,
			ID:      protocol.CmdClubFriendAccept,
			Payload: protocol.EncodeClubFriendAcceptAck(false, "", 0, "", protocol.ClubFriendErrNotFound),
		}}, nil
	}
	ctx := context.Background()
	store := w.socialStore()
	srv := w.socialServerID()
	now := time.Now().Unix()
	myClub := protocol.SanitizeWireUTF8(w.accountClubName(w.account, w.role.Name), 16)

	var senderReq storage.ClubFriendRequestEntry
	var hasReq bool
	if store != nil {
		incoming, found, _ := store.RemoveClubFriendRequest(ctx, w.account, 0, targetClub)
		if found {
			hasReq = true
			if incoming.AccountID > 0 {
				if sent, sfound, _ := store.RemoveClubFriendRequest(ctx, incoming.AccountID, 1, myClub); sfound {
					senderReq = sent
				}
			}
			resolved := w.resolveSocialTargetByQuery(ctx, 0, targetClub)
			targetAccount := incoming.AccountID
			targetCharID := incoming.CharID
			targetCharName := incoming.CharName
			var targetJob, targetGrow, targetLv byte = 0, 0, 1
			var isAI bool
			if resolved.found {
				if resolved.accountID > 0 {
					targetAccount = resolved.accountID
				}
				if resolved.charID != 0 {
					targetCharID = resolved.charID
				}
				if resolved.name != "" {
					targetCharName = resolved.name
				}
				targetJob = resolved.job
				targetGrow = resolved.growType
				targetLv = resolved.level
				isAI = resolved.isAI
			}
			myEntry := storage.ClubFriendEntry{
				AccountID: targetAccount,
				CharID:    targetCharID,
				CharName:  targetCharName,
				ClubName:  targetClub,
				ServerID:  srv,
				Job:       targetJob,
				GrowType:  targetGrow,
				Level:     targetLv,
				GroupID:   groupID,
				IsAI:      isAI,
				Memo:      memo,
				AddedUnix: now,
			}
			_, _ = store.AddClubFriend(ctx, w.account, myEntry)
			var peerEntry storage.ClubFriendEntry
			if targetAccount > 0 {
				var selfCS character.State
				_ = json.Unmarshal(w.role.State, &selfCS)
				selfLv := w.level
				if selfLv == 0 {
					selfLv = selfCS.Level
				}
				if selfLv == 0 {
					selfLv = 1
				}
				peerEntry = storage.ClubFriendEntry{
					AccountID: w.account,
					CharID:    w.role.ID,
					CharName:  w.role.Name,
					ClubName:  myClub,
					ServerID:  srv,
					Job:       w.role.Profession,
					GrowType:  selfCS.Advancement,
					Level:     selfLv,
					GroupID:   senderReq.GroupID,
					Memo:      senderReq.Memo,
					AddedUnix: now,
				}
				_, _ = store.AddClubFriend(ctx, targetAccount, peerEntry)
			}
			out := []outboundPacket{
				{Name: "club_friend_accept_ack", Kind: 1, ID: protocol.CmdClubFriendAccept, Payload: protocol.EncodeClubFriendAcceptAck(true, targetClub, groupID, memo, 0)},
				{Name: "club_friend_list_noti", Kind: 0, ID: protocol.NotiClubFriendList, Payload: protocol.EncodeClubFriendListNoti([]protocol.ClubFriendRow{w.resolveClubFriendRow(myEntry)})},
			}
			out = append(out, w.clubFriendRequestsNotiPacket(ctx, w.account)...)
			if targetAccount > 0 && w.hub != nil {
				for _, peer := range w.hub.AllOnlinePeers(w) {
					if peer != nil && peer.account == targetAccount {
						peerOut := []outboundPacket{{
							Name:    "club_friend_list_noti",
							Kind:    0,
							ID:      protocol.NotiClubFriendList,
							Payload: protocol.EncodeClubFriendListNoti([]protocol.ClubFriendRow{w.selfClubFriendRowFor(peerEntry.GroupID, peerEntry.Memo, true)}),
						}}
						peerOut = append(peerOut, peer.clubFriendRequestsNotiPacket(ctx, peer.account)...)
						w.hub.pushPackets(peer, peerOut)
						break
					}
				}
			}
			return out, nil
		}
	}
	if !hasReq {
		return []outboundPacket{{
			Name:    "club_friend_accept_ack",
			Kind:    1,
			ID:      protocol.CmdClubFriendAccept,
			Payload: protocol.EncodeClubFriendAcceptAck(false, "", 0, "", protocol.ClubFriendErrNotFound),
		}}, nil
	}
	return nil, nil
}

// handleClubFriendDelete handles CMD 1433 (0x599): removes an Explorer Club friend mutually and pushes NOTI 1366.
func (w *worldSession) handleClubFriendDelete(p []byte) ([]outboundPacket, error) {
	rawClub, err := protocol.DecodeClubFriendDeleteRequest(p)
	if err != nil {
		return nil, err
	}
	targetClub := protocol.SanitizeWireUTF8(rawClub, 16)
	if targetClub == "" || w == nil || w.account <= 0 {
		return []outboundPacket{{
			Name:    "club_friend_delete_ack",
			Kind:    1,
			ID:      protocol.CmdClubFriendDelete,
			Payload: protocol.EncodeClubFriendDeleteAck(false, "", protocol.ClubFriendErrNotFound),
		}}, nil
	}
	ctx := context.Background()
	store := w.socialStore()
	myClub := protocol.SanitizeWireUTF8(w.accountClubName(w.account, w.role.Name), 16)
	var peerAccount int64
	if store != nil {
		if list, lerr := store.ListClubFriends(ctx, w.account); lerr == nil {
			for _, f := range list {
				if strings.EqualFold(strings.TrimSpace(f.ClubName), targetClub) ||
					strings.EqualFold(strings.TrimSpace(f.CharName), targetClub) {
					peerAccount = f.AccountID
					if f.ClubName != "" {
						targetClub = f.ClubName
					}
					break
				}
			}
		}
		_, _ = store.RemoveClubFriend(ctx, w.account, targetClub)
		if peerAccount > 0 && myClub != "" {
			_, _ = store.RemoveClubFriend(ctx, peerAccount, myClub)
		}
	}
	st := w.aiState()
	st.mu.Lock()
	for id, name := range st.clubFriends {
		if strings.EqualFold(strings.TrimSpace(name), targetClub) ||
			strings.EqualFold(protocol.SanitizeWireUTF8(name+"Club", 16), targetClub) {
			delete(st.clubFriends, id)
		}
	}
	st.mu.Unlock()
	if peerAccount > 0 && w.hub != nil && myClub != "" {
		for _, peer := range w.hub.AllOnlinePeers(w) {
			if peer != nil && peer.account == peerAccount {
				w.hub.pushPackets(peer, []outboundPacket{{
					Name:    "club_friend_remove_noti",
					Kind:    0,
					ID:      protocol.NotiClubFriendRemove,
					Payload: protocol.EncodeClubFriendRemoveNoti(myClub),
				}})
				break
			}
		}
	}
	return []outboundPacket{
		{Name: "club_friend_delete_ack", Kind: 1, ID: protocol.CmdClubFriendDelete, Payload: protocol.EncodeClubFriendDeleteAck(true, targetClub, 0)},
		{Name: "club_friend_remove_noti", Kind: 0, ID: protocol.NotiClubFriendRemove, Payload: protocol.EncodeClubFriendRemoveNoti(targetClub)},
	}, nil
}

// handleClubFriendRequestRespond handles CMD 1434 (0x59a): declines received (4) or cancels sent (5) friend request.
func (w *worldSession) handleClubFriendRequestRespond(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeClubFriendRespondRequest(p)
	if err != nil {
		return nil, err
	}
	targetClub := protocol.SanitizeWireUTF8(req.ClubName, 16)
	if targetClub == "" || w == nil || w.account <= 0 {
		return []outboundPacket{{
			Name:    "club_friend_respond_ack",
			Kind:    1,
			ID:      protocol.CmdClubFriendRequestRespond,
			Payload: protocol.EncodeClubFriendRespondAck(false, req.Action, "", protocol.ClubFriendErrNotFound),
		}}, nil
	}
	ctx := context.Background()
	store := w.socialStore()
	myClub := protocol.SanitizeWireUTF8(w.accountClubName(w.account, w.role.Name), 16)
	var peerAccount int64
	if store != nil {
		var selfDir, peerDir byte
		switch req.Action {
		case 4: // decline received
			selfDir, peerDir = 0, 1
		case 5: // cancel sent
			selfDir, peerDir = 1, 0
		default:
			selfDir, peerDir = 0, 1
		}
		if rm, found, _ := store.RemoveClubFriendRequest(ctx, w.account, selfDir, targetClub); found {
			peerAccount = rm.AccountID
			if peerAccount > 0 && myClub != "" {
				_, _, _ = store.RemoveClubFriendRequest(ctx, peerAccount, peerDir, myClub)
			}
		}
	}
	out := []outboundPacket{{
		Name:    "club_friend_respond_ack",
		Kind:    1,
		ID:      protocol.CmdClubFriendRequestRespond,
		Payload: protocol.EncodeClubFriendRespondAck(true, req.Action, targetClub, 0),
	}}
	out = append(out, w.clubFriendRequestsNotiPacket(ctx, w.account)...)
	if peerAccount > 0 && w.hub != nil {
		for _, peer := range w.hub.AllOnlinePeers(w) {
			if peer != nil && peer.account == peerAccount {
				if peerPkts := peer.clubFriendRequestsNotiPacket(ctx, peer.account); len(peerPkts) > 0 {
					w.hub.pushPackets(peer, peerPkts)
				}
				break
			}
		}
	}
	return out, nil
}

// handleClubFriendUpdate handles CMD 1435 (0x59b): updates groupID and memo for an Explorer Club friend.
func (w *worldSession) handleClubFriendUpdate(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeClubFriendUpdateRequest(p)
	if err != nil {
		return nil, err
	}
	targetClub := protocol.SanitizeWireUTF8(req.ClubName, 16)
	memo := protocol.SanitizeWireUTF8(req.Memo, 40)
	groupID := req.GroupID
	if groupID > 4 {
		groupID = 0
	}
	if store := w.socialStore(); store != nil && w != nil && w.account > 0 {
		updated, found, uerr := store.UpdateClubFriend(context.Background(), w.account, targetClub, groupID, memo)
		if uerr != nil || !found {
			return []outboundPacket{{
				Name:    "club_friend_update_ack",
				Kind:    1,
				ID:      protocol.CmdClubFriendUpdate,
				Payload: protocol.EncodeClubFriendUpdateAck(false, "", "", 0, protocol.ClubFriendErrNotFound),
			}}, nil
		}
		if updated.ClubName != "" {
			targetClub = updated.ClubName
		}
	}
	return []outboundPacket{{
		Name:    "club_friend_update_ack",
		Kind:    1,
		ID:      protocol.CmdClubFriendUpdate,
		Payload: protocol.EncodeClubFriendUpdateAck(true, targetClub, memo, groupID, 0),
	}}, nil
}

// handleClubFriendAction handles CMD 1437 (0x59d): quick-action ack for Social window.
func (w *worldSession) handleClubFriendAction(p []byte) ([]outboundPacket, error) {
	if _, err := protocol.DecodeClubFriendActionRequest(p); err != nil {
		return nil, err
	}
	return []outboundPacket{{
		Name:    "club_friend_action_ack",
		Kind:    1,
		ID:      protocol.CmdClubFriendAction,
		Payload: protocol.EncodeClubFriendActionAck(true, 0),
	}}, nil
}

// handleClubFriendWhisper handles CMD 1530 (0x5fa): whispers to an Explorer Club friend by club name.
func (w *worldSession) handleClubFriendWhisper(p []byte) ([]outboundPacket, error) {
	targetClub, msg, err := protocol.DecodeClubFriendWhisperRequest(p)
	if err != nil {
		return nil, err
	}
	if w == nil || w.role.WireID == 0 {
		return nil, nil
	}
	srvID := w.socialServerID()
	var out []outboundPacket
	if echo, eerr := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, w.role.WireID, srvID, msg, w.role.Name); eerr == nil {
		out = append(out, outboundPacket{Name: "club_whisper_echo", Kind: 0, ID: protocol.NotiChat, Payload: echo})
		resolved := w.resolveSocialTargetByQuery(context.Background(), 0, targetClub)
		if peer := resolved.onlineSession; peer != nil && peer != w {
			if !w.isBlacklistedBy(peer, w.role.Name) && !w.isBlacklistedBy(w, peer.role.Name) {
				w.worldHub().pushPackets(peer, []outboundPacket{{Name: "club_whisper_peer", Kind: 0, ID: protocol.NotiChat, Payload: echo}})
			}
			return out, nil
		}
		if resolved.ai != nil {
			if reply, rerr := protocol.EncodeChatNoti(protocol.ChatTypeWhisper, resolved.ai.ActorID, srvID, aiReplyText(resolved.ai, msg), resolved.ai.Name); rerr == nil {
				out = append(out, outboundPacket{Name: "club_whisper_ai_reply", Kind: 0, ID: protocol.NotiChat, Payload: reply})
			}
		}
	}
	return out, nil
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
