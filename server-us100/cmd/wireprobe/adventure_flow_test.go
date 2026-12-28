package main

import (
	"bytes"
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

	// 1. Login entry packets push all 8-tab restore NOTIs (1331, 1884, 2175, 1969, 1970, 1881, 1882, 1883, 1878, 1879, 1880, 1888, 1889)
	// and seed Lv.100 hero's Club Level (>= 10) + ConsecutiveLoginDays = 1.
	entryPkts := adventurePacketsOnEntry(store, acctID, ws.role.WireID, now)
	if len(entryPkts) != 13 ||
		entryPkts[0].ID != protocol.NotiAdventureOverview ||
		entryPkts[1].ID != protocol.NotiAdventureSpecialShop ||
		entryPkts[2].ID != protocol.NotiAdventureAchievements ||
		entryPkts[3].ID != protocol.NotiAradAdventureBoard ||
		entryPkts[4].ID != protocol.NotiAradAdventureMercs ||
		entryPkts[5].ID != protocol.NotiAradAdventureRegions ||
		entryPkts[6].ID != protocol.NotiAradAdventureMercList ||
		entryPkts[7].ID != protocol.NotiAradAdventureSummonInfo ||
		entryPkts[8].ID != protocol.NotiAradAdventureAbilities ||
		entryPkts[9].ID != protocol.NotiAradAdventurePresets ||
		entryPkts[10].ID != protocol.NotiAradAdventureCharList ||
		entryPkts[11].ID != protocol.NotiSquadClear ||
		entryPkts[12].ID != protocol.NotiSquadSync {
		t.Fatalf("unexpected entry packets: %+v", entryPkts)
	}
	if len(entryPkts[8].Payload) != 12 {
		t.Fatalf("NOTI 1878 len=%d want 12", len(entryPkts[8].Payload))
	}
	if availPts := binary.LittleEndian.Uint32(entryPkts[8].Payload[0:4]); availPts < 10 {
		t.Fatalf("NOTI 1878 availPts=%d want >= 10", availPts)
	}
	if wantPresetLen := 4 + 5*protocol.AradAdventurePresetSize; len(entryPkts[9].Payload) != wantPresetLen || binary.LittleEndian.Uint32(entryPkts[9].Payload[0:4]) != 5 {
		t.Fatalf("NOTI 1879 len=%d count=%d want len=%d count=5", len(entryPkts[9].Payload), binary.LittleEndian.Uint32(entryPkts[9].Payload[0:4]), wantPresetLen)
	}
	if wantCharListLen := 8 + protocol.AradAdventureMercRecordSize; len(entryPkts[10].Payload) != wantCharListLen || binary.LittleEndian.Uint32(entryPkts[10].Payload[4:8]) != 1 {
		t.Fatalf("NOTI 1880 len=%d want %d (1 HeroOne char)", len(entryPkts[10].Payload), wantCharListLen)
	}
	charRec := entryPkts[10].Payload[8:]
	if charRec[0] != 1 || binary.LittleEndian.Uint32(charRec[1:5]) == 0 || binary.LittleEndian.Uint32(charRec[5:9]) != 0 || charRec[0x2c] != 1 || binary.LittleEndian.Uint32(charRec[0x35:0x39]) == 0 {
		t.Fatalf("unexpected NOTI 1880 record: server=%d charID=%d mercUID=%d grow=%d power=%d",
			charRec[0], binary.LittleEndian.Uint32(charRec[1:5]), binary.LittleEndian.Uint32(charRec[5:9]),
			charRec[0x2c], binary.LittleEndian.Uint32(charRec[0x35:0x39]))
	}
	wantRegionsLen := 20 + 8*protocol.AradAdventureRegionRecordSize
	if len(entryPkts[5].Payload) != wantRegionsLen {
		t.Fatalf("NOTI 1881 len=%d want %d", len(entryPkts[5].Payload), wantRegionsLen)
	}
	if limitRegion := binary.LittleEndian.Uint32(entryPkts[5].Payload[0:4]); limitRegion != 1 {
		t.Fatalf("NOTI 1881 limitRegionID=%d want 1", limitRegion)
	}
	if normalOpen := binary.LittleEndian.Uint32(entryPkts[5].Payload[8:12]); normalOpen != 1 {
		t.Fatalf("NOTI 1881 normalOpenRegionID=%d want 1", normalOpen)
	}
	if hardOpen := binary.LittleEndian.Uint32(entryPkts[5].Payload[12:16]); hardOpen != 0 {
		t.Fatalf("NOTI 1881 hardOpenRegionID=%d want 0", hardOpen)
	}
	if regionCount := binary.LittleEndian.Uint32(entryPkts[5].Payload[16:20]); regionCount != 8 {
		t.Fatalf("NOTI 1881 regionCount=%d want 8", regionCount)
	}
	for r := uint32(1); r <= 8; r++ {
		off := 20 + int(r-1)*protocol.AradAdventureRegionRecordSize
		if gotID := binary.LittleEndian.Uint32(entryPkts[5].Payload[off : off+4]); gotID != r {
			t.Fatalf("NOTI 1881 region[%d].ID=%d want %d", r-1, gotID, r)
		}
		t0, t1, t2 := entryPkts[5].Payload[off+12], entryPkts[5].Payload[off+13], entryPkts[5].Payload[off+14]
		if t0 < 1 || t0 > 14 || t1 < 15 || t1 > 19 || t2 < 20 || t2 > 23 {
			t.Fatalf("NOTI 1881 region[%d] invalid PVF traits (%d,%d,%d)", r, t0, t1, t2)
		}
	}
	if len(entryPkts[3].Payload) != 4+protocol.AradAdventureBoardSize {
		t.Fatalf("NOTI 1969 len=%d want %d", len(entryPkts[3].Payload), 4+protocol.AradAdventureBoardSize)
	}
	if len(entryPkts[4].Payload) != protocol.AradAdventureMercsSize {
		t.Fatalf("NOTI 1970 len=%d want %d", len(entryPkts[4].Payload), protocol.AradAdventureMercsSize)
	}
	st, col, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	if st.ClubLevel < 10 {
		t.Fatalf("expected seeded Lv.100 character to reach Club Level >= 10, got %d", st.ClubLevel)
	}
	if st.ConsecutiveLoginDays != 1 {
		t.Fatalf("expected ConsecutiveLoginDays=1 on first login, got %d", st.ConsecutiveLoginDays)
	}
	if st.HonorCrystals < 50 {
		t.Fatalf("expected seeded Lv.100 character to have >= 50 honor crystals, got %d", st.HonorCrystals)
	}
	if len(col) != 1 || col[0].Name != "HeroOne" || col[0].GrowType != 1 {
		t.Fatalf("unexpected collection: %+v", col)
	}

	// 2. CMD 1395 overview returns zero-overflow ACK 1395 (with Achievements trailer) + NOTI 1884 + NOTI 2175.
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureOverview, make([]byte, 16), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 3 || plan[0].ID != protocol.CmdAdventureOverview || plan[2].ID != protocol.NotiAdventureAchievements {
		t.Fatalf("unexpected CMD 1395 plan: len=%d", len(plan))
	}
	// Verify ACK 1395 exact length: 1 + len(NOTI 1331) + len(NOTI 2175) (zero CMD 217 overflow).
	wantAck1395Len := 1 + len(entryPkts[0].Payload) + len(entryPkts[2].Payload)
	if len(plan[0].Payload) != wantAck1395Len {
		t.Fatalf("ACK 1395 len=%d want %d (must include Achievements trailer for 0x141fa3c95)", len(plan[0].Payload), wantAck1395Len)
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

	// 6. CMD 1491 Growth Capsule claim refuses Lv.100 characters (preserves capsules & EXP).
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureCapsuleClaim, []byte{1}, now)
	if err != nil {
		t.Fatal(err)
	}
	var sawExp37, sawCapRefused bool
	for _, p := range plan {
		if p.Kind == 0 && p.ID == 37 {
			sawExp37 = true
		}
		if p.Kind == 1 && p.ID == protocol.CmdAdventureCapsuleClaim && p.Payload[0] == 0 {
			sawCapRefused = true
		}
	}
	if sawExp37 || !sawCapRefused {
		t.Fatalf("expected NOTI 37=%v (want false) and ACK 1491 refused=%v (want true)", sawExp37, sawCapRefused)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, now)
	if st.GrowthCapsuleClaimed != 0 || st.GrowthCapsuleExp != 60_000_000 {
		t.Fatalf("unexpected capsule state after Lv.100 refusal: claimed=%d exp=%d", st.GrowthCapsuleClaimed, st.GrowthCapsuleExp)
	}

	// 7. CMD 1468/1469/1470 Collection, CMD 783 Weekly Dungeon config, CMD 1810/1718 Squad.
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureCollectionQuery, []byte{0, 0x21}, now)
	if err != nil || len(plan) != 1 || plan[0].ID != protocol.CmdAdventureCollectionQuery || len(plan[0].Payload) != 56 || plan[0].Payload[0] != 1 || plan[0].Payload[3] != 1 {
		t.Fatalf("CMD 1468 failed: err=%v plan=%+v", err, plan)
	}
	updReq := make([]byte, 7)
	updReq[0] = aradAdventureServerID(ws)
	binary.LittleEndian.PutUint32(updReq[1:5], uint32(ws.role.ID))
	updReq[5] = 0
	updReq[6] = 0x21
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureCollectionUpdate, updReq, now)
	if err != nil || len(plan) != 1 || plan[0].ID != protocol.CmdAdventureCollectionUpdate || plan[0].Payload[0] != 1 {
		t.Fatalf("CMD 1469 failed: err=%v plan=%+v", err, plan)
	}
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureCollectionClear, []byte{0, 0x21}, now)
	if err != nil || len(plan) != 1 || plan[0].ID != protocol.CmdAdventureCollectionClear || plan[0].Payload[0] != 1 {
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
	if err != nil || len(plan) != 3 || plan[1].ID != protocol.NotiSquadClear || plan[2].ID != protocol.NotiSquadSync || len(plan[2].Payload) != 2 {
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

func TestAdventureAllEightModulesDeepFunctionality(t *testing.T) {
	ctx := context.Background()
	day1 := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)

	// --- Tab 1: Basic Info (Consecutive Login Days + Content Mastery + Zero-Overflow ACK 1395) ---
	st, _, err := loadAdventureClub(ctx, store, acctID, day1)
	if err != nil {
		t.Fatal(err)
	}
	if st.ConsecutiveLoginDays != 1 {
		t.Fatalf("day1 login days=%d want 1", st.ConsecutiveLoginDays)
	}
	// Next day increments consecutive login streak to 2.
	day2 := day1.AddDate(0, 0, 1)
	st, _, err = loadAdventureClub(ctx, store, acctID, day2)
	if err != nil {
		t.Fatal(err)
	}
	if st.ConsecutiveLoginDays != 2 {
		t.Fatalf("day2 login days=%d want 2", st.ConsecutiveLoginDays)
	}
	// Dungeon clear increments ContentMastery[0] & weekly clear counter & populates HonorRankID.
	clearPkts := ws.onAdventureDungeonClear(ctx, 20_000_000, day2)
	var sawAchUpdate bool
	for _, p := range clearPkts {
		if p.ID == protocol.NotiAdventureAchievements {
			sawAchUpdate = true
		}
	}
	if !sawAchUpdate {
		t.Fatalf("expected NOTI 2175 achievement update on dungeon clear")
	}
	st, col, _ := loadAdventureClub(ctx, store, acctID, day2)
	if st.ContentMastery[0] != 1 {
		t.Fatalf("ContentMastery[0]=%d want 1", st.ContentMastery[0])
	}
	ov := buildAdventureOverviewPayload(store, acctID, ws.role.WireID, aradAdventureServerID(ws), st, col, day2)
	blob := protocol.EncodeAdventurerInfoBlob(ov)
	if got := binary.LittleEndian.Uint32(blob[0x0010:0x0014]); got != 1 {
		t.Fatalf("AdventurerInfo+0x10 (Optimal Clears)=%d want 1", got)
	}
	if got := binary.LittleEndian.Uint32(blob[0x0014:0x0018]); got != 2 {
		t.Fatalf("AdventurerInfo+0x14 (Consecutive Login Days)=%d want 2", got)
	}
	if ov.HonorRankID == 0 {
		t.Fatalf("expected non-zero HonorRankID after dungeon clear mastery")
	}

	// --- Tab 3: Achievements (CMD 1982 claim + CMD 1983 Main Challenge pin + NOTI 2175) ---
	pinReq := make([]byte, 4)
	binary.LittleEndian.PutUint32(pinReq, explorerJobLevelFirst)
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureMainChallengeSet, pinReq, day2)
	if err != nil || len(plan) != 2 || plan[1].ID != protocol.CmdAdventureMainChallengeSet || len(plan[1].Payload) != 5 {
		t.Fatalf("CMD 1983 failed: err=%v plan=%+v", err, plan)
	}
	if got := binary.LittleEndian.Uint32(plan[1].Payload[1:5]); got != explorerJobLevelFirst {
		t.Fatalf("ACK 1983 mainChallengeID=%d want %d", got, explorerJobLevelFirst)
	}

	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureAchievementClaim, explorerClaimRequest(2, explorerJobLevelFirst), day2)
	if err != nil || len(plan) == 0 || plan[0].ID != protocol.CmdAdventureAchievementClaim || plan[0].Payload[0] != 1 {
		t.Fatalf("CMD 1982 did not claim Lv.100 Slayer achievement: err=%v plan=%+v", err, plan)
	}
	claims, err := store.ExplorerAchievementClaims(acctID)
	if err != nil || claims.Objectives[explorerJobLevelFirst] != 9 || explorerPoints(claims) != 111 {
		t.Fatalf("achievement tier/points not persisted: claims=%+v err=%v", claims, err)
	}
	after, _, err := loadAdventureClub(ctx, store, acctID, day2)
	if err != nil || after.MainChallengeID != explorerJobLevelFirst || after.AdventureCoins != st.AdventureCoins {
		t.Fatalf("claim altered pinned challenge or adventure coins: %+v err=%v", after, err)
	}

	// --- Tab 5: Arad Adventure 2020 (CMD 1833 Dispatch -> Timer Complete -> CMD 1835 Claim + Battle + Legacy) ---
	dispatchReq := make([]byte, protocol.AradAdventureSubjugDispatchSize)
	binary.LittleEndian.PutUint32(dispatchReq[0:4], 1)     // Oculus conquer tab 1
	binary.LittleEndian.PutUint32(dispatchReq[4:8], 30001) // Dungeon 30001
	binary.LittleEndian.PutUint32(dispatchReq[8:12], 1)    // Party member kind=character
	binary.LittleEndian.PutUint32(dispatchReq[12:16], uint32(ws.role.ID))
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugDispatch, dispatchReq, day2)
	if err != nil || len(plan) != 3 || plan[0].ID != protocol.NotiAradAdventureBoard || len(plan[0].Payload) != 4+protocol.AradAdventureBoardSize || plan[2].ID != protocol.CmdAradAdventureSubjugDispatch || plan[2].Payload[0] != 1 {
		t.Fatalf("CMD 1833 dispatch failed: err=%v plan=%+v", err, plan)
	}
	// Advance 90 seconds so slot transitions from state=1 (running) to state=2 (claimable).
	later := day2.Add(90 * time.Second)
	st, _, _ = loadAdventureClub(ctx, store, acctID, later)
	if st.AradTabs[0].Slots[0].State != 2 {
		t.Fatalf("expected Arad slot 0 (30001) to auto-complete to State=2, got %d", st.AradTabs[0].Slots[0].State)
	}
	claimSubjReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(claimSubjReq[0:4], 1)
	binary.LittleEndian.PutUint32(claimSubjReq[4:8], 30001)
	coinsBeforeSubj := st.AdventureCoins
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugClaim, claimSubjReq, later)
	if err != nil {
		t.Fatalf("CMD 1835 claim failed: %v", err)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, later)
	if st.AdventureCoins != coinsBeforeSubj+aradAdventureSubjugCoins || st.AradTabs[0].Slots[0].State != 0 || st.AradTabs[0].Slots[0].ClearCount != 1 || st.AradTotalRuns != 1 {
		t.Fatalf("unexpected Arad subjug claim state: coins=%d state=%d clears=%d runs=%d", st.AdventureCoins, st.AradTabs[0].Slots[0].State, st.AradTabs[0].Slots[0].ClearCount, st.AradTotalRuns)
	}
	// Battle claim (CMD 1794) requires an active battle from CMD 1793, returns exact 19-byte ACK 1794, and awards Adventure Coins.
	battleStartReq := make([]byte, 12)
	binary.LittleEndian.PutUint32(battleStartReq[0:4], 1)
	binary.LittleEndian.PutUint32(battleStartReq[4:8], 1)
	if _, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureBattleStart, battleStartReq, later); err != nil {
		t.Fatalf("CMD 1793 failed: %v", err)
	}
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureBattleClaim, []byte{1, 0, 0, 0}, later)
	if err != nil {
		t.Fatalf("CMD 1794 failed: %v", err)
	}
	lastPkt := plan[len(plan)-1]
	if lastPkt.ID != protocol.CmdAradAdventureBattleClaim || len(lastPkt.Payload) != 19 || lastPkt.Payload[0] != 1 {
		t.Fatalf("unexpected ACK 1794: id=%d len=%d", lastPkt.ID, len(lastPkt.Payload))
	}
	// Legacy Expedition CMD 1452 succeeds (no longer refused) and CMD 1453 awards coins.
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureExpeditionSet, []byte{1}, later)
	if err != nil || len(plan) != 1 || plan[0].Payload[0] != 1 {
		t.Fatalf("CMD 1452 should succeed, got err=%v plan=%+v", err, plan)
	}

	// --- Tab 6: Special Shop (CMD 1803 buy with Adventure Coins -> CMD 1804 dismiss/close) ---
	specBuyReq := make([]byte, 4)
	binary.LittleEndian.PutUint32(specBuyReq, 10327304) // cost 50 Adventure Coins
	st, _, _ = loadAdventureClub(ctx, store, acctID, later)
	coinsBeforeSpec := st.AdventureCoins
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureSpecialShopBuy, specBuyReq, later)
	if err != nil {
		t.Fatalf("CMD 1803 failed: %v", err)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, later)
	if st.AdventureCoins != coinsBeforeSpec-50 || st.SpecialShopPurchases[10327304] != 1 {
		t.Fatalf("special shop buy mismatch: coins=%d bought=%d", st.AdventureCoins, st.SpecialShopPurchases[10327304])
	}
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureSpecialShopQuery, nil, later)
	if err != nil || len(plan) != 2 || plan[1].ID != protocol.NotiAdventureSpecialShop || binary.LittleEndian.Uint32(plan[1].Payload[0:4]) != 0 {
		t.Fatalf("CMD 1804 dismiss failed: err=%v plan=%+v", err, plan)
	}

	// --- Tab 7: Weekly Dungeon Info (CMD 782 Char Order + Weekly Thursday Reset) ---
	orderReq := []byte{1, 0, 1, 7, 0, 0, 0}
	orderReq = append(orderReq, []byte("HeroOne")...)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureCharOrder, orderReq, later)
	if err != nil || len(plan) != 1 || plan[0].Payload[0] != 1 {
		t.Fatalf("CMD 782 failed: err=%v plan=%+v", err, plan)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, later)
	if len(st.CharOrder) != 1 || st.CharOrder[0] != "HeroOne" {
		t.Fatalf("char order not persisted: %v", st.CharOrder)
	}
	// Next Thursday 06:00 resets weekly clears.
	nextThu := time.Date(2026, 12, 3, 6, 0, 0, 0, time.UTC)
	stNextWeek, _, _ := loadAdventureClub(ctx, store, acctID, nextThu)
	if len(stNextWeek.WeeklyClears) != 0 {
		t.Fatalf("expected weekly clears reset on Thursday 06:00, got %v", stNextWeek.WeeklyClears)
	}

	// --- Tab 8: Elite Characters / Squad (CMD 1718 decode/persist + CMD 1810 real NOTI 1889 sync) ---
	squadBlob := make([]byte, protocol.SquadSaveBlobSize)
	// Slot 0: Account character index 0 (in-range for single-character account)
	squadBlob[0x10] = 0
	binary.LittleEndian.PutUint32(squadBlob[0x27:0x2b], 0)
	// Slot 1: APC ID 11
	squadBlob[0x11] = 1
	binary.LittleEndian.PutUint32(squadBlob[0x1b:0x1f], 11)
	binary.LittleEndian.PutUint32(squadBlob[0x2b:0x2f], 0xFFFFFFFF)
	// Slot 2: Empty
	squadBlob[0x12] = 0
	binary.LittleEndian.PutUint32(squadBlob[0x2f:0x33], 0xFFFFFFFF)

	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdSquadSave, squadBlob, later)
	if err != nil || len(plan) != 3 || plan[2].ID != protocol.NotiSquadSync {
		t.Fatalf("CMD 1718 failed: err=%v plan=%+v", err, plan)
	}
	// Verify NOTI 1889 payload carries 1 char slot (idx=0, type=1) and 1 APC slot (idx=11, type=2):
	// [01, 00, 01, 00, 01, 0b, 02, 00] (8 bytes).
	wantSync := []byte{1, 0, 1, 0, 1, 11, 2, 0}
	if string(plan[2].Payload) != string(wantSync) {
		t.Fatalf("NOTI 1889 payload=%x want %x", plan[2].Payload, wantSync)
	}
	// Verify CMD 1810 query returns the persisted squad slots.
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdSquadQuery, nil, later)
	if err != nil || len(plan) != 3 || string(plan[2].Payload) != string(wantSync) {
		t.Fatalf("CMD 1810 persisted sync mismatch: err=%v payload=%x", err, plan[2].Payload)
	}
}

