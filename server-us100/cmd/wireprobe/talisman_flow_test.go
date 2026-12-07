package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestOpenTalismanSelectionBox10333090RoutesToSpace2B(t *testing.T) {
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{{Slot: 65, Template: 10333090, Amount: 1}})
	plain := cmd160Choice(65, 1, 0, 100401044)
	saved, plan, box, award, qty, applied, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-10333090-tal"), plain, nil,
	)
	if err != nil {
		t.Fatalf("openBoosterBox 10333090 failed: %v", err)
	}
	if !applied || box != 10333090 || award != 100401044 || qty != 1 {
		t.Fatalf("unexpected result applied=%v box=%d award=%d qty=%d", applied, box, award, qty)
	}
	bag, err := inventory.ReadBag(saved.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Equipment) != 0 {
		t.Fatalf("talisman 100401044 must NOT land in ordinary Equipment tab, got %+v", bag.Equipment)
	}
	if len(bag.Talismans) != 1 || bag.Talismans[0].Template != 100401044 || bag.Talismans[0].Slot != 0 {
		t.Fatalf("expected talisman 100401044 in Space 0x2b slot 0, got %+v", bag.Talismans)
	}
	hasTalRestore := false
	for _, pkt := range plan {
		if pkt.Name == "booster_talisman_restored" && pkt.Kind == 0 && pkt.ID == 13 && len(pkt.Payload) > 0 && pkt.Payload[0] == protocol.TalismanSpace {
			hasTalRestore = true
		}
	}
	if !hasTalRestore {
		t.Fatalf("expected NOTI 13 space 0x2b restore packet in plan, got %+v", plan)
	}
}

func TestOpenRuneBox10312672RoutesToSpace2BRuneTab(t *testing.T) {
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{{Slot: 66, Template: 10312672, Amount: 1}})
	plain := cmd160Plain(66, 1, 0)
	saved, plan, _, _, _, applied, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-10312672-rune"), plain, func(uint32) uint32 { return 0 },
	)
	if err != nil || !applied {
		t.Fatalf("openBoosterBox 10312672 failed: err=%v applied=%v", err, applied)
	}
	bag, err := inventory.ReadBag(saved.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Items) != 0 {
		t.Fatalf("rune must NOT land in ordinary Items bag, got %+v", bag.Items)
	}
	if len(bag.Runes) != 3 || bag.Runes[0].Slot != inventory.RuneSlotStart || bag.Runes[2].Slot != inventory.RuneSlotStart+2 {
		t.Fatalf("expected 3 runes in Space 0x2b slots %d..%d, got %+v", inventory.RuneSlotStart, inventory.RuneSlotStart+2, bag.Runes)
	}
	hasTalRestore := false
	for _, pkt := range plan {
		if pkt.Name == "booster_talisman_restored" && pkt.Kind == 0 && pkt.ID == 13 && len(pkt.Payload) > 0 && pkt.Payload[0] == protocol.TalismanSpace {
			hasTalRestore = true
		}
	}
	if !hasTalRestore {
		t.Fatalf("expected NOTI 13 space 0x2b restore packet for rune box")
	}
}

