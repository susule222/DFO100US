package main

import (
	"bytes"
	"context"
	"encoding/binary"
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
	"dfolan/internal/game/wire"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func auctionFixtureAccount(t *testing.T, store *storage.Store, name string) int64 {
	t.Helper()
	a, err := store.DevelopmentAccount(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func auctionFixtureActor(t *testing.T, store *storage.Store, a int64, name string, b inventory.Bag) *worldSession {
	t.Helper()
	b.Version = "ordinary-bag-v1"
	raw, err := inventory.SaveBag([]byte(`{"other":"keep"}`), b)
	if err != nil {
		t.Fatal(err)
	}
	r, err := store.CreateCharacter(context.Background(), storage.Character{AccountID: a, Name: name, ConfigVersion: townAuctionCatalog, State: raw}, 20)
	if err != nil {
		t.Fatal(err)
	}
	r.WireID = 77
	return &worldSession{
		role: r, account: a, characters: &character.Service{Store: store},
		loot: &loot.Service{
			Store: store, Catalog: catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: townAuctionCatalog}},
			BagRules: inventory.BagRules{Source: townAuctionCatalog, Slots: map[string][2]uint16{"[material]": {121, 122}}, MissingStackLimit: 1000},
		},
	}
}

func auctionNative(t *testing.T, w *worldSession, id, seq uint16, body []byte) []outboundPacket {
	t.Helper()
	keys := bytes.Repeat([]byte{byte(w.role.ID%100 + 1)}, wire.SessionKeyBytes)
	raw, e := wire.BuildClientFrame(keys, wire.PacketKindCmd, id, seq, body)
	if e != nil {
		t.Fatal(e)
	}
	plain, verified, e := wire.DecryptClientFrame(keys, wire.Frame{ID: id, Raw: raw})
	if e != nil || !verified {
		t.Fatalf("CMD %d fixture wire: %v (verified=%v)", id, e, verified)
	}
	plan, result := w.townAuctionPlan(context.Background(), id, plain, raw)
	if len(plan) == 0 {
		t.Fatalf("CMD %d empty plan: %s", id, result)
	}
	for _, p := range plan {
		if _, err := wire.EncodeServerFrame(keys, p.Kind, p.ID, p.Payload); err != nil {
			t.Fatalf("cannot encode CMD %d response %s: %v", id, p.Name, err)
		}
	}
	return plan
}

func auctionExpectAck(t *testing.T, plan []outboundPacket, id uint16, ok bool) []byte {
	t.Helper()
	for _, p := range plan {
		if p.Kind == 1 && p.ID == id && len(p.Payload) > 0 && (p.Payload[0] == 1) == ok {
			return p.Payload
		}
	}
	t.Fatalf("CMD %d ACK want success=%v, got %+v", id, ok, plan)
	return nil
}

func auctionFixtureList(item, count, unit uint32) []byte {
	p := make([]byte, 32)
	binary.LittleEndian.PutUint16(p[1:], 121)
	binary.LittleEndian.PutUint32(p[3:], item)
	binary.LittleEndian.PutUint32(p[7:], count)
	binary.LittleEndian.PutUint32(p[11:], 0xffffffff)
	binary.LittleEndian.PutUint32(p[15:], count*unit)
	binary.LittleEndian.PutUint32(p[19:], unit)
	return p
}

func auctionFixtureSearch(item uint32) []byte {
	p := make([]byte, 82)
	p[6] = 1
	binary.LittleEndian.PutUint32(p[9:], item)
	return p
}

func auctionFixtureBuy(total, qty uint32, id uint64, item uint32) []byte {
	p := binary.LittleEndian.AppendUint32(nil, total)
	if qty != 0 {
		p = binary.LittleEndian.AppendUint32(p, qty)
	}
	return binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint64(p, id), item)
}

func auctionFixtureCollect(ids ...uint64) []byte {
	p := binary.LittleEndian.AppendUint32(nil, uint32(len(ids)))
	for _, id := range ids {
		p = binary.LittleEndian.AppendUint64(p, id)
	}
	mode := uint16(0)
	if len(ids) == 1 {
		mode = 2
	}
	return binary.LittleEndian.AppendUint16(p, mode)
}

