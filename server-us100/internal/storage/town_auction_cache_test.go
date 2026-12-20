package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func seedAuctionBenchmarkStore(tb testing.TB, count int) (*Store, int64, int64) {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "auction.db")
	st, err := Open(context.Background(), Config{DBPath: path, SkipSeed: true})
	if err != nil {
		tb.Fatal(err)
	}
	if err := st.Migrate(context.Background()); err != nil {
		st.Close()
		tb.Fatal(err)
	}
	acct, err := st.DevelopmentAccount(context.Background(), "bench-acct")
	if err != nil {
		st.Close()
		tb.Fatal(err)
	}
	role, err := st.CreateCharacter(context.Background(), Character{
		AccountID:     acct,
		Name:          "BenchHero",
		ConfigVersion: "bench",
		State:         []byte("{}"),
	}, 16)
	if err != nil {
		st.Close()
		tb.Fatal(err)
	}
	now := time.Now().Unix()
	offers := make([]TownAuctionOffer, count)
	for i := 0; i < count; i++ {
		offers[i] = TownAuctionOffer{
			SellerAccount: -1,
			Seller:        -1001 - int64(i%80),
			IsBot:         true,
			BotName:       "BotMerchant",
			Template:      uint32(3037 + (i % 50)),
			Category:      13002,
			ItemKind:      "stackable",
			Count:         100,
			UnitPrice:     uint32(100 + (i%500)*10),
			CreatedAt:     now - 60,
			ExpiresAt:     now + 36000,
		}
	}
	if added, err := st.PutBotAuctionOffersWithLimit(context.Background(), offers, count+1000, count+100); err != nil || added != count {
		st.Close()
		tb.Fatalf("seed offers: added=%d err=%v", added, err)
	}
	return st, acct, role.ID
}

func TestAuctionCacheAndBatchedBotOps(t *testing.T) {
	st, acct, actor := seedAuctionBenchmarkStore(t, 40)
	defer st.Close()
	ctx := context.Background()
	now := time.Now().Unix()

	// Populate cache and verify repeated reads hit the same cached revision.
	list1, err := st.TownAuctionOffersAt(ctx, acct, actor, false, nil, now)
	if err != nil || len(list1) != 40 {
		t.Fatalf("TownAuctionOffersAt = %d, err=%v", len(list1), err)
	}
	rev1 := st.db.TableRevision(townAuctionOffers)

	// No expired offers: ExpireTownAuctionOffers must return 0,0 without bumping revision.
	ep, eb, err := st.ExpireTownAuctionOffers(ctx, now)
	if err != nil || ep != 0 || eb != 0 {
		t.Fatalf("unexpected expiry: (%d,%d,%v)", ep, eb, err)
	}
	if st.db.TableRevision(townAuctionOffers) != rev1 {
		t.Fatalf("no-op ExpireTownAuctionOffers bumped table revision: %d -> %d", rev1, st.db.TableRevision(townAuctionOffers))
	}

	// Execute 5 bot-to-bot trades in 1 batched transaction: 3 full buys + 2 partial buys.
	trades := []BotAuctionTrade{
		{OfferID: list1[0].ID, BuyerBotID: list1[0].Seller - 1, Qty: list1[0].Count},
		{OfferID: list1[1].ID, BuyerBotID: list1[1].Seller - 1, Qty: list1[1].Count},
		{OfferID: list1[2].ID, BuyerBotID: list1[2].Seller - 1, Qty: list1[2].Count},
		{OfferID: list1[3].ID, BuyerBotID: list1[3].Seller - 1, Qty: 25},
		{OfferID: list1[4].ID, BuyerBotID: list1[4].Seller - 1, Qty: 40},
	}
	res, err := st.BotBuyBotAuctionOffersBatch(ctx, trades, now)
	if err != nil || len(res) != 5 {
		t.Fatalf("BotBuyBotAuctionOffersBatch = %+v, err=%v", res, err)
	}
	for i := 0; i < 3; i++ {
		if !res[i].Bought || res[i].Remaining != 0 {
			t.Fatalf("full buy %d = %+v", i, res[i])
		}
	}
	if !res[3].Bought || res[3].Remaining != 75 || !res[4].Bought || res[4].Remaining != 60 {
		t.Fatalf("partial buys = %+v, %+v", res[3], res[4])
	}
	if st.db.TableRevision(townAuctionOffers) != rev1+1 {
		t.Fatalf("batched trades bumped table revision more than once: %d -> %d", rev1, st.db.TableRevision(townAuctionOffers))
	}

	// Replace 2 offers with 4 new ones in 1 atomic transaction.
	revBeforeReplace := st.db.TableRevision(townAuctionOffers)
	adds := []TownAuctionOffer{
		{SellerAccount: -1, Seller: -1050, IsBot: true, BotName: "B1", Template: 3037, Category: 13002, ItemKind: "stackable", Count: 10, UnitPrice: 90, CreatedAt: now, ExpiresAt: now + 3600},
		{SellerAccount: -1, Seller: -1051, IsBot: true, BotName: "B2", Template: 3037, Category: 13002, ItemKind: "stackable", Count: 10, UnitPrice: 95, CreatedAt: now, ExpiresAt: now + 3600},
		{SellerAccount: -1, Seller: -1052, IsBot: true, BotName: "B3", Template: 3037, Category: 13002, ItemKind: "stackable", Count: 10, UnitPrice: 98, CreatedAt: now, ExpiresAt: now + 3600},
		{SellerAccount: -1, Seller: -1053, IsBot: true, BotName: "B4", Template: 3037, Category: 13002, ItemKind: "stackable", Count: 10, UnitPrice: 99, CreatedAt: now, ExpiresAt: now + 3600},
	}
	delN, addN, err := st.ReplaceBotAuctionOffersBatch(ctx, []uint64{list1[5].ID, list1[6].ID}, adds, 1000, 100)
	if err != nil || delN != 2 || addN != 4 {
		t.Fatalf("ReplaceBotAuctionOffersBatch = (%d,%d,%v)", delN, addN, err)
	}
	if st.db.TableRevision(townAuctionOffers) != revBeforeReplace+1 {
		t.Fatalf("replace bumped table revision more than once")
	}

	// Read-only price stats should succeed without needing a write tx.
	ref, _, _, hasData, err := st.AuctionPriceStats(ctx, list1[0].Template)
	if err != nil || !hasData || ref == 0 {
		t.Fatalf("AuctionPriceStats = (ref=%d, hasData=%v, err=%v)", ref, hasData, err)
	}

	list2, err := st.TownAuctionOffersAt(ctx, acct, actor, false, nil, now)
	if err != nil || len(list2) != 39 { // 40 - 3 full buys - 2 replaced + 4 added = 39
		t.Fatalf("post-batch count = %d, err=%v", len(list2), err)
	}
}

func BenchmarkTownAuctionOffersAt_12000(b *testing.B) {
	st, acct, actor := seedAuctionBenchmarkStore(b, 12000)
	defer st.Close()
	ctx := context.Background()
	now := time.Now().Unix()
	filter := map[uint32]bool{3037: true}

	// Warm cache once (matching production where offers sit in memory across searches).
	if _, err := st.TownAuctionOffersAt(ctx, acct, actor, false, filter, now); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := st.TownAuctionOffersAt(ctx, acct, actor, false, filter, now)
		if err != nil || len(res) == 0 {
			b.Fatalf("query failed: len=%d err=%v", len(res), err)
		}
	}
}
