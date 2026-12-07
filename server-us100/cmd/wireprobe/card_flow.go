package main

import (
	"context"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"fmt"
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
	p, _ := protocol.CardSelectedWithPaidRewards(freeIndex, paidIndex, neoExtra, paidRewards)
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
	return []outboundPacket{{"card_layout_ack", 1, 70, protocol.CardLayout()}}, nil
}
func (w *worldSession) cardGrantPackets(ctx context.Context, role storage.Character, items []loot.CardItem, ack outboundPacket) ([]outboundPacket, error) {
	var acctMats map[uint32]uint32
	if w.loot != nil && w.loot.Store != nil && role.AccountID != 0 {
		if mats, err := w.loot.Store.AccountMaterials(role.AccountID); err == nil {
			acctMats = mats
		}
	}
	bagPayload, e := w.loot.BootstrapWithAccountMaterials(role, acctMats)
	if e != nil {
		return nil, e
	}
	out := []outboundPacket{{"card_inventory_committed", 0, 13, bagPayload}}
	if bag, err := inventory.ReadBag(role.State); err == nil {
		hasTalisman := false
		for _, it := range items {
			if inventory.IsTalismanTemplate(it.Template) || inventory.IsRuneTemplate(it.Template) {
				hasTalisman = true
				break
			}
		}
		if hasTalisman {
			if talInv, terr := protocol.US224TalismanRestore(bag.TalismanRows()); terr == nil {
				out = append(out, outboundPacket{"card_talismans_committed", 0, 13, talInv})
			}
		}
		now := time.Now().Unix()
		locks := bag.LockedItemEntries(now)
		if w.vaults != nil {
			locks = append(locks, w.vaults.LockedItemEntries(ctx, role, now)...)
		}
		if len(locks) > 0 {
			if lockBody, lockErr := protocol.ItemLockListNoti(locks); lockErr == nil {
				out = append(out, outboundPacket{"card_item_locks_restored", 0, protocol.NotiItemLockList, lockBody})
			}
		}
	}
	out = append(out, ack)
	return out, nil
}

func (w *worldSession) grantFreeCard(index byte) ([]outboundPacket, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	role, receipt, _, e := w.loot.PickCard(ctx, w.role, w.activeDungeon, *w.cardPlan, index)
	if e != nil {
		return nil, e
	}
	w.role = role
	w.cardReceipt = &receipt
	granted := make([]loot.CardItem, 0, len(w.cardPlan.Items)+len(w.cardPlan.NeoItems))
	granted = append(granted, w.cardPlan.Items...)
	granted = append(granted, w.cardPlan.NeoItems...)
	return w.cardGrantPackets(ctx, role, granted, outboundPacket{"card_selection_ack", 1, 71, w.cardSnapshot()})
}

func (w *worldSession) grantPaidCard(index byte) ([]outboundPacket, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	role, receipt, _, e := w.loot.PickPaidCard(ctx, w.role, w.activeDungeon, *w.cardPlan, index)
	if e != nil {
		return nil, e
	}
	w.role = role
	w.paidCardReceipt = &receipt
	return w.cardGrantPackets(ctx, role, w.cardPlan.PaidItems, outboundPacket{"card_selection_ack", 1, 71, w.cardSnapshot()})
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
	if e = w.cardsReady(); e != nil {
		return nil, nil, e
	}
	ack := outboundPacket{"settlement_focus_ack", 1, 72, protocol.SettlementExitSuccess(r)}
	if r.State == 2 {
		return nil, []outboundPacket{ack}, nil
	}
	// Preflight routing before granting an automatic unclaimed free card.
	var pending *dungeon.Session
	var route []outboundPacket
	switch r.Option {
	case 0:
		copy := *w
		copy.activeDungeon = nil
		request := make([]byte, 32)
		binary.LittleEndian.PutUint32(request, w.activeDungeon.Definition.ID)
		binary.LittleEndian.PutUint16(request[9:], 65535)
		binary.LittleEndian.PutUint32(request[16:], uint32(w.activeDungeon.Maze.Quest))
		pending, route, e = copy.selectDungeon(request)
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
