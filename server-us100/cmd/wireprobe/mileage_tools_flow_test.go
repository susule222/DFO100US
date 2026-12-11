package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func newMileageToolTestSession(t *testing.T, bag inventory.Bag) (*worldSession, *storage.Store) {
	t.Helper()
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "mileage_tools.db"), SkipSeed: true})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	bag.Version = "ordinary-bag-v1"
	err = store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 42, "wire_id": 10, "name": "MileageHero", "profession": 2,
			"config_version": checksum,
			"state": map[string]any{
				"level":      100,
				"attributes": map[string]any{"[hp max]": 1000, "[mp max]": 1000},
				"inventory":  bag,
			},
		})
	})
	if err != nil {
		t.Fatalf("seed character: %v", err)
	}
	roles, err := store.Characters(ctx, 42)
	if err != nil || len(roles) != 1 {
		t.Fatalf("store.Characters: roles=%d err=%v", len(roles), err)
	}
	role := roles[0]
	role.WireID = 10

	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatalf("LoadBagRules: %v", err)
	}
	lootSvc := &loot.Service{
		Store: store,
		Catalog: catalog.LootCatalog{
			Source: pvf.ArchiveSnapshot{Checksum: checksum},
			Items: map[uint32]catalog.LootItem{
				50020670: {ID: 50020670, Kind: "stackable", StackableType: "[waste]", StackLimit: 1000},
			},
		},
		Rules:    loot.Rules{Model: "us100-loot-v1"},
		BagRules: rules,
	}
	ws := &worldSession{
		account:    42,
		characters: &character.Service{Store: store},
		loot:       lootSvc,
		role:       role,
	}
	return ws, store
}

func TestMileageShopAllCatalogPurchasesAndDeliverySpaces(t *testing.T) {
	const sum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	apply := premiumDelivery(catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: sum}}, rules)

	expectedItemProducts := []uint32{
		3600038, 3600033, 3600034, 3600035, 3600036, 3600037,
		3600023, 3600026, 3600027, 3600028, 3600029, 3600030,
		3600031, 3600032, 3000700, 3000699,
	}
	for _, pid := range expectedItemProducts {
		l, ok := mileageShopListings[pid]
		if !ok || l.Mileage <= 0 {
			t.Fatalf("missing mileage item listing %d", pid)
		}
		b := make([]byte, 24)
		b[0] = 1
		b[2] = 1
		b[4] = 255
		b[5] = 255
		binary.LittleEndian.PutUint32(b[6:], pid)
		mode, lines, err := premiumOrderWithMode(b)
		if err != nil || mode != 1 || len(lines) != 1 || lines[0] != l {
			t.Fatalf("premiumOrderWithMode(%d): mode=%d lines=%v err=%v", pid, mode, lines, err)
		}
		st, err := inventory.SaveBag(json.RawMessage("{}"), inventory.Bag{Version: "ordinary-bag-v1"})
		if err != nil {
			t.Fatal(err)
		}
		nextState, _, err := apply(storage.Character{State: st, ConfigVersion: sum}, lines)
		if err != nil {
			t.Fatalf("delivery(%d): %v", pid, err)
		}
		bag, err := inventory.ReadBag(nextState)
		if err != nil {
			t.Fatal(err)
		}
		if l.Template == 25 {
			if len(bag.CreatureItems) != 1 || bag.CreatureItems[0].Template != 25 {
				t.Fatalf("product %d (Rename Card 25) should deliver to Space 7 CreatureItems, got %+v", pid, bag.CreatureItems)
			}
		} else {
			wantTpl := l.Template
			wantQty := l.Quantity
			if wantQty == 0 {
				wantQty = 1
			}
			if inner, mult, unwrapped := inventory.UnwrapMileageShopWrapper(wantTpl); unwrapped {
				wantTpl = inner
				wantQty *= mult
			}
			if len(bag.Items) != 1 || bag.Items[0].Template != wantTpl || bag.Items[0].Amount != wantQty {
				t.Fatalf("product %d should deliver unwrapped (%d x%d) to Space 0 Items, got %+v", pid, wantTpl, wantQty, bag.Items)
			}
		}
	}

	// Sample [avatar] listing (3610000) delivers to Space 1.
	b := make([]byte, 24)
	b[0] = 1
	b[2] = 1
	b[4] = 255
	b[5] = 0
	binary.LittleEndian.PutUint32(b[6:], 3610000)
	b[10] = 3
	mode, lines, err := premiumOrderWithMode(b)
	if err != nil || mode != 1 || len(lines) != 1 || lines[0].Kind != "avatar" {
		t.Fatalf("avatar order failed: mode=%d lines=%v err=%v", mode, lines, err)
	}
	st, _ := inventory.SaveBag(json.RawMessage("{}"), inventory.Bag{Version: "ordinary-bag-v1"})
	nextState, _, err := apply(storage.Character{State: st, ConfigVersion: sum}, lines)
	if err != nil {
		t.Fatalf("avatar delivery: %v", err)
	}
	bag, _ := inventory.ReadBag(nextState)
	if len(bag.Avatars) != 1 || bag.Avatars[0].Template != lines[0].Template {
		t.Fatalf("expected Space 1 avatar delivery, got %+v", bag.Avatars)
	}
}

