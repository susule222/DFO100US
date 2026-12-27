package main

import (
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/binary"
	"path/filepath"
	"sync"
	"testing"
)

func TestMirrorPartyAIRegistersCanonicalAIInPeerManager(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	hub := newWorldHub()
	leader := &worldSession{role: storage.Character{ID: 1, WireID: 10, Name: "Leader"}, level: 95, professions: charsCat, hub: hub}
	peer := &worldSession{role: storage.Character{ID: 2, WireID: 11, Name: "Peer"}, level: 95, professions: charsCat, hub: hub}

	mgrA := leader.ensureTownAILocked()
	sharedAI := mgrA.spawnRandomAIWithLevelRange(1, 1, 100, 100, 90, 90)
	sharedAI.Name = "SharedAlly"

	// Create a colliding local AI with the exact same ActorID in peer's manager.
	mgrB := peer.ensureTownAILocked()
	colliding := mgrB.spawnRandomAIWithLevelRange(1, 1, 200, 200, 40, 40)
	colliding.Name = "LocalCollider"
	mgrB.areaRoster[aiAreaKey(1, 1)] = []*townAIPlayer{colliding}
	if colliding.ActorID != sharedAI.ActorID {
		t.Fatalf("expected colliding ActorID %d, got %d", sharedAI.ActorID, colliding.ActorID)
	}

	party := &multiParty{
		ID:          88,
		LeaderActor: leader.role.WireID,
		Members: []partyMember{
			{ActorID: leader.role.WireID, Session: leader},
			{ActorID: peer.role.WireID, Session: peer},
			{ActorID: sharedAI.ActorID, IsAI: true, AI: sharedAI},
		},
	}
	leader.party = party
	peer.party = party
	hub.parties[party.ID] = party

	hub.mirrorPartyAIToSessions(snapshotPartyLocked(party))

	got, ok := mgrB.Lookup(sharedAI.ActorID)
	if !ok || got != sharedAI {
		t.Fatalf("expected peer townAIManager to resolve shared AI %p (%s), got %p", sharedAI, sharedAI.Name, got)
	}
	for _, r := range mgrB.areaRoster[aiAreaKey(1, 1)] {
		if r == colliding {
			t.Fatal("colliding local random AI was not evicted from peer areaRoster")
		}
	}
}

func TestClearSelectedWorldUnregistersBeforeClearingPositionAndResetsParty(t *testing.T) {
	hub := newWorldHub()
	var leftNotis []outboundPacket
	w1 := &worldSession{
		role:       storage.Character{ID: 1, WireID: 10, Name: "Alice"},
		level:      95,
		hub:        hub,
		channelCtx: [2]byte{1, 1},
		state:      storage.WorldState{Position: storage.WorldPosition{Town: 1, Area: 2, X: 100, Y: 100}},
	}
	w2 := &worldSession{
		role:       storage.Character{ID: 2, WireID: 11, Name: "Bob"},
		level:      95,
		hub:        hub,
		channelCtx: [2]byte{1, 1},
		state:      storage.WorldState{Position: storage.WorldPosition{Town: 1, Area: 2, X: 120, Y: 100}},
		pushPacket: func(kind byte, id uint16, payload []byte) error {
			leftNotis = append(leftNotis, outboundPacket{Kind: kind, ID: id, Payload: payload})
			return nil
		},
	}
	hub.Register(w1)
	hub.Register(w2)
	st := w1.aiState()
	st.inParty = true
	st.party = []uint16{20001}
	st.leaderActor = 20001

	clearSelectedWorld(w1)

	if st.inParty || len(st.party) != 0 || st.leaderActor != 0 {
		t.Fatalf("expected party flags reset by clearSelectedWorld, got inParty=%v party=%v leader=%d", st.inParty, st.party, st.leaderActor)
	}
	sawLeave := false
	for _, pkt := range leftNotis {
		if pkt.Kind == 0 && pkt.ID == 23 {
			sawLeave = true
		}
	}
	if !sawLeave {
		t.Fatal("expected BroadcastAreaLeave NOTI 23 before clearing w1 position")
	}
}

