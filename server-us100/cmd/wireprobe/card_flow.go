package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"fmt"
	"sort"
	"time"
)

func (w *worldSession) resetCards() {
	w.cardPlan = nil
	w.cardReceipt = nil
	w.paidCardReceipt = nil
	w.cardScrolled = false
	w.cardLayoutSent = false
}
func (w *worldSession) cardsReady() error {
	if w == nil || w.loot == nil || w.activeDungeon == nil || !w.activeDungeon.Completed() || !w.resultSent || w.cardPlan == nil || w.cardPlan.Run != w.activeDungeon.RunID {
		return fmt.Errorf("cards before owned settlement")
	}
	return nil
}
func (w *worldSession) aiPaidCardRewards() []protocol.CardReward {
	if w == nil || w.cardPlan == nil {
		return nil
	}
	if len(w.cardPlan.PaidItems) == 0 && w.cardPlan.GoldCardCost == 0 {
		return nil
	}
	if len(w.cardPlan.PaidItems) > 0 {
		out := make([]protocol.CardReward, 0, 1+len(w.cardPlan.PaidItems))
		out = append(out, protocol.CardReward{Template: 0, Amount: 0})
		for _, it := range w.cardPlan.PaidItems {
			out = append(out, protocol.CardReward{Template: it.Template, Amount: it.Amount})
		}
		return out
	}
	return []protocol.CardReward{{Template: 0, Amount: w.cardPlan.Gold}}
}

func (w *worldSession) cardSnapshot() []byte {
	freeIndex := -1
	if w.cardReceipt != nil {
		freeIndex = int(w.cardReceipt.Index)
	}
	paidIndex := -1
	var paidRewards []protocol.CardReward
	if w.paidCardReceipt != nil {
		paidIndex = int(w.paidCardReceipt.Index)
		if w.cardPlan != nil && len(w.cardPlan.PaidItems) > 0 {
			paidRewards = make([]protocol.CardReward, 0, 1+len(w.cardPlan.PaidItems))
			paidRewards = append(paidRewards, protocol.CardReward{Template: 0, Amount: 0})
			for _, it := range w.cardPlan.PaidItems {
				paidRewards = append(paidRewards, protocol.CardReward{Template: it.Template, Amount: it.Amount})
			}
		}
	}
	neoExtra := w.cardPlan != nil && (w.cardPlan.NeoBonusGold > 0 || w.cardPlan.VIPBonusGold > 0 || len(w.cardPlan.NeoItems) > 0)
	if w.hasMultiplayerParty() {
		if p, err := w.partySharedCardSnapshot(freeIndex, paidIndex, neoExtra, paidRewards); err == nil {
			return p
		}
	}
	var aiPaid []protocol.CardReward
	if w.hasAIParty() {
		aiPaid = w.aiPaidCardRewards()
	}
	localSlot := w.partySlotOf(w.role.WireID)
	if localSlot < 0 || localSlot >= 4 {
		localSlot = 0
	}
	p, _ := protocol.CardSelectedPartyFullForSlot(localSlot, freeIndex, paidIndex, w.partyMemberCount(), neoExtra, paidRewards, aiPaid)
	return p
}
func (w *worldSession) cardStage(id uint16, p []byte) ([]outboundPacket, error) {
	if e := w.cardsReady(); e != nil {
		return nil, e
	}
	if len(p) != 0 {
		return nil, fmt.Errorf("card stage has unexpected body")
	}
	if id == 69 {
		return []outboundPacket{{"card_scroll_ack", 1, 69, []byte{1}}}, nil
	}
	if id != 70 || !w.cardScrolled {
		return nil, fmt.Errorf("card layout before scroll")
	}
	// Do NOT emit a premature ACK 71 before the player clicks a card:
	// ACK 71 sets CardUI+0x115a=1 and pre-fills teammate owner arrays
	// (0xfb8/0xfd8), and locks CardUI+0xe38 when localSlot > 0.
	// AI teammate cards are returned cleanly alongside the player's card
	// when CMD 71 is processed.
	return []outboundPacket{{"card_layout_ack", 1, 70, protocol.CardLayoutForParty(w.partyMemberCount())}}, nil
}
func cardItemRow(it inventory.BagItem) [protocol.CurrentItemRecordSize]byte {
	row := protocol.OrdinaryItem(it.Slot, it.Template, it.Amount)
	if it.SortLocked {
		row[protocol.ItemSortLockOffset] = 1
	}
	return row
}