func TestAradAdventureMercSummon(t *testing.T) {
	ctx := context.Background()
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	now := time.Date(2026, 11, 29, 7, 3, 0, 0, time.UTC)

	findPkt := func(plan []outboundPacket, kind byte, id uint16) (outboundPacket, bool) {
		for _, p := range plan {
			if p.Kind == kind && p.ID == id {
				return p, true
			}
		}
		return outboundPacket{}, false
	}

	// 1. Live-capture free first-time 10+1 gem summon:
	// CMD 1801 payload 01000000000000000000000000000000 (Blowfish 16B padded, summonType=1).
	freeReq := make([]byte, 16)
	binary.LittleEndian.PutUint32(freeReq[0:4], protocol.AradMercSummonRuby10)
	plan, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureAction1, []byte("live-free-10"), freeReq, now)
	if err != nil {
		t.Fatalf("free 10+1 summon error: %v", err)
	}
	ack, ok := findPkt(plan, 1, protocol.CmdAradAdventureAction1)
	if !ok {
		t.Fatalf("missing ACK 1801 in plan: %+v", plan)
	}
	if len(ack.Payload) != 1+4+11*17 || ack.Payload[0] != 1 {
		t.Fatalf("unexpected ACK 1801 payload: len=%d first=%d want=%d", len(ack.Payload), ack.Payload[0], 1+4+11*17)
	}
	if cnt := binary.LittleEndian.Uint32(ack.Payload[1:5]); cnt != 11 {
		t.Fatalf("expected 11 summon results, got %d", cnt)
	}
	infoPkt, ok := findPkt(plan, 0, protocol.NotiAradAdventureSummonInfo)
	if !ok || len(infoPkt.Payload) != 11 || infoPkt.Payload[8] != 1 || infoPkt.Payload[9] != 1 {
		t.Fatalf("expected NOTI 1883 with tutorialDone=1 and firstFreeUsed=1, got ok=%v payload=%x", ok, infoPkt.Payload)
	}
	idxOf := func(plan []outboundPacket, kind byte, id uint16) int {
		for i, p := range plan {
			if p.Kind == kind && p.ID == id {
				return i
			}
		}
		return -1
	}
	regIdx := idxOf(plan, 0, protocol.NotiAradAdventureRegions)
	listIdx := idxOf(plan, 0, protocol.NotiAradAdventureMercList)
	if regIdx < 0 || listIdx < 0 || regIdx >= listIdx {
		t.Fatalf("expected NOTI 1881 before NOTI 1882 on CMD 1801, got regIdx=%d listIdx=%d", regIdx, listIdx)
	}
	listPkt, ok := findPkt(plan, 0, protocol.NotiAradAdventureMercList)
	if !ok || len(listPkt.Payload) < 8+protocol.AradAdventureMercRecordSize {
		t.Fatalf("expected NOTI 1882 with summoned mercs, got ok=%v len=%d", ok, len(listPkt.Payload))
	}

	// Entry restore must also emit persisted NOTI 1882 and NOTI 1883.
	entryPkts := adventurePacketsOnEntry(store, acctID, ws.role.WireID, now)
	entryInfo, ok := findPkt(entryPkts, 0, protocol.NotiAradAdventureSummonInfo)
	if !ok || len(entryInfo.Payload) != 11 || entryInfo.Payload[8] != 1 || entryInfo.Payload[9] != 1 {
		t.Fatalf("entry restore missing NOTI 1883 tutorialDone=1 & firstFreeUsed=1: ok=%v payload=%x", ok, entryInfo.Payload)
	}
	entryList, ok := findPkt(entryPkts, 0, protocol.NotiAradAdventureMercList)
	if !ok || binary.LittleEndian.Uint32(entryList.Payload[4:8]) == 0 {
		t.Fatalf("entry restore missing persisted mercs in NOTI 1882: ok=%v", ok)
	}

	// Second click of ruby_10 with 0 Gems/Tickets must be refused with 0x010f (insufficient).
	plan, _, err = ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureAction1, []byte("second-free-10"), freeReq, now.Add(time.Second))
	if err != nil {
		t.Fatalf("second ruby_10 returned unexpected err: %v", err)
	}
	ack, ok = findPkt(plan, 1, protocol.CmdAradAdventureAction1)
	if !ok || len(ack.Payload) != 3 || ack.Payload[0] != 0 || binary.LittleEndian.Uint16(ack.Payload[1:3]) != protocol.AradMercSummonErrInsufficient {
		t.Fatalf("expected refusal 0x010f, got %x", ack.Payload)
	}

	// 2. Gold 10+1 summon (summonType=2): requires 100,000 Gold, enforces weekly limit 1.
	goldReq := make([]byte, 16)
	binary.LittleEndian.PutUint32(goldReq[0:4], protocol.AradMercSummonGold10)
	plan, _, err = ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureAction1, []byte("gold-short"), goldReq, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("short gold summon err: %v", err)
	}
	if ack, _ := findPkt(plan, 1, protocol.CmdAradAdventureAction1); len(ack.Payload) != 3 || binary.LittleEndian.Uint16(ack.Payload[1:3]) != protocol.AradMercSummonErrInsufficient {
		t.Fatalf("expected insufficient gold refusal 0x010f, got %x", ack.Payload)
	}

	// Seed 500,000 Gold, 3 Summon Tickets (10316385), and 15 Adventure Rubies (10316361).
	savedChar, _, err := store.CommitCharacterEvent(ctx, acctID, ws.role.ID, ws.role.ConfigVersion, "seed-summon-currency", "test_seed", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		b.Gold = 500_000
		b.Items = append(b.Items,
			inventory.BagItem{Slot: 16, Template: 10316385, Amount: 3},
			inventory.BagItem{Slot: 17, Template: 10316361, Amount: 15},
		)
		ns, err := inventory.SaveBag(current.State, b)
		return ns, json.RawMessage(`{}`), err
	})
	if err != nil {
		t.Fatalf("commit seed currency: %v", err)
	}
	savedChar.WireID = ws.role.WireID
	ws.role = savedChar

	// Space 0x2a restore must report both Rubies (10316361=15) and Tickets (10316385=3).
	// 10316361 = 0x009d6a29 (actually 10316361 = 0x009d6a49 LE [49 6a 9d 00]), 10316385 = 0x009d6a61 LE [61 6a 9d 00].
	var rubyLE, ticketLE [4]byte
	binary.LittleEndian.PutUint32(rubyLE[:], 10316361)
	binary.LittleEndian.PutUint32(ticketLE[:], 10316385)
	if djRestore, err := danjiSpaceRestorePayload(ws.role.State); err != nil || !bytes.Contains(djRestore, rubyLE[:]) || !bytes.Contains(djRestore, ticketLE[:]) {
		t.Fatalf("expected Space 0x2a to mirror ruby (10316361) & ticket (10316385): err=%v len=%d", err, len(djRestore))
	}

	plan, _, err = ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureAction1, []byte("gold-ok"), goldReq, now.Add(3*time.Second))
	if err != nil {
		t.Fatalf("gold 10+1 summon error: %v", err)
	}
	if ack, ok := findPkt(plan, 1, protocol.CmdAradAdventureAction1); !ok || len(ack.Payload) != 1+4+11*17 || ack.Payload[0] != 1 {
		t.Fatalf("expected 11-entry gold summon ACK, got ok=%v len=%d", ok, len(ack.Payload))
	}
	afterGoldBag, _ := inventory.ReadBag(ws.role.State)
	if afterGoldBag.Gold != 400_000 {
		t.Fatalf("expected Gold 400000 after 100000 deduction, got %d", afterGoldBag.Gold)
	}
	if invPkt, ok := findPkt(plan, 0, 14); !ok || len(invPkt.Payload) == 0 {
		t.Fatalf("expected NOTI 14 gold update packet")
	}

	// Second gold summon same week must fail with weekly limit 0x00f6.
	plan, _, err = ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureAction1, []byte("gold-limit"), goldReq, now.Add(4*time.Second))
	if err != nil {
		t.Fatalf("second gold summon err: %v", err)
	}
	if ack, _ := findPkt(plan, 1, protocol.CmdAradAdventureAction1); len(ack.Payload) != 3 || binary.LittleEndian.Uint16(ack.Payload[1:3]) != protocol.AradMercSummonErrWeeklyLimit {
		t.Fatalf("expected weekly limit refusal 0x00f6, got %x", ack.Payload)
	}

	// 3. Ruby 1x (summonType=0) consumes Ticket first (3 -> 2), leaving Rubies at 15.
	ruby1Req := make([]byte, 16)
	binary.LittleEndian.PutUint32(ruby1Req[0:4], protocol.AradMercSummonRuby1)
	plan, _, err = ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureAction1, []byte("ruby-1-ticket"), ruby1Req, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("ruby_1 ticket summon err: %v", err)
	}
	if ack, ok := findPkt(plan, 1, protocol.CmdAradAdventureAction1); !ok || len(ack.Payload) != 1+4+17 || ack.Payload[0] != 1 {
		t.Fatalf("expected 22-byte ruby_1 ACK, got ok=%v len=%d", ok, len(ack.Payload))
	}
	afterTicketAcct2A, _ := store.AccountSpace2A(acctID)
	if got := afterTicketAcct2A[10316385]; got != 2 {
		t.Fatalf("expected 2 tickets remaining, got %d", got)
	}
	if got := afterTicketAcct2A[10316361]; got != 15 {
		t.Fatalf("expected 15 rubies untouched when ticket available, got %d", got)
	}

	// 4. Paid Ruby 10+1 (tickets only has 2 < 10 -> consumes 10 Rubies: 15 -> 5).
	plan, _, err = ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureAction1, []byte("ruby-10-paid"), freeReq, now.Add(6*time.Second))
	if err != nil {
		t.Fatalf("paid ruby_10 summon err: %v", err)
	}
	if ack, ok := findPkt(plan, 1, protocol.CmdAradAdventureAction1); !ok || len(ack.Payload) != 1+4+11*17 || ack.Payload[0] != 1 {
		t.Fatalf("expected 192-byte ruby_10 ACK, got ok=%v len=%d", ok, len(ack.Payload))
	}
	afterRubyAcct2A, _ := store.AccountSpace2A(acctID)
	if got := afterRubyAcct2A[10316361]; got != 5 {
		t.Fatalf("expected 5 rubies remaining, got %d", got)
	}

	// 5. CMD 1805 (tab open / reward claim) must emit NOTI 1881 before NOTI 1969 and keep ACK 1805 last.
	claimPlan, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureRewardClaim, []byte("tab-open-1805"), nil, now.Add(7*time.Second))
	if err != nil {
		t.Fatalf("CMD 1805 err: %v", err)
	}
	claimRegIdx := idxOf(claimPlan, 0, protocol.NotiAradAdventureRegions)
	claimBoardIdx := idxOf(claimPlan, 0, protocol.NotiAradAdventureBoard)
	if claimRegIdx < 0 || claimBoardIdx < 0 || claimRegIdx >= claimBoardIdx {
		t.Fatalf("expected NOTI 1881 before NOTI 1969 on CMD 1805, got regIdx=%d boardIdx=%d", claimRegIdx, claimBoardIdx)
	}
	claimInfo, ok := findPkt(claimPlan, 0, protocol.NotiAradAdventureSummonInfo)
	if !ok || len(claimInfo.Payload) != 11 || claimInfo.Payload[8] != 1 || claimInfo.Payload[9] != 1 {
		t.Fatalf("expected NOTI 1883 with tutorialDone=1 and firstFreeUsed=1 on CMD 1805, got ok=%v payload=%x", ok, claimInfo.Payload)
	}
	if last := claimPlan[len(claimPlan)-1]; last.Kind != 1 || last.ID != protocol.CmdAradAdventureRewardClaim {
		t.Fatalf("expected ACK 1805 last, got %+v", last)
	}
}

