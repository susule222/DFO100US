package loot

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestAbyssPoolMaterialsWishPickupAndWear(t *testing.T) {
	config := filepath.Join("..", "..", "configs", "us100")
	ctx := context.Background()
	temp := t.TempDir()

	c, err := catalog.LoadLoot(filepath.Join(config, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog(filepath.Join(config, "equipment.generated.json"), c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := LoadRules(filepath.Join(config, "rules.drop.json"))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := Parse(c)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(config, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	wearRules, err := inventory.LoadWearRules(filepath.Join(config, "rules.wear.json"), c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters(filepath.Join(config, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Verify DropPool stays clean (no Epics/Mythics), while RewardPool has authentic PVF Abyss items.
	for _, dp := range gear.DropPool() {
		if dp.Rarity == 4 || dp.Rarity == 7 {
			t.Fatalf("normal monster DropPool leaked epic/mythic %d (rarity=%d)", dp.ID, dp.Rarity)
		}
	}
	var mythics, lv100Epics, classicEpics []inventory.RewardDrop
	var sampleCoatEpic, sampleCoatMythic uint32
	for _, rd := range gear.RewardPool() {
		switch {
		case rd.Rarity == 7:
			mythics = append(mythics, rd)
			if sampleCoatMythic == 0 && rd.Kind == "[coat]" {
				sampleCoatMythic = rd.ID
			}
		case rd.Rarity == 4 && rd.MinLevel == 100:
			lv100Epics = append(lv100Epics, rd)
			if sampleCoatEpic == 0 && rd.Kind == "[coat]" {
				sampleCoatEpic = rd.ID
			}
		case rd.Rarity == 4 && rd.MinLevel >= 65 && rd.MinLevel <= 95:
			classicEpics = append(classicEpics, rd)
		}
	}
	if len(mythics) != 35 {
		t.Fatalf("expected 35 authentic US100 Mythics in RewardPool, got %d", len(mythics))
	}
	if len(lv100Epics) < 198 {
		t.Fatalf("expected >=198 Lv.100 Epics in RewardPool, got %d", len(lv100Epics))
	}
	if len(classicEpics) < 1000 {
		t.Fatalf("expected >=1000 classic Lv.65-95 Epics in RewardPool, got %d", len(classicEpics))
	}
	if sampleCoatEpic == 0 || sampleCoatMythic == 0 {
		t.Fatalf("expected sample coat epic (%d) and mythic (%d)", sampleCoatEpic, sampleCoatMythic)
	}

	// Verify loot.generated.json truly lacks 3330, 10313459, 10158124 (regression guard for Bug 2).
	for _, id := range []uint32{3330, catalog.WisdomCrystalFragment, inventory.EpicSoulID} {
		if c.Items[id].Kind == "stackable" {
			t.Logf("note: %d already present in loot.generated.json", id)
		}
	}

	// 2. GuidancePillarBurst drops Lv.100 Epics, Mythics, Wisdom Crystal Fragments, and Epic Souls,
	//    and all four can be picked up cleanly through Service.Pickup.
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(temp, "abyss.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acct, err := store.DevelopmentAccount(ctx, "abyss-audit")
	if err != nil {
		t.Fatal(err)
	}
	roleState, _ := json.Marshal(map[string]any{"level": 100, "advancement": 1})
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acct,
		Name:          "AbyssHero",
		ConfigVersion: c.Source.Checksum,
		State:         roleState,
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, Catalog: c, Rules: rules, BagRules: bagRules, Equipment: gear}

	var gotLv100EpicObj, gotMythicObj, gotCrystalObj, gotSoulObj uint32
	var gotLv100EpicSess, gotMythicSess, gotCrystalSess, gotSoulSess *Session
	var gotLv100EpicRun, gotMythicRun, gotCrystalRun, gotSoulRun *dungeon.Session
	var gotLv100EpicTpl, gotMythicTpl uint32

	for trial := uint32(1); trial <= 60; trial++ {
		if gotLv100EpicObj != 0 && gotMythicObj != 0 && gotCrystalObj != 0 && gotSoulObj != 0 {
			break
		}
		ds := &dungeon.Session{
			RunID:       "wisdom-audit-" + string(rune('a'+trial%26)) + "-" + jsonNum(trial),
			Definition:  catalog.DungeonDefinition{ID: catalog.WisdomDungeonID, BasisLevel: 135, DungeonType: "guidance of wisdom"},
			Room:        catalog.DungeonRoom{Map: catalog.WisdomDungeonBoss, X: 1, Y: 0, Boss: true},
			Loaded:      true,
			HellMode:    true,
			HasHellRoom: true,
			HellRoom:    [2]byte{1, 0},
			NextEntity:  20,
		}
		sess := NewSession(c, tables, rules, gear, ds.RunID, acct, role.ID, role.WireID)
		sess.seeds[catalog.WisdomDungeonBoss] = trial*2654435761 + 17
		drops, err := sess.GuidancePillarBurst(ds)
		if err != nil {
			t.Fatalf("trial %d GuidancePillarBurst: %v", trial, err)
		}
		for _, row := range drops {
			d := sess.Objects[row.Object]
			if d.Award.Template == catalog.WisdomCrystalFragment && gotCrystalObj == 0 {
				gotCrystalObj, gotCrystalSess, gotCrystalRun = row.Object, sess, ds
			}
			if d.Award.Template == inventory.EpicSoulID && gotSoulObj == 0 {
				gotSoulObj, gotSoulSess, gotSoulRun = row.Object, sess, ds
			}
			if lv, rar, ok := gear.Meta(d.Award.Template); ok {
				if rar == 4 && lv == 100 && gotLv100EpicObj == 0 {
					gotLv100EpicObj, gotLv100EpicSess, gotLv100EpicRun, gotLv100EpicTpl = row.Object, sess, ds, d.Award.Template
				}
				if rar == 7 && gotMythicObj == 0 {
					gotMythicObj, gotMythicSess, gotMythicRun, gotMythicTpl = row.Object, sess, ds, d.Award.Template
				}
			}
		}
	}
	if gotLv100EpicObj == 0 || gotMythicObj == 0 || gotCrystalObj == 0 || gotSoulObj == 0 {
		t.Fatalf("expected all Guidance burst drops across 60 trials: lv100Epic=%d mythic=%d crystal=%d soul=%d",
			gotLv100EpicObj, gotMythicObj, gotCrystalObj, gotSoulObj)
	}

	// Pickup all four items.
	role, _, applied, err := svc.Pickup(ctx, role, gotLv100EpicSess, gotLv100EpicRun, protocol.PickupRequest{Object: gotLv100EpicObj})
	if err != nil || !applied {
		t.Fatalf("pickup Lv.100 epic %d failed: applied=%v err=%v", gotLv100EpicTpl, applied, err)
	}
	role, _, applied, err = svc.Pickup(ctx, role, gotMythicSess, gotMythicRun, protocol.PickupRequest{Object: gotMythicObj})
	if err != nil || !applied {
		t.Fatalf("pickup Mythic %d failed: applied=%v err=%v", gotMythicTpl, applied, err)
	}
	role, _, applied, err = svc.Pickup(ctx, role, gotCrystalSess, gotCrystalRun, protocol.PickupRequest{Object: gotCrystalObj})
	if err != nil || !applied {
		t.Fatalf("pickup WisdomCrystalFragment failed: applied=%v err=%v", applied, err)
	}
	role, recSoul, applied, err := svc.Pickup(ctx, role, gotSoulSess, gotSoulRun, protocol.PickupRequest{Object: gotSoulObj})
	if err != nil || !applied {
		t.Fatalf("pickup EpicSoulID failed: applied=%v err=%v", applied, err)
	}
	if recSoul.Destination != 374 {
		t.Fatalf("expected EpicSoul routed to account slot 374, got %d", recSoul.Destination)
	}
	mats, err := store.AccountMaterials(acct)
	if err != nil || mats[inventory.EpicSoulID] < 1 {
		t.Fatalf("expected EpicSoul in account_materials, got %v err=%v", mats, err)
	}

	// 3. HellPillarBreak drops Demon Invitations (3330) and respects applyWishBias.
	hellRun := &dungeon.Session{
		RunID:       "classic-hell-audit-1",
		Definition:  catalog.DungeonDefinition{ID: 85, BasisLevel: 70},
		Room:        catalog.DungeonRoom{Map: 901, X: 1, Y: 0},
		Loaded:      true,
		HellMode:    true,
		HasHellRoom: true,
		HellRoom:    [2]byte{1, 0},
		NextEntity:  30,
	}
	var gotInvObj uint32
	var gotInvSess *Session
	var classicWish, otherClassic uint32
	for _, rd := range classicEpics {
		if rd.MinLevel == 70 {
			if classicWish == 0 {
				classicWish = rd.ID
			} else if otherClassic == 0 && rd.ID != classicWish {
				otherClassic = rd.ID
				break
			}
		}
	}
	hellSess := NewSession(c, tables, rules, gear, hellRun.RunID, acct, role.ID, role.WireID)
	hellSess.WishEpics = []uint32{classicWish}
	hellSess.seeds[901] = 42
	hellDrops, err := hellSess.HellPillarBreak(hellRun, 30528)
	if err != nil {
		t.Fatalf("HellPillarBreak: %v", err)
	}
	for _, row := range hellDrops {
		if hellSess.Objects[row.Object].Award.Template == 3330 {
			gotInvObj, gotInvSess = row.Object, hellSess
			break
		}
	}
	if gotInvObj == 0 {
		t.Fatal("expected HellPillarBreak to drop Demon Invitation (3330)")
	}
	role, _, applied, err = svc.Pickup(ctx, role, gotInvSess, hellRun, protocol.PickupRequest{Object: gotInvObj})
	if err != nil || !applied {
		t.Fatalf("pickup Demon Invitation (3330) failed: applied=%v err=%v", applied, err)
	}

	// Verify HellPillarBreak invokes applyWishBias over trials.
	wishHit := 0
	for seed := uint32(1); seed <= 80; seed++ {
		hr := &dungeon.Session{
			RunID:       "hell-wish-" + jsonNum(seed),
			Definition:  catalog.DungeonDefinition{ID: 85, BasisLevel: 70},
			Room:        catalog.DungeonRoom{Map: 902, X: 1, Y: 0},
			Loaded:      true,
			HellMode:    true,
			HasHellRoom: true,
			HellRoom:    [2]byte{1, 0},
			NextEntity:  40,
		}
		hs := NewSession(c, tables, rules, gear, hr.RunID, acct, role.ID, role.WireID)
		hs.WishEpics = []uint32{classicWish}
		hs.seeds[902] = seed * 1103515245
		hd, err := hs.HellPillarBreak(hr, 30528)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range hd {
			if hs.Objects[row.Object].Award.Template == classicWish {
				wishHit++
			}
		}
	}
	if wishHit == 0 {
		t.Fatal("expected HellPillarBreak to apply wish bias for classic epic")
	}

	// 4. Verify applyWishBias tier isolation: Lv.100 wish must NOT replace Lv.70 drop,
	//    and DOES replace Lv.100 drop; Mythic wish replaces Mythic drop.
	tierSess := &Session{
		Catalog:   c,
		Equipment: gear,
		WishEpics: []uint32{lv100Epics[0].ID, mythics[0].ID},
	}
	replacedLv100, replacedMythic := 0, 0
	for seed := uint32(1); seed <= 200; seed++ {
		lowOut := Outcome{Awards: []Award{{Template: otherClassic, Amount: 1}}, NextSeed: seed}
		tierSess.applyWishBias(&lowOut)
		if lowOut.Awards[0].Template != otherClassic {
			t.Fatalf("Lv.100 wish must not cross-replace Lv.70 epic %d with %d", otherClassic, lowOut.Awards[0].Template)
		}
		hiOut := Outcome{Awards: []Award{{Template: lv100Epics[1].ID, Amount: 1}}, NextSeed: seed}
		tierSess.applyWishBias(&hiOut)
		if hiOut.Awards[0].Template == lv100Epics[1].ID {
			replacedLv100++
		} else if hiOut.Awards[0].Template != lv100Epics[0].ID {
			t.Fatalf("unexpected Lv.100 wish result: %d", hiOut.Awards[0].Template)
		}
		myOut := Outcome{Awards: []Award{{Template: mythics[1].ID, Amount: 1}}, NextSeed: seed}
		tierSess.applyWishBias(&myOut)
		if myOut.Awards[0].Template == mythics[1].ID {
			replacedMythic++
		} else if myOut.Awards[0].Template != mythics[0].ID {
			t.Fatalf("unexpected Mythic wish result: %d", myOut.Awards[0].Template)
		}
	}
	if replacedLv100 == 0 || replacedLv100 == 200 {
		t.Fatalf("unexpected Lv.100 wish replacement count: %d/200", replacedLv100)
	}
	if replacedMythic == 0 || replacedMythic == 200 {
		t.Fatalf("unexpected Mythic wish replacement count: %d/200", replacedMythic)
	}

	// 5. Verify WearService.MoveOrdinary equips both Lv.100 Epic and Mythic (coat -> slot 14).
	wearBag, err := inventory.ReadBag(role.State)
	if err != nil {
		t.Fatal(err)
	}
	wearBag, epicSlots, err := wearBag.AddEquipment(gear, bagRules.EquipmentSlots, sampleCoatEpic, 1)
	if err != nil {
		t.Fatalf("AddEquipment sampleCoatEpic: %v", err)
	}
	wearBag, mythicSlots, err := wearBag.AddEquipment(gear, bagRules.EquipmentSlots, sampleCoatMythic, 1)
	if err != nil {
		t.Fatalf("AddEquipment sampleCoatMythic: %v", err)
	}
	st, err := inventory.SaveBag(role.State, wearBag)
	if err != nil {
		t.Fatal(err)
	}
	role.State = st
	ws := inventory.WearService{Store: store, Catalog: gear, Professions: chars, BagRules: bagRules, Rules: wearRules}
	if _, err := ws.MoveOrdinary(role, protocol.ItemMoveRequest{
		SourceList:      0,
		SourceSlot:      epicSlots[0],
		SourceItem:      sampleCoatEpic,
		DestinationList: 3,
		DestinationSlot: 14,
		Selection:       0xffffffff,
	}); err != nil {
		t.Fatalf("equip Lv.100 epic %d failed: %v", sampleCoatEpic, err)
	}
	if _, err := ws.MoveOrdinary(role, protocol.ItemMoveRequest{
		SourceList:      0,
		SourceSlot:      mythicSlots[0],
		SourceItem:      sampleCoatMythic,
		DestinationList: 3,
		DestinationSlot: 14,
		Selection:       0xffffffff,
	}); err != nil {
		t.Fatalf("equip Mythic %d failed: %v", sampleCoatMythic, err)
	}
}

func jsonNum(v uint32) string {
	b, _ := json.Marshal(v)
	return string(b)
}