func TestMileageShopBoostersPresentAndPurifyWorks(t *testing.T) {
	boosters, err := catalog.LoadBoosters("../../configs/us100/boosters.generated.json.gz")
	if err != nil {
		t.Fatalf("LoadBoosters: %v", err)
	}
	boxTemplates := []uint32{
		590704678, 590704679, 590704680,
		590704706, 590704707,
		10326026, 10326027,
		10316413, 10316414,
	}
	for _, tpl := range boxTemplates {
		if _, ok := boosters.Boxes[tpl]; !ok {
			t.Fatalf("mileage box %d missing from boosters.generated.json.gz", tpl)
		}
	}

	// Verify 10307645 ([M] Pure Golden Extinguisher, [equipment purify]) works via CMD 204.
	ws, store := newMileageToolTestSession(t, inventory.Bag{
		Items:     []inventory.BagItem{{Slot: 70, Template: 10307645, Amount: 1}},
		Equipment: []inventory.BagEquipment{{Slot: 12, Template: 100150662, Durability: 30}},
	})
	req204 := make([]byte, 12)
	binary.LittleEndian.PutUint16(req204[0:], 12)
	binary.LittleEndian.PutUint32(req204[2:], 100150662)
	binary.LittleEndian.PutUint16(req204[6:], 70)
	binary.LittleEndian.PutUint32(req204[8:], 10307645)
	saved, plan, err := handlePurifyItem(context.Background(), store, nil, nil, ws.account, ws.role, append([]byte{0x01, 0xcc, 0x00, 0x01}, req204...), req204, func(int) int { return 2 })
	if err != nil {
		t.Fatalf("handlePurifyItem(10307645): %v", err)
	}
	if len(plan) < 2 {
		t.Fatalf("expected ACK + NOTI 14, got %d", len(plan))
	}
	bag, _ := inventory.ReadBag(saved.State)
	if len(bag.Items) != 0 || len(bag.Equipment) != 1 || bag.Equipment[0].AmplifyType != 3 || bag.Equipment[0].AmplifyValue == 0 {
		t.Fatalf("unexpected purify result: items=%+v eq=%+v", bag.Items, bag.Equipment)
	}
}

func TestAuraAvatarEmblemMoveHandler(t *testing.T) {
	srcSockets := &protocol.AvatarEmblemSockets{
		{Color: protocol.EmblemColorMulti, Emblem: 2500001},
		{Color: protocol.EmblemColorMulti, Emblem: 2500002},
	}
	ws, _ := newMileageToolTestSession(t, inventory.Bag{
		Items: []inventory.BagItem{{Slot: 70, Template: 590704704, Amount: 1}},
		Avatars: []inventory.BagEquipment{
			{Slot: 2, Template: 501550001, EmblemSockets: srcSockets},
			{Slot: 5, Template: 501550002},
		},
	})
	req := make([]byte, 24)
	binary.LittleEndian.PutUint32(req[0:], 70)
	binary.LittleEndian.PutUint32(req[4:], 590704704)
	binary.LittleEndian.PutUint32(req[8:], 2)
	binary.LittleEndian.PutUint32(req[12:], 501550001)
	binary.LittleEndian.PutUint32(req[16:], 5)
	binary.LittleEndian.PutUint32(req[20:], 501550002)

	plan, code, err := ws.handleAuraAvatarEmblemMove(req, append([]byte{0x01, 0x6f, 0x06, 0x01}, req...))
	if err != nil || code != 0 || len(plan) != 3 {
		t.Fatalf("handleAuraAvatarEmblemMove failed: code=0x%x err=%v plan=%d", code, err, len(plan))
	}
	bag, _ := inventory.ReadBag(ws.role.State)
	if len(bag.Items) != 0 {
		t.Fatalf("expected ticket consumed, got %+v", bag.Items)
	}
	var srcAfter, dstAfter inventory.BagEquipment
	for _, a := range bag.Avatars {
		if a.Slot == 2 {
			srcAfter = a
		}
		if a.Slot == 5 {
			dstAfter = a
		}
	}
	if srcAfter.AvatarEmblems()[0].Emblem != 0 || srcAfter.AvatarEmblems()[1].Emblem != 0 {
		t.Fatalf("expected source emblems cleared, got %+v", srcAfter.EmblemSockets)
	}
	if srcAfter.AvatarEmblems()[0].Color != protocol.EmblemColorMulti {
		t.Fatalf("expected source socket color preserved, got %+v", srcAfter.EmblemSockets)
	}
	if dstAfter.AvatarEmblems()[0].Emblem != 2500001 || dstAfter.AvatarEmblems()[1].Emblem != 2500002 {
		t.Fatalf("expected emblems moved to dst avatar, got %+v", dstAfter.EmblemSockets)
	}
	if !bytes.Equal(plan[1].Payload, []byte{1}) {
		t.Fatalf("expected ACK 1647 payload 01, got %x", plan[1].Payload)
	}
}