func TestAradAdventureSubjugationLimitedDungeonAndGabrielFlows(t *testing.T) {
	ctx := context.Background()
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)

	findPkt := func(plan []outboundPacket, kind byte, id uint16) (outboundPacket, bool) {
		for _, p := range plan {
			if p.Kind == kind && p.ID == id {
				return p, true
			}
		}
		return outboundPacket{}, false
	}

	// 1. Fresh entry packets: activeTab=0 (both regions unlocked), Oculus 30001..30007, Exile 30008..30014,
	//    NOTI 1970 usedCount=0, NOTI 1881 limitDailyCleared=0, NOTI 1884 enabled=1 with real Costs.
	entryPkts := adventurePacketsOnEntry(store, acctID, ws.role.WireID, now)
	board, ok := findPkt(entryPkts, 0, protocol.NotiAradAdventureBoard)
	if !ok || binary.LittleEndian.Uint32(board.Payload[0:4]) != 0 {
		t.Fatalf("NOTI 1969 activeTab=%d (ok=%v) want 0", binary.LittleEndian.Uint32(board.Payload[0:4]), ok)
	}
	if dgn0 := binary.LittleEndian.Uint32(board.Payload[4+0x10 : 4+0x14]); dgn0 != 30001 {
		t.Fatalf("Oculus slot 0 AreaID=%d want 30001", dgn0)
	}
	if dgnExile := binary.LittleEndian.Uint32(board.Payload[4+protocol.AradAdventureTabSize+0x10 : 4+protocol.AradAdventureTabSize+0x14]); dgnExile != 30008 {
		t.Fatalf("Exile slot 0 AreaID=%d want 30008", dgnExile)
	}
	mercs, ok := findPkt(entryPkts, 0, protocol.NotiAradAdventureMercs)
	if !ok || binary.LittleEndian.Uint32(mercs.Payload[0:4]) != 30001 || binary.LittleEndian.Uint32(mercs.Payload[4:8]) != 0 {
		t.Fatalf("NOTI 1970 should report 0 used for 30001, got (%d,%d)", binary.LittleEndian.Uint32(mercs.Payload[0:4]), binary.LittleEndian.Uint32(mercs.Payload[4:8]))
	}
	shop, ok := findPkt(entryPkts, 0, protocol.NotiAdventureSpecialShop)
	if !ok || binary.LittleEndian.Uint32(shop.Payload[0:4]) != 1 || binary.LittleEndian.Uint32(shop.Payload[4:8]) != 0 || binary.LittleEndian.Uint32(shop.Payload[20:24]) != 50 {
		t.Fatalf("unexpected NOTI 1884 header/item0: %x", shop.Payload)
	}

	// 2. CMD 1833 dispatch on (1, 30001) emits NOTI 1969 BEFORE ACK 1833 and sets State=1 + Parties.
	dispatchReq := make([]byte, protocol.AradAdventureSubjugDispatchSize)
	binary.LittleEndian.PutUint32(dispatchReq[0:4], 1)
	binary.LittleEndian.PutUint32(dispatchReq[4:8], 30001)
	binary.LittleEndian.PutUint32(dispatchReq[8:12], 1)
	binary.LittleEndian.PutUint32(dispatchReq[12:16], uint32(ws.role.ID))
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugDispatch, dispatchReq, now)
	if err != nil {
		t.Fatalf("CMD 1833 err: %v", err)
	}
	boardIdx, ackIdx := -1, -1
	for i, p := range plan {
		if p.Kind == 0 && p.ID == protocol.NotiAradAdventureBoard {
			boardIdx = i
		}
		if p.Kind == 1 && p.ID == protocol.CmdAradAdventureSubjugDispatch {
			ackIdx = i
		}
	}
	if boardIdx < 0 || ackIdx < 0 || boardIdx >= ackIdx {
		t.Fatalf("NOTI 1969 (%d) must precede ACK 1833 (%d)", boardIdx, ackIdx)
	}
	if state := binary.LittleEndian.Uint32(plan[boardIdx].Payload[4+0x08+0x44 : 4+0x08+0x48]); state != 1 {
		t.Fatalf("expected dispatched slot+0x44 State=1, got %d", state)
	}
	if active := binary.LittleEndian.Uint32(plan[boardIdx].Payload[0:4]); active != 1 {
		t.Fatalf("expected dispatched NOTI 1969 activeTab=1, got %d", active)
	}
	if merPkt, ok := findPkt(plan, 0, protocol.NotiAradAdventureMercs); !ok || binary.LittleEndian.Uint32(merPkt.Payload[4:8]) != 1 {
		t.Fatalf("expected NOTI 1970 usedCount=1 for 30001")
	}

	// 3. CMD 1834 stop resets State=0, unlocks activeTab back to 0, and refunds weekly entrance count to 0.
	stopReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(stopReq[0:4], 1)
	binary.LittleEndian.PutUint32(stopReq[4:8], 30001)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugStop, stopReq, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("CMD 1834 err: %v", err)
	}
	if stopBoard, ok := findPkt(plan, 0, protocol.NotiAradAdventureBoard); !ok || binary.LittleEndian.Uint32(stopBoard.Payload[0:4]) != 0 {
		t.Fatalf("expected CMD 1834 to reset NOTI 1969 activeTab=0, got %v", ok)
	}
	if merPkt, ok := findPkt(plan, 0, protocol.NotiAradAdventureMercs); !ok || binary.LittleEndian.Uint32(merPkt.Payload[4:8]) != 0 {
		t.Fatalf("expected CMD 1834 to refund NOTI 1970 usedCount back to 0")
	}

	// 4. Limited Dungeon CMD 1793 (1, 20001, 2) -> CMD 1794 win updates limitDailyCleared=1 & returns exact ACK 1794.
	bStart := make([]byte, 12)
	binary.LittleEndian.PutUint32(bStart[0:4], 1)
	binary.LittleEndian.PutUint32(bStart[4:8], 20001)
	binary.LittleEndian.PutUint32(bStart[8:12], 2)
	plan, _, err = ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureBattleStart, []byte("limit-start"), bStart, now)
	if err != nil {
		t.Fatalf("CMD 1793 err: %v", err)
	}
	bEnd := make([]byte, 4)
	binary.LittleEndian.PutUint32(bEnd, 1)
	plan, _, err = ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureBattleClaim, []byte("limit-end"), bEnd, now.Add(45*time.Second))
	if err != nil {
		t.Fatalf("CMD 1794 err: %v", err)
	}
	regPkt, ok := findPkt(plan, 0, protocol.NotiAradAdventureRegions)
	if !ok || binary.LittleEndian.Uint32(regPkt.Payload[4:8]) != 1 {
		t.Fatalf("expected NOTI 1881 limitDailyCleared=1 after limited dungeon win, got ok=%v", ok)
	}
	ack1794, ok := findPkt(plan, 1, protocol.CmdAradAdventureBattleClaim)
	if !ok || len(ack1794.Payload) != 19 || ack1794.Payload[0] != 1 || ack1794.Payload[1] != 1 {
		t.Fatalf("unexpected ACK 1794: ok=%v payload=%x", ok, ack1794.Payload)
	}
	if elapsed := binary.LittleEndian.Uint32(ack1794.Payload[3:7]); elapsed != 45 {
		t.Fatalf("ACK 1794 elapsed=%d want 45", elapsed)
	}
	if earned := binary.LittleEndian.Uint32(ack1794.Payload[7:11]); earned != 60 {
		t.Fatalf("ACK 1794 earnedCoins=%d want 60", earned)
	}

	// Next day 06:00 resets daily limit clear counter back to 0.
	nextDay := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
	stNextDay, _, _ := loadAdventureClub(ctx, store, acctID, nextDay)
	if stNextDay.AradLimitDailyCleared != 0 {
		t.Fatalf("expected daily limit counter reset at 06:00, got %d", stNextDay.AradLimitDailyCleared)
	}

	// 5. CMD 1795 Ability Enhancement upgrade + reset returns exact 5-byte ACK 1795.
	abUp := make([]byte, 8)
	binary.LittleEndian.PutUint32(abUp[0:4], 1)
	binary.LittleEndian.PutUint32(abUp[4:8], 3)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventurePartySet, abUp, nextDay)
	if err != nil {
		t.Fatalf("CMD 1795 upgrade err: %v", err)
	}
	ack1795, ok := findPkt(plan, 1, protocol.CmdAradAdventurePartySet)
	if !ok || len(ack1795.Payload) != 5 || binary.LittleEndian.Uint32(ack1795.Payload[1:5]) != 1 {
		t.Fatalf("unexpected ACK 1795 upgrade: ok=%v payload=%x", ok, ack1795.Payload)
	}
	abReset := make([]byte, 6)
	binary.LittleEndian.PutUint32(abReset[0:4], 4)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventurePartySet, abReset, nextDay)
	if err != nil {
		t.Fatalf("CMD 1795 reset err: %v", err)
	}
	ack1795Reset, ok := findPkt(plan, 1, protocol.CmdAradAdventurePartySet)
	if !ok || len(ack1795Reset.Payload) != 5 || binary.LittleEndian.Uint32(ack1795Reset.Payload[1:5]) != 4 {
		t.Fatalf("unexpected ACK 1795 reset: ok=%v payload=%x", ok, ack1795Reset.Payload)
	}
}

