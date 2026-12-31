package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
)

func encodeCmd338(cubeSlot uint16, cubeTemplate uint32, targetSlot uint16) []byte {
	p := make([]byte, 8)
	binary.LittleEndian.PutUint16(p[0:2], cubeSlot)
	binary.LittleEndian.PutUint32(p[2:6], cubeTemplate)
	binary.LittleEndian.PutUint16(p[6:8], targetSlot)
	return p
}

func encodeCmd874(targetSpace byte, targetSlot uint16, targetTemplate uint32, ticketSlot uint16, option byte) []byte {
	p := make([]byte, 16)
	p[0] = targetSpace
	binary.LittleEndian.PutUint16(p[1:3], targetSlot)
	binary.LittleEndian.PutUint32(p[3:7], targetTemplate)
	binary.LittleEndian.PutUint16(p[7:9], ticketSlot)
	p[9] = option
	return p
}

func encodeCmd549(stoneSlot, targetSlot uint16, targetSpace byte, targetArg uint32) []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint16(p[0:2], stoneSlot)
	binary.LittleEndian.PutUint16(p[2:4], targetSlot)
	p[4] = targetSpace
	binary.LittleEndian.PutUint32(p[5:9], targetArg)
	return p
}

func encodeCmd272(beadSpace byte, beadSlot uint16, targetSpace byte, targetSlot uint16, selectedCard uint32) []byte {
	p := make([]byte, 16)
	p[0] = beadSpace
	binary.LittleEndian.PutUint16(p[1:3], beadSlot)
	p[3] = targetSpace
	binary.LittleEndian.PutUint16(p[4:6], targetSlot)
	binary.LittleEndian.PutUint32(p[6:10], selectedCard)
	return p
}

func encodeCmd507(slot uint16, list byte, action uint32) []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint16(p[0:2], slot)
	p[2] = list
	binary.LittleEndian.PutUint32(p[7:11], action)
	return p
}

