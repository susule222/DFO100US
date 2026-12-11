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
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func newTestDNLSession(t *testing.T) (*storage.Store, *worldSession) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "dnl.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "dnl-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "DNLTester",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	bagRules := inventory.BagRules{
		Source:            checksum,
		EquipmentSlots:    [2]uint16{9, 64},
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}, "[waste]": {65, 120}},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum

	return store, &worldSession{
		account:    acctID,
		role:       role,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
	}
}

func TestDNLFlowInitGreetingEnterBuildAndTutorial(t *testing.T) {
	ctx := context.Background()
	store, w := newTestDNLSession(t)

	// 1. Login bootstrap emits NOTI 2089, NOTI 2082, NOTI 2092, NOTI 2086, NOTI 2096, NOTI 2094
	initPkts := w.dnlInitPackets()
	if len(initPkts) != 6 {
		t.Fatalf("expected 6 DNL init packets, got %d", len(initPkts))
	}
	if initPkts[0].ID != protocol.NotiDNLOwnTown ||
		initPkts[1].ID != protocol.NotiDNLNPCList ||
		initPkts[2].ID != protocol.NotiDNLTutorialSync ||
		initPkts[3].ID != protocol.NotiDNLSealSync ||
		initPkts[4].ID != protocol.NotiDNLPlayPointSync ||
		initPkts[5].ID != protocol.NotiDNLInventoryFull {
		t.Fatalf("unexpected DNL init packet IDs: %+v", initPkts)
	}

	// 2. CMD 1907 progresses monotonically (1 -> 3 -> 16) so Ah-yi never loops
	greetReq, err := hex.DecodeString("1689d717010000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	pkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLNPCGreeting, greetReq)
	if err != nil {
		t.Fatalf("CMD 1907 failed: %v", err)
	}
	if len(pkts) != 2 || pkts[0].ID != protocol.CmdDNLNPCGreeting || len(pkts[0].Payload) != 1 || pkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected CMD 1907 reply: %+v", pkts)
	}
	if pkts[1].ID != protocol.NotiDNLNPCList {
		t.Fatalf("expected NOTI 2082 after CMD 1907, got %d", pkts[1].ID)
	}
	for _, flag := range []byte{3, 16, 1} {
		req := make([]byte, 5)
		binary.LittleEndian.PutUint32(req[0:4], dnlAhYiNPCID)
		req[4] = flag
		if _, err := w.handleDNLCommand(ctx, protocol.CmdDNLNPCGreeting, req); err != nil {
			t.Fatalf("CMD 1907(flag=%d) failed: %v", flag, err)
		}
	}
	reloaded := w.loadDNLState()
	if reloaded.NPCs[0].NPCID != dnlAhYiNPCID || reloaded.NPCs[0].TutorialStep != 16 || reloaded.NPCs[0].Greeted != 1 {
		t.Fatalf("expected monotonic TutorialStep=16 after CMD 1907, got %+v", reloaded.NPCs[0])
	}

	// 3. CMD 1922 (enter Dungeon & Life Town) returns valid ACK 1922 (ok=1, areaID=0) + sync NOTIs
	enterReq := make([]byte, 2)
	binary.LittleEndian.PutUint16(enterReq, 0)
	pkts, err = w.handleDNLCommand(ctx, protocol.CmdDNLEnterTown, enterReq)
	if err != nil {
		t.Fatalf("CMD 1922 failed: %v", err)
	}
	if len(pkts) != 5 || pkts[0].ID != protocol.CmdDNLEnterTown || pkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected CMD 1922 reply: %+v", pkts)
	}
	if gotArea := binary.LittleEndian.Uint32(pkts[0].Payload[5:9]); gotArea != 0 {
		t.Fatalf("expected areaID=0 in ACK 1922, got %d", gotArea)
	}

	// 4. CMD 1921 (place + remove building/deco) updates state and echoes exact 38-byte ACK
	buildReq := make([]byte, 37)
	binary.LittleEndian.PutUint32(buildReq[0:4], 1) // op = place
	buildReq[4] = 2                                 // category = building
	binary.LittleEndian.PutUint32(buildReq[17:21], 5)
	binary.LittleEndian.PutUint32(buildReq[21:25], 12)
	binary.LittleEndian.PutUint32(buildReq[25:29], 4)
	pkts, err = w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, buildReq)
	if err != nil || len(pkts) != 2 || len(pkts[0].Payload) != 38 {
		t.Fatalf("CMD 1921 failed: pkts=%+v err=%v", pkts, err)
	}
	if st := w.loadDNLState(); len(st.Buildings) != 1 || st.Buildings[0].TypeID != 5 || st.Buildings[0].X != 12 {
		t.Fatalf("building not persisted: %+v", st.Buildings)
	}

	// 5. CMD 1927 (tutorial save) advances step, grants 3 tutorial items idempotently, emits NOTI 2082+2092
	tutReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(tutReq[0:4], 2)
	binary.LittleEndian.PutUint32(tutReq[4:8], 0)
	pkts, err = w.handleDNLCommand(ctx, protocol.CmdDNLTutorialSave, tutReq)
	if err != nil {
		t.Fatalf("CMD 1927 failed: %v", err)
	}
	readBag := func() inventory.Bag {
		t.Helper()
		chars, gerr := store.Characters(ctx, w.account)
		if gerr != nil || len(chars) == 0 {
			t.Fatalf("load chars failed: len=%d err=%v", len(chars), gerr)
		}
		bag, rerr := inventory.ReadBag(chars[0].State)
		if rerr != nil {
			t.Fatal(rerr)
		}
		return bag
	}
	bag1 := readBag()
	countTemplate := func(b inventory.Bag, tpl uint32) uint32 {
		var total uint32
		for _, it := range b.Items {
			if it.Template == tpl {
				total += it.Amount
			}
		}
		return total
	}
	if st := w.loadDNLState(); st.SealPoints != 620 || st.NPCs[0].TutorialStep != 16 {
		t.Fatalf("expected 490023875 x120 credited to DNL seals (620) without clobbering Ah-yi TutorialStep (16), got seals=%d step=%d", st.SealPoints, st.NPCs[0].TutorialStep)
	}
	if countTemplate(bag1, 10333147) != 1 || countTemplate(bag1, 10333134) != 1 {
		t.Fatalf("expected tutorial boxes 10333147/10333134 in Space 0 bag, bag=%+v", bag1.Items)
	}

	// Second CMD 1927 must not double-grant rewards
	_, err = w.handleDNLCommand(ctx, protocol.CmdDNLTutorialSave, tutReq)
	if err != nil {
		t.Fatal(err)
	}
	bag2 := readBag()
	if st := w.loadDNLState(); st.SealPoints != 620 || countTemplate(bag2, 10333147) != 1 || countTemplate(bag2, 10333134) != 1 {
		t.Fatalf("expected tutorial rewards to be idempotent, seals=%d bag=%+v", st.SealPoints, bag2.Items)
	}
	if len(pkts) < 2 || pkts[len(pkts)-1].ID != protocol.NotiDNLTutorialSync {
		t.Fatalf("expected trailing NOTI 2092 in CMD 1927 response: %+v", pkts)
	}
}