func cardSpace0UpdateRows(prev, next inventory.Bag, items []loot.CardItem, applied bool, acctMats map[uint32]uint32) [][protocol.CurrentItemRecordSize]byte {
	bySlot := make(map[uint16][protocol.CurrentItemRecordSize]byte, 4+len(items))
	addRow := func(row [protocol.CurrentItemRecordSize]byte) {
		slot := uint16(row[0]) | uint16(row[1])<<8
		bySlot[slot] = row
	}

	if next.Gold != prev.Gold {
		addRow(protocol.OrdinaryItem(inventory.GoldSlot, inventory.GoldTemplate, next.Gold))
	}

	if applied {
		prevEquip := make(map[uint16]uint32, len(prev.Equipment))
		for _, eq := range prev.Equipment {
			prevEquip[eq.Slot] = eq.Template
		}
		for _, eq := range next.Equipment {
			if tpl, ok := prevEquip[eq.Slot]; !ok || tpl != eq.Template {
				addRow(inventory.EquipmentRow(eq))
			}
		}

		prevItems := make(map[uint16]inventory.BagItem, len(prev.Items))
		for _, it := range prev.Items {
			prevItems[it.Slot] = it
		}
		for _, it := range next.Items {
			if pIt, ok := prevItems[it.Slot]; !ok || pIt.Template != it.Template || pIt.Amount != it.Amount {
				addRow(cardItemRow(it))
			}
		}
	} else {
		wanted := make(map[uint32]bool, len(items))
		for _, it := range items {
			if it.Template != 0 {
				wanted[it.Template] = true
			}
		}
		addRow(protocol.OrdinaryItem(inventory.GoldSlot, inventory.GoldTemplate, next.Gold))
		for _, eq := range next.Equipment {
			if wanted[eq.Template] {
				addRow(inventory.EquipmentRow(eq))
			}
		}
		for _, it := range next.Items {
			if wanted[it.Template] {
				addRow(cardItemRow(it))
			}
		}
	}

	if len(acctMats) > 0 {
		for _, it := range items {
			if inventory.IsAccountCubeOrSoul(it.Template) {
				if slot, ok := inventory.AccountCubeSoulSlot(it.Template); ok {
					if amt := acctMats[it.Template]; amt > 0 {
						addRow(protocol.OrdinaryItem(slot, it.Template, amt))
					}
				}
			}
		}
	}

	if len(bySlot) == 0 {
		addRow(protocol.OrdinaryItem(inventory.GoldSlot, inventory.GoldTemplate, next.Gold))
	}

	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(bySlot))
	for _, row := range bySlot {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		return (uint16(rows[i][0]) | uint16(rows[i][1])<<8) < (uint16(rows[j][0]) | uint16(rows[j][1])<<8)
	})
	return rows
}

func cardTalismanUpdateRows(prev, next inventory.Bag, items []loot.CardItem, applied bool) [][protocol.CurrentItemRecordSize]byte {
	nextRows := next.TalismanRows()
	if len(nextRows) == 0 {
		return nil
	}
	if !applied {
		wanted := make(map[uint32]bool, len(items))
		for _, it := range items {
			if it.Template != 0 && (inventory.IsTalismanTemplate(it.Template) || inventory.IsRuneTemplate(it.Template)) {
				wanted[it.Template] = true
			}
		}
		var out [][protocol.CurrentItemRecordSize]byte
		for _, row := range nextRows {
			tpl := binary.LittleEndian.Uint32(row[2:])
			if wanted[tpl] {
				out = append(out, row)
			}
		}
		return out
	}
	prevRows := make(map[uint16][protocol.CurrentItemRecordSize]byte, len(prev.TalismanRows()))
	for _, row := range prev.TalismanRows() {
		slot := binary.LittleEndian.Uint16(row[:2])
		prevRows[slot] = row
	}
	var out [][protocol.CurrentItemRecordSize]byte
	for _, row := range nextRows {
		slot := binary.LittleEndian.Uint16(row[:2])
		if prevRow, ok := prevRows[slot]; !ok || prevRow != row {
			out = append(out, row)
		}
	}
	return out
}