func TestEquipmentTextureChangePortableAndNPC(t *testing.T) {
	// Portable ticket mode (10334101) on worn slot 12 (Space 3), preserving upgrade & amplify & enchant.
	ws, _ := newMileageToolTestSession(t, inventory.Bag{
		Items: []inventory.BagItem{{Slot: 71, Template: 10334101, Amount: 1}},
		Worn: []inventory.BagEquipment{
			{Slot: 12, Template: 100150662, Durability: 30, Upgrade: 11, AmplifyType: 1, AmplifyValue: 88, EnchantCard: 999},
		},
	})
	req := make([]byte, 24)
	binary.LittleEndian.PutUint16(req[0:], 12)
	req[2] = 3 // Space 3 worn
	req[3] = 4 // Plate (100150662 -> 100190396)
	binary.LittleEndian.PutUint32(req[4:], 71)

	plan, code, err := ws.handleEquipmentTextureChange(nil, req, append([]byte{0x01, 0x02, 0x06, 0x01}, req...))
	if err != nil || code != 0 {
		t.Fatalf("portable texture change failed: code=0x%x err=%v", code, err)
	}
	bag, _ := inventory.ReadBag(ws.role.State)
	if len(bag.Items) != 0 {
		t.Fatalf("expected 10334101 consumed, got %+v", bag.Items)
	}
	if bag.Worn[0].Template != 100190396 || bag.Worn[0].Upgrade != 11 || bag.Worn[0].AmplifyType != 1 || bag.Worn[0].EnchantCard != 999 {
		t.Fatalf("unexpected converted worn item: %+v", bag.Worn[0])
	}
	if len(plan) != 4 {
		t.Fatalf("expected NOTI14(space0), NOTI14(space3), statusRecalc, ACK1538; got %d packets", len(plan))
	}

	// NPC mode (ticketSlot = 0xffffffff) on bag equipment (Space 0): 100190396 (Plate) -> 100150662 (Cloth).
	wsNPC, _ := newMileageToolTestSession(t, inventory.Bag{
		Gold: 600000,
		Items: []inventory.BagItem{
			{Slot: 200, Template: 3137, Amount: 100},
			{Slot: 201, Template: 10327281, Amount: 300},
		},
		Equipment: []inventory.BagEquipment{{Slot: 15, Template: 100190396, Durability: 30}},
	})
	npcReq := make([]byte, 24)
	binary.LittleEndian.PutUint16(npcReq[0:], 15)
	npcReq[2] = 0 // Space 0 bag
	npcReq[3] = 0 // Cloth (100150662)
	binary.LittleEndian.PutUint32(npcReq[4:], 0xffffffff)
	binary.LittleEndian.PutUint32(npcReq[16:], 10327281)

	planNPC, codeNPC, errNPC := wsNPC.handleEquipmentTextureChange(nil, npcReq, append([]byte{0x01, 0x02, 0x06, 0x02}, npcReq...))
	if errNPC != nil || codeNPC != 0 || len(planNPC) != 2 {
		t.Fatalf("NPC texture change failed: code=0x%x err=%v plan=%d", codeNPC, errNPC, len(planNPC))
	}
	bagNPC, _ := inventory.ReadBag(wsNPC.role.State)
	if bagNPC.Gold != 100000 || bagNPC.Equipment[0].Template != 100150662 {
		t.Fatalf("unexpected NPC conversion result: gold=%d eq=%+v", bagNPC.Gold, bagNPC.Equipment[0])
	}
	if len(bagNPC.Items) != 2 || bagNPC.Items[0].Amount != 20 || bagNPC.Items[1].Amount != 50 {
		t.Fatalf("unexpected remaining NPC materials: %+v", bagNPC.Items)
	}
}

func TestAvatarOptionChangeHandler(t *testing.T) {
	ws, _ := newMileageToolTestSession(t, inventory.Bag{
		Items: []inventory.BagItem{{Slot: 72, Template: 10307650, Amount: 1}},
		Avatars: []inventory.BagEquipment{
			{Slot: 3, Template: 501550001, Durability: 2},
		},
	})
	req := make([]byte, 16)
	binary.LittleEndian.PutUint16(req[0:], 72)
	binary.LittleEndian.PutUint32(req[2:], 10307650)
	binary.LittleEndian.PutUint16(req[6:], 3)
	binary.LittleEndian.PutUint32(req[8:], 501550001)
	req[12] = 7

	plan, code, err := ws.handleAvatarOptionChange(req, append([]byte{0x01, 0xc3, 0x01, 0x01}, req...))
	if err != nil || code != 0 || len(plan) != 3 {
		t.Fatalf("handleAvatarOptionChange failed: code=0x%x err=%v plan=%d", code, err, len(plan))
	}
	bag, _ := inventory.ReadBag(ws.role.State)
	if len(bag.Items) != 0 || bag.Avatars[0].Durability != 7 {
		t.Fatalf("unexpected avatar option change state: items=%+v av=%+v", bag.Items, bag.Avatars)
	}
	if !bytes.Equal(plan[1].Payload, []byte{1, 3, 0, 7}) {
		t.Fatalf("expected ACK 451 01030007, got %x", plan[1].Payload)
	}

	// Live capture regression: 2660452 (Rare Avatar Option Change Cube) x8 at slot 80 -> avatar 42603 at slot 48 -> option 4.
	wsLive, _ := newMileageToolTestSession(t, inventory.Bag{
		Items: []inventory.BagItem{{Slot: 80, Template: 2660452, Amount: 8}},
		Avatars: []inventory.BagEquipment{
			{Slot: 48, Template: 42603, Durability: 0},
		},
	})
	reqLive := []byte{0x50, 0x00, 0x64, 0x98, 0x28, 0x00, 0x30, 0x00, 0x6b, 0xa6, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00}
	planLive, codeLive, errLive := wsLive.handleAvatarOptionChange(reqLive, append([]byte{0x01, 0xc3, 0x01, 0x02}, reqLive...))
	if errLive != nil || codeLive != 0 || len(planLive) != 3 {
		t.Fatalf("handleAvatarOptionChange(live) failed: code=0x%x err=%v plan=%d", codeLive, errLive, len(planLive))
	}
	bagLive, _ := inventory.ReadBag(wsLive.role.State)
	if len(bagLive.Items) != 1 || bagLive.Items[0].Amount != 7 || bagLive.Avatars[0].Durability != 4 {
		t.Fatalf("unexpected live avatar option change state: items=%+v av=%+v", bagLive.Items, bagLive.Avatars)
	}
	if !bytes.Equal(planLive[1].Payload, []byte{1, 0x30, 0x00, 0x04}) {
		t.Fatalf("expected ACK 451 01300004, got %x", planLive[1].Payload)
	}
}

