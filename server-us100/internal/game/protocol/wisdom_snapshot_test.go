package protocol

import (
	"encoding/binary"
	"testing"
)

func TestWisdomSimulatorExactSnapshotLayout(t *testing.T) {
	p := make([]byte, 127)
	put := binary.LittleEndian.PutUint32
	for off, v := range map[int]uint32{0: 0xaa, 4: 9, 8: 0xbb, 12: 0xcc, 0x4b: 300, 0x57: 301, 0x5b: 400, 0x67: 401, 0x6b: 500, 0x77: 501, 0x7b: 0xfa000001} {
		put(p[off:], v)
	}
	p[0x10], p[0x1a], p[0x1b], p[0x4a] = 9, 10, 169, 170
	s, err := DecodeWisdomSimulatorSnapshot(p)
	if err != nil || s.Header0 != 0xaa || s.Header8 != 0xbb || s.Header12 != 0xcc || s.FourFlags != 9 || s.Tail != 0xfa000001 ||
		s.PresetSlots[0] != 9 || s.PresetSlots[10] != 10 || s.InventorySlots[0] != 169 || s.InventorySlots[47] != 170 ||
		s.FlagValues != [4]uint32{300, 0, 0, 301} || s.OtherValues != [4]uint32{400, 0, 0, 401} || s.TimerValues != [4]uint32{500, 0, 0, 501} {
		t.Fatalf("misaligned native simulator state: %+v %v", s, err)
	}
	for _, body := range [][]byte{p[:126], append(p, 0)} {
		if _, err := DecodeWisdomSimulatorSnapshot(body); err == nil {
			t.Fatal("accepted incomplete or padded NOTI1902")
		}
	}
	a := make([]byte, 20)
	put(a, 9)
	copy(a[4:], p[0x4b:0x5b])
	q, err := DecodeWisdomSimulatorAux(a)
	if err != nil || q.Flags != s.FourFlags || q.Values != s.FlagValues {
		t.Fatalf("NOTI1903 did not share native flags: %+v %v", q, err)
	}
	if _, err := DecodeWisdomSimulatorAux(a[:19]); err == nil {
		t.Fatal("accepted incomplete NOTI1903")
	}
}
