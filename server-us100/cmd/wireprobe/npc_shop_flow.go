package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"
)

//go:embed npcshops_us100.json.gz
var npcShopsCatalogGZ []byte

const (
	npcShopLimitsTable   = "npc_shop_limits_v224"
	npcShopBuybackTable  = "npc_shop_buyback_v224"
	npcShopBuybackMaxLen = 12
)

type npcShopSellEntry struct {
	Price         uint32 `json:"p,omitempty"` // net [price] + [add price], clamped >= 0
	MaxDurability uint32 `json:"d,omitempty"` // [durability] for equipment (0 if none)
	Unsellable    bool   `json:"u,omitempty"` // blocked by US100 sell rules ([trade delete], [quest], avatar/title/creature)
}

type npcShopMaterialCost struct {
	ID    uint32 `json:"id"`
	Count uint32 `json:"c"`
}

type npcShopPurchaseLimit struct {
	Scope  string `json:"s"` // "account" or "character"
	Period string `json:"p"` // "accumulate", "weekly", "daily"
	Max    uint32 `json:"m"`
}

type npcShopItemEntry struct {
	Kind         string                `json:"k,omitempty"` // "s"=stackable, "e"=equipment
	StackType    string                `json:"t,omitempty"`
	StackLimit   uint32                `json:"sl,omitempty"`
	Gold         uint32                `json:"g,omitempty"`
	Materials    []npcShopMaterialCost `json:"mat,omitempty"`
	VarNeedCount uint32                `json:"vc,omitempty"`
	VarMaterials []npcShopMaterialCost `json:"vmat,omitempty"`
	Limit        *npcShopPurchaseLimit `json:"lim,omitempty"`
}

type npcShopEntry struct {
	NPC   uint32   `json:"npc"`
	Items []uint32 `json:"items"`
}

type npcShopCatalog struct {
	Source     string                      `json:"source"`
	Shops      map[uint32]npcShopEntry     `json:"shops"`
	Items      map[uint32]npcShopItemEntry `json:"items"`
	Sell       map[uint32]npcShopSellEntry `json:"sell,omitempty"`
	npcToShops map[uint32][]uint32
}

var (
	npcShopCatalogOnce sync.Once
	npcShopCatalogData *npcShopCatalog
)

func loadNPCShopCatalog() *npcShopCatalog {
	npcShopCatalogOnce.Do(func() {
		r, err := gzip.NewReader(bytes.NewReader(npcShopsCatalogGZ))
		if err != nil {
			panic(fmt.Errorf("open npcshops_us100.json.gz: %w", err))
		}
		defer r.Close()
		var cat npcShopCatalog
		if err := json.NewDecoder(r).Decode(&cat); err != nil {
			panic(fmt.Errorf("decode npcshops_us100.json.gz: %w", err))
		}
		cat.npcToShops = make(map[uint32][]uint32, len(cat.Shops))
		for sid, sh := range cat.Shops {
			if sh.NPC != 0 {
				cat.npcToShops[sh.NPC] = append(cat.npcToShops[sh.NPC], sid)
			}
		}
		for npc := range cat.npcToShops {
			sort.Slice(cat.npcToShops[npc], func(i, j int) bool {
				return cat.npcToShops[npc][i] < cat.npcToShops[npc][j]
			})
		}
		npcShopCatalogData = &cat
	})
	return npcShopCatalogData
}

func (c *npcShopCatalog) lookupItem(shopID, npcID, template uint32) (npcShopItemEntry, bool) {
	if c == nil || template == 0 {
		return npcShopItemEntry{}, false
	}
	inShop := func(sid uint32) bool {
		sh, ok := c.Shops[sid]
		if !ok {
			return false
		}
		for _, id := range sh.Items {
			if id == template {
				return true
			}
		}
		return false
	}
	foundInShop := false
	if shopID != 0 && inShop(shopID) {
		foundInShop = true
	}
	if !foundInShop && npcID != 0 {
		for _, sid := range c.npcToShops[npcID] {
			if inShop(sid) {
				foundInShop = true
				break
			}
		}
	}
	if !foundInShop {
		return npcShopItemEntry{}, false
	}
	it, ok := c.Items[template]
	return it, ok
}

type persistedNPCShopLimits struct {
	Accum  map[uint32]uint32            `json:"accum,omitempty"`
	Daily  map[string]map[uint32]uint32 `json:"daily,omitempty"`
	Weekly map[string]map[uint32]uint32 `json:"weekly,omitempty"`
}

func npcShopLimitKey(scope string, account, charID int64) string {
	if scope == "character" {
		return fmt.Sprintf("char:%d", charID)
	}
	return fmt.Sprintf("account:%d", account)
}

func (w *worldSession) loadNPCShopLimits(scope string) persistedNPCShopLimits {
	var st persistedNPCShopLimits
	if w == nil || w.characters == nil || w.characters.Store == nil {
		return st
	}
	_, _ = w.characters.Store.Database().Get(npcShopLimitsTable, npcShopLimitKey(scope, w.account, w.role.ID), &st)
	if st.Accum == nil {
		st.Accum = make(map[uint32]uint32)
	}
	if st.Daily == nil {
		st.Daily = make(map[string]map[uint32]uint32)
	}
	if st.Weekly == nil {
		st.Weekly = make(map[string]map[uint32]uint32)
	}
	return st
}

func (w *worldSession) saveNPCShopLimits(scope string, st persistedNPCShopLimits) error {
	if w == nil || w.characters == nil || w.characters.Store == nil {
		return nil
	}
	return w.characters.Store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put(npcShopLimitsTable, npcShopLimitKey(scope, w.account, w.role.ID), st)
	})
}

func (st *persistedNPCShopLimits) currentCount(template uint32, period, dayKey, weekKey string) uint32 {
	switch period {
	case "daily":
		if m := st.Daily[dayKey]; m != nil {
			return m[template]
		}
		return 0
	case "weekly":
		if m := st.Weekly[weekKey]; m != nil {
			return m[template]
		}
		return 0
	default:
		return st.Accum[template]
	}
}

func (st *persistedNPCShopLimits) addCount(template, delta uint32, period, dayKey, weekKey string) {
	switch period {
	case "daily":
		if st.Daily[dayKey] == nil {
			st.Daily[dayKey] = make(map[uint32]uint32)
		}
		st.Daily[dayKey][template] += delta
	case "weekly":
		if st.Weekly[weekKey] == nil {
			st.Weekly[weekKey] = make(map[uint32]uint32)
		}
		st.Weekly[weekKey][template] += delta
	default:
		st.Accum[template] += delta
	}
}

func (w *worldSession) buildNPCShopLimitsPayload(npcID uint32, now time.Time) []byte {
	cat := loadNPCShopCatalog()
	dayKey := w.activityDay(now)
	weekKey := w.eventPolicy().WeeklyCycleKey(now)
	charSt := w.loadNPCShopLimits("character")
	acctSt := w.loadNPCShopLimits("account")

	// Collect all limited items sold by this NPC (or all tracked limits if NPC has no catalog shops).
	itemSet := make(map[uint32]bool)
	for _, sid := range cat.npcToShops[npcID] {
		for _, id := range cat.Shops[sid].Items {
			itemSet[id] = true
		}
	}
	collect := func(src map[uint32]uint32) []protocol.NPCShopLimitCount {
		var out []protocol.NPCShopLimitCount
		for id, cnt := range src {
			if cnt == 0 {
				continue
			}
			if len(itemSet) > 0 && !itemSet[id] {
				continue
			}
			out = append(out, protocol.NPCShopLimitCount{Template: id, Count: cnt})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Template < out[j].Template })
		return out
	}
	mergePeriodic := func(st persistedNPCShopLimits) []protocol.NPCShopLimitCount {
		merged := make(map[uint32]uint32)
		for id, cnt := range st.Daily[dayKey] {
			if cnt > 0 {
				merged[id] = cnt
			}
		}
		for id, cnt := range st.Weekly[weekKey] {
			if cnt > 0 {
				merged[id] = cnt
			}
		}
		return collect(merged)
	}
	return protocol.NPCShopLimitsSuccess(
		collect(charSt.Accum),
		collect(acctSt.Accum),
		mergePeriodic(charSt),
		mergePeriodic(acctSt),
	)
}

func (w *worldSession) handleNPCShopLimits(plaintext []byte, now time.Time) ([]outboundPacket, uint32, error) {
	npcID, err := protocol.DecodeNPCShopLimitsRequest(plaintext)
	if err != nil {
		return nil, 0, err
	}
	if npcID == halloweenShopNPC {
		plan, err := w.queryHalloweenShop(now)
		return plan, npcID, err
	}
	if npcID >= 500000074 && npcID <= catalog.WisdomExchangeNPC {
		return w.queryWisdomShop(now, npcID), npcID, nil
	}
	return []outboundPacket{
		{Name: "npc_shop_limits_ack", Kind: 1, ID: protocol.CmdNPCShopLimits, Payload: w.buildNPCShopLimitsPayload(npcID, now)},
	}, npcID, nil
}

func countMaterialAvailable(bag inventory.Bag, acctMats, acctSpace2A map[uint32]uint32, template uint32) uint32 {
	total := uint64(countMaterialInBag(bag, template))
	if inventory.IsAccountCubeOrSoul(template) && acctMats != nil {
		total += uint64(acctMats[template])
	}
	if isAccountEventSpace2AItem(template) && bag.Space2A != nil {
		total += uint64(bag.Space2A[template])
	}
	if inventory.IsAradAdventureSpace2ATemplate(template) && acctSpace2A != nil {
		total += uint64(acctSpace2A[template])
	}
	if total > 0xffffffff {
		return 0xffffffff
	}
	return uint32(total)
}

