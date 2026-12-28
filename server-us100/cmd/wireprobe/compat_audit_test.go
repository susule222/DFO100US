package main

import (
	"context"
	"dfolan/internal/admin"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/progression"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestConsumeBagMaterialDoesNotBurnKeyOnInsufficientFunds(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	charsCat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	accID, err := st.DevelopmentAccount(ctx, "audit-acct")
	if err != nil {
		t.Fatal(err)
	}
	charSvc, err := character.New(st, charsCat, character.Rules{MaxCharacters: 4, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	initState := json.RawMessage(fmt.Sprintf(`{"level":18,"attributes":{"[hp max]":500,"[mp max]":400},"inventory":{"version":"ordinary-bag-v1","gold":50000,"items":[{"slot":65,"Template":%d,"Amount":2}]}}`, ev4189AltCoinItem))
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "AuditCap",
		Profession:    0,
		ConfigVersion: bagRules.Source,
		State:         initState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 7
	w := &worldSession{
		account:    accID,
		role:       role,
		characters: charSvc,
		loot:       &loot.Service{Store: st, Catalog: lootCat, BagRules: bagRules},
	}

	// Primary coin (590005793) is absent -> must return paid=false WITHOUT burning key.
	_, paid, err := w.consumeBagMaterial(ctx, "ev4189_coin:1", "us100-ev4189-coin-v1", ev4189CoinItem, 1)
	if err != nil || paid {
		t.Fatalf("primary coin absent: got paid=%v err=%v, want false/nil", paid, err)
	}
	// Fallback coin (590005794) using the SAME key must succeed!
	pkts, paid, err := w.consumeBagMaterial(ctx, "ev4189_coin:1", "us100-ev4189-coin-v1", ev4189AltCoinItem, 1)
	if err != nil || !paid || len(pkts) == 0 {
		t.Fatalf("fallback coin with same key failed: paid=%v pkts=%d err=%v", paid, len(pkts), err)
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Items) != 1 || bag.Items[0].Template != ev4189AltCoinItem || bag.Items[0].Amount != 1 {
		t.Fatalf("unexpected bag after fallback coin spend: %+v", bag.Items)
	}
}

func TestOnlineGMSyncCoversAllInventorySpacesAndRemovals(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "gm.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	accID, err := st.DevelopmentAccount(ctx, "gm-acct")
	if err != nil {
		t.Fatal(err)
	}
	prevState := json.RawMessage(`{"level":18,"attributes":{"[hp max]":500,"[mp max]":400},"inventory":{"version":"ordinary-bag-v1","gold":1000,"items":[{"slot":65,"Template":2660671,"Amount":5}]}}`)
	nextState := json.RawMessage(`{"level":18,"attributes":{"[hp max]":500,"[mp max]":400},"inventory":{"version":"ordinary-bag-v1","gold":1000,"items":[{"slot":66,"Template":590005793,"Amount":3}],"creatures":[{"slot":0,"template":500990710,"creature_id":1}],"insignias":[{"slot":0,"template":100350001}]}}`)
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "GMSyncChar",
		Profession:    0,
		ConfigVersion: bagRules.Source,
		State:         prevState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 12
	w := &worldSession{
		account: accID,
		role:    role,
		loot:    &loot.Service{Store: st, Catalog: lootCat, BagRules: bagRules},
	}
	// Simulate GM writing updated state directly in DB.
	if _, _, err := st.CommitCharacterEvent(ctx, accID, role.ID, bagRules.Source, "gm-test-1", "test", func(storage.Character) (json.RawMessage, json.RawMessage, error) {
		return nextState, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}

	var sentNoti105, sentSpace0Clear65, sentSpace2A, sentSpace7, sentSpace25 bool
	send := func(kind byte, id uint16, payload []byte) error {
		if kind == 0 && id == protocol.NotiCreatureInfo {
			sentNoti105 = true
		}
		if kind == 0 && id == 14 && len(payload) >= 3 {
			switch payload[0] {
			case 0:
				cnt := int(binary.LittleEndian.Uint16(payload[1:3]))
				for i := 0; i < cnt; i++ {
					off := 3 + i*0xb1
					slot := binary.LittleEndian.Uint16(payload[off : off+2])
					tpl := binary.LittleEndian.Uint32(payload[off+2 : off+6])
					if slot == 65 && tpl == 0xffffffff {
						sentSpace0Clear65 = true
					}
				}
			case protocol.DanjiInventorySpace:
				sentSpace2A = true
			case protocol.CreatureSpace:
				sentSpace7 = true
			case protocol.InsigniaSpace:
				sentSpace25 = true
			}
		}
		return nil
	}
	if err := w.syncGrantedBag(accID, role.ID, send, func(map[string]any) {}); err != nil {
		t.Fatalf("syncGrantedBag failed: %v", err)
	}
	if !sentSpace0Clear65 || !sentSpace2A || !sentNoti105 || !sentSpace7 || !sentSpace25 {
		t.Fatalf("GM sync missing updates: clear65=%v space2a=%v noti105=%v space7=%v space25=%v",
			sentSpace0Clear65, sentSpace2A, sentNoti105, sentSpace7, sentSpace25)
	}
}

func TestGrantActivityRewardRoutesSpecializedSpacesAndSpace2A(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "act.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	charsCat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	accID, err := st.DevelopmentAccount(ctx, "act-acct")
	if err != nil {
		t.Fatal(err)
	}
	charSvc, err := character.New(st, charsCat, character.Rules{MaxCharacters: 4, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "ActRewardChar",
		Profession:    0,
		ConfigVersion: bagRules.Source,
		State:         json.RawMessage(`{"level":18,"attributes":{"[hp max]":500,"[mp max]":400},"inventory":{"version":"ordinary-bag-v1","gold":0,"items":[]}}`),
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 9
	w := &worldSession{
		account:    accID,
		role:       role,
		characters: charSvc,
		loot:       &loot.Service{Store: st, Catalog: lootCat, BagRules: bagRules},
	}

	// 1. Space 0x2a capsule coin reward
	pkts, err := w.grantActivityReward(ctx, "act-coin-1", "test-v1", 0, ev4189CoinItem, 2, 0, "2026-11-28", 0)
	if err != nil {
		t.Fatal(err)
	}
	var got2A bool
	for _, p := range pkts {
		if p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == protocol.DanjiInventorySpace {
			got2A = true
		}
	}
	if !got2A {
		t.Fatalf("grantActivityReward did not sync Space 0x2a for capsule coin %d", ev4189CoinItem)
	}

	// 2. Creature reward must route to Space 7 + emit NOTI 105
	pkts, err = w.grantActivityReward(ctx, "act-cre-1", "test-v1", 0, 500990710, 1, 0, "2026-11-28", 0)
	if err != nil {
		t.Fatal(err)
	}
	var got105, gotCre13 bool
	for _, p := range pkts {
		if p.ID == protocol.NotiCreatureInfo {
			got105 = true
		}
		if p.ID == 13 && len(p.Payload) > 0 && p.Payload[0] == protocol.CreatureSpace {
			gotCre13 = true
		}
	}
	if !got105 || !gotCre13 {
		t.Fatalf("grantActivityReward creature sync missing: noti105=%v space7=%v", got105, gotCre13)
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Creatures) != 1 || bag.Creatures[0].CreatureID == 0 {
		t.Fatalf("creature not persisted in Space 7 with CreatureID: %+v", bag.Creatures)
	}
	_ = time.Second
}

func appendPBVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func buildCmd18Payload(space byte, slot uint16, template, count uint32) []byte {
	var item []byte
	item = appendPBVarint(append(item, 0x08), 1)                // delete_type=1
	item = appendPBVarint(append(item, 0x10), uint64(slot))     // slot
	item = appendPBVarint(append(item, 0x18), uint64(template)) // template
	item = appendPBVarint(append(item, 0x20), uint64(count))    // count

	var pb []byte
	pb = appendPBVarint(append(pb, 0x10), uint64(space)) // space
	pb = append(pb, 0x1a)
	pb = appendPBVarint(pb, uint64(len(item)))
	pb = append(pb, item...)
	pb = append(pb, 0x20, 0x00)

	out := make([]byte, 4+len(pb))
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(pb)))
	copy(out[4:], pb)
	for len(out)%8 != 0 {
		out = append(out, 0)
	}
	return out
}

func TestDeleteItemSupportsCreatureAndInsigniaSpacesAndSafetyLocks(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "del_spaces.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := st.DevelopmentAccount(ctx, "del-acct")
	if err != nil {
		t.Fatal(err)
	}
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Avatars: []inventory.BagEquipment{
			{Slot: 0, Template: 39165, ItemLock: 1}, // safety-locked avatar
		},
		Creatures: []inventory.BagEquipment{
			{Slot: 0, Template: 500990710, CreatureID: 1},
			{Slot: 1, Template: 500990711, CreatureID: 2, ItemLock: 1}, // safety-locked creature
		},
		CreatureItems: []inventory.BagItem{
			{Slot: inventory.CreatureItemSlotStart, Template: 24, Amount: 5},
		},
		Insignias: []inventory.BagEquipment{
			{Slot: 0, Template: 100380017},
		},
		Gems: []inventory.BagItem{
			{Slot: inventory.GemSlotStart, Template: 90000, Amount: 4},
		},
	}
	rawState, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "DelMultiSpace",
		Profession:    0,
		ConfigVersion: "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69",
		State:         rawState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Locked Avatar in Space 1 must be refused with lock code 0x13.
	if _, _, _, code, err := deleteInventoryItems(ctx, st, accID, role, []byte("del-av-locked"), buildCmd18Payload(1, 0, 39165, 1)); err == nil || code != 0x13 {
		t.Fatalf("expected locked avatar refusal (0x13), got code=%#x err=%v", code, err)
	}
	// 2. Locked Creature in Space 7 must be refused with lock code 0x13.
	if _, _, _, code, err := deleteInventoryItems(ctx, st, accID, role, []byte("del-cr-locked"), buildCmd18Payload(protocol.CreatureSpace, 1, 500990711, 1)); err == nil || code != 0x13 {
		t.Fatalf("expected locked creature refusal (0x13), got code=%#x err=%v", code, err)
	}
	// 3. Deleting unlocked Creature in Space 7 slot 0 succeeds and emits ACK 18 + NOTI 105 + NOTI 13 Space 7.
	saved, plan, sp, code, err := deleteInventoryItems(ctx, st, accID, role, []byte("del-cr-0"), buildCmd18Payload(protocol.CreatureSpace, 0, 500990710, 1))
	if err != nil || sp != protocol.CreatureSpace || code != 0 {
		t.Fatalf("delete Space 7 creature failed: sp=%d code=%#x err=%v", sp, code, err)
	}
	var gotAck18, gotNoti105, gotRestore7 bool
	for _, p := range plan {
		if p.Kind == 1 && p.ID == protocol.CmdDeleteItem {
			gotAck18 = true
		}
		if p.Kind == 0 && p.ID == protocol.NotiCreatureInfo {
			gotNoti105 = true
		}
		if p.Kind == 0 && p.ID == 13 && len(p.Payload) > 0 && p.Payload[0] == protocol.CreatureSpace {
			gotRestore7 = true
		}
	}
	if !gotAck18 || !gotNoti105 || !gotRestore7 {
		t.Fatalf("delete Space 7 packets incomplete: ack18=%v noti105=%v restore7=%v", gotAck18, gotNoti105, gotRestore7)
	}
	// 4. Deleting partial Gem stack in Space 0x25 succeeds and emits NOTI 13 Space 0x25.
	saved, plan, sp, code, err = deleteInventoryItems(ctx, st, accID, saved, []byte("del-gem"), buildCmd18Payload(protocol.InsigniaSpace, inventory.GemSlotStart, 90000, 2))
	if err != nil || sp != protocol.InsigniaSpace || code != 0 {
		t.Fatalf("delete Space 0x25 gem failed: sp=%d code=%#x err=%v", sp, code, err)
	}
	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bagAfter.Creatures) != 1 || bagAfter.Creatures[0].Slot != 1 {
		t.Fatalf("unexpected remaining creatures: %+v", bagAfter.Creatures)
	}
	if len(bagAfter.Gems) != 1 || bagAfter.Gems[0].Amount != 2 {
		t.Fatalf("unexpected remaining gems: %+v", bagAfter.Gems)
	}
}

func TestNPCShopBuyClearsEmptiedMaterialSlotInNoti14(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "shop_clear.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := st.DevelopmentAccount(ctx, "shop-clear-acct")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    50000,
		Items: []inventory.BagItem{
			{Slot: 121, Template: 10327281, Amount: 10},  // occupies first material slot so 122 stays empty
			{Slot: 122, Template: 50052385, Amount: 300}, // exact cost of 50052389 -> slot 122 becomes empty
		},
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "ShopClearer",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	w := &worldSession{
		account:    accID,
		role:       role,
		characters: &character.Service{Store: st},
		loot:       &loot.Service{Catalog: lootCat, BagRules: rules},
	}
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	pkts, code, err := w.handleNPCShopBuy(ctx, nil, []byte("raw-buy-exact-300"), makeNPCBuyCMD(50052389, 1, 100000399, 100000827, 0), now)
	if err != nil || code != 0 {
		t.Fatalf("exact-material NPC buy failed: code=%d err=%v", code, err)
	}
	var cleared122 bool
	for _, p := range pkts {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) >= 3 && p.Payload[0] == 0 {
			cnt := int(binary.LittleEndian.Uint16(p.Payload[1:3]))
			for i := 0; i < cnt; i++ {
				off := 3 + i*0xb1
				slot := binary.LittleEndian.Uint16(p.Payload[off : off+2])
				tpl := binary.LittleEndian.Uint32(p.Payload[off+2 : off+6])
				if slot == 122 && tpl == 0xffffffff {
					cleared122 = true
				}
			}
		}
	}
	if !cleared122 {
		t.Fatalf("NPC shop buy did not emit EmptySlotItem(122) in Space 0 NOTI 14 when material hit 0")
	}
}

