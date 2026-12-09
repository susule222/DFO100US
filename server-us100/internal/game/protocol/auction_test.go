package protocol

import (
	"bytes"
	"testing"
)

func TestAuctionHallState(t *testing.T) {
	if NotiAuctionState != 183 {
		t.Fatalf("NotiAuctionState = %d, want 183", NotiAuctionState)
	}
	for _, tc := range []struct {
		state byte
		want  []byte
	}{
		{AuctionHallClosed, []byte{0}},
		{AuctionHallOpenNotify, []byte{1}},
		{AuctionHallOpenSilent, []byte{2}},
	} {
		got := AuctionHallState(tc.state)
		if !bytes.Equal(got, tc.want) {
			t.Fatalf("AuctionHallState(%d) = %x, want %x", tc.state, got, tc.want)
		}
	}
}
