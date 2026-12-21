package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"testing"

	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func saveTestBag(t *testing.T, s *storage.Store, role storage.Character, b inventory.Bag, tag string) storage.Character {
	t.Helper()
	c, _, err := s.CommitCharacterEvent(context.Background(), role.AccountID, role.ID, role.ConfigVersion, "reseal-fixture-"+tag, "fixture", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
		state, err := inventory.SaveBag(c.State, b)
		return state, json.RawMessage("{}"), err
	})
	if err != nil {
		t.Fatal(fmt.Errorf("saveTestBag %s: %w", tag, err))
	}
	return c
}

func encodeCmd81(slot uint16, template uint32, space byte, materialSlot, mode uint16) []byte {
	out := make([]byte, 16)
	binary.LittleEndian.PutUint16(out[0:2], slot)
	binary.LittleEndian.PutUint32(out[2:6], template)
	out[6] = space
	binary.LittleEndian.PutUint16(out[7:9], materialSlot)
	binary.LittleEndian.PutUint16(out[9:11], mode)
	return out
}

func TestResealGoldenBeeswaxFormula(t *testing.T) {
	cases := []struct {
		rarity  int32
		level   int32
		upgrade byte
		want    uint32
	}{
		{5, 100, 0, 16},  // 8 * 2
		{2, 45, 0, 1},    // 1 * 1
		{3, 105, 12, 22}, // 2 * 3 + 2 * 8 * 1
		{1, 50, 12, 2},   // 2 * 1 + 0 (ext=0)
	}
	for _, tc := range cases {
		got := resealGoldenBeeswaxCost(tc.rarity, tc.level, tc.upgrade)
		if got != tc.want {
			t.Errorf("cost(rarity=%d, level=%d, upg=%d) = %d, want %d", tc.rarity, tc.level, tc.upgrade, got, tc.want)
		}
	}
	if lim := resealCountLimit(85); lim != 7 {
		t.Fatalf("limit(85)=%d want 7", lim)
	}
	if lim := resealCountLimit(86); lim != 4 {
		t.Fatalf("limit(86)=%d want 4", lim)
	}
}

