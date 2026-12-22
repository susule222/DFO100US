package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func encodeTestVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func encodeTestUint32(b []byte, field, v uint32) []byte {
	b = encodeTestVarint(b, uint64(field<<3))
	return encodeTestVarint(b, uint64(v))
}

func encodeTestBytes(b []byte, field uint32, raw []byte) []byte {
	b = encodeTestVarint(b, uint64((field<<3)|2))
	b = encodeTestVarint(b, uint64(len(raw)))
	return append(b, raw...)
}

func wrapTestDMarketProto(pb []byte) []byte {
	out := make([]byte, 4+len(pb))
	binary.LittleEndian.PutUint32(out[:4], uint32(len(pb)))
	copy(out[4:], pb)
	return out
}

func setupTestDMarketSession(t *testing.T, chType uint32, startGold uint32) (*worldSession, *storage.Store) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "dmarket.db")
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: dbPath})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := st.MigrateCharacterEvents(ctx); err != nil {
		t.Fatalf("MigrateCharacterEvents: %v", err)
	}

	acctID, err := st.DevelopmentAccount(ctx, "dmarket-tester")
	if err != nil {
		t.Fatalf("DevelopmentAccount: %v", err)
	}
	const testChecksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	cat := catalog.WorldCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: testChecksum},
		Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(38, 1): {
				Town:            38,
				Area:            1,
				SeriaReturnWarp: true,
				Walkable:        [][4]int32{{0, 0, 1000, 600}},
			},
			catalog.AreaKey(90, 0): {
				Town:     90,
				Area:     0,
				Walkable: [][4]int32{{100, 100, 700, 400}},
				Portals:  []catalog.Portal{{Town: 90, Area: 1, Bounds: [4]int32{400, 300, 100, 80}}},
			},
			catalog.AreaKey(90, 1): {
				Town:     90,
				Area:     1,
				Walkable: [][4]int32{{100, 100, 1200, 500}},
				Portals:  []catalog.Portal{{Town: 90, Area: 0, Bounds: [4]int32{200, 120, 100, 80}}},
			},
		},
	}
	worldSvc := &world.Service{Store: st, Catalog: cat}

	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    startGold,
		WornAvatars: []inventory.BagEquipment{
			{Slot: 0, Template: 501000001},
			{Slot: 1, Template: 501000002},
		},
	}
	baseState, err := json.Marshal(character.State{Level: 100, Advancement: 1})
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	baseState, err = inventory.SaveBag(baseState, bag)
	if err != nil {
		t.Fatalf("SaveBag: %v", err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "FashionHero",
		Profession:    0,
		ConfigVersion: testChecksum,
		State:         baseState,
	}, 10)
	if err != nil {
		t.Fatalf("CreateCharacter: %v", err)
	}
	role.WireID = 1001

	charSvc := &character.Service{Store: st}
	ws := &worldSession{
		service:     worldSvc,
		account:     acctID,
		role:        role,
		level:       100,
		characters:  charSvc,
		channelType: chType,
		ai:          &worldAIState{},
	}
	return ws, st
}

func TestDMarketChannel70EntryAndNormalChannelRecovery(t *testing.T) {
	ws, st := setupTestDMarketSession(t, 70, 50000000)
	normalSpawn := storage.WorldPosition{Town: 38, Area: 1, X: 400, Y: 300}

	if err := ws.enter(ws.role, normalSpawn); err != nil {
		t.Fatalf("enter on chType=70: %v", err)
	}
	if ws.state.Position.Town != 90 || ws.state.Position.Area != 1 {
		t.Fatalf("expected Town 90 Area 1 on chType=70, got %+v", ws.state.Position)
	}
	if aiPkts, err := ws.townAIUserInfoPackets(); err != nil || len(aiPkts) != 0 {
		t.Fatalf("expected 0 town AI packets in Town 90, got %d err=%v", len(aiPkts), err)
	}
	dbPos, err := st.LoadWorld(context.Background(), ws.account, ws.role.ID, normalSpawn, "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69")
	if err != nil {
		t.Fatalf("LoadWorld: %v", err)
	}
	if dbPos.Position.Town != 38 {
		t.Fatalf("DB normal town clobbered with %d", dbPos.Position.Town)
	}

	if _, err := st.SaveWorld(context.Background(), ws.account, ws.role.ID, dbPos, storage.WorldPosition{Town: 90, Area: 1, X: 500, Y: 300}); err != nil {
		t.Fatalf("SaveWorld 90: %v", err)
	}
	ws.channelType = 22
	if err := ws.enter(ws.role, normalSpawn); err != nil {
		t.Fatalf("enter on chType=22 recovery: %v", err)
	}
	if ws.state.Position.Town != 38 {
		t.Fatalf("expected recovery to Town 38 on normal channel, got %+v", ws.state.Position)
	}
}

