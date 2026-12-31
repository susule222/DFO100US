package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func TestDMarketPersistenceSelfBuyLimitRaceAndExpiry(t *testing.T) {
	wsSeller, st := setupTestDMarketSession(t, 70, 50000000)
	wsBuyer, _ := setupTestDMarketSession(t, 70, 50000000)
	wsBuyer.characters.Store = st
	wsBuyer.service.Store = st
	wsBuyer.account = wsSeller.account
	// Create a second distinct character in the same store for buyer.
	buyerChar, err := st.CreateCharacter(context.Background(), storage.Character{
		AccountID:     wsSeller.account,
		Name:          "DMarketBuyer",
		Profession:    0,
		ConfigVersion: wsSeller.role.ConfigVersion,
		State:         wsSeller.role.State,
	}, 10)
	if err != nil {
		t.Fatalf("CreateCharacter buyer: %v", err)
	}
	buyerChar.WireID = 202
	wsBuyer.role = buyerChar

	// Isolate a fresh dmarketStore backed by st.
	dm := newDMarketStore(time.Now())
	dm.BindStore(st)

	// Seed 2 real Space 1 avatars on seller.
	bag, _ := inventory.ReadBag(wsSeller.role.State)
	var slots []uint16
	bag, slots, err = bag.AddAvatars([]uint32{501550504, 501560504})
	if err != nil || len(slots) != 2 {
		t.Fatalf("AddAvatars: %v", err)
	}
	wsSeller.role.State, _ = inventory.SaveBag(wsSeller.role.State, bag)
	savedSeller, _, _, err := st.CommitCharacterEventWithMaterialDeltas(context.Background(), wsSeller.account, wsSeller.role.ID, wsSeller.role.ConfigVersion, "seed-persist-av", "test", func(cur storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		return wsSeller.role.State, json.RawMessage(`{}`), nil, nil
	})
	if err != nil {
		t.Fatalf("commit seller avatars: %v", err)
	}
	savedSeller.WireID = wsSeller.role.WireID
	wsSeller.role = savedSeller

	// Swap globalDMarketInstance briefly for handler calls.
	prevGlobal := globalDMarketInstance
	globalDMarketInstance = dm
	t.Cleanup(func() { globalDMarketInstance = prevGlobal })

	// 1. Registering with non-existent Space 1 slot MUST fail closed (no free duplication).
	var badE []byte
	badE = encodeTestUint32(badE, 1, 999)
	badE = encodeTestUint32(badE, 2, 0)
	badE = encodeTestUint32(badE, 3, 501550504)
	var badBox []byte
	badBox = encodeTestBytes(badBox, 1, badE)
	var badSub []byte
	badSub = encodeTestUint32(badSub, 2, protocol.DMarketMarketAvatar)
	badSub = encodeTestUint32(badSub, 3, protocol.DMarketProcRegister)
	badSub = encodeTestUint32(badSub, 5, 1000000)
	badSub = encodeTestBytes(badSub, 14, badBox)
	badRes, _ := wsSeller.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, badSub)))
	if len(badRes) == 0 || badRes[0].Payload[0] != 0 {
		t.Fatalf("expected escrow mismatch registration to be rejected, got %+v", badRes)
	}

	// 2. Register real Space 1 avatars -> persisted in DB.
	var e0, e1 []byte
	e0 = encodeTestUint32(e0, 1, uint32(slots[0]))
	e0 = encodeTestUint32(e0, 2, 0)
	e0 = encodeTestUint32(e0, 3, 501550504)
	e1 = encodeTestUint32(e1, 1, uint32(slots[1]))
	e1 = encodeTestUint32(e1, 2, 1)
	e1 = encodeTestUint32(e1, 3, 501560504)
	var box []byte
	box = encodeTestBytes(box, 1, e0)
	box = encodeTestBytes(box, 1, e1)
	var regSub []byte
	regSub = encodeTestUint32(regSub, 2, protocol.DMarketMarketAvatar)
	regSub = encodeTestUint32(regSub, 3, protocol.DMarketProcRegister)
	regSub = encodeTestUint32(regSub, 5, 2500000)
	regSub = encodeTestBytes(regSub, 14, box)
	regOut, err := wsSeller.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, regSub)))
	if err != nil || regOut[0].Payload[0] != 1 {
		t.Fatalf("real escrow register failed: %v %+v", err, regOut)
	}
	_, gid, _, _ := decodeTestProcResp(t, regOut[0].Payload)

	// Wishlist & Like persisted too.
	var wishSub []byte
	wishSub = encodeTestUint32(wishSub, 2, protocol.DMarketMarketWishlist)
	wishSub = encodeTestUint32(wishSub, 3, protocol.DMarketProcRegister)
	wishSub = encodeTestUint32(wishSub, 4, gid)
	_, _ = wsBuyer.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, wishSub)))
	var likePB []byte
	likePB = encodeTestUint32(likePB, 2, gid)
	likePB = encodeTestUint32(likePB, 3, protocol.DMarketLikeActionAdd)
	_, _ = wsBuyer.handleDMarketGiveLike(wrapTestDMarketProto(likePB))

	// 3. Simulate server restart with brand new dmarketStore -> listing, escrowed avatars, wishlist & likes survive!
	restarted := newDMarketStore(time.Now())
	restarted.BindStore(st)
	globalDMarketInstance = restarted
	restarted.mu.Lock()
	rec, ok := restarted.byID[gid]
	if !ok || rec.AISeeded || len(rec.Escrowed) != 2 || rec.Data.LikeCount != 1 {
		restarted.mu.Unlock()
		t.Fatalf("restart lost player listing: ok=%v rec=%+v", ok, rec)
	}
	if !restarted.wishlist[wsBuyer.role.ID][gid] {
		restarted.mu.Unlock()
		t.Fatalf("restart lost buyer wishlist entry")
	}
	restarted.mu.Unlock()

	// 4. Self-buy MUST be rejected.
	var buySub []byte
	buySub = encodeTestUint32(buySub, 2, protocol.DMarketMarketAvatar)
	buySub = encodeTestUint32(buySub, 3, protocol.DMarketProcBuy)
	buySub = encodeTestUint32(buySub, 4, gid)
	selfBuy, _ := wsSeller.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, buySub)))
	if len(selfBuy) == 0 || selfBuy[0].Payload[0] != 0 {
		t.Fatalf("expected self-buy refused, got %+v", selfBuy)
	}

	// 5. Concurrent double-buy -> exactly 1 succeeds!
	wsBuyer2 := *wsBuyer
	var wg sync.WaitGroup
	var wins int
	var wmu sync.Mutex
	wg.Add(2)
	for _, b := range []*worldSession{wsBuyer, &wsBuyer2} {
		go func(sess *worldSession) {
			defer wg.Done()
			res, err := sess.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, buySub)))
			if err == nil && len(res) > 0 && res[0].Payload[0] == 1 {
				wmu.Lock()
				wins++
				wmu.Unlock()
			}
		}(b)
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("concurrent double-buy: expected exactly 1 success, got %d", wins)
	}

	// 6. Registration cap (10 listings max per player).
	for i := 0; i < dmarketMaxRegPerUser; i++ {
		var hallSub []byte
		hallSub = encodeTestUint32(hallSub, 2, protocol.DMarketMarketHall)
		hallSub = encodeTestUint32(hallSub, 3, protocol.DMarketProcRegister)
		out, _ := wsSeller.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, hallSub)))
		if len(out) == 0 || out[0].Payload[0] != 1 {
			t.Fatalf("hall register #%d failed unexpectedly", i)
		}
	}
	var extraSub []byte
	extraSub = encodeTestUint32(extraSub, 2, protocol.DMarketMarketHall)
	extraSub = encodeTestUint32(extraSub, 3, protocol.DMarketProcRegister)
	overOut, _ := wsSeller.handleDMarketGoodsProc(context.Background(), wrapTestDMarketProto(encodeTestBytes(nil, 2, extraSub)))
	if len(overOut) == 0 || overOut[0].Payload[0] != 0 {
		t.Fatalf("expected registration #11 to be rejected by cap, got %+v", overOut)
	}

	// 7. Expired player listing returns escrowed avatar via system mail.
	expID := uint32(990001)
	restarted.mu.Lock()
	restarted.listings = append(restarted.listings, &dmarketListing{
		MarketType:      protocol.DMarketMarketAvatar,
		AISeeded:        false,
		SellerAccountID: wsSeller.account,
		Escrowed:        []inventory.BagEquipment{{Slot: 1, Template: 501550504}},
		Data: protocol.DMarketReturnData{
			GoodsID:        expID,
			SellerCharacID: uint32(wsSeller.role.ID),
			State:          1,
			Price:          999999999,
			ExpireTime:     uint32(time.Now().Unix()) - 10,
			Items:          []protocol.DMarketAvatarItem{{ItemID: 501550504, SlotOrCloneID: 0}},
		},
	})
	restarted.byID[expID] = restarted.listings[len(restarted.listings)-1]
	restarted.mu.Unlock()

	worker := newDMarketAIWorker(st, restarted)
	worker.Tick(context.Background(), time.Now(), false)
	mails, err := st.ListPlayerMails(context.Background(), wsSeller.account, wsSeller.role.ID, time.Now())
	if err != nil || len(mails) == 0 {
		t.Fatalf("expected expired avatar return mail, got %d err=%v", len(mails), err)
	}
	var returnedMailID uint64
	for _, m := range mails {
		if m.Item != nil && m.Item.Template == 501550504 && m.Item.ItemKind == "avatar" {
			returnedMailID = m.ID
			break
		}
	}
	if returnedMailID == 0 {
		t.Fatalf("expired listing mail missing avatar attachment 501550504: %+v", mails)
	}
	// Collecting the expired avatar return mail MUST place it in Space 1 Avatars (not Space 0 Equipment) and emit Space 1 NOTI 14.
	recvReq := make([]byte, 16)
	binary.LittleEndian.PutUint32(recvReq[0:4], 1)
	binary.LittleEndian.PutUint64(recvReq[4:12], returnedMailID)
	recvPkts, err := wsSeller.handleLiveMailbox(context.Background(), protocol.CmdMailboxReceive, recvReq, time.Now())
	if err != nil {
		t.Fatalf("collect expired avatar mail failed: %v", err)
	}
	sawSpace1 := false
	for _, p := range recvPkts {
		if p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == 1 {
			sawSpace1 = true
		}
	}
	if !sawSpace1 {
		t.Fatalf("expected Space 1 NOTI 14 after collecting expired avatar mail, got %+v", recvPkts)
	}
	sellerBagAfter, _ := inventory.ReadBag(wsSeller.role.State)
	inSpace1 := false
	for _, av := range sellerBagAfter.Avatars {
		if av.Template == 501550504 {
			inSpace1 = true
		}
	}
	for _, eq := range sellerBagAfter.Equipment {
		if eq.Template == 501550504 {
			t.Fatalf("expired avatar 501550504 leaked into Space 0 Equipment slot %d", eq.Slot)
		}
	}
	if !inSpace1 {
		t.Fatalf("expected expired avatar 501550504 restored to Space 1 Avatars, got %+v", sellerBagAfter.Avatars)
	}
}

