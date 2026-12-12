package main

import (
	"context"
	"encoding/binary"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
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

	// 4. CMD 1667 (Add Explorer Club Friend) -> ACK 1667 (Kind=1) + AI whisper NOTI 12 (never Kind=0 ID=1667!)
	var clubFriendReq [2]byte
	binary.LittleEndian.PutUint16(clubFriendReq[:], ai.ActorID)
	clubPkts, err := w.handleClubFriendAdd(clubFriendReq[:])
	if err != nil || len(clubPkts) != 2 || clubPkts[0].Kind != 1 || clubPkts[0].ID != protocol.CmdClubFriendAdd || clubPkts[1].ID != protocol.NotiChat {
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

	// 6. CMD 151 (PvP Record) -> ACK 151 + AI arena whisper NOTI 12
	pvpReq := addSocialTestWireStr([]byte{1}, ai.Name)
	pvpPkts, err := w.handlePvPRecord(pvpReq)
	if err != nil || len(pvpPkts) != 2 || pvpPkts[0].ID != protocol.CmdPvPRecord || pvpPkts[1].ID != protocol.NotiChat {
		t.Fatalf("CMD 151 pvp unexpected: %+v err=%v", pvpPkts, err)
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
