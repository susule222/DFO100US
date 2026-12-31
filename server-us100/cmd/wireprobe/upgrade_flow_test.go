package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func buildCmd80Payload(mode, space byte, eqSlot uint16, eqTpl uint32, ticketSlot, protectSlot uint16, name string) []byte {
	var p []byte
	p = append(p, mode, space)
	p = append(p, byte(eqSlot), byte(eqSlot>>8))
	p = binary.LittleEndian.AppendUint32(p, eqTpl)
	p = append(p, byte(ticketSlot), byte(ticketSlot>>8))
	p = append(p, byte(protectSlot), byte(protectSlot>>8))
	p = binary.LittleEndian.AppendUint32(p, uint32(len(name)))
	p = append(p, []byte(name)...)
	p = append(p, 0xff, 0xff, 0xff, 0xff, 0)
	for len(p)%8 != 0 {
		p = append(p, 0)
	}
	return p
}

func TestUpgradeFlowReinforceAmplifyAndGrimoire(t *testing.T) {
	tickets, err := catalog.LoadTickets("../../configs/us100/tickets.generated.json")
	if err != nil {
		t.Fatalf("load tickets catalog: %v", err)
	}
	if tk, ok := tickets.Tickets[590006248]; !ok || tk.Kind != "amplify" || tk.Level != 10 || tk.Rate != 50 {
		t.Fatalf("unexpected 590006248 entry: %+v ok=%v", tk, ok)
	}
	if tk, ok := tickets.Tickets[590006279]; !ok || tk.Kind != "reinforce" || tk.Level != 10 || tk.Rate != 1 {
		t.Fatalf("unexpected 590006279 entry: %+v ok=%v", tk, ok)
	}

	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "upgrade.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "upgrade-tester")
	if err != nil {
		t.Fatal(err)
	}
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    100000,
		Items: []inventory.BagItem{
			{Slot: 73, Template: 590006252, Amount: 1}, // +11 50% Amplification Ticket
			{Slot: 74, Template: 590006279, Amount: 2}, // +10 1% Reinforcement Ticket
			{Slot: 75, Template: 590006248, Amount: 1}, // +10 50% Amplification Ticket
			{Slot: 76, Template: 10000902, Amount: 1},  // Golden Grimoire (+3..+6)
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: 100331477, Durability: 45},
		},
		Worn: []inventory.BagEquipment{
			{Slot: 14, Template: 400090164, Durability: 60},
		},
	}
	stateJSON, err := inventory.SaveBag([]byte(`{"level":100}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "AmpTester",
		ConfigVersion: tickets.Source.Checksum,
		State:         stateJSON,
	}, 12)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Reinforcement Ticket (590006279) on worn weapon (space=3, slot=14) with deterministic success (rng->0).
	reqReinforce := buildCmd80Payload(0, 3, 14, 400090164, 74, 0xffff, "Weapon")
	role, plan, res, err := handleUpgradeItem(ctx, store, nil, tickets, acctID, role, []byte("frame1"), reqReinforce, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("reinforce ticket failed: %v", err)
	}
	if res.Outcome != 0 || res.NewLevel != 10 || res.TicketRemaining != 1 || res.UseTicketType != 1 {
		t.Fatalf("unexpected reinforce result: %+v", res)
	}
	if len(plan) < 3 {
		t.Fatalf("expected ACK80 + NOTI14(space0) + NOTI14(space3), got %d packets", len(plan))
	}
	b, _ := inventory.ReadBag(role.State)
	if b.Worn[0].Upgrade != 10 {
		t.Fatalf("worn weapon should be +10, got +%d", b.Worn[0].Upgrade)
	}

	// 2. Golden Grimoire (CMD 205 mode=2, slot 76 -> bag equip slot 9) grants Dimensional Strength (3) + initial amplify level.
	p205 := []byte{2, 9, 0}
	p205 = binary.LittleEndian.AppendUint32(p205, 100331477)
	p205 = append(p205, 76, 0)
	p205 = binary.LittleEndian.AppendUint32(p205, 10000902)
	p205 = append(p205, 3) // Strength
	p205 = binary.LittleEndian.AppendUint32(p205, 4)
	p205 = append(p205, []byte("Gear")...)
	for len(p205)%8 != 0 {
		p205 = append(p205, 0)
	}
	role, plan205, err := handleInvestAmplifyOption(ctx, store, nil, tickets, acctID, role, []byte("frame2"), p205, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("golden grimoire failed: %v", err)
	}
	if len(plan205) != 2 || plan205[0].ID != protocol.CmdInvestAmplifyOption {
		t.Fatalf("unexpected grimoire plan: %d", len(plan205))
	}
	b, _ = inventory.ReadBag(role.State)
	if b.Equipment[0].AmplifyType != 3 || b.Equipment[0].Upgrade != 3 || b.Equipment[0].AmplifyValue == 0 {
		t.Fatalf("expected +3 Dimensional Strength after grimoire, got %+v", b.Equipment[0])
	}

	// 3. Amplification Ticket 590006248 (+10 50%) on bag equip slot 9 -> success -> +10 with scaled AmplifyValue!
	reqAmp10 := buildCmd80Payload(1, 0, 9, 100331477, 75, 0xffff, "Gear")
	role, _, resAmp, err := handleUpgradeItem(ctx, store, nil, tickets, acctID, role, []byte("frame3"), reqAmp10, func(int) int { return 10 })
	if err != nil {
		t.Fatalf("amplify ticket +10 failed: %v", err)
	}
	if resAmp.Outcome != 0 || resAmp.OldLevel != 3 || resAmp.NewLevel != 10 || resAmp.TicketRemaining != 0 {
		t.Fatalf("unexpected amplify +10 result: %+v", resAmp)
	}
	b, _ = inventory.ReadBag(role.State)
	if b.Equipment[0].Upgrade != 10 || b.Equipment[0].AmplifyType != 3 || b.Equipment[0].AmplifyValue < 50 {
		t.Fatalf("expected +10 amplified equipment with scaled stat, got %+v", b.Equipment[0])
	}
	row := inventory.EquipmentRow(b.Equipment[0])
	if row[10] != 10 || row[19] != 3 || binary.LittleEndian.Uint16(row[20:22]) != b.Equipment[0].AmplifyValue {
		t.Fatalf("EquipmentRow mismatch: upgrade=%d ampType=%d ampVal=%d", row[10], row[19], binary.LittleEndian.Uint16(row[20:22]))
	}

	// 4. Amplification Ticket 590006252 (+11 50%) failure (rng->99) -> keeps +10, consumes ticket!
	reqAmp11 := buildCmd80Payload(1, 0, 9, 100331477, 73, 0xffff, "Gear")
	role, _, resFail, err := handleUpgradeItem(ctx, store, nil, tickets, acctID, role, []byte("frame4"), reqAmp11, func(int) int { return 99 })
	if err != nil {
		t.Fatalf("amplify ticket +11 fail case errored: %v", err)
	}
	if resFail.Outcome != 1 || resFail.OldLevel != 10 || resFail.NewLevel != 10 || resFail.TicketRemaining != 0 {
		t.Fatalf("unexpected amplify +11 fail result: %+v", resFail)
	}
}

func buildCmd80WithExtra(mode, space byte, eqSlot uint16, eqTpl uint32, ticketSlot, protectSlot, extra1, extra2 uint16, extraFlag byte, name string) []byte {
	var p []byte
	p = append(p, mode, space)
	p = append(p, byte(eqSlot), byte(eqSlot>>8))
	p = binary.LittleEndian.AppendUint32(p, eqTpl)
	p = append(p, byte(ticketSlot), byte(ticketSlot>>8))
	p = append(p, byte(protectSlot), byte(protectSlot>>8))
	p = binary.LittleEndian.AppendUint32(p, uint32(len(name)))
	p = append(p, []byte(name)...)
	p = append(p, byte(extra1), byte(extra1>>8), byte(extra2), byte(extra2>>8), extraFlag)
	for len(p)%8 != 0 {
		p = append(p, 0)
	}
	return p
}

func buildCmd430Payload(space byte, eqSlot uint16, eqTpl uint32, matSlot uint16, name string) []byte {
	var p []byte
	p = append(p, space)
	p = append(p, byte(eqSlot), byte(eqSlot>>8))
	p = binary.LittleEndian.AppendUint32(p, eqTpl)
	p = append(p, byte(matSlot), byte(matSlot>>8))
	p = binary.LittleEndian.AppendUint32(p, uint32(len(name)))
	p = append(p, []byte(name)...)
	p = append(p, 0)
	for len(p)%8 != 0 {
		p = append(p, 0)
	}
	return p
}

func buildCmd1734Payload(space byte, eqSlot uint16, eqTpl uint32, matSlot uint16) []byte {
	var p []byte
	p = append(p, space)
	p = append(p, byte(eqSlot), byte(eqSlot>>8))
	p = binary.LittleEndian.AppendUint32(p, eqTpl)
	p = append(p, byte(matSlot), byte(matSlot>>8))
	for len(p)%8 != 0 {
		p = append(p, 0)
	}
	return p
}

func TestUpgradeFlowAccountCubeWarehouse(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "cube_upgrade.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "cube-tester")
	if err != nil {
		t.Fatal(err)
	}
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    1000000,
		Equipment: []inventory.BagEquipment{
			{Slot: 18, Template: 100312915, Durability: 35},
		},
	}
	stateJSON, err := inventory.SaveBag([]byte(`{"level":100}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "CubeHero",
		ConfigVersion: strings.Repeat("ab", 32),
		State:         stateJSON,
	}, 12)
	if err != nil {
		t.Fatal(err)
	}
	// Seed 30 Clear Cubes (10 needed for +0->+1, 20 needed for +1->+2) in Account Cube Warehouse.
	role, _, _, err = store.CommitCharacterEventWithMaterialDeltas(ctx, acctID, role.ID, role.ConfigVersion, "seed-3037", "test", func(cur storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		return cur.State, json.RawMessage(`{}`), map[uint32]int64{inventory.ClearCubeFragmentID: 30}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Exact live capture hex: slot 18 weapon, ticket_slot=367 (Clear Cube Account Warehouse)
	live, _ := hex.DecodeString("0000120053a7fa056f01ffff0b0000003f3f3f3f202d203f3f3f3fffffffff00")
	role, plan, res, err := handleUpgradeItem(ctx, store, nil, nil, acctID, role, []byte("cube-1"), live, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("account cube reinforce #1 failed: %v", err)
	}
	if res.Outcome != 0 || res.NewLevel != 1 || res.TicketSlot != 367 || res.TicketRemaining != 20 {
		t.Fatalf("unexpected cube reinforce #1 result: %+v", res)
	}
	mats, err := store.AccountMaterials(acctID)
	if err != nil || mats[inventory.ClearCubeFragmentID] != 20 {
		t.Fatalf("expected 20 clear cubes remaining, got %+v err=%v", mats, err)
	}
	rows14 := decodeUS224InventoryUpdateRows(t, plan[1].Payload)
	foundSlot367 := false
	for _, r := range rows14 {
		if binary.LittleEndian.Uint16(r[0:2]) == 367 && binary.LittleEndian.Uint32(r[6:10]) == 20 {
			foundSlot367 = true
		}
	}
	if !foundSlot367 {
		t.Fatalf("expected NOTI 14 to report slot 367 = 20")
	}

	// Second reinforce spends last 20 cubes (0 remaining -> EmptySlotItem(367))
	role, plan2, res2, err := handleUpgradeItem(ctx, store, nil, nil, acctID, role, []byte("cube-2"), live, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("account cube reinforce #2 failed: %v", err)
	}
	if res2.NewLevel != 2 || res2.TicketRemaining != 0 {
		t.Fatalf("unexpected cube reinforce #2 result: %+v", res2)
	}
	rows14b := decodeUS224InventoryUpdateRows(t, plan2[1].Payload)
	foundEmpty367 := false
	for _, r := range rows14b {
		if binary.LittleEndian.Uint16(r[0:2]) == 367 && binary.LittleEndian.Uint32(r[2:6]) == 0xffffffff {
			foundEmpty367 = true
		}
	}
	if !foundEmpty367 {
		t.Fatalf("expected EmptySlotItem(367) in NOTI 14 when cubes hit 0")
	}
}

func TestUpgradeFlowSafeReinforceSafeAmplifyAndPortable(t *testing.T) {
	tickets, err := catalog.LoadTickets("../../configs/us100/tickets.generated.json")
	if err != nil {
		t.Fatalf("load tickets catalog: %v", err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "safe_upgrade.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "safe-tester")
	if err != nil {
		t.Fatal(err)
	}
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    5000000,
		Items: []inventory.BagItem{
			{Slot: 40, Template: ryanCoreID, Amount: 200},
			{Slot: 41, Template: harmoniousCrystalID, Amount: 200},
			{Slot: 42, Template: 10319290, Amount: 2},
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 10, Template: 100050792, Durability: 35, Upgrade: 5},
			{Slot: 11, Template: 100331477, Durability: 45, Upgrade: 4, AmplifyType: 1, AmplifyValue: 10},
			{Slot: 12, Template: 100050793, Durability: 35, Upgrade: 0},
		},
	}
	stateJSON, err := inventory.SaveBag([]byte(`{"level":100}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "SafeHero",
		ConfigVersion: tickets.Source.Checksum,
		State:         stateJSON,
	}, 12)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Safe Reinforce failure at +5 keeps level +5 and adds +5000 bonus (consume 66 ryan core + 400300 gold).
	reqSafeReinf := buildCmd80WithExtra(0, 0, 10, 100050792, 40, 0xffff, 0xffff, 0xffff, 1, "Weap")
	role, _, res1, err := handleUpgradeItem(ctx, store, nil, tickets, acctID, role, []byte("sr-fail"), reqSafeReinf, func(int) int { return 99999 })
	if err != nil {
		t.Fatalf("safe reinforce fail error: %v", err)
	}
	if res1.Outcome != 1 || res1.NewLevel != 5 || res1.TicketRemaining != 134 {
		t.Fatalf("unexpected safe reinforce fail result: %+v", res1)
	}
	b, _ := inventory.ReadBag(role.State)
	if b.Equipment[0].SafeUpgradeBonus != 5000 || b.Gold != 5000000-400300 {
		t.Fatalf("expected bonus=5000 and gold deducted, got bonus=%d gold=%d", b.Equipment[0].SafeUpgradeBonus, b.Gold)
	}

	// 2. Safe Reinforce success at +5 upgrades to +6 and resets SafeUpgradeBonus.
	role, _, res2, err := handleUpgradeItem(ctx, store, nil, tickets, acctID, role, []byte("sr-ok"), reqSafeReinf, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("safe reinforce success error: %v", err)
	}
	if res2.Outcome != 0 || res2.NewLevel != 6 || res2.TicketRemaining != 68 {
		t.Fatalf("unexpected safe reinforce ok result: %+v", res2)
	}
	b, _ = inventory.ReadBag(role.State)
	if b.Equipment[0].Upgrade != 6 || b.Equipment[0].SafeUpgradeBonus != 0 {
		t.Fatalf("expected +6 with reset bonus, got %+v", b.Equipment[0])
	}

	// 3. Safe Amplify failure keeps +4, success upgrades to +5 and updates AmplifyValue.
	reqSafeAmp := buildCmd80WithExtra(1, 0, 11, 100331477, 41, 0xffff, 0xffff, 0xffff, 1, "Gear")
	role, _, res3, err := handleUpgradeItem(ctx, store, nil, tickets, acctID, role, []byte("sa-fail"), reqSafeAmp, func(int) int { return 99999 })
	if err != nil || res3.Outcome != 1 || res3.NewLevel != 4 {
		t.Fatalf("safe amplify fail unexpected: res=%+v err=%v", res3, err)
	}
	role, _, res4, err := handleUpgradeItem(ctx, store, nil, tickets, acctID, role, []byte("sa-ok"), reqSafeAmp, func(int) int { return 0 })
	if err != nil || res4.Outcome != 0 || res4.NewLevel != 5 {
		t.Fatalf("safe amplify success unexpected: res=%+v err=%v", res4, err)
	}
	b, _ = inventory.ReadBag(role.State)
	if b.Equipment[1].Upgrade != 5 || b.Equipment[1].SafeUpgradeBonus != 0 || b.Equipment[1].AmplifyValue <= 10 {
		t.Fatalf("expected +5 amplified gear with updated stat, got %+v", b.Equipment[1])
	}

	// 4. Portable Reinforcer consumes 1 unit, charges 0 Gold, upgrades +0 -> +1.
	goldBefore := b.Gold
	reqPort := buildCmd80WithExtra(0, 0, 12, 100050793, 42, 0xffff, 0xffff, 0xffff, 0, "Port")
	role, _, res5, err := handleUpgradeItem(ctx, store, nil, tickets, acctID, role, []byte("port-1"), reqPort, func(int) int { return 0 })
	if err != nil || res5.Outcome != 0 || res5.NewLevel != 1 || res5.TicketRemaining != 1 {
		t.Fatalf("portable reinforcer failed: res=%+v err=%v", res5, err)
	}
	b, _ = inventory.ReadBag(role.State)
	if b.Gold != goldBefore {
		t.Fatalf("expected 0 gold spent for portable reinforcer, before=%d after=%d", goldBefore, b.Gold)
	}
}

func TestSeparateUpgradeRefiningFurnace(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "refine.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "refine-tester")
	if err != nil {
		t.Fatal(err)
	}
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 30, Template: intenseEnergyID, Amount: 500},
		},
		Worn: []inventory.BagEquipment{
			{Slot: 12, Template: 100050792, Durability: 35, SeparateUpgrade: 0},
		},
	}
	stateJSON, err := inventory.SaveBag([]byte(`{"level":100}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "RefineHero",
		ConfigVersion: strings.Repeat("cd", 32),
		State:         stateJSON,
	}, 12)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 1001

	req430 := buildCmd430Payload(3, 12, 100050792, 30, "Weapon")
	role, plan, res, err := handleSeparateUpgrade(ctx, store, nil, nil, acctID, role, []byte("ref-1"), req430, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("handleSeparateUpgrade(0->1): %v", err)
	}
	if res.Outcome != 0 || res.OldLevel != 0 || res.NewLevel != 1 || res.MaterialRemaining >= 500 {
		t.Fatalf("unexpected refine 0->1 result: %+v", res)
	}
	if len(plan) < 3 || plan[0].ID != protocol.CmdSeparateUpgrade || len(plan[0].Payload) != 13 {
		t.Fatalf("unexpected refine packet plan: %+v", plan)
	}
	b, _ := inventory.ReadBag(role.State)
	if b.Worn[0].SeparateUpgrade != 1 {
		t.Fatalf("expected worn weapon SeparateUpgrade=1, got %d", b.Worn[0].SeparateUpgrade)
	}
	if row := inventory.EquipmentRow(b.Worn[0]); row[protocol.SeparateUpgradeRowOffset] != 1 {
		t.Fatalf("expected row[0x%x]=1, got %d", protocol.SeparateUpgradeRowOffset, row[protocol.SeparateUpgradeRowOffset])
	}

	// Failure keeps SeparateUpgrade at 1 without downgrade.
	role, _, resFail, err := handleSeparateUpgrade(ctx, store, nil, nil, acctID, role, []byte("ref-2"), req430, func(int) int { return 9999 })
	if err != nil || resFail.Outcome != 1 || resFail.NewLevel != 1 {
		t.Fatalf("expected refine failure to keep +1, got res=%+v err=%v", resFail, err)
	}
}

func TestRemodelItemEquipmentModification(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "remodel.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "remodel-tester")
	if err != nil {
		t.Fatal(err)
	}
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    5000000,
		Items: []inventory.BagItem{
			{Slot: 50, Template: ancientWisdomRemainsID, Amount: 60},
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: 100301467, Upgrade: 0},
			{Slot: 10, Template: 100301468, Upgrade: 4},
		},
	}
	stateJSON, err := inventory.SaveBag([]byte(`{"level":100}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "RemodelHero",
		ConfigVersion: strings.Repeat("ef", 32),
		State:         stateJSON,
	}, 12)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Success +0 -> +1 consumes 5 Ancient Wisdom's Remains + Gold
	req1 := buildCmd1734Payload(0, 9, 100301467, 50)
	role, plan1, res1, err := handleRemodelItem(ctx, store, nil, acctID, role, []byte("rem-1"), req1, func(int) int { return 99999 })
	if err != nil {
		t.Fatalf("handleRemodelItem(+0->+1): %v", err)
	}
	if res1.Outcome != 0 || res1.NewLevel != 1 || res1.TicketRemaining != 55 || plan1[0].ID != protocol.CmdRemodelItem {
		t.Fatalf("unexpected remodel success: res=%+v pkt=%d", res1, plan1[0].ID)
	}

	// 2. Destruction at +4 (failRoll=0 < 85000, subRoll=99999 >= 50000) consumes 24 remains, removes slot 10, returns 3 remains.
	req2 := buildCmd1734Payload(0, 10, 100301468, 50)
	seq := 0
	rngDestroy := func(int) int {
		seq++
		if seq == 1 {
			return 0 // fail roll (< 85000)
		}
		return 99999 // break branch (>= keepPct)
	}
	role, plan2, res2, err := handleRemodelItem(ctx, store, nil, acctID, role, []byte("rem-2"), req2, rngDestroy)
	if err != nil {
		t.Fatalf("handleRemodelItem(destroy): %v", err)
	}
	if res2.Outcome != 3 || res2.TicketRemaining != 34 || len(res2.ReturnItems) != 1 || res2.ReturnItems[0].Amount != 3 {
		t.Fatalf("expected destroy outcome with 3 returned remains (55-24+3=34), got %+v", res2)
	}
	b, _ := inventory.ReadBag(role.State)
	if len(b.Equipment) != 1 || b.Equipment[0].Slot != 9 {
		t.Fatalf("expected destroyed slot 10 equipment removed, got %+v", b.Equipment)
	}
	rows14 := decodeUS224InventoryUpdateRows(t, plan2[1].Payload)
	foundEmpty10 := false
	for _, r := range rows14 {
		if binary.LittleEndian.Uint16(r[0:2]) == 10 && binary.LittleEndian.Uint32(r[2:6]) == 0xffffffff {
			foundEmpty10 = true
		}
	}
	if !foundEmpty10 {
		t.Fatalf("expected EmptySlotItem(10) in NOTI 14 after remodel break")
	}
}

func TestEvent615ExtinguisherAndConversionSpell(t *testing.T) {
	tickets, err := catalog.LoadTickets("../../configs/us100/tickets.generated.json")
	if err != nil {
		t.Fatalf("load tickets catalog: %v", err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "ev615-amp.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "ev615-amp-tester")
	if err != nil {
		t.Fatal(err)
	}
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 70, Template: 50061291, Amount: 1}, // Conversion Spell [Event]
			{Slot: 71, Template: 50061293, Amount: 1}, // Otherverse Energy Extinguisher [Event]
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: 100331477, Upgrade: 10, AmplifyType: 3, AmplifyValue: 80, Durability: 45},
		},
	}
	stateJSON, err := inventory.SaveBag([]byte(`{"level":100}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "AmpEv615",
		ConfigVersion: tickets.Source.Checksum,
		State:         stateJSON,
	}, 12)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Conversion Spell 50061291 (CMD 205 mode=1) changes Dimensional Stat (3 -> 2) while preserving +10!
	p205 := []byte{1, 9, 0}
	p205 = binary.LittleEndian.AppendUint32(p205, 100331477)
	p205 = append(p205, 70, 0)
	p205 = binary.LittleEndian.AppendUint32(p205, 50061291)
	p205 = append(p205, 2) // Vitality/Spirit/Int
	for len(p205)%8 != 0 {
		p205 = append(p205, 0)
	}
	role, _, err = handleInvestAmplifyOption(ctx, store, nil, tickets, acctID, role, []byte("conv-1"), p205, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("conversion spell failed: %v", err)
	}
	b, _ := inventory.ReadBag(role.State)
	if b.Equipment[0].Upgrade != 10 || b.Equipment[0].AmplifyType != 2 || b.Equipment[0].AmplifyValue == 0 {
		t.Fatalf("expected +10 preserved with AmplifyType=2 after 50061291, got %+v", b.Equipment[0])
	}

	// 2. Extinguisher 50061293 (CMD 204) clears AmplifyType & AmplifyValue to 0!
	req204 := make([]byte, 12)
	binary.LittleEndian.PutUint16(req204[0:], 9)
	binary.LittleEndian.PutUint32(req204[2:], 100331477)
	binary.LittleEndian.PutUint16(req204[6:], 71)
	binary.LittleEndian.PutUint32(req204[8:], 50061293)
	role, _, err = handlePurifyItem(ctx, store, nil, tickets, acctID, role, []byte("ext-1"), req204, func(int) int { return 2 })
	if err != nil {
		t.Fatalf("extinguisher 50061293 failed: %v", err)
	}
	b, _ = inventory.ReadBag(role.State)
	if b.Equipment[0].AmplifyType != 0 || b.Equipment[0].AmplifyValue != 0 {
		t.Fatalf("expected AmplifyType=0 and AmplifyValue=0 after 50061293, got %+v", b.Equipment[0])
	}

	// 3. Fallback guidance stones must prioritize 50061225 ahead of 10312874.
	cat := defaultHellTicketCatalog()
	if len(cat.guidanceStones) < 2 || cat.guidanceStones[0] != 50061225 || cat.guidanceStones[1] != guidanceStoneItemID {
		t.Fatalf("unexpected fallback guidanceStones: %v", cat.guidanceStones)
	}
}
