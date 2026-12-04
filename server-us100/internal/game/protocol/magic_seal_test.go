package protocol

import (
	"encoding/hex"
	"testing"
)

func TestDecodeUnsealMagicSealRequest(t *testing.T) {
	cases := []struct {
		name       string
		hexPayload string
		wantSlot   uint16
		wantScroll uint16
		wantErr    bool
	}{
		{
			name:       "live-slot-14-necklace",
			hexPayload: "0e00ffff00000000",
			wantSlot:   14,
			wantScroll: MagicSealScrollNone,
		},
		{
			name:       "live-slot-15-wrist",
			hexPayload: "0f00ffff00000000",
			wantSlot:   15,
			wantScroll: MagicSealScrollNone,
		},
		{
			name:       "live-slot-16-ring",
			hexPayload: "1000ffff00000000",
			wantSlot:   16,
			wantScroll: MagicSealScrollNone,
		},
		{
			name:       "compact-4-byte-payload",
			hexPayload: "0e00ffff",
			wantSlot:   14,
			wantScroll: MagicSealScrollNone,
		},
		{
			name:       "with-scroll-slot",
			hexPayload: "0e004100",
			wantSlot:   14,
			wantScroll: 65,
		},
		{
			name:       "invalid-empty",
			hexPayload: "",
			wantErr:    true,
		},
		{
			name:       "invalid-short-3",
			hexPayload: "0e00ff",
			wantErr:    true,
		},
		{
			name:       "invalid-len-6",
			hexPayload: "0e00ffff0000",
			wantErr:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := hex.DecodeString(tc.hexPayload)
			if err != nil {
				t.Fatalf("decode hex: %v", err)
			}
			got, err := DecodeUnsealMagicSealRequest(raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.TargetSlot != tc.wantSlot || got.ScrollSlot != tc.wantScroll {
				t.Fatalf("got (%d, %d), want (%d, %d)", got.TargetSlot, got.ScrollSlot, tc.wantSlot, tc.wantScroll)
			}
		})
	}
}