func auctionFixtureBag(t *testing.T, w *worldSession) inventory.Bag {
	t.Helper()
	r, e := w.characters.Store.LiveCharacter(w.account, w.role.ID)
	if e != nil {
		t.Fatal(e)
	}
	b, e := inventory.ReadBag(r.State)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Contains(r.State, []byte(`"other":"keep"`)) || w.role.WireID != 77 {
		t.Fatalf("role state or wire identity not preserved: %s wire=%d", r.State, w.role.WireID)
	}
	return b
}

func auctionFixtureOffers(t *testing.T, w *worldSession) []storage.TownAuctionOffer {
	t.Helper()
	o, e := w.characters.Store.TownAuctionOffers(context.Background(), w.account, w.role.ID, true, nil)
	if e != nil {
		t.Fatal(e)
	}
	return o
}

func auctionFixtureMail(t *testing.T, w *worldSession) []storage.TownAuctionDelivery {
	t.Helper()
	m, e := w.characters.Store.TownAuctionDeliveries(context.Background(), w.account, w.role.ID)
	if e != nil {
		t.Fatal(e)
	}
	return m
}

func TestAuctionPilotNativeSettlementAndPersistence(t *testing.T) {
	const item = 3166
	ctx := context.Background()
	cfg := storage.Config{DBPath: filepath.Join(t.TempDir(), "auction.db"), SkipSeed: true}
	store, err := storage.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	// The installed gateway currently serves one configured account. Switching
	// characters is the real pilot acceptance path, not running two DB writers.
	a := auctionFixtureAccount(t, store, "test_market")
	seller := auctionFixtureActor(t, store, a, "Seller", inventory.Bag{Gold: 5, Items: []inventory.BagItem{{Slot: 121, Template: item, Amount: 20}}})
	buyer := auctionFixtureActor(t, store, a, "Buyer", inventory.Bag{Gold: 500})
	poor := auctionFixtureActor(t, store, auctionFixtureAccount(t, store, "test_other"), "Other", inventory.Bag{Gold: 199})

	list := auctionFixtureList(item, 20, 10)
	p := auctionNative(t, seller, 183, 1, list)
	auctionExpectAck(t, p, 183, true)
	if len(p) != 2 || p[1].ID != 14 || !bytes.Equal(p[1].Payload[:3], []byte{0, 1, 0}) ||
		binary.LittleEndian.Uint32(p[1].Payload[5:]) != 0xffffffff || len(auctionFixtureBag(t, seller).Items) != 0 {
		t.Fatalf("listing did not remove escrow client/server slot: %+v", p)
	}
	auctionExpectAck(t, auctionNative(t, seller, 183, 1, list), 183, false)
	own := auctionFixtureOffers(t, seller)
	if len(own) != 1 {
		t.Fatalf("want one offer, got %+v", own)
	}
	id := own[0].ID
	encoded := auctionExpectAck(t, auctionNative(t, buyer, 186, 2, auctionFixtureSearch(item)), 186, true)
	if len(encoded) != 7+protocol.AuctionRowSize || binary.LittleEndian.Uint64(encoded[7:]) != id ||
		binary.LittleEndian.Uint32(encoded[7+0x0c:]) != 0xffffffff ||
		binary.LittleEndian.Uint32(encoded[7+0x10:]) != 200 || binary.LittleEndian.Uint32(encoded[7+0x14:]) != 20 ||
		encoded[7+0x18] == 0 ||
		binary.LittleEndian.Uint32(encoded[7+0x1b:]) != item {
		t.Fatalf("incorrect native result row: %x", encoded)
	}
	if own := auctionExpectAck(t, auctionNative(t, seller, 186, 2, auctionFixtureSearch(item)), 186, true); len(own) != 7 {
		t.Fatal("same character must not see its offer in buy results")
	}
	if wrong := auctionExpectAck(t, auctionNative(t, buyer, 186, 3, auctionFixtureSearch(3167)), 186, true); len(wrong) != 7 {
		t.Fatal("wrong template included in native results")
	}
	ownAck := auctionExpectAck(t, auctionNative(t, seller, 188, 4, nil), 188, true)
	if len(ownAck) != 3+protocol.AuctionRowSize || ownAck[2] != 1 ||
		binary.LittleEndian.Uint32(ownAck[3+0x08:]) != 0xffffffff ||
		binary.LittleEndian.Uint32(ownAck[3+0x0c:]) != 200 ||
		ownAck[3+0x1d] == 0 ||
		binary.LittleEndian.Uint32(ownAck[3+0x20:]) != item ||
		binary.LittleEndian.Uint32(ownAck[3+0x108:]) != 20 {
		t.Fatalf("invalid seller row layout: %x", ownAck)
	}
	if _, err := store.DeleteCharacter(ctx, a, 0, "Seller"); err == nil {
		t.Fatal("could delete role with escrowed items")
	}
	cancel := binary.LittleEndian.AppendUint64(nil, id)
	auctionExpectAck(t, auctionNative(t, buyer, 184, 5, cancel), 184, false)
	auctionExpectAck(t, auctionNative(t, seller, 185, 5, auctionFixtureBuy(200, 0, id, item)), 185, false)
	auctionExpectAck(t, auctionNative(t, poor, 185, 5, auctionFixtureBuy(200, 0, id, item)), 185, false)
	auctionExpectAck(t, auctionNative(t, buyer, 334, 6, auctionFixtureBuy(69, 7, id, item)), 334, false)
	p = auctionNative(t, buyer, 334, 7, auctionFixtureBuy(70, 7, id, item))
	auctionExpectAck(t, p, 334, true)
	if len(p) != 2 || p[0].ID != 334 || p[1].ID != 14 || auctionFixtureBag(t, buyer).Gold != 430 {
		t.Fatal("quantity checkout did not apply once before authoritative update")
	}
	auctionExpectAck(t, auctionNative(t, buyer, 334, 7, auctionFixtureBuy(70, 7, id, item)), 334, false)
	auctionExpectAck(t, auctionNative(t, buyer, 185, 8, auctionFixtureBuy(200, 0, id, item)), 185, false)
	if o := auctionFixtureOffers(t, seller); len(o) != 1 || o[0].Count != 13 {
		t.Fatalf("partial trade did not conserve escrow: %+v", o)
	}
	auctionExpectAck(t, auctionNative(t, seller, 184, 9, cancel), 184, true)
	if len(auctionFixtureOffers(t, seller)) != 0 {
		t.Fatal("cancel did not close the offer")
	}

	// Close and reopen between settlement and claims: neither attachment
	// relies on the previous connection, process, or a pending packet.
	store.Close()
	reopened, err := storage.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for _, w := range []*worldSession{seller, buyer, poor} {
		w.characters.Store = reopened
	}
	sm, bm := auctionFixtureMail(t, seller), auctionFixtureMail(t, buyer)
	if len(sm) != 2 || len(bm) != 1 || sm[0].Gold != 70 || sm[1].Count != 13 || bm[0].Count != 7 || len(auctionFixtureMail(t, poor)) != 0 {
		t.Fatalf("settlement delivery mismatch: seller=%+v buyer=%+v", sm, bm)
	}
	if _, err := reopened.DeleteCharacter(ctx, a, 0, "Seller"); err == nil {
		t.Fatal("could delete role with pending delivery")
	}
	p = auctionNative(t, seller, 96, 10, nil)
	auctionExpectAck(t, p, 96, true)
	if len(p) != 2 || p[0].ID != 97 || p[0].Payload[0] != 2 ||
		binary.LittleEndian.Uint64(p[0].Payload[2:]) != sm[0].ID ||
		binary.LittleEndian.Uint32(p[0].Payload[21:]) != 70 {
		t.Fatal("seller snapshot missed the gold-only row")
	}
	auctionExpectAck(t, auctionNative(t, poor, 134, 11, auctionFixtureCollect(sm[0].ID)), 134, false)
	auctionExpectAck(t, auctionNative(t, buyer, 134, 11, auctionFixtureCollect(sm[0].ID)), 134, false)
	auctionExpectAck(t, auctionNative(t, seller, 134, 12, auctionFixtureCollect(sm[0].ID, sm[1].ID)), 134, true)
	auctionExpectAck(t, auctionNative(t, buyer, 134, 13, auctionFixtureCollect(bm[0].ID)), 134, true)
	auctionExpectAck(t, auctionNative(t, buyer, 134, 13, auctionFixtureCollect(bm[0].ID)), 134, true)
	bs, bb := auctionFixtureBag(t, seller), auctionFixtureBag(t, buyer)
	if bs.Gold != 75 || bb.Gold != 430 || len(bs.Items) != 1 || bs.Items[0].Amount != 13 ||
		len(bb.Items) != 1 || bb.Items[0].Amount != 7 || len(auctionFixtureMail(t, seller)) != 0 ||
		len(auctionFixtureMail(t, buyer)) != 0 || auctionFixtureBag(t, poor).Gold != 199 {
		t.Fatalf("final conservation mismatch: seller=%+v buyer=%+v", bs, bb)
	}
}