func deductMaterialAvailable(
	bag inventory.Bag,
	acctMats map[uint32]uint32,
	matDeltas map[uint32]int64,
	touchedAcct map[uint16]uint32,
	acctSpace2A map[uint32]uint32,
	space2ADeltas map[uint32]int64,
	template, need uint32,
) (inventory.Bag, uint32, []uint16, bool) {
	have := countMaterialAvailable(bag, acctMats, acctSpace2A, template)
	if have < need {
		return bag, 0, nil, false
	}
	if need == 0 {
		return bag, have, nil, true
	}
	remNeed := need
	var acctRem uint32
	if inventory.IsAccountCubeOrSoul(template) && acctMats != nil {
		if acctHave := acctMats[template]; acctHave > 0 {
			take := remNeed
			if take > acctHave {
				take = acctHave
			}
			acctRem = acctHave - take
			acctMats[template] = acctRem
			matDeltas[template] -= int64(take)
			if slot, ok := inventory.AccountCubeSoulSlot(template); ok {
				touchedAcct[slot] = acctRem
			}
			remNeed -= take
		} else {
			acctRem = acctHave
		}
	}
	var space2ARem uint32
	if isAccountEventSpace2AItem(template) && bag.Space2A != nil {
		if s2aHave := bag.Space2A[template]; s2aHave > 0 && remNeed > 0 {
			take := remNeed
			if take > s2aHave {
				take = s2aHave
			}
			nextMap := make(map[uint32]uint32, len(bag.Space2A))
			for k, v := range bag.Space2A {
				if v > 0 {
					nextMap[k] = v
				}
			}
			space2ARem = s2aHave - take
			if space2ARem == 0 {
				delete(nextMap, template)
			} else {
				nextMap[template] = space2ARem
			}
			bag.Space2A = nextMap
			remNeed -= take
		} else {
			space2ARem = s2aHave
		}
	}
	var acctSpace2ARem uint32
	if inventory.IsAradAdventureSpace2ATemplate(template) && acctSpace2A != nil {
		if s2aAcctHave := acctSpace2A[template]; s2aAcctHave > 0 && remNeed > 0 {
			take := remNeed
			if take > s2aAcctHave {
				take = s2aAcctHave
			}
			acctSpace2ARem = s2aAcctHave - take
			acctSpace2A[template] = acctSpace2ARem
			if space2ADeltas != nil {
				space2ADeltas[template] -= int64(take)
			}
			remNeed -= take
		} else {
			acctSpace2ARem = s2aAcctHave
		}
	}
	var bagRem uint32
	var emptied []uint16
	var ok bool
	bag, bagRem, emptied, ok = deductMaterialFromBag(bag, template, remNeed)
	if !ok {
		return bag, 0, nil, false
	}
	totalRem := uint64(acctRem) + uint64(space2ARem) + uint64(acctSpace2ARem) + uint64(bagRem)
	if totalRem > 0xffffffff {
		totalRem = 0xffffffff
	}
	return bag, uint32(totalRem), emptied, true
}

func mergeAccountSlotSyncRows(rows [][protocol.CurrentItemRecordSize]byte, touchedAcct map[uint16]uint32) [][protocol.CurrentItemRecordSize]byte {
	if len(touchedAcct) == 0 {
		return rows
	}
	out := make([][protocol.CurrentItemRecordSize]byte, 0, len(rows)+len(touchedAcct))
	for _, r := range rows {
		slot := binary.LittleEndian.Uint16(r[0:2])
		if _, overridden := touchedAcct[slot]; !overridden {
			out = append(out, r)
		}
	}
	for slot, amt := range touchedAcct {
		tpl, ok := inventory.AccountCubeSoulTemplate(slot)
		if !ok {
			continue
		}
		if amt > 0 {
			out = append(out, protocol.OrdinaryItem(slot, tpl, amt))
		} else {
			out = append(out, protocol.EmptySlotItem(slot))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return binary.LittleEndian.Uint16(out[i][0:2]) < binary.LittleEndian.Uint16(out[j][0:2])
	})
	return out
}

func countMaterialInBag(bag inventory.Bag, template uint32) uint32 {
	var total uint64
	for _, it := range bag.Items {
		if it.Template == template {
			total += uint64(it.Amount)
		}
	}
	if total > 0xffffffff {
		return 0xffffffff
	}
	return uint32(total)
}

func deductMaterialFromBag(bag inventory.Bag, template, need uint32) (inventory.Bag, uint32, []uint16, bool) {
	if need == 0 {
		return bag, countMaterialInBag(bag, template), nil, true
	}
	if countMaterialInBag(bag, template) < need {
		return bag, 0, nil, false
	}
	next := make([]inventory.BagItem, 0, len(bag.Items))
	var emptied []uint16
	remNeed := need
	var remaining uint32
	for _, it := range bag.Items {
		if it.Template == template && remNeed > 0 {
			if it.Amount <= remNeed {
				remNeed -= it.Amount
				emptied = append(emptied, it.Slot)
				continue
			}
			it.Amount -= remNeed
			remNeed = 0
		}
		if it.Template == template {
			remaining += it.Amount
		}
		next = append(next, it)
	}
	bag.Items = next
	return bag, remaining, emptied, true
}

func shopCatalogLootEntry(base catalog.LootCatalog, rules inventory.BagRules, id uint32, entry npcShopItemEntry, qty uint32) catalog.LootItem {
	resolveType := func(t string) string {
		if inventory.IsEmblemTemplate(id) {
			return inventory.EmblemBagCategory
		}
		if t != "" {
			if _, ok := rules.Slots[t]; ok {
				return t
			}
			if _, ok := rules.SlotAliases[t]; ok {
				return t
			}
		}
		return "[throw]"
	}
	meta, hasMeta := inventory.LookupStackableMeta(id)
	if it, ok := base.Items[id]; ok {
		if it.StackLimit == 0 && entry.StackLimit > 0 {
			it.StackLimit = entry.StackLimit
		} else if it.StackLimit == 0 && hasMeta && meta.StackLimit > 0 {
			it.StackLimit = meta.StackLimit
		}
		if it.StackableType == "" {
			if hasMeta && meta.Type != "" {
				it.StackableType = meta.Type
			} else {
				it.StackableType = entry.StackType
			}
		}
		it.StackableType = resolveType(it.StackableType)
		return it
	}
	rawType := entry.StackType
	if rawType == "" && hasMeta {
		rawType = meta.Type
	}
	st := resolveType(rawType)
	sl := entry.StackLimit
	if sl == 0 && hasMeta && meta.StackLimit > 0 {
		sl = meta.StackLimit
	}
	if sl == 0 {
		if inventory.IsMaterialCategory(st) {
			sl = inventory.DefaultMaterialStackLimit
		} else {
			sl = 1000
		}
		if rawType == "[booster]" || rawType == "[booster selection]" {
			sl = 100
		}
	}
	if sl < qty {
		sl = qty
	}
	return catalog.LootItem{
		ID:            id,
		Kind:          "stackable",
		StackableType: st,
		StackLimit:    sl,
	}
}

func findRowBySlot(rows [][protocol.CurrentItemRecordSize]byte, slot uint16) ([protocol.CurrentItemRecordSize]byte, bool) {
	for _, r := range rows {
		if binary.LittleEndian.Uint16(r[0:2]) == slot {
			return r, true
		}
	}
	return [protocol.CurrentItemRecordSize]byte{}, false
}

