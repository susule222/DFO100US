package admin

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestActivityContractMileageAndClaimOps(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	acctID, err := store.DevelopmentAccount(ctx, "probe-us100")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), inventory.Bag{Version: "ordinary-bag-v1", Gold: 1000})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Tester",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	bagRules := inventory.BagRules{
		Source:         checksum,
		EquipmentSlots: [2]uint16{9, 64},
		Slots: map[string][2]uint16{
			"[throw]":    {65, 120},
			"[material]": {121, 176},
		},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{
		Items: map[uint32]catalog.LootItem{
			10327281: {ID: 10327281, Kind: "stackable", StackableType: "[material]", StackLimit: 1000},
		},
	}
	lootCat.Source.Checksum = checksum
	svc := &Service{
		Store:    store,
		Awarder:  &inventory.Awarder{Catalog: lootCat, Rules: bagRules},
		Operator: "test",
	}

	// 1. Activate all 8 contracts for 7 days
	rec, applied, err := svc.ApplyOp(ctx, CharacterOp{
		ID:           "op-contract-all",
		AccountID:    acctID,
		CharacterID:  role.ID,
		Action:       "contract",
		ContractKind: 255,
		ContractDays: 7,
		Reason:       "test all contracts",
	})
	if err != nil || !applied || rec.Affected != 8 {
		t.Fatalf("contract all op failed: rec=%+v applied=%v err=%v", rec, applied, err)
	}
	rows, err := store.NeoPremiumSeconds(acctID)
	if err != nil || len(rows) != 8 {
		t.Fatalf("expected 8 active contracts, got %d, err=%v", len(rows), err)
	}

	// 2. Credit CERA and Mileage via currency op and verify neither clobbers the other
	if _, _, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-cera-1",
		AccountID:   acctID,
		CharacterID: role.ID,
		Action:      "currency",
		CeraMode:    "set",
		Cera:        5000,
		MileageMode: "set",
		Mileage:     120,
		Reason:      "seed balances",
	}); err != nil {
		t.Fatalf("currency set failed: %v", err)
	}
	if _, _, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-cera-2",
		AccountID:   acctID,
		CharacterID: role.ID,
		Action:      "currency",
		CeraMode:    "add",
		Cera:        500,
		Reason:      "add cera preserves mileage",
	}); err != nil {
		t.Fatalf("currency add failed: %v", err)
	}
	cera, mileage, err := store.AccountBalances(ctx, acctID)
	if err != nil || cera != 5500 || mileage != 120 {
		t.Fatalf("balances = (%d, %d), want (5500, 120), err=%v", cera, mileage, err)
	}

	// 3. Mileage redeem (supports PVF stackable fallback item 590704678)
	redeemRec, applied, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-redeem-1",
		AccountID:   acctID,
		CharacterID: role.ID,
		Action:      "mileage_redeem",
		MileageCost: 50,
		RewardItems: []storage.GrantItem{{Template: 590704678, Amount: 2}},
		Reason:      "mileage shop redeem",
	})
	if err != nil || !applied || redeemRec.MileageBalance != 70 {
		t.Fatalf("mileage redeem failed: rec=%+v applied=%v err=%v", redeemRec, applied, err)
	}

	// 4. Activity claim (daily check-in) succeeds once and blocks duplicate claim
	claimRec, applied, err := svc.ApplyOp(ctx, CharacterOp{
		ID:            "op-claim-1",
		AccountID:     acctID,
		CharacterID:   role.ID,
		Action:        "activity_claim",
		ActivityKey:   "daily_checkin",
		ClaimDate:     "2026-11-27",
		RewardGold:    100000,
		RewardMileage: 15,
		RewardItems:   []storage.GrantItem{{Template: 10327281, Amount: 10}},
		Reason:        "daily checkin",
	})
	if err != nil || !applied || claimRec.MileageBalance != 85 || claimRec.GoldAfter != 101000 {
		t.Fatalf("activity claim failed: rec=%+v applied=%v err=%v", claimRec, applied, err)
	}
	if _, _, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-claim-dup",
		AccountID:   acctID,
		CharacterID: role.ID,
		Action:      "activity_claim",
		ActivityKey: "daily_checkin",
		ClaimDate:   "2026-11-27",
		RewardGold:  100000,
		Reason:      "duplicate checkin",
	}); err == nil {
		t.Fatalf("expected duplicate daily_checkin claim to be rejected")
	}

	// 5. Activity claim routes multi-space items (avatar / creature / insignia / gem / rune) properly.
	if _, applied, err := svc.ApplyOp(ctx, CharacterOp{
		ID:          "op-claim-multispace",
		AccountID:   acctID,
		CharacterID: role.ID,
		Action:      "activity_claim",
		ActivityKey: "multispace_pack",
		RewardItems: []storage.GrantItem{
			{Template: 29201, Amount: 1},     // avatar -> Space 1
			{Template: 63000, Amount: 1},     // creature -> Space 7
			{Template: 100380017, Amount: 1}, // insignia -> Space 0x25
			{Template: 90000, Amount: 2},     // gem -> Space 0x25
			{Template: 10321814, Amount: 3},  // rune -> Space 0x2b
		},
		Reason: "multi-space activity reward",
	}); err != nil || !applied {
		t.Fatalf("multi-space activity claim failed: applied=%v err=%v", applied, err)
	}
	updatedRole, err := store.LiveCharacter(acctID, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(updatedRole.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Avatars) != 1 || len(bag.Creatures) != 1 || len(bag.Insignias) != 1 || len(bag.Gems) != 1 || len(bag.Runes) != 3 {
		t.Fatalf("expected multi-space rewards routed cleanly, got avatars=%d creatures=%d insignias=%d gems=%d runes=%d",
			len(bag.Avatars), len(bag.Creatures), len(bag.Insignias), len(bag.Gems), len(bag.Runes))
	}

	// 6. Battle Pass unlock & level op persists into event_ui_state under account:<id>
	unlockFalse := false
	tierPlus := 1
	lv25 := 25
	bpRec, applied, err := svc.ApplyOp(ctx, CharacterOp{
		ID:           "op-bp-1",
		AccountID:    acctID,
		CharacterID:  role.ID,
		Action:       "battle_pass",
		PassTarget:   "all",
		PassUnlocked: &unlockFalse,
		PassTier:     &tierPlus,
		PassLevel:    &lv25,
		Reason:       "test battle pass lock + plus lv25",
	})
	if err != nil || !applied || bpRec.Action != "battle_pass" {
		t.Fatalf("battle_pass op 1 failed: rec=%+v applied=%v err=%v", bpRec, applied, err)
	}
	rawEv, ok, err := store.GetEventUIState(ctx, acctID)
	if err != nil || !ok {
		t.Fatalf("GetEventUIState failed: ok=%v err=%v", ok, err)
	}
	var parsed struct {
		StateVersion int `json:"state_version"`
		Ext          struct {
			Ev516XP         uint32 `json:"ev516_xp"`
			Ev516TierSet    bool   `json:"ev516_tier_set"`
			Ev516Tier       uint8  `json:"ev516_tier"`
			Ev802XP         uint32 `json:"ev802_xp"`
			Ev802PaidSet    bool   `json:"ev802_paid_set"`
			Ev802PaidUnlock bool   `json:"ev802_paid_unlock"`
		} `json:"ext"`
	}
	if err := json.Unmarshal(rawEv, &parsed); err != nil {
		t.Fatalf("unmarshal event_ui_state: %v", err)
	}
	if parsed.StateVersion != 2 || !parsed.Ext.Ev802PaidSet || parsed.Ext.Ev802PaidUnlock || parsed.Ext.Ev802XP != 10700 ||
		!parsed.Ext.Ev516TierSet || parsed.Ext.Ev516Tier != 1 || parsed.Ext.Ev516XP != 18400 {
		t.Fatalf("unexpected persisted battle pass state: %+v", parsed)
	}

	unlockTrue := true
	tierRoyal := 2
	if _, applied, err := svc.ApplyOp(ctx, CharacterOp{
		ID:           "op-bp-2",
		AccountID:    acctID,
		Action:       "battle_pass",
		PassTarget:   "all",
		PassUnlocked: &unlockTrue,
		PassTier:     &tierRoyal,
		Reason:       "test battle pass unlock",
	}); err != nil || !applied {
		t.Fatalf("battle_pass unlock op failed: applied=%v err=%v", applied, err)
	}
	rawEv2, _, _ := store.GetEventUIState(ctx, acctID)
	_ = json.Unmarshal(rawEv2, &parsed)
	if !parsed.Ext.Ev802PaidUnlock || parsed.Ext.Ev516Tier != 2 || parsed.Ext.Ev802XP != 10700 {
		t.Fatalf("unlock op did not preserve XP or set unlock: %+v", parsed)
	}
}