func TestAradAdventureTutorialAutoHealLegacyState(t *testing.T) {
	ctx := context.Background()
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	findPkt := func(plan []outboundPacket, kind byte, id uint16) (outboundPacket, bool) {
		for _, p := range plan {
			if p.Kind == kind && p.ID == id {
				return p, true
			}
		}
		return outboundPacket{}, false
	}

	st, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatalf("initial loadAdventureClub err: %v", err)
	}
	st.AradFirstFreeSummonUsed = true
	st.AradTutorialDone = false
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatalf("saveAdventureClub err: %v", err)
	}

	entryPkts := adventurePacketsOnEntry(store, acctID, ws.role.WireID, now)
	entryInfo, ok := findPkt(entryPkts, 0, protocol.NotiAradAdventureSummonInfo)
	if !ok || len(entryInfo.Payload) != 11 || entryInfo.Payload[8] != 1 || entryInfo.Payload[9] != 1 {
		t.Fatalf("expected auto-healed NOTI 1883 tutorialDone=1 & firstFreeUsed=1, got ok=%v payload=%x", ok, entryInfo.Payload)
	}

	healed, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatalf("reloaded loadAdventureClub err: %v", err)
	}
	if !healed.AradTutorialDone {
		t.Fatalf("expected AradTutorialDone=true persisted after auto-heal")
	}

	cmd1832 := []byte{0x23, 0xdb, 0x01, 0x00, 0x00, 0, 0, 0, 0, 0, 0, 0, 0}
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureTutorial, cmd1832, now)
	if err != nil {
		t.Fatalf("CMD 1832 err: %v", err)
	}
	tutInfo, ok := findPkt(plan, 0, protocol.NotiAradAdventureSummonInfo)
	if !ok || len(tutInfo.Payload) != 11 || tutInfo.Payload[8] != 1 {
		t.Fatalf("expected NOTI 1883 tutorialDone=1 on CMD 1832, got ok=%v payload=%x", ok, tutInfo.Payload)
	}
}

