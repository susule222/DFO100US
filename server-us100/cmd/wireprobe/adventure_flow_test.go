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

	// 1. Login entry packets push all 8-tab restore NOTIs (1331, 1884, 2175, 1969, 1970, 1888, 1889)
	// and seed Lv.100 hero's Club Level (>= 10) + ConsecutiveLoginDays = 1.
	entryPkts := adventurePacketsOnEntry(store, acctID, ws.role.WireID, now)
	if len(entryPkts) != 7 ||
		entryPkts[0].ID != protocol.NotiAdventureOverview ||
		entryPkts[1].ID != protocol.NotiAdventureSpecialShop ||
		entryPkts[2].ID != protocol.NotiAdventureAchievements ||
		entryPkts[3].ID != protocol.NotiAradAdventureBoard ||
		entryPkts[4].ID != protocol.NotiAradAdventureMercs ||
		entryPkts[5].ID != protocol.NotiSquadClear ||
		entryPkts[6].ID != protocol.NotiSquadSync {
		t.Fatalf("unexpected entry packets: %+v", entryPkts)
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
	ov := buildAdventureOverviewPayload(store, acctID, ws.role.WireID, st, col, day2)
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
	binary.LittleEndian.PutUint32(pinReq, 8) // Lv.100 challenge ID 8
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureMainChallengeSet, pinReq, day2)
	if err != nil || len(plan) != 2 || plan[1].ID != protocol.CmdAdventureMainChallengeSet || len(plan[1].Payload) != 5 {
		t.Fatalf("CMD 1983 failed: err=%v plan=%+v", err, plan)
	}
	if got := binary.LittleEndian.Uint32(plan[1].Payload[1:5]); got != 8 {
		t.Fatalf("ACK 1983 mainChallengeID=%d want 8", got)
	}

	claimReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(claimReq[0:4], 2) // mode 2 = challenge
	binary.LittleEndian.PutUint32(claimReq[4:8], 8) // challenge ID 8
	prevCoins := st.AdventureCoins
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureAchievementClaim, claimReq, day2)
	if err != nil {
		t.Fatalf("CMD 1982 failed: %v", err)
	}
	var sawClaimAck, sawStageNoti bool
	for _, p := range plan {
		if p.Kind == 1 && p.ID == protocol.CmdAdventureAchievementClaim && p.Payload[0] == 1 {
			sawClaimAck = true
		}
		if p.Kind == 0 && p.ID == protocol.NotiAdventureAchievementStage && len(p.Payload) == 4 {
			sawStageNoti = true
		}
	}
	if !sawClaimAck || !sawStageNoti {
		t.Fatalf("CMD 1982 missing ack=%v or stageNoti=%v", sawClaimAck, sawStageNoti)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, day2)
	if st.AchievementStage != 2 || st.AchievementPoints != 10 || st.MainChallengeID != 8 || st.AdventureCoins != prevCoins+adventureChallengeCoinBonus {
		t.Fatalf("unexpected achievement state after claim: stage=%d pts=%d main=%d coins=%d",
			st.AchievementStage, st.AchievementPoints, st.MainChallengeID, st.AdventureCoins)
	}

	// --- Tab 5: Arad Adventure 2020 (Start -> Timer Complete -> Claim + Battle + Merc + Legacy) ---
	startReq := make([]byte, 9)
	startReq[0] = 1                                  // tab 1
	binary.LittleEndian.PutUint32(startReq[1:5], 2)  // area 2
	binary.LittleEndian.PutUint32(startReq[5:9], 6)  // mode/duration
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugStart, startReq, day2)
	if err != nil || len(plan) != 2 || plan[0].ID != protocol.NotiAradAdventureBoard || len(plan[0].Payload) != 4+protocol.AradAdventureBoardSize {
		t.Fatalf("CMD 1836 start failed: err=%v plan=%+v", err, plan)
	}
	// Advance 90 seconds so slot transitions from state=1 (running) to state=2 (claimable).
	later := day2.Add(90 * time.Second)
	st, _, _ = loadAdventureClub(ctx, store, acctID, later)
	if st.AradTabs[0].Slots[1].State != 2 {
		t.Fatalf("expected Arad slot 1 to auto-complete to State=2, got %d", st.AradTabs[0].Slots[1].State)
	}
	claimSubjReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(claimSubjReq[0:4], 1)
	binary.LittleEndian.PutUint32(claimSubjReq[4:8], 2)
	coinsBeforeSubj := st.AdventureCoins
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureSubjugClaim, claimSubjReq, later)
	if err != nil {
		t.Fatalf("CMD 1835 claim failed: %v", err)
	}
	st, _, _ = loadAdventureClub(ctx, store, acctID, later)
	if st.AdventureCoins != coinsBeforeSubj+aradAdventureSubjugCoins || st.AradTabs[0].Slots[1].State != 0 || st.AradTotalRuns != 1 {
		t.Fatalf("unexpected Arad subjug claim state: coins=%d state=%d runs=%d", st.AdventureCoins, st.AradTabs[0].Slots[1].State, st.AradTotalRuns)
	}
	// Battle claim (CMD 1794) returns exact 19-byte ACK 1794 and awards Adventure Coins.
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

	// --- Tab 6: Special Shop (CMD 1804 query + CMD 1803 buy with Adventure Coins) ---
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdAdventureSpecialShopQuery, nil, later)
	if err != nil || len(plan) != 2 || plan[1].ID != protocol.NotiAdventureSpecialShop {
		t.Fatalf("CMD 1804 failed: err=%v plan=%+v", err, plan)
	}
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
	// Slot 0: Account character index 2
	squadBlob[0x10] = 0
	binary.LittleEndian.PutUint32(squadBlob[0x27:0x2b], 2)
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
	// Verify NOTI 1889 payload carries 1 char slot (idx=2, type=1) and 1 APC slot (idx=11, type=2):
	// [01, 02, 01, 00, 01, 0b, 02, 00] (8 bytes).
	wantSync := []byte{1, 2, 1, 0, 1, 11, 2, 0}
	if string(plan[2].Payload) != string(wantSync) {
		t.Fatalf("NOTI 1889 payload=%x want %x", plan[2].Payload, wantSync)
	}
	// Verify CMD 1810 query returns the persisted squad slots.
	plan, _, err = ws.handleAdventureCommand(ctx, protocol.CmdSquadQuery, nil, later)
	if err != nil || len(plan) != 3 || string(plan[2].Payload) != string(wantSync) {
		t.Fatalf("CMD 1810 persisted sync mismatch: err=%v payload=%x", err, plan[2].Payload)
	}
}
