package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

// guildContentDef mirrors entries from Script.inner.pvf etc/guild.etc [guild contents list].
type guildContentDef struct {
	Type     byte
	Param    int32
	Days     int32
	Kind     byte
	ItemID   uint32
	Cost     uint32
	AddCoins uint32
	AddCap   uint16
}

var guildContentsTable = map[uint32]guildContentDef{
	1:  {Type: 5, Param: 169, Days: -1, ItemID: 10150602, Cost: 36000},
	2:  {Type: 3, Param: 167, Days: 1, ItemID: 10149667, Cost: 200},
	3:  {Type: 1, Param: 10, Days: 1, ItemID: 10149666, Cost: 200},
	4:  {Type: 2, Param: -1, Days: 1, ItemID: 10149665, Cost: 200},
	5:  {Type: 3, Param: 167, Days: 7, ItemID: 10149667, Cost: 1400},
	6:  {Type: 1, Param: 10, Days: 7, ItemID: 10149666, Cost: 1400},
	7:  {Type: 2, Param: -1, Days: 7, ItemID: 10149665, Cost: 1400},
	8:  {Type: 3, Param: 167, Days: 30, ItemID: 10149667, Cost: 6000},
	9:  {Type: 1, Param: 10, Days: 30, ItemID: 10149666, Cost: 6000},
	10: {Type: 2, Param: -1, Days: 30, ItemID: 10149665, Cost: 6000},
	11: {Type: 4, Param: 16, Days: -1, ItemID: 10149668, Cost: 10000, AddCap: 16},
	12: {Type: 4, Param: 8, Days: -1, ItemID: 10150915, Cost: 5000, AddCap: 8},
	13: {Type: 7, Param: 10, Days: 9999, ItemID: 10153534, Cost: 300, AddCoins: 10},
	14: {Type: 7, Param: 100, Days: 9999, ItemID: 10153535, Cost: 2850, AddCoins: 100},
	15: {Type: 7, Param: 1000, Days: 9999, ItemID: 10153536, Cost: 27000, AddCoins: 1000},
	16: {Type: 6, Param: 500, Days: -1, ItemID: 10153531, Cost: 100000},
	17: {Type: 6, Param: 700, Days: -1, ItemID: 10153532, Cost: 200000},
	18: {Type: 6, Param: 1000, Days: -1, ItemID: 10153533, Cost: 500000},
	25: {Type: 10, Param: 10310216, Days: -1, Kind: 2, ItemID: 10310216, Cost: 3000},
	26: {Type: 10, Param: 10310211, Days: -1, Kind: 2, ItemID: 10310211, Cost: 3500},
	27: {Type: 10, Param: 10310212, Days: -1, Kind: 2, ItemID: 10310212, Cost: 3500},
	28: {Type: 10, Param: 10310213, Days: -1, Kind: 2, ItemID: 10310213, Cost: 4200},
	29: {Type: 10, Param: 10310214, Days: -1, Kind: 2, ItemID: 10310214, Cost: 4200},
	30: {Type: 10, Param: 10310215, Days: -1, Kind: 2, ItemID: 10310215, Cost: 4200},
}

func isGuildCommand(id uint16) bool {
	switch id {
	case protocol.CmdGuildMemberList,
		protocol.CmdCallGuildCreateRight,
		protocol.CmdCallGuildLevelUp,
		protocol.CmdGuildInfo,
		protocol.CmdRequestGuildEnter,
		protocol.CmdGuildMemberSecede,
		protocol.CmdCallMemberList,
		protocol.CmdGuildMemberNaming,
		protocol.CmdSetSubGuildMaster,
		protocol.CmdGuildMemberListNext,
		protocol.CmdGuildAllMemberList,
		protocol.CmdGuildAllMemberListNext,
		protocol.CmdCallGuildInvite,
		protocol.CmdReplyGuildInvite,
		protocol.CmdReqGuildSecede,
		protocol.CmdNotifyMessageToGuild,
		protocol.CmdGuildMasterDelegate,
		protocol.CmdCheckGuildNameDouble,
		protocol.CmdCheckGuildAddressDouble,
		protocol.CmdOpenGuildCreateWindow,
		protocol.CmdChangeGuildName,
		protocol.CmdWriteGuildMemberMemo,
		protocol.CmdCheckCreateGuildAgit,
		protocol.CmdCreateGuildAgit,
		protocol.CmdDeleteGuildAgit,
		protocol.CmdUpgradeGuildAgit,
		protocol.CmdGuildCargoPushItem,
		protocol.CmdGuildCargoPopItem,
		protocol.CmdGuildCargoMoveItem,
		protocol.CmdGuildCargo,
		protocol.CmdGuildCargoHistory,
		protocol.CmdUpgradeGuildCargo,
		protocol.CmdBreakGuild,
		protocol.CmdRefreshGuildInfo,
		protocol.CmdOpenGuildBoard,
		protocol.CmdWriteGuildBoard,
		protocol.CmdDeleteGuildBoardText,
		protocol.CmdRefreshGuildBoard,
		protocol.CmdDonateGuildFund,
		protocol.CmdCheckJoinGuild,
		protocol.CmdRequestJoinGuild,
		protocol.CmdCancelJoinGuild,
		protocol.CmdApproveJoinGuild,
		protocol.CmdDenyJoinGuild,
		protocol.CmdGuildJoinList,
		protocol.CmdGuildAttendanceInfo,
		protocol.CmdJoinGuildInfo,
		protocol.CmdCheckGuildCreatePromoteMsg,
		protocol.CmdModifyGuildPromoteMsg,
		protocol.CmdRequestGuildCreatePermit,
		protocol.CmdReplyGuildCreatePermit,
		protocol.CmdCancelGuildCreate,
		protocol.CmdReqGuildInfoOfMyChars,
		protocol.CmdReqGuildSearchForJoin,
		protocol.CmdTodayGuildAttendanceDetail,
		protocol.CmdReqGuildMileageHistory,
		protocol.CmdChangeGuildGrade,
		protocol.CmdChangeGuildGradeName,
		protocol.CmdBuyGuildContents,
		protocol.CmdReqRecommendGuild,
		protocol.CmdChangeGuildMark,
		protocol.CmdGuildContributeHistory,
		protocol.CmdSetGuildRecommendChannel,
		protocol.CmdSetGuildFlagAura,
		protocol.CmdGuildModeChangeChn,
		protocol.CmdContractOfGuild,
		protocol.CmdSearchGuildList,
		protocol.CmdRequestAccountGuildList,
		protocol.CmdGuildAllMemberGrade,
		protocol.CmdGuildAllMemberGradeNext,
		protocol.CmdGetJoinedGuildRankingInfo,
		protocol.CmdSearchGuildRanking,
		protocol.CmdGetGuildMemberRankingScore,
		protocol.CmdCheckGuildMember,
		protocol.CmdGuildUpgradePopupInfo:
		return true
	}
	return false
}

func (w *worldSession) guildStore() *storage.Store {
	if w != nil && w.characters != nil && w.characters.Store != nil {
		return w.characters.Store
	}
	if w != nil && w.service != nil && w.service.Store != nil {
		return w.service.Store
	}
	return nil
}

func (w *worldSession) currentGuildMemberSnapshot() storage.GuildMember {
	var cs character.State
	_ = json.Unmarshal(w.role.State, &cs)
	lv := w.level
	if lv == 0 {
		lv = cs.Level
	}
	if lv == 0 {
		lv = 1
	}
	return storage.GuildMember{
		CharID:        w.role.ID,
		AccountID:     w.account,
		Name:          w.role.Name,
		Job:           w.role.Profession,
		GrowType:      cs.Advancement,
		SecGrow:       cs.Awakening,
		Level:         lv,
		Online:        true,
		LastLoginUnix: uint32(time.Now().Unix()),
	}
}

func buildGuildInfoWire(g storage.Guild, myGrade byte) protocol.GuildInfoWire {
	now := uint32(time.Now().Unix())
	active := make([]protocol.GuildActiveContentWire, 0, len(g.ActiveContents))
	for _, c := range g.ActiveContents {
		if c.ExpireUnix == 0 || c.ExpireUnix > now {
			active = append(active, protocol.GuildActiveContentWire{
				Type:       c.Type,
				ID:         c.ID,
				Flag:       c.Flag,
				ExpireUnix: c.ExpireUnix,
			})
		}
	}
	var hasEmblem byte
	if g.Mark != 0 {
		hasEmblem = 1
	}
	return protocol.GuildInfoWire{
		Name:             g.Name,
		Level:            g.Level,
		SubLevel:         g.SubLevel,
		MaxMembers:       g.MaxMembers,
		MaxGrade:         6,
		Notice:           g.Notice,
		MyGrade:          myGrade,
		HasEmblem:        hasEmblem,
		Mark:             g.Mark,
		Fund:             g.Fund,
		PromoteMsg:       g.PromoteMsg,
		RecommendChannel: g.RecommendChannel,
		MasterName:       g.MasterName(),
		GradePerms:       g.GradePerms,
		GradeNames:       g.GradeNames,
		ActiveContents:   active,
		Mileage:          g.Mileage,
		JoinMode:         g.JoinMode,
		ExpCur:           g.Exp,
		ExpMax:           g.ExpMax(),
		FlagAura1:        g.FlagAura1,
		FlagAura2:        g.FlagAura2,
		GuildSpec:        g.GuildSpec,
		RecommendChByte:  byte(g.RecommendChannel),
		ScoreOrFund:      g.Score,
		CreateUnix:       g.CreateUnix,
	}
}

func (w *worldSession) guildStatusPackets(g storage.Guild, m storage.GuildMember) []outboundPacket {
	return []outboundPacket{
		{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
		{Name: "guild_member_info_noti", Kind: 0, ID: protocol.NotiGuildMemberInfo, Payload: protocol.EncodeGuildMemberInfoNoti(m.Grade)},
		{Name: "guild_member_coin_noti", Kind: 0, ID: protocol.NotiGuildMemberCoin, Payload: protocol.EncodeGuildMemberCoinNoti(m.Coins)},
	}
}

func (w *worldSession) guildUserInfoRefreshPacket() []outboundPacket {
	if w == nil || w.characters == nil || w.role.ID == 0 {
		return nil
	}
	basic, err := w.characters.EntryBasicProbeWithDisguise(w.role, w.channelCtx, w.disguiseType, w.disguiseIndex)
	if err != nil || len(basic) == 0 {
		return nil
	}
	return []outboundPacket{{Name: "guild_userinfo_basic_sync", Kind: 0, ID: 2, Payload: basic}}
}

func (w *worldSession) guildCargoRows(g storage.Guild) [][protocol.CurrentItemRecordSize]byte {
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(g.Cargo))
	for _, it := range g.Cargo {
		if it.Template == 0 {
			continue
		}
		if len(it.EquipJSON) > 0 && string(it.EquipJSON) != "null" {
			var eq inventory.BagEquipment
			if err := json.Unmarshal(it.EquipJSON, &eq); err == nil && eq.Template != 0 {
				eq.Slot = it.Slot
				rows = append(rows, inventory.EquipmentRow(eq))
				continue
			}
		}
		amt := it.Amount
		if amt == 0 {
			amt = 1
		}
		rows = append(rows, protocol.OrdinaryItem(it.Slot, it.Template, amt))
	}
	return rows
}