func TestPartyKickBlockedInsideDungeon(t *testing.T) {
	hub := newWorldHub()
	w := &worldSession{
		role:          storage.Character{ID: 1, WireID: 10, Name: "Leader"},
		level:         95,
		hub:           hub,
		activeDungeon: &dungeon.Session{RunID: "run-1"},
	}
	party := &multiParty{
		ID:          55,
		LeaderActor: 10,
		Members: []partyMember{
			{ActorID: 10, Session: w},
			{ActorID: 20001, IsAI: true},
		},
	}
	w.party = party
	hub.parties[party.ID] = party

	// CMD 13 targeting AI teammate 20001 inside dungeon must keep member.
	leaveReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(leaveReq[0:4], 20001)
	if _, err := w.handlePartyLeaveOrKick(leaveReq); err != nil {
		t.Fatal(err)
	}
	if len(party.Members) != 2 {
		t.Fatalf("CMD 13 inside dungeon must not kick AI teammate; members=%d", len(party.Members))
	}

	// CMD 14 targeting slot 1 inside dungeon must keep member.
	if _, err := w.handlePartyKick([]byte{1}); err != nil {
		t.Fatal(err)
	}
	if len(party.Members) != 2 {
		t.Fatalf("CMD 14 inside dungeon must not kick AI teammate; members=%d", len(party.Members))
	}
}

func TestSyncAIPartyLevelAndPartyChatBroadcastToRealPeers(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	hub := newWorldHub()
	var peerPkts []outboundPacket
	leader := &worldSession{role: storage.Character{ID: 1, WireID: 10, Name: "Leader"}, level: 95, professions: charsCat, hub: hub}
	peer := &worldSession{
		role:        storage.Character{ID: 2, WireID: 11, Name: "Peer"},
		level:       95,
		professions: charsCat,
		hub:         hub,
		pushPacket: func(kind byte, id uint16, payload []byte) error {
			peerPkts = append(peerPkts, outboundPacket{Kind: kind, ID: id, Payload: payload})
			return nil
		},
	}
	ai := leader.ensureTownAILocked().spawnRandomAIWithLevelRange(1, 1, 100, 100, 60, 60)
	party := &multiParty{
		ID:          99,
		LeaderActor: 10,
		Members: []partyMember{
			{ActorID: 10, Session: leader},
			{ActorID: 11, Session: peer},
			{ActorID: ai.ActorID, IsAI: true, AI: ai},
		},
	}
	leader.party = party
	peer.party = party
	hub.parties[party.ID] = party
	hub.mirrorPartyAIToSessions(snapshotPartyLocked(party))

	// Level sync must emit NOTI 2 to leader AND push to peer.
	pkts := leader.syncAIPartyLevelPackets()
	if len(pkts) == 0 {
		t.Fatal("expected level sync packets for out-of-range AI")
	}
	var sawPeerLevelSync bool
	for _, p := range peerPkts {
		if p.Kind == 0 && p.ID == 2 {
			sawPeerLevelSync = true
		}
	}
	if !sawPeerLevelSync {
		t.Fatal("expected syncAIPartyLevelPackets to push NOTI 2 to real party peer")
	}

	// Party chat AI reply must also broadcast to peer.
	peerPkts = nil
	msg := "hello team"
	chatReq := make([]byte, 7+4+len(msg))
	chatReq[0] = protocol.ChatTypeParty
	binary.LittleEndian.PutUint32(chatReq[7:11], uint32(len(msg)))
	copy(chatReq[11:], msg)
	if _, err := leader.handleChat(chatReq); err != nil {
		t.Fatalf("handleChat failed: %v", err)
	}
	chatCount := 0
	for _, p := range peerPkts {
		if p.Kind == 0 && p.ID == protocol.NotiChat {
			chatCount++
		}
	}
	if chatCount < 2 {
		t.Fatalf("expected peer to receive both player echo and AI party reply (got %d NotiChat)", chatCount)
	}
}

func TestEnsurePlayerIsAIPartyLeaderConcurrentSafe(t *testing.T) {
	hub := newWorldHub()
	w := &worldSession{role: storage.Character{ID: 1, WireID: 10, Name: "Leader"}, level: 95, hub: hub}
	party := &multiParty{
		ID:          66,
		LeaderActor: 20001,
		Members: []partyMember{
			{ActorID: 20001, IsAI: true},
			{ActorID: 10, Session: w},
		},
	}
	w.party = party
	hub.parties[party.ID] = party
	w.aiState().party = []uint16{20001}
	w.aiState().leaderActor = 20001

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = w.ensurePlayerIsAIPartyLeaderPlan()
		}()
	}
	wg.Wait()
	if party.LeaderActor != 10 || party.Members[0].ActorID != 10 {
		t.Fatalf("expected player restored as hub leader at slot 0, got leader=%d members=%+v", party.LeaderActor, party.Members)
	}
	if w.aiState().leaderActor != 0 {
		t.Fatalf("expected st.leaderActor == 0, got %d", w.aiState().leaderActor)
	}
}