func TestCreatureRenameCardAndVaultRoundTrip(t *testing.T) {
	ws, _ := newMileageToolTestSession(t, inventory.Bag{
		Worn: []inventory.BagEquipment{
			{Slot: inventory.WornCreatureSlot, Template: 63001, CreatureID: 7},
		},
		CreatureItems: []inventory.BagItem{
			{Slot: inventory.CreatureItemSlotStart, Template: 25, Amount: 2},
		},
	})
	var req []byte
	req = binary.LittleEndian.AppendUint16(req, inventory.CreatureItemSlotStart)
	req = append(req, 7)
	req = binary.LittleEndian.AppendUint32(req, 6)
	req = append(req, []byte("Mochi!")...)

	plan, code, err := ws.handleRenameCreature(req, append([]byte{0x01, 0x64, 0x00, 0x01}, req...))
	if err != nil || code != 0 || len(plan) != 4 {
		t.Fatalf("handleRenameCreature failed: code=0x%x err=%v plan=%d", code, err, len(plan))
	}
	bag, _ := inventory.ReadBag(ws.role.State)
	if bag.Worn[0].CreatureName != "Mochi!" || len(bag.CreatureItems) != 1 || bag.CreatureItems[0].Amount != 1 {
		t.Fatalf("unexpected rename state: worn=%+v items=%+v", bag.Worn, bag.CreatureItems)
	}
	// Verify NOTI 101 + NOTI 105 carry "Mochi!".
	if plan[1].ID != protocol.NotiRenameCreature || !bytes.Contains(plan[1].Payload, []byte("Mochi!")) {
		t.Fatalf("unexpected NOTI 101 payload: %+v", plan[1])
	}
	if plan[2].ID != protocol.NotiCreatureInfo || !bytes.Contains(plan[2].Payload, []byte("Mochi!")) {
		t.Fatalf("unexpected NOTI 105 payload: %+v", plan[2])
	}
	// Verify CreatureInfoEntries and Vault round-trip preserve CreatureName.
	vaulted := inventory.BagEquipment{Slot: 0, Template: 63001, CreatureID: 7, CreatureName: "Mochi!"}
	if entries := (inventory.Bag{Creatures: []inventory.BagEquipment{vaulted}}).CreatureInfoEntries(); len(entries) != 1 || entries[0].Name != "Mochi!" || !entries[0].NameChanged {
		t.Fatalf("unexpected CreatureInfoEntries: %+v", entries)
	}
}

func TestEchoMegaphoneCheckAndSend(t *testing.T) {
	wsEmpty, _ := newMileageToolTestSession(t, inventory.Bag{})
	failPlan, err := wsEmpty.handleServerMessageCheck([]byte{1})
	if err != nil || len(failPlan) != 1 || !bytes.Equal(failPlan[0].Payload, []byte{0, 4, 0, 1}) {
		t.Fatalf("expected failure ACK 219 when no megaphone, got %+v err=%v", failPlan, err)
	}

	ws, _ := newMileageToolTestSession(t, inventory.Bag{
		Items: []inventory.BagItem{{Slot: 73, Template: 10000844, Amount: 1}},
	})
	okPlan, err := ws.handleServerMessageCheck([]byte{1})
	if err != nil || len(okPlan) != 1 || !bytes.Equal(okPlan[0].Payload, []byte{1, 1}) {
		t.Fatalf("expected ACK 219 success, got %+v err=%v", okPlan, err)
	}

	var req218 []byte
	req218 = append(req218, 1)
	req218 = binary.LittleEndian.AppendUint32(req218, 9)
	req218 = append(req218, []byte("Raid Now!")...)
	req218 = binary.LittleEndian.AppendUint32(req218, 0)

	sendPlan, code, err := ws.handleServerMessageSend(req218, append([]byte{0x01, 0xda, 0x00, 0x01}, req218...))
	if err != nil || code != 0 || len(sendPlan) != 3 {
		t.Fatalf("handleServerMessageSend failed: code=0x%x err=%v plan=%d", code, err, len(sendPlan))
	}
	bag, _ := inventory.ReadBag(ws.role.State)
	if len(bag.Items) != 0 {
		t.Fatalf("expected megaphone consumed, got %+v", bag.Items)
	}
	if sendPlan[2].ID != protocol.NotiServerMessageInfo || !bytes.Contains(sendPlan[2].Payload, []byte("Raid Now!")) || !bytes.Contains(sendPlan[2].Payload, []byte("MileageHero")) {
		t.Fatalf("unexpected NOTI 192 payload: %x", sendPlan[2].Payload)
	}
}

func TestGrowthPotion3xExpBuffUseStackable(t *testing.T) {
	ws, _ := newMileageToolTestSession(t, inventory.Bag{
		Items: []inventory.BagItem{{Slot: 65, Template: 50020670, Amount: 1}},
	})
	req44 := make([]byte, 16)
	binary.LittleEndian.PutUint16(req44[0:], 65)
	binary.LittleEndian.PutUint32(req44[7:], 50020670)

	plan, err := ws.useStackable(req44, append([]byte{0x01, 0x2c, 0x00, 0x01}, req44...))
	if err != nil || len(plan) < 2 {
		t.Fatalf("useStackable(50020670) failed: err=%v plan=%d", err, len(plan))
	}
	var st character.State
	if err := json.Unmarshal(ws.role.State, &st); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	nowUnix := time.Now().Unix()
	if st.ExpBuffBonus != 2.0 || st.ExpBuffUntil < nowUnix+1700 || st.ExpBuffUntil > nowUnix+1900 {
		t.Fatalf("unexpected EXP buff persisted on character: bonus=%v until=%d now=%d", st.ExpBuffBonus, st.ExpBuffUntil, nowUnix)
	}
}

