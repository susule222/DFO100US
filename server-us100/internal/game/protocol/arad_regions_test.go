package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestEncodeAradAdventureRegions(t *testing.T) {
	if NotiAradAdventureRegions != 1881 {
		t.Fatalf("NotiAradAdventureRegions=%d want=1881", NotiAradAdventureRegions)
	}
	if AradAdventureRegionRecordSize != 15 {
		t.Fatalf("AradAdventureRegionRecordSize=%d want=15", AradAdventureRegionRecordSize)
	}

	regions := make([]AradAdventureRegionState, 0, 8)
	for r := uint32(1); r <= 8; r++ {
		regions = append(regions, AradAdventureRegionState{
			RegionID:         r,
			NormalClearStage: r * 10,
			HardClearStage:   r * 2,
			Traits: [3]byte{
				byte(1 + (r-1)%14),
				byte(15 + (r-1)%5),
				byte(20 + (r-1)%4),
			},
		})
	}

	got := EncodeAradAdventureRegions(1, 0, 0, 0, regions)
	wantLen := 20 + 8*AradAdventureRegionRecordSize
	if len(got) != wantLen {
		t.Fatalf("EncodeAradAdventureRegions len=%d want=%d", len(got), wantLen)
	}

	if v := binary.LittleEndian.Uint32(got[0:4]); v != 1 {
		t.Fatalf("limitRegionID=%d want=1", v)
	}
	if v := binary.LittleEndian.Uint32(got[4:8]); v != 0 {
		t.Fatalf("limitDailyCleared=%d want=0", v)
	}
	if v := binary.LittleEndian.Uint32(got[8:12]); v != 0 {
		t.Fatalf("reserved1=%d want=0", v)
	}
	if v := binary.LittleEndian.Uint32(got[12:16]); v != 0 {
		t.Fatalf("reserved2=%d want=0", v)
	}
	if v := binary.LittleEndian.Uint32(got[16:20]); v != 8 {
		t.Fatalf("count=%d want=8", v)
	}

	for i, want := range regions {
		off := 20 + i*AradAdventureRegionRecordSize
		if gotID := binary.LittleEndian.Uint32(got[off : off+4]); gotID != want.RegionID {
			t.Fatalf("region[%d].RegionID=%d want=%d", i, gotID, want.RegionID)
		}
		if gotNorm := binary.LittleEndian.Uint32(got[off+4 : off+8]); gotNorm != want.NormalClearStage {
			t.Fatalf("region[%d].NormalClearStage=%d want=%d", i, gotNorm, want.NormalClearStage)
		}
		if gotHard := binary.LittleEndian.Uint32(got[off+8 : off+12]); gotHard != want.HardClearStage {
			t.Fatalf("region[%d].HardClearStage=%d want=%d", i, gotHard, want.HardClearStage)
		}
		if !bytes.Equal(got[off+12:off+15], want.Traits[:]) {
			t.Fatalf("region[%d].Traits=%v want=%v", i, got[off+12:off+15], want.Traits)
		}
	}
}
