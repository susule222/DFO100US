package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func newAuctionAIFixture(t *testing.T) (*storage.Store, *townAuctionAIMarket, *worldSession, *worldSession) {
	t.Helper()
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "auction_ai.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	cfg := filepath.Join("..", "..", "configs", "us100")
	lootCat, err := catalog.LoadLoot(filepath.Join(cfg, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(cfg, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(filepath.Join(cfg, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}

	lootSvc := &loot.Service{
		Store:    store,
		Catalog:  lootCat,
		BagRules: bagRules,
	}
	lootSvc.Equipment = eqCat

	market := newTownAuctionAIMarket(store, lootSvc, eqCat)
	if added, err := market.Tick(ctx, time.Now()); err != nil || added == 0 {
		t.Fatalf("AI market initial Tick failed: added=%d err=%v", added, err)
	}

	acc := auctionFixtureAccount(t, store, "ai_market_user")
	makeRole := func(name string, b inventory.Bag) *worldSession {
		b.Version = "ordinary-bag-v1"
		raw, rerr := inventory.SaveBag([]byte(`{"other":"keep"}`), b)
		if rerr != nil {
			t.Fatal(rerr)
		}
		role, cerr := store.CreateCharacter(ctx, storage.Character{
			AccountID:     acc,
			Name:          name,
			ConfigVersion: lootCat.Source.Checksum,
			State:         raw,
		}, 20)
		if cerr != nil {
			t.Fatal(cerr)
		}
		role.WireID = 77
		return &worldSession{
			role:               role,
			account:            acc,
			characters:         &character.Service{Store: store, Equipment: eqCat},
			loot:               lootSvc,
			townAuctionEnabled: true,
			townAuctionAI:      market,
		}
	}

	buyer := makeRole("AIBuyer", inventory.Bag{Gold: 50000000})
	seller := makeRole("AISeller", inventory.Bag{
		Gold: 500000,
		Items: []inventory.BagItem{
			{Slot: 121, Template: 3166, Amount: 40},
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: 101001024, Durability: 35, Upgrade: 7},
		},
	})
	return store, market, buyer, seller
}

func makeCategorySearchBody(category uint16, page uint32) []byte {
	p := make([]byte, 80) // 74 padded to 16
	binary.LittleEndian.PutUint32(p[0:4], page)
	p[5] = 0x1f
	p[6] = 0
	binary.LittleEndian.PutUint16(p[7:9], category)
	binary.LittleEndian.PutUint32(p[9+6+3+4:], 0x7fffffff)
	return p
}

func TestAuctionAIMarketSeedingAndRulesCompliance(t *testing.T) {
	ctx := context.Background()
	store, market, _, _ := newAuctionAIFixture(t)

	offers, err := store.ListAllActiveAuctionOffers(ctx, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	if len(offers) < 80 {
		t.Fatalf("expected rich AI market inventory (>=80 offers), got %d", len(offers))
	}

	botCounts := make(map[int64]int)
	catCounts := make(map[uint16]int)
	now := time.Now().Unix()
	for _, o := range offers {
		if !o.IsBot || o.Seller >= 0 {
			t.Fatalf("unexpected non-bot initial offer: %+v", o)
		}
		botCounts[o.Seller]++
		if botCounts[o.Seller] > storage.TownAuctionSellerLimit {
			t.Fatalf("bot %d exceeded per-seller limit: %d", o.Seller, botCounts[o.Seller])
		}
		if o.ExpiresAt <= now {
			t.Fatalf("bot offer %d must have future expiry, got %d <= %d", o.ID, o.ExpiresAt, now)
		}
		meta, ok := market.catalog.Lookup(o.Template)
		if !ok || !meta.Tradeable {
			t.Fatalf("bot listed non-tradeable item %d (%+v)", o.Template, meta)
		}
		if o.ItemKind == "equipment" && meta.MinLevel > 105 {
			t.Fatalf("bot listed item exceeding max level: %+v", meta)
		}
		catCounts[auctionCategoryTop(o.Category)]++
	}

	for _, requiredCat := range []uint16{10000, 11000, 12000, 12500, 13000, 30000, 32000, 33000, 36000} {
		if catCounts[requiredCat] == 0 {
			t.Fatalf("expected AI listings in category %d, got counts=%+v", requiredCat, catCounts)
		}
	}
}

func TestAuctionAISearchCategoryPaginationQuickSearchAndPriceInfo(t *testing.T) {
	_, _, buyer, _ := newAuctionAIFixture(t)

	// 1. CMD 1842 Category Browse (0x732) across All and real US100 client categories returns valid 0xec summary rows.
	for _, cat := range []uint16{protocol.AuctionCategoryAll, 10000, 13002, 12500, 30001, 32200, 33004, 36100} {
		body := binary.LittleEndian.AppendUint16(make([]byte, 0, 8), cat)
		body = append(body, make([]byte, 6)...)
		ack := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionCategorySearch, 1, body), protocol.CmdAuctionCategorySearch, true)
		cnt := int(ack[1])
		if cnt == 0 || len(ack) != 2+cnt*protocol.AuctionSummaryRowSize {
			t.Fatalf("CMD 1842 cat=%d invalid reply cnt=%d len=%d", cat, cnt, len(ack))
		}
	}

	// 2. CMD 1841 Quick Search (0x731) for 3166 + 3023.
	qBody := make([]byte, 24) // 1 + 2*8 = 17 -> padded to 24
	qBody[0] = 2
	binary.LittleEndian.PutUint32(qBody[1:], 3166)
	binary.LittleEndian.PutUint32(qBody[9:], 3023)
	qAck := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionQuickSearch, 2, qBody), protocol.CmdAuctionQuickSearch, true)
	if int(qAck[1]) != 2 || len(qAck) != 2+2*protocol.AuctionSummaryRowSize {
		t.Fatalf("CMD 1841 invalid quick search reply: cnt=%d len=%d", qAck[1], len(qAck))
	}

	// 3. CMD 186 Batch 0 (start=0, 60 rows) & Batch 1 (start=60, next rows) matching native 60-row client buffer.
	p0 := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionSearch, 3, makeCategorySearchBody(13000, 0)), protocol.CmdAuctionSearch, true)
	total0 := binary.LittleEndian.Uint32(p0[1:5])
	cnt0 := binary.LittleEndian.Uint16(p0[5:7])
	if total0 <= 60 || cnt0 != 60 || len(p0) != 7+60*protocol.AuctionRowSize {
		t.Fatalf("CMD 186 batch 0 pagination mismatch: total=%d cnt=%d len=%d", total0, cnt0, len(p0))
	}
	p1 := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionSearch, 4, makeCategorySearchBody(13000, 60)), protocol.CmdAuctionSearch, true)
	total1 := binary.LittleEndian.Uint32(p1[1:5])
	cnt1 := binary.LittleEndian.Uint16(p1[5:7])
	if total1 != total0 || cnt1 == 0 || len(p1) != 7+int(cnt1)*protocol.AuctionRowSize || binary.LittleEndian.Uint64(p0[7:]) == binary.LittleEndian.Uint64(p1[7:]) {
		t.Fatalf("CMD 186 batch 1 pagination mismatch: total1=%d cnt1=%d len=%d", total1, cnt1, len(p1))
	}

	// 4. CMD 182 PriceInfo returns seeded historical pricing + non-zero reference price.
	piReq := make([]byte, 12)
	binary.LittleEndian.PutUint32(piReq[0:4], 3166)
	piAck := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionPriceInfo, 5, piReq), protocol.CmdAuctionPriceInfo, true)
	if len(piAck) != 59 || binary.LittleEndian.Uint32(piAck[5:9]) == 0 {
		t.Fatalf("CMD 182 expected non-zero reference price, got %x", piAck)
	}
}

func TestAuctionAIBuyEquipmentAndUnifiedMailboxDelivery(t *testing.T) {
	ctx := context.Background()
	_, _, buyer, _ := newAuctionAIFixture(t)

	// Enable unified legacy + auction mailbox to test CMD 96 / NOTI 97 / CMD 134 end-to-end with equipment.
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC)
	policy := events.Neutral()
	policy.SummerAttendance = events.SummerAttendancePolicy{
		Enabled:  true,
		StartsAt: start.Format(time.RFC3339),
		EndsAt:   end.Format(time.RFC3339),
	}
	evPath := filepath.Join(t.TempDir(), "events.json")
	rawPol, _ := json.Marshal(policy)
	_ = os.WriteFile(evPath, rawPol, 0600)
	buyer.eventsPath = evPath
	buyer.wisdom = &wisdomRuntime{summerWindow: summerPreviewWindow{start: start, end: end}}
	buyer.summerMailboxCandidate = true

	// Browse AI weapons via CMD 186 (category 10000).
	ack := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionSearch, 1, makeCategorySearchBody(10000, 0)), protocol.CmdAuctionSearch, true)
	cnt := int(binary.LittleEndian.Uint16(ack[5:7]))
	if cnt == 0 {
		t.Fatal("expected AI weapons in category 10000")
	}
	offerID := binary.LittleEndian.Uint64(ack[7:])
	buyout := binary.LittleEndian.Uint32(ack[7+0x10:])
	tmpl := binary.LittleEndian.Uint32(ack[7+0x1b:])
	startGold := auctionFixtureBag(t, buyer).Gold

	// Buy AI equipment listing via CMD 185.
	auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionPurchase, 2, auctionFixtureBuy(buyout, 0, offerID, tmpl)), protocol.CmdAuctionPurchase, true)
	if afterGold := auctionFixtureBag(t, buyer).Gold; afterGold != startGold-buyout {
		t.Fatalf("buyer gold after purchase = %d, want %d", afterGold, startGold-buyout)
	}

	// Open unified mailbox (CMD 96) and verify ItemRecord equipment entry in NOTI 97.
	openPlan, err := buyer.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, time.Now())
	if err != nil || len(openPlan) != 2 || openPlan[0].ID != protocol.NotiMailboxList || openPlan[0].Payload[0] != 1 {
		t.Fatalf("unified mailbox open failed: plan=%+v err=%v", openPlan, err)
	}
	mails := auctionFixtureMail(t, buyer)
	if len(mails) != 1 || mails[0].ItemKind != "equipment" || mails[0].Template != tmpl {
		t.Fatalf("expected equipment mail row, got %+v", mails)
	}

	// Collect via CMD 134 and verify equipment arrives in bag slot 9..64!
	collectPlan, err := buyer.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, auctionFixtureCollect(mails[0].ID), time.Now())
	if err != nil || len(collectPlan) < 2 {
		t.Fatalf("collect failed: plan=%+v err=%v", collectPlan, err)
	}
	bag := auctionFixtureBag(t, buyer)
	if len(bag.Equipment) != 1 || bag.Equipment[0].Template != tmpl || bag.Equipment[0].Slot < 9 || bag.Equipment[0].Slot > 64 {
		t.Fatalf("expected equipment in slots 9..64, got %+v", bag.Equipment)
	}
}