func (w *worldSession) cardGrantPackets(ctx context.Context, prevBag inventory.Bag, role storage.Character, items []loot.CardItem, applied bool, ack outboundPacket) ([]outboundPacket, error) {
	nextBag, e := inventory.ReadBag(role.State)
	if e != nil {
		return nil, e
	}
	var acctMats map[uint32]uint32
	if w.loot != nil && w.loot.Store != nil && role.AccountID != 0 {
		for _, it := range items {
			if inventory.IsAccountCubeOrSoul(it.Template) {
				if mats, err := w.loot.Store.AccountMaterials(role.AccountID); err == nil {
					acctMats = mats
				}
				break
			}
		}
	}
	rows := cardSpace0UpdateRows(prevBag, nextBag, items, applied, acctMats)
	bagPayload, e := protocol.US224InventoryUpdate(rows)
	if e != nil {
		return nil, e
	}
	out := []outboundPacket{{"card_inventory_updated", 0, 14, bagPayload}}
	hasTalisman := false
	for _, it := range items {
		if inventory.IsTalismanTemplate(it.Template) || inventory.IsRuneTemplate(it.Template) {
			hasTalisman = true
			break
		}
	}
	if hasTalisman {
		if talRows := cardTalismanUpdateRows(prevBag, nextBag, items, applied); len(talRows) > 0 {
			if talUpd, terr := protocol.US224TalismanUpdate(talRows); terr == nil {
				out = append(out, outboundPacket{"card_talismans_updated", 0, 14, talUpd})
			}
		}
	}
	out = append(out, ack)
	return out, nil
}

func (w *worldSession) grantFreeCard(index byte) ([]outboundPacket, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prevBag, _ := inventory.ReadBag(w.role.State)
	role, receipt, applied, e := w.loot.PickCard(ctx, w.role, w.activeDungeon, *w.cardPlan, index)
	if e != nil {
		return nil, e
	}
	w.role = role
	w.cardReceipt = &receipt
	neoExtra := w.cardPlan != nil && (w.cardPlan.NeoBonusGold > 0 || w.cardPlan.VIPBonusGold > 0 || len(w.cardPlan.NeoItems) > 0)
	w.partyRecordCardPick(0, index, nil, neoExtra)
	granted := make([]loot.CardItem, 0, len(w.cardPlan.Items)+len(w.cardPlan.NeoItems))
	granted = append(granted, w.cardPlan.Items...)
	granted = append(granted, w.cardPlan.NeoItems...)
	out, err := w.cardGrantPackets(ctx, prevBag, role, granted, applied, outboundPacket{"card_selection_ack", 1, 71, w.cardSnapshot()})
	if err == nil {
		w.partyBroadcastCardSnapshot()
	}
	return out, err
}

