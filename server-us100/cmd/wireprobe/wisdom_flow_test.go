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
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"dfolan/internal/world"
)

func TestWisdomStagedNativeOpenStartPickupWalletAndExchange(t *testing.T) {
	bundle, exchange := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"), os.Getenv("US100_TEST_WISDOM_EXCHANGE_SOURCE")
	if bundle == "" || exchange == "" {
		t.Skip("audited Wisdom activity and exchange source not supplied")
	}
	decode := func(path string, into any) {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(body, into); err != nil {
			t.Fatal(err)
		}
	}
	var src struct {
		Rules  catalog.LegacyWisdomRules `json:"wisdom_simulator"`
		Source pvf.ArchiveSnapshot
	}
	var shop struct {
		Source string
		Client string `json:"client_sha256"`
		Shop   catalog.ScriptRecord
		Items  map[uint32]catalog.ScriptRecord
	}
	var c struct {
		Hash       string `json:"candidate_sha256"`
		WisdomRoom struct {
			Predecessor string `json:"predecessor_sha256"`
		} `json:"wisdom_room"`
	}
	decode(filepath.Join(bundle, "source-rules.json"), &src)
	decode(exchange, &shop)
	decode(os.Getenv("US100_TEST_LEGACY_CLIENT_RECEIPT"), &c)
	offers, err := catalog.ParseWisdomExchange(shop.Shop, shop.Items)
	if err != nil || len(offers) != 11 || shop.Source != src.Source.Checksum || (shop.Client != c.Hash && shop.Client != c.WisdomRoom.Predecessor) ||
		offers[50051695].Cost != 30 || offers[50051695].Max != 5 || offers[50051699].Max != 1 ||
		offers[50051701].Period != "daily" || offers[50051716].Period != "" {
		t.Fatalf("invalid source exchange roster: %v %+v", err, offers)
	}
	ctx := context.Background()
	db, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "wisdom-staged.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := db.DevelopmentAccount(ctx, "wisdom-staged")
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := inventory.SaveBag(json.RawMessage(`{"level":100,"awakening":2}`), inventory.Bag{Version: "ordinary-bag-v1", Gold: 50})
	if err != nil {
		t.Fatal(err)
	}
	role, err := db.CreateCharacter(ctx, storage.Character{AccountID: account, Name: "WisdomNative", State: fixture, ConfigVersion: src.Source.Checksum}, 20)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	room := storage.WorldPosition{Town: 1, Area: 2}
	w := &worldSession{account: account, role: role,
		characters: &character.Service{Store: db},
		loot: &loot.Service{Catalog: catalog.LootCatalog{Source: src.Source}, BagRules: inventory.BagRules{
			Source: src.Source.Checksum, MissingStackLimit: 1000, Slots: map[string][2]uint16{"[throw]": {65, 120}},
			SlotAliases: map[string]string{"[booster]": "[throw]"},
		}},
		state: storage.WorldState{Position: room},
		service: &world.Service{Catalog: catalog.WorldCatalog{Source: src.Source, Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(room.Town, room.Area): {Kind: "[gate]", Imports: []string{"map/common/(r)gate_seria.map"}},
		}}},
		wisdom: &wisdomRuntime{source: src.Source.Checksum, rules: src.Rules, offers: offers,
			window: events.SummerAttendancePolicy{Enabled: true, StartsAt: now.Add(-time.Hour).Format(time.RFC3339), EndsAt: now.Add(time.Hour).Format(time.RFC3339)},
			payout: events.WisdomRunPolicy{SliversPerBreak: 2}, // explicit test economy; not an assertion of historical payout
			base:   protocol.WisdomSimulatorSnapshot{Header8: 21, Header12: 23}.Encode(),
		},
	}
	owner, when, ok := w.wisdomScope(now)
	if !ok {
		t.Fatal("qualified fixture not in scope")
	}
	base, e1 := buildActiveEventsPayload(events.Neutral(), now)
	active, e2 := buildActiveEventsPayload(events.Neutral(), now, false, false, w.wisdomAdvertised(now))
	if e1 != nil || e2 != nil || len(active) != len(base)+3 || active[0] != base[0]+1 ||
		!bytes.Contains(active, []byte{0x45, 0x10, 0}) || bytes.Contains(base, []byte{0x45, 0x10, 0}) ||
		w.wisdomAdvertised(now.Add(time.Hour)) {
		t.Fatal("4165 EventManager presence is not confined to the elected preview")
	}
	plan, err := w.openWisdom(ctx, now)
	if err != nil || len(plan) != 2 || plan[0].ID != protocol.NotiWisdomSimulatorMain || len(plan[0].Payload) != 127 ||
		plan[1].ID != 14 || plan[1].Payload[0] != protocol.DanjiInventorySpace {
		t.Fatalf("invalid open plan: %+v %v", plan, err)
	}
	cmd := func(at time.Time, act ...uint32) []outboundPacket {
		t.Helper()
		plan, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDWisdomSimulator, act...), at)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	word := func(p outboundPacket, i int) uint32 { return binary.LittleEndian.Uint32(p.Payload[5+4*i:]) }
	if p := cmd(now, 1); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatal("pickup without an owned pillar succeeded")
	}
	if p := cmd(now, 5, 2); len(p) != 1 || word(p[0], 0) != 5 || word(p[0], 1) != 2 {
		t.Fatal("native simulated channel not selected")
	}
	p := cmd(now, 0)
	if len(p) != 1 || p[0].Payload[0] != 1 || word(p[0], 0) != 0 {
		t.Fatal("native start not acknowledged")
	}
	drop := word(p[0], 2)
	if p = cmd(now.Add(time.Second), 5, 3); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatal("changed the selected channel during a fight")
	}
	if p = cmd(now.Add(time.Second), 1); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatal("accepted a pickup before combat")
	}
	if p = cmd(now.Add(13*time.Second), 1); len(p) != 0 {
		t.Fatal("picked up before the animation deadline")
	}
	if p = w.wisdomTickPackets(now.Add(15 * time.Second)); len(p) != 2 || word(p[0], 0) != 1 || word(p[0], 1) != 0 ||
		word(p[0], 2) != drop || word(p[0], 3) != 2 || word(p[0], 4) != 23 || word(p[0], 5) != 21 ||
		p[1].ID != protocol.NotiWisdomSimulatorAux {
		t.Fatalf("invalid pickup commit/ACK: %+v", p)
	}
	if p = cmd(now.Add(16*time.Second), 1); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatal("replayed pickup")
	}
	_, applied, err := db.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "fixture-earned-stones",
		func(st *events.WisdomState) error {
			// Simulate the isolated fixture's prior progress, not a client
			// credit or a real account transfer.
			st.Stones = 130
			st.DailyDrops = 10
			st.Slivers += 100
			return nil
		})
	if err != nil || !applied {
		t.Fatal(err)
	}
	p = cmd(now.Add(18*time.Second), 4, 0)
	if len(p) != 3 || word(p[0], 0) != 4 || p[1].ID != protocol.NotiWisdomSimulatorAux || p[2].ID != 14 {
		t.Fatal("eligible goal did not sync the native claim state and account stones")
	}
	if goals, err := protocol.DecodeWisdomSimulatorAux(p[1].Payload); err != nil || goals.Flags != 1 || goals.Values[0] != 10 {
		t.Fatalf("incorrect native goal state: %+v %v", goals, err)
	}
	if p = cmd(now.Add(19*time.Second), 4, 0); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatal("goal was paid twice")
	}
	if p = cmd(now.Add(19*time.Second), 6, 0); len(p) != 1 || word(p[0], 0) != 6 || word(p[0], 2) != 600 || word(p[0], 3) != 2 {
		t.Fatal("native potion did not use the independent sliver wallet or source duration")
	}
	if p = cmd(now.Add(19*time.Second), 6, 0); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatal("duplicate potion purchase")
	}
	buy := make([]byte, 17)
	for i, v := range []uint32{50051695, 5, catalog.WisdomExchangeShop, catalog.WisdomExchangeNPC} {
		binary.LittleEndian.PutUint32(buy[4*i:], v)
	}
	now = now.Add(20 * time.Second)
	slots := w.loot.BagRules.Slots
	w.loot.BagRules.Slots = nil
	if _, code, err := w.handleNPCShopBuy(ctx, nil, []byte("wisdom-one-order"), buy, now); err == nil || code != 10 {
		t.Fatal("an order without a free compatible bag slot was not safely refused")
	}
	w.loot.BagRules.Slots = slots
	p, code, err := w.handleNPCShopBuy(ctx, nil, []byte("wisdom-one-order"), buy, now)
	if err != nil || code != 0 || len(p) != 4 || p[0].ID != protocol.CmdNPCShopBuy || p[2].Payload[0] != protocol.DanjiInventorySpace {
		t.Fatalf("native shop response: %d %v %+v", code, err, p)
	}
	if _, _, err = w.handleNPCShopBuy(ctx, nil, []byte("wisdom-one-order"), buy, now); err == nil {
		t.Fatal("exchange replay")
	}
	binary.LittleEndian.PutUint32(buy[4:], 1)
	if _, code, err := w.handleNPCShopBuy(ctx, nil, []byte("wisdom-two-order"), buy, now); err == nil || code != 14 {
		t.Fatal("daily 5-box limit not enforced independently of balance")
	}
	if list := w.queryWisdomShop(now, catalog.WisdomExchangeNPC); len(list) != 2 || list[0].ID != protocol.CmdNPCShopLimits || list[1].ID != 14 {
		t.Fatal("shop did not refresh its account wallet and limit")
	}
	st, _, err := db.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "", nil)
	bag, bErr := inventory.ReadBag(w.role.State)
	if err != nil || bErr != nil || len(bag.Items) != 1 || bag.Items[0].Template != 50051695 ||
		bag.Items[0].Amount != 5 || bag.Gold != 50 || st.Stones != 30 || st.Slivers != 2 || st.ExchangeCount(offers[50051695]) != 5 || st.Day != when.Day {
		t.Fatalf("exchange did not settle the correct wallet and real bag: %+v %+v (%v %v)", st, bag, err, bErr)
	}
	committed, err := db.LiveCharacter(account, w.role.ID)
	if err != nil || string(committed.State) != string(w.role.State) {
		t.Fatal("in-memory and committed role bag differ")
	}
	_, applied, err = db.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "fixture-earned-slivers",
		func(st *events.WisdomState) error { st.Slivers += 18000; return nil })
	if err != nil || !applied {
		t.Fatal("cannot provision internal upgrades fixture")
	}
	if p = cmd(now, 7, 1); len(p) != 2 || word(p[0], 0) != 7 || word(p[0], 1) != 1 ||
		word(p[0], 2) != 1 || word(p[0], 3) != 10002 {
		t.Fatal("permanent upgrade used the wrong currency, value or reply")
	}
	if p = cmd(now, 7, 3); len(p) != 2 || word(p[0], 1) != 3 || word(p[0], 2) != 1 ||
		word(p[0], 3) != 2 || word(p[0], 4) >= 24 || word(p[0], 5) == 0 {
		t.Fatal("one-time mythic purchase did not send its actual simulator row")
	}
	if p = cmd(now, 7, 3); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatal("replayed one-time mythic purchase")
	}
	if profile := os.Getenv("US100_TEST_WISDOM_PREVIEW_PROFILE"); profile != "" {
		rt, err := loadWisdomPreview(profile)
		if err != nil {
			t.Fatal(err)
		}
		w.wisdom.ticket, w.wisdom.ticketBoxes = rt.ticket, rt.ticketBoxes
		boxSlot := bag.Items[0].Slot
		open := make([]byte, 8)
		binary.LittleEndian.PutUint16(open, boxSlot)
		binary.LittleEndian.PutUint32(open[2:], 1)
		frame := []byte("wisdom-ticket-box-5")
		if _, err = w.openWisdomTicketBox(ctx, frame, open, now); err == nil {
			t.Fatal("missing material slot should roll back the box debit")
		}
		w.loot.BagRules.Slots["[material]"] = [2]uint16{121, 176}
		boxed, err := w.openWisdomTicketBox(ctx, frame, open, now)
		if err != nil || len(boxed) != 2 || boxed[0].ID != 160 ||
			binary.LittleEndian.Uint32(boxed[0].Payload[14:]) != catalog.WisdomTicketTemplate ||
			binary.LittleEndian.Uint32(boxed[0].Payload[18:]) != 5 {
			t.Fatalf("original ticket box ACK mismatch: %+v %v", boxed, err)
		}
		if _, err = w.openWisdomTicketBox(ctx, frame, open, now); err == nil {
			t.Fatal("replaying ticket box lost another box")
		}
		bag, err := inventory.ReadBag(w.role.State)
		if err != nil || len(bag.Items) != 2 || bag.Items[0].Amount != 4 || bag.Items[1].Template != catalog.WisdomTicketTemplate || bag.Items[1].Amount != 5 ||
			rt.ticketBoxes[50051699] != 100 {
			t.Fatalf("original ticket payout not settled: %+v %v", bag, err)
		}
		_, applied, err := db.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "fixture-large-box-stones",
			func(st *events.WisdomState) error {
				st.Stones += 2 * 750 // enough for a second order, which the weekly cap must reject
				return nil
			})
		if err != nil || !applied {
			t.Fatalf("cannot provision weekly exchange fixture: %v", err)
		}
		binary.LittleEndian.PutUint32(buy, 50051699) // quantity stays at 1
		if plan, code, err := w.handleNPCShopBuy(ctx, nil, []byte("wisdom-weekly-one"), buy, now); err != nil || code != 0 || len(plan) != 4 || plan[0].ID != protocol.CmdNPCShopBuy || plan[2].ID != 14 {
			t.Fatalf("weekly 100-ticket box exchange: %d %v %+v", code, err, plan)
		}
		if _, code, err := w.handleNPCShopBuy(ctx, nil, []byte("wisdom-weekly-two"), buy, now); err == nil || code != 14 {
			t.Fatal("weekly cap did not reject a distinct, funded second order")
		}
		bag, err = inventory.ReadBag(w.role.State)
		if err != nil || len(bag.Items) != 3 {
			t.Fatalf("weekly box did not reach the ordinary inventory: %+v %v", bag, err)
		}
		var bigSlot uint16
		for _, it := range bag.Items {
			if it.Template == 50051699 && it.Amount == 1 {
				bigSlot = it.Slot
			}
		}
		if w.wisdomTicketBoxAt(bigSlot) != 50051699 {
			t.Fatal("native CMD160 router cannot see the weekly box")
		}
		binary.LittleEndian.PutUint16(open, bigSlot)
		bigFrame := []byte("wisdom-ticket-box-100")
		boxed, err = w.openWisdomTicketBox(ctx, bigFrame, open, now)
		if err != nil || len(boxed) != 2 || boxed[0].ID != 160 || boxed[1].ID != 14 ||
			binary.LittleEndian.Uint32(boxed[0].Payload[14:]) != catalog.WisdomTicketTemplate ||
			binary.LittleEndian.Uint32(boxed[0].Payload[18:]) != 100 {
			t.Fatalf("weekly box gave the wrong native award: %v %+v", err, boxed)
		}
		if w.wisdomTicketBoxAt(bigSlot) != 0 {
			t.Fatal("opened weekly box remains available")
		}
		finalRole, roleErr := db.LiveCharacter(account, w.role.ID)
		bag, bErr = inventory.ReadBag(finalRole.State)
		st, _, err = db.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "", nil)
		if err != nil || roleErr != nil || bErr != nil || len(bag.Items) != 2 || bag.Items[1].Amount != 105 ||
			bag.Items[1].Template != catalog.WisdomTicketTemplate || bag.Gold != 50 || st.Stones != 780 || st.Slivers != 2 ||
			st.ExchangeCount(offers[50051699]) != 1 || st.ExchangeCount(offers[50051695]) != 5 {
			t.Fatalf("wallets, weekly limit, and persisted ticket stack diverged: %+v %+v %v %v %v", st, bag, err, roleErr, bErr)
		}
	}
}
