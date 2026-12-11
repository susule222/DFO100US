package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func setupTitleBookTestSession(t *testing.T) (*worldSession, *catalog.TitleBookCatalog, *storage.Store) {
	t.Helper()
	cat, err := catalog.LoadTitleBookCatalog(filepath.Join("..", "..", "configs", "us100", "titlebook.generated.json"))
	if err != nil {
		t.Fatalf("load titlebook catalog: %v", err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "titlebook.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	acct, err := store.DevelopmentAccount(ctx, "tb-test")
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	stateRaw, err := json.Marshal(character.State{
		Level:      45,
		Awakening:  0,
		Attributes: map[string]float32{"hp_max": 1000},
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acct,
		Name:          "TBHero",
		Profession:    0,
		Request:       []byte("req"),
		ConfigVersion: strings.Repeat("ab", 32),
		State:         stateRaw,
	}, 10)
	if err != nil {
		t.Fatalf("create character: %v", err)
	}
	w := &worldSession{
		account:    acct,
		role:       role,
		level:      45,
		titleBook:  cat,
		characters: &character.Service{Store: store},
	}
	return w, cat, store
}

func TestTitleBookEntryOrderingAndClearQuestEval(t *testing.T) {
	w, cat, store := setupTitleBookTestSession(t)
	// Quest 6501 is [clear quest] requiring 4303.
	tbSpaces, tbQuests, tbSkin, err := prepareTitleBookEntry(store, cat, nil, w.account, w.role, []uint32{4303}, nil)
	if err != nil {
		t.Fatalf("prepareTitleBookEntry: %v", err)
	}
	if len(tbSkin) != 0 {
		t.Fatalf("expected empty tbSkin initially, got %x", tbSkin)
	}
	if len(tbQuests) == 0 {
		t.Fatalf("expected non-empty NOTI 345 payload")
	}
	plan := entryPayloads{
		Worn:            []byte{3, 0, 0},
		TitleBookSpaces: tbSpaces,
		TitleBookQuests: tbQuests,
		Complete:        protocol.EnterGameworldComplete(),
		WornUpdate:      []byte{3, 0, 0},
	}.packets()

	noti124Idx := -1
	tbTab0Idx := -1
	tbQuestsIdx := -1
	for i, pkt := range plan {
		switch pkt.Name {
		case "titlebook_tab0_restored":
			tbTab0Idx = i
		case "titlebook_quests_restored":
			tbQuestsIdx = i
		case "enter_gameworld_complete_sent":
			noti124Idx = i
		}
	}
	if tbTab0Idx < 0 || tbQuestsIdx < 0 || noti124Idx < 0 || tbTab0Idx >= noti124Idx || tbQuestsIdx >= noti124Idx {
		t.Fatalf("NOTI 13 (idx=%d) and NOTI 345 (idx=%d) must precede NOTI 124 (idx=%d)", tbTab0Idx, tbQuestsIdx, noti124Idx)
	}
	st := loadTitleBook(store, w.account, w.role.ID)
	if !st.CompletedQuests[6501] || !st.hasItem(0, 0) || st.Items[0][0].Template != 26596 {
		t.Fatalf("expected quest 6501 & item 26596 unlocked in tab 0 slot 0, got completed=%v item=%+v", st.CompletedQuests[6501], st.Items[0][0])
	}
}

func TestTitleBookProgressUnlockTakeInsertAndSkin(t *testing.T) {
	w, cat, store := setupTitleBookTestSession(t)
	_ = cat

	// 1. CMD 409 single-shot completion (quest 6536 -> [custom quest], TargetCount=1, tab=1 slot=4 item=26652)
	req := make([]byte, 16)
	binary.LittleEndian.PutUint32(req[0:4], 6536)
	binary.LittleEndian.PutUint16(req[4:6], 1)
	pkts, err := w.handleTitleBookQuestProgress(req)
	if err != nil {
		t.Fatalf("handleTitleBookQuestProgress(6536): %v", err)
	}
	if len(pkts) != 2 || pkts[0].ID != protocol.CmdTitleBookQuestProgress || pkts[1].ID != protocol.NotiTitleBookUnlock {
		t.Fatalf("expected ACK 409 + NOTI 346, got %+v", pkts)
	}
	if gotItem := binary.LittleEndian.Uint32(pkts[1].Payload[12:16]); gotItem != 26652 {
		t.Fatalf("unlock item = %d, want 26652", gotItem)
	}

	// 2. Unlock second title (6539 -> tab=1 slot=6 item=26654) for swap verification.
	binary.LittleEndian.PutUint32(req[0:4], 6539)
	if _, err := w.handleTitleBookQuestProgress(req); err != nil {
		t.Fatalf("unlock 6539: %v", err)
	}

	// 3. CMD 405 equip 26652 (tab=1, slot=4) into worn slot 13.
	takeReq := make([]byte, 24)
	binary.LittleEndian.PutUint32(takeReq[0:4], 3)
	binary.LittleEndian.PutUint32(takeReq[4:8], uint32(protocol.WornTitleSlot))
	binary.LittleEndian.PutUint32(takeReq[8:12], 26652)
	binary.LittleEndian.PutUint32(takeReq[12:16], 1)
	binary.LittleEndian.PutUint32(takeReq[16:20], 4)
	takePkts, err := w.handleTitleBookTake(takeReq, []byte("take-1"))
	if err != nil {
		t.Fatalf("handleTitleBookTake(26652): %v", err)
	}
	if len(takePkts) == 0 || takePkts[0].ID != protocol.CmdTitleBookTake || takePkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected take pkts: %+v", takePkts)
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil || len(bag.Worn) != 1 || bag.Worn[0].Slot != protocol.WornTitleSlot || bag.Worn[0].Template != 26652 {
		t.Fatalf("expected 26652 worn at slot 13, got %+v err=%v", bag.Worn, err)
	}

	// 4. CMD 405 equip 26654 (tab=1, slot=6): swaps previous 26652 back into tab 1 slot 4!
	binary.LittleEndian.PutUint32(takeReq[8:12], 26654)
	binary.LittleEndian.PutUint32(takeReq[16:20], 6)
	swapPkts, err := w.handleTitleBookTake(takeReq, []byte("take-2-swap"))
	if err != nil {
		t.Fatalf("handleTitleBookTake swap: %v", err)
	}
	if len(swapPkts) < 2 || swapPkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected swap pkts: %+v", swapPkts)
	}
	st := loadTitleBook(store, w.account, w.role.ID)
	if !st.hasItem(1, 4) || st.Items[1][4].Template != 26652 || st.hasItem(1, 6) {
		t.Fatalf("expected 26652 returned to tab 1 slot 4 and slot 6 empty, got %+v", st.Items[1])
	}

	// 5. CMD 560 set Title Skin to owned 26652, verify persisted and restored on login.
	skinReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(skinReq[0:4], 26652)
	skinPkts, err := w.handleTitleBookSkin(skinReq)
	if err != nil || len(skinPkts) != 1 || skinPkts[0].Payload[0] != 1 {
		t.Fatalf("handleTitleBookSkin(26652): pkts=%+v err=%v", skinPkts, err)
	}
	_, _, restoredSkin, err := prepareTitleBookEntry(store, w.titleBook, nil, w.account, w.role, nil, nil)
	if err != nil || len(restoredSkin) != 5 || binary.LittleEndian.Uint32(restoredSkin[1:5]) != 26652 {
		t.Fatalf("expected restored skin 26652 on login, got %x err=%v", restoredSkin, err)
	}

	// 6. CMD 404 return worn 26654 from slot 13 back into Title Book tab 1 slot 6.
	insReq := make([]byte, 24)
	binary.LittleEndian.PutUint32(insReq[0:4], 3)
	binary.LittleEndian.PutUint32(insReq[4:8], uint32(protocol.WornTitleSlot))
	binary.LittleEndian.PutUint32(insReq[8:12], 26654)
	binary.LittleEndian.PutUint32(insReq[12:16], 1)
	binary.LittleEndian.PutUint32(insReq[16:20], 6)
	insPkts, err := w.handleTitleBookInsert(insReq, []byte("insert-1"))
	if err != nil || len(insPkts) == 0 || insPkts[0].Payload[0] != 1 {
		t.Fatalf("handleTitleBookInsert(26654): pkts=%+v err=%v", insPkts, err)
	}
	st = loadTitleBook(store, w.account, w.role.ID)
	if !st.hasItem(1, 6) || st.Items[1][6].Template != 26654 {
		t.Fatalf("expected 26654 back in tab 1 slot 6, got %+v", st.Items[1])
	}
	bag, _ = inventory.ReadBag(w.role.State)
	if len(bag.Worn) != 0 {
		t.Fatalf("expected worn slot 13 empty after insert, got %+v", bag.Worn)
	}
}

func TestTitleBookSwapBackSyncsQuestCompletion(t *testing.T) {
	w, _, store := setupTitleBookTestSession(t)
	ctx := context.Background()

	// Seed worn title 26596 (quest 6501, tab=0 slot=0) without marking quest 6501 completed yet,
	// and seed an in-progress QuestRemaining[6501] entry plus unlocked 26652 (tab=1 slot=4).
	saved, _, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, "seed-worn-26596", "test-seed", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, berr := inventory.ReadBag(cur.State)
		if berr != nil {
			return nil, nil, berr
		}
		bag.Worn = append(bag.Worn, inventory.BagEquipment{Slot: protocol.WornTitleSlot, Template: 26596})
		nextState, serr := inventory.SaveBag(cur.State, bag)
		return nextState, json.RawMessage(`{"ok":true}`), serr
	})
	if err != nil {
		t.Fatalf("seed worn title: %v", err)
	}
	saved.WireID = w.role.WireID
	w.role = saved

	st := loadTitleBook(store, w.account, w.role.ID)
	st.QuestRemaining[6501] = [3]uint16{1, 0, 0}
	if err := saveTitleBook(store, w.account, w.role.ID, st); err != nil {
		t.Fatalf("seed titlebook state: %v", err)
	}

	// Unlock 26652 (quest 6536 -> tab=1 slot=4).
	req := make([]byte, 16)
	binary.LittleEndian.PutUint32(req[0:4], 6536)
	binary.LittleEndian.PutUint16(req[4:6], 1)
	if _, err := w.handleTitleBookQuestProgress(req); err != nil {
		t.Fatalf("unlock 6536: %v", err)
	}

	// CMD 405 equip 26652 -> swaps worn 26596 into Title Book tab 0 slot 0 and must mark quest 6501 completed.
	takeReq := make([]byte, 24)
	binary.LittleEndian.PutUint32(takeReq[0:4], 3)
	binary.LittleEndian.PutUint32(takeReq[4:8], uint32(protocol.WornTitleSlot))
	binary.LittleEndian.PutUint32(takeReq[8:12], 26652)
	binary.LittleEndian.PutUint32(takeReq[12:16], 1)
	binary.LittleEndian.PutUint32(takeReq[16:20], 4)
	pkts, err := w.handleTitleBookTake(takeReq, []byte("swap-sync"))
	if err != nil || len(pkts) == 0 || pkts[0].Payload[0] != 1 {
		t.Fatalf("handleTitleBookTake swap: pkts=%+v err=%v", pkts, err)
	}

	stAfter := loadTitleBook(store, w.account, w.role.ID)
	if !stAfter.hasItem(0, 0) || stAfter.Items[0][0].Template != 26596 {
		t.Fatalf("expected swapped-back 26596 in tab 0 slot 0, got %+v", stAfter.Items[0])
	}
	if !stAfter.CompletedQuests[6501] {
		t.Fatalf("expected quest 6501 marked completed after swap-back")
	}
	if _, remExists := stAfter.QuestRemaining[6501]; remExists {
		t.Fatalf("expected QuestRemaining[6501] deleted after swap-back")
	}
}

