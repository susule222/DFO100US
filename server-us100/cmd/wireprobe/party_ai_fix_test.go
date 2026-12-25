package main

import (
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
	"encoding/binary"
	"sync"
	"testing"
)

func inviteAcceptMP(t *testing.T, leader, peer *worldSession) {
	t.Helper()
	inv := make([]byte, 7)
	binary.LittleEndian.PutUint16(inv[0:2], peer.role.WireID)
	inv[2] = protocol.PeerReqPartyInvite0
	if _, err := leader.handlePeerRequest(inv); err != nil {
		t.Fatalf("invite: %v", err)
	}
	acc := make([]byte, 7)
	binary.LittleEndian.PutUint16(acc[0:2], leader.role.WireID)
	acc[2] = protocol.PeerReqPartyInvite0
	if _, err := peer.handlePeerResponse(acc); err != nil {
		t.Fatalf("accept: %v", err)
	}
}

func TestPartySettlementExitSyncAndSingleAIRetryReset(t *testing.T) {
	// 1. Single human + AI party retry resets shared partyDungeonRun.
	hub1 := newWorldHub()
	lead, _, _ := makeTestMPPlayer(hub1, 701, 60, "SoloAILead", 38, 0, 100, 200)
	st := lead.aiState()
	st.mu.Lock()
	mgr := lead.ensureTownAILocked()
	pop := mgr.EnsureAreaPopulationWithConfig(38, 0, 100, 200, nil, false, nil, lead.aiPolicy().Town)
	st.mu.Unlock()
	if len(pop) < 1 {
		t.Fatalf("expected at least 1 town AI")
	}
	aiInv := make([]byte, 7)
	binary.LittleEndian.PutUint16(aiInv[0:2], pop[0].ActorID)
	aiInv[2] = protocol.PeerReqPartyInvite0
	if _, err := lead.handlePeerRequest(aiInv); err != nil {
		t.Fatalf("invite AI: %v", err)
	}

	run1 := &dungeon.Session{RunID: "run-1", Loaded: true, Dead: map[uint16]bool{}}
	lead.activeDungeon = run1
	lead.partyStartDungeonRun(run1, nil)
	pr1, ok := lead.partyRun()
	if !ok {
		t.Fatal("expected partyDungeonRun after start")
	}
	pr1.mu.Lock()
	pr1.DeadConfirmed[4096] = true
	pr1.FreeChoices[0] = 2
	pr1.mu.Unlock()

	run2 := &dungeon.Session{RunID: "run-2", Loaded: true, Dead: map[uint16]bool{}}
	lead.partySettlementExitSync(protocol.SettlementExit{State: 1, Option: 0}, run2, nil)
	pr2, ok := lead.partyRun()
	if !ok {
		t.Fatal("expected fresh partyDungeonRun after retry")
	}
	if pr2 == pr1 || pr2.Shared != run2 || pr2.DeadConfirmed[4096] || pr2.FreeChoices[0] != 0xff {
		t.Fatalf("retry did not reset partyDungeonRun cleanly: same=%v dead=%v fc=%d", pr2 == pr1, pr2.DeadConfirmed[4096], pr2.FreeChoices[0])
	}

	// Option 2 clears partyDungeonRun.
	lead.partySettlementExitSync(protocol.SettlementExit{State: 1, Option: 2}, nil, nil)
	if _, ok := lead.partyRun(); ok {
		t.Fatal("expected partyDungeonRun cleared after return-to-town")
	}

	// 2. Multi-human party: State 2 focus sync, Option 1 select dungeon, Option 2 return to town.
	hub2 := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub2, 711, 70, "MP1", 38, 0, 100, 200)
	p2, p2Got, p2Mu := makeTestMPPlayer(hub2, 712, 71, "MP2", 38, 0, 100, 200)
	inviteAcceptMP(t, p1, p2)

	ds := &dungeon.Session{RunID: "mp-exit-1", Loaded: true, Dead: map[uint16]bool{}}
	p1.activeDungeon = ds
	p1.partyStartDungeonRun(ds, nil)
	drainCaptured(p2Got, p2Mu)

	// Focus sync (State == 2) broadcasts ACK 72 to peer.
	p1.partySettlementExitSync(protocol.SettlementExit{State: 2, Option: 1}, nil, nil)
	got := drainCaptured(p2Got, p2Mu)
	if _, ok := hasCapturedID(got, 1, 72); !ok {
		t.Fatalf("expected ACK 72 focus sync on p2, got %+v", got)
	}

	// Option 1 (Select Dungeon) clears p2.activeDungeon and delivers ACK 72 + NOTI 27.
	leaderPlan := []outboundPacket{
		{Name: "dungeon_selection_sent", Kind: 0, ID: 27, Payload: make([]byte, 36)},
	}
	p1.partySettlementExitSync(protocol.SettlementExit{State: 1, Option: 1}, nil, leaderPlan)
	got = drainCaptured(p2Got, p2Mu)
	if p2.activeDungeon != nil {
		t.Fatal("expected p2.activeDungeon cleared on Option 1")
	}
	if _, ok := hasCapturedID(got, 1, 72); !ok {
		t.Fatalf("expected ACK 72 on p2 for Option 1, got %+v", got)
	}
	if _, ok := hasCapturedID(got, 0, 27); !ok {
		t.Fatalf("expected NOTI 27 on p2 for Option 1, got %+v", got)
	}

	// Option 2 (Return to Town) sends ACK 72 to p2 and clears party.Dungeon.
	ds2 := &dungeon.Session{RunID: "mp-exit-2", Loaded: true, Dead: map[uint16]bool{}}
	p1.activeDungeon = ds2
	p1.partyStartDungeonRun(ds2, nil)
	drainCaptured(p2Got, p2Mu)

	p1.partySettlementExitSync(protocol.SettlementExit{State: 1, Option: 2}, nil, nil)
	got = drainCaptured(p2Got, p2Mu)
	if _, ok := p1.partyRun(); ok {
		t.Fatal("expected party.Dungeon cleared after Option 2")
	}
	if _, ok := hasCapturedID(got, 1, 72); !ok {
		t.Fatalf("expected ACK 72 on p2 for Option 2, got %+v", got)
	}
	if _, ok := hasCapturedID(got, 0, 23); !ok {
		t.Fatalf("expected NOTI 23 town return on p2 for Option 2, got %+v", got)
	}
}

