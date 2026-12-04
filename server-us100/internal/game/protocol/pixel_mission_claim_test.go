package protocol

import (
	"encoding/binary"
	"testing"
)

func TestPixelMissionClaimCarriesSourceRecordID(t *testing.T) {
	var b [16]byte
	binary.LittleEndian.PutUint32(b[:], EventIDPixelWarrior)
	binary.LittleEndian.PutUint32(b[4:], 3)
	binary.LittleEndian.PutUint32(b[8:], 0x539) // fixture ID, intentionally not display row 2
	want := PixelMissionClaimRequest{Lane: PixelLimitedMission, RecordID: 0x539}
	for _, p := range [][]byte{b[:12], b[:]} {
		if got, err := DecodePixelMissionClaim(CmdEventAction, p); err != nil || got != want {
			t.Fatalf("wrong Pixel mission command: %+v %v", got, err)
		}
	}
	if _, err := DecodePixelMissionClaim(CmdEventQuery, b[:]); err == nil {
		t.Fatal("CMD681 accepted as CMD680")
	}
	for _, bad := range []struct {
		off int
		dw  uint32
	}{{0, 618}, {4, 0}, {4, 5}, {8, 0xffffffff}, {12, 1}} {
		body := b
		binary.LittleEndian.PutUint32(body[bad.off:], bad.dw)
		if _, err := DecodePixelMissionClaim(CmdEventAction, body[:]); err == nil {
			t.Fatalf("malformed mission claim accepted: %x", body)
		}
	}
	if _, err := DecodePixelMissionClaim(CmdEventAction, b[:11]); err == nil {
		t.Fatal("truncated mission claim accepted")
	}
}