func TestEquipmentTextureChangeNPCLegendarySoulAccountMaterial(t *testing.T) {
	ctx := context.Background()
	makeNPCReq := func(mat2 uint32) []byte {
		req := make([]byte, 24)
		binary.LittleEndian.PutUint16(req[0:], 15)
		req[2] = 0 // Space 0 bag
		req[3] = 0 // Cloth (100150662)
		binary.LittleEndian.PutUint32(req[4:], 0xffffffff)
		binary.LittleEndian.PutUint32(req[16:], mat2)
		return req
	}

	t.Run("success deducts account LegendarySoul and syncs slot 373", func(t *testing.T) {
		ws, store := newMileageToolTestSession(t, inventory.Bag{
			Gold: 600000,
			Items: []inventory.BagItem{
				{Slot: 200, Template: 3137, Amount: 100},
			},
			Equipment: []inventory.BagEquipment{{Slot: 15, Template: 100190396, Durability: 30}},
		})
		// Seed 2 Legendary Souls in account_materials (0 in bag.Items).
		if _, _, _, err := store.CommitCharacterEventWithMaterialDeltas(ctx, ws.account, ws.role.ID, ws.role.ConfigVersion, "seed-souls", "test-seed", func(cur storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
			return cur.State, json.RawMessage(`{}`), map[uint32]int64{inventory.LegendarySoulID: 2}, nil
		}); err != nil {
			t.Fatalf("seed LegendarySoulID: %v", err)
		}

		npcReq := makeNPCReq(0)
		plan, code, err := ws.handleEquipmentTextureChange(nil, npcReq, append([]byte{0x01, 0x02, 0x06, 0x10}, npcReq...))
		if err != nil || code != 0 || len(plan) != 2 {
			t.Fatalf("NPC LegendarySoul texture change failed: code=0x%x err=%v plan=%d", code, err, len(plan))
		}
		bag, _ := inventory.ReadBag(ws.role.State)
		if bag.Gold != 100000 || len(bag.Equipment) != 1 || bag.Equipment[0].Template != 100150662 {
			t.Fatalf("unexpected result bag: gold=%d eq=%+v", bag.Gold, bag.Equipment)
		}
		if len(bag.Items) != 1 || bag.Items[0].Template != 3137 || bag.Items[0].Amount != 20 {
			t.Fatalf("unexpected remaining cloth scraps: %+v", bag.Items)
		}
		mats, merr := store.AccountMaterials(ws.account)
		if merr != nil || mats[inventory.LegendarySoulID] != 1 {
			t.Fatalf("AccountMaterials[10099775] = %d (err=%v), want 1", mats[inventory.LegendarySoulID], merr)
		}

		// Verify Space 0 NOTI 14 payload contains fixed slot 373 with template 10099775, amount 1.
		soulSlot, ok := inventory.AccountCubeSoulSlot(inventory.LegendarySoulID)
		if !ok || soulSlot != 373 {
			t.Fatalf("AccountCubeSoulSlot(10099775) = (%d, %v), want (373, true)", soulSlot, ok)
		}
		invPayload := plan[0].Payload
		if len(invPayload) < 3 || invPayload[0] != 0 {
			t.Fatalf("unexpected NOTI 14 header: %x", invPayload[:min(len(invPayload), 8)])
		}
		const us224RowSize = 0xb1
		count := int(binary.LittleEndian.Uint16(invPayload[1:3]))
		foundSlot := false
		for i := 0; i < count; i++ {
			off := 3 + i*us224RowSize
			slot := binary.LittleEndian.Uint16(invPayload[off:])
			if slot == soulSlot {
				tpl := binary.LittleEndian.Uint32(invPayload[off+2:])
				amt := binary.LittleEndian.Uint32(invPayload[off+6:])
				if tpl != inventory.LegendarySoulID || amt != 1 {
					t.Fatalf("slot %d row got tpl=%d amt=%d, want tpl=%d amt=1", soulSlot, tpl, amt, inventory.LegendarySoulID)
				}
				foundSlot = true
				break
			}
		}
		if !foundSlot {
			t.Fatalf("NOTI 14 payload missing fixed slot %d for LegendarySoulID", soulSlot)
		}
	})

	t.Run("insufficient LegendarySoul refuses cleanly without mutating bag", func(t *testing.T) {
		ws, _ := newMileageToolTestSession(t, inventory.Bag{
			Gold: 600000,
			Items: []inventory.BagItem{
				{Slot: 200, Template: 3137, Amount: 100},
			},
			Equipment: []inventory.BagEquipment{{Slot: 15, Template: 100190396, Durability: 30}},
		})
		npcReq := makeNPCReq(0)
		_, code, err := ws.handleEquipmentTextureChange(nil, npcReq, append([]byte{0x01, 0x02, 0x06, 0x11}, npcReq...))
		if err == nil || code == 0 {
			t.Fatalf("expected error with 0 LegendarySoul, got code=%d err=%v", code, err)
		}
		bag, _ := inventory.ReadBag(ws.role.State)
		if bag.Gold != 600000 || bag.Items[0].Amount != 100 || bag.Equipment[0].Template != 100190396 {
			t.Fatalf("refusal mutated bag state: gold=%d items=%+v eq=%+v", bag.Gold, bag.Items, bag.Equipment)
		}
	})

	t.Run("locked equipment refuses cleanly without mutating bag", func(t *testing.T) {
		ws, _ := newMileageToolTestSession(t, inventory.Bag{
			Items:     []inventory.BagItem{{Slot: 71, Template: 10334101, Amount: 1}},
			Equipment: []inventory.BagEquipment{{Slot: 15, Template: 100190396, Durability: 30, ItemLock: 1}},
		})
		req := make([]byte, 24)
		binary.LittleEndian.PutUint16(req[0:], 15)
		req[2] = 0
		req[3] = 0
		binary.LittleEndian.PutUint32(req[4:], 71)
		_, code, err := ws.handleEquipmentTextureChange(nil, req, append([]byte{0x01, 0x02, 0x06, 0x12}, req...))
		if err == nil || code == 0 {
			t.Fatalf("expected error on locked equipment, got code=%d err=%v", code, err)
		}
		bag, _ := inventory.ReadBag(ws.role.State)
		if len(bag.Items) != 1 || bag.Equipment[0].Template != 100190396 {
			t.Fatalf("locked equipment check mutated bag: items=%+v eq=%+v", bag.Items, bag.Equipment)
		}
	})
}

