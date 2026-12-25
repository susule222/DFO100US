package main

import (
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"net"
	"sync"
	"testing"
	"time"
)

type capturedPkt struct {
	Kind    byte
	ID      uint16
	Payload []byte
}

func makeTestMPPlayer(hub *worldHub, charID int64, wireID uint16, name string, town, area uint32, x, y uint16) (*worldSession, *[]capturedPkt, *sync.Mutex) {
	var mu sync.Mutex
	var got []capturedPkt
	w := &worldSession{
		role: storage.Character{
			ID:     charID,
			WireID: wireID,
			Name:   name,
		},
		level:      90,
		channelCtx: [2]byte{1, 10},
		state: storage.WorldState{
			Position: storage.WorldPosition{Town: town, Area: area, X: x, Y: y},
		},
		hub:     hub,
		localIP: [4]byte{127, 0, 0, 1},
		ai:      &worldAIState{},
		pushPacket: func(kind byte, id uint16, payload []byte) error {
			mu.Lock()
			cp := make([]byte, len(payload))
			copy(cp, payload)
			got = append(got, capturedPkt{Kind: kind, ID: id, Payload: cp})
			mu.Unlock()
			return nil
		},
	}
	w.cachedBasic = []byte{0, 1, byte(wireID), byte(wireID >> 8)}
	w.cachedAddition = []byte{1, 1, byte(wireID), byte(wireID >> 8)}
	hub.Register(w)
	return w, &got, &mu
}

func drainCaptured(got *[]capturedPkt, mu *sync.Mutex) []capturedPkt {
	mu.Lock()
	defer mu.Unlock()
	out := make([]capturedPkt, len(*got))
	copy(out, *got)
	*got = nil
	return out
}

func hasCapturedID(pkts []capturedPkt, kind byte, id uint16) (capturedPkt, bool) {
	for _, p := range pkts {
		if p.Kind == kind && p.ID == id {
			return p, true
		}
	}
	return capturedPkt{}, false
}

func hasOutboundID(pkts []outboundPacket, kind byte, id uint16) (outboundPacket, bool) {
	for _, p := range pkts {
		if p.Kind == kind && p.ID == id {
			return p, true
		}
	}
	return outboundPacket{}, false
}

func encodeTestChatRequest(chatType, serverID byte, targetActor uint16, targetName, message string) []byte {
	b := make([]byte, 7)
	b[0] = chatType
	binary.LittleEndian.PutUint16(b[1:3], targetActor)
	lenBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(lenBuf, uint32(len(message)))
	b = append(b, lenBuf...)
	b = append(b, message...)
	binary.LittleEndian.PutUint32(lenBuf, uint32(len(targetName)))
	b = append(b, lenBuf...)
	b = append(b, targetName...)
	b = append(b, serverID)
	return b
}

func encodeTestPartyCreate(title string, capacity byte, lootRule byte, minLv uint16) []byte {
	b := []byte{0, 0}
	lenBuf := make([]byte, 4)
	binary.LittleEndian.PutUint32(lenBuf, uint32(len(title)))
	b = append(b, lenBuf...)
	b = append(b, title...)
	b = append(b, capacity)
	b = append(b, 0, 0, 0, 0)
	b = append(b, lootRule)
	lvBuf := make([]byte, 2)
	binary.LittleEndian.PutUint16(lvBuf, minLv)
	b = append(b, lvBuf...)
	b = append(b, 0, 0)
	return b
}

