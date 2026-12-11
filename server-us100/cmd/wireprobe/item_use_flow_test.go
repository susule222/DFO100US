package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func setupItemUseTestWorld(t *testing.T, startLevel byte, items []inventory.BagItem) *worldSession {
	t.Helper()
	ctx := context.Background()
	prof, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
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
	learn, err := character.LoadLearningCatalog("../../configs/us100/skills.generated.json", prof.Source.Checksum)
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
	boosters, err := catalog.LoadBoosters("../../configs/us100/boosters.generated.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "itemuse.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	fatigueSvc := &character.FatigueService{
		Store: store,
		Rules: character.FatigueRules{
			DailyLimit: 156,
			RoomCost:   1,
			Timezone:   "UTC",
			ResetHour:  6,
			Source:     "us100-test",
		},
		Location: time.UTC,
	}
	accID, err := store.DevelopmentAccount(ctx, "item_use_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	var startExp uint64
	if startLevel > 1 {
		startExp = progCat.Thresholds[int(startLevel)-2] + 1000
	}
	st := character.State{
		Level:         startLevel,
		Experience:    startExp,
		Advancement:   5,
		SkillPoints:   [2]uint16{100, 100},
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = inventory.SaveBag(raw, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   items,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "UseTester",
		Profession:    0,
		ConfigVersion: prof.Source.Checksum,
		State:         raw,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10
	return &worldSession{
		account: accID,
		role:    role,
		level:   startLevel,
		characters: &character.Service{
			Store:    store,
			Catalog:  prof,
			Learning: learn,
			V224:     true,
		},
		progression: &character.ProgressionService{
			Store:       store,
			Catalog:     progCat,
			Professions: prof,
			Rules:       progRules,
		},
		fatigue: fatigueSvc,
		loot: &loot.Service{
			Store:    store,
			Catalog:  lootCat,
			BagRules: bagRules,
			Boosters: boosters,
		},
	}
}

func TestUseIncreaseStatus50062068ExpPercent(t *testing.T) {
	w := setupItemUseTestWorld(t, 48, []inventory.BagItem{
		{Slot: 82, Template: 50062068, Amount: 5},
	})
	thresholds := w.progression.Catalog.Thresholds
	lv48Span := thresholds[48-1] - thresholds[48-2]
	wantGain1 := (lv48Span * 10) / 100

	var stBefore character.State
	if err := json.Unmarshal(w.role.State, &stBefore); err != nil {
		t.Fatal(err)
	}

	// Single right-click: slot 82, count 1 padded to 16 bytes (matching client wire capture).
	p1 := make([]byte, 16)
	binary.LittleEndian.PutUint16(p1[0:2], 82)
	p1[2] = 1
	plan, err := w.useIncreaseStatusItem(p1, []byte("cmd30-single"))
	if err != nil {
		t.Fatalf("useIncreaseStatusItem single failed: %v", err)
	}
	var stAfter1 character.State
	if err := json.Unmarshal(w.role.State, &stAfter1); err != nil {
		t.Fatal(err)
	}
	if stAfter1.Experience != stBefore.Experience+wantGain1 {
		t.Fatalf("exp=%d, want %d", stAfter1.Experience, stBefore.Experience+wantGain1)
	}
	bag1, _ := inventory.ReadBag(w.role.State)
	if len(bag1.Items) != 1 || bag1.Items[0].Amount != 4 {
		t.Fatalf("expected 4 remaining in bag, got %+v", bag1.Items)
	}
	var sawAck, sawInv, sawExp bool
	for _, pkt := range plan {
		switch {
		case pkt.Kind == 1 && pkt.ID == protocol.CmdUseIncreaseStatus:
			sawAck = true
			if len(pkt.Payload) != 24 {
				t.Fatalf("ACK 30 len=%d, want 24 (%x)", len(pkt.Payload), pkt.Payload)
			}
			if pkt.Payload[0] != 1 || binary.LittleEndian.Uint16(pkt.Payload[1:3]) != 82 || pkt.Payload[3] != protocol.IncreaseStatusTypeExp {
				t.Fatalf("unexpected ACK 30 header: %x", pkt.Payload)
			}
			if gotGain := binary.LittleEndian.Uint32(pkt.Payload[4:8]); uint64(gotGain) != wantGain1 {
				t.Fatalf("ACK 30 expGain=%d, want %d", gotGain, wantGain1)
			}
			if gotLv := binary.LittleEndian.Uint32(pkt.Payload[12:16]); gotLv != uint32(stAfter1.Level) {
				t.Fatalf("ACK 30 newLevel=%d, want %d", gotLv, stAfter1.Level)
			}
			if gotTot := binary.LittleEndian.Uint64(pkt.Payload[16:24]); gotTot != stAfter1.Experience {
				t.Fatalf("ACK 30 newTotalExp=%d, want %d", gotTot, stAfter1.Experience)
			}
		case pkt.Kind == 0 && pkt.ID == 14:
			sawInv = true
		case pkt.Kind == 0 && pkt.ID == 37:
			sawExp = true
		}
	}
	if !sawAck || !sawInv || !sawExp {
		t.Fatalf("missing packets: ack=%v inv=%v exp=%v", sawAck, sawInv, sawExp)
	}

	// Now grant Lv48 -> Lv50+ crossing using Shift+Right-Click multi-count with 15 bottles at slot 83.
	wMulti := setupItemUseTestWorld(t, 48, []inventory.BagItem{
		{Slot: 83, Template: 50062068, Amount: 12},
	})
	pMulti := make([]byte, 16)
	binary.LittleEndian.PutUint16(pMulti[0:2], 83)
	pMulti[2] = 20 // request more than owned (12), server consumes all 12
	rawMulti := []byte("cmd30-multi")
	planM, err := wMulti.useIncreaseStatusItem(pMulti, rawMulti)
	if err != nil {
		t.Fatalf("useIncreaseStatusItem multi failed: %v", err)
	}
	if wMulti.level <= 48 {
		t.Fatalf("expected multi-count to level up beyond 48, got %d", wMulti.level)
	}
	var stMulti character.State
	if err := json.Unmarshal(wMulti.role.State, &stMulti); err != nil {
		t.Fatal(err)
	}
	if stMulti.SkillPoints[0] <= 100 {
		t.Fatalf("expected SP gain on level up, got %v", stMulti.SkillPoints)
	}
	bagM, _ := inventory.ReadBag(wMulti.role.State)
	if len(bagM.Items) != 0 {
		t.Fatalf("expected all 12 bottles consumed, remaining=%+v", bagM.Items)
	}
	var sawAckM, sawSkills bool
	for _, pkt := range planM {
		if pkt.Kind == 1 && pkt.ID == protocol.CmdUseIncreaseStatus {
			sawAckM = true
			if gotLv := binary.LittleEndian.Uint32(pkt.Payload[12:16]); gotLv != uint32(wMulti.level) {
				t.Fatalf("multi ACK 30 newLevel=%d, want %d", gotLv, wMulti.level)
			}
			if gotSP := binary.LittleEndian.Uint16(pkt.Payload[8:10]); gotSP == 0 {
				t.Fatalf("multi ACK 30 expected non-zero spGain")
			}
		}
		if pkt.Kind == 0 && pkt.ID == 19 {
			sawSkills = true
		}
	}
	if !sawAckM || !sawSkills {
		t.Fatalf("multi-count missing ACK 30 or NOTI 19 skills: ack=%v skills=%v", sawAckM, sawSkills)
	}

	// Idempotent replay with same rawMulti must not double-grant EXP.
	expBeforeReplay := stMulti.Experience
	if _, err := wMulti.useIncreaseStatusItem(pMulti, rawMulti); err != nil {
		t.Fatalf("replay failed: %v", err)
	}
	var stReplay character.State
	_ = json.Unmarshal(wMulti.role.State, &stReplay)
	if stReplay.Experience != expBeforeReplay {
		t.Fatalf("replay changed exp from %d to %d", expBeforeReplay, stReplay.Experience)
	}

	// Refusal at LevelCap (100) leaves bottle untouched.
	wCap := setupItemUseTestWorld(t, 100, []inventory.BagItem{
		{Slot: 82, Template: 50062068, Amount: 1},
	})
	if _, err := wCap.useIncreaseStatusItem(p1, []byte("cmd30-cap")); err == nil {
		t.Fatal("expected refusal at level cap 100")
	}
	bagCap, _ := inventory.ReadBag(wCap.role.State)
	if len(bagCap.Items) != 1 || bagCap.Items[0].Amount != 1 {
		t.Fatalf("item must not be consumed on cap refusal: %+v", bagCap.Items)
	}
}

func TestUseIncreaseStatusTableVariants(t *testing.T) {
	// 1. 50081014 (expUpByTable) at Lv 48 grants 5,030,000 EXP.
	w := setupItemUseTestWorld(t, 48, []inventory.BagItem{
		{Slot: 80, Template: 50081014, Amount: 1},
	})
	var st0 character.State
	_ = json.Unmarshal(w.role.State, &st0)
	p := []byte{80, 0, 1}
	plan, err := w.useIncreaseStatusItem(p, []byte("cmd30-50081014"))
	if err != nil {
		t.Fatalf("50081014 failed: %v", err)
	}
	var st1 character.State
	_ = json.Unmarshal(w.role.State, &st1)
	if got := binary.LittleEndian.Uint32(plan[0].Payload[4:8]); got != 5030000 {
		t.Fatalf("50081014 expGain=%d, want 5030000", got)
	}
	if st1.Experience != st0.Experience+5030000 {
		t.Fatalf("persisted exp=%d, want %d", st1.Experience, st0.Experience+5030000)
	}

	// 2. 10314785 (levelUpByTable 1..94 -> 95) jumps Lv 48 -> Lv 95.
	wJump := setupItemUseTestWorld(t, 48, []inventory.BagItem{
		{Slot: 81, Template: 10314785, Amount: 1},
	})
	planJ, err := wJump.useIncreaseStatusItem([]byte{81, 0, 1}, []byte("cmd30-10314785"))
	if err != nil {
		t.Fatalf("10314785 failed: %v", err)
	}
	if wJump.level != 95 {
		t.Fatalf("10314785 level=%d, want 95", wJump.level)
	}
	if gotLv := binary.LittleEndian.Uint32(planJ[0].Payload[12:16]); gotLv != 95 {
		t.Fatalf("ACK 30 newLevel=%d, want 95", gotLv)
	}
}

func TestOpenPackage510StarterAndIntermediateChain(t *testing.T) {
	ctx := context.Background()
	w := setupItemUseTestWorld(t, 48, []inventory.BagItem{
		{Slot: 71, Template: 50020674, Amount: 1}, // DFO新手包 ([cera booster] checkout wrapper)
		{Slot: 72, Template: 50020675, Amount: 1}, // DFO中间包 ([cera booster] checkout wrapper)
		{Slot: 73, Template: 10000153, Amount: 1}, // real [usable cera package] (CMD 510)
	})

	// 1. Entry unwrap converts stuck [cera booster] checkout wrappers (50020674->50020671, 50020675->50020672)
	// in-place in slots 71 and 72, and is a no-op on replay.
	saved, count, err := unwrapStuckCeraBoostersOnEntry(ctx, w.characters, w.loot.Boosters, w.account, w.role)
	if err != nil || count != 2 {
		t.Fatalf("unwrapStuckCeraBoostersOnEntry count=%d err=%v", count, err)
	}
	w.role = saved
	_, count2, err := unwrapStuckCeraBoostersOnEntry(ctx, w.characters, w.loot.Boosters, w.account, w.role)
	if err != nil || count2 != 0 {
		t.Fatalf("second unwrapStuckCeraBoostersOnEntry count=%d err=%v", count2, err)
	}
	bag, _ := inventory.ReadBag(w.role.State)
	slotTpl := map[uint16]uint32{}
	for _, it := range bag.Items {
		slotTpl[it.Slot] = it.Template
	}
	if slotTpl[71] != 50020671 || slotTpl[72] != 50020672 {
		t.Fatalf("expected slots 71->50020671 and 72->50020672, got %+v", bag.Items)
	}

	// 2. Open 50020671 via CMD 160 -> yields 42x30, 8x50, 50020668x1.
	saved, _, _, _, _, _, err = openBoosterBox(ctx, w.characters.Store, w.fatigue, w.loot, w.account, w.role, []byte("cmd160-50020671"), cmd160Plain(71, 1, 0), nil)
	if err != nil {
		t.Fatalf("openBoosterBox 50020671 failed: %v", err)
	}
	w.role = saved
	bag, _ = inventory.ReadBag(w.role.State)
	have := map[uint32]uint32{}
	for _, it := range bag.Items {
		have[it.Template] += it.Amount
	}
	if have[42] != 30 || have[8] != 50 || have[50020668] != 1 {
		t.Fatalf("unexpected 50020671 contents: have=%v bag=%+v", have, bag.Items)
	}

	// 3. Open 50020672 via CMD 160 -> grants 50002449x8, 2660298x1, 50020673x1, 500330060x1 (equip).
	saved, _, _, _, _, _, err = openBoosterBox(ctx, w.characters.Store, w.fatigue, w.loot, w.account, w.role, []byte("cmd160-50020672"), cmd160Plain(72, 1, 0), nil)
	if err != nil {
		t.Fatalf("openBoosterBox 50020672 failed: %v", err)
	}
	w.role = saved
	bag, _ = inventory.ReadBag(w.role.State)
	have = map[uint32]uint32{}
	var silverBoxSlot uint16
	for _, it := range bag.Items {
		have[it.Template] += it.Amount
		if it.Template == 50020673 {
			silverBoxSlot = it.Slot
		}
	}
	if have[50002449] != 8 || have[2660298] != 1 || silverBoxSlot == 0 || len(bag.Equipment) == 0 {
		t.Fatalf("unexpected 50020672 contents: have=%v equips=%+v", have, bag.Equipment)
	}

	// 4. Open 50020673 via CMD 160 -> automatically unwraps [cera booster] 10088433 into 110 (Silver Safe I Upgrade Kit).
	saved, _, _, _, _, _, err = openBoosterBox(ctx, w.characters.Store, w.fatigue, w.loot, w.account, w.role, []byte("cmd160-50020673"), cmd160Plain(silverBoxSlot, 1, 0), nil)
	if err != nil {
		t.Fatalf("openBoosterBox 50020673 failed: %v", err)
	}
	w.role = saved
	bag, _ = inventory.ReadBag(w.role.State)
	found110, found10088433 := false, false
	for _, it := range bag.Items {
		if it.Template == 110 && it.Amount == 1 {
			found110 = true
		}
		if it.Template == 10088433 {
			found10088433 = true
		}
	}
	if !found110 || found10088433 {
		t.Fatalf("expected 50020673 to unwrap 10088433 directly to 110: bag=%+v", bag.Items)
	}

	// 5. Real [usable cera package] (10000153) opens via CMD 510 + idempotent replay.
	rawPkg := []byte("cmd510-10000153")
	saved, plan, box, applied, handled, err := openPackageBox510(ctx, w.characters.Store, w.fatigue, w.loot, w.account, w.role, rawPkg, 73, nil)
	if err != nil || !handled || !applied || box != 10000153 {
		t.Fatalf("open 10000153 failed: box=%d applied=%v handled=%v err=%v", box, applied, handled, err)
	}
	if len(plan) < 2 || plan[0].Kind != 1 || plan[0].ID != 510 || len(plan[0].Payload) != 3 ||
		plan[0].Payload[0] != 1 || binary.LittleEndian.Uint16(plan[0].Payload[1:3]) != 73 || plan[1].ID != 13 {
		t.Fatalf("unexpected CMD 510 plan: %+v", plan)
	}
	w.role = saved

	savedReplay, planReplay, _, appliedReplay, handledReplay, errReplay := openPackageBox510(ctx, w.characters.Store, w.fatigue, w.loot, w.account, w.role, rawPkg, 73, nil)
	if errReplay != nil || !handledReplay || appliedReplay {
		t.Fatalf("replay failed: applied=%v handled=%v err=%v", appliedReplay, handledReplay, errReplay)
	}
	if len(planReplay) == 0 || planReplay[0].ID != 13 {
		t.Fatalf("expected NOTI 13 only on replay, got %+v", planReplay)
	}
	w.role = savedReplay

	// Empty slot and Neo sealed package (590005784) must return handled == false.
	if _, _, _, _, hEmpty, _ := openPackageBox510(ctx, w.characters.Store, w.fatigue, w.loot, w.account, w.role, []byte("empty"), 99, nil); hEmpty {
		t.Fatal("expected handled=false for empty slot")
	}
	wNeo := setupItemUseTestWorld(t, 48, []inventory.BagItem{{Slot: 65, Template: neoShopSale.Template, Amount: 1}})
	if _, _, _, _, hNeo, _ := openPackageBox510(ctx, wNeo.characters.Store, wNeo.fatigue, wNeo.loot, wNeo.account, wNeo.role, []byte("neo"), 65, nil); hNeo {
		t.Fatal("expected handled=false for Neo sealed package")
	}
}

func TestUnwrapCeraBoosterEntryAndCashShop(t *testing.T) {
	ctx := context.Background()
	w := setupItemUseTestWorld(t, 48, nil)
	if err := w.characters.Store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("account_currency", fmt.Sprint(w.account), map[string]any{"account_id": w.account, "cera": 5000})
	}); err != nil {
		t.Fatal(err)
	}
	starterLine, ok1 := ceraShopListings[3000706]
	interLine, ok2 := ceraShopListings[3000707]
	if !ok1 || starterLine.Template != 50020674 || !ok2 || interLine.Template != 50020675 {
		t.Fatalf("missing shop listings: 3000706=%+v(%v) 3000707=%+v(%v)", starterLine, ok1, interLine, ok2)
	}
	_, applied, err := w.characters.Store.CompletePremiumCart(
		ctx, w.account, w.role.ID, "buy-starter-inter",
		[]storage.CartLine{starterLine, interLine},
		premiumDeliveryWithBoosters(w.loot.Catalog, w.loot.BagRules, w.loot.Boosters),
	)
	if err != nil || !applied {
		t.Fatalf("CompletePremiumCart failed: applied=%v err=%v", applied, err)
	}
	updated, err := w.characters.Store.LiveCharacter(w.account, w.role.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(updated.State)
	if err != nil {
		t.Fatal(err)
	}
	have := map[uint32]uint32{}
	for _, it := range bag.Items {
		have[it.Template] += it.Amount
	}
	if have[50020671] != 1 || have[50020672] != 1 || have[50020674] != 0 || have[50020675] != 0 {
		t.Fatalf("expected cash shop purchase to unwrap 50020674/50020675 -> 50020671/50020672, got bag=%+v", bag.Items)
	}
}

func TestUseFatiguePotion50020668RestoresFatigue(t *testing.T) {
	now := time.Now()
	w := setupItemUseTestWorld(t, 48, []inventory.BagItem{
		{Slot: 70, Template: 50020668, Amount: 1}, // 魔界抗疲劳秘药 (156点)
	})
	ctx := context.Background()
	// Spend 100 FP across simulated dungeon rooms first.
	day := w.fatigue.Day(now)
	runID := "0123456789abcdef0123456789abcdef"
	for room := uint32(1); room <= 10; room++ {
		if _, _, err := w.characters.Store.ConsumeRoomFatigueAt(ctx, w.account, w.role.ID, day, 156, runID, room, 10, now); err != nil {
			t.Fatalf("spend room %d: %v", room, err)
		}
	}
	fpBefore, err := w.fatigue.State(ctx, w.account, w.role.ID, now)
	if err != nil || fpBefore.Used != 100 {
		t.Fatalf("unexpected fatigue before potion: %+v err=%v", fpBefore, err)
	}

	// Send CMD 507 for slot 70, container 0, action 1.
	p := make([]byte, 16)
	binary.LittleEndian.PutUint16(p[0:2], 70)
	p[2] = 0
	binary.LittleEndian.PutUint32(p[3:7], 1)
	plan, err := w.useStackableActionAt(p, []byte("cmd507-50020668"), now)
	if err != nil {
		t.Fatalf("useStackableActionAt 50020668 failed: %v", err)
	}

	fpAfter, err := w.fatigue.State(ctx, w.account, w.role.ID, now)
	if err != nil || fpAfter.Used != 0 {
		t.Fatalf("expected Used=0 after 156 FP potion, got %+v err=%v", fpAfter, err)
	}
	bag, _ := inventory.ReadBag(w.role.State)
	if len(bag.Items) != 0 {
		t.Fatalf("expected 50020668 consumed, remaining=%+v", bag.Items)
	}
	var sawAck, sawInv, sawNoti36 bool
	for _, pkt := range plan {
		switch {
		case pkt.Kind == 1 && pkt.ID == protocol.CmdUseStackableAction:
			sawAck = true
		case pkt.Kind == 0 && pkt.ID == 14:
			sawInv = true
		case pkt.Kind == 0 && pkt.ID == 36:
			sawNoti36 = true
			if len(pkt.Payload) < 4 || binary.LittleEndian.Uint16(pkt.Payload[0:2]) != 0 || binary.LittleEndian.Uint16(pkt.Payload[2:4]) < 156 {
				t.Fatalf("unexpected NOTI 36 payload: %x", pkt.Payload)
			}
		}
	}
	if !sawAck || !sawInv || !sawNoti36 {
		t.Fatalf("missing packets: ack=%v inv=%v noti36=%v", sawAck, sawInv, sawNoti36)
	}
}
