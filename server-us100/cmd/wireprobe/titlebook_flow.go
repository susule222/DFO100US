package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

const (
	titleBookTable        = "titlebook_v224"
	titleBookRecentMax    = 4
	titleBookDefaultSpace = 0
)

type persistedTitleBook struct {
	Items           map[byte]map[uint16]inventory.BagEquipment `json:"items,omitempty"`
	QuestRemaining  map[uint32][3]uint16                       `json:"quest_remaining,omitempty"`
	CompletedQuests map[uint32]bool                            `json:"completed_quests,omitempty"`
	RecentQuests    []uint32                                   `json:"recent_quests,omitempty"`
	TitleSkin       uint32                                     `json:"title_skin,omitempty"`
}

func titleBookKey(account, charID int64) string {
	return fmt.Sprintf("%d/%d", account, charID)
}

func ensureTitleBookMaps(st *persistedTitleBook) {
	if st.Items == nil {
		st.Items = map[byte]map[uint16]inventory.BagEquipment{}
	}
	if st.QuestRemaining == nil {
		st.QuestRemaining = map[uint32][3]uint16{}
	}
	if st.CompletedQuests == nil {
		st.CompletedQuests = map[uint32]bool{}
	}
}

func loadTitleBook(store *storage.Store, account, charID int64) persistedTitleBook {
	var st persistedTitleBook
	if store != nil && charID != 0 {
		_, _ = store.Database().Get(titleBookTable, titleBookKey(account, charID), &st)
	}
	ensureTitleBookMaps(&st)
	return st
}

func saveTitleBook(store *storage.Store, account, charID int64, st persistedTitleBook) error {
	if store == nil || charID == 0 {
		return nil
	}
	ensureTitleBookMaps(&st)
	return store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put(titleBookTable, titleBookKey(account, charID), st)
	})
}

func prependRecentTitleQuest(list []uint32, qid uint32) []uint32 {
	if qid == 0 {
		return list
	}
	out := make([]uint32, 0, titleBookRecentMax)
	out = append(out, qid)
	for _, existing := range list {
		if existing == 0 || existing == qid {
			continue
		}
		out = append(out, existing)
		if len(out) >= titleBookRecentMax {
			break
		}
	}
	return out
}

func titleOwnedInBag(bag *inventory.Bag, entry *catalog.TitleBookEntry) bool {
	if bag == nil || entry == nil {
		return false
	}
	for _, eq := range bag.Worn {
		if eq.Slot == protocol.WornTitleSlot && entry.AcceptsItem(eq.Template) {
			return true
		}
	}
	for _, eq := range bag.Equipment {
		if entry.AcceptsItem(eq.Template) {
			return true
		}
	}
	return false
}

func (st *persistedTitleBook) hasItem(tab byte, slot uint16) bool {
	return st != nil && st.Items != nil && st.Items[tab] != nil && func() bool {
		_, ok := st.Items[tab][slot]
		return ok
	}()
}

func (st *persistedTitleBook) ownsTemplate(tpl uint32, bag *inventory.Bag, cat *catalog.TitleBookCatalog) bool {
	if tpl == 0 {
		return true
	}
	for _, slots := range st.Items {
		for _, eq := range slots {
			if eq.Template == tpl {
				return true
			}
		}
	}
	if bag != nil {
		for _, eq := range bag.Worn {
			if eq.Slot == protocol.WornTitleSlot && eq.Template == tpl {
				return true
			}
		}
		for _, eq := range bag.Equipment {
			if eq.Template == tpl {
				return true
			}
		}
	}
	if cat != nil {
		if entry := cat.ByItem[tpl]; entry != nil && entry.QuestID > 0 && st.CompletedQuests[entry.QuestID] {
			return true
		}
	}
	return false
}

// recordCompletedTitleQuest marks qid completed and ensures its primary title
// item is placed into TitleBook[tab][slot] unless already held in Title Book,
// worn slot 13, or equipment bag.
func recordCompletedTitleQuest(st *persistedTitleBook, cat *catalog.TitleBookCatalog, qid uint32, bag *inventory.Bag) (*catalog.TitleBookEntry, bool) {
	if st == nil || cat == nil || qid == 0 {
		return nil, false
	}
	ensureTitleBookMaps(st)
	entry := cat.ByQuest[qid]
	if st.CompletedQuests[qid] {
		return entry, false
	}
	st.CompletedQuests[qid] = true
	delete(st.QuestRemaining, qid)
	st.RecentQuests = prependRecentTitleQuest(st.RecentQuests, qid)
	if entry != nil {
		if itemID := entry.PrimaryItemID(); itemID != 0 && !st.hasItem(entry.Tab, entry.Slot) && !titleOwnedInBag(bag, entry) {
			if st.Items[entry.Tab] == nil {
				st.Items[entry.Tab] = map[uint16]inventory.BagEquipment{}
			}
			st.Items[entry.Tab][entry.Slot] = inventory.BagEquipment{
				Slot:     entry.Slot,
				Template: itemID,
			}
		}
	}
	return entry, true
}

func characterCountsForTitleEval(stateJSON json.RawMessage) (character.State, inventory.Bag, map[uint32]uint32) {
	var cs character.State
	_ = json.Unmarshal(stateJSON, &cs)
	bag, _ := inventory.ReadBag(stateJSON)
	totals := map[uint32]uint32{}
	for _, it := range bag.Items {
		if it.Template != 0 && it.Amount > 0 {
			totals[it.Template] += it.Amount
		}
	}
	return cs, bag, totals
}

