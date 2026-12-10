package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/db100"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func TestPremiumDirectEveryListing(t *testing.T) {
	const sum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	apply := premiumDelivery(catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: sum}}, rules)
	for id, l := range premiumListings {
		b := make([]byte, 24)
		b[2] = 1
		b[4] = 255
		b[5] = 255
		binary.LittleEndian.PutUint32(b[6:], id)
		rows, err := premiumOrder(b)
		if err != nil || len(rows) != 1 || rows[0] != l {
			t.Fatalf("listing %d: %v", id, err)
		}
		st, e := inventory.SaveBag(json.RawMessage("{}"), inventory.Bag{Version: "ordinary-bag-v1", Gold: 600000})
		if e != nil {
			t.Fatal(e)
		}
		state, delivery, e := apply(storage.Character{State: st, ConfigVersion: sum}, rows)
		if e != nil {
			t.Fatal(e)
		}
		bag, e := inventory.ReadBag(state)
		if e != nil || bag.Gold != 600000-l.Gold {
			t.Fatalf("bad gold or bag: %d", id)
		}
		if term, ok := l.Contract(); ok {
			var ds []struct {
				ContractKind byte `json:"contract_kind"`
				Days         int64
				Slot         *int
			}
			if len(bag.Items) != 0 || json.Unmarshal(delivery, &ds) != nil || len(ds) != 1 || ds[0].ContractKind != term.Kind || ds[0].Days != term.Days || ds[0].Slot != nil {
				t.Fatalf("wrong activation %d", id)
			}
		} else if step, ok := characterSlotExpandStep(l.Template); ok {
			var ds []struct {
				Expand int  `json:"character_slot_expand"`
				Slot   *int `json:"slot"`
			}
			if len(bag.Items) != 0 || json.Unmarshal(delivery, &ds) != nil || len(ds) != 1 || ds[0].Expand != step || ds[0].Slot != nil {
				t.Fatalf("wrong character slot activation %d: items=%d delivery=%s", id, len(bag.Items), delivery)
			}
		} else if len(bag.Items) != 1 || bag.Items[0].Template != l.Template || bag.Items[0].Amount != 1 {
			t.Fatalf("wrong delivery %d", id)
		}
		b[10] = 1
		if _, e = premiumOrder(b); e == nil {
			t.Fatal("accepted unsupported option")
		}
		b[10] = 0
		b[23] = 1
		if _, e = premiumOrder(b); e == nil {
			t.Fatal("accepted nonzero padding")
		}
	}
}

func TestCeraShopDanjiPotCartGoldAndAvatarPurchase(t *testing.T) {
	const sum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	apply := premiumDelivery(catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: sum}}, rules)

	// Exact live-captured 2-item DANJI Pot 100 EA (3000254) cart request from events.jsonl.
	liveCartHex := "00000200ff00bec72d000000000000000000ff00bec72d000000000000000000"
	rawCart, err := hex.DecodeString(liveCartHex)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := premiumOrder(rawCart)
	if err != nil || len(lines) != 2 {
		t.Fatalf("live DANJI cart refused: lines=%+v err=%v", lines, err)
	}
	for i, l := range lines {
		if l.Product != 3000254 || l.Template != 590004385 || l.Quantity != 100 || l.Cera != 7900 || l.Gold != 0 {
			t.Fatalf("line %d mismatch: %+v", i, l)
		}
	}
	st, err := inventory.SaveBag(json.RawMessage("{}"), inventory.Bag{Version: "ordinary-bag-v1", Gold: 500000})
	if err != nil {
		t.Fatal(err)
	}
	nextState, _, err := apply(storage.Character{State: st, ConfigVersion: sum}, lines)
	if err != nil {
		t.Fatalf("DANJI pot delivery failed: %v", err)
	}
	bag, err := inventory.ReadBag(nextState)
	if err != nil || len(bag.Items) != 1 || bag.Items[0].Template != 590004385 || bag.Items[0].Amount != 200 {
		t.Fatalf("expected 200 stacked DANJI pots, got %+v err=%v", bag.Items, err)
	}

	// Gold-priced shop item (Avatar Dye Remover 3000819, 300,000 Gold) + Avatar with stat option bytes (3107733, 120 CERA).
	mixed := make([]byte, 32)
	mixed[2] = 2
	// Line 0: 3000819 (gold)
	mixed[4], mixed[5] = 255, 0
	binary.LittleEndian.PutUint32(mixed[6:], 3000819)
	// Line 1: 3107733 (avatar) with non-zero option byte at +6
	mixed[18], mixed[19] = 255, 1
	binary.LittleEndian.PutUint32(mixed[20:], 3107733)
	mixed[24] = 3
	mixedLines, err := premiumOrder(mixed)
	if err != nil || len(mixedLines) != 2 || mixedLines[0].Gold != 300000 || mixedLines[1].Kind != "avatar" || mixedLines[1].Cera != 120 {
		t.Fatalf("mixed gold+avatar order failed: %+v err=%v", mixedLines, err)
	}
	nextState2, _, err := apply(storage.Character{State: nextState, ConfigVersion: sum}, mixedLines)
	if err != nil {
		t.Fatalf("mixed delivery failed: %v", err)
	}
	bag2, err := inventory.ReadBag(nextState2)
	if err != nil || bag2.Gold != 200000 || len(bag2.Avatars) != 1 || bag2.Avatars[0].Template != 515540507 {
		t.Fatalf("unexpected mixed bag: gold=%d avatars=%+v err=%v", bag2.Gold, bag2.Avatars, err)
	}
	if avPayload, err := inventory.AvatarPayload(nextState2); err != nil || len(avPayload) == 0 {
		t.Fatalf("avatar payload failed: %v", err)
	}
}

