package protocol

import (
	"bytes"
	"testing"
)

func TestDecreaseDurabilityCodec(t *testing.T) {
	if _, err := DecodeDecreaseDurabilityRequest(nil); err == nil {
		t.Fatal("expected error for empty payload")
	}
	slot, err := DecodeDecreaseDurabilityRequest([]byte{17})
	if err != nil || slot != 17 {
		t.Fatalf("1-byte decode: got (%d, %v)", slot, err)
	}
	slot, err = DecodeDecreaseDurabilityRequest([]byte{0x11, 0, 0, 0, 0, 0, 0, 0})
	if err != nil || slot != 17 {
		t.Fatalf("8-byte padded decode: got (%d, %v)", slot, err)
	}
	if got := DecreaseDurabilitySuccess(17); !bytes.Equal(got, []byte{1, 17}) {
		t.Fatalf("DecreaseDurabilitySuccess = %x, want 0111", got)
	}
	if got := DecreaseDurabilityRefused(); !bytes.Equal(got, []byte{0}) {
		t.Fatalf("DecreaseDurabilityRefused = %x, want 00", got)
	}
}

func TestRepairEquipmentCodec(t *testing.T) {
	if _, err := DecodeRepairEquipmentRequest([]byte{0, 1, 2}); err == nil {
		t.Fatal("expected error for short repair payload")
	}
	raw := []byte{3, 0x0e, 0x00, 0x2a, 0x00, 1, 0, 0}
	req, err := DecodeRepairEquipmentRequest(raw)
	if err != nil {
		t.Fatalf("DecodeRepairEquipmentRequest failed: %v", err)
	}
	if req.Space != 3 || req.Slot != 14 || req.NPCIndex != 42 || req.UseFreeTicket != 1 || req.UseRepairPass != 0 {
		t.Fatalf("unexpected decoded request: %+v", req)
	}

	ack := RepairEquipmentSuccess(0x12345678, 0, RepairAllSlot, 2)
	want := []byte{1, 0x78, 0x56, 0x34, 0x12, 0, 0xff, 0xff, 2, 0}
	if !bytes.Equal(ack, want) {
		t.Fatalf("RepairEquipmentSuccess = %x, want %x", ack, want)
	}
	if got := RepairEquipmentRefused(10); !bytes.Equal(got, []byte{0, 10, 0}) {
		t.Fatalf("RepairEquipmentRefused = %x, want 000a00", got)
	}
}