func titleQuestSatisfiedServerSide(
	entry *catalog.TitleBookEntry,
	cs character.State,
	bag inventory.Bag,
	itemCounts map[uint32]uint32,
	accountMats map[uint32]uint32,
	completedQuests map[uint32]bool,
	eqCat *inventory.EquipmentCatalog,
	pvpRec ...arenaRecordData,
) bool {
	if entry == nil || entry.QuestID == 0 {
		return false
	}
	bypassLevelGate := entry.Kind == "[pvp quest]" && entry.SubType == 8
	if !bypassLevelGate && entry.MinLevel > 0 && uint16(cs.Level) < entry.MinLevel {
		return false
	}
	switch entry.Kind {
	case "[pvp quest]":
		var rec arenaRecordData
		if len(pvpRec) > 0 {
			rec = pvpRec[0]
		}
		switch entry.SubType {
		case 1:
			need := int32(entry.CheckCount)
			if len(entry.ObjectiveInts) > 0 && entry.ObjectiveInts[0] > need {
				need = entry.ObjectiveInts[0]
			}
			return need > 0 && rec.Wins >= uint32(need)
		case 8:
			return len(entry.ObjectiveInts) > 0 && entry.ObjectiveInts[0] > 0 && uint32(rec.Grade) >= uint32(entry.ObjectiveInts[0])
		default:
			return false
		}
	case "[clear quest]":
		hasPositive := false
		for _, id := range entry.ObjectiveInts {
			if id <= 0 {
				continue
			}
			hasPositive = true
			if !completedQuests[uint32(id)] {
				return false
			}
		}
		return hasPositive
	case "[level up]":
		return len(entry.ObjectiveInts) > 0 && entry.ObjectiveInts[0] > 0 && int32(cs.Level) >= entry.ObjectiveInts[0]
	case "[awakening]":
		return len(entry.ObjectiveInts) > 0 && entry.ObjectiveInts[0] > 0 && int32(cs.Awakening) >= entry.ObjectiveInts[0]
	case "[seeking]":
		if len(entry.ObjectiveInts) < 2 {
			return false
		}
		checked := 0
		for i := 0; i+1 < len(entry.ObjectiveInts); i += 2 {
			tpl := entry.ObjectiveInts[i]
			need := entry.ObjectiveInts[i+1]
			if need <= 0 {
				return false
			}
			checked++
			var have uint64
			switch {
			case tpl == -7 && entry.SubType == 25:
				// Q6583: collect N creatures (Creature bag + worn creature slot 26).
				have = uint64(len(bag.Creatures))
				for _, eq := range bag.Worn {
					if eq.Slot == inventory.WornCreatureSlot && eq.Template > 0 {
						have++
					}
				}
			case tpl == -7:
				// Q6581: collect N avatars (Avatar bag + worn avatars).
				have = uint64(len(bag.Avatars)) + uint64(len(bag.WornAvatars))
			case tpl > 0:
				have = uint64(itemCounts[uint32(tpl)]) + uint64(accountMats[uint32(tpl)])
			default:
				return false
			}
			if have < uint64(need) {
				return false
			}
		}
		return checked > 0
	case "[equipped item]":
		if eqCat == nil || len(entry.ObjectiveInts) < 2 {
			return false
		}
		items := bag.Worn
		excludeSpecialSlots := true
		if entry.SubType == 1 {
			items = bag.WornAvatars
			excludeSpecialSlots = false
		}
		used := make([]bool, len(items))
		checked := 0
		for i := 0; i+1 < len(entry.ObjectiveInts); i += 2 {
			needRarity := entry.ObjectiveInts[i]
			needLevel := entry.ObjectiveInts[i+1]
			if needRarity < 0 || needLevel < 0 {
				return false
			}
			checked++
			matched := false
			for wi, eq := range items {
				if used[wi] || eq.Template == 0 {
					continue
				}
				if excludeSpecialSlots && (eq.Slot == protocol.WornTitleSlot || eq.Slot == inventory.WornCreatureSlot) {
					continue
				}
				minLv, rarity, ok := eqCat.EffectiveMeta(eq.Template, cs.Level)
				if ok && rarity >= needRarity && minLv >= needLevel {
					used[wi] = true
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
		return checked > 0
	default:
		return false
	}
}

func evaluateServerTitleQuests(
	st *persistedTitleBook,
	cat *catalog.TitleBookCatalog,
	eqCat *inventory.EquipmentCatalog,
	role storage.Character,
	completedQuestIDs []uint32,
	accountMats map[uint32]uint32,
	pvpRec ...arenaRecordData,
) ([]*catalog.TitleBookEntry, bool) {
	if st == nil || cat == nil {
		return nil, false
	}
	ensureTitleBookMaps(st)
	cs, bag, itemCounts := characterCountsForTitleEval(role.State)
	completedSet := make(map[uint32]bool, len(completedQuestIDs))
	for _, id := range completedQuestIDs {
		completedSet[id] = true
	}

	changed := false
	var unlocked []*catalog.TitleBookEntry

	// Ensure any Title Book item already stored in st.Items, worn slot 13, or bag
	// marks its corresponding quest completed idempotently.
	for _, slots := range st.Items {
		for _, eq := range slots {
			if entry := cat.ByItem[eq.Template]; entry != nil && entry.QuestID > 0 && !st.CompletedQuests[entry.QuestID] {
				if u, isNew := recordCompletedTitleQuest(st, cat, entry.QuestID, &bag); isNew {
					changed = true
					if u != nil {
						unlocked = append(unlocked, u)
					}
				}
			}
		}
	}
	for _, eq := range bag.Worn {
		if eq.Slot == protocol.WornTitleSlot {
			if entry := cat.ByItem[eq.Template]; entry != nil && entry.QuestID > 0 && !st.CompletedQuests[entry.QuestID] {
				if u, isNew := recordCompletedTitleQuest(st, cat, entry.QuestID, &bag); isNew {
					changed = true
					if u != nil {
						unlocked = append(unlocked, u)
					}
				}
			}
		}
	}

	for _, qid := range cat.QuestOrder {
		if st.CompletedQuests[qid] {
			continue
		}
		entry := cat.ByQuest[qid]
		if titleQuestSatisfiedServerSide(entry, cs, bag, itemCounts, accountMats, completedSet, eqCat, pvpRec...) {
			if u, isNew := recordCompletedTitleQuest(st, cat, qid, &bag); isNew {
				changed = true
				if u != nil {
					unlocked = append(unlocked, u)
				}
			}
		}
	}
	return unlocked, changed
}

func buildTitleBookSpacePayloads(st persistedTitleBook) ([protocol.TitleBookTabCount][]byte, error) {
	var out [protocol.TitleBookTabCount][]byte
	for tab := byte(0); tab < protocol.TitleBookTabCount; tab++ {
		tabMap := st.Items[tab]
		slots := make([]uint16, 0, len(tabMap))
		for slot := range tabMap {
			slots = append(slots, slot)
		}
		sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
		rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(slots))
		for _, slot := range slots {
			eq := tabMap[slot]
			eq.Slot = slot
			rows = append(rows, inventory.EquipmentRow(eq))
		}
		payload, err := protocol.US224TitleBookSpaceRestore(tab, rows)
		if err != nil {
			return out, err
		}
		out[tab] = payload
	}
	return out, nil
}

func buildTitleBookQuestsPayload(st persistedTitleBook, cat *catalog.TitleBookCatalog) []byte {
	if cat == nil {
		return nil
	}
	entries := make([]protocol.TitleBookQuestEntry, 0, len(cat.QuestOrder))
	for _, qid := range cat.QuestOrder {
		var rem [3]uint16
		if !st.CompletedQuests[qid] {
			if storedRem, ok := st.QuestRemaining[qid]; ok && (storedRem != [3]uint16{}) {
				rem = storedRem
			} else {
				rem = [3]uint16{cat.ByQuest[qid].TargetCount(), 0, 0}
			}
		}
		entries = append(entries, protocol.TitleBookQuestEntry{
			QuestID: qid,
			Rem:     rem,
		})
	}
	var recent [4]uint32
	for i := 0; i < len(st.RecentQuests) && i < len(recent); i++ {
		recent[i] = st.RecentQuests[i]
	}
	return protocol.TitleBookQuestsNoti(entries, recent)
}

func prepareTitleBookEntry(
	store *storage.Store,
	cat *catalog.TitleBookCatalog,
	eqCat *inventory.EquipmentCatalog,
	account int64,
	role storage.Character,
	completedQuestIDs []uint32,
	accountMats map[uint32]uint32,
) (spaces [protocol.TitleBookTabCount][]byte, quests []byte, skin []byte, err error) {
	if store == nil || cat == nil || role.ID == 0 {
		return spaces, nil, nil, nil
	}
	st := loadTitleBook(store, account, role.ID)
	var pvpRec arenaRecordData
	if store != nil {
		if ok, perr := store.Database().Get(pvpRecordsTable, characterOptionKey(account, role.ID), &pvpRec); perr == nil && ok {
			pvpRec.Grade = computePvPGradeFromExp(pvpRec.PvPExp)
		}
	}
	if _, changed := evaluateServerTitleQuests(&st, cat, eqCat, role, completedQuestIDs, accountMats, pvpRec); changed {
		if saveErr := saveTitleBook(store, account, role.ID, st); saveErr != nil {
			return spaces, nil, nil, saveErr
		}
	}
	spaces, err = buildTitleBookSpacePayloads(st)
	if err != nil {
		return spaces, nil, nil, err
	}
	quests = buildTitleBookQuestsPayload(st, cat)
	if st.TitleSkin != 0 {
		skin = protocol.TitleBookSkinSuccess(st.TitleSkin)
	}
	return spaces, quests, skin, nil
}

func (w *worldSession) titleBookStore() *storage.Store {
	if w == nil {
		return nil
	}
	if w.characters != nil && w.characters.Store != nil {
		return w.characters.Store
	}
	if w.quests != nil && w.quests.Store != nil {
		return w.quests.Store
	}
	if w.loot != nil && w.loot.Store != nil {
		return w.loot.Store
	}
	return nil
}

func (w *worldSession) titleBookEquipmentCatalog() *inventory.EquipmentCatalog {
	if w == nil {
		return nil
	}
	if w.characters != nil && w.characters.Equipment != nil {
		return w.characters.Equipment
	}
	if w.loot != nil && w.loot.Equipment != nil {
		return w.loot.Equipment
	}
	return nil
}

func (w *worldSession) titleBookBagRules() inventory.BagRules {
	if w != nil && w.loot != nil && w.loot.BagRules.EquipmentSlots != ([2]uint16{}) {
		return w.loot.BagRules
	}
	return inventory.BagRules{EquipmentSlots: [2]uint16{9, 64}}
}

func subSaturateU16(a, b uint16) uint16 {
	if a <= b {
		return 0
	}
	return a - b
}

func (w *worldSession) titleBookCharLevel() uint16 {
	if w == nil {
		return 0
	}
	if w.level > 0 {
		return uint16(w.level)
	}
	var hdr struct {
		Level byte `json:"level"`
	}
	_ = json.Unmarshal(w.role.State, &hdr)
	return uint16(hdr.Level)
}

func (w *worldSession) applyTitleBookQuestDelta(qid uint32, delta [3]uint16, sendAck bool) ([]outboundPacket, error) {
	store := w.titleBookStore()
	if w == nil || w.titleBook == nil || store == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("titlebook unavailable")
	}
	entry := w.titleBook.ByQuest[qid]
	if entry == nil {
		if sendAck {
			return []outboundPacket{{"titlebook_quest_progress_refused", 1, protocol.CmdTitleBookQuestProgress, protocol.TitleBookQuestProgressRefused(1, qid)}}, nil
		}
		return nil, nil
	}
	st := loadTitleBook(store, w.account, w.role.ID)
	bag, _ := inventory.ReadBag(w.role.State)

	if st.CompletedQuests[qid] {
		if sendAck {
			return []outboundPacket{{"titlebook_quest_progress_ack", 1, protocol.CmdTitleBookQuestProgress, protocol.TitleBookQuestProgressSuccess(qid, [3]uint16{})}}, nil
		}
		return nil, nil
	}

	rem, ok := st.QuestRemaining[qid]
	if !ok || rem == ([3]uint16{}) {
		rem = [3]uint16{entry.TargetCount(), 0, 0}
	}
	rem[0] = subSaturateU16(rem[0], delta[0])
	rem[1] = subSaturateU16(rem[1], delta[1])
	rem[2] = subSaturateU16(rem[2], delta[2])

	var out []outboundPacket
	if sendAck || rem != ([3]uint16{}) {
		pktName := "titlebook_quest_progress_ack"
		if !sendAck {
			pktName = "titlebook_quest_progress_synced"
		}
		out = append(out, outboundPacket{pktName, 1, protocol.CmdTitleBookQuestProgress, protocol.TitleBookQuestProgressSuccess(qid, rem)})
	}
	if rem == ([3]uint16{}) {
		unlocked, isNew := recordCompletedTitleQuest(&st, w.titleBook, qid, &bag)
		if err := saveTitleBook(store, w.account, w.role.ID, st); err != nil {
			return nil, err
		}
		if isNew && unlocked != nil {
			out = append(out, outboundPacket{
				"titlebook_unlocked",
				0,
				protocol.NotiTitleBookUnlock,
				protocol.TitleBookUnlockNoti(qid, uint32(unlocked.Tab), uint32(unlocked.Slot), unlocked.PrimaryItemID(), 0),
			})
		}
		return out, nil
	}
	st.QuestRemaining[qid] = rem
	if err := saveTitleBook(store, w.account, w.role.ID, st); err != nil {
		return nil, err
	}
	return out, nil
}

// handleTitleBookQuestProgress handles CMD 409 (0x199).
func (w *worldSession) handleTitleBookQuestProgress(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeTitleBookQuestProgress(p)
	if err != nil {
		return nil, err
	}
	return w.applyTitleBookQuestDelta(req.QuestID, req.Delta, true)
}

func removeEquipmentAtSlot(list []inventory.BagEquipment, slot uint16, expectedTemplate uint32) ([]inventory.BagEquipment, inventory.BagEquipment, bool) {
	for i, eq := range list {
		if eq.Slot == slot {
			if expectedTemplate != 0 && eq.Template != expectedTemplate {
				return list, inventory.BagEquipment{}, false
			}
			out := make([]inventory.BagEquipment, 0, len(list)-1)
			out = append(out, list[:i]...)
			out = append(out, list[i+1:]...)
			return out, eq, true
		}
	}
	return list, inventory.BagEquipment{}, false
}

func firstFreeEquipmentBagSlot(b inventory.Bag, bounds [2]uint16) (uint16, bool) {
	start, end := bounds[0], bounds[1]
	if start == 0 || end < start {
		start, end = 9, 64
	}
	occupied := map[uint16]bool{}
	for _, eq := range b.Equipment {
		occupied[eq.Slot] = true
	}
	for _, it := range b.Items {
		occupied[it.Slot] = true
	}
	for slot := start; slot <= end; slot++ {
		if !occupied[slot] {
			return slot, true
		}
	}
	return 0, false
}

// handleTitleBookInsert handles CMD 404 (0x194): move title from bag (space 0) or worn slot 13 (space 3) into Title Book.
func (w *worldSession) handleTitleBookInsert(p, rawFrame []byte) ([]outboundPacket, error) {
	store := w.titleBookStore()
	if w == nil || w.titleBook == nil || store == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("titlebook insert unavailable")
	}
	req, err := protocol.DecodeTitleBookMove(p)
	if err != nil {
		return nil, err
	}
	refuse := func(code uint16) []outboundPacket {
		return []outboundPacket{{"titlebook_insert_refused", 1, protocol.CmdTitleBookInsert, protocol.TitleBookMoveRefused(code, req.InvSpace, req.TabIdx)}}
	}
	if req.TabIdx >= protocol.TitleBookTabCount || req.SlotIdx > 0xffff || req.InvSlot > 0xffff {
		return refuse(1), nil
	}
	tab := byte(req.TabIdx)
	tbSlot := uint16(req.SlotIdx)
	invSlot := uint16(req.InvSlot)
	entry := w.titleBook.ByTabSlot[tab][tbSlot]
	if entry == nil {
		return refuse(2), nil
	}
	if (len(entry.Items) > 0 || entry.RewardItem > 0) && !entry.AcceptsItem(req.ItemID) {
		return refuse(3), nil
	}
	if req.InvSpace != 0 && !(req.InvSpace == 3 && invSlot == protocol.WornTitleSlot) {
		return refuse(4), nil
	}

	st := loadTitleBook(store, w.account, w.role.ID)
	if existing, occupied := st.Items[tab][tbSlot]; occupied {
		if existing.Template == req.ItemID {
			return []outboundPacket{{"titlebook_insert_ack", 1, protocol.CmdTitleBookInsert, protocol.TitleBookMoveSuccess(req.InvSpace, req.InvSlot, req.TabIdx, req.SlotIdx)}}, nil
		}
		return refuse(5), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	frameHash := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("tb404/%d/%x", w.role.ID, frameHash[:12])

	var moved inventory.BagEquipment
	var bagAfter inventory.Bag
	saved, applied, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-titlebook-insert-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			return nil, nil, berr
		}
		var ok bool
		if req.InvSpace == 3 {
			bag.Worn, moved, ok = removeEquipmentAtSlot(bag.Worn, invSlot, req.ItemID)
		} else {
			bag.Equipment, moved, ok = removeEquipmentAtSlot(bag.Equipment, invSlot, req.ItemID)
		}
		if !ok {
			return nil, nil, fmt.Errorf("title item %d not found at space %d slot %d", req.ItemID, req.InvSpace, invSlot)
		}
		bagAfter = bag
		nextState, serr := inventory.SaveBag(current.State, bag)
		if serr != nil {
			return nil, nil, serr
		}
		rec, _ := json.Marshal(moved)
		return nextState, rec, nil
	})
	if err != nil {
		return refuse(6), nil
	}
	if applied {
		if st.Items[tab] == nil {
			st.Items[tab] = map[uint16]inventory.BagEquipment{}
		}
		moved.Slot = tbSlot
		st.Items[tab][tbSlot] = moved
		if entry.QuestID > 0 {
			st.CompletedQuests[entry.QuestID] = true
			delete(st.QuestRemaining, entry.QuestID)
		}
		if err := saveTitleBook(store, w.account, w.role.ID, st); err != nil {
			return nil, err
		}
	}
	saved.WireID = w.role.WireID
	w.role = saved

	out := []outboundPacket{
		{"titlebook_insert_ack", 1, protocol.CmdTitleBookInsert, protocol.TitleBookMoveSuccess(req.InvSpace, req.InvSlot, req.TabIdx, req.SlotIdx)},
	}
	if req.InvSpace == 3 {
		if saved.WireID != 0 && saved.WireID != 0xffff {
			if fameBody, ferr := protocol.AdventurerFameUpdate(saved.WireID, w.titleBookEquipmentCatalog().AdventurerFame(saved.State)); ferr == nil {
				out = append(out, outboundPacket{"titlebook_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
			}
		}
		if w.characters != nil && w.activeDungeon == nil && !w.selectingDungeon && saved.WireID != 0 && saved.WireID != 0xffff && saved.Name != "" {
			if body, berr := w.entryBasicProbe(saved); berr == nil {
				out = append(out, outboundPacket{"titlebook_town_appearance_updated", 0, 2, body})
			}
		}
		_ = bagAfter
		out = append(out, outboundPacket{"titlebook_status_recalculated", 0, protocol.NotiBasePercentStatusRefresh, protocol.BasePercentStatusRefresh()})
	}
	return out, nil
}

// handleTitleBookTake handles CMD 405 (0x195): equip title from Title Book to worn slot 13 or release to bag (space 0).
func (w *worldSession) handleTitleBookTake(p, rawFrame []byte) ([]outboundPacket, error) {
	store := w.titleBookStore()
	if w == nil || w.titleBook == nil || store == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("titlebook take unavailable")
	}
	req, err := protocol.DecodeTitleBookMove(p)
	if err != nil {
		return nil, err
	}
	refuse := func(code uint16) []outboundPacket {
		return []outboundPacket{{"titlebook_take_refused", 1, protocol.CmdTitleBookTake, protocol.TitleBookMoveRefused(code, req.InvSpace, req.TabIdx)}}
	}
	if req.TabIdx >= protocol.TitleBookTabCount || req.SlotIdx > 0xffff || req.InvSlot > 0xffff {
		return refuse(1), nil
	}
	tab := byte(req.TabIdx)
	tbSlot := uint16(req.SlotIdx)
	invSlot := uint16(req.InvSlot)
	if req.InvSpace != 0 && !(req.InvSpace == 3 && invSlot == protocol.WornTitleSlot) {
		return refuse(2), nil
	}

	st := loadTitleBook(store, w.account, w.role.ID)
	taken, ok := st.Items[tab][tbSlot]
	if !ok {
		return refuse(3), nil
	}
	if req.ItemID != 0 && taken.Template != req.ItemID {
		return refuse(4), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	frameHash := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("tb405/%d/%x", w.role.ID, frameHash[:12])

	var swappedToTB *catalog.TitleBookEntry
	var swappedToTBRow inventory.BagEquipment
	var swappedToBag *inventory.BagEquipment
	var bagAfter inventory.Bag

	bounds := w.titleBookBagRules().EquipmentSlots
	saved, applied, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-titlebook-take-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			return nil, nil, berr
		}
		if req.InvSpace == 0 {
			for _, eq := range bag.Equipment {
				if eq.Slot == invSlot {
					return nil, nil, fmt.Errorf("bag slot %d occupied", invSlot)
				}
			}
			for _, it := range bag.Items {
				if it.Slot == invSlot {
					return nil, nil, fmt.Errorf("bag slot %d occupied by item", invSlot)
				}
			}
			released := taken
			released.Slot = invSlot
			bag.Equipment = append(bag.Equipment, released)
		} else {
			var prev inventory.BagEquipment
			var hadPrev bool
			bag.Worn, prev, hadPrev = removeEquipmentAtSlot(bag.Worn, protocol.WornTitleSlot, 0)
			if hadPrev {
				if prevEntry := w.titleBook.ByItem[prev.Template]; prevEntry != nil && !st.hasItem(prevEntry.Tab, prevEntry.Slot) {
					prev.Slot = prevEntry.Slot
					swappedToTB = prevEntry
					swappedToTBRow = prev
				} else {
					freeSlot, freeOK := firstFreeEquipmentBagSlot(bag, bounds)
					if !freeOK {
						return nil, nil, fmt.Errorf("equipment bag full while swapping title")
					}
					prev.Slot = freeSlot
					bag.Equipment = append(bag.Equipment, prev)
					cp := prev
					swappedToBag = &cp
				}
			}
			equipped := taken
			equipped.Slot = protocol.WornTitleSlot
			bag.Worn = append(bag.Worn, equipped)
		}
		bagAfter = bag
		nextState, serr := inventory.SaveBag(current.State, bag)
		if serr != nil {
			return nil, nil, serr
		}
		rec, _ := json.Marshal(taken)
		return nextState, rec, nil
	})
	if err != nil {
		return refuse(5), nil
	}
	if applied {
		delete(st.Items[tab], tbSlot)
		if len(st.Items[tab]) == 0 {
			delete(st.Items, tab)
		}
		if swappedToTB != nil {
			if st.Items[swappedToTB.Tab] == nil {
				st.Items[swappedToTB.Tab] = map[uint16]inventory.BagEquipment{}
			}
			st.Items[swappedToTB.Tab][swappedToTB.Slot] = swappedToTBRow
			if swappedToTB.QuestID > 0 {
				st.CompletedQuests[swappedToTB.QuestID] = true
				delete(st.QuestRemaining, swappedToTB.QuestID)
			}
		}
		if err := saveTitleBook(store, w.account, w.role.ID, st); err != nil {
			return nil, err
		}
	}
	saved.WireID = w.role.WireID
	w.role = saved

	out := []outboundPacket{
		{"titlebook_take_ack", 1, protocol.CmdTitleBookTake, protocol.TitleBookMoveSuccess(req.InvSpace, req.InvSlot, req.TabIdx, req.SlotIdx)},
	}
	if req.InvSpace == 3 {
		if swappedToTB != nil {
			if tbUpd, uerr := protocol.US224TitleBookSpaceUpdate(swappedToTB.Tab, [][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(swappedToTBRow)}); uerr == nil {
				out = append(out, outboundPacket{"titlebook_swapped_slot_updated", 0, 14, tbUpd})
			}
		}
		if swappedToBag != nil {
			if bagUpd, uerr := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(*swappedToBag)}); uerr == nil {
				out = append(out, outboundPacket{"titlebook_swapped_bag_updated", 0, 14, bagUpd})
			}
		}
		if saved.WireID != 0 && saved.WireID != 0xffff {
			if fameBody, ferr := protocol.AdventurerFameUpdate(saved.WireID, w.titleBookEquipmentCatalog().AdventurerFame(saved.State)); ferr == nil {
				out = append(out, outboundPacket{"titlebook_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
			}
		}
		if w.characters != nil && w.activeDungeon == nil && !w.selectingDungeon && saved.WireID != 0 && saved.WireID != 0xffff && saved.Name != "" {
			if body, berr := w.entryBasicProbe(saved); berr == nil {
				out = append(out, outboundPacket{"titlebook_town_appearance_updated", 0, 2, body})
			}
		}
		_ = bagAfter
		out = append(out, outboundPacket{"titlebook_status_recalculated", 0, protocol.NotiBasePercentStatusRefresh, protocol.BasePercentStatusRefresh()})
	}
	return out, nil
}

