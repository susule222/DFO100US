package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

// ErrHellTicketInsufficient indicates the character lacks the required Hell Party,
// Sky Rift, Particular Hell, or Guidance of Wisdom entry ticket/material.
var ErrHellTicketInsufficient = errors.New("insufficient hell party entry ticket")

const (
	// vipHellDiscountContractKind is the US100 premium contract ID (0x78) verified
	// in DFO_unpacked.exe (0x1429bb179) that grants a 10% discount on Demon Invitations (3330).
	vipHellDiscountContractKind byte = storage.VIPContractKind

	// demonInvitationTemplate is the US100 Demon Invitation (深渊派对邀请函) template ID.
	demonInvitationTemplate uint32 = 3330
)

// hellTicketCostWithVIP applies the verified US100 VIP contract 120 discount
// (DFO_unpacked.exe 0x1429bb179): discount = int(float32(baseCost) * float32(0.1)).
// Example: baseCost=22 -> discount=2 -> final=20.
func hellTicketCostWithVIP(baseCost uint32, itemTemplate uint32, vipActive bool) uint32 {
	if baseCost == 0 {
		return 0
	}
	if vipActive && itemTemplate == demonInvitationTemplate {
		disc := uint32(int(float32(baseCost) * float32(0.1)))
		if disc < baseCost {
			return baseCost - disc
		}
		return 1
	}
	return baseCost
}

func filterHellFreePasses(passes []uint32, excluded map[uint32]bool) []uint32 {
	if len(passes) == 0 {
		return nil
	}
	if len(excluded) == 0 {
		return passes
	}
	out := make([]uint32, 0, len(passes))
	for _, id := range passes {
		if !excluded[id] {
			out = append(out, id)
		}
	}
	return out
}

func isUnlockedBagItem(row inventory.BagItem) bool {
	return row.Slot != 0 && row.Amount > 0 && row.ItemLock == 0 && row.UnlockAt == 0
}

// debitBagTemplates atomically deducts `need` total units across `candidates`
// in candidate priority order (ascending Slot within each candidate), skipping
// locked items. On failure, bag.Items is left unchanged.
func debitBagTemplates(bag *inventory.Bag, candidates []uint32, need uint32) ([]uint16, error) {
	if need == 0 {
		return nil, nil
	}
	if bag == nil || len(candidates) == 0 {
		return nil, ErrHellTicketInsufficient
	}

	type slotRef struct {
		idx  int
		slot uint16
	}
	var plan []slotRef
	var total uint64
	for _, tpl := range candidates {
		var matches []slotRef
		for i, row := range bag.Items {
			if row.Template == tpl && isUnlockedBagItem(row) {
				matches = append(matches, slotRef{idx: i, slot: row.Slot})
			}
		}
		sort.Slice(matches, func(a, b int) bool { return matches[a].slot < matches[b].slot })
		for _, m := range matches {
			plan = append(plan, m)
			total += uint64(bag.Items[m.idx].Amount)
		}
	}
	if total < uint64(need) {
		return nil, ErrHellTicketInsufficient
	}

	remaining := need
	changedSet := map[uint16]bool{}
	var changed []uint16
	for _, ref := range plan {
		if remaining == 0 {
			break
		}
		row := &bag.Items[ref.idx]
		take := min(remaining, row.Amount)
		row.Amount -= take
		remaining -= take
		if !changedSet[row.Slot] {
			changedSet[row.Slot] = true
			changed = append(changed, row.Slot)
		}
	}
	bag.Items = slices.DeleteFunc(bag.Items, func(row inventory.BagItem) bool {
		return row.Amount == 0 && changedSet[row.Slot]
	})
	sort.Slice(changed, func(i, j int) bool { return changed[i] < changed[j] })
	return changed, nil
}