func TestAuctionAIPlayerListingDepositExpiryCommissionAndAIBuyer(t *testing.T) {
	ctx := context.Background()
	store, market, _, seller := newAuctionAIFixture(t)

	// 1. Player lists +7 equipment with 1% deposit (total=1,000,000 -> deposit=10,000).
	eqList := make([]byte, 32)
	binary.LittleEndian.PutUint16(eqList[1:], 9)
	binary.LittleEndian.PutUint32(eqList[3:], 101001024)
	binary.LittleEndian.PutUint32(eqList[7:], 1)
	binary.LittleEndian.PutUint32(eqList[11:], 0xffffffff)
	binary.LittleEndian.PutUint32(eqList[15:], 1000000)
	binary.LittleEndian.PutUint32(eqList[19:], 1000000)

	startGold := auctionFixtureBag(t, seller).Gold
	auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionListItem, 1, eqList), protocol.CmdAuctionListItem, true)
	if g := auctionFixtureBag(t, seller).Gold; g != startGold-10000 {
		t.Fatalf("expected 1%% deposit deduction (10000), gold=%d want=%d", g, startGold-10000)
	}

	// Cancel forfeits deposit and returns +7 equipment via mailbox.
	offers := auctionFixtureOffers(t, seller)
	if len(offers) != 1 || offers[0].ItemKind != "equipment" || offers[0].Upgrade != 7 {
		t.Fatalf("expected listed +7 equipment offer, got %+v", offers)
	}
	auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionCancel, 2, binary.LittleEndian.AppendUint64(nil, offers[0].ID)), protocol.CmdAuctionCancel, true)
	sm := auctionFixtureMail(t, seller)
	if len(sm) != 1 || sm[0].Kind != "return" || sm[0].Upgrade != 7 {
		t.Fatalf("expected returned +7 equipment delivery, got %+v", sm)
	}
	auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionMailboxCollect, 3, auctionFixtureCollect(sm[0].ID)), protocol.CmdAuctionMailboxCollect, true)
	if b := auctionFixtureBag(t, seller); b.Gold != startGold-10000 || len(b.Equipment) != 1 || b.Equipment[0].Upgrade != 7 {
		t.Fatalf("cancel return did not preserve +7 or forfeit deposit: %+v", b)
	}

	// 2. Player lists fair-priced materials (20x3166 at 200g = 4000g -> deposit 100g min) and overpriced materials (20x3166 at 99999g).
	listMat := func(qty, unit uint32, seq uint16) {
		b := make([]byte, 32)
		binary.LittleEndian.PutUint16(b[1:], 121)
		binary.LittleEndian.PutUint32(b[3:], 3166)
		binary.LittleEndian.PutUint32(b[7:], qty)
		binary.LittleEndian.PutUint32(b[11:], 0xffffffff)
		binary.LittleEndian.PutUint32(b[15:], qty*unit)
		binary.LittleEndian.PutUint32(b[19:], unit)
		auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionListItem, seq, b), protocol.CmdAuctionListItem, true)
	}
	listMat(20, 200, 4)   // fair price (<= 120% baseline ~220g)
	listMat(20, 99999, 5) // overpriced (> 120% baseline)

	// Advance time +120s so AI buyer evaluates player offers.
	if _, err := market.Tick(ctx, time.Now().Add(120*time.Second)); err != nil {
		t.Fatal(err)
	}

	// Fair listing (count 20 -> AI buys 10) leaves 10 remaining + generates proceeds mail (2000g - 5% = 1900g).
	// Overpriced listing remains untouched!
	remOffers := auctionFixtureOffers(t, seller)
	if len(remOffers) != 2 {
		t.Fatalf("expected 2 remaining player offers (half-bought + overpriced), got %+v", remOffers)
	}
	if remOffers[0].Count != 10 || remOffers[1].Count != 20 || remOffers[1].UnitPrice != 99999 {
		t.Fatalf("unexpected AI buyer partial buy behavior: %+v", remOffers)
	}
	mails := auctionFixtureMail(t, seller)
	if len(mails) != 1 || mails[0].Gold != 1900 {
		t.Fatalf("expected 1900g proceeds (2000 - 5%% commission), got %+v", mails)
	}
	auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionMailboxCollect, 6, auctionFixtureCollect(mails[0].ID)), protocol.CmdAuctionMailboxCollect, true)

	// 3. Advance time +25h: both remaining offers expire cleanly, returning items AND refunding deposits!
	expP, _, err := store.ExpireTownAuctionOffers(ctx, time.Now().Add(25*time.Hour).Unix())
	if err != nil || expP != 2 {
		t.Fatalf("ExpireTownAuctionOffers = (%d, %v), want 2 expired player offers", expP, err)
	}
	if len(auctionFixtureOffers(t, seller)) != 0 {
		t.Fatal("expired player offers still present")
	}
	expMail := auctionFixtureMail(t, seller)
	if len(expMail) != 4 { // 2 returned items + 2 refunded deposits
		t.Fatalf("expected 4 expiry mails (2 items + 2 deposit refunds), got %+v", expMail)
	}
}

func TestAuctionAIBulkQuoteAndBulkBuy(t *testing.T) {
	_, _, buyer, _ := newAuctionAIFixture(t)

	// CMD 1843 Bulk Quote for 3166
	qReq := binary.LittleEndian.AppendUint32(nil, 3166)
	qReq = binary.LittleEndian.AppendUint32(qReq, 20)
	qAck := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionBulkQuote, 1, qReq), protocol.CmdAuctionBulkQuote, true)
	if binary.LittleEndian.Uint32(qAck[1:5]) != 3166 || qAck[5] == 0 {
		t.Fatalf("CMD 1843 bulk quote failed: %x", qAck)
	}
	firstID := binary.LittleEndian.Uint64(qAck[6:14])

	// CMD 1840 Bulk Buy
	bReq := binary.LittleEndian.AppendUint64(nil, firstID)
	plan := auctionNative(t, buyer, protocol.CmdAuctionBulkBuy, 2, bReq)
	bAck := auctionExpectAck(t, plan, protocol.CmdAuctionBulkBuy, true)
	if binary.LittleEndian.Uint64(bAck[1:9]) != firstID || binary.LittleEndian.Uint16(bAck[9:11]) != 1 {
		t.Fatalf("CMD 1840 bulk buy invalid ack: %x", bAck)
	}
}

func TestAuctionEquipmentPreservesFullAttributesAndRejectsRental(t *testing.T) {
	_, _, _, seller := newAuctionAIFixture(t)
	ctx := context.Background()

	// Seed slot 10 with enriched equipment (Amplify, EnchantCard, EnchantUpgrade, MagicSeal)
	// and slot 11 with a time-limited Neo Rental equipment item.
	magicSeal := &inventory.MagicSealState{
		RerollCount: 2,
		Options: []inventory.MagicSealOption{
			{ID: 12, Ratio1: 85, Ratio2: 100},
		},
	}
	saved, _, err := seller.characters.Store.CommitCharacterEvent(ctx, seller.account, seller.role.ID, seller.role.ConfigVersion, "seed-rich-and-rental", "test-auction-eq", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, berr := inventory.ReadBag(cur.State)
		if berr != nil {
			return nil, nil, berr
		}
		b.Equipment = append(b.Equipment,
			inventory.BagEquipment{
				Slot:           10,
				Template:       101001024,
				Durability:     42,
				Upgrade:        10,
				EnchantCard:    10002011,
				EnchantUpgrade: 2,
				AmplifyType:    1,
				AmplifyValue:   65,
				MagicSeal:      magicSeal,
			},
			inventory.BagEquipment{
				Slot:        11,
				Template:    101001024,
				Durability:  35,
				Upgrade:     8,
				RentalUntil: time.Now().Add(24 * time.Hour).Unix(),
			},
		)
		nextState, serr := inventory.SaveBag(cur.State, b)
		return nextState, json.RawMessage(`{"ok":true}`), serr
	})
	if err != nil {
		t.Fatal(err)
	}
	saved.WireID = seller.role.WireID
	seller.role = saved

	mkList := func(slot uint16, price uint32) []byte {
		p := make([]byte, 32)
		binary.LittleEndian.PutUint16(p[1:], slot)
		binary.LittleEndian.PutUint32(p[3:], 101001024)
		binary.LittleEndian.PutUint32(p[7:], 1)
		binary.LittleEndian.PutUint32(p[11:], 0xffffffff)
		binary.LittleEndian.PutUint32(p[15:], price)
		binary.LittleEndian.PutUint32(p[19:], price)
		return p
	}

	// 1. Neo Rental equipment at slot 11 must be refused by CMD 183.
	auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionListItem, 1, mkList(11, 500000)), protocol.CmdAuctionListItem, false)

	// 2. Enriched equipment at slot 10 lists, cancels, and returns via mailbox with ALL attributes preserved.
	auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionListItem, 2, mkList(10, 500000)), protocol.CmdAuctionListItem, true)
	offers := auctionFixtureOffers(t, seller)
	if len(offers) != 1 || len(offers[0].Equipment) == 0 {
		t.Fatalf("expected persisted offer with full equipment JSON, got %+v", offers)
	}
	auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionCancel, 3, binary.LittleEndian.AppendUint64(nil, offers[0].ID)), protocol.CmdAuctionCancel, true)
	mails := auctionFixtureMail(t, seller)
	if len(mails) != 1 || mails[0].Kind != "return" {
		t.Fatalf("expected return mailbox delivery, got %+v", mails)
	}
	auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionMailboxCollect, 4, auctionFixtureCollect(mails[0].ID)), protocol.CmdAuctionMailboxCollect, true)

	bagAfter := auctionFixtureBag(t, seller)
	var restored *inventory.BagEquipment
	for i := range bagAfter.Equipment {
		if bagAfter.Equipment[i].Slot != 9 && bagAfter.Equipment[i].Slot != 11 && bagAfter.Equipment[i].Template == 101001024 {
			restored = &bagAfter.Equipment[i]
			break
		}
	}
	if restored == nil || restored.Upgrade != 10 || restored.Durability != 42 ||
		restored.EnchantCard != 10002011 || restored.EnchantUpgrade != 2 ||
		restored.AmplifyType != 1 || restored.AmplifyValue != 65 ||
		restored.MagicSeal == nil || restored.MagicSeal.RerollCount != 2 ||
		len(restored.MagicSeal.Options) != 1 || restored.MagicSeal.Options[0] != (inventory.MagicSealOption{ID: 12, Ratio1: 85, Ratio2: 100}) {
		t.Fatalf("returned equipment lost attributes: %+v", restored)
	}
}