// handleTitleBookSkin handles CMD 560 (0x230): set or clear equipped Title Skin animation.
func (w *worldSession) handleTitleBookSkin(p []byte) ([]outboundPacket, error) {
	store := w.titleBookStore()
	if w == nil || store == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("titlebook skin unavailable")
	}
	titleItemID, err := protocol.DecodeTitleBookSkin(p)
	if err != nil {
		return nil, err
	}
	st := loadTitleBook(store, w.account, w.role.ID)
	bag, _ := inventory.ReadBag(w.role.State)
	if titleItemID != 0 && !st.ownsTemplate(titleItemID, &bag, w.titleBook) {
		return []outboundPacket{{"titlebook_skin_refused", 1, protocol.CmdTitleBookSkin, protocol.TitleBookSkinRefused(1)}}, nil
	}
	st.TitleSkin = titleItemID
	if err := saveTitleBook(store, w.account, w.role.ID, st); err != nil {
		return nil, err
	}
	return []outboundPacket{
		{"titlebook_skin_ack", 1, protocol.CmdTitleBookSkin, protocol.TitleBookSkinSuccess(titleItemID)},
	}, nil
}

// Live server-side hooks: evaluate newly satisfied Title Book quests and emit NOTI 346.

func (w *worldSession) checkTitleBookServerConditions(ctx context.Context) []outboundPacket {
	store := w.titleBookStore()
	if w == nil || w.titleBook == nil || store == nil || w.role.ID == 0 {
		return nil
	}
	var completedIDs []uint32
	if w.quests != nil {
		if done, err := w.quests.Completed(ctx, w.role); err == nil {
			completedIDs = done
		}
	}
	var acctMats map[uint32]uint32
	if store != nil {
		acctMats, _ = store.AccountMaterials(w.account)
	}
	st := loadTitleBook(store, w.account, w.role.ID)
	pvpRec := w.loadArenaRecord()
	unlocked, changed := evaluateServerTitleQuests(&st, w.titleBook, w.titleBookEquipmentCatalog(), w.role, completedIDs, acctMats, pvpRec)
	if !changed {
		return nil
	}
	if err := saveTitleBook(store, w.account, w.role.ID, st); err != nil {
		return nil
	}
	var out []outboundPacket
	for _, entry := range unlocked {
		out = append(out, outboundPacket{
			"titlebook_unlocked",
			0,
			protocol.NotiTitleBookUnlock,
			protocol.TitleBookUnlockNoti(entry.QuestID, uint32(entry.Tab), uint32(entry.Slot), entry.PrimaryItemID(), 0),
		})
	}
	return out
}

