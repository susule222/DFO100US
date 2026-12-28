package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

const townAuctionCatalog = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"

func townAuctionMaterial(id uint32) bool {
	switch id {
	case 3019, 3020, 3021, 3022, 3023, 3027, 3028, 3030, 3049,
		3033, 3034, 3035, 3036, 3037, 3262,
		3166, 3167, 3300, 3301:
		return true
	default:
		return false
	}
}

func townAuctionMailboxCommand(id uint16) bool {
	return id == protocol.CmdMailboxReceive || id == protocol.CmdAuctionMailboxOpen || id == protocol.CmdAuctionMailboxCollect
}

func isTownAuctionSequentialID(id uint64) bool {
	const base = uint64(1) << 62
	return id > base && id-base < (uint64(1)<<32)
}

func (w *worldSession) townAuctionIndex() *auctionCatalogIndex {
	if w == nil {
		return nil
	}
	if w.townAuctionAI != nil && w.townAuctionAI.catalog != nil {
		return w.townAuctionAI.catalog
	}
	if w.loot != nil && (len(w.loot.Catalog.Items) > 0 || w.titleBookEquipmentCatalog() != nil) {
		return buildAuctionCatalogIndex(w.loot, w.titleBookEquipmentCatalog())
	}
	return nil
}

func (w *worldSession) townAuctionRules() storage.TownAuctionRules {
	if w != nil && w.townAuctionAI != nil {
		return w.townAuctionAI.rules
	}
	return storage.TownAuctionRules{
		SellerLimit: storage.TownAuctionSellerLimit,
	}
}

func (w *worldSession) townAuctionStackableRule(rules inventory.BagRules, id uint32) (slotRange [2]uint16, stackLimit uint32, meta auctionItemMeta, ok bool) {
	if townAuctionMaterial(id) {
		slots := rules.Slots["[material]"]
		limit := rules.DefaultStackLimitForCategory("[material]")
		if slots[0] == 0 || slots[1] < slots[0] || limit == 0 {
			return [2]uint16{}, 0, auctionItemMeta{}, false
		}
		meta = auctionItemMeta{Template: id, Tradeable: true, ItemKind: "stackable", Category: 13002}
		if idx := w.townAuctionIndex(); idx != nil {
			if m, found := idx.Lookup(id); found {
				meta = m
			}
		}
		return slots, limit, meta, true
	}
	idx := w.townAuctionIndex()
	if idx == nil || w.loot == nil {
		return [2]uint16{}, 0, auctionItemMeta{}, false
	}
	m, found := idx.Lookup(id)
	if !found || !m.Tradeable || m.ItemKind != "stackable" {
		return [2]uint16{}, 0, auctionItemMeta{}, false
	}
	catKey := "[throw]"
	var itemLimit uint32
	if catItem, hasItem := w.loot.Catalog.Items[id]; hasItem {
		itemLimit = catItem.StackLimit
		st := catItem.StackableType
		if alias, ok := rules.SlotAliases[st]; ok {
			catKey = alias
		} else if st != "" {
			catKey = st
		}
	} else {
		switch auctionCategoryTop(m.Category) {
		case 13000:
			catKey = "[material]"
		case 33000:
			catKey = "[material expert job]"
		case 30000:
			catKey = "[avatar emblem]"
		}
	}
	slots := rules.Slots[catKey]
	if slots[0] == 0 || slots[1] < slots[0] {
		slots = rules.Slots["[throw]"]
	}
	if slots[0] == 0 || slots[1] < slots[0] {
		slots = rules.Slots["[material]"]
	}
	if slots[0] == 0 || slots[1] < slots[0] {
		return [2]uint16{}, 0, auctionItemMeta{}, false
	}
	limit := itemLimit
	if limit == 0 {
		limit = rules.DefaultStackLimitForCategory(catKey)
	}
	if limit == 0 {
		limit = 1000
	}
	return slots, limit, m, true
}

func (w *worldSession) townAuctionEquipmentRule(rules inventory.BagRules, id uint32) (slotRange [2]uint16, meta auctionItemMeta, ok bool) {
	eqSlots := rules.EquipmentSlots
	if eqSlots[0] == 0 || eqSlots[1] < eqSlots[0] {
		eqSlots = [2]uint16{9, 64}
	}
	idx := w.townAuctionIndex()
	if idx == nil {
		return [2]uint16{}, auctionItemMeta{}, false
	}
	m, found := idx.Lookup(id)
	if !found || !m.Tradeable || m.ItemKind != "equipment" {
		return [2]uint16{}, auctionItemMeta{}, false
	}
	return eqSlots, m, true
}

