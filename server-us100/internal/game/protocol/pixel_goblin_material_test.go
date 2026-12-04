package protocol

import (
	"encoding/binary"
	"slices"
	"testing"
)

func TestPixelGoblinMaterialPreservesOnlyAuthorizedStackBytes(t *testing.T) {
	var raw [PixelSnapshotSize]byte
	raw[0], raw[len(raw)-1] = 1, 0xa5
	binary.LittleEndian.PutUint16(raw[pixelStackCountOffset:], 2)
	stack := raw[pixelStacksOffset:]
	copy(stack, []byte{0xe9, 3, 1, 0, 2, 0, 3, 0})
	view, err := DecodePixelSnapshot(raw[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := view.SetCandidateGoblinMaterial(1); err != nil {
		t.Fatal(err)
	}
	want := raw
	binary.LittleEndian.PutUint16(want[pixelStackCountOffset:], 3)
	copy(want[pixelStacksOffset+8:], []byte{14, 0, 1, 0})
	if view.Encode() != want || !slices.Equal(view.Stacks(), []PixelSnapshotStack{{1001, 1}, {2, 3}, {14, 1}}) {
		t.Fatal("projection edited an unrelated stack or opaque bytes")
	}
	if err := view.SetCandidateGoblinMaterial(9999); err != nil || view.Stacks()[2].Amount != 9999 {
		t.Fatalf("failed update at the source limit: %v", err)
	}
	last := view.Encode()
	for _, n := range []uint16{0, 1, 10000} {
		if err := view.SetCandidateGoblinMaterial(n); err == nil || view.Encode() != last {
			t.Fatalf("invalid update %d changed the snapshot", n)
		}
	}
	for _, bad := range []struct {
		name   string
		count  uint16
		row    [4]byte
		change func([]byte)
	}{
		{"dormant slot", 2, [4]byte{0, 1}, nil},
		{"duplicate ID", 3, [4]byte{14, 0, 1}, func(p []byte) { p[pixelStacksOffset+4] = 14 }},
		{"bag full", pixelStackCapacity, [4]byte{}, nil},
		{"disabled", 2, [4]byte{}, func(p []byte) { p[0] = 0 }},
	} {
		t.Run(bad.name, func(t *testing.T) {
			in := raw
			binary.LittleEndian.PutUint16(in[pixelStackCountOffset:], bad.count)
			copy(in[pixelStacksOffset+8:], bad.row[:])
			if bad.change != nil {
				bad.change(in[:])
			}
			s, err := DecodePixelSnapshot(in[:])
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SetCandidateGoblinMaterial(1); err == nil || s.Encode() != in {
				t.Fatal("an untrusted bag was mutated")
			}
		})
	}
}
