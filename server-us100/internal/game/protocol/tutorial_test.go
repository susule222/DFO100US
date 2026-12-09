package protocol

import (
	"encoding/hex"
	"testing"
)

func TestCapturedTutorialChange(t *testing.T) {
	p, _ := hex.DecodeString("001f0000000100000000000000000000")
	r, e := DecodeTutorialChange(p)
	if e != nil || r.Index != 31 || !r.Completed {
		t.Fatalf("%+v %v", r, e)
	}
	for _, q := range [][]byte{p[:5], append([]byte{0, 101, 0, 0, 0, 1}, make([]byte, 10)...), append([]byte{0, 1, 0, 0, 0, 2}, make([]byte, 10)...), append(append([]byte{}, p...), 1)} {
		if _, e = DecodeTutorialChange(q); e == nil {
			t.Fatal("invalid tutorial request accepted")
		}
	}
}

func TestCapturedGuideFlagUpdateAndNoti1362(t *testing.T) {
	// Live US100 captures from Ghostblade entering dungeon (0x59 = 89, 0x5a = 90).
	for _, tc := range []struct {
		hex   string
		kind  byte
		index uint32
	}{
		{"0159000000000000", 1, 89},
		{"015a000000000000", 1, 90},
		{"0005000000000000", 0, 5},
	} {
		raw, err := hex.DecodeString(tc.hex)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeGuideFlagUpdate(raw)
		if err != nil || got.Kind != tc.kind || got.Index != tc.index {
			t.Fatalf("DecodeGuideFlagUpdate(%s) = %+v, %v", tc.hex, got, err)
		}
	}
	for _, bad := range [][]byte{
		{1, 89, 0, 0},
		{2, 1, 0, 0, 0, 0, 0, 0},
		{0, 57, 0, 0, 0, 0, 0, 0},
		{1, 0, 2, 0, 0, 0, 0, 0},
		{1, 89, 0, 0, 0, 1, 0, 0},
	} {
		if _, err := DecodeGuideFlagUpdate(bad); err == nil {
			t.Fatalf("expected error for malformed CMD 1424 %x", bad)
		}
	}

	mask := make([]byte, SkillGuideBytes)
	mask[89>>3] |= 1 << (89 & 7)
	mask[90>>3] |= 1 << (90 & 7)
	noti := GuideFlagsPayload(uint64(1)<<5, mask)
	if len(noti) != GuidePayloadBytes {
		t.Fatalf("NOTI 1362 len = %d, want %d", len(noti), GuidePayloadBytes)
	}
	if noti[GuideBitmaskOffset] != (1 << 5) {
		t.Fatalf("kind0 mask byte 0 = 0x%02x, want 0x20", noti[GuideBitmaskOffset])
	}
	// Verify exact bit layout read by 0x145206be0 (byte = id>>3, bit = id&7).
	if (noti[SkillGuideOffset+(89>>3)] & (1 << (89 & 7))) == 0 {
		t.Fatalf("expected skill guide bit 89 set in NOTI 1362")
	}
	if (noti[SkillGuideOffset+(90>>3)] & (1 << (90 & 7))) == 0 {
		t.Fatalf("expected skill guide bit 90 set in NOTI 1362")
	}
}