func TestAuctionPilotFullBagRollsBackAndRaidStaysClosed(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "auction.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a := auctionFixtureAccount(t, store, "test_market")
	seller := auctionFixtureActor(t, store, a, "Seller", inventory.Bag{Items: []inventory.BagItem{{Slot: 121, Template: 3166, Amount: 3}}})
	buyer := auctionFixtureActor(t, store, a, "Buyer", inventory.Bag{
		Gold: 40, Items: []inventory.BagItem{{Slot: 121, Template: 3166, Amount: 10, SortLocked: true},
			{Slot: 122, Template: 3167, Amount: 10}},
	})
	auctionExpectAck(t, auctionNative(t, buyer, 183, 1, auctionFixtureList(3166, 1, 1)), 183, false)
	auctionExpectAck(t, auctionNative(t, seller, 183, 2, auctionFixtureList(3166, 3, 2)), 183, true)
	id := auctionFixtureOffers(t, seller)[0].ID
	auctionExpectAck(t, auctionNative(t, buyer, 185, 3, auctionFixtureBuy(6, 0, id, 3166)), 185, true)
	auctionExpectAck(t, auctionNative(t, buyer, 185, 4, auctionFixtureBuy(6, 0, id, 3166)), 185, false)
	ids := auctionFixtureMail(t, buyer)
	auctionExpectAck(t, auctionNative(t, buyer, 134, 5, auctionFixtureCollect(ids[0].ID)), 134, false)
	if b := auctionFixtureBag(t, buyer); b.Gold != 34 || b.Items[0].Amount != 10 || len(auctionFixtureMail(t, buyer)) != 1 || len(auctionFixtureMail(t, seller)) != 1 {
		t.Fatalf("claim failure lost asset or changed locked inventory: %+v", b)
	}
	if got := auctionExpectAck(t, auctionNative(t, buyer, 1901, 6, []byte{1, 10, 0, 0, 0}), 1901, false); !bytes.Equal(got, []byte{0, 19, 0}) {
		t.Fatalf("town pilot activated a phantom raid auction: %x", got)
	}
}

