package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestVideoCommunicatorDecode(t *testing.T) {
	if err := DecodeVideoCommunicatorRequest(nil); err != nil {
		t.Fatalf("nil payload should succeed: %v", err)
	}
	if err := DecodeVideoCommunicatorRequest([]byte{}); err != nil {
		t.Fatalf("empty payload should succeed: %v", err)
	}
	if err := DecodeVideoCommunicatorRequest(make([]byte, 16)); err != nil {
		t.Fatalf("all-zero padded payload should succeed: %v", err)
	}
	if err := DecodeVideoCommunicatorRequest([]byte{0, 0, 1, 0}); err == nil {
		t.Fatalf("non-zero payload should be rejected")
	}
}

func TestVideoCommunicatorSuccessAndRefused(t *testing.T) {
	if CmdVideoCommunicator != 467 {
		t.Fatalf("CmdVideoCommunicator = %d, want 467", CmdVideoCommunicator)
	}

	got := VideoCommunicatorSuccess(10000, 40000)
	if len(got) != 9 {
		t.Fatalf("success len = %d, want 9", len(got))
	}
	if got[0] != 1 {
		t.Fatalf("success flag = %d, want 1", got[0])
	}
	if fee := binary.LittleEndian.Uint32(got[1:5]); fee != 10000 {
		t.Fatalf("fee = %d, want 10000", fee)
	}
	if rem := binary.LittleEndian.Uint32(got[5:9]); rem != 40000 {
		t.Fatalf("remainingGold = %d, want 40000", rem)
	}

	ref := VideoCommunicatorRefused(10)
	wantRef := []byte{0, 10, 0}
	if !bytes.Equal(ref, wantRef) {
		t.Fatalf("refused = %x, want %x", ref, wantRef)
	}
}