func TestMultiplayerTownPresenceAndChat(t *testing.T) {
	hub := newWorldHub()
	p1, got1, mu1 := makeTestMPPlayer(hub, 101, 5, "Alice", 38, 0, 100, 200)
	// Intentional colliding preferred WireID=5: hub must assign a unique active WireID.
	p2, got2, mu2 := makeTestMPPlayer(hub, 102, 5, "Bob", 38, 0, 150, 210)
	if p1.role.WireID == p2.role.WireID {
		t.Fatalf("expected unique active WireIDs, both got %d", p1.role.WireID)
	}

	// Area presence
	peers1 := hub.AreaPeers(p1)
	if len(peers1) != 1 || peers1[0] != p2 {
		t.Fatalf("expected p2 in p1 AreaPeers, got %v", peers1)
	}
	hub.BroadcastAreaEnter(p2)
	if _, ok := hasCapturedID(drainCaptured(got1, mu1), 0, 23); !ok {
		t.Fatal("expected p1 to receive NOTI 23 when p2 enters area")
	}

	// Town movement broadcast
	hub.BroadcastTownMove(p1, 220, 240, 2, 100)
	if mv, ok := hasCapturedID(drainCaptured(got2, mu2), 0, protocol.NotiUserMove); !ok {
		t.Fatal("expected p2 to receive NOTI 22 town move from p1")
	} else if binary.LittleEndian.Uint16(mv.Payload[0:2]) != p1.role.WireID {
		t.Fatalf("unexpected move actor %d != %d", binary.LittleEndian.Uint16(mv.Payload[0:2]), p1.role.WireID)
	}

	// Area leave broadcast
	hub.BroadcastAreaLeave(p1, p1.role.WireID, p1.channelCtx, 38, 0)
	if lv, ok := hasCapturedID(drainCaptured(got2, mu2), 0, 23); !ok {
		t.Fatal("expected p2 to receive NOTI 23 area leave from p1")
	} else if binary.LittleEndian.Uint32(lv.Payload[2:6]) != 0 {
		t.Fatalf("expected town=0 in leave NOTI 23, got %d", binary.LittleEndian.Uint32(lv.Payload[2:6]))
	}

	// General chat broadcast
	chatReq := encodeTestChatRequest(protocol.ChatTypeGeneral, p1.channelCtx[0], 0, "", "hello town")
	if _, err := p1.handleChat(chatReq); err != nil {
		t.Fatalf("handleChat general: %v", err)
	}
	if _, ok := hasCapturedID(drainCaptured(got2, mu2), 0, protocol.NotiChat); !ok {
		t.Fatal("expected p2 to receive general chat NOTI 12")
	}

	// Whisper chat broadcast
	whisperReq := encodeTestChatRequest(protocol.ChatTypeWhisper, p1.channelCtx[0], p2.role.WireID, p2.role.Name, "psst")
	if _, err := p1.handleChat(whisperReq); err != nil {
		t.Fatalf("handleChat whisper: %v", err)
	}
	if _, ok := hasCapturedID(drainCaptured(got2, mu2), 0, protocol.NotiChat); !ok {
		t.Fatal("expected p2 to receive whisper chat NOTI 12")
	}

	// Inspect real player (CMD 10 0x0f)
	inspectReq := make([]byte, 7)
	binary.LittleEndian.PutUint16(inspectReq[0:2], p2.role.WireID)
	inspectReq[2] = protocol.PeerReqInspect
	insOut, err := p1.handlePeerRequest(inspectReq)
	if err != nil {
		t.Fatalf("inspect real player: %v", err)
	}
	if _, ok := hasOutboundID(insOut, 0, protocol.NotiPeerRequest); !ok {
		t.Fatal("expected NOTI 7 inspect-ready for real player")
	}
}

