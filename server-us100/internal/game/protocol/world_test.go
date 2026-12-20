package protocol

import (
	"encoding/hex"
	"testing"
)

func TestAreaChangeNativeWriterSequence(t *testing.T) {
	// Native writer field widths, deliberately distinct values for every field.
	p, _ := hex.DecodeString("26000000010000003102ea00002700000003000405000000")
	r, e := DecodeAreaChangeRequest(p)
	if e != nil || r.Town != 38 || r.Area != 1 || r.X != 561 || r.Y != 234 || r.Flag != 0 || r.PreviousTown != 39 || r.PreviousArea != 3 || r.TailFlags != [2]byte{4, 5} {
		t.Fatalf("decode native sequence: %+v %v", r, e)
	}
	p[len(p)-1] = 1
	if _, e = DecodeAreaChangeRequest(p); e == nil {
		t.Fatal("accepted nonzero tail")
	}
	if _, e = DecodeAreaChangeRequest(p[:20]); e == nil {
		t.Fatal("accepted truncated request")
	}
}

func TestUserAreaNativeReaderSequence(t *testing.T) {
	p, e := UserArea(38, 1, AreaUser{ActorServerID: 3, X: 561, Y: 234, Flags: [3]byte{0, 1, 1}})
	if e != nil || hex.EncodeToString(p) != "030026000000010000003102ea000001" {
		t.Fatalf("user area %x %v", p, e)
	}
	p, e = AreaChangeFailure(7, 38, 3)
	if e != nil || hex.EncodeToString(p) != "0007002600000003000000" {
		t.Fatalf("area refusal %x %v", p, e)
	}
	if got := hex.EncodeToString(SeriaReturnTownSuccess(40)); got != "0128000000" {
		t.Fatalf("seria return town success %s", got)
	}
	if got := hex.EncodeToString(SeriaReturnTownRefused(4)); got != "000400" {
		t.Fatalf("seria return town refused %s", got)
	}
}

func TestAreaChangeLiveSeriaSameTownWarpTail6(t *testing.T) {
	p, err := hex.DecodeString("26000000000000005702fb00052600000001000600000000")
	if err != nil {
		t.Fatal(err)
	}
	r, err := DecodeAreaChangeRequest(p)
	if err != nil {
		t.Fatalf("DecodeAreaChangeRequest failed: %v", err)
	}
	if r.Town != 38 || r.Area != 0 || r.X != 599 || r.Y != 251 || r.Flag != 5 || r.PreviousTown != 38 || r.PreviousArea != 1 || r.TailFlags != [2]byte{6, 0} {
		t.Fatalf("unexpected decoded request: %+v", r)
	}
	if !IsSeriaWarpTail(6) || !IsSeriaWarpTail(5) || IsSeriaWarpTail(0) {
		t.Fatalf("IsSeriaWarpTail mismatch")
	}
}

func TestUserMove(t *testing.T) {
	p, err := UserMove(20001, 450, 260, 1, 0)
	if err != nil {
		t.Fatalf("UserMove: %v", err)
	}
	// actor=20001 (0x4e21 -> 21 4e), x=450 (0x01c2 -> c2 01), y=260 (0x0104 -> 04 01), motion=1, default speed=100 (0x0064 -> 64 00)
	if got := hex.EncodeToString(p); got != "214ec2010401016400" {
		t.Fatalf("UserMove = %s, want 214ec2010401016400", got)
	}
	if _, err := UserMove(0, 100, 100, 1, 100); err == nil {
		t.Fatal("expected error for actor 0")
	}
}

func TestAuraTeleportLiveCaptureAndReplies(t *testing.T) {
	raw, err := hex.DecodeString("ffffffffffffffff280000000043073901050000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeAuraTeleportRequest(raw)
	if err != nil {
		t.Fatalf("DecodeAuraTeleportRequest failed: %v", err)
	}
	if req.TargetActorID != 0xffffffff || req.TargetNPCID != 0xffffffff || req.Town != 40 || req.Area != 0 || req.X != 1859 || req.Y != 313 || req.Mode != 5 {
		t.Fatalf("unexpected decoded solo aura teleport: %+v", req)
	}
	partyRaw, err := hex.DecodeString("214e0000ffffffffffffffffffffffffffff000000000000")
	if err != nil {
		t.Fatal(err)
	}
	partyReq, err := DecodeAuraTeleportRequest(partyRaw)
	if err != nil {
		t.Fatalf("DecodeAuraTeleportRequest party failed: %v", err)
	}
	if partyReq.TargetActorID != 20001 || partyReq.Town != 0xffffffff {
		t.Fatalf("unexpected decoded party aura teleport: %+v", partyReq)
	}
	if _, err := DecodeAuraTeleportRequest(raw[:17]); err == nil {
		t.Fatal("expected error for truncated aura teleport request")
	}
	if got := hex.EncodeToString(AuraTeleportSuccess()); got != "01" {
		t.Fatalf("AuraTeleportSuccess = %s, want 01", got)
	}
	if got := hex.EncodeToString(AuraTeleportFailure(8, 0)); got != "00080000000000" {
		t.Fatalf("AuraTeleportFailure(8, 0) = %s, want 00080000000000", got)
	}
}