func (w *worldSession) buildTownAuctionInventory() (storage.TownAuctionInventory, *[]byte, error) {
	if w == nil || w.loot == nil {
		return storage.TownAuctionInventory{}, nil, storage.ErrAuctionItem
	}
	rules := w.loot.BagRules
	matSlots := rules.Slots["[material]"]
	matLimit := rules.DefaultStackLimitForCategory("[material]")
	if rules.Source != townAuctionCatalog || w.loot.Catalog.Source.Checksum != rules.Source ||
		w.role.ConfigVersion != rules.Source || matSlots[0] == 0 || matSlots[1] < matSlots[0] || matLimit == 0 {
		return storage.TownAuctionInventory{}, nil, storage.ErrAuctionItem
	}
	var changes [][protocol.CurrentItemRecordSize]byte
	save := func(role storage.Character, b inventory.Bag) (json.RawMessage, error) {
		return inventory.SaveBag(role.State, b)
	}
	read := func(role storage.Character) (inventory.Bag, error) {
		if role.ConfigVersion != rules.Source {
			return inventory.Bag{}, storage.ErrAuctionItem
		}
		return inventory.ReadBag(role.State)
	}
	var inventoryPacket []byte
	inv := storage.TownAuctionInventory{
		Take: func(role storage.Character, slot uint16, item, count uint32) (json.RawMessage, error) {
			b, err := read(role)
			if err != nil {
				return nil, err
			}
			eqSlots, _, isEq := w.townAuctionEquipmentRule(rules, item)
			if isEq && slot >= eqSlots[0] && slot <= eqSlots[1] && count == 1 {
				for i, row := range b.Equipment {
					if row.Slot != slot {
						continue
					}
					if row.Template != item || !townAuctionEquipmentUnlocked(row) {
						return nil, storage.ErrAuctionItem
					}
					b.Equipment = append(b.Equipment[:i], b.Equipment[i+1:]...)
					changes = append(changes, protocol.EmptySlotItem(slot))
					return save(role, b)
				}
				return nil, storage.ErrAuctionItem
			}
			slots, limit, _, ok := w.townAuctionStackableRule(rules, item)
			if !ok || slot < slots[0] || slot > slots[1] || count == 0 || count > limit {
				return nil, storage.ErrAuctionItem
			}
			for i, row := range b.Items {
				if row.Slot != slot {
					continue
				}
				if row.Template != item || row.Amount < count || !townAuctionUnlocked(row) {
					return nil, storage.ErrAuctionItem
				}
				if row.Amount == count {
					b.Items = append(b.Items[:i], b.Items[i+1:]...)
					changes = append(changes, protocol.EmptySlotItem(slot))
				} else {
					b.Items[i].Amount -= count
					changes = append(changes, inventory.BagItemRow(b.Items[i]))
				}
				return save(role, b)
			}
			return nil, storage.ErrAuctionItem
		},
		Pay: func(role storage.Character, total uint32) (json.RawMessage, error) {
			b, err := read(role)
			if err != nil {
				return nil, err
			}
			if b.Gold < total {
				return nil, storage.ErrAuctionFunds
			}
			b.Gold -= total
			changes = append(changes, protocol.OrdinaryItem(0, 0, b.Gold))
			return save(role, b)
		},
	}
	inv.Grant = func(role storage.Character, mail storage.TownAuctionDelivery) (json.RawMessage, error) {
		b, err := read(role)
		if err != nil {
			return nil, err
		}
		if mail.Kind == "proceeds" && mail.Template == 0 && mail.Count == 0 && mail.Gold > 0 {
			if uint64(b.Gold)+uint64(mail.Gold) > math.MaxUint32 {
				return nil, storage.ErrAuctionFull
			}
			b.Gold += mail.Gold
			changes = append(changes, protocol.OrdinaryItem(0, 0, b.Gold))
			return save(role, b)
		}
		if (mail.Kind != "purchase" && mail.Kind != "return") || mail.Gold != 0 || mail.Template == 0 || mail.Count == 0 {
			return nil, storage.ErrAuctionItem
		}
		occupied := make(map[uint16]bool, len(b.Items)+len(b.Equipment))
		for _, row := range b.Equipment {
			occupied[row.Slot] = true
		}
		for _, row := range b.Items {
			occupied[row.Slot] = true
		}
		if mail.ItemKind == "equipment" {
			eqSlots, meta, ok := w.townAuctionEquipmentRule(rules, mail.Template)
			if !ok || mail.Count != 1 {
				return nil, storage.ErrAuctionItem
			}
			dur := mail.Durability
			if dur == 0 {
				dur = meta.Durability
			}
			if dur == 0 {
				dur = 35
			}
			for k := uint32(eqSlots[0]); k <= uint32(eqSlots[1]); k++ {
				slot := uint16(k)
				if !occupied[slot] {
					eq := auctionEquipmentRecord(mail.Template, dur, mail.Upgrade, mail.Equipment)
					eq.Slot = slot
					b.Equipment = append(b.Equipment, eq)
					changes = append(changes, inventory.EquipmentRow(eq))
					return save(role, b)
				}
			}
			return nil, storage.ErrAuctionFull
		}
		slots, limit, _, ok := w.townAuctionStackableRule(rules, mail.Template)
		if !ok || mail.Count > limit {
			return nil, storage.ErrAuctionItem
		}
		// Never merge delivered items into a locked or upgraded stack or write beyond the verified slot range.
		for i, row := range b.Items {
			if row.Template == mail.Template && row.Upgrade == 0 && row.Slot >= slots[0] && row.Slot <= slots[1] &&
				townAuctionUnlocked(row) && uint64(row.Amount)+uint64(mail.Count) <= uint64(limit) {
				b.Items[i].Amount += mail.Count
				changes = append(changes, inventory.BagItemRow(b.Items[i]))
				return save(role, b)
			}
		}
		for k := uint32(slots[0]); k <= uint32(slots[1]); k++ {
			slot := uint16(k)
			if !occupied[slot] {
				b.Items = append(b.Items, inventory.BagItem{Slot: slot, Template: mail.Template, Amount: mail.Count})
				changes = append(changes, protocol.OrdinaryItem(slot, mail.Template, mail.Count))
				return save(role, b)
			}
		}
		return nil, storage.ErrAuctionFull
	}
	inv.TakeWithMaterials = func(role storage.Character, slot uint16, item, count uint32, acctMats map[uint32]uint32) (json.RawMessage, map[uint32]int64, error) {
		if inventory.IsAccountCubeOrSoul(item) && !inventory.IsCubeFragment(item) {
			return nil, nil, storage.ErrAuctionItem
		}
		if cubeSlot, isCube := inventory.AccountCubeSoulSlot(item); isCube && inventory.IsCubeFragment(item) && slot == cubeSlot {
			if _, err := read(role); err != nil {
				return nil, nil, err
			}
			if count == 0 || acctMats[item] < count {
				return nil, nil, storage.ErrAuctionItem
			}
			remaining := acctMats[item] - count
			if remaining == 0 {
				changes = append(changes, protocol.EmptySlotItem(cubeSlot))
			} else {
				changes = append(changes, protocol.OrdinaryItem(cubeSlot, item, remaining))
			}
			return role.State, map[uint32]int64{item: -int64(count)}, nil
		}
		state, err := inv.Take(role, slot, item, count)
		return state, nil, err
	}
	inv.GrantWithMaterials = func(role storage.Character, mail storage.TownAuctionDelivery, acctMats map[uint32]uint32) (json.RawMessage, map[uint32]int64, error) {
		if mail.ItemKind != "equipment" && (mail.Kind == "purchase" || mail.Kind == "return") &&
			mail.Gold == 0 && mail.Template != 0 && mail.Count != 0 && inventory.IsCubeFragment(mail.Template) {
			if _, err := read(role); err != nil {
				return nil, nil, err
			}
			cubeSlot, isCube := inventory.AccountCubeSoulSlot(mail.Template)
			if !isCube {
				return nil, nil, storage.ErrAuctionItem
			}
			sum := uint64(acctMats[mail.Template]) + uint64(mail.Count)
			if sum > math.MaxUint32 {
				return nil, nil, storage.ErrAuctionFull
			}
			changes = append(changes, protocol.OrdinaryItem(cubeSlot, mail.Template, uint32(sum)))
			return role.State, map[uint32]int64{mail.Template: int64(mail.Count)}, nil
		}
		state, err := inv.Grant(role, mail)
		return state, nil, err
	}
	inv.Prepare = func(role storage.Character) error {
		if _, err := read(role); err != nil {
			return err
		}
		// Several attachments in one collection may merge into the same
		// slot. NOTI14 must contain only the final value for each slot.
		index := make(map[uint16]int, len(changes))
		var rows [][protocol.CurrentItemRecordSize]byte
		for _, row := range changes {
			slot := binary.LittleEndian.Uint16(row[:])
			if i, ok := index[slot]; ok {
				rows[i] = row
			} else {
				index[slot] = len(rows)
				rows = append(rows, row)
			}
		}
		if len(rows) == 0 {
			return nil
		}
		var err error
		inventoryPacket, err = protocol.US224InventoryUpdate(rows)
		return err
	}
	return inv, &inventoryPacket, nil
}

