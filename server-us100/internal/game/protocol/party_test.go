package protocol

import (
	"bytes"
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
	solo, err := SoloPartyInfoContext(42, [2]byte{1, 20})
	if err != nil {
		t.Fatal(err)
	}
	one, err := PartyInfoContext(1, []uint16{42}, 1, [2]byte{1, 20})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(solo, one) {
		t.Fatalf("1-member PartyInfoContext mismatches SoloPartyInfoContext")
	}
	four, err := PartyInfoContext(1, []uint16{42, 20001, 20002, 20003}, 4, [2]byte{1, 20})
	if err != nil {
		t.Fatal(err)
	}
	if want := 47 + 1 + 9*4 + 15; len(four) != want {
		t.Fatalf("4-member PartyInfoContext len = %d, want %d", len(four), want)
	}
	if four[15] != 4 || four[47] != 4 {
		t.Fatalf("capacity=%d members=%d, want 4/4", four[15], four[47])
	}
	if got := binary.LittleEndian.Uint16(four[48+3*9+1 : 48+3*9+3]); got != 20003 {
		t.Fatalf("slot 3 actor = %d, want 20003", got)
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
}