func (w *worldSession) grantPaidCard(index byte) ([]outboundPacket, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prevBag, _ := inventory.ReadBag(w.role.State)
	role, receipt, applied, e := w.loot.PickPaidCard(ctx, w.role, w.activeDungeon, *w.cardPlan, index)
	if e != nil {
		return nil, e
	}
	w.role = role
	w.paidCardReceipt = &receipt
	var paidRewards []protocol.CardReward
	if w.cardPlan != nil && len(w.cardPlan.PaidItems) > 0 {
		paidRewards = make([]protocol.CardReward, 0, 1+len(w.cardPlan.PaidItems))
		paidRewards = append(paidRewards, protocol.CardReward{Template: 0, Amount: 0})
		for _, it := range w.cardPlan.PaidItems {
			paidRewards = append(paidRewards, protocol.CardReward{Template: it.Template, Amount: it.Amount})
		}
	}
	w.partyRecordCardPick(1, index, paidRewards, false)
	plan, e := w.cardGrantPackets(ctx, prevBag, role, w.cardPlan.PaidItems, applied, outboundPacket{"card_selection_ack", 1, 71, w.cardSnapshot()})
	if e != nil {
		return nil, e
	}
	w.partyBroadcastCardSnapshot()
	if applied {
		plan = append(plan, w.onPassGoldCardFlip(time.Now())...)
	}
	return plan, nil
}
func (w *worldSession) cardPick(p []byte) ([]outboundPacket, error) {
	if e := w.cardsReady(); e != nil {
		return nil, e
	}
	r, e := protocol.DecodeCardSelection(p)
	if e != nil {
		return nil, e
	}
	if !w.cardLayoutSent {
		return nil, fmt.Errorf("card choice before reveal")
	}
	switch r.Side {
	case 0:
		return w.grantFreeCard(r.Index)
	case 1:
		if len(w.cardPlan.PaidItems) == 0 {
			return nil, fmt.Errorf("paid card unavailable for this run")
		}
		return w.grantPaidCard(r.Index)
	default:
		return nil, fmt.Errorf("unsupported card side")
	}
}
func (w *worldSession) settlementExit(p []byte) (*dungeon.Session, []outboundPacket, error) {
	r, e := protocol.DecodeSettlementExit(p)
	if e != nil {
		return nil, nil, e
	}
	if w.nativeLegacyDungeonRun() {
		return w.legacyDungeonExit(r)
	}
	if w.nativeWisdomEntryRun() {
		if !w.wisdomTerminalSettled() || !w.completionSent || !w.resultSent {
			return nil, nil, fmt.Errorf("Wisdom preview exit before owned settlement")
		}
		return w.legacyResultExit(r)
	}
	if w.activeDungeon != nil && w.activeDungeon.Definition.Tournament {
		return w.tournamentSettlementExit(r)
	}
	if e = w.cardsReady(); e != nil {
		return nil, nil, e
	}
	ack := outboundPacket{"settlement_focus_ack", 1, 72, protocol.SettlementExitSuccess(r)}
	if r.State == 2 {
		return nil, []outboundPacket{ack}, nil
	}
	// Preflight routing before granting an automatic unclaimed free card.
	var pending *dungeon.Session
	var nextCatalog *catalog.DungeonCatalog
	var nextRole storage.Character
	var nextPeerTickets map[*worldSession][]outboundPacket
	var route []outboundPacket
	switch r.Option {
	case 0:
		var aiSyncPkts []outboundPacket
		if w.hasAIParty() {
			aiSyncPkts = w.syncAIPartyLevelPackets()
		}
		copy := *w
		copy.activeDungeon = nil
		copy.activeDungeonCatalog = nil
		request := make([]byte, 32)
		binary.LittleEndian.PutUint32(request, w.activeDungeon.Definition.ID)
		request[4] = w.activeDungeon.Difficulty
		request[7] = w.activeDungeon.HellMode2
		binary.LittleEndian.PutUint16(request[9:], 65535)
		binary.LittleEndian.PutUint32(request[16:], uint32(w.activeDungeon.Maze.Quest))
		pending, route, e = copy.selectDungeon(request)
		if e == nil && len(aiSyncPkts) > 0 {
			route = append(aiSyncPkts, route...)
		}
		nextCatalog = copy.activeDungeonCatalog
		nextRole = copy.role
		nextPeerTickets = copy.pendingPeerHellTickets
	case 1:
		copy := *w
		copy.activeDungeon = nil
		route, e = copy.dungeonGate(make([]byte, 8))
	case 2, 3:
		// Current scenario option3 is "Start Next Quest". A town objective
		// returns to the owned town; preserve the active quest for NPC handling.
		route, e = w.leaveDungeon()
		if e == nil {
			route = route[1:]
		}
	}
	if e != nil {
		return nil, nil, e
	}
	if pending != nil {
		wireID := w.role.WireID
		w.role = nextRole
		w.role.WireID = wireID
		w.activeDungeonCatalog = nextCatalog
		w.pendingPeerHellTickets = nextPeerTickets
	}
	var plan []outboundPacket
	if w.cardReceipt == nil {
		plan, e = w.grantFreeCard(0)
		if e != nil {
			return nil, nil, e
		}
	}
	ack.Name = "settlement_exit_ack"
	plan = append(plan, ack)
	plan = append(plan, route...)
	return pending, plan, nil
}
