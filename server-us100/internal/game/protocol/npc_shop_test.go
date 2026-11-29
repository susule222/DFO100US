package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestDecodeNPCShopBuyRequest(t *testing.T) {
	raw := make([]byte, 24)
	binary.LittleEndian.PutUint32(raw[0:4], 50052389)
	binary.LittleEndian.PutUint32(raw[4:8], 2)
	binary.LittleEndian.PutUint32(raw[8:12], 100000399)
	binary.LittleEndian.PutUint32(raw[12:16], 100000827)
	raw[16] = 0
	req, err := DecodeNPCShopBuyRequest(raw)
	if err != nil {
		t.Fatalf("DecodeNPCShopBuyRequest: %v", err)
	}
	if req.ItemTemplate != 50052389 || req.Quantity != 2 || req.ShopID != 100000399 || req.NPCID != 100000827 || req.TabIndex != 0 {
		t.Fatalf("unexpected decoded request: %+v", req)
	}
}

func TestNPCShopBuySuccessLayout(t *testing.T) {
	var row [CurrentItemRecordSize]byte
	binary.LittleEndian.PutUint16(row[0:2], 55)
	binary.LittleEndian.PutUint32(row[2:6], 50052389)
	binary.LittleEndian.PutUint32(row[6:10], 1)

	p, err := NPCShopBuySuccess(123456, 0, 0, 50, row, []NPCShopMaterialUpdate{
		{Template: 50052385, Remaining: 200},
	})
	if err != nil {
		t.Fatalf("NPCShopBuySuccess: %v", err)
	}
	wantLen := 1 + 16 + 0xb1 + 1 + 8
	if len(p) != wantLen {
		t.Fatalf("len=%d, want %d", len(p), wantLen)
	}
	if p[0] != 1 {
		t.Fatalf("ok=%d, want 1", p[0])
	}
	if got := binary.LittleEndian.Uint32(p[1:5]); got != 123456 {
		t.Fatalf("gold=%d, want 123456", got)
	}
	if got := binary.LittleEndian.Uint32(p[13:17]); got != 50 {
		t.Fatalf("point=%d, want 50", got)
	}
	if got := binary.LittleEndian.Uint16(p[17:19]); got != 55 {
		t.Fatalf("row slot=%d, want 55", got)
	}
	matOff := 1 + 16 + 0xb1
	if p[matOff] != 1 {
		t.Fatalf("mat count=%d, want 1", p[matOff])
	}
	if got := binary.LittleEndian.Uint32(p[matOff+1 : matOff+5]); got != 50052385 {
		t.Fatalf("mat template=%d, want 50052385", got)
	}
	if got := binary.LittleEndian.Uint32(p[matOff+5 : matOff+9]); got != 200 {
		t.Fatalf("mat remaining=%d, want 200", got)
	}
}

