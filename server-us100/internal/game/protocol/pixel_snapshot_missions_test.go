package protocol

import (
	"encoding/binary"
	"testing"
)

func TestPixelSnapshotMissionLaneBoundsAndProgressIsolation(t *testing.T) {
	var base [PixelSnapshotSize]byte
	base[0] = 1
	for _, lane := range []struct {
		id                PixelMissionLane
		start, limit      int
		followingSentinel byte
	}{
		{PixelDailyMission, 0x51e, 10, 0xa1},
		{PixelWeeklyMission, 0x546, 10, 0xa2},
		{PixelLimitedMission, 0x56e, 20, 0xa3},
		{PixelFieldMission, 0x5be, 50, 0xa4},
	} {
		t.Run(string(rune('0'+lane.id)), func(t *testing.T) {
			data := base
			off := lane.start + (lane.limit-1)*4
			binary.LittleEndian.PutUint16(data[off:], 7)
			data[off+4] = lane.followingSentinel
			s, err := DecodePixelSnapshot(data[:])
			if err != nil {
				t.Fatal(err)
			}
			if err := s.ProjectMissionProgress(lane.id, lane.limit-1, 318); err != nil {
				t.Fatal(err)
			}
			expected := data
			binary.LittleEndian.PutUint16(expected[off:], 318)
			row, err := s.Mission(lane.id, lane.limit-1)
			if err != nil || row != (PixelMissionRow{Progress: 318}) || s.Encode() != expected {
				t.Fatalf("mission projection altered neighboring records: %+v %v", row, err)
			}
			for _, i := range []int{-1, lane.limit} {
				if _, err := s.Mission(lane.id, i); err == nil || s.ProjectMissionProgress(lane.id, i, 1) == nil {
					t.Fatalf("out-of-range mission index was accepted: %d", i)
				}
			}
			if err := s.ProjectMissionProgress(lane.id, lane.limit-1, 1); err == nil || s.Encode() != expected {
				t.Fatal("foreign/higher snapshot progress was overwritten")
			}
			binary.LittleEndian.PutUint16(s.raw[off+2:], 0x8001)
			expected = s.Encode()
			if err := s.ProjectMissionProgress(lane.id, lane.limit-1, 319); err == nil || s.Encode() != expected {
				t.Fatal("projection changed a native nonzero-state row")
			}
		})
	}
	var s PixelSnapshot
	if _, err := s.Mission(0, 0); err == nil || s.ProjectMissionProgress(PixelDailyMission, 0, 1) == nil {
		t.Fatal("unknown lane or inactive base was accepted")
	}
}

func TestPixelSnapshotTownAndPurchaseCounterBounds(t *testing.T) {
	var body [PixelSnapshotSize]byte
	body[0], body[0x08], body[0x710] = 1, 32, 50
	binary.LittleEndian.PutUint16(body[0x7a8:], 300)
	for i := range 300 {
		off := 0x7aa + 4*i
		binary.LittleEndian.PutUint16(body[off:], uint16(1001+i))
		binary.LittleEndian.PutUint16(body[off+2:], uint16(i+4))
	}
	body[0xc5a], body[0xc5b] = 0xdd, 0xee
	s, err := DecodePixelSnapshot(body[:])
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.PurchaseCounters()
	if err != nil || len(rows) != 300 || rows[299] != (PixelPurchaseCounter{1300, 303}) ||
		s.ValidateTownRecords() != nil || s.Encode() != body {
		t.Fatalf("invalid maximum-size native record decode: %d %v", len(rows), err)
	}
	for _, edit := range []struct {
		offset int
		v      byte
	}{{0x08, 33}, {0x710, 51}, {0x7a8, 0x2d}, {0x7ae, body[0x7aa]}} {
		s.raw = body
		s.raw[edit.offset] = edit.v
		before := s.Encode()
		if s.ValidateTownRecords() == nil || s.Encode() != before {
			t.Fatalf("invalid count or duplicate key at %#x not rejected read-only", edit.offset)
		}
	}
}