func isGuildMaster(m storage.GuildMember) bool {
	return m.Grade == 0
}

func isGuildOfficer(m storage.GuildMember) bool {
	return m.Grade <= 1
}

func canGuildManageMembers(g storage.Guild, m storage.GuildMember) bool {
	return m.Grade <= 2
}

func canGuildUseCargoPop(g storage.Guild, m storage.GuildMember) bool {
	return m.Grade <= 3
}

func (w *worldSession) guildEquipSlotRange() [2]uint16 {
	if w != nil && w.loot != nil && w.loot.BagRules.EquipmentSlots[0] != 0 && w.loot.BagRules.EquipmentSlots[1] >= w.loot.BagRules.EquipmentSlots[0] {
		return w.loot.BagRules.EquipmentSlots
	}
	return [2]uint16{9, 64}
}

func (w *worldSession) broadcastGuildPeers(g storage.Guild, pkts []outboundPacket) {
	if w == nil || w.hub == nil || len(pkts) == 0 {
		return
	}
	memberChars := make(map[int64]bool, len(g.Members))
	for _, gm := range g.Members {
		if !gm.IsAI && gm.CharID > 0 {
			memberChars[gm.CharID] = true
		}
	}
	for _, peer := range w.hub.AllOnlinePeers(w) {
		if memberChars[peer.role.ID] {
			w.hub.pushPackets(peer, pkts)
		}
	}
}

func (w *worldSession) guildEntryPackets() []outboundPacket {
	st := w.guildStore()
	if st == nil || w.role.ID == 0 {
		return nil
	}
	ctx := context.Background()
	_ = st.EnsureDefaultAIGuilds(ctx)
	snap := w.currentGuildMemberSnapshot()
	day := time.Now().Format("2006-01-02")
	if g, m, ok, err := st.UpdateMemberSnapshot(ctx, w.role.ID, snap.Name, snap.Job, snap.GrowType, snap.SecGrow, snap.Level, true, day); err == nil && ok {
		w.broadcastGuildPeers(g, []outboundPacket{{
			Name:    "guild_member_login_noti",
			Kind:    0,
			ID:      protocol.NotiGuildMemberLoginOut,
			Payload: protocol.EncodeGuildMemberLoginOutNoti(1, w.socialServerID(), byte(w.socialChannelID()), 0, w.role.Name),
		}})
		out := w.guildStatusPackets(g, m)
		if len(g.RecentChat) > 0 {
			out = append(out, outboundPacket{Name: "guild_prev_chat_noti", Kind: 0, ID: protocol.NotiPrevGuildChat, Payload: protocol.EncodePrevGuildChatNoti(g.RecentChat)})
		}
		return out
	}
	if pg, ok, err := st.PendingJoinGuildForChar(ctx, w.role.ID); err == nil && ok {
		return []outboundPacket{{
			Name:    "guild_join_pending_noti",
			Kind:    0,
			ID:      protocol.NotiJoinGuildInfo,
			Payload: protocol.EncodeJoinGuildInfoNoti(true, pg.ID, pg.Name, pg.MasterName(), uint32(len(pg.Members)), uint32(pg.Level), pg.JoinMode, pg.PromoteMsg),
		}}
	}
	return nil
}

func (w *worldSession) onGuildDisconnect(ctx context.Context) {
	st := w.guildStore()
	if st == nil || w.role.ID == 0 {
		return
	}
	snap := w.currentGuildMemberSnapshot()
	day := time.Now().Format("2006-01-02")
	if g, _, ok, err := st.UpdateMemberSnapshot(ctx, w.role.ID, snap.Name, snap.Job, snap.GrowType, snap.SecGrow, snap.Level, false, day); err == nil && ok {
		w.broadcastGuildPeers(g, []outboundPacket{{
			Name:    "guild_member_logout_noti",
			Kind:    0,
			ID:      protocol.NotiGuildMemberLoginOut,
			Payload: protocol.EncodeGuildMemberLoginOutNoti(0, w.socialServerID(), byte(w.socialChannelID()), 0, w.role.Name),
		}})
	}
}

func (w *worldSession) onGuildDungeonClear(ctx context.Context) []outboundPacket {
	st := w.guildStore()
	if st == nil || w.role.ID == 0 {
		return nil
	}
	g, m, ok, err := st.AddGuildDungeonReward(ctx, w.role.ID, 10, 100, 10)
	if err != nil || !ok {
		return nil
	}
	return []outboundPacket{
		{Name: "guild_dungeon_coin_noti", Kind: 0, ID: protocol.NotiGuildMemberCoin, Payload: protocol.EncodeGuildMemberCoinNoti(m.Coins)},
		{Name: "guild_dungeon_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
	}
}

func (w *worldSession) onGuildChatMessage(srvID byte, message string) []outboundPacket {
	st := w.guildStore()
	if st == nil || w.role.ID == 0 {
		return nil
	}
	ctx := context.Background()
	g, _, ok, err := st.GetGuildByChar(ctx, w.role.ID)
	if err != nil || !ok {
		return nil
	}
	line := fmt.Sprintf("[%s] %s", w.role.Name, message)
	g.RecentChat = append(g.RecentChat, line)
	var aiReply *storage.GuildMember
	for i := range g.Members {
		if g.Members[i].IsAI && g.Members[i].Online {
			aiReply = &g.Members[i]
			break
		}
	}
	var out []outboundPacket
	if w.hub != nil {
		memberChars := make(map[int64]bool, len(g.Members))
		for _, gm := range g.Members {
			if !gm.IsAI {
				memberChars[gm.CharID] = true
			}
		}
		if echo, err := protocol.EncodeChatNoti(protocol.ChatTypeGuild, w.role.WireID, srvID, message, w.role.Name); err == nil {
			for _, peer := range w.hub.AllOnlinePeers(w) {
				if memberChars[peer.role.ID] && !w.isBlacklistedBy(peer, w.role.Name) {
					w.hub.pushPackets(peer, []outboundPacket{{Name: "chat_peer_guild", Kind: 0, ID: protocol.NotiChat, Payload: echo}})
				}
			}
		}
	}
	if aiReply != nil {
		replyText := fmt.Sprintf("收到！(%s Lv.%d)", aiReply.Name, aiReply.Level)
		low := strings.ToLower(strings.TrimSpace(message))
		switch {
		case strings.Contains(low, "hi") || strings.Contains(low, "hello") || strings.Contains(low, "hey") ||
			strings.Contains(low, "你好") || strings.Contains(low, "哈喽") || strings.Contains(low, "在吗"):
			replyText = fmt.Sprintf("欢迎 %s 来到 %s！", w.role.Name, g.Name)
		case strings.Contains(low, "dungeon") || strings.Contains(low, "party") || strings.Contains(low, "run") ||
			strings.Contains(low, "组队") || strings.Contains(low, "刷图") || strings.Contains(low, "打团") || strings.Contains(low, "副本"):
			replyText = "算我一个，随时可以开图！"
		}
		g.RecentChat = append(g.RecentChat, fmt.Sprintf("[%s] %s", aiReply.Name, replyText))
		actorID := uint16(30000 + (uint32(aiReply.CharID) & 0x0fff))
		if noti, err := protocol.EncodeChatNoti(protocol.ChatTypeGuild, actorID, srvID, replyText, aiReply.Name); err == nil {
			out = append(out, outboundPacket{Name: "chat_ai_guild_reply", Kind: 0, ID: protocol.NotiChat, Payload: noti})
		}
	}
	if len(g.RecentChat) > 20 {
		g.RecentChat = g.RecentChat[len(g.RecentChat)-20:]
	}
	_ = st.SaveGuild(ctx, g)
	return out
}

func (w *worldSession) mutateGuildBag(ctx context.Context, eventKey string, fn func(*inventory.Bag) error) ([]outboundPacket, error) {
	if w == nil || w.characters == nil || w.role.ID == 0 {
		return nil, errors.New("character storage unavailable")
	}
	saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "guild", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, err := inventory.ReadBag(cur.State)
		if err != nil {
			return nil, nil, err
		}
		if err := fn(&bag); err != nil {
			return nil, nil, err
		}
		nextState, err := inventory.SaveBag(cur.State, bag)
		if err != nil {
			return nil, nil, err
		}
		receipt, _ := json.Marshal(map[string]any{"event": eventKey})
		return nextState, receipt, nil
	})
	if err != nil {
		return nil, err
	}
	if !applied {
		return nil, nil
	}
	saved.WireID = w.role.WireID
	w.role = saved
	bag, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, nil
	}
	upd, err := protocol.US224InventoryUpdate(bag.Rows())
	if err != nil {
		return nil, nil
	}
	return []outboundPacket{{Name: "guild_inventory_sync", Kind: 0, ID: 14, Payload: upd}}, nil
}