func decodeTestVarint(b []byte) (uint64, int, bool) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1, true
		}
	}
	return 0, 0, false
}

func decodeTestGoodsListResp(t *testing.T, payload []byte) (itemGoodsIDs []uint32, totalCount, curPage uint32) {
	t.Helper()
	if len(payload) < 5 || payload[0] != 1 {
		t.Fatalf("invalid CMD 1727 response header: len=%d", len(payload))
	}
	pbLen := int(binary.LittleEndian.Uint32(payload[1:5]))
	if pbLen != len(payload)-5 {
		t.Fatalf("CMD 1727 length mismatch: hdr=%d actual=%d", pbLen, len(payload)-5)
	}
	pb := payload[5:]
	for len(pb) > 0 {
		tag, n, ok := decodeTestVarint(pb)
		if !ok {
			t.Fatalf("bad tag")
		}
		pb = pb[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		switch wtype {
		case 0:
			v, vn, ok := decodeTestVarint(pb)
			if !ok {
				t.Fatalf("bad varint f%d", fnum)
			}
			pb = pb[vn:]
			switch fnum {
			case 4:
				totalCount = uint32(v)
			case 5:
				curPage = uint32(v)
			}
		case 2:
			ln, lnn, ok := decodeTestVarint(pb)
			if !ok || uint64(lnn)+ln > uint64(len(pb)) {
				t.Fatalf("bad bytes f%d", fnum)
			}
			sub := pb[lnn : lnn+int(ln)]
			pb = pb[lnn+int(ln):]
			if fnum == 3 {
				var gid uint32
				for len(sub) > 0 {
					st, sn, ok := decodeTestVarint(sub)
					if !ok {
						break
					}
					sub = sub[sn:]
					sf, sw := uint32(st>>3), uint32(st&7)
					if sw == 0 {
						sv, svn, ok := decodeTestVarint(sub)
						if !ok {
							break
						}
						sub = sub[svn:]
						if sf == 1 {
							gid = uint32(sv)
						}
					} else if sw == 2 {
						sl, sln, ok := decodeTestVarint(sub)
						if !ok {
							break
						}
						sub = sub[sln+int(sl):]
					} else {
						break
					}
				}
				itemGoodsIDs = append(itemGoodsIDs, gid)
			}
		default:
			t.Fatalf("unexpected wire type %d", wtype)
		}
	}
	return itemGoodsIDs, totalCount, curPage
}

func decodeTestProcResp(t *testing.T, payload []byte) (procType, goodsID, field6, field7 uint32) {
	t.Helper()
	if len(payload) < 5 || payload[0] != 1 {
		t.Fatalf("invalid CMD 1728 response header: len=%d", len(payload))
	}
	pb := payload[5 : 5+int(binary.LittleEndian.Uint32(payload[1:5]))]
	for len(pb) > 0 {
		tag, n, ok := decodeTestVarint(pb)
		if !ok {
			t.Fatalf("bad tag")
		}
		pb = pb[n:]
		fnum, wtype := uint32(tag>>3), uint32(tag&7)
		if wtype != 0 {
			t.Fatalf("unexpected wire type %d", wtype)
		}
		v, vn, ok := decodeTestVarint(pb)
		if !ok {
			t.Fatalf("bad varint f%d", fnum)
		}
		pb = pb[vn:]
		switch fnum {
		case 2:
			procType = uint32(v)
		case 3:
			goodsID = uint32(v)
		case 6:
			field6 = uint32(v)
		case 7:
			field7 = uint32(v)
		}
	}
	return procType, goodsID, field6, field7
}

func TestDMarketFullFlowBrowseLikeWishlistRegisterBuyCancel(t *testing.T) {
	ws, _ := setupTestDMarketSession(t, 70, 50000000)

	entryPkts := ws.dmarketEntryPackets()
	if len(entryPkts) != 4 {
		t.Fatalf("expected 4 entry NOTIs, got %d", len(entryPkts))
	}
	if entryPkts[0].ID != protocol.NotiDMarketDPAvatar || entryPkts[1].ID != protocol.NotiDMarketWeeklyRankTop {
		t.Fatalf("unexpected entry packet IDs: %+v", entryPkts)
	}

	// Page=0 treated as 1-based Page=1, max 6 items per page, TotalCount = total items (>6).
	var filter0 []byte
	filter0 = encodeTestUint32(filter0, 2, 1)
	pkts0, err := ws.handleDMarketGoodsList(wrapTestDMarketProto(encodeTestBytes(nil, 2, filter0)))
	if err != nil || len(pkts0) != 1 || pkts0[0].Kind != 1 || pkts0[0].ID != protocol.CmdDMarketGoodsList {
		t.Fatalf("handleDMarketGoodsList(page=0) failed: pkts=%+v err=%v", pkts0, err)
	}
	ids0, total0, cur0 := decodeTestGoodsListResp(t, pkts0[0].Payload)
	if len(ids0) != 6 || total0 <= 6 || cur0 != 1 {
		t.Fatalf("page=0 expected 6 items, total>6, cur=1; got len=%d total=%d cur=%d", len(ids0), total0, cur0)
	}

	var filter1 []byte
	filter1 = encodeTestUint32(filter1, 2, 1)
	filter1 = encodeTestUint32(filter1, 35, 1)
	pkts1, err := ws.handleDMarketGoodsList(wrapTestDMarketProto(encodeTestBytes(nil, 2, filter1)))
	if err != nil || len(pkts1) != 1 {
		t.Fatalf("handleDMarketGoodsList(page=1) failed: %v", err)
	}
	ids1, total1, cur1 := decodeTestGoodsListResp(t, pkts1[0].Payload)
	if len(ids1) != 6 || total1 != total0 || cur1 != 1 {
		t.Fatalf("page=1 mismatch: len=%d total=%d cur=%d", len(ids1), total1, cur1)
	}
	for i := range ids0 {
		if ids0[i] != ids1[i] {
			t.Fatalf("page=0 and page=1 differ at %d: %d vs %d", i, ids0[i], ids1[i])
		}
	}

	var filter2 []byte
	filter2 = encodeTestUint32(filter2, 2, 1)
	filter2 = encodeTestUint32(filter2, 35, 2)
	pkts2, err := ws.handleDMarketGoodsList(wrapTestDMarketProto(encodeTestBytes(nil, 2, filter2)))
	if err != nil || len(pkts2) != 1 {
		t.Fatalf("handleDMarketGoodsList(page=2) failed: %v", err)
	}
	ids2, total2, cur2 := decodeTestGoodsListResp(t, pkts2[0].Payload)
	if len(ids2) != 6 || total2 != total0 || cur2 != 2 || ids2[0] == ids1[0] {
		t.Fatalf("page=2 invalid: ids2=%v total=%d cur=%d", ids2, total2, cur2)
	}

	s := globalDMarket()
	s.mu.Lock()
	var aiTargetID uint32
	var aiTargetPrice uint32
	var aiTargetPieces int
	for _, l := range s.listings {
		if l.AISeeded && l.MarketType == protocol.DMarketMarketAvatar && l.Data.Price > 0 && len(l.Data.Items) > 0 {
			aiTargetID = l.Data.GoodsID
			aiTargetPrice = l.Data.Price
			aiTargetPieces = len(l.Data.Items)
			break
		}
	}
	s.mu.Unlock()
	if aiTargetID == 0 {
		t.Fatalf("expected seeded AI listing in dmarketStore")
	}

	// GoodsIDs filter (field 3 submessage field 1) returns only the requested outfit.
	idFilter := encodeTestUint32(nil, 2, 1)
	idFilter = encodeTestBytes(idFilter, 3, encodeTestUint32(nil, 1, aiTargetID))
	idPkts, err := ws.handleDMarketGoodsList(wrapTestDMarketProto(encodeTestBytes(nil, 2, idFilter)))
	if err != nil || len(idPkts) != 1 {
		t.Fatalf("GoodsIDs query failed: %v", err)
	}
	gotIDs, gotTotal, gotCur := decodeTestGoodsListResp(t, idPkts[0].Payload)
	if len(gotIDs) != 1 || gotIDs[0] != aiTargetID || gotTotal != 1 || gotCur != 1 {
		t.Fatalf("GoodsIDs filter mismatch: ids=%v total=%d cur=%d want=%d", gotIDs, gotTotal, gotCur, aiTargetID)
	}

	var likePB []byte
	likePB = encodeTestUint32(likePB, 2, aiTargetID)
	likePB = encodeTestUint32(likePB, 3, protocol.DMarketLikeActionAdd)
	likePkts, err := ws.handleDMarketGiveLike(wrapTestDMarketProto(likePB))
	if err != nil || len(likePkts) != 2 || likePkts[0].Payload[0] != 1 {
		t.Fatalf("handleDMarketGiveLike failed: %+v err=%v", likePkts, err)
	}

	var wishSub []byte
	wishSub = encodeTestUint32(wishSub, 2, protocol.DMarketMarketWishlist)
	wishSub = encodeTestUint32(wishSub, 3, protocol.DMarketProcRegister)
	wishSub = encodeTestUint32(wishSub, 4, aiTargetID)
	wishPkts, err := ws.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, wishSub)))
	if err != nil || len(wishPkts) != 2 || wishPkts[1].ID != protocol.NotiDMarketInterestList {
		t.Fatalf("wishlist add failed: %+v err=%v", wishPkts, err)
	}

	var regSub []byte
	regSub = encodeTestUint32(regSub, 2, protocol.DMarketMarketAvatar)
	regSub = encodeTestUint32(regSub, 3, protocol.DMarketProcRegister)
	regSub = encodeTestUint32(regSub, 5, 2220000)
	regPkts, err := ws.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, regSub)))
	if err != nil || len(regPkts) < 2 || regPkts[0].Payload[0] != 1 {
		t.Fatalf("register failed: %+v err=%v", regPkts, err)
	}
	_, regGoodsID, _, _ := decodeTestProcResp(t, regPkts[0].Payload)
	if regGoodsID == 0 {
		t.Fatalf("expected non-zero registered GoodsID")
	}

	// Extend / re-register (ProcType = 4) must update ExpireTime & LastUpdateTime.
	var extSub []byte
	extSub = encodeTestUint32(extSub, 2, protocol.DMarketMarketAvatar)
	extSub = encodeTestUint32(extSub, 3, protocol.DMarketProcExtend)
	extSub = encodeTestUint32(extSub, 4, regGoodsID)
	extPkts, err := ws.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, extSub)))
	if err != nil || len(extPkts) != 1 || extPkts[0].Payload[0] != 1 {
		t.Fatalf("extend failed: %+v err=%v", extPkts, err)
	}
	extProc, extID, extExpire, extUpdated := decodeTestProcResp(t, extPkts[0].Payload)
	if extProc != protocol.DMarketProcExtend || extID != regGoodsID || extExpire == 0 || extUpdated == 0 {
		t.Fatalf("unexpected extend resp: proc=%d id=%d exp=%d upd=%d", extProc, extID, extExpire, extUpdated)
	}

	cntPkts, err := ws.handleDMarketCheckRegCnt(nil)
	if err != nil || len(cntPkts) != 1 || cntPkts[0].Payload[0] != 1 {
		t.Fatalf("check reg cnt failed: %+v err=%v", cntPkts, err)
	}

	var findPB []byte
	findPB = encodeTestUint32(findPB, 2, 7)
	findPB = encodeTestUint32(findPB, 3, aiTargetID)
	findPkts, err := ws.handleDMarketFindData(wrapTestDMarketProto(findPB))
	if err != nil || len(findPkts) != 1 || findPkts[0].Payload[0] != 1 {
		t.Fatalf("find data failed: %+v err=%v", findPkts, err)
	}

	var buySub []byte
	buySub = encodeTestUint32(buySub, 2, protocol.DMarketMarketAvatar)
	buySub = encodeTestUint32(buySub, 3, protocol.DMarketProcBuy)
	buySub = encodeTestUint32(buySub, 4, aiTargetID)
	buyPkts, err := ws.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, buySub)))
	if err != nil || len(buyPkts) < 3 || buyPkts[0].Payload[0] != 1 {
		t.Fatalf("buy failed: pkts=%d err=%v", len(buyPkts), err)
	}
	buyProc, buyID, _, _ := decodeTestProcResp(t, buyPkts[0].Payload)
	if buyProc != 1 || buyID != aiTargetID {
		t.Fatalf("unexpected buy resp: proc=%d id=%d want proc=1 id=%d", buyProc, buyID, aiTargetID)
	}
	afterBag, err := inventory.ReadBag(ws.role.State)
	if err != nil {
		t.Fatalf("ReadBag after buy: %v", err)
	}
	if afterBag.Gold != 50000000-aiTargetPrice {
		t.Fatalf("gold mismatch: got %d want %d", afterBag.Gold, 50000000-aiTargetPrice)
	}
	if len(afterBag.Avatars) != aiTargetPieces {
		t.Fatalf("expected %d delivered avatars, got %d", aiTargetPieces, len(afterBag.Avatars))
	}
}