func (w *worldSession) handleNPCShopBuy(ctx context.Context, wear *inventory.WearService, rawFrame, plaintext []byte, now time.Time) ([]outboundPacket, uint16, error) {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil, 9, fmt.Errorf("world session not ready for npc shop buy")
	}
	req, err := protocol.DecodeNPCShopBuyRequest(plaintext)
	if err != nil {
		return nil, 9, err
	}
	if req.ItemTemplate == 0 || req.Quantity == 0 || req.Quantity > 1000 {
		return nil, 9, fmt.Errorf("invalid npc shop buy request template=%d qty=%d", req.ItemTemplate, req.Quantity)
	}
	// Source shop 100000710 exists in the general client catalog, but its
	// currency, visibility and limits belong to the seasonal account ledger.
	if req.ShopID == halloweenShopID || req.NPCID == halloweenShopNPC || halloweenShopItem(req.ItemTemplate) {
		return w.exchangeHalloweenCoin(ctx, rawFrame, req, now)
	}
	if wisdomExchangeIdentity(req) {
		return w.exchangeWisdom(ctx, rawFrame, req, now)
	}

	cat := loadNPCShopCatalog()
	entry, ok := cat.lookupItem(req.ShopID, req.NPCID, req.ItemTemplate)
	if !ok {
		return nil, 9, fmt.Errorf("item %d not found in shop %d (npc %d)", req.ItemTemplate, req.ShopID, req.NPCID)
	}
	// Arena shops 73 (Chobung) and 103 (Haru) contain 29 PvP booster boxes whose
	// Victory Point prices were not extracted from PVF (0 gold, empty materials).
	// Enforce a safe Colosseum Stamp (10092947) cost instead of allowing 0-cost buys.
	if (req.ShopID == 73 || req.ShopID == 103) && entry.Gold == 0 && len(entry.Materials) == 0 && len(entry.VarMaterials) == 0 {
		entry.Materials = []npcShopMaterialCost{{ID: arenaColosseumStampTemplate, Count: 5}}
	}

	dayKey := w.activityDay(now)
	weekKey := w.eventPolicy().WeeklyCycleKey(now)
	if entry.Limit != nil && entry.Limit.Max > 0 {
		st := w.loadNPCShopLimits(entry.Limit.Scope)
		bought := st.currentCount(req.ItemTemplate, entry.Limit.Period, dayKey, weekKey)
		if uint64(bought)+uint64(req.Quantity) > uint64(entry.Limit.Max) {
			return nil, 14, fmt.Errorf("purchase limit reached for %d (%d+%d > %d)", req.ItemTemplate, bought, req.Quantity, entry.Limit.Max)
		}
	}

	totalGold64 := uint64(entry.Gold) * uint64(req.Quantity)
	if totalGold64 > 0xffffffff {
		return nil, 4, fmt.Errorf("gold cost overflow")
	}
	totalGold := uint32(totalGold64)

	eventKey := fmt.Sprintf("npc_buy/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
	dnlCat := w.dnlCatalog()
	baseDNL := w.loadDNLState()
	baseAcctSpace2A := w.accountSpace2A()
	var (
		refuseCode      uint16
		boughtSpace     byte
		boughtSlot      uint16
		matUpdates      []protocol.NPCShopMaterialUpdate
		emptiedMatSlots []uint16
		afterGold       uint32
		afterRows       [][protocol.CurrentItemRecordSize]byte
		boughtRow       [protocol.CurrentItemRecordSize]byte
		spaceRows       [][protocol.CurrentItemRecordSize]byte
		touchedAcct     map[uint16]uint32
		space2ADeltas   map[uint32]int64
		nextDNL         persistedDNLState
		dnlSealChanged  bool
		dnlBagTouched   map[uint32]bool
	)

	saved, _, applied, err := w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-npc-shop-buy-v1", func(current storage.Character, acctMats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		matDeltas := map[uint32]int64{}
		touchedAcct = map[uint16]uint32{}
		space2ADeltas = map[uint32]int64{}
		var workAcctSpace2A map[uint32]uint32
		if len(baseAcctSpace2A) > 0 {
			workAcctSpace2A = make(map[uint32]uint32, len(baseAcctSpace2A))
			for k, v := range baseAcctSpace2A {
				if k != 0 && v > 0 {
					workAcctSpace2A[k] = v
				}
			}
		}
		boughtRow = [protocol.CurrentItemRecordSize]byte{}
		nextDNL = baseDNL
		if len(baseDNL.BagItems) > 0 {
			nextDNL.BagItems = make(map[uint32]uint32, len(baseDNL.BagItems))
			for k, v := range baseDNL.BagItems {
				nextDNL.BagItems[k] = v
			}
		} else {
			nextDNL.BagItems = map[uint32]uint32{}
		}
		dnlSealChanged = false
		dnlBagTouched = map[uint32]bool{}

		run := func() (json.RawMessage, json.RawMessage, error) {
			bag, err := inventory.ReadBag(current.State)
			if err != nil {
				refuseCode = 9
				return nil, nil, err
			}
			if bag.Gold < totalGold {
				refuseCode = 4
				return nil, nil, fmt.Errorf("insufficient gold: have %d need %d", bag.Gold, totalGold)
			}
			bag.Gold -= totalGold

			deductShopMat := func(matID, need uint32) bool {
				if matID == protocol.DNLSealTemplate || (dnlCat != nil && dnlCat.IsSeal(matID)) {
					if nextDNL.SealPoints >= need {
						nextDNL.SealPoints -= need
						dnlSealChanged = true
						matUpdates = append(matUpdates, protocol.NPCShopMaterialUpdate{Template: matID, Remaining: nextDNL.SealPoints})
						return true
					}
				} else if dnlCat != nil && dnlCat.IsDNLBagItem(matID) {
					if nextDNL.takeBagItem(matID, need) {
						dnlBagTouched[matID] = true
						matUpdates = append(matUpdates, protocol.NPCShopMaterialUpdate{Template: matID, Remaining: nextDNL.BagItems[matID]})
						return true
					}
				}
				var rem uint32
				var emp []uint16
				var ok bool
				bag, rem, emp, ok = deductMaterialAvailable(bag, acctMats, matDeltas, touchedAcct, workAcctSpace2A, space2ADeltas, matID, need)
				if !ok {
					return false
				}
				emptiedMatSlots = append(emptiedMatSlots, emp...)
				matUpdates = append(matUpdates, protocol.NPCShopMaterialUpdate{Template: matID, Remaining: rem})
				return true
			}

			matUpdates = matUpdates[:0]
			emptiedMatSlots = emptiedMatSlots[:0]
			// 1. Deduct fixed [need material] requirements.
			for _, m := range entry.Materials {
				need64 := uint64(m.Count) * uint64(req.Quantity)
				if need64 > 0xffffffff {
					refuseCode = 4
					return nil, nil, fmt.Errorf("material cost overflow")
				}
				if !deductShopMat(m.ID, uint32(need64)) {
					refuseCode = 4
					return nil, nil, fmt.Errorf("insufficient material %d: need %d", m.ID, need64)
				}
			}

			// 2. Deduct [variable need material] (any listed alternative currency with enough balance).
			if len(entry.VarMaterials) > 0 {
				satisfied := false
				for _, vm := range entry.VarMaterials {
					unit := vm.Count
					if unit == 0 {
						unit = entry.VarNeedCount
					}
					if unit == 0 {
						unit = 1
					}
					need64 := uint64(unit) * uint64(req.Quantity)
					if need64 > 0xffffffff {
						continue
					}
					avail := countMaterialAvailable(bag, acctMats, workAcctSpace2A, vm.ID)
					if vm.ID == protocol.DNLSealTemplate || (dnlCat != nil && dnlCat.IsSeal(vm.ID)) {
						if nextDNL.SealPoints > avail {
							avail = nextDNL.SealPoints
						}
					} else if dnlCat != nil && dnlCat.IsDNLBagItem(vm.ID) {
						if nextDNL.BagItems[vm.ID] > avail {
							avail = nextDNL.BagItems[vm.ID]
						}
					}
					if avail >= uint32(need64) && deductShopMat(vm.ID, uint32(need64)) {
						satisfied = true
						break
					}
				}
				if !satisfied {
					refuseCode = 4
					return nil, nil, fmt.Errorf("insufficient variable material for item %d", req.ItemTemplate)
				}
			}

			// 3. Deliver purchased item(s) to their authentic inventory space & tab.
			repeatIDs := func(id, qty uint32) []uint32 {
				ids := make([]uint32, qty)
				for i := range ids {
					ids[i] = id
				}
				return ids
			}
			switch {
			case req.ItemTemplate == protocol.DNLSealTemplate || (dnlCat != nil && dnlCat.IsSeal(req.ItemTemplate)):
				next := uint64(nextDNL.SealPoints) + uint64(req.Quantity)
				if next > 0xffffffff {
					refuseCode = 10
					return nil, nil, fmt.Errorf("seal count overflow")
				}
				nextDNL.SealPoints = uint32(next)
				dnlSealChanged = true
				boughtSpace, boughtSlot = 0, 0
				boughtRow = protocol.OrdinaryItem(0, req.ItemTemplate, req.Quantity)
			case dnlCat != nil && dnlCat.IsDNLBagItem(req.ItemTemplate):
				nextDNL.addBagItem(req.ItemTemplate, req.Quantity)
				dnlBagTouched[req.ItemTemplate] = true
				boughtSpace, boughtSlot = 0, 0
				boughtRow = protocol.OrdinaryItem(0, req.ItemTemplate, req.Quantity)
			case inventory.IsAvatarTemplate(req.ItemTemplate):
				var added []uint16
				bag, added, err = bag.AddAvatars(repeatIDs(req.ItemTemplate, req.Quantity))
				if err != nil || len(added) == 0 {
					refuseCode = 10
					return nil, nil, fmt.Errorf("add bought avatar %d: %v", req.ItemTemplate, err)
				}
				boughtSpace, boughtSlot = 1, added[len(added)-1]
				spaceRows = bag.AvatarRows()
			case inventory.IsCreatureTemplate(req.ItemTemplate):
				var added []uint16
				bag, added, err = bag.AddCreatures(repeatIDs(req.ItemTemplate, req.Quantity))
				if err != nil || len(added) == 0 {
					refuseCode = 10
					return nil, nil, fmt.Errorf("add bought creature %d: %v", req.ItemTemplate, err)
				}
				boughtSpace, boughtSlot = protocol.CreatureSpace, added[len(added)-1]
				spaceRows = bag.CreatureRows()
			case inventory.IsCreatureArtifactTemplate(req.ItemTemplate):
				var added []uint16
				bag, added, err = bag.AddCreatureArtifacts(repeatIDs(req.ItemTemplate, req.Quantity))
				if err != nil || len(added) == 0 {
					refuseCode = 10
					return nil, nil, fmt.Errorf("add bought creature artifact %d: %v", req.ItemTemplate, err)
				}
				boughtSpace, boughtSlot = protocol.CreatureSpace, added[len(added)-1]
				spaceRows = bag.CreatureRows()
			case inventory.IsCreatureStackableTemplate(req.ItemTemplate):
				var slot uint16
				bag, slot, err = bag.AddCreatureItems(req.ItemTemplate, req.Quantity)
				if err != nil {
					refuseCode = 10
					return nil, nil, fmt.Errorf("add bought creature item %d: %v", req.ItemTemplate, err)
				}
				boughtSpace, boughtSlot = protocol.CreatureSpace, slot
				spaceRows = bag.CreatureRows()
			case inventory.IsInsigniaTemplate(req.ItemTemplate):
				var added []uint16
				bag, added, err = bag.AddInsignias(repeatIDs(req.ItemTemplate, req.Quantity))
				if err != nil || len(added) == 0 {
					refuseCode = 10
					return nil, nil, fmt.Errorf("add bought insignia %d: %v", req.ItemTemplate, err)
				}
				boughtSpace, boughtSlot = protocol.InsigniaSpace, added[len(added)-1]
				spaceRows = bag.InsigniaRows()
			case inventory.IsFlagGemTemplate(req.ItemTemplate):
				var slot uint16
				bag, slot, err = bag.AddGems(req.ItemTemplate, req.Quantity)
				if err != nil {
					refuseCode = 10
					return nil, nil, fmt.Errorf("add bought flag gem %d: %v", req.ItemTemplate, err)
				}
				boughtSpace, boughtSlot = protocol.InsigniaSpace, slot
				spaceRows = bag.InsigniaRows()
			case inventory.IsTalismanTemplate(req.ItemTemplate):
				var added []uint16
				bag, added, err = bag.AddTalismans(repeatIDs(req.ItemTemplate, req.Quantity))
				if err != nil || len(added) == 0 {
					refuseCode = 10
					return nil, nil, fmt.Errorf("add bought talisman %d: %v", req.ItemTemplate, err)
				}
				boughtSpace, boughtSlot = protocol.TalismanSpace, added[len(added)-1]
				spaceRows = bag.TalismanRows()
			case inventory.IsRuneTemplate(req.ItemTemplate):
				var added []uint16
				bag, added, err = bag.AddRunes(req.ItemTemplate, req.Quantity)
				if err != nil || len(added) == 0 {
					refuseCode = 10
					return nil, nil, fmt.Errorf("add bought rune %d: %v", req.ItemTemplate, err)
				}
				boughtSpace, boughtSlot = protocol.TalismanSpace, added[len(added)-1]
				spaceRows = bag.TalismanRows()
			case isAccountEventSpace2AItem(req.ItemTemplate):
				if uint64(bag.Space2A[req.ItemTemplate])+uint64(req.Quantity) > 0xffffffff {
					refuseCode = 10
					return nil, nil, fmt.Errorf("space2a item %d overflow", req.ItemTemplate)
				}
				nextMap := make(map[uint32]uint32, len(bag.Space2A)+1)
				for k, v := range bag.Space2A {
					if v > 0 {
						nextMap[k] = v
					}
				}
				nextMap[req.ItemTemplate] += req.Quantity
				bag.Space2A = nextMap
				boughtSpace, boughtSlot = 0, 0
				boughtRow = protocol.OrdinaryItem(0, req.ItemTemplate, nextMap[req.ItemTemplate])
			case inventory.IsAccountCubeOrSoul(req.ItemTemplate):
				if uint64(acctMats[req.ItemTemplate])+uint64(req.Quantity) > 0xffffffff {
					refuseCode = 10
					return nil, nil, fmt.Errorf("account material %d overflow", req.ItemTemplate)
				}
				acctMats[req.ItemTemplate] += req.Quantity
				matDeltas[req.ItemTemplate] += int64(req.Quantity)
				fixedSlot, _ := inventory.AccountCubeSoulSlot(req.ItemTemplate)
				touchedAcct[fixedSlot] = acctMats[req.ItemTemplate]
				boughtSpace, boughtSlot = 0, fixedSlot
				boughtRow = protocol.OrdinaryItem(fixedSlot, req.ItemTemplate, acctMats[req.ItemTemplate])
			case entry.Kind == "e":
				equipSlots := w.loot.BagRules.EquipmentSlots
				if equipSlots[0] == 0 {
					equipSlots = [2]uint16{9, 64}
				}
				var added []uint16
				if wear != nil && wear.Catalog != nil {
					bag, added, err = bag.AddEquipment(wear.Catalog, equipSlots, req.ItemTemplate, req.Quantity)
				} else {
					bag, added, err = bag.AddRawEquipment(equipSlots, req.ItemTemplate, 35, req.Quantity)
				}
				if err != nil || len(added) == 0 {
					refuseCode = 10
					return nil, nil, fmt.Errorf("add bought equipment %d: %v", req.ItemTemplate, err)
				}
				boughtSpace, boughtSlot = 0, added[len(added)-1]
			default:
				local := catalog.LootCatalog{
					Source: w.loot.Catalog.Source,
					Items: map[uint32]catalog.LootItem{
						req.ItemTemplate: shopCatalogLootEntry(w.loot.Catalog, w.loot.BagRules, req.ItemTemplate, entry, req.Quantity),
					},
				}
				var slot uint16
				bag, slot, err = bag.Add(local, w.loot.BagRules, req.ItemTemplate, req.Quantity)
				if err != nil {
					refuseCode = 10
					return nil, nil, fmt.Errorf("add bought stackable %d: %v", req.ItemTemplate, err)
				}
				boughtSpace, boughtSlot = 0, slot
			}

			afterGold = bag.Gold
			afterRows = bag.Rows()
			if boughtSpace == 0 {
				if binary.LittleEndian.Uint32(boughtRow[2:6]) == 0 {
					boughtRow, _ = findRowBySlot(afterRows, boughtSlot)
				}
			} else {
				boughtRow, _ = findRowBySlot(spaceRows, boughtSlot)
			}
			nextState, err := inventory.SaveBag(current.State, bag)
			if err != nil {
				refuseCode = 9
				return nil, nil, err
			}
			receipt, err := json.Marshal(map[string]any{
				"shop_id": req.ShopID,
				"npc_id":  req.NPCID,
				"item":    req.ItemTemplate,
				"qty":     req.Quantity,
				"gold":    totalGold,
				"slot":    boughtSlot,
			})
			return nextState, receipt, err
		}
		st, rec, rerr := run()
		if rerr != nil {
			return nil, nil, nil, rerr
		}
		return st, rec, matDeltas, nil
	})
	if err != nil {
		if refuseCode == 0 {
			refuseCode = 9
		}
		return nil, refuseCode, err
	}
	if !applied {
		return nil, 9, fmt.Errorf("duplicate npc shop buy event")
	}
	if len(space2ADeltas) > 0 {
		if _, uerr := w.characters.Store.UpdateAccountSpace2A(w.account, space2ADeltas); uerr != nil {
			return nil, 9, uerr
		}
	}

	saved.WireID = w.role.WireID
	w.role = saved

	if dnlSealChanged || len(dnlBagTouched) > 0 {
		mu := dnlAccountLock(w.account)
		mu.Lock()
		freshDNL := w.loadDNLState()
		sealDelta := int64(nextDNL.SealPoints) - int64(baseDNL.SealPoints)
		if sealDelta >= 0 {
			freshDNL.addSealPoints(uint32(sealDelta))
		} else {
			sub := uint32(-sealDelta)
			if freshDNL.SealPoints >= sub {
				freshDNL.SealPoints -= sub
			} else {
				freshDNL.SealPoints = 0
			}
		}
		for id := range dnlBagTouched {
			delta := int64(nextDNL.BagItems[id]) - int64(baseDNL.BagItems[id])
			if delta > 0 {
				freshDNL.addBagItem(id, uint32(delta))
			} else if delta < 0 {
				sub := uint32(-delta)
				if freshDNL.BagItems[id] > sub {
					freshDNL.BagItems[id] -= sub
				} else {
					delete(freshDNL.BagItems, id)
				}
			}
		}
		serr := w.saveDNLState(freshDNL)
		nextDNL = freshDNL
		mu.Unlock()
		if serr != nil {
			return nil, 9, serr
		}
	}

	if entry.Limit != nil && entry.Limit.Max > 0 {
		st := w.loadNPCShopLimits(entry.Limit.Scope)
		st.addCount(req.ItemTemplate, req.Quantity, entry.Limit.Period, dayKey, weekKey)
		_ = w.saveNPCShopLimits(entry.Limit.Scope, st)
	}

	if binary.LittleEndian.Uint32(boughtRow[2:6]) == 0 {
		return nil, 9, fmt.Errorf("bought item slot %d missing from updated bag", boughtSlot)
	}
	ackPayload, err := protocol.NPCShopBuySuccess(afterGold, 0, 0, 0, boughtRow, matUpdates)
	if err != nil {
		return nil, 9, err
	}
	out := []outboundPacket{
		{Name: "npc_shop_buy_ack", Kind: 1, ID: protocol.CmdNPCShopBuy, Payload: ackPayload},
	}
	syncRows := append([][protocol.CurrentItemRecordSize]byte(nil), afterRows...)
	if len(emptiedMatSlots) > 0 {
		occupied := make(map[uint16]bool, len(syncRows))
		for _, r := range syncRows {
			occupied[binary.LittleEndian.Uint16(r[0:2])] = true
		}
		for _, s := range emptiedMatSlots {
			if !occupied[s] {
				syncRows = append(syncRows, protocol.EmptySlotItem(s))
				occupied[s] = true
			}
		}
		sort.Slice(syncRows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(syncRows[i][0:2]) < binary.LittleEndian.Uint16(syncRows[j][0:2])
		})
	}
	syncRows = mergeAccountSlotSyncRows(syncRows, touchedAcct)
	if upd, err := protocol.US224InventoryUpdate(syncRows); err == nil {
		out = append(out, outboundPacket{Name: "npc_shop_inventory_sync", Kind: 0, ID: 14, Payload: upd})
	}
	var touched2A []uint32
	if isAccountEventSpace2AItem(req.ItemTemplate) {
		touched2A = append(touched2A, req.ItemTemplate)
	}
	for _, mu := range matUpdates {
		if isAccountEventSpace2AItem(mu.Template) {
			touched2A = append(touched2A, mu.Template)
		}
	}
	if len(touched2A) > 0 {
		if afterBag, berr := inventory.ReadBag(saved.State); berr == nil {
			if djUpd, djErr := w.space2AUpdatePayload(afterBag, touched2A...); djErr == nil {
				out = append(out, outboundPacket{Name: "npc_shop_space2a_sync", Kind: 0, ID: 14, Payload: djUpd})
			}
		}
	}
	if boughtSpace != 0 && len(spaceRows) > 0 {
		if boughtSpace == protocol.CreatureSpace {
			if ciPayload, cerr := inventory.CreatureInfoPayload(saved.State); cerr == nil && len(ciPayload) > 0 {
				out = append(out, outboundPacket{Name: "npc_shop_creature_info_sync", Kind: 0, ID: protocol.NotiCreatureInfo, Payload: ciPayload})
			}
		}
		var emblems map[uint16]protocol.AvatarEmblemSockets
		if boughtSpace == 1 || boughtSpace == 3 {
			if afterBag, berr := inventory.ReadBag(saved.State); berr == nil {
				if boughtSpace == 1 {
					emblems = afterBag.AvatarEmblemMap()
				} else {
					emblems = afterBag.WornAvatarEmblemMap()
				}
			}
		}
		if upd, err := protocol.US224InventorySpaceUpdateWithEmblems(boughtSpace, spaceRows, emblems); err == nil {
			out = append(out, outboundPacket{Name: "npc_shop_space_sync", Kind: 0, ID: 14, Payload: upd})
		}
	}
	if entry.Limit != nil && entry.Limit.Max > 0 {
		out = append(out, outboundPacket{
			Name:    "npc_shop_limits_sync",
			Kind:    1,
			ID:      protocol.CmdNPCShopLimits,
			Payload: w.buildNPCShopLimitsPayload(req.NPCID, now),
		})
	}
	if dnlSealChanged {
		out = append(out, nextDNL.sealNoti())
	}
	if len(dnlBagTouched) > 0 {
		touchedIDs := make([]uint32, 0, len(dnlBagTouched))
		for id := range dnlBagTouched {
			touchedIDs = append(touchedIDs, id)
		}
		sort.Slice(touchedIDs, func(i, j int) bool { return touchedIDs[i] < touchedIDs[j] })
		out = append(out, nextDNL.space0SyncNoti(touchedIDs...))
	}
	return out, 0, nil
}

