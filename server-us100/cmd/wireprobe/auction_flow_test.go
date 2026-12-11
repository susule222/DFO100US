package main

import (
	"bytes"
	"encoding/binary"
	"testing"

	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
)

func TestAuctionCommandNativeReplies(t *testing.T) {
	price := make([]byte, 12)
	binary.LittleEndian.PutUint32(price, 6601)
	priceAck := make([]byte, 59)
	priceAck[0] = 1
	binary.LittleEndian.PutUint32(priceAck[1:], 6601)
	search := make([]byte, 74+2*8)
	search[6] = 2
	search[73] = 7 // native search has three u16 extension filters and a tail
	search[len(search)-1] = 2
	raidBid := []byte{1, 0x40, 0x42, 0x0f, 0}
	for _, tt := range []struct {
		id     uint16
		ackID  uint16
		body   []byte
		ack    []byte
		result string
	}{
		{182, 182, price, priceAck, "no_price_history"},
		{186, 186, search, []byte{1, 0, 0, 0, 0, 0, 0}, "empty_local_market"},
		{187, 186, make([]byte, 80), []byte{1, 0, 0, 0, 0, 0, 0}, "empty_local_market"},
		{188, 188, nil, []byte{1, 0, 0}, "empty_local_market"},
		{189, 189, nil, []byte{1, 0, 0}, "empty_local_market"},
		{1839, 1839, nil, []byte{1, 0}, "empty_local_market"},
		{1837, 1837, []byte{0x59, 0x04, 0, 0, 0, 0, 0, 0}, []byte{1}, "auction_bookmark"},
		{1838, 1838, []byte{0x59, 0x04, 0, 0, 0, 0, 0, 0}, []byte{1}, "auction_bookmark"},
		{183, 183, make([]byte, 32), []byte{0, 0x8c, 0}, "market_settlement_unavailable"},
		{184, 184, make([]byte, 8), []byte{0, 0x8c, 0}, "market_settlement_unavailable"},
		{185, 185, make([]byte, 16), []byte{0, 0x8c, 0}, "market_settlement_unavailable"},
		{334, 334, make([]byte, 20), []byte{0, 0x8c, 0}, "market_settlement_unavailable"},
		{1901, 1901, raidBid, []byte{0, 19, 0}, "no_active_raid_auction"},
		{1901, 1901, append([]byte{2}, raidBid[1:]...), []byte{0, 0x99, 0}, "invalid_body"},
		{186, 186, search[:74], []byte{0, 0x99, 0}, "invalid_body"},
	} {
		if !protocol.IsAuctionCommand(tt.id) {
			t.Fatalf("CMD %d not routed", tt.id)
		}
		keys := make([]byte, wire.SessionKeyBytes)
		plain := tt.body
		if len(plain) > 0 {
			ciphertext, err := wire.EncryptPayload(keys, tt.id, tt.body)
			if err != nil {
				t.Fatal(err)
			}
			plain, err = wire.DecryptPayload(keys, tt.id, ciphertext)
			if err != nil {
				t.Fatal(err)
			}
		}
		pkt, result := auctionCommandPlan(tt.id, plain)
		if pkt.Kind != 1 || pkt.ID != tt.ackID || !bytes.Equal(pkt.Payload, tt.ack) || result != tt.result {
			t.Fatalf("CMD %d: ACK %+v, result %s, want ackID=%d %x %s", tt.id, pkt, result, tt.ackID, tt.ack, tt.result)
		}
	}
}

func TestAuctionCommandMalformedAndUnrelated(t *testing.T) {
	search := make([]byte, 80)
	search[79] = 1
	for _, tt := range []struct {
		id   uint16
		body []byte
	}{
		{186, search},
		{186, make([]byte, 73)},
		{186, make([]byte, 88)},
		{187, make([]byte, 75)},
		{188, []byte{1}},
		{189, make([]byte, 16)},
		{1839, []byte{1}},
		{1901, []byte{0, 1}},
	} {
		pkt, result := auctionCommandPlan(tt.id, tt.body)
		if result != "invalid_body" || !bytes.Equal(pkt.Payload, []byte{0, 0x99, 0}) {
			t.Errorf("CMD %d: malformed request was not refused", tt.id)
		}
	}
	for _, id := range []uint16{585, 1396, 2067, 2068, 2069} {
		if protocol.IsAuctionCommand(id) {
			t.Errorf("CMD %d must remain outside this command handler", id)
		}
	}
}

func TestEntryPayloadsIncludesAuctionStateBeforeComplete(t *testing.T) {
	p := entryPayloads{
		AuctionState: protocol.AuctionHallState(protocol.AuctionHallOpenSilent),
		Complete:     protocol.EnterGameworldComplete(),
	}
	pkts := p.packets()
	auctionIdx, completeIdx := -1, -1
	for i, pkt := range pkts {
		switch pkt.Name {
		case "auction_state_initialized":
			auctionIdx = i
			if pkt.Kind != 0 || pkt.ID != protocol.NotiAuctionState || !bytes.Equal(pkt.Payload, []byte{protocol.AuctionHallOpenSilent}) {
				t.Fatalf("unexpected auction_state_initialized packet: %+v", pkt)
			}
		case "enter_gameworld_complete_sent":
			completeIdx = i
		}
	}
	if auctionIdx < 0 || completeIdx < 0 || auctionIdx >= completeIdx {
		t.Fatalf("auction_state_initialized (%d) must precede enter_gameworld_complete_sent (%d)", auctionIdx, completeIdx)
	}

	keys := make([]byte, wire.SessionKeyBytes)
	for i := range keys {
		keys[i] = byte(i%127 + 1)
	}
	prepared, err := preparePackets(keys, pkts)
	if err != nil {
		t.Fatalf("preparePackets: %v", err)
	}
	var foundCipher []byte
	for _, prep := range prepared {
		if prep.Kind == 0 && prep.ID == protocol.NotiAuctionState {
			foundCipher = prep.Raw[wire.ServerHeaderSize:]
			break
		}
	}
	if len(foundCipher) == 0 {
		t.Fatalf("prepared NOTI 183 frame missing")
	}
	decoded, err := wire.DecryptPayload(keys, protocol.NotiAuctionState, foundCipher)
	if err != nil {
		t.Fatalf("DecryptPayload(NOTI 183): %v", err)
	}
	if len(decoded) < 1 || decoded[0] != protocol.AuctionHallOpenSilent {
		t.Fatalf("decoded NOTI 183 payload = %x, want first byte %d", decoded, protocol.AuctionHallOpenSilent)
	}
	for _, b := range decoded[1:] {
		if b != 0 {
			t.Fatalf("nonzero cipher padding byte in NOTI 183: %x", decoded)
		}
	}
}