func TestAwakeningWireEncodingAndAdminEpicSkip(t *testing.T) {
	ctx := context.Background()
	dir := "../../configs/us100"
	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression(filepath.Join(dir, "progression.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	expRules, err := progression.LoadRules(filepath.Join(dir, "rules.experience.json"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "awak_sync.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := st.DevelopmentAccount(ctx, "awak-acct")
	if err != nil {
		t.Fatal(err)
	}
	charSvc, err := character.New(st, chars, character.Rules{MaxCharacters: 4, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	p0 := chars.Professions[0]
	initState, err := json.Marshal(character.State{
		Level:         75,
		Advancement:   1,
		Awakening:     0,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "AwakSync",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         initState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 15

	// 1. Admin complete_epic_to_level(75) must advance Awakening >= 1 via [awakening type] epic rewards.
	adminSvc := &admin.Service{
		Store:       st,
		Characters:  charSvc,
		Progression: &character.ProgressionService{Store: st, Catalog: progCat, Professions: chars, Rules: expRules},
		Quests:      &quest.Service{Store: st, Catalog: qc, Professions: chars},
		Operator:    "audit-test",
	}
	rec, applied, err := adminSvc.ApplyOp(ctx, admin.CharacterOp{
		ID:          "op-skip-epic-75",
		AccountID:   accID,
		CharacterID: role.ID,
		Action:      "quest",
		Op:          "complete_epic_to_level",
		MaxLevel:    75,
	})
	if err != nil || !applied {
		t.Fatalf("complete_epic_to_level failed: applied=%v err=%v", applied, err)
	}
	if !rec.RelogHint {
		t.Fatalf("expected RelogHint=true when Awakening advanced during complete_epic_to_level")
	}
	updated, err := st.LiveCharacter(accID, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	updated.WireID = role.WireID
	var after character.State
	if err := json.Unmarshal(updated.State, &after); err != nil {
		t.Fatal(err)
	}
	if after.Awakening < 1 {
		t.Fatalf("expected Awakening >= 1 after skipping Lv.75 epics, got %d", after.Awakening)
	}

	// 2. EntryBasicProbe packs grow_packed = (Advancement & 0x0f) | ((Awakening & 0x07) << 4).
	basic, err := charSvc.EntryBasicProbe(updated, [2]byte{1, 20})
	if err != nil {
		t.Fatal(err)
	}
	nameLen := int(binary.LittleEndian.Uint32(basic[134:138]))
	growPacked := basic[138+nameLen+1]
	wantGrowPacked := (after.Advancement & 0x0f) | ((after.Awakening & 0x07) << 4)
	if growPacked != wantGrowPacked {
		t.Fatalf("NOTI 2 mode-0 grow_packed = %#x, want %#x (adv=%d awak=%d)", growPacked, wantGrowPacked, after.Advancement, after.Awakening)
	}
}

func TestCreatureSkinSlot32WearAndTownAppearance(t *testing.T) {
	ctx := context.Background()
	dir := "../../configs/us100"
	chars, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog(filepath.Join(dir, "equipment.generated.json"), chars.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(dir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	wearRules, err := inventory.LoadWearRules(filepath.Join(dir, "rules.wear.json"), chars.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "cre_skin32.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := st.DevelopmentAccount(ctx, "skin32-acct")
	if err != nil {
		t.Fatal(err)
	}
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Creatures: []inventory.BagEquipment{
			{Slot: 0, Template: 500990710, CreatureID: 7},
		},
	}
	rawState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"attributes":{"[hp max]":500,"[mp max]":400}}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "Skin32User",
		Profession:    0,
		ConfigVersion: chars.Source.Checksum,
		State:         rawState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 22
	charSvc, err := character.New(st, chars, character.Rules{MaxCharacters: 4, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	wearSvc := &inventory.WearService{
		Store:       st,
		Catalog:     gear,
		Professions: chars,
		BagRules:    bagRules,
		Rules:       wearRules,
	}
	w := &worldSession{
		account:    accID,
		role:       role,
		characters: charSvc,
		channelCtx: [2]byte{1, 20},
	}
	// CMD 19: move creature 500990710 from Space 7 slot 0 -> Space 3 slot 32 (WornCreatureSkinSlot).
	movePayload := encodeCMD19(protocol.CreatureSpace, 0, 500990710, 3, inventory.WornCreatureSkinSlot, 0)

	var eqSess equipmentSession
	plan, err := eqSess.handle(wearSvc, w, movePayload, append([]byte{1, 19}, movePayload...))
	if err != nil {
		t.Fatalf("equipping creature skin slot 32 failed: %v", err)
	}
	var gotNoti105, gotMode0Skin bool
	for _, p := range plan {
		if p.Kind == 0 && p.ID == protocol.NotiCreatureInfo {
			gotNoti105 = true
		}
		if p.Kind == 0 && p.ID == 2 && len(p.Payload) > 5+0x51 && p.Payload[0] == 0 {
			if binary.LittleEndian.Uint32(p.Payload[5+0x4d:5+0x51]) == 500990710 {
				gotMode0Skin = true
			}
		}
	}
	if !gotNoti105 || !gotMode0Skin {
		t.Fatalf("slot 32 equip sync incomplete: noti105=%v mode0Skin=%v", gotNoti105, gotMode0Skin)
	}
	// Reload via ReadBag to confirm slot 32 persists without failing ReadBag validation.
	reloaded, err := st.LiveCharacter(accID, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	reloadedBag, err := inventory.ReadBag(reloaded.State)
	if err != nil {
		t.Fatalf("ReadBag failed after saving slot 32: %v", err)
	}
	if len(reloadedBag.Worn) != 1 || reloadedBag.Worn[0].Slot != inventory.WornCreatureSkinSlot {
		t.Fatalf("expected worn slot 32 persisted, got %+v", reloadedBag.Worn)
	}
}

func noti14HasEmptySlot(pkts []outboundPacket, wantSpace byte, wantSlot uint16) bool {
	for _, p := range pkts {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) >= 3 && p.Payload[0] == wantSpace {
			cnt := int(binary.LittleEndian.Uint16(p.Payload[1:3]))
			off := 3
			for i := 0; i < cnt && off+0xb1 <= len(p.Payload); i++ {
				slot := binary.LittleEndian.Uint16(p.Payload[off : off+2])
				tmpl := binary.LittleEndian.Uint32(p.Payload[off+2 : off+6])
				if slot == wantSlot && tmpl == 0xffffffff {
					return true
				}
				off += 0xb1
			}
		}
	}
	return false
}

func TestNPCShopSellClearsNonSpace0EmptiedSlotsGuardsSocketedTalismanAndBuybackPreservesAttrs(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "sell_compat.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := st.DevelopmentAccount(ctx, "sell-compat-acct")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    50000,
		Worn: []inventory.BagEquipment{
			{Slot: 14, Template: 400090164, Durability: 60},
			{Slot: 33, Template: 100401044},
		},
		CreatureArtifacts: []inventory.BagEquipment{
			{Slot: inventory.ArtifactSlotStart, Template: 63500, Durability: 42, Upgrade: 5, AmplifyType: 1, AmplifyValue: 18},
		},
		Insignias: []inventory.BagEquipment{
			{Slot: 0, Template: 100380017, Durability: 30, Upgrade: 7, AmplifyType: 2, AmplifyValue: 25},
		},
		Talismans: []inventory.BagEquipment{
			{Slot: 0, Template: 100401044},
		},
		Runes: []inventory.BagItem{
			{Slot: inventory.EquippedRuneStart, Template: 10600191, Amount: 1}, // socketed on worn slot 33
		},
	}
	rawState, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "SellCompatUser",
		Profession:    0,
		ConfigVersion: checksum,
		State:         rawState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    accID,
		role:       role,
		characters: &character.Service{Store: st},
		loot:       &loot.Service{Catalog: catalog.LootCatalog{}, BagRules: rules},
	}
	now := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)

	// 1. Worn talisman at slot 33 with socketed rune at slot 320 must be refused (0xeb).
	if _, code, err := w.handleNPCShopSell(ctx, nil, []byte("sell-worn-tal-with-rune"), makeNPCSellCMD(2, 15, []protocol.NPCShopSellItem{
		{Space: 3, Slot: 33, Amount: 1},
	}), now); err == nil || code != 0xeb {
		t.Fatalf("expected worn talisman with socketed rune to be refused with 0xeb, got code=0x%x err=%v", code, err)
	}

	// 2. Selling the sole item in Space 3, Space 7, Space 0x25, and Space 0x2b emits EmptySlotItem(0xffffffff) in each space's NOTI 14.
	sellPkts, code, err := w.handleNPCShopSell(ctx, nil, []byte("sell-multi-space-last"), makeNPCSellCMD(2, 15, []protocol.NPCShopSellItem{
		{Space: 3, Slot: 14, Amount: 1},
		{Space: protocol.CreatureSpace, Slot: inventory.ArtifactSlotStart, Amount: 1},
		{Space: protocol.InsigniaSpace, Slot: 0, Amount: 1},
		{Space: protocol.TalismanSpace, Slot: 0, Amount: 1},
	}), now)
	if err != nil || code != 0 {
		t.Fatalf("multi-space sell failed: code=0x%x err=%v", code, err)
	}
	for _, tc := range []struct {
		space byte
		slot  uint16
	}{
		{3, 14},
		{protocol.CreatureSpace, inventory.ArtifactSlotStart},
		{protocol.InsigniaSpace, 0},
		{protocol.TalismanSpace, 0},
	} {
		if !noti14HasEmptySlot(sellPkts, tc.space, tc.slot) {
			t.Fatalf("expected NOTI 14 space 0x%x to contain EmptySlotItem for slot %d", tc.space, tc.slot)
		}
	}

	// 3. Buyback restores Upgrade/Durability/Amplify on Creature Artifact (Space 7) & Insignia (Space 0x25).
	// Buyback list is newest-first: [0]=Talisman, [1]=Insignia, [2]=CreatureArtifact, [3]=WornEquip.
	bbArt, bbCode, err := w.handleNPCShopBuyback(ctx, []byte("bb-artifact"), makeNPCBuybackCMD(2, 2))
	if err != nil || bbCode != 0 || len(bbArt) < 2 {
		t.Fatalf("buyback creature artifact failed: code=%d err=%v", bbCode, err)
	}
	bbIns, bbCode, err := w.handleNPCShopBuyback(ctx, []byte("bb-insignia"), makeNPCBuybackCMD(1, 2))
	if err != nil || bbCode != 0 || len(bbIns) < 2 {
		t.Fatalf("buyback insignia failed: code=%d err=%v", bbCode, err)
	}
	afterBag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterBag.CreatureArtifacts) != 1 || afterBag.CreatureArtifacts[0].Upgrade != 5 || afterBag.CreatureArtifacts[0].Durability != 42 || afterBag.CreatureArtifacts[0].AmplifyType != 1 || afterBag.CreatureArtifacts[0].AmplifyValue != 18 {
		t.Fatalf("creature artifact attributes lost on buyback: %+v", afterBag.CreatureArtifacts)
	}
	if len(afterBag.Insignias) != 1 || afterBag.Insignias[0].Upgrade != 7 || afterBag.Insignias[0].Durability != 30 || afterBag.Insignias[0].AmplifyType != 2 || afterBag.Insignias[0].AmplifyValue != 25 {
		t.Fatalf("insignia attributes lost on buyback: %+v", afterBag.Insignias)
	}
}

func TestCloneAvatarDeleteAndDisjointPruneStaleCloneLookAndEmitNoti2(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "clone_prune.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := st.DevelopmentAccount(ctx, "clone-prune-acct")
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog("../../configs/us100/equipment.generated.json", chars.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	wearRules, err := inventory.LoadWearRules("../../configs/us100/rules.wear.json", chars.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	charSvc, err := character.New(st, chars, character.Rules{MaxCharacters: 4, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	wearSvc := &inventory.WearService{
		Store:       st,
		Catalog:     gear,
		Professions: chars,
		BagRules:    bagRules,
		Rules:       wearRules,
	}

	// Build a role with two worn clone avatars: slot 7 cloning 101530876 (Space 1 slot 0), slot 4 cloning 101550957 (Space 1 slot 1).
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Avatars: []inventory.BagEquipment{
			{Slot: 0, Template: 101530876},
			{Slot: 1, Template: 101550957},
		},
		WornAvatars: []inventory.BagEquipment{
			{Slot: 7, Template: 42613, CloneTemplate: 101530876},
			{Slot: 4, Template: 42610, CloneTemplate: 101550957},
		},
	}
	rawState, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "ClonePruner",
		Profession:    0,
		ConfigVersion: chars.Source.Checksum,
		State:         rawState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 23

	// 1. Delete Space 1 slot 0 (101530876) via CMD 18 -> clears WornAvatars[slot 7].CloneTemplate and flags appearance change.
	delSaved, _, delSpace, delCode, err := deleteInventoryItems(ctx, st, accID, role, []byte("del-clone-src-0"), buildCmd18Payload(1, 0, 101530876, 1))
	if err != nil || delSpace != 1 || delCode != 0 {
		t.Fatalf("CMD 18 delete clone source failed: space=%d code=%d err=%v", delSpace, delCode, err)
	}
	if !wornCloneAppearanceChanged(role.State, delSaved.State) {
		t.Fatalf("expected wornCloneAppearanceChanged=true after deleting cloned source avatar")
	}
	delSaved.WireID = role.WireID
	bagAfterDel, _ := inventory.ReadBag(delSaved.State)
	for _, av := range bagAfterDel.WornAvatars {
		if av.Slot == 7 && av.CloneTemplate != 0 {
			t.Fatalf("expected deleted clone source to clear CloneTemplate on slot 7, got %d", av.CloneTemplate)
		}
		if av.Slot == 4 && av.CloneTemplate != 101550957 {
			t.Fatalf("unrelated worn clone on slot 4 should retain 101550957, got %d", av.CloneTemplate)
		}
	}

	// 2. Dismantle Space 1 slot 1 (101550957) via CMD 26 -> clears WornAvatars[slot 4].CloneTemplate AND emits NOTI 2 mode-0.
	w := &worldSession{
		account:    accID,
		role:       delSaved,
		characters: charSvc,
		channelCtx: [2]byte{1, 20},
	}
	var dj disjointSession
	// Build exact CMD 26 body: u8 space(1), u16 disassemblerID(0), u8 count(1), u16 slot(1), u32 template(101550957)
	cmd26 := []byte{1, 0, 0, 1, 1, 0}
	cmd26 = binary.LittleEndian.AppendUint32(cmd26, 101550957)
	djPlan, err := dj.handle(wearSvc, w, cmd26, append([]byte{1, 26}, cmd26...))
	if err != nil {
		t.Fatalf("disjoint Space 1 clone source failed: %v", err)
	}
	var sawMode0 bool
	for _, p := range djPlan {
		if p.Kind == 0 && p.ID == 2 && len(p.Payload) > 0 && p.Payload[0] == 0 {
			sawMode0 = true
		}
	}
	if !sawMode0 {
		t.Fatalf("expected CMD 26 dismantling cloned source avatar to emit NOTI 2 mode-0 town_appearance_updated")
	}
	bagAfterDj, _ := inventory.ReadBag(w.role.State)
	if len(bagAfterDj.Avatars) != 0 || bagAfterDj.WornAvatars[0].CloneTemplate != 0 || bagAfterDj.WornAvatars[1].CloneTemplate != 0 {
		t.Fatalf("expected all cleared CloneTemplate=0 so re-acquiring does not resurrect, got avatars=%d worn=%+v", len(bagAfterDj.Avatars), bagAfterDj.WornAvatars)
	}
}

func TestOnlineGMSyncsAwakeningAndQuestFinishEvent392(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "gm_sync.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := st.DevelopmentAccount(ctx, "gm-sync-acct")
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	qc, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	charSvc, err := character.New(st, chars, character.Rules{MaxCharacters: 4, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	qSvc := &quest.Service{
		Store:       st,
		Catalog:     qc,
		Professions: chars,
	}
	var sampleQuestID uint16
	for id := range qc.Quests {
		if id > 0 && id < 65535 {
			sampleQuestID = uint16(id)
			break
		}
	}
	p0 := chars.Professions[0]
	rawRoleState, err := json.Marshal(character.State{
		Level:         100,
		Advancement:   1,
		Awakening:     0,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    map[string]float32{"[hp max]": 500, "[mp max]": 400},
		InitialSkills: p0.InitialSkills,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := st.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "GMSyncUser",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawRoleState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 25

	// Write active events.json and select Event 392 Mission 4 ("完成有限任务!") in DB.
	evPath := filepath.Join(dir, "events.json")
	pol := events.DefaultActive()
	rawPol, _ := json.Marshal(pol)
	if err := os.WriteFile(evPath, rawPol, 0600); err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:                   accID,
		role:                      role,
		level:                     100,
		eventsPath:                evPath,
		channelCtx:                [2]byte{1, 20},
		characters:                charSvc,
		quests:                    qSvc,
		loot:                      &loot.Service{Store: st, BagRules: bagRules, Catalog: catalog.LootCatalog{Source: qc.Source}},
		lastSyncedCompletedQuests: 0,
		lastSyncedCompletedInit:   true,
	}
	stUI := w.loadEventUIState(time.Now())
	stUI.Ev392SelectedMission = 4
	if err := w.saveEventUIState(stUI); err != nil {
		t.Fatal(err)
	}

	// Simulate GM advancing Awakening=2 (without changing level/adv/sp/tp) AND completing 1 quest.
	if _, err := st.ApplyAdminOp(ctx, storage.AdminOpRequest{
		ID:          "gm-awakening-only",
		AccountID:   accID,
		CharacterID: role.ID,
		Operator:    "test",
		Reason:      "advance awakening and complete quest",
		Request:     json.RawMessage(`{"action":"test"}`),
	}, func(atx *storage.AdminTx, cur *storage.Character) (json.RawMessage, json.RawMessage, error) {
		var nextState character.State
		_ = json.Unmarshal(cur.State, &nextState)
		nextState.Awakening = 2
		merged, merr := json.Marshal(nextState)
		if merr != nil {
			return nil, nil, merr
		}
		if err := atx.PutQuest(storage.QuestState{
			ID:            sampleQuestID,
			Status:        "completed",
			Progress:      0,
			ConfigVersion: qc.Source.Checksum,
			ProgressModel: "gm-completed-v1",
		}); err != nil {
			return nil, nil, err
		}
		return merged, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}

	var sent []outboundPacket
	if err := w.syncGrantedBag(accID, role.ID, func(kind byte, id uint16, payload []byte) error {
		sent = append(sent, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}, func(map[string]any) {}); err != nil {
		t.Fatalf("syncGrantedBag failed: %v", err)
	}

	var sawNoti19, sawMode0Awakened, sawEv392 bool
	for _, p := range sent {
		if p.Kind == 0 && p.ID == 19 {
			sawNoti19 = true
		}
		if p.Kind == 0 && p.ID == 2 && len(p.Payload) > 10 && p.Payload[0] == 0 {
			// Verify second_grow byte carries Advancement(1) | (Awakening(2)<<4) = 0x21
			for _, b := range p.Payload {
				if b == 0x21 {
					sawMode0Awakened = true
					break
				}
			}
		}
		if p.Kind == 0 && p.ID == protocol.NotiEv392OneDayPlan && len(p.Payload) >= 6 && p.Payload[1] == 4 && p.Payload[2] == 1 {
			sawEv392 = true
		}
	}
	if !sawNoti19 || !sawMode0Awakened || !sawEv392 {
		t.Fatalf("expected NOTI 19 (%v), awakened NOTI 2 mode-0 (%v), and Event 392 quest finish (%v)", sawNoti19, sawMode0Awakened, sawEv392)
	}
	afterUI := w.loadEventUIState(time.Now())
	if afterUI.Ev392Progress != 1 {
		t.Fatalf("expected Event 392 Mission 4 progress=1 after GM quest complete, got %d", afterUI.Ev392Progress)
	}
}

func TestAdventureCapsuleLevelUpSyncsSkillsQuestsEvent392AndCollection(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	ws, store, acctID := setupAdventureTestEnv(t, 50, 1)

	qc, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	charsCat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	ws.quests = &quest.Service{
		Store:       store,
		Catalog:     qc,
		Professions: charsCat,
	}
	evPath := filepath.Join(t.TempDir(), "events.json")
	rawPol, _ := json.Marshal(events.DefaultActive())
	if err := os.WriteFile(evPath, rawPol, 0600); err != nil {
		t.Fatal(err)
	}
	ws.eventsPath = evPath
	stUI := ws.loadEventUIState(now)
	stUI.Ev392SelectedMission = 1
	if err := ws.saveEventUIState(stUI); err != nil {
		t.Fatal(err)
	}

	st, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	st.GrowthCapsuleExp = adventureCapsuleExpPerUnit * 3
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatal(err)
	}

	rawFrame := []byte("cap-claim-raw-frame-1")
	plan, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAdventureCapsuleClaim, rawFrame, []byte{2}, now)
	if err != nil {
		t.Fatal(err)
	}
	if ws.level <= 50 {
		t.Fatalf("expected level > 50 after capsule claim, got %d", ws.level)
	}

	var sawNoti37, sawNoti19, sawNoti21, sawNoti392, sawNoti1327, sawNoti1331, sawAck bool
	for _, p := range plan {
		switch {
		case p.Kind == 0 && p.ID == 37:
			sawNoti37 = true
		case p.Kind == 0 && p.ID == 19:
			sawNoti19 = true
		case p.Kind == 0 && p.ID == 21:
			sawNoti21 = true
		case p.Kind == 0 && p.ID == protocol.NotiEv392OneDayPlan && len(p.Payload) >= 6 && p.Payload[1] == 1 && p.Payload[2] == 1:
			sawNoti392 = true
		case p.Kind == 0 && p.ID == protocol.NotiAdventureLevelExp:
			sawNoti1327 = true
		case p.Kind == 0 && p.ID == protocol.NotiAdventureOverview:
			sawNoti1331 = true
		case p.Kind == 1 && p.ID == protocol.CmdAdventureCapsuleClaim && len(p.Payload) > 0 && p.Payload[0] == 1:
			sawAck = true
		}
	}
	if !sawNoti37 || !sawNoti19 || !sawNoti21 || !sawNoti392 || !sawNoti1327 || !sawNoti1331 || !sawAck {
		t.Fatalf("missing level-up packets: 37=%v 19=%v 21=%v 392=%v 1327=%v 1331=%v ack=%v",
			sawNoti37, sawNoti19, sawNoti21, sawNoti392, sawNoti1327, sawNoti1331, sawAck)
	}
	afterUI := ws.loadEventUIState(now)
	if afterUI.Ev392Progress != 1 {
		t.Fatalf("expected Event 392 Mission 1 progress=1, got %d", afterUI.Ev392Progress)
	}
	col, _ := buildAdventureCollection(ctx, store, acctID)
	if len(col) == 0 || col[0].Level != uint32(ws.level) {
		t.Fatalf("expected collection level=%d, got %+v", ws.level, col)
	}

	// Exact raw frame replay must not deduct growth capsules twice.
	stBeforeReplay, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if _, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAdventureCapsuleClaim, rawFrame, []byte{2}, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	stAfterReplay, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if stAfterReplay.GrowthCapsuleExp != stBeforeReplay.GrowthCapsuleExp || stAfterReplay.GrowthCapsuleClaimed != stBeforeReplay.GrowthCapsuleClaimed {
		t.Fatalf("capsule replay double-deducted: before=%+v after=%+v", stBeforeReplay, stAfterReplay)
	}
}

func TestClearCardFlipPreservesSafetyLocksNoti251(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "card_lock.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tables, err := loot.Parse(lootCat)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	cardRules, err := loot.LoadCardRules("../../configs/us100/rules.cards.json")
	if err != nil {
		t.Fatal(err)
	}
	equipCat, err := inventory.LoadEquipmentCatalog("../../configs/us100/equipment.generated.json", lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	dungeons, err := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	boss := protocol.DungeonMonster{Entity: 4096, Level: 5, Template: 1001, Rank: 3, Team: 100}
	room := catalog.DungeonRoom{X: 0, Y: 0, Map: 9001, Boss: true}
	run := &dungeon.Session{
		RunID:      "88888888888888888888888888888888",
		StartedAt:  time.Now().Add(-5 * time.Second),
		Definition: dungeons.Dungeons[0],
		Maze:       catalog.DungeonMaze{Start: [2]byte{0, 0}, Boss: [2]byte{0, 0}, Rooms: []catalog.DungeonRoom{room}},
		Room:       room,
		Monsters:   []protocol.DungeonMonster{boss},
		Loaded:     true,
		Dead:       map[uint16]bool{},
		Visited:    map[uint32][]protocol.DungeonMonster{9001: {boss}},
	}
	if err := run.BossCheck(protocol.BossCheckRequest{Actor: 1, Target: boss.Entity}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := run.ConfirmDeath(uint32(boss.Entity), 1, 1); err != nil {
		t.Fatal(err)
	}

	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Equipment: []inventory.BagEquipment{
			{Slot: 15, Template: 100310840, ItemLock: 1},
		},
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":5}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "89", map[string]any{
			"id":             int64(89),
			"account_id":     int64(19),
			"profession":     0,
			"wire_id":        1,
			"config_version": lootCat.Source.Checksum,
			"state":          json.RawMessage(initState),
		})
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(19, 89)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 1

	lootSvc := &loot.Service{
		Store:      store,
		Catalog:    lootCat,
		BagRules:   bagRules,
		Tables:     tables,
		Equipment:  equipCat,
		CardPolicy: &cardRules,
	}
	plan, err := lootSvc.FreezeCards(ctx, role, run, cardRules, 4242)
	if err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:        19,
		role:           role,
		loot:           lootSvc,
		activeDungeon:  run,
		completionSent: true,
		resultSent:     true,
		cardPlan:       &plan,
		cardScrolled:   true,
		cardLayoutSent: true,
	}
	out, err := w.cardPick([]byte{0, 1})
	if err != nil {
		t.Fatal(err)
	}
	idx14, idxAck := -1, -1
	for i, p := range out {
		if p.Kind == 0 && p.ID == 13 {
			t.Fatalf("unexpected NOTI 13 in card flip output; want delta NOTI 14: %+v", out)
		}
		if p.Kind == 0 && p.ID == 14 && idx14 < 0 {
			idx14 = i
		}
		if p.Kind == 1 && p.ID == 71 {
			idxAck = i
		}
	}
	if idx14 < 0 || idxAck <= idx14 {
		t.Fatalf("expected NOTI 14 before ACK 71, got %+v", out)
	}
	got := CompatDecodeSpace0Rows(t, out[idx14].Payload, false)
	if _, touched := got[15]; touched {
		t.Fatalf("NOTI 14 delta should not touch existing locked slot 15: %+v", got)
	}
	if len(plan.Items) > 0 && got[9][0] != plan.Items[0].Template {
		t.Fatalf("expected free card equipment %d in slot 9 of NOTI 14 delta, got %+v", plan.Items[0].Template, got)
	}
	bagAfter, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	var foundLock15 bool
	for _, eq := range bagAfter.Equipment {
		if eq.Slot == 15 {
			foundLock15 = eq.ItemLock == 1
		}
	}
	if !foundLock15 {
		t.Fatalf("expected slot 15 safety lock preserved in bag, got %+v", bagAfter.Equipment)
	}
}

func TestMagicSealUnsealRespectsLockExpiryAndScrollLock(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "ms_lock_compat.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "ms-lock-compat")
	if err != nil {
		t.Fatal(err)
	}

	nowUnix := time.Now().Unix()
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Equipment: []inventory.BagEquipment{
			{Slot: 14, Template: 100310840, ItemLock: 2, UnlockAt: nowUnix - 60},   // expired unlock countdown -> unseal allowed
			{Slot: 15, Template: 100310581},                                        // unlocked equipment
			{Slot: 16, Template: 100320649, ItemLock: 2, UnlockAt: nowUnix + 3600}, // active unlock countdown -> refused
		},
		Items: []inventory.BagItem{
			{Slot: 65, Template: 590001234, Amount: 1, ItemLock: 1}, // safety-locked scroll -> refused
		},
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"advancement":1}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "LockCheck",
		Profession:    0,
		ConfigVersion: "b8c2aa2dc300b42769590bbfe5605fe6b2fd84a8f43e8ea5302fb2bac7ff02d0",
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    acctID,
		role:       role,
		characters: &character.Service{Store: store},
	}
	detRnd := rand.New(rand.NewSource(7)).Intn

	// 1. Active countdown lock (ItemLock=2, UnlockAt in future) must still block unseal.
	reqLocked := make([]byte, 4)
	binary.LittleEndian.PutUint16(reqLocked[0:2], 16)
	binary.LittleEndian.PutUint16(reqLocked[2:4], protocol.MagicSealScrollNone)
	if _, err := w.handleUnsealMagicSealWithRNG(ctx, []byte("ms-active-lock"), reqLocked, detRnd); err == nil || !strings.Contains(err.Error(), "safety-locked equipment") {
		t.Fatalf("expected active countdown safety lock error, got %v", err)
	}

	// 2. Safety-locked unseal scroll must be refused without consuming the scroll.
	reqLockedScroll := make([]byte, 4)
	binary.LittleEndian.PutUint16(reqLockedScroll[0:2], 15)
	binary.LittleEndian.PutUint16(reqLockedScroll[2:4], 65)
	if _, err := w.handleUnsealMagicSealWithRNG(ctx, []byte("ms-locked-scroll"), reqLockedScroll, detRnd); err == nil || !strings.Contains(err.Error(), "safety-locked unseal scroll") {
		t.Fatalf("expected safety-locked scroll error, got %v", err)
	}

	// 3. Expired countdown lock (ItemLock=2, UnlockAt <= now) must allow unseal.
	reqExpired := make([]byte, 4)
	binary.LittleEndian.PutUint16(reqExpired[0:2], 14)
	binary.LittleEndian.PutUint16(reqExpired[2:4], protocol.MagicSealScrollNone)
	pkts, err := w.handleUnsealMagicSealWithRNG(ctx, []byte("ms-expired-lock"), reqExpired, detRnd)
	if err != nil {
		t.Fatalf("expected expired countdown lock to allow unseal, got %v", err)
	}
	if len(pkts) != 1 || pkts[0].ID != 14 {
		t.Fatalf("expected NOTI 14 inventory sync, got %+v", pkts)
	}
}

func CompatDecodeSpace0Rows(t *testing.T, payload []byte, isRestore bool) map[uint16][2]uint32 {
	t.Helper()
	off := 3
	if isRestore {
		off = 5
	}
	if len(payload) < off || payload[0] != 0 {
		t.Fatalf("unexpected Space 0 payload header: len=%d first=%v", len(payload), payload[:min(5, len(payload))])
	}
	cnt := int(binary.LittleEndian.Uint16(payload[off-2 : off]))
	const wireRowSize = 0xb1
	if len(payload) < off+cnt*wireRowSize {
		t.Fatalf("truncated Space 0 payload: len=%d want>=%d", len(payload), off+cnt*wireRowSize)
	}
	out := make(map[uint16][2]uint32, cnt)
	for i := 0; i < cnt; i++ {
		row := payload[off+i*wireRowSize : off+(i+1)*wireRowSize]
		slot := binary.LittleEndian.Uint16(row[0:2])
		tpl := binary.LittleEndian.Uint32(row[2:6])
		amt := binary.LittleEndian.Uint32(row[6:10])
		out[slot] = [2]uint32{tpl, amt}
	}
	return out
}

func TestClearCardFlipPreservesAccountCubeSoulSlots363To374(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "card_cubes.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tables, err := loot.Parse(lootCat)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	cardRules, err := loot.LoadCardRules("../../configs/us100/rules.cards.json")
	if err != nil {
		t.Fatal(err)
	}
	equipCat, err := inventory.LoadEquipmentCatalog("../../configs/us100/equipment.generated.json", lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	dungeons, err := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	boss := protocol.DungeonMonster{Entity: 4096, Level: 5, Template: 1001, Rank: 3, Team: 100}
	room := catalog.DungeonRoom{X: 0, Y: 0, Map: 9001, Boss: true}
	run := &dungeon.Session{
		RunID:      "77777777777777777777777777777777",
		StartedAt:  time.Now().Add(-5 * time.Second),
		Definition: dungeons.Dungeons[0],
		Maze:       catalog.DungeonMaze{Start: [2]byte{0, 0}, Boss: [2]byte{0, 0}, Rooms: []catalog.DungeonRoom{room}},
		Room:       room,
		Monsters:   []protocol.DungeonMonster{boss},
		Loaded:     true,
		Dead:       map[uint16]bool{},
		Visited:    map[uint32][]protocol.DungeonMonster{9001: {boss}},
	}
	if err := run.BossCheck(protocol.BossCheckRequest{Actor: 1, Target: boss.Entity}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := run.ConfirmDeath(uint32(boss.Entity), 1, 1); err != nil {
		t.Fatal(err)
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":5}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		if err := tx.Put("us224_account_materials", "20", map[uint32]uint32{
			inventory.ClearCubeFragmentID: 555,
			inventory.EpicSoulID:          12,
		}); err != nil {
			return err
		}
		return tx.Put("characters", "90", map[string]any{
			"id":             int64(90),
			"account_id":     int64(20),
			"profession":     0,
			"wire_id":        1,
			"config_version": lootCat.Source.Checksum,
			"state":          json.RawMessage(initState),
		})
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(20, 90)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 1
	lootSvc := &loot.Service{
		Store:      store,
		Catalog:    lootCat,
		BagRules:   bagRules,
		Tables:     tables,
		Equipment:  equipCat,
		CardPolicy: &cardRules,
	}
	plan, err := lootSvc.FreezeCards(ctx, role, run, cardRules, 4242)
	if err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:        20,
		role:           role,
		loot:           lootSvc,
		activeDungeon:  run,
		completionSent: true,
		resultSent:     true,
		cardPlan:       &plan,
		cardScrolled:   true,
		cardLayoutSent: true,
	}
	out, err := w.cardPick([]byte{0, 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 2 || out[0].Kind != 0 || out[0].ID != 14 {
		t.Fatalf("expected NOTI 14 first packet, got %+v", out)
	}
	for _, p := range out {
		if p.Kind == 0 && p.ID == 13 {
			t.Fatalf("unexpected NOTI 13 in card flip output; want delta NOTI 14: %+v", out)
		}
	}
	got := CompatDecodeSpace0Rows(t, out[0].Payload, false)
	if _, touched367 := got[367]; touched367 {
		t.Fatalf("NOTI 14 delta should not emit untouched slot 367: %+v", got)
	}
	if _, touched374 := got[374]; touched374 {
		t.Fatalf("NOTI 14 delta should not emit untouched slot 374: %+v", got)
	}
	if len(plan.Items) > 0 && got[9][0] != plan.Items[0].Template {
		t.Fatalf("card flip NOTI 14 slot 9=%v, want tpl=%d", got[9], plan.Items[0].Template)
	}
	mats, err := store.AccountMaterials(20)
	if err != nil {
		t.Fatal(err)
	}
	if mats[inventory.ClearCubeFragmentID] != 555 || mats[inventory.EpicSoulID] != 12 {
		t.Fatalf("account materials changed unexpectedly: %+v", mats)
	}
}

func TestNPCShopBuySellBuybackWithAccountCubesAndSouls(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "npc_cubes.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "shop-cube-tester")
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    50000,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "CubeBuyer",
		Profession:    0,
		ConfigVersion: lootCat.Source.Checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 1
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("us224_account_materials", fmt.Sprintf("%d", acctID), map[uint32]uint32{
			inventory.EpicSoulID:          3,
			inventory.ClearCubeFragmentID: 10,
		})
	}); err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    acctID,
		role:       role,
		level:      100,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Store: store, Catalog: lootCat, BagRules: rules},
	}
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)

	// 1. Buy item 10309021 from NPC 618 Shop 100000012 costing 1x Epic Soul (10158124) out of AccountMaterials.
	buyPkts, code, err := w.handleNPCShopBuy(ctx, nil, []byte("buy-cost-epicsoul-1"), makeNPCBuyCMD(10309021, 1, 100000012, 618, 0), now)
	if err != nil || code != 0 {
		t.Fatalf("buy costing Epic Soul failed: code=%d err=%v", code, err)
	}
	mats, _ := store.AccountMaterials(acctID)
	if mats[inventory.EpicSoulID] != 2 {
		t.Fatalf("expected Epic Soul decremented 3->2, got %d", mats[inventory.EpicSoulID])
	}
	var sawSlot374AfterBuy bool
	for _, p := range buyPkts {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == 0 {
			rows := CompatDecodeSpace0Rows(t, p.Payload, false)
			if rows[374] == [2]uint32{inventory.EpicSoulID, 2} {
				sawSlot374AfterBuy = true
			}
		}
	}
	if !sawSlot374AfterBuy {
		t.Fatalf("expected NOTI 14 updating slot 374 to EpicSoul qty=2")
	}

	// 2. Buy Black Cube (3033) from Seria (NPC 2, Shop 15) costing 5x Clear Cube (3037).
	buyCubePkts, code, err := w.handleNPCShopBuy(ctx, nil, []byte("buy-blackcube-3033"), makeNPCBuyCMD(3033, 1, 15, 2, 0), now)
	if err != nil || code != 0 {
		t.Fatalf("buy Black Cube failed: code=%d err=%v", code, err)
	}
	mats, _ = store.AccountMaterials(acctID)
	if mats[inventory.ClearCubeFragmentID] != 5 || mats[inventory.BlackCubeFragmentID] != 1 {
		t.Fatalf("unexpected mats after cube exchange: %+v", mats)
	}
	var saw363, saw367 bool
	for _, p := range buyCubePkts {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == 0 {
			rows := CompatDecodeSpace0Rows(t, p.Payload, false)
			saw363 = rows[363] == [2]uint32{inventory.BlackCubeFragmentID, 1}
			saw367 = rows[367] == [2]uint32{inventory.ClearCubeFragmentID, 5}
		}
	}
	if !saw363 || !saw367 {
		t.Fatalf("expected NOTI 14 syncing slot 363 (%v) and slot 367 (%v)", saw363, saw367)
	}

	// 3. Sell 1 Clear Cube from fixed slot 367, then Buyback into fixed slot 367.
	sellPkts, code, err := w.handleNPCShopSell(ctx, nil, []byte("sell-slot-367"), makeNPCSellCMD(2, 15, []protocol.NPCShopSellItem{{Space: 0, Slot: 367, Amount: 1}}), now)
	if err != nil || code != 0 {
		t.Fatalf("sell slot 367 failed: code=%d err=%v", code, err)
	}
	mats, _ = store.AccountMaterials(acctID)
	if mats[inventory.ClearCubeFragmentID] != 4 {
		t.Fatalf("expected Clear Cube 5->4 after sell, got %d", mats[inventory.ClearCubeFragmentID])
	}
	var saw367Sell bool
	for _, p := range sellPkts {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == 0 {
			rows := CompatDecodeSpace0Rows(t, p.Payload, false)
			saw367Sell = rows[367] == [2]uint32{inventory.ClearCubeFragmentID, 4}
		}
	}
	if !saw367Sell {
		t.Fatalf("expected NOTI 14 updating slot 367=4 after sell")
	}

	bbReq := make([]byte, 5)
	bbReq[0] = 0
	binary.LittleEndian.PutUint32(bbReq[1:5], 2)
	bbPkts, code, err := w.handleNPCShopBuyback(ctx, []byte("buyback-slot-367"), bbReq)
	if err != nil || code != 0 {
		t.Fatalf("buyback slot 367 failed: code=%d err=%v", code, err)
	}
	mats, _ = store.AccountMaterials(acctID)
	if mats[inventory.ClearCubeFragmentID] != 5 {
		t.Fatalf("expected Clear Cube 4->5 after buyback, got %d", mats[inventory.ClearCubeFragmentID])
	}
	var saw367Buyback bool
	for _, p := range bbPkts {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == 0 {
			rows := CompatDecodeSpace0Rows(t, p.Payload, false)
			saw367Buyback = rows[367] == [2]uint32{inventory.ClearCubeFragmentID, 5}
		}
	}
	if !saw367Buyback {
		t.Fatalf("expected NOTI 14 updating slot 367=5 after buyback")
	}
}

func TestQuestTurnInConsumesAccountCubeFragments(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "quest_cubes.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "quest-cube-tester")
	if err != nil {
		t.Fatal(err)
	}
	qc, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progRules, err := progression.LoadRules("../../configs/us100/rules.experience.json")
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog("../../configs/us100/equipment.generated.json", lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	invAwarder := &inventory.Awarder{Catalog: lootCat, Rules: bagRules, Equipment: eqCat}
	charSvc, err := character.New(store, chars, character.Rules{MaxCharacters: 4, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	qSvc := &quest.Service{
		Store:       store,
		Catalog:     qc,
		Professions: chars,
		Progression: &character.ProgressionService{Store: store, Catalog: progCat, Professions: chars, Rules: progRules},
		Inventory:   invAwarder,
	}
	p0 := chars.Professions[0]
	rawState, err := inventory.SaveBag(mustMarshalJSON(t, character.State{
		Level:         100,
		Experience:    progCat.Thresholds[98],
		Advancement:   1,
		Awakening:     2,
		SourcePath:    p0.Path,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "CubeQuester",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 12
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		if err := tx.Put("us224_account_materials", fmt.Sprintf("%d", acctID), map[uint32]uint32{
			inventory.ClearCubeFragmentID: 150,
		}); err != nil {
			return err
		}
		// Seed quest 3209 (requires 100 Clear Cube Fragments 3037) directly as accepted to avoid unrelated prerequisite chains.
		return tx.Put("character_quests", fmt.Sprintf("%d/3209", role.ID), map[string]any{
			"character_id":   role.ID,
			"quest_id":       3209,
			"status":         "accepted",
			"progress":       1,
			"config_version": qc.Source.Checksum,
			"progress_model": quest.CollectItems,
		})
	}); err != nil {
		t.Fatal(err)
	}
	changed, err := qSvc.RefreshLedger(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 1 || changed[0] != 3209 {
		t.Fatalf("expected RefreshLedger to mark quest 3209 ready from AccountMaterials, got %v", changed)
	}
	w := &worldSession{
		account:    acctID,
		role:       role,
		level:      100,
		characters: charSvc,
		quests:     qSvc,
	}
	plan, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 3209, Option: 1, RewardSelection: 65535})
	if err != nil {
		t.Fatalf("finishQuest 3209 failed: %v", err)
	}
	mats, _ := store.AccountMaterials(acctID)
	if mats[inventory.ClearCubeFragmentID] != 50 {
		t.Fatalf("expected Clear Cube 150->50 after quest turn-in, got %d", mats[inventory.ClearCubeFragmentID])
	}
	var sawNoti13Slot367 bool
	for _, p := range plan {
		if p.Kind == 0 && p.ID == 13 && len(p.Payload) > 0 && p.Payload[0] == 0 {
			rows := CompatDecodeSpace0Rows(t, p.Payload, true)
			sawNoti13Slot367 = rows[367] == [2]uint32{inventory.ClearCubeFragmentID, 50}
		}
	}
	if !sawNoti13Slot367 {
		t.Fatalf("expected quest NOTI 13 with slot 367 updated to qty=50")
	}
}

func TestAdventureShopLegendarySoulAndReplayIdempotency(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)

	st, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	st.ClubLevel = 20
	st.AdventureCoins = 1000
	if err := saveAdventureClub(store, acctID, st); err != nil {
		t.Fatal(err)
	}

	buyReq := make([]byte, 9)
	buyReq[0] = adventureCoinShopIdx
	binary.LittleEndian.PutUint32(buyReq[1:5], inventory.LegendarySoulID)
	binary.LittleEndian.PutUint32(buyReq[5:9], 1)
	plan, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAdventureShopBuy, []byte("adv-buy-soul-1"), buyReq, now)
	if err != nil {
		t.Fatal(err)
	}
	mats, _ := store.AccountMaterials(acctID)
	if mats[inventory.LegendarySoulID] != 1 {
		t.Fatalf("expected LegendarySoul in AccountMaterials=1, got %+v", mats)
	}
	bag, _ := inventory.ReadBag(ws.role.State)
	for _, it := range bag.Items {
		if inventory.IsAccountCubeOrSoul(it.Template) {
			t.Fatalf("cube/soul must not be left in bag.Items: %+v", it)
		}
	}
	var sawSlot373 bool
	for _, p := range plan {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == 0 {
			rows := CompatDecodeSpace0Rows(t, p.Payload, false)
			sawSlot373 = rows[373] == [2]uint32{inventory.LegendarySoulID, 1}
		}
	}
	if !sawSlot373 {
		t.Fatalf("expected adventure shop NOTI 14 with slot 373 LegendarySoul=1")
	}

	// Replay guard on CmdAradAdventureBattleClaim (requires an active battle from CMD 1793).
	startReq := make([]byte, 12)
	binary.LittleEndian.PutUint32(startReq[0:4], 1)
	binary.LittleEndian.PutUint32(startReq[4:8], 1)
	if _, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureBattleStart, []byte("arad-battle-start-raw-1"), startReq, now); err != nil {
		t.Fatal(err)
	}
	beforeReplay, _, _ := loadAdventureClub(ctx, store, acctID, now)
	rawClaim := []byte("arad-battle-claim-raw-1")
	if _, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureBattleClaim, rawClaim, nil, now); err != nil {
		t.Fatal(err)
	}
	afterFirst, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if afterFirst.AdventureCoins != beforeReplay.AdventureCoins+aradAdventureBattleCoins {
		t.Fatalf("first claim coins=%d, want %d", afterFirst.AdventureCoins, beforeReplay.AdventureCoins+aradAdventureBattleCoins)
	}
	if _, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureBattleClaim, rawClaim, nil, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	afterSecond, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if afterSecond.AdventureCoins != afterFirst.AdventureCoins {
		t.Fatalf("replayed battle claim doubled coins: %d -> %d", afterFirst.AdventureCoins, afterSecond.AdventureCoins)
	}
}

func TestOnlineGMGrantCubeSoulMigratesToSlot363To374(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "gm_cubes.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "gm-cube-tester")
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	prevState, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "GMCubeUser",
		Profession:    0,
		ConfigVersion: lootCat.Source.Checksum,
		State:         prevState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an offline/launcher grant writing EpicSoulID into bag.Items slot 121.
	grantedState, err := inventory.SaveBag(role.State, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 121, Template: inventory.EpicSoulID, Amount: 4}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", fmt.Sprintf("%d", role.ID), map[string]any{
			"id":             role.ID,
			"account_id":     acctID,
			"name":           role.Name,
			"profession":     role.Profession,
			"wire_id":        role.WireID,
			"config_version": role.ConfigVersion,
			"state":          json.RawMessage(grantedState),
		})
	}); err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account: acctID,
		role:    role,
		loot:    &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
	}
	var sent []outboundPacket
	if err := w.syncGrantedBag(acctID, role.ID, func(kind byte, id uint16, payload []byte) error {
		sent = append(sent, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}, func(map[string]any) {}); err != nil {
		t.Fatalf("syncGrantedBag failed: %v", err)
	}
	mats, _ := store.AccountMaterials(acctID)
	if mats[inventory.EpicSoulID] != 4 {
		t.Fatalf("expected EpicSoul migrated to AccountMaterials=4, got %+v", mats)
	}
	var sawSlot374 bool
	for _, p := range sent {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == 0 {
			rows := CompatDecodeSpace0Rows(t, p.Payload, false)
			if _, leaked := rows[121]; leaked {
				t.Fatalf("gm sync leaked ordinary bag slot 121 instead of migrating to 374")
			}
			sawSlot374 = rows[374] == [2]uint32{inventory.EpicSoulID, 4}
		}
	}
	if !sawSlot374 {
		t.Fatalf("expected gm NOTI 14 with slot 374 EpicSoul=4")
	}
}

func mustMarshalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func compatDecodeSpace2ARows(t *testing.T, payload []byte) map[uint16][2]uint32 {
	t.Helper()
	if len(payload) < 3 || payload[0] != 0x2a {
		t.Fatalf("unexpected Space 0x2a payload header: len=%d", len(payload))
	}
	count := int(binary.LittleEndian.Uint16(payload[1:3]))
	if len(payload) != 3+count*0xb1 {
		t.Fatalf("Space 0x2a payload len=%d count=%d want=%d", len(payload), count, 3+count*0xb1)
	}
	out := make(map[uint16][2]uint32, count)
	for i := 0; i < count; i++ {
		row := payload[3+i*0xb1 : 3+(i+1)*0xb1]
		slot := binary.LittleEndian.Uint16(row[0:2])
		tpl := binary.LittleEndian.Uint32(row[2:6])
		amt := binary.LittleEndian.Uint32(row[6:10])
		out[slot] = [2]uint32{tpl, amt}
	}
	return out
}

func TestAradMercenarySummonReplayDoesNotDoubleGrant(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 16, 10, 0, 0, time.UTC)
	ws, store, acctID := setupAdventureTestEnv(t, 100, 1)

	const ticketTpl uint32 = 10316892
	seededState, err := inventory.SaveBag(ws.role.State, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 121, Template: ticketTpl, Amount: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", fmt.Sprintf("%d", ws.role.ID), map[string]any{
			"id":             ws.role.ID,
			"account_id":     acctID,
			"name":           ws.role.Name,
			"profession":     ws.role.Profession,
			"wire_id":        ws.role.WireID,
			"config_version": ws.role.ConfigVersion,
			"state":          json.RawMessage(seededState),
		})
	}); err != nil {
		t.Fatal(err)
	}
	ws.role.State = seededState

	var req [8]byte
	binary.LittleEndian.PutUint32(req[0:4], protocol.AradMercSummonRuby1)
	rawFrame := []byte("arad-summon-ruby1-replay-frame")

	plan1, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureAction1, rawFrame, req[:], now)
	if err != nil {
		t.Fatalf("first summon failed: %v", err)
	}
	if len(plan1) == 0 || plan1[len(plan1)-1].Kind != 1 || plan1[len(plan1)-1].ID != protocol.CmdAradAdventureAction1 || plan1[len(plan1)-1].Payload[0] != 1 {
		t.Fatalf("expected CMD 1801 success ACK on first summon, got %+v", plan1)
	}
	after1Acct2A, _ := store.AccountSpace2A(acctID)
	if got := after1Acct2A[ticketTpl]; got != 1 {
		t.Fatalf("first summon remaining tickets=%d, want 1", got)
	}
	st1, _, err := loadAdventureClub(ctx, store, acctID, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(st1.AradMercs) != 1 {
		t.Fatalf("expected 1 merc after first single summon, got %d", len(st1.AradMercs))
	}

	// Replay the identical rawFrame: must NOT consume another ticket, grant another merc/capsule, or increment state.
	plan2, meta2, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureAction1, rawFrame, req[:], now.Add(time.Second))
	if err != nil {
		t.Fatalf("replayed summon failed: %v", err)
	}
	if replayed, _ := meta2["replayed"].(bool); !replayed {
		t.Fatalf("expected replayed=true metadata, got %+v", meta2)
	}
	if len(plan2) == 0 || plan2[len(plan2)-1].ID != protocol.CmdAradAdventureAction1 {
		t.Fatalf("expected sync + ACK on replay, got %+v", plan2)
	}
	st2, _, _ := loadAdventureClub(ctx, store, acctID, now)
	if len(st2.AradMercs) != len(st1.AradMercs) || st2.AradGrowCapsules != st1.AradGrowCapsules {
		t.Fatalf("replayed CMD 1801 mutated adventure state: before=%+v after=%+v", st1, st2)
	}
	after2Acct2A, _ := store.AccountSpace2A(acctID)
	if got := after2Acct2A[ticketTpl]; got != 1 {
		t.Fatalf("replayed CMD 1801 mutated ticket count: %d != 1", got)
	}
}