func townAuctionCode(err error) uint16 {
	switch {
	case errors.Is(err, storage.ErrAuctionFunds):
		return 0x90
	case errors.Is(err, storage.ErrAuctionItem):
		return 0x91
	case errors.Is(err, storage.ErrAuctionOffer):
		return 0x96
	case errors.Is(err, storage.ErrAuctionPrice):
		return 0x98
	case errors.Is(err, storage.ErrAuctionFull):
		return 0x9e
	default:
		return protocol.AuctionBadRequest
	}
}

func townAuctionAck(id uint16, payload []byte) outboundPacket {
	return outboundPacket{Name: "auction_ack", Kind: 1, ID: id, Payload: payload}
}

func townAuctionReject(id uint16, code uint16) []outboundPacket {
	if townAuctionMailboxCommand(id) {
		return []outboundPacket{townAuctionAck(id, []byte{0, 0})}
	}
	return []outboundPacket{townAuctionAck(id, protocol.AuctionFailure(code))}
}

func townAuctionUnlocked(row inventory.BagItem) bool {
	return !row.SortLocked && row.ItemLock == 0 && row.UnlockAt == 0
}

func townAuctionEquipmentUnlocked(row inventory.BagEquipment) bool {
	return !row.SortLocked && row.ItemLock == 0 && row.UnlockAt == 0 && row.RentalUntil == 0
}

func auctionEquipmentRecord(template uint32, durability uint16, upgrade byte, raw json.RawMessage) inventory.BagEquipment {
	var eq inventory.BagEquipment
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &eq)
	}
	eq.Slot = 0
	eq.SortLocked = false
	eq.ItemLock = 0
	eq.UnlockAt = 0
	eq.RentalUntil = 0
	if eq.Template == 0 {
		eq.Template = template
	}
	if eq.Upgrade == 0 && upgrade != 0 {
		eq.Upgrade = upgrade
	}
	if eq.Durability == 0 {
		eq.Durability = durability
	}
	if eq.Durability == 0 {
		eq.Durability = 35
	}
	return eq
}

func offerToMaterialRow(o storage.TownAuctionOffer, nowSec int64) protocol.AuctionMaterialRow {
	hours := uint8(24)
	if o.ExpiresAt > 0 && nowSec > 0 {
		rem := o.ExpiresAt - nowSec
		if rem <= 0 {
			rem = 3600
		}
		h := (rem + 3599) / 3600
		if h < 1 {
			h = 1
		}
		if h > 48 {
			h = 48
		}
		hours = uint8(h)
	}
	row := protocol.AuctionMaterialRow{
		ID:             o.ID,
		Template:       o.Template,
		Count:          o.Count,
		TotalPrice:     o.Count * o.UnitPrice,
		RemainingHours: hours,
	}
	if o.ItemKind == "equipment" {
		row.ItemRecord = inventory.AuctionEquipmentRow(auctionEquipmentRecord(o.Template, o.Durability, o.Upgrade, o.Equipment))
		row.HasItemRecord = true
	}
	return row
}

func offerToSummaryRow(o storage.TownAuctionOffer, ts uint32) protocol.AuctionSummaryRow {
	var rec [protocol.CurrentItemRecordSize]byte
	if o.ItemKind == "equipment" {
		rec = inventory.AuctionEquipmentRow(auctionEquipmentRecord(o.Template, o.Durability, o.Upgrade, o.Equipment))
	} else {
		rec = protocol.AuctionStackableItem(o.Template, o.Count)
	}
	return protocol.AuctionSummaryRow{
		ItemRecord: rec,
		Timestamp:  ts,
		UnitPrice:  o.UnitPrice,
	}
}

