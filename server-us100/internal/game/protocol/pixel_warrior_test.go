package protocol

import (
	"encoding/binary"
	"testing"
)

func TestPixelWarriorNativeActionWidths(t *testing.T) {
	for action, count := range map[uint32]uint8{0: 0, 1: 1, 2: 2, 3: 0, 4: 1, 5: 2, 6: 3, 7: 4, 10: 0, 11: 2, 12: 0, 13: 1, 14: 1, 15: 3} {
		p := binary.LittleEndian.AppendUint32(nil, EventIDPixelWarrior)
		p = binary.LittleEndian.AppendUint32(p, action)
		var want [4]uint32
		for i := range count {
			want[i] = 0x12345678 + uint32(i)
			p = binary.LittleEndian.AppendUint32(p, want[i])
		}
		for _, size := range []int{len(p), (len(p) + 15) &^ 15} {
			padded := make([]byte, size)
			copy(padded, p)
			got, err := DecodePixelUIAction(padded)
			if err != nil || got.Action != action || got.Count != count || got.Args != want {
				t.Fatalf("Pixel action %d, size %d: %+v %v", action, size, got, err)
			}
			if size > len(p) {
				padded[size-1] = 1
				if _, err := DecodePixelUIAction(padded); err == nil {
					t.Fatalf("Pixel action %d accepted nonzero padding", action)
				}
			}
		}
		if _, err := DecodePixelUIAction(p[:len(p)-1]); err == nil {
			t.Fatalf("Pixel action %d accepted truncation", action)
		}
		extra := make([]byte, ((len(p)+15)&^15)+16)
		copy(extra, p)
		if _, err := DecodePixelUIAction(extra); err == nil {
			t.Fatalf("Pixel action %d accepted an extra block", action)
		}
	}
	for _, bad := range [][]byte{{106, 2, 0, 0, 10, 0, 0, 0}, {105, 2, 0, 0, 8, 0, 0, 0}, {105, 2, 0, 0, 10, 0, 0, 0, 0}} {
		if _, err := DecodePixelUIAction(bad); err == nil {
			t.Fatalf("accepted unobserved Pixel body: %x", bad)
		}
	}
}

func TestPixelWarriorSelectionList(t *testing.T) {
	good := []byte{2, 0, 1, 2, 3, 4, 5, 6, 7, 8}
	for _, body := range [][]byte{good, append(good, 0, 0, 0, 0, 0, 0)} {
		got, err := DecodePixelSelectionList(body)
		if err != nil || len(got) != 2 || got[0] != (PixelSelectionPair{0x201, 0x403}) || got[1] != (PixelSelectionPair{0x605, 0x807}) {
			t.Fatalf("Pixel selection list: %+v %v", got, err)
		}
	}
	for _, bad := range [][]byte{{0, 0, 0, 0, 0, 0}, {255, 255, 1, 0, 2, 0}, good[:9], append(good, 1, 0, 0, 0, 0, 0), make([]byte, 24)} {
		if _, err := DecodePixelSelectionList(bad); err == nil {
			t.Fatalf("accepted invalid Pixel selection list: %x", bad)
		}
	}
}

func TestPixelEquipmentRequestAndIgnoredSuccessCallback(t *testing.T) {
	p := []byte{0x69, 2, 0, 0, 2, 0, 0, 0, 3, 0, 0, 0, 0xea, 3, 0, 0}
	got, err := DecodePixelEquipmentRequest(CmdEventQuery, p)
	if err != nil || got != (PixelEquipmentRequest{Slot: 3, LocalItem: 1002}) {
		t.Fatalf("decoded wrong local target/slot: %+v %v", got, err)
	}
	for _, bad := range [][2]uint32{{4, 1002}, {65536, 1002}, {0, 65536 + 1002}, {0, 0}, {0, 0xffffffff}} {
		binary.LittleEndian.PutUint32(p[8:], bad[0])
		binary.LittleEndian.PutUint32(p[12:], bad[1])
		if _, err := DecodePixelEquipmentRequest(CmdEventQuery, p); err == nil {
			t.Fatalf("wire equipment decoder accepted out-of-bounds request: %v", bad)
		}
	}
	binary.LittleEndian.PutUint32(p[12:], 1002)
	if _, err := DecodePixelEquipmentRequest(680, p); err == nil {
		t.Fatal("equipment action accepted CMD680")
	}
	ack := PixelEquipmentACK()
	if len(ack) != 45 || ack[0] != 1 || binary.LittleEndian.Uint32(ack[1:]) != 617 ||
		binary.LittleEndian.Uint32(ack[5:]) != 2 {
		t.Fatalf("invalid ignored-success vector: %x", ack)
	}
	for _, b := range ack[9:] {
		if b != 0 {
			t.Fatal("invented a callback parameter for action 2")
		}
	}
}

func TestPixelQueryACKOnlyConfirmedUITransitions(t *testing.T) {
	for _, tc := range []struct {
		action uint32
		item   uint16
		ok     bool
	}{{10, 0, true}, {11, 3000, true}, {0, 0, false}, {11, 1001, false}, {10, 3000, false}, {15, 0, false}} {
		p, err := PixelQueryACK(tc.action, tc.item)
		if !tc.ok {
			if err == nil || len(p) != 0 {
				t.Fatalf("unexpected callback for %v", tc)
			}
			continue
		}
		if err != nil || len(p) != 45 || p[0] != 1 || binary.LittleEndian.Uint32(p[1:]) != 617 ||
			binary.LittleEndian.Uint32(p[5:]) != tc.action || binary.LittleEndian.Uint32(p[9:]) != uint32(tc.item) {
			t.Fatalf("unexpected ACK envelope for %v: %x %v", tc, p, err)
		}
		for _, b := range p[13:] {
			if b != 0 {
				t.Fatalf("ACK fabricated extra parameters for %v", tc)
			}
		}
	}
}