func TestAuctionPilotFullMailboxRollsBackBothSides(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "auction.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a := auctionFixtureAccount(t, store, "test_market")
	n := uint32(storage.TownAuctionMailLimit)
	seller := auctionFixtureActor(t, store, a, "Seller", inventory.Bag{Items: []inventory.BagItem{{Slot: 121, Template: 3166, Amount: n + 1}}})
	buyer := auctionFixtureActor(t, store, a, "Buyer", inventory.Bag{Gold: n})
	last := auctionFixtureActor(t, store, a, "LastBuyer", inventory.Bag{Gold: 1})
	auctionExpectAck(t, auctionNative(t, seller, 183, 1, auctionFixtureList(3166, n+1, 1)), 183, true)
	id := auctionFixtureOffers(t, seller)[0].ID
	for i := uint32(0); i < n; i++ {
		auctionExpectAck(t, auctionNative(t, buyer, 334, uint16(i)+1, auctionFixtureBuy(1, 1, id, 3166)), 334, true)
	}
	p := auctionFixtureBuy(1, 0, id, 3166)
	auctionExpectAck(t, auctionNative(t, last, 185, 1, p), 185, false)
	sm := auctionFixtureMail(t, seller)
	if len(sm) != int(n) || len(auctionFixtureMail(t, last)) != 0 || auctionFixtureBag(t, last).Gold != 1 ||
		auctionFixtureOffers(t, seller)[0].Count != 1 {
		t.Fatal("failed seller mail insert did not roll back buyer mail, gold, and escrow")
	}
	auctionExpectAck(t, auctionNative(t, seller, 134, 2, auctionFixtureCollect(sm[0].ID)), 134, true)
	auctionExpectAck(t, auctionNative(t, last, 185, 1, p), 185, true) // the failed attempt left no receipt
	if len(auctionFixtureOffers(t, seller)) != 0 || len(auctionFixtureMail(t, last)) != 1 ||
		auctionFixtureBag(t, last).Gold != 0 {
		t.Fatal("could not complete checkout after releasing a mailbox slot")
	}
}

