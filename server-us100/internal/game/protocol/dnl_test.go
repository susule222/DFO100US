package protocol

import (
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
