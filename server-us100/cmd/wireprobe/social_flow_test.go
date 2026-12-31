package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func addSocialTestWireStr(dst []byte, s string) []byte {
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(s)))
	dst = append(dst, hdr[:]...)
	return append(dst, s...)
}

func TestPopupSocialAndAIExplorerClubHandlers(t *testing.T) {
	w, store, _ := setupAdventureTestEnv(t, 58, 1)
	defer store.Close()
	ctx := context.Background()
	w.channelCtx = [2]byte{1, 2}

	charsCat, err := catalog.LoadCharacters(filepath.Join("..", "..", "configs", "us100", "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	st := w.aiState()
	st.mu.Lock()
	mgr := newTownAIManager(nil, charsCat, 77)
	pop := mgr.EnsureAreaPopulation(1, 1, 300, 160, [][4]int32{{40, 100, 600, 120}}, false, nil)
	st.townAI = mgr
	st.mu.Unlock()
	if len(pop) == 0 {
		t.Fatal("expected town AI population")
	}
	ai := pop[0]

	// 1. CMD 10 reqType=0x01 (Trade) -> ACK 10 + polite AI whisper via NOTI 12
	tradeReq := make([]byte, 7)
	binary.LittleEndian.PutUint16(tradeReq[0:2], ai.ActorID)
	tradeReq[2] = protocol.PeerReqTrade
	tradePkts, err := w.handlePeerRequest(tradeReq)
	if err != nil || len(tradePkts) != 2 || tradePkts[0].ID != 10 || tradePkts[1].ID != protocol.NotiChat {
		t.Fatalf("trade request unexpected: %+v err=%v", tradePkts, err)
	}

	// 2. CMD 17 (1vs1 Chat) -> ACK 17 + player echo NOTI 12 + AI reply NOTI 12
	var chatReq []byte
	chatReq = append(chatReq, protocol.ChatTypeOneOnOne)
	chatReq = append(chatReq, byte(ai.ActorID), byte(ai.ActorID>>8))
	chatReq = append(chatReq, 0, 0, 0, 0)
	chatReq = addSocialTestWireStr(chatReq, "hi there")
	chatReq = addSocialTestWireStr(chatReq, ai.Name)
	chatReq = append(chatReq, 1)
	chatPkts, err := w.handleChat(chatReq)
	if err != nil || len(chatPkts) != 3 || chatPkts[0].ID != protocol.CmdChat || chatPkts[1].ID != protocol.NotiChat || chatPkts[2].ID != protocol.NotiChat {
		t.Fatalf("CMD 17 chat unexpected: %+v err=%v", chatPkts, err)
	}
	if binary.LittleEndian.Uint16(chatPkts[2].Payload[1:3]) != ai.ActorID {
		t.Fatalf("AI reply senderActor=%d want=%d", binary.LittleEndian.Uint16(chatPkts[2].Payload[1:3]), ai.ActorID)
	}

	// 3. CMD 290 (Add Character Friend) -> ACK 290 + NOTI 273 subType=1
	var friendReq []byte
	friendReq = append(friendReq, byte(ai.ActorID), byte(ai.ActorID>>8), 1)
	friendReq = addSocialTestWireStr(friendReq, ai.Name)
	friendPkts, err := w.handleFriendAdd(friendReq)
	if err != nil || len(friendPkts) != 2 || friendPkts[0].ID != protocol.CmdFriendAdd || friendPkts[1].ID != protocol.NotiFriendList {
		t.Fatalf("CMD 290 friend add unexpected: %+v err=%v", friendPkts, err)
	}

	// 4. CMD 1667 (Add Explorer Club Friend) -> ACK 1667 (Kind=1, trailing count=0) + NOTI 1364 + AI whisper NOTI 12
	var clubFriendReq [2]byte
	binary.LittleEndian.PutUint16(clubFriendReq[:], ai.ActorID)
	clubPkts, err := w.handleClubFriendAdd(clubFriendReq[:])
	if err != nil || len(clubPkts) != 3 || clubPkts[0].Kind != 1 || clubPkts[0].ID != protocol.CmdClubFriendAdd ||
		clubPkts[0].Payload[len(clubPkts[0].Payload)-1] != 0 ||
		clubPkts[1].ID != protocol.NotiClubFriendList || clubPkts[2].ID != protocol.NotiChat {
		t.Fatalf("CMD 1667 club friend unexpected: %+v err=%v", clubPkts, err)
	}

	// 5. CMD 118 (Blacklist) -> ACK 118
	var blReq []byte
	blReq = addSocialTestWireStr(blReq, ai.Name)
	blReq = append(blReq, 1)
	blReq = addSocialTestWireStr(blReq, "test")
	blPkts, err := w.handleBlacklistAdd(blReq)
	if err != nil || len(blPkts) != 1 || blPkts[0].ID != protocol.CmdBlacklistAdd || blPkts[0].Payload[0] != 1 {
		t.Fatalf("CMD 118 blacklist unexpected: %+v err=%v", blPkts, err)
	}

	// 6. CMD 151 is ENUM_CMDPACKET_CALL_GUILD_INVITE (NOT PvP record); returns clean 1-byte ACK.
	pvpReq := addSocialTestWireStr([]byte{1}, ai.Name)
	pvpPkts, err := w.handlePvPRecord(pvpReq)
	if err != nil || len(pvpPkts) != 1 || pvpPkts[0].ID != protocol.CmdCallGuildInvite || pvpPkts[0].Payload[0] != 1 {
		t.Fatalf("CMD 151 guild invite ack unexpected: %+v err=%v", pvpPkts, err)
	}

	// 7. CMD 135 (Send Mail) & CMD 62 (Social Op)
	mailReq := addSocialTestWireStr([]byte{1}, ai.Name)
	mailPkts, err := w.handleMailSend(mailReq)
	if err != nil || len(mailPkts) != 2 || mailPkts[0].ID != protocol.CmdMailSend || mailPkts[1].ID != protocol.NotiChat {
		t.Fatalf("CMD 135 mail unexpected: %+v err=%v", mailPkts, err)
	}
	opPkts, err := w.handleSocialOp([]byte{0x17})
	if err != nil || len(opPkts) != 1 || opPkts[0].ID != protocol.CmdSocialOp || len(opPkts[0].Payload) != 2 || opPkts[0].Payload[0] != 1 {
		t.Fatalf("CMD 62 social op unexpected: %+v err=%v", opPkts, err)
	}

	// 8. CMD 1395 (Explorer Club Info targeting AI)
	var clubOverviewReq [2]byte
	binary.LittleEndian.PutUint16(clubOverviewReq[:], ai.ActorID)
	clubAckPkts, meta, err := w.handleAdventureCommand(ctx, protocol.CmdAdventureOverview, clubOverviewReq[:], time.Now())
	if err != nil || len(clubAckPkts) != 1 || clubAckPkts[0].ID != protocol.CmdAdventureOverview {
		t.Fatalf("CMD 1395 AI club overview unexpected: %+v meta=%+v err=%v", clubAckPkts, meta, err)
	}
	clubName, _ := meta["club_name"].(string)
	if !strings.HasSuffix(clubName, "Club") || binary.LittleEndian.Uint16(clubAckPkts[0].Payload[1:3]) != ai.ActorID {
		t.Fatalf("CMD 1395 AI club overview mismatch: meta=%+v actor=%d", meta, binary.LittleEndian.Uint16(clubAckPkts[0].Payload[1:3]))
	}

	// 9. CMD 375 (Explorer Club Info "冒险团信息") targeting AI actor
	cmd375Req := []byte{byte(ai.ActorID), byte(ai.ActorID >> 8), 0x01, 0x08, 0xff, 0xff, 0xff, 0xff}
	ack375Pkts, err := w.handleExplorerClubInfo(cmd375Req)
	if err != nil || len(ack375Pkts) != 1 || ack375Pkts[0].Kind != 1 || ack375Pkts[0].ID != protocol.CmdExplorerClubInfo {
		t.Fatalf("CMD 375 AI explorer club unexpected: %+v err=%v", ack375Pkts, err)
	}
	if ack375Pkts[0].Payload[0] != 1 || binary.LittleEndian.Uint16(ack375Pkts[0].Payload[1:3]) != ai.ActorID || len(ack375Pkts[0].Payload) != 71+14 {
		t.Fatalf("CMD 375 payload header/len mismatch: len=%d hdr=%x", len(ack375Pkts[0].Payload), ack375Pkts[0].Payload[:8])
	}

	// 10. Town AI InspectMode3Packet (popup "角色信息" via CMD 8 mode 3)
	m3Pkt, err := mgr.InspectMode3Packet(ai, w.channelCtx)
	if err != nil || m3Pkt.Kind != 0 || m3Pkt.ID != 2 || len(m3Pkt.Payload) < 150 {
		t.Fatalf("InspectMode3Packet unexpected: %+v err=%v", m3Pkt, err)
	}
	if m3Pkt.Payload[0] != 3 || m3Pkt.Payload[3] != w.channelCtx[0] || m3Pkt.Payload[4] != w.channelCtx[1] ||
		binary.LittleEndian.Uint16(m3Pkt.Payload[34:36]) != ai.ActorID ||
		binary.LittleEndian.Uint32(m3Pkt.Payload[44:48]) != protocol.EntryStatBlobUS100Size {
		t.Fatalf("InspectMode3Packet header/actor/statLen mismatch: hdr=%x actor=%d want=%d statLen=%d", m3Pkt.Payload[:5], binary.LittleEndian.Uint16(m3Pkt.Payload[34:36]), ai.ActorID, binary.LittleEndian.Uint32(m3Pkt.Payload[44:48]))
	}
}

func TestInspectMode3PacketsTownAIAndFallback(t *testing.T) {
	w, store, _ := setupAdventureTestEnv(t, 58, 1)
	defer store.Close()
	w.channelCtx = [2]byte{1, 10}

	charsCat, err := catalog.LoadCharacters(filepath.Join("..", "..", "configs", "us100", "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	st := w.aiState()
	st.mu.Lock()
	mgr := newTownAIManager(nil, charsCat, 77)
	pop := mgr.EnsureAreaPopulation(1, 1, 300, 160, [][4]int32{{40, 100, 600, 120}}, false, nil)
	st.townAI = mgr
	st.mu.Unlock()
	if len(pop) == 0 {
		t.Fatal("expected town AI population")
	}
	ai := pop[0]

	// 1. Town AI target -> pre-sync NOTI 2 Mode 0 + NOTI 2 Mode 3
	pre, payload, err := w.inspectMode3Packets(ai.ActorID, w.channelCtx)
	if err != nil {
		t.Fatalf("inspectMode3Packets(ai): %v", err)
	}
	if len(pre) != 1 || pre[0].Kind != 0 || pre[0].ID != 2 || len(pre[0].Payload) < 130 ||
		pre[0].Payload[0] != 0 || pre[0].Payload[3] != w.channelCtx[0] || pre[0].Payload[4] != w.channelCtx[1] {
		t.Fatalf("unexpected pre-sync Mode 0 packet: %+v", pre)
	}
	if len(payload) < 150 || payload[0] != 3 || payload[3] != w.channelCtx[0] || payload[4] != w.channelCtx[1] ||
		binary.LittleEndian.Uint16(payload[34:36]) != ai.ActorID ||
		binary.LittleEndian.Uint32(payload[44:48]) != protocol.EntryStatBlobUS100Size {
		t.Fatalf("unexpected Town AI Mode 3 payload: len=%d hdr=%x actor=%d statLen=%d", len(payload), payload[:5], binary.LittleEndian.Uint16(payload[34:36]), binary.LittleEndian.Uint32(payload[44:48]))
	}

	// 2. Local player self-inspect (both WireID and 0xffff) -> no Mode 0 pre-sync, Mode 3 for self
	for _, uid := range []uint16{w.role.WireID, 0xffff} {
		selfPre, selfPayload, err := w.inspectMode3Packets(uid, w.channelCtx)
		if err != nil {
			t.Fatalf("inspectMode3Packets(self=%d): %v", uid, err)
		}
		if len(selfPre) != 0 {
			t.Fatalf("expected no pre-sync packets for self uid=%d, got %d", uid, len(selfPre))
		}
		if len(selfPayload) < 150 || selfPayload[0] != 3 ||
			binary.LittleEndian.Uint16(selfPayload[34:36]) != w.role.WireID {
			t.Fatalf("unexpected self Mode 3 payload for uid=%d: len=%d actor=%d want=%d", uid, len(selfPayload), binary.LittleEndian.Uint16(selfPayload[34:36]), w.role.WireID)
		}
	}

	// 3. Unknown/stale actor UID -> no Mode 0 pre-sync, empty Mode 3 count=0 list
	unkPre, unkPayload, err := w.inspectMode3Packets(29998, w.channelCtx)
	if err != nil {
		t.Fatalf("inspectMode3Packets(unknown): %v", err)
	}
	if len(unkPre) != 0 {
		t.Fatalf("expected no pre-sync packets for unknown uid, got %d", len(unkPre))
	}
	if !bytes.Equal(unkPayload, []byte{3, 0, 0}) {
		t.Fatalf("expected empty Mode 3 [3 0 0] for unknown uid, got %x", unkPayload)
	}
}

func TestCommunityPersistenceBlacklistChatAndGuildInvite(t *testing.T) {
	w1, store, _ := setupAdventureTestEnv(t, 58, 1)
	defer store.Close()
	ctx := context.Background()
	hub := newWorldHub()

	w1.role.Name = "玩家一"
	w1.role.WireID = 10
	w1.channelCtx = [2]byte{1, 2}
	w1.state.Position.Town = 1
	w1.state.Position.Area = 1
	w1.level = 95

	var w1Pushed []outboundPacket
	w1.pushPacket = func(kind byte, id uint16, payload []byte) error {
		w1Pushed = append(w1Pushed, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}

	// Second player sharing the same store and worldHub
	w2 := &worldSession{
		characters: w1.characters,
		account:    2,
		level:      100,
		channelCtx: [2]byte{1, 2},
	}
	w2.role.ID = 2002
	w2.role.AccountID = 2
	w2.role.Name = "玩家二"
	w2.role.Profession = 1
	w2.role.WireID = 20
	w2.state.Position.Town = 1
	w2.state.Position.Area = 1

	var w2Pushed []outboundPacket
	w2.pushPacket = func(kind byte, id uint16, payload []byte) error {
		w2Pushed = append(w2Pushed, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}

	hub.Register(w1)
	hub.Register(w2)

	// 1. Self-add friend refused (code 4)
	var selfReq []byte
	selfReq = append(selfReq, byte(w1.role.WireID), byte(w1.role.WireID>>8), 1)
	selfReq = addSocialTestWireStr(selfReq, w1.role.Name)
	selfPkts, err := w1.handleFriendAdd(selfReq)
	if err != nil || len(selfPkts) != 1 || selfPkts[0].Payload[0] != 0 || binary.LittleEndian.Uint16(selfPkts[0].Payload[1:3]) != protocol.FriendErrGeneric {
		t.Fatalf("self friend add unexpected: %+v err=%v", selfPkts, err)
	}

	// 2. Non-existent friend refused (code 7)
	var missReq []byte
	missReq = append(missReq, 0, 0, 1)
	missReq = addSocialTestWireStr(missReq, "不存在的角色")
	missPkts, err := w1.handleFriendAdd(missReq)
	if err != nil || len(missPkts) != 1 || missPkts[0].Payload[0] != 0 || binary.LittleEndian.Uint16(missPkts[0].Payload[1:3]) != protocol.FriendErrNotFound {
		t.Fatalf("missing friend add unexpected: %+v err=%v", missPkts, err)
	}

	// 3. Add real online player w2 -> OK + NOTI 273 subType=1; duplicate refused (code 21)
	var addW2 []byte
	addW2 = append(addW2, byte(w2.role.WireID), byte(w2.role.WireID>>8), 1)
	addW2 = addSocialTestWireStr(addW2, w2.role.Name)
	addPkts, err := w1.handleFriendAdd(addW2)
	if err != nil || len(addPkts) != 2 || addPkts[0].Payload[0] != 1 || addPkts[1].ID != protocol.NotiFriendList {
		t.Fatalf("add real friend unexpected: %+v err=%v", addPkts, err)
	}
	dupPkts, err := w1.handleFriendAdd(addW2)
	if err != nil || len(dupPkts) != 1 || dupPkts[0].Payload[0] != 0 || binary.LittleEndian.Uint16(dupPkts[0].Payload[1:3]) != protocol.FriendErrDuplicate {
		t.Fatalf("dup friend add unexpected: %+v err=%v", dupPkts, err)
	}

	// 4. Town entry restores persisted friends & pushes NOTI 1690/1364/1365 + NOTI 273 subType=1
	entryPkts := w1.socialEntryPackets(ctx)
	var saw1690, saw1364, saw1365, saw273 bool
	for _, ep := range entryPkts {
		switch ep.ID {
		case protocol.NotiClubFriendGroups:
			saw1690 = true
		case protocol.NotiClubFriendList:
			saw1364 = true
		case protocol.NotiClubFriendRequests:
			saw1365 = true
		case protocol.NotiFriendList:
			saw273 = true
		}
	}
	if !saw1690 || !saw1364 || !saw1365 || !saw273 {
		t.Fatalf("socialEntryPackets missing expected NOTIs (1690=%v 1364=%v 1365=%v 273=%v): %+v", saw1690, saw1364, saw1365, saw273, entryPkts)
	}

	// 5. Cross-session 1v1 chat (0x26) delivers Chinese UTF-8 cleanly
	w2Pushed = nil
	var oneOnOne []byte
	oneOnOne = append(oneOnOne, protocol.ChatTypeOneOnOne, byte(w2.role.WireID), byte(w2.role.WireID>>8), 0, 0, 0, 0)
	oneOnOne = addSocialTestWireStr(oneOnOne, "你好，组队刷深渊")
	oneOnOne = addSocialTestWireStr(oneOnOne, w2.role.Name)
	oneOnOne = append(oneOnOne, 1)
	if _, err := w1.handleChat(oneOnOne); err != nil {
		t.Fatalf("handleChat 1v1: %v", err)
	}
	if len(w2Pushed) != 1 || w2Pushed[0].ID != protocol.NotiChat || !bytes.Contains(w2Pushed[0].Payload, []byte("你好，组队刷深渊")) {
		t.Fatalf("1v1 chat not delivered with UTF-8: %+v", w2Pushed)
	}

	// 6. Guild chat refused when sender is not in a guild
	var gChat []byte
	gChat = append(gChat, protocol.ChatTypeGuild, 0, 0, 0, 0, 0, 0)
	gChat = addSocialTestWireStr(gChat, "guild hi")
	gChat = addSocialTestWireStr(gChat, "")
	gChat = append(gChat, 1)
	gPkts, err := w1.handleChat(gChat)
	if err != nil || len(gPkts) != 1 || gPkts[0].ID != protocol.CmdChat {
		t.Fatalf("expected guild chat refused when not in guild, got %+v err=%v", gPkts, err)
	}

	// 7. Blacklist add -> CMD 120 list -> blocks 1v1 & general chat -> CMD 119 remove
	var blAdd []byte
	blAdd = addSocialTestWireStr(blAdd, w1.role.Name)
	blAdd = append(blAdd, 1)
	blAdd = addSocialTestWireStr(blAdd, "刷屏")
	if pkts, err := w2.handleBlacklistAdd(blAdd); err != nil || len(pkts) != 1 || pkts[0].Payload[0] != 1 {
		t.Fatalf("w2 blacklist add unexpected: %+v err=%v", pkts, err)
	}
	blList, err := w2.handleBlacklistList(nil)
	if err != nil || len(blList) != 1 || blList[0].ID != protocol.CmdBlacklistList || binary.LittleEndian.Uint16(blList[0].Payload[1:3]) != 1 {
		t.Fatalf("CMD 120 unexpected: %+v err=%v", blList, err)
	}
	w2Pushed = nil
	if _, err := w1.handleChat(oneOnOne); err != nil {
		t.Fatalf("handleChat blocked 1v1: %v", err)
	}
	if len(w2Pushed) != 0 {
		t.Fatalf("expected blacklisted 1v1 chat blocked, got %+v", w2Pushed)
	}
	var blRm []byte
	blRm = addSocialTestWireStr(blRm, w1.role.Name)
	blRm = append(blRm, 1)
	blRm = addSocialTestWireStr(blRm, "")
	rmBLPkts, err := w2.handleBlacklistRemove(blRm)
	if err != nil || len(rmBLPkts) != 1 || rmBLPkts[0].ID != protocol.CmdBlacklistRemove || binary.LittleEndian.Uint32(rmBLPkts[0].Payload[1:5]) != 1 {
		t.Fatalf("CMD 119 unexpected: %+v err=%v", rmBLPkts, err)
	}

	// 8. Real online player Guild Invite (CMD 151 -> NOTI 147 -> CMD 152 accept -> join + broadcast)
	g, err := store.CreateGuild(ctx, w1.currentGuildMemberSnapshot(), "测试公会", "欢迎加入")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	w2Pushed = nil
	invReq := addSocialTestWireStr([]byte{1}, w2.role.Name)
	invPkts, err := w1.handleGuildCommand(protocol.CmdCallGuildInvite, invReq)
	if err != nil || len(invPkts) != 1 || invPkts[0].Payload[0] != 1 {
		t.Fatalf("CMD 151 real player invite unexpected: %+v err=%v", invPkts, err)
	}
	if len(w2Pushed) != 1 || w2Pushed[0].ID != protocol.NotiCallGuildInviteToInvited {
		t.Fatalf("expected NOTI 147 pushed to w2, got %+v", w2Pushed)
	}
	w1Pushed = nil
	repPkts, err := w2.handleGuildCommand(protocol.CmdReplyGuildInvite, []byte{1})
	if err != nil || len(repPkts) < 2 || repPkts[0].ID != protocol.CmdReplyGuildInvite || repPkts[1].ID != protocol.NotiGuildEnter {
		t.Fatalf("CMD 152 accept unexpected: %+v err=%v", repPkts, err)
	}
	if joinedG, _, ok, _ := store.GetGuildByChar(ctx, w2.role.ID); !ok || joinedG.ID != g.ID {
		t.Fatalf("expected w2 joined guild %d, ok=%v", g.ID, ok)
	}
	var sawInviteReply, sawGuildEnter bool
	for _, pkt := range w1Pushed {
		if pkt.ID == protocol.NotiReplyGuildInviteToCaller && len(pkt.Payload) > 0 && pkt.Payload[0] == 1 {
			sawInviteReply = true
		}
		if pkt.ID == protocol.NotiGuildEnter {
			sawGuildEnter = true
		}
	}
	if !sawInviteReply || !sawGuildEnter {
		t.Fatalf("expected NOTI 148 (accept) and NOTI 58 broadcast to w1, got %+v", w1Pushed)
	}

	// 9. Disconnect notifies online friends (NOTI 273 online=0) and guild peers (NOTI 64 online=0)
	w1Pushed = nil
	w2.onSocialDisconnect(ctx)
	var sawFriendOffline, sawGuildOffline bool
	for _, pkt := range w1Pushed {
		if pkt.ID == protocol.NotiFriendList {
			sawFriendOffline = true
		}
		if pkt.ID == protocol.NotiGuildMemberLoginOut && len(pkt.Payload) > 0 && pkt.Payload[0] == 0 {
			sawGuildOffline = true
		}
	}
	if !sawFriendOffline || !sawGuildOffline {
		t.Fatalf("disconnect notifications missing: friend=%v guild=%v pushed=%+v", sawFriendOffline, sawGuildOffline, w1Pushed)
	}

	// 10. Remove friend (CMD 291) -> ACK 291 + NOTI 273 subType=2
	fRmReq := addSocialTestWireStr([]byte{1}, w2.role.Name)
	fRmPkts, err := w1.handleFriendRemove(fRmReq)
	if err != nil || len(fRmPkts) != 2 || fRmPkts[0].ID != protocol.CmdFriendRemove || fRmPkts[1].ID != protocol.NotiFriendList || binary.LittleEndian.Uint32(fRmPkts[1].Payload[0:4]) != 2 {
		t.Fatalf("CMD 291 unexpected: %+v err=%v", fRmPkts, err)
	}
}

func TestExplorerClubFriendFullFlowAndGroupSync(t *testing.T) {
	w1, store, _ := setupAdventureTestEnv(t, 58, 1)
	defer store.Close()
	ctx := context.Background()
	hub := newWorldHub()

	w1.role.Name = "HeroOne"
	w1.role.WireID = 10
	w1.channelCtx = [2]byte{1, 2}
	w1.level = 95
	if err := saveAdventureClub(store, w1.account, persistedAdventureClub{Initialized: true, ClubName: "ClubOne", ClubNameRaw: []byte("ClubOne")}); err != nil {
		t.Fatalf("save club1: %v", err)
	}
	var w1Pushed []outboundPacket
	w1.pushPacket = func(kind byte, id uint16, payload []byte) error {
		w1Pushed = append(w1Pushed, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}

	w2 := &worldSession{
		characters: w1.characters,
		account:    2,
		level:      100,
		channelCtx: [2]byte{1, 3},
	}
	w2.role.ID = 2002
	w2.role.AccountID = 2
	w2.role.Name = "HeroTwo"
	w2.role.Profession = 2
	w2.role.WireID = 20
	if err := saveAdventureClub(store, w2.account, persistedAdventureClub{Initialized: true, ClubName: "ClubTwo", ClubNameRaw: []byte("ClubTwo")}); err != nil {
		t.Fatalf("save club2: %v", err)
	}
	var w2Pushed []outboundPacket
	w2.pushPacket = func(kind byte, id uint16, payload []byte) error {
		w2Pushed = append(w2Pushed, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}

	hub.Register(w1)
	hub.Register(w2)

	// Town AI population for immediate-add path
	charsCat, err := catalog.LoadCharacters(filepath.Join("..", "..", "configs", "us100", "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	st := w1.aiState()
	st.mu.Lock()
	mgr := newTownAIManager(nil, charsCat, 77)
	pop := mgr.EnsureAreaPopulation(1, 1, 300, 160, [][4]int32{{40, 100, 600, 120}}, false, nil)
	st.townAI = mgr
	st.mu.Unlock()
	if len(pop) == 0 {
		t.Fatal("expected town AI")
	}
	ai := pop[0]

	// 1. Entry & CMD 1676 always emit NOTI 1690 (prevents Combobox_Group NULL deref crash)
	syncPkts, err := w1.handleClubFriendGroupSync(nil)
	if err != nil || len(syncPkts) < 3 || syncPkts[0].ID != protocol.NotiClubFriendGroups || syncPkts[1].ID != protocol.NotiClubFriendList || syncPkts[2].ID != protocol.NotiClubFriendRequests {
		t.Fatalf("CMD 1676 sync unexpected: %+v err=%v", syncPkts, err)
	}

	// 2. CMD 1675 saves custom group names and pushes ACK 1675 + NOTI 1690
	saveBuf := make([]byte, 61)
	saveBuf[13], saveBuf[14], saveBuf[15], saveBuf[16] = 0, 1, 2, 3
	copy(saveBuf[17:28], "固定团")
	copy(saveBuf[28:39], "TeamB")
	gsPkts, err := w1.handleClubFriendGroupSave(saveBuf)
	if err != nil || len(gsPkts) != 2 || gsPkts[0].ID != protocol.CmdClubFriendGroupSave || gsPkts[0].Payload[0] != 1 || gsPkts[1].ID != protocol.NotiClubFriendGroups || !bytes.Contains(gsPkts[1].Payload, []byte("固定团")) {
		t.Fatalf("CMD 1675 unexpected: %+v err=%v", gsPkts, err)
	}

	// 3. CMD 1436 search: self rejected, unknown rejected, online peer by char & club name, Town AI by char name
	for _, tc := range []struct {
		query string
		want  bool
	}{
		{"ClubOne", false},
		{"HeroOne", false},
		{"NoSuchPlayer", false},
		{"HeroTwo", true},
		{"ClubTwo", true},
		{ai.Name, true},
	} {
		q := addSocialTestWireStr(nil, tc.query)
		sp, err := w1.handleClubFriendSearch(q)
		if err != nil || len(sp) != 1 || sp[0].ID != protocol.CmdClubFriendSearch || (sp[0].Payload[0] == 1) != tc.want {
			t.Fatalf("CMD 1436 query=%q got=%+v err=%v wantOK=%v", tc.query, sp, err, tc.want)
		}
	}

	// 4. CMD 1431 adding Town AI completes immediately -> ACK 1431 + NOTI 1364 + NOTI 12
	var aiReq []byte
	aiReq = addSocialTestWireStr(aiReq, ai.Name)
	aiReq = addSocialTestWireStr(aiReq, "hi")
	aiReq = append(aiReq, 1)
	aiReq = addSocialTestWireStr(aiReq, "AI队友")
	aiPkts, err := w1.handleClubFriendRequest(aiReq)
	if err != nil || len(aiPkts) != 3 || aiPkts[0].ID != protocol.CmdClubFriendRequest || aiPkts[0].Payload[0] != 1 || aiPkts[1].ID != protocol.NotiClubFriendList || aiPkts[2].ID != protocol.NotiChat {
		t.Fatalf("CMD 1431 AI add unexpected: %+v err=%v", aiPkts, err)
	}

	// 5. CMD 1431 -> CMD 1434 (decline) handshake between w1 and w2
	var reqW2 []byte
	reqW2 = addSocialTestWireStr(reqW2, "ClubTwo")
	reqW2 = addSocialTestWireStr(reqW2, "求组队")
	reqW2 = append(reqW2, 2)
	reqW2 = addSocialTestWireStr(reqW2, "大哥")
	w2Pushed = nil
	rp, err := w1.handleClubFriendRequest(reqW2)
	if err != nil || len(rp) != 2 || rp[0].ID != protocol.CmdClubFriendRequest || rp[0].Payload[0] != 1 || rp[1].ID != protocol.NotiClubFriendRequests {
		t.Fatalf("CMD 1431 w1->w2 unexpected: %+v err=%v", rp, err)
	}
	if len(w2Pushed) != 1 || w2Pushed[0].ID != protocol.NotiClubFriendRequests || w2Pushed[0].Payload[0] != 1 {
		t.Fatalf("expected NOTI 1365 pushed to w2, got %+v", w2Pushed)
	}
	w1Pushed = nil
	decReq := addSocialTestWireStr([]byte{4}, "ClubOne")
	dp, err := w2.handleClubFriendRequestRespond(decReq)
	if err != nil || len(dp) != 2 || dp[0].ID != protocol.CmdClubFriendRequestRespond || dp[0].Payload[0] != 1 || dp[1].ID != protocol.NotiClubFriendRequests {
		t.Fatalf("CMD 1434 decline unexpected: %+v err=%v", dp, err)
	}
	if len(w1Pushed) != 1 || w1Pushed[0].ID != protocol.NotiClubFriendRequests || w1Pushed[0].Payload[0] != 0 {
		t.Fatalf("expected empty NOTI 1365 pushed to w1 after decline, got %+v", w1Pushed)
	}

	// 6. CMD 1431 -> CMD 1432 (accept) handshake -> mutual NOTI 1364 online
	w2Pushed = nil
	if _, err := w1.handleClubFriendRequest(reqW2); err != nil {
		t.Fatalf("CMD 1431 retry: %v", err)
	}
	var accReq []byte
	accReq = addSocialTestWireStr(accReq, "ClubOne")
	accReq = append(accReq, 1)
	accReq = addSocialTestWireStr(accReq, "好队友")
	w1Pushed = nil
	ap, err := w2.handleClubFriendAccept(accReq)
	if err != nil || len(ap) != 3 || ap[0].ID != protocol.CmdClubFriendAccept || ap[0].Payload[0] != 1 || ap[1].ID != protocol.NotiClubFriendList || ap[2].ID != protocol.NotiClubFriendRequests {
		t.Fatalf("CMD 1432 accept unexpected: %+v err=%v", ap, err)
	}
	if len(w1Pushed) < 2 || w1Pushed[0].ID != protocol.NotiClubFriendList || w1Pushed[1].ID != protocol.NotiClubFriendRequests {
		t.Fatalf("expected NOTI 1364+1365 pushed to w1 after accept, got %+v", w1Pushed)
	}

	// 7. CMD 1435 update group & memo persists across CMD 1676 re-sync
	var updReq []byte
	updReq = addSocialTestWireStr(updReq, "ClubTwo")
	updReq = addSocialTestWireStr(updReq, "新备注")
	updReq = append(updReq, 3)
	up, err := w1.handleClubFriendUpdate(updReq)
	if err != nil || len(up) != 1 || up[0].ID != protocol.CmdClubFriendUpdate || up[0].Payload[0] != 1 {
		t.Fatalf("CMD 1435 unexpected: %+v err=%v", up, err)
	}
	resync, _ := w1.handleClubFriendGroupSync(nil)
	if !bytes.Contains(resync[1].Payload, []byte("新备注")) {
		t.Fatalf("expected updated memo in CMD 1676 resync NOTI 1364")
	}

	// 8. CMD 1530 whisper via club name
	var whisper []byte
	whisper = addSocialTestWireStr(whisper, "ClubTwo")
	whisper = addSocialTestWireStr(whisper, "团本走起")
	w2Pushed = nil
	wp, err := w1.handleClubFriendWhisper(whisper)
	if err != nil || len(wp) != 1 || wp[0].ID != protocol.NotiChat {
		t.Fatalf("CMD 1530 whisper unexpected: %+v err=%v", wp, err)
	}
	if len(w2Pushed) != 1 || w2Pushed[0].ID != protocol.NotiChat || !bytes.Contains(w2Pushed[0].Payload, []byte("团本走起")) {
		t.Fatalf("CMD 1530 peer whisper not received: %+v", w2Pushed)
	}

	// 9. CMD 1433 mutual delete pushes NOTI 1366 to both sides
	w2Pushed = nil
	delReq := addSocialTestWireStr(nil, "ClubTwo")
	delP, err := w1.handleClubFriendDelete(delReq)
	if err != nil || len(delP) != 2 || delP[0].ID != protocol.CmdClubFriendDelete || delP[0].Payload[0] != 1 || delP[1].ID != protocol.NotiClubFriendRemove {
		t.Fatalf("CMD 1433 delete unexpected: %+v err=%v", delP, err)
	}
	if len(w2Pushed) != 1 || w2Pushed[0].ID != protocol.NotiClubFriendRemove || !bytes.Contains(w2Pushed[0].Payload, []byte("ClubOne")) {
		t.Fatalf("expected NOTI 1366 pushed to w2, got %+v", w2Pushed)
	}

	// 10. CMD 1430 register club name & CMD 1437 action
	regP, err := w1.handleClubNameRegister(addSocialTestWireStr(nil, "NewClubOne"))
	if err != nil || len(regP) != 1 || regP[0].ID != protocol.CmdClubNameRegister || regP[0].Payload[0] != 1 {
		t.Fatalf("CMD 1430 unexpected: %+v err=%v", regP, err)
	}
	actReq := addSocialTestWireStr(nil, "ClubTwo")
	actReq = append(actReq, 0xff, 0xff, 1, 0)
	actP, err := w1.handleClubFriendAction(actReq)
	if err != nil || len(actP) != 1 || actP[0].ID != protocol.CmdClubFriendAction || actP[0].Payload[0] != 1 {
		t.Fatalf("CMD 1437 unexpected: %+v err=%v", actP, err)
	}

	// 11. Blacklisted sender cannot send CMD 1431 club friend request to recipient
	if _, err := store.AddBlacklist(ctx, w2.role.ID, storage.BlacklistEntry{CharName: w1.role.Name}); err != nil {
		t.Fatalf("AddBlacklist: %v", err)
	}
	w2Pushed = nil
	blP, err := w1.handleClubFriendRequest(reqW2)
	if err != nil || len(blP) != 1 || blP[0].ID != protocol.CmdClubFriendRequest || blP[0].Payload[0] != 0 || len(w2Pushed) != 0 {
		t.Fatalf("expected blacklisted CMD 1431 refusal with no peer push, got pkts=%+v peer=%+v err=%v", blP, w2Pushed, err)
	}
}