func TestMileageShopAllBoxesOpenClassifyAndUsable(t *testing.T) {
	ctx := context.Background()

	// 1. Existing already-purchased Mileage Shop wrappers saved in DB auto-unwrap on ReadBag.
	legacyState, err := inventory.SaveBag(json.RawMessage("{}"), inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 83, Template: 590704706, Amount: 1},
			{Slot: 84, Template: 590704678, Amount: 1},
			{Slot: 85, Template: 590704679, Amount: 2},
			{Slot: 86, Template: 10326027, Amount: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	migrated, err := inventory.ReadBag(legacyState)
	if err != nil {
		t.Fatal(err)
	}
	bySlot := map[uint16]inventory.BagItem{}
	for _, it := range migrated.Items {
		bySlot[it.Slot] = it
	}
	if bySlot[83].Template != 590704684 || bySlot[83].Amount != 1 {
		t.Fatalf("slot 83 migration mismatch: %+v", bySlot[83])
	}
	if bySlot[84].Template != 590701345 || bySlot[84].Amount != 21 {
		t.Fatalf("slots 84+85 merged migration mismatch: slot84=%+v all=%+v", bySlot[84], migrated.Items)
	}
	if bySlot[86].Template != 10325997 || bySlot[86].Amount != 1 {
		t.Fatalf("slot 86 migration mismatch: %+v", bySlot[86])
	}

	// Setup full booster + wear catalogs like production wireprobe.
	s, svc, role := setupBoosterTestStore(t, nil)
	eqCat, err := inventory.LoadEquipmentCatalog("../../configs/us100/equipment.generated.json", svc.BagRules.Source)
	if err != nil {
		t.Fatalf("LoadEquipmentCatalog: %v", err)
	}
	wearRules, err := inventory.LoadWearRules("../../configs/us100/rules.wear.json", svc.BagRules.Source)
	if err != nil {
		t.Fatalf("LoadWearRules: %v", err)
	}
	chars, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatalf("LoadCharacters: %v", err)
	}
	registerInventoryLookups(svc.Boosters, eqCat)
	t.Cleanup(func() {
		inventory.RegisterOrdinaryEquipmentLookup(nil)
		inventory.RegisterOrdinaryEquipmentDurabilityLookup(nil)
	})
	wearSvc := &inventory.WearService{
		Store:       s,
		Catalog:     eqCat,
		Professions: chars,
		BagRules:    svc.BagRules,
		Rules:       wearRules,
	}

	seedSingle := func(t *testing.T, items []inventory.BagItem) storage.Character {
		t.Helper()
		b := inventory.Bag{Version: "ordinary-bag-v1", Items: items}
		r, _, serr := s.CommitCharacterEvent(ctx, 42, role.ID, svc.BagRules.Source, t.Name()+"-seed", "test-seed", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			st, e := inventory.SaveBag(c.State, b)
			return st, json.RawMessage("{}"), e
		})
		if serr != nil {
			t.Fatal(serr)
		}
		return r
	}
	clientCmd160Cat := func(slot, count uint16, dim0, dim1 byte, chosen ...uint32) []byte {
		p := make([]byte, 8+len(chosen)*4)
		binary.LittleEndian.PutUint16(p[0:2], slot)
		binary.LittleEndian.PutUint16(p[2:4], count)
		p[6] = dim0
		p[7] = dim1
		for i, c := range chosen {
			binary.LittleEndian.PutUint32(p[8+i*4:12+i*4], c)
		}
		return p
	}

	// 2. [M] 忠实材料袋 (590701345):
	//    - Soul drop (weight=0 -> 10100115 普通灵魂 x3) routes to AccountMaterials & fixed Space 0 slot 369.
	//    - Material drop (near tail -> 10325889 共鸣的先兆水晶) routes to Space 0 Material tab (121..176).
	t.Run("faithful material pouch soul and material routing", func(t *testing.T) {
		r := seedSingle(t, []inventory.BagItem{{Slot: 84, Template: 590701345, Amount: 11}})
		var plan []outboundPacket
		r, plan, _, award, qty, _, err := openBoosterBox(ctx, s, nil, svc, 42, r, []byte("pouch-soul"), cmd160Plain(84, 1, 0), func(total uint32) uint32 { return 0 })
		if err != nil || award != inventory.CommonSoulID || qty != 3 {
			t.Fatalf("pouch soul open: award=%d qty=%d err=%v", award, qty, err)
		}
		bag, _ := inventory.ReadBag(r.State)
		for _, it := range bag.Items {
			if it.Slot >= 121 && it.Slot <= 176 && it.Template == inventory.CommonSoulID {
				t.Fatalf("soul must NOT be in ordinary Material slots 121..176: %+v", it)
			}
		}
		acctMats, err := s.AccountMaterials(42)
		if err != nil || acctMats[inventory.CommonSoulID] != 3 {
			t.Fatalf("AccountMaterials CommonSoul = %+v, err=%v", acctMats, err)
		}
		// Verify NOTI 13 Space 0 includes fixed AccountSoulSlotStart (369).
		var invPkt []byte
		for _, pkt := range plan {
			if pkt.ID == 13 {
				invPkt = pkt.Payload
				break
			}
		}
		if len(invPkt) < 7 {
			t.Fatalf("missing NOTI 13 restore packet")
		}
		if !bytes.Contains(invPkt, func() []byte {
			row := protocol.OrdinaryItem(inventory.AccountSoulSlotStart, inventory.CommonSoulID, 3)
			return row[:0xb1]
		}()) {
			t.Fatalf("NOTI 13 Space 0 restore missing CommonSoul at fixed slot 369")
		}

		// Second roll near end of table -> 10325889 共鸣的先兆水晶 -> Space 0 Material tab (121..176).
		r, _, _, award2, _, _, err := openBoosterBox(ctx, s, nil, svc, 42, r, []byte("pouch-mat"), cmd160Plain(84, 1, 0), func(total uint32) uint32 { return total - 1 })
		if err != nil || award2 == 0 || inventory.IsAccountCubeOrSoul(award2) {
			t.Fatalf("expected non-soul material award, got %d err=%v", award2, err)
		}
		bag2, _ := inventory.ReadBag(r.State)
		foundMat := false
		for _, it := range bag2.Items {
			if it.Template == award2 && it.Slot >= 121 && it.Slot <= 176 {
				foundMat = true
				break
			}
		}
		if !foundMat {
			t.Fatalf("expected material %d in slots 121..176, got %+v", award2, bag2.Items)
		}
	})

	// 3. [M] 独特符文选择箱 (590704684 -> 590704685 -> Rune 10612974 in Space 0x2b 80..319).
	t.Run("unique rune selection box chain", func(t *testing.T) {
		r := seedSingle(t, []inventory.BagItem{{Slot: 83, Template: 590704684, Amount: 1}})
		r, _, _, award1, _, _, err := openBoosterBox(ctx, s, nil, svc, 42, r, []byte("rune-l1"), clientCmd160Cat(83, 1, 0, 0, 590704685), nil)
		if err != nil || award1 != 590704685 {
			t.Fatalf("rune box L1: award=%d err=%v", award1, err)
		}
		bag1, _ := inventory.ReadBag(r.State)
		var subSlot uint16
		for _, it := range bag1.Items {
			if it.Template == 590704685 {
				subSlot = it.Slot
				break
			}
		}
		if subSlot < 65 || subSlot > 120 {
			t.Fatalf("expected sub-box 590704685 in Consumables 65..120, got slot=%d", subSlot)
		}
		r, plan, _, award2, _, _, err := openBoosterBox(ctx, s, nil, svc, 42, r, []byte("rune-l2"), clientCmd160Cat(subSlot, 1, 0, 0, 10612974), nil)
		if err != nil || award2 != 10612974 {
			t.Fatalf("rune box L2: award=%d err=%v", award2, err)
		}
		bag2, _ := inventory.ReadBag(r.State)
		if len(bag2.Runes) != 1 || bag2.Runes[0].Template != 10612974 || bag2.Runes[0].Slot < inventory.RuneSlotStart {
			t.Fatalf("expected rune 10612974 in Space 0x2b bag.Runes, got %+v", bag2.Runes)
		}
		hasSpace2BRestore := false
		for _, pkt := range plan {
			if pkt.ID == 13 && len(pkt.Payload) > 0 && pkt.Payload[0] == protocol.TalismanSpace {
				hasSpace2BRestore = true
				break
			}
		}
		if !hasSpace2BRestore {
			t.Fatalf("expected Space 0x2b NOTI 13 sync after opening rune box")
		}
	})

	// 4. [M] 卡佩拉的污点护符选择箱 (590704701 -> Talisman 100401044 in Space 0x2b 0..79).
	t.Run("capella talisman selection box", func(t *testing.T) {
		r := seedSingle(t, []inventory.BagItem{{Slot: 83, Template: 590704701, Amount: 1}})
		r, plan, _, award, _, _, err := openBoosterBox(ctx, s, nil, svc, 42, r, []byte("talisman-open"), clientCmd160Cat(83, 1, 0, 0, 100401044), nil)
		if err != nil || award != 100401044 {
			t.Fatalf("talisman box open: award=%d err=%v", award, err)
		}
		bag, _ := inventory.ReadBag(r.State)
		if len(bag.Talismans) != 1 || bag.Talismans[0].Template != 100401044 || bag.Talismans[0].RuneSockets == [3]byte{} {
			t.Fatalf("expected talisman 100401044 with rune sockets in bag.Talismans, got %+v", bag.Talismans)
		}
		hasSpace2BRestore := false
		for _, pkt := range plan {
			if pkt.ID == 13 && len(pkt.Payload) > 0 && pkt.Payload[0] == protocol.TalismanSpace {
				hasSpace2BRestore = true
				break
			}
		}
		if !hasSpace2BRestore {
			t.Fatalf("expected Space 0x2b NOTI 13 sync after opening talisman box")
		}
	})

	// 5. [M] 胜·深渊之鳞武器自选礼盒 (10325997 -> Weapon 101040551) & [M] 深渊之鳞装备选择箱 (10325991 -> 10325993 -> Armor 100270604).
	t.Run("abyss equipment boxes to Equipment tab and wearable", func(t *testing.T) {
		r := seedSingle(t, []inventory.BagItem{
			{Slot: 83, Template: 10325997, Amount: 1},
			{Slot: 84, Template: 10325991, Amount: 1},
		})
		// Open Weapon box.
		r, _, _, wpn, _, _, err := openBoosterBox(ctx, s, nil, svc, 42, r, []byte("abyss-wpn"), clientCmd160Cat(83, 1, 0, 0, 101040551), nil)
		if err != nil || wpn != 101040551 {
			t.Fatalf("abyss weapon open: %d err=%v", wpn, err)
		}
		// Open Armor/Accessory parent box -> 10325993 -> 100270604.
		r, _, _, subBox, _, _, err := openBoosterBox(ctx, s, nil, svc, 42, r, []byte("abyss-armor-l1"), clientCmd160Cat(84, 1, 0, 0, 10325993), nil)
		if err != nil || subBox != 10325993 {
			t.Fatalf("abyss equip L1: %d err=%v", subBox, err)
		}
		bag1, _ := inventory.ReadBag(r.State)
		var armorSubSlot uint16
		for _, it := range bag1.Items {
			if it.Template == 10325993 {
				armorSubSlot = it.Slot
				break
			}
		}
		if armorSubSlot < 65 || armorSubSlot > 120 {
			t.Fatalf("expected sub-box 10325993 in Consumables, got slot=%d", armorSubSlot)
		}
		r, _, _, arm, _, _, err := openBoosterBox(ctx, s, nil, svc, 42, r, []byte("abyss-armor-l2"), clientCmd160Cat(armorSubSlot, 1, 0, 0, 100270604), nil)
		if err != nil || arm != 100270604 {
			t.Fatalf("abyss armor L2: %d err=%v", arm, err)
		}
		bag2, _ := inventory.ReadBag(r.State)
		if len(bag2.Equipment) != 2 || bag2.Equipment[0].Durability != 48 || bag2.Equipment[1].Durability != 25 {
			t.Fatalf("expected weapon+armor in bag.Equipment with PVF durability (48, 25), got %+v", bag2.Equipment)
		}
		// Equip weapon (slot 9 -> worn slot 12) and armor (slot 10 -> worn slot 15) via WearService!
		if _, _, err = wearSvc.Move(ctx, r, "wear-abyss-wpn", protocol.ItemMoveRequest{SourceList: 0, SourceSlot: 9, Count: 1, DestinationList: 3, DestinationSlot: 12, Selection: 0xffffffff}); err != nil {
			t.Fatalf("WearService failed to equip Abyss weapon 101040551: %v", err)
		}
		r, _ = s.LiveCharacter(42, role.ID)
		if _, _, err = wearSvc.Move(ctx, r, "wear-abyss-arm", protocol.ItemMoveRequest{SourceList: 0, SourceSlot: 10, Count: 1, DestinationList: 3, DestinationSlot: 15, Selection: 0xffffffff}); err != nil {
			t.Fatalf("WearService failed to equip Abyss armor 100270604: %v", err)
		}
	})

	// 6. [M] 冒险宝石兑换券 (10316617 -> 10316410 x1, 10316618 -> 10316410 x10) in Space 0x2a + NOTI 14.
	t.Run("adventure gem voucher to Space 0x2a", func(t *testing.T) {
		r := seedSingle(t, []inventory.BagItem{
			{Slot: 83, Template: 10316617, Amount: 1},
			{Slot: 84, Template: 10316618, Amount: 1},
		})
		r, plan1, _, gem1, qty1, _, err := openBoosterBox(ctx, s, nil, svc, 42, r, []byte("gem-1"), cmd160Plain(83, 1, 0), nil)
		if err != nil || gem1 != 10316410 || qty1 != 1 {
			t.Fatalf("gem x1 open: gem=%d qty=%d err=%v", gem1, qty1, err)
		}
		r, plan2, _, gem2, qty2, _, err := openBoosterBox(ctx, s, nil, svc, 42, r, []byte("gem-10"), cmd160Plain(84, 1, 0), nil)
		if err != nil || gem2 != 10316410 || qty2 != 10 {
			t.Fatalf("gem x10 open: gem=%d qty=%d err=%v", gem2, qty2, err)
		}
		bag, _ := inventory.ReadBag(r.State)
		if bag.Space2A[10316410] != 11 {
			t.Fatalf("Space2A[10316410] = %d, want 11", bag.Space2A[10316410])
		}
		for _, it := range bag.Items {
			if it.Template == 10316410 {
				t.Fatalf("Adventure Gem 10316410 must never sit in Space 0 Items: %+v", it)
			}
		}
		checkSpace2ANoti := func(plan []outboundPacket) bool {
			for _, p := range plan {
				if p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == protocol.DanjiInventorySpace {
					return true
				}
			}
			return false
		}
		if !checkSpace2ANoti(plan1) || !checkSpace2ANoti(plan2) {
			t.Fatalf("expected NOTI 14 space 0x2a update after opening adventure gem vouchers (p1=%d p2=%d)", len(plan1), len(plan2))
		}
	})

	_ = fmt.Sprint(0)
}