func TestUnifiedMailboxCoexistsWithTownAuction(t *testing.T) {
	const item = 3166
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "unified_mail.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	a := auctionFixtureAccount(t, store, "test_unified")
	seller := auctionFixtureActor(t, store, a, "Seller", inventory.Bag{
		Gold:  10,
		Items: []inventory.BagItem{{Slot: 121, Template: item, Amount: 5}},
	})
	buyer := auctionFixtureActor(t, store, a, "Buyer", inventory.Bag{Gold: 100})
	seller.townAuctionEnabled = true
	seller.summerMailboxCandidate = true
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC)
	policy := events.Neutral()
	policy.SummerAttendance = events.SummerAttendancePolicy{
		Enabled:  true,
		StartsAt: start.Format(time.RFC3339),
		EndsAt:   end.Format(time.RFC3339),
	}
	evPath := filepath.Join(t.TempDir(), "events.json")
	evRaw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evPath, evRaw, 0600); err != nil {
		t.Fatal(err)
	}
	seller.eventsPath = evPath
	seller.wisdom = &wisdomRuntime{summerWindow: summerPreviewWindow{start: start, end: end}}
	seller.loot.BagRules.Slots["[throw]"] = [2]uint16{65, 120}

	// Queue a Summer Attendance (Event 612) mail for Seller.
	scope := seller.summerMailScope(start, end)
	_, template, err := store.QueueSummerAttendanceMail(ctx, scope, events.SummerAttendanceDay(start, now), now,
		func(s *events.SummerAttendanceState, _ bool) (uint32, bool) {
			s.AddOnline(now.Add(-30*time.Minute), now)
			return s.ClaimDaily(), false
		})
	if err != nil || template != events.SummerDailyBox {
		t.Fatalf("QueueSummerAttendanceMail = (%d, %v), want (%d, nil)", template, err, events.SummerDailyBox)
	}

	// Seller lists 5x item at 10g each; Buyer buys 2x; Seller cancels remaining 3x.
	auctionExpectAck(t, auctionNative(t, seller, 183, 1, auctionFixtureList(item, 5, 10)), 183, true)
	offerID := auctionFixtureOffers(t, seller)[0].ID
	auctionExpectAck(t, auctionNative(t, buyer, 334, 2, auctionFixtureBuy(20, 2, offerID, item)), 334, true)
	auctionExpectAck(t, auctionNative(t, seller, 184, 3, binary.LittleEndian.AppendUint64(nil, offerID)), 184, true)

	// Open unified mailbox via handleLegacyPreviewMailbox (CMD 96): must contain
	// 1 Summer Attendance mail + 2 Auction deliveries (gold proceeds + returned material) = 3 rows.
	openPlan, err := seller.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, now)
	if err != nil {
		t.Fatalf("unified CMD 96 failed: %v", err)
	}
	if len(openPlan) != 2 || openPlan[0].ID != protocol.NotiMailboxList || openPlan[0].Payload[0] != 3 {
		t.Fatalf("unified NOTI 97 want 3 entries, got plan=%+v count=%d", openPlan, openPlan[0].Payload[0])
	}

	// Collect all 3 attachments (1 legacy + 2 auction) in a single CMD 134 batch!
	legacyMails, err := store.ListLegacyPreviewMailbox(ctx, storage.LegacyPreviewMailbox{
		Account: a, Role: seller.role.ID, Source: seller.role.ConfigVersion, Summer: &scope,
	}, now)
	if err != nil || len(legacyMails) != 1 {
		t.Fatalf("ListLegacyPreviewMailbox = (%d, %v), want 1", len(legacyMails), err)
	}
	auctionMails := auctionFixtureMail(t, seller)
	if len(auctionMails) != 2 {
		t.Fatalf("want 2 auction mails, got %d", len(auctionMails))
	}
	collectBody := auctionFixtureCollect(legacyMails[0].ID, auctionMails[0].ID, auctionMails[1].ID)
	collectPlan, err := seller.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, collectBody, now)
	if err != nil {
		t.Fatalf("unified mixed CMD 134 failed: %v", err)
	}
	if len(collectPlan) < 2 || collectPlan[0].ID != 14 || collectPlan[len(collectPlan)-1].ID != protocol.CmdMailboxAttachments {
		t.Fatalf("unexpected unified CMD 134 packets: %+v", collectPlan)
	}

	// Verify final persisted state: gold=10+20=30, returned 3x item, and 1x Summer reward box!
	bag := auctionFixtureBag(t, seller)
	if bag.Gold != 30 {
		t.Fatalf("final gold = %d, want 30", bag.Gold)
	}
	var gotMat, gotSummer uint32
	for _, it := range bag.Items {
		if it.Template == item {
			gotMat += it.Amount
		}
		if it.Template == events.SummerDailyBox {
			gotSummer += it.Amount
		}
	}
	if gotMat != 3 || gotSummer != 1 {
		t.Fatalf("final bag items mismatch: mat=%d summer=%d items=%+v", gotMat, gotSummer, bag.Items)
	}
	if len(auctionFixtureMail(t, seller)) != 0 {
		t.Fatal("auction deliveries were not cleared after unified collection")
	}
}