func (w *worldSession) checkTitleBookAfterDungeonClear(dungeonID uint32) []outboundPacket {
	if w == nil || w.titleBook == nil || w.role.ID == 0 || dungeonID == 0 {
		return nil
	}
	charLv := w.titleBookCharLevel()
	var out []outboundPacket
	for _, qid := range w.titleBook.QuestOrder {
		entry := w.titleBook.ByQuest[qid]
		if entry == nil || entry.Kind != "[clear a dungeon]" || entry.SubType != 6 {
			continue
		}
		if entry.MinLevel > 0 && charLv < entry.MinLevel {
			continue
		}
		matched := false
		for i := 0; i < len(entry.ObjectiveInts); i += 2 {
			if entry.ObjectiveInts[i] == int32(dungeonID) {
				matched = true
				break
			}
		}
		if matched {
			if pkts, err := w.applyTitleBookQuestDelta(qid, [3]uint16{1, 0, 0}, false); err == nil {
				out = append(out, pkts...)
			}
		}
	}
	return out
}

func (w *worldSession) checkTitleBookAfterDungeonResult(clear dungeonClearSummary) []outboundPacket {
	if w == nil || w.titleBook == nil || w.role.ID == 0 || clear.DungeonID == 0 {
		return nil
	}
	charLv := w.titleBookCharLevel()
	var out []outboundPacket
	for _, qid := range w.titleBook.QuestOrder {
		entry := w.titleBook.ByQuest[qid]
		if entry == nil || entry.Kind != "[condition under clear]" {
			continue
		}
		if entry.MinLevel > 0 && charLv < entry.MinLevel {
			continue
		}
		if len(entry.ObjectiveInts) < 2 {
			continue
		}
		if entry.ObjectiveInts[0] != -1 && entry.ObjectiveInts[0] != int32(clear.DungeonID) {
			continue
		}
		if int32(clear.Difficulty) < entry.ObjectiveInts[1] {
			continue
		}
		matched := false
		switch entry.SubType {
		case 0:
			// [condition under clear] sub_type=0 checks clear elapsed time <= ObjectiveInts[2] seconds.
			if len(entry.ObjectiveInts) >= 3 && entry.ObjectiveInts[2] > 0 &&
				clear.ElapsedMS > 0 && clear.ElapsedMS <= uint32(entry.ObjectiveInts[2])*1000 {
				matched = true
			}
		case 6:
			if entry.ObjectiveInts[0] > 0 {
				matched = true
			}
		}
		if matched {
			if pkts, err := w.applyTitleBookQuestDelta(qid, [3]uint16{1, 0, 0}, false); err == nil {
				out = append(out, pkts...)
			}
		}
	}
	return out
}