func TestResealAndTransAndResealTransfer(t *testing.T) {
	ctx := context.Background()
	store, svc, roleA := setupBoosterTestStore(t, nil)
	vRules := inventory.VaultRules{
		SourceSHA256:  roleA.ConfigVersion,
		InitialSlots:  8,
		VerifiedSlots: []uint16{8, 24, 40},
	}
	vaultSvc := &inventory.VaultService{Store: store, Rules: vRules, Catalog: &svc.Catalog}
	eqTemplate := uint32(100100123)
	roleA = seedEventShopBag(t, store, roleA, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 121, Template: goldenBeeswaxTemplate, Amount: 3},
			{Slot: 122, Template: 2660238, Amount: 1},   // one-shot beeswax
			{Slot: 123, Template: 10000705, Amount: 2},  // transcendent stone
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: eqTemplate, Durability: 30, Upgrade: 10, EnchantCard: 50001, EnchantUpgrade: 2},
			{Slot: 10, Template: eqTemplate + 1, Durability: 30, ResealCount: 7},
			{Slot: 11, Template: eqTemplate + 2, Durability: 30, ItemLock: 1},
		},
	})
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "49", map[string]any{
			"id": 49, "account_id": roleA.AccountID, "wire_id": 2, "name": "RoleB", "profession": 0,
			"config_version": roleA.ConfigVersion,
			"state": map[string]any{
				"level":     100,
				"inventory": inventory.Bag{Version: "ordinary-bag-v1"},
			},
		})
	}); err != nil {
		t.Fatal(err)
	}
	roleB, err := store.LiveCharacter(roleA.AccountID, 49)
	if err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    roleA.AccountID,
		role:       roleA,
		loot:       svc,
		characters: &character.Service{Store: store},
		vaults:     vaultSvc,
	}

	// 1a. Reseal NPC mode: no equipment meta -> rarity=0, level=1 -> cost 1 golden beeswax.
	plan, code, err := w.handleResetItemAttr(encodeCmd81(9, eqTemplate, 0, 0, 1), []byte("reseal-npc-1"))
	if err != nil || code != 0 || len(plan) != 2 {
		t.Fatalf("reseal NPC mode failed: code=%#x err=%v plan=%d", code, err, len(plan))
	}
	if plan[0].ID != 14 || plan[1].ID != protocol.CmdResetItemAttr {
		t.Fatalf("unexpected reseal packets: %+v", plan)
	}
	wantAck81 := protocol.ResetItemAttrSuccess(121, 2, 1)
	if !bytes.Equal(plan[1].Payload, wantAck81) {
		t.Fatalf("ACK 81 got %x want %x", plan[1].Payload, wantAck81)
	}
	bagA, _ := inventory.ReadBag(w.role.State)
	if !bagA.Equipment[0].Sealed || bagA.Equipment[0].ResealCount != 1 {
		t.Fatalf("expected sealed=true reseal_count=1, got %+v", bagA.Equipment[0])
	}
	if row := inventory.EquipmentRow(bagA.Equipment[0]); row[protocol.EquipmentSealedRowOffset] != 1 {
		t.Fatalf("EquipmentRow[0x0d] = %d, want 1", row[protocol.EquipmentSealedRowOffset])
	}

	// 1b. Already sealed returns 0x12.
	if _, code, err := w.handleResetItemAttr(encodeCmd81(9, eqTemplate, 0, 0, 1), []byte("reseal-dup")); err == nil || code != 0x12 {
		t.Fatalf("expected 0x12 for already sealed, got code=%#x err=%v", code, err)
	}

	// 1c. Reseal count limit reached returns 0x0d for golden beeswax.
	if _, code, err := w.handleResetItemAttr(encodeCmd81(10, eqTemplate+1, 0, 0, 1), []byte("reseal-lim")); err == nil || code != 0x0d {
		t.Fatalf("expected 0x0d for reseal limit, got code=%#x err=%v", code, err)
	}

	// 1d. One-shot beeswax ignores limit and does not increment ResealCount.
	plan, code, err = w.handleResetItemAttr(encodeCmd81(10, eqTemplate+1, 0, 122, 0), []byte("reseal-oneshot"))
	if err != nil || code != 0 || !bytes.Equal(plan[1].Payload, protocol.ResetItemAttrSuccess(122, 0, 1)) {
		t.Fatalf("one-shot reseal failed: code=%#x err=%v ack=%x", code, err, plan)
	}
	bagA, _ = inventory.ReadBag(w.role.State)
	for _, eq := range bagA.Equipment {
		if eq.Slot == 10 && (!eq.Sealed || eq.ResealCount != 7) {
			t.Fatalf("one-shot changed reseal count or failed to seal: %+v", eq)
		}
	}

	// 1e. Insufficient golden beeswax returns 0x16.
	bagA.Equipment = append(bagA.Equipment, inventory.BagEquipment{Slot: 12, Template: eqTemplate + 3, Durability: 30})
	bagA.Items = []inventory.BagItem{{Slot: 123, Template: 10000705, Amount: 2}}
	w.role = saveTestBag(t, store, w.role, bagA, "nowax")
	if _, code, err := w.handleResetItemAttr(encodeCmd81(12, eqTemplate+3, 0, 0, 1), []byte("reseal-nowax")); err == nil || code != 0x16 {
		t.Fatalf("expected 0x16 for missing golden beeswax, got code=%#x err=%v", code, err)
	}

	// 2a. TransAndReseal space 2: invalid target index (self=0, oob=9) returns 0x11.
	if _, code, err := w.handleCargoTransportItem(encodeCmd549(0, 9, 2, 0), []byte("tr-self")); err == nil || code != 0x11 {
		t.Fatalf("expected 0x11 for self transfer, got code=%#x err=%v", code, err)
	}
	if _, code, err := w.handleCargoTransportItem(encodeCmd549(0, 9, 2, 9), []byte("tr-oob")); err == nil || code != 0x11 {
		t.Fatalf("expected 0x11 for oob transfer, got code=%#x err=%v", code, err)
	}
	// Locked item returns 0xd6.
	if _, code, err := w.handleCargoTransportItem(encodeCmd549(0, 11, 2, 1), []byte("tr-locked")); err == nil || code != 0xd6 {
		t.Fatalf("expected 0xd6 for locked transfer, got code=%#x err=%v", code, err)
	}

	// 2b. TransAndReseal space 2: transfer slot 9 from roleA to roleB (index 1).
	var gotEv map[string]any
	trFrame := []byte("tr-ok-1")
	trPlan, code, err := w.handleCargoTransportItemWithEvent(encodeCmd549(0, 9, 2, 1), trFrame, func(m map[string]any) {
		gotEv = m
	})
	if err != nil || code != 0 || len(trPlan) != 2 {
		t.Fatalf("space 2 transfer failed: code=%#x err=%v plan=%d", code, err, len(trPlan))
	}
	wantTrAck := protocol.CargoTransportItemSuccess(0, 9, 0, 0, 2)
	if trPlan[0].ID != 14 || trPlan[1].ID != protocol.CmdCargoTransportItem || !bytes.Equal(trPlan[1].Payload, wantTrAck) {
		t.Fatalf("unexpected space 2 packets: %+v", trPlan)
	}
	if gotEv == nil || gotEv["kind"] != "equipment_transfer_committed" || gotEv["target_id"] != roleB.ID || gotEv["dest_slot"] != uint16(9) {
		t.Fatalf("unexpected transfer event: %+v", gotEv)
	}
	liveB, _ := store.LiveCharacter(w.account, roleB.ID)
	bagB, _ := inventory.ReadBag(liveB.State)
	if len(bagB.Equipment) != 1 || bagB.Equipment[0].Slot != 9 || bagB.Equipment[0].Template != eqTemplate ||
		bagB.Equipment[0].Upgrade != 10 || bagB.Equipment[0].EnchantCard != 50001 || bagB.Equipment[0].EnchantUpgrade != 2 || !bagB.Equipment[0].Sealed {
		t.Fatalf("transferred equipment attributes mismatch: %+v", bagB.Equipment)
	}
	// Replay same frame does not duplicate item in roleB.
	if _, code, err := w.handleCargoTransportItem(encodeCmd549(0, 9, 2, 1), trFrame); err != nil || code != 0 {
		t.Fatalf("replay space 2 failed: code=%#x err=%v", code, err)
	}
	liveB, _ = store.LiveCharacter(w.account, roleB.ID)
	bagB, _ = inventory.ReadBag(liveB.State)
	if len(bagB.Equipment) != 1 {
		t.Fatalf("replay duplicated transferred item: %+v", bagB.Equipment)
	}

	// 2c. Full target bag returns 0x04.
	for slot := svc.BagRules.EquipmentSlots[0]; slot <= svc.BagRules.EquipmentSlots[1]; slot++ {
		if slot == 9 {
			continue
		}
		bagB.Equipment = append(bagB.Equipment, inventory.BagEquipment{Slot: slot, Template: 99999})
	}
	saveTestBag(t, store, liveB, bagB, "fullB")
	if _, code, err := w.handleCargoTransportItem(encodeCmd549(0, 10, 2, 1), []byte("tr-full")); err == nil || code != 0x04 {
		t.Fatalf("expected 0x04 for full target bag, got code=%#x err=%v", code, err)
	}

	// 3. Space 0: Transcendent Stone moves equipment slot 10 -> Account Vault, ACK is first packet.
	if _, err := vaultSvc.UpgradeAccount(ctx, w.account, 8); err != nil {
		t.Fatal(err)
	}
	sp0Plan, code, err := w.handleCargoTransportItem(encodeCmd549(123, 10, 0, 0), []byte("sp0-ok-1"))
	if err != nil || code != 0 || len(sp0Plan) != 3 {
		t.Fatalf("space 0 transport failed: code=%#x err=%v plan=%d", code, err, len(sp0Plan))
	}
	wantSp0Ack := protocol.CargoTransportItemSuccess(123, 10, 1, 0, 0)
	if sp0Plan[0].Kind != 1 || sp0Plan[0].ID != protocol.CmdCargoTransportItem || !bytes.Equal(sp0Plan[0].Payload, wantSp0Ack) {
		t.Fatalf("expected ACK 549 first in space 0 plan, got %+v", sp0Plan[0])
	}
	if sp0Plan[1].ID != 14 || sp0Plan[2].ID != 13 {
		t.Fatalf("expected NOTI 14 then NOTI 13 after ACK, got %+v", sp0Plan)
	}
	if !observedGameRequest(protocol.CmdResetItemAttr) {
		t.Fatal("observedGameRequest(81) = false")
	}
}