func TestCeraShopInventoryExpansionStages(t *testing.T) {
	const sum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	apply := premiumDelivery(catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: sum}}, rules)
	makeOrder := func(product uint32) []storage.CartLine {
		b := make([]byte, 24)
		b[2], b[4], b[5] = 1, 255, 255
		binary.LittleEndian.PutUint32(b[6:], product)
		lines, err := premiumOrder(b)
		if err != nil {
			t.Fatalf("order %d failed: %v", product, err)
		}
		return lines
	}
	st0, err := inventory.SaveBag(json.RawMessage("{}"), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	// Stage 2 before Stage 1 must be refused.
	if _, _, err := apply(storage.Character{State: st0, ConfigVersion: sum}, makeOrder(3000148)); err == nil {
		t.Fatal("expected Stage 2 purchase before Stage 1 to fail")
	}
	// Stage 1 (3000147 / 2660296, 40 CERA) expands 0 -> 8 without dropping a dummy item in bag.
	st1, del1, err := apply(storage.Character{State: st0, ConfigVersion: sum}, makeOrder(3000147))
	if err != nil {
		t.Fatalf("Stage 1 purchase failed: %v", err)
	}
	bag1, err := inventory.ReadBag(st1)
	if err != nil || bag1.ExpandedSlots != 8 || len(bag1.Items) != 0 {
		t.Fatalf("unexpected Stage 1 bag: expanded=%d items=%+v del=%s err=%v", bag1.ExpandedSlots, bag1.Items, string(del1), err)
	}
	// Re-buying Stage 1 must be refused.
	if _, _, err := apply(storage.Character{State: st1, ConfigVersion: sum}, makeOrder(3000147)); err == nil {
		t.Fatal("expected duplicate Stage 1 purchase to fail")
	}
	// Stage 2 (3000148 / 2660297, 90 CERA) expands 8 -> 16.
	st2, _, err := apply(storage.Character{State: st1, ConfigVersion: sum}, makeOrder(3000148))
	if err != nil {
		t.Fatalf("Stage 2 purchase failed: %v", err)
	}
	bag2, err := inventory.ReadBag(st2)
	if err != nil || bag2.ExpandedSlots != 16 || len(bag2.Items) != 0 {
		t.Fatalf("unexpected Stage 2 bag: expanded=%d items=%+v err=%v", bag2.ExpandedSlots, bag2.Items, err)
	}
	// Further expansion beyond max (16) must be refused.
	if _, _, err := apply(storage.Character{State: st2, ConfigVersion: sum}, makeOrder(3000148)); err == nil {
		t.Fatal("expected purchase past max stage to fail")
	}
}