func TestPartySharedCardSnapshotHandlesCollisions(t *testing.T) {
	hub := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub, 801, 80, "Col1", 38, 0, 100, 200)
	p2, _, _ := makeTestMPPlayer(hub, 802, 81, "Col2", 38, 0, 100, 200)
	inviteAcceptMP(t, p1, p2)

	ds := &dungeon.Session{RunID: "mp-col-1", Loaded: true}
	p1.activeDungeon = ds
	p1.cardPlan = &loot.CardPlan{Run: ds.RunID}
	p2.cardPlan = p1.cardPlan
	p1.partyStartDungeonRun(ds, nil)

	// Both humans record card index 1 on both free and paid rows.
	p1.partyRecordCardPick(0, 1, nil, false)
	p2.partyRecordCardPick(0, 1, nil, false)
	p1.partyRecordCardPick(1, 1, []protocol.CardReward{{Template: 100, Amount: 1}}, false)
	p2.partyRecordCardPick(1, 1, []protocol.CardReward{{Template: 200, Amount: 1}}, false)

	snap, err := p1.partySharedCardSnapshot(1, 1, false, nil)
	if err != nil {
		t.Fatalf("partySharedCardSnapshot: %v", err)
	}
	off := 1
	var freeOwners, paidOwners [8]byte
	for i := 0; i < 8; i++ {
		freeOwners[i] = snap[off]
		paidOwners[i] = snap[off+1]
		pc := snap[off+2]
		off += 3 + int(pc)*8 + 1
	}
	// Slot 0 keeps card 1; slot 1 is placed in lowest open card (0) without clobbering slot 0.
	if freeOwners[1] != 0 || freeOwners[0] != 1 {
		t.Fatalf("free collision not resolved: %v", freeOwners)
	}
	if paidOwners[1] != 0 || paidOwners[0] != 1 {
		t.Fatalf("paid collision not resolved: %v", paidOwners)
	}
}