func TestTitleBookTakeAndInsertEmitAdventurerFame(t *testing.T) {
	w, _, _ := setupTitleBookTestSession(t)
	w.role.WireID = 77
	lootCat, err := catalog.LoadLoot(filepath.Join("..", "..", "configs", "us100", "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(filepath.Join("..", "..", "configs", "us100", "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	w.characters.Equipment = eqCat

	// Unlock 26652 (quest 6536 -> tab=1 slot=4).
	unlockReq := make([]byte, 16)
	binary.LittleEndian.PutUint32(unlockReq[0:4], 6536)
	binary.LittleEndian.PutUint16(unlockReq[4:6], 1)
	if _, err := w.handleTitleBookQuestProgress(unlockReq); err != nil {
		t.Fatalf("unlock 6536: %v", err)
	}

	findFamePkt := func(pkts []outboundPacket) (uint32, bool) {
		for _, p := range pkts {
			if p.Kind == 0 && p.ID == protocol.AdventurerFameNotiID && len(p.Payload) == 8 {
				return binary.LittleEndian.Uint32(p.Payload[4:8]), true
			}
		}
		return 0, false
	}

	// Equip title via CMD 405 -> must emit NOTI 2264 with > 0 fame.
	takeReq := make([]byte, 24)
	binary.LittleEndian.PutUint32(takeReq[0:4], 3)
	binary.LittleEndian.PutUint32(takeReq[4:8], uint32(protocol.WornTitleSlot))
	binary.LittleEndian.PutUint32(takeReq[8:12], 26652)
	binary.LittleEndian.PutUint32(takeReq[12:16], 1)
	binary.LittleEndian.PutUint32(takeReq[16:20], 4)
	takePkts, err := w.handleTitleBookTake(takeReq, []byte("fame-take"))
	if err != nil {
		t.Fatalf("handleTitleBookTake: %v", err)
	}
	fameOnEquip, ok := findFamePkt(takePkts)
	if !ok || fameOnEquip == 0 || fameOnEquip != eqCat.AdventurerFame(w.role.State) {
		t.Fatalf("expected NOTI 2264 with >0 fame on title take, got ok=%v fame=%d pkts=%+v", ok, fameOnEquip, takePkts)
	}

	// Unequip title via CMD 404 -> must emit NOTI 2264 dropping fame back to 0.
	insPkts, err := w.handleTitleBookInsert(takeReq, []byte("fame-insert"))
	if err != nil {
		t.Fatalf("handleTitleBookInsert: %v", err)
	}
	fameOnRemove, ok := findFamePkt(insPkts)
	if !ok || fameOnRemove != 0 {
		t.Fatalf("expected NOTI 2264 with 0 fame on title insert, got ok=%v fame=%d pkts=%+v", ok, fameOnRemove, insPkts)
	}
}

func TestTitleBookConditionUnderClearAfterDungeonResult(t *testing.T) {
	w, _, store := setupTitleBookTestSession(t)
	w.role.WireID = 12
	w.level = 100

	// 1. Over time limit (> 600s) must NOT complete Q6558 (dungeon=64, sub_type=0, limit=600s).
	slowPkts := w.checkTitleBookAfterDungeonResult(dungeonClearSummary{
		DungeonID: 64,
		ElapsedMS: 650_000,
		Rank:      99,
	})
	st := loadTitleBook(store, w.account, w.role.ID)
	if st.CompletedQuests[6558] || len(slowPkts) != 0 {
		t.Fatalf("slow clear unexpectedly progressed/unlocked Q6558: completed=%v pkts=%+v", st.CompletedQuests[6558], slowPkts)
	}

	// 2. Within time limit (<= 600s) completes Q6558 and sub_type=6 dungeon clear completes Q6559 (dungeon=63).
	fastPkts := w.checkTitleBookAfterDungeonResult(dungeonClearSummary{
		DungeonID: 64,
		ElapsedMS: 120_000,
		Rank:      80,
	})
	st = loadTitleBook(store, w.account, w.role.ID)
	if !st.CompletedQuests[6558] || len(fastPkts) == 0 {
		t.Fatalf("expected Q6558 unlocked on <=600s clear, completed=%v pkts=%+v", st.CompletedQuests[6558], fastPkts)
	}

	_ = w.checkTitleBookAfterDungeonResult(dungeonClearSummary{
		DungeonID: 63,
		ElapsedMS: 120_000,
		Rank:      80,
	})
	st = loadTitleBook(store, w.account, w.role.ID)
	if st.QuestRemaining[6559][0] == 0 {
		// Q6559 target is 50 clears; after 1 clear remaining must be 49.
		t.Fatalf("expected Q6559 QuestRemaining decremented after clear, got %+v completed=%v", st.QuestRemaining[6559], st.CompletedQuests[6559])
	}
}
