package protocol

import (
	"bytes"
	"encoding/binary"
	"math"
	"slices"
	"testing"
)

func TestPixelNativeSnapshotRoundTripAndProgressPatch(t *testing.T) {
	p := bytes.Repeat([]byte{0xb4}, PixelSnapshotSize)
	p[0] = 1
	binary.LittleEndian.PutUint32(p[4:], 500)
	binary.LittleEndian.PutUint16(p[0x4e:], 1)
	binary.LittleEndian.PutUint32(p[0x50:], 51)
	binary.LittleEndian.PutUint32(p[0x54:], 153)
	binary.LittleEndian.PutUint16(p[0x6c:], 2)
	copy(p[0x6e:], []byte{0xe9, 3, 1, 0, 0x17, 0, 9, 0})
	s, err := DecodePixelSnapshot(p)
	got := s.Encode()
	if err != nil || !bytes.Equal(got[:], p) || !s.OpenRefreshEnabled() || s.Gold() != 500 ||
		s.Progress() != (PixelSnapshotProgress{1, 51, 153}) ||
		!slices.Equal(s.Stacks(), []PixelSnapshotStack{{1001, 1}, {23, 9}}) {
		t.Fatalf("raw round trip or known fields changed: %+v %v", s.Progress(), err)
	}
	want := PixelSnapshotProgress{2, 10, 126}
	if err := s.SetProgress(want); err != nil {
		t.Fatal(err)
	}
	got = s.Encode()
	if s.Progress() != want || !bytes.Equal(got[:0x4e], p[:0x4e]) || !bytes.Equal(got[0x58:], p[0x58:]) {
		t.Fatal("mutated fields outside the verified projection")
	}
	for _, bad := range []PixelSnapshotProgress{{0, 1, 1}, {301, 1, 1}, {1, math.MaxUint32, 1}, {1, 0, math.MaxUint32}} {
		if err := s.SetProgress(bad); err == nil || s.Encode() != got {
			t.Fatal("invalid progress was partially applied")
		}
	}
	p[0] = 0
	off, err := DecodePixelSnapshot(p)
	if err != nil || off.OpenRefreshEnabled() || off.SetProgress(want) == nil {
		t.Fatal("inactive capture enabled itself")
	}
	for _, bad := range [][]byte{nil, p[:len(p)-1], append(slices.Clone(p), 0, 0)} {
		if _, err := DecodePixelSnapshot(bad); err == nil {
			t.Fatalf("accepted snapshot length %d", len(bad))
		}
	}
	binary.LittleEndian.PutUint16(p[0x6c:], 300)
	if s, err := DecodePixelSnapshot(p); err != nil || len(s.Stacks()) != 300 {
		t.Fatal("rejected native array capacity")
	}
	binary.LittleEndian.PutUint16(p[0x6c:], 301)
	if _, err := DecodePixelSnapshot(p); err == nil {
		t.Fatal("accepted count into adjacent fields")
	}
}

func TestPixelStarterGearOnlyWritesVerifiedSlot(t *testing.T) {
	raw := bytes.Repeat([]byte{0x3d}, PixelSnapshotSize)
	raw[0] = 1
	clear(raw[4:8])
	binary.LittleEndian.PutUint16(raw[0x4e:], 1)
	clear(raw[0x50:0x54])
	clear(raw[0x58:0x60])
	clear(raw[0x6c:0x72])
	weapon, medicine := PixelSnapshotStack{1001, 1}, PixelSnapshotStack{3000, 0}
	for _, bad := range []struct{ slot, item uint16 }{{1, 1001}, {65535, 1001}, {0, 1002}, {0, 0}} {
		s, err := DecodePixelSnapshot(raw)
		if err != nil {
			t.Fatal(err)
		}
		before := s.Encode()
		if err := s.SetFirstEntryLoadout(500, weapon, medicine, bad.slot, bad.item); err == nil || s.Encode() != before {
			t.Fatalf("a foreign starter slot or item partially edited the packet: %+v", bad)
		}
	}
	dormant := slices.Clone(raw)
	dormant[0x71] = 1
	if s, err := DecodePixelSnapshot(dormant); err != nil {
		t.Fatal(err)
	} else {
		before := s.Encode()
		if err := s.SetFirstEntryLoadout(500, weapon, medicine, 0, 1001); err == nil || s.Encode() != before {
			t.Fatal("nonempty dormant bag entry did not roll back equipment/gold projection")
		}
	}
	s, err := DecodePixelSnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetFirstEntryLoadout(500, weapon, medicine, 0, 1001); err != nil {
		t.Fatal(err)
	}
	got := s.Encode()
	want := slices.Clone(raw)
	binary.LittleEndian.PutUint32(want[4:], 500)
	binary.LittleEndian.PutUint16(want[0x58:], 1001)
	copy(want[0x6c:], []byte{1, 0, 0xe9, 3, 1, 0})
	if s.Equipment() != [4]uint16{1001} || !bytes.Equal(got[:], want) {
		t.Fatal("loadout wrote beyond the verified gear, gold, and bag fields")
	}
	if err := s.SetFirstEntryLoadout(500, weapon, medicine, 0, 1001); err != nil || s.Encode() != got {
		t.Fatal("matching starter data duplicated a stack or changed the other slots")
	}
}