func TestMultiplayerPartyLifecycleAndMixedAI(t *testing.T) {
	hub := newWorldHub()
	p1, got1, mu1 := makeTestMPPlayer(hub, 201, 10, "Leader", 38, 0, 100, 200)
	p2, got2, mu2 := makeTestMPPlayer(hub, 202, 11, "Mate", 38, 0, 120, 200)
	p3, got3, mu3 := makeTestMPPlayer(hub, 203, 12, "Third", 38, 0, 140, 200)

	// Create party with title & capacity 4
	createPkts, err := p1.handlePartyCreate(encodeTestPartyCreate("HellRun", 4, 1, 90))
	if err != nil {
		t.Fatalf("handlePartyCreate: %v", err)
	}
	if _, ok := hasOutboundID(createPkts, 0, 9); !ok {
		t.Fatal("expected NOTI 9 after CMD 12 create")
	}
	snap, ok := hub.PartySnapshotOf(p1)
	if !ok || snap.Title != "HellRun" || snap.Capacity != 4 {
		t.Fatalf("unexpected party create snapshot: %+v ok=%v", snap, ok)
	}

	// Invite p2 -> p2 receives NOTI 7
	inv := make([]byte, 7)
	binary.LittleEndian.PutUint16(inv[0:2], p2.role.WireID)
	inv[2] = protocol.PeerReqPartyInvite0
	if _, err := p1.handlePeerRequest(inv); err != nil {
		t.Fatalf("invite p2: %v", err)
	}
	p2InvPkts := drainCaptured(got2, mu2)
	noti7, ok := hasCapturedID(p2InvPkts, 0, protocol.NotiPeerRequest)
	if !ok || len(noti7.Payload) != 19 || noti7.Payload[2] != protocol.PeerReqPartyInvite0 {
		t.Fatalf("expected 19-byte NOTI 7 party invite on p2, got %+v", p2InvPkts)
	}

	// Decline -> p1 receives system notice
	dec := make([]byte, 7)
	binary.LittleEndian.PutUint16(dec[0:2], p1.role.WireID)
	dec[2] = protocol.PeerReqPartyDecline
	binary.LittleEndian.PutUint32(dec[3:7], 1)
	if _, err := p2.handlePeerResponse(dec); err != nil {
		t.Fatalf("decline invite: %v", err)
	}
	if _, ok := hasCapturedID(drainCaptured(got1, mu1), 0, protocol.NotiChat); !ok {
		t.Fatal("expected inviter to get decline notice")
	}

	// Re-invite p2 and accept
	if _, err := p1.handlePeerRequest(inv); err != nil {
		t.Fatalf("re-invite p2: %v", err)
	}
	drainCaptured(got2, mu2)
	acc := make([]byte, 7)
	binary.LittleEndian.PutUint16(acc[0:2], p1.role.WireID)
	acc[2] = protocol.PeerReqPartyInvite0
	accOut, err := p2.handlePeerResponse(acc)
	if err != nil {
		t.Fatalf("accept invite: %v", err)
	}
	if _, ok := hasOutboundID(accOut, 0, 9); !ok {
		t.Fatal("expected NOTI 9 in p2 accept response")
	}
	if _, ok := hasOutboundID(accOut, 0, 11); !ok {
		t.Fatal("expected NOTI 11 P2P info in p2 accept response")
	}
	p1JoinPkts := drainCaptured(got1, mu1)
	if _, ok := hasCapturedID(p1JoinPkts, 0, 9); !ok {
		t.Fatal("expected p1 to receive NOTI 9 when p2 joins")
	}
	if _, ok := hasCapturedID(p1JoinPkts, 0, 8); !ok {
		t.Fatal("expected p1 to receive NOTI 8 join notice when p2 joins")
	}

	// Add 2 AI members -> total 4 (2 humans + 2 AI)
	st := p1.aiState()
	st.mu.Lock()
	mgr := p1.ensureTownAILocked()
	pop := mgr.EnsureAreaPopulationWithConfig(38, 0, 100, 200, nil, false, nil, p1.aiPolicy().Town)
	st.mu.Unlock()
	if len(pop) < 3 {
		t.Fatalf("expected at least 3 town AI players, got %d", len(pop))
	}
	for i := 0; i < 2; i++ {
		aiInv := make([]byte, 7)
		binary.LittleEndian.PutUint16(aiInv[0:2], pop[i].ActorID)
		aiInv[2] = protocol.PeerReqPartyInvite0
		if _, err := p1.handlePeerRequest(aiInv); err != nil {
			t.Fatalf("invite AI %d: %v", i, err)
		}
	}
	snap, _ = hub.PartySnapshotOf(p1)
	if len(snap.Members) != 4 {
		t.Fatalf("expected 4 members (2 humans + 2 AI), got %d", len(snap.Members))
	}

	// 5th member (real p3) must be rejected cleanly because party is full.
	inv3 := make([]byte, 7)
	binary.LittleEndian.PutUint16(inv3[0:2], p3.role.WireID)
	inv3[2] = protocol.PeerReqPartyInvite0
	drainCaptured(got3, mu3)
	if _, err := p1.handlePeerRequest(inv3); err != nil {
		t.Fatalf("invite p3 when full: %v", err)
	}
	if _, ok := hasCapturedID(drainCaptured(got3, mu3), 0, protocol.NotiPeerRequest); ok {
		t.Fatal("expected p3 NOT to receive invite when party is full")
	}

	// Trying to promote AI slot 2 to leader must be blocked.
	if _, err := p1.handlePartyPromoteLeader([]byte{2}); err != nil {
		t.Fatalf("promote AI slot: %v", err)
	}
	snap, _ = hub.PartySnapshotOf(p1)
	if snap.LeaderActor != p1.role.WireID {
		t.Fatalf("expected leader unchanged after attempting AI promotion, got %d", snap.LeaderActor)
	}

	// Party chat from p2 reaches p1.
	drainCaptured(got1, mu1)
	pchat := encodeTestChatRequest(protocol.ChatTypeParty, p2.channelCtx[0], 0, "", "ready?")
	if _, err := p2.handleChat(pchat); err != nil {
		t.Fatalf("party chat: %v", err)
	}
	if _, ok := hasCapturedID(drainCaptured(got1, mu1), 0, protocol.NotiChat); !ok {
		t.Fatal("expected p1 to receive party chat from p2")
	}

	// Disconnect p1 -> p2 is automatically promoted to leader!
	hub.Unregister(p1)
	snap, ok = hub.PartySnapshotOf(p2)
	if !ok {
		t.Fatal("expected party to survive with p2 + 2 AI after p1 disconnects")
	}
	if snap.LeaderActor != p2.role.WireID {
		t.Fatalf("expected p2 promoted to leader on p1 disconnect, got %d", snap.LeaderActor)
	}

	// Kick AI slot 1 (p2 is now leader).
	if _, err := p2.handlePartyKick([]byte{1}); err != nil {
		t.Fatalf("p2 kick AI: %v", err)
	}
	snap, _ = hub.PartySnapshotOf(p2)
	if len(snap.Members) != 2 {
		t.Fatalf("expected 2 members remaining after kick, got %d", len(snap.Members))
	}

	// Self-leave p2 disbands remaining AI-only party cleanly without NOTI 10.
	leaveOut, err := p2.handlePartyLeaveOrKick(make([]byte, 8))
	if err != nil {
		t.Fatalf("p2 leave: %v", err)
	}
	if _, ok := hasOutboundID(leaveOut, 0, 10); ok {
		t.Fatal("self-leave must NOT send NOTI 10")
	}
	if _, ok := hub.PartySnapshotOf(p2); ok {
		t.Fatal("expected party disbanded after last human left")
	}
}

