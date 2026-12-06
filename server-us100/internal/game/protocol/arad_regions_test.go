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

func TestAradAdventureBoardAndSpecialShopBinaryLayouts(t *testing.T) {
	var parties [AradAdventurePartyBlobSize]byte
	binary.LittleEndian.PutUint32(parties[0:4], 1)
	binary.LittleEndian.PutUint32(parties[4:8], 42)
	binary.LittleEndian.PutUint32(parties[8:12], 0)

	var tabs [2]AradAdventureTabState
	tabs[0].TabID = 1
	tabs[0].Slots[0] = AradAdventureSlotState{
		AreaID:     30001,
		StartTime:  1000,
		EndTime:    1060,
		RewardCnt:  0,
		Extra:      1060,
		PartyPower: 15000,
		ClearCount: 3,
		Traits:     [5]uint32{1, 15, 20, 0, 0},
		State:      1,
		Parties:    parties,
	}
	tabs[1].TabID = 2
	tabs[1].Slots[0] = AradAdventureSlotState{
		AreaID: 30008,
	}

	board := EncodeAradAdventureBoard(1, tabs)
	if len(board) != 4+AradAdventureBoardSize {
		t.Fatalf("NOTI 1969 len=%d want %d", len(board), 4+AradAdventureBoardSize)
	}
	if active := binary.LittleEndian.Uint32(board[0:4]); active != 1 {
		t.Fatalf("NOTI 1969 activeTab=%d want 1", active)
	}
	// Tab 0 starts at byte 4; slot 0 starts at tab + 0x08 (= byte 12).
	slotBase := 4 + 0x08
	if got := binary.LittleEndian.Uint32(board[slotBase+0x08 : slotBase+0x0c]); got != 30001 {
		t.Fatalf("slot+0x08 (tab+0x10) AreaID=%d want 30001", got)
	}
	if got := binary.LittleEndian.Uint32(board[slotBase+0x0c : slotBase+0x10]); got != 1000 {
		t.Fatalf("slot+0x0c StartTime=%d want 1000", got)
	}
	if got := binary.LittleEndian.Uint32(board[slotBase+0x10 : slotBase+0x14]); got != 1060 {
		t.Fatalf("slot+0x10 EndTime=%d want 1060", got)
	}
	if got := binary.LittleEndian.Uint32(board[slotBase+0x14 : slotBase+0x18]); got != 0 {
		t.Fatalf("slot+0x14 RewardCnt=%d want 0", got)
	}
	if got := binary.LittleEndian.Uint32(board[slotBase+0x18 : slotBase+0x1c]); got != 1060 {
		t.Fatalf("slot+0x18 Extra=%d want 1060", got)
	}
	if rem := AradAdventureClientRemainSeconds(tabs[0].Slots[0], 1000); rem != 120 {
		t.Fatalf("client remain at t=1000: got %d want 120", rem)
	}
	if rem := AradAdventureClientRemainSeconds(tabs[0].Slots[0], 1030); rem != 60 {
		t.Fatalf("client remain at t=1030: got %d want 60", rem)
	}
	if rem := AradAdventureClientRemainSeconds(tabs[0].Slots[0], 1060); rem != 0 {
		t.Fatalf("client remain at t=1060: got %d want 0", rem)
	}
	if got := binary.LittleEndian.Uint32(board[slotBase+0x28 : slotBase+0x2c]); got != 3 {
		t.Fatalf("slot+0x28 ClearCount=%d want 3", got)
	}
	if got := binary.LittleEndian.Uint32(board[slotBase+0x44 : slotBase+0x48]); got != 1 {
		t.Fatalf("slot+0x44 State=%d want 1", got)
	}
	if !bytes.Equal(board[slotBase+0x48:slotBase+0xa8], parties[:]) {
		t.Fatalf("slot+0x48..0xa8 Parties mismatch")
	}

	shop := AdventureSpecialShopState(true, 2, []AdventureSpecialShopItem{
		{ItemTemplate: 10327304, BoughtCount: 1, Cost: 50},
	})
	if len(shop) != 24 {
		t.Fatalf("NOTI 1884 len=%d want 24", len(shop))
	}
	if binary.LittleEndian.Uint32(shop[0:4]) != 1 ||
		binary.LittleEndian.Uint32(shop[4:8]) != 2 ||
		binary.LittleEndian.Uint32(shop[8:12]) != 1 ||
		binary.LittleEndian.Uint32(shop[12:16]) != 10327304 ||
		binary.LittleEndian.Uint32(shop[16:20]) != 1 ||
		binary.LittleEndian.Uint32(shop[20:24]) != 50 {
		t.Fatalf("unexpected NOTI 1884 bytes: %x", shop)
	}

	ack1795 := AradAdventureAbilityAck(2)
	if len(ack1795) != 5 || ack1795[0] != 1 || binary.LittleEndian.Uint32(ack1795[1:5]) != 2 {
		t.Fatalf("unexpected ACK 1795: %x", ack1795)
	}

	boardUnlocked := EncodeAradAdventureBoard(0, tabs)
	if active := binary.LittleEndian.Uint32(boardUnlocked[0:4]); active != 0 {
		t.Fatalf("NOTI 1969 activeTab=%d want 0 (unlocked)", active)
	}
	boardExile := EncodeAradAdventureBoard(2, tabs)
	if active := binary.LittleEndian.Uint32(boardExile[0:4]); active != 2 {
		t.Fatalf("NOTI 1969 activeTab=%d want 2 (Exile)", active)
	}
}
