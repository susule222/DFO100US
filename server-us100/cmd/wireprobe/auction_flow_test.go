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
		body   []byte
		ack    []byte
		result string
	}{
		{182, price, priceAck, "no_price_history"},
		{186, search, []byte{1, 0, 0, 0, 0, 0, 0}, "empty_local_market"},
		{188, nil, []byte{1, 0, 0}, "empty_local_market"},
		{189, nil, []byte{1, 0, 0}, "empty_local_market"},
		{183, make([]byte, 32), []byte{0, 0x8c, 0}, "market_settlement_unavailable"},
		{184, make([]byte, 8), []byte{0, 0x8c, 0}, "market_settlement_unavailable"},
		{185, make([]byte, 16), []byte{0, 0x8c, 0}, "market_settlement_unavailable"},
		{334, make([]byte, 20), []byte{0, 0x8c, 0}, "market_settlement_unavailable"},
		{1901, raidBid, []byte{0, 19, 0}, "no_active_raid_auction"},
		{1901, append([]byte{2}, raidBid[1:]...), []byte{0, 0x99, 0}, "invalid_body"},
		{186, search[:74], []byte{0, 0x99, 0}, "invalid_body"},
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
		if pkt.Kind != 1 || pkt.ID != tt.id || !bytes.Equal(pkt.Payload, tt.ack) || result != tt.result {
			t.Fatalf("CMD %d: ACK %+v, result %s, want %x %s", tt.id, pkt, result, tt.ack, tt.result)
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
		{188, []byte{1}},
		{189, make([]byte, 16)},
		{1901, []byte{0, 1}},
	} {
		pkt, result := auctionCommandPlan(tt.id, tt.body)
		if result != "invalid_body" || !bytes.Equal(pkt.Payload, []byte{0, 0x99, 0}) {
			t.Errorf("CMD %d: malformed request was not refused", tt.id)
		}
	}
	for _, id := range []uint16{187, 585, 1396, 1837, 2067, 2068, 2069} {
		if protocol.IsAuctionCommand(id) {
			t.Errorf("CMD %d must remain outside this command handler", id)
		}
	}
}
