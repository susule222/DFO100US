package protocol

import (
	"encoding/binary"
	"testing"
)

func wrapDMarketReq(pb []byte) []byte {
	out := make([]byte, 0, 4+len(pb))
	out = add32(out, uint32(len(pb)))
	return append(out, pb...)
}

func TestDMarketGoodsListRequestAndResponse(t *testing.T) {
	var filter []byte
	filter = pbAppendUint32(filter, 2, 1) // ListType = 1
	filter = pbAppendUint32(filter, 4, 3) // Job = 3
	filter = pbAppendUint32(filter, 12, 100000)
	filter = pbAppendUint32(filter, 13, 9000000)
	filter = pbAppendUint32(filter, 17, 111001)
	filter = pbAppendString(filter, 34, "dark")
	filter = pbAppendUint32(filter, 35, 2)
	var outer []byte
	outer = pbAppendBytes(outer, 2, filter)
	// Include trailing Blowfish zero padding.
	raw := append(wrapDMarketReq(outer), 0, 0, 0)

	req, err := DecodeDMarketGoodsListRequest(raw)
	if err != nil {
		t.Fatalf("DecodeDMarketGoodsListRequest: %v", err)
	}
	if req.ListType != 1 || req.Job != 3 || req.PriceMin != 100000 || req.PriceMax != 9000000 {
		t.Fatalf("unexpected filter fields: %+v", req)
	}
	if req.SlotItemIDs[0] != 111001 || req.SearchText != "dark" || req.Page != 2 {
		t.Fatalf("unexpected search/slot/page: %+v", req)
	}

	respBytes := EncodeDMarketGoodsListResponse(true, DMarketGoodsListResponse{
		Result:      0,
		ListType:    1,
		TotalPages:  3,
		CurrentPage: 0,
		Items: []DMarketReturnData{
			{
				GoodsID:        10001,
				SellerCharacID: 99,
				SellerName:     "StyleBot",
				Job:            0,
				Price:          2500000,
				Grade:          5, // invalid enum must be sanitized to 0
				State:          9, // invalid enum must be sanitized to 0
				Title:          "Test Set",
				Items: []DMarketAvatarItem{
					{ItemID: 12345, SlotOrCloneID: 1},
				},
			},
		},
	})
	if respBytes[0] != 1 {
		t.Fatalf("expected status byte 1, got %d", respBytes[0])
	}
	pbLen := int(binary.LittleEndian.Uint32(respBytes[1:5]))
	if pbLen != len(respBytes)-5 {
		t.Fatalf("length mismatch: hdr=%d actual=%d", pbLen, len(respBytes)-5)
	}
}

func TestDMarketProcLikeFindAndEmptyReq(t *testing.T) {
	// Empty CMD 1730 request
	if pb, err := unwrapDMarketProto(nil); err != nil || len(pb) != 0 {
		t.Fatalf("expected empty unwrap for nil payload, got len=%d err=%v", len(pb), err)
	}

	// CMD 1728 with nested f14 item entry
	var entry []byte
	entry = pbAppendUint32(entry, 1, 2)
	entry = pbAppendUint32(entry, 2, 556677)
	entry = pbAppendUint32(entry, 3, 1)
	var box []byte
	box = pbAppendBytes(box, 1, entry)
	var sub []byte
	sub = pbAppendUint32(sub, 2, DMarketMarketAvatar)
	sub = pbAppendUint32(sub, 3, DMarketProcRegister)
	sub = pbAppendUint32(sub, 5, 3200000)
	sub = pbAppendBytes(sub, 14, box)
	sub = pbAppendString(sub, 16, "MyLook")
	var outer []byte
	outer = pbAppendBytes(outer, 2, sub)

	procReq, err := DecodeDMarketGoodsProcRequest(wrapDMarketReq(outer))
	if err != nil {
		t.Fatalf("DecodeDMarketGoodsProcRequest: %v", err)
	}
	if procReq.MarketType != 1 || procReq.ProcType != 2 || procReq.Price != 3200000 || procReq.Title != "MyLook" {
		t.Fatalf("unexpected procReq: %+v", procReq)
	}
	if len(procReq.Items) != 1 || procReq.Items[0].ItemID != 556677 || procReq.Items[0].SlotOrIndex != 2 {
		t.Fatalf("unexpected procReq items: %+v", procReq.Items)
	}

	// CMD 1729
	var likePB []byte
	likePB = pbAppendUint32(likePB, 2, 10002)
	likePB = pbAppendUint32(likePB, 3, DMarketLikeActionAdd)
	likeReq, err := DecodeDMarketGiveLikeRequest(wrapDMarketReq(likePB))
	if err != nil || likeReq.GoodsID != 10002 || likeReq.Action != 1 {
		t.Fatalf("unexpected likeReq: %+v err=%v", likeReq, err)
	}

	// CMD 1731 packed repeated goodsIDs
	var packed []byte
	packed = pbAppendVarint(packed, 10001)
	packed = pbAppendVarint(packed, 10002)
	var findPB []byte
	findPB = pbAppendUint32(findPB, 2, 7)
	findPB = pbAppendBytes(findPB, 3, packed)
	findReq, err := DecodeDMarketFindDataRequest(wrapDMarketReq(findPB))
	if err != nil || findReq.ListType != 7 || len(findReq.GoodsIDs) != 2 || findReq.GoodsIDs[1] != 10002 {
		t.Fatalf("unexpected findReq: %+v err=%v", findReq, err)
	}

	// NOTIs must NOT have leading status byte
	noti := EncodeDMarketDPAvatarNoti([]DMarketDPAvatar{{GoodsID: 10001, Job: 0, Name: "Mannequin"}})
	if int(binary.LittleEndian.Uint32(noti[:4])) != len(noti)-4 {
		t.Fatalf("NOTI 1775 framing mismatch")
	}
	notiTop := EncodeDMarketWeeklyRankTopNoti([]DMarketDPAvatar{{GoodsID: 10001, RankOrSlot: 1}})
	if int(binary.LittleEndian.Uint32(notiTop[:4])) != len(notiTop)-4 {
		t.Fatalf("NOTI 1777 framing mismatch")
	}
	notiWish := EncodeDMarketInterestListNoti([]uint32{10001, 10002})
	if int(binary.LittleEndian.Uint32(notiWish[:4])) != len(notiWish)-4 {
		t.Fatalf("NOTI 1778 framing mismatch")
	}
	notiHash := EncodeDMarketRegItemHashNoti(1, 0, 0, 0, []uint32{11}, []uint32{22})
	if int(binary.LittleEndian.Uint32(notiHash[:4])) != len(notiHash)-4 {
		t.Fatalf("NOTI 1779 framing mismatch")
	}
	notiExp := EncodeDMarketGoodsExpiredNoti(0)
	if int(binary.LittleEndian.Uint32(notiExp[:4])) != len(notiExp)-4 {
		t.Fatalf("NOTI 1780 framing mismatch")
	}
}