func TestReadBagUnwrapMileageWrapperUnsortedNoCollision(t *testing.T) {
	raw, err := json.Marshal(map[string]any{"inventory": inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 121, Template: 10326026, Amount: 1},  // wrapper outside 65..120 -> 10325991, appears BEFORE slot 65
			{Slot: 122, Template: 590704679, Amount: 1}, // wrapper x10 outside 65..120 -> 590701345, appears BEFORE slot 66
			{Slot: 65, Template: 999000001, Amount: 1},
			{Slot: 66, Template: 590701345, Amount: 2},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(raw)
	if err != nil {
		t.Fatalf("ReadBag failed: %v", err)
	}
	seenSlots := map[uint16]bool{}
	var slot65, slot66, unwrappedBox inventory.BagItem
	for _, it := range bag.Items {
		if seenSlots[it.Slot] {
			t.Fatalf("duplicate Space 0 slot %d after ReadBag unwrap: %+v", it.Slot, bag.Items)
		}
		seenSlots[it.Slot] = true
		if it.Slot == 65 {
			slot65 = it
		}
		if it.Slot == 66 {
			slot66 = it
		}
		if it.Template == 10325991 {
			unwrappedBox = it
		}
	}
	if slot65.Template != 999000001 || slot65.Amount != 1 {
		t.Fatalf("slot 65 clobbered: %+v", slot65)
	}
	if slot66.Template != 590701345 || slot66.Amount != 12 {
		t.Fatalf("slot 66 merged amount = (%d, %d), want (590701345, 12)", slot66.Template, slot66.Amount)
	}
	if unwrappedBox.Slot != 67 || unwrappedBox.Amount != 1 {
		t.Fatalf("unwrapped 10325991 placed at %+v, want slot 67 amount 1", unwrappedBox)
	}
}
