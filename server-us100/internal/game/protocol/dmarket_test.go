package protocol

import (
	"encoding/binary"
	"encoding/hex"
	"reflect"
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
	filter = pbAppendUint32(filter, 12, 5)
	filter = pbAppendUint32(filter, 13, 9)
	filter = pbAppendUint32(filter, 14, 4)
	filter = pbAppendUint32(filter, 16, 111000)
	filter = pbAppendUint32(filter, 17, 111001)
	filter = pbAppendUint32(filter, 26, 1)
	filter = pbAppendUint32(filter, 27, 2)
	filter = pbAppendUint32(filter, 28, 9)
	filter = pbAppendUint32(filter, 29, 1)
	filter = pbAppendUint32(filter, 30, 100000)
	filter = pbAppendUint32(filter, 31, 9000000)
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
	if req.ListType != 1 || !req.HasJob || req.Job != 3 || !req.HasCategoryTag || req.CategoryTag != 5 || !req.HasThemeTag || req.ThemeTag != 9 || req.SortType != 4 {
		t.Fatalf("unexpected filter fields: %+v", req)
	}
	if !req.HasPieceCountRange || req.MinPieces != 2 || req.MaxPieces != 9 || !req.HasPriceRange || req.PriceMin != 100000 || req.PriceMax != 9000000 {
		t.Fatalf("unexpected range fields: %+v", req)
	}
	if req.SlotItemIDs[0] != 111000 || req.SlotItemIDs[1] != 111001 || req.SearchText != "dark" || req.Page != 2 {
		t.Fatalf("unexpected search/slot/page: %+v", req)
	}

	respBytes := EncodeDMarketGoodsListResponse(true, DMarketGoodsListResponse{
		Result:      0,
		ListType:    1,
		TotalCount:  30,
		CurrentPage: 1,
		Items: []DMarketReturnData{
			{
				GoodsID:        10001,
				SellerCharacID: 99,
				SellerName:     "StyleBot",
				CategoryTag:    17,
				ThemeTag:       6,
				Price:          2500000,
				LikeCount:      42,
				EmblemGrade:    5, // invalid enum must be sanitized to 0
				TitleID:        10010051,
				Job:            0,
				RankOrTier:     3,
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
	// Verify encoded RETURN_DATA field mapping directly.
	var gotCat, gotTheme, gotLike, gotGrade, gotTitleID, gotTier, gotState uint32
	pb := respBytes[5:]
	for len(pb) > 0 {
		tag, n, ok := pbConsumeVarint(pb)
		if !ok {
			t.Fatalf("bad outer tag")
		}
		pb = pb[n:]
		fnum, wt := uint32(tag>>3), uint32(tag&7)
		if wt == 2 && fnum == 3 {
			sub, sn, ok := pbConsumeBytes(pb)
			if !ok {
				t.Fatalf("bad f3 bytes")
			}
			pb = pb[sn:]
			for len(sub) > 0 {
				st, sn2, ok := pbConsumeVarint(sub)
				if !ok {
					t.Fatalf("bad sub tag")
				}
				sub = sub[sn2:]
				sf, sw := uint32(st>>3), uint32(st&7)
				if sw == 0 {
					v, vn, ok := pbConsumeVarint(sub)
					if !ok {
						t.Fatalf("bad sub varint")
					}
					sub = sub[vn:]
					switch sf {
					case 4:
						gotCat = uint32(v)
					case 5:
						gotTheme = uint32(v)
					case 10:
						gotLike = uint32(v)
					case 11:
						gotGrade = uint32(v)
					case 13:
						gotTitleID = uint32(v)
					case 16:
						gotTier = uint32(v)
					case 17:
						gotState = uint32(v)
					}
				} else {
					sk, ok := pbSkipField(sub, sw)
					if !ok {
						t.Fatalf("skip sub failed")
					}
					sub = sub[sk:]
				}
			}
			continue
		}
		sk, ok := pbSkipField(pb, wt)
		if !ok {
			t.Fatalf("skip outer failed")
		}
		pb = pb[sk:]
	}
	if gotCat != 17 || gotTheme != 6 || gotLike != 42 || gotGrade != 0 || gotTitleID != 10010051 || gotTier != 3 || gotState != 0 {
		t.Fatalf("RETURN_DATA field mismatch: cat=%d theme=%d like=%d grade=%d tid=%d tier=%d state=%d",
			gotCat, gotTheme, gotLike, gotGrade, gotTitleID, gotTier, gotState)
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

	// Verify exact DFO.exe ProcType enum values from disassembly.
	if DMarketProcBuy != 1 || DMarketProcRegister != 2 || DMarketProcCancel != 3 || DMarketProcExtend != 4 {
		t.Fatalf("unexpected ProcType enums: buy=%d reg=%d cancel=%d extend=%d",
			DMarketProcBuy, DMarketProcRegister, DMarketProcCancel, DMarketProcExtend)
	}

	// Decode exact live CMD 1727 payload captured from runtime/interactive/events.jsonl.
	liveHex, err := hex.DecodeString("09000000120710011a03089d4e000000")
	if err != nil {
		t.Fatalf("hex decode: %v", err)
	}
	liveReq, err := DecodeDMarketGoodsListRequest(liveHex)
	if err != nil {
		t.Fatalf("DecodeDMarketGoodsListRequest(live): %v", err)
	}
	if liveReq.ListType != 1 || !reflect.DeepEqual(liveReq.GoodsIDs, []uint32{10013}) {
		t.Fatalf("unexpected liveReq: %+v", liveReq)
	}
	// Also test packed repeated field 1 inside field 3 submessage.
	var idPacked []byte
	idPacked = pbAppendVarint(idPacked, 10013)
	idPacked = pbAppendVarint(idPacked, 10015)
	var idBox []byte
	idBox = pbAppendBytes(idBox, 1, idPacked)
	var filterPacked []byte
	filterPacked = pbAppendUint32(filterPacked, 2, 1)
	filterPacked = pbAppendBytes(filterPacked, 3, idBox)
	packedReq, err := DecodeDMarketGoodsListRequest(wrapDMarketReq(pbAppendBytes(nil, 2, filterPacked)))
	if err != nil || !reflect.DeepEqual(packedReq.GoodsIDs, []uint32{10013, 10015}) {
		t.Fatalf("unexpected packedReq: %+v err=%v", packedReq, err)
	}
}

func TestDMarketDecodeLiveCapturedPayloads(t *testing.T) {
	// 1) CMD 1727 search "鬼剑士(男)幻想": f10=[10010051..10010054], f14=4, f26=1, f27=2, f28=9, f29=1, f30=0, f31=800000000, f35=1
	rawSearch, err := hex.DecodeString("330000001231100150c3fbe20450c4fbe20450c5fbe20450c6fbe2047004d00101d80102e00109e80101f00100f8018090bcfd0298020100")
	if err != nil {
		t.Fatalf("hex decode search: %v", err)
	}
	sReq, err := DecodeDMarketGoodsListRequest(rawSearch)
	if err != nil {
		t.Fatalf("decode live search: %v", err)
	}
	wantTitles := []uint32{10010051, 10010052, 10010053, 10010054}
	if sReq.ListType != 1 || !reflect.DeepEqual(sReq.TitleIDs, wantTitles) || sReq.SortType != 4 ||
		!sReq.HasPieceCountRange || sReq.MinPieces != 2 || sReq.MaxPieces != 9 ||
		!sReq.HasPriceRange || sReq.PriceMin != 0 || sReq.PriceMax != 800000000 || sReq.Page != 1 {
		t.Fatalf("unexpected live search req: %+v", sReq)
	}

	// 2) CMD 1727 wishlist/favorite: f2=6, f14=1, f35=1
	rawWish, _ := hex.DecodeString("09000000120710067001980201000000")
	wReq, err := DecodeDMarketGoodsListRequest(rawWish)
	if err != nil || wReq.ListType != 6 || wReq.SortType != 1 || wReq.Page != 1 {
		t.Fatalf("unexpected live wish req: %+v err=%v", wReq, err)
	}

	// 3) CMD 1727 goods ID query: f2=1, f3={f1=10057}
	rawID, _ := hex.DecodeString("09000000120710011a0308c94e000000")
	iReq, err := DecodeDMarketGoodsListRequest(rawID)
	if err != nil || iReq.ListType != 1 || !reflect.DeepEqual(iReq.GoodsIDs, []uint32{10057}) {
		t.Fatalf("unexpected live id req: %+v err=%v", iReq, err)
	}

	// 4) CMD 1731 ShowWindow query: f2=4, f3=[10045..10040]
	rawFind, _ := hex.DecodeString("14000000100418bd4e18bc4e18bb4e18ba4e18b94e18b84e0000000000000000")
	fReq, err := DecodeDMarketFindDataRequest(rawFind)
	wantShows := []uint32{10045, 10044, 10043, 10042, 10041, 10040}
	if err != nil || fReq.ListType != 4 || !reflect.DeepEqual(fReq.GoodsIDs, wantShows) {
		t.Fatalf("unexpected live find req: %+v err=%v", fReq, err)
	}
}
