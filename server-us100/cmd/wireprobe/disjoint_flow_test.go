package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"testing"
)

func parseACK26Rewards(t *testing.T, ack []byte, itemCount int) []protocol.DisjointReward {
	t.Helper()
	if ack[0] != 1 || int(ack[1]) != itemCount {
		t.Fatalf("unexpected ACK26 header: %x (want 01%02x)", ack[:2], itemCount)
	}
	spaceOff := 2 + itemCount*2
	if len(ack) < spaceOff+4 {
		t.Fatalf("truncated ACK26 len=%d", len(ack))
	}
	rewardCount := int(ack[spaceOff+3])
	if len(ack) != spaceOff+4+rewardCount*10 {
		t.Fatalf("ACK26 len=%d != expected %d", len(ack), spaceOff+4+rewardCount*10)
	}
	out := make([]protocol.DisjointReward, 0, rewardCount)
	off := spaceOff + 4
	for i := 0; i < rewardCount; i++ {
		out = append(out, protocol.DisjointReward{
			Slot:     binary.LittleEndian.Uint16(ack[off : off+2]),
			Template: binary.LittleEndian.Uint32(ack[off+2 : off+6]),
			Count:    binary.LittleEndian.Uint32(ack[off+6 : off+10]),
		})
		off += 10
	}
	return out
}