func (w *worldSession) inspectPlayerBagItem(slot uint16, template uint32) (itemKind string, upgrade byte, durability uint16, eqRaw json.RawMessage, ok bool) {
	if w == nil || w.characters == nil || w.characters.Store == nil {
		return "", 0, 0, nil, false
	}
	role, err := w.characters.Store.LiveCharacter(w.account, w.role.ID)
	if err != nil {
		return "", 0, 0, nil, false
	}
	b, err := inventory.ReadBag(role.State)
	if err != nil {
		return "", 0, 0, nil, false
	}
	for _, eq := range b.Equipment {
		if eq.Slot == slot && eq.Template == template {
			clean := eq
			clean.Slot = 0
			clean.SortLocked = false
			clean.ItemLock = 0
			clean.UnlockAt = 0
			clean.RentalUntil = 0
			rawEq, _ := json.Marshal(clean)
			return "equipment", eq.Upgrade, eq.Durability, rawEq, true
		}
	}
	for _, it := range b.Items {
		if it.Slot == slot && it.Template == template {
			return "stackable", 0, 0, nil, true
		}
	}
	if cubeSlot, isCube := inventory.AccountCubeSoulSlot(template); isCube && inventory.IsCubeFragment(template) && slot == cubeSlot {
		return "stackable", 0, 0, nil, true
	}
	return "", 0, 0, nil, false
}

// isAuctionWindowOpenUsage reports whether a CMD 585 UI-usage frame is the one the
// auction window's OnOpen (0x144841e70 -> 0x1448422f1) emits: type 0, arg 0, then -1 fillers.
func isAuctionWindowOpenUsage(p []byte) bool {
	if len(p) < 12 {
		return false
	}
	return binary.LittleEndian.Uint32(p[0:4]) == 0 &&
		binary.LittleEndian.Uint32(p[4:8]) == 0 &&
		binary.LittleEndian.Uint32(p[8:12]) == math.MaxUint32
}

// townAuctionOpenListingPlan builds the unsolicited ACK 186 that fills the Auction Hall
// list with the "All" category (first 60-row batch) right after the window opens.
// It returns nil unless a normal market list could be produced (never sends refusals).
func (w *worldSession) townAuctionOpenListingPlan(ctx context.Context) []outboundPacket {
	if w == nil || w.townAuctionAI == nil {
		return nil
	}
	body := make([]byte, 76)
	binary.LittleEndian.PutUint16(body[4:6], protocol.AuctionCategoryAll)
	body[6] = 8                                            // no rarity filter (HasRarity requires < 8)
	body[8] = 0x1f                                         // max upgrade 31
	body[18] = 8                                           // max refine
	body[19] = 3                                           // client default sort byte (captured from real CMD 187)
	binary.LittleEndian.PutUint32(body[24:28], 0x7fffffff) // max price
	for i := 0; i < 6; i++ {
		binary.LittleEndian.PutUint16(body[28+i*2:], 2) // no column sort
	}
	plan, result := w.townAuctionPlan(ctx, protocol.CmdAuctionCategoryBrowse, body, nil)
	if result != "town_market_list" {
		return nil
	}
	return plan
}