func TestUnifiedMailboxPartialCollectAcksOnlyCommitted(t *testing.T) {
	const item = 3166
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "partial_mail.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	a := auctionFixtureAccount(t, store, "test_partial_mail")
	seller := auctionFixtureActor(t, store, a, "Seller", inventory.Bag{
		Items: []inventory.BagItem{{Slot: 121, Template: item, Amount: 3}},
	})
	buyer := auctionFixtureActor(t, store, a, "Buyer", inventory.Bag{
		Gold: 40,
		Items: []inventory.BagItem{
			{Slot: 121, Template: 3166, Amount: 10, SortLocked: true},
			{Slot: 122, Template: 3167, Amount: 10},
		},
	})
	buyer.townAuctionEnabled = true
	buyer.summerMailboxCandidate = true
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC)
	policy := events.Neutral()
	policy.SummerAttendance = events.SummerAttendancePolicy{
		Enabled:  true,
		StartsAt: start.Format(time.RFC3339),
		EndsAt:   end.Format(time.RFC3339),
	}
	evPath := filepath.Join(t.TempDir(), "events.json")
	evRaw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evPath, evRaw, 0600); err != nil {
		t.Fatal(err)
	}
	buyer.eventsPath = evPath
	buyer.wisdom = &wisdomRuntime{summerWindow: summerPreviewWindow{start: start, end: end}}
	buyer.loot.BagRules.Slots["[throw]"] = [2]uint16{65, 120}

	// Seller lists 3x3166; buyer buys it creating a purchase delivery that cannot fit in locked/occupied {121,122}.
	auctionExpectAck(t, auctionNative(t, seller, 183, 1, auctionFixtureList(item, 3, 2)), 183, true)
	offerID := auctionFixtureOffers(t, seller)[0].ID
	auctionExpectAck(t, auctionNative(t, buyer, 185, 2, auctionFixtureBuy(6, 0, offerID, item)), 185, true)
	auctionMails := auctionFixtureMail(t, buyer)
	if len(auctionMails) != 1 {
		t.Fatalf("want 1 pending auction mail for buyer, got %d", len(auctionMails))
	}
	purchaseID := auctionMails[0].ID

	// Queue one Summer Attendance mail for buyer.
	scope := buyer.summerMailScope(start, end)
	_, template, err := store.QueueSummerAttendanceMail(ctx, scope, events.SummerAttendanceDay(start, now), now,
		func(s *events.SummerAttendanceState, _ bool) (uint32, bool) {
			s.AddOnline(now.Add(-30*time.Minute), now)
			return s.ClaimDaily(), false
		})
	if err != nil || template != events.SummerDailyBox {
		t.Fatalf("QueueSummerAttendanceMail = (%d, %v), want (%d, nil)", template, err, events.SummerDailyBox)
	}
	legacyMails, err := store.ListLegacyPreviewMailbox(ctx, storage.LegacyPreviewMailbox{
		Account: a, Role: buyer.role.ID, Source: buyer.role.ConfigVersion, Summer: &scope,
	}, now)
	if err != nil || len(legacyMails) != 1 {
		t.Fatalf("ListLegacyPreviewMailbox = (%d, %v), want 1", len(legacyMails), err)
	}
	summerID := legacyMails[0].ID

	// Mixed collect (summerID + blocked purchaseID): summer commits & is ACKed, purchase stays pending.
	collectPlan, err := buyer.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, auctionFixtureCollect(summerID, purchaseID), now)
	if err != nil {
		t.Fatalf("mixed collect returned unexpected error: %v", err)
	}
	if len(collectPlan) < 2 {
		t.Fatalf("expected NOTI 14 + ACK 134 packets, got %+v", collectPlan)
	}
	ackPkt := collectPlan[len(collectPlan)-1]
	if ackPkt.Kind != 1 || ackPkt.ID != protocol.CmdMailboxAttachments || len(ackPkt.Payload) != 15 {
		t.Fatalf("unexpected ACK packet: kind=%d id=%d len=%d", ackPkt.Kind, ackPkt.ID, len(ackPkt.Payload))
	}
	if ackPkt.Payload[0] != 1 || binary.LittleEndian.Uint32(ackPkt.Payload[1:5]) != 1 || binary.LittleEndian.Uint64(ackPkt.Payload[5:13]) != summerID {
		t.Fatalf("ACK should contain only committed summerID=%d, got payload=%x", summerID, ackPkt.Payload)
	}
	bag := auctionFixtureBag(t, buyer)
	foundSummer := false
	for _, it := range bag.Items {
		if it.Template == events.SummerDailyBox {
			foundSummer = true
		}
	}
	if !foundSummer {
		t.Fatalf("bag missing SummerDailyBox after mixed collect: %+v", bag.Items)
	}
	if rem := auctionFixtureMail(t, buyer); len(rem) != 1 || rem[0].ID != purchaseID {
		t.Fatalf("expected purchase delivery to remain pending, got %+v", rem)
	}

	// Collecting only [purchaseID] when nothing commits must return an error.
	if _, err := buyer.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, auctionFixtureCollect(purchaseID), now); err == nil {
		t.Fatal("expected error when collecting only blocked purchaseID")
	}
}