func TestDNLBoostersShopConsumablesAndGameplay(t *testing.T) {
	ctx := context.Background()
	store, w := newTestDNLSession(t)
	bc, err := catalog.LoadBoosters("../../configs/us100/boosters.generated.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	w.loot.Boosters = bc
	w.loot.BagRules = rules

	// Seed Space 0 with 10333147 (seal pouch), 10333134 (strawberry seed pouch), 10333204 (recipe), 10332577 (play point), 10332651 (clothes)
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 84, Template: 10333147, Amount: 1},
			{Slot: 85, Template: 10333134, Amount: 1},
			{Slot: 86, Template: 10333204, Amount: 1},
			{Slot: 87, Template: 10332577, Amount: 1},
			{Slot: 88, Template: 10332651, Amount: 1},
		},
	}
	nextState, err := inventory.SaveBag(w.role.State, initBag)
	if err != nil {
		t.Fatal(err)
	}
	saved, _, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, "test-dnl-seed-bag", "test-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		return nextState, json.RawMessage(`{}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	w.role = saved

	// 1. Open 10333147 (小型生活印章礼袋 -> 490023875 x 100 -> DNL SealPoints 500->600 + NOTI 2086)
	var sealPlan, seedPlan []outboundPacket
	w.role, sealPlan, _, _, _, _, err = openBoosterBox(ctx, store, nil, w.loot, w.account, w.role, []byte("open-10333147"), cmd160Plain(84, 1, 0), nil)
	if err != nil {
		t.Fatalf("openBoosterBox 10333147 failed: %v", err)
	}
	hasPacket := func(pkts []outboundPacket, id uint16) bool {
		for _, p := range pkts {
			if p.ID == id {
				return true
			}
		}
		return false
	}
	if !hasPacket(sealPlan, protocol.NotiDNLSealSync) {
		t.Fatalf("expected NOTI 2086 when opening 10333147, got %+v", sealPlan)
	}

	// 2. Open 10333134 (草莓种子袋 -> 10332626 x 3 -> DNLInventory space 0 + NOTI 2095)
	w.role, seedPlan, _, _, _, _, err = openBoosterBox(ctx, store, nil, w.loot, w.account, w.role, []byte("open-10333134"), cmd160Plain(85, 1, 0), nil)
	if err != nil {
		t.Fatalf("openBoosterBox 10333134 failed: %v", err)
	}
	if !hasPacket(seedPlan, protocol.NotiDNLInventorySync) {
		t.Fatalf("expected NOTI 2095 when opening 10333134, got %+v", seedPlan)
	}
	st := w.loadDNLState()
	if st.SealPoints != 600 || st.BagItems[10332626] != 3 {
		t.Fatalf("expected SealPoints=600 BagItems[10332626]=3, got seals=%d bag=%+v", st.SealPoints, st.BagItems)
	}

	// 3. Use recipe (10333204), play point potion (10332577), and NPC clothes (10332651) via CMD 507
	makeCmd507 := func(slot uint16) []byte {
		b := make([]byte, 16)
		binary.LittleEndian.PutUint16(b[0:2], slot)
		binary.LittleEndian.PutUint32(b[7:11], 1)
		return b
	}
	pRecipe, err := w.useStackableAction(makeCmd507(86), []byte("use-10333204"))
	if err != nil || !hasPacket(pRecipe, protocol.NotiDNLInventorySync) {
		t.Fatalf("CMD 507 recipe 10333204 failed: pkts=%+v err=%v", pRecipe, err)
	}
	pPP, err := w.useStackableAction(makeCmd507(87), []byte("use-10332577"))
	if err != nil || !hasPacket(pPP, protocol.NotiDNLPlayPointSync) {
		t.Fatalf("CMD 507 play point 10332577 failed: pkts=%+v err=%v", pPP, err)
	}
	pClothes, err := w.useStackableAction(makeCmd507(88), []byte("use-10332651"))
	if err != nil || !hasPacket(pClothes, protocol.NotiDNLNPCList) {
		t.Fatalf("CMD 507 NPC clothes 10332651 failed: pkts=%+v err=%v", pClothes, err)
	}
	st = w.loadDNLState()
	if len(st.Recipes) != 1 || st.Recipes[0] != 10333204 || st.PlayPoints != defaultDNLPlayPoints+10 {
		t.Fatalf("expected recipe=10333204 & playPoints=110, got recipes=%v pp=%d", st.Recipes, st.PlayPoints)
	}
	if len(st.NPCs[0].Subs) < 2 || st.NPCs[0].Subs[1] != 1 {
		t.Fatalf("expected clothes sub 1 unlocked on Ah-yi, got %+v", st.NPCs[0].Subs)
	}

	// 4. Buy 10332522 (cost 10 seals) from BB shop 100000515 -> deducts DNL seals & credits DNL bag
	makeBuyReq := func(itemID, qty, shopID, npcID uint32) []byte {
		b := make([]byte, 17)
		binary.LittleEndian.PutUint32(b[0:4], itemID)
		binary.LittleEndian.PutUint32(b[4:8], qty)
		binary.LittleEndian.PutUint32(b[8:12], shopID)
		binary.LittleEndian.PutUint32(b[12:16], npcID)
		return b
	}
	now := time.Now()
	shopPkts, refuseCode, err := w.handleNPCShopBuy(ctx, nil, []byte("buy-10332522"), makeBuyReq(10332522, 2, 100000515, dnlBBNPCID), now)
	if err != nil || refuseCode != 0 || !hasPacket(shopPkts, protocol.NotiDNLSealSync) || !hasPacket(shopPkts, protocol.NotiDNLInventorySync) {
		t.Fatalf("DNL shop buy bag item failed: refuse=%d err=%v pkts=%+v", refuseCode, err, shopPkts)
	}
	// Also buy 10334692 ([dungeon and life recipe], cost 80 seals) from shop 100000523 -> deducts DNL seals & delivers to Space 0 bag
	recipeShopPkts, refuseCode, err := w.handleNPCShopBuy(ctx, nil, []byte("buy-10334692"), makeBuyReq(10334692, 1, 100000523, 400001359), now)
	if err != nil || refuseCode != 0 || !hasPacket(recipeShopPkts, protocol.NotiDNLSealSync) {
		t.Fatalf("DNL shop buy Space-0 recipe failed: refuse=%d err=%v pkts=%+v", refuseCode, err, recipeShopPkts)
	}
	st = w.loadDNLState()
	if st.SealPoints != 500 || st.BagItems[10332522] != 2 {
		t.Fatalf("expected seals=500 BagItems[10332522]=2 after shop buys, got seals=%d bag=%+v", st.SealPoints, st.BagItems)
	}
	bagAfterBuy, _ := inventory.ReadBag(w.role.State)
	hasRecipeInSpace0 := false
	for _, it := range bagAfterBuy.Items {
		if it.Template == 10334692 && it.Amount == 1 {
			hasRecipeInSpace0 = true
		}
	}
	if !hasRecipeInSpace0 {
		t.Fatalf("expected bought recipe 10334692 in Space 0 bag, got %+v", bagAfterBuy.Items)
	}

	// 5. Gameplay: Gather (1914) -> Obstacle (1908) -> Storage Move (1909) -> Storage Expand (1911) -> Fish (1926)
	gPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLFarmHarvest, []byte{1, 2})
	if err != nil || !hasPacket(gPkts, protocol.NotiDNLInventorySync) {
		t.Fatalf("CMD 1914 gather failed: %v", err)
	}
	oPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLBuildingInteract, []byte{1})
	if err != nil || !hasPacket(oPkts, protocol.NotiDNLSealSync) || !hasPacket(oPkts, protocol.NotiDNLInventorySync) {
		t.Fatalf("CMD 1908 obstacle failed: %v", err)
	}
	// Seals: 500 - 200 = 300; reward item 10332523 += 5
	moveReq := make([]byte, 10)
	moveReq[0] = 0
	binary.LittleEndian.PutUint32(moveReq[1:5], 10332523)
	binary.LittleEndian.PutUint32(moveReq[5:9], 3)
	moveReq[9] = 0 // deposit 3 into slot 0
	mPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLProduceAction, moveReq)
	if err != nil || !hasPacket(mPkts, protocol.NotiDNLInventorySync) {
		t.Fatalf("CMD 1909 storage deposit failed: %v", err)
	}
	// Ensure >= 1500 seals to expand storage (tier 0 -> 1 costs 1500 in storage.cos)
	st = w.loadDNLState()
	st.SealPoints = 2000
	_ = w.saveDNLState(st)
	expPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLProduceClaim, []byte{1})
	if err != nil || !hasPacket(expPkts, protocol.NotiDNLSealSync) {
		t.Fatalf("CMD 1911 storage expand failed: %v", err)
	}
	fishReq := make([]byte, 24)
	binary.LittleEndian.PutUint32(fishReq[0:4], 1)
	binary.LittleEndian.PutUint32(fishReq[8:12], 10332639)
	binary.LittleEndian.PutUint32(fishReq[12:16], 10332644)
	binary.LittleEndian.PutUint32(fishReq[20:24], 2) // mode=2 catch
	fPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLFishingAction, fishReq)
	if err != nil || !hasPacket(fPkts, protocol.NotiDNLInventorySync) {
		t.Fatalf("CMD 1926 fish failed: %v", err)
	}
	st = w.loadDNLState()
	if st.StorageTier != 1 || st.SealPoints != 500 || st.StorageSlots[0].Count != 3 || st.BagItems[10332523] != 2 {
		t.Fatalf("unexpected final DNL state: tier=%d seals=%d storage0=%+v bag=%+v", st.StorageTier, st.SealPoints, st.StorageSlots[0], st.BagItems)
	}
}