func TestAuctionAISearchesClearCubeCubesAndLv100Staples(t *testing.T) {
	_, _, buyer, _ := newAuctionAIFixture(t)

	staples := []uint32{
		inventory.ClearCubeFragmentID, // 3037 无色小晶块
		inventory.BlackCubeFragmentID, // 3033 黑色小晶块
		inventory.WhiteCubeFragmentID, // 3034 白色小晶块
		inventory.RedCubeFragmentID,   // 3035 红色小晶块
		inventory.BlueCubeFragmentID,  // 3036 蓝色小晶块
		inventory.GoldCubeFragmentID,  // 3262 金色小晶块
		10312876,                      // 堇青石
		10312873,                      // 时间结晶
		3242,                          // 矛盾的结晶体
		2600656,                       // 斗神之吼秘药
		3682,                          // 魔剑阿波菲斯 卡片
		2500031,                       // 灿烂的红色徽章 [力量]
		500330549,                     // 明彻之悟 (称号)
	}
	for _, tmpl := range staples {
		sAck := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionSearch, 1, auctionFixtureSearch(tmpl)), protocol.CmdAuctionSearch, true)
		cnt := int(binary.LittleEndian.Uint16(sAck[5:7]))
		if cnt == 0 {
			t.Fatalf("CMD 186 search for staple %d returned 0 rows", tmpl)
		}
		if gotTmpl := binary.LittleEndian.Uint32(sAck[7+0x1b:]); gotTmpl != tmpl {
			t.Fatalf("CMD 186 returned template %d, want %d", gotTmpl, tmpl)
		}

		piReq := make([]byte, 12)
		binary.LittleEndian.PutUint32(piReq[0:4], tmpl)
		piAck := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionPriceInfo, 2, piReq), protocol.CmdAuctionPriceInfo, true)
		if len(piAck) != 59 || binary.LittleEndian.Uint32(piAck[5:9]) == 0 {
			t.Fatalf("CMD 182 missing reference price for staple %d: %x", tmpl, piAck)
		}
	}
}

func TestAuctionAISaturatedDatabaseHealingAndUntradeablePrune(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "saturated.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	cfg := filepath.Join("..", "..", "configs", "us100")
	lootCat, err := catalog.LoadLoot(filepath.Join(cfg, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(cfg, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(filepath.Join(cfg, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	lootSvc := &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules, Equipment: eqCat}

	// Pre-populate DB with 40 legacy Cat 14000 offers + 1 untradeable [trade] item (10159623 魔岩石).
	now := time.Now().Unix()
	var legacy []storage.TownAuctionOffer
	legacy = append(legacy, storage.TownAuctionOffer{
		SellerAccount: auctionBotAccountID,
		Seller:        auctionBotSellerBaseID,
		IsBot:         true,
		BotName:       "LegacyUntradeable",
		Template:      10159623,
		Category:      14000,
		ItemKind:      "stackable",
		Count:         5,
		UnitPrice:     1000,
		CreatedAt:     now - 60,
		ExpiresAt:     now + 36000,
	})
	for i := 0; i < 40; i++ {
		sellerID := auctionBotSellerBaseID - int64(i%8)
		legacy = append(legacy, storage.TownAuctionOffer{
			SellerAccount: auctionBotAccountID,
			Seller:        sellerID,
			IsBot:         true,
			BotName:       aiBotMerchantName(i % 8),
			Template:      3019 + uint32(i%4),
			Category:      14000,
			ItemKind:      "stackable",
			Count:         50,
			UnitPrice:     350,
			CreatedAt:     now - 60,
			ExpiresAt:     now + 36000,
		})
	}
	if added, perr := store.PutBotAuctionOffers(ctx, legacy); perr != nil || added != len(legacy) {
		t.Fatalf("PutBotAuctionOffers = (%d, %v)", added, perr)
	}

	market := newTownAuctionAIMarket(store, lootSvc, eqCat)
	if _, err := market.Tick(ctx, time.Unix(now, 0)); err != nil {
		t.Fatal(err)
	}

	active, err := store.ListAllActiveAuctionOffers(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	clearCubes := 0
	for _, o := range active {
		if o.Template == 10159623 {
			t.Fatalf("untradeable [trade] bot offer 10159623 was not pruned: %+v", o)
		}
		if o.Template == inventory.ClearCubeFragmentID {
			clearCubes++
		}
	}
	if clearCubes == 0 {
		t.Fatalf("saturated Cat 14000 DB failed to stock Clear Cube Fragment (3037)")
	}
}

func TestAuctionAccountCubeWarehouseBuyListCancelAndSoulRejection(t *testing.T) {
	ctx := context.Background()
	store, market, buyer, seller := newAuctionAIFixture(t)

	// Enable unified mailbox on buyer too so CMD 134 unified path is verified with AccountMaterials.
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC)
	policy := events.Neutral()
	policy.SummerAttendance = events.SummerAttendancePolicy{
		Enabled:  true,
		StartsAt: start.Format(time.RFC3339),
		EndsAt:   end.Format(time.RFC3339),
	}
	evPath := filepath.Join(t.TempDir(), "events.json")
	rawPol, _ := json.Marshal(policy)
	_ = os.WriteFile(evPath, rawPol, 0600)
	buyer.eventsPath = evPath
	buyer.wisdom = &wisdomRuntime{summerWindow: summerPreviewWindow{start: start, end: end}}
	buyer.summerMailboxCandidate = true

	// 1. Search 3037 Clear Cube Fragment and buy 200x from AI bot via CMD 334.
	sAck := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionSearch, 1, auctionFixtureSearch(inventory.ClearCubeFragmentID)), protocol.CmdAuctionSearch, true)
	if cnt := binary.LittleEndian.Uint16(sAck[5:7]); cnt == 0 {
		t.Fatal("expected Clear Cube Fragment (3037) offers")
	}
	offerID := binary.LittleEndian.Uint64(sAck[7:])
	totalPrice := binary.LittleEndian.Uint32(sAck[7+0x10:])
	offerCount := binary.LittleEndian.Uint32(sAck[7+0x14:])
	unitPrice := totalPrice / offerCount
	buyQty := uint32(200)
	if offerCount < buyQty {
		buyQty = offerCount
	}
	auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionPurchaseQty, 2, auctionFixtureBuy(buyQty*unitPrice, buyQty, offerID, inventory.ClearCubeFragmentID)), protocol.CmdAuctionPurchaseQty, true)

	// Collect from unified mailbox (CMD 134) and verify 3037 lands in AccountMaterials + NOTI 14 slot 367.
	mails := auctionFixtureMail(t, buyer)
	if len(mails) != 1 || mails[0].Template != inventory.ClearCubeFragmentID {
		t.Fatalf("expected 3037 mail delivery, got %+v", mails)
	}
	cPlan, err := buyer.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, auctionFixtureCollect(mails[0].ID), time.Now())
	if err != nil || len(cPlan) < 2 {
		t.Fatalf("unified cube collect failed: plan=%+v err=%v", cPlan, err)
	}
	mats, err := store.AccountMaterials(buyer.account)
	if err != nil || mats[inventory.ClearCubeFragmentID] != buyQty {
		t.Fatalf("AccountMaterials[3037] = %d, want %d (err=%v)", mats[inventory.ClearCubeFragmentID], buyQty, err)
	}

	// 2. Seed seller (same account, so shared AccountMaterials already has 200x 3037!) with Soul & untradeable item.
	cubeSlot, _ := inventory.AccountCubeSoulSlot(inventory.ClearCubeFragmentID) // 367
	soulSlot, _ := inventory.AccountCubeSoulSlot(inventory.EpicSoulID)          // 374
	saved, _, _, cerr := store.CommitCharacterEventWithMaterials(ctx, seller.account, seller.role.ID, seller.role.ConfigVersion, "seed-cube-soul", "test",
		func(cur storage.Character) (json.RawMessage, json.RawMessage, map[uint32]uint32, error) {
			b, berr := inventory.ReadBag(cur.State)
			if berr != nil {
				return nil, nil, nil, berr
			}
			b.Items = append(b.Items, inventory.BagItem{Slot: 122, Template: 10159623, Amount: 5}) // untradeable [trade]
			st, serr := inventory.SaveBag(cur.State, b)
			return st, json.RawMessage(`{"ok":true}`), map[uint32]uint32{inventory.EpicSoulID: 3}, serr
		})
	if cerr != nil {
		t.Fatal(cerr)
	}
	saved.WireID = seller.role.WireID
	seller.role = saved

	mkSpaceList := func(space byte, slot uint16, tmpl, count, unit uint32) []byte {
		p := make([]byte, 32)
		p[0] = space
		binary.LittleEndian.PutUint16(p[1:], slot)
		binary.LittleEndian.PutUint32(p[3:], tmpl)
		binary.LittleEndian.PutUint32(p[7:], count)
		binary.LittleEndian.PutUint32(p[11:], 0xffffffff)
		binary.LittleEndian.PutUint32(p[15:], count*unit)
		binary.LittleEndian.PutUint32(p[19:], unit)
		return p
	}

	// Account Soul & untradeable [trade] must be rejected.
	auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionListItem, 10, mkSpaceList(0x23, soulSlot, inventory.EpicSoulID, 1, 1000)), protocol.CmdAuctionListItem, false)
	auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionListItem, 11, mkSpaceList(0, 122, 10159623, 1, 1000)), protocol.CmdAuctionListItem, false)

	// 3. List 100x 3037 directly from Space 0x23 cube slot 367 at fair price (80g -> total 8000, min deposit 100g),
	// and list remaining 100x 3037 at overpriced 9999g then cancel it.
	if buyQty >= 150 {
		listFair := mkSpaceList(0x23, cubeSlot, inventory.ClearCubeFragmentID, 100, 80)
		pFair := auctionNative(t, seller, protocol.CmdAuctionListItem, 12, listFair)
		auctionExpectAck(t, pFair, protocol.CmdAuctionListItem, true)
		if matsAfter, _ := store.AccountMaterials(seller.account); matsAfter[inventory.ClearCubeFragmentID] != buyQty-100 {
			t.Fatalf("after listing 100x 3037, AccountMaterials=%d want=%d", matsAfter[inventory.ClearCubeFragmentID], buyQty-100)
		}

		rem := buyQty - 100
		auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionListItem, 13, mkSpaceList(0, cubeSlot, inventory.ClearCubeFragmentID, rem, 9999)), protocol.CmdAuctionListItem, true)
		if matsEmpty, _ := store.AccountMaterials(seller.account); matsEmpty[inventory.ClearCubeFragmentID] != 0 {
			t.Fatalf("expected 0 remaining 3037 in AccountMaterials, got %d", matsEmpty[inventory.ClearCubeFragmentID])
		}

		// Advance +120s: AI dummy buyer buys the fair 100x 3037 (partial 50) and ignores overpriced 9999g.
		if _, err := market.Tick(ctx, time.Now().Add(120*time.Second)); err != nil {
			t.Fatal(err)
		}
		offers := auctionFixtureOffers(t, seller)
		if len(offers) != 2 || offers[0].Count != 50 || offers[1].UnitPrice != 9999 {
			t.Fatalf("unexpected seller cube offers after AI buy: %+v", offers)
		}

		// Cancel overpriced listing and collect via standalone CMD 134 -> cubes return to AccountMaterials[3037]!
		auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionCancel, 14, binary.LittleEndian.AppendUint64(nil, offers[1].ID)), protocol.CmdAuctionCancel, true)
		sMail := auctionFixtureMail(t, seller)
		var collectIDs []uint64
		for _, m := range sMail {
			collectIDs = append(collectIDs, m.ID)
		}
		collectPlan := auctionNative(t, seller, protocol.CmdAuctionMailboxCollect, 15, auctionFixtureCollect(collectIDs...))
		auctionExpectAck(t, collectPlan, protocol.CmdAuctionMailboxCollect, true)
		if matsRestored, _ := store.AccountMaterials(seller.account); matsRestored[inventory.ClearCubeFragmentID] != rem {
			t.Fatalf("canceled cube listing did not return to AccountMaterials[3037]: got %d want %d", matsRestored[inventory.ClearCubeFragmentID], rem)
		}
	}
}