func TestMultiplayerSharedDungeonAndCards(t *testing.T) {
	hub := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub, 301, 20, "Host", 38, 0, 100, 200)
	p2, got2, mu2 := makeTestMPPlayer(hub, 302, 21, "Guest", 38, 0, 120, 200)

	inv := make([]byte, 7)
	binary.LittleEndian.PutUint16(inv[0:2], p2.role.WireID)
	inv[2] = protocol.PeerReqPartyInvite0
	_, _ = p1.handlePeerRequest(inv)
	acc := make([]byte, 7)
	binary.LittleEndian.PutUint16(acc[0:2], p1.role.WireID)
	acc[2] = protocol.PeerReqPartyInvite0
	_, _ = p2.handlePeerResponse(acc)
	drainCaptured(got2, mu2)

	// Start shared dungeon run.
	ds := &dungeon.Session{RunID: "mp-run-1"}
	ds.Room.X, ds.Room.Y, ds.Room.Map = 0, 0, 1001
	startBody, err := protocol.StartMapUS100(protocol.StartMapState{Position: [2]byte{0, 0}, Seed: 0x12345678, Map: 1001})
	if err != nil {
		t.Fatal(err)
	}
	p1.activeDungeon = ds
	p1.partyStartDungeonRun(ds, []outboundPacket{
		{Name: "dungeon_info_sent", Kind: 0, ID: 28, Payload: []byte{1, 2, 3}},
		{Name: "dungeon_start_map_sent", Kind: 0, ID: 29, Payload: startBody},
	})
	if p2.activeDungeon != ds {
		t.Fatal("expected p2 to share p1's dungeon.Session")
	}
	p2Start := drainCaptured(got2, mu2)
	noti29, ok := hasCapturedID(p2Start, 0, 29)
	if !ok {
		t.Fatal("expected p2 to receive NOTI 29 StartMapUS100")
	}
	if binary.LittleEndian.Uint32(noti29.Payload[3:7]) != 0x12345678 {
		t.Fatalf("expected identical seed in p2 NOTI 29, got %x", binary.LittleEndian.Uint32(noti29.Payload[3:7]))
	}

	// Monster death dedupe & broadcast
	p1.partyBroadcastMonsterDeath(42, protocol.MonsterDeathConfirmed(42), false, false)
	if !p2.partyTryDedupeMonsterDeath(42) {
		t.Fatal("expected duplicate death report for entity 42 to be deduped")
	}
	if _, ok := hasCapturedID(drainCaptured(got2, mu2), 0, 38); !ok {
		t.Fatal("expected p2 to receive NOTI 38 monster death broadcast")
	}

	// Shared card flip (must broadcast ACK 71, NEVER NOTI 36 Fatigue!)
	p1.cardLayoutSent = true
	p2.cardLayoutSent = true
	p1.partyRecordCardPick(0, 1, nil, false)
	p1.partyBroadcastCardSnapshot()
	p2CardPkts := drainCaptured(got2, mu2)
	if _, bad := hasCapturedID(p2CardPkts, 0, 36); bad {
		t.Fatal("card sync MUST NOT send NOTI 36 (Fatigue)!")
	}
	if ack71, ok := hasCapturedID(p2CardPkts, 1, 71); !ok {
		t.Fatal("expected p2 to receive ACK 71 card flip sync")
	} else {
		// Card 1 freeOwner is at offset 1 + 1*4 = 5 (slot 0 == p1)
		if ack71.Payload[5] != 0 {
			t.Fatalf("expected card 1 owned by slot 0 (p1), got %d", ack71.Payload[5])
		}
	}

	// Room move broadcast
	ds2 := &dungeon.Session{RunID: "mp-run-1"}
	ds2.Room.X, ds2.Room.Y, ds2.Room.Map = 1, 0, 1002
	moveBody, _ := protocol.StartMapUS100(protocol.StartMapState{Position: [2]byte{1, 0}, Seed: 0x22334455, Map: 1002})
	p1.partyRoomMoved(ds2, []outboundPacket{
		{Name: "dungeon_move_ack", Kind: 1, ID: 45, Payload: []byte{1}},
		{Name: "dungeon_next_map_sent", Kind: 0, ID: 29, Payload: moveBody},
	})
	if p2.activeDungeon != ds2 {
		t.Fatal("expected p2 activeDungeon updated after room move")
	}
	if _, ok := hasCapturedID(drainCaptured(got2, mu2), 0, 29); !ok {
		t.Fatal("expected p2 to receive NOTI 29 on room move")
	}
}

