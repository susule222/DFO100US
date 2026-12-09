package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func makeNPCBuyCMD(item, qty, shopID, npcID uint32, tab byte) []byte {
	b := make([]byte, 24)
	binary.LittleEndian.PutUint32(b[0:4], item)
	binary.LittleEndian.PutUint32(b[4:8], qty)
	binary.LittleEndian.PutUint32(b[8:12], shopID)
	binary.LittleEndian.PutUint32(b[12:16], npcID)
	b[16] = tab
	return b
}

func makeNPCLimitsCMD(npcID uint32) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b[0:4], npcID)
	return b
}

func TestNPCShopHimanStellaAndCoinShop(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "npc_shop.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "shop-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    50000,
		Items: []inventory.BagItem{
			{Slot: 121, Template: 50052385, Amount: 500},  // 500 Music Notes
			{Slot: 122, Template: 590005890, Amount: 2},   // 2 Neo Webshop Coins
		},
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "ShopBuyer",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	rules, err := inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum

	w := &worldSession{
		account:    acctID,
		role:       role,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Catalog: lootCat, BagRules: rules},
	}

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	// 1. Query limits on Himan Stella (NPC 100000827) -> empty 4 lists
	limPkts, npcID, err := w.handleNPCShopLimits(makeNPCLimitsCMD(100000827), now)
	if err != nil || npcID != 100000827 || len(limPkts) != 1 || limPkts[0].ID != protocol.CmdNPCShopLimits {
		t.Fatalf("handleNPCShopLimits failed: pkts=%+v npc=%d err=%v", limPkts, npcID, err)
	}
	if len(limPkts[0].Payload) != 17 || limPkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected empty ACK 707 payload: %x", limPkts[0].Payload)
	}

	// 2. Buy Gold Music Note Box (1,500) [50052389] from Himan Stella (shop 100000399):
	// costs 300 Music Notes (50052385), account weekly limit 1.
	buyPkts, code, err := w.handleNPCShopBuy(ctx, nil, []byte("raw-buy-50052389-1"), makeNPCBuyCMD(50052389, 1, 100000399, 100000827, 0), now)
	if err != nil || code != 0 {
		t.Fatalf("buy 50052389 failed: code=%d err=%v", code, err)
	}
	if len(buyPkts) != 3 || buyPkts[0].ID != protocol.CmdNPCShopBuy || buyPkts[1].ID != 14 || buyPkts[2].ID != protocol.CmdNPCShopLimits {
		t.Fatalf("unexpected buy packets: %+v", buyPkts)
	}
	// Verify remaining Music Notes = 200 and bought box 50052389 is in bag.
	afterBag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if got := countMaterialInBag(afterBag, 50052385); got != 200 {
		t.Fatalf("Music Notes remaining=%d, want 200", got)
	}
	if got := countMaterialInBag(afterBag, 50052389); got != 1 {
		t.Fatalf("bought box 50052389 count=%d, want 1", got)
	}
	// Verify ACK 21 reports consumed material 50052385 -> remaining 200.
	ack21 := buyPkts[0].Payload
	matOff := 1 + 16 + 0xb1
	if ack21[matOff] != 1 || binary.LittleEndian.Uint32(ack21[matOff+1:matOff+5]) != 50052385 || binary.LittleEndian.Uint32(ack21[matOff+5:matOff+9]) != 200 {
		t.Fatalf("unexpected ACK 21 material update: %x", ack21[matOff:])
	}

	// 3. Re-buying 50052389 in the same week hits purchase limit (code 14).
	_, code2, err2 := w.handleNPCShopBuy(ctx, nil, []byte("raw-buy-50052389-2"), makeNPCBuyCMD(50052389, 1, 100000399, 100000827, 0), now)
	if err2 == nil || code2 != 14 {
		t.Fatalf("expected purchase limit refusal (code 14), got code=%d err=%v", code2, err2)
	}

	// 4. Buying 50052392 (costs 4000 Music Notes) with only 200 fails with code 4.
	_, code3, err3 := w.handleNPCShopBuy(ctx, nil, []byte("raw-buy-50052392"), makeNPCBuyCMD(50052392, 1, 100000399, 100000827, 0), now)
	if err3 == nil || code3 != 4 {
		t.Fatalf("expected insufficient material refusal (code 4), got code=%d err=%v", code3, err3)
	}

	// 5. Coin Shop (NPC 20673, shop 1529) variable-material item 590005974 (1x 590005792 or 590005890).
	buyCoinPkts, code4, err4 := w.handleNPCShopBuy(ctx, nil, []byte("raw-buy-590005974"), makeNPCBuyCMD(590005974, 1, 1529, 20673, 0), now)
	if err4 != nil || code4 != 0 || len(buyCoinPkts) < 2 {
		t.Fatalf("coin shop variable-material buy failed: code=%d err=%v", code4, err4)
	}
	afterBag2, _ := inventory.ReadBag(w.role.State)
	if got := countMaterialInBag(afterBag2, 590005890); got != 1 {
		t.Fatalf("Neo coin remaining=%d, want 1", got)
	}
	if got := countMaterialInBag(afterBag2, 590005974); got != 1 {
		t.Fatalf("bought coin shop box count=%d, want 1", got)
	}
}