func TestCeraActivityTitleChangeTicketAndJackpotBox(t *testing.T) {
	store, svc, role := setupBoosterTestStore(t, nil)
	role = seedEventShopBag(t, store, role, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 65, Template: ceraTitleChangeTicketTemplate, Amount: 3},
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: 500330545, RandomTitleEnchantIndex: 101, RandomTitleEnchantSub: 5},
			{Slot: 10, Template: 10000001}, // non-Neo item must be refused
		},
	})
	w := &worldSession{
		account:    role.AccountID,
		role:       role,
		loot:       svc,
		characters: &character.Service{Store: store},
	}

	// 1. Refuse unrelated equipment without consuming ticket.
	if _, code, err := w.handleUseLimitCubeWithSeed(encodeCmd338(65, ceraTitleChangeTicketTemplate, 10), []byte("bad-target"), 0, true); err == nil || code != 0x13 {
		t.Fatalf("expected 0x13 refusal on non-Neo target, got code=%#x err=%v", code, err)
	}

	// 2. Normal roll (seed=0 -> 500330550), preserves title enchant & consumes 1 ticket.
	reqNormal := encodeCmd338(65, ceraTitleChangeTicketTemplate, 9)
	plan, code, err := w.handleUseLimitCubeWithSeed(reqNormal, []byte("roll-normal-1"), 0, true)
	if err != nil || code != 0 || len(plan) != 2 {
		t.Fatalf("normal title change failed: code=%#x err=%v plan=%d", code, err, len(plan))
	}
	if plan[1].Kind != 1 || plan[1].ID != protocol.CmdUseLimitCube || len(plan[1].Payload) != 23 {
		t.Fatalf("unexpected ACK 338: %+v", plan[1])
	}
	ack := plan[1].Payload
	if ack[0] != 1 || ack[1] != 0 || binary.LittleEndian.Uint32(ack[2:6]) != 500330550 || binary.LittleEndian.Uint16(ack[6:8]) != 9 || ack[12] != 0 {
		t.Fatalf("bad ACK 338 normal payload: %x", ack)
	}
	bag, _ := inventory.ReadBag(w.role.State)
	if len(bag.Items) != 1 || bag.Items[0].Amount != 2 {
		t.Fatalf("expected 2 tickets remaining, got %+v", bag.Items)
	}
	if bag.Equipment[0].Template != 500330550 || bag.Equipment[0].RandomTitleEnchantIndex != 101 || bag.Equipment[0].RandomTitleEnchantSub != 5 {
		t.Fatalf("unexpected mutated title: %+v", bag.Equipment[0])
	}

	// 3. Replay idempotency: same raw frame must not consume another ticket or reroll.
	planReplay, code, err := w.handleUseLimitCubeWithSeed(reqNormal, []byte("roll-normal-1"), 99999, true)
	if err != nil || code != 0 || binary.LittleEndian.Uint32(planReplay[1].Payload[2:6]) != 500330550 {
		t.Fatalf("replay changed outcome: code=%#x err=%v payload=%x", code, err, planReplay[1].Payload)
	}
	bag, _ = inventory.ReadBag(w.role.State)
	if bag.Items[0].Amount != 2 {
		t.Fatalf("replay consumed extra ticket: %+v", bag.Items)
	}

	// 4. 0.5% Jackpot roll (seed=99999 -> 590705162 Platinum Title Box, isSpecial=1).
	planJackpot, code, err := w.handleUseLimitCubeWithSeed(reqNormal, []byte("roll-jackpot"), 99999, true)
	if err != nil || code != 0 {
		t.Fatalf("jackpot roll failed: code=%#x err=%v", code, err)
	}
	jackAck := planJackpot[1].Payload
	if jackAck[0] != 1 || binary.LittleEndian.Uint32(jackAck[2:6]) != ceraPlatinumTitleBoxTemplate || jackAck[12] != 1 {
		t.Fatalf("bad jackpot ACK 338: %x", jackAck)
	}
	jackSlot := binary.LittleEndian.Uint16(jackAck[6:8])
	bag, _ = inventory.ReadBag(w.role.State)
	if len(bag.Equipment) != 1 || bag.Equipment[0].Slot != 10 {
		t.Fatalf("expected source title consumed on jackpot, got %+v", bag.Equipment)
	}

	// 5. Opening the jackpot 590705162 box via CMD 160 grants Platinum Title 500330554.
	openReq := activityOpenRequest(jackSlot, 160, 0, 0)
	saved, openPlan, rec, applied, handled, err := tryCeraEventOpen(context.Background(), store, nil, svc, w.account, w.role, 160, []byte("open-plat-box"), openReq, func(uint32) uint32 { return 0 })
	if err != nil || !handled || !applied || rec.Box != ceraPlatinumTitleBoxTemplate || len(openPlan) < 2 {
		t.Fatalf("open jackpot platinum box failed: handled=%v applied=%v rec=%+v err=%v", handled, applied, rec, err)
	}
	bag, _ = inventory.ReadBag(saved.State)
	foundPlat := false
	for _, eq := range bag.Equipment {
		if eq.Template == ceraPlatinumTitleEquipTemplate {
			foundPlat = true
		}
	}
	if !foundPlat {
		t.Fatalf("Platinum Title 500330554 missing after opening 590705162: %+v", bag.Equipment)
	}
}