func TestSpace2AAdventureTicketClearOnDeleteAndNPCShopSell(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "space2a_clear.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "space2a-tester")
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}

	// Plain danjiSpaceUpdatePayload keeps DANJI/Capsule compact (2 rows).
	compact, err := danjiSpaceUpdatePayload(inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	const wireRowSize = 0xb1
	if len(compact) != 3+2*wireRowSize {
		t.Fatalf("danjiSpaceUpdatePayload empty len=%d want=%d", len(compact), 3+2*wireRowSize)
	}

	// Ticket 10316892 maps to aradAdventureSpace2AItems[3] -> Space 0x2a slot 5;
	// danjiSpaceUpdatePayloadFor explicitly emits EmptySlotItem for touched slot 5 when 0.
	const ticketTpl uint32 = 10316892
	const ticketSlot uint16 = 5
	clearedPayload, err := danjiSpaceUpdatePayloadFor(inventory.Bag{Version: "ordinary-bag-v1"}, ticketTpl)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := compatDecodeSpace2ARows(t, clearedPayload)[ticketSlot]; !ok || r != [2]uint32{0xffffffff, 0} {
		t.Fatalf("expected danjiSpaceUpdatePayloadFor to clear Space 0x2a slot %d, got ok=%v row=%+v", ticketSlot, ok, r)
	}

	// Deleting a Space 0-backed Space 0x2a mirror item (Event 4189 Capsule Coin -> slot 1)
	// emits delete_space2a_updated clearing Space 0x2a slot 1.
	const coinSlot uint16 = 1
	state1, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 121, Template: ev4189CoinItem, Amount: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "TicketCleaner",
		Profession:    0,
		ConfigVersion: lootCat.Source.Checksum,
		State:         state1,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 7

	// Encode CMD 18 delete for space=0, entry(field1 deleteType=0, field2 slot=121/0x79, field4 count=1).
	pb := []byte{0x10, 0x00, 0x1a, 0x06, 0x08, 0x00, 0x10, 0x79, 0x20, 0x01}
	delReq := make([]byte, 16)
	binary.LittleEndian.PutUint32(delReq[0:4], uint32(len(pb)))
	copy(delReq[4:], pb)
	saved, plan, _, code, err := deleteInventoryItems(ctx, store, acctID, role, []byte("del-ticket-raw"), delReq)
	if err != nil || code != 0 {
		t.Fatalf("deleteInventoryItems failed: code=%d err=%v", code, err)
	}
	var clearedSlot1 bool
	for _, p := range plan {
		if p.Name == "delete_space2a_updated" && p.Kind == 0 && p.ID == 14 {
			rows := compatDecodeSpace2ARows(t, p.Payload)
			if r, ok := rows[coinSlot]; ok && r == [2]uint32{0xffffffff, 0} {
				clearedSlot1 = true
			}
		}
	}
	if !clearedSlot1 {
		t.Fatalf("expected delete_space2a_updated to emit EmptySlotItem for Space 0x2a slot %d", coinSlot)
	}
	_ = saved
}

