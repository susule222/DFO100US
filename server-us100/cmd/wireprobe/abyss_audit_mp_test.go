package main

import (
	"dfolan/internal/db100"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestMultiplayerHellRetryChargesOnceAndRefusalAttributesPeerSlot(t *testing.T) {
	hellDef := classicHellDef(85, 70, 22)
	leader, lstore := makeHellTicketFixture(t, 85, hellDef, 17,
		[]inventory.BagItem{{Slot: 10, Template: 3330, Amount: 60}}, nil,
	)
	peer, pstore := makeHellTicketFixture(t, 85, hellDef, 17,
		[]inventory.BagItem{{Slot: 10, Template: 3330, Amount: 5}}, nil,
	)
	leader.role.WireID = 10
	peer.role.WireID = 11
	hub := newWorldHub()
	leader.hub = hub
	peer.hub = hub
	party := &multiParty{
		ID:          88,
		LeaderActor: leader.role.WireID,
		Members: []partyMember{
			{ActorID: leader.role.WireID, Session: leader},
			{ActorID: peer.role.WireID, Session: peer},
		},
	}
	leader.party = party
	peer.party = party
	hub.parties[party.ID] = party

	// 1. Peer (slot 1) lacks tickets -> refusal plan must attribute slot 1, not slot 0.
	_, _, err := leader.selectDungeonAt(hellSelectReq(85, 2, 1), time.Now())
	if !errors.Is(err, ErrHellTicketInsufficient) {
		t.Fatalf("expected ErrHellTicketInsufficient, got %v", err)
	}
	refusal := leader.dungeonSelectRefusalPlan(err)
	var gotAck16 *outboundPacket
	for i := range refusal {
		if refusal[i].Kind == 1 && refusal[i].ID == 16 {
			gotAck16 = &refusal[i]
			break
		}
	}
	if gotAck16 == nil || len(gotAck16.Payload) != 4 || gotAck16.Payload[3] != 1 {
		t.Fatalf("expected ACK 16 refusal attributing peer slot 1, got %+v", gotAck16)
	}

	// 2. Give peer 60 invitations and run initial Hell selection.
	ch := loadFixtureChar(t, pstore)
	bag, err := inventory.ReadBag(ch.State)
	if err != nil {
		t.Fatal(err)
	}
	bag.Items[0].Amount = 60
	st, err := inventory.SaveBag(ch.State, bag)
	if err != nil {
		t.Fatal(err)
	}
	peer.role.State = st
	if err := pstore.Database().Mutate(func(tx *db100.Tx) error {
		var stMap map[string]any
		if err := json.Unmarshal(st, &stMap); err != nil {
			return err
		}
		return tx.Put("characters", "1", map[string]any{
			"id":             ch.ID,
			"account_id":     ch.AccountID,
			"wire_id":        peer.role.WireID,
			"config_version": ch.ConfigVersion,
			"state":          stMap,
		})
	}); err != nil {
		t.Fatal(err)
	}
	run, _, err := leader.selectDungeonAt(hellSelectReq(85, 2, 1), time.Now())
	if err != nil {
		t.Fatalf("initial Hell select failed: %v", err)
	}
	if got := bagQty(t, loadFixtureChar(t, lstore).State, 3330); got != 38 {
		t.Fatalf("leader after initial entry: expected 38, got %d", got)
	}
	if got := bagQty(t, loadFixtureChar(t, pstore).State, 3330); got != 38 {
		t.Fatalf("peer after initial entry: expected 38, got %d", got)
	}
	leader.pendingPeerHellTickets = nil
	leader.activeDungeon = run
	leader.activeDungeon.HellMode2 = 1
	leader.activeDungeon.Loaded = true
	leader.activeDungeon.Room.Boss = true
	leader.activeDungeon.Room.X = leader.activeDungeon.Maze.Boss[0]
	leader.activeDungeon.Room.Y = leader.activeDungeon.Maze.Boss[1]
	leader.activeDungeon.Monsters = nil
	if !leader.activeDungeon.CompletePassiveBossRoom() {
		t.Fatal("failed to mark fixture dungeon completed")
	}
	leader.completionSent = true
	leader.resultSent = true
	leader.cardScrolled = true
	leader.cardLayoutSent = true
	leader.loot = &loot.Service{}
	leader.cardPlan = &loot.CardPlan{Run: run.RunID}
	leader.cardReceipt = &loot.CardReceipt{}

	// 3. Retry (CMD 72 State=1, Option=0, Source=1) copies worldSession;
	//    leader must be charged ONCE (38 -> 16), peer charged ONCE (38 -> 16),
	//    and pendingPeerHellTickets preserved on leader.
	exitReq := make([]byte, 16)
	exitReq[0] = 1 // State 1: confirm exit
	exitReq[1] = 0 // Option 0: Retry
	exitReq[2] = 1 // literal source 1
	pending, _, err := leader.settlementExit(exitReq)
	if err != nil {
		t.Fatalf("settlementExit Option 0 retry failed: %v", err)
	}
	if pending == nil {
		t.Fatal("expected retry settlementExit to return next dungeon session")
	}
	if got := bagQty(t, loadFixtureChar(t, lstore).State, 3330); got != 16 {
		t.Fatalf("leader after retry: expected 38-22=16 (charged once), got %d", got)
	}
	if got := bagQty(t, loadFixtureChar(t, pstore).State, 3330); got != 16 {
		t.Fatalf("peer after retry: expected 38-22=16 (charged once), got %d", got)
	}
	if len(leader.pendingPeerHellTickets[peer]) == 0 {
		t.Fatalf("expected pendingPeerHellTickets preserved for peer after retry, got %+v", leader.pendingPeerHellTickets)
	}
}