func TestTalismanEquipUnequipRuneMoveAndSort(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "talisman.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "talisman-test")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join("..", "..", "configs", "us100")
	items, err := catalog.LoadLoot(filepath.Join(cfg, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	rules, err := inventory.LoadBagRules(filepath.Join(cfg, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog(filepath.Join(cfg, "equipment.generated.json"), items.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	wearRules, err := inventory.LoadWearRules(filepath.Join(cfg, "rules.wear.json"), items.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters(filepath.Join(cfg, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}

	// Start with legacy state where 100401044 was in Equipment slot 10 + 1 rune in slot 80.
	initialState := json.RawMessage(`{
		"level": 100,
		"advancement": 1,
		"inventory": {
			"version": "ordinary-bag-v1",
			"equipment": [{"slot": 10, "template": 100401044, "durability": 35}],
			"runes": [{"slot": 80, "Template": 10600191, "Amount": 1}]
		}
	}`)
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "TalTester",
		Profession:    0,
		ConfigVersion: items.Source.Checksum,
		State:         initialState,
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	wearSvc := &inventory.WearService{
		Store:       store,
		Catalog:     gear,
		Professions: chars,
		BagRules:    rules,
		Rules:       wearRules,
	}
	w := &worldSession{role: role, channelCtx: [2]byte{1, 10}}
	var eqSess equipmentSession

	// 1. Equip migrated talisman from space 0x2b slot 0 -> space 3 slot 33.
	p1 := encodeCMD19(protocol.TalismanSpace, 0, 100401044, 3, 33, 0)
	plan1, err := eqSess.handle(wearSvc, w, p1, append([]byte("equip-tal"), p1...))
	if err != nil {
		t.Fatalf("equip talisman failed: %v", err)
	}
	bag1, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag1.Talismans) != 0 || len(bag1.Worn) != 1 || bag1.Worn[0].Slot != 33 || bag1.Worn[0].Template != 100401044 {
		t.Fatalf("expected talisman equipped in slot 33, got talismans=%+v worn=%+v", bag1.Talismans, bag1.Worn)
	}
	if fame := gear.BagAdventurerFame(bag1); fame != 185 {
		t.Fatalf("expected worn talisman adventurer fame 185, got %d", fame)
	}
	var sawSpace3, sawSpace2B bool
	for _, pkt := range plan1 {
		if pkt.Kind == 0 && pkt.ID == 14 && len(pkt.Payload) > 0 {
			if pkt.Payload[0] == 3 {
				sawSpace3 = true
			}
			if pkt.Payload[0] == protocol.TalismanSpace {
				sawSpace2B = true
			}
		}
	}
	if !sawSpace3 || !sawSpace2B {
		t.Fatalf("expected NOTI 14 updates for both space 3 and space 0x2b, got space3=%v space2b=%v", sawSpace3, sawSpace2B)
	}

	// 2. Equip rune from space 0x2b slot 80 -> equipped rune slot 320.
	pRune := encodeCMD19(protocol.TalismanSpace, 80, 10600191, protocol.TalismanSpace, 320, 0)
	planRune, err := eqSess.handle(wearSvc, w, pRune, append([]byte("equip-rune"), pRune...))
	if err != nil {
		t.Fatalf("equip rune failed: %v", err)
	}
	bagRune, _ := inventory.ReadBag(w.role.State)
	if len(bagRune.Runes) != 1 || bagRune.Runes[0].Slot != 320 {
		t.Fatalf("expected rune moved to equipped slot 320, got %+v", bagRune.Runes)
	}
	// Verify equipping a rune in Space 0x2b slot 320 emits NOTI 2264 with updated fame (185 talisman + 15 rune = 200).
	var gotRuneFame uint32
	var sawRuneFame bool
	for _, pkt := range planRune {
		if pkt.Kind == 0 && pkt.ID == protocol.AdventurerFameNotiID && len(pkt.Payload) == 8 {
			gotRuneFame = binary.LittleEndian.Uint32(pkt.Payload[4:8])
			sawRuneFame = true
		}
	}
	if !sawRuneFame || gotRuneFame != 200 {
		t.Fatalf("expected NOTI 2264 fame=200 after equipping rune, got saw=%v fame=%d", sawRuneFame, gotRuneFame)
	}

	// 3. Drag-unequip talisman 3:33 -> 0x2b:2 and verify ACK 19 normalizes src=0x2b dst=3.
	p2 := encodeCMD19(3, 33, 100401044, protocol.TalismanSpace, 2, 0)
	plan2, err := eqSess.handle(wearSvc, w, p2, append([]byte("unequip-tal"), p2...))
	if err != nil {
		t.Fatalf("unequip talisman failed: %v", err)
	}
	if len(plan2) == 0 || plan2[0].Kind != 1 || plan2[0].ID != 19 {
		t.Fatalf("expected ACK 19 first in plan, got %+v", plan2)
	}
	ack := plan2[0].Payload
	// ItemMoveSuccess layout: [0]=status(1), [1]=srcList, [2..3]=srcSlot, [4..7]=count, [8]=dstList, [9..10]=dstSlot, [11]=0
	if len(ack) != 12 || ack[1] != protocol.TalismanSpace || binary.LittleEndian.Uint16(ack[2:4]) != 2 || ack[8] != 3 || binary.LittleEndian.Uint16(ack[9:11]) != 33 {
		t.Fatalf("expected normalized ACK 19 (0x2b:2 -> 3:33), got len=%d src=%d:%d dst=%d:%d",
			len(ack), ack[1], binary.LittleEndian.Uint16(ack[2:4]), ack[8], binary.LittleEndian.Uint16(ack[9:11]))
	}

	// 4. Sort space 0x2b: move talisman from slot 2 -> slot 0 via CMD 20.
	sortPlain := make([]byte, 0, 8)
	sortPlain = append(sortPlain, protocol.TalismanSpace, 0)
	sortPlain = binary.LittleEndian.AppendUint16(sortPlain, 1)
	sortPlain = binary.LittleEndian.AppendUint16(sortPlain, 2)
	sortPlain = binary.LittleEndian.AppendUint16(sortPlain, 0)
	sortedRole, sortPlan, sortSpace, err := sortInventory(ctx, store, account, w.role, []byte("sort-2b"), sortPlain)
	if err != nil {
		t.Fatalf("sortInventory space 0x2b failed: %v", err)
	}
	if sortSpace != protocol.TalismanSpace {
		t.Fatalf("expected sortSpace 0x2b, got 0x%x", sortSpace)
	}
	bagSorted, _ := inventory.ReadBag(sortedRole.State)
	if len(bagSorted.Talismans) != 1 || bagSorted.Talismans[0].Slot != 0 {
		t.Fatalf("expected talisman sorted to slot 0, got %+v", bagSorted.Talismans)
	}
	if len(sortPlan) == 0 || sortPlan[0].ID != 13 || sortPlan[0].Payload[0] != protocol.TalismanSpace {
		t.Fatalf("expected NOTI 13 space 0x2b restore after sort, got %+v", sortPlan)
	}
}

func TestOpenRuneRandomBox10321127ViaCmd27(t *testing.T) {
	// Put 10321127 x2 at slot 82 (live captured CMD 27 slot 0x52) + 10317420 x1 (Capella talisman box) at slot 83.
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 82, Template: 10321127, Amount: 2},
		{Slot: 83, Template: 10317420, Amount: 1},
	})
	if svc.Boosters == nil || svc.Boosters.RuneSystem == nil {
		t.Fatalf("expected RuneSystem loaded from boosters catalog")
	}
	spec, ok := svc.Boosters.RuneRandomBoxes[10321127]
	if !ok || spec.Category != 0 || spec.RuleIndex != 8 {
		t.Fatalf("unexpected 10321127 spec: %+v ok=%v", spec, ok)
	}

	cmd27 := func(slot uint16) []byte {
		p := make([]byte, 8)
		binary.LittleEndian.PutUint16(p[0:2], slot)
		return p
	}
	zeroRand := func(uint32) uint32 { return 0 }

	// 1. Open 1st 10321127 from slot 82 -> grants 1 Rune into Space 0x2b slot 80, emits 180B ACK 27 + Space 0 & 0x2b NOTI 13.
	role1, plan1, box1, award1, dest1, applied1, err := openRuneRandomBox(
		context.Background(), s, svc, 42, role, []byte("cmd27-10321127-1"), cmd27(82), zeroRand,
	)
	if err != nil || !applied1 || box1 != 10321127 {
		t.Fatalf("openRuneRandomBox 1st failed: err=%v applied=%v box=%d", err, applied1, box1)
	}
	if !inventory.IsRuneTemplate(award1) || dest1 != inventory.RuneSlotStart {
		t.Fatalf("expected rune template in slot %d, got tpl=%d slot=%d", inventory.RuneSlotStart, award1, dest1)
	}
	if len(plan1) != 3 || plan1[0].Kind != 1 || plan1[0].ID != 27 || len(plan1[0].Payload) != 3+protocol.CurrentItemRecordSize {
		t.Fatalf("unexpected plan1[0]: %+v", plan1)
	}
	ack1 := plan1[0].Payload
	if ack1[0] != 1 || binary.LittleEndian.Uint16(ack1[1:3]) != 82 ||
		binary.LittleEndian.Uint16(ack1[3:5]) != inventory.RuneSlotStart ||
		binary.LittleEndian.Uint32(ack1[5:9]) != award1 ||
		binary.LittleEndian.Uint32(ack1[9:13]) != 1 {
		t.Fatalf("unexpected ACK 27 payload header: %x", ack1[:16])
	}
	if plan1[1].ID != 13 || plan1[1].Payload[0] != 0 || plan1[2].ID != 13 || plan1[2].Payload[0] != protocol.TalismanSpace {
		t.Fatalf("expected Space 0 and Space 0x2b NOTI 13 restores, got %+v", plan1[1:])
	}
	bag1, err := inventory.ReadBag(role1.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag1.Items) != 2 || bag1.Items[0].Template != 10321127 || bag1.Items[0].Amount != 1 {
		t.Fatalf("expected 10321127 decremented to 1 in slot 82, got %+v", bag1.Items)
	}

	// 2. Open 2nd 10321127 from slot 82 -> removes slot 82 and grants 2nd Rune into slot 81.
	role2, _, _, award2, dest2, applied2, err := openRuneRandomBox(
		context.Background(), s, svc, 42, role1, []byte("cmd27-10321127-2"), cmd27(82), zeroRand,
	)
	if err != nil || !applied2 || !inventory.IsRuneTemplate(award2) || dest2 != inventory.RuneSlotStart+1 {
		t.Fatalf("openRuneRandomBox 2nd failed: err=%v applied=%v tpl=%d slot=%d", err, applied2, award2, dest2)
	}
	bag2, _ := inventory.ReadBag(role2.State)
	if len(bag2.Items) != 1 || bag2.Items[0].Slot != 83 {
		t.Fatalf("expected slot 82 removed and slot 83 preserved, got %+v", bag2.Items)
	}

	// 3. Open Capella Talisman box 10317420 (category=2) from slot 83 -> lands in Space 0x2b slot 0.
	role3, plan3, box3, award3, dest3, applied3, err := openRuneRandomBox(
		context.Background(), s, svc, 42, role2, []byte("cmd27-10317420"), cmd27(83), zeroRand,
	)
	if err != nil || !applied3 || box3 != 10317420 {
		t.Fatalf("openRuneRandomBox 10317420 failed: err=%v applied=%v box=%d", err, applied3, box3)
	}
	if !inventory.IsTalismanTemplate(award3) || dest3 != 0 {
		t.Fatalf("expected talisman template in slot 0, got tpl=%d slot=%d", award3, dest3)
	}
	if len(plan3[0].Payload) != 3+protocol.CurrentItemRecordSize {
		t.Fatalf("unexpected talisman ACK 27 len=%d", len(plan3[0].Payload))
	}
	bag3, _ := inventory.ReadBag(role3.State)
	if len(bag3.Items) != 0 || len(bag3.Talismans) != 1 || bag3.Talismans[0].Template != award3 ||
		bag3.Talismans[0].RuneSockets != inventory.DefaultTalismanRuneSockets || len(bag3.Runes) != 2 {
		t.Fatalf("unexpected final bag state: items=%+v talismans=%+v runes=%+v", bag3.Items, bag3.Talismans, bag3.Runes)
	}
}
