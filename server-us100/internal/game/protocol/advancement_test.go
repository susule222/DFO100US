package protocol

import (
	"encoding/hex"
	"testing"
)

func TestDecodeUS100FirstAdvancementWithCipherPadding(t *testing.T) {
	// Live shape, with the opaque native struct prefix replaced by a fixture.
	const prefix = "0102030405060708090a0b0c0d"
	for _, tc := range []struct {
		name, body string
		want       byte
		valid      bool
	}{
		{"live weapon master layout", prefix + "010000", 1, true},
		{"live ghostblade layout", prefix + "050000", 5, true},
		{"unpadded sender data", prefix + "05", 5, true},
		{"direct branch", "02", 2, true},
		{"nonzero padding", prefix + "050001", 0, false},
		{"wrong length", prefix + "0500", 0, false},
		{"extra block", prefix + "05000000000000000000000000000000000000", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := hex.DecodeString(tc.body)
			if err != nil {
				t.Fatal(err)
			}
			got, err := DecodeChangeGrowType(body)
			if (err == nil) != tc.valid || got != tc.want {
				t.Fatalf("DecodeChangeGrowType(%x) = %d, %v; want branch=%d valid=%t", body, got, err, tc.want, tc.valid)
			}
		})
	}
}