func (w *worldSession) checkTitleBookAfterDisjoint(itemCount uint16, rewards []protocol.DisjointReward) []outboundPacket {
	if w == nil || w.titleBook == nil || w.role.ID == 0 || itemCount == 0 {
		return nil
	}
	charLv := w.titleBookCharLevel()
	rewardSet := make(map[uint32]bool, len(rewards))
	for _, r := range rewards {
		if r.Template > 0 {
			rewardSet[r.Template] = true
		}
	}
	var out []outboundPacket
	for _, qid := range w.titleBook.QuestOrder {
		entry := w.titleBook.ByQuest[qid]
		if entry == nil || entry.Kind != "[disjoint item]" {
			continue
		}
		if entry.MinLevel > 0 && charLv < entry.MinLevel {
			continue
		}
		matched := false
		if len(entry.ObjectiveInts) == 0 || entry.ObjectiveInts[0] == -1 {
			matched = true
		} else {
			for i := 1; i+1 < len(entry.ObjectiveInts); i += 2 {
				if tpl := entry.ObjectiveInts[i]; tpl > 0 && rewardSet[uint32(tpl)] {
					matched = true
					break
				}
			}
		}
		if matched {
			if pkts, err := w.applyTitleBookQuestDelta(qid, [3]uint16{itemCount, 0, 0}, false); err == nil {
				out = append(out, pkts...)
			}
		}
	}
	return out
}