func TestCeraShopProtectionTicketsAndNoti53Permission(t *testing.T) {
	const sum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	apply := premiumDelivery(catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: sum}}, rules)

	fp := fundsPayload(59560)
	if len(fp) != 9 || fp[0] != 1 || binary.LittleEndian.Uint32(fp[1:5]) != 59560 || binary.LittleEndian.Uint32(fp[5:9]) != 1 {
		t.Fatalf("NOTI 53 must keep ceraShopAllowed=1 to avoid Web Store lockout (DSTR 91302), got %x", fp)
	}

	// Reinforcement Protection Ticket (3001195, 990 CERA) and Amplifying Protection Ticket (3001196, 1290 CERA),
	// including with coupon flag byte p[3] == 1.
	for _, tc := range []struct {
		product  uint32
		template uint32
		cera     int64
		coupon   byte
	}{
		{3001195, 50022396, 990, 0},
		{3001196, 50022395, 1290, 1},
	} {
		b := make([]byte, 24)
		b[0] = 0
		b[2] = 1
		b[3] = tc.coupon
		b[4] = 255
		b[5] = 0
		binary.LittleEndian.PutUint32(b[6:], tc.product)
		mode, lines, err := premiumOrderWithMode(b)
		if err != nil || mode != 0 || len(lines) != 1 || lines[0].Product != tc.product || lines[0].Template != tc.template || lines[0].Cera != tc.cera {
			t.Fatalf("protection ticket %d refused: mode=%d lines=%+v err=%v", tc.product, mode, lines, err)
		}
		st, err := inventory.SaveBag(json.RawMessage("{}"), inventory.Bag{Version: "ordinary-bag-v1"})
		if err != nil {
			t.Fatal(err)
		}
		nextState, _, err := apply(storage.Character{State: st, ConfigVersion: sum}, lines)
		if err != nil {
			t.Fatalf("protection ticket %d delivery failed: %v", tc.product, err)
		}
		bag, err := inventory.ReadBag(nextState)
		if err != nil || len(bag.Items) != 1 || bag.Items[0].Template != tc.template || bag.Items[0].Amount != 1 {
			t.Fatalf("protection ticket %d bag mismatch: %+v err=%v", tc.product, bag.Items, err)
		}
	}
}