func TestCeraActivityRandomTitleBeadsAll63AndWornEncoding(t *testing.T) {
	// Exhaustively verify all 63 Neo: Awakened Ones Title Beads (590005816..590005878).
	for tid := uint32(590005816); tid <= 590005878; tid++ {
		if !inventory.IsRandomTitleBeadTemplate(tid) {
			t.Fatalf("bead %d not recognized", tid)
		}
		idx, sub, errCode, ok := inventory.ResolveRandomTitleEnchant(tid, 500330550, uint64(tid))
		if !ok || errCode != 0 || idx == 0 || sub == 0 {
			t.Fatalf("bead %d failed on valid title: idx=%d sub=%d err=%#x ok=%v", tid, idx, sub, errCode, ok)
		}
		_, _, badCode, badOK := inventory.ResolveRandomTitleEnchant(tid, 10000001, 0)
		if !badOK || badCode != 0x17 {
			t.Fatalf("bead %d did not refuse non-Neo item: code=%#x ok=%v", tid, badCode, badOK)
		}
	}

	store, svc, role := setupBoosterTestStore(t, nil)
	role = seedEventShopBag(t, store, role, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 70, Template: 590005816, Amount: 2}, // Index 101
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: 500330550},
		},
		Worn: []inventory.BagEquipment{
			{Slot: 24, Template: 500330553}, // Worn Title slot
		},
	})
	w := &worldSession{
		account:    role.AccountID,
		role:       role,
		loot:       svc,
		characters: &character.Service{Store: store},
	}

	// Enchant Space 0 title at slot 9.
	plan0, code, err := w.handleUseEnchantBead(encodeCmd272(0, 70, 0, 9, 0), []byte("bead-bag-1"))
	if err != nil || code != 0 || len(plan0) != 2 {
		t.Fatalf("space 0 title bead enchant failed: code=%#x err=%v plan=%d", code, err, len(plan0))
	}
	bag, _ := inventory.ReadBag(w.role.State)
	if bag.Equipment[0].RandomTitleEnchantIndex != 101 || bag.Equipment[0].RandomTitleEnchantSub == 0 {
		t.Fatalf("space 0 title missing random title enchant: %+v", bag.Equipment[0])
	}
	// Verify 0xb1[+0x56..0x59] wire bytes on EquipmentRow.
	row0 := inventory.EquipmentRow(bag.Equipment[0])
	if binary.LittleEndian.Uint16(row0[protocol.RandomTitleEnchantRowOffset:]) != 101 ||
		binary.LittleEndian.Uint16(row0[protocol.RandomTitleEnchantRowOffset+2:]) != bag.Equipment[0].RandomTitleEnchantSub {
		t.Fatalf("0xb1[+0x56] mismatch: %x", row0[0x56:0x5a])
	}

	// Enchant Worn Space 3 title at slot 24.
	plan3, code, err := w.handleUseEnchantBead(encodeCmd272(0, 70, 3, 24, 0), []byte("bead-worn-1"))
	if err != nil || code != 0 || len(plan3) < 3 {
		t.Fatalf("space 3 worn title bead enchant failed: code=%#x err=%v plan=%d", code, err, len(plan3))
	}
	bag, _ = inventory.ReadBag(w.role.State)
	if len(bag.Items) != 0 {
		t.Fatalf("expected all 2 beads consumed, got %+v", bag.Items)
	}
	if bag.Worn[0].RandomTitleEnchantIndex != 101 || bag.Worn[0].RandomTitleEnchantSub == 0 {
		t.Fatalf("worn title missing random title enchant: %+v", bag.Worn[0])
	}

	// Verify ActorWornUS224 payload #1 encodes u32(4) + u16(index) + u16(sub).
	wornPkt, err := protocol.UserInfoAdditionWithWornUS224(1, protocol.EntryAdditionBlock{Level: 100}, make([]byte, 89), [2][]protocol.EntrySkill{}, []protocol.ActorWornUS224{
		{
			Slot:                    24,
			Template:                500330553,
			RandomTitleEnchantIndex: bag.Worn[0].RandomTitleEnchantIndex,
			RandomTitleEnchantSub:   bag.Worn[0].RandomTitleEnchantSub,
		},
	})
	if err != nil {
		t.Fatalf("UserInfoAdditionWithWornUS224 failed: %v", err)
	}
	wantPayload1 := make([]byte, 8)
	binary.LittleEndian.PutUint32(wantPayload1[0:4], 4)
	binary.LittleEndian.PutUint16(wantPayload1[4:6], bag.Worn[0].RandomTitleEnchantIndex)
	binary.LittleEndian.PutUint16(wantPayload1[6:8], bag.Worn[0].RandomTitleEnchantSub)
	if !bytes.Contains(wornPkt, wantPayload1) {
		t.Fatalf("ActorWornUS224 payload #1 %x missing from packet", wantPayload1)
	}
}