// checkTitleBookAfterItemUse increments [use item] Title Book quests (e.g. Q6532 Clear Cubes,
// consumables, and potions) when an item is consumed in combat or inventory.
func (w *worldSession) checkTitleBookAfterItemUse(templateID uint32, count uint16) []outboundPacket {
	if w == nil || w.titleBook == nil || w.role.ID == 0 || templateID == 0 || count == 0 {
		return nil
	}
	charLv := w.titleBookCharLevel()
	var out []outboundPacket
	for _, qid := range w.titleBook.QuestOrder {
		entry := w.titleBook.ByQuest[qid]
		if entry == nil || entry.Kind != "[use item]" {
			continue
		}
		if entry.MinLevel > 0 && charLv < entry.MinLevel {
			continue
		}
		// ObjectiveInts format: [pairCount, tpl1, qty1, tpl2, qty2, ...]
		for i := 1; i+1 < len(entry.ObjectiveInts); i += 2 {
			if entry.ObjectiveInts[i] == int32(templateID) {
				if pkts, err := w.applyTitleBookQuestDelta(qid, [3]uint16{count, 0, 0}, false); err == nil {
					out = append(out, pkts...)
				}
				break
			}
		}
	}
	return out
}

// checkTitleBookAfterUpgrade evaluates [amplify item] Title Book quests (Q6589/Q6590/Q6591)
// after reinforcement, amplification, or equipment modification.
func (w *worldSession) checkTitleBookAfterUpgrade(eqTemplate uint32, outcome byte, oldLevel, newLevel byte) []outboundPacket {
	if w == nil || w.titleBook == nil || w.role.ID == 0 || eqTemplate == 0 {
		return nil
	}
	charLv := w.titleBookCharLevel()
	eqCat := w.titleBookEquipmentCatalog()
	var rarity int32
	var metaOK bool
	if eqCat != nil {
		_, rarity, metaOK = eqCat.EffectiveMeta(eqTemplate, byte(charLv))
	}
	var out []outboundPacket
	for _, qid := range w.titleBook.QuestOrder {
		entry := w.titleBook.ByQuest[qid]
		if entry == nil || entry.Kind != "[amplify item]" || len(entry.ObjectiveInts) < 2 {
			continue
		}
		if entry.MinLevel > 0 && charLv < entry.MinLevel {
			continue
		}
		targetLv := entry.ObjectiveInts[0]
		minRarity := entry.ObjectiveInts[1]
		if minRarity >= 0 && (!metaOK || rarity < minRarity) {
			continue
		}
		matched := false
		switch entry.SubType {
		case 0:
			matched = outcome == 0 && (targetLv < 0 || int32(newLevel) >= targetLv)
		case 3:
			matched = outcome != 0 && (targetLv < 0 || int32(oldLevel) >= targetLv)
		}
		if matched {
			if pkts, err := w.applyTitleBookQuestDelta(qid, [3]uint16{1, 0, 0}, false); err == nil {
				out = append(out, pkts...)
			}
		}
	}
	return out
}