func TestAuctionAIBotToBotTurnoverAndMarketLimits(t *testing.T) {
	ctx := context.Background()
	store, market, _, _ := newAuctionAIFixture(t)

	histBefore, err := store.AllAuctionTradeHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	countHist := func(m map[uint32][]storage.AuctionHistoryEntry) int {
		n := 0
		for _, rows := range m {
			n += len(rows)
		}
		return n
	}

	// Advance +300s so mature bot offers qualify for bot-to-bot turnover.
	if _, err := market.Tick(ctx, time.Now().Add(300*time.Second)); err != nil {
		t.Fatal(err)
	}

	histAfter, err := store.AllAuctionTradeHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if countHist(histAfter) <= countHist(histBefore) {
		t.Fatalf("expected bot-to-bot turnover to append trade history: before=%d after=%d", countHist(histBefore), countHist(histAfter))
	}

	active, err := store.ListAllActiveAuctionOffers(ctx, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	if len(active) > storage.TownAuctionMarketLimit {
		t.Fatalf("market exceeded limit: %d > %d", len(active), storage.TownAuctionMarketLimit)
	}
	// Check per-bot limits
	perBot := make(map[int64]int)
	for _, o := range active {
		if o.IsBot {
			perBot[o.Seller]++
			if perBot[o.Seller] > storage.TownAuctionSellerLimit {
				t.Fatalf("bot %d exceeded seller limit: %d", o.Seller, perBot[o.Seller])
			}
		}
	}
}

func TestAuctionCategoryBrowseCMD187AndNativeBulkBuyCMD1843(t *testing.T) {
	_, _, buyer, _ := newAuctionAIFixture(t)

	// 1. Live-captured CMD 187 body from runtime/interactive/events.jsonl (Category=10102 Weapon, all filters default)
	liveHex := []byte{
		0x00, 0x00, 0x00, 0x00, 0x76, 0x27, 0x08, 0x00, 0x1f, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x08, 0x03, 0x00, 0x00, 0x00, 0x00, 0xff, 0xff, 0xff, 0x7f, 0x02, 0x00, 0x02, 0x00,
		0x02, 0x00, 0x02, 0x00, 0x02, 0x00, 0x02, 0x00,
	}
	body := make([]byte, 80)
	copy(body, liveHex)

	plan := auctionNative(t, buyer, protocol.CmdAuctionCategoryBrowse, 1, body)
	// Native client expects ACK 186 (CmdAuctionSearch), never ACK 187!
	sAck := auctionExpectAck(t, plan, protocol.CmdAuctionSearch, true)
	total := binary.LittleEndian.Uint32(sAck[1:5])
	count := binary.LittleEndian.Uint16(sAck[5:7])
	if total == 0 || count == 0 {
		t.Fatalf("CMD 187 weapon category browse returned empty ACK 186: total=%d count=%d", total, count)
	}
	row := sAck[7:]
	if bid := binary.LittleEndian.Uint32(row[0x0c:]); bid != 0xffffffff {
		t.Fatalf("ACK 186 row BidPrice = %#x, want 0xffffffff", bid)
	}
	if row[0x18] == 0 {
		t.Fatalf("ACK 186 row RemainingHours = 0, want > 0")
	}

	// 2. Native CMD 1843 bulk-buy confirmation format (u32 tmpl + u8 flag + u32 unit + u32 count + u8 n + n*u64 ids)
	qReq := binary.LittleEndian.AppendUint32(nil, 3166)
	qReq = binary.LittleEndian.AppendUint32(qReq, 20)
	qAck := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionBulkQuote, 2, qReq), protocol.CmdAuctionBulkQuote, true)
	firstID := binary.LittleEndian.Uint64(qAck[6:14])
	unitPrice := binary.LittleEndian.Uint32(qAck[14:18])

	nativeConfirm := make([]byte, 14+8)
	binary.LittleEndian.PutUint32(nativeConfirm[0:4], 3166)
	nativeConfirm[4] = 0
	binary.LittleEndian.PutUint32(nativeConfirm[5:9], unitPrice)
	binary.LittleEndian.PutUint32(nativeConfirm[9:13], 5)
	nativeConfirm[13] = 1
	binary.LittleEndian.PutUint64(nativeConfirm[14:22], firstID)
	buyPlan := auctionNative(t, buyer, protocol.CmdAuctionBulkQuote, 3, nativeConfirm)
	bAck := auctionExpectAck(t, buyPlan, protocol.CmdAuctionBulkQuote, true)
	if bAck[5] != 1 || binary.LittleEndian.Uint64(bAck[6:14]) != firstID || binary.LittleEndian.Uint32(bAck[18:22]) != 5 {
		t.Fatalf("CMD 1843 native bulk buy ACK unexpected: %x", bAck)
	}
	if len(buyPlan) < 2 || buyPlan[1].ID != 14 {
		t.Fatalf("expected NOTI 14 gold update on CMD 1843 bulk buy, got %+v", buyPlan)
	}
}

func TestTownAuctionAIRandomizedNamesAndExpandedInventory(t *testing.T) {
	if storage.TownAuctionMarketLimit != 1200 {
		t.Fatalf("TownAuctionMarketLimit = %d, want 1200", storage.TownAuctionMarketLimit)
	}
	namesA := generateRandomAINames(101, auctionBotSellerCount)
	namesB := generateRandomAINames(202, auctionBotSellerCount)
	if len(namesA) != auctionBotSellerCount || len(namesB) != auctionBotSellerCount {
		t.Fatalf("unexpected generated name counts: %d, %d", len(namesA), len(namesB))
	}
	seenA := make(map[string]bool, len(namesA))
	for _, n := range namesA {
		if !isValidAIName(n) || seenA[n] {
			t.Fatalf("invalid or duplicate AI name %q", n)
		}
		for i := 0; i < len(n); i++ {
			if n[i] < 0x20 || n[i] > 0x7e {
				t.Fatalf("AI seller name %q contains non-ASCII byte %#x", n, n[i])
			}
		}
		seenA[n] = true
		if n == "SeriaMarket" || n == "Alton" {
			t.Fatalf("found legacy hardcoded English seller name %q", n)
		}
	}
	if namesA[0] == namesB[0] && namesA[1] == namesB[1] {
		t.Fatalf("expected randomized seller orderings across distinct seeds")
	}

	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "auction_expanded.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	makeEq := func(id uint32, eqType, path string, lv int32, rar int32) inventory.EquipmentDefinition {
		return inventory.EquipmentDefinition{
			ID: id, Path: path,
			Fields: map[string][]pvf.Token{
				"[attach type]":    {{Type: 6, Text: "[free]"}},
				"[equipment type]": {{Type: 6, Text: eqType}},
				"[minimum level]":  {{Type: 0, Value: lv}},
				"[rarity]":         {{Type: 0, Value: rar}},
				"[durability]":     {{Type: 0, Value: 40}},
			},
		}
	}
	eqCat := &inventory.EquipmentCatalog{
		Rows: []inventory.EquipmentDefinition{
			makeEq(90001, "[weapon]", "equipment/character/swordman/weapon/ssword/low.equ", 15, 1),
			makeEq(90002, "[weapon]", "equipment/character/swordman/weapon/katana/mid.equ", 45, 2),
			makeEq(90003, "[weapon]", "equipment/character/gunner/weapon/revolver/hi.equ", 95, 3),
			makeEq(90011, "[coat]", "equipment/character/common/coat/c1.equ", 20, 1),
			makeEq(90012, "[shoulder]", "equipment/character/common/shoulder/s1.equ", 40, 2),
			makeEq(90013, "[pants]", "equipment/character/common/pants/p1.equ", 65, 2),
			makeEq(90014, "[shoes]", "equipment/character/common/shoes/sh1.equ", 85, 3),
			makeEq(90015, "[waist]", "equipment/character/common/waist/w1.equ", 100, 3),
			makeEq(90021, "[ring]", "equipment/character/common/ring/r1.equ", 30, 2),
			makeEq(90022, "[amulet]", "equipment/character/common/amulet/a1.equ", 60, 2),
			makeEq(90023, "[wrist]", "equipment/character/common/wrist/wr1.equ", 95, 3),
			makeEq(90031, "[support]", "equipment/character/common/support/su1.equ", 60, 2),
			makeEq(90032, "[magic stone]", "equipment/character/common/mstone/ms1.equ", 75, 2),
			makeEq(90033, "[earring]", "equipment/character/common/earring/er1.equ", 95, 3),
		},
	}

	market := newTownAuctionAIMarket(store, nil, eqCat)
	added, err := market.Tick(ctx, time.Now())
	if err != nil {
		t.Fatalf("market.Tick: %v", err)
	}
	if added == 0 {
		t.Fatal("expected expanded AI offers to be stocked")
	}
	offers, err := store.ListAllActiveAuctionOffers(ctx, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	catSeen := make(map[uint16]int)
	sellerCounts := make(map[int64]int)
	tmplSeen := make(map[uint32]bool)
	for _, o := range offers {
		catSeen[auctionCategoryTop(o.Category)]++
		sellerCounts[o.Seller]++
		tmplSeen[o.Template] = true
		if sellerCounts[o.Seller] > storage.TownAuctionSellerLimit {
			t.Fatalf("seller %d exceeded TownAuctionSellerLimit (%d > %d)", o.Seller, sellerCounts[o.Seller], storage.TownAuctionSellerLimit)
		}
		if o.IsBot && !isValidAIName(o.BotName) {
			t.Fatalf("invalid AI bot seller name %q", o.BotName)
		}
	}
	for _, cat := range []uint16{13000, 36000, 33000, 30000, 12500, 10000, 11000, 12000, 32000} {
		if catSeen[cat] == 0 {
			t.Fatalf("expected AI listings in category %d, counts=%v", cat, catSeen)
		}
	}
	if !tmplSeen[90001] || !tmplSeen[90011] || !tmplSeen[90014] || !tmplSeen[90021] || !tmplSeen[90033] {
		t.Fatalf("expected low/mid/high subslot equipment diversity in market, seen low=%v coat=%v shoes=%v ring=%v earring=%v",
			tmplSeen[90001], tmplSeen[90011], tmplSeen[90014], tmplSeen[90021], tmplSeen[90033])
	}
}

