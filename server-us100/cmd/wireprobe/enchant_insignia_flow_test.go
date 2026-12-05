package main

import (
	"bytes"
	"encoding/binary"
	"testing"

	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
)

func TestUseEnchantBeadEndToEnd(t *testing.T) {
	const (
		singleBead     uint32 = 10327785 // -> Monster Card 10327792
		singleCard     uint32 = 10327792
		selectBead     uint32 = 10096030 // selectable cards 10096033..10096046
		selectedCard   uint32 = 10096040
		creatureBead   uint32 = 2600295  // -> Monster Card 3601
		creatureCard   uint32 = 3601
		bagWeaponTpl   uint32 = 101010938
		wornShoulder   uint32 = 100331339
		creatureTpl    uint32 = 500990710
	)
	seedBag := inventory.Bag{
		Items: []inventory.BagItem{
			{Slot: 72, Template: singleBead, Amount: 2},
			{Slot: 73, Template: selectBead, Amount: 1},
			{Slot: 74, Template: creatureBead, Amount: 1},
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: bagWeaponTpl, Durability: 45},
		},
		Worn: []inventory.BagEquipment{
			{Slot: 14, Template: wornShoulder, Durability: 35},
		},
		Creatures: []inventory.BagEquipment{
			{Slot: 0, Template: creatureTpl, CreatureID: 7},
		},
	}
	ws, store := newEmblemTestWorldSession(t, seedBag)

	make272 := func(beadSlot uint16, targetSpace byte, targetSlot uint16, selCard uint32) []byte {
		req := make([]byte, 16)
		req[0] = 0
		binary.LittleEndian.PutUint16(req[1:3], beadSlot)
		req[3] = targetSpace
		binary.LittleEndian.PutUint16(req[4:6], targetSlot)
		binary.LittleEndian.PutUint32(req[6:10], selCard)
		return req
	}

	// 1. Enchant Bag Equipment (Space 0 slot 9) with single-card bead at slot 72.
	reqBag := make272(72, 0, 9, 0)
	frame1 := append([]byte{0x01, 0x10, 0x01, 0x01}, reqBag...)
	plan1, code1, err1 := ws.handleUseEnchantBead(reqBag, frame1)
	if err1 != nil || code1 != 0 {
		t.Fatalf("handleUseEnchantBead(bag) failed: code=0x%x err=%v", code1, err1)
	}
	if len(plan1) != 2 || plan1[0].ID != 14 || plan1[0].Payload[0] != 0 || plan1[1].ID != protocol.CmdUseEnchantBead {
		t.Fatalf("unexpected bag enchant plan: %+v", plan1)
	}
	if !bytes.Equal(plan1[1].Payload, protocol.UseEnchantBeadSuccess(0, 9)) {
		t.Fatalf("ACK 272(bag) = %x, want %x", plan1[1].Payload, protocol.UseEnchantBeadSuccess(0, 9))
	}
	bag1, _ := inventory.ReadBag(ws.role.State)
	if bag1.Equipment[0].EnchantCard != singleCard {
		t.Fatalf("bag equipment EnchantCard = %d, want %d", bag1.Equipment[0].EnchantCard, singleCard)
	}
	// Idempotent replay of exact same frame must NOT consume a second bead.
	if _, codeR, errR := ws.handleUseEnchantBead(reqBag, frame1); errR != nil || codeR != 0 {
		t.Fatalf("idempotent replay failed: code=0x%x err=%v", codeR, errR)
	}
	bagReplay, _ := inventory.ReadBag(ws.role.State)
	if bagReplay.Items[0].Slot != 72 || bagReplay.Items[0].Amount != 1 {
		t.Fatalf("idempotent replay mutated bead count: %+v", bagReplay.Items[0])
	}

	// 2. Enchant Worn Equipment (Space 3 slot 14) with selectable bead at slot 73.
	reqWorn := make272(73, 3, 14, selectedCard)
	plan2, code2, err2 := ws.handleUseEnchantBead(reqWorn, append([]byte{0x01, 0x10, 0x01, 0x02}, reqWorn...))
	if err2 != nil || code2 != 0 {
		t.Fatalf("handleUseEnchantBead(worn) failed: code=0x%x err=%v", code2, err2)
	}
	if len(plan2) != 4 || plan2[0].ID != 14 || plan2[0].Payload[0] != 3 || plan2[1].ID != protocol.CmdUseEnchantBead {
		t.Fatalf("unexpected worn enchant plan: %+v", plan2)
	}
	bag2, _ := inventory.ReadBag(ws.role.State)
	if bag2.Worn[0].EnchantCard != selectedCard {
		t.Fatalf("worn equipment EnchantCard = %d, want %d", bag2.Worn[0].EnchantCard, selectedCard)
	}
	// Verify EntryAdditionStatsUS100 (NOTI 2 mode 1) carries EnchantCard for relog persistence.
	charSvc := &character.Service{Store: store}
	entryStats, err := charSvc.EntryAdditionStatsUS100(ws.role)
	if err != nil {
		t.Fatalf("EntryAdditionStatsUS100: %v", err)
	}
	var wantCardBytes [4]byte
	binary.LittleEndian.PutUint32(wantCardBytes[:], selectedCard)
	if !bytes.Contains(entryStats, wantCardBytes[:]) {
		t.Fatal("EntryAdditionStatsUS100 missing persisted EnchantCard")
	}

	// 3. Enchant Creature in Space 7 slot 0 with bead at slot 74.
	reqCre := make272(74, protocol.CreatureSpace, 0, 0)
	plan3, code3, err3 := ws.handleUseEnchantBead(reqCre, append([]byte{0x01, 0x10, 0x01, 0x03}, reqCre...))
	if err3 != nil || code3 != 0 {
		t.Fatalf("handleUseEnchantBead(creature) failed: code=0x%x err=%v", code3, err3)
	}
	if len(plan3) != 3 || plan3[0].ID != 14 || plan3[0].Payload[0] != protocol.CreatureSpace {
		t.Fatalf("unexpected creature enchant plan: %+v", plan3)
	}
	bag3, _ := inventory.ReadBag(ws.role.State)
	if bag3.Creatures[0].EnchantCard != creatureCard {
		t.Fatalf("creature EnchantCard = %d, want %d", bag3.Creatures[0].EnchantCard, creatureCard)
	}
}