func (w *worldSession) handleGuildCommand(cmdID uint16, p []byte) ([]outboundPacket, error) {
	st := w.guildStore()
	if st == nil || w.role.ID == 0 {
		return []outboundPacket{{Name: "guild_ack_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
	}
	ctx := context.Background()
	_ = st.EnsureDefaultAIGuilds(ctx)

	switch cmdID {
	// --- Creation flow ---
	case protocol.CmdOpenGuildCreateWindow, protocol.CmdCallGuildCreateRight, protocol.CmdReplyGuildCreatePermit, protocol.CmdCancelGuildCreate:
		if cmdID == protocol.CmdCancelGuildCreate {
			w.pendingGuildName = ""
			w.pendingGuildPromote = ""
		}
		return []outboundPacket{{Name: "guild_create_step_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil

	case protocol.CmdCheckGuildNameDouble:
		name, _, err := protocol.ReadGuildString(p)
		if err != nil || strings.TrimSpace(name) == "" {
			return []outboundPacket{{Name: "guild_name_check_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x6a)}}, nil
		}
		if _, exists, _ := st.GetGuildByName(ctx, name); exists {
			return []outboundPacket{{Name: "guild_name_check_dup", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x6a)}}, nil
		}
		w.pendingGuildName = strings.TrimSpace(name)
		return []outboundPacket{{Name: "guild_name_check_ok", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil

	case protocol.CmdCheckGuildAddressDouble:
		return []outboundPacket{{Name: "guild_addr_check_ok", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil

	case protocol.CmdCheckGuildCreatePromoteMsg:
		if msg, _, err := protocol.ReadGuildString(p); err == nil {
			w.pendingGuildPromote = strings.TrimSpace(msg)
		}
		return []outboundPacket{{Name: "guild_promote_check_ok", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil

	case protocol.CmdRequestGuildCreatePermit:
		// CMD 733 sender (0x1449e39c0): u8 flag + str promoteMsg
		promote := w.pendingGuildPromote
		if len(p) >= 5 {
			if msg, _, err := protocol.ReadGuildString(p[1:]); err == nil && strings.TrimSpace(msg) != "" {
				promote = strings.TrimSpace(msg)
			}
		}
		name := strings.TrimSpace(w.pendingGuildName)
		if name == "" {
			name = fmt.Sprintf("%sGuild", w.role.Name)
		}
		if _, _, inGuild, _ := st.GetGuildByChar(ctx, w.role.ID); inGuild {
			return []outboundPacket{{Name: "guild_create_already", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x03)}}, nil
		}
		if _, exists, _ := st.GetGuildByName(ctx, name); exists {
			return []outboundPacket{{Name: "guild_create_dup", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x6a)}}, nil
		}
		// Deduct 300,000 gold (per etc/guild.etc [guild create cost]).
		var invPkts []outboundPacket
		if w.characters != nil {
			var err error
			invPkts, err = w.mutateGuildBag(ctx, fmt.Sprintf("guild:create:%d:%d", w.role.ID, time.Now().UnixNano()), func(bag *inventory.Bag) error {
				if bag.Gold < storage.GuildCreateCostGold {
					return errors.New("insufficient gold")
				}
				bag.Gold -= storage.GuildCreateCostGold
				return nil
			})
			if err != nil {
				return []outboundPacket{{Name: "guild_create_no_gold", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x05)}}, nil
			}
		}
		g, err := st.CreateGuild(ctx, w.currentGuildMemberSnapshot(), name, promote)
		if err != nil {
			// Refund gold if guild creation unexpectedly failed.
			if w.characters != nil {
				_, _ = w.mutateGuildBag(ctx, fmt.Sprintf("guild:create-refund:%d:%d", w.role.ID, time.Now().UnixNano()), func(bag *inventory.Bag) error {
					bag.Gold += storage.GuildCreateCostGold
					return nil
				})
			}
			return []outboundPacket{{Name: "guild_create_fail", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		w.pendingGuildName = ""
		w.pendingGuildPromote = ""
		_, m := g.FindMember(w.role.ID)
		out := []outboundPacket{
			{Name: "guild_create_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			{Name: "guild_create_noti", Kind: 0, ID: protocol.NotiGuildCreate, Payload: protocol.EncodeGuildCreateNoti(g.ID, g.Name)},
		}
		out = append(out, invPkts...)
		out = append(out, w.guildUserInfoRefreshPacket()...)
		if m != nil {
			out = append(out, w.guildStatusPackets(g, *m)...)
		}
		return out, nil

	// --- Info / Refresh ---
	case protocol.CmdGuildInfo, protocol.CmdRefreshGuildInfo, protocol.CmdRequestGuildEnter:
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			if cmdID == protocol.CmdRequestGuildEnter {
				return []outboundPacket{{Name: "guild_enter_ack_none", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
			}
			return []outboundPacket{{Name: "guild_info_none", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil
		}
		out := w.guildStatusPackets(g, m)
		if cmdID == protocol.CmdRequestGuildEnter {
			out = append([]outboundPacket{{Name: "guild_enter_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeRequestGuildEnterAck(w.socialChannelID(), g.ID, g.Name)}}, out...)
		}
		return out, nil

	// --- Browse / Search / Recommend / MyChars ---
	case protocol.CmdSearchGuildList:
		all := st.ListGuilds(ctx)
		var mode byte = 1
		var page byte
		var query string
		if len(p) >= 1 {
			mode = p[0]
			switch mode {
			case 0:
				if q, _, err := protocol.ReadGuildString(p[1:]); err == nil {
					query = strings.ToLower(strings.TrimSpace(q))
				}
			case 2:
				if len(p) >= 6 {
					page = byte(binary.LittleEndian.Uint32(p[1:5]))
				}
			}
		}
		rows := make([]protocol.GuildSearchRowWire, 0, len(all))
		for _, g := range all {
			if query != "" && !strings.Contains(strings.ToLower(g.Name), query) && !strings.Contains(strings.ToLower(g.PromoteMsg), query) {
				continue
			}
			rows = append(rows, protocol.GuildSearchRowWire{
				GuildID:     g.ID,
				Level:       g.Level,
				Mark:        g.Mark,
				MemberCount: uint16(len(g.Members)),
				JoinMode:    uint32(g.JoinMode),
				Name:        g.Name,
				MasterName:  g.MasterName(),
				PromoteMsg:  g.PromoteMsg,
				Score:       g.Score,
			})
		}
		return []outboundPacket{{Name: "guild_search_list_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeSearchGuildListAck(uint32(len(rows)), page, rows)}}, nil

	case protocol.CmdReqGuildSearchForJoin:
		var query string
		if q, _, err := protocol.ReadGuildString(p); err == nil {
			query = strings.ToLower(strings.TrimSpace(q))
		}
		all := st.ListGuilds(ctx)
		for _, g := range all {
			if query == "" || strings.Contains(strings.ToLower(g.Name), query) {
				var weeklyVisitors uint32
				for _, gm := range g.Members {
					if gm.Online || gm.WeekPoint > 0 {
						weeklyVisitors++
					}
				}
				if weeklyVisitors < uint32(len(g.Members)) {
					weeklyVisitors = uint32(len(g.Members))
				}
				maxMembers := uint32(g.MaxMembers)
				if maxMembers == 0 {
					maxMembers = uint32(storage.GuildDefaultMaxMember)
				}
				createUnix := uint64(g.CreateUnix)
				if createUnix == 0 {
					createUnix = uint64(time.Now().Unix())
				}
				return []outboundPacket{{
					Name: "guild_search_join_ack", Kind: 1, ID: cmdID,
					Payload: protocol.EncodeGuildSearchForJoinAck(protocol.GuildSearchDetailWire{
						GuildID:        g.ID,
						Name:           g.Name,
						MemberCount:    uint16(len(g.Members)),
						PromoteMsg:     g.PromoteMsg,
						WeeklyVisitors: weeklyVisitors,
						MasterName:     g.MasterName(),
						Level:          g.Level,
						Mark:           g.Mark,
						CreateUnix:     createUnix,
						MaxMembers:     maxMembers,
					}),
				}}, nil
			}
		}
		return []outboundPacket{{Name: "guild_search_join_miss", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil

	case protocol.CmdReqRecommendGuild:
		all := st.ListGuilds(ctx)
		rows := make([]protocol.GuildRecommendRowWire, 0, len(all))
		for _, g := range all {
			rows = append(rows, protocol.GuildRecommendRowWire{GuildID: g.ID, Name: g.Name, PromoteMsg: g.PromoteMsg})
			if len(rows) >= 10 {
				break
			}
		}
		return []outboundPacket{{Name: "guild_recommend_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeRecommendGuildAck(rows)}}, nil

	case protocol.CmdReqGuildInfoOfMyChars:
		list := st.ListAccountGuilds(ctx, w.account)
		rows := make([]protocol.MyCharGuildRowWire, 0, len(list))
		for _, r := range list {
			rows = append(rows, protocol.MyCharGuildRowWire{CharName: r.CharName, GuildName: r.GuildName, Grade: r.Grade})
		}
		return []outboundPacket{{Name: "guild_my_chars_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildInfoOfMyCharsAck(rows)}}, nil

	case protocol.CmdRequestAccountGuildList:
		guilds, chars := st.ListAccountGuildDetails(ctx, w.account)
		guildRows := make([]protocol.GuildSearchRowWire, 0, len(guilds))
		for _, g := range guilds {
			guildRows = append(guildRows, protocol.GuildSearchRowWire{
				GuildID:     g.ID,
				Level:       g.Level,
				Mark:        g.Mark,
				MemberCount: uint16(len(g.Members)),
				JoinMode:    uint32(g.JoinMode),
				Name:        g.Name,
				MasterName:  g.MasterName(),
				PromoteMsg:  g.PromoteMsg,
			})
		}
		charRows := make([]protocol.AccountGuildCharRowWire, 0, len(chars))
		for _, c := range chars {
			charRows = append(charRows, protocol.AccountGuildCharRowWire{
				GuildID:  c.GuildID,
				CharName: c.CharName,
			})
		}
		return []outboundPacket{{Name: "guild_account_list_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeAccountGuildListAck(guildRows, charRows)}}, nil

	// --- Join / Pending / Approve / Deny / Invite ---
	case protocol.CmdCheckJoinGuild:
		var guildID uint32
		if len(p) >= 4 {
			guildID = binary.LittleEndian.Uint32(p[:4])
		}
		g, ok, _ := st.GetGuild(ctx, guildID)
		if !ok {
			return []outboundPacket{{Name: "guild_check_join_miss", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		return []outboundPacket{{
			Name: "guild_check_join_ack", Kind: 1, ID: cmdID,
			Payload: protocol.EncodeCheckJoinGuildAck(g.Name, g.MasterName(), uint32(len(g.Members)), uint32(g.Level), g.JoinMode),
		}}, nil

	case protocol.CmdRequestJoinGuild:
		if len(p) < 4 {
			return []outboundPacket{{Name: "guild_join_bad", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		guildID := binary.LittleEndian.Uint32(p[:4])
		intro := ""
		if len(p) >= 8 {
			if s, _, err := protocol.ReadGuildString(p[4:]); err == nil {
				intro = strings.TrimSpace(s)
			}
		}
		target, ok, _ := st.GetGuild(ctx, guildID)
		if !ok {
			return []outboundPacket{{Name: "guild_join_missing", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if _, _, inGuild, _ := st.GetGuildByChar(ctx, w.role.ID); inGuild {
			return []outboundPacket{{Name: "guild_join_already", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x03)}}, nil
		}
		if target.JoinMode == 0 || target.IsAI {
			snap := w.currentGuildMemberSnapshot()
			snap.Grade = 4
			joined, err := st.JoinGuild(ctx, target.ID, snap)
			if err != nil {
				return []outboundPacket{{Name: "guild_join_fail", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
			}
			_, m := joined.FindMember(w.role.ID)
			enterNoti := outboundPacket{Name: "guild_enter_noti", Kind: 0, ID: protocol.NotiGuildEnter, Payload: protocol.EncodeGuildEnterNoti(joined.ID, uint32(w.role.ID), joined.Name, w.role.Name)}
			w.broadcastGuildPeers(joined, []outboundPacket{enterNoti})
			out := []outboundPacket{
				{Name: "guild_join_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeRequestJoinGuildAck(joined.ID, joined.Name, joined.MasterName(), uint32(joined.Level), joined.JoinMode)},
				enterNoti,
			}
			out = append(out, w.guildUserInfoRefreshPacket()...)
			if m != nil {
				out = append(out, w.guildStatusPackets(joined, *m)...)
			}
			return out, nil
		}
		snap := w.currentGuildMemberSnapshot()
		_, _ = st.AddJoinRequest(ctx, target.ID, storage.GuildJoinRequest{
			CharID:      w.role.ID,
			AccountID:   w.account,
			CharName:    snap.Name,
			Job:         snap.Job,
			GrowType:    snap.GrowType,
			SecGrow:     snap.SecGrow,
			Level:       snap.Level,
			Intro:       intro,
			RequestUnix: uint32(time.Now().Unix()),
			ServerID:    w.socialServerID(),
			Online:      true,
		})
		return []outboundPacket{
			{Name: "guild_join_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeRequestJoinGuildAck(target.ID, target.Name, target.MasterName(), uint32(target.Level), target.JoinMode)},
			{Name: "guild_join_pending_noti", Kind: 0, ID: protocol.NotiJoinGuildInfo, Payload: protocol.EncodeJoinGuildInfoNoti(true, target.ID, target.Name, target.MasterName(), uint32(len(target.Members)), uint32(target.Level), target.JoinMode, target.PromoteMsg)},
		}, nil

	case protocol.CmdCancelJoinGuild:
		var guildID uint32
		if len(p) >= 4 {
			guildID = binary.LittleEndian.Uint32(p[:4])
		}
		if guildID == 0 {
			if pg, ok, _ := st.PendingJoinGuildForChar(ctx, w.role.ID); ok {
				guildID = pg.ID
			}
		}
		if guildID > 0 {
			_, _, _, _ = st.RemoveJoinRequest(ctx, guildID, w.role.ID)
		}
		return []outboundPacket{
			{Name: "guild_cancel_join_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeCancelJoinGuildAck(guildID)},
			{Name: "guild_join_pending_clear", Kind: 0, ID: protocol.NotiJoinGuildInfo, Payload: protocol.EncodeJoinGuildInfoNoti(false, 0, "", "", 0, 0, 0, "")},
		}, nil

	case protocol.CmdJoinGuildInfo:
		if pg, ok, _ := st.PendingJoinGuildForChar(ctx, w.role.ID); ok {
			return []outboundPacket{
				{Name: "guild_join_info_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
				{Name: "guild_join_pending_noti", Kind: 0, ID: protocol.NotiJoinGuildInfo, Payload: protocol.EncodeJoinGuildInfoNoti(true, pg.ID, pg.Name, pg.MasterName(), uint32(len(pg.Members)), uint32(pg.Level), pg.JoinMode, pg.PromoteMsg)},
			}, nil
		}
		return []outboundPacket{
			{Name: "guild_join_info_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			{Name: "guild_join_pending_clear", Kind: 0, ID: protocol.NotiJoinGuildInfo, Payload: protocol.EncodeJoinGuildInfoNoti(false, 0, "", "", 0, 0, 0, "")},
		}, nil

	case protocol.CmdGuildJoinList:
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		var rows []protocol.GuildJoinApplicantWire
		if ok {
			rows = make([]protocol.GuildJoinApplicantWire, 0, len(g.JoinRequests))
			for _, r := range g.JoinRequests {
				var online byte
				if r.Online {
					online = 1
				}
				rows = append(rows, protocol.GuildJoinApplicantWire{
					CharID:      uint32(r.CharID),
					CharName:    r.CharName,
					Job:         r.Job,
					GrowType:    r.GrowType,
					Level:       r.Level,
					SecGrow:     r.SecGrow,
					Intro:       r.Intro,
					RequestUnix: r.RequestUnix,
					ServerID:    r.ServerID,
					Online:      online,
				})
			}
		}
		return []outboundPacket{{Name: "guild_join_list_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildJoinListAck(rows)}}, nil

	case protocol.CmdApproveJoinGuild:
		if len(p) < 4 {
			return []outboundPacket{{Name: "guild_approve_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		charID := int64(binary.LittleEndian.Uint32(p[:4]))
		var srvID byte = w.socialServerID()
		if len(p) >= 5 {
			srvID = p[4]
		}
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_approve_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !canGuildManageMembers(g, m) {
			return []outboundPacket{{Name: "guild_approve_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		_, req, found, _ := st.RemoveJoinRequest(ctx, g.ID, charID)
		if found {
			joined, err := st.JoinGuild(ctx, g.ID, storage.GuildMember{
				CharID:    req.CharID,
				AccountID: req.AccountID,
				Name:      req.CharName,
				Job:       req.Job,
				GrowType:  req.GrowType,
				SecGrow:   req.SecGrow,
				Level:     req.Level,
				Grade:     4,
				Online:    req.Online,
			})
			if err == nil {
				enterNoti := outboundPacket{Name: "guild_enter_noti", Kind: 0, ID: protocol.NotiGuildEnter, Payload: protocol.EncodeGuildEnterNoti(joined.ID, uint32(charID), joined.Name, req.CharName)}
				w.broadcastGuildPeers(joined, []outboundPacket{enterNoti})
				if w.hub != nil {
					if target := w.hub.LookupByCharID(charID); target != nil && target != w {
						var tpkts []outboundPacket
						tpkts = append(tpkts, enterNoti)
						tpkts = append(tpkts, target.guildUserInfoRefreshPacket()...)
						if _, tm := joined.FindMember(charID); tm != nil {
							tpkts = append(tpkts, target.guildStatusPackets(joined, *tm)...)
						}
						w.hub.pushPackets(target, tpkts)
					}
				}
				return []outboundPacket{
					{Name: "guild_approve_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeApproveJoinGuildAck(uint32(charID), srvID)},
					enterNoti,
				}, nil
			}
		}
		return []outboundPacket{{Name: "guild_approve_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeApproveJoinGuildAck(uint32(charID), srvID)}}, nil

	case protocol.CmdDenyJoinGuild:
		if len(p) < 4 {
			return []outboundPacket{{Name: "guild_deny_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		charID := int64(binary.LittleEndian.Uint32(p[:4]))
		var srvID byte = w.socialServerID()
		if len(p) >= 5 {
			srvID = p[4]
		}
		charName := ""
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_deny_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !canGuildManageMembers(g, m) {
			return []outboundPacket{{Name: "guild_deny_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		if _, req, found, _ := st.RemoveJoinRequest(ctx, g.ID, charID); found {
			charName = req.CharName
		}
		return []outboundPacket{{Name: "guild_deny_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeDenyJoinGuildAck(uint32(charID), srvID, charName)}}, nil

	case protocol.CmdCallGuildInvite:
		// Sender 0x144b4f9a0: u8 serverID + str targetName
		if len(p) < 5 {
			return []outboundPacket{{Name: "guild_invite_bad", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		targetName, _, err := protocol.ReadGuildString(p[1:])
		if err != nil {
			return []outboundPacket{{Name: "guild_invite_bad", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_invite_noguild", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !canGuildManageMembers(g, m) {
			return []outboundPacket{{Name: "guild_invite_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		// 1. Real online player invite via worldHub + NOTI 147
		if target := w.worldHub().LookupByName(targetName); target != nil && target != w {
			if w.isBlacklistedBy(target, w.role.Name) {
				return []outboundPacket{{Name: "guild_invite_blocked", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
			}
			if _, _, inGuild, _ := st.GetGuildByChar(ctx, target.role.ID); inGuild {
				return []outboundPacket{{Name: "guild_invite_already", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x03)}}, nil
			}
			w.worldHub().SetPendingGuildInvite(target.role.ID, pendingGuildInvite{
				GuildID:      g.ID,
				CallerCharID: w.role.ID,
				CallerActor:  w.role.WireID,
				CallerName:   w.role.Name,
			})
			clubName := w.accountClubName(w.account, w.role.Name)
			noti147 := protocol.EncodeCallGuildInviteNoti(g.ID, g.Name, w.role.Name, g.PromoteMsg, uint16(len(g.Members)), uint32(w.role.ID), clubName, uint32(g.Level), g.Mark)
			w.worldHub().pushPackets(target, []outboundPacket{{
				Name:    "guild_invite_noti",
				Kind:    0,
				ID:      protocol.NotiCallGuildInviteToInvited,
				Payload: noti147,
			}})
			return []outboundPacket{{Name: "guild_invite_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil
		}
		// 2. Town AI fallback
		ai, aiOK := w.lookupTownAIByName(targetName)
		if !aiOK || ai == nil {
			return []outboundPacket{{Name: "guild_invite_notfound", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x04)}}, nil
		}
		aiCharID := int64(-100000 - int64(ai.ActorID))
		if _, existing := g.FindMember(aiCharID); existing == nil {
			joined, jerr := st.JoinGuild(ctx, g.ID, storage.GuildMember{
				CharID:        aiCharID,
				Name:          ai.Name,
				Job:           ai.Profession,
				GrowType:      ai.Advancement,
				Level:         ai.Level,
				Grade:         4,
				Online:        true,
				IsAI:          true,
				LastLoginUnix: uint32(time.Now().Unix()),
			})
			if jerr == nil {
				g = joined
			}
		}
		enterNoti := outboundPacket{Name: "guild_enter_noti", Kind: 0, ID: protocol.NotiGuildEnter, Payload: protocol.EncodeGuildEnterNoti(g.ID, uint32(aiCharID), g.Name, ai.Name)}
		w.broadcastGuildPeers(g, []outboundPacket{enterNoti})
		out := []outboundPacket{
			{Name: "guild_invite_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			enterNoti,
			{Name: "guild_member_info_noti", Kind: 0, ID: protocol.NotiGuildMemberInfo, Payload: protocol.EncodeGuildMemberInfoNoti(m.Grade)},
		}
		if msg, merr := protocol.EncodeChatNoti(protocol.ChatTypeGuild, ai.ActorID, w.socialServerID(), fmt.Sprintf("感谢邀请我加入 %s！", g.Name), ai.Name); merr == nil {
			out = append(out, outboundPacket{Name: "guild_invite_ai_greet", Kind: 0, ID: protocol.NotiChat, Payload: msg})
		}
		return out, nil

	case protocol.CmdReplyGuildInvite:
		inv, ok := w.worldHub().TakePendingGuildInvite(w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_reply_invite_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil
		}
		if len(p) > 0 && p[0] == 0 {
			if inv.CallerCharID > 0 && w.hub != nil {
				if caller := w.hub.LookupByCharID(inv.CallerCharID); caller != nil && caller != w {
					w.hub.pushPackets(caller, []outboundPacket{{
						Name:    "guild_reply_invite_caller_noti",
						Kind:    0,
						ID:      protocol.NotiReplyGuildInviteToCaller,
						Payload: protocol.EncodeReplyGuildInviteToCallerNoti(0, w.role.Name),
					}})
				}
			}
			return []outboundPacket{{Name: "guild_reply_invite_decline", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil
		}
		snap := w.currentGuildMemberSnapshot()
		snap.Grade = 4
		joined, err := st.JoinGuild(ctx, inv.GuildID, snap)
		if err != nil {
			return []outboundPacket{{Name: "guild_reply_invite_fail", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if inv.CallerCharID > 0 && w.hub != nil {
			if caller := w.hub.LookupByCharID(inv.CallerCharID); caller != nil && caller != w {
				w.hub.pushPackets(caller, []outboundPacket{{
					Name:    "guild_reply_invite_caller_noti",
					Kind:    0,
					ID:      protocol.NotiReplyGuildInviteToCaller,
					Payload: protocol.EncodeReplyGuildInviteToCallerNoti(1, w.role.Name),
				}})
			}
		}
		enterNoti := outboundPacket{Name: "guild_enter_noti", Kind: 0, ID: protocol.NotiGuildEnter, Payload: protocol.EncodeGuildEnterNoti(joined.ID, uint32(w.role.ID), joined.Name, w.role.Name)}
		w.broadcastGuildPeers(joined, []outboundPacket{enterNoti})
		out := []outboundPacket{
			{Name: "guild_reply_invite_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			enterNoti,
		}
		out = append(out, w.guildUserInfoRefreshPacket()...)
		if _, m := joined.FindMember(w.role.ID); m != nil {
			out = append(out, w.guildStatusPackets(joined, *m)...)
		}
		return out, nil

	// --- Member lists & grades ---
	case protocol.CmdGuildAllMemberList, protocol.CmdGuildAllMemberListNext, protocol.CmdGuildMemberList, protocol.CmdGuildMemberListNext, protocol.CmdCallMemberList:
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_members_empty", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildAllMemberListAck(0, "", 100, nil)}}, nil
		}
		rows := make([]protocol.GuildMemberRowWire, 0, len(g.Members))
		srv := w.socialServerID()
		ch := w.socialChannelID()
		for _, mm := range g.Members {
			var online byte
			memberCh := ch
			if mm.Online {
				online = 1
				if !mm.IsAI && mm.CharID > 0 && w.hub != nil {
					if peer := w.hub.LookupByCharID(mm.CharID); peer != nil {
						memberCh = peer.socialChannelID()
					}
				}
			}
			rows = append(rows, protocol.GuildMemberRowWire{
				CharID:        uint32(mm.CharID),
				CharName:      mm.Name,
				GradeName:     g.GradeName(mm.Grade),
				ChannelID:     memberCh,
				ServerID:      srv,
				Online:        online,
				Job:           mm.Job,
				GrowType:      mm.GrowType,
				Level:         mm.Level,
				LastLoginUnix: mm.LastLoginUnix,
				Grade:         mm.Grade,
				Memo:          mm.Memo,
				SecGrow:       mm.SecGrow,
				TotalPoint:    mm.TotalPoint,
				WeekPoint:     mm.WeekPoint,
				TodayPoint:    mm.TodayPoint,
			})
		}
		return []outboundPacket{{Name: "guild_members_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildAllMemberListAck(g.ID, g.MasterName(), g.MaxMembers, rows)}}, nil

	case protocol.CmdGuildAllMemberGrade, protocol.CmdGuildAllMemberGradeNext:
		is1447 := cmdID == protocol.CmdGuildAllMemberGrade
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_grades_empty", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildAllMemberGradeAck(is1447, 0, 0, nil)}}, nil
		}
		rows := make([]protocol.GuildMemberGradeRowWire, 0, len(g.Members))
		srv := w.socialServerID()
		for _, mm := range g.Members {
			var online byte
			if mm.Online {
				online = 1
			}
			rows = append(rows, protocol.GuildMemberGradeRowWire{
				ServerID: srv,
				CharName: mm.Name,
				Grade:    mm.Grade,
				Job:      mm.Job,
				Online:   online,
			})
		}
		return []outboundPacket{{Name: "guild_grades_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildAllMemberGradeAck(is1447, g.ID, uint16(len(rows)), rows)}}, nil

	// --- Rankings ---
	case protocol.CmdSearchGuildRanking:
		var rankType byte = 1
		if len(p) >= 1 {
			rankType = p[0]
		}
		all := st.ListGuilds(ctx)
		var myGuildID uint32
		if mg, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID); ok {
			myGuildID = mg.ID
		}
		rows := make([]protocol.GuildRankingEntryWire, 0, len(all))
		for i, g := range all {
			var isMine byte
			if myGuildID != 0 && g.ID == myGuildID {
				isMine = 1
			}
			rows = append(rows, protocol.GuildRankingEntryWire{
				GuildID:     g.ID,
				Rank:        uint32(i + 1),
				Score:       g.Score,
				IsMyGuild:   isMine,
				Level:       uint32(g.Level),
				MasterName:  g.MasterName(),
				GuildName:   g.Name,
				MemberCount: uint16(len(g.Members)),
			})
		}
		return []outboundPacket{{Name: "guild_ranking_search_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildRankingSearchAck(rankType, 1, rows)}}, nil

	case protocol.CmdGetJoinedGuildRankingInfo:
		mg, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_joined_ranking_none", Kind: 1, ID: cmdID, Payload: protocol.EncodeJoinedGuildRankingAck(0, 0, 0)}}, nil
		}
		all := st.ListGuilds(ctx)
		rank := uint32(1)
		for i, g := range all {
			if g.ID == mg.ID {
				rank = uint32(i + 1)
				break
			}
		}
		return []outboundPacket{{Name: "guild_joined_ranking_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeJoinedGuildRankingAck(mg.ID, rank, mg.Score)}}, nil

	case protocol.CmdGetGuildMemberRankingScore:
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_member_score_none", Kind: 1, ID: cmdID, Payload: protocol.EncodeMemberRankingScoreAck(0, 0, 0)}}, nil
		}
		// If client supplied a member name after u32 + u8, return that member's score.
		if len(p) >= 9 {
			if name, _, err := protocol.ReadGuildString(p[5:]); err == nil && name != "" {
				if _, target := g.FindMemberByName(name); target != nil {
					m = *target
				}
			}
		}
		return []outboundPacket{{Name: "guild_member_score_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeMemberRankingScoreAck(m.TotalPoint, m.WeekPoint, m.TodayPoint)}}, nil

	// --- Management (Notice, Memo, Promote, Grade, GradeName, Mark, Rename, Leave, Disband) ---
	case protocol.CmdNotifyMessageToGuild:
		notice, _, err := protocol.ReadGuildString(p)
		if err != nil {
			return []outboundPacket{{Name: "guild_notice_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_notice_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !isGuildOfficer(m) {
			return []outboundPacket{{Name: "guild_notice_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		g.Notice = strings.TrimSpace(notice)
		_ = st.SaveGuild(ctx, g)
		noticeNoti := outboundPacket{Name: "guild_notice_noti", Kind: 0, ID: protocol.NotiGuildMessageToMember, Payload: protocol.EncodeGuildNoticeNoti(g.Notice)}
		w.broadcastGuildPeers(g, []outboundPacket{noticeNoti})
		return []outboundPacket{
			{Name: "guild_notice_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			noticeNoti,
			{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
		}, nil

	case protocol.CmdWriteGuildMemberMemo:
		memo, _, err := protocol.ReadGuildString(p)
		if err != nil {
			return []outboundPacket{{Name: "guild_memo_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_memo_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if idx, _ := g.FindMember(w.role.ID); idx >= 0 {
			g.Members[idx].Memo = strings.TrimSpace(memo)
			_ = st.SaveGuild(ctx, g)
		}
		return []outboundPacket{
			{Name: "guild_memo_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			{Name: "guild_memo_noti", Kind: 0, ID: protocol.NotiGuildMemberMemo, Payload: protocol.EncodeGuildMemberMemoNoti(w.role.Name, strings.TrimSpace(memo))},
		}, nil

	case protocol.CmdModifyGuildPromoteMsg:
		// Sender 0x1412f5536: u32 guildID + str promoteMsg + u8 joinMode + u32 recCh + u8 flag
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_promote_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !isGuildOfficer(m) {
			return []outboundPacket{{Name: "guild_promote_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		if len(p) >= 8 {
			if msg, rest, err := protocol.ReadGuildString(p[4:]); err == nil {
				g.PromoteMsg = strings.TrimSpace(msg)
				if len(rest) >= 1 {
					g.JoinMode = rest[0]
				}
				if len(rest) >= 5 {
					g.RecommendChannel = uint16(binary.LittleEndian.Uint32(rest[1:5]))
				}
			}
		}
		_ = st.SaveGuild(ctx, g)
		return []outboundPacket{
			{Name: "guild_promote_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
		}, nil

	case protocol.CmdChangeGuildGrade, protocol.CmdSetSubGuildMaster, protocol.CmdGuildMasterDelegate, protocol.CmdGuildMemberNaming:
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_grade_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if cmdID == protocol.CmdGuildMasterDelegate {
			if !isGuildMaster(m) {
				return []outboundPacket{{Name: "guild_delegate_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
			}
			targetName, _, err := protocol.ReadGuildString(p)
			if err != nil {
				return []outboundPacket{{Name: "guild_delegate_bad", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
			}
			idx, _ := g.FindMemberByName(targetName)
			if idx < 0 {
				return []outboundPacket{{Name: "guild_delegate_miss", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x04)}}, nil
			}
			newMasterID := g.Members[idx].CharID
			newMasterName := g.Members[idx].Name
			for i := range g.Members {
				if g.Members[i].Grade == 0 {
					g.Members[i].Grade = 1
				}
			}
			g.Members[idx].Grade = 0
			_ = st.SaveGuild(ctx, g)
			if _, updated := g.FindMember(w.role.ID); updated != nil {
				m = *updated
			}
			delNoti := outboundPacket{Name: "guild_delegate_noti", Kind: 0, ID: protocol.NotiGuildMasterDelegate, Payload: protocol.EncodeGuildMasterDelegateNoti(newMasterName)}
			w.broadcastGuildPeers(g, []outboundPacket{delNoti})
			if w.hub != nil && newMasterID > 0 {
				if nm := w.hub.LookupByCharID(newMasterID); nm != nil && nm != w {
					w.hub.pushPackets(nm, []outboundPacket{
						{Name: "guild_grade_noti", Kind: 0, ID: protocol.NotiChangeGuildMemberGrade, Payload: protocol.EncodeGuildMemberGradeNoti(0)},
						{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, 0))},
					})
				}
			}
			return []outboundPacket{
				{Name: "guild_grade_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
				delNoti,
				{Name: "guild_grade_noti", Kind: 0, ID: protocol.NotiChangeGuildMemberGrade, Payload: protocol.EncodeGuildMemberGradeNoti(m.Grade)},
				{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
			}, nil
		}
		if cmdID == protocol.CmdSetSubGuildMaster {
			if !isGuildMaster(m) {
				return []outboundPacket{{Name: "guild_submaster_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
			}
			var targetGrade byte = 1
			var targetName string
			var targetCharID int64
			if len(p) >= 1 && p[0] > 0 && p[0] < 6 {
				targetGrade = p[0]
			}
			if len(p) >= 5 {
				if s, _, err := protocol.ReadGuildString(p[1:]); err == nil {
					targetName = strings.TrimSpace(s)
				}
			}
			if targetName != "" {
				idx, _ := g.FindMemberByName(targetName)
				if idx < 0 {
					return []outboundPacket{{Name: "guild_submaster_miss", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x04)}}, nil
				}
				if g.Members[idx].Grade == 0 {
					return []outboundPacket{{Name: "guild_submaster_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
				}
				g.Members[idx].Grade = targetGrade
				targetCharID = g.Members[idx].CharID
				targetName = g.Members[idx].Name
			}
			_ = st.SaveGuild(ctx, g)
			if w.hub != nil && targetCharID > 0 {
				if tp := w.hub.LookupByCharID(targetCharID); tp != nil && tp != w {
					w.hub.pushPackets(tp, []outboundPacket{
						{Name: "guild_grade_noti", Kind: 0, ID: protocol.NotiChangeGuildMemberGrade, Payload: protocol.EncodeGuildMemberGradeNoti(targetGrade)},
						{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, targetGrade))},
					})
				}
			}
			return []outboundPacket{
				{Name: "guild_submaster_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeSetSubGuildMasterAck(1, targetGrade, targetName, targetGrade)},
				{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
			}, nil
		}
		if cmdID == protocol.CmdChangeGuildGrade {
			if !isGuildOfficer(m) {
				return []outboundPacket{{Name: "guild_grade_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
			}
			var newGrade byte = m.Grade
			var targetCharID int64
			if len(p) >= 1 {
				cand := p[0]
				if cand == 0 || cand <= m.Grade || cand >= 6 {
					return []outboundPacket{{Name: "guild_grade_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
				}
				newGrade = cand
				if len(p) >= 5 {
					if targetName, _, err := protocol.ReadGuildString(p[1:]); err == nil {
						idx, _ := g.FindMemberByName(targetName)
						if idx < 0 {
							return []outboundPacket{{Name: "guild_grade_miss", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x04)}}, nil
						}
						if g.Members[idx].Grade <= m.Grade {
							return []outboundPacket{{Name: "guild_grade_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
						}
						g.Members[idx].Grade = newGrade
						targetCharID = g.Members[idx].CharID
					}
				}
			}
			_ = st.SaveGuild(ctx, g)
			if w.hub != nil && targetCharID > 0 {
				if tp := w.hub.LookupByCharID(targetCharID); tp != nil && tp != w {
					w.hub.pushPackets(tp, []outboundPacket{
						{Name: "guild_grade_noti", Kind: 0, ID: protocol.NotiChangeGuildMemberGrade, Payload: protocol.EncodeGuildMemberGradeNoti(newGrade)},
						{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, newGrade))},
					})
				}
			}
			return []outboundPacket{
				{Name: "guild_grade_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
				{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
			}, nil
		}
		if !isGuildOfficer(m) {
			return []outboundPacket{{Name: "guild_naming_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		return []outboundPacket{
			{Name: "guild_grade_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
		}, nil

	case protocol.CmdChangeGuildGradeName:
		// Sender 0x1449def88: u8 idx + str name
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok || len(p) < 5 {
			return []outboundPacket{{Name: "guild_gradename_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !isGuildOfficer(m) {
			return []outboundPacket{{Name: "guild_gradename_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		idx := p[0]
		if idx < 6 {
			if name, _, err := protocol.ReadGuildString(p[1:]); err == nil && strings.TrimSpace(name) != "" {
				g.GradeNames[idx] = strings.TrimSpace(name)
				_ = st.SaveGuild(ctx, g)
			}
		}
		return []outboundPacket{
			{Name: "guild_gradename_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
		}, nil

	case protocol.CmdChangeGuildName:
		newName, _, err := protocol.ReadGuildString(p)
		newName = strings.TrimSpace(newName)
		if err != nil || newName == "" {
			return []outboundPacket{{Name: "guild_rename_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x6a)}}, nil
		}
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_rename_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !isGuildMaster(m) {
			return []outboundPacket{{Name: "guild_rename_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		if existing, exists, _ := st.GetGuildByName(ctx, newName); exists && existing.ID != g.ID {
			return []outboundPacket{{Name: "guild_rename_dup", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x6a)}}, nil
		}
		g.Name = newName
		_ = st.SaveGuild(ctx, g)
		renameNoti := outboundPacket{Name: "guild_rename_noti", Kind: 0, ID: protocol.NotiChangeGuildNameToMembers, Payload: protocol.EncodeGuildRenameNoti(g.Name)}
		if w.hub != nil {
			for _, gm := range g.Members {
				if gm.IsAI || gm.CharID <= 0 || gm.CharID == w.role.ID {
					continue
				}
				if peer := w.hub.LookupByCharID(gm.CharID); peer != nil {
					ppkts := []outboundPacket{renameNoti}
					ppkts = append(ppkts, peer.guildUserInfoRefreshPacket()...)
					ppkts = append(ppkts, outboundPacket{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, gm.Grade))})
					w.hub.pushPackets(peer, ppkts)
				}
			}
		}
		out := []outboundPacket{
			{Name: "guild_rename_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			renameNoti,
		}
		out = append(out, w.guildUserInfoRefreshPacket()...)
		out = append(out, w.guildStatusPackets(g, m)...)
		return out, nil

	case protocol.CmdChangeGuildMark:
		// Sender 0x1412f2880: u32 mark
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_mark_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !isGuildOfficer(m) {
			return []outboundPacket{{Name: "guild_mark_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		if len(p) >= 4 {
			g.Mark = binary.LittleEndian.Uint32(p[:4])
		}
		_ = st.SaveGuild(ctx, g)
		markNoti := outboundPacket{Name: "guild_mark_noti", Kind: 0, ID: protocol.NotiGuildMarkChange, Payload: protocol.EncodeGuildMarkChangeNoti(g.ID)}
		if w.hub != nil {
			for _, gm := range g.Members {
				if gm.IsAI || gm.CharID <= 0 || gm.CharID == w.role.ID {
					continue
				}
				if peer := w.hub.LookupByCharID(gm.CharID); peer != nil {
					ppkts := []outboundPacket{markNoti}
					ppkts = append(ppkts, peer.guildUserInfoRefreshPacket()...)
					ppkts = append(ppkts, outboundPacket{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, gm.Grade))})
					w.hub.pushPackets(peer, ppkts)
				}
			}
		}
		out := []outboundPacket{
			{Name: "guild_mark_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			markNoti,
		}
		out = append(out, w.guildUserInfoRefreshPacket()...)
		out = append(out, w.guildStatusPackets(g, m)...)
		return out, nil

	case protocol.CmdSetGuildRecommendChannel:
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_rec_ch_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !isGuildOfficer(m) {
			return []outboundPacket{{Name: "guild_rec_ch_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		if len(p) >= 2 {
			g.RecommendChannel = binary.LittleEndian.Uint16(p[:2])
		} else {
			g.RecommendChannel = w.socialChannelID()
		}
		_ = st.SaveGuild(ctx, g)
		return []outboundPacket{
			{Name: "guild_rec_ch_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
		}, nil

	case protocol.CmdSetGuildFlagAura:
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_aura_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !isGuildOfficer(m) {
			return []outboundPacket{{Name: "guild_aura_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		if len(p) >= 4 {
			g.FlagAura1 = binary.LittleEndian.Uint32(p[:4])
		}
		if len(p) >= 8 {
			g.FlagAura2 = binary.LittleEndian.Uint32(p[4:8])
		}
		_ = st.SaveGuild(ctx, g)
		return []outboundPacket{
			{Name: "guild_aura_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
		}, nil

	case protocol.CmdGuildModeChangeChn:
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_mode_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if len(p) >= 7 {
			copy(g.ModeFlags[:], p[:7])
		}
		_ = st.SaveGuild(ctx, g)
		return []outboundPacket{{Name: "guild_mode_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildModeChangeAck(g.ModeFlags)}}, nil

	case protocol.CmdCheckGuildMember:
		return []outboundPacket{{Name: "guild_check_member_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil

	case protocol.CmdReqGuildSecede, protocol.CmdGuildMemberSecede:
		// Sender 0x143f25539: u8 reason + str targetName  OR  0x143f255b1: u8 reason + u32 0 (self)
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_secede_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		var reason byte
		targetID := w.role.ID
		targetName := w.role.Name
		targetGrade := m.Grade
		if len(p) >= 1 {
			reason = p[0]
		}
		if len(p) >= 5 {
			if name, _, err := protocol.ReadGuildString(p[1:]); err == nil && strings.TrimSpace(name) != "" {
				_, tm := g.FindMemberByName(name)
				if tm == nil {
					return []outboundPacket{{Name: "guild_secede_miss", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x04)}}, nil
				}
				targetID = tm.CharID
				targetName = tm.Name
				targetGrade = tm.Grade
			}
		}
		if targetID != w.role.ID {
			if !isGuildOfficer(m) || targetGrade <= m.Grade {
				return []outboundPacket{{Name: "guild_secede_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
			}
		} else if isGuildMaster(m) {
			otherReal := false
			for _, gm := range g.Members {
				if !gm.IsAI && gm.CharID != w.role.ID {
					otherReal = true
					break
				}
			}
			if otherReal {
				return []outboundPacket{{Name: "guild_secede_master_blocked", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
			}
		}
		guildName := g.Name
		guildID := g.ID
		updatedGuild, _, _, err := st.LeaveGuild(ctx, guildID, targetID)
		if err != nil {
			return []outboundPacket{{Name: "guild_secede_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		secedeNoti := outboundPacket{Name: "guild_secede_noti", Kind: 0, ID: protocol.NotiGuildSecede, Payload: protocol.EncodeGuildSecedeNoti(guildID, uint32(targetID), reason, guildName, targetName)}
		w.broadcastGuildPeers(updatedGuild, []outboundPacket{secedeNoti})
		out := []outboundPacket{
			{Name: "guild_secede_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildSecedeAck(reason, guildName, w.socialServerID(), targetName)},
			secedeNoti,
		}
		if targetID == w.role.ID {
			out = append(out, outboundPacket{Name: "guild_secede_user_noti", Kind: 0, ID: protocol.NotiGuildSecedeToUser, Payload: protocol.GuildAckOK()})
			out = append(out, w.guildUserInfoRefreshPacket()...)
		} else if w.hub != nil {
			if kicked := w.hub.LookupByCharID(targetID); kicked != nil && kicked != w {
				kpkts := []outboundPacket{
					secedeNoti,
					{Name: "guild_secede_user_noti", Kind: 0, ID: protocol.NotiGuildSecedeToUser, Payload: protocol.GuildAckOK()},
				}
				kpkts = append(kpkts, kicked.guildUserInfoRefreshPacket()...)
				w.hub.pushPackets(kicked, kpkts)
			}
		}
		return out, nil

	case protocol.CmdBreakGuild:
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_break_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !isGuildMaster(m) || g.IsAI {
			return []outboundPacket{{Name: "guild_break_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		snapshot := g
		if err := st.DeleteGuild(ctx, g.ID); err != nil {
			return []outboundPacket{{Name: "guild_break_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		dismissNoti := outboundPacket{Name: "guild_dismiss_noti", Kind: 0, ID: protocol.NotiGuildDismiss, Payload: protocol.GuildAckOK()}
		breakNoti := outboundPacket{Name: "guild_break_noti", Kind: 0, ID: protocol.NotiBreakGuild, Payload: protocol.GuildAckOK()}
		if w.hub != nil {
			for _, gm := range snapshot.Members {
				if gm.IsAI || gm.CharID <= 0 || gm.CharID == w.role.ID {
					continue
				}
				if peer := w.hub.LookupByCharID(gm.CharID); peer != nil {
					ppkts := []outboundPacket{dismissNoti, breakNoti}
					ppkts = append(ppkts, peer.guildUserInfoRefreshPacket()...)
					w.hub.pushPackets(peer, ppkts)
				}
			}
		}
		out := []outboundPacket{
			{Name: "guild_break_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			dismissNoti,
			breakNoti,
		}
		out = append(out, w.guildUserInfoRefreshPacket()...)
		return out, nil

	// --- Level up, Contents Shop, Donate, Attendance, Mileage, Contract ---
	case protocol.CmdCallGuildLevelUp:
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_lvup_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !isGuildOfficer(m) {
			return []outboundPacket{{Name: "guild_lvup_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		if g.Level >= storage.GuildMaxLevel {
			return []outboundPacket{{Name: "guild_lvup_max", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		needExp := g.ExpMax()
		costFund := uint32(g.Level) * 50000
		if g.Exp < needExp {
			return []outboundPacket{{Name: "guild_lvup_noexp", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if g.Fund < costFund {
			return []outboundPacket{{Name: "guild_lvup_nofund", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x05)}}, nil
		}
		g.Exp -= needExp
		g.Fund -= costFund
		g.Level++
		g.Score += 500
		_ = st.SaveGuild(ctx, g)
		if w.hub != nil {
			for _, gm := range g.Members {
				if gm.IsAI || gm.CharID <= 0 || gm.CharID == w.role.ID {
					continue
				}
				if peer := w.hub.LookupByCharID(gm.CharID); peer != nil {
					w.hub.pushPackets(peer, []outboundPacket{
						{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, gm.Grade))},
					})
				}
			}
		}
		return []outboundPacket{
			{Name: "guild_lvup_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
		}, nil

	case protocol.CmdBuyGuildContents:
		// Sender 0x14130fbe0: u32 contentID + str extra
		if len(p) < 4 {
			return []outboundPacket{{Name: "guild_buy_bad", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		contentID := binary.LittleEndian.Uint32(p[:4])
		def, valid := guildContentsTable[contentID]
		if !valid {
			return []outboundPacket{{Name: "guild_buy_invalid", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_buy_noguild", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		isGuildWide := def.Type == 1 || def.Type == 2 || def.Type == 3 || def.Type == 4 || def.Type == 5 || def.Type == 6
		if isGuildWide {
			if !isGuildOfficer(m) {
				return []outboundPacket{{Name: "guild_buy_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
			}
		} else if m.Grade > 4 {
			return []outboundPacket{{Name: "guild_buy_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		if g.Mileage < def.Cost {
			return []outboundPacket{{Name: "guild_buy_nomileage", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x07)}}, nil
		}
		now := uint32(time.Now().Unix())
		out := make([]outboundPacket, 0, 5)
		isBagItem := def.ItemID > 0 && def.Type != 1 && def.Type != 2 && def.Type != 3 && def.AddCoins == 0 && def.AddCap == 0
		if isBagItem && w.characters != nil && w.loot != nil {
			invPkts, ierr := w.mutateGuildBag(ctx, fmt.Sprintf("guild:buy:%d:%d:%d", w.role.ID, contentID, time.Now().UnixNano()), func(bag *inventory.Bag) error {
				local := catalog.LootCatalog{
					Source: w.loot.Catalog.Source,
					Items: map[uint32]catalog.LootItem{
						def.ItemID: localCatalogEntry(w.loot.Catalog, def.ItemID, 1),
					},
				}
				next, _, err := bag.Add(local, w.loot.BagRules, def.ItemID, 1)
				if err != nil {
					return err
				}
				*bag = next
				return nil
			})
			if ierr != nil {
				return []outboundPacket{{Name: "guild_buy_bagfull", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
			}
			out = append(out, invPkts...)
		}
		g.Mileage -= def.Cost
		storage.AppendMileageLog(&g, w.role.Name, 7, contentID, def.Cost)
		if def.AddCoins > 0 {
			if idx, _ := g.FindMember(w.role.ID); idx >= 0 {
				g.Members[idx].Coins += def.AddCoins
				m = g.Members[idx]
			}
			out = append(out, outboundPacket{Name: "guild_buy_coin_noti", Kind: 0, ID: protocol.NotiGuildMemberCoin, Payload: protocol.EncodeGuildMemberCoinNoti(m.Coins)})
		} else if def.AddCap > 0 {
			g.MaxMembers += def.AddCap
		} else if def.Type == 1 || def.Type == 2 || def.Type == 3 {
			addSec := uint32(0)
			if def.Days > 0 {
				addSec = uint32(def.Days) * 86400
			}
			merged := false
			for i := range g.ActiveContents {
				if g.ActiveContents[i].Type == def.Type {
					baseExp := now
					if g.ActiveContents[i].ExpireUnix > baseExp {
						baseExp = g.ActiveContents[i].ExpireUnix
					}
					g.ActiveContents[i].ID = contentID
					g.ActiveContents[i].Flag = 1
					if addSec > 0 {
						g.ActiveContents[i].ExpireUnix = baseExp + addSec
					} else {
						g.ActiveContents[i].ExpireUnix = 0
					}
					merged = true
					break
				}
			}
			if !merged {
				exp := uint32(0)
				if addSec > 0 {
					exp = now + addSec
				}
				g.ActiveContents = append(g.ActiveContents, storage.GuildActiveContent{
					Type:       def.Type,
					ID:         contentID,
					Flag:       1,
					ExpireUnix: exp,
				})
			}
		}
		_ = st.SaveGuild(ctx, g)
		res := []outboundPacket{
			{Name: "guild_buy_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeBuyGuildContentsAck(1, contentID)},
			{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
		}
		res = append(res, out...)
		return res, nil

	case protocol.CmdDonateGuildFund:
		amount := uint32(100000)
		if len(p) >= 4 {
			if v := binary.LittleEndian.Uint32(p[:4]); v > 0 {
				amount = v
			}
		}
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_donate_noguild", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		var invPkts []outboundPacket
		if w.characters != nil {
			var err error
			invPkts, err = w.mutateGuildBag(ctx, fmt.Sprintf("guild:donate:%d:%d", w.role.ID, time.Now().UnixNano()), func(bag *inventory.Bag) error {
				if bag.Gold < amount {
					return errors.New("insufficient gold")
				}
				bag.Gold -= amount
				return nil
			})
			if err != nil {
				return []outboundPacket{{Name: "guild_donate_nogold", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x05)}}, nil
			}
		}
		g.Fund += amount
		g.Mileage += 1000
		g.Score += 100
		storage.AppendMileageLog(&g, w.role.Name, 5, 0, 1000)
		if idx, _ := g.FindMember(w.role.ID); idx >= 0 {
			g.Members[idx].Coins += 20
			g.Members[idx].TotalPoint += 100
			g.Members[idx].WeekPoint += 100
			g.Members[idx].TodayPoint += 100
			m = g.Members[idx]
		}
		_ = st.SaveGuild(ctx, g)
		out := []outboundPacket{{Name: "guild_donate_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}
		out = append(out, invPkts...)
		out = append(out, w.guildStatusPackets(g, m)...)
		return out, nil

	case protocol.CmdGuildAttendanceInfo:
		return []outboundPacket{{Name: "guild_attend_info_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil

	case protocol.CmdTodayGuildAttendanceDetail:
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		var names []string
		if ok {
			today := time.Now().Format("2006-01-02")
			for _, mm := range g.Members {
				if mm.LastAttendDay == today || mm.Online {
					names = append(names, mm.Name)
				}
			}
			sort.Strings(names)
		}
		return []outboundPacket{{Name: "guild_attend_detail_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeTodayAttendanceDetailAck(names)}}, nil

	case protocol.CmdReqGuildMileageHistory:
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		var rows []protocol.GuildMileageHistoryRowWire
		if ok {
			rows = make([]protocol.GuildMileageHistoryRowWire, 0, len(g.MileageLogs))
			for _, l := range g.MileageLogs {
				rows = append(rows, protocol.GuildMileageHistoryRowWire{
					Timestamp:    l.Timestamp,
					CharName:     l.CharName,
					Action:       l.Action,
					ContentID:    l.ContentID,
					MileageDelta: l.MileageDelta,
				})
			}
		}
		return []outboundPacket{{Name: "guild_mileage_hist_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildMileageHistoryAck(rows)}}, nil

	case protocol.CmdGuildContributeHistory:
		return []outboundPacket{{Name: "guild_history_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil

	case protocol.CmdContractOfGuild:
		return []outboundPacket{{Name: "guild_contract_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildContractAck(0, 0)}}, nil

	// --- Guild Cargo / Warehouse ---
	case protocol.CmdGuildCargo:
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_cargo_empty", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildCargoAck(8, nil)}}, nil
		}
		return []outboundPacket{{Name: "guild_cargo_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildCargoAck(g.CargoCapacity, w.guildCargoRows(g))}}, nil

	case protocol.CmdGuildCargoPushItem:
		// Sender 0x143b2c510: u8 invSpace + u16 invSlot + u32 template + u32 amount + u16 cargoSlot
		if len(p) < 13 {
			return []outboundPacket{{Name: "guild_cargo_push_bad", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		invSpace := p[0]
		invSlot := binary.LittleEndian.Uint16(p[1:3])
		tmpl := binary.LittleEndian.Uint32(p[3:7])
		amount := binary.LittleEndian.Uint32(p[7:11])
		cargoSlot := binary.LittleEndian.Uint16(p[11:13])
		if amount == 0 {
			amount = 1
		}
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_cargo_push_noguild", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		var removedItem *inventory.BagItem
		var removedEquip *inventory.BagEquipment
		var equipJSON json.RawMessage
		// Pre-check item presence and type based on invSpace so we can check cargo capacity first.
		if w.characters != nil {
			if preBag, rerr := inventory.ReadBag(w.role.State); rerr == nil {
				checkEquip := invSpace == 0
				isEquip := false
				found := false
				if checkEquip {
					for _, eq := range preBag.Equipment {
						if eq.Slot == invSlot && eq.Template == tmpl {
							isEquip = true
							found = true
							break
						}
					}
					if !found {
						for _, it := range preBag.Items {
							if it.Slot == invSlot && it.Template == tmpl {
								found = true
								break
							}
						}
					}
				} else {
					for _, it := range preBag.Items {
						if it.Slot == invSlot && it.Template == tmpl {
							found = true
							break
						}
					}
					if !found {
						for _, eq := range preBag.Equipment {
							if eq.Slot == invSlot && eq.Template == tmpl {
								isEquip = true
								found = true
								break
							}
						}
					}
				}
				if found {
					if _, cerr := st.GuildCargoCanPush(ctx, g.ID, tmpl, isEquip, cargoSlot); cerr != nil {
						return []outboundPacket{{Name: "guild_cargo_push_full", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
					}
				}
			}
		}
		reqAmount := amount
		invPkts, err := w.mutateGuildBag(ctx, fmt.Sprintf("guild:cargo-push:%d:%d", w.role.ID, time.Now().UnixNano()), func(bag *inventory.Bag) error {
			removedItem = nil
			removedEquip = nil
			amount = reqAmount
			takeEquip := func() bool {
				for i := range bag.Equipment {
					if bag.Equipment[i].Slot == invSlot && bag.Equipment[i].Template == tmpl {
						cp := bag.Equipment[i]
						removedEquip = &cp
						bag.Equipment = append(bag.Equipment[:i], bag.Equipment[i+1:]...)
						amount = 1
						return true
					}
				}
				return false
			}
			takeItem := func() (bool, error) {
				for i := range bag.Items {
					if bag.Items[i].Slot == invSlot && bag.Items[i].Template == tmpl {
						if bag.Items[i].Amount < amount {
							return true, errors.New("not enough quantity")
						}
						cp := bag.Items[i]
						cp.Amount = amount
						removedItem = &cp
						bag.Items[i].Amount -= amount
						if bag.Items[i].Amount == 0 {
							bag.Items = append(bag.Items[:i], bag.Items[i+1:]...)
						}
						return true, nil
					}
				}
				return false, nil
			}
			if invSpace == 0 {
				if takeEquip() {
					return nil
				}
				if ok, err := takeItem(); ok {
					return err
				}
			} else {
				if ok, err := takeItem(); ok {
					return err
				}
				if takeEquip() {
					return nil
				}
			}
			return errors.New("item not found in bag slot")
		})
		if err != nil {
			return []outboundPacket{{Name: "guild_cargo_push_fail", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if removedEquip != nil {
			if raw, merr := json.Marshal(removedEquip); merr == nil {
				equipJSON = raw
			}
		}
		updated, finalSlot, perr := st.GuildCargoPushItem(ctx, g.ID, w.role.Name, tmpl, amount, cargoSlot, equipJSON)
		if perr != nil {
			// Rollback removed item/equipment back to player's bag so zero items are lost.
			_, _ = w.mutateGuildBag(ctx, fmt.Sprintf("guild:cargo-push-rollback:%d:%d", w.role.ID, time.Now().UnixNano()), func(bag *inventory.Bag) error {
				if removedEquip != nil {
					bag.Equipment = append(bag.Equipment, *removedEquip)
					return nil
				}
				if removedItem != nil {
					for i := range bag.Items {
						if bag.Items[i].Slot == removedItem.Slot && bag.Items[i].Template == removedItem.Template {
							bag.Items[i].Amount += removedItem.Amount
							return nil
						}
					}
					bag.Items = append(bag.Items, *removedItem)
				}
				return nil
			})
			return []outboundPacket{{Name: "guild_cargo_push_full", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		out := []outboundPacket{{Name: "guild_cargo_push_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildCargoPushAck(invSpace, invSlot, amount, finalSlot)}}
		out = append(out, invPkts...)
		out = append(out, outboundPacket{Name: "guild_cargo_noti", Kind: 0, ID: protocol.NotiGuildCargo, Payload: protocol.EncodeGuildCargoNoti(updated.CargoCapacity, w.guildCargoRows(updated))})
		return out, nil

	case protocol.CmdGuildCargoPopItem:
		// Sender 0x143b2bb60: u16 cargoSlot + u32 template + u32 amount + u8 invSpace
		if len(p) < 11 {
			return []outboundPacket{{Name: "guild_cargo_pop_bad", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		cargoSlot := binary.LittleEndian.Uint16(p[0:2])
		amount := binary.LittleEndian.Uint32(p[6:10])
		invSpace := p[10]
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_cargo_pop_noguild", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !canGuildUseCargoPop(g, m) {
			return []outboundPacket{{Name: "guild_cargo_pop_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		updated, popped, err := st.GuildCargoPop(ctx, g.ID, w.role.Name, cargoSlot, amount)
		if err != nil {
			return []outboundPacket{{Name: "guild_cargo_pop_empty", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		var destSlot uint16
		invPkts, ierr := w.mutateGuildBag(ctx, fmt.Sprintf("guild:cargo-pop:%d:%d", w.role.ID, time.Now().UnixNano()), func(bag *inventory.Bag) error {
			if len(popped.EquipJSON) > 0 && string(popped.EquipJSON) != "null" {
				var eq inventory.BagEquipment
				if uerr := json.Unmarshal(popped.EquipJSON, &eq); uerr != nil || eq.Template == 0 {
					return errors.New("corrupt cargo equipment record")
				}
				occupied := map[uint16]bool{}
				for _, it := range bag.Items {
					occupied[it.Slot] = true
				}
				for _, ex := range bag.Equipment {
					occupied[ex.Slot] = true
				}
				eqRange := w.guildEquipSlotRange()
				freeSlot := uint16(0)
				found := false
				for sl := eqRange[0]; sl <= eqRange[1]; sl++ {
					if !occupied[sl] {
						freeSlot = sl
						found = true
						break
					}
				}
				if !found {
					return errors.New("equipment bag is full")
				}
				eq.Slot = freeSlot
				bag.Equipment = append(bag.Equipment, eq)
				destSlot = freeSlot
				return nil
			}
			if w.loot == nil {
				return errors.New("loot catalog unavailable")
			}
			local := catalog.LootCatalog{
				Source: w.loot.Catalog.Source,
				Items: map[uint32]catalog.LootItem{
					popped.Template: localCatalogEntry(w.loot.Catalog, popped.Template, popped.Amount),
				},
			}
			next, sl, err := bag.Add(local, w.loot.BagRules, popped.Template, popped.Amount)
			if err != nil {
				return err
			}
			*bag = next
			destSlot = sl
			return nil
		})
		if ierr != nil {
			_, _, _ = st.GuildCargoPushItem(ctx, g.ID, w.role.Name, popped.Template, popped.Amount, cargoSlot, popped.EquipJSON)
			return []outboundPacket{{Name: "guild_cargo_pop_bagfull", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		out := []outboundPacket{{Name: "guild_cargo_pop_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildCargoPopAck(cargoSlot, invSpace, destSlot, popped.Amount)}}
		out = append(out, invPkts...)
		out = append(out, outboundPacket{Name: "guild_cargo_noti", Kind: 0, ID: protocol.NotiGuildCargo, Payload: protocol.EncodeGuildCargoNoti(updated.CargoCapacity, w.guildCargoRows(updated))})
		return out, nil

	case protocol.CmdGuildCargoMoveItem:
		// Sender 0x143b2a680: u16 srcSlot + u32 srcTemplate + u16 dstSlot + u32 dstTemplate
		if len(p) < 8 {
			return []outboundPacket{{Name: "guild_cargo_move_bad", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		srcSlot := binary.LittleEndian.Uint16(p[0:2])
		dstSlot := binary.LittleEndian.Uint16(p[6:8])
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_cargo_move_noguild", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !canGuildUseCargoPop(g, m) {
			return []outboundPacket{{Name: "guild_cargo_move_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		updated, err := st.GuildCargoMove(ctx, g.ID, w.role.Name, srcSlot, dstSlot)
		if err != nil {
			return []outboundPacket{{Name: "guild_cargo_move_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		return []outboundPacket{
			{Name: "guild_cargo_move_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildCargoMoveAck(srcSlot, dstSlot)},
			{Name: "guild_cargo_noti", Kind: 0, ID: protocol.NotiGuildCargo, Payload: protocol.EncodeGuildCargoNoti(updated.CargoCapacity, w.guildCargoRows(updated))},
		}, nil

	case protocol.CmdGuildCargoHistory:
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		var rows []protocol.GuildCargoHistoryRowWire
		if ok {
			rows = make([]protocol.GuildCargoHistoryRowWire, 0, len(g.CargoLogs))
			for _, l := range g.CargoLogs {
				rows = append(rows, protocol.GuildCargoHistoryRowWire{
					Action:    l.Action,
					ItemID:    l.ItemID,
					Amount:    l.Amount,
					Timestamp: l.Timestamp,
					CharName:  l.CharName,
				})
			}
		}
		return []outboundPacket{{Name: "guild_cargo_hist_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeGuildCargoHistoryAck(rows)}}, nil

	case protocol.CmdUpgradeGuildCargo:
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_cargo_upg_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		if !isGuildOfficer(m) {
			return []outboundPacket{{Name: "guild_cargo_upg_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		updated, err := st.GuildCargoUpgrade(ctx, g.ID, w.role.Name)
		if err != nil {
			errCode := uint16(0x64)
			if errors.Is(err, storage.ErrGuildInsufficient) {
				errCode = 0x05
			}
			return []outboundPacket{{Name: "guild_cargo_upg_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(errCode)}}, nil
		}
		cargoNoti := outboundPacket{Name: "guild_cargo_noti", Kind: 0, ID: protocol.NotiGuildCargo, Payload: protocol.EncodeGuildCargoNoti(updated.CargoCapacity, w.guildCargoRows(updated))}
		w.broadcastGuildPeers(updated, []outboundPacket{cargoNoti})
		return []outboundPacket{
			{Name: "guild_cargo_upg_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
			cargoNoti,
			{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(updated, m.Grade))},
		}, nil

	// --- Guild Board & Agit ---
	case protocol.CmdOpenGuildBoard, protocol.CmdRefreshGuildBoard:
		return []outboundPacket{{Name: "guild_board_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil

	case protocol.CmdWriteGuildBoard:
		g, _, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok {
			return []outboundPacket{{Name: "guild_board_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		title, rest, err := protocol.ReadGuildString(p)
		if err != nil {
			return []outboundPacket{{Name: "guild_board_bad", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		body := ""
		if len(rest) >= 4 {
			if b, _, berr := protocol.ReadGuildString(rest); berr == nil {
				body = b
			}
		}
		_, _, _ = st.AddGuildBoardPost(ctx, g.ID, w.role.Name, title, body)
		return []outboundPacket{{Name: "guild_board_write_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil

	case protocol.CmdDeleteGuildBoardText:
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if !ok || len(p) < 4 {
			return []outboundPacket{{Name: "guild_board_del_err", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
		}
		postID := binary.LittleEndian.Uint32(p[:4])
		if _, _, err := st.DeleteGuildBoardPost(ctx, g.ID, postID, w.role.Name, isGuildOfficer(m)); err != nil {
			return []outboundPacket{{Name: "guild_board_del_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
		}
		return []outboundPacket{{Name: "guild_board_del_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil

	case protocol.CmdCheckCreateGuildAgit, protocol.CmdCreateGuildAgit, protocol.CmdDeleteGuildAgit, protocol.CmdUpgradeGuildAgit, protocol.CmdGuildUpgradePopupInfo:
		g, m, ok, _ := st.GetGuildByChar(ctx, w.role.ID)
		if ok {
			switch cmdID {
			case protocol.CmdCreateGuildAgit:
				if !isGuildOfficer(m) {
					return []outboundPacket{{Name: "guild_agit_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
				}
				const createCost uint32 = 100000
				if !g.HasAgit {
					if g.Fund < createCost {
						return []outboundPacket{{Name: "guild_agit_nofund", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x05)}}, nil
					}
					g.Fund -= createCost
					g.HasAgit = true
					if g.AgitLevel == 0 {
						g.AgitLevel = 1
					}
					_ = st.SaveGuild(ctx, g)
				}
				return []outboundPacket{
					{Name: "guild_agit_create_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
					{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
				}, nil
			case protocol.CmdDeleteGuildAgit:
				if !isGuildMaster(m) {
					return []outboundPacket{{Name: "guild_agit_del_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
				}
				g.HasAgit = false
				_ = st.SaveGuild(ctx, g)
				return []outboundPacket{
					{Name: "guild_agit_del_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
					{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
				}, nil
			case protocol.CmdUpgradeGuildAgit:
				if !isGuildOfficer(m) {
					return []outboundPacket{{Name: "guild_agit_upg_perm", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x0c)}}, nil
				}
				if g.AgitLevel >= 5 {
					return []outboundPacket{{Name: "guild_agit_max", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x64)}}, nil
				}
				lv := uint32(g.AgitLevel)
				if lv == 0 {
					lv = 1
				}
				costFund := lv * 100000
				if g.Fund < costFund {
					return []outboundPacket{{Name: "guild_agit_nofund", Kind: 1, ID: cmdID, Payload: protocol.GuildAckErr(0x05)}}, nil
				}
				g.Fund -= costFund
				g.AgitLevel++
				_ = st.SaveGuild(ctx, g)
				return []outboundPacket{
					{Name: "guild_agit_upg_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()},
					{Name: "guild_info_noti", Kind: 0, ID: protocol.NotiGuildInfo, Payload: protocol.EncodeGuildInfoNoti(buildGuildInfoWire(g, m.Grade))},
				}, nil
			}
		}
		return []outboundPacket{{Name: "guild_agit_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil
	}

	return []outboundPacket{{Name: "guild_default_ack", Kind: 1, ID: cmdID, Payload: protocol.GuildAckOK()}}, nil
}