func makeNPCSellCMD(npcID, shopID uint32, items []protocol.NPCShopSellItem) []byte {
	b := make([]byte, 9+len(items)*11)
	binary.LittleEndian.PutUint32(b[0:4], npcID)
	binary.LittleEndian.PutUint32(b[4:8], shopID)
	b[8] = byte(len(items))
	off := 9
	for _, it := range items {
		b[off] = it.Space
		binary.LittleEndian.PutUint16(b[off+1:off+3], it.Slot)
		binary.LittleEndian.PutUint32(b[off+3:off+7], it.Amount)
		tag := it.Tag
		if tag == 0 {
			tag = ((uint32(it.Space) + uint32(it.Slot) + it.Amount) << 1) | 1
		}
		binary.LittleEndian.PutUint32(b[off+7:off+11], tag)
		off += 11
	}
	return b
}

func makeNPCBuybackCMD(index byte, npcID uint32) []byte {
	b := make([]byte, 8)
	b[0] = index
	binary.LittleEndian.PutUint32(b[1:5], npcID)
	return b
}

func TestNPCShopSellRulesBatchAndBuyback(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "npc_sell.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "sell-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)

	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    10000,
		Equipment: []inventory.BagEquipment{
			{Slot: 10, Template: 400090164, Durability: 60, Upgrade: 7},                             // [price]=8000, dur 60/60 -> 1600 gold
			{Slot: 11, Template: 400090164, Durability: 30},                                         // dur 30/60 -> 800 gold
			{Slot: 12, Template: 101011213, Durability: 45},                                         // [price]=190800 + [add price]=-190800, fallback base 190800 from [repair price]=152640 -> 38160 gold
			{Slot: 13, Template: 400090164, Durability: 60, ItemLock: 1},                            // safety-locked -> refuse 0xeb
			{Slot: 14, Template: 400090164, Durability: 60, RentalUntil: 9999999999}, // rental -> refuse 0xeb
			{Slot: 15, Template: 101010938, Durability: 45},                                         // [trade delete] -> refuse 0xeb
			{Slot: 16, Template: 100331498, Durability: 0},                                          // [title name] -> refuse 0xeb
		},
		Worn: []inventory.BagEquipment{
			{Slot: 14, Template: 400090164, Durability: 60}, // worn coat -> sellable via space 3 -> 1600 gold
		},
		Avatars: []inventory.BagEquipment{
			{Slot: 10, Template: 42605}, // avatar -> refuse 0xeb
		},
		Items: []inventory.BagItem{
			{Slot: 121, Template: 10160931, Amount: 10}, // material [price]=100000 -> unit sell 20000
			{Slot: 122, Template: 10093974, Amount: 5},  // material [price]=10 -> unit sell 2
			{Slot: 177, Template: 10164754, Amount: 1},  // quest item [trade delete] + [quest] -> refuse 0xeb
		},
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Seller",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum

	w := &worldSession{
		account:    acctID,
		role:       role,
		level:      100,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Catalog: lootCat, BagRules: rules},
	}

	// 1. Verify unsellable rules all refuse with 0xeb without mutating bag/gold.
	unsellableCases := []struct {
		name string
		item protocol.NPCShopSellItem
	}{
		{"safety-locked", protocol.NPCShopSellItem{Space: 0, Slot: 13, Amount: 1}},
		{"rental-equip", protocol.NPCShopSellItem{Space: 0, Slot: 14, Amount: 1}},
		{"trade-delete-equip", protocol.NPCShopSellItem{Space: 0, Slot: 15, Amount: 1}},
		{"title-equip", protocol.NPCShopSellItem{Space: 0, Slot: 16, Amount: 1}},
		{"quest-stackable", protocol.NPCShopSellItem{Space: 0, Slot: 177, Amount: 1}},
		{"avatar-space", protocol.NPCShopSellItem{Space: 1, Slot: 10, Amount: 1}},
	}
	for _, tc := range unsellableCases {
		_, code, serr := w.handleNPCShopSell(ctx, nil, []byte("refuse-"+tc.name), makeNPCSellCMD(2, 15, []protocol.NPCShopSellItem{tc.item}), now)
		if serr == nil || code != 0xeb {
			t.Fatalf("%s: want refusal code 0xeb, got code=0x%x err=%v", tc.name, code, serr)
		}
	}

	// 2. Single equipment sell (slot 10: 400090164 dur 60/60 -> +1600 gold, ACK 22 before NOTI 14).
	pkts, code, err := w.handleNPCShopSell(ctx, nil, []byte("sell-single-10"), makeNPCSellCMD(2, 15, []protocol.NPCShopSellItem{
		{Space: 0, Slot: 10, Amount: 1},
	}), now)
	if err != nil || code != 0 {
		t.Fatalf("single sell slot 10 failed: code=%d err=%v", code, err)
	}
	if len(pkts) != 2 || pkts[0].ID != protocol.CmdNPCShopSell || pkts[1].ID != 14 {
		t.Fatalf("unexpected packet order: %+v", pkts)
	}
	if gotGold := binary.LittleEndian.Uint32(pkts[0].Payload[1:5]); gotGold != 11600 {
		t.Fatalf("ACK 22 gold=%d, want 11600", gotGold)
	}

	// 3. Batch / quick-sell: damaged equip (slot 11 -> 800), fallback-priced Epic (slot 12 -> 38160),
	// partial stack (slot 121 x3 -> 60000), full stack (slot 122 x5 -> 10). Total gain = 98970 -> gold = 110570.
	batchPkts, code, err := w.handleNPCShopSell(ctx, nil, []byte("sell-batch-1"), makeNPCSellCMD(2, 15, []protocol.NPCShopSellItem{
		{Space: 0, Slot: 11, Amount: 1},
		{Space: 0, Slot: 12, Amount: 1},
		{Space: 0, Slot: 121, Amount: 3},
		{Space: 0, Slot: 122, Amount: 5},
	}), now)
	if err != nil || code != 0 {
		t.Fatalf("batch sell failed: code=%d err=%v", code, err)
	}
	if gotGold := binary.LittleEndian.Uint32(batchPkts[0].Payload[1:5]); gotGold != 110570 {
		t.Fatalf("batch ACK 22 gold=%d, want 110570", gotGold)
	}
	if gotCnt := binary.LittleEndian.Uint32(batchPkts[0].Payload[5:9]); gotCnt != 4 {
		t.Fatalf("batch ACK 22 soldCount=%d, want 4", gotCnt)
	}
	afterBag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if afterBag.Gold != 110570 {
		t.Fatalf("persisted gold=%d, want 110570", afterBag.Gold)
	}
	if rem := countMaterialInBag(afterBag, 10160931); rem != 7 {
		t.Fatalf("partial stack 10160931 remaining=%d, want 7", rem)
	}
	if rem := countMaterialInBag(afterBag, 10093974); rem != 0 {
		t.Fatalf("fully sold stack 10093974 remaining=%d, want 0", rem)
	}

	// 4. Sell worn equipment (space 3, slot 14 -> +1600 gold -> 112170).
	wornPkts, code, err := w.handleNPCShopSell(ctx, nil, []byte("sell-worn-14"), makeNPCSellCMD(2, 15, []protocol.NPCShopSellItem{
		{Space: 3, Slot: 14, Amount: 1},
	}), now)
	if err != nil || code != 0 {
		t.Fatalf("worn sell failed: code=%d err=%v", code, err)
	}
	if gotGold := binary.LittleEndian.Uint32(wornPkts[0].Payload[1:5]); gotGold != 112170 {
		t.Fatalf("worn sell gold=%d, want 112170", gotGold)
	}

	// 5. Query buyback list (CMD 309 -> NOTI 292): 6 entries, newest first (index 0 = worn 400090164, index 5 = +7 400090164).
	bbListPkts, err := w.handleNPCShopBuybackList()
	if err != nil || len(bbListPkts) != 1 || bbListPkts[0].ID != protocol.NotiNPCShopBuybackList {
		t.Fatalf("handleNPCShopBuybackList: pkts=%+v err=%v", bbListPkts, err)
	}
	if bbListPkts[0].Payload[0] != 6 {
		t.Fatalf("NOTI 292 count=%d, want 6", bbListPkts[0].Payload[0])
	}

	// 6. Buy back index 5 (+7 400090164 for 1600 gold) and verify Upgrade=7 is preserved!
	bbPkts, bbCode, err := w.handleNPCShopBuyback(ctx, []byte("buyback-idx-5"), makeNPCBuybackCMD(5, 2))
	if err != nil || bbCode != 0 || len(bbPkts) < 2 || bbPkts[0].ID != protocol.CmdNPCShopBuyback {
		t.Fatalf("buyback +7 equip failed: pkts=%+v code=%d err=%v", bbPkts, bbCode, err)
	}
	restoredSlot := binary.LittleEndian.Uint16(bbPkts[0].Payload[1:3])
	afterBB, _ := inventory.ReadBag(w.role.State)
	if afterBB.Gold != 110570 {
		t.Fatalf("gold after buyback=%d, want 110570", afterBB.Gold)
	}
	foundUpgrade := false
	for _, eq := range afterBB.Equipment {
		if eq.Slot == restoredSlot && eq.Template == 400090164 && eq.Upgrade == 7 && eq.Durability == 60 {
			foundUpgrade = true
		}
	}
	if !foundUpgrade {
		t.Fatalf("restored +7 equipment not found at slot %d in %+v", restoredSlot, afterBB.Equipment)
	}

	// 7. Buy back material stack (originally slot 122 -> index 1 after removing index 5, price=10) -> restores into Material tab (121..176).
	bbMatPkts, bbCode2, err := w.handleNPCShopBuyback(ctx, []byte("buyback-mat"), makeNPCBuybackCMD(1, 2))
	if err != nil || bbCode2 != 0 {
		t.Fatalf("buyback material failed: code=%d err=%v", bbCode2, err)
	}
	matSlot := binary.LittleEndian.Uint16(bbMatPkts[0].Payload[1:3])
	if matSlot < 121 || matSlot > 176 {
		t.Fatalf("restored material landed in slot %d, want material tab 121..176", matSlot)
	}

	// 8. Gold cap check: Lv 1 character (cap 100,000) holding 95,000 cannot sell 1x 10160931 (+20,000 -> 115,000 > 100,000).
	w.level = 1
	_, capCode, capErr := w.handleNPCShopSell(ctx, nil, []byte("sell-over-cap"), makeNPCSellCMD(2, 15, []protocol.NPCShopSellItem{
		{Space: 0, Slot: 121, Amount: 2}, // +40,000 + 72,400 = 112,400 > 100,000
	}), now)
	if capErr == nil || capCode != 0x16 {
		t.Fatalf("expected gold cap refusal (0x16), got code=0x%x err=%v", capCode, capErr)
	}
}

