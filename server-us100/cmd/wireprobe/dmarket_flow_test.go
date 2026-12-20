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

func TestDMarketFullFlowBrowseLikeWishlistRegisterBuyCancel(t *testing.T) {
	ws, _ := setupTestDMarketSession(t, 70, 50000000)

	entryPkts := ws.dmarketEntryPackets()
	if len(entryPkts) != 4 {
		t.Fatalf("expected 4 entry NOTIs, got %d", len(entryPkts))
	}
	if entryPkts[0].ID != protocol.NotiDMarketDPAvatar || entryPkts[1].ID != protocol.NotiDMarketWeeklyRankTop {
		t.Fatalf("unexpected entry packet IDs: %+v", entryPkts)
	}

	var filter []byte
	filter = encodeTestUint32(filter, 2, 1)
	var listOuter []byte
	listOuter = encodeTestBytes(listOuter, 2, filter)
	pkts, err := ws.handleDMarketGoodsList(wrapTestDMarketProto(listOuter))
	if err != nil || len(pkts) != 1 || pkts[0].Kind != 1 || pkts[0].ID != protocol.CmdDMarketGoodsList {
		t.Fatalf("handleDMarketGoodsList failed: pkts=%+v err=%v", pkts, err)
	}
	if pkts[0].Payload[0] != 1 {
		t.Fatalf("expected status byte 1 in CMD 1727 reply")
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