func TestQuestTPRewardEmitsNoti19SkillSync(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "quest_tp.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "quest-tp-tester")
	if err != nil {
		t.Fatal(err)
	}
	qc, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progRules, err := progression.LoadRules("../../configs/us100/rules.experience.json")
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	charSvc, err := character.New(store, chars, character.Rules{MaxCharacters: 4, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	qSvc := &quest.Service{
		Store:       store,
		Catalog:     qc,
		Professions: chars,
		Progression: &character.ProgressionService{Store: store, Catalog: progCat, Professions: chars, Rules: progRules},
		Inventory:   &inventory.Awarder{Catalog: lootCat, Rules: bagRules},
	}
	p0 := chars.Professions[0]
	rawState, err := inventory.SaveBag(mustMarshalJSON(t, character.State{
		Level:         100,
		Experience:    progCat.Thresholds[98],
		Advancement:   1,
		Awakening:     1,
		SourcePath:    p0.Path,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "TPQuester",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 21
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/2674", role.ID), map[string]any{
			"character_id":   role.ID,
			"quest_id":       2674,
			"status":         "accepted",
			"progress":       0,
			"config_version": qc.Source.Checksum,
			"progress_model": quest.ClientGatedObjective,
		})
	}); err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    acctID,
		role:       role,
		level:      100,
		characters: charSvc,
		quests:     qSvc,
	}
	plan, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 2674, Option: 1, RewardSelection: 65535})
	if err != nil {
		t.Fatalf("finishQuest 2674 failed: %v", err)
	}
	var sawNoti19 bool
	for _, p := range plan {
		if p.Kind == 0 && p.ID == 19 && len(p.Payload) > 0 {
			sawNoti19 = true
		}
	}
	if !sawNoti19 {
		t.Fatalf("expected TP quest 2674 finish to emit NOTI 19 skill sync")
	}
	var st character.State
	if err := json.Unmarshal(w.role.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.TechniquePoints != [2]uint16{2, 2} {
		t.Fatalf("expected TP=[2 2], got %v", st.TechniquePoints)
	}
}