func TestMountFlagGemEndToEnd(t *testing.T) {
	const (
		wornInsignia uint32 = 100380044
		bagInsignia  uint32 = 100380045
		gem0         uint32 = 90000
		gem1         uint32 = 90001
		gem2         uint32 = 90050
		gem3         uint32 = 94209
	)
	seedBag := inventory.Bag{
		Worn: []inventory.BagEquipment{
			{Slot: inventory.WornInsigniaSlot, Template: wornInsignia},
		},
		Insignias: []inventory.BagEquipment{
			{Slot: 0, Template: bagInsignia},
		},
		Gems: []inventory.BagItem{
			{Slot: 56, Template: gem0, Amount: 2},
			{Slot: 57, Template: gem1, Amount: 1},
			{Slot: 58, Template: gem2, Amount: 1},
			{Slot: 59, Template: gem3, Amount: 2},
		},
	}
	ws, store := newEmblemTestWorldSession(t, seedBag)

	make823 := func(insTpl uint32, gemSlot uint16, gemTpl uint32, sockIdx byte) []byte {
		req := make([]byte, 16)
		binary.LittleEndian.PutUint32(req[0:4], insTpl)
		binary.LittleEndian.PutUint16(req[4:6], gemSlot)
		binary.LittleEndian.PutUint32(req[6:10], gemTpl)
		req[10] = sockIdx
		return req
	}

	// 1. Mount all 4 gems onto Worn Insignia (Space 3 slot 31).
	steps := []struct {
		slot uint16
		gem  uint32
		idx  byte
	}{
		{56, gem0, 0},
		{57, gem1, 1},
		{58, gem2, 2},
		{59, gem3, 3},
	}
	var lastPlan []outboundPacket
	for i, st := range steps {
		req := make823(wornInsignia, st.slot, st.gem, st.idx)
		frame := append([]byte{0x01, 0x37, 0x03, byte(i + 1)}, req...)
		plan, code, err := ws.handleMountFlagGem(req, frame)
		if err != nil || code != 0 {
			t.Fatalf("mount step %d failed: code=0x%x err=%v", i, code, err)
		}
		if len(plan) != 4 || plan[0].ID != 14 || plan[0].Payload[0] != 3 || plan[1].ID != 14 || plan[1].Payload[0] != protocol.InsigniaSpace || plan[2].ID != protocol.CmdMountFlagGem || !bytes.Equal(plan[2].Payload, protocol.MountFlagGemSuccess()) {
			t.Fatalf("step %d unexpected plan: %+v", i, plan)
		}
		lastPlan = plan
		// Verify idempotent replay on step 0 does NOT consume extra gem.
		if i == 0 {
			if _, codeR, errR := ws.handleMountFlagGem(req, frame); errR != nil || codeR != 0 {
				t.Fatalf("idempotent replay step 0 failed: code=0x%x err=%v", codeR, errR)
			}
			bCheck, _ := inventory.ReadBag(ws.role.State)
			if bCheck.Gems[0].Slot != 56 || bCheck.Gems[0].Amount != 1 {
				t.Fatalf("idempotent replay consumed extra gem: %+v", bCheck.Gems[0])
			}
		}
	}

	wantGems := [protocol.FlagGemSocketCount]uint32{gem0, gem1, gem2, gem3}
	wantRaw, _ := protocol.EncodeFlagGems(wantGems)
	if !bytes.Contains(lastPlan[0].Payload, wantRaw[:]) {
		t.Fatal("NOTI 14 space 3 missing 8-byte encoded FlagGems at +0x5a")
	}

	bagAfter, _ := inventory.ReadBag(ws.role.State)
	if bagAfter.Worn[0].FlagGems != wantGems {
		t.Fatalf("persisted worn Insignia FlagGems = %+v, want %+v", bagAfter.Worn[0].FlagGems, wantGems)
	}

	// Verify relog persistence in WornPayload AND EntryAdditionStatsUS100 (NOTI 2 mode 1 payload #2).
	wornPayload, err := inventory.WornPayload(ws.role.State)
	if err != nil || !bytes.Contains(wornPayload, wantRaw[:]) {
		t.Fatalf("WornPayload missing persisted FlagGems: err=%v", err)
	}
	charSvc := &character.Service{Store: store}
	entryStats, err := charSvc.EntryAdditionStatsUS100(ws.role)
	if err != nil {
		t.Fatalf("EntryAdditionStatsUS100: %v", err)
	}
	wantActorBlock := make([]byte, 12)
	binary.LittleEndian.PutUint32(wantActorBlock[0:4], 8)
	copy(wantActorBlock[4:12], wantRaw[:])
	if !bytes.Contains(entryStats, wantActorBlock) {
		t.Fatal("EntryAdditionStatsUS100 missing 8-byte FlagGems payload #2")
	}

	// 2. Mount gem into Unworn Insignia in Space 0x25 slot 0 using remaining gem0 at slot 56.
	reqBagIns := make823(bagInsignia, 56, gem0, 1)
	planBag, codeBag, errBag := ws.handleMountFlagGem(reqBagIns, append([]byte{0x01, 0x37, 0x03, 0x10}, reqBagIns...))
	if errBag != nil || codeBag != 0 {
		t.Fatalf("mount on bag insignia failed: code=0x%x err=%v", codeBag, errBag)
	}
	if len(planBag) != 2 || planBag[0].ID != 14 || planBag[0].Payload[0] != protocol.InsigniaSpace || planBag[1].ID != protocol.CmdMountFlagGem {
		t.Fatalf("unexpected bag insignia plan: %+v", planBag)
	}
	bagFinal, _ := inventory.ReadBag(ws.role.State)
	if bagFinal.Insignias[0].FlagGems[1] != gem0 {
		t.Fatalf("bag insignia socket 1 = %d, want %d", bagFinal.Insignias[0].FlagGems[1], gem0)
	}

	// 3. Refusal checks: socket >= 4 -> 0x8c, missing insignia -> 0x12.
	if _, code, err := ws.handleMountFlagGem(make823(wornInsignia, 59, gem3, 4), []byte("bad-idx")); err == nil || code != 0x8c {
		t.Fatalf("expected 0x8c for socket 4, got code=0x%x err=%v", code, err)
	}
	if _, code, err := ws.handleMountFlagGem(make823(100380099, 59, gem3, 0), []byte("bad-ins")); err == nil || code != 0x12 {
		t.Fatalf("expected 0x12 for missing insignia, got code=0x%x err=%v", code, err)
	}
}