func TestCeraActivityCreatureAndAuraChangeTickets(t *testing.T) {
	store, svc, role := setupBoosterTestStore(t, nil)
	emblems := &protocol.AvatarEmblemSockets{
		{Color: 1, Emblem: 10002555},
		{Color: 1, Emblem: 10002556},
	}
	role = seedEventShopBag(t, store, role, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 65, Template: ceraCreatureChangeTicketTemplate, Amount: 2},
			{Slot: 66, Template: ceraAuraChangeTicketTemplate, Amount: 2},
		},
		Creatures: []inventory.BagEquipment{
			{Slot: 0, Template: 500990705, CreatureID: 777, CreatureEXP: 1234},
		},
		Avatars: []inventory.BagEquipment{
			{Slot: 2, Template: 501590377, EmblemSockets: emblems},
			{Slot: 3, Template: 501590379}, // already platinum aura -> not transformable
		},
	})
	w := &worldSession{
		account:    role.AccountID,
		role:       role,
		loot:       svc,
		characters: &character.Service{Store: store},
	}

	// 1. Creature Change Ticket (Space 7): 500990705 -> 500990706 (seed=0), preserves CreatureID/EXP.
	creReq := encodeCmd874(protocol.CreatureSpace, 0, 500990705, 65, 0xff)
	crePlan, code, err := w.handleTransformationItemWithSeed(creReq, []byte("cre-1"), 0, true)
	if err != nil || code != 0 || len(crePlan) < 3 {
		t.Fatalf("creature transform failed: code=%#x err=%v plan=%d", code, err, len(crePlan))
	}
	lastAck := crePlan[len(crePlan)-1]
	if lastAck.Kind != 1 || lastAck.ID != protocol.CmdTransformationItem ||
		!bytes.Equal(lastAck.Payload, []byte{1, 0, protocol.CreatureSpace, 0, 0, 0}) {
		t.Fatalf("unexpected ACK 874 creature: %+v %x", lastAck, lastAck.Payload)
	}
	bag, _ := inventory.ReadBag(w.role.State)
	if bag.Creatures[0].Template != 500990706 || bag.Creatures[0].CreatureID != 777 || bag.Creatures[0].CreatureEXP != 1234 {
		t.Fatalf("creature state corrupted: %+v", bag.Creatures[0])
	}

	// 2. Aura Change Ticket (Space 1): 501590377 -> 501590379 rare (seed=99499), preserves EmblemSockets.
	auraReq := encodeCmd874(1, 2, 501590377, 66, 0xff)
	auraPlan, code, err := w.handleTransformationItemWithSeed(auraReq, []byte("aura-rare"), 99499, true)
	if err != nil || code != 0 || len(auraPlan) != 3 {
		t.Fatalf("aura transform failed: code=%#x err=%v plan=%d", code, err, len(auraPlan))
	}
	if !bytes.Equal(auraPlan[2].Payload, []byte{1, 0, 1, 2, 0, 0}) {
		t.Fatalf("unexpected ACK 874 aura: %x", auraPlan[2].Payload)
	}
	bag, _ = inventory.ReadBag(w.role.State)
	if bag.Avatars[0].Template != 501590379 || bag.Avatars[0].EmblemSockets == nil || bag.Avatars[0].EmblemSockets[0].Emblem != 10002555 {
		t.Fatalf("aura emblems lost or template wrong: %+v", bag.Avatars[0])
	}

	// 3. Refusal on non-input aura (501590379) without consuming ticket.
	if _, code, err := w.handleTransformationItemWithSeed(encodeCmd874(1, 3, 501590379, 66, 0xff), []byte("aura-bad"), 0, true); err == nil || code != 0x13 {
		t.Fatalf("expected 0x13 refusal on 501590379, got code=%#x err=%v", code, err)
	}
	bag, _ = inventory.ReadBag(w.role.State)
	for _, it := range bag.Items {
		if it.Slot == 66 && it.Amount != 1 {
			t.Fatalf("refused transform consumed ticket: %+v", it)
		}
	}
}

