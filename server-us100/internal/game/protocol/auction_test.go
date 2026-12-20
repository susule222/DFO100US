package protocol

import (
	"bytes"
	"encoding/binary"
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

func TestAuctionStackableRowStItemInfoLayout(t *testing.T) {
	payload, err := AuctionPagedList(CmdAuctionSearch, 1, []AuctionMaterialRow{
		{ID: 1, Template: 3037, Count: 5, TotalPrice: 13200},
	})
	if err != nil {
		t.Fatalf("AuctionPagedList(count=5): %v", err)
	}
	if len(payload) != 7+AuctionRowSize {
		t.Fatalf("payload len = %d, want %d", len(payload), 7+AuctionRowSize)
	}
	row := payload[7:]
	if got := binary.LittleEndian.Uint32(row[0x14:]); got != 5 {
		t.Fatalf("row[0x14] u32 = %d, want 5", got)
	}
	if got := binary.LittleEndian.Uint32(row[0x19+2:]); got != 3037 {
		t.Fatalf("row[0x19+2] template = %d, want 3037", got)
	}
	if got := row[0x19+6]; got != 0 {
		t.Fatalf("row[0x19+6] upgrade = %d, want 0", got)
	}
	if got := binary.LittleEndian.Uint32(row[0x19+7:]); got != 5 {
		t.Fatalf("row[0x19+7] count = %d, want 5", got)
	}

	payload300, err := AuctionPagedList(CmdAuctionSearch, 1, []AuctionMaterialRow{
		{ID: 2, Template: 3037, Count: 300, TotalPrice: 30000},
	})
	if err != nil {
		t.Fatalf("AuctionPagedList(count=300): %v", err)
	}
	row300 := payload300[7:]
	if got := binary.LittleEndian.Uint32(row300[0x19+7:]); got != 300 {
		t.Fatalf("row300[0x19+7] count = %d, want 300", got)
	}
}
