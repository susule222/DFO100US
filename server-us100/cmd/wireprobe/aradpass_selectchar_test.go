package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func TestCharacterSelectPassDesignationAndCallbacks(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "pass_select.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "pass-select-test")
	if err != nil {
		t.Fatal(err)
	}

	pol := events.Neutral()
	pol.Extra.ExtendedEventsEnabled = true
	evPath := filepath.Join(dir, "events.json")
	rawPol, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(evPath, rawPol, 0600); err != nil {
		t.Fatal(err)
	}

	// Simulate Character Select screen: role.ID == 0, loot == nil, account > 0.
	w := &worldSession{
		account:    account,
		eventsPath: evPath,
		characters: &character.Service{Store: store},
	}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	// 1. Before selection, Character Select sync emits NOTI 2216, NOTI 2217 ({1,1}, NoSelector), NOTI 2104 (NoSelector).
	initPkts := w.characterSelectPassPackets(now)
	if len(initPkts) != 3 {
		t.Fatalf("expected 3 initial character-select pass packets, got %d", len(initPkts))
	}
	aux0, err := protocol.DecodeAradPassAux(initPkts[1].Payload)
	if err != nil || aux0.RoyalSelector() != protocol.AradRoyalNoSelector || aux0.Callbacks != [2]byte{1, 1} {
		t.Fatalf("unexpected initial aux: %+v err=%v", aux0, err)
	}
	blitz0, err := protocol.DecodeNewCharacterPassStatus(initPkts[2].Payload)
	if err != nil || blitz0.SelectedRoleNode() != protocol.BlitzNoSelector {
		t.Fatalf("unexpected initial blitz status: node=%#x err=%v", blitz0.SelectedRoleNode(), err)
	}

	// 2. Non-selection event commands must still be refused when role.ID == 0.
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(protocol.EventIDAradPass, 1), now); err == nil {
		t.Fatal("expected CMD 680 to be refused when role.ID == 0")
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDAradPass, 3, 1), now); err == nil {
		t.Fatal("expected non-selection Event 516 CMD 681 to be refused when role.ID == 0")
	}

	// 3. First Royal Arad Pass designation (Event 516, selector 42) succeeds on Character Select.
	pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDAradPass, 1, 42), now)
	if err != nil || len(pkts) != 2 {
		t.Fatalf("first Royal selection failed: pkts=%d err=%v", len(pkts), err)
	}
	if pkts[0].Kind != 1 || pkts[0].ID != protocol.CmdEventQuery || pkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected Royal selection ack: %+v", pkts[0])
	}
	aux1, err := protocol.DecodeAradPassAux(pkts[1].Payload)
	if err != nil || aux1.RoyalSelector() != 42 || aux1.Callbacks != [2]byte{0, 1} {
		t.Fatalf("expected selector=42 callbacks={0,1}, got %+v err=%v", aux1, err)
	}

	// 4. First re-selection to a different character (selector 7) uses the 1 allowed change.
	pkts2, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDAradPass, 1, 7), now)
	if err != nil || len(pkts2) != 2 {
		t.Fatalf("second Royal selection failed: pkts=%d err=%v", len(pkts2), err)
	}
	aux2, err := protocol.DecodeAradPassAux(pkts2[1].Payload)
	if err != nil || aux2.RoyalSelector() != 7 || aux2.Callbacks != [2]byte{0, 0} {
		t.Fatalf("expected selector=7 callbacks={0,0}, got %+v err=%v", aux2, err)
	}

	// 5. Attempting a second change to another character is refused, and state stays at 7.
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDAradPass, 1, 9), now); err == nil {
		t.Fatal("expected Royal selection after change limit exhausted to be refused")
	}

	// 6. Blitz Pass (Event 802) character designation also works with role.ID == 0.
	bpkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDNewCharacterPass, 1, 13), now)
	if err != nil || len(bpkts) != 2 {
		t.Fatalf("Blitz selection failed: pkts=%d err=%v", len(bpkts), err)
	}
	if bpkts[0].Kind != 1 || bpkts[0].ID != protocol.CmdEventQuery || bpkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected Blitz selection ack: %+v", bpkts[0])
	}
	blitz1, err := protocol.DecodeNewCharacterPassStatus(bpkts[1].Payload)
	if err != nil || blitz1.SelectedRoleNode() != 13 {
		t.Fatalf("expected Blitz SelectedRoleNode=13, got %d err=%v", blitz1.SelectedRoleNode(), err)
	}

	// 7. Reloading state preserves both designations on subsequent Character Select sync.
	reloadPkts := w.characterSelectPassPackets(now)
	if len(reloadPkts) != 3 {
		t.Fatalf("expected 3 reload packets, got %d", len(reloadPkts))
	}
	auxReload, err := protocol.DecodeAradPassAux(reloadPkts[1].Payload)
	if err != nil || auxReload.RoyalSelector() != 7 || auxReload.Callbacks != [2]byte{0, 0} {
		t.Fatalf("expected persisted Royal selector=7 callbacks={0,0}, got %+v err=%v", auxReload, err)
	}
	blitzReload, err := protocol.DecodeNewCharacterPassStatus(reloadPkts[2].Payload)
	if err != nil || blitzReload.SelectedRoleNode() != 13 {
		t.Fatalf("expected persisted Blitz node=13, got %d err=%v", blitzReload.SelectedRoleNode(), err)
	}

	// 8. When ExtendedEventsEnabled is false, Character Select pass commands are refused.
	polOff := events.Neutral()
	rawOff, _ := json.Marshal(polOff)
	if err = os.WriteFile(evPath, rawOff, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDAradPass, 1, 9), now); err == nil {
		t.Fatal("expected Event 516 selection refused on Character Select when ExtendedEventsEnabled is false")
	}
}
