package protocol

import (
	"encoding/binary"
	"testing"
)

func TestSoloPartyUsesCurrentNativeRoster(t *testing.T) {
	const actor = 0x1234
	p, e := SoloPartyInfo(actor)
	if e != nil {
		t.Fatal(e)
	}
	if len(p) != 72 || binary.LittleEndian.Uint16(p) != 1 || binary.LittleEndian.Uint16(p[4:]) != 1 ||
		p[15] != 1 || p[47] != 1 || p[48] != 0 || binary.LittleEndian.Uint16(p[49:]) != actor {
		t.Fatalf("incorrect v2.24 local-party record %x", p)
	}
	for _, actor := range []uint16{0, 65535} {
		if _, e := SoloPartyInfo(actor); e == nil {
			t.Fatal("invalid actor accepted")
		}
	}
	pc, e := SoloPartyInfoContext(actor, [2]byte{1, 20})
	if e != nil {
		t.Fatal(e)
	}
	if pc[6] != 1 || pc[7] != 20 {
		t.Fatalf("context bytes = (%d, %d), want (1, 20)", pc[6], pc[7])
	}
}

func TestPartyMultiMemberAndDecoders(t *testing.T) {
	one, err := PartyInfoContext(1, []uint16{42}, 1, [2]byte{1, 20})
	if err != nil {
		t.Fatal(err)
	}
	if want := 52 + 9*1 + 15; len(one) != want {
		t.Fatalf("1-member PartyInfoContext len = %d, want %d", len(one), want)
	}
	if binary.LittleEndian.Uint16(one[0:2]) != 1 || binary.LittleEndian.Uint16(one[4:6]) != 1 ||
		one[6] != 1 || one[7] != 20 || binary.LittleEndian.Uint32(one[13:17]) != 0 ||
		one[19] != 1 || one[51] != 1 || one[52] != 0 || binary.LittleEndian.Uint16(one[53:55]) != 42 {
		t.Fatalf("1-member PartyInfoContext unexpected layout: %x", one)
	}
	four, err := PartyInfoContext(1, []uint16{42, 20001, 20002, 20003}, 4, [2]byte{1, 20})
	if err != nil {
		t.Fatal(err)
	}
	if want := 52 + 9*4 + 15; len(four) != want {
		t.Fatalf("4-member PartyInfoContext len = %d, want %d", len(four), want)
	}
	if binary.LittleEndian.Uint32(four[13:17]) != 0 || four[19] != 4 || four[51] != 4 {
		t.Fatalf("titleLen=%d capacity=%d members=%d, want 0/4/4", binary.LittleEndian.Uint32(four[13:17]), four[19], four[51])
	}
	for i, wantActor := range []uint16{42, 20001, 20002, 20003} {
		row := 52 + i*9
		if four[row] != byte(i) {
			t.Fatalf("slot %d marker = %d, want %d", i, four[row], i)
		}
		if got := binary.LittleEndian.Uint16(four[row+1 : row+3]); got != wantActor {
			t.Fatalf("slot %d actor = %d, want %d", i, got, wantActor)
		}
	}

	inspectNoti, err := PeerRequestInspectReady(20002, 48)
	if err != nil {
		t.Fatal(err)
	}
	if len(inspectNoti) != 11 ||
		binary.LittleEndian.Uint16(inspectNoti[0:2]) != 20002 ||
		inspectNoti[2] != PeerReqInspect ||
		binary.LittleEndian.Uint32(inspectNoti[3:7]) != 0 ||
		binary.LittleEndian.Uint16(inspectNoti[7:9]) != 0xffff ||
		binary.LittleEndian.Uint16(inspectNoti[9:11]) != 48 {
		t.Fatalf("PeerRequestInspectReady unexpected layout: %x", inspectNoti)
	}
	if _, err := PeerRequestInspectReady(0, 48); err == nil {
		t.Fatal("expected error on targetActor=0")
	}
	if _, err := PeerRequestInspectReady(20002, 0xffff); err == nil {
		t.Fatal("expected error on requesterActor=0xffff")
	}

	jn, err := PartyJoinNotice(20001)
	if err != nil || len(jn) != 7 || binary.LittleEndian.Uint16(jn[0:2]) != 20001 {
		t.Fatalf("PartyJoinNotice invalid: len=%d err=%v", len(jn), err)
	}
	ev := PartyMemberEvent(2, 1)
	if len(ev) != 2 || ev[0] != 2 || ev[1] != 1 {
		t.Fatalf("PartyMemberEvent = %v", ev)
	}

	pr, err := DecodePeerRequest([]byte{0x21, 0x4e, 0x02, 0x05, 0x00, 0x00, 0x00})
	if err != nil || pr.TargetActor != 0x4e21 || pr.Type != 2 || pr.Param != 5 {
		t.Fatalf("DecodePeerRequest = %+v err=%v", pr, err)
	}
	resp, err := DecodePeerResponse([]byte{0x21, 0x4e, 0x02, 0x01, 0x00, 0x00, 0x00})
	if err != nil || resp.TargetActor != 0x4e21 || resp.Type != 2 || resp.Answer != 1 {
		t.Fatalf("DecodePeerResponse = %+v err=%v", resp, err)
	}
	if target, err := DecodePartyLeaveOrKick([]byte{0, 0, 0, 0}); err != nil || target != 0 {
		t.Fatalf("DecodePartyLeaveOrKick(0) = %d err=%v", target, err)
	}
	if target, err := DecodePartyLeaveOrKick([]byte{0x21, 0x4e, 0, 0}); err != nil || target != 0x4e21 {
		t.Fatalf("DecodePartyLeaveOrKick(target) = %d err=%v", target, err)
	}
	slot, err := DecodePartySlotArg([]byte{2})
	if err != nil || slot != 2 {
		t.Fatalf("DecodePartySlotArg = %d err=%v", slot, err)
	}
	if _, err := DecodePartySlotArg(nil); err == nil {
		t.Fatal("expected error on empty DecodePartySlotArg")
	}

	p2p, err := PartyP2PInfo([]PartyP2PPeer{
		{
			ActorID:    42,
			ExternalIP: [4]byte{127, 0, 0, 1},
			InternalIP: [4]byte{127, 0, 0, 1},
			UDPPort:    5063,
			CipherKey:  0x12345678,
			NATFlag:    0,
			Bandwidth:  512,
			QualityPct: 100,
		},
		{
			ActorID:    20001,
			ExternalIP: [4]byte{127, 0, 0, 1},
			InternalIP: [4]byte{127, 0, 0, 1},
			UDPPort:    5063,
			CipherKey:  0xabcdef01,
			QualityPct: 100,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := 1 + 22*2; len(p2p) != want {
		t.Fatalf("PartyP2PInfo len=%d want=%d", len(p2p), want)
	}
	if p2p[0] != 2 {
		t.Fatalf("PartyP2PInfo count=%d want=2", p2p[0])
	}
	row := p2p[1+22 : 1+44]
	if binary.LittleEndian.Uint16(row[0:2]) != 20001 ||
		row[2] != 127 || row[5] != 1 ||
		binary.BigEndian.Uint16(row[10:12]) != 5063 ||
		binary.LittleEndian.Uint32(row[12:16]) != 0xabcdef01 ||
		binary.LittleEndian.Uint32(row[17:21]) != 512 ||
		row[21] != 100 {
		t.Fatalf("PartyP2PInfo row 1 unexpected: %x", row)
	}

	disband, err := PartyDisbandInfoContext(1, [2]byte{1, 10})
	if err != nil {
		t.Fatal(err)
	}
	wantDisband := []byte{1, 0, 0, 0, 1, 0, 1, 10, 0, 3, 0}
	if len(disband) != len(wantDisband) {
		t.Fatalf("PartyDisbandInfoContext len=%d want=%d", len(disband), len(wantDisband))
	}
	for i := range wantDisband {
		if disband[i] != wantDisband[i] {
			t.Fatalf("PartyDisbandInfoContext[%d]=%d want=%d (full=%x)", i, disband[i], wantDisband[i], disband)
		}
	}
	if _, err := PartyDisbandInfoContext(0, [2]byte{1, 10}); err == nil {
		t.Fatal("expected error on partyID=0")
	}
}