func TestCeraActivityAvatarExpandAndTranscendentStone(t *testing.T) {
	store, svc, role := setupBoosterTestStore(t, nil)
	vRules := inventory.VaultRules{
		SourceSHA256:  role.ConfigVersion,
		InitialSlots:  8,
		VerifiedSlots: []uint16{8, 24, 40},
	}
	vaultSvc := &inventory.VaultService{Store: store, Rules: vRules, Catalog: &svc.Catalog}
	emblems := &protocol.AvatarEmblemSockets{{Color: 2, Emblem: 10002599}}
	role = seedEventShopBag(t, store, role, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 65, Template: ceraAvatarExpandTicketTemplate, Amount: 2},
			{Slot: 66, Template: ceraAvatarTransportStoneTemplate, Amount: 2},
		},
		Avatars: []inventory.BagEquipment{
			{Slot: 0, Template: 501590377, EmblemSockets: emblems},
		},
	})
	w := &worldSession{
		account:    role.AccountID,
		role:       role,
		loot:       svc,
		characters: &character.Service{Store: store},
		vaults:     vaultSvc,
	}

	// 1. CMD 507 on 590704238 expands Avatar Inventory 280 -> 288 and emits NOTI 66 sub 15 (168) + NOTI 13 Space 1.
	expPlan, err := w.useStackableAction(encodeCmd507(65, 0, 1), []byte("expand-av-1"))
	if err != nil {
		t.Fatalf("avatar expand CMD 507 failed: %v", err)
	}
	var gotNoti66, gotSpace1 bool
	for _, pkt := range expPlan {
		if pkt.Kind == 0 && pkt.ID == 66 && bytes.Equal(pkt.Payload, protocol.AvatarInventoryExpandNoti(168)) {
			gotNoti66 = true
		}
		if pkt.Kind == 0 && pkt.ID == 13 && len(pkt.Payload) >= 3 && pkt.Payload[0] == 1 && binary.LittleEndian.Uint16(pkt.Payload[1:3]) == 288 {
			gotSpace1 = true
		}
	}
	if !gotNoti66 || !gotSpace1 {
		t.Fatalf("missing NOTI 66 sub15 or NOTI 13 space 1 (cap 288): got66=%v got1=%v", gotNoti66, gotSpace1)
	}
	bag, _ := inventory.ReadBag(w.role.State)
	if bag.AvatarCapacity() != 288 || bag.ExpandedAvatarSlots != 8 {
		t.Fatalf("avatar expansion not persisted: %+v", bag)
	}

	// 2. CMD 549 on 590704239 refuses with 0x04 when Account Vault is locked (0 slots).
	transReq := encodeCmd549(66, 0, 1, 0)
	if _, code, err := w.handleCargoTransportItem(transReq, []byte("trans-locked")); err == nil || code != 0x04 {
		t.Fatalf("expected 0x04 refusal when account vault locked, got code=%#x err=%v", code, err)
	}

	// 3. Unlock Account Vault (8 slots) and transcend avatar slot 0 -> Account Vault slot 0.
	if _, err := vaultSvc.UpgradeAccount(context.Background(), w.account, 8); err != nil {
		t.Fatalf("unlock account vault failed: %v", err)
	}
	transPlan, code, err := w.handleCargoTransportItem(transReq, []byte("trans-ok-1"))
	if err != nil || code != 0 || len(transPlan) != 4 {
		t.Fatalf("avatar transcend failed: code=%#x err=%v plan=%d", code, err, len(transPlan))
	}
	wantAck549 := protocol.CargoTransportItemSuccess(66, 0, 1, 0, 1)
	if transPlan[3].Kind != 1 || transPlan[3].ID != protocol.CmdCargoTransportItem || !bytes.Equal(transPlan[3].Payload, wantAck549) {
		t.Fatalf("unexpected ACK 549: got %x want %x", transPlan[3].Payload, wantAck549)
	}
	bag, _ = inventory.ReadBag(w.role.State)
	if len(bag.Avatars) != 0 {
		t.Fatalf("avatar still in Space 1 after transcend: %+v", bag.Avatars)
	}

	// 4. Withdraw avatar from Account Vault slot 0 -> Space 1 slot 5 via VaultService.MoveItem, verifying emblem preserved!
	saved, _, _, _, err := vaultSvc.MoveItem(context.Background(), w.role, svc.BagRules, "withdraw-av-1", protocol.ItemMoveRequest{
		SourceList:      protocol.AccountVaultSpace,
		SourceSlot:      0,
		SourceItem:      501590377,
		Count:           1,
		DestinationList: 1,
		DestinationSlot: 5,
	})
	if err != nil {
		t.Fatalf("withdraw avatar from account vault failed: %v", err)
	}
	bag, _ = inventory.ReadBag(saved.State)
	if len(bag.Avatars) != 1 || bag.Avatars[0].Slot != 5 || bag.Avatars[0].Template != 501590377 ||
		bag.Avatars[0].EmblemSockets == nil || bag.Avatars[0].EmblemSockets[0].Emblem != 10002599 {
		t.Fatalf("withdrawn avatar state mismatch: %+v", bag.Avatars)
	}

	// 5. Verify request_scope retains CMD 338, 549, 874.
	for _, cmd := range []uint16{protocol.CmdUseLimitCube, protocol.CmdCargoTransportItem, protocol.CmdTransformationItem} {
		if !observedGameRequest(cmd) {
			t.Fatalf("observedGameRequest(%d) = false", cmd)
		}
	}
}

