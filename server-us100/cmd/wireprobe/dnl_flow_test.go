package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/progression"
	"dfolan/internal/quest"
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

	// 1. Login bootstrap emits NOTI 2089, NOTI 2082, NOTI 2092, NOTI 2086, NOTI 2096, NOTI 2094, NOTI 2087
	initPkts := w.dnlInitPackets()
	if len(initPkts) != 7 {
		t.Fatalf("expected 7 DNL init packets, got %d", len(initPkts))
	}
	if initPkts[0].ID != protocol.NotiDNLOwnTown ||
		initPkts[1].ID != protocol.NotiDNLNPCList ||
		initPkts[2].ID != protocol.NotiDNLTutorialSync ||
		initPkts[3].ID != protocol.NotiDNLSealSync ||
		initPkts[4].ID != protocol.NotiDNLPlayPointSync ||
		initPkts[5].ID != protocol.NotiDNLInventoryFull ||
		initPkts[6].ID != protocol.NotiDNLThemeUnlock {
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
	if len(pkts) != 6 || pkts[0].ID != protocol.CmdDNLEnterTown || pkts[0].Payload[0] != 1 {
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

func TestDNLFullAuditFixes(t *testing.T) {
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

	// 1. Account-shared migration from legacy dnl_char_%d_%d -> dnl_acct_%d
	legacy := defaultDNLState()
	legacy.SealPoints = 888
	legacy.TownLevel = 3
	if err := store.Database().Put(eventUIStateTable, dnlLegacyCharStateKey(w.account, w.role.ID), legacy); err != nil {
		t.Fatal(err)
	}
	migrated := w.loadDNLState()
	if migrated.SealPoints != 888 || migrated.TownLevel != 3 || len(migrated.NPCs) != 29 {
		t.Fatalf("expected legacy migration + 29 NPCs, got seals=%d lv=%d npcs=%d", migrated.SealPoints, migrated.TownLevel, len(migrated.NPCs))
	}
	// Verify second character on same account sees the exact same DNL state
	otherRole := storage.Character{AccountID: w.account, ID: w.role.ID + 999}
	otherSt := loadDNLStateFromStore(store, w.account, otherRole.ID)
	if otherSt.SealPoints != 888 || otherSt.TownLevel != 3 {
		t.Fatalf("expected account-shared DNL state across characters, got %+v", otherSt)
	}

	// 2. CMD 1924 farm plant -> CMD 1913 speed boost -> CMD 1924 water -> CMD 1924 harvest
	st := w.loadDNLState()
	st.SealPoints = 2000
	st.PlayPoints = 100
	st.TownLevel = 1
	st.BuildingLevels[6] = 1  // farm built (required for CMD 1913 op=1)
	st.BagItems[10332626] = 2 // strawberry seed
	st.BagItems[10332523] = 20
	st.BagItems[10332639] = 1                 // fishing rod
	st.BagItems[10332644] = 2                 // fishing bait
	st.Recipes = append(st.Recipes, 10333204) // learned recipe #1
	_ = w.saveDNLState(st)

	plantReq := make([]byte, 9)
	plantReq[0] = 1
	binary.LittleEndian.PutUint32(plantReq[1:5], 0)
	binary.LittleEndian.PutUint32(plantReq[5:9], 10332626)
	pPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLFarmCropAction, plantReq)
	if err != nil || !hasPacket(pPkts, 0, protocol.NotiDNLFarmCropSync) || !hasPacket(pPkts, 0, protocol.NotiDNLPlayPointSync) {
		t.Fatalf("CMD 1924 plant failed: pkts=%+v err=%v", pPkts, err)
	}
	// CMD 1913 (6B) speeds up active crops
	boostReq := make([]byte, 6)
	boostReq[0] = 1
	binary.LittleEndian.PutUint32(boostReq[1:5], 6)
	bPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLFarmAction, boostReq)
	if err != nil || !hasPacket(bPkts, 0, protocol.NotiDNLFarmCropSync) {
		t.Fatalf("CMD 1913 speed boost failed: pkts=%+v err=%v", bPkts, err)
	}
	// Fast-forward crop maturity to test valid harvest.
	st = w.loadDNLState()
	c0 := st.FarmCrops[0]
	c0.FinishAt = uint32(time.Now().Unix()) - 1
	st.FarmCrops[0] = c0
	_ = w.saveDNLState(st)
	// Harvest slot 0
	harvReq := make([]byte, 9)
	harvReq[0] = 3
	binary.LittleEndian.PutUint32(harvReq[1:5], 0)
	hPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLFarmCropAction, harvReq)
	if err != nil || !hasPacket(hPkts, 0, protocol.NotiDNLFarmCropSync) || !hasPacket(hPkts, 0, protocol.NotiDNLInventorySync) {
		t.Fatalf("CMD 1924 harvest failed: pkts=%+v err=%v", hPkts, err)
	}
	if got := w.loadDNLState(); got.BagItems[10332583] != 1 || got.BagItems[10332626] != 1 {
		t.Fatalf("unexpected farm result: bag=%+v", got.BagItems)
	}

	// 3. CMD 1926 Mode=1 start (17B) -> Mode=2 success (21B) & Mode=2 fail (17B)
	fStart := make([]byte, 40)
	binary.LittleEndian.PutUint32(fStart[0:4], 1)
	binary.LittleEndian.PutUint32(fStart[8:12], 10332639)  // rod
	binary.LittleEndian.PutUint32(fStart[16:20], 10332644) // bait at 5th u32
	binary.LittleEndian.PutUint32(fStart[20:24], 1)        // Mode=1
	fsPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLFishingAction, fStart)
	if err != nil || len(fsPkts) != 1 || len(fsPkts[0].Payload) != 17 {
		t.Fatalf("CMD 1926 start failed: pkts=%+v err=%v", fsPkts, err)
	}
	fCatch := make([]byte, 40)
	binary.LittleEndian.PutUint32(fCatch[0:4], 1)
	binary.LittleEndian.PutUint32(fCatch[8:12], 1)  // result=1 success
	binary.LittleEndian.PutUint32(fCatch[12:16], 5) // score=5
	binary.LittleEndian.PutUint32(fCatch[20:24], 2) // Mode=2
	fcPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLFishingAction, fCatch)
	if err != nil || len(fcPkts[0].Payload) != 21 || !hasPacket(fcPkts, 0, protocol.NotiDNLPlayPointSync) {
		t.Fatalf("CMD 1926 catch failed: pkts=%+v err=%v", fcPkts, err)
	}
	fFail := make([]byte, 40)
	binary.LittleEndian.PutUint32(fFail[8:12], 2)  // result=2 fail
	binary.LittleEndian.PutUint32(fFail[20:24], 2) // Mode=2
	ffPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLFishingAction, fFail)
	if err != nil || len(ffPkts) != 1 || len(ffPkts[0].Payload) != 17 {
		t.Fatalf("CMD 1926 fail failed: pkts=%+v err=%v", ffPkts, err)
	}

	// 4. CMD 1921: landmark build -> upgrade Lv1->2->3 (costs deducted, TownLevel synced) -> Op=3 store -> Op=4 re-place preserves Lv3
	mkBuild := func(op uint32, cat byte, id, x, y uint32) []byte {
		b := make([]byte, 37)
		binary.LittleEndian.PutUint32(b[0:4], op)
		b[4] = cat
		binary.LittleEndian.PutUint32(b[17:21], id)
		binary.LittleEndian.PutUint32(b[21:25], x)
		binary.LittleEndian.PutUint32(b[25:29], y)
		return b
	}
	if _, err := w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(1, 2, 5, 10, 5)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(2, 2, 5, 10, 5)); err != nil {
		t.Fatal(err)
	}
	up3Pkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(2, 2, 5, 10, 5))
	if err != nil || !hasPacket(up3Pkts, 0, protocol.NotiDNLSealSync) || !hasPacket(up3Pkts, 0, protocol.NotiDNLTutorialSync) {
		t.Fatalf("landmark Lv2->3 should deduct seals and emit NOTI 2092: pkts=%+v err=%v", up3Pkts, err)
	}
	if got := w.loadDNLState(); got.TownLevel != 3 || got.SealPoints != 1940 || got.BagItems[10332523] != 17 {
		t.Fatalf("unexpected landmark Lv3 state: lv=%d seals=%d mat=%d", got.TownLevel, got.SealPoints, got.BagItems[10332523])
	}
	// Store & re-place landmark
	_, _ = w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(3, 2, 5, 10, 5))
	_, _ = w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(4, 2, 5, 12, 6))
	if got := w.loadDNLState(); len(got.Buildings) != 1 || got.Buildings[0].Level != 3 || got.Buildings[0].X != 12 {
		t.Fatalf("Op=4 re-place must preserve level 3, got %+v", got.Buildings)
	}

	// Theme unlock (Category 1): give bg ingredient 10326115 (linked=1) and switch BG=1
	st = w.loadDNLState()
	st.BagItems[10326115] = 1
	_ = w.saveDNLState(st)
	themeReq := make([]byte, 37)
	themeReq[4] = 1
	binary.LittleEndian.PutUint32(themeReq[5:9], 1)
	binary.LittleEndian.PutUint32(themeReq[9:13], 0xffff)
	binary.LittleEndian.PutUint32(themeReq[13:17], 0xffff)
	thPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, themeReq)
	if err != nil || !hasPacket(thPkts, 0, protocol.NotiDNLThemeUnlock) {
		t.Fatalf("theme unlock failed: pkts=%+v err=%v", thPkts, err)
	}
	if got := w.loadDNLState(); got.BGID != 1 || got.BagItems[10326115] != 0 || !containsByte(got.UnlockedBGs, 1) {
		t.Fatalf("unexpected theme state: bg=%d unlocked=%v bag=%v", got.BGID, got.UnlockedBGs, got.BagItems[10326115])
	}

	// 5. CMD 1923 real PVF recipe crafting (recipe #1: 10332593 x1 + 10332585 x1 + 10332541 x1, PP=5 -> 10333259 x1)
	craftReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(craftReq[0:4], 1)
	binary.LittleEndian.PutUint32(craftReq[4:8], 1)
	refusePkts, _ := w.handleDNLCommand(ctx, protocol.CmdDNLCraftAction, craftReq)
	if len(refusePkts) != 1 || refusePkts[0].Payload[0] != 0 {
		t.Fatalf("craft without materials must refuse, got %+v", refusePkts)
	}
	st = w.loadDNLState()
	st.BagItems[10332593] = 1
	st.BagItems[10332585] = 1
	st.BagItems[10332541] = 1
	_ = w.saveDNLState(st)
	okCraft, err := w.handleDNLCommand(ctx, protocol.CmdDNLCraftAction, craftReq)
	if err != nil || len(okCraft) == 0 || okCraft[0].Payload[0] != 1 || !hasPacket(okCraft, 0, protocol.NotiDNLInventorySync) {
		t.Fatalf("craft with materials failed: pkts=%+v err=%v", okCraft, err)
	}
	if got := w.loadDNLState(); got.BagItems[10332593] != 0 || got.BagItems[10332585] != 0 || got.BagItems[10332541] != 0 {
		t.Fatalf("craft materials not deducted: %+v", got.BagItems)
	}

	// 6. Exchange Area: CMD 1918 summon -> CMD 1917 like -> CMD 1919 prayer -> CMD 1920 buff
	sumReq := make([]byte, 54)
	sumReq[0] = 1
	copy(sumReq[13:], "Welcome")
	sPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLTownList, sumReq)
	if err != nil || !hasPacket(sPkts, 0, protocol.NotiDNLLandmarkList) || !hasPacket(sPkts, 0, protocol.NotiDNLLandmarkState) {
		t.Fatalf("CMD 1918 summon failed: pkts=%+v err=%v", sPkts, err)
	}
	lkPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLVisitAction, []byte{1, 2, 0, 1})
	if err != nil || !hasPacket(lkPkts, 0, protocol.NotiDNLInventorySync) {
		t.Fatalf("CMD 1917 like failed: pkts=%+v err=%v", lkPkts, err)
	}
	prPkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLLikeTown, []byte{1})
	if err != nil || !hasPacket(prPkts, 0, protocol.NotiDNLSealSync) {
		t.Fatalf("CMD 1919 prayer failed: pkts=%+v err=%v", prPkts, err)
	}
	if got := w.loadDNLState(); got.BagItems[dnlLikeRewardItem] != 1 || got.SealPoints != 1790 {
		t.Fatalf("unexpected exchange area state: likes_item=%d seals=%d", got.BagItems[dnlLikeRewardItem], got.SealPoints)
	}

	// 7. Town 136 / 150 ephemeral check + Town 136 private peer & AI isolation
	if !w.isEphemeralTownPosition(136) || !w.isEphemeralTownPosition(150) {
		t.Fatal("Town 136 and 150 must be ephemeral town positions")
	}
	hub := newWorldHub()
	peer := &worldSession{role: storage.Character{ID: 999, WireID: 2}, state: storage.WorldState{Position: storage.WorldPosition{Town: 136, Area: 0}}}
	hub.Register(peer)
	if peers := hub.AreaPeersAt(w, [2]byte{}, 136, 0); len(peers) != 0 {
		t.Fatalf("Town 136 must isolate peers, got %d", len(peers))
	}

	// 8. DNL Quest turn-in via dnlQuestBridge (Q15353: requires 10332540 x1, rewards 10333149 x3)
	qCat, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	pCat, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	pRules, err := progression.LoadRules("../../configs/us100/rules.experience.json")
	if err != nil {
		t.Fatal(err)
	}
	charCat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	p0 := charCat.Professions[0]
	qState, err := inventory.SaveBag(mustMarshalJSON(t, character.State{
		Level:         100,
		Experience:    pCat.Thresholds[98],
		Advancement:   1,
		SourcePath:    p0.Path,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	qRole, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     w.account,
		Name:          "DNLQuester",
		Profession:    0,
		ConfigVersion: qCat.Source.Checksum,
		State:         qState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	qSvc := &quest.Service{
		Store:       store,
		Catalog:     qCat,
		Professions: charCat,
		Progression: &character.ProgressionService{Store: store, Catalog: pCat, Professions: charCat, Rules: pRules},
		Inventory:   &inventory.Awarder{Catalog: w.loot.Catalog, Rules: rules},
		DNL:         &dnlQuestBridge{store: store, cat: bc.DNL},
	}
	if _, err := qSvc.Accept(ctx, qRole, 15353); err != nil {
		t.Fatalf("accept Q15353 failed: %v", err)
	}
	if settled, err := qSvc.SettleCollection(ctx, qRole, 15353); err != nil || settled {
		t.Fatalf("Q15353 must not settle when DNL item 10332540 is missing: settled=%v err=%v", settled, err)
	}
	if _, err := qSvc.Finish(ctx, qRole, protocol.QuestSubmitRequest{ID: 15353, Option: 1, RewardSelection: 65535}); err == nil {
		t.Fatal("Q15353 must fail when DNL item 10332540 is missing")
	}
	st = w.loadDNLState()
	st.BagItems[10332540] = 1
	_ = w.saveDNLState(st)
	if settled, err := qSvc.SettleCollection(ctx, qRole, 15353); err != nil || !settled {
		t.Fatalf("Q15353 must settle once DNL item 10332540 is present: settled=%v err=%v", settled, err)
	}
	fRes, err := qSvc.Finish(ctx, qRole, protocol.QuestSubmitRequest{ID: 15353, Option: 1, RewardSelection: 65535})
	if err != nil || !fRes.Applied {
		t.Fatalf("Q15353 finish failed: res=%+v err=%v", fRes, err)
	}
	if got := w.loadDNLState(); got.BagItems[10332540] != 0 || got.BagItems[10333149] != 4 {
		t.Fatalf("expected Q15353 to consume 10332540 & award 10333149 x3 (plus 1 from like = 4) in DNL bag, got %+v", got.BagItems)
	}
}

func TestDNLComprehensiveFixes(t *testing.T) {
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
	w.role.WireID = 10

	assertRefuse := func(name string, pkts []outboundPacket) {
		t.Helper()
		if len(pkts) != 1 || len(pkts[0].Payload) != 3 || pkts[0].Payload[0] != 0 {
			t.Fatalf("%s: expected 3-byte DNLRefuse, got %+v", name, pkts)
		}
	}

	// 1. CMD 1923: unknown recipe refuses (no free item exploit), unlearned recipe refuses, learned recipe advances manufacture mission
	badCraft := make([]byte, 8)
	binary.LittleEndian.PutUint32(badCraft[0:4], 10332523)
	binary.LittleEndian.PutUint32(badCraft[4:8], 99)
	p, _ := w.handleDNLCommand(ctx, protocol.CmdDNLCraftAction, badCraft)
	assertRefuse("unknown craft free-item exploit", p)
	if got := w.loadDNLState(); got.BagItems[10332523] != 0 {
		t.Fatalf("unknown craft must not grant free items: %+v", got.BagItems)
	}

	unlearnedCraft := make([]byte, 8)
	binary.LittleEndian.PutUint32(unlearnedCraft[0:4], 1)
	binary.LittleEndian.PutUint32(unlearnedCraft[4:8], 1)
	st := w.loadDNLState()
	st.BagItems[10332593] = 1
	st.BagItems[10332585] = 1
	st.BagItems[10332541] = 1
	st.PlayPoints = 100
	st.SealPoints = 1000
	_ = w.saveDNLState(st)
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLCraftAction, unlearnedCraft)
	assertRefuse("unlearned recipe", p)

	// Find a manufacture recipe matching mission 11 (result 10333270) and verify mission advances
	var m11No uint32
	for no, rec := range bc.DNL.Recipes {
		if rec.ResultID == 10333270 {
			m11No = no
			break
		}
	}
	if m11No > 0 {
		rec := bc.DNL.Recipes[m11No]
		st = w.loadDNLState()
		for itemID, no := range bc.DNL.RecipeItemToNo {
			if no == m11No {
				st.Recipes = append(st.Recipes, itemID)
			}
		}
		for _, m := range rec.Materials {
			if bc.DNL.IsSeal(m.ID) {
				st.SealPoints += m.Count
			} else {
				st.BagItems[m.ID] += m.Count
			}
		}
		st.Missions = []protocol.DNLMission{{ID: 11, Progress: 0, Target: 1, Rewarded: 0}}
		_ = w.saveDNLState(st)
		req := make([]byte, 8)
		binary.LittleEndian.PutUint32(req[0:4], m11No)
		binary.LittleEndian.PutUint32(req[4:8], 1)
		pkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLCraftAction, req)
		if err != nil || pkts[0].Payload[0] != 1 {
			t.Fatalf("manufacture recipe %d failed: pkts=%+v err=%v", m11No, pkts, err)
		}
		if got := w.loadDNLState(); got.Missions[0].Rewarded != 1 {
			t.Fatalf("expected manufacture mission 11 completed, got %+v", got.Missions)
		}
	}

	// 2. CMD 1924: empty harvest refused, unripe harvest refused, overwrite plant refused, double water refused
	emptyHarv := make([]byte, 9)
	emptyHarv[0] = 3
	binary.LittleEndian.PutUint32(emptyHarv[1:5], 0)
	binary.LittleEndian.PutUint32(emptyHarv[5:9], 10332626)
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLFarmCropAction, emptyHarv)
	assertRefuse("empty slot harvest", p)

	st = w.loadDNLState()
	st.BagItems[10332626] = 2
	st.PlayPoints = 50
	_ = w.saveDNLState(st)
	plant0 := make([]byte, 9)
	plant0[0] = 1
	binary.LittleEndian.PutUint32(plant0[1:5], 0)
	binary.LittleEndian.PutUint32(plant0[5:9], 10332626)
	if pkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLFarmCropAction, plant0); err != nil || pkts[0].Payload[0] != 1 {
		t.Fatalf("initial plant failed: pkts=%+v err=%v", pkts, err)
	}
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLFarmCropAction, plant0)
	assertRefuse("overwrite occupied slot", p)

	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLFarmCropAction, emptyHarv)
	assertRefuse("unripe harvest", p)

	water0 := make([]byte, 9)
	water0[0] = 2
	binary.LittleEndian.PutUint32(water0[1:5], 0)
	binary.LittleEndian.PutUint32(water0[5:9], 10332626)
	if pkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLFarmCropAction, water0); err != nil || pkts[0].Payload[0] != 1 {
		t.Fatalf("first water failed: pkts=%+v err=%v", pkts, err)
	}
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLFarmCropAction, water0)
	assertRefuse("double water", p)

	// 3. CMD 1921: max level cap, unique building check, Op=2 missing refused, Op=4 unbuilt refused, (0,0) move
	mkBuild := func(op uint32, cat byte, id, x, y, px, py uint32) []byte {
		b := make([]byte, 37)
		binary.LittleEndian.PutUint32(b[0:4], op)
		b[4] = cat
		binary.LittleEndian.PutUint32(b[17:21], id)
		binary.LittleEndian.PutUint32(b[21:25], x)
		binary.LittleEndian.PutUint32(b[25:29], y)
		binary.LittleEndian.PutUint32(b[29:33], px)
		binary.LittleEndian.PutUint32(b[33:37], py)
		return b
	}
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(4, 2, 7, 5, 5, 0, 0))
	assertRefuse("Op=4 unbuilt building", p)
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(2, 2, 7, 5, 5, 0, 0))
	assertRefuse("Op=2 missing building", p)

	if pkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(1, 2, 1, 0, 0, 0, 0)); err != nil || pkts[0].Payload[0] != 1 {
		t.Fatalf("place house 1 at (0,0) failed: pkts=%+v err=%v", pkts, err)
	}
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(1, 2, 1, 5, 5, 0, 0))
	assertRefuse("duplicate unique building", p)
	// Move from (0,0) -> (3,4) must NOT be misclassified as upgrade
	if pkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(2, 2, 1, 3, 4, 0, 0)); err != nil || pkts[0].Payload[0] != 1 {
		t.Fatalf("move building from (0,0) failed: pkts=%+v err=%v", pkts, err)
	}
	if got := w.loadDNLState(); len(got.Buildings) != 1 || got.Buildings[0].X != 3 || got.Buildings[0].Y != 4 || got.Buildings[0].Level != 1 {
		t.Fatalf("building at (0,0) should move without upgrading, got %+v", got.Buildings)
	}
	// Attempting to upgrade max-level Lv.1 house must be refused
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, mkBuild(2, 2, 1, 3, 4, 0, 0))
	assertRefuse("upgrade beyond max level", p)

	// 4. CMD 1909 out-of-bounds storage slot refused
	oobMove := make([]byte, 10)
	oobMove[0] = 30 // tier 0 only has 24 slots
	binary.LittleEndian.PutUint32(oobMove[1:5], 10332523)
	binary.LittleEndian.PutUint32(oobMove[5:9], 1)
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLProduceAction, oobMove)
	assertRefuse("storage slot out of bounds", p)

	// 5. CMD 1914 zero play points refused
	st = w.loadDNLState()
	st.PlayPoints = 0
	_ = w.saveDNLState(st)
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLFarmHarvest, []byte{1, 2})
	assertRefuse("gather with 0 PP", p)

	// 6. CMD 1926 fishing: Mode=2 without Mode=1 refused, missing rod refused, success advances "fishing" mission
	fCatchNoStart := make([]byte, 24)
	binary.LittleEndian.PutUint32(fCatchNoStart[8:12], 1)
	binary.LittleEndian.PutUint32(fCatchNoStart[20:24], 2)
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLFishingAction, fCatchNoStart)
	assertRefuse("fishing Mode=2 without Mode=1", p)

	st = w.loadDNLState()
	st.PlayPoints = 20
	st.Missions = []protocol.DNLMission{{ID: 18, Progress: 0, Target: 1, Rewarded: 0}}
	_ = w.saveDNLState(st)
	fStart := make([]byte, 24)
	binary.LittleEndian.PutUint32(fStart[8:12], 10332639)
	binary.LittleEndian.PutUint32(fStart[16:20], 10332644)
	binary.LittleEndian.PutUint32(fStart[20:24], 1)
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLFishingAction, fStart)
	assertRefuse("fishing without rod in bag", p)
	// With rod + bait in bag, fishing Mode=1 -> Mode=2 completes mission 18 (kind: "fishing") when matching fish is caught
	st = w.loadDNLState()
	st.BagItems[10332639] = 1
	st.BagItems[10332644] = 1
	origPool := bc.DNL.FishPool
	bc.DNL.FishPool = []uint32{10332595} // mission 18 target fish
	_ = w.saveDNLState(st)
	fsOk, err := w.handleDNLCommand(ctx, protocol.CmdDNLFishingAction, fStart)
	if err != nil || fsOk[0].Payload[0] != 1 {
		t.Fatalf("fishing Mode=1 with rod+bait failed: pkts=%+v err=%v", fsOk, err)
	}
	fCatch := make([]byte, 24)
	binary.LittleEndian.PutUint32(fCatch[8:12], 1)
	binary.LittleEndian.PutUint32(fCatch[12:16], 5)
	binary.LittleEndian.PutUint32(fCatch[20:24], 2)
	fcOk, err := w.handleDNLCommand(ctx, protocol.CmdDNLFishingAction, fCatch)
	bc.DNL.FishPool = origPool
	if err != nil || fcOk[0].Payload[0] != 1 {
		t.Fatalf("fishing Mode=2 failed: pkts=%+v err=%v", fcOk, err)
	}
	if got := w.loadDNLState(); got.Missions[0].Rewarded != 1 {
		t.Fatalf("expected fishing mission 18 completed, got %+v", got.Missions)
	}

	// 7. CMD 1919 prayer buff cycles 390 -> 391 -> 392 -> 390
	st = w.loadDNLState()
	st.SealPoints = 1000
	st.PrayerBuff = 0
	_ = w.saveDNLState(st)
	for _, want := range []uint32{390, 391, 392, 390} {
		pkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLLikeTown, []byte{1})
		if err != nil || pkts[0].Payload[0] != 1 {
			t.Fatalf("prayer failed for want=%d: pkts=%+v err=%v", want, pkts, err)
		}
		if got := w.loadDNLState().PrayerBuff; got != want {
			t.Fatalf("prayer buff mismatch: got=%d want=%d", got, want)
		}
	}

	// 8. CMD 1917 self-like refused, duplicate same-day like gives no extra reward
	selfLike := []byte{1, 10, 0, 1} // b = 10 == w.role.WireID
	p, _ = w.handleDNLCommand(ctx, protocol.CmdDNLVisitAction, selfLike)
	assertRefuse("self like", p)
	peerLike := []byte{1, 20, 0, 1}
	_, _ = w.handleDNLCommand(ctx, protocol.CmdDNLVisitAction, peerLike)
	_, _ = w.handleDNLCommand(ctx, protocol.CmdDNLVisitAction, peerLike)
	if got := w.loadDNLState(); got.BagItems[dnlLikeRewardItem] != 1 {
		t.Fatalf("duplicate like must only reward once, got %d", got.BagItems[dnlLikeRewardItem])
	}

	// 9. CMD 1918 worldHub landmark broadcast & Unregister cleanup
	hub := newWorldHub()
	var peerGot []outboundPacket
	peer := &worldSession{
		account: 2,
		role:    storage.Character{ID: 99, WireID: 20},
		state:   storage.WorldState{Position: storage.WorldPosition{Town: 150, Area: 0}},
		pushPacket: func(kind byte, id uint16, payload []byte) error {
			peerGot = append(peerGot, outboundPacket{Kind: kind, ID: id, Payload: payload})
			return nil
		},
	}
	w.state.Position.Town = 150
	hub.Register(w)
	hub.Register(peer)
	sumReq := make([]byte, 54)
	sumReq[0] = 1
	copy(sumReq[13:], "Party!")
	if _, err := w.handleDNLCommand(ctx, protocol.CmdDNLTownList, sumReq); err != nil {
		t.Fatal(err)
	}
	if !hasPacket(peerGot, 0, protocol.NotiDNLLandmarkList) || !hasPacket(peerGot, 0, protocol.NotiDNLLandmarkState) {
		t.Fatalf("expected Town 150 peer to receive landmark broadcast, got %+v", peerGot)
	}
	hub.Unregister(w)
	if entries, _ := hub.SnapshotDNLLandmarks(); len(entries) != 0 {
		t.Fatalf("expected landmark cleaned up after Unregister, got %+v", entries)
	}

	// 10. dnlInitPackets must NOT migrate booster pouch 10333147 out of Space 0 bag
	saved, _, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, "seed-10333147", "test-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, _ := inventory.ReadBag(cur.State)
		b.Items = append(b.Items, inventory.BagItem{Slot: 80, Template: 10333147, Amount: 1})
		upd, serr := inventory.SaveBag(cur.State, b)
		return upd, json.RawMessage(`{}`), serr
	})
	if err != nil {
		t.Fatal(err)
	}
	saved.WireID = w.role.WireID
	w.role = saved
	_ = w.dnlInitPackets()
	bagAfter, _ := inventory.ReadBag(w.role.State)
	foundBox := false
	for _, it := range bagAfter.Items {
		if it.Template == 10333147 && it.Amount == 1 {
			foundBox = true
		}
	}
	if !foundBox {
		t.Fatalf("booster pouch 10333147 must stay in Space 0 bag, got %+v", bagAfter.Items)
	}
}