func TestTownAuctionAIPolicyScalingAndToggle(t *testing.T) {
	ctx := context.Background()
	store, _, buyer, seller := newAuctionAIFixture(t)

	polPath := filepath.Join(t.TempDir(), "ai_policy.json")
	writePolicy := func(pol events.AIPolicy) {
		b, merr := json.Marshal(pol)
		if merr != nil {
			t.Fatal(merr)
		}
		if werr := os.WriteFile(polPath, b, 0600); werr != nil {
			t.Fatal(werr)
		}
	}

	market := newTownAuctionAIMarket(store, nil, nil)
	market.SetPolicyPath(polPath)

	// 1. Scale far above legacy TownAuctionMarketLimit (1200) -> e.g. 5000 bot listings (and verify max 20000 policy clamp)
	hi := events.DefaultAIPolicy()
	hi.Auction.TargetListings = 5000
	hi.Auction.MaxPerTemplate = 50
	writePolicy(hi)
	if _, err := market.Tick(ctx, time.Now()); err != nil {
		t.Fatalf("scale up Tick: %v", err)
	}
	activeUp, err := store.ListAllActiveAuctionOffers(ctx, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	if len(activeUp) != 5000 {
		t.Fatalf("scaled-up bot listings = %d, want 5000", len(activeUp))
	}

	// 1b. Verify real player can STILL list an item on Auction Hall even when bot count (5000) >> TownAuctionMarketLimit (1200)
	listReq := make([]byte, 32)
	binary.LittleEndian.PutUint16(listReq[1:], 121)
	binary.LittleEndian.PutUint32(listReq[3:], 3166)
	binary.LittleEndian.PutUint32(listReq[7:], 10)
	binary.LittleEndian.PutUint32(listReq[11:], 0xffffffff)
	binary.LittleEndian.PutUint32(listReq[15:], 5000)
	binary.LittleEndian.PutUint32(listReq[19:], 500)
	listAck := auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionListItem, 1, listReq), protocol.CmdAuctionListItem, true)
	if len(listAck) == 0 || listAck[0] != 1 {
		t.Fatalf("expected player auction list to succeed with 5000 bot offers present, got %x", listAck)
	}
	buyerOffers, err := store.TownAuctionOffersAt(ctx, buyer.account, buyer.role.ID, false, nil, time.Now().Unix())
	if err != nil || len(buyerOffers) != 5001 {
		t.Fatalf("TownAuctionOffersAt = (%d, %v), want 5001", len(buyerOffers), err)
	}

	// 2. Scale down -> e.g. 120 bot listings immediately trims excess (while leaving real player listing intact)
	lo := hi
	lo.Auction.TargetListings = 120
	lo.Auction.BuyPlayerOffers = false
	writePolicy(lo)
	if _, err := market.Tick(ctx, time.Now()); err != nil {
		t.Fatalf("scale down Tick: %v", err)
	}
	activeDown, err := store.ListAllActiveAuctionOffers(ctx, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	botDown := 0
	playerDown := 0
	for _, o := range activeDown {
		if o.IsBot {
			botDown++
		} else {
			playerDown++
		}
	}
	if botDown != 120 || playerDown != 1 {
		t.Fatalf("scaled-down offers = (bot=%d, player=%d), want (120, 1)", botDown, playerDown)
	}

	// 3. Disable Auction AI -> clears all bot listings cleanly while keeping real player listing intact
	off := lo
	off.Auction.Enabled = false
	writePolicy(off)
	if _, err := market.Tick(ctx, time.Now()); err != nil {
		t.Fatalf("disable Tick: %v", err)
	}
	activeOff, err := store.ListAllActiveAuctionOffers(ctx, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	if len(activeOff) != 1 || activeOff[0].IsBot {
		t.Fatalf("disabled offers = %+v, want only 1 player listing", activeOff)
	}
}

func TestTownAuctionAIDynamicRealtimeChurnAndPriceWaves(t *testing.T) {
	ctx := context.Background()
	store, market, _, _ := newAuctionAIFixture(t)

	snapAt := func(sec int64) (map[uint64]uint32, int) {
		offers, err := store.ListAllActiveAuctionOffers(ctx, sec)
		if err != nil {
			t.Fatal(err)
		}
		m := make(map[uint64]uint32, len(offers))
		for _, o := range offers {
			if o.IsBot {
				m[o.ID] = o.UnitPrice
			}
		}
		hist, err := store.AllAuctionTradeHistory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		hCount := 0
		for _, rows := range hist {
			hCount += len(rows)
		}
		return m, hCount
	}

	t0 := time.Now().Add(20 * time.Second)
	beforeIDs, histBefore := snapAt(t0.Unix())

	// Sub-5s PulseIfStale should skip to keep paginated search consistent.
	if _, err := market.PulseIfStale(ctx, t0.Add(-15*time.Second), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	sameIDs, _ := snapAt(t0.Unix())
	if len(sameIDs) != len(beforeIDs) {
		t.Fatalf("sub-window PulseIfStale unexpectedly changed count: %d -> %d", len(beforeIDs), len(sameIDs))
	}

	// Advancing >= 20s triggers dynamic bot turnover, listing rotation, and trend drift.
	t1 := t0.Add(25 * time.Second)
	if _, err := market.PulseIfStale(ctx, t1, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	t2 := t1.Add(25 * time.Second)
	if _, err := market.PulseIfStale(ctx, t2, 5*time.Second); err != nil {
		t.Fatal(err)
	}

	afterIDs, histAfter := snapAt(t2.Unix())
	if histAfter <= histBefore {
		t.Fatalf("expected active bot trades to append trade history: before=%d after=%d", histBefore, histAfter)
	}
	removed := 0
	for id := range beforeIDs {
		if _, ok := afterIDs[id]; !ok {
			removed++
		}
	}
	added := 0
	for id := range afterIDs {
		if _, ok := beforeIDs[id]; !ok {
			added++
		}
	}
	if removed < 6 || added < 6 {
		t.Fatalf("expected lively real-time churn over 2 pulses, got removed=%d added=%d", removed, added)
	}
}

func TestAuctionEquipmentRowWireOffsetsAndBackfill(t *testing.T) {
	// 1. Verify AuctionEquipmentRow places fields at DFO_unpacked.exe stItemInfo offsets (0x14391a9e0).
	rec := inventory.AuctionEquipmentRow(inventory.BagEquipment{
		Slot:            12,
		Template:        101030293,
		CreatureID:      0x11223344,
		Upgrade:         12,
		Durability:      42,
		EnchantCard:     10002345,
		EnchantUpgrade:  3,
		AmplifyType:     2,
		AmplifyValue:    77,
		SeparateUpgrade: 7,
	})
	if rec[6] != 12 {
		t.Fatalf("AuctionEquipmentRow +0x06 upgrade = %d, want 12", rec[6])
	}
	if got := binary.LittleEndian.Uint32(rec[7:11]); got != 0x11223344 {
		t.Fatalf("AuctionEquipmentRow +0x07 data = %#x, want 0x11223344", got)
	}
	if got := binary.LittleEndian.Uint16(rec[0x0b:0x0d]); got != 42 {
		t.Fatalf("AuctionEquipmentRow +0x0b durability = %d, want 42", got)
	}
	if got := binary.LittleEndian.Uint32(rec[0x0d:0x11]); got != 10002345 {
		t.Fatalf("AuctionEquipmentRow +0x0d enchantCard = %d, want 10002345", got)
	}
	if rec[0x11] != 2 || binary.LittleEndian.Uint16(rec[0x12:0x14]) != 77 {
		t.Fatalf("AuctionEquipmentRow amplify = (%d,%d), want (2,77)", rec[0x11], binary.LittleEndian.Uint16(rec[0x12:0x14]))
	}
	if rec[0x41] != 3 || rec[0x43] != 7 {
		t.Fatalf("AuctionEquipmentRow (+0x41,+0x43) = (%d,%d), want (3,7)", rec[0x41], rec[0x43])
	}

	// Verify ACK 186 search row preserves +0x06 (+0x1f in 0x110 row) & +0x43 (+0x5c in 0x110 row).
	eqJSON, _ := json.Marshal(inventory.BagEquipment{
		Template:        101030293,
		Durability:      42,
		Upgrade:         11,
		SeparateUpgrade: 6,
		AmplifyType:     1,
		AmplifyValue:    55,
	})
	matRow := offerToMaterialRow(storage.TownAuctionOffer{
		ID:         9991,
		Template:   101030293,
		Category:   10000,
		ItemKind:   "equipment",
		Count:      1,
		UnitPrice:  50000,
		Upgrade:    11,
		Durability: 42,
		Equipment:  eqJSON,
		ExpiresAt:  time.Now().Add(8 * time.Hour).Unix(),
	}, time.Now().Unix())
	ack, err := protocol.AuctionPagedList(protocol.CmdAuctionSearch, 1, []protocol.AuctionMaterialRow{matRow})
	if err != nil || len(ack) != 7+protocol.AuctionRowSize {
		t.Fatalf("AuctionPagedList failed: len=%d err=%v", len(ack), err)
	}
	rowBytes := ack[7:]
	if rowBytes[0x19+0x06] != 11 {
		t.Fatalf("ACK 186 row[0x19+0x06] = %d, want 11", rowBytes[0x19+0x06])
	}
	if rowBytes[0x19+0x43] != 6 {
		t.Fatalf("ACK 186 row[0x19+0x43] = %d, want 6", rowBytes[0x19+0x43])
	}

	// 2. Verify Tick backfills +0 bot equipment (including accessories 12000).
	ctx := context.Background()
	_, baseMarket, _, _ := newAuctionAIFixture(t)
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "backfill.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	market := &townAuctionAIMarket{
		store:   store,
		catalog: baseMarket.catalog,
		rules:   baseMarket.rules,
	}
	now := time.Now().Unix()

	var seedOffers []storage.TownAuctionOffer
	cats := []uint16{10000, 11000, 12000, 12500}
	for _, c := range cats {
		pool := market.catalog.lists[c]
		if len(pool) == 0 {
			continue
		}
		for i := 0; i < 10; i++ {
			m := pool[i%len(pool)]
			seedOffers = append(seedOffers, storage.TownAuctionOffer{
				SellerAccount: auctionBotAccountID,
				Seller:        auctionBotSellerBaseID - int64(i%auctionBotSellerCount),
				IsBot:         true,
				BotName:       "BackfillBot",
				Template:      m.Template,
				Category:      m.Category,
				ItemKind:      "equipment",
				Count:         1,
				UnitPrice:     m.BasePrice,
				Upgrade:       0,
				Durability:    m.Durability,
				Rarity:        m.Rarity,
				MinLevel:      m.MinLevel,
				CreatedAt:     now - 30,
				ExpiresAt:     now + 36000,
			})
		}
	}
	if len(seedOffers) < 20 {
		t.Fatalf("expected seeded equipment categories, got %d", len(seedOffers))
	}
	if _, err := store.PutBotAuctionOffersWithLimit(ctx, seedOffers, storage.TownAuctionMarketLimit, storage.TownAuctionSellerLimit); err != nil {
		t.Fatal(err)
	}

	if _, err := market.Tick(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	after, err := store.ListAllActiveAuctionOffers(ctx, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	eqTot, eqUpg, accUpg := 0, 0, 0
	for _, o := range after {
		if o.IsBot && o.ItemKind == "equipment" && isUpgradableAuctionCategory(o.Category) {
			eqTot++
			if o.Upgrade > 0 {
				eqUpg++
				if auctionCategoryTop(o.Category) == 12000 {
					accUpg++
				}
			}
		}
	}
	if eqTot == 0 || eqUpg*100/eqTot < 45 {
		t.Fatalf("expected backfill to upgrade >=45%% of bot equipment, got %d/%d", eqUpg, eqTot)
	}
	if accUpg == 0 {
		t.Fatalf("expected accessory (12000) bot offers to receive non-zero upgrades, got 0")
	}
}

func TestAuctionLiveCMD186SearchUS100CategoriesAndLegacyBackfill(t *testing.T) {
	ctx := context.Background()
	_, _, buyer, _ := newAuctionAIFixture(t)

	// 1. Replay the exact 96-byte live CMD 186 payload captured for Clear Cube Fragment (3037).
	liveHex := "00000000001f013fc7dd0b00000000000000000000000000080300000000ffffff7f0200020002000200020002000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"
	liveBody, err := hex.DecodeString(liveHex)
	if err != nil {
		t.Fatal(err)
	}
	ack3037 := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionSearch, 1, liveBody), protocol.CmdAuctionSearch, true)
	cnt3037 := int(binary.LittleEndian.Uint16(ack3037[5:7]))
	if cnt3037 == 0 || len(ack3037) != 7+cnt3037*protocol.AuctionRowSize {
		t.Fatalf("live CMD 186 (3037) unexpected reply cnt=%d len=%d", cnt3037, len(ack3037))
	}
	for i := 0; i < cnt3037; i++ {
		tmpl := binary.LittleEndian.Uint32(ack3037[7+i*protocol.AuctionRowSize+0x19+2:])
		if tmpl != inventory.ClearCubeFragmentID {
			t.Fatalf("live CMD 186 row %d template=%d, want %d", i, tmpl, inventory.ClearCubeFragmentID)
		}
	}

	// 2. CMD 187 Category Browse across every real US100 client category & leaf filter.
	makeBrowse := func(cat uint16) []byte {
		b := make([]byte, 80) // 76 padded to 16
		binary.LittleEndian.PutUint16(b[4:6], cat)
		b[6] = 8
		b[8] = 0x1f
		b[10] = 110
		b[18] = 8
		b[19] = 3
		binary.LittleEndian.PutUint32(b[24:28], 0x7fffffff)
		for i := 0; i < 6; i++ {
			binary.LittleEndian.PutUint16(b[28+i*2:30+i*2], 2)
		}
		return b
	}
	catExpect := map[uint16]uint32{
		13001: 1005,      // Consumables (not cubes)
		13002: 3037,      // Materials (cubes/mats)
		36100: 3600,      // Monster Cards
		36200: 2600294,   // Enchant Beads
		30001: 2500018,   // Red Emblems
		12500: 500330549, // Titles
		33004: 3227,      // Profession Materials
	}
	for _, cat := range []uint16{13001, 13002, 36100, 36200, 30001, 12500, 33004, 32200, 10101, 11105, 12002} {
		ack := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionCategoryBrowse, 2, makeBrowse(cat)), protocol.CmdAuctionSearch, true)
		cnt := int(binary.LittleEndian.Uint16(ack[5:7]))
		if cnt == 0 || len(ack) != 7+cnt*protocol.AuctionRowSize {
			t.Fatalf("CMD 187 cat=%d returned empty/invalid cnt=%d len=%d", cat, cnt, len(ack))
		}
		if cat == 13002 {
			for i := 0; i < cnt; i++ {
				tmpl := binary.LittleEndian.Uint32(ack[7+i*protocol.AuctionRowSize+0x19+2:])
				if tmpl == 1005 || tmpl == 3227 || tmpl == 3600 {
					t.Fatalf("CMD 187 cat=13002 leaked non-material template %d", tmpl)
				}
			}
		}
		if wantTmpl, ok := catExpect[cat]; ok {
			found := false
			for i := 0; i < cnt; i++ {
				tmpl := binary.LittleEndian.Uint32(ack[7+i*protocol.AuctionRowSize+0x19+2:])
				if tmpl == wantTmpl {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("CMD 187 cat=%d missing expected template %d in first %d rows", cat, wantTmpl, cnt)
			}
		}
	}

	// 3. Startup categoriesBackfilled migrates legacy DB category codes to US100 codes in place.
	migStore, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "cat_mig.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer migStore.Close()
	cfg := filepath.Join("..", "..", "configs", "us100")
	lootCat, err := catalog.LoadLoot(filepath.Join(cfg, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(filepath.Join(cfg, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	legacyOffers := []struct {
		tmpl   uint32
		oldCat uint16
		newCat uint16
		kind   string
		price  uint32
	}{
		{3037, 14000, 13002, "stackable", 80},
		{3227, 17000, 33004, "stackable", 1600},
		{3600, 15000, 36100, "stackable", 180000},
		{2500018, 33000, 30001, "stackable", 160000},
		{500330549, 31000, 12500, "equipment", 450000},
	}
	var toSeed []storage.TownAuctionOffer
	for i, s := range legacyOffers {
		toSeed = append(toSeed, storage.TownAuctionOffer{
			SellerAccount: auctionBotAccountID,
			Seller:        auctionBotSellerBaseID - int64(i),
			IsBot:         true,
			BotName:       "LegacyCatBot",
			Template:      s.tmpl,
			Category:      s.oldCat,
			ItemKind:      s.kind,
			Count:         1,
			UnitPrice:     s.price,
			CreatedAt:     now - 5,
			ExpiresAt:     now + 36000,
		})
	}
	if _, err := migStore.PutBotAuctionOffers(ctx, toSeed); err != nil {
		t.Fatal(err)
	}
	migMarket := newTownAuctionAIMarket(migStore, &loot.Service{Store: migStore, Catalog: lootCat, Equipment: eqCat}, eqCat)
	if _, err := migMarket.Tick(ctx, time.Unix(now, 0)); err != nil {
		t.Fatal(err)
	}
	migrated, err := migStore.ListAllActiveAuctionOffers(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range legacyOffers {
		matched := false
		for _, o := range migrated {
			if o.BotName == "LegacyCatBot" && o.Template == want.tmpl {
				if o.Category != want.newCat {
					t.Fatalf("template %d category = %d, want migrated %d", want.tmpl, o.Category, want.newCat)
				}
				matched = true
			}
		}
		if !matched {
			t.Fatalf("missing LegacyCatBot offer for template %d", want.tmpl)
		}
	}
}

func TestAuctionWindowOpenAutoListing(t *testing.T) {
	openBody := make([]byte, 40)
	for i := 8; i < 40; i++ {
		openBody[i] = 0xff
	}
	if !isAuctionWindowOpenUsage(openBody) {
		t.Fatal("expected CMD 585 type=0 arg=0 -1 fillers to match isAuctionWindowOpenUsage")
	}

	closeBody := append([]byte(nil), openBody...)
	closeBody[0] = 1
	if isAuctionWindowOpenUsage(closeBody) {
		t.Fatal("expected CMD 585 type=1 close frame not to match isAuctionWindowOpenUsage")
	}

	otherBody := append([]byte(nil), openBody...)
	otherBody[0] = 0x0f
	otherBody[4] = 0x7f
	otherBody[7] = 0x01
	if isAuctionWindowOpenUsage(otherBody) {
		t.Fatal("expected CMD 585 type=0x0f frame not to match isAuctionWindowOpenUsage")
	}

	if isAuctionWindowOpenUsage(openBody[:8]) {
		t.Fatal("expected 8-byte CMD 585 frame not to match isAuctionWindowOpenUsage")
	}

	_, _, buyer, _ := newAuctionAIFixture(t)
	plan := buyer.townAuctionOpenListingPlan(context.Background())
	if len(plan) != 1 {
		t.Fatalf("expected 1 unsolicited ACK 186 packet on auction open, got %d", len(plan))
	}
	pkt := plan[0]
	if pkt.Kind != 1 || pkt.ID != protocol.CmdAuctionSearch {
		t.Fatalf("unexpected open plan packet header: Kind=%d ID=%d, want Kind=1 ID=%d", pkt.Kind, pkt.ID, protocol.CmdAuctionSearch)
	}
	if len(pkt.Payload) != 7+60*protocol.AuctionRowSize || pkt.Payload[0] != 1 {
		t.Fatalf("unexpected open plan payload: ok=%v len=%d want %d", pkt.Payload[0], len(pkt.Payload), 7+60*protocol.AuctionRowSize)
	}
	total := binary.LittleEndian.Uint32(pkt.Payload[1:5])
	count := binary.LittleEndian.Uint16(pkt.Payload[5:7])
	if total <= 60 || count != 60 {
		t.Fatalf("unexpected open plan totals: total=%d count=%d, want total>60 count=60", total, count)
	}

	buyer.townAuctionAI = nil
	if nilPlan := buyer.townAuctionOpenListingPlan(context.Background()); nilPlan != nil {
		t.Fatalf("expected nil open plan when townAuctionAI is disabled, got %+v", nilPlan)
	}
}

func TestAuctionCatalogSkipsNamelessStackables(t *testing.T) {
	lootCat := catalog.LootCatalog{
		Items: map[uint32]catalog.LootItem{
			50050337: {
				ID:            50050337,
				Kind:          "stackable",
				StackableType: "[monster tarot card]",
				StackLimit:    1000,
				Rarity:        0,
				Nameless:      true,
			},
			50050338: {
				ID:            50050338,
				Kind:          "stackable",
				StackableType: "[monster tarot card]",
				StackLimit:    1000,
				Rarity:        1,
				Nameless:      false,
			},
		},
	}
	lootSvc := &loot.Service{Catalog: lootCat}
	idx := buildAuctionCatalogIndex(lootSvc, nil)
	if idx.IsTradeable(50050337) {
		t.Fatal("expected nameless stackable 50050337 to be excluded from tradeable auction catalog")
	}
	if _, ok := idx.Lookup(50050337); ok {
		t.Fatal("expected Lookup(50050337) to return false for nameless stackable")
	}
	if !idx.IsTradeable(50050338) {
		t.Fatal("expected named stackable 50050338 to remain tradeable")
	}

	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "nameless_purge.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lootSvc.Store = st

	now := time.Now().Unix()
	if _, err := st.PutBotAuctionOffers(ctx, []storage.TownAuctionOffer{{
		SellerAccount: auctionBotAccountID,
		Seller:        auctionBotSellerBaseID,
		IsBot:         true,
		BotName:       "StaleNamelessBot",
		Template:      50050337,
		Category:      36200,
		ItemKind:      "stackable",
		Count:         1,
		UnitPrice:     1000,
		CreatedAt:     now - 10,
		ExpiresAt:     now + 36000,
	}}); err != nil {
		t.Fatal(err)
	}

	market := newTownAuctionAIMarket(st, lootSvc, nil)
	if _, err := market.Tick(ctx, time.Unix(now, 0)); err != nil {
		t.Fatal(err)
	}
	active, err := st.ListAllActiveAuctionOffers(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range active {
		if o.Template == 50050337 {
			t.Fatalf("expected stale nameless bot offer %+v to be purged on Tick", o)
		}
	}
}

func TestAuctionStrictCategoryLevelRarityFameAndRefineFilters(t *testing.T) {
	ctx := context.Background()
	store, market, buyer, _ := newAuctionAIFixture(t)
	eqCat := buyer.characters.Equipment

	makeBrowse := func(cat uint16, rarity, minUpg, maxUpg, minLv, maxLv, minRef, maxRef byte, minFame, maxFame uint32) []byte {
		b := make([]byte, 80)
		binary.LittleEndian.PutUint16(b[4:6], cat)
		b[6] = rarity
		b[7] = minUpg
		b[8] = maxUpg
		b[9] = minLv
		b[10] = maxLv
		b[17] = minRef
		b[18] = maxRef
		b[19] = 3
		binary.LittleEndian.PutUint32(b[20:24], minFame)
		binary.LittleEndian.PutUint32(b[24:28], maxFame)
		for i := 0; i < 6; i++ {
			binary.LittleEndian.PutUint16(b[28+i*2:30+i*2], 2)
		}
		return b
	}
	extractTemplates := func(ack []byte) []uint32 {
		cnt := int(binary.LittleEndian.Uint16(ack[5:7]))
		if len(ack) != 7+cnt*protocol.AuctionRowSize {
			t.Fatalf("unexpected ACK 186 len=%d cnt=%d", len(ack), cnt)
		}
		out := make([]uint32, cnt)
		for i := 0; i < cnt; i++ {
			out[i] = binary.LittleEndian.Uint32(ack[7+i*protocol.AuctionRowSize+0x19+2:])
		}
		return out
	}

	// 1. Strict weapon leaf filter (10105 Greatsword) and class parent filter (10101 Slayer weapons).
	for _, tc := range []struct {
		cat    uint16
		check  func(leaf uint16) bool
		detail string
	}{
		{10105, func(leaf uint16) bool { return leaf == 10105 }, "Greatsword 10105"},
		{10101, func(leaf uint16) bool { return leaf >= 10102 && leaf <= 10106 }, "Slayer weapons 10101"},
		{11105, func(leaf uint16) bool { return leaf == 11105 }, "Plate Coat 11105"},
		{11100, func(leaf uint16) bool { return leaf >= 11101 && leaf <= 11105 }, "All Coats 11100"},
		{12002, func(leaf uint16) bool { return leaf == 12002 }, "Ring 12002"},
		{32200, func(leaf uint16) bool { return leaf == 32200 }, "Earring 32200"},
	} {
		ack := auctionExpectAck(
			t,
			auctionNative(t, buyer, protocol.CmdAuctionCategoryBrowse, 1, makeBrowse(tc.cat, 8, 0, 0x1f, 0, 110, 0, 8, 0, 0x7fffffff)),
			protocol.CmdAuctionSearch,
			true,
		)
		tmpls := extractTemplates(ack)
		if len(tmpls) == 0 {
			t.Fatalf("expected non-empty results for %s", tc.detail)
		}
		for _, tmpl := range tmpls {
			meta, ok := market.catalog.Lookup(tmpl)
			if !ok {
				t.Fatalf("missing catalog meta for returned template %d", tmpl)
			}
			if !tc.check(meta.Category) {
				t.Fatalf("%s leaked wrong category template=%d cat=%d", tc.detail, tmpl, meta.Category)
			}
		}
	}

	// 2. Level range filter (Lv.80..100) must exclude MinLevel=0 stackables and out-of-range gear.
	lvAck := auctionExpectAck(
		t,
		auctionNative(t, buyer, protocol.CmdAuctionCategoryBrowse, 2, makeBrowse(protocol.AuctionCategoryAll, 8, 0, 0x1f, 80, 100, 0, 8, 0, 0x7fffffff)),
		protocol.CmdAuctionSearch,
		true,
	)
	for _, tmpl := range extractTemplates(lvAck) {
		meta, ok := market.catalog.Lookup(tmpl)
		if !ok || meta.MinLevel < 80 || meta.MinLevel > 100 {
			t.Fatalf("Lv.80..100 filter leaked template=%d meta=%+v", tmpl, meta)
		}
	}

	// 3. Rarity filter (2 = Rare) returns only Rare items.
	rarAck := auctionExpectAck(
		t,
		auctionNative(t, buyer, protocol.CmdAuctionCategoryBrowse, 3, makeBrowse(protocol.AuctionCategoryAll, 2, 0, 0x1f, 0, 110, 0, 8, 0, 0x7fffffff)),
		protocol.CmdAuctionSearch,
		true,
	)
	rarTmpls := extractTemplates(rarAck)
	if len(rarTmpls) == 0 {
		t.Fatal("expected non-empty results for Rarity=2 filter")
	}
	for _, tmpl := range rarTmpls {
		meta, ok := market.catalog.Lookup(tmpl)
		if !ok || meta.Rarity != 2 {
			t.Fatalf("Rarity=2 filter leaked template=%d rarity=%d", tmpl, meta.Rarity)
		}
	}

	// 4. Fame filter (bytes [20:28]) filters by Adventurer Fame rather than gold price and excludes stackables (fame=0).
	now := time.Now().Unix()
	var greatswordMeta auctionItemMeta
	for _, m := range market.catalog.lists[10000] {
		if m.Category == 10105 && m.MinLevel >= 95 {
			greatswordMeta = m
			break
		}
	}
	if greatswordMeta.Template == 0 {
		t.Fatal("expected Lv>=95 greatsword in catalog")
	}
	highFame := eqCat.EquipmentItemFame(inventory.BagEquipment{Template: greatswordMeta.Template, Upgrade: 12, SeparateUpgrade: 5})
	if highFame < 100 {
		t.Fatalf("expected meaningful equipment fame for upgraded greatsword, got %d", highFame)
	}
	lowFame := eqCat.EquipmentItemFame(inventory.BagEquipment{Template: greatswordMeta.Template, Upgrade: 0, SeparateUpgrade: 0})
	eqHighRaw, _ := json.Marshal(inventory.BagEquipment{Template: greatswordMeta.Template, Durability: 35, Upgrade: 12, SeparateUpgrade: 5})
	if _, err := store.PutBotAuctionOffers(ctx, []storage.TownAuctionOffer{
		{
			SellerAccount: auctionBotAccountID,
			Seller:        auctionBotSellerBaseID - 500,
			IsBot:         true,
			BotName:       "FameRefineHigh",
			Template:      greatswordMeta.Template,
			Category:      10105,
			ItemKind:      "equipment",
			Count:         1,
			UnitPrice:     1000, // low gold price! proves fame filter is NOT checking gold price
			Upgrade:       12,
			Durability:    35,
			Equipment:     eqHighRaw,
			Rarity:        greatswordMeta.Rarity,
			MinLevel:      greatswordMeta.MinLevel,
			CreatedAt:     now - 5,
			ExpiresAt:     now + 36000,
		},
	}); err != nil {
		t.Fatal(err)
	}
	fameAck := auctionExpectAck(
		t,
		auctionNative(t, buyer, protocol.CmdAuctionCategoryBrowse, 4, makeBrowse(10105, 8, 0, 0x1f, 0, 110, 5, 8, highFame, highFame)),
		protocol.CmdAuctionSearch,
		true,
	)
	fameTmpls := extractTemplates(fameAck)
	if len(fameTmpls) == 0 {
		t.Fatalf("expected Fame=%d Refine=5..8 query to match FameRefineHigh (lowFame=%d)", highFame, lowFame)
	}
	for i := 0; i < len(fameTmpls); i++ {
		off := 7 + i*protocol.AuctionRowSize
		upg := fameAck[off+0x19+6]
		if upg < 12 {
			t.Fatalf("expected only upgraded/high-fame row, got upgrade=%d tmpl=%d", upg, fameTmpls[i])
		}
	}

	// 5. CMD 186 keyword search also enforces selected Category filter.
	kwBody := make([]byte, 96)
	binary.LittleEndian.PutUint32(kwBody[0:4], 0)
	kwBody[5] = 0x1f
	kwBody[6] = 2 // 2 templates: Clear Cube Fragment (13002) and Greatsword (10105)
	binary.LittleEndian.PutUint16(kwBody[7:9], 10105)
	binary.LittleEndian.PutUint32(kwBody[9:13], inventory.ClearCubeFragmentID)
	binary.LittleEndian.PutUint32(kwBody[17:21], greatswordMeta.Template)
	base := 9 + 8*2
	kwBody[base+7] = 8
	kwBody[base+8] = 3
	binary.LittleEndian.PutUint32(kwBody[base+13:base+17], 0x7fffffff)
	kwAck := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionSearch, 5, kwBody), protocol.CmdAuctionSearch, true)
	kwTmpls := extractTemplates(kwAck)
	if len(kwTmpls) == 0 {
		t.Fatal("expected CMD 186 search with category 10105 to return greatsword")
	}
	for _, tmpl := range kwTmpls {
		if tmpl == inventory.ClearCubeFragmentID {
			t.Fatal("CMD 186 search with category=10105 leaked 3037 (13002)")
		}
	}

	// 6. Legacy 10000/11000/12000 DB backfill migrates to exact leaf categories.
	var coatMeta, ringMeta auctionItemMeta
	for _, m := range market.catalog.lists[11000] {
		if m.Category == 11105 {
			coatMeta = m
			break
		}
	}
	for _, m := range market.catalog.lists[12000] {
		if m.Category == 12002 {
			ringMeta = m
			break
		}
	}
	migStore, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "leaf_mig.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer migStore.Close()
	if _, err := migStore.PutBotAuctionOffers(ctx, []storage.TownAuctionOffer{
		{
			SellerAccount: auctionBotAccountID, Seller: auctionBotSellerBaseID - 1, IsBot: true, BotName: "LeafMig",
			Template: greatswordMeta.Template, Category: 10000, ItemKind: "equipment", Count: 1, UnitPrice: 10000,
			CreatedAt: now - 5, ExpiresAt: now + 36000,
		},
		{
			SellerAccount: auctionBotAccountID, Seller: auctionBotSellerBaseID - 2, IsBot: true, BotName: "LeafMig",
			Template: coatMeta.Template, Category: 11000, ItemKind: "equipment", Count: 1, UnitPrice: 10000,
			CreatedAt: now - 5, ExpiresAt: now + 36000,
		},
		{
			SellerAccount: auctionBotAccountID, Seller: auctionBotSellerBaseID - 3, IsBot: true, BotName: "LeafMig",
			Template: ringMeta.Template, Category: 12000, ItemKind: "equipment", Count: 1, UnitPrice: 10000,
			CreatedAt: now - 5, ExpiresAt: now + 36000,
		},
	}); err != nil {
		t.Fatal(err)
	}
	migMarket := newTownAuctionAIMarket(migStore, buyer.loot, eqCat)
	if _, err := migMarket.Tick(ctx, time.Unix(now, 0)); err != nil {
		t.Fatal(err)
	}
	migOffers, err := migStore.ListAllActiveAuctionOffers(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	wantCats := map[uint32]uint16{greatswordMeta.Template: 10105, coatMeta.Template: 11105, ringMeta.Template: 12002}
	for _, o := range migOffers {
		if o.BotName == "LeafMig" {
			if want, ok := wantCats[o.Template]; ok {
				if o.Category != want {
					t.Fatalf("legacy leaf backfill template=%d got cat=%d, want %d", o.Template, o.Category, want)
				}
				delete(wantCats, o.Template)
			}
		}
	}
	if len(wantCats) != 0 {
		t.Fatalf("missing backfilled LeafMig offers: %+v", wantCats)
	}
}

func TestAuctionCatalogExcludesPvPCardsAndNamelessEquipment(t *testing.T) {
	lootCat := catalog.LootCatalog{
		Items: map[uint32]catalog.LootItem{
			11144: {
				ID:            11144,
				Kind:          "stackable",
				StackableType: "[material expert job]",
				StackLimit:    1000,
				Rarity:        0,
				Nameless:      false,
				Script:        catalog.ScriptRecord{Path: "stackable/pvpcard/mcard_11144.stk"},
			},
			80006: {
				ID:            80006,
				Kind:          "stackable",
				StackableType: "[throw]",
				StackLimit:    1000,
				Rarity:        0,
				Nameless:      false,
				Script: catalog.ScriptRecord{
					Path:  "stackable/extention/test_stone1.stk",
					Cells: []pvf.Token{{Type: 3, Text: "[attach type]"}, {Type: 6, Text: "[free]"}},
				},
			},
			2610040: {
				ID:            2610040,
				Kind:          "stackable",
				StackableType: "[material expert job]",
				StackLimit:    1000,
				Rarity:        1,
				Nameless:      false,
				Script:        catalog.ScriptRecord{Path: "stackable/professional/material/crystallization_commontempered.stk"},
			},
		},
	}
	eqCat := &inventory.EquipmentCatalog{
		Rows: []inventory.EquipmentDefinition{
			{
				ID:       500330000,
				Path:     "equipment/character/common/title/500330000.equ",
				Nameless: true,
				Fields: map[string][]pvf.Token{
					"[attach type]":    {{Type: 6, Text: "[sealing]"}},
					"[equipment type]": {{Type: 6, Text: "[title name]"}},
					"[rarity]":         {{Type: 0, Value: 2}},
				},
			},
			{
				ID:       10010001,
				Path:     "equipment/character/swordman/weapon/ssword/good_blade.equ",
				Nameless: false,
				Fields: map[string][]pvf.Token{
					"[attach type]":    {{Type: 6, Text: "[sealing]"}},
					"[equipment type]": {{Type: 6, Text: "[weapon]"}},
					"[minimum level]":  {{Type: 0, Value: 95}},
					"[rarity]":         {{Type: 0, Value: 2}},
					"[durability]":     {{Type: 0, Value: 35}},
				},
			},
		},
	}
	lootSvc := &loot.Service{Catalog: lootCat}
	idx := buildAuctionCatalogIndex(lootSvc, eqCat)

	if idx.IsTradeable(11144) {
		t.Fatal("expected pvpcard 11144 to be excluded from tradeable auction catalog")
	}
	if idx.IsTradeable(80006) {
		t.Fatal("expected test_stone1 80006 to be excluded from tradeable auction catalog")
	}
	if !idx.IsTradeable(2610040) {
		t.Fatal("expected legitimate tempered material 2610040 to remain tradeable (not falsely matched by temp)")
	}
	if idx.IsTradeable(500330000) {
		t.Fatal("expected nameless equipment 500330000 to be excluded from tradeable auction catalog")
	}
	if !idx.IsTradeable(10010001) {
		t.Fatal("expected named tradeable equipment 10010001 to remain tradeable")
	}

	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "pvpcard_purge.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lootSvc.Store = st

	now := time.Now().Unix()
	if _, err := st.PutBotAuctionOffers(ctx, []storage.TownAuctionOffer{
		{
			SellerAccount: auctionBotAccountID,
			Seller:        auctionBotSellerBaseID,
			IsBot:         true,
			BotName:       "StalePvPCardBot",
			Template:      11144,
			Category:      33004,
			ItemKind:      "stackable",
			Count:         5,
			UnitPrice:     378,
			CreatedAt:     now - 10,
			ExpiresAt:     now + 36000,
		},
		{
			SellerAccount: auctionBotAccountID,
			Seller:        auctionBotSellerBaseID - 1,
			IsBot:         true,
			BotName:       "StaleNamelessTitleBot",
			Template:      500330000,
			Category:      12500,
			ItemKind:      "equipment",
			Count:         1,
			UnitPrice:     500000,
			CreatedAt:     now - 10,
			ExpiresAt:     now + 36000,
		},
	}); err != nil {
		t.Fatal(err)
	}

	market := newTownAuctionAIMarket(st, lootSvc, eqCat)
	if _, err := market.Tick(ctx, time.Unix(now, 0)); err != nil {
		t.Fatal(err)
	}
	active, err := st.ListAllActiveAuctionOffers(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range active {
		if o.Template == 11144 || o.Template == 500330000 {
			t.Fatalf("expected excluded bot offer %+v to be purged on Tick", o)
		}
	}
}
