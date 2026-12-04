package protocol

import (
	"bytes"
	"testing"
)

func TestNPCReturnItemStatusWireOrder(t *testing.T) {
	got := NPCReturnItemStatus(2, 4, 0x01020304, true)
	if want := []byte{2, 4, 4, 3, 2, 1, 1}; !bytes.Equal(got, want) {
		t.Fatalf("status = %x, want %x", got, want)
	}
	if unclaimed := NPCReturnItemStatus(0, 0, 20, false); !bytes.Equal(unclaimed, []byte{0, 0, 20, 0, 0, 0, 0}) {
		t.Fatalf("unclaimed status = %x", unclaimed)
	}
}
