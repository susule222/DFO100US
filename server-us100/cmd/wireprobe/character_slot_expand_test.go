package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"testing"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func TestCharacterSlotExpandProtocolAndServicePersistence(t *testing.T) {
	if got := protocol.CharacterSlotExpandNoti(24); !bytes.Equal(got, []byte{8, 0, 24}) {
		t.Fatalf("CharacterSlotExpandNoti(24) = %x, want 080018", got)
	}
	if protocol.DefaultUS100BaseCharacterSlots != 23 || protocol.MaxUS100PurchasableCharacterSlots != 77 || protocol.MaxUS100TotalCharacterSlots != 100 {
		t.Fatalf("unexpected US100 character slot bounds")
	}

	charsCat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "slots.db")
	store, err := storage.Open(context.Background(), storage.Config{DBPath: dbPath, SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	var acct int64
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("accounts", "1", map[string]any{"id": 1, "username": "slotprobe"})
	}); err != nil {
		t.Fatal(err)
	}
	acct = 1
	svc, err := character.New(store, charsCat, character.Rules{MaxCharacters: storage.DefaultBaseCharacterSlots, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	svc.V224 = true

	// Fresh account defaults to base 23 slots in CharacterListV224.
	listPayload, err := svc.List(context.Background(), acct)
	if err != nil {
		t.Fatal(err)
	}
	if cap0 := binary.LittleEndian.Uint16(listPayload[3:5]); cap0 != 23 {
		t.Fatalf("initial CharacterListV224 capacity = %d, want 23", cap0)
	}

	// Create 23 characters cleanly; 24th must be refused until slot expanded.
	makeReq := func(name string) []byte {
		p := []byte{0} // Swordman
		p = binary.LittleEndian.AppendUint32(p, uint32(len(name)))
		p = append(p, []byte(name)...)
		opts := make([]byte, 10)
		opts[6] = 255
		return append(p, opts...)
	}
	for i := 0; i < 23; i++ {
		if _, err := svc.Create(context.Background(), acct, makeReq(fmt.Sprintf("SlotR%02d", i))); err != nil {
			t.Fatalf("create char %d failed: %v", i, err)
		}
	}
	if _, err := svc.Create(context.Background(), acct, makeReq("SlotR23")); err == nil {
		t.Fatalf("expected 24th character creation to fail before slot expansion")
	}

	// Expand +1 (23 -> 24), verify CharacterListV224 header + 24th creation + persistence across reopen.
	total, expanded, err := store.ExpandAccountCharacterSlots(context.Background(), acct, storage.DefaultBaseCharacterSlots, 1)
	if err != nil || total != 24 || expanded != 1 {
		t.Fatalf("ExpandAccountCharacterSlots = (%d, %d, %v), want (24, 1, nil)", total, expanded, err)
	}
	store.Close()

	reopened, err := storage.Open(context.Background(), storage.Config{DBPath: dbPath, SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	svc2, err := character.New(reopened, charsCat, character.Rules{MaxCharacters: storage.DefaultBaseCharacterSlots, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	svc2.V224 = true
	list2, err := svc2.List(context.Background(), acct)
	if err != nil {
		t.Fatal(err)
	}
	if cap2 := binary.LittleEndian.Uint16(list2[3:5]); cap2 != 24 {
		t.Fatalf("reopened CharacterListV224 capacity = %d, want 24", cap2)
	}
	if _, err := svc2.Create(context.Background(), acct, makeReq("SlotR23")); err != nil {
		t.Fatalf("create 24th character after expansion failed: %v", err)
	}

	// Expand up to cap (100 = 23 + 77), refuse further expansion at 100.
	totalMax, expMax, err := reopened.ExpandAccountCharacterSlots(context.Background(), acct, storage.DefaultBaseCharacterSlots, 76)
	if err != nil || totalMax != 100 || expMax != 77 {
		t.Fatalf("expand to max = (%d, %d, %v), want (100, 77, nil)", totalMax, expMax, err)
	}
	if _, _, err := reopened.ExpandAccountCharacterSlots(context.Background(), acct, storage.DefaultBaseCharacterSlots, 1); err == nil {
		t.Fatalf("expected error expanding past 100 character slots")
	}
}

func TestCeraShopCharacterSlotExtensionKitPurchaseAndCap(t *testing.T) {
	store, lootSvc, role := setupBoosterTestStore(t, nil)
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("account_currency", "42", map[string]any{"account_id": 42, "cera": 1000})
	}); err != nil {
		t.Fatal(err)
	}
	line := []storage.CartLine{{Product: 3000152, Template: 2660239, Cera: 290, Gold: 0}}
	deliver := premiumDelivery(lootSvc.Catalog, lootSvc.BagRules)

	rec, applied, err := store.CompletePremiumCart(context.Background(), 42, role.ID, "order-slot-1", line, deliver)
	if err != nil || !applied {
		t.Fatalf("CompletePremiumCart(3000152) failed: applied=%v err=%v", applied, err)
	}
	_ = rec
	bal, _, err := store.AccountBalances(context.Background(), 42)
	if err != nil || bal != 710 {
		t.Fatalf("CERA after purchase = %d err=%v, want 710", bal, err)
	}
	totalSlots, err := store.AccountCharacterCapacity(42, storage.DefaultBaseCharacterSlots)
	if err != nil || totalSlots != 24 {
		t.Fatalf("account slots after purchase = %d err=%v, want 24", totalSlots, err)
	}
	updatedRole, err := store.LiveCharacter(42, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(updatedRole.State)
	if err != nil || len(bag.Items) != 0 {
		t.Fatalf("expected 2660239 NOT placed in bag, got items=%+v err=%v", bag.Items, err)
	}

	// Duplicate order key must be idempotent without double-expanding or double-charging.
	_, applied2, err := store.CompletePremiumCart(context.Background(), 42, role.ID, "order-slot-1", line, deliver)
	if err != nil || applied2 {
		t.Fatalf("duplicate order behavior unexpected: applied2=%v err=%v", applied2, err)
	}
	totalAfterReplay, _ := store.AccountCharacterCapacity(42, storage.DefaultBaseCharacterSlots)
	if totalAfterReplay != 24 {
		t.Fatalf("replay expanded slots to %d, want 24", totalAfterReplay)
	}

	// Fill remaining 76 slots to hit 100 cap, then verify purchase is refused WITHOUT deducting CERA.
	if _, _, err := store.ExpandAccountCharacterSlots(context.Background(), 42, storage.DefaultBaseCharacterSlots, 76); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CompletePremiumCart(context.Background(), 42, role.ID, "order-slot-over", line, deliver); err == nil {
		t.Fatalf("expected purchase past 100 slots to fail")
	}
	balAfterRefuse, _, _ := store.AccountBalances(context.Background(), 42)
	if balAfterRefuse != 710 {
		t.Fatalf("CERA deducted on refused slot purchase: got %d, want 710", balAfterRefuse)
	}
}

func TestBooster10335742AndEntryAutoRedeemCharacterSlots(t *testing.T) {
	items := []inventory.BagItem{
		{Slot: 65, Template: 10335742, Amount: 1}, // Himan Stella box granting 2660239
		{Slot: 79, Template: 2660239, Amount: 1},  // Pre-existing stuck kit in bag
	}
	store, lootSvc, role := setupBoosterTestStore(t, items)

	// 1. Opening box 10335742 consumes box, grants +1 slot (23 -> 24), emits NOTI 66 subType 8, keeps 2660239 out of bag.
	req := make([]byte, 8)
	binary.LittleEndian.PutUint16(req[0:2], 65)
	binary.LittleEndian.PutUint16(req[2:4], 1)
	saved, plan, box, award, qty, applied, err := openBoosterBox(context.Background(), store, nil, lootSvc, 42, role, []byte("open-10335742"), req, nil)
	if err != nil || !applied || box != 10335742 || award != 2660239 || qty != 1 {
		t.Fatalf("openBoosterBox 10335742 unexpected: box=%d award=%d qty=%d applied=%v err=%v", box, award, qty, applied, err)
	}
	total1, err := store.AccountCharacterCapacity(42, storage.DefaultBaseCharacterSlots)
	if err != nil || total1 != 24 {
		t.Fatalf("slots after 10335742 = %d err=%v, want 24", total1, err)
	}
	foundNoti := false
	for _, pkt := range plan {
		if pkt.Kind == 0 && pkt.ID == 66 && bytes.Equal(pkt.Payload, protocol.CharacterSlotExpandNoti(24)) {
			foundNoti = true
		}
	}
	if !foundNoti {
		t.Fatalf("missing NOTI 66 subType 8 (total=24) in openBoosterBox plan: %+v", plan)
	}
	bag1, err := inventory.ReadBag(saved.State)
	if err != nil || len(bag1.Items) != 1 || bag1.Items[0].Slot != 79 || bag1.Items[0].Template != 2660239 {
		t.Fatalf("expected only pre-existing slot 79 kit left in bag, got %+v err=%v", bag1.Items, err)
	}

	// 2. redeemStuckCharacterSlotKits consumes stuck slot 79 kit on entry (24 -> 25) and is idempotent.
	charCat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	charSvc, err := character.New(store, charCat, character.Rules{MaxCharacters: storage.DefaultBaseCharacterSlots, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	redeemedRole, newTotal, didRedeem, err := redeemStuckCharacterSlotKits(context.Background(), charSvc, 42, saved)
	if err != nil || !didRedeem || newTotal != 25 {
		t.Fatalf("redeemStuckCharacterSlotKits = (total=%d, redeemed=%v, err=%v), want (25, true, nil)", newTotal, didRedeem, err)
	}
	bag2, err := inventory.ReadBag(redeemedRole.State)
	if err != nil || len(bag2.Items) != 0 {
		t.Fatalf("expected stuck 2660239 removed from bag, got %+v err=%v", bag2.Items, err)
	}
	_, _, didRedeem2, err := redeemStuckCharacterSlotKits(context.Background(), charSvc, 42, redeemedRole)
	if err != nil || didRedeem2 {
		t.Fatalf("expected second redeemStuckCharacterSlotKits call to no-op, got redeemed=%v err=%v", didRedeem2, err)
	}
}

func TestCeraEventOpenRefusesCharacterSlotAtCapWithoutConsumingBox(t *testing.T) {
	const testBoxTpl uint32 = 999000101
	ceraEvent.Boxes[testBoxTpl] = catalog.BoosterBox{
		Mode:   "bst",
		Groups: [][]catalog.BoosterAward{{{Template: 2660239, Quantity: 1, Weight: 100000}}},
	}
	t.Cleanup(func() { delete(ceraEvent.Boxes, testBoxTpl) })

	ctx := context.Background()
	store, svc, role := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 65, Template: testBoxTpl, Amount: 1},
	})
	if total, _, err := store.ExpandAccountCharacterSlots(ctx, role.AccountID, storage.DefaultBaseCharacterSlots, storage.MaxPurchasableCharacterSlots); err != nil || total != storage.MaxTotalCharacterSlots {
		t.Fatalf("ExpandAccountCharacterSlots to cap failed: total=%d err=%v", total, err)
	}

	_, _, _, applied, handled, err := tryCeraEventOpen(ctx, store, nil, svc, role.AccountID, role, 160, []byte("ev-slot-cap"), activityOpenRequest(65, 160, 0, 0), func(uint32) uint32 { return 0 })
	if !handled || err == nil || applied {
		t.Fatalf("expected refused event open at 100-slot cap, got handled=%v applied=%v err=%v", handled, applied, err)
	}

	reloaded, err := store.LiveCharacter(role.AccountID, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(reloaded.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Items) != 1 || bag.Items[0].Slot != 65 || bag.Items[0].Template != testBoxTpl || bag.Items[0].Amount != 1 {
		t.Fatalf("event box consumed despite char-slot cap refusal: %+v", bag.Items)
	}
}