func TestAuctionPilotSupportsLargeMaterialStack(t *testing.T) {
	const item = 3166
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "large_stack.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	a := auctionFixtureAccount(t, store, "test_large_stack")
	seller := auctionFixtureActor(t, store, a, "Seller", inventory.Bag{
		Items: []inventory.BagItem{{Slot: 121, Template: item, Amount: 5000}},
	})
	buyer := auctionFixtureActor(t, store, a, "Buyer", inventory.Bag{
		Gold:  10000,
		Items: []inventory.BagItem{{Slot: 121, Template: item, Amount: 1200}},
	})

	// List 2500 units (> legacy 1000 MissingStackLimit, <= 999999 US100 material cap).
	auctionExpectAck(t, auctionNative(t, seller, 183, 1, auctionFixtureList(item, 2500, 2)), 183, true)
	offerID := auctionFixtureOffers(t, seller)[0].ID
	auctionExpectAck(t, auctionNative(t, buyer, 185, 2, auctionFixtureBuy(5000, 0, offerID, item)), 185, true)

	bm := auctionFixtureMail(t, buyer)
	if len(bm) != 1 || bm[0].Count != 2500 {
		t.Fatalf("buyer delivery = %+v, want 2500", bm)
	}
	auctionExpectAck(t, auctionNative(t, buyer, 134, 3, auctionFixtureCollect(bm[0].ID)), 134, true)
	bb := auctionFixtureBag(t, buyer)
	if len(bb.Items) != 1 || bb.Items[0].Amount != 3700 {
		t.Fatalf("buyer merged material stack = %+v, want single stack of 3700", bb.Items)
	}
}