func TestPartyP2PRelayRealClientsAndAI(t *testing.T) {
	relay, err := startPartyP2PResponder(0)
	if err != nil {
		t.Fatalf("start relay: %v", err)
	}
	defer relay.Close()

	relayAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(relay.Port())}
	cA, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer cA.Close()
	cB, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer cB.Close()

	hub := newWorldHub()
	pA, _, _ := makeTestMPPlayer(hub, 401, 30, "ClientA", 38, 0, 100, 200)
	pB, _, _ := makeTestMPPlayer(hub, 402, 31, "ClientB", 38, 0, 100, 200)
	keyA := peerP2PCipherKey(pA.role.WireID)
	keyB := peerP2PCipherKey(pB.role.WireID)
	aiID := uint16(20001)
	keyAI := peerP2PCipherKey(aiID)

	relay.SetSessionPeersEx(pA, pA.role.WireID, 0, keyA, []p2pRegisteredPeer{
		{Slot: 1, ActorID: pB.role.WireID, CipherKey: keyB, IsAI: false, Session: pB},
		{Slot: 2, ActorID: aiID, CipherKey: keyAI, IsAI: true},
	})
	relay.SetSessionPeersEx(pB, pB.role.WireID, 1, keyB, []p2pRegisteredPeer{
		{Slot: 0, ActorID: pA.role.WireID, CipherKey: keyA, IsAI: false, Session: pA},
		{Slot: 2, ActorID: aiID, CipherKey: keyAI, IsAI: true},
	})

	// Seed Client B's UDP endpoint by sending a handshake PING from B -> relay.
	pingB := packUDPUnreliable(1, 1, buildP2PHandshakeInner(1, dfoP2PMsgPing, 1, pB.role.WireID), keyB)
	if _, err := cB.WriteToUDP(pingB, relayAddr); err != nil {
		t.Fatal(err)
	}
	// B must receive synthetic ACK from AI (slot 2), NOT from A (A hasn't spoken yet).
	buf := make([]byte, 1500)
	_ = cB.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	n, _, err := cB.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("expected AI reply to B: %v", err)
	}
	if buf[1] != 2 {
		t.Fatalf("expected synthetic reply from AI slot 2, got slot %d", buf[1])
	}

	// Now A sends a handshake PING -> relay learns A's addr, relays verbatim to B, AND sends AI reply to A.
	pingA := packUDPUnreliable(0, 1, buildP2PHandshakeInner(0, dfoP2PMsgPing, 1, pA.role.WireID), keyA)
	if _, err := cA.WriteToUDP(pingA, relayAddr); err != nil {
		t.Fatal(err)
	}

	// Verify A receives AI reply (slot 2).
	_ = cA.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	n, _, err = cA.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("expected AI reply to A: %v", err)
	}
	if buf[1] != 2 {
		t.Fatalf("expected synthetic reply from AI slot 2 on A, got slot %d", buf[1])
	}

	// Verify B receives A's verbatim relayed PING (slot 0)!
	_ = cB.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	n, _, err = cB.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("expected relayed packet from A to B: %v", err)
	}
	if n != len(pingA) || buf[1] != 0 {
		t.Fatalf("expected verbatim relayed pingA (%d bytes, slot 0), got %d bytes slot %d", len(pingA), n, buf[1])
	}
	_ = n
}

