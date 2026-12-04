package protocol

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestSoulExtractionNativeLayout(t *testing.T) {
	for _, tc := range []struct {
		plain string
		slot  uint16
	}{
		{"044300000d0000000000000000000000", 13},
		{"044300000f0000000000000000000000", 15},
		{"044300000f00", 15},
	} {
		p, _ := hex.DecodeString(tc.plain)
		got, err := DecodeSoulExtraction(p)
		if err != nil || got.ToolSlot != 67 || got.ItemSlot != tc.slot {
			t.Fatalf("decode %x = %+v, %v", p, got, err)
		}
	}
	for _, bad := range []string{
		"044300000d", "044300000d0000", "044300000d0000000000000000000001",
		"034300000d00", "044300030d00", "040000000d00", "044300000000", "044300004300",
	} {
		p, _ := hex.DecodeString(bad)
		if _, err := DecodeSoulExtraction(p); err == nil {
			t.Fatalf("accepted invalid request %x", p)
		}
	}
	want, _ := hex.DecodeString("01000d0001e9007ad3270009000000")
	got := SoulExtractionSuccess(SoulExtractionRequest{ToolSlot: 67, ItemSlot: 13}, SoulExtractionReward{Slot: 233, Template: 2610042, Total: 9})
	if !bytes.Equal(got, want) {
		t.Fatalf("ACK got %x want %x", got, want)
	}
}