// debitBagSingleFreePass consumes 1 unlocked item from the first matching
// candidate template (lowest slot when multiple stacks exist).
func debitBagSingleFreePass(bag *inventory.Bag, candidates []uint32) (uint16, bool) {
	if bag == nil || len(candidates) == 0 {
		return 0, false
	}
	for _, tpl := range candidates {
		bestIdx := -1
		var bestSlot uint16
		for i, row := range bag.Items {
			if row.Template == tpl && isUnlockedBagItem(row) {
				if bestIdx < 0 || row.Slot < bestSlot {
					bestIdx = i
					bestSlot = row.Slot
				}
			}
		}
		if bestIdx >= 0 {
			slot := bag.Items[bestIdx].Slot
			if bag.Items[bestIdx].Amount > 1 {
				bag.Items[bestIdx].Amount--
			} else {
				bag.Items = append(bag.Items[:bestIdx], bag.Items[bestIdx+1:]...)
			}
			return slot, true
		}
	}
	return 0, false
}

func appendUniqueSlots(dst []uint16, slots ...uint16) []uint16 {
	for _, s := range slots {
		if s == 0 || slices.Contains(dst, s) {
			continue
		}
		dst = append(dst, s)
	}
	return dst
}

func applyHellEntryTicketDebit(state json.RawMessage, s *dungeon.Session, mode2 byte, rules hellTicketRules, vipActive bool) (json.RawMessage, []byte, error) {
	bag, err := inventory.ReadBag(state)
	if err != nil {
		return nil, nil, err
	}
	// Work on a copy of items so multi-step debits (e.g. Sky Rift Mode2=7)
	// never partially mutate bag state on insufficient materials.
	work := bag
	work.Items = make([]inventory.BagItem, len(bag.Items))
	copy(work.Items, bag.Items)

	var changed []uint16
	isGuidance := s.Definition.IsGuidanceOfWisdom()
	isParticular := s.Definition.IsParticularHell()
	isInferno := s.Definition.IsInfernoDungeon()

	switch {
	case isGuidance:
		passes := rules.WisdomFreePasses
		if wp := rules.WatcherFreePasses[s.Definition.ID]; len(wp) > 0 {
			passes = wp
		}
		if slot, ok := debitBagSingleFreePass(&work, passes); ok {
			changed = appendUniqueSlots(changed, slot)
		} else {
			need := uint32(18)
			if _, cnt, ok := s.Definition.HellPartyRequiredItemCountAdd(); ok && cnt > 0 {
				need = cnt
			}
			slots, err := debitBagTemplates(&work, rules.GuidanceStones, need)
			if err != nil {
				return nil, nil, err
			}
			changed = appendUniqueSlots(changed, slots...)
		}

	case isParticular:
		if slot, ok := debitBagSingleFreePass(&work, rules.InfernoFreePasses); ok {
			changed = appendUniqueSlots(changed, slot)
		} else {
			reqs := s.Definition.RequiredItems()
			if len(reqs) == 0 {
				return nil, nil, ErrHellTicketInsufficient
			}
			for _, req := range reqs {
				slots, err := debitBagTemplates(&work, []uint32{req.Template}, req.Count)
				if err != nil {
					return nil, nil, err
				}
				changed = appendUniqueSlots(changed, slots...)
			}
		}

	case mode2 == 7:
		if slot, ok := debitBagSingleFreePass(&work, rules.HellLegendFreePasses); ok {
			changed = appendUniqueSlots(changed, slot)
		} else {
			passes := filterHellFreePasses(rules.HellFreePasses, rules.HellFreePassExceptions)
			if slot, ok := debitBagSingleFreePass(&work, passes); ok {
				changed = appendUniqueSlots(changed, slot)
			} else {
				cost := hellTicketCostWithVIP(s.Definition.DefaultHellPartyCost(), rules.DefaultItem, vipActive)
				slots, err := debitBagTemplates(&work, []uint32{rules.DefaultItem}, cost)
				if err != nil {
					return nil, nil, err
				}
				changed = appendUniqueSlots(changed, slots...)
			}
			legendNeed := s.Definition.HellLegendRequiredItemCount()
			if legendNeed == 0 {
				legendNeed = 2
			}
			slots, err := debitBagTemplates(&work, rules.DetectionStones, legendNeed)
			if err != nil {
				return nil, nil, err
			}
			changed = appendUniqueSlots(changed, slots...)
		}

	case mode2 == 1 || isInferno:
		passes := filterHellFreePasses(rules.HellFreePasses, rules.HellFreePassExceptions)
		if slot, ok := debitBagSingleFreePass(&work, passes); ok {
			changed = appendUniqueSlots(changed, slot)
		} else {
			cost := hellTicketCostWithVIP(s.Definition.DefaultHellPartyCost(), rules.DefaultItem, vipActive)
			slots, err := debitBagTemplates(&work, []uint32{rules.DefaultItem}, cost)
			if err != nil {
				return nil, nil, err
			}
			changed = appendUniqueSlots(changed, slots...)
		}

	default:
		return state, nil, nil
	}

	if len(changed) == 0 {
		return state, nil, nil
	}
	sort.Slice(changed, func(i, j int) bool { return changed[i] < changed[j] })
	bagUpdate, err := stackUpdate(work, changed...)
	if err != nil {
		return nil, nil, err
	}
	nextState, err := inventory.SaveBag(state, work)
	if err != nil {
		return nil, nil, err
	}
	return nextState, bagUpdate, nil
}