func TestPartyAIAutoFlipOnCardLayout(t *testing.T) {
	hub := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub, 501, 40, "SoloLead", 38, 0, 100, 200)
	st := p1.aiState()
	st.mu.Lock()
	st.party = []uint16{20001, 20002}
	st.inParty = true
	st.mu.Unlock()

	ds := &dungeon.Session{RunID: "ai-card-run-1", Loaded: true}
	ds.Room.Boss = true
	if !ds.CompletePassiveBossRoom() {
		t.Fatal("expected passive boss room completion")
	}
	p1.activeDungeon = ds
	p1.loot = &loot.Service{}
	p1.resultSent = true
	p1.cardScrolled = true
	p1.cardPlan = &loot.CardPlan{
		Run:          ds.RunID,
		Gold:         50000,
		GoldCardCost: 10000,
		PaidItems:    []loot.CardItem{{Template: 104010674, Amount: 1}},
	}

	pkts, err := p1.cardStage(70, nil)
	if err != nil {
		t.Fatalf("cardStage(70): %v", err)
	}
	if len(pkts) != 2 {
		t.Fatalf("expected ACK 70 + auto ACK 71 for AI party, got %d packets", len(pkts))
	}
	if pkts[0].Kind != 1 || pkts[0].ID != 70 {
		t.Fatalf("expected first packet ACK 70, got %d/%d", pkts[0].Kind, pkts[0].ID)
	}
	if pkts[1].Kind != 1 || pkts[1].ID != 71 || pkts[1].Name != "card_ai_auto_select" {
		t.Fatalf("expected second packet ACK 71 card_ai_auto_select, got %+v", pkts[1])
	}
	snap := pkts[1].Payload
	off := 1
	wantFree := [8]byte{255, 1, 2, 255, 255, 255, 255, 255}
	wantPaid := [8]byte{255, 1, 2, 255, 255, 255, 255, 255}
	for i := 0; i < 8; i++ {
		fo, po, pc := snap[off], snap[off+1], snap[off+2]
		off += 3 + int(pc)*8 + 1
		if fo != wantFree[i] {
			t.Fatalf("card %d freeOwner=%d want %d", i, fo, wantFree[i])
		}
		if po != wantPaid[i] {
			t.Fatalf("card %d paidOwner=%d want %d", i, po, wantPaid[i])
		}
	}
	if off != len(snap) {
		t.Fatalf("snapshot parse len %d != %d", off, len(snap))
	}

	// Simulate player picking free card 0 and verify AI slots 1 & 2 stay flipped.
	p1.cardReceipt = &loot.CardReceipt{Index: 0}
	after := p1.cardSnapshot()
	if after[1] != 0 {
		t.Fatalf("expected player slot 0 on card 0, got %d", after[1])
	}
}