// maxBagGoldForLevel returns the US100 maximum carried inventory gold for a
// character level from PVF etc/goldlimitbylevel.etc (highest security tier col 2,
// matching DFO_unpacked.exe 0x143f05620).
func maxBagGoldForLevel(level byte) uint32 {
	lowLevels := [...]uint32{
		100_000,   // Lv 1
		200_000,   // Lv 2
		300_000,   // Lv 3
		500_000,   // Lv 4
		700_000,   // Lv 5
		1_000_000, // Lv 6
		1_200_000, // Lv 7
		1_500_000, // Lv 8
		1_800_000, // Lv 9
		2_200_000, // Lv 10
		2_700_000, // Lv 11
		3_100_000, // Lv 12
		3_800_000, // Lv 13
		4_400_000, // Lv 14
		5_100_000, // Lv 15
		6_000_000, // Lv 16
		6_900_000, // Lv 17
		7_800_000, // Lv 18
		8_900_000, // Lv 19
	}
	switch {
	case level == 0:
		return 400_000_000
	case level <= 19:
		return lowLevels[level-1]
	case level <= 24:
		return 30_000_000
	case level <= 29:
		return 60_000_000
	case level <= 34:
		return 100_000_000
	case level <= 39:
		return 150_000_000
	case level <= 44:
		return 200_000_000
	case level <= 46:
		return 250_000_000
	case level <= 54:
		return 300_000_000
	case level <= 59:
		return 350_000_000
	case level <= 89:
		return 400_000_000
	case level <= 99:
		return 600_000_000
	default:
		return 800_000_000
	}
}