func TestMileageShopOrdersDeliveryAndBalances(t *testing.T) {
	const sum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	if len(mileageShopListings) != 216 {
		t.Fatalf("expected 216 mileageShopListings, got %d", len(mileageShopListings))
	}
	for pid, l := range mileageShopListings {
		if l.Mileage <= 0 || l.Cera != 0 || l.Gold != 0 {
			t.Fatalf("invalid mileage listing %d: %+v", pid, l)
		}
		if _, dup := ceraShopListings[pid]; dup {
			t.Fatalf("product %d collides between CERA shop and Mileage shop", pid)
		}
	}

	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	apply := premiumDelivery(catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: sum}}, rules)

	// Exact live-captured Mileage Shop CMD 64 hex for 3600033 ([M] Faithful Material Pouch, 10 Mileage).
	raw, err := hex.DecodeString("01000100ff00a1ee36000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	mode, lines, err := premiumOrderWithMode(raw)
	if err != nil || mode != 1 || len(lines) != 1 || lines[0].Product != 3600033 || lines[0].Template != 590704678 || lines[0].Mileage != 10 {
		t.Fatalf("live mileage buy 3600033 failed: mode=%d lines=%+v err=%v", mode, lines, err)
	}
	ackOK := cartAckMode(3600033, 0, 0, 1, mode)
	if ackOK[0] != 1 || ackOK[1] != 1 {
		t.Fatalf("expected ACK 64 mode=1 success, got %x", ackOK)
	}
	ackFail := cartAckMode(3600033, 11, 0, 1, mode)
	if ackFail[0] != 0 || ackFail[3] != 1 {
		t.Fatalf("expected ACK 64 mode=1 failure, got %x", ackFail)
	}

	// Mode mismatch must be refused.
	badMode := append([]byte(nil), raw...)
	badMode[0] = 0
	if _, _, err := premiumOrderWithMode(badMode); err == nil {
		t.Fatal("expected buying mileage item in CERA mode 0 to fail")
	}
	ceraInMileageMode := make([]byte, 24)
	ceraInMileageMode[0] = 1
	ceraInMileageMode[2] = 1
	ceraInMileageMode[4] = 255
	ceraInMileageMode[5] = 0
	binary.LittleEndian.PutUint32(ceraInMileageMode[6:], 3001195)
	if _, _, err := premiumOrderWithMode(ceraInMileageMode); err == nil {
		t.Fatal("expected buying CERA item in Mileage mode 1 to fail")
	}

	// Creature Rename Card (3600029, template 25, 80 Mileage) -> Space 7 CreatureItems,
	// and Mileage Avatar (3610000, template 501550001, 15 Mileage) -> Avatars with option bytes.
	cart := make([]byte, 48)
	cart[0] = 1
	cart[2] = 3
	cart[4], cart[5] = 255, 0
	binary.LittleEndian.PutUint32(cart[6:], 3600033)
	cart[18], cart[19] = 255, 1
	binary.LittleEndian.PutUint32(cart[20:], 3600029)
	cart[32], cart[33] = 255, 2
	binary.LittleEndian.PutUint32(cart[34:], 3610000)
	cart[38] = 2

	mode, cartLines, err := premiumOrderWithMode(cart)
	if err != nil || mode != 1 || len(cartLines) != 3 {
		t.Fatalf("mileage cart order failed: mode=%d lines=%+v err=%v", mode, cartLines, err)
	}
	st, err := inventory.SaveBag(json.RawMessage("{}"), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	nextState, _, err := apply(storage.Character{State: st, ConfigVersion: sum}, cartLines)
	if err != nil {
		t.Fatalf("mileage cart delivery failed: %v", err)
	}
	bag, err := inventory.ReadBag(nextState)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Items) != 1 || bag.Items[0].Template != 590701345 || bag.Items[0].Amount != 1 {
		t.Fatalf("expected unwrapped 590701345 x1 in bag.Items, got %+v", bag.Items)
	}
	if len(bag.CreatureItems) != 1 || bag.CreatureItems[0].Template != 25 {
		t.Fatalf("expected template 25 in bag.CreatureItems, got %+v", bag.CreatureItems)
	}
	if len(bag.Avatars) != 1 || bag.Avatars[0].Template != 501550001 {
		t.Fatalf("expected 501550001 in bag.Avatars, got %+v", bag.Avatars)
	}
}