func TestAradAdventureMyCharsAbilitiesPresetsAndManageFlows(t *testing.T) {
	ctx := context.Background()
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	now := time.Date(2026, 11, 29, 13, 0, 0, 0, time.UTC)

	findPkt := func(plan []outboundPacket, kind byte, id uint16) (outboundPacket, bool) {
		for _, p := range plan {
			if p.Kind == kind && p.ID == id {
				return p, true
			}
		}
		return outboundPacket{}, false
	}

	// Seed an unadvanced Swordman (adv=0 -> skipped) and an unadvanced Dark Knight (job=9, adv=0 -> treated as grow=1).
	unadvState, _ := json.Marshal(character.State{Level: 10, Advancement: 0})
	if _, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "BaseNoAdv",
		Profession:    0,
		ConfigVersion: ws.role.ConfigVersion,
		State:         unadvState,
	}, 20); err != nil {
		t.Fatal(err)
	}
	dkRole, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "DarkKnightZero",
		Profession:    9,
		ConfigVersion: ws.role.ConfigVersion,
		State:         unadvState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	// 1. CMD 1800 (RequestServerChars serverID=1) emits NOTI 1880 with HeroOne + DarkKnightZero (2 records, skips BaseNoAdv).
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureModeToggle, []byte{1}, now)
	if err != nil {
		t.Fatalf("CMD 1800 failed: %v", err)
	}
	charPkt, ok := findPkt(plan, 0, protocol.NotiAradAdventureCharList)
	if !ok || len(charPkt.Payload) != 8+2*protocol.AradAdventureMercRecordSize {
		t.Fatalf("expected 2 records in NOTI 1880, got ok=%v len=%d", ok, len(charPkt.Payload))
	}
	if ack, ok := findPkt(plan, 1, protocol.CmdAradAdventureModeToggle); !ok || len(ack.Payload) != 1 || ack.Payload[0] != 1 {
		t.Fatalf("expected 1-byte ACK 1800, got ok=%v payload=%x", ok, ack.Payload)
	}
	rec1 := charPkt.Payload[8+protocol.AradAdventureMercRecordSize:]
	if binary.LittleEndian.Uint32(rec1[1:5]) != uint32(dkRole.ID) || rec1[0x2b] != 9 || rec1[0x2c] != 1 {
		t.Fatalf("expected Dark Knight fallback grow=1, got id=%d job=%d grow=%d",
			binary.LittleEndian.Uint32(rec1[1:5]), rec1[0x2b], rec1[0x2c])
	}

	// 2. CMD 1795 (Ability Enhancement) clamps max 40 & total points, emits NOTI 1878, and reset restores full points.
	stInit, _, _ := loadAdventureClub(ctx, store, acctID, now)
	totalPts := aradAbilityTotalPoints(stInit)
	upReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(upReq[0:4], 0)
	binary.LittleEndian.PutUint32(upReq[4:8], 50) // exceeds max 40 -> clamped to min(40, totalPts)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventurePartySet, upReq, now)
	if err != nil {
		t.Fatalf("CMD 1795 upgrade failed: %v", err)
	}
	abPkt, ok := findPkt(plan, 0, protocol.NotiAradAdventureAbilities)
	if !ok || len(abPkt.Payload) != 12 {
		t.Fatalf("expected 12B NOTI 1878 on CMD 1795, got ok=%v len=%d", ok, len(abPkt.Payload))
	}
	wantLv0 := uint32(40)
	if totalPts < wantLv0 {
		wantLv0 = totalPts
	}
	gotAvail := binary.LittleEndian.Uint32(abPkt.Payload[0:4])
	gotLv0 := uint32(binary.LittleEndian.Uint16(abPkt.Payload[4:6]))
	if gotLv0 != wantLv0 || gotAvail != totalPts-wantLv0 {
		t.Fatalf("NOTI 1878 mismatch: avail=%d lv0=%d want avail=%d lv0=%d", gotAvail, gotLv0, totalPts-wantLv0, wantLv0)
	}

	resetReq := make([]byte, 6)
	binary.LittleEndian.PutUint32(resetReq[0:4], 4)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventurePartySet, resetReq, now)
	if err != nil {
		t.Fatalf("CMD 1795 reset failed: %v", err)
	}
	abPkt, ok = findPkt(plan, 0, protocol.NotiAradAdventureAbilities)
	if !ok || binary.LittleEndian.Uint32(abPkt.Payload[0:4]) != totalPts || binary.LittleEndian.Uint16(abPkt.Payload[4:6]) != 0 {
		t.Fatalf("NOTI 1878 after reset mismatch: ok=%v payload=%x", ok, abPkt.Payload)
	}

	// 3. CMD 1798 (Save Preset) + CMD 1799 (Rename Preset -> 1-byte ACK) + CMD 1798 preserves name.
	saveReq := make([]byte, protocol.AradAdventurePresetSize)
	binary.LittleEndian.PutUint32(saveReq[0:4], 1)
	saveReq[0x19] = 1
	binary.LittleEndian.PutUint32(saveReq[0x1a:0x1e], uint32(ws.role.ID))
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureFormation, saveReq, now)
	if err != nil {
		t.Fatalf("CMD 1798 save failed: %v", err)
	}
	if _, ok := findPkt(plan, 0, protocol.NotiAradAdventurePresets); !ok {
		t.Fatalf("expected NOTI 1879 on CMD 1798")
	}

	renameReq := make([]byte, 8+len("BossTeam"))
	binary.LittleEndian.PutUint32(renameReq[0:4], 1)
	binary.LittleEndian.PutUint32(renameReq[4:8], uint32(len("BossTeam")))
	copy(renameReq[8:], "BossTeam")
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureMercRecruit, renameReq, now)
	if err != nil {
		t.Fatalf("CMD 1799 rename failed: %v", err)
	}
	ack1799, ok := findPkt(plan, 1, protocol.CmdAradAdventureMercRecruit)
	if !ok || len(ack1799.Payload) != 1 || ack1799.Payload[0] != 1 {
		t.Fatalf("expected 1-byte ACK 1799, got ok=%v payload=%x", ok, ack1799.Payload)
	}
	// Saving slot 1 again with zeroed name bytes [4:25] must preserve "BossTeam".
	saveReq[0x1a] = byte(dkRole.ID)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureFormation, saveReq, now)
	if err != nil {
		t.Fatalf("second CMD 1798 save failed: %v", err)
	}
	presetPkt, ok := findPkt(plan, 0, protocol.NotiAradAdventurePresets)
	if !ok {
		t.Fatalf("expected NOTI 1879 on second CMD 1798")
	}
	entry1 := presetPkt.Payload[4+protocol.AradAdventurePresetSize : 4+2*protocol.AradAdventurePresetSize]
	gotName := string(bytes.TrimRight(entry1[4:25], "\x00"))
	if gotName != "BossTeam" || entry1[0x1a] != byte(dkRole.ID) {
		t.Fatalf("preset 1 mismatch after second save: name=%q partyByte=%d", gotName, entry1[0x1a])
	}

	// 4. CMD 1836 (10-level milestone reward claim) & CMD 1802 work for both Mercenaries (NOTI 1882) and My Characters (NOTI 1880).
	stMut, _, _ := loadAdventureClub(ctx, store, acctID, now)
	stMut.AradGrowCapsules = 5
	stMut.AradMercs = []persistedAradMerc{{UID: 77, Job: 0, GrowType: 1, Grade: 1, Level: 1, Power: 8918}}
	if err := saveAdventureClub(store, acctID, stMut); err != nil {
		t.Fatal(err)
	}
	// Merc 77 at Lv.1 has no unclaimed 10-level milestone yet -> refused with code 3.
	promMerc := make([]byte, 9)
	promMerc[0] = 0
	binary.LittleEndian.PutUint32(promMerc[1:5], 0)
	binary.LittleEndian.PutUint32(promMerc[5:9], 77)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugStart, promMerc, now)
	if err != nil {
		t.Fatalf("CMD 1836 Lv.1 failed unexpectedly: %v", err)
	}
	if refPkt, ok := findPkt(plan, 1, protocol.CmdAradAdventureSubjugStart); !ok || len(refPkt.Payload) != 3 || refPkt.Payload[0] != 0 || binary.LittleEndian.Uint16(refPkt.Payload[1:3]) != 3 {
		t.Fatalf("expected adventureRefusal(3) for Lv.1 merc, got ok=%v payload=%x", ok, refPkt.Payload)
	}
	// Promote merc 77 to Lv.10, then claim 10-level milestone via CMD 1836 -> RewardedLevel=10, +100 coins, NOTI 1882 before ACK 1836.
	stMut, _, _ = loadAdventureClub(ctx, store, acctID, now)
	stMut.AradMercs[0].Level = 10
	if err := saveAdventureClub(store, acctID, stMut); err != nil {
		t.Fatal(err)
	}
	coinsBefore := stMut.AdventureCoins
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugStart, promMerc, now)
	if err != nil {
		t.Fatalf("CMD 1836 merc failed: %v", err)
	}
	mercPkt, ok := findPkt(plan, 0, protocol.NotiAradAdventureMercList)
	if !ok || len(mercPkt.Payload) != 8+protocol.AradAdventureMercRecordSize || binary.LittleEndian.Uint32(mercPkt.Payload[8+0x3d:8+0x41]) != 10 {
		t.Fatalf("expected merc RewardedLevel=10 in NOTI 1882, got ok=%v len=%d", ok, len(mercPkt.Payload))
	}
	if _, ok := findPkt(plan, 0, protocol.NotiAdventureShopToast); !ok {
		t.Fatalf("expected NotiAdventureShopToast after claiming Lv.10 reward")
	}
	if _, ok := findPkt(plan, 0, protocol.NotiAdventureOverview); !ok {
		t.Fatalf("expected NotiAdventureOverview after claiming Lv.10 reward")
	}
	stAfterClaim, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if stAfterClaim.AdventureCoins != coinsBefore+100 {
		t.Fatalf("expected +100 Adventure Coins for Grade 1 Lv.10 claim, got %d -> %d", coinsBefore, stAfterClaim.AdventureCoins)
	}

	// Feed character DarkKnightZero (Lv.10, below Lv.50 cap) via CMD 1802.
	feedChar := make([]byte, 13)
	feedChar[0] = 1
	binary.LittleEndian.PutUint32(feedChar[1:5], uint32(dkRole.ID))
	binary.LittleEndian.PutUint32(feedChar[5:9], 0)
	binary.LittleEndian.PutUint32(feedChar[9:13], 2)
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureAction2, feedChar, now)
	if err != nil {
		t.Fatalf("CMD 1802 char feed failed: %v", err)
	}
	feedCharPkt, ok := findPkt(plan, 0, protocol.NotiAradAdventureCharList)
	if !ok {
		t.Fatalf("expected NOTI 1880 on CMD 1802 char feed")
	}
	dkRec := feedCharPkt.Payload[8+protocol.AradAdventureMercRecordSize : 8+2*protocol.AradAdventureMercRecordSize]
	wantDKExp := aradExpForLevel(aradAdvGradeAdventure, 10) + 2*aradAdvGrowCapsuleExp
	if binary.LittleEndian.Uint32(dkRec[0x27:0x2b]) != aradAdvGradeAdventure ||
		binary.LittleEndian.Uint32(dkRec[0x2d:0x31]) != 10 ||
		binary.LittleEndian.Uint32(dkRec[0x31:0x35]) != wantDKExp {
		t.Fatalf("expected DarkKnightZero grade=%d lv=10 exp=%d after feeding 2 capsules, got grade=%d lv=%d exp=%d",
			aradAdvGradeAdventure, wantDKExp,
			binary.LittleEndian.Uint32(dkRec[0x27:0x2b]),
			binary.LittleEndian.Uint32(dkRec[0x2d:0x31]),
			binary.LittleEndian.Uint32(dkRec[0x31:0x35]))
	}
	infoAfterFeed, ok := findPkt(plan, 0, protocol.NotiAradAdventureSummonInfo)
	if !ok || binary.LittleEndian.Uint32(infoAfterFeed.Payload[0:4]) != 3 {
		t.Fatalf("expected 3 grow capsules remaining in NOTI 1883, got ok=%v", ok)
	}
}

func TestAdventurePacketsOnEntryWithContextUsesServerIDAndEquipment(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 40, 1)
	now := time.Unix(1700000000, 0).UTC()

	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatalf("load loot catalog: %v", err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog("../../configs/us100/equipment.generated.json", lootCat.Source.Checksum)
	if err != nil {
		t.Fatalf("load equipment catalog: %v", err)
	}
	ctx := context.Background()
	worn := []inventory.BagEquipment{
		{Slot: 13, Template: 500330547},
		{Slot: 26, Template: 500990710, CreatureID: 1},
		{Slot: 12, Template: 100050897, Upgrade: 15},
		{Slot: 14, Template: 100050898, Upgrade: 15},
		{Slot: 15, Template: 100050899, Upgrade: 15},
		{Slot: 16, Template: 100050867, Upgrade: 15},
		{Slot: 17, Template: 100050882, Upgrade: 15},
		{Slot: 18, Template: 100050891, Upgrade: 15},
		{Slot: 19, Template: 100050892, Upgrade: 15},
		{Slot: 20, Template: 100050893, Upgrade: 15},
		{Slot: 21, Template: 100050894, Upgrade: 15},
		{Slot: 22, Template: 100050895, Upgrade: 15},
	}
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Worn:    worn,
		WornAvatars: []inventory.BagEquipment{
			{Slot: 8, Template: 42215},
			{Slot: 9, Template: 501590378},
			{Slot: 10, Template: 501600810},
			{Slot: 0, Template: 42601, CloneTemplate: 101550957},
			{Slot: 1, Template: 42603, CloneTemplate: 101561096},
			{Slot: 2, Template: 42605, CloneTemplate: 101570856},
			{Slot: 3, Template: 42609, CloneTemplate: 101501116},
			{Slot: 4, Template: 42611, CloneTemplate: 101511276},
			{Slot: 5, Template: 42615, CloneTemplate: 101541032},
			{Slot: 6, Template: 42607, CloneTemplate: 101520917},
			{Slot: 7, Template: 42613, CloneTemplate: 101530876},
		},
	}
	role, _, err := store.CommitCharacterEvent(ctx, acctID, ws.role.ID, ws.role.ConfigVersion, "test_equip_loadout", "test_equip", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		nextState, saveErr := inventory.SaveBag(current.State, bag)
		if saveErr != nil {
			return nil, nil, saveErr
		}
		return nextState, json.RawMessage(`{}`), nil
	})
	if err != nil {
		t.Fatalf("update role inventory: %v", err)
	}
	wantPower := eqCat.AdventurerFame(role.State)
	if wantPower <= aradMercGradeAntievil[0] {
		t.Fatalf("test setup expected fame (%d) > fallback (%d)", wantPower, aradMercGradeAntievil[0])
	}

	pkts := adventurePacketsOnEntryWithContext(store, acctID, ws.role.WireID, 7, eqCat, now)
	var charList *outboundPacket
	for i := range pkts {
		if pkts[i].Kind == 0 && pkts[i].ID == protocol.NotiAradAdventureCharList {
			charList = &pkts[i]
			break
		}
	}
	if charList == nil || len(charList.Payload) < 8+protocol.AradAdventureMercRecordSize {
		t.Fatalf("missing NOTI 1880 in entry packets: %v", charList)
	}
	rec := charList.Payload[8 : 8+protocol.AradAdventureMercRecordSize]
	if gotServerID := rec[0]; gotServerID != 7 {
		t.Fatalf("NOTI 1880 ServerFlag=%d want 7", gotServerID)
	}
	if gotPower := binary.LittleEndian.Uint32(rec[0x35:0x39]); gotPower != wantPower {
		t.Fatalf("NOTI 1880 Power=%d want %d from EquipmentCatalog", gotPower, wantPower)
	}
}

func TestAradAdventureOpenRegionProgression(t *testing.T) {
	cases := []struct {
		name       string
		normal     [8]uint32
		hard       [8]uint32
		wantNormal uint32
		wantHard   uint32
	}{
		{
			name:       "fresh account unlocks Grand Flores Normal only",
			wantNormal: 1,
			wantHard:   0,
		},
		{
			name:       "regions 1-2 cleared advances Normal to 3 while Hard stays locked",
			normal:     [8]uint32{50, 50, 12, 0, 0, 0, 0, 0},
			wantNormal: 3,
			wantHard:   0,
		},
		{
			name:       "Grand Flores Normal cleared unlocks Snow Mountain Normal (5) and Grand Flores Hard (1)",
			normal:     [8]uint32{50, 50, 50, 50, 0, 0, 0, 0},
			wantNormal: 5,
			wantHard:   1,
		},
		{
			name:       "World 1 Hard and World 2 Normal cleared unlocks Snow Mountain Hard (5)",
			normal:     [8]uint32{50, 50, 50, 50, 50, 50, 50, 50},
			hard:       [8]uint32{50, 50, 50, 50, 0, 0, 0, 0},
			wantNormal: 8,
			wantHard:   5,
		},
		{
			name:       "full clear reaches (8, 8)",
			normal:     [8]uint32{50, 50, 50, 50, 50, 50, 50, 50},
			hard:       [8]uint32{50, 50, 50, 50, 50, 50, 50, 50},
			wantNormal: 8,
			wantHard:   8,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := persistedAdventureClub{
				AradNormalClearStages: tc.normal,
				AradHardClearStages:   tc.hard,
			}
			gotN, gotH := aradAdventureOpenRegions(st)
			if gotN != tc.wantNormal || gotH != tc.wantHard {
				t.Fatalf("aradAdventureOpenRegions() = (%d, %d), want (%d, %d)", gotN, gotH, tc.wantNormal, tc.wantHard)
			}
			raw := buildAradAdventureRegionsPayload(st)
			if n := binary.LittleEndian.Uint32(raw[8:12]); n != tc.wantNormal {
				t.Fatalf("NOTI 1881 [+0x8a8] normalOpenRegionID = %d, want %d", n, tc.wantNormal)
			}
			if h := binary.LittleEndian.Uint32(raw[12:16]); h != tc.wantHard {
				t.Fatalf("NOTI 1881 [+0x8ac] hardOpenRegionID = %d, want %d", h, tc.wantHard)
			}
		})
	}
}