func fallbackEquipBasePrice(repairPrice uint32, minLevel, rarity int32) uint32 {
	if repairPrice > 0 {
		p := (uint64(repairPrice) * 5) / 4
		if p > 0xffffffff {
			return 0xffffffff
		}
		return uint32(p)
	}
	rarityMult := [8]uint32{400, 600, 800, 1200, 1500, 900, 1300, 2000}
	lv := minLevel
	if lv <= 0 {
		lv = 1
	}
	if lv > 200 {
		lv = 200
	}
	r := rarity
	if r < 0 || r >= int32(len(rarityMult)) {
		r = 0
	}
	return uint32(lv) * rarityMult[r]
}

// calcUS100SellPrice reproduces DFO_unpacked.exe 0x1451d89b0 using the live
// US100 sell rate table (0x14ab85850 slot 0 = 200) and float scale (0x1464bfc24 = 0.001f):
//   - Stackables & zero-durability items (maxDur == 0): int((200 * 0.001f) * basePrice)
//   - Durability equipment (maxDur > 0): int(((min(curDur, maxDur) / maxDur) * 0.001f) * (200 * basePrice))
func calcUS100SellPrice(basePrice, curDur, maxDur uint32) uint32 {
	if basePrice == 0 {
		return 0
	}
	const rate float32 = 200.0
	const scale float32 = 0.001
	if maxDur == 0 {
		v := (rate * scale) * float32(basePrice)
		if v < 0 {
			return 0
		}
		return uint32(v)
	}
	dur := curDur
	if dur > maxDur {
		dur = maxDur
	}
	ratio := float32(dur) / float32(maxDur)
	v := (ratio * scale) * (rate * float32(basePrice))
	if v < 0 {
		return 0
	}
	return uint32(v)
}

type persistedBuybackItem struct {
	Price       uint32                               `json:"price"`
	Space       byte                                 `json:"space"`
	OrigSlot    uint16                               `json:"orig_slot,omitempty"`
	IsEquipment bool                                 `json:"is_equipment,omitempty"`
	Template    uint32                               `json:"template"`
	Amount      uint32                               `json:"amount"`
	Equip       *inventory.BagEquipment              `json:"equip,omitempty"`
	Row         [protocol.CurrentItemRecordSize]byte `json:"row"`
}

func inferStackTypeFromSlot(rules inventory.BagRules, slot uint16) string {
	for typ, rng := range rules.Slots {
		if slot >= rng[0] && slot <= rng[1] {
			return typ
		}
	}
	return "[throw]"
}

func (w *worldSession) loadNPCShopBuyback() []persistedBuybackItem {
	var list []persistedBuybackItem
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil
	}
	_, _ = w.characters.Store.Database().Get(npcShopBuybackTable, fmt.Sprintf("char:%d", w.role.ID), &list)
	return list
}

func (w *worldSession) saveNPCShopBuyback(list []persistedBuybackItem) error {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil
	}
	if len(list) > npcShopBuybackMaxLen {
		list = list[:npcShopBuybackMaxLen]
	}
	return w.characters.Store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put(npcShopBuybackTable, fmt.Sprintf("char:%d", w.role.ID), list)
	})
}

func (w *worldSession) characterLevel(state json.RawMessage) byte {
	if w != nil && w.level > 0 {
		return w.level
	}
	var meta struct {
		Level byte `json:"level"`
	}
	if len(state) > 0 && json.Unmarshal(state, &meta) == nil && meta.Level > 0 {
		return meta.Level
	}
	return 100
}

func (c *npcShopCatalog) sellMeta(template uint32) (npcShopSellEntry, bool) {
	if c == nil || template == 0 {
		return npcShopSellEntry{}, false
	}
	e, ok := c.Sell[template]
	return e, ok
}

func canSellItemTemplate(cat *npcShopCatalog, template uint32) bool {
	if template == 0 {
		return false
	}
	if inventory.IsAvatarTemplate(template) || inventory.IsCreatureTemplate(template) {
		return false
	}
	if meta, ok := cat.sellMeta(template); ok && meta.Unsellable {
		return false
	}
	return true
}

func buildStackableBuybackRow(slot uint16, template, amount uint32) [protocol.CurrentItemRecordSize]byte {
	var row [protocol.CurrentItemRecordSize]byte
	binary.LittleEndian.PutUint16(row[0:2], slot)
	binary.LittleEndian.PutUint32(row[2:6], template)
	binary.LittleEndian.PutUint32(row[6:10], amount)
	return row
}

func appendEmptiedSlots(rows [][protocol.CurrentItemRecordSize]byte, emptied []uint16) [][protocol.CurrentItemRecordSize]byte {
	syncRows := append([][protocol.CurrentItemRecordSize]byte(nil), rows...)
	if len(emptied) == 0 {
		return syncRows
	}
	occupied := make(map[uint16]bool, len(syncRows))
	for _, r := range syncRows {
		occupied[binary.LittleEndian.Uint16(r[0:2])] = true
	}
	added := false
	for _, s := range emptied {
		if !occupied[s] {
			syncRows = append(syncRows, protocol.EmptySlotItem(s))
			occupied[s] = true
			added = true
		}
	}
	if added {
		sort.Slice(syncRows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(syncRows[i][0:2]) < binary.LittleEndian.Uint16(syncRows[j][0:2])
		})
	}
	return syncRows
}

