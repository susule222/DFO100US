package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestDNLGreetingDecodeLiveCapture(t *testing.T) {
	raw, err := hex.DecodeString("1689d717010000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeDNLGreeting(raw)
	if err != nil {
		t.Fatalf("DecodeDNLGreeting failed: %v", err)
	}
	if req.NPCID != 400001302 || req.Flag != 1 {
		t.Fatalf("unexpected greeting req: %+v", req)
	}
}

func TestDNLBuildActionRoundTripAndAckSize(t *testing.T) {
	req := DNLBuildActionRequest{
		Op:       1,
		Category: 3,
		Fields:   [8]uint32{0, 0, 0, 1001, 5, 4, 0, 0},
	}
	raw := DNLBuildActionAck(req)
	if len(raw) != 38 || raw[0] != 1 {
		t.Fatalf("unexpected ACK 1921 layout len=%d first=%d", len(raw), raw[0])
	}
	decoded, err := DecodeDNLBuildAction(raw[1:])
	if err != nil {
		t.Fatalf("DecodeDNLBuildAction failed: %v", err)
	}
	if decoded != req {
		t.Fatalf("round-trip mismatch: got=%+v want=%+v", decoded, req)
	}
}

func TestDNLTownAndNPCWireLayouts(t *testing.T) {
	snap := DNLTownSnapshot{
		OwnerID:        48,
		AreaID:         0,
		BGID:           0xffff,
		TileID:         0xffff,
		Skin3ID:        0xffff,
		Buildings:      []DNLBuilding{{TypeID: 1, X: 10, Y: 0, Level: 1}},
		Decos:          []DNLDeco{{DecoID: 99, X: 12, Y: 3, Flip: 0}},
		UnlockedBlocks: []byte{0, 1},
		FarmTier:       1,
		FarmSlots:      []DNLFarmSlot{{FieldA: 0, FieldB: 0, Occupied: 1}},
		NPCs: []DNLNPCInfo{
			{NPCID: 400001302, Level: 1, Intimacy: 10, Unlocked: 1, Subs: []byte{1}, TutorialStep: 1},
		},
		SealPoints: 500,
		TownLevel:  1,
		Missions:   []DNLMission{{ID: 21, Progress: 0, Target: 1, Rewarded: 0}},
	}

	own := NotiDNLOwnTownPayload(snap)
	// header 20 + bldCount(4)+25 + decoCount(4)+20 + blkCount(1)+2 + farm(2)+3 + seal(4) = 85
	if len(own) != 85 {
		t.Fatalf("unexpected NOTI 2089 length: got=%d want=85", len(own))
	}
	if binary.LittleEndian.Uint32(own[len(own)-4:]) != 500 {
		t.Fatalf("unexpected trailing seal points in NOTI 2089")
	}

	ack := DNLEnterTownAck(snap)
	// ok(1) + shared(81) + npcCount(1)+7 + seal(4) + lv(4) + mCount(1)+13 + extra(4) = 116
	if len(ack) != 116 || ack[0] != 1 {
		t.Fatalf("unexpected ACK 1922 length=%d ok=%d", len(ack), ack[0])
	}

	npcNoti := NotiDNLNPCListPayload(snap.NPCs)
	// count(1) + 1 * (4+1+2+1+4+4+1+4+1+1+1+1 = 25) = 26
	if len(npcNoti) != 26 || npcNoti[0] != 1 || npcNoti[len(npcNoti)-1] != 1 {
		t.Fatalf("unexpected NOTI 2082 len=%d bytes=%x", len(npcNoti), npcNoti)
	}
}

func TestNotiDNLInventoryCodecs(t *testing.T) {
	if got := NotiDNLSealPayload(450); len(got) != 4 || binary.LittleEndian.Uint32(got) != 450 {
		t.Fatalf("NotiDNLSealPayload mismatch: %x", got)
	}
	if got := NotiDNLPlayPointPayload(120); len(got) != 4 || binary.LittleEndian.Uint32(got) != 120 {
		t.Fatalf("NotiDNLPlayPointPayload mismatch: %x", got)
	}

	full := NotiDNLInventoryFullPayload([]DNLInventorySpace{
		{
			SpaceType: 0,
			Items:     []DNLInventoryEntry{{ItemID: 10332626, SlotIdx: 0, Count: 3}},
		},
		{
			SpaceType:   1,
			TierPlusOne: 2,
			Items:       []DNLInventoryEntry{{ItemID: 10332523, SlotIdx: 4, Count: 5}},
		},
		{
			SpaceType: 2,
			Items:     []DNLInventoryEntry{{ItemID: 10333204, Count: 1, Param1: 1}},
		},
		{
			SpaceType: 3,
			Items:     []DNLInventoryEntry{{ItemID: 10332522, Count: 1, Extra6: [6]uint32{1, 2, 3, 4, 5, 6}}},
		},
	})
	if len(full) != 132 || binary.LittleEndian.Uint32(full[0:4]) != 4 {
		t.Fatalf("unexpected full DNL inventory payload len=%d", len(full))
	}

	inc := NotiDNLInventorySyncPayload(DNLInventorySpace{
		SpaceType:   1,
		TierPlusOne: 3,
		Items:       []DNLInventoryEntry{{ItemID: 10332523, SlotIdx: 2, Count: 7}},
	})
	if len(inc) != 26 || binary.LittleEndian.Uint32(inc[0:4]) != 1 || inc[4] != 3 {
		t.Fatalf("unexpected NotiDNLInventorySyncPayload: len=%d hex=%x", len(inc), inc)
	}

	moveBytes := make([]byte, 10)
	moveBytes[0] = 5
	binary.LittleEndian.PutUint32(moveBytes[1:5], 10332522)
	binary.LittleEndian.PutUint32(moveBytes[5:9], 12)
	moveBytes[9] = 1
	mv, err := DecodeDNLStorageMove(moveBytes)
	if err != nil || mv.SlotIdx != 5 || mv.ItemID != 10332522 || mv.Count != 12 || mv.Flag != 1 {
		t.Fatalf("DecodeDNLStorageMove failed: mv=%+v err=%v", mv, err)
	}

	fishBytes := bytes.Repeat([]byte{0}, 24)
	binary.LittleEndian.PutUint32(fishBytes[0:4], 1)
	binary.LittleEndian.PutUint32(fishBytes[8:12], 10332639)
	binary.LittleEndian.PutUint32(fishBytes[12:16], 10332644)
	binary.LittleEndian.PutUint32(fishBytes[20:24], 2)
	fq, err := DecodeDNLFishingAction(fishBytes)
	if err != nil || fq.RodID != 10332639 || fq.BaitID != 10332644 || fq.Mode != 2 {
		t.Fatalf("DecodeDNLFishingAction failed: fq=%+v err=%v", fq, err)
	}
}