func TestAradSubjugationRemainTimeEncodingAndLegacyRepair(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	ctx := context.Background()

	now := time.Unix(1796389816, 0).UTC()
	nowUnix := uint32(now.Unix())
	wantEnd := nowUnix + aradAdventureSlotDurationS

	// 1. Dispatch subjugation slot 30001 and verify NOTI 1969 wire fields match client 0x140fa3920.
	dispatchReq := make([]byte, protocol.AradAdventureSubjugDispatchSize)
	binary.LittleEndian.PutUint32(dispatchReq[0:4], 1)
	binary.LittleEndian.PutUint32(dispatchReq[4:8], 30001)
	binary.LittleEndian.PutUint32(dispatchReq[8:12], 1)
	binary.LittleEndian.PutUint32(dispatchReq[12:16], uint32(ws.role.ID))
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugDispatch, dispatchReq, now)
	if err != nil || len(plan) < 3 || plan[0].ID != protocol.NotiAradAdventureBoard {
		t.Fatalf("dispatch failed: err=%v plan=%+v", err, plan)
	}
	board := plan[0].Payload
	slotBase := 4 + 0x08
	gotStart := binary.LittleEndian.Uint32(board[slotBase+0x0c : slotBase+0x10])
	gotEnd := binary.LittleEndian.Uint32(board[slotBase+0x10 : slotBase+0x14])
	gotReduce := binary.LittleEndian.Uint32(board[slotBase+0x14 : slotBase+0x18])
	gotExtra := binary.LittleEndian.Uint32(board[slotBase+0x18 : slotBase+0x1c])
	if gotStart != nowUnix || gotEnd != wantEnd || gotReduce != 0 || gotExtra != wantEnd {
		t.Fatalf("NOTI 1969 timer fields = (start=%d end=%d reduce=%d extra=%d), want (%d %d 0 %d)",
			gotStart, gotEnd, gotReduce, gotExtra, nowUnix, wantEnd, wantEnd)
	}
	slot := protocol.AradAdventureSlotState{
		StartTime: gotStart,
		EndTime:   gotEnd,
		RewardCnt: gotReduce,
		Extra:     gotExtra,
	}
	if rem := protocol.AradAdventureClientRemainSeconds(slot, nowUnix); rem != int32(2*aradAdventureSlotDurationS) {
		t.Fatalf("client remain at dispatch = %d, want %d", rem, 2*aradAdventureSlotDurationS)
	}
	if rem := protocol.AradAdventureClientRemainSeconds(slot, nowUnix+25); rem != int32(2*(aradAdventureSlotDurationS-25)) {
		t.Fatalf("client remain at +25s = %d, want %d", rem, 2*(aradAdventureSlotDurationS-25))
	}
	if rem := protocol.AradAdventureClientRemainSeconds(slot, wantEnd); rem != 0 {
		t.Fatalf("client remain at endUnix = %d, want 0", rem)
	}

	// 2. Stop subjugation clears all timer fields including Extra.
	stopReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(stopReq[0:4], 1)
	binary.LittleEndian.PutUint32(stopReq[4:8], 30001)
	if _, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugStop, stopReq, now.Add(5*time.Second)); err != nil {
		t.Fatalf("stop failed: %v", err)
	}
	st, _, err := loadAdventureClub(ctx, store, acctID, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("load after stop: %v", err)
	}
	s0 := st.AradTabs[0].Slots[0]
	if s0.State != 0 || s0.StartTime != 0 || s0.EndTime != 0 || s0.RewardCnt != 0 || s0.Extra != 0 {
		t.Fatalf("stop did not clear slot timer fields: %+v", s0)
	}

	// 3. Legacy running slot (RewardCnt=60, Extra=0) is auto-repaired on load before EndTime.
	st.AradTabs[0].Slots[0].State = 1
	st.AradTabs[0].Slots[0].StartTime = nowUnix
	st.AradTabs[0].Slots[0].EndTime = wantEnd
	st.AradTabs[0].Slots[0].RewardCnt = aradAdventureSlotDurationS
	st.AradTabs[0].Slots[0].Extra = 0
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatalf("save legacy slot: %v", err)
	}
	repaired, _, err := loadAdventureClub(ctx, store, acctID, now.Add(15*time.Second))
	if err != nil {
		t.Fatalf("load legacy slot: %v", err)
	}
	rs := repaired.AradTabs[0].Slots[0]
	if rs.State != 1 || rs.RewardCnt != 0 || rs.Extra != wantEnd {
		t.Fatalf("legacy running slot not repaired: %+v", rs)
	}
	if rem := protocol.AradAdventureClientRemainSeconds(rs, nowUnix+15); rem != int32(2*(aradAdventureSlotDurationS-15)) {
		t.Fatalf("repaired slot client remain at +15s = %d, want %d", rem, 2*(aradAdventureSlotDurationS-15))
	}
}

func TestAradSubjugationRewardIconsWireEncodingAndClaim(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	ctx := context.Background()

	now := time.Unix(1796443200, 0).UTC()
	doneAt := now.Add(time.Duration(aradAdventureSlotDurationS+5) * time.Second)

	// 1. Dispatch Oculus 30001 and let timer complete -> NOTI 1969 must encode exact PVF rewards
	// at slot+0xa8..0xc7 (read by client 0x140c5750d / 0x140c57624 for popupresult.xui).
	dispatchReq := make([]byte, protocol.AradAdventureSubjugDispatchSize)
	binary.LittleEndian.PutUint32(dispatchReq[0:4], 1)
	binary.LittleEndian.PutUint32(dispatchReq[4:8], 30001)
	binary.LittleEndian.PutUint32(dispatchReq[8:12], 1)
	binary.LittleEndian.PutUint32(dispatchReq[12:16], uint32(ws.role.ID))
	if _, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugDispatch, dispatchReq, now); err != nil {
		t.Fatalf("dispatch 30001: %v", err)
	}

	entryPkts := adventurePacketsOnEntry(store, acctID, ws.role.WireID, doneAt)
	var board []byte
	for _, p := range entryPkts {
		if p.Kind == 0 && p.ID == protocol.NotiAradAdventureBoard {
			board = p.Payload
			break
		}
	}
	if len(board) != 4+protocol.AradAdventureBoardSize {
		t.Fatalf("missing NOTI 1969 board after completion: len=%d", len(board))
	}
	slotBase := 4 + 0x08
	if state := binary.LittleEndian.Uint32(board[slotBase+0x44 : slotBase+0x48]); state != 2 {
		t.Fatalf("slot 30001 state=%d, want 2", state)
	}
	specID := binary.LittleEndian.Uint32(board[slotBase+0xa8 : slotBase+0xac])
	specCnt := binary.LittleEndian.Uint32(board[slotBase+0xac : slotBase+0xb0])
	base0ID := binary.LittleEndian.Uint32(board[slotBase+0xb0 : slotBase+0xb4])
	base1ID := binary.LittleEndian.Uint32(board[slotBase+0xb4 : slotBase+0xb8])
	base2ID := binary.LittleEndian.Uint32(board[slotBase+0xb8 : slotBase+0xbc])
	base0Cnt := binary.LittleEndian.Uint32(board[slotBase+0xbc : slotBase+0xc0])
	base1Cnt := binary.LittleEndian.Uint32(board[slotBase+0xc0 : slotBase+0xc4])
	base2Cnt := binary.LittleEndian.Uint32(board[slotBase+0xc4 : slotBase+0xc8])
	if base0ID != 10318825 || base0Cnt != 1 || base1ID != 10316361 || base1Cnt != 3 || base2ID != 0 || base2Cnt != 0 || specID != 10318826 || specCnt != 1 {
		t.Fatalf("unexpected NOTI 1969 slot 30001 rewards: base=(%d x%d, %d x%d, %d x%d) special=(%d x%d)",
			base0ID, base0Cnt, base1ID, base1Cnt, base2ID, base2Cnt, specID, specCnt)
	}

	// 2. Claiming 30001 delivers all 3 PVF rewards (10318825 x1, 10318826 x1 in Space 0 + 10316361 x3 in Space 0x2a)
	// and clears slot+0xa8..0xc7 in the refreshed NOTI 1969.
	claimReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(claimReq[0:4], 1)
	binary.LittleEndian.PutUint32(claimReq[4:8], 30001)
	claimPlan, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureSubjugClaim, []byte("subjug-claim-30001"), claimReq, doneAt)
	if err != nil {
		t.Fatalf("claim 30001: %v", err)
	}
	bagAfter, err := inventory.ReadBag(ws.role.State)
	if err != nil {
		t.Fatalf("read bag after claim: %v", err)
	}
	if got := bagTemplateTotal(bagAfter, 10318825); got != 1 {
		t.Fatalf("expected 10318825 x1 in bag, got %d", got)
	}
	if got := bagTemplateTotal(bagAfter, 10318826); got != 1 {
		t.Fatalf("expected 10318826 x1 in bag, got %d", got)
	}
	acct2AAfter, _ := store.AccountSpace2A(acctID)
	if got := acct2AAfter[10316361]; got != 3 {
		t.Fatalf("expected Adventure Gem 10316361 x3 in account Space2A, got %d", got)
	}
	var afterBoard []byte
	for _, p := range claimPlan {
		if p.Kind == 0 && p.ID == protocol.NotiAradAdventureBoard {
			afterBoard = p.Payload
			break
		}
	}
	if len(afterBoard) != 4+protocol.AradAdventureBoardSize {
		t.Fatalf("missing NOTI 1969 on claim")
	}
	for off := 0xa8; off < 0xc8; off += 4 {
		if v := binary.LittleEndian.Uint32(afterBoard[slotBase+off : slotBase+off+4]); v != 0 {
			t.Fatalf("expected cleared reward field at slot+0x%x after claim, got %d", off, v)
		}
	}

	// 3. Legacy completed State=2 slot persisted with zeroed reward fields (e.g. Exile 30008) is auto-repaired on load.
	st, _, err := loadAdventureClub(ctx, store, acctID, doneAt)
	if err != nil {
		t.Fatalf("load club: %v", err)
	}
	st.AradTabs[1].Slots[0].State = 2
	clearAradSubjugSlotRewards(&st.AradTabs[1].Slots[0])
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatalf("save legacy completed exile slot: %v", err)
	}
	repaired, _, err := loadAdventureClub(ctx, store, acctID, doneAt)
	if err != nil {
		t.Fatalf("reload legacy completed exile slot: %v", err)
	}
	ex := repaired.AradTabs[1].Slots[0]
	if ex.BaseRewardIDs[0] != 10321117 || ex.BaseRewardCounts[0] != 1 ||
		ex.BaseRewardIDs[1] != 10316361 || ex.BaseRewardCounts[1] != 3 ||
		ex.SpecialRewardID != 10321121 || ex.SpecialRewardCount != 1 {
		t.Fatalf("legacy completed Exile 30008 rewards not auto-repaired: %+v", ex)
	}
}