func TestPartySharedCardSnapshotReservesPaidAfterFreePick(t *testing.T) {
	hub := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub, 601, 50, "LeadH", 38, 0, 100, 200)
	p2, _, _ := makeTestMPPlayer(hub, 602, 51, "MateH", 38, 0, 100, 200)

	inv := make([]byte, 7)
	binary.LittleEndian.PutUint16(inv[0:2], p2.role.WireID)
	inv[2] = protocol.PeerReqPartyInvite0
	if _, err := p1.handlePeerRequest(inv); err != nil {
		t.Fatalf("invite p2: %v", err)
	}
	acc := make([]byte, 7)
	binary.LittleEndian.PutUint16(acc[0:2], p1.role.WireID)
	acc[2] = protocol.PeerReqPartyInvite0
	if _, err := p2.handlePeerResponse(acc); err != nil {
		t.Fatalf("accept p2: %v", err)
	}

	// Fill slots 2 & 3 with AI teammates.
	st := p1.aiState()
	st.mu.Lock()
	mgr := p1.ensureTownAILocked()
	pop := mgr.EnsureAreaPopulationWithConfig(38, 0, 100, 200, nil, false, nil, p1.aiPolicy().Town)
	st.mu.Unlock()
	if len(pop) < 2 {
		t.Fatalf("expected at least 2 town AI players, got %d", len(pop))
	}
	for i := 0; i < 2; i++ {
		aiInv := make([]byte, 7)
		binary.LittleEndian.PutUint16(aiInv[0:2], pop[i].ActorID)
		aiInv[2] = protocol.PeerReqPartyInvite0
		if _, err := p1.handlePeerRequest(aiInv); err != nil {
			t.Fatalf("invite AI %d: %v", i, err)
		}
	}

	snap, ok := hub.PartySnapshotOf(p1)
	if !ok || len(snap.Members) != 4 {
		t.Fatalf("expected 4 members (2 humans + 2 AI), got ok=%v len=%d", ok, len(snap.Members))
	}

	ds := &dungeon.Session{RunID: "mp-paid-reserve-1", Loaded: true}
	ds.Room.Boss = true
	p1.activeDungeon = ds
	p1.cardPlan = &loot.CardPlan{
		Run:          ds.RunID,
		Gold:         50000,
		GoldCardCost: 10000,
		PaidItems:    []loot.CardItem{{Template: 104010674, Amount: 1}},
	}
	p2.cardPlan = p1.cardPlan
	p1.partyStartDungeonRun(ds, nil)

	parseSnap := func(t *testing.T, snap []byte) (freeOwners, paidOwners [8]byte) {
		t.Helper()
		off := 1
		for i := 0; i < 8; i++ {
			freeOwners[i] = snap[off]
			paidOwners[i] = snap[off+1]
			pc := snap[off+2]
			off += 3 + int(pc)*8 + 1
		}
		if off != len(snap) {
			t.Fatalf("snapshot parse len %d != %d", off, len(snap))
		}
		return freeOwners, paidOwners
	}

	// Before any human picks, slots 0 & 1 are reserved on both free and paid rows; AI takes cards 2 & 3.
	before, err := p1.partySharedCardSnapshot(-1, -1, false, nil)
	if err != nil {
		t.Fatalf("partySharedCardSnapshot before: %v", err)
	}
	bf, bp := parseSnap(t, before)
	wantPre := [8]byte{255, 255, 2, 3, 255, 255, 255, 255}
	if bf != wantPre || bp != wantPre {
		t.Fatalf("before pick got free=%v paid=%v, want %v", bf, bp, wantPre)
	}

	// Record p1 picking free card 0 with NO paid pick yet.
	p1.partyRecordCardPick(0, 0, nil, false)
	after, err := p1.partySharedCardSnapshot(0, -1, false, nil)
	if err != nil {
		t.Fatalf("partySharedCardSnapshot after free pick: %v", err)
	}
	af, ap := parseSnap(t, after)
	wantFree := [8]byte{0, 255, 2, 3, 255, 255, 255, 255}
	wantPaid := [8]byte{255, 255, 2, 3, 255, 255, 255, 255}
	if af != wantFree {
		t.Fatalf("after free pick got free=%v, want %v", af, wantFree)
	}
	if ap != wantPaid {
		t.Fatalf("after free pick got paid=%v, want %v (AI must not claim reserved paid card)", ap, wantPaid)
	}
}