func decodeTestFindDataResp(t *testing.T, payload []byte) map[uint32]uint32 {
	t.Helper()
	if len(payload) < 5 || payload[0] != 1 {
		t.Fatalf("invalid CMD 1731 resp header: len=%d", len(payload))
	}
	pb := payload[5 : 5+int(binary.LittleEndian.Uint32(payload[1:5]))]
	out := map[uint32]uint32{}
	for len(pb) > 0 {
		tag, n, ok := decodeTestVarint(pb)
		if !ok {
			t.Fatalf("bad tag")
		}
		pb = pb[n:]
		fn, wt := uint32(tag>>3), uint32(tag&7)
		if wt == 0 {
			_, vn, ok := decodeTestVarint(pb)
			if !ok {
				t.Fatalf("bad varint")
			}
			pb = pb[vn:]
		} else if wt == 2 {
			ln, lnn, ok := decodeTestVarint(pb)
			if !ok {
				t.Fatalf("bad len")
			}
			sub := pb[lnn : lnn+int(ln)]
			pb = pb[lnn+int(ln):]
			if fn == 3 {
				var k, v uint32
				for len(sub) > 0 {
					st, sn, ok := decodeTestVarint(sub)
					if !ok {
						break
					}
					sub = sub[sn:]
					sf, sw := uint32(st>>3), uint32(st&7)
					if sw == 0 {
						sv, svn, ok := decodeTestVarint(sub)
						if !ok {
							break
						}
						sub = sub[svn:]
						if sf == 1 {
							k = uint32(sv)
						} else if sf == 2 {
							v = uint32(sv)
						}
					}
				}
				out[k] = v
			}
		}
	}
	return out
}