func TestNPCShopLimitsRoundTrip(t *testing.T) {
	// Live capture from Seria's room CoinShop (NPC 20673 = 0x50c1)
	npc, err := DecodeNPCShopLimitsRequest([]byte{0xc1, 0x50, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
	if err != nil || npc != 20673 {
		t.Fatalf("DecodeNPCShopLimitsRequest: npc=%d err=%v", npc, err)
	}
	pkt := NPCShopLimitsSuccess(
		nil,
		[]NPCShopLimitCount{{Template: 50052392, Count: 1}},
		nil,
		[]NPCShopLimitCount{{Template: 50052389, Count: 1}},
	)
	if len(pkt) != 1+4*4+2*8 {
		t.Fatalf("unexpected ACK 707 len=%d", len(pkt))
	}
	if pkt[0] != 1 {
		t.Fatalf("ok=%d, want 1", pkt[0])
	}
	// List 1 (charAccum) = 0, List 2 (acctAccum) = 1
	if binary.LittleEndian.Uint32(pkt[1:5]) != 0 || binary.LittleEndian.Uint32(pkt[5:9]) != 1 {
		t.Fatalf("unexpected list headers")
	}
	if binary.LittleEndian.Uint32(pkt[9:13]) != 50052392 || binary.LittleEndian.Uint32(pkt[13:17]) != 1 {
		t.Fatalf("unexpected acctAccum entry")
	}
}

func TestNPCShopSellAndBuybackCodecs(t *testing.T) {
	// Live capture from Seria NPC 2, Shop 15, Space 0, Slot 13, Amount 1, Tag 0x1d.
	raw, err := hex.DecodeString("020000000f00000001000d00010000001d00000000000000")
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeNPCShopSellRequest(raw)
	if err != nil {
		t.Fatalf("DecodeNPCShopSellRequest: %v", err)
	}
	if req.NPCID != 2 || req.ShopID != 15 || len(req.Items) != 1 {
		t.Fatalf("unexpected sell header: %+v", req)
	}
	if req.Items[0] != (NPCShopSellItem{Space: 0, Slot: 13, Amount: 1, Tag: 0x1d}) {
		t.Fatalf("unexpected sell item: %+v", req.Items[0])
	}

	ack := NPCShopSellSuccess(4745320, []NPCShopSoldItem{
		{Space: 0, Slot: 13, Amount: 1},
		{Space: 0, Slot: 65, Amount: 5},
	})
	if len(ack) != 1+8+2*7 {
		t.Fatalf("ACK 22 len=%d, want %d", len(ack), 1+8+2*7)
	}
	if ack[0] != 1 || binary.LittleEndian.Uint32(ack[1:5]) != 4745320 || binary.LittleEndian.Uint32(ack[5:9]) != 2 {
		t.Fatalf("unexpected ACK 22 header: %x", ack[:9])
	}
	if ack[9] != 0 || binary.LittleEndian.Uint16(ack[10:12]) != 13 || binary.LittleEndian.Uint32(ack[12:16]) != 1 {
		t.Fatalf("unexpected ACK 22 item 0: %x", ack[9:16])
	}
	if ack[16] != 0 || binary.LittleEndian.Uint16(ack[17:19]) != 65 || binary.LittleEndian.Uint32(ack[19:23]) != 5 {
		t.Fatalf("unexpected ACK 22 item 1: %x", ack[16:23])
	}
	if !bytes.Equal(NPCShopSellRefused(0xeb), []byte{0, 0xeb, 0}) {
		t.Fatalf("NPCShopSellRefused(0xeb) = %x", NPCShopSellRefused(0xeb))
	}

	var row [CurrentItemRecordSize]byte
	binary.LittleEndian.PutUint16(row[0:2], 13)
	binary.LittleEndian.PutUint32(row[2:6], 400090164)
	binary.LittleEndian.PutUint32(row[6:10], 1)
	bb, err := NPCShopBuybackList([]NPCShopBuybackEntry{{Price: 1600, Row: row}})
	if err != nil {
		t.Fatalf("NPCShopBuybackList: %v", err)
	}
	if len(bb) != 1+4+0xb1 || bb[0] != 1 || binary.LittleEndian.Uint32(bb[1:5]) != 1600 {
		t.Fatalf("unexpected NOTI 292 header: len=%d head=%x", len(bb), bb[:9])
	}
	if binary.LittleEndian.Uint32(bb[7:11]) != 400090164 {
		t.Fatalf("unexpected NOTI 292 item template: %d", binary.LittleEndian.Uint32(bb[7:11]))
	}

	bbReq, err := DecodeNPCShopBuybackRequest([]byte{2, 0x02, 0x00, 0x00, 0x00, 0, 0, 0})
	if err != nil || bbReq.Index != 2 || bbReq.NPCID != 2 {
		t.Fatalf("DecodeNPCShopBuybackRequest: %+v err=%v", bbReq, err)
	}
	if !bytes.Equal(NPCShopBuybackSuccess(13), []byte{1, 13, 0}) {
		t.Fatalf("NPCShopBuybackSuccess = %x", NPCShopBuybackSuccess(13))
	}
	if !bytes.Equal(NPCShopBuybackRefused(0x46), []byte{0, 0x46, 0}) {
		t.Fatalf("NPCShopBuybackRefused = %x", NPCShopBuybackRefused(0x46))
	}
}