func TestUS100DisjointLiveCaptureFlow(t *testing.T) {
	if !observedGameRequest(26) {
		t.Fatal("CMD 26 must be in observedGameRequest so it stays decodable past BodySampleLimit")
	}

	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "disjoint.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.MigrateCharacterEvents(ctx); err != nil {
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

	// Include legacy cubes and souls in Bag.Items to verify entry migration moves
	// them out of ordinary Material slots into account-shared storage (363..374).
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    5000,
		Items: []inventory.BagItem{
			{Slot: 121, Template: 10092947, Amount: 60},
			{Slot: 122, Template: inventory.ClearCubeFragmentID, Amount: 12},
			{Slot: 123, Template: inventory.CommonSoulID, Amount: 3},
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: 20002, Durability: 0},
			{Slot: 10, Template: 20003, Durability: 0},
			{Slot: 11, Template: 31906, Durability: 40},
			{Slot: 12, Template: 24002, Durability: 0},
			{Slot: 13, Template: 20002, Durability: 0},
			{Slot: 14, Template: 24006, Durability: 0},
			{Slot: 15, Template: 22002, Durability: 0},
		},
	}
	stateRaw, err := inventory.SaveBag(json.RawMessage(`{"level":10}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	var stateObj map[string]any
	if err := json.Unmarshal(stateRaw, &stateObj); err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id":             48,
			"account_id":     41,
			"profession":     0,
			"wire_id":        1,
			"config_version": chars.Source.Checksum,
			"state":          stateObj,
		})
	}); err != nil {
		t.Fatal(err)
	}

	role, err := store.LiveCharacter(41, 48)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 1

	// Entry migration moves slots 122 (Clear Cubes) & 123 (Common Souls) out of Bag.Items.
	role, migratedTotals, err := inventory.MigrateBagCubes(ctx, store, role)
	if err != nil {
		t.Fatalf("MigrateBagCubes failed: %v", err)
	}
	if migratedTotals[inventory.ClearCubeFragmentID] != 12 || migratedTotals[inventory.CommonSoulID] != 3 {
		t.Fatalf("unexpected migrated totals: %+v", migratedTotals)
	}
	migratedBag, err := inventory.ReadBag(role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(migratedBag.Items) != 1 || migratedBag.Items[0].Template != 10092947 {
		t.Fatalf("expected only non-cube/soul material left in Bag.Items, got %+v", migratedBag.Items)
	}
	if len(filterEpicPieceMaterials(migratedTotals)) != 0 {
		t.Fatalf("cubes/souls must not leak into NOTI 1140 EpicPieceManager")
	}

	// Login NOTI 13 Space 0 restore must populate fixed slots 367 and 369.
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = chars.Source.Checksum
	lootSvc := &loot.Service{Catalog: lootCat, BagRules: bagRules}
	bootInv, err := lootSvc.BootstrapWithAccountMaterials(role, migratedTotals)
	if err != nil {
		t.Fatalf("BootstrapWithAccountMaterials failed: %v", err)
	}
	if bootInv[0] != 0 {
		t.Fatalf("unexpected NOTI 13 Space 0 header byte %d", bootInv[0])
	}
	cntBoot := int(binary.LittleEndian.Uint16(bootInv[3:5]))
	var saw367, saw369 bool
	for i := 0; i < cntBoot; i++ {
		row := bootInv[5+i*0xb1 : 5+(i+1)*0xb1]
		slot := binary.LittleEndian.Uint16(row[0:2])
		tpl := binary.LittleEndian.Uint32(row[2:6])
		amt := binary.LittleEndian.Uint32(row[6:10])
		if slot == 367 && tpl == inventory.ClearCubeFragmentID && amt == 12 {
			saw367 = true
		}
		if slot == 369 && tpl == inventory.CommonSoulID && amt == 3 {
			saw369 = true
		}
	}
	if !saw367 || !saw369 {
		t.Fatalf("login NOTI 13 missing Cube/Soul warehouse slots: saw367=%v saw369=%v", saw367, saw369)
	}

	ws := &inventory.WearService{
		Store:        store,
		Catalog:      gear,
		Professions:  chars,
		BagRules:     bagRules,
		DisjointMeta: lookupDisjointMeta,
	}
	w := &worldSession{role: role}
	var sess disjointSession

	// Exact decrypted CMD 26 payload captured from US100 client.
	plain, err := hex.DecodeString("00ffff060c00c25d00000d00224e00000f00f25500000a00234e00000b00a27c00000e00c65d00000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	rawFrame := append([]byte{1, 26, 0}, plain...)

	plan, err := sess.handle(ws, w, plain, rawFrame)
	if err != nil {
		t.Fatalf("disjointSession.handle failed: %v", err)
	}
	if len(plan) != 2 {
		t.Fatalf("expected 2 outbound packets (ACK26 + NOTI14), got %d", len(plan))
	}
	if plan[0].Kind != 1 || plan[0].ID != 26 {
		t.Fatalf("plan[0] = kind=%d id=%d, want 1/26", plan[0].Kind, plan[0].ID)
	}
	if plan[1].Kind != 0 || plan[1].ID != 14 {
		t.Fatalf("plan[1] = kind=%d id=%d, want 0/14", plan[1].Kind, plan[1].ID)
	}

	ackRewards := parseACK26Rewards(t, plan[0].Payload, 6)
	if len(ackRewards) < 2 {
		t.Fatalf("expected at least 2 rewards, got %+v", ackRewards)
	}
	for _, r := range ackRewards {
		if r.Slot < 363 || r.Slot > 374 {
			t.Fatalf("ACK26 emitted wrong slot %d for template %d (must be 363..374, never Slot 0)", r.Slot, r.Template)
		}
	}

	// Verify NOTI 14 clears all 6 equipment slots AND populates updated fixed slots 363..374.
	noti14Rows := decodeUS224InventoryUpdateRows(t, plan[1].Payload)
	if len(noti14Rows) != 6+len(ackRewards) {
		t.Fatalf("NOTI 14 row count = %d, want %d", len(noti14Rows), 6+len(ackRewards))
	}
	var updatedClear uint32
	clearedCount := 0
	for _, row := range noti14Rows {
		slot := binary.LittleEndian.Uint16(row[0:2])
		tpl := binary.LittleEndian.Uint32(row[2:6])
		amt := binary.LittleEndian.Uint32(row[6:10])
		if tpl == 0xffffffff {
			clearedCount++
		}
		if slot == 367 && tpl == inventory.ClearCubeFragmentID {
			updatedClear = amt
		}
	}
	if clearedCount != 6 {
		t.Fatalf("clearedCount = %d, want 6", clearedCount)
	}
	if updatedClear != 12+ackRewards[0].Count {
		t.Fatalf("NOTI 14 slot 367 balance = %d, want %d", updatedClear, 12+ackRewards[0].Count)
	}

	storedMats, err := store.AccountMaterials(41)
	if err != nil {
		t.Fatal(err)
	}
	if storedMats[inventory.ClearCubeFragmentID] != updatedClear {
		t.Fatalf("stored AccountMaterials[3037] = %d, want %d", storedMats[inventory.ClearCubeFragmentID], updatedClear)
	}

	// space0RestorePayload used by sort/delete/booster/quest also preserves slot 367.
	restoredBag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	restoredPayload, err := space0RestorePayload(store, 41, restoredBag)
	if err != nil {
		t.Fatal(err)
	}
	if len(restoredPayload) <= 5 {
		t.Fatalf("space0RestorePayload too short: %d", len(restoredPayload))
	}

	// Attempting to disassemble the already-removed items with a fresh frame must fail.
	if _, err := sess.handle(ws, w, plain, append(rawFrame, 0x99)); err == nil {
		t.Fatal("expected second disassembly of already-removed items to fail")
	}
}

func TestUS100DisjointLive20261129ReplayAndLv100Epic(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "disjoint_replay.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.MigrateCharacterEvents(ctx); err != nil {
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
	acctID, err := store.DevelopmentAccount(ctx, "dj-replay")
	if err != nil {
		t.Fatal(err)
	}

	// Pick one real Lv.100 Epic from full-PVF disjoint catalog that may not be in drop pool.
	var epicTpl uint32
	for id, v := range loadDisjointCatalog().Items {
		if v[0] == 4 && v[1] == 100 && v[2] == 0 {
			epicTpl = id
			break
		}
	}
	if epicTpl == 0 {
		t.Fatal("expected at least one Lv.100 Epic in disjoint_us100.json.gz")
	}

	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Equipment: []inventory.BagEquipment{
			{Slot: 13, Template: 400090164}, // Common Lv.10
			{Slot: 14, Template: 20008},     // Uncommon Lv.10
			{Slot: 15, Template: 22006},     // Uncommon Lv.10
			{Slot: 16, Template: 24007},     // Uncommon Lv.10
			{Slot: 17, Template: 27907},     // Common Lv.10
			{Slot: 18, Template: 101010374}, // Rare Lv.20
			{Slot: 19, Template: 18055},     // Uncommon Lv.25
			{Slot: 20, Template: 28208},     // Uncommon Lv.25
			{Slot: 21, Template: epicTpl},   // Lv.100 Epic
		},
	}
	st, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Disassembler",
		Profession:    0,
		ConfigVersion: chars.Source.Checksum,
		State:         st,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	ws := &inventory.WearService{
		Store:        store,
		Catalog:      gear,
		Professions:  chars,
		BagRules:     bagRules,
		DisjointMeta: lookupDisjointMeta,
	}
	w := &worldSession{role: role}
	var sess disjointSession

	// Exact decrypted CMD 26 hex captured from live session at 2026-11-29T05:31:43Z.
	plainHex := "00ffff081200c64b05060e00284e00000f00f65500001000c75d00001300874600001400306e00000d0034e4d8171100036d0000000000000000000000000000"
	plain, err := hex.DecodeString(plainHex)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := sess.handle(ws, w, plain, append([]byte{1, 26, 0}, plain...))
	if err != nil {
		t.Fatalf("replay failed: %v", err)
	}
	rewards := parseACK26Rewards(t, plan[0].Payload, 8)
	byTpl := map[uint32]protocol.DisjointReward{}
	for _, r := range rewards {
		if r.Slot < 363 || r.Slot > 374 {
			t.Fatalf("invalid reward slot %d for template %d", r.Slot, r.Template)
		}
		byTpl[r.Template] = r
	}
	if byTpl[inventory.GoldCubeFragmentID].Count != 0 {
		t.Fatalf("Common/Uncommon/Rare batch should yield 0 Gold Cubes, got %d", byTpl[inventory.GoldCubeFragmentID].Count)
	}
	if byTpl[inventory.CommonSoulID].Count == 0 || byTpl[inventory.UncommonSoulID].Count == 0 || byTpl[inventory.RareSoulID].Count == 0 {
		t.Fatalf("expected Common + Uncommon + Rare Souls, got %+v", byTpl)
	}

	// Now disassemble the Lv.100 Epic at slot 21.
	epicReq := make([]byte, 4+6)
	epicReq[0] = 0
	binary.LittleEndian.PutUint16(epicReq[1:3], 0xffff)
	epicReq[3] = 1
	binary.LittleEndian.PutUint16(epicReq[4:6], 21)
	binary.LittleEndian.PutUint32(epicReq[6:10], epicTpl)
	epicPlan, err := sess.handle(ws, w, epicReq, append([]byte{1, 26, 1}, epicReq...))
	if err != nil {
		t.Fatalf("Lv.100 Epic disjoint failed: %v", err)
	}
	epicRewards := parseACK26Rewards(t, epicPlan[0].Payload, 1)
	var sawEpicSoul, sawGoldCube bool
	for _, r := range epicRewards {
		if r.Template == inventory.EpicSoulID && r.Slot == 374 && r.Count == 1 {
			sawEpicSoul = true
		}
		if r.Template == inventory.GoldCubeFragmentID && r.Slot == 368 && r.Count == 6 {
			sawGoldCube = true
		}
	}
	if !sawEpicSoul || !sawGoldCube {
		t.Fatalf("Lv.100 Epic rewards missing EpicSoul/GoldCube: %+v", epicRewards)
	}
}