func TestAradSubjugationRegionSelectionUnlockAndSwitch(t *testing.T) {
	ctx := context.Background()
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	readBoardActiveTab := func(plan []outboundPacket) uint32 {
		t.Helper()
		for _, p := range plan {
			if p.Kind == 0 && p.ID == protocol.NotiAradAdventureBoard {
				return binary.LittleEndian.Uint32(p.Payload[0:4])
			}
		}
		t.Fatalf("NOTI 1969 missing from plan")
		return 0
	}

	// 1. Fresh account starts with activeTab=0 so both Oculus (1) and MtRangeOfExile (2) are selectable.
	entry := adventurePacketsOnEntry(store, acctID, ws.role.WireID, now)
	if got := readBoardActiveTab(entry); got != 0 {
		t.Fatalf("fresh entry activeTab=%d want 0", got)
	}

	// 2. Dispatch Mt. Range of Exile (tab=2, dungeon=30008) locks activeTab to 2 while running.
	dispatchExile := make([]byte, protocol.AradAdventureSubjugDispatchSize)
	binary.LittleEndian.PutUint32(dispatchExile[0:4], 2)
	binary.LittleEndian.PutUint32(dispatchExile[4:8], 30008)
	binary.LittleEndian.PutUint32(dispatchExile[8:12], 1)
	binary.LittleEndian.PutUint32(dispatchExile[12:16], uint32(ws.role.ID))
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugDispatch, dispatchExile, now)
	if err != nil {
		t.Fatalf("dispatch Exile 30008: %v", err)
	}
	if got := readBoardActiveTab(plan); got != 2 {
		t.Fatalf("during Exile run activeTab=%d want 2", got)
	}

	// Dispatching Oculus (tab=1) while Exile is active must be refused cleanly.
	dispatchOculus := make([]byte, protocol.AradAdventureSubjugDispatchSize)
	binary.LittleEndian.PutUint32(dispatchOculus[0:4], 1)
	binary.LittleEndian.PutUint32(dispatchOculus[4:8], 30001)
	binary.LittleEndian.PutUint32(dispatchOculus[8:12], 1)
	binary.LittleEndian.PutUint32(dispatchOculus[12:16], uint32(ws.role.ID))
	refusedPlan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugDispatch, dispatchOculus, now.Add(time.Second))
	if err != nil {
		t.Fatalf("dispatch Oculus while Exile active err: %v", err)
	}
	if len(refusedPlan) == 0 || refusedPlan[0].ID != protocol.CmdAradAdventureSubjugDispatch || refusedPlan[0].Payload[0] == 1 {
		t.Fatalf("expected refusal when dispatching Oculus while Exile active, got %+v", refusedPlan)
	}

	// 3. Complete & claim Exile (tab=2, dungeon=30008) -> unlocks back to activeTab=0 and allows switching to Oculus (tab=1).
	doneAt := now.Add(time.Duration(aradAdventureSlotDurationS+10) * time.Second)
	claimExile := make([]byte, 8)
	binary.LittleEndian.PutUint32(claimExile[0:4], 2)
	binary.LittleEndian.PutUint32(claimExile[4:8], 30008)
	claimPlan, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureSubjugClaim, []byte("claim-exile-30008"), claimExile, doneAt)
	if err != nil {
		t.Fatalf("claim Exile 30008: %v", err)
	}
	if got := readBoardActiveTab(claimPlan); got != 0 {
		t.Fatalf("after claim activeTab=%d want 0", got)
	}
	oculusPlan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugDispatch, dispatchOculus, doneAt.Add(time.Second))
	if err != nil {
		t.Fatalf("dispatch Oculus after Exile claim: %v", err)
	}
	if got := readBoardActiveTab(oculusPlan); got != 1 {
		t.Fatalf("after switching to Oculus activeTab=%d want 1", got)
	}

	// 4. Stale persisted AradActiveConquerTab=1 with all idle slots auto-repairs to activeTab=0 on entry.
	stopOculus := make([]byte, 8)
	binary.LittleEndian.PutUint32(stopOculus[0:4], 1)
	binary.LittleEndian.PutUint32(stopOculus[4:8], 30001)
	if _, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugStop, stopOculus, doneAt.Add(2*time.Second)); err != nil {
		t.Fatalf("stop Oculus: %v", err)
	}
	st, _, err := loadAdventureClub(ctx, store, acctID, doneAt)
	if err != nil {
		t.Fatalf("load club: %v", err)
	}
	st.AradActiveConquerTab = 1
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatalf("save stale active tab: %v", err)
	}
	repairedEntry := adventurePacketsOnEntry(store, acctID, ws.role.WireID, doneAt.Add(3*time.Second))
	if got := readBoardActiveTab(repairedEntry); got != 0 {
		t.Fatalf("repaired entry activeTab=%d want 0", got)
	}
}

func TestAradAdventureGrowthCapsuleExpAndMaxLevel(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 46, 1)
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()

	// Create a Lv.100 character to verify Lv.50 cap and 0 capsule consumption at cap.
	state100, err := json.Marshal(map[string]any{"level": 100, "advancement": 1, "awakening": 2})
	if err != nil {
		t.Fatal(err)
	}
	ch100, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "MaxHero",
		Profession:    0,
		ConfigVersion: ws.role.ConfigVersion,
		State:         state100,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	// Seed stale legacy override (exp=430 for Lv.46) + Grade 1 Lv.1 merc + 20 capsules.
	st, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	st.AradGrowCapsules = 20
	st.AradCharOverrides = map[uint32]persistedAradCharOverride{
		uint32(ws.role.ID): {Exp: 430, PromoteTier: 3, BonusPower: 2750},
	}
	st.AradMercs = []persistedAradMerc{
		{UID: 99, Job: 0, GrowType: 1, Grade: 1, Level: 1, Power: aradMercGradeAntievil[1]},
		{UID: 100, Job: 0, GrowType: 1, Grade: 1, Level: 49, Exp: aradExpForLevel(1, 50) - 30_000, Power: aradMercGradeAntievil[1]},
	}
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatal(err)
	}

	findCharRec := func(pkts []outboundPacket, id uint32) []byte {
		for _, p := range pkts {
			if p.Kind != 0 || p.ID != protocol.NotiAradAdventureCharList || len(p.Payload) < 8 {
				continue
			}
			cnt := int(binary.LittleEndian.Uint32(p.Payload[4:8]))
			for i := 0; i < cnt; i++ {
				off := 8 + i*protocol.AradAdventureMercRecordSize
				rec := p.Payload[off : off+protocol.AradAdventureMercRecordSize]
				if binary.LittleEndian.Uint32(rec[1:5]) == id {
					return rec
				}
			}
		}
		return nil
	}
	findMercRec := func(pkts []outboundPacket, uid uint32) []byte {
		for _, p := range pkts {
			if p.Kind != 0 || p.ID != protocol.NotiAradAdventureMercList || len(p.Payload) < 8 {
				continue
			}
			cnt := int(binary.LittleEndian.Uint32(p.Payload[4:8]))
			for i := 0; i < cnt; i++ {
				off := 8 + i*protocol.AradAdventureMercRecordSize
				rec := p.Payload[off : off+protocol.AradAdventureMercRecordSize]
				if binary.LittleEndian.Uint32(rec[5:9]) == uid {
					return rec
				}
			}
		}
		return nil
	}

	// 1. Entry normalizes stale Lv.46 exp=430 -> 10,669,046 (0%) and Lv.100 -> Lv.50 exp=12,966,360.
	entry := adventurePacketsOnEntry(store, acctID, ws.role.WireID, now)
	r46 := findCharRec(entry, uint32(ws.role.ID))
	if r46 == nil || binary.LittleEndian.Uint32(r46[0x27:0x2b]) != aradAdvGradeAdventure ||
		binary.LittleEndian.Uint32(r46[0x2d:0x31]) != 46 ||
		binary.LittleEndian.Uint32(r46[0x31:0x35]) != 10669046 {
		t.Fatalf("stale Lv.46 record not normalized cleanly: %x", r46)
	}
	r100 := findCharRec(entry, uint32(ch100.ID))
	if r100 == nil || binary.LittleEndian.Uint32(r100[0x27:0x2b]) != aradAdvGradeAdventure ||
		binary.LittleEndian.Uint32(r100[0x2d:0x31]) != 50 ||
		binary.LittleEndian.Uint32(r100[0x31:0x35]) != 12966360 {
		t.Fatalf("Lv.100 record not clamped to Lv.50 maxExp=12966360: %x", r100)
	}

	// 2. Feeding 1 capsule to Lv.46 adds +50,000 EXP -> 10,719,046 (stays Lv.46); feeding 10 more -> 11,219,046 (Lv.47).
	feed := func(cid, muid, cnt uint32) []outboundPacket {
		req := make([]byte, 13)
		req[0] = 1
		binary.LittleEndian.PutUint32(req[1:5], cid)
		binary.LittleEndian.PutUint32(req[5:9], muid)
		binary.LittleEndian.PutUint32(req[9:13], cnt)
		plan, _, ferr := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureAction2, req, now)
		if ferr != nil {
			t.Fatalf("CMD 1802 err: %v", ferr)
		}
		return plan
	}
	p1 := feed(uint32(ws.role.ID), 0, 1)
	r46a := findCharRec(p1, uint32(ws.role.ID))
	if binary.LittleEndian.Uint32(r46a[0x2d:0x31]) != 46 || binary.LittleEndian.Uint32(r46a[0x31:0x35]) != 10719046 {
		t.Fatalf("after 1 capsule expected Lv.46 exp=10719046, got lv=%d exp=%d",
			binary.LittleEndian.Uint32(r46a[0x2d:0x31]), binary.LittleEndian.Uint32(r46a[0x31:0x35]))
	}
	p10 := feed(uint32(ws.role.ID), 0, 10)
	r47 := findCharRec(p10, uint32(ws.role.ID))
	if binary.LittleEndian.Uint32(r47[0x2d:0x31]) != 47 || binary.LittleEndian.Uint32(r47[0x31:0x35]) != 11219046 {
		t.Fatalf("after +10 capsules expected Lv.47 exp=11219046, got lv=%d exp=%d",
			binary.LittleEndian.Uint32(r47[0x2d:0x31]), binary.LittleEndian.Uint32(r47[0x31:0x35]))
	}

	// 3. Feeding Lv.50 capped MaxHero consumes 0 capsules (remaining still 9).
	feed(uint32(ch100.ID), 0, 5)
	stAfter100, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if stAfter100.AradGrowCapsules != 9 {
		t.Fatalf("feeding Lv.50 capped character must consume 0 capsules, got remaining=%d", stAfter100.AradGrowCapsules)
	}

	// 4. Feeding Grade 1 Lv.1 merc 1 capsule -> Lv.3 (exp=50,000; Grade 1 thresholds 0, 20230, 48009, 83337).
	pm1 := feed(0, 99, 1)
	rm1 := findMercRec(pm1, 99)
	if rm1 == nil || binary.LittleEndian.Uint32(rm1[0x2d:0x31]) != 3 || binary.LittleEndian.Uint32(rm1[0x31:0x35]) != 50000 {
		t.Fatalf("Grade 1 Lv.1 merc +1 capsule expected Lv.3 exp=50000, got rec=%x", rm1)
	}

	// 5. Feeding 5 capsules to Grade 1 merc 30,000 EXP away from Lv.50 consumes only 1 capsule and caps at Lv.50 exp=9,076,452.
	pmCap := feed(0, 100, 5)
	rmCap := findMercRec(pmCap, 100)
	if rmCap == nil || binary.LittleEndian.Uint32(rmCap[0x2d:0x31]) != 50 || binary.LittleEndian.Uint32(rmCap[0x31:0x35]) != 9076452 {
		t.Fatalf("Grade 1 near-cap merc expected Lv.50 exp=9076452, got rec=%x", rmCap)
	}
	stEnd, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if stEnd.AradGrowCapsules != 7 {
		t.Fatalf("near-cap merc must consume 1 capsule (remaining 7), got %d", stEnd.AradGrowCapsules)
	}
}