func TestNPCShopSoulAnvilIllusionNPC(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "soul_anvil_shop.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "soul-anvil-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    50000,
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "SoulAnvilBuyer",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	rules, err := inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum

	w := &worldSession{
		account:    acctID,
		role:       role,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Catalog: lootCat, BagRules: rules},
	}

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	// 1. Query limits on Event 500 Anvil of Souls NPC (100000592).
	limPkts, npcID, err := w.handleNPCShopLimits(makeNPCLimitsCMD(100000592), now)
	if err != nil || npcID != 100000592 || len(limPkts) != 1 || limPkts[0].ID != protocol.CmdNPCShopLimits {
		t.Fatalf("handleNPCShopLimits(100000592) failed: pkts=%+v npc=%d err=%v", limPkts, npcID, err)
	}

	// 2. Buy Soul Stone (50060799, qty 1) from shop 500000086 for 10,000 Gold.
	buyPkts, code, err := w.handleNPCShopBuy(ctx, nil, []byte("raw-buy-50060799"), makeNPCBuyCMD(50060799, 1, 500000086, 100000592, 0), now)
	if err != nil || code != 0 || len(buyPkts) < 2 {
		t.Fatalf("buy 50060799 failed: pkts=%+v code=%d err=%v", buyPkts, code, err)
	}
	afterBag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if afterBag.Gold != 40000 {
		t.Fatalf("gold after buying 50060799=%d, want 40000", afterBag.Gold)
	}
	if got := countMaterialInBag(afterBag, 50060799); got != 1 {
		t.Fatalf("Soul Stone 50060799 count=%d, want 1", got)
	}
}

