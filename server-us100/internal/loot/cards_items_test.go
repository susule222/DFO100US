package loot

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestCardFreezeAndPickGrantsEquipmentItemsAndPaidCard(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "cards_items.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	c, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tables, err := Parse(c)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	cardRules, err := LoadCardRules("../../configs/us100/rules.cards.json")
	if err != nil {
		t.Fatal(err)
	}
	equip, err := inventory.LoadEquipmentCatalog("../../configs/us100/equipment.generated.json", c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		Store:      store,
		Catalog:    c,
		BagRules:   bagRules,
		Tables:     tables,
		Equipment:  equip,
		CardPolicy: &cardRules,
	}

	makeRun := func(runID string, bossLv byte, diff byte) *dungeon.Session {
		boss := protocol.DungeonMonster{Entity: 4096, Level: bossLv, Template: 1001, Rank: 3, Team: 100}
		room := catalog.DungeonRoom{X: 0, Y: 0, Map: 9001, Boss: true}
		run := &dungeon.Session{
			RunID:      runID,
			StartedAt:  time.Unix(1795800000, 0),
			Difficulty: diff,
			Definition: catalog.DungeonDefinition{ID: 3, BasisLevel: uint32(bossLv)},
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
		return run
	}

	now := time.Unix(1795800000, 0)
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		if err := tx.Put("us224_account_premium", "61", map[byte]int64{
			storage.NeoPremiumPlusKind: now.Unix() + 3600,
		}); err != nil {
			return err
		}
		for _, pair := range []struct {
			key     string
			id, acc int64
			state   string
		}{
			{"71", 71, 61, `{"level":100}`},
			{"72", 72, 62, `{"level":5}`},
			{"73", 73, 63, `{"level":50}`},
		} {
			if err := tx.Put("characters", pair.key, map[string]any{
				"id":             pair.id,
				"account_id":     pair.acc,
				"profession":     0,
				"wire_id":        1,
				"config_version": c.Source.Checksum,
				"state":          json.RawMessage(pair.state),
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Lv.5 Normal + Lv.50 Master + Lv.100 Slayer (with Neo Plus): free, paid, neo items all frozen & valid.
	cases := []struct {
		acc, role int64
		runID     string
		lv, diff  byte
		wantNeo   bool
	}{
		{62, 72, "cccccccccccccccccccccccccccccccc", 5, 0, false},
		{63, 73, "dddddddddddddddddddddddddddddddd", 50, 2, false},
		{61, 71, "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", 100, 4, true},
	}
	for _, tc := range cases {
		role, err := store.LiveCharacter(tc.acc, tc.role)
		if err != nil {
			t.Fatal(err)
		}
		run := makeRun(tc.runID, tc.lv, tc.diff)
		plan, err := svc.FreezeCardsAt(ctx, role, run, cardRules, 98765, now)
		if err != nil {
			t.Fatalf("lv=%d freeze error: %v", tc.lv, err)
		}
		if len(plan.Items) != 1 || !equip.Has(plan.Items[0].Template) {
			t.Fatalf("lv=%d expected 1 valid free card item, got %+v", tc.lv, plan.Items)
		}
		if len(plan.PaidItems) != 1 || !equip.Has(plan.PaidItems[0].Template) || plan.GoldCardCost == 0 {
			t.Fatalf("lv=%d expected valid paid card & cost, got items=%+v cost=%d", tc.lv, plan.PaidItems, plan.GoldCardCost)
		}
		if tc.wantNeo && (len(plan.NeoItems) != 1 || !equip.Has(plan.NeoItems[0].Template)) {
			t.Fatalf("lv=%d expected 1 valid neo card item, got %+v", tc.lv, plan.NeoItems)
		}
		if !tc.wantNeo && len(plan.NeoItems) != 0 {
			t.Fatalf("lv=%d non-member unexpectedly froze neo items: %+v", tc.lv, plan.NeoItems)
		}

		// Paid card fails before sufficient gold without deducting anything.
		if _, _, _, err := svc.PickPaidCard(ctx, role, run, plan, 1); err == nil {
			t.Fatalf("lv=%d expected insufficient gold error on PickPaidCard", tc.lv)
		}

		// Pick free card -> grants gold + free item (+ neo item if member).
		saved, _, applied, err := svc.PickCard(ctx, role, run, plan, 2)
		if err != nil || !applied {
			t.Fatalf("lv=%d PickCard failed: applied=%t err=%v", tc.lv, applied, err)
		}
		bag, err := inventory.ReadBag(saved.State)
		if err != nil {
			t.Fatal(err)
		}
		wantEq := 1
		if tc.wantNeo {
			wantEq = 2
		}
		if len(bag.Equipment) != wantEq {
			t.Fatalf("lv=%d bag equipment len=%d, want %d (%+v)", tc.lv, len(bag.Equipment), wantEq, bag.Equipment)
		}
		if bag.Equipment[0].Template != plan.Items[0].Template {
			t.Fatalf("lv=%d granted %d, want frozen %d", tc.lv, bag.Equipment[0].Template, plan.Items[0].Template)
		}
		if tc.wantNeo && bag.Equipment[1].Template != plan.NeoItems[0].Template {
			t.Fatalf("lv=%d granted neo %d, want frozen %d", tc.lv, bag.Equipment[1].Template, plan.NeoItems[0].Template)
		}

		// Retry PickCard must be idempotent.
		savedRetry, _, appliedRetry, err := svc.PickCard(ctx, saved, run, plan, 2)
		if err != nil || appliedRetry {
			t.Fatalf("lv=%d retry PickCard: applied=%t err=%v", tc.lv, appliedRetry, err)
		}
		bagRetry, _ := inventory.ReadBag(savedRetry.State)
		if len(bagRetry.Equipment) != wantEq || bagRetry.Gold != bag.Gold {
			t.Fatalf("lv=%d retry mutated bag: eq=%d gold=%d", tc.lv, len(bagRetry.Equipment), bagRetry.Gold)
		}

		// Ensure character has enough gold for Paid Card (Lv.5 base gold might be < cost=100).
		if bag.Gold < plan.GoldCardCost {
			topup := plan.GoldCardCost - bag.Gold
			bag, _, err = bag.Add(c, bagRules, 0, topup)
			if err != nil {
				t.Fatal(err)
			}
			newState, err := inventory.SaveBag(saved.State, bag)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Database().Mutate(func(tx *db100.Tx) error {
				return tx.Put("characters", fmt.Sprintf("%d", tc.role), map[string]any{
					"id":             tc.role,
					"account_id":     tc.acc,
					"profession":     0,
					"wire_id":        1,
					"config_version": c.Source.Checksum,
					"state":          newState,
				})
			}); err != nil {
				t.Fatal(err)
			}
			saved, err = store.LiveCharacter(tc.acc, tc.role)
			if err != nil {
				t.Fatal(err)
			}
		}

		goldBeforePaid := bag.Gold
		savedPaid, paidReceipt, paidApplied, err := svc.PickPaidCard(ctx, saved, run, plan, 3)
		if err != nil || !paidApplied || paidReceipt.Index != 3 {
			t.Fatalf("lv=%d PickPaidCard failed: applied=%t err=%v", tc.lv, paidApplied, err)
		}
		bagAfterPaid, _ := inventory.ReadBag(savedPaid.State)
		if bagAfterPaid.Gold != goldBeforePaid-plan.GoldCardCost {
			t.Fatalf("lv=%d paid gold=%d, want %d", tc.lv, bagAfterPaid.Gold, goldBeforePaid-plan.GoldCardCost)
		}
		if len(bagAfterPaid.Equipment) != wantEq+1 || bagAfterPaid.Equipment[wantEq].Template != plan.PaidItems[0].Template {
			t.Fatalf("lv=%d paid item mismatch: eq=%+v want=%d", tc.lv, bagAfterPaid.Equipment, plan.PaidItems[0].Template)
		}

		// Retry PickPaidCard must be idempotent (no second charge or item).
		savedPaidRetry, _, paidRetryApplied, err := svc.PickPaidCard(ctx, savedPaid, run, plan, 3)
		if err != nil || paidRetryApplied {
			t.Fatalf("lv=%d retry PickPaidCard: applied=%t err=%v", tc.lv, paidRetryApplied, err)
		}
		bagPaidRetry, _ := inventory.ReadBag(savedPaidRetry.State)
		if bagPaidRetry.Gold != bagAfterPaid.Gold || len(bagPaidRetry.Equipment) != len(bagAfterPaid.Equipment) {
			t.Fatalf("lv=%d retry PickPaidCard mutated state", tc.lv)
		}
	}

	// 2. Full equipment bag: PickCard still grants gold without failing; PickPaidCard fails cleanly without deducting gold.
	roleFull, err := store.LiveCharacter(62, 72)
	if err != nil {
		t.Fatal(err)
	}
	bagFull, err := inventory.ReadBag(roleFull.State)
	if err != nil {
		t.Fatal(err)
	}
	bagFull.Equipment = bagFull.Equipment[:0]
	for slot := bagRules.EquipmentSlots[0]; slot <= bagRules.EquipmentSlots[1]; slot++ {
		bagFull.Equipment = append(bagFull.Equipment, inventory.BagEquipment{Slot: slot, Template: equip.RewardPool()[0].ID})
	}
	bagFull.Gold = 50000
	fullState, err := inventory.SaveBag(roleFull.State, bagFull)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "72", map[string]any{
			"id":             int64(72),
			"account_id":     int64(62),
			"profession":     0,
			"wire_id":        1,
			"config_version": c.Source.Checksum,
			"state":          fullState,
		})
	}); err != nil {
		t.Fatal(err)
	}
	roleFull, _ = store.LiveCharacter(62, 72)
	runFull := makeRun("ffffffffffffffffffffffffffffffff", 25, 1)
	planFull, err := svc.FreezeCardsAt(ctx, roleFull, runFull, cardRules, 54321, now)
	if err != nil {
		t.Fatal(err)
	}
	savedFullFree, _, freeFullApplied, err := svc.PickCard(ctx, roleFull, runFull, planFull, 0)
	if err != nil || !freeFullApplied {
		t.Fatalf("PickCard with full bag should still succeed for gold: applied=%t err=%v", freeFullApplied, err)
	}
	bagAfterFullFree, _ := inventory.ReadBag(savedFullFree.State)
	if bagAfterFullFree.Gold != 50000+planFull.Gold {
		t.Fatalf("full bag PickCard gold=%d, want %d", bagAfterFullFree.Gold, 50000+planFull.Gold)
	}
	if _, _, _, err := svc.PickPaidCard(ctx, savedFullFree, runFull, planFull, 1); err == nil {
		t.Fatal("PickPaidCard with full bag must refuse without charging gold")
	}
	roleAfterFailedPaid, _ := store.LiveCharacter(62, 72)
	bagAfterFailedPaid, _ := inventory.ReadBag(roleAfterFailedPaid.State)
	if bagAfterFailedPaid.Gold != bagAfterFullFree.Gold {
		t.Fatalf("failed PickPaidCard charged gold: %d vs %d", bagAfterFailedPaid.Gold, bagAfterFullFree.Gold)
	}
}

func TestGrantCardItemsFallsBackToRawEquipmentWhenCatalogMissing(t *testing.T) {
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		BagRules: bagRules,
		Equipment: nil,
	}
	bag := inventory.Bag{Version: "ordinary-bag-v1"}
	const missingEquipID uint32 = 999888777
	updated, err := svc.grantCardItems(bag, []CardItem{{Template: missingEquipID, Amount: 1, Equipment: true}}, true)
	if err != nil {
		t.Fatalf("grantCardItems fallback failed: %v", err)
	}
	if len(updated.Equipment) != 1 || updated.Equipment[0].Template != missingEquipID {
		t.Fatalf("expected raw equipment %d in bag, got %+v", missingEquipID, updated.Equipment)
	}
}
