package protocol

import (
	"encoding/binary"
	"testing"
)

func TestLegacyLotusWireCommandMatrix(t *testing.T) {
	for action := uint32(0); action < 6; action++ {
		p := make([]byte, 16)
		binary.LittleEndian.PutUint32(p, EventIDLotus)
		binary.LittleEndian.PutUint32(p[4:], action)
		choice := action == 1 || action == 4
		if choice {
			p[8] = 1
		}
		r, err := DecodeLotusUIAction(p)
		if err != nil || r.Mode != uint8(action/3+1) || r.Op != LotusUIOp(action%3) || (choice && r.Selection != 1) {
			t.Fatalf("action %d: %+v %v", action, r, err)
		}
		p[len(p)-1] = 1
		if _, err := DecodeLotusUIAction(p); err == nil {
			t.Fatalf("accepted invalid padding for action %d", action)
		}
	}
}

func TestLegacyPassAndSimulatorWireEnvelope(t *testing.T) {
	p := make([]byte, 16)
	p[0] = 0x29
	binary.LittleEndian.PutUint32(p[1:], EventIDNewCharacterPass)
	binary.LittleEndian.PutUint32(p[5:], 17)
	binary.LittleEndian.PutUint32(p[9:], 42)
	if r, err := DecodeNewCharacterPassUIAction(p); err != nil || r.Action != 0x29 || r.Args != [2]uint32{17, 42} {
		t.Fatalf("packed 802: %+v %v", r, err)
	}
	if _, err := DecodeNewCharacterPassUIAction(p[1:]); err == nil {
		t.Fatal("accepted shifted event envelope")
	}
	binary.LittleEndian.PutUint32(p, EventIDAradPass)
	binary.LittleEndian.PutUint32(p[4:], 1)
	binary.LittleEndian.PutUint32(p[8:], 12)
	p[12] = 0
	if r, err := DecodeAradPassUIAction(680, p); err != nil || r.Action != 1 || r.Index != 12 {
		t.Fatalf("Arad Pass reward button: %+v %v", r, err)
	}
	if _, err := DecodeAradPassUIAction(681, p[:8]); err == nil {
		t.Fatal("accepted reward action in Arad Pass query")
	}
	binary.LittleEndian.PutUint32(p[4:], 6)
	clear(p[8:])
	if r, err := DecodeAradPassUIAction(681, p); err != nil || r.Action != 6 || r.Index != 0 {
		t.Fatalf("Arad Pass query: %+v %v", r, err)
	}
	binary.LittleEndian.PutUint32(p, EventIDWisdomSimulator)
	if r, err := DecodeWisdomSimulatorAction(p[:8]); err != nil || r != 6 {
		t.Fatalf("simulator action %d: %v", r, err)
	}
	if r, err := DecodeWisdomSimulatorAction(p); err != nil || r != 6 {
		t.Fatalf("simulator padded action %d: %v", r, err)
	}
	p[8] = 1
	if _, err := DecodeWisdomSimulatorAction(p); err == nil {
		t.Fatal("accepted nonzero unused simulator action bytes")
	}
}

func TestAradPassClaimIntentRejectsNonClaimActions(t *testing.T) {
	for _, tc := range []struct {
		name          string
		cmd           uint16
		event, a, idx uint32
		width         int
		badPad, want  bool
	}{
		{"free-all", 680, 516, 0, 0, 12, false, true},
		{"plus-all", 680, 516, 1, 0, 16, false, true},
		{"royal-all", 680, 516, 2, 0, 16, false, true},
		{"free-level", 680, 516, 0, 3, 12, false, true},
		{"plus-level", 680, 516, 1, 4, 16, false, true},
		{"unknown-individual-royal", 680, 516, 2, 1, 12, false, false},
		{"unknown-action", 680, 516, 3, 0, 12, false, false},
		{"wrong-packet-family", 681, 516, 1, 4, 12, false, false},
		{"wrong-event", 680, 802, 0, 0, 12, false, false},
		{"nonzero-padding", 680, 516, 0, 0, 16, true, false},
		{"extra-padding", 680, 516, 0, 0, 24, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := make([]byte, tc.width)
			binary.LittleEndian.PutUint32(p, tc.event)
			binary.LittleEndian.PutUint32(p[4:], tc.a)
			binary.LittleEndian.PutUint32(p[8:], tc.idx)
			if tc.badPad {
				p[len(p)-1] = 1
			}
			intent, err := DecodeAradPassClaimIntent(tc.cmd, p)
			if (err == nil) != tc.want || (tc.want && intent != (AradPassClaimIntent{tc.a, tc.idx})) {
				t.Fatalf("got %+v, %v; valid=%t", intent, err, tc.want)
			}
		})
	}
}