func TestNPCShopSellZeroBasePriceEquipmentFallback(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "npc_sell_fallback.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "sell-fallback-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	now := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)

	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    0,
		Equipment: []inventory.BagEquipment{
			{Slot: 10, Template: 15329, Durability: 32},     // 5920
			{Slot: 11, Template: 15329, Durability: 16},     // 2960
			{Slot: 12, Template: 100080414, Durability: 40}, // 8400
			{Slot: 13, Template: 101011213, Durability: 45}, // 38160
			{Slot: 14, Template: 100300212, Durability: 0},  // 25500
			{Slot: 15, Template: 100300883, Durability: 0},  // 9100
			{Slot: 16, Template: 101010938, Durability: 45}, // [trade delete] -> 0xeb
			{Slot: 17, Template: 100331498, Durability: 0},  // [title name] -> 0xeb
		},
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "FallbackSeller",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	w := &worldSession{
		account:    acctID,
		role:       role,
		level:      100,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Catalog: lootCat, BagRules: rules},
	}

	cases := []struct {
		name string
		slot uint16
		want uint32
	}{
		{"15329_full", 10, 5920},
		{"15329_half", 11, 2960},
		{"100080414_full", 12, 8400},
		{"101011213_full", 13, 38160},
		{"100300212_nodur", 14, 25500},
		{"100300883_nodur", 15, 9100},
	}
	var wantTotal uint32
	for _, tc := range cases {
		wantTotal += tc.want
		pkts, code, serr := w.handleNPCShopSell(ctx, nil, []byte("fallback-"+tc.name), makeNPCSellCMD(2, 15, []protocol.NPCShopSellItem{
			{Space: 0, Slot: tc.slot, Amount: 1},
		}), now)
		if serr != nil || code != 0 {
			t.Fatalf("%s sell failed: code=0x%x err=%v", tc.name, code, serr)
		}
		gotGold := binary.LittleEndian.Uint32(pkts[0].Payload[1:5])
		if gotGold != wantTotal {
			t.Fatalf("%s total gold=%d, want %d (delta %d)", tc.name, gotGold, wantTotal, tc.want)
		}
	}

	for _, slot := range []uint16{16, 17} {
		_, code, serr := w.handleNPCShopSell(ctx, nil, []byte{byte(slot), 0xeb}, makeNPCSellCMD(2, 15, []protocol.NPCShopSellItem{
			{Space: 0, Slot: slot, Amount: 1},
		}), now)
		if serr == nil || code != 0xeb {
			t.Fatalf("unsellable slot %d: want code 0xeb, got 0x%x err=%v", slot, code, serr)
		}
	}
}
