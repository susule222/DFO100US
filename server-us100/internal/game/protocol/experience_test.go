package protocol

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestCurrentExperienceNativeCursor(t *testing.T) {
	for _, tc := range []struct {
		name string
		s    ExperienceUpdate
	}{
		{"experience", ExperienceUpdate{Level: 1, Total: 72}},
		{"experience_extended", ExperienceUpdate{Level: 2, Total: 0x100000048, SP: [2]uint16{30, 40}, TP: [2]uint16{2, 3}, CurrencySlot2: 11}},
	} {
		b, e := os.ReadFile("testdata/native_" + tc.name + ".json")
		if e != nil {
			t.Fatal(e)
		}
		var f struct {
			Payload  string `json:"payload_hex"`
			Consumed int
			Effects  []struct {
				Kind       string
				Experience uint64
				Level      byte
			}
		}
		if e = json.Unmarshal(b, &f); e != nil {
			t.Fatal(e)
		}
		p, e := ExperienceState(tc.s)
		if e != nil || hex.EncodeToString(p) != f.Payload || len(p) != f.Consumed {
			t.Fatal("current native EXP layout mismatch", e)
		}
		if len(f.Effects) != 1 || f.Effects[0].Experience != tc.s.Total || f.Effects[0].Level != tc.s.Level {
			t.Fatal("native EXP/level setter mismatch")
		}
	}
}

func TestExperienceStateEncodesHonorFields(t *testing.T) {
	p, err := ExperienceState(ExperienceUpdate{
		Level:      100,
		Total:      5328497985,
		HonorLevel: 3,
		HonorExp:   1234567,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 82 {
		t.Fatalf("len=%d want 82", len(p))
	}
	if got := binary.LittleEndian.Uint32(p[58:62]); got != 3 {
		t.Fatalf("honorLevel=%d want 3", got)
	}
	if got := binary.LittleEndian.Uint64(p[62:70]); got != 1234567 {
		t.Fatalf("honorExp=%d want 1234567", got)
	}
}
