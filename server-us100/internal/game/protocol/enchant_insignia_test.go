package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestFlagGemsEncodeAndActorWornUS224(t *testing.T) {
	if _, ok := EncodeFlagGems([FlagGemSocketCount]uint32{}); ok {
		t.Fatal("empty flag gems should report ok=false")
	}
	gems := [FlagGemSocketCount]uint32{90000, 90001, 0, 94209}
	raw, ok := EncodeFlagGems(gems)
	if !ok {
		t.Fatal("valid flag gems should report ok=true")
	}
	if got := binary.LittleEndian.Uint16(raw[0:2]); got != 1 {
		t.Fatalf("gem 0 offset = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint16(raw[2:4]); got != 2 {
		t.Fatalf("gem 1 offset = %d, want 2", got)
	}
	if got := binary.LittleEndian.Uint16(raw[4:6]); got != 0 {
		t.Fatalf("gem 2 offset = %d, want 0", got)
	}
	if got := binary.LittleEndian.Uint16(raw[6:8]); got != 4210 {
		t.Fatalf("gem 3 offset = %d, want 4210", got)
	}

	baseActor, err := appendActorWornUS224(nil, []ActorWornUS224{{Slot: 31, Template: 100380044}})
	if err != nil {
		t.Fatalf("appendActorWornUS224 base: %v", err)
	}
	gemActor, err := appendActorWornUS224(nil, []ActorWornUS224{{Slot: 31, Template: 100380044, FlagGems: gems}})
	if err != nil {
		t.Fatalf("appendActorWornUS224 gems: %v", err)
	}
	if len(gemActor)-len(baseActor) != len(raw) {
		t.Fatalf("ActorWornUS224 delta = %d, want %d", len(gemActor)-len(baseActor), len(raw))
	}
	wantPayload := append(add32(nil, uint32(len(raw))), raw[:]...)
	if !bytes.Contains(gemActor, wantPayload) {
		t.Fatal("ActorWornUS224 missing 8-byte flag gem payload #2")
	}
}

func TestUseEnchantBeadCodec(t *testing.T) {
	raw := make([]byte, 16)
	raw[0] = 0
	binary.LittleEndian.PutUint16(raw[1:3], 72)
	raw[3] = 3
	binary.LittleEndian.PutUint16(raw[4:6], 14)
	binary.LittleEndian.PutUint32(raw[6:10], 10327792)

	req, err := DecodeUseEnchantBead(raw[:10])
	if err != nil {
		t.Fatalf("DecodeUseEnchantBead(10B): %v", err)
	}
	if req.BeadSpace != 0 || req.BeadSlot != 72 || req.TargetSpace != 3 || req.TargetSlot != 14 || req.SelectedCardID != 10327792 {
		t.Fatalf("unexpected UseEnchantBeadRequest: %+v", req)
	}
	reqPad, err := DecodeUseEnchantBead(raw)
	if err != nil || reqPad != req {
		t.Fatalf("DecodeUseEnchantBead(16B): req=%+v err=%v", reqPad, err)
	}
	if ack := UseEnchantBeadSuccess(3, 14); !bytes.Equal(ack, []byte{1, 3, 14, 0}) {
		t.Fatalf("UseEnchantBeadSuccess = %x, want 01030e00", ack)
	}
	if ref := UseEnchantBeadRefused(0x13); !bytes.Equal(ref, []byte{0, 0x13, 0}) {
		t.Fatalf("UseEnchantBeadRefused = %x, want 001300", ref)
	}
}

func TestMountFlagGemCodec(t *testing.T) {
	raw := make([]byte, 16)
	binary.LittleEndian.PutUint32(raw[0:4], 100380044)
	binary.LittleEndian.PutUint16(raw[4:6], 56)
	binary.LittleEndian.PutUint32(raw[6:10], 90000)
	raw[10] = 2

	req, err := DecodeMountFlagGem(raw[:11])
	if err != nil {
		t.Fatalf("DecodeMountFlagGem(11B): %v", err)
	}
	if req.InsigniaTemplate != 100380044 || req.GemSlot != 56 || req.GemTemplate != 90000 || req.SocketIndex != 2 {
		t.Fatalf("unexpected MountFlagGemRequest: %+v", req)
	}
	reqPad, err := DecodeMountFlagGem(raw)
	if err != nil || reqPad != req {
		t.Fatalf("DecodeMountFlagGem(16B): req=%+v err=%v", reqPad, err)
	}
	if ack := MountFlagGemSuccess(); !bytes.Equal(ack, []byte{1}) {
		t.Fatalf("MountFlagGemSuccess = %x, want 01", ack)
	}
	if ref := MountFlagGemRefused(0x114); !bytes.Equal(ref, []byte{0, 0x14, 0x01}) {
		t.Fatalf("MountFlagGemRefused = %x, want 001401", ref)
	}
}