func TestOnlineGMStateChangeEmitsStatusRecalcAndFame(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "gm_status.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "gm-status-tester")
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progRules, err := progression.LoadRules("../../configs/us100/rules.experience.json")
	if err != nil {
		t.Fatal(err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog("../../configs/us100/equipment.generated.json", chars.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	charSvc, err := character.New(store, chars, character.Rules{MaxCharacters: 4, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	charSvc.Equipment = eqCat
	p0 := chars.Professions[0]
	prevRaw, err := inventory.SaveBag(mustMarshalJSON(t, character.State{
		Level:         50,
		Experience:    progCat.Thresholds[48],
		Advancement:   1,
		Awakening:     0,
		SourcePath:    p0.Path,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}), inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 121, Template: 10316361, Amount: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "GMStatusUser",
		Profession:    0,
		ConfigVersion: chars.Source.Checksum,
		State:         prevRaw,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 33

	// Mutate persisted role in DB: downgrade level 50->40, bump awakening 0->1, and consume the 10316361 ruby.
	nextRaw, err := inventory.SaveBag(mustMarshalJSON(t, character.State{
		Level:         40,
		Experience:    progCat.Thresholds[38],
		Advancement:   1,
		Awakening:     1,
		SourcePath:    p0.Path,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", fmt.Sprintf("%d", role.ID), map[string]any{
			"id":             role.ID,
			"account_id":     acctID,
			"name":           role.Name,
			"profession":     role.Profession,
			"wire_id":        role.WireID,
			"config_version": role.ConfigVersion,
			"state":          json.RawMessage(nextRaw),
		})
	}); err != nil {
		t.Fatal(err)
	}

	w := &worldSession{
		account:     acctID,
		role:        role,
		level:       50,
		characters:  charSvc,
		loot:        &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
		progression: &character.ProgressionService{Store: store, Catalog: progCat, Professions: chars, Rules: progRules},
	}
	var sent []outboundPacket
	if err := w.syncGrantedBag(acctID, role.ID, func(kind byte, id uint16, payload []byte) error {
		sent = append(sent, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}, func(map[string]any) {}); err != nil {
		t.Fatalf("syncGrantedBag failed: %v", err)
	}

	var sawNoti2Mode1, sawNoti33, sawFame, sawSpace2ASlot2Clear bool
	for _, p := range sent {
		switch {
		case p.Kind == 0 && p.ID == 2 && len(p.Payload) > 0 && p.Payload[0] == 1:
			sawNoti2Mode1 = true
		case p.Kind == 0 && p.ID == protocol.NotiBasePercentStatusRefresh:
			sawNoti33 = true
		case p.Kind == 0 && p.ID == protocol.AdventurerFameNotiID:
			sawFame = true
		case p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == 0x2a:
			rows := compatDecodeSpace2ARows(t, p.Payload)
			if r, ok := rows[2]; ok && r == [2]uint32{0xffffffff, 0} {
				sawSpace2ASlot2Clear = true
			}
		}
	}
	if !sawNoti2Mode1 || !sawNoti33 || !sawFame || !sawSpace2ASlot2Clear {
		t.Fatalf("missing GM sync packets: noti2_mode1=%v noti33=%v fame=%v space2a_slot2_clear=%v", sawNoti2Mode1, sawNoti33, sawFame, sawSpace2ASlot2Clear)
	}
}

func TestAradAdventureSyncIncludesNoti1881Regions(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 20, 10, 0, 0, time.UTC)
	ws, _, _ := setupAdventureTestEnv(t, 100, 1)

	plan, _, err := ws.handleAdventureCommandWithRaw(ctx, protocol.CmdAradAdventureSync, nil, nil, now)
	if err != nil {
		t.Fatalf("CmdAradAdventureSync failed: %v", err)
	}
	regIdx, boardIdx, mercListIdx := -1, -1, -1
	for i, p := range plan {
		switch p.ID {
		case protocol.NotiAradAdventureRegions:
			regIdx = i
		case protocol.NotiAradAdventureBoard:
			boardIdx = i
		case protocol.NotiAradAdventureMercList:
			mercListIdx = i
		}
	}
	if regIdx < 0 || boardIdx < 0 || mercListIdx < 0 || regIdx >= boardIdx || regIdx >= mercListIdx {
		t.Fatalf("expected NOTI 1881 before NOTI 1969/1882 in CmdAradAdventureSync, got reg=%d board=%d list=%d", regIdx, boardIdx, mercListIdx)
	}
}

func TestRefreshLedgerSkipsHiddenEventQuest(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "event_quest_skip.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "event-quest-tester")
	if err != nil {
		t.Fatal(err)
	}
	qc, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	qSvc := &quest.Service{Store: store, Catalog: qc, Professions: chars}
	var evQuestID uint32
	var evModel string
	idx := qSvc.Index()
	for _, id := range idx.Ordered {
		en := idx.Entries[id]
		if en != nil && en.Implemented && en.Unverified == "[event]" {
			evQuestID = id
			evModel = en.Model
			break
		}
	}
	if evQuestID == 0 {
		t.Fatal("no implemented [event] quest found in catalog")
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "EventSkipper",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         json.RawMessage(`{"level":100}`),
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, evQuestID), map[string]any{
			"character_id":   role.ID,
			"quest_id":       evQuestID,
			"status":         "accepted",
			"progress":       1,
			"config_version": qc.Source.Checksum,
			"progress_model": evModel,
		})
	}); err != nil {
		t.Fatal(err)
	}
	changed, err := qSvc.RefreshLedger(ctx, role)
	if err != nil {
		t.Fatalf("RefreshLedger errored on [event] quest %d: %v", evQuestID, err)
	}
	for _, cid := range changed {
		if uint32(cid) == evQuestID {
			t.Fatalf("expected RefreshLedger to skip [event] quest %d, got changed=%v", evQuestID, changed)
		}
	}
	active, err := qSvc.Active(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 0 {
		t.Fatalf("expected Active() to hide [event] quest %d, got %+v", evQuestID, active)
	}
}

func TestMainDispatchCommandsAlwaysRetainBody(t *testing.T) {
	protoConsts := map[string]uint16{}
	protoFiles, err := filepath.Glob(filepath.Join("..", "..", "internal", "game", "protocol", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, pf := range protoFiles {
		file, err := parser.ParseFile(fset, pf, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", pf, err)
		}
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
					continue
				}
				if bl, ok := vs.Values[0].(*ast.BasicLit); ok && bl.Kind == token.INT {
					if v, perr := strconv.ParseUint(bl.Value, 0, 16); perr == nil {
						protoConsts[vs.Names[0].Name] = uint16(v)
					}
				}
			}
		}
	}

	mainFile, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	resolveCmd := func(expr ast.Expr) (uint16, bool) {
		switch e := expr.(type) {
		case *ast.BasicLit:
			if e.Kind == token.INT {
				v, err := strconv.ParseUint(e.Value, 0, 16)
				return uint16(v), err == nil
			}
		case *ast.SelectorExpr:
			if x, ok := e.X.(*ast.Ident); ok && x.Name == "protocol" {
				v, ok := protoConsts[e.Sel.Name]
				return v, ok
			}
		}
		return 0, false
	}
	isFrameID := func(expr ast.Expr) bool {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "ID" {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		return ok && id.Name == "frame"
	}

	handled := map[uint16]string{}
	ast.Inspect(mainFile, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.BinaryExpr:
			if stmt.Op != token.EQL {
				return true
			}
			var valExpr ast.Expr
			if isFrameID(stmt.X) {
				valExpr = stmt.Y
			} else if isFrameID(stmt.Y) {
				valExpr = stmt.X
			}
			if valExpr != nil {
				if id, ok := resolveCmd(valExpr); ok {
					handled[id] = fmt.Sprintf("line %d", fset.Position(stmt.Pos()).Line)
				}
			}
		case *ast.SwitchStmt:
			if !isFrameID(stmt.Tag) || stmt.Body == nil {
				return true
			}
			for _, bs := range stmt.Body.List {
				cc, ok := bs.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, expr := range cc.List {
					if id, ok := resolveCmd(expr); ok {
						handled[id] = fmt.Sprintf("switch line %d", fset.Position(expr.Pos()).Line)
					}
				}
			}
		}
		return true
	})

	if len(handled) == 0 {
		t.Fatal("failed to extract any dispatched frame.ID commands from main.go")
	}
	retainDirect := func(id uint16) bool {
		switch id {
		case 439, 2065, 160, 27, 510, 64, 197, 2052, 20,
			protocol.CmdDeleteItem, protocol.CmdExpandInventory, protocol.CmdUseLevelUpTicket, protocol.CmdUseIncreaseStatus:
			return true
		}
		return isAdventureCommand(id) || protocol.IsAuctionCommand(id) || townAuctionMailboxCommand(id)
	}
	for id, where := range handled {
		if !observedGameRequest(id) && !retainDirect(id) {
			t.Errorf("command %d handled in main.go (%s) is missing from request_scope.go / shouldRetain", id, where)
		}
	}
}