func TestEvent615MythicTransformationTicket(t *testing.T) {
	store, svc, role := setupBoosterTestStore(t, nil)
	const srcMythic uint32 = 100050897
	role = seedEventShopBag(t, store, role, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: 70, Template: ev615MythicTransformTicketTemplate, Amount: 1},
		},
		Equipment: []inventory.BagEquipment{
			{Slot: 9, Template: srcMythic, Upgrade: 10, AmplifyType: 3, AmplifyValue: 88, Durability: 35},
		},
	})
	w := &worldSession{
		account:    role.AccountID,
		role:       role,
		loot:       svc,
		characters: &character.Service{Store: store},
	}
	req := make([]byte, 10)
	req[0] = 0 // Space 0 Bag Equipment
	binary.LittleEndian.PutUint16(req[1:3], 9)
	binary.LittleEndian.PutUint32(req[3:7], srcMythic)
	binary.LittleEndian.PutUint16(req[7:9], 70)
	req[9] = 0xff

	plan, code, err := w.handleTransformationItemWithSeed(req, []byte("mythic-tf-1"), 0, true)
	if err != nil || code != 0 || len(plan) != 2 {
		t.Fatalf("mythic transform failed: code=%#x err=%v plan=%d", code, err, len(plan))
	}
	bag, _ := inventory.ReadBag(w.role.State)
	if len(bag.Items) != 0 {
		t.Fatalf("expected 50061233 ticket consumed, got %+v", bag.Items)
	}
	if len(bag.Equipment) != 1 {
		t.Fatalf("expected 1 equipment, got %+v", bag.Equipment)
	}
	eq := bag.Equipment[0]
	if eq.Template == srcMythic {
		t.Fatalf("expected output mythic != input %d ([except input item])", srcMythic)
	}
	if eq.Upgrade != 10 || eq.AmplifyType != 3 || eq.AmplifyValue != 88 || eq.Durability != 35 {
		t.Fatalf("expected attributes preserved on mythic transform, got %+v", eq)
	}
	if plan[1].Kind != 1 || plan[1].ID != protocol.CmdTransformationItem ||
		!bytes.Equal(plan[1].Payload, protocol.TransformationItemSuccess(0, 9, 0)) {
		t.Fatalf("unexpected ACK 874 for mythic transform: %+v", plan[1])
	}
}