func TestAuctionSellerListLayoutAndTradeHistoryCMD1839(t *testing.T) {
	const item = 3166
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "history_seller.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	a := auctionFixtureAccount(t, store, "test_history")
	seller := auctionFixtureActor(t, store, a, "Seller", inventory.Bag{
		Gold:  1000,
		Items: []inventory.BagItem{{Slot: 121, Template: item, Amount: 10}},
	})
	buyer := auctionFixtureActor(t, store, a, "Buyer", inventory.Bag{Gold: 200000})

	// List 5 units at 11133 each (55665 total) — mirrors user's live screenshot scenario.
	auctionExpectAck(t, auctionNative(t, seller, 183, 1, auctionFixtureList(item, 5, 11133)), 183, true)
	own := auctionExpectAck(t, auctionNative(t, seller, 188, 2, nil), 188, true)
	if len(own) != 3+protocol.AuctionRowSize || own[2] != 1 {
		t.Fatalf("ACK 188 length mismatch: %x", own)
	}
	row := own[3:]
	if gotBid := binary.LittleEndian.Uint32(row[0x08:]); gotBid != 0xffffffff {
		t.Fatalf("ACK 188 BidPrice = %#x, want 0xffffffff", gotBid)
	}
	if gotBuyout := binary.LittleEndian.Uint32(row[0x0c:]); gotBuyout != 55665 {
		t.Fatalf("ACK 188 BuyoutPrice = %d, want 55665", gotBuyout)
	}
	if row[0x1d] == 0 {
		t.Fatalf("ACK 188 RemainingHours = 0, want > 0")
	}
	if gotTmpl := binary.LittleEndian.Uint32(row[0x20:]); gotTmpl != item {
		t.Fatalf("ACK 188 Item template = %d, want %d", gotTmpl, item)
	}
	if gotCount := binary.LittleEndian.Uint32(row[0x108:]); gotCount != 5 {
		t.Fatalf("ACK 188 Count at +0x108 = %d, want 5", gotCount)
	}

	offerID := binary.LittleEndian.Uint64(row[0:])
	auctionExpectAck(t, auctionNative(t, buyer, 334, 3, auctionFixtureBuy(33399, 3, offerID, item)), 334, true)

	// Verify Tab 3 History (CMD 1839 -> ACK 1839) on both seller (TradeKind=0) and buyer (TradeKind=1).
	sHist := auctionExpectAck(t, auctionNative(t, seller, protocol.CmdAuctionHistoryList, 4, nil), protocol.CmdAuctionHistoryList, true)
	if len(sHist) != 2+protocol.AuctionRowSize || sHist[1] != 1 {
		t.Fatalf("seller ACK 1839 = %x", sHist)
	}
	shRow := sHist[2:]
	if shRow[0x16] != 0 || binary.LittleEndian.Uint32(shRow[0x18:]) != 33399 ||
		binary.LittleEndian.Uint32(shRow[0x1c:]) != 3 || binary.LittleEndian.Uint32(shRow[0x24:]) != 11133 ||
		binary.LittleEndian.Uint32(shRow[0x2a:]) != item {
		t.Fatalf("unexpected seller HistoryRow: %x", shRow[:0x40])
	}

	bHist := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionHistoryList, 5, nil), protocol.CmdAuctionHistoryList, true)
	if len(bHist) != 2+protocol.AuctionRowSize || bHist[1] != 1 {
		t.Fatalf("buyer ACK 1839 = %x", bHist)
	}
	bhRow := bHist[2:]
	if bhRow[0x16] != 1 || binary.LittleEndian.Uint32(bhRow[0x18:]) != 33399 ||
		binary.LittleEndian.Uint32(bhRow[0x1c:]) != 3 || binary.LittleEndian.Uint32(bhRow[0x24:]) != 11133 {
		t.Fatalf("unexpected buyer HistoryRow: %x", bhRow[:0x40])
	}

	// Clicking a history row sends CMD 1840 with the history row ID -> ACK 1840 tuple [total, count, unitPrice].
	histID := binary.LittleEndian.Uint64(bhRow[0:])
	det := auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionBulkBuy, 6, binary.LittleEndian.AppendUint64(nil, histID)), protocol.CmdAuctionBulkBuy, true)
	if len(det) != 1+8+2+1+12 || det[11] != 1 ||
		binary.LittleEndian.Uint32(det[12:]) != 33399 ||
		binary.LittleEndian.Uint32(det[16:]) != 3 ||
		binary.LittleEndian.Uint32(det[20:]) != 11133 {
		t.Fatalf("CMD 1840 history detail ACK invalid: %x", det)
	}

	// Bookmarks CMD 1837 / CMD 1838.
	bmReq := binary.LittleEndian.AppendUint32(nil, item)
	bmReq = append(bmReq, 0, 0, 0, 0)
	auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionBookmarkAdd, 7, bmReq), protocol.CmdAuctionBookmarkAdd, true)
	marks, err := store.TownAuctionBookmarks(ctx, buyer.account, buyer.role.ID)
	if err != nil || len(marks) != 1 || marks[0] != item {
		t.Fatalf("bookmarks after add = (%+v, %v)", marks, err)
	}
	auctionExpectAck(t, auctionNative(t, buyer, protocol.CmdAuctionBookmarkDel, 8, bmReq), protocol.CmdAuctionBookmarkDel, true)
	marks, err = store.TownAuctionBookmarks(ctx, buyer.account, buyer.role.ID)
	if err != nil || len(marks) != 0 {
		t.Fatalf("bookmarks after delete = (%+v, %v)", marks, err)
	}
}