func TestDNLInitMigratesRepeatedSpace0Grants(t *testing.T) {
	ctx := context.Background()
	store, w := newTestDNLSession(t)

	seedSeal := func(key string, amount uint32) {
		saved, _, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "test-seed", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
			b, berr := inventory.ReadBag(cur.State)
			if berr != nil {
				return nil, nil, berr
			}
			b.Items = append(b.Items, inventory.BagItem{Slot: 65, Template: protocol.DNLSealTemplate, Amount: amount})
			upd, serr := inventory.SaveBag(cur.State, b)
			return upd, json.RawMessage(`{}`), serr
		})
		if err != nil {
			t.Fatal(err)
		}
		saved.WireID = w.role.WireID
		w.role = saved
	}

	seedSeal("seed-dnl-1", 50)
	pkts1 := w.dnlInitPackets()
	if !hasPacket(pkts1, 0, protocol.NotiDNLSealSync) || !hasPacket(pkts1, 0, 14) {
		t.Fatalf("expected seal sync and bag sync on first migration, got %+v", pkts1)
	}
	bag1, err := inventory.ReadBag(w.role.State)
	if err != nil || len(bag1.Items) != 0 {
		t.Fatalf("expected Space 0 seal cleared after 1st init, bag=%+v err=%v", bag1.Items, err)
	}
	if st := w.loadDNLState(); st.SealPoints != 550 || st.MigrateSeq != 1 {
		t.Fatalf("after 1st migration: seals=%d seq=%d, want (550, 1)", st.SealPoints, st.MigrateSeq)
	}

	// Simulate receiving more DNL seals in Space 0 later and logging in again.
	seedSeal("seed-dnl-2", 25)
	pkts2 := w.dnlInitPackets()
	if !hasPacket(pkts2, 0, protocol.NotiDNLSealSync) || !hasPacket(pkts2, 0, 14) {
		t.Fatalf("expected seal sync and bag sync on repeated migration, got %+v", pkts2)
	}
	bag2, err := inventory.ReadBag(w.role.State)
	if err != nil || len(bag2.Items) != 0 {
		t.Fatalf("expected Space 0 seal cleared after 2nd init, bag=%+v err=%v", bag2.Items, err)
	}
	if st := w.loadDNLState(); st.SealPoints != 575 || st.MigrateSeq != 2 {
		t.Fatalf("after 2nd migration: seals=%d seq=%d, want (575, 2)", st.SealPoints, st.MigrateSeq)
	}
}