func TestArenaRoomHubHiddenAPCMatchingNewAcksAndRaidLobby(t *testing.T) {
	t.Setenv("DFO_ARENA_SWINDLER_ENABLED", "1")
	ws1, st := setupFullArenaEnv(t, 8, 100, 100000)
	ws2, _ := setupFullArenaEnv(t, 13, 100, 100000)
	ws2.characters.Store = st
	ws2.service.Store = st
	ws2.role.WireID = 22
	ws2.role.ID = 220

	// 1. Ranked 1v1 CMD 512 acknowledges queue (ACK 512 + NOTI 492(1)) without unsolicited NOTI 41.
	matchOut, err := ws1.handleRequestIntegratedMatching([]byte{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	if err != nil || len(matchOut) < 2 {
		t.Fatalf("handleRequestIntegratedMatching failed: %v %+v", err, matchOut)
	}
	var sawNoti492Start, sawUnsolicited41 bool
	for _, pkt := range matchOut {
		if pkt.Kind == 0 && pkt.ID == protocol.NotiIntegrateMatchingState && len(pkt.Payload) == 1 && pkt.Payload[0] == 1 {
			sawNoti492Start = true
		}
		if pkt.Kind == 0 && pkt.ID == protocol.NotiPvPRoomInfo {
			sawUnsolicited41 = true
		}
	}
	if !sawNoti492Start || sawUnsolicited41 || !ws1.arenaState().Queued {
		t.Fatalf("CMD 512 expected queued=true, NOTI 492(1), no NOTI 41: queued=%v noti492=%v noti41=%v", ws1.arenaState().Queued, sawNoti492Start, sawUnsolicited41)
	}
	cancelOut, err := ws1.handleCancelIntegratedMatching(nil)
	if err != nil || len(cancelOut) != 2 || cancelOut[0].ID != protocol.CmdCancelIntegratedMatching || cancelOut[1].ID != protocol.NotiIntegrateMatchingState || cancelOut[1].Payload[0] != 0 || ws1.arenaState().Queued {
		t.Fatalf("CMD 513 expected ACK 513 + NOTI 492(0) and queued=false, got %+v queued=%v err=%v", cancelOut, ws1.arenaState().Queued, err)
	}

	// 1b. Client-initiated CMD 50 (RoomType=2, MapIndex=0) with Swindler installed creates HiddenAPC (mode 9) with a randomized valid MapIndex (< MaxPvPMapIndex).
	if _, err := ws1.handleMakePvPRoom([]byte{1, 0, 0, 0, 2, 0}); err != nil {
		t.Fatalf("CMD 50 HiddenAPC failed: %v", err)
	}
	if ws1.arenaState().Room == nil || ws1.arenaState().Room.GameMode != protocol.PvPModeHiddenAPC || ws1.arenaState().Room.MapIndex >= protocol.MaxPvPMapIndex {
		t.Fatalf("expected CMD 50 RoomType=2 to use PvPModeHiddenAPC(9) map<%d, got %+v", protocol.MaxPvPMapIndex, ws1.arenaState().Room)
	}

	// 2. Client-initiated CMD 50 (RoomType=3, MapIndex=0) uses PvPModeArcadeAI (mode 10) with a randomized valid MapIndex (< MaxPvPMapIndex).
	if _, err := ws1.handleMakePvPRoom([]byte{1, 0, 0, 0, 3, 1}); err != nil {
		t.Fatalf("CMD 50 Arcade failed: %v", err)
	}
	if ws1.arenaState().Room == nil || ws1.arenaState().Room.GameMode != protocol.PvPModeArcadeAI || ws1.arenaState().Room.MapIndex >= protocol.MaxPvPMapIndex {
		t.Fatalf("expected CMD 50 RoomType=3 to use PvPModeArcadeAI(10) map<%d, got %+v", protocol.MaxPvPMapIndex, ws1.arenaState().Room)
	}

	// 3. Cross-session Free PvP room create + join + exit cleanup.
	ws1.channelType = 13
	freeReq := []byte{1, 0x50, 0xc3, 0, 0} // default name, Free PvP
	if _, err := ws1.handleMakePvPRoom(freeReq); err != nil {
		t.Fatalf("ws1 create free room: %v", err)
	}
	rid := ws1.arenaState().Room.RoomID
	var joinBuf [2]byte
	binary.LittleEndian.PutUint16(joinBuf[:], rid)
	enterOut, err := ws2.handlePvPSimpleAck(protocol.CmdEnterPvPRoom, joinBuf[:])
	if err != nil || len(enterOut) < 2 {
		t.Fatalf("ws2 join free room failed: %v %+v", err, enterOut)
	}
	if ws2.arenaState().Room == nil || ws2.arenaState().Room.RoomID != rid {
		t.Fatalf("ws2 expected to join room %d, got %+v", rid, ws2.arenaState().Room)
	}
	// Exit clears queued + room and emits ACK 514 + NOTI 43 + return-to-town batch (NOTI 3/23/24/492/48).
	exitOut, _ := ws2.handlePvPSimpleAck(protocol.CmdMatchingDungeonExit, nil)
	if len(exitOut) < 2 || exitOut[0].ID != protocol.CmdMatchingDungeonExit || exitOut[0].Payload[0] != 1 {
		t.Fatalf("CMD 514 exit failed: %+v", exitOut)
	}
	var gotExitSeat43, gotExitIdle492 bool
	for _, pkt := range exitOut {
		if pkt.Kind == 0 && pkt.ID == protocol.NotiPvPSeatState && len(pkt.Payload) == 8 && pkt.Payload[2] == protocol.PvPModeFree && pkt.Payload[4] == 1 && pkt.Payload[5] == 0 {
			gotExitSeat43 = true
		}
		if pkt.Kind == 0 && pkt.ID == protocol.NotiIntegrateMatchingState && len(pkt.Payload) == 1 && pkt.Payload[0] == 0 {
			gotExitIdle492 = true
		}
	}
	if !gotExitSeat43 || !gotExitIdle492 {
		t.Fatalf("CMD 514 exit missing NOTI 43(seat1 cleared,mode=0) or NOTI 492(0): seat43=%v idle492=%v out=%+v", gotExitSeat43, gotExitIdle492, exitOut)
	}
	if ws2.arenaState().Room != nil {
		t.Fatalf("expected ws2.arena.Room cleared after CMD 514")
	}

	// 4. Verified wire-length ACKs: 196 (6B), 375 (71B extended), 390 (2B), 616 (5B), 667 (1B+reward), 1267 (2B).
	if p, _ := ws1.handlePvPSimpleAck(protocol.CmdRequestMatch, nil); len(p) != 1 || len(p[0].Payload) != 6 {
		t.Fatalf("ACK 196 expected 6B, got %+v", p)
	}
	if p, _ := ws1.handlePvPSimpleAck(protocol.CmdFairPvPScore, nil); len(p) != 1 || len(p[0].Payload) != 71 || p[0].Payload[4] != 1 {
		t.Fatalf("ACK 375 expected 71B extended, got %+v", p)
	}
	if p, _ := ws1.handlePvPSimpleAck(protocol.CmdExpandEquipSlotFlagUpdate, []byte{2}); len(p) != 1 || len(p[0].Payload) != 2 || p[0].Payload[1] != 2 {
		t.Fatalf("ACK 390 expected [1,2], got %+v", p)
	}
	if p, _ := ws1.handlePvPSimpleAck(protocol.CmdPvPDailyWinCount, nil); len(p) != 1 || len(p[0].Payload) != 5 {
		t.Fatalf("ACK 616 expected 5B, got %+v", p)
	}
	if p, _ := ws1.handlePvPSimpleAck(protocol.CmdChangePvPPrivateToNormal, nil); len(p) != 1 || len(p[0].Payload) != 2 {
		t.Fatalf("ACK 1267 expected 2B, got %+v", p)
	}
	if p, _ := ws1.handlePvPSimpleAckWithFrame(protocol.CmdPvPSeasonReward, []byte("season-1"), nil); len(p) < 1 || p[0].Payload[0] != 1 {
		t.Fatalf("ACK 667 expected ok, got %+v", p)
	}
	// Repeat season reward must not duplicate reward.
	if p, _ := ws1.handlePvPSimpleAckWithFrame(protocol.CmdPvPSeasonReward, []byte("season-2"), nil); len(p) != 1 {
		t.Fatalf("repeat ACK 667 should not re-grant reward, got %d packets", len(p))
	}

	// 5. Raid lobby create -> check (11B state=1) -> start (state=2) -> leave (state=0).
	if p, _ := ws1.handleRaidLobbyCommand(CmdRaidCreate, nil); len(p) != 1 || p[0].Payload[0] != 1 {
		t.Fatalf("raid create failed: %+v", p)
	}
	if p, _ := ws1.handleRaidLobbyCommand(CmdRaidCheckRaidUser, nil); len(p) != 1 || len(p[0].Payload) != 11 || p[0].Payload[7] != 1 {
		t.Fatalf("raid check expected 11B state=1, got %+v", p)
	}
	_, _ = ws1.handleRaidLobbyCommand(CmdRaidStart, nil)
	if p, _ := ws1.handleRaidLobbyCommand(CmdRaidCheckRaidUser, nil); len(p) != 1 || p[0].Payload[7] != 2 {
		t.Fatalf("raid check expected state=2 after start, got %+v", p)
	}
	_, _ = ws1.handleRaidLobbyCommand(CmdRaidLeave, nil)
	if p, _ := ws1.handleRaidLobbyCommand(CmdRaidCheckRaidUser, nil); len(p) != 1 || p[0].Payload[7] != 0 {
		t.Fatalf("raid check expected state=0 after leave, got %+v", p)
	}

	// 6. Special channel town mapping & request_scope coverage for new PvP/Raid/Epic opcodes.
	for _, id := range []uint16{390, 616, 650, 656, 657, 658, 659, 660, 661, 662, 780, 882, 883} {
		if !observedGameRequest(id) {
			t.Fatalf("expected observedGameRequest(%d) == true", id)
		}
	}
	for chType, wantTown := range map[uint32]uint32{70: 90, 63: 60, 72: 92, 73: 85, 80: 141, 50: 59, 67: 83, 76: 98, 82: 152, 8: 10, 13: 10} {
		gotTown, ok := specialChannelTownID(chType)
		if !ok || gotTown != wantTown {
			t.Fatalf("specialChannelTownID(%d) = (%d,%v) want (%d,true)", chType, gotTown, ok, wantTown)
		}
	}
}