func TestAradAdventureLevelUpRewardMilestonesAndCoins(t *testing.T) {
	ws, store, acctID := setupAdventureTestEnv(t, 46, 1)
	ctx := context.Background()
	now := time.Now()

	// Create a Lv.50 character (Grade 4) with advancement=1 so it appears in NOTI 1880.
	st50, err := json.Marshal(character.State{Level: 50, Advancement: 1})
	if err != nil {
		t.Fatal(err)
	}
	ch50, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "AradChamp",
		Profession:    0,
		ConfigVersion: ws.role.ConfigVersion,
		State:         json.RawMessage(st50),
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	// Seed a Grade 1 Lv.25 merc with legacy corrupted PromoteTier=2 and one merc per Grade 0..3 at Lv.10.
	st, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	st.AdventureCoins = 0
	st.AradMercs = []persistedAradMerc{
		{UID: 200, Job: 0, GrowType: 1, Grade: 1, Level: 25, PromoteTier: 2, Power: aradMercGradeAntievil[1]},
		{UID: 201, Job: 0, GrowType: 1, Grade: 0, Level: 10, Power: aradMercGradeAntievil[0]},
		{UID: 202, Job: 0, GrowType: 1, Grade: 1, Level: 10, Power: aradMercGradeAntievil[1]},
		{UID: 203, Job: 0, GrowType: 1, Grade: 2, Level: 10, Power: aradMercGradeAntievil[2]},
		{UID: 204, Job: 0, GrowType: 1, Grade: 3, Level: 10, Power: aradMercGradeAntievil[3]},
	}
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatal(err)
	}

	findMercRec := func(pkts []outboundPacket, uid uint32) []byte {
		for _, p := range pkts {
			if p.Kind != 0 || p.ID != protocol.NotiAradAdventureMercList || len(p.Payload) < 8 {
				continue
			}
			cnt := int(binary.LittleEndian.Uint32(p.Payload[4:8]))
			for i := 0; i < cnt; i++ {
				off := 8 + i*protocol.AradAdventureMercRecordSize
				rec := p.Payload[off : off+protocol.AradAdventureMercRecordSize]
				if binary.LittleEndian.Uint32(rec[5:9]) == uid {
					return rec
				}
			}
		}
		return nil
	}
	findCharRec := func(pkts []outboundPacket, cid uint32) []byte {
		for _, p := range pkts {
			if p.Kind != 0 || p.ID != protocol.NotiAradAdventureCharList || len(p.Payload) < 8 {
				continue
			}
			cnt := int(binary.LittleEndian.Uint32(p.Payload[4:8]))
			for i := 0; i < cnt; i++ {
				off := 8 + i*protocol.AradAdventureMercRecordSize
				rec := p.Payload[off : off+protocol.AradAdventureMercRecordSize]
				if binary.LittleEndian.Uint32(rec[1:5]) == cid {
					return rec
				}
			}
		}
		return nil
	}
	pktIdx := func(pkts []outboundPacket, kind byte, id uint16) int {
		for i, p := range pkts {
			if p.Kind == kind && p.ID == id {
				return i
			}
		}
		return -1
	}
	claim := func(cid, muid uint32) []outboundPacket {
		req := make([]byte, 9)
		req[0] = 1
		binary.LittleEndian.PutUint32(req[1:5], cid)
		binary.LittleEndian.PutUint32(req[5:9], muid)
		plan, _, cerr := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugStart, req, now)
		if cerr != nil {
			t.Fatalf("CMD 1836(cid=%d, muid=%d) error: %v", cid, muid, cerr)
		}
		return plan
	}

	// 1. Entry sanitizes stale PromoteTier=2 -> RewardedLevel=0 on NOTI 1882.
	entry := adventurePacketsOnEntry(store, acctID, ws.role.WireID, now)
	r200 := findMercRec(entry, 200)
	if r200 == nil || binary.LittleEndian.Uint32(r200[0x3d:0x41]) != 0 {
		t.Fatalf("stale PromoteTier=2 did not normalize to RewardedLevel=0: %x", r200)
	}

	// 2. Grade 1 Lv.25 merc: 1st claim -> milestone 10 (+100 coins), NOTI 1882 precedes ACK 1836, Toast + Overview emitted.
	p1 := claim(0, 200)
	if listIdx, toastIdx, overIdx, ackIdx := pktIdx(p1, 0, protocol.NotiAradAdventureMercList), pktIdx(p1, 0, protocol.NotiAdventureShopToast), pktIdx(p1, 0, protocol.NotiAdventureOverview), pktIdx(p1, 1, protocol.CmdAradAdventureSubjugStart); listIdx < 0 || toastIdx < 0 || overIdx < 0 || ackIdx < 0 || listIdx > ackIdx {
		t.Fatalf("unexpected packet order/presence: list=%d toast=%d overview=%d ack=%d", listIdx, toastIdx, overIdx, ackIdx)
	}
	if rec := findMercRec(p1, 200); binary.LittleEndian.Uint32(rec[0x3d:0x41]) != 10 {
		t.Fatalf("1st claim expected RewardedLevel=10, got %d", binary.LittleEndian.Uint32(rec[0x3d:0x41]))
	}
	// 2nd claim -> milestone 20 (+100 coins); 3rd claim at Lv.25 -> refused with code 3.
	p2 := claim(0, 200)
	if rec := findMercRec(p2, 200); binary.LittleEndian.Uint32(rec[0x3d:0x41]) != 20 {
		t.Fatalf("2nd claim expected RewardedLevel=20, got %d", binary.LittleEndian.Uint32(rec[0x3d:0x41]))
	}
	p3 := claim(0, 200)
	if ackIdx := pktIdx(p3, 1, protocol.CmdAradAdventureSubjugStart); ackIdx < 0 || binary.LittleEndian.Uint16(p3[ackIdx].Payload[1:3]) != 3 {
		t.Fatalf("expected refusal(3) on 3rd claim at Lv.25, got %+v", p3)
	}
	stMid, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if stMid.AdventureCoins != 200 {
		t.Fatalf("expected 200 coins after 2 claims, got %d", stMid.AdventureCoins)
	}

	// 3. Verify grade 0..3 coin awards at Lv.10: 50, 100, 150, 200.
	wantGradeCoins := []struct {
		uid   uint32
		coins uint32
	}{
		{201, 50},
		{202, 100},
		{203, 150},
		{204, 200},
	}
	runningCoins := stMid.AdventureCoins
	for _, tc := range wantGradeCoins {
		plan := claim(0, tc.uid)
		if ackIdx := pktIdx(plan, 1, protocol.CmdAradAdventureSubjugStart); ackIdx < 0 || len(plan[ackIdx].Payload) != 1 || plan[ackIdx].Payload[0] != 1 {
			t.Fatalf("grade uid=%d claim failed: %+v", tc.uid, plan)
		}
		runningCoins += tc.coins
		cur, _, _ := loadAdventureClub(ctx, store, acctID, now)
		if cur.AdventureCoins != runningCoins {
			t.Fatalf("uid=%d expected total coins=%d, got %d", tc.uid, runningCoins, cur.AdventureCoins)
		}
	}

	// 4. Account character Lv.50 (Grade 4): claims 10 -> 20 -> 30 -> 40 -> 50 (+200 each = +1000), 6th refused(3).
	for step := uint32(10); step <= 50; step += 10 {
		plan := claim(uint32(ch50.ID), 0)
		listIdx := pktIdx(plan, 0, protocol.NotiAradAdventureCharList)
		ackIdx := pktIdx(plan, 1, protocol.CmdAradAdventureSubjugStart)
		if listIdx < 0 || ackIdx < 0 || listIdx > ackIdx {
			t.Fatalf("char step %d missing/misordered packets: list=%d ack=%d", step, listIdx, ackIdx)
		}
		if rec := findCharRec(plan, uint32(ch50.ID)); rec == nil || binary.LittleEndian.Uint32(rec[0x3d:0x41]) != step {
			t.Fatalf("char step %d expected RewardedLevel=%d, got rec=%x", step, step, rec)
		}
	}
	pOver := claim(uint32(ch50.ID), 0)
	if ackIdx := pktIdx(pOver, 1, protocol.CmdAradAdventureSubjugStart); ackIdx < 0 || len(pOver[ackIdx].Payload) != 3 || pOver[ackIdx].Payload[0] != 0 || binary.LittleEndian.Uint16(pOver[ackIdx].Payload[1:3]) != 3 {
		t.Fatalf("expected refusal(3) on 6th claim for Lv.50 char, got %+v", pOver)
	}
	stCharDone, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if wantTotal := runningCoins + 1000; stCharDone.AdventureCoins != wantTotal {
		t.Fatalf("expected %d total coins after Lv.50 character claims, got %d", wantTotal, stCharDone.AdventureCoins)
	}

	// 5. Coin cap check: AdventureCoins == adventureCoinMaxPoints refuses with code 0x111 and preserves milestone.
	stCharDone.AdventureCoins = adventureCoinMaxPoints
	stCharDone.AradMercs = append(stCharDone.AradMercs, persistedAradMerc{UID: 205, Job: 0, GrowType: 1, Grade: 0, Level: 10, Power: aradMercGradeAntievil[0]})
	if err := saveAdventureClub(store, acctID, stCharDone); err != nil {
		t.Fatal(err)
	}
	pCap := claim(0, 205)
	if ackIdx := pktIdx(pCap, 1, protocol.CmdAradAdventureSubjugStart); ackIdx < 0 || len(pCap[ackIdx].Payload) != 3 || pCap[ackIdx].Payload[0] != 0 || binary.LittleEndian.Uint16(pCap[ackIdx].Payload[1:3]) != 0x111 {
		t.Fatalf("expected refusal(0x111) at coin cap, got %+v", pCap)
	}
	stAfterCap, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if stAfterCap.AradMercs[len(stAfterCap.AradMercs)-1].PromoteTier != 0 {
		t.Fatalf("expected RewardedLevel to stay 0 on coin-cap refusal, got %d", stAfterCap.AradMercs[len(stAfterCap.AradMercs)-1].PromoteTier)
	}
}

func TestCharacterSelectAdventureClubCreationFlow(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 7, 15, 0, 0, time.UTC)
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)
	ws.role = storage.Character{}

	// 1. Fresh select screen sync emits NOTI 1331 (actorID=0) + NOTI 1363 (empty name, flag=1) to open Window 0x7c2.
	initPkts := ws.characterSelectAdventurePackets(now)
	if len(initPkts) != 2 ||
		initPkts[0].Kind != 0 || initPkts[0].ID != protocol.NotiAdventureOverview ||
		initPkts[1].Kind != 0 || initPkts[1].ID != protocol.NotiAdventureClubName {
		t.Fatalf("unexpected select screen packets: %+v", initPkts)
	}
	if actor := binary.LittleEndian.Uint16(initPkts[0].Payload[0:2]); actor != 0 {
		t.Fatalf("NOTI 1331 actorID=%d want 0 on select screen", actor)
	}
	if !bytes.Equal(initPkts[1].Payload, []byte{0, 0, 0, 0, 1}) {
		t.Fatalf("NOTI 1363 initial payload=%x want 0000000001", initPkts[1].Payload)
	}

	encodeWireStr := func(b []byte) []byte {
		out := make([]byte, 4+len(b))
		binary.LittleEndian.PutUint32(out[0:4], uint32(len(b)))
		copy(out[4:], b)
		return out
	}

	// 2. CMD 1436 rejects empty and over-16-byte names with code 0x14.
	for _, bad := range [][]byte{nil, encodeWireStr(nil), encodeWireStr(bytes.Repeat([]byte{'a'}, 17))} {
		plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureClubNameValidate, bad, now)
		if err != nil {
			t.Fatalf("unexpected error on bad CMD 1436 (%x): %v", bad, err)
		}
		if len(plan) != 1 || plan[0].Kind != 1 || plan[0].ID != protocol.CmdAdventureClubNameValidate ||
			!bytes.Equal(plan[0].Payload, []byte{0, 0x14, 0x00}) {
			t.Fatalf("bad CMD 1436 (%x) expected refusal(0x14), got %+v", bad, plan)
		}
	}

	// 3. CMD 1436 accepts valid name on select screen without persisting yet.
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureClubNameValidate, encodeWireStr([]byte("SelectClub")), now)
	if err != nil {
		t.Fatal(err)
	}
	wantAck1436 := append([]byte{1}, encodeWireStr([]byte("SelectClub"))...)
	if len(plan) != 1 || plan[0].Kind != 1 || plan[0].ID != protocol.CmdAdventureClubNameValidate ||
		!bytes.Equal(plan[0].Payload, wantAck1436) {
		t.Fatalf("CMD 1436 ack=%+v want payload %x", plan, wantAck1436)
	}
	stBeforeSet, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil || stBeforeSet.ClubName != "" {
		t.Fatalf("expected ClubName still empty after validate, got %q (err=%v)", stBeforeSet.ClubName, err)
	}

	// 4. CMD 1430 commits the club name on select screen (role.ID == 0) and updates banner + NOTI 1363.
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureClubNameSet, encodeWireStr([]byte("SelectClub")), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 ||
		plan[0].Kind != 0 || plan[0].ID != protocol.NotiAdventureOverview ||
		plan[1].Kind != 1 || plan[1].ID != protocol.CmdAdventureClubNameSet ||
		!bytes.Equal(plan[1].Payload, wantAck1436) {
		t.Fatalf("unexpected CMD 1430 select-screen plan: %+v", plan)
	}
	if actor := binary.LittleEndian.Uint16(plan[0].Payload[0:2]); actor != 0 {
		t.Fatalf("NOTI 1331 actorID=%d want 0", actor)
	}
	reloadedPkts := ws.characterSelectAdventurePackets(now)
	wantNoti1363 := append(encodeWireStr([]byte("SelectClub")), 0)
	if len(reloadedPkts) != 2 || !bytes.Equal(reloadedPkts[1].Payload, wantNoti1363) {
		t.Fatalf("reloaded NOTI 1363=%x want %x", reloadedPkts[1].Payload, wantNoti1363)
	}

	// 5. Non-UTF-8 GBK bytes ("冒险团" = c3 b0 cf d5 cd c5) survive DB JSON persistence losslessly.
	gbkName := []byte{0xc3, 0xb0, 0xcf, 0xd5, 0xcd, 0xc5}
	valPlan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureClubNameValidate, encodeWireStr(gbkName), now)
	if err != nil || len(valPlan) != 1 || !bytes.Equal(valPlan[0].Payload, append([]byte{1}, encodeWireStr(gbkName)...)) {
		t.Fatalf("GBK CMD 1436 failed: plan=%+v err=%v", valPlan, err)
	}
	setPlan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureClubNameSet, encodeWireStr(gbkName), now)
	if err != nil || len(setPlan) != 2 || !bytes.Equal(setPlan[1].Payload, append([]byte{1}, encodeWireStr(gbkName)...)) {
		t.Fatalf("GBK CMD 1430 failed: plan=%+v err=%v", setPlan, err)
	}
	gbkInit := ws.characterSelectAdventurePackets(now)
	if len(gbkInit) != 2 || !bytes.Equal(gbkInit[1].Payload, append(encodeWireStr(gbkName), 0)) {
		t.Fatalf("GBK NOTI 1363 corrupted after DB reload: got %x want %x", gbkInit[1].Payload, append(encodeWireStr(gbkName), 0))
	}
	if !bytes.Contains(gbkInit[0].Payload, encodeWireStr(gbkName)) {
		t.Fatalf("GBK NOTI 1331 overview missing exact wire club name %x", gbkName)
	}
}
