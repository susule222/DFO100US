package protocol

import (
	"encoding/binary"
	"testing"
)

func TestSpacetimeStoryEnvelopeAndKnownStatusOffsets(t *testing.T) {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint32(p, uint32(EventIDSpacetime))
	binary.LittleEndian.PutUint32(p[8:], 9)
	if n, err := DecodeSpacetimeStoryStep(p, 9); n != 9 || err != nil {
		t.Fatalf("native CMD 681 [513,0,9]: %d, %v", n, err)
	}
	p[15] = 1
	if _, err := DecodeSpacetimeStoryStep(p, 9); err == nil {
		t.Fatal("nonzero padding accepted")
	}
	p[15] = 0
	p[4] = 1
	if _, err := DecodeSpacetimeStoryStep(p, 9); err == nil {
		t.Fatal("unknown event 513 action accepted")
	}
	if got := SpacetimeStatus(100, 8, 3); got != ([8]byte{100, 0, 8, 0, 3}) {
		t.Fatalf("wrong native status layout: %x", got)
	}
}