// handleNPCShopSell processes CMD 22 (0x16) for both single-item NPC sell
// (0x144917ae0) and multi-item quick/batch sell (0x144917c9b).
//
// Enforces US100 client sell rules (DFO_unpacked.exe 0x14325e6d0, 0x143b090c0,
// 0x143ad6ad0, 0x143acb930, 0x1451d89b0):
//   - Blocks safety-locked items (Alt+Click lock), Neo rental items, avatars,
//     titles, creatures, quest stackables, and [attach type] [trade delete] items (refuse 0xeb).
//   - Computes exact unit sell price from PVF [price]+[add price] (or rarity-5 formula)
//     at 20% rate, scaled by durability ratio for durability-bearing equipment.
//   - Enforces level-based inventory gold cap from etc/goldlimitbylevel.etc (refuse 0x16).
//   - Records sold items in the character's Buyback list for CMD 309 / NOTI 292 / CMD 310.
func (w *worldSession) handleNPCShopSell(ctx context.Context, wear *inventory.WearService, rawFrame, plaintext []byte, now time.Time) ([]outboundPacket, uint16, error) {
	if w == nil || w.characters == nil || w.role.ID == 0 {
		return nil, 4, fmt.Errorf("world session not ready for npc shop sell")
	}
	req, err := protocol.DecodeNPCShopSellRequest(plaintext)
	if err != nil {
		return nil, 4, err
	}
	type spaceSlotKey struct {
		space byte
		slot  uint16
	}
	seen := make(map[spaceSlotKey]bool, len(req.Items))
	for _, it := range req.Items {
		if it.Amount == 0 {
			return nil, 4, fmt.Errorf("invalid zero sell amount at space=%d slot=%d", it.Space, it.Slot)
		}
		k := spaceSlotKey{space: it.Space, slot: it.Slot}
		if seen[k] {
			return nil, 4, fmt.Errorf("duplicate sell target space=%d slot=%d", it.Space, it.Slot)
		}
		seen[k] = true
		if it.Space == 1 {
			return nil, 0xeb, fmt.Errorf("avatars cannot be sold to npc shops")
		}
		if it.Space != 0 && it.Space != 3 && it.Space != protocol.CreatureSpace && it.Space != protocol.InsigniaSpace && it.Space != protocol.TalismanSpace {
			return nil, 0xeb, fmt.Errorf("unsupported sell inventory space %d", it.Space)
		}
	}

	cat := loadNPCShopCatalog()
	eventKey := fmt.Sprintf("npc_sell/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
	nowUnix := now.Unix()

	var (
		refuseCode     uint16
		afterGold      uint32
		totalGoldGain  uint64
		soldOut        []protocol.NPCShopSoldItem
		buybackAdded   []persistedBuybackItem
		emptiedBySpace = make(map[byte][]uint16)
		touchedSpaces  = make(map[byte]bool)
		soldSpace2A    []uint32
		afterRows0     [][protocol.CurrentItemRecordSize]byte
		afterRows7     [][protocol.CurrentItemRecordSize]byte
		afterRows25    [][protocol.CurrentItemRecordSize]byte
		afterRows2B    [][protocol.CurrentItemRecordSize]byte
		touchedAcct    map[uint16]uint32
	)

	saved, _, applied, err := w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-npc-shop-sell-v1", func(current storage.Character, acctMats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		matDeltas := map[uint32]int64{}
		touchedAcct = map[uint16]uint32{}
		run := func() (json.RawMessage, json.RawMessage, error) {
			bag, err := inventory.ReadBag(current.State)
			if err != nil {
				refuseCode = 4
				return nil, nil, err
			}
			locked := make(map[spaceSlotKey]bool)
			for _, lk := range bag.LockedItemEntries(nowUnix) {
				locked[spaceSlotKey{space: lk.Space, slot: lk.Slot}] = true
			}

			soldOut = soldOut[:0]
			buybackAdded = buybackAdded[:0]
			for k := range emptiedBySpace {
				delete(emptiedBySpace, k)
			}
			for k := range touchedSpaces {
				delete(touchedSpaces, k)
			}
			soldSpace2A = soldSpace2A[:0]
			totalGoldGain = 0

			checkEquipSell := func(eq inventory.BagEquipment, wantAmt uint32) (uint32, error) {
				if wantAmt != 1 {
					refuseCode = 4
					return 0, fmt.Errorf("equipment sell amount must be 1, got %d", wantAmt)
				}
				if eq.RentalUntil > 0 {
					refuseCode = 0xeb
					return 0, fmt.Errorf("rental equipment %d cannot be sold", eq.Template)
				}
				if !canSellItemTemplate(cat, eq.Template) {
					refuseCode = 0xeb
					return 0, fmt.Errorf("equipment %d is unsellable by rule", eq.Template)
				}
				meta, _ := cat.sellMeta(eq.Template)
				basePrice := meta.Price
				if basePrice == 0 && w.loot != nil && w.loot.Equipment != nil {
					if minLevel, rarity, ok := w.loot.Equipment.Meta(eq.Template); ok {
						basePrice = fallbackEquipBasePrice(0, minLevel, rarity)
					}
				}
				return calcUS100SellPrice(basePrice, uint32(eq.Durability), meta.MaxDurability), nil
			}

			checkStackSell := func(tmpl, have, wantAmt uint32) (uint32, error) {
				if wantAmt > have {
					refuseCode = 4
					return 0, fmt.Errorf("insufficient item %d count: have %d want %d", tmpl, have, wantAmt)
				}
				if !canSellItemTemplate(cat, tmpl) {
					refuseCode = 0xeb
					return 0, fmt.Errorf("item %d is unsellable by rule", tmpl)
				}
				meta, _ := cat.sellMeta(tmpl)
				unit := calcUS100SellPrice(meta.Price, 0, 0)
				gain64 := uint64(unit) * uint64(wantAmt)
				if gain64 > 0xffffffff {
					refuseCode = 0x16
					return 0, fmt.Errorf("sell price overflow for item %d", tmpl)
				}
				return uint32(gain64), nil
			}

			for _, reqItem := range req.Items {
				if locked[spaceSlotKey{space: reqItem.Space, slot: reqItem.Slot}] {
					refuseCode = 0xeb
					return nil, nil, fmt.Errorf("cannot sell safety-locked item at space=%d slot=%d", reqItem.Space, reqItem.Slot)
				}
				touchedSpaces[reqItem.Space] = true
				switch reqItem.Space {
				case 0:
					found := false
					for i, it := range bag.Items {
						if it.Slot == reqItem.Slot {
							gain, serr := checkStackSell(it.Template, it.Amount, reqItem.Amount)
							if serr != nil {
								return nil, nil, serr
							}
							totalGoldGain += uint64(gain)
							if isAccountEventSpace2AItem(it.Template) {
								soldSpace2A = append(soldSpace2A, it.Template)
							}
							buybackAdded = append(buybackAdded, persistedBuybackItem{
								Price:    gain,
								Space:    0,
								OrigSlot: it.Slot,
								Template: it.Template,
								Amount:   reqItem.Amount,
								Row:      buildStackableBuybackRow(it.Slot, it.Template, reqItem.Amount),
							})
							if it.Amount == reqItem.Amount {
								bag.Items = append(bag.Items[:i], bag.Items[i+1:]...)
								emptiedBySpace[0] = append(emptiedBySpace[0], reqItem.Slot)
							} else {
								bag.Items[i].Amount -= reqItem.Amount
							}
							found = true
							break
						}
					}
					if !found {
						for i, eq := range bag.Equipment {
							if eq.Slot == reqItem.Slot {
								gain, serr := checkEquipSell(eq, reqItem.Amount)
								if serr != nil {
									return nil, nil, serr
								}
								totalGoldGain += uint64(gain)
								eqCopy := eq
								eqCopy.ItemLock = 0
								eqCopy.UnlockAt = 0
								eqCopy.SortLocked = false
								buybackAdded = append(buybackAdded, persistedBuybackItem{
									Price:       gain,
									Space:       0,
									IsEquipment: true,
									Template:    eq.Template,
									Amount:      1,
									Equip:       &eqCopy,
									Row:         inventory.EquipmentRow(eqCopy),
								})
								bag.Equipment = append(bag.Equipment[:i], bag.Equipment[i+1:]...)
								emptiedBySpace[0] = append(emptiedBySpace[0], reqItem.Slot)
								found = true
								break
							}
						}
					}
					if !found {
						if tpl, ok := inventory.AccountCubeSoulTemplate(reqItem.Slot); ok && acctMats[tpl] > 0 {
							gain, serr := checkStackSell(tpl, acctMats[tpl], reqItem.Amount)
							if serr != nil {
								return nil, nil, serr
							}
							totalGoldGain += uint64(gain)
							buybackAdded = append(buybackAdded, persistedBuybackItem{
								Price:    gain,
								Space:    0,
								OrigSlot: reqItem.Slot,
								Template: tpl,
								Amount:   reqItem.Amount,
								Row:      buildStackableBuybackRow(reqItem.Slot, tpl, reqItem.Amount),
							})
							acctMats[tpl] -= reqItem.Amount
							matDeltas[tpl] -= int64(reqItem.Amount)
							touchedAcct[reqItem.Slot] = acctMats[tpl]
							if acctMats[tpl] == 0 {
								emptiedBySpace[0] = append(emptiedBySpace[0], reqItem.Slot)
							}
							found = true
						}
					}
					if !found {
						refuseCode = 4
						return nil, nil, fmt.Errorf("sell slot %d is empty in space 0", reqItem.Slot)
					}
				case 3:
					if reqItem.Slot >= 33 && reqItem.Slot <= 35 {
						runeBase := inventory.EquippedRuneStart + (reqItem.Slot-33)*3
						for _, rn := range bag.Runes {
							if rn.Slot >= runeBase && rn.Slot < runeBase+3 {
								refuseCode = 0xeb
								return nil, nil, fmt.Errorf("cannot sell worn talisman at slot %d with socketed rune at slot %d", reqItem.Slot, rn.Slot)
							}
						}
					}
					found := false
					for i, eq := range bag.Worn {
						if eq.Slot == reqItem.Slot {
							gain, serr := checkEquipSell(eq, reqItem.Amount)
							if serr != nil {
								return nil, nil, serr
							}
							totalGoldGain += uint64(gain)
							eqCopy := eq
							eqCopy.ItemLock = 0
							eqCopy.UnlockAt = 0
							eqCopy.SortLocked = false
							buybackAdded = append(buybackAdded, persistedBuybackItem{
								Price:       gain,
								Space:       0, // buyback restores worn gear into bag space 0
								IsEquipment: true,
								Template:    eq.Template,
								Amount:      1,
								Equip:       &eqCopy,
								Row:         inventory.EquipmentRow(eqCopy),
							})
							bag.Worn = append(bag.Worn[:i], bag.Worn[i+1:]...)
							emptiedBySpace[3] = append(emptiedBySpace[3], reqItem.Slot)
							found = true
							break
						}
					}
					if !found {
						refuseCode = 4
						return nil, nil, fmt.Errorf("sell worn slot %d is empty", reqItem.Slot)
					}
				case protocol.CreatureSpace:
					found := false
					for _, cr := range bag.Creatures {
						if cr.Slot == reqItem.Slot {
							refuseCode = 0xeb
							return nil, nil, fmt.Errorf("creature %d cannot be sold", cr.Template)
						}
					}
					for i, ca := range bag.CreatureArtifacts {
						if ca.Slot == reqItem.Slot {
							gain, serr := checkEquipSell(ca, reqItem.Amount)
							if serr != nil {
								return nil, nil, serr
							}
							totalGoldGain += uint64(gain)
							caCopy := ca
							caCopy.ItemLock = 0
							caCopy.UnlockAt = 0
							buybackAdded = append(buybackAdded, persistedBuybackItem{
								Price:       gain,
								Space:       protocol.CreatureSpace,
								IsEquipment: true,
								Template:    ca.Template,
								Amount:      1,
								Equip:       &caCopy,
								Row:         inventory.EquipmentRow(caCopy),
							})
							bag.CreatureArtifacts = append(bag.CreatureArtifacts[:i], bag.CreatureArtifacts[i+1:]...)
							emptiedBySpace[protocol.CreatureSpace] = append(emptiedBySpace[protocol.CreatureSpace], reqItem.Slot)
							found = true
							break
						}
					}
					if !found {
						for i, ci := range bag.CreatureItems {
							if ci.Slot == reqItem.Slot {
								gain, serr := checkStackSell(ci.Template, ci.Amount, reqItem.Amount)
								if serr != nil {
									return nil, nil, serr
								}
								totalGoldGain += uint64(gain)
								buybackAdded = append(buybackAdded, persistedBuybackItem{
									Price:    gain,
									Space:    protocol.CreatureSpace,
									Template: ci.Template,
									Amount:   reqItem.Amount,
									Row:      buildStackableBuybackRow(ci.Slot, ci.Template, reqItem.Amount),
								})
								if ci.Amount == reqItem.Amount {
									bag.CreatureItems = append(bag.CreatureItems[:i], bag.CreatureItems[i+1:]...)
									emptiedBySpace[protocol.CreatureSpace] = append(emptiedBySpace[protocol.CreatureSpace], reqItem.Slot)
								} else {
									bag.CreatureItems[i].Amount -= reqItem.Amount
								}
								found = true
								break
							}
						}
					}
					if !found {
						refuseCode = 4
						return nil, nil, fmt.Errorf("sell creature slot %d is empty", reqItem.Slot)
					}
				case protocol.InsigniaSpace:
					found := false
					for i, ins := range bag.Insignias {
						if ins.Slot == reqItem.Slot {
							gain, serr := checkEquipSell(ins, reqItem.Amount)
							if serr != nil {
								return nil, nil, serr
							}
							totalGoldGain += uint64(gain)
							insCopy := ins
							insCopy.ItemLock = 0
							insCopy.UnlockAt = 0
							buybackAdded = append(buybackAdded, persistedBuybackItem{
								Price:       gain,
								Space:       protocol.InsigniaSpace,
								IsEquipment: true,
								Template:    ins.Template,
								Amount:      1,
								Equip:       &insCopy,
								Row:         inventory.EquipmentRow(insCopy),
							})
							bag.Insignias = append(bag.Insignias[:i], bag.Insignias[i+1:]...)
							emptiedBySpace[protocol.InsigniaSpace] = append(emptiedBySpace[protocol.InsigniaSpace], reqItem.Slot)
							found = true
							break
						}
					}
					if !found {
						for i, gm := range bag.Gems {
							if gm.Slot == reqItem.Slot {
								gain, serr := checkStackSell(gm.Template, gm.Amount, reqItem.Amount)
								if serr != nil {
									return nil, nil, serr
								}
								totalGoldGain += uint64(gain)
								buybackAdded = append(buybackAdded, persistedBuybackItem{
									Price:    gain,
									Space:    protocol.InsigniaSpace,
									Template: gm.Template,
									Amount:   reqItem.Amount,
									Row:      buildStackableBuybackRow(gm.Slot, gm.Template, reqItem.Amount),
								})
								if gm.Amount == reqItem.Amount {
									bag.Gems = append(bag.Gems[:i], bag.Gems[i+1:]...)
									emptiedBySpace[protocol.InsigniaSpace] = append(emptiedBySpace[protocol.InsigniaSpace], reqItem.Slot)
								} else {
									bag.Gems[i].Amount -= reqItem.Amount
								}
								found = true
								break
							}
						}
					}
					if !found {
						refuseCode = 4
						return nil, nil, fmt.Errorf("sell insignia/gem slot %d is empty", reqItem.Slot)
					}
				case protocol.TalismanSpace:
					if reqItem.Slot >= inventory.EquippedRuneStart {
						refuseCode = 0xeb
						return nil, nil, fmt.Errorf("cannot sell equipped rune slot %d", reqItem.Slot)
					}
					found := false
					for i, tl := range bag.Talismans {
						if tl.Slot == reqItem.Slot {
							gain, serr := checkEquipSell(tl, reqItem.Amount)
							if serr != nil {
								return nil, nil, serr
							}
							totalGoldGain += uint64(gain)
							tlCopy := tl
							tlCopy.ItemLock = 0
							tlCopy.UnlockAt = 0
							buybackAdded = append(buybackAdded, persistedBuybackItem{
								Price:       gain,
								Space:       protocol.TalismanSpace,
								IsEquipment: true,
								Template:    tl.Template,
								Amount:      1,
								Equip:       &tlCopy,
								Row:         inventory.EquipmentRow(tlCopy),
							})
							bag.Talismans = append(bag.Talismans[:i], bag.Talismans[i+1:]...)
							emptiedBySpace[protocol.TalismanSpace] = append(emptiedBySpace[protocol.TalismanSpace], reqItem.Slot)
							found = true
							break
						}
					}
					if !found {
						for i, rn := range bag.Runes {
							if rn.Slot == reqItem.Slot {
								gain, serr := checkStackSell(rn.Template, rn.Amount, reqItem.Amount)
								if serr != nil {
									return nil, nil, serr
								}
								totalGoldGain += uint64(gain)
								buybackAdded = append(buybackAdded, persistedBuybackItem{
									Price:    gain,
									Space:    protocol.TalismanSpace,
									Template: rn.Template,
									Amount:   reqItem.Amount,
									Row:      buildStackableBuybackRow(rn.Slot, rn.Template, reqItem.Amount),
								})
								if rn.Amount == reqItem.Amount {
									bag.Runes = append(bag.Runes[:i], bag.Runes[i+1:]...)
									emptiedBySpace[protocol.TalismanSpace] = append(emptiedBySpace[protocol.TalismanSpace], reqItem.Slot)
								} else {
									bag.Runes[i].Amount -= reqItem.Amount
								}
								found = true
								break
							}
						}
					}
					if !found {
						refuseCode = 4
						return nil, nil, fmt.Errorf("sell talisman/rune slot %d is empty", reqItem.Slot)
					}
				}
				soldOut = append(soldOut, protocol.NPCShopSoldItem{
					Space:  reqItem.Space,
					Slot:   reqItem.Slot,
					Amount: reqItem.Amount,
				})
			}

			goldCap := uint64(maxBagGoldForLevel(w.characterLevel(current.State)))
			nextGold64 := uint64(bag.Gold) + totalGoldGain
			if nextGold64 > goldCap || nextGold64 > 0xffffffff {
				refuseCode = 0x16
				return nil, nil, fmt.Errorf("gold cap exceeded: have %d + gain %d > cap %d", bag.Gold, totalGoldGain, goldCap)
			}
			bag.Gold = uint32(nextGold64)
			afterGold = bag.Gold
			if touchedSpaces[0] {
				afterRows0 = bag.Rows()
			}
			if touchedSpaces[protocol.CreatureSpace] {
				afterRows7 = bag.CreatureRows()
			}
			if touchedSpaces[protocol.InsigniaSpace] {
				afterRows25 = bag.InsigniaRows()
			}
			if touchedSpaces[protocol.TalismanSpace] {
				afterRows2B = bag.TalismanRows()
			}

			nextState, err := inventory.SaveBag(current.State, bag)
			if err != nil {
				refuseCode = 4
				return nil, nil, err
			}
			receipt, err := json.Marshal(map[string]any{
				"npc_id":     req.NPCID,
				"shop_id":    req.ShopID,
				"sold_count": len(soldOut),
				"gold_gain":  totalGoldGain,
				"gold_after": afterGold,
			})
			return nextState, receipt, err
		}
		st, rec, rerr := run()
		if rerr != nil {
			return nil, nil, nil, rerr
		}
		return st, rec, matDeltas, nil
	})
	if err != nil {
		if refuseCode == 0 {
			refuseCode = 4
		}
		return nil, refuseCode, err
	}
	if !applied {
		return nil, 4, fmt.Errorf("duplicate npc shop sell event")
	}

	saved.WireID = w.role.WireID
	w.role = saved

	// Prepend newly sold items into Buyback list (newest first, capped at 12).
	if len(buybackAdded) > 0 {
		existing := w.loadNPCShopBuyback()
		updated := make([]persistedBuybackItem, 0, len(buybackAdded)+len(existing))
		for i := len(buybackAdded) - 1; i >= 0; i-- {
			updated = append(updated, buybackAdded[i])
		}
		updated = append(updated, existing...)
		_ = w.saveNPCShopBuyback(updated)
	}

	// ACK 22 MUST precede NOTI 14 so the client's ACK 22 handler (0x1434c22c0)
	// still finds each slot locally when logging/removing it and updating gold.
	out := []outboundPacket{
		{Name: "npc_shop_sell_ack", Kind: 1, ID: protocol.CmdNPCShopSell, Payload: protocol.NPCShopSellSuccess(afterGold, soldOut)},
	}
	if touchedSpaces[0] {
		syncRows := appendEmptiedSlots(afterRows0, emptiedBySpace[0])
		syncRows = mergeAccountSlotSyncRows(syncRows, touchedAcct)
		if upd, uerr := protocol.US224InventoryUpdate(syncRows); uerr == nil {
			out = append(out, outboundPacket{Name: "npc_shop_sell_inventory_sync", Kind: 0, ID: 14, Payload: upd})
		}
	}
	if len(soldSpace2A) > 0 {
		if afterBag, berr := inventory.ReadBag(saved.State); berr == nil {
			if djUpd, djErr := w.space2AUpdatePayload(afterBag, soldSpace2A...); djErr == nil {
				out = append(out, outboundPacket{Name: "npc_shop_sell_space2a_sync", Kind: 0, ID: 14, Payload: djUpd})
			}
		}
	}
	if touchedSpaces[protocol.CreatureSpace] {
		if ciPayload, cerr := inventory.CreatureInfoPayload(saved.State); cerr == nil && len(ciPayload) > 0 {
			out = append(out, outboundPacket{Name: "npc_shop_sell_creature_info_sync", Kind: 0, ID: protocol.NotiCreatureInfo, Payload: ciPayload})
		}
		syncRows := appendEmptiedSlots(afterRows7, emptiedBySpace[protocol.CreatureSpace])
		if len(syncRows) > 0 {
			if upd, uerr := protocol.US224InventorySpaceUpdate(protocol.CreatureSpace, syncRows); uerr == nil {
				out = append(out, outboundPacket{Name: "npc_shop_sell_creature_sync", Kind: 0, ID: 14, Payload: upd})
			}
		}
	}
	if touchedSpaces[protocol.InsigniaSpace] {
		syncRows := appendEmptiedSlots(afterRows25, emptiedBySpace[protocol.InsigniaSpace])
		if len(syncRows) > 0 {
			if upd, uerr := protocol.US224InventorySpaceUpdate(protocol.InsigniaSpace, syncRows); uerr == nil {
				out = append(out, outboundPacket{Name: "npc_shop_sell_insignia_sync", Kind: 0, ID: 14, Payload: upd})
			}
		}
	}
	if touchedSpaces[protocol.TalismanSpace] {
		syncRows := appendEmptiedSlots(afterRows2B, emptiedBySpace[protocol.TalismanSpace])
		if len(syncRows) > 0 {
			if upd, uerr := protocol.US224InventorySpaceUpdate(protocol.TalismanSpace, syncRows); uerr == nil {
				out = append(out, outboundPacket{Name: "npc_shop_sell_talisman_sync", Kind: 0, ID: 14, Payload: upd})
			}
		}
	}
	if touchedSpaces[3] {
		if b, berr := inventory.ReadBag(saved.State); berr == nil {
			wornRows := make([][protocol.CurrentItemRecordSize]byte, 0, len(b.WornAvatars)+len(b.Worn))
			for _, item := range b.WornAvatars {
				wornRows = append(wornRows, inventory.EquipmentRow(item))
			}
			for _, item := range b.Worn {
				wornRows = append(wornRows, inventory.EquipmentRow(item))
			}
			wornRows = appendEmptiedSlots(wornRows, emptiedBySpace[3])
			if len(wornRows) > 0 {
				if upd, uerr := protocol.US224WornUpdateWithEmblems(wornRows, b.WornAvatarEmblemMap()); uerr == nil {
					out = append(out, outboundPacket{Name: "npc_shop_sell_worn_sync", Kind: 0, ID: 14, Payload: upd})
				}
			}
			if wear != nil && wear.Catalog != nil && saved.WireID != 0 && saved.WireID != 0xffff {
				if fameBody, ferr := protocol.AdventurerFameUpdate(saved.WireID, wear.Catalog.AdventurerFame(saved.State)); ferr == nil {
					out = append(out, outboundPacket{Name: "adventurer_fame_updated", Kind: 0, ID: protocol.AdventurerFameNotiID, Payload: fameBody})
				}
			}
		}
		if w.activeDungeon == nil && !w.selectingDungeon && saved.WireID != 0 && saved.WireID != 0xffff && saved.Name != "" && w.characters != nil {
			if appearanceBody, aerr := w.characters.EntryBasicProbe(saved, w.channelCtx); aerr == nil {
				out = append(out, outboundPacket{Name: "town_appearance_updated", Kind: 0, ID: 2, Payload: appearanceBody})
			}
		}
	}
	return out, 0, nil
}

