package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func setupAdventureTestEnv(t *testing.T, charLevel byte, advancement byte) (*worldSession, *storage.Store, int64) {
	t.Helper()
	ctx := context.Background()

	charsCat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatalf("load characters catalog: %v", err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatalf("load loot catalog: %v", err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatalf("load bag rules: %v", err)
	}
	progCat, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatalf("load progression catalog: %v", err)
	}
	progRules, err := progression.LoadRules("../../configs/us100/rules.experience.json")
	if err != nil {
		t.Fatalf("load progression rules: %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), "adventure_test.db")
	store, err := storage.Open(ctx, storage.Config{DBPath: dbPath, SkipSeed: true})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(store.Close)
	acctID, err := store.DevelopmentAccount(ctx, "adv_tester")
	if err != nil {
		t.Fatalf("ensure account: %v", err)
	}

	charSvc, err := character.New(store, charsCat, character.Rules{MaxCharacters: 20, InitialLevel: 1})
	if err != nil {
		t.Fatalf("new character service: %v", err)
	}
	prof := charsCat.Professions[0]
	attrs := make(map[string]float32, len(prof.InitialAttributes))
	for k, v := range prof.InitialAttributes {
		attrs[k] = v
	}
	var initExp uint64
	if charLevel > 1 && int(charLevel)-2 < len(progCat.Thresholds) {
		initExp = progCat.Thresholds[int(charLevel)-2]
	}
	st := character.State{
		Level:        charLevel,
		Experience:   initExp,
		Advancement:  advancement,
		Awakening:    2,
		Attributes:   attrs,
		SourcePath:   prof.Path,
		SourceSHA256: prof.RawSHA256,
	}
	rawState, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	bag := inventory.Bag{Version: "ordinary-bag-v1"}
	rawState, err = inventory.SaveBag(rawState, bag)
	if err != nil {
		t.Fatalf("save bag: %v", err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "HeroOne",
		Profession:    0,
		ConfigVersion: charsCat.Source.Checksum,
		State:         rawState,
	}, 20)
	if err != nil {
		t.Fatalf("create character: %v", err)
	}
	role.WireID = 1001

	progSvc := &character.ProgressionService{
		Store:       store,
		Catalog:     progCat,
		Professions: charsCat,
		Rules:       progRules,
	}
	lootSvc := &loot.Service{
		Store:    store,
		Catalog:  lootCat,
		BagRules: bagRules,
	}
	ws := &worldSession{
		account:     acctID,
		role:        role,
		level:       charLevel,
		characters:  charSvc,
		progression: progSvc,
		loot:        lootSvc,
	}
	return ws, store, acctID
}

func TestAdventureProtocolBlobAndPacketLayouts(t *testing.T) {
	o := protocol.AdventureOverview{
		ActorID:     77,
		CreatedDate: 20261129,
		ClubName:    "AradClub",
		ClubLevel:   15,
		ClubExp:     123456789,
		Collection: []protocol.AdventureCollectionEntry{
			{Job: 0, GrowType: 1, Level: 100, CharID: 10, Name: "SlayerA", Awakening: 3},
		},
		Shops: [protocol.AdventureShopSlotCount]protocol.AdventureShopBalance{
			0: {Points: 42, Exp: 7_500_000},
			3: {Points: 350, Exp: 0},
		},
		Purchases: []protocol.AdventureShopPurchase{
			{ItemTemplate: 10327304, BoughtCount: 3},
		},
		GrowthCapsuleExp:     58_457_475 * 2,
		GrowthCapsuleClaimed: 1,
	}

	blob := protocol.EncodeAdventurerInfoBlob(o)
	if len(blob) != protocol.AdventurerInfoBlobSize {
		t.Fatalf("expected blob size 0x%x, got 0x%x", protocol.AdventurerInfoBlobSize, len(blob))
	}
	if got := binary.LittleEndian.Uint32(blob[0x0000:0x0004]); got != 15 {
		t.Fatalf("club level=%d want 15", got)
	}
	if got := binary.LittleEndian.Uint64(blob[0x0008:0x0010]); got != 123456789 {
		t.Fatalf("club exp=%d want 123456789", got)
	}
	if got := binary.LittleEndian.Uint16(blob[0x0044:0x0046]); got != 1 {
		t.Fatalf("collection count=%d want 1", got)
	}
	if got := binary.LittleEndian.Uint32(blob[0x1498:0x149c]); got != 42 {
		t.Fatalf("honor crystals=%d want 42", got)
	}
	if got := binary.LittleEndian.Uint32(blob[0x14b0:0x14b4]); got != 350 {
		t.Fatalf("adventure coins=%d want 350", got)
	}
	if got := binary.LittleEndian.Uint32(blob[0x14c0:0x14c4]); got != 10327304 {
		t.Fatalf("purchase[0].item=%d want 10327304", got)
	}
	if got := binary.LittleEndian.Uint32(blob[0x14c4:0x14c8]); got != 3 {
		t.Fatalf("purchase[0].bought=%d want 3", got)
	}
	if got := binary.LittleEndian.Uint64(blob[0x2500:0x2508]); got != 58_457_475*2 {
		t.Fatalf("capsule exp=%d", got)
	}

	ack := protocol.AdventureOverviewAck(o)
	if ack[0] != 1 {
		t.Fatalf("ACK 1395 result=%d want 1", ack[0])
	}
	// READ_BLOB length sits at offset 1 + 14 = 15.
	blobLen := binary.LittleEndian.Uint32(ack[15:19])
	if blobLen != protocol.AdventurerInfoBlobSize {
		t.Fatalf("ACK 1395 READ_BLOB len=%d want %d (len=0 triggers CMD 217 overflow)", blobLen, protocol.AdventurerInfoBlobSize)
	}

	// Verify NOTI 1337 exact length: 2 (actor) + 4 (blob len) + 40 (blob) + 4 (flags) = 50.
	lvlNoti := protocol.AdventureLevelExpUpdate(77, 15, 100, 1000, 200, 1, [4]byte{})
	if len(lvlNoti) != 50 {
		t.Fatalf("NOTI 1337 len=%d want 50", len(lvlNoti))
	}
	// Verify NOTI 1343 exact length: 4 + 4 + 1 = 9.
	if got := len(protocol.AdventureShopToast(10, 11, 0)); got != 9 {
		t.Fatalf("NOTI 1343 len=%d want 9", got)
	}
	// Verify NOTI 1889 empty squad sync exact length: 2 bytes ({0, 0}).
	if got := protocol.SquadSyncPayload(nil, nil); len(got) != 2 || got[0] != 0 || got[1] != 0 {
		t.Fatalf("NOTI 1889 empty=%x want 0000", got)
	}
}

func TestAdventureOverviewShopBuyClubNameCollectionCapsuleAndDungeonClear(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)

	// 1. Login entry packets push NOTI 1331 + NOTI 1884 and seed Lv.100 hero's Club Level (>= 10).
	entryPkts := adventurePacketsOnEntry(store, acctID, ws.role.WireID, now)
	if len(entryPkts) != 2 || entryPkts[0].ID != protocol.NotiAdventureOverview || entryPkts[1].ID != protocol.NotiAdventureSpecialShop {
		t.Fatalf("unexpected entry packets: %+v", entryPkts)
	}
	st, col, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	if st.ClubLevel < 10 {
		t.Fatalf("expected seeded Lv.100 character to reach Club Level >= 10, got %d", st.ClubLevel)
	}
	if st.HonorCrystals < 50 {
		t.Fatalf("expected seeded Lv.100 character to have >= 50 honor crystals, got %d", st.HonorCrystals)
	}
	if len(col) != 1 || col[0].Name != "HeroOne" || col[0].GrowType != 1 {
		t.Fatalf("unexpected collection: %+v", col)
	}

	// 2. CMD 1395 overview returns non-overflowing ACK 1395 + NOTI 1884.
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureOverview, make([]byte, 16), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || plan[0].ID != protocol.CmdAdventureOverview || len(plan[0].Payload) < protocol.AdventurerInfoBlobSize {
		t.Fatalf("unexpected CMD 1395 plan: len=%d", len(plan))
	}

	// 3. CMD 1430 Club Name set persists and returns ACK 1430 + NOTI 1331.
	nameReq := append([]byte{8, 0, 0, 0}, []byte("MyClubUS")...)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureClubNameSet, nameReq, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || plan[1].ID != protocol.CmdAdventureClubNameSet || plan[1].Payload[0] != 1 {
		t.Fatalf("unexpected CMD 1430 plan: %+v", plan)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, now)
	if st.ClubName != "MyClubUS" {
		t.Fatalf("club name not persisted: %q", st.ClubName)
	}

	// 4. CMD 1406 Shop 0 buy: item 10327304 (min Lv 2, cost 1, max 20) x 2 -> deducts 2 crystals & delivers to bag.
	buyReq := make([]byte, 9)
	buyReq[0] = adventureHonorCrystalShopIdx
	binary.LittleEndian.PutUint32(buyReq[1:5], 10327304)
	binary.LittleEndian.PutUint32(buyReq[5:9], 2)
	prevCrystals := st.HonorCrystals
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureShopBuy, buyReq, now)
	if err != nil {
		t.Fatal(err)
	}
	var sawBuyAck, sawInvUpdate, sawOverview bool
	for _, p := range plan {
		if p.Kind == 1 && p.ID == protocol.CmdAdventureShopBuy && len(p.Payload) == 1 && p.Payload[0] == 1 {
			sawBuyAck = true
		}
		if p.Kind == 0 && p.ID == 14 {
			sawInvUpdate = true
		}
		if p.Kind == 0 && p.ID == protocol.NotiAdventureOverview {
			sawOverview = true
		}
	}
	if !sawBuyAck || !sawInvUpdate || !sawOverview {
		t.Fatalf("missing buy packets: ack=%v inv=%v overview=%v", sawBuyAck, sawInvUpdate, sawOverview)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, now)
	if st.HonorCrystals != prevCrystals-2 || st.Purchases[10327304] != 2 {
		t.Fatalf("shop 0 buy state mismatch: crystals=%d bought=%d", st.HonorCrystals, st.Purchases[10327304])
	}
	bag, err := inventory.ReadBag(ws.role.State)
	if err != nil {
		t.Fatal(err)
	}
	foundItem := false
	for _, item := range bag.Items {
		if item.Template == 10327304 && item.Amount == 2 {
			foundItem = true
		}
	}
	if !foundItem {
		t.Fatalf("purchased item 10327304 x2 not found in bag: %+v", bag.Items)
	}

	// Buying past monthly limit (20) must be refused cleanly.
	binary.LittleEndian.PutUint32(buyReq[5:9], 19)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureShopBuy, buyReq, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 1 || plan[0].Payload[0] != 0 {
		t.Fatalf("expected refusal when exceeding monthly limit, got %+v", plan)
	}

	// 5. Dungeon clear awards Club EXP, Honor Crystal (+toast), Adventure Coins (+toast), and Growth Capsule EXP (Lv 100).
	clearPkts := ws.onAdventureDungeonClear(ctx, 60_000_000, now)
	var sawCrystalToast, sawCoinToast, sawLevelNoti bool
	for _, p := range clearPkts {
		if p.ID == protocol.NotiAdventureShopToast && len(p.Payload) == 9 {
			if p.Payload[8] == adventureHonorCrystalShopIdx {
				sawCrystalToast = true
			}
			if p.Payload[8] == adventureCoinShopIdx {
				sawCoinToast = true
			}
		}
		if p.ID == protocol.NotiAdventureLevelExp {
			sawLevelNoti = true
		}
	}
	if !sawCrystalToast || !sawCoinToast || !sawLevelNoti {
		t.Fatalf("expected crystal toast=%v coin toast=%v level noti=%v", sawCrystalToast, sawCoinToast, sawLevelNoti)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, now)
	if st.AdventureCoins != adventureCoinPerDungeonClear {
		t.Fatalf("coins=%d want %d", st.AdventureCoins, adventureCoinPerDungeonClear)
	}
	if st.GrowthCapsuleExp != 60_000_000 {
		t.Fatalf("capsule exp=%d want 60000000", st.GrowthCapsuleExp)
	}

	// 6. CMD 1491 Growth Capsule claim consumes 1 capsule (58,457,475) and grants 5,000,000 EXP.
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureCapsuleClaim, []byte{1}, now)
	if err != nil {
		t.Fatal(err)
	}
	var sawExp37, sawCapAck bool
	for _, p := range plan {
		if p.Kind == 0 && p.ID == 37 {
			sawExp37 = true
		}
		if p.Kind == 1 && p.ID == protocol.CmdAdventureCapsuleClaim && p.Payload[0] == 1 {
			sawCapAck = true
		}
	}
	if !sawExp37 || !sawCapAck {
		t.Fatalf("expected NOTI 37=%v and ACK 1491=%v", sawExp37, sawCapAck)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, now)
	if st.GrowthCapsuleClaimed != 1 || st.GrowthCapsuleExp != 60_000_000-adventureCapsuleExpPerUnit {
		t.Fatalf("unexpected capsule state after claim: claimed=%d exp=%d", st.GrowthCapsuleClaimed, st.GrowthCapsuleExp)
	}

	// 7. CMD 1468/1469/1470 Collection, CMD 783 Weekly Dungeon config, CMD 1810/1718 Squad.
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureCollectionQuery, []byte{0, 0}, now)
	if err != nil || len(plan) != 1 || plan[0].ID != protocol.CmdAdventureCollectionQuery || plan[0].Payload[0] != 1 {
		t.Fatalf("CMD 1468 failed: err=%v plan=%+v", err, plan)
	}
	updReq := make([]byte, 7)
	updReq[0] = 0
	binary.LittleEndian.PutUint32(updReq[1:5], uint32(ws.role.ID))
	updReq[5] = 2
	updReq[6] = 1
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureCollectionUpdate, updReq, now)
	if err != nil || len(plan) != 2 || plan[1].ID != protocol.CmdAdventureCollectionUpdate || plan[1].Payload[0] != 1 {
		t.Fatalf("CMD 1469 failed: err=%v plan=%+v", err, plan)
	}
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureCollectionClear, []byte{0, 2}, now)
	if err != nil || len(plan) != 2 || plan[1].ID != protocol.CmdAdventureCollectionClear || plan[1].Payload[0] != 1 {
		t.Fatalf("CMD 1470 failed: err=%v plan=%+v", err, plan)
	}

	_, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureWeeklyConfig, []byte{1, 2, 3, 4, 5}, now)
	if err != nil {
		t.Fatalf("CMD 783 failed: %v", err)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, now)
	if st.WeeklyDungeonCols != [5]byte{1, 2, 3, 4, 5} {
		t.Fatalf("weekly cols not saved: %v", st.WeeklyDungeonCols)
	}

	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdSquadQuery, nil, now)
	if err != nil || len(plan) != 2 || plan[1].ID != protocol.NotiSquadSync || len(plan[1].Payload) != 2 {
		t.Fatalf("CMD 1810 failed: err=%v plan=%+v", err, plan)
	}

	// 8. Monthly reset on next month 1st 06:00 clears purchases & adventure coins while preserving honor crystals & club level.
	nextMonth := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	stBeforeReset := st
	stAfterReset, _, err := loadAdventureClub(ctx, store, acctID, nextMonth)
	if err != nil {
		t.Fatal(err)
	}
	if len(stAfterReset.Purchases) != 0 || stAfterReset.AdventureCoins != 0 {
		t.Fatalf("expected monthly reset of purchases & coins, got purchases=%v coins=%d", stAfterReset.Purchases, stAfterReset.AdventureCoins)
	}
	if stAfterReset.HonorCrystals != stBeforeReset.HonorCrystals || stAfterReset.ClubLevel != stBeforeReset.ClubLevel {
		t.Fatalf("monthly reset should preserve honor crystals & club level")
	}
}
