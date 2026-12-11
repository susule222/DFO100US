package main

import (
	"context"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupNPCFavorTestSession(t *testing.T, level byte, items []inventory.BagItem, cubeTotals map[uint32]uint32) (*worldSession, *storage.Store) {
	t.Helper()
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "npcfavor.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	acct, err := store.DevelopmentAccount(ctx, "favor-test")
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   items,
	}
	stateRaw, err := json.Marshal(character.State{
		Level:      level,
		Attributes: map[string]float32{"hp_max": 1000},
	})
	if err != nil {
		t.Fatal(err)
	}
	stateWithBag, err := inventory.SaveBag(stateRaw, bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acct,
		Name:          "FavorHero",
		Profession:    0,
		Request:       []byte("req"),
		ConfigVersion: strings.Repeat("cd", 32),
		State:         stateWithBag,
	}, 10)
	if err != nil {
		t.Fatalf("create character: %v", err)
	}
	if len(cubeTotals) > 0 {
		deltas := make(map[uint32]int64, len(cubeTotals))
		for tpl, amt := range cubeTotals {
			deltas[tpl] = int64(amt)
		}
		saved, _, _, err := store.CommitCharacterEventWithMaterialDeltas(ctx, acct, role.ID, role.ConfigVersion, "seed-cubes", "test-seed", func(cur storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
			return cur.State, json.RawMessage(`{}`), deltas, nil
		})
		if err != nil {
			t.Fatalf("seed cubes: %v", err)
		}
		role = saved
	}

	return &worldSession{
		account:    acct,
		role:       role,
		level:      level,
		characters: &character.Service{Store: store},
	}, store
}

func makeNPCFavorGiftFrame(mode byte, npcID uint32, invSpace byte, slot uint16) []byte {
	b := make([]byte, 8)
	b[0] = mode
	binary.LittleEndian.PutUint32(b[1:5], npcID)
	b[5] = invSpace
	binary.LittleEndian.PutUint16(b[6:8], slot)
	return b
}

func TestNPCFavorBookmarkOrderingAndPersistence(t *testing.T) {
	w, store := setupNPCFavorTestSession(t, 40, nil, nil)
	live, _ := hex.DecodeString("0103000000000000")

	pkts, err := w.handleNPCFavorBookmark(live)
	if err != nil {
		t.Fatalf("handleNPCFavorBookmark(add): %v", err)
	}
	if len(pkts) != 2 || pkts[0].ID != protocol.NotiNPCFavorBookmarks || pkts[1].ID != protocol.CmdNPCFavorBookmark {
		t.Fatalf("unexpected bookmark packet order: %+v", pkts)
	}
	if len(pkts[1].Payload) != 1 || pkts[1].Payload[0] != 1 {
		t.Fatalf("unexpected ACK 1704 payload: %x", pkts[1].Payload)
	}

	entryPkts := npcFavorPacketsOnEntry(store, w.account, w.role.ID, time.Now())
	if len(entryPkts) != 1 || entryPkts[0].ID != protocol.NotiNPCFavorBookmarks {
		t.Fatalf("expected NOTI 1725 on entry, got %+v", entryPkts)
	}

	unstar := []byte{0, 3, 0, 0, 0, 0, 0, 0}
	pkts, err = w.handleNPCFavorBookmark(unstar)
	if err != nil {
		t.Fatalf("handleNPCFavorBookmark(remove): %v", err)
	}
	if len(pkts) != 2 || pkts[0].ID != protocol.NotiNPCFavorBookmarks || pkts[1].ID != protocol.CmdNPCFavorBookmark {
		t.Fatalf("unexpected unstar packet order: %+v", pkts)
	}
	if binary.LittleEndian.Uint32(pkts[0].Payload[0:4]) != 0 {
		t.Fatalf("expected 0 bookmarks after unstar, got %x", pkts[0].Payload)
	}
}

