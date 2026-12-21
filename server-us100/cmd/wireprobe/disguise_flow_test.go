package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"testing"

	"dfolan/internal/character"
	"dfolan/internal/storage"
)

func newDisguiseTestSession() *worldSession {
	state, _ := json.Marshal(character.State{Level: 85})
	return &worldSession{
		role: storage.Character{
			ID:         1,
			WireID:     7,
			Name:       "MorphTester",
			Profession: 2,
			State:      state,
		},
		channelCtx: [2]byte{1, 10},
		characters: &character.Service{},
	}
}

func TestHandleDisguiseAndEnd(t *testing.T) {
	w := newDisguiseTestSession()
	raw, err := hex.DecodeString("03b208000013c09d0000000000000000")
	if err != nil {
		t.Fatal(err)
	}

	// Apply live CMD 211 payload (creature disguise index 2226 from item 10338323).
	pkts, err := w.handleDisguise(raw)
	if err != nil {
		t.Fatalf("handleDisguise failed: %v", err)
	}
	if w.disguiseType != 3 || w.disguiseIndex != 2226 || w.disguiseItem != 10338323 {
		t.Fatalf("unexpected disguise state: type=%d idx=%d item=%d", w.disguiseType, w.disguiseIndex, w.disguiseItem)
	}
	if len(pkts) != 1 || pkts[0].Kind != 0 || pkts[0].ID != 2 {
		t.Fatalf("expected single NOTI 2 packet, got %+v", pkts)
	}
	wantApply, err := w.characters.EntryBasicProbeWithDisguise(w.role, w.channelCtx, 3, 2226)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pkts[0].Payload, wantApply) {
		t.Fatal("NOTI 2 payload mismatch for applied disguise")
	}

	// Invalid payloads must fail without mutating existing disguise state.
	for _, bad := range [][]byte{
		{3, 1, 0, 0},                            // truncated
		{4, 1, 0, 0, 0, 0, 0, 0, 0},             // invalid type
		{3, 0, 0, 0, 0, 0x13, 0xc0, 0x9d, 0x00}, // non-zero type with zero index
	} {
		if _, err := w.handleDisguise(bad); err == nil {
			t.Fatalf("expected error for invalid payload %x", bad)
		}
		if w.disguiseType != 3 || w.disguiseIndex != 2226 || w.disguiseItem != 10338323 {
			t.Fatalf("invalid payload mutated state: type=%d idx=%d item=%d", w.disguiseType, w.disguiseIndex, w.disguiseItem)
		}
	}

	// CMD 212 clears disguise and re-emits NOTI 2 with zeroed disguise fields.
	endPkts, err := w.handleDisguiseEnd()
	if err != nil {
		t.Fatalf("handleDisguiseEnd failed: %v", err)
	}
	if w.disguiseType != 0 || w.disguiseIndex != 0 || w.disguiseItem != 0 {
		t.Fatalf("expected cleared state, got type=%d idx=%d item=%d", w.disguiseType, w.disguiseIndex, w.disguiseItem)
	}
	if len(endPkts) != 1 || endPkts[0].Kind != 0 || endPkts[0].ID != 2 {
		t.Fatalf("expected single NOTI 2 clear packet, got %+v", endPkts)
	}
	wantClear, err := w.characters.EntryBasicProbeWithDisguise(w.role, w.channelCtx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(endPkts[0].Payload, wantClear) {
		t.Fatal("NOTI 2 payload mismatch for cleared disguise")
	}

	// CMD 211 with type=0 also clears active disguise cleanly.
	if _, err := w.handleDisguise(raw); err != nil {
		t.Fatal(err)
	}
	zeroPkts, err := w.handleDisguise(make([]byte, 9))
	if err != nil {
		t.Fatalf("handleDisguise(type=0) failed: %v", err)
	}
	if w.disguiseType != 0 || w.disguiseIndex != 0 || w.disguiseItem != 0 {
		t.Fatalf("expected cleared state after type=0, got type=%d idx=%d item=%d", w.disguiseType, w.disguiseIndex, w.disguiseItem)
	}
	if len(zeroPkts) != 1 || !bytes.Equal(zeroPkts[0].Payload, wantClear) {
		t.Fatalf("unexpected NOTI 2 for type=0 clear: %+v", zeroPkts)
	}
}