// handleNPCShopBuybackList answers CMD 309 (0x135) with NOTI 292 (0x124),
// populating the NPC shop's Buyback tab (handler 0x143507fe0).
func (w *worldSession) handleNPCShopBuybackList() ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("world session not ready for buyback list")
	}
	list := w.loadNPCShopBuyback()
	entries := make([]protocol.NPCShopBuybackEntry, 0, len(list))
	for _, it := range list {
		entries = append(entries, protocol.NPCShopBuybackEntry{
			Price: it.Price,
			Row:   it.Row,
		})
	}
	payload, err := protocol.NPCShopBuybackList(entries)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{
		{Name: "npc_shop_buyback_list", Kind: 0, ID: protocol.NotiNPCShopBuybackList, Payload: payload},
	}, nil
}

func findFreeEquipBagSlot(bag inventory.Bag, rules inventory.BagRules) (uint16, bool) {
	start := rules.EquipmentSlots[0]
	end := rules.EquipmentSlots[1]
	if start == 0 {
		start = 9
		end = 64
	}
	end += bag.ExpandedSlots
	occupied := make(map[uint16]bool, len(bag.Equipment)+len(bag.Items))
	for _, eq := range bag.Equipment {
		occupied[eq.Slot] = true
	}
	for _, it := range bag.Items {
		occupied[it.Slot] = true
	}
	for s := start; s <= end; s++ {
		if !occupied[s] {
			return s, true
		}
	}
	return 0, false
}