func TestDMarketSearchFiltersShowWindowAndAIMarket(t *testing.T) {
	ws, st := setupTestDMarketSession(t, 70, 500000000)

	// 1) Exact TitleIDs search for "鬼剑士(男)幻想" (10010051..10010054) MUST return > 0 listings!
	var f []byte
	f = encodeTestUint32(f, 2, 1)
	for _, tid := range []uint32{10010051, 10010052, 10010053, 10010054} {
		f = encodeTestUint32(f, 10, tid)
	}
	f = encodeTestUint32(f, 14, 4) // Price ASC
	f = encodeTestUint32(f, 26, 1)
	f = encodeTestUint32(f, 27, 2)
	f = encodeTestUint32(f, 28, 9)
	f = encodeTestUint32(f, 29, 1)
	f = encodeTestUint32(f, 30, 0)
	f = encodeTestUint32(f, 31, 800000000)
	f = encodeTestUint32(f, 35, 1)
	pkts, err := ws.handleDMarketGoodsList(wrapTestDMarketProto(encodeTestBytes(nil, 2, f)))
	if err != nil || len(pkts) != 1 {
		t.Fatalf("TitleIDs search failed: %v", err)
	}
	ids, total, _ := decodeTestGoodsListResp(t, pkts[0].Payload)
	if len(ids) == 0 || total == 0 {
		t.Fatalf("expected matches for 鬼剑士(男)幻想 (10010051..10010054), got len=%d total=%d", len(ids), total)
	}

	// 2) Job=0 filter (HasJob=true) must return ONLY Job=0 listings.
	var jf []byte
	jf = encodeTestUint32(jf, 2, 1)
	jf = encodeTestUint32(jf, 4, 0) // Male Slayer
	jf = encodeTestUint32(jf, 6, 2) // Official Set
	jf = encodeTestUint32(jf, 7, 2) // Rare
	jf = encodeTestUint32(jf, 35, 1)
	jpkts, err := ws.handleDMarketGoodsList(wrapTestDMarketProto(encodeTestBytes(nil, 2, jf)))
	if err != nil {
		t.Fatalf("Job=0 Rare Set filter failed: %v", err)
	}
	jids, jtotal, _ := decodeTestGoodsListResp(t, jpkts[0].Payload)
	if len(jids) == 0 || jtotal == 0 {
		t.Fatalf("expected Rare Set listings for Job=0, got %d", jtotal)
	}
	s := globalDMarket()
	s.mu.Lock()
	for _, gid := range jids {
		rec := s.byID[gid]
		if rec == nil || rec.Prof != 0 || rec.OutfitKind != 2 || rec.Rarity != 2 {
			t.Fatalf("Job=0 Rare Set filter leaked wrong listing: %+v", rec)
		}
	}
	s.mu.Unlock()

	// 3) 市价 (ListType == 3) returns seeded completed trade history.
	var mf []byte
	mf = encodeTestUint32(mf, 2, 3)
	mf = encodeTestUint32(mf, 14, 10)
	mf = encodeTestUint32(mf, 35, 1)
	mpkts, err := ws.handleDMarketGoodsList(wrapTestDMarketProto(encodeTestBytes(nil, 2, mf)))
	if err != nil {
		t.Fatalf("Market Price listType=3 failed: %v", err)
	}
	mids, mtotal, _ := decodeTestGoodsListResp(t, mpkts[0].Payload)
	if len(mids) == 0 || mtotal == 0 {
		t.Fatalf("expected non-empty Market Price history, got len=%d total=%d", len(mids), mtotal)
	}

	// 4) CMD 1731 ShowWindow (listType=4) returns non-zero listing counts for prof 0 sets.
	var findPB []byte
	findPB = encodeTestUint32(findPB, 2, 4)
	for _, sid := range []uint32{0, 1, 2, 10005, 20000, 20001} {
		findPB = encodeTestUint32(findPB, 3, sid)
	}
	fpkts, err := ws.handleDMarketFindData(wrapTestDMarketProto(findPB))
	if err != nil {
		t.Fatalf("CMD 1731 listType=4 failed: %v", err)
	}
	counts := decodeTestFindDataResp(t, fpkts[0].Payload)
	for _, sid := range []uint32{0, 1, 2, 10005, 20000, 20001} {
		if counts[sid] == 0 {
			t.Fatalf("expected non-zero listing count for ShowWindow %d, got map=%v", sid, counts)
		}
	}

	// 5) Real client Register (f1=bagSlot, f2=partSlot, f3=avatarItemID) with Space 1 escrow -> Cancel restores with emblem.
	bag, _ := inventory.ReadBag(ws.role.State)
	var addedSlots []uint16
	bag, addedSlots, err = bag.AddAvatars([]uint32{501550504, 501560504})
	if err != nil || len(addedSlots) != 2 {
		t.Fatalf("AddAvatars: %v", err)
	}
	// Put a real emblem on the first avatar.
	sock := inventory.DefaultAvatarEmblemSockets(501550504)
	sock[0].Emblem = 2500018
	for i := range bag.Avatars {
		if bag.Avatars[i].Slot == addedSlots[0] {
			cp := sock
			bag.Avatars[i].EmblemSockets = &cp
		}
	}
	ws.role.State, err = inventory.SaveBag(ws.role.State, bag)
	if err != nil {
		t.Fatalf("SaveBag: %v", err)
	}
	// Update character row directly via CommitCharacterEventWithMaterialDeltas so DB matches ws.role.State.
	saved, _, _, err := st.CommitCharacterEventWithMaterialDeltas(context.Background(), ws.account, ws.role.ID, ws.role.ConfigVersion, "seed-dmarket-test-av", "test", func(cur storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		return ws.role.State, json.RawMessage(`{}`), nil, nil
	})
	if err != nil {
		t.Fatalf("seed character state: %v", err)
	}
	ws.role = saved

	buildReg := func(price uint32) []byte {
		var e0, e1 []byte
		e0 = encodeTestUint32(e0, 1, uint32(addedSlots[0]))
		e0 = encodeTestUint32(e0, 2, 0)
		e0 = encodeTestUint32(e0, 3, 501550504)
		e1 = encodeTestUint32(e1, 1, uint32(addedSlots[1]))
		e1 = encodeTestUint32(e1, 2, 1)
		e1 = encodeTestUint32(e1, 3, 501560504)
		var box []byte
		box = encodeTestBytes(box, 1, e0)
		box = encodeTestBytes(box, 1, e1)
		var sub []byte
		sub = encodeTestUint32(sub, 2, protocol.DMarketMarketAvatar)
		sub = encodeTestUint32(sub, 3, protocol.DMarketProcRegister)
		sub = encodeTestUint32(sub, 5, price)
		sub = encodeTestUint32(sub, 7, 17)
		sub = encodeTestUint32(sub, 8, 6)
		sub = encodeTestBytes(sub, 14, box)
		return wrapTestDMarketProto(encodeTestBytes(nil, 2, sub))
	}

	regPkts, err := ws.handleDMarketGoodsProc(context.Background(), buildReg(3000000))
	if err != nil || regPkts[0].Payload[0] != 1 {
		t.Fatalf("register with escrow failed: %v", err)
	}
	_, regGID, _, _ := decodeTestProcResp(t, regPkts[0].Payload)
	midBag, _ := inventory.ReadBag(ws.role.State)
	if len(midBag.Avatars) != 0 {
		t.Fatalf("expected escrowed Space 1 avatars removed, got %d", len(midBag.Avatars))
	}

	// Cancel restores Space 1 avatars WITH emblem intact.
	var cancelSub []byte
	cancelSub = encodeTestUint32(cancelSub, 2, protocol.DMarketMarketAvatar)
	cancelSub = encodeTestUint32(cancelSub, 3, protocol.DMarketProcCancel)
	cancelSub = encodeTestUint32(cancelSub, 4, regGID)
	cPkts, err := ws.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, cancelSub)))
	if err != nil || cPkts[0].Payload[0] != 1 {
		t.Fatalf("cancel failed: %v", err)
	}
	restoredBag, _ := inventory.ReadBag(ws.role.State)
	if len(restoredBag.Avatars) != 2 {
		t.Fatalf("expected 2 restored avatars, got %d", len(restoredBag.Avatars))
	}
	foundEmb := false
	for _, av := range restoredBag.Avatars {
		if av.Template == 501550504 && av.EmblemSockets != nil && av.EmblemSockets[0].Emblem == 2500018 {
			foundEmb = true
		}
	}
	if !foundEmb {
		t.Fatalf("restored avatar lost socketed emblem 2500018")
	}

	// 6) Register again & trigger AI Worker buyout -> 95% gold delivered to mailbox!
	addedSlots = []uint16{restoredBag.Avatars[0].Slot, restoredBag.Avatars[1].Slot}
	regPkts2, err := ws.handleDMarketGoodsProc(context.Background(), buildReg(2000000))
	if err != nil || regPkts2[0].Payload[0] != 1 {
		t.Fatalf("second register failed: %v", err)
	}
	worker := newDMarketAIWorker(st, globalDMarket())
	_, sold := worker.Tick(context.Background(), time.Now().Add(10*time.Minute), true)
	if sold == 0 {
		t.Fatalf("expected AI worker to buy player listing")
	}
	mails, err := st.TownAuctionDeliveries(context.Background(), ws.account, ws.role.ID)
	if err != nil || len(mails) == 0 {
		t.Fatalf("expected proceeds mail after AI buyout, got %d err=%v", len(mails), err)
	}
	if mails[len(mails)-1].Gold != 1900000 {
		t.Fatalf("expected 1900000 gold (95%% of 2000000), got %d", mails[len(mails)-1].Gold)
	}
}