// checkTitleBookAfterItemGet increments [get item] Title Book quests (e.g. Q6542)
// when an item is picked up in a dungeon.
func (w *worldSession) checkTitleBookAfterItemGet(templateID uint32, count uint16) []outboundPacket {
	if w == nil || w.titleBook == nil || w.role.ID == 0 || templateID == 0 || count == 0 {
		return nil
	}
	charLv := w.titleBookCharLevel()
	eqCat := w.titleBookEquipmentCatalog()
	var out []outboundPacket
	for _, qid := range w.titleBook.QuestOrder {
		entry := w.titleBook.ByQuest[qid]
		if entry == nil || entry.Kind != "[get item]" || (entry.SubType != 2 && entry.SubType > 0) {
			continue
		}
		if entry.MinLevel > 0 && charLv < entry.MinLevel {
			continue
		}
		if len(entry.ObjectiveInts) >= 3 {
			minRarity := entry.ObjectiveInts[0]
			minLvReq := entry.ObjectiveInts[1]
			wantTpl := entry.ObjectiveInts[2]
			if wantTpl > 0 && uint32(wantTpl) != templateID {
				continue
			}
			if minRarity > 0 || minLvReq > 0 {
				if eqCat == nil {
					continue
				}
				minLv, rarity, ok := eqCat.EffectiveMeta(templateID, byte(charLv))
				if !ok || rarity < minRarity || minLv < minLvReq {
					continue
				}
			}
		}
		if pkts, err := w.applyTitleBookQuestDelta(qid, [3]uint16{count, 0, 0}, false); err == nil {
			out = append(out, pkts...)
		}
	}
	return out
}

// checkTitleBookAfterDelete credits [use item] Title Book quests when CMD 18
// deletes an item with DeleteType == 2 (combat/cube consumption), ignoring
// manual inventory discards (DeleteType == 1) and idempotent replays.
func (w *worldSession) checkTitleBookAfterDelete(items []protocol.DeleteItemEntry, applied bool) []outboundPacket {
	if !applied || len(items) == 0 {
		return nil
	}
	var out []outboundPacket
	for _, it := range items {
		if it.DeleteType != 2 || it.Template == 0 || it.Count == 0 {
			continue
		}
		cnt := uint16(it.Count)
		if it.Count > 0xffff {
			cnt = 0xffff
		}
		out = append(out, w.checkTitleBookAfterItemUse(it.Template, cnt)...)
	}
	return out
}