func TestNPCFavorBagGiftCubeGiftResetAndDye(t *testing.T) {
	items := []inventory.BagItem{
		{Slot: 18, Template: 50062064, Amount: 4},
		{Slot: 19, Template: 10332025, Amount: 1},
		{Slot: 20, Template: 50062064, Amount: 10},
	}
	cubes := map[uint32]uint32{
		inventory.ClearCubeFragmentID: 200,
	}
	w, store := setupNPCFavorTestSession(t, 40, items, cubes)
	day1 := time.Date(2026, 12, 11, 8, 59, 0, 0, time.UTC)

	// 1. Bag gift: 50062064 x4 -> x3, +1000 points.
	req1 := makeNPCFavorGiftFrame(protocol.NPCFavorActionBag, 3, protocol.NPCFavorInvSpaceBag, 18)
	pkts, err := w.handleNPCFavorActionAt(req1, []byte("gift-1"), day1)
	if err != nil {
		t.Fatalf("bag gift 1 failed: %v", err)
	}
	if len(pkts) != 2 || pkts[0].ID != 14 || pkts[1].ID != protocol.CmdNPCFavorAction {
		t.Fatalf("unexpected packet ordering: %+v", pkts)
	}
	ack := pkts[1].Payload
	if ack[0] != 1 || ack[1] != protocol.NPCFavorActionBag || binary.LittleEndian.Uint32(ack[2:6]) != 3 ||
		binary.LittleEndian.Uint16(ack[6:8]) != 1000 || binary.LittleEndian.Uint32(ack[8:12]) != 1000 || ack[12] != 1 {
		t.Fatalf("unexpected gift 1 ack: %x", ack)
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil || len(bag.Items) != 3 || bag.Items[0].Amount != 3 {
		t.Fatalf("expected slot 18 amount=3, got %+v err=%v", bag.Items, err)
	}

	// 2. Depleting bag slot 19 emits EmptySlotItem(19) in NOTI 14.
	req2 := makeNPCFavorGiftFrame(protocol.NPCFavorActionBag, 3, protocol.NPCFavorInvSpaceBag, 19)
	pkts, err = w.handleNPCFavorActionAt(req2, []byte("gift-2"), day1)
	if err != nil {
		t.Fatalf("bag gift 2 failed: %v", err)
	}
	rows14 := decodeUS224InventoryUpdateRows(t, pkts[0].Payload)
	foundEmpty19 := false
	for _, row := range rows14 {
		slot := binary.LittleEndian.Uint16(row[0:2])
		tpl := binary.LittleEndian.Uint32(row[2:6])
		if slot == 19 && tpl == 0xffffffff {
			foundEmpty19 = true
		}
	}
	if !foundEmpty19 {
		t.Fatalf("expected EmptySlotItem(19) in NOTI 14")
	}

	// 3. Cube gift #1: slot 4 -> Clear Cube (3037), 200 -> 100, +100 points.
	req3 := makeNPCFavorGiftFrame(protocol.NPCFavorActionCube, 3, protocol.NPCFavorInvSpaceCube, 4)
	pkts, err = w.handleNPCFavorActionAt(req3, []byte("gift-3"), day1)
	if err != nil {
		t.Fatalf("cube gift 1 failed: %v", err)
	}
	mats, err := store.AccountMaterials(w.account)
	if err != nil || mats[inventory.ClearCubeFragmentID] != 100 {
		t.Fatalf("expected 100 clear cubes left, got %+v err=%v", mats, err)
	}
	rows14 = decodeUS224InventoryUpdateRows(t, pkts[0].Payload)
	foundCube367 := false
	for _, row := range rows14 {
		slot := binary.LittleEndian.Uint16(row[0:2])
		tpl := binary.LittleEndian.Uint32(row[2:6])
		cnt := binary.LittleEndian.Uint32(row[6:10])
		if slot == 367 && tpl == inventory.ClearCubeFragmentID && cnt == 100 {
			foundCube367 = true
		}
	}
	if !foundCube367 {
		t.Fatalf("expected slot 367 count 100 in NOTI 14")
	}

	// 4. Cube gift #2: 100 -> 0 emits EmptySlotItem(367) in NOTI 14.
	pkts, err = w.handleNPCFavorActionAt(req3, []byte("gift-4"), day1)
	if err != nil {
		t.Fatalf("cube gift 2 failed: %v", err)
	}
	rows14 = decodeUS224InventoryUpdateRows(t, pkts[0].Payload)
	foundEmpty367 := false
	for _, row := range rows14 {
		slot := binary.LittleEndian.Uint16(row[0:2])
		tpl := binary.LittleEndian.Uint32(row[2:6])
		if slot == 367 && tpl == 0xffffffff {
			foundEmpty367 = true
		}
	}
	if !foundEmpty367 {
		t.Fatalf("expected EmptySlotItem(367) when cubes reach 0")
	}

	// 5. 5th gift reaches daily limit (5/5).
	req5 := makeNPCFavorGiftFrame(protocol.NPCFavorActionBag, 3, protocol.NPCFavorInvSpaceBag, 20)
	pkts, err = w.handleNPCFavorActionAt(req5, []byte("gift-5"), day1)
	if err != nil || pkts[1].Payload[0] != 1 || pkts[1].Payload[12] != 5 {
		t.Fatalf("expected 5th gift success daily=5, got pkts=%+v err=%v", pkts, err)
	}

	// 6. 6th gift on same reset day must fail with error 14.
	pkts, err = w.handleNPCFavorActionAt(req5, []byte("gift-6"), day1)
	if err != nil {
		t.Fatalf("gift 6 err: %v", err)
	}
	if len(pkts) != 1 || pkts[0].Payload[0] != 0 || binary.LittleEndian.Uint16(pkts[0].Payload[1:3]) != npcFavorActionErrDailyLimit {
		t.Fatalf("expected daily limit refusal code 14, got %+v", pkts)
	}

	// 7. After 09:00 UTC reset, entry sync reports 0 daily gifts and new gift succeeds with count=1.
	day2 := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	entryDay2 := npcFavorPacketsOnEntry(store, w.account, w.role.ID, day2)
	if len(entryDay2) != 1 || entryDay2[0].ID != protocol.NotiNPCFavorList || entryDay2[0].Payload[9] != 0 {
		t.Fatalf("expected NOTI 733 with daily count 0 after 09:00 UTC reset, got %+v", entryDay2)
	}
	pkts, err = w.handleNPCFavorActionAt(req5, []byte("gift-7"), day2)
	if err != nil || pkts[1].Payload[0] != 1 || pkts[1].Payload[12] != 1 {
		t.Fatalf("expected post-reset gift success daily=1, got pkts=%+v err=%v", pkts, err)
	}

	// 8. Outfit Dye Mode 1 persists and syncs via NOTI 733.
	dyeReq := make([]byte, 16)
	dyeReq[0] = protocol.NPCFavorActionColor
	binary.LittleEndian.PutUint32(dyeReq[1:5], 3)
	dyeReq[5] = 2
	dyeReq[6], dyeReq[7] = 0, 2
	dyeReq[8], dyeReq[9] = 2, 5
	dyePkts, err := w.handleNPCFavorActionAt(dyeReq, []byte("dye-1"), day2)
	if err != nil || len(dyePkts) != 1 || dyePkts[0].ID != protocol.CmdNPCFavorAction || dyePkts[0].Payload[0] != 1 || dyePkts[0].Payload[1] != 1 {
		t.Fatalf("unexpected dye response: %+v err=%v", dyePkts, err)
	}
	entryAfterDye := npcFavorPacketsOnEntry(store, w.account, w.role.ID, day2)
	if len(entryAfterDye) != 1 || entryAfterDye[0].ID != protocol.NotiNPCFavorList {
		t.Fatalf("expected NOTI 733 on entry after dye, got %+v", entryAfterDye)
	}
	gotList := entryAfterDye[0].Payload
	if gotList[10] != 2 || gotList[11] != 0 || gotList[12] != 2 || gotList[13] != 2 || gotList[14] != 5 {
		t.Fatalf("expected dyed colors persisted in NOTI 733, got %x", gotList)
	}
	_ = fmt.Sprintf("verified total=%d", binary.LittleEndian.Uint32(pkts[1].Payload[8:12]))
}

func TestNPCFavorMinLevelEnforcement(t *testing.T) {
	w, _ := setupNPCFavorTestSession(t, 19, []inventory.BagItem{{Slot: 18, Template: 50062064, Amount: 1}}, nil)
	req := makeNPCFavorGiftFrame(protocol.NPCFavorActionBag, 3, protocol.NPCFavorInvSpaceBag, 18)
	pkts, err := w.handleNPCFavorActionAt(req, []byte("low-level"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(pkts) != 1 || pkts[0].Payload[0] != 0 || binary.LittleEndian.Uint16(pkts[0].Payload[1:3]) != npcFavorActionErrInvalidLevel {
		t.Fatalf("expected level refusal code %d, got %+v", npcFavorActionErrInvalidLevel, pkts)
	}
}
