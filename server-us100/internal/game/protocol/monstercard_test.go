package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestDecodeAndEncodeUpgradeCard(t *testing.T) {
	// Target (0, 235), 2 fodders: (0, 236), (0, 237) -> 10 bytes padded to 16.
	raw := make([]byte, 16)
	raw[0] = 0
	binary.LittleEndian.PutUint16(raw[1:3], 235)
	raw[3] = 2
	raw[4] = 0
	binary.LittleEndian.PutUint16(raw[5:7], 236)
	raw[7] = 0
	binary.LittleEndian.PutUint16(raw[8:10], 237)

	req, err := DecodeUpgradeCard(raw)
	if err != nil {
		t.Fatalf("DecodeUpgradeCard failed: %v", err)
	}
	if req.Target.Space != 0 || req.Target.Slot != 235 || len(req.Fodders) != 2 || req.Fodders[0].Slot != 236 || req.Fodders[1].Slot != 237 {
		t.Fatalf("unexpected decoded request: %+v", req)
	}

	raw[15] = 1
	if _, err := DecodeUpgradeCard(raw); err == nil {
		t.Fatal("expected nonzero padding error")
	}

	ack := UpgradeCardSuccess(true, 10326811, 2, 1)
	want := []byte{1, 1, 0, 0, 0, 0, 2, 1}
	binary.LittleEndian.PutUint32(want[2:6], 10326811)
	if !bytes.Equal(ack, want) {
		t.Fatalf("UpgradeCardSuccess = %x, want %x", ack, want)
	}
	if ref := UpgradeCardRefused(0x13); !bytes.Equal(ref, []byte{0, 0x13, 0}) {
		t.Fatalf("UpgradeCardRefused = %x", ref)
	}
}

func TestDecodeAndEncodeMonsterCardBind(t *testing.T) {
	// Abello NPC (0xFFFF), 3 cards at slots 235, 236, 237 -> 9 bytes padded to 16.
	raw := make([]byte, 16)
	binary.LittleEndian.PutUint16(raw[0:2], MonsterCardBindNPCSlot)
	raw[2] = 3
	binary.LittleEndian.PutUint16(raw[3:5], 235)
	binary.LittleEndian.PutUint16(raw[5:7], 236)
	binary.LittleEndian.PutUint16(raw[7:9], 237)

	req, err := DecodeMonsterCardBind(raw)
	if err != nil {
		t.Fatalf("DecodeMonsterCardBind failed: %v", err)
	}
	if req.BindItemSlot != 0xffff || len(req.CardSlots) != 3 || req.CardSlots[2] != 237 {
		t.Fatalf("unexpected decoded bind request: %+v", req)
	}

	ack := MonsterCardBindSuccess(0xffff, []uint16{235, 236}, []MonsterCardBindResult{
		{Slot: 240, Template: 10312977, Amount: 1, Upgrade: 0},
	}, true)
	if ack[0] != 1 || binary.LittleEndian.Uint16(ack[1:3]) != 0xffff || ack[3] != 2 {
		t.Fatalf("unexpected ACK 406 header: %x", ack)
	}
	if ack[8] != 1 || binary.LittleEndian.Uint16(ack[9:11]) != 240 || binary.LittleEndian.Uint32(ack[11:15]) != 10312977 || binary.LittleEndian.Uint32(ack[15:19]) != 1 || ack[19] != 0 || ack[20] != 1 {
		t.Fatalf("unexpected ACK 406 body: %x", ack)
	}
}

func TestDecodeAndEncodePortableEnchantAndStore(t *testing.T) {
	raw1928 := make([]byte, 16)
	binary.LittleEndian.PutUint32(raw1928[0:4], 10)
	binary.LittleEndian.PutUint32(raw1928[4:8], 235)
	binary.LittleEndian.PutUint32(raw1928[8:12], 70)
	req1928, err := DecodeUsePortableEnchant(raw1928)
	if err != nil || req1928.SlotA != 10 || req1928.SlotB != 235 || req1928.PortableSlot != 70 {
		t.Fatalf("DecodeUsePortableEnchant = %+v err=%v", req1928, err)
	}
	ack1928 := UsePortableEnchantSuccess([]PortableEnchantTarget{{Slot: 10, Space: 0, Amount: 1}, {Slot: 235, Space: 0, Amount: 0}})
	if len(ack1928) != 16 || ack1928[0] != 1 || ack1928[1] != 2 {
		t.Fatalf("unexpected ACK 1928: %x", ack1928)
	}

	raw593 := make([]byte, 16)
	binary.LittleEndian.PutUint16(raw593[0:2], 100)
	binary.LittleEndian.PutUint32(raw593[2:6], 5000)
	raw593[6] = 2
	raw593[7] = 3
	binary.LittleEndian.PutUint16(raw593[8:10], 14)
	raw593[10] = 0
	binary.LittleEndian.PutUint16(raw593[11:13], 235)
	req593, err := DecodeUseEnchantStore(raw593)
	if err != nil || req593.ShopOwnerWireID != 100 || req593.Fee != 5000 || len(req593.Items) != 2 || req593.Items[0].Space != 3 || req593.Items[0].Slot != 14 {
		t.Fatalf("DecodeUseEnchantStore = %+v err=%v", req593, err)
	}
	ack593 := UseEnchantStoreSuccess(true, 10326811, 2, 5000, 299, 1)
	if len(ack593) != 19 || ack593[0] != 1 || ack593[1] != 1 || binary.LittleEndian.Uint32(ack593[2:6]) != 10326811 || ack593[6] != 2 {
		t.Fatalf("unexpected ACK 593: %x", ack593)
	}
}