func TestMonsterDeathAtRemapsAIKillerWithoutDeadlock(t *testing.T) {
	hub := newWorldHub()
	lead, _, _ := makeTestMPPlayer(hub, 901, 90, "KillLead", 38, 0, 100, 200)
	st := lead.aiState()
	st.mu.Lock()
	mgr := lead.ensureTownAILocked()
	pop := mgr.EnsureAreaPopulationWithConfig(38, 0, 100, 200, nil, false, nil, lead.aiPolicy().Town)
	st.mu.Unlock()
	if len(pop) < 1 {
		t.Fatal("expected town AI")
	}
	aiID := pop[0].ActorID
	aiInv := make([]byte, 7)
	binary.LittleEndian.PutUint16(aiInv[0:2], aiID)
	aiInv[2] = protocol.PeerReqPartyInvite0
	if _, err := lead.handlePeerRequest(aiInv); err != nil {
		t.Fatalf("invite AI: %v", err)
	}

	boss := protocol.DungeonMonster{Entity: 4096, Level: 5, Template: 1001, Rank: 3, Team: 100}
	room := catalog.DungeonRoom{X: 0, Y: 0, Map: 9001, Boss: true}
	ds := &dungeon.Session{
		RunID:      "kill-remap-1",
		Definition: catalog.DungeonDefinition{ID: 1},
		Maze:       catalog.DungeonMaze{Start: [2]byte{0, 0}, Boss: [2]byte{0, 0}, Rooms: []catalog.DungeonRoom{room}},
		Room:       room,
		Monsters:   []protocol.DungeonMonster{boss},
		Loaded:     true,
		Dead:       map[uint16]bool{},
		Visited:    map[uint32][]protocol.DungeonMonster{9001: {boss}},
	}
	lead.activeDungeon = ds

	// Concurrent party snapshot reads + monsterDeathAt should never deadlock.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_, _ = hub.PartySnapshotOf(lead)
		}
	}()
	// Encode minimal passive/unowned CMD 39 (112B) killed by aiID.
	req := make([]byte, 112)
	binary.LittleEndian.PutUint16(req[0:2], 13099) // non-monster entity
	binary.LittleEndian.PutUint16(req[2:4], aiID)
	_, _ = lead.monsterDeathAt(req, ds.StartedAt)
	wg.Wait()
}

func TestPartyClearDungeonRunIfEmptyPreservesActivePeer(t *testing.T) {
	hub := newWorldHub()
	p1, _, _ := makeTestMPPlayer(hub, 951, 95, "StayLead", 38, 0, 100, 200)
	p2, _, _ := makeTestMPPlayer(hub, 952, 96, "LeavePeer", 38, 0, 100, 200)
	inviteAcceptMP(t, p1, p2)

	ds := &dungeon.Session{RunID: "mp-cmd42-1", Loaded: true, Dead: map[uint16]bool{}}
	p1.activeDungeon = ds
	p1.partyStartDungeonRun(ds, nil)

	// p2 leaves early via CMD 42 while p1 is still in the dungeon -> party.Dungeon stays alive.
	p2.partyClearDungeonRunIfEmpty()
	p2.activeDungeon = nil
	if _, ok := p1.partyRun(); !ok {
		t.Fatal("expected party.Dungeon preserved while p1 is still inside dungeon")
	}

	// p1 then also leaves via CMD 42 -> no other real member active -> party.Dungeon cleared.
	p1.partyClearDungeonRunIfEmpty()
	p1.activeDungeon = nil
	if _, ok := p1.partyRun(); ok {
		t.Fatal("expected party.Dungeon cleared once last real member left")
	}
}