// handleNPCShopBuyback processes CMD 310 (0x136, handler 0x1434b8650):
// restores a previously sold item from the character's Buyback list for its exact sell price.
func (w *worldSession) handleNPCShopBuyback(ctx context.Context, rawFrame, plaintext []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil, 3, fmt.Errorf("world session not ready for buyback")
	}
	req, err := protocol.DecodeNPCShopBuybackRequest(plaintext)
	if err != nil {
		return nil, 3, err
	}
	list := w.loadNPCShopBuyback()
	idx := int(req.Index)
	if idx < 0 || idx >= len(list) {
		return nil, 3, fmt.Errorf("buyback index %d out of range (%d)", idx, len(list))
	}
	entry := list[idx]

	eventKey := fmt.Sprintf("npc_buyback/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
	var (
		refuseCode  uint16
		targetSlot  uint16
		afterRows0  [][protocol.CurrentItemRecordSize]byte
		spaceRows   [][protocol.CurrentItemRecordSize]byte
		touchedAcct map[uint16]uint32
	)

	saved, _, applied, err := w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-npc-shop-buyback-v1", func(current storage.Character, acctMats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		matDeltas := map[uint32]int64{}
		touchedAcct = map[uint16]uint32{}
		run := func() (json.RawMessage, json.RawMessage, error) {
			bag, err := inventory.ReadBag(current.State)
			if err != nil {
				refuseCode = 3
				return nil, nil, err
			}
			if bag.Gold < entry.Price {
				refuseCode = 0x46
				return nil, nil, fmt.Errorf("insufficient gold for buyback: have %d need %d", bag.Gold, entry.Price)
			}
			bag.Gold -= entry.Price

			switch entry.Space {
			case 0:
				if entry.IsEquipment && entry.Equip != nil {
					slot, ok := findFreeEquipBagSlot(bag, w.loot.BagRules)
					if !ok {
						refuseCode = 4
						return nil, nil, fmt.Errorf("equipment bag is full")
					}
					restored := *entry.Equip
					restored.Slot = slot
					bag.Equipment = append(bag.Equipment, restored)
					targetSlot = slot
				} else if inventory.IsAccountCubeOrSoul(entry.Template) {
					if uint64(acctMats[entry.Template])+uint64(entry.Amount) > 0xffffffff {
						refuseCode = 4
						return nil, nil, fmt.Errorf("account material %d overflow", entry.Template)
					}
					acctMats[entry.Template] += entry.Amount
					matDeltas[entry.Template] += int64(entry.Amount)
					fixedSlot, _ := inventory.AccountCubeSoulSlot(entry.Template)
					touchedAcct[fixedSlot] = acctMats[entry.Template]
					targetSlot = fixedSlot
				} else {
					cat := loadNPCShopCatalog()
					shopEntry := cat.Items[entry.Template]
					if shopEntry.StackType == "" && entry.OrigSlot > 0 {
						shopEntry.StackType = inferStackTypeFromSlot(w.loot.BagRules, entry.OrigSlot)
					}
					local := catalog.LootCatalog{
						Source: w.loot.Catalog.Source,
						Items: map[uint32]catalog.LootItem{
							entry.Template: shopCatalogLootEntry(w.loot.Catalog, w.loot.BagRules, entry.Template, shopEntry, entry.Amount),
						},
					}
					var slot uint16
					bag, slot, err = bag.Add(local, w.loot.BagRules, entry.Template, entry.Amount)
					if err != nil {
						refuseCode = 4
						return nil, nil, fmt.Errorf("restore buyback stackable %d: %w", entry.Template, err)
					}
					targetSlot = slot
				}
				afterRows0 = bag.Rows()
			case protocol.CreatureSpace:
				if entry.IsEquipment {
					var added []uint16
					bag, added, err = bag.AddCreatureArtifacts([]uint32{entry.Template})
					if err != nil || len(added) == 0 {
						refuseCode = 4
						return nil, nil, fmt.Errorf("restore buyback artifact %d: %v", entry.Template, err)
					}
					if entry.Equip != nil {
						for i := range bag.CreatureArtifacts {
							if bag.CreatureArtifacts[i].Slot == added[0] {
								bag.CreatureArtifacts[i].Durability = entry.Equip.Durability
								bag.CreatureArtifacts[i].Upgrade = entry.Equip.Upgrade
								bag.CreatureArtifacts[i].AmplifyType = entry.Equip.AmplifyType
								bag.CreatureArtifacts[i].AmplifyValue = entry.Equip.AmplifyValue
								break
							}
						}
					}
					targetSlot = added[0]
				} else {
					var slot uint16
					bag, slot, err = bag.AddCreatureItems(entry.Template, entry.Amount)
					if err != nil {
						refuseCode = 4
						return nil, nil, fmt.Errorf("restore buyback creature item %d: %w", entry.Template, err)
					}
					targetSlot = slot
				}
				spaceRows = bag.CreatureRows()
			case protocol.InsigniaSpace:
				if entry.IsEquipment {
					var added []uint16
					bag, added, err = bag.AddInsignias([]uint32{entry.Template})
					if err != nil || len(added) == 0 {
						refuseCode = 4
						return nil, nil, fmt.Errorf("restore buyback insignia %d: %v", entry.Template, err)
					}
					if entry.Equip != nil {
						for i := range bag.Insignias {
							if bag.Insignias[i].Slot == added[0] {
								bag.Insignias[i].Durability = entry.Equip.Durability
								bag.Insignias[i].Upgrade = entry.Equip.Upgrade
								bag.Insignias[i].EnchantCard = entry.Equip.EnchantCard
								bag.Insignias[i].EnchantUpgrade = entry.Equip.EnchantUpgrade
								bag.Insignias[i].AmplifyType = entry.Equip.AmplifyType
								bag.Insignias[i].AmplifyValue = entry.Equip.AmplifyValue
								bag.Insignias[i].FlagGems = entry.Equip.FlagGems
								break
							}
						}
					}
					targetSlot = added[0]
				} else {
					var slot uint16
					bag, slot, err = bag.AddGems(entry.Template, entry.Amount)
					if err != nil {
						refuseCode = 4
						return nil, nil, fmt.Errorf("restore buyback gem %d: %w", entry.Template, err)
					}
					targetSlot = slot
				}
				spaceRows = bag.InsigniaRows()
			case protocol.TalismanSpace:
				if entry.IsEquipment {
					var added []uint16
					bag, added, err = bag.AddTalismans([]uint32{entry.Template})
					if err != nil || len(added) == 0 {
						refuseCode = 4
						return nil, nil, fmt.Errorf("restore buyback talisman %d: %v", entry.Template, err)
					}
					if entry.Equip != nil {
						for i := range bag.Talismans {
							if bag.Talismans[i].Slot == added[0] {
								bag.Talismans[i].RuneSockets = entry.Equip.RuneSockets
								break
							}
						}
					}
					targetSlot = added[0]
				} else {
					var added []uint16
					bag, added, err = bag.AddRunes(entry.Template, entry.Amount)
					if err != nil || len(added) == 0 {
						refuseCode = 4
						return nil, nil, fmt.Errorf("restore buyback rune %d: %v", entry.Template, err)
					}
					targetSlot = added[0]
				}
				spaceRows = bag.TalismanRows()
			default:
				refuseCode = 3
				return nil, nil, fmt.Errorf("unsupported buyback space %d", entry.Space)
			}

			nextState, err := inventory.SaveBag(current.State, bag)
			if err != nil {
				refuseCode = 3
				return nil, nil, err
			}
			receipt, err := json.Marshal(map[string]any{
				"npc_id":   req.NPCID,
				"index":    req.Index,
				"template": entry.Template,
				"amount":   entry.Amount,
				"price":    entry.Price,
				"slot":     targetSlot,
			})
			return nextState, receipt, err
		}
		st, rec, rerr := run()
		if rerr != nil {
			return nil, nil, nil, rerr
		}
		return st, rec, matDeltas, nil
	})
	if err != nil {
		if refuseCode == 0 {
			refuseCode = 3
		}
		return nil, refuseCode, err
	}
	if !applied {
		return nil, 3, fmt.Errorf("duplicate buyback event")
	}

	saved.WireID = w.role.WireID
	w.role = saved

	// Remove bought-back entry from the character's buyback list.
	remaining := append(append([]persistedBuybackItem(nil), list[:idx]...), list[idx+1:]...)
	_ = w.saveNPCShopBuyback(remaining)

	out := []outboundPacket{
		{Name: "npc_shop_buyback_ack", Kind: 1, ID: protocol.CmdNPCShopBuyback, Payload: protocol.NPCShopBuybackSuccess(targetSlot)},
	}
	if entry.Space == 0 {
		syncRows := mergeAccountSlotSyncRows(afterRows0, touchedAcct)
		if upd, uerr := protocol.US224InventoryUpdate(syncRows); uerr == nil {
			out = append(out, outboundPacket{Name: "npc_shop_buyback_inventory_sync", Kind: 0, ID: 14, Payload: upd})
		}
		if isAccountEventSpace2AItem(entry.Template) {
			if afterBag, berr := inventory.ReadBag(saved.State); berr == nil {
				if djUpd, djErr := w.space2AUpdatePayload(afterBag, entry.Template); djErr == nil {
					out = append(out, outboundPacket{Name: "npc_shop_buyback_space2a_sync", Kind: 0, ID: 14, Payload: djUpd})
				}
			}
		}
	} else if len(spaceRows) > 0 {
		if entry.Space == protocol.CreatureSpace {
			if ciPayload, cerr := inventory.CreatureInfoPayload(saved.State); cerr == nil && len(ciPayload) > 0 {
				out = append(out, outboundPacket{Name: "npc_shop_buyback_creature_info_sync", Kind: 0, ID: protocol.NotiCreatureInfo, Payload: ciPayload})
			}
		}
		var emblems map[uint16]protocol.AvatarEmblemSockets
		if entry.Space == 1 || entry.Space == 3 {
			if afterBag, berr := inventory.ReadBag(saved.State); berr == nil {
				if entry.Space == 1 {
					emblems = afterBag.AvatarEmblemMap()
				} else {
					emblems = afterBag.WornAvatarEmblemMap()
				}
			}
		}
		if upd, uerr := protocol.US224InventorySpaceUpdateWithEmblems(entry.Space, spaceRows, emblems); uerr == nil {
			out = append(out, outboundPacket{Name: "npc_shop_buyback_space_sync", Kind: 0, ID: 14, Payload: upd})
		}
	}
	return out, 0, nil
}