// The caller has already verified the session and selected character. Keep
// transactional decisions on the persisted bag, not the world-session copy.
func (w *worldSession) townAuctionPlan(ctx context.Context, id uint16, body, raw []byte) ([]outboundPacket, string) {
	if id == protocol.CmdRaidAuctionBid || id == protocol.CmdAuctionBidList {
		p, result := auctionCommandPlan(id, body)
		return []outboundPacket{p}, result
	}
	if w == nil || w.characters == nil || w.characters.Store == nil || w.loot == nil ||
		w.activeDungeon != nil || w.selectingDungeon || w.inTutorial {
		return townAuctionReject(id, protocol.AuctionClosed), "town_market_unavailable"
	}
	store := w.characters.Store
	nowSec := time.Now().Unix()

	if id == protocol.CmdAuctionPriceInfo {
		if err := protocol.ValidateAuctionRequest(id, body); err != nil {
			return townAuctionReject(id, protocol.AuctionBadRequest), "invalid_body"
		}
		item := binary.LittleEndian.Uint32(body)
		ref, pHist, vHist, hasData, err := store.AuctionPriceStats(ctx, item)
		if err == nil && hasData && ref > 0 {
			return []outboundPacket{townAuctionAck(id, protocol.AuctionPriceInfo(item, ref, pHist, vHist))}, "town_market_price_info"
		}
		offers, oerr := store.TownAuctionOffersAt(ctx, w.account, w.role.ID, false, map[uint32]bool{item: true}, nowSec)
		if oerr == nil && len(offers) > 0 {
			var sumP, sumC uint64
			for _, o := range offers {
				sumP += uint64(o.UnitPrice) * uint64(o.Count)
				sumC += uint64(o.Count)
			}
			if sumC > 0 {
				avg := uint32(sumP / sumC)
				pHist[5], vHist[5] = avg, uint32(sumC)
				return []outboundPacket{townAuctionAck(id, protocol.AuctionPriceInfo(item, avg, pHist, vHist))}, "town_market_price_info"
			}
		}
		return []outboundPacket{townAuctionAck(id, protocol.AuctionPriceInfoWithoutHistory(item))}, "no_price_history"
	}

	inv, inventoryPacketPtr, err := w.buildTownAuctionInventory()
	if err != nil {
		return townAuctionReject(id, protocol.AuctionClosed), "town_market_unsupported_inventory"
	}
	bad := func() ([]outboundPacket, string) {
		return townAuctionReject(id, protocol.AuctionBadRequest), "invalid_body"
	}
	refused := func(err error) ([]outboundPacket, string) {
		return townAuctionReject(id, townAuctionCode(err)), err.Error()
	}
	finish := func(saved storage.Character, reply []byte, label string) ([]outboundPacket, string) {
		saved.WireID = w.role.WireID
		w.role = saved
		// Purchase ACK precedes NOTI14: the client first estimates its
		// gold on ACK, then receives the persisted authoritative amount.
		out := []outboundPacket{townAuctionAck(id, reply)}
		if len(*inventoryPacketPtr) != 0 {
			update := outboundPacket{Name: "auction_inventory", Kind: 0, ID: 14, Payload: *inventoryPacketPtr}
			if id == protocol.CmdAuctionMailboxCollect || id == protocol.CmdMailboxReceive {
				return []outboundPacket{update, out[0]}, label
			}
			out = append(out, update)
		}
		return out, label
	}

	rules := w.townAuctionRules()
	idx := w.townAuctionIndex()
	itemAllowed := func(o storage.TownAuctionOffer) bool {
		if townAuctionMaterial(o.Template) {
			return true
		}
		if idx == nil {
			return false
		}
		m, ok := idx.Lookup(o.Template)
		return ok && m.Tradeable
	}
	offerCategory := func(o storage.TownAuctionOffer) uint16 {
		if idx != nil {
			if m, ok := idx.Lookup(o.Template); ok && m.Category != 0 {
				return m.Category
			}
		}
		return o.Category
	}

	switch id {
	case protocol.CmdAuctionQuickSearch, protocol.CmdAuctionCategorySearch:
		if w.townAuctionAI != nil {
			_, _ = w.townAuctionAI.PulseIfStale(ctx, time.Unix(nowSec, 0), 5*time.Second)
		}
		var filter map[uint32]bool
		var catCode uint16
		if id == protocol.CmdAuctionQuickSearch {
			ids, derr := protocol.DecodeAuctionQuickSearch(body)
			if derr != nil {
				return bad()
			}
			filter = make(map[uint32]bool, len(ids))
			for _, t := range ids {
				filter[t] = true
			}
		} else {
			c, derr := protocol.DecodeAuctionCategorySearch(body)
			if derr != nil {
				return bad()
			}
			catCode = c
		}
		offers, oerr := store.TownAuctionOffersAt(ctx, w.account, w.role.ID, false, filter, nowSec)
		if oerr != nil {
			return refused(oerr)
		}
		bestByTemplate := make(map[uint32]storage.TownAuctionOffer)
		order := make([]uint32, 0, len(offers))
		for _, o := range offers {
			if !itemAllowed(o) {
				continue
			}
			if id == protocol.CmdAuctionCategorySearch && !auctionCategoryMatches(offerCategory(o), catCode) {
				continue
			}
			prev, exists := bestByTemplate[o.Template]
			if !exists {
				bestByTemplate[o.Template] = o
				order = append(order, o.Template)
			} else if o.UnitPrice < prev.UnitPrice {
				bestByTemplate[o.Template] = o
			}
		}
		summaryRows := make([]protocol.AuctionSummaryRow, 0, len(order))
		for _, tmpl := range order {
			o := bestByTemplate[tmpl]
			ts := uint32(nowSec)
			if o.CreatedAt > 0 {
				ts = uint32(o.CreatedAt)
			}
			summaryRows = append(summaryRows, offerToSummaryRow(o, ts))
			if len(summaryRows) >= 100 {
				break
			}
		}
		payload, perr := protocol.AuctionSummaryList(summaryRows)
		if perr != nil {
			return refused(perr)
		}
		return []outboundPacket{townAuctionAck(id, payload)}, "town_market_summary"

	case protocol.CmdAuctionBulkQuote:
		tmpl, _, _, wantCount, reqIDs, derr := protocol.DecodeAuctionBulkQuoteFull(body)
		if derr != nil {
			return bad()
		}
		offers, oerr := store.TownAuctionOffersAt(ctx, w.account, w.role.ID, false, map[uint32]bool{tmpl: true}, nowSec)
		if oerr != nil {
			return refused(oerr)
		}
		if len(reqIDs) > 0 {
			byID := make(map[uint64]storage.TownAuctionOffer, len(offers))
			for _, o := range offers {
				byID[o.ID] = o
			}
			var bought []protocol.AuctionBulkQuoteEntry
			var lastSaved storage.Character
			var lastErr error
			var acc uint32
			for i, oid := range reqIDs {
				o, ok := byID[oid]
				if !ok || !itemAllowed(o) {
					continue
				}
				take := o.Count
				if wantCount > 0 && acc+take > wantCount {
					take = wantCount - acc
				}
				if o.ItemKind == "equipment" {
					take = o.Count
				}
				if take == 0 {
					continue
				}
				total64 := uint64(take) * uint64(o.UnitPrice)
				if total64 == 0 || total64 > math.MaxInt32 {
					continue
				}
				act := storage.TownAuctionAction{
					Mode:        "buy",
					Key:         fmt.Sprintf("%x-q-%d", sha256.Sum256(raw), i),
					ID:          o.ID,
					Template:    o.Template,
					Count:       take,
					QuotedTotal: uint32(total64),
					Now:         nowSec,
					Rules:       rules,
				}
				saved, serr := store.ApplyTownAuction(ctx, w.account, w.role.ID, act, inv)
				if serr != nil {
					lastErr = serr
					if len(bought) == 0 {
						continue
					}
					break
				}
				lastSaved = saved
				bought = append(bought, protocol.AuctionBulkQuoteEntry{
					ID:        o.ID,
					UnitPrice: o.UnitPrice,
					Count:     take,
				})
				acc += take
				if wantCount > 0 && acc >= wantCount {
					break
				}
			}
			if len(bought) == 0 {
				if lastErr != nil {
					return refused(lastErr)
				}
				return refused(storage.ErrAuctionOffer)
			}
			return finish(lastSaved, protocol.AuctionBulkQuoteAck(tmpl, bought), "town_market_bulk_buy")
		}
		entries := make([]protocol.AuctionBulkQuoteEntry, 0, len(offers))
		var acc uint32
		for _, o := range offers {
			if !itemAllowed(o) {
				continue
			}
			take := o.Count
			if wantCount > 0 && acc+take > wantCount {
				take = wantCount - acc
			}
			entries = append(entries, protocol.AuctionBulkQuoteEntry{
				ID:        o.ID,
				UnitPrice: o.UnitPrice,
				Count:     take,
			})
			acc += take
			if (wantCount > 0 && acc >= wantCount) || len(entries) >= 30 {
				break
			}
		}
		return []outboundPacket{townAuctionAck(id, protocol.AuctionBulkQuoteAck(tmpl, entries))}, "town_market_bulk_quote"

	case protocol.CmdAuctionBulkBuy:
		ids, derr := protocol.DecodeAuctionBulkBuy(body)
		if derr != nil {
			return bad()
		}
		if len(ids) == 1 {
			if hist, found, herr := store.TownAuctionCharHistoryByID(ctx, w.account, w.role.ID, ids[0]); herr == nil && found {
				rows := [][3]uint32{{hist.TotalPrice, hist.Count, hist.UnitPrice}}
				return []outboundPacket{townAuctionAck(id, protocol.AuctionBulkBuyAck(hist.ID, 1, rows))}, "town_auction_history_detail"
			}
		}
		offers, oerr := store.TownAuctionOffersAt(ctx, w.account, w.role.ID, false, nil, nowSec)
		if oerr != nil {
			return refused(oerr)
		}
		byID := make(map[uint64]storage.TownAuctionOffer, len(offers))
		for _, o := range offers {
			byID[o.ID] = o
		}
		var rows [][3]uint32
		var firstID uint64
		var totalBought uint16
		var lastSaved storage.Character
		anyBought := false
		for i, oid := range ids {
			o, ok := byID[oid]
			if !ok || !itemAllowed(o) {
				continue
			}
			total64 := uint64(o.Count) * uint64(o.UnitPrice)
			if total64 == 0 || total64 > math.MaxInt32 {
				continue
			}
			total := uint32(total64)
			act := storage.TownAuctionAction{
				Mode:        "buy",
				Key:         fmt.Sprintf("%x-%d", sha256.Sum256(raw), i),
				ID:          o.ID,
				Template:    o.Template,
				Count:       o.Count,
				QuotedTotal: total,
				Now:         nowSec,
				Rules:       rules,
			}
			saved, serr := store.ApplyTownAuction(ctx, w.account, w.role.ID, act, inv)
			if serr != nil {
				if !anyBought {
					return refused(serr)
				}
				break
			}
			anyBought = true
			lastSaved = saved
			if firstID == 0 {
				firstID = o.ID
			}
			totalBought++
			rows = append(rows, [3]uint32{total, o.Count, o.UnitPrice})
		}
		if !anyBought {
			return townAuctionReject(id, townAuctionCode(storage.ErrAuctionOffer)), storage.ErrAuctionOffer.Error()
		}
		return finish(lastSaved, protocol.AuctionBulkBuyAck(firstID, totalBought, rows), "town_auction_bulk_buy")

	case protocol.CmdAuctionSearch, protocol.CmdAuctionCategoryBrowse, protocol.CmdAuctionSellerList:
		own := id == protocol.CmdAuctionSellerList
		ackID := id
		if id == protocol.CmdAuctionCategoryBrowse {
			ackID = protocol.CmdAuctionSearch
		}
		searchBad := func() ([]outboundPacket, string) {
			return townAuctionReject(ackID, protocol.AuctionBadRequest), "invalid_body"
		}
		searchRefused := func(err error) ([]outboundPacket, string) {
			return townAuctionReject(ackID, townAuctionCode(err)), err.Error()
		}
		var query protocol.AuctionSearchQuery
		var filter map[uint32]bool
		if own {
			if err := protocol.ValidateAuctionRequest(id, body); err != nil {
				return searchBad()
			}
		} else if id == protocol.CmdAuctionCategoryBrowse {
			var err error
			query, err = protocol.DecodeAuctionCategoryBrowse(body)
			if err != nil {
				return searchBad()
			}
			filter = nil
		} else {
			var err error
			query, err = protocol.DecodeAuctionSearchQuery(body)
			if err != nil {
				return searchBad()
			}
			if len(query.Templates) > 0 {
				filter = query.Templates
			} else if w.townAuctionAI != nil || (query.Category != 0 && query.Category != protocol.AuctionCategoryAll) {
				filter = nil
			} else {
				filter = query.Templates
			}
		}
		if !own && query.Page == 0 && w.townAuctionAI != nil {
			w.townAuctionAI.TriggerAsyncPulse(ctx, time.Unix(nowSec, 0), 5*time.Second)
		}
		eqCat := w.titleBookEquipmentCatalog()
		if eqCat == nil && w.loot != nil {
			eqCat = w.loot.Equipment
		}
		offerRarity := func(o storage.TownAuctionOffer) byte {
			if idx != nil {
				if m, ok := idx.Lookup(o.Template); ok {
					return m.Rarity
				}
			}
			return o.Rarity
		}
		offerMinLevel := func(o storage.TownAuctionOffer) uint16 {
			if o.MinLevel > 0 {
				return o.MinLevel
			}
			if idx != nil {
				if m, ok := idx.Lookup(o.Template); ok {
					return m.MinLevel
				}
			}
			return 0
		}
		offerRefine := func(o storage.TownAuctionOffer) byte {
			if o.ItemKind != "equipment" || len(o.Equipment) == 0 {
				return 0
			}
			var eq inventory.BagEquipment
			if err := json.Unmarshal(o.Equipment, &eq); err == nil {
				return eq.SeparateUpgrade
			}
			return 0
		}
		offerFame := func(o storage.TownAuctionOffer) uint32 {
			if o.ItemKind != "equipment" || eqCat == nil {
				return 0
			}
			return eqCat.EquipmentItemFame(auctionEquipmentRecord(o.Template, o.Durability, o.Upgrade, o.Equipment))
		}
		offers, err := store.TownAuctionOffersAt(ctx, w.account, w.role.ID, own, filter, nowSec)
		if err != nil {
			return searchRefused(err)
		}
		filtered := make([]storage.TownAuctionOffer, 0, len(offers))
		for _, o := range offers {
			if !itemAllowed(o) {
				continue
			}
			if !own {
				if !auctionCategoryMatches(offerCategory(o), query.Category) {
					continue
				}
				total64 := uint64(o.Count) * uint64(o.UnitPrice)
				if total64 == 0 || total64 > math.MaxInt32 {
					continue
				}
				if query.MinFame > 0 || (query.MaxFame > 0 && query.MaxFame < math.MaxInt32) {
					fame := offerFame(o)
					if query.MinFame > 0 && fame < query.MinFame {
						continue
					}
					if query.MaxFame > 0 && query.MaxFame < math.MaxInt32 && fame > query.MaxFame {
						continue
					}
				}
				if query.HasRarity && offerRarity(o) != query.Rarity {
					continue
				}
				if query.MinUpgrade > 0 && o.Upgrade < query.MinUpgrade {
					continue
				}
				if query.MaxUpgrade > 0 && query.MaxUpgrade < 31 && o.Upgrade > query.MaxUpgrade {
					continue
				}
				if query.MinRefine > 0 || (query.MaxRefine > 0 && query.MaxRefine < 8) {
					refine := offerRefine(o)
					if query.MinRefine > 0 && refine < query.MinRefine {
						continue
					}
					if query.MaxRefine > 0 && query.MaxRefine < 8 && refine > query.MaxRefine {
						continue
					}
				}
				if query.MinLevel > 0 || (query.MaxLevel > 0 && query.MaxLevel < 110) {
					minLv := offerMinLevel(o)
					if query.MinLevel > 0 && minLv < uint16(query.MinLevel) {
						continue
					}
					if query.MaxLevel > 0 && query.MaxLevel < 110 && minLv > uint16(query.MaxLevel) {
						continue
					}
				}
			}
			filtered = append(filtered, o)
		}
		if !own {
			switch {
			case query.ColumnSortDir[0] == 0 || query.ColumnSortDir[0] == 1:
				desc := query.ColumnSortDir[0] == 1
				sort.Slice(filtered, func(i, j int) bool {
					if filtered[i].Upgrade != filtered[j].Upgrade {
						if desc {
							return filtered[i].Upgrade > filtered[j].Upgrade
						}
						return filtered[i].Upgrade < filtered[j].Upgrade
					}
					return filtered[i].UnitPrice < filtered[j].UnitPrice
				})
			case query.ColumnSortDir[1] == 0 || query.ColumnSortDir[1] == 1:
				desc := query.ColumnSortDir[1] == 1
				sort.Slice(filtered, func(i, j int) bool {
					if filtered[i].Template != filtered[j].Template {
						if desc {
							return filtered[i].Template > filtered[j].Template
						}
						return filtered[i].Template < filtered[j].Template
					}
					return filtered[i].UnitPrice < filtered[j].UnitPrice
				})
			case query.ColumnSortDir[2] == 0 || query.ColumnSortDir[2] == 1:
				desc := query.ColumnSortDir[2] == 1
				sort.Slice(filtered, func(i, j int) bool {
					li, lj := offerMinLevel(filtered[i]), offerMinLevel(filtered[j])
					if li != lj {
						if desc {
							return li > lj
						}
						return li < lj
					}
					return filtered[i].UnitPrice < filtered[j].UnitPrice
				})
			case query.ColumnSortDir[3] == 0 || query.ColumnSortDir[3] == 1:
				desc := query.ColumnSortDir[3] == 1
				sort.Slice(filtered, func(i, j int) bool {
					if filtered[i].ExpiresAt != filtered[j].ExpiresAt {
						if desc {
							return filtered[i].ExpiresAt > filtered[j].ExpiresAt
						}
						return filtered[i].ExpiresAt < filtered[j].ExpiresAt
					}
					return filtered[i].UnitPrice < filtered[j].UnitPrice
				})
			case query.ColumnSortDir[4] == 0 || query.ColumnSortDir[4] == 1:
				desc := query.ColumnSortDir[4] == 1
				fameCache := make(map[uint64]uint32, len(filtered))
				for _, o := range filtered {
					fameCache[o.ID] = offerFame(o)
				}
				sort.Slice(filtered, func(i, j int) bool {
					fi, fj := fameCache[filtered[i].ID], fameCache[filtered[j].ID]
					if fi != fj {
						if desc {
							return fi > fj
						}
						return fi < fj
					}
					return filtered[i].UnitPrice < filtered[j].UnitPrice
				})
			case query.Sort == 1 || query.ColumnSortDir[5] == 1:
				sort.Slice(filtered, func(i, j int) bool {
					if filtered[i].UnitPrice != filtered[j].UnitPrice {
						return filtered[i].UnitPrice > filtered[j].UnitPrice
					}
					return filtered[i].ID < filtered[j].ID
				})
			case query.ColumnSortDir[5] == 0:
				sort.Slice(filtered, func(i, j int) bool {
					if filtered[i].UnitPrice != filtered[j].UnitPrice {
						return filtered[i].UnitPrice < filtered[j].UnitPrice
					}
					return filtered[i].ID < filtered[j].ID
				})
			}
		}
		totalCount := uint32(len(filtered))
		pageSlice := filtered
		const batchSize = 60
		if !own && (w.townAuctionAI != nil || len(filtered) > batchSize || query.Page > 0) {
			start := int(query.Page)
			if start >= len(filtered) {
				pageSlice = nil
			} else {
				end := start + batchSize
				if end > len(filtered) {
					end = len(filtered)
				}
				pageSlice = filtered[start:end]
			}
		}
		rows := make([]protocol.AuctionMaterialRow, 0, len(pageSlice))
		for _, o := range pageSlice {
			rows = append(rows, offerToMaterialRow(o, nowSec))
		}
		payload, err := protocol.AuctionPagedList(ackID, totalCount, rows)
		if err != nil {
			return searchRefused(err)
		}
		return []outboundPacket{townAuctionAck(ackID, payload)}, "town_market_list"

	case protocol.CmdAuctionHistoryList:
		if err := protocol.ValidateAuctionRequest(id, body); err != nil {
			return bad()
		}
		entries, err := store.TownAuctionCharHistory(ctx, w.account, w.role.ID)
		if err != nil {
			return refused(err)
		}
		histRows := make([]protocol.AuctionHistoryRow, 0, len(entries))
		for _, e := range entries {
			rec := protocol.AuctionStackableItem(e.Template, e.Count)
			if e.ItemKind == "equipment" {
				rec = inventory.AuctionEquipmentRow(auctionEquipmentRecord(e.Template, e.Durability, e.Upgrade, e.Equipment))
			}
			at := e.At
			if at <= 0 {
				at = nowSec
			}
			histRows = append(histRows, protocol.AuctionHistoryRow{
				ID:            e.ID,
				ServerID:      1,
				DateLabel:     time.Unix(at, 0).Format("2006-01-02"),
				TradeKind:     e.TradeKind,
				Price:         e.TotalPrice,
				Count:         e.Count,
				SubTradeCount: 1,
				UnitPrice:     e.UnitPrice,
				ItemRecord:    rec,
			})
		}
		payload, err := protocol.AuctionHistoryList(histRows)
		if err != nil {
			return refused(err)
		}
		return []outboundPacket{townAuctionAck(id, payload)}, "town_market_history"

	case protocol.CmdAuctionBookmarkAdd, protocol.CmdAuctionBookmarkDel:
		tmpl, err := protocol.DecodeAuctionBookmark(body)
		if err != nil {
			return bad()
		}
		if err := store.UpdateTownAuctionBookmark(ctx, w.account, w.role.ID, tmpl, id == protocol.CmdAuctionBookmarkAdd); err != nil {
			return refused(err)
		}
		return []outboundPacket{townAuctionAck(id, []byte{1})}, "town_market_bookmark"

	case protocol.CmdAuctionMailboxOpen:
		if len(body) != 0 {
			return bad()
		}
		deliveries, err := store.TownAuctionDeliveries(ctx, w.account, w.role.ID)
		if err != nil {
			return refused(err)
		}
		rows := make([]protocol.AuctionMailboxAttachment, len(deliveries))
		for i, d := range deliveries {
			att := protocol.AuctionMailboxAttachment{ID: d.ID, Template: d.Template, Count: d.Count, Gold: d.Gold}
			if d.ItemKind == "equipment" && d.Template != 0 {
				rec := inventory.EquipmentRow(auctionEquipmentRecord(d.Template, d.Durability, d.Upgrade, d.Equipment))
				att.Count = 1
				att.ItemRecord = &rec
			}
			rows[i] = att
		}
		payload, err := protocol.AuctionMailboxSnapshot(rows)
		if err != nil {
			return refused(err)
		}
		w.refreshKnownMailIDs(ctx, time.Unix(nowSec, 0))
		return []outboundPacket{
			{Name: "auction_mailbox", Kind: 0, ID: protocol.NotiAuctionMailbox, Payload: payload},
			townAuctionAck(id, []byte{1, 0, 0}),
		}, "town_auction_mailbox"

	case protocol.CmdMailboxReceive:
		ids, err := protocol.DecodeMailboxReceive(body)
		if err != nil {
			return bad()
		}
		saved, err := store.CollectTownAuctionDelivery(ctx, w.account, w.role.ID, ids, inv)
		if err != nil {
			return refused(err)
		}
		ack, err := protocol.MailboxReceiveCollected(ids)
		if err != nil {
			return refused(err)
		}
		w.refreshKnownMailIDs(ctx, time.Unix(nowSec, 0))
		return finish(saved, ack, "town_auction_delivery")

	case protocol.CmdAuctionMailboxCollect:
		ids, err := protocol.DecodeAuctionMailboxCollect(body)
		if err != nil {
			return bad()
		}
		saved, err := store.CollectTownAuctionDelivery(ctx, w.account, w.role.ID, ids, inv)
		if err != nil {
			return refused(err)
		}
		w.refreshKnownMailIDs(ctx, time.Unix(nowSec, 0))
		return finish(saved, protocol.AuctionMailboxCollected(ids), "town_auction_delivery")
	}

	if len(raw) == 0 {
		return bad()
	}
	a := storage.TownAuctionAction{
		Key:   fmt.Sprintf("%x", sha256.Sum256(raw)),
		Now:   nowSec,
		Rules: rules,
	}
	switch id {
	case protocol.CmdAuctionListItem:
		var x protocol.AuctionListingRequest
		var err error
		if w.townAuctionAI != nil || len(body) > 32 {
			x, err = protocol.DecodeAuctionListingLenient(body)
		} else {
			x, err = protocol.DecodeAuctionListing(body)
		}
		if err != nil {
			return bad()
		}
		a.Mode, a.Slot, a.Template, a.Count, a.UnitPrice, a.QuotedTotal = "list", x.Slot, x.Template, x.Count, x.UnitPrice, x.Total
		if kind, upg, dur, eqRaw, found := w.inspectPlayerBagItem(x.Slot, x.Template); found {
			a.ItemKind, a.Upgrade, a.Durability, a.Equipment = kind, upg, dur, eqRaw
		}
		if idx != nil {
			if m, found := idx.Lookup(x.Template); found {
				a.Category = m.Category
				a.Rarity = m.Rarity
				a.MinLevel = m.MinLevel
				if a.ItemKind == "" {
					a.ItemKind = m.ItemKind
				}
				if a.ItemKind == "equipment" && a.Durability == 0 {
					a.Durability = m.Durability
				}
			}
		}
		if a.Category == 0 && townAuctionMaterial(x.Template) {
			a.Category = 14000
		}
	case protocol.CmdAuctionCancel:
		if protocol.ValidateAuctionRequest(id, body) != nil {
			return bad()
		}
		a.Mode, a.ID = "cancel", binary.LittleEndian.Uint64(body)
	case protocol.CmdAuctionPurchase, protocol.CmdAuctionPurchaseQty:
		x, err := protocol.DecodeAuctionPurchase(id, body)
		if err != nil {
			return bad()
		}
		a.Mode, a.ID, a.Template, a.Count, a.QuotedTotal = "buy", x.ID, x.Template, x.Count, x.Total
	default:
		return bad()
	}
	saved, err := store.ApplyTownAuction(ctx, w.account, w.role.ID, a, inv)
	if err != nil {
		return refused(err)
	}
	return finish(saved, []byte{1}, "town_auction_"+a.Mode)
}