func (w *worldSession) hellTicketStore() *storage.Store {
	if w == nil {
		return nil
	}
	if w.characters != nil && w.characters.Store != nil {
		return w.characters.Store
	}
	if w.service != nil && w.service.Store != nil {
		return w.service.Store
	}
	return nil
}

func isHellTicketRequired(s *dungeon.Session, mode2 byte) bool {
	if s == nil {
		return false
	}
	isGuidance := s.Definition.IsGuidanceOfWisdom()
	isParticular := s.Definition.IsParticularHell()
	isInferno := s.Definition.IsInfernoDungeon()
	isExplicitHell := (mode2 == 1 || mode2 == 7) && (s.Definition.IsHellDungeon() || isInferno)
	return isGuidance || isParticular || isInferno || isExplicitHell
}

func (w *worldSession) hellVIPActive(now time.Time) bool {
	store := w.hellTicketStore()
	if store == nil {
		return false
	}
	if activeContracts, err := store.ActivePremiumKinds(w.account, now); err == nil {
		return activeContracts[vipHellDiscountContractKind]
	}
	return false
}

type hellTicketInsufficientError struct {
	slot byte
	err  error
}

func (e *hellTicketInsufficientError) Error() string { return e.err.Error() }
func (e *hellTicketInsufficientError) Unwrap() error { return e.err }