func TestMileageShopAllPageItemsAvatarsAndMultiCart(t *testing.T) {
	const sum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	ctx := context.Background()
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	deliver := premiumDelivery(catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: sum}}, rules)

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "mileage_cart.db"), SkipSeed: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	initState, err := inventory.SaveBag(json.RawMessage(`{}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	var startMileage int64 = 100000
	err = store.Database().Mutate(func(tx *db100.Tx) error {
		if err := tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 42, "wire_id": 10, "name": "MileageBuyer", "profession": 0,
			"config_version": sum,
			"state":          json.RawMessage(initState),
		}); err != nil {
			return err
		}
		return tx.Put("account_currency", "42", map[string]any{
			"account_id": 42,
			"cera":       59560,
			"mileage":    startMileage,
		})
	})
	if err != nil {
		t.Fatalf("seed db: %v", err)
	}

	buildMileageOrder := func(items []struct {
		pid     uint32
		optIdx  byte
		period  byte
		optTail [8]byte
	}) []byte {
		rawLen := 4 + len(items)*14
		paddedLen := (rawLen + 7) / 8 * 8
		b := make([]byte, paddedLen)
		b[0] = 1
		b[2] = byte(len(items))
		for i, it := range items {
			off := 4 + i*14
			b[off] = it.optIdx
			b[off+1] = it.period
			binary.LittleEndian.PutUint32(b[off+2:], it.pid)
			copy(b[off+6:off+14], it.optTail[:])
		}
		return b
	}

	// 1. All 16 non-avatar Mileage Shop items (including all 7 Page 2 items from the screenshot).
	allNonAvatarPIDs := []uint32{
		3600038, 3600033, 3600034, 3600035, 3600036, 3600037,
		3600023, 3600026,
		3600027, 3600028, 3600029, 3600030, 3600031, 3600032,
		3000700, 3000699,
	}
	wantMileage := startMileage
	for _, pid := range allNonAvatarPIDs {
		pkt := buildMileageOrder([]struct {
			pid     uint32
			optIdx  byte
			period  byte
			optTail [8]byte
		}{{pid: pid, optIdx: 255, period: 0}})
		mode, lines, err := premiumOrderWithMode(pkt)
		if err != nil || mode != 1 || len(lines) != 1 || lines[0].Product != pid {
			t.Fatalf("premiumOrderWithMode(%d): mode=%d lines=%+v err=%v", pid, mode, lines, err)
		}
		receipt, applied, err := store.CompletePremiumCart(ctx, 42, 48, fmt.Sprintf("single/%d", pid), lines, deliver)
		if err != nil || !applied || len(receipt.Delivery) == 0 {
			t.Fatalf("CompletePremiumCart(%d): applied=%v delivery=%s err=%v", pid, applied, string(receipt.Delivery), err)
		}
		wantMileage -= lines[0].Mileage
		_, gotMileage, err := store.AccountBalances(ctx, 42)
		if err != nil || gotMileage != uint64(wantMileage) {
			t.Fatalf("balance after %d = %d, want %d (err=%v)", pid, gotMileage, wantMileage, err)
		}
	}

	// Verify Page 2 items arrived cleanly in Bag (CreatureItems for 3600029, ordinary bag for the rest).
	roleAfterItems, err := store.LiveCharacter(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	bagAfterItems, err := inventory.ReadBag(roleAfterItems.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bagAfterItems.CreatureItems) != 1 || bagAfterItems.CreatureItems[0].Template != 25 {
		t.Fatalf("expected 3600029 (template 25) in CreatureItems, got %+v", bagAfterItems.CreatureItems)
	}
	gotTemplates := map[uint32]bool{}
	for _, it := range bagAfterItems.Items {
		gotTemplates[it.Template] = true
	}
	for _, wantTpl := range []uint32{10325991, 10307645, 10307650, 10316617, 10316618, 50020670} {
		if !gotTemplates[wantTpl] {
			t.Fatalf("missing Page 2 delivered template %d in bag.Items", wantTpl)
		}
	}

	// 2. Avatars with chosen option index in b[0] (0, 1, 2) and period b[1] (0, 2, 255)
	// in both single-item and multi-item carts.
	for idx, tc := range []struct {
		pid    uint32
		optIdx byte
		period byte
	}{
		{3610000, 0, 0},
		{3610000, 1, 2},
		{3610001, 2, 255},
	} {
		pkt := buildMileageOrder([]struct {
			pid     uint32
			optIdx  byte
			period  byte
			optTail [8]byte
		}{{pid: tc.pid, optIdx: tc.optIdx, period: tc.period, optTail: [8]byte{byte(idx + 1)}}})
		mode, lines, err := premiumOrderWithMode(pkt)
		if err != nil || mode != 1 || len(lines) != 1 || lines[0].Kind != "avatar" {
			t.Fatalf("avatar single (%+v) refused: mode=%d lines=%+v err=%v", tc, mode, lines, err)
		}
		_, applied, err := store.CompletePremiumCart(ctx, 42, 48, fmt.Sprintf("av-single/%d", idx), lines, deliver)
		if err != nil || !applied {
			t.Fatalf("avatar single commit (%+v) failed: applied=%v err=%v", tc, applied, err)
		}
		wantMileage -= lines[0].Mileage
	}

	// 3. Multi-item cart: n=2 with b[1]=255 and avatar b[0]=2, plus n=12 (>10, <=33).
	pairCart := buildMileageOrder([]struct {
		pid     uint32
		optIdx  byte
		period  byte
		optTail [8]byte
	}{
		{pid: 3600031, optIdx: 255, period: 255},
		{pid: 3610001, optIdx: 2, period: 255, optTail: [8]byte{4}},
	})
	mode, pairLines, err := premiumOrderWithMode(pairCart)
	if err != nil || mode != 1 || len(pairLines) != 2 {
		t.Fatalf("2-item cart with b[1]=255 / avatar b[0]=2 refused: mode=%d lines=%+v err=%v", mode, pairLines, err)
	}
	if _, applied, err := store.CompletePremiumCart(ctx, 42, 48, "pair-cart", pairLines, deliver); err != nil || !applied {
		t.Fatalf("2-item cart commit failed: applied=%v err=%v", applied, err)
	}
	wantMileage -= pairLines[0].Mileage + pairLines[1].Mileage

	var twelveItems []struct {
		pid     uint32
		optIdx  byte
		period  byte
		optTail [8]byte
	}
	for i := 0; i < 12; i++ {
		twelveItems = append(twelveItems, struct {
			pid     uint32
			optIdx  byte
			period  byte
			optTail [8]byte
		}{pid: 3600031, optIdx: 255, period: 0})
	}
	mode, twelveLines, err := premiumOrderWithMode(buildMileageOrder(twelveItems))
	if err != nil || mode != 1 || len(twelveLines) != 12 {
		t.Fatalf("12-item cart refused: mode=%d len=%d err=%v", mode, len(twelveLines), err)
	}
	if _, applied, err := store.CompletePremiumCart(ctx, 42, 48, "cart-12", twelveLines, deliver); err != nil || !applied {
		t.Fatalf("12-item cart commit failed: applied=%v err=%v", applied, err)
	}
	for _, l := range twelveLines {
		wantMileage -= l.Mileage
	}
	_, gotMileage, err := store.AccountBalances(ctx, 42)
	if err != nil || gotMileage != uint64(wantMileage) {
		t.Fatalf("final mileage=%d, want %d (err=%v)", gotMileage, wantMileage, err)
	}
	roleFinal, err := store.LiveCharacter(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	bagFinal, err := inventory.ReadBag(roleFinal.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bagFinal.Avatars) != 4 {
		t.Fatalf("expected 4 delivered avatars (3 single + 1 cart), got %d", len(bagFinal.Avatars))
	}

	// n = 34 (> 33) must be rejected by both premiumOrderWithMode and CompletePremiumCart.
	var thirtyFourItems []struct {
		pid     uint32
		optIdx  byte
		period  byte
		optTail [8]byte
	}
	var thirtyFourLines []storage.CartLine
	for i := 0; i < 34; i++ {
		thirtyFourItems = append(thirtyFourItems, struct {
			pid     uint32
			optIdx  byte
			period  byte
			optTail [8]byte
		}{pid: 3600031, optIdx: 255, period: 0})
		thirtyFourLines = append(thirtyFourLines, mileageShopListings[3600031])
	}
	if _, _, err := premiumOrderWithMode(buildMileageOrder(thirtyFourItems)); err == nil {
		t.Fatal("expected 34-item cart order to be rejected")
	}
	if _, _, err := store.CompletePremiumCart(ctx, 42, 48, "cart-34", thirtyFourLines, deliver); err == nil {
		t.Fatal("expected 34-item CompletePremiumCart to be rejected")
	}

	// 4. Negative validations must still fail.
	badNonAvatarOpt := buildMileageOrder([]struct {
		pid     uint32
		optIdx  byte
		period  byte
		optTail [8]byte
	}{{pid: 3600027, optIdx: 1, period: 0}})
	if _, _, err := premiumOrderWithMode(badNonAvatarOpt); err == nil {
		t.Fatal("expected non-avatar with b[0]=1 to be rejected")
	}
	badNonAvatarTail := buildMileageOrder([]struct {
		pid     uint32
		optIdx  byte
		period  byte
		optTail [8]byte
	}{{pid: 3600027, optIdx: 255, period: 0, optTail: [8]byte{1}}})
	if _, _, err := premiumOrderWithMode(badNonAvatarTail); err == nil {
		t.Fatal("expected non-avatar with non-zero b[6] to be rejected")
	}
	badPadding := buildMileageOrder([]struct {
		pid     uint32
		optIdx  byte
		period  byte
		optTail [8]byte
	}{{pid: 3600027, optIdx: 255, period: 0}})
	badPadding[len(badPadding)-1] = 1
	if _, _, err := premiumOrderWithMode(badPadding); err == nil {
		t.Fatal("expected non-zero trailing padding to be rejected")
	}
	badMode := buildMileageOrder([]struct {
		pid     uint32
		optIdx  byte
		period  byte
		optTail [8]byte
	}{{pid: 3600027, optIdx: 255, period: 0}})
	badMode[0] = 0
	if _, _, err := premiumOrderWithMode(badMode); err == nil {
		t.Fatal("expected mileage item with mode=0 to be rejected")
	}
}