// chargePartyHellEntryTickets preflights all real human party members before
// deducting tickets from anyone, so a single member lacking materials refuses
// entry for the entire party without partial charges.
func (w *worldSession) chargePartyHellEntryTickets(ctx context.Context, s *dungeon.Session, r protocol.DungeonSelection, now time.Time) ([]outboundPacket, map[*worldSession][]outboundPacket, error) {
	if w == nil || s == nil || !isHellTicketRequired(s, r.Mode2) {
		return nil, nil, nil
	}
	type indexedPeer struct {
		slot byte
		sess *worldSession
	}
	var peers []indexedPeer
	leaderSlot := byte(0)
	if w.hub != nil {
		if snap, ok := w.hub.PartySnapshotOf(w); ok {
			for i, mem := range snap.Members {
				if mem.IsAI || mem.Session == nil {
					continue
				}
				if mem.Session == w || (w.role.WireID != 0 && mem.Session.role.WireID == w.role.WireID && mem.Session.role.AccountID == w.role.AccountID && mem.Session.role.ID == w.role.ID) {
					leaderSlot = byte(i)
					continue
				}
				peers = append(peers, indexedPeer{slot: byte(i), sess: mem.Session})
			}
		}
	}
	if len(peers) == 0 {
		pkts, err := w.chargeHellEntryTickets(ctx, s, r, now)
		if err != nil {
			return nil, nil, &hellTicketInsufficientError{slot: leaderSlot, err: err}
		}
		return pkts, nil, nil
	}
	rules := w.dungeonPVF.LookupHellTicketRules(w.gateWorldmap())
	if _, _, err := applyHellEntryTicketDebit(w.role.State, s, r.Mode2, rules, w.hellVIPActive(now)); err != nil {
		return nil, nil, &hellTicketInsufficientError{slot: leaderSlot, err: err}
	}
	for _, p := range peers {
		if _, _, err := applyHellEntryTicketDebit(p.sess.role.State, s, r.Mode2, rules, p.sess.hellVIPActive(now)); err != nil {
			return nil, nil, &hellTicketInsufficientError{slot: p.slot, err: err}
		}
	}
	leaderPkts, err := w.chargeHellEntryTickets(ctx, s, r, now)
	if err != nil {
		return nil, nil, &hellTicketInsufficientError{slot: leaderSlot, err: err}
	}
	peerPkts := make(map[*worldSession][]outboundPacket, len(peers))
	for _, p := range peers {
		pkts, err := p.sess.chargeHellEntryTickets(ctx, s, r, now)
		if err != nil {
			return nil, nil, &hellTicketInsufficientError{slot: p.slot, err: err}
		}
		if len(pkts) > 0 {
			peerPkts[p.sess] = pkts
		}
	}
	return leaderPkts, peerPkts, nil
}

// chargeHellEntryTickets verifies and atomically consumes entry tickets for explicit
// Hell Mode (Mode2=1/7), dedicated Inferno dungeons, Particular Hell dungeons, and
// Guidance of Wisdom dungeons entered through selectDungeonAt.
// Normal runs (Mode2=0) and Random Hell triggers never consume tickets.
func (w *worldSession) chargeHellEntryTickets(ctx context.Context, s *dungeon.Session, r protocol.DungeonSelection, now time.Time) ([]outboundPacket, error) {
	if w == nil || s == nil || !isHellTicketRequired(s, r.Mode2) {
		return nil, nil
	}

	rules := w.dungeonPVF.LookupHellTicketRules(w.gateWorldmap())
	store := w.hellTicketStore()
	vipActive := w.hellVIPActive(now)

	if store == nil {
		nextState, bagUpdate, err := applyHellEntryTicketDebit(w.role.State, s, r.Mode2, rules, vipActive)
		if err != nil {
			return nil, err
		}
		w.role.State = nextState
		if len(bagUpdate) == 0 {
			return nil, nil
		}
		return []outboundPacket{{"hell_entry_tickets_spent", 0, 14, bagUpdate}}, nil
	}

	sourceVersion := w.role.ConfigVersion
	if sourceVersion == "" && w.dungeons != nil {
		sourceVersion = w.dungeons.Source.Checksum
	}
	var bagUpdate []byte
	eventKey := fmt.Sprintf("hell-entry-ticket:%s", s.RunID)
	saved, applied, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, sourceVersion, eventKey, "us100-hell-entry-ticket",
		func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			nextState, upd, err := applyHellEntryTicketDebit(c.State, s, r.Mode2, rules, vipActive)
			if err != nil {
				return nil, nil, err
			}
			bagUpdate = upd
			return nextState, json.RawMessage(`{}`), nil
		})
	if err != nil {
		return nil, err
	}
	if !applied {
		return nil, nil
	}
	saved.WireID = w.role.WireID
	w.role = saved
	if len(bagUpdate) == 0 {
		return nil, nil
	}
	return []outboundPacket{{"hell_entry_tickets_spent", 0, 14, bagUpdate}}, nil
}
