package main

import (
	"context"
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

const (
	auctionAIWorkerInterval  = 60 * time.Second
	auctionAIBuyMinAgeSec    = 60
	auctionAIBuyMaxPricePct  = 120
	auctionAICommissionBps   = 500
	auctionAIDepositBps      = 100
	auctionDefaultDurationS  = 24 * 60 * 60
	auctionBotSellerCount    = 16
	auctionBotAccountID      = int64(-1)
	auctionBotSellerBaseID   = int64(-1001)
)

type auctionItemMeta struct {
	Template     uint32
	Tradeable    bool
	ItemKind     string // "stackable" or "equipment"
	Category     uint16
	Durability   uint16
	Rarity       byte
	MinLevel     uint16
	BasePrice    uint32
	DefaultStack uint32
}

type auctionCatalogIndex struct {
	items map[uint32]auctionItemMeta
	lists map[uint16][]auctionItemMeta
}

var curatedAuctionStackables = map[uint32]struct {
	Category  uint16
	BasePrice uint32
	Stack     uint32
}{
	// Staple US100 materials
	3019: {14000, 320, 50},  // Rugged Cloth
	3020: {14000, 340, 50},  // Raw Hardener
	3021: {14000, 360, 50},  // Rustproof Iron Scrap
	3022: {14000, 350, 50},  // Weathered Bone Fragment
	3023: {14000, 420, 50},  // Clear Cube Fragment
	3027: {14000, 480, 40},  // Red Cube Fragment
	3028: {14000, 480, 40},  // Blue Cube Fragment
	3030: {14000, 520, 40},  // White Cube Fragment
	3049: {14000, 550, 40},  // Black Cube Fragment
	3166: {14000, 220, 80},  // Low Grade Elemental Crystal
	3167: {14000, 950, 30},  // High Grade Elemental Crystal
	3300: {14000, 1200, 20}, // Chaos Stone Debris
	3301: {14000, 1800, 20}, // Gold Cube Fragment
	// Profession materials
	3227:    {17000, 1600, 20},
	2610024: {17000, 2200, 15},
	2610027: {17000, 2400, 15},
	2610031: {17000, 2100, 15},
	2610042: {17000, 3200, 10},
	2600463: {17000, 6500, 5},
	2600474: {17000, 6500, 5},
	2600482: {17000, 6500, 5},
	// Classic potions & throwables
	1107: {13000, 450, 20},
	1111: {13000, 2800, 15},
	1113: {13000, 450, 20},
	1117: {13000, 2800, 15},
	6001: {13000, 520, 20},
	6002: {13000, 220, 30},
	6003: {13000, 80, 50},
	6004: {13000, 180, 30},
	6005: {13000, 480, 20},
	6006: {13000, 190, 30},
}

func scriptCellText(cells []pvf.Token, section string) string {
	for i, c := range cells {
		if c.Type == 3 && c.Text == section && i+1 < len(cells) {
			return cells[i+1].Text
		}
	}
	return ""
}

func scriptCellInt(cells []pvf.Token, section string) (int32, bool) {
	for i, c := range cells {
		if c.Type == 3 && c.Text == section && i+1 < len(cells) {
			if cells[i+1].Type == 0 {
				return cells[i+1].Value, true
			}
		}
	}
	return 0, false
}

func fieldText(fields map[string][]pvf.Token, key string) string {
	vals := fields[key]
	if len(vals) == 0 {
		return ""
	}
	return vals[0].Text
}

func fieldInt(fields map[string][]pvf.Token, key string) (int32, bool) {
	vals := fields[key]
	if len(vals) == 0 || vals[0].Type != 0 {
		return 0, false
	}
	return vals[0].Value, true
}

func stackableCategory(stackType string) (uint16, bool) {
	switch stackType {
	case "[material]", "[material instant item]":
		return 14000, true
	case "[material expert job]", "[unlimited town and dungeon]":
		return 17000, true
	case "[avatar emblem]":
		return 33000, true
	case "[enchant waste]", "[monster tarot card]":
		return 15000, true
	case "[quest]", "[quest receive]":
		return 0, false
	default:
		if stackType == "" {
			return 0, false
		}
		return 13000, true
	}
}

func equipmentCategory(equipType string) (uint16, bool) {
	switch equipType {
	case "[weapon]":
		return 10000, true
	case "[coat]", "[pants]", "[shoulder]", "[waist]", "[shoes]":
		return 11000, true
	case "[ring]", "[amulet]", "[wrist]":
		return 12000, true
	case "[support]", "[magic stone]", "[earring]":
		return 12500, true
	case "[title name]":
		return 31000, true
	default:
		return 0, false
	}
}

func auctionCategoryTop(code uint16) uint16 {
	switch {
	case code == 0 || code == protocol.AuctionCategoryAll || code == 1024:
		return 0
	case code >= 10000 && code < 11000:
		return 10000
	case code >= 11000 && code < 12000:
		return 11000
	case code >= 12000 && code < 12500:
		return 12000
	case code >= 12500 && code < 13000:
		return 12500
	case code >= 13000 && code < 14000:
		return 13000
	case code >= 14000 && code < 15000:
		return 14000
	case code >= 15000 && code < 17000:
		return 15000
	case code >= 17000 && code < 30000:
		return 17000
	case code >= 30000 && code < 31000:
		return 30000
	case code >= 31000 && code < 32000:
		return 31000
	case code >= 32000 && code < 33000:
		return 32000
	case code >= 33000 && code < 35000:
		return 33000
	case code >= 35000 && code < 36000:
		return 35000
	case code >= 36000 && code < 37000:
		return 36000
	default:
		return code
	}
}

func auctionCategoryMatches(offerCat uint16, queryCat uint16) bool {
	topQuery := auctionCategoryTop(queryCat)
	if topQuery == 0 {
		return true
	}
	return auctionCategoryTop(offerCat) == topQuery
}

func buildAuctionCatalogIndex(lootSvc *loot.Service, eqCat *inventory.EquipmentCatalog) *auctionCatalogIndex {
	idx := &auctionCatalogIndex{
		items: make(map[uint32]auctionItemMeta),
		lists: make(map[uint16][]auctionItemMeta),
	}

	// 1. Always register the verified 13 baseline materials & curated stackables.
	for id, spec := range curatedAuctionStackables {
		meta := auctionItemMeta{
			Template:     id,
			Tradeable:    true,
			ItemKind:     "stackable",
			Category:     spec.Category,
			Rarity:       1,
			BasePrice:    spec.BasePrice,
			DefaultStack: spec.Stack,
		}
		idx.items[id] = meta
	}

	// 2. Index tradeable stackables from LootCatalog.
	if lootSvc != nil {
		for id, it := range lootSvc.Catalog.Items {
			cat, ok := stackableCategory(it.StackableType)
			if !ok {
				continue
			}
			attach := scriptCellText(it.Script.Cells, "[attach type]")
			tradeable := townAuctionMaterial(id) || attach == "[free]" || attach == "[trade]"
			rarity := it.Rarity
			if r, rok := scriptCellInt(it.Script.Cells, "[rarity]"); rok && r >= 0 {
				rarity = r
			}
			price := uint32(0)
			if p, pok := scriptCellInt(it.Script.Cells, "[price]"); pok && p > 0 {
				price = uint32(p)
			}
			if cur, exists := curatedAuctionStackables[id]; exists {
				tradeable = true
				price = cur.BasePrice
				cat = cur.Category
			} else if price == 0 {
				price = uint32(350 + int(rarity)*600)
			} else {
				price = price*2 + uint32(rarity)*250
			}
			if price < 50 {
				price = 50
			}
			defStack := uint32(10)
			if it.StackLimit > 0 && it.StackLimit < defStack {
				defStack = it.StackLimit
			}
			if cur, exists := curatedAuctionStackables[id]; exists {
				defStack = cur.Stack
			}
			meta := auctionItemMeta{
				Template:     id,
				Tradeable:    tradeable,
				ItemKind:     "stackable",
				Category:     cat,
				Rarity:       byte(clampInt(int(rarity), 0, 10)),
				BasePrice:    price,
				DefaultStack: defStack,
			}
			idx.items[id] = meta
		}
	}

	// 3. Index tradeable equipment from EquipmentCatalog.
	if eqCat != nil {
		for _, row := range eqCat.Rows {
			if row.ID == 0 || len(row.Fields) == 0 {
				continue
			}
			lowerPath := strings.ToLower(row.Path)
			if strings.Contains(lowerPath, "dummy") || strings.Contains(lowerPath, "pvp") ||
				strings.Contains(lowerPath, "jumping") || strings.Contains(lowerPath, "trial") ||
				strings.Contains(lowerPath, "temp") {
				continue
			}
			attach := fieldText(row.Fields, "[attach type]")
			tradeable := attach == "[free]" || attach == "[trade]"
			if !tradeable {
				continue
			}
			eqType := fieldText(row.Fields, "[equipment type]")
			cat, ok := equipmentCategory(eqType)
			if !ok {
				continue
			}
			lv := int32(1)
			if v, vok := fieldInt(row.Fields, "[minimum level]"); vok && v > 0 {
				lv = v
			}
			if lv > 105 {
				continue
			}
			rar := int32(0)
			if v, vok := fieldInt(row.Fields, "[rarity]"); vok && v >= 0 {
				rar = v
			}
			dur := uint16(35)
			if v, vok := fieldInt(row.Fields, "[durability]"); vok && v > 0 && v <= math.MaxUint16 {
				dur = uint16(v)
			}
			base := uint32(15000 + int(lv)*1200 + int(rar)*35000)
			if p, pok := fieldInt(row.Fields, "[price]"); pok && p > 0 {
				derived := uint32(p) * (2 + uint32(rar))
				if derived > base {
					base = derived
				}
			}
			if cat == 31000 { // Title
				base = uint32(180000 + int(rar)*250000)
			}
			meta := auctionItemMeta{
				Template:     row.ID,
				Tradeable:    true,
				ItemKind:     "equipment",
				Category:     cat,
				Durability:   dur,
				Rarity:       byte(clampInt(int(rar), 0, 10)),
				MinLevel:     uint16(lv),
				BasePrice:    base,
				DefaultStack: 1,
			}
			idx.items[row.ID] = meta
		}
	}

	// Build sorted per-category lists for deterministic AI stocking.
	for _, meta := range idx.items {
		if !meta.Tradeable {
			continue
		}
		if meta.ItemKind == "equipment" && meta.MinLevel < 50 && meta.Category != 31000 {
			continue
		}
		idx.lists[meta.Category] = append(idx.lists[meta.Category], meta)
	}
	for cat, rows := range idx.lists {
		sort.Slice(rows, func(i, j int) bool {
			// Curated items & higher-level/rarity items first with stable ID tie-breaker.
			_, ci := curatedAuctionStackables[rows[i].Template]
			_, cj := curatedAuctionStackables[rows[j].Template]
			if ci != cj {
				return ci
			}
			if rows[i].MinLevel != rows[j].MinLevel {
				return rows[i].MinLevel > rows[j].MinLevel
			}
			if rows[i].Rarity != rows[j].Rarity {
				return rows[i].Rarity > rows[j].Rarity
			}
			return rows[i].Template < rows[j].Template
		})
		idx.lists[cat] = rows
	}
	return idx
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (idx *auctionCatalogIndex) Lookup(template uint32) (auctionItemMeta, bool) {
	if idx == nil {
		return auctionItemMeta{}, false
	}
	m, ok := idx.items[template]
	return m, ok
}

// townAuctionAIMarket runs background AI dummy sellers and buyers that maintain
// a diverse, rule-compliant Town Auction inventory without inflating player wallets.
type townAuctionAIMarket struct {
	mu      sync.Mutex
	store   *storage.Store
	catalog *auctionCatalogIndex
	rules   storage.TownAuctionRules
	seeded  bool
}

func newTownAuctionAIMarket(store *storage.Store, lootSvc *loot.Service, eqCat *inventory.EquipmentCatalog) *townAuctionAIMarket {
	return &townAuctionAIMarket{
		store:   store,
		catalog: buildAuctionCatalogIndex(lootSvc, eqCat),
		rules: storage.TownAuctionRules{
			CommissionBps: auctionAICommissionBps,
			DepositBps:    auctionAIDepositBps,
			DurationSec:   auctionDefaultDurationS,
			SellerLimit:   storage.TownAuctionSellerLimit,
		},
	}
}

func aiBotPrice(base uint32, botSlot int, tmpl uint32, salt int64) uint32 {
	if base < 10 {
		base = 10
	}
	h := fnv.New32a()
	var buf [12]byte
	buf[0], buf[1], buf[2], buf[3] = byte(tmpl), byte(tmpl>>8), byte(tmpl>>16), byte(tmpl>>24)
	buf[4] = byte(botSlot)
	buf[5], buf[6], buf[7], buf[8] = byte(salt), byte(salt>>8), byte(salt>>16), byte(salt>>24)
	_, _ = h.Write(buf[:9])
	// Offset between -10% and +12%
	pct := int(h.Sum32()%23) - 10
	p := int64(base) * int64(100+pct) / 100
	if p < 10 {
		p = 10
	}
	if p > math.MaxInt32/200 {
		p = int64(base)
	}
	// Round nicely to 10g for prices >= 500
	if p >= 500 {
		p = (p / 10) * 10
	}
	return uint32(p)
}

func aiCategoryQuotaPlan() []struct {
	Category uint16
	Target   int
} {
	return []struct {
		Category uint16
		Target   int
	}{
		{14000, 36}, // Materials
		{13000, 18}, // Consumables & Throwables
		{17000, 12}, // Profession Materials
		{15000, 8},  // Enchant Waste
		{10000, 20}, // Weapons
		{11000, 20}, // Armor
		{12000, 12}, // Accessories
		{12500, 8},  // Special Equipment
		{31000, 6},  // Titles
	}
}

func (m *townAuctionAIMarket) baselineUnitPrice(ctx context.Context, tmpl uint32) uint32 {
	if ref, _, _, ok, err := m.store.AuctionPriceStats(ctx, tmpl); err == nil && ok && ref > 0 {
		return ref
	}
	if meta, ok := m.catalog.Lookup(tmpl); ok && meta.BasePrice > 0 {
		return meta.BasePrice
	}
	return 1000
}

func (m *townAuctionAIMarket) ensureSeededHistory(ctx context.Context, now int64) {
	if m.seeded || m.store == nil || m.catalog == nil {
		return
	}
	seed := make(map[uint32][]storage.AuctionHistoryEntry)
	for _, qp := range aiCategoryQuotaPlan() {
		pool := m.catalog.lists[qp.Category]
		limit := 16
		if len(pool) < limit {
			limit = len(pool)
		}
		for i := 0; i < limit; i++ {
			item := pool[i]
			rows := make([]storage.AuctionHistoryEntry, 0, 6)
			for day := 5; day >= 0; day-- {
				unit := aiBotPrice(item.BasePrice, i, item.Template, int64(day+1))
				vol := item.DefaultStack
				if vol == 0 {
					vol = 1
				}
				rows = append(rows, storage.AuctionHistoryEntry{
					Template:  item.Template,
					UnitPrice: unit,
					Count:     vol,
					SoldAt:    now - int64(day)*86400 - int64(i)*317,
				})
			}
			seed[item.Template] = rows
		}
	}
	_ = m.store.SeedAuctionTradeHistory(ctx, seed)
	m.seeded = true
}

// Tick advances the AI dummy market: expires old offers, lets AI buyers
// purchase competitively priced player offers, and restocks AI listings.
func (m *townAuctionAIMarket) Tick(ctx context.Context, now time.Time) (int, error) {
	if m == nil || m.store == nil || m.catalog == nil {
		return 0, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	nowSec := now.Unix()
	if nowSec <= 0 {
		nowSec = time.Now().Unix()
	}

	m.ensureSeededHistory(ctx, nowSec)

	// 1. Expire old player and AI offers strictly per auction rules.
	_, _, _ = m.store.ExpireTownAuctionOffers(ctx, nowSec)

	// 2. Inspect active offers for AI buying + bot inventory accounting.
	active, err := m.store.ListAllActiveAuctionOffers(ctx, nowSec)
	if err != nil {
		return 0, err
	}

	botSellerCounts := make(map[int64]int, auctionBotSellerCount)
	botTemplates := make(map[uint32]int)
	catCounts := make(map[uint16]int)

	for _, o := range active {
		if o.IsBot {
			botSellerCounts[o.Seller]++
			botTemplates[o.Template]++
			catCounts[o.Category]++
			continue
		}
		// AI buyer evaluates player offers at least 60s old priced at <= 120% baseline.
		if o.CreatedAt > 0 && nowSec-o.CreatedAt < auctionAIBuyMinAgeSec {
			continue
		}
		ref := m.baselineUnitPrice(ctx, o.Template)
		maxAcceptable := uint64(ref) * auctionAIBuyMaxPricePct / 100
		if maxAcceptable == 0 {
			maxAcceptable = uint64(ref)
		}
		if uint64(o.UnitPrice) <= maxAcceptable {
			qty := o.Count
			if o.ItemKind != "equipment" && o.Count >= 20 {
				qty = o.Count / 2
			}
			_, _ = m.store.BuyPlayerOfferByBot(ctx, o.ID, qty, m.rules.CommissionBps, nowSec)
		}
	}

	// 3. Restock depleted AI categories while obeying 10-listing/bot and 512 global limits.
	var toAdd []storage.TownAuctionOffer
	botCursor := 0
	pickBot := func() (int64, string, bool) {
		for tried := 0; tried < auctionBotSellerCount; tried++ {
			idx := (botCursor + tried) % auctionBotSellerCount
			sellerID := auctionBotSellerBaseID - int64(idx)
			if botSellerCounts[sellerID] < storage.TownAuctionSellerLimit {
				botSellerCounts[sellerID]++
				botCursor = (idx + 1) % auctionBotSellerCount
				return sellerID, aiBotMerchantName(idx), true
			}
		}
		return 0, "", false
	}

	hourBucket := nowSec / 3600
	for _, qp := range aiCategoryQuotaPlan() {
		pool := m.catalog.lists[qp.Category]
		if len(pool) == 0 {
			continue
		}
		need := qp.Target - catCounts[qp.Category]
		if need <= 0 {
			continue
		}
		for n := 0; n < need; n++ {
			sellerID, botName, ok := pickBot()
			if !ok {
				break
			}
			// Pick evenly across pool, prioritizing under-stocked templates.
			chosen := pool[(catCounts[qp.Category]+n)%len(pool)]
			for _, candidate := range pool {
				if botTemplates[candidate.Template] < 2 {
					chosen = candidate
					break
				}
			}
			var upgrade byte
			priceBase := chosen.BasePrice
			if chosen.Category == 10000 && (n%4 == 1) {
				upgrade = byte(5 + (n % 6)) // +5 .. +10 weapon variety
				priceBase += uint32(upgrade) * 25000
			}
			unitPrice := aiBotPrice(priceBase, int(-sellerID), chosen.Template, hourBucket+int64(n))
			stackCount := chosen.DefaultStack
			if chosen.ItemKind == "equipment" || stackCount == 0 {
				stackCount = 1
			} else if n%3 == 1 && stackCount >= 10 {
				stackCount = stackCount / 2
			}
			// Keep total below MaxInt32 safely.
			for uint64(unitPrice)*uint64(stackCount) > math.MaxInt32/2 && stackCount > 1 {
				stackCount = stackCount / 2
			}
			stagger := int64((n%12)+6) * 3600
			toAdd = append(toAdd, storage.TownAuctionOffer{
				SellerAccount: auctionBotAccountID,
				Seller:        sellerID,
				IsBot:         true,
				BotName:       botName,
				Template:      chosen.Template,
				Category:      chosen.Category,
				ItemKind:      chosen.ItemKind,
				Count:         stackCount,
				UnitPrice:     unitPrice,
				Upgrade:       upgrade,
				Durability:    chosen.Durability,
				Rarity:        chosen.Rarity,
				MinLevel:      chosen.MinLevel,
				CreatedAt:     nowSec,
				ExpiresAt:     nowSec + stagger,
			})
			botTemplates[chosen.Template]++
			catCounts[qp.Category]++
		}
	}

	if len(toAdd) == 0 {
		return 0, nil
	}
	return m.store.PutBotAuctionOffers(ctx, toAdd)
}

func aiBotMerchantName(idx int) string {
	names := [...]string{
		"SeriaMarket", "KannaSupply", "CindaForge", "LottonAlchemy",
		"DaphneEmblem", "SharanMagic", "GSDVault", "PungjinDojo",
		"GrandisRelic", "KiriReforge", "BuckenGoods", "LinusSmithy",
		"RogerMaterials", "AlbertTrader", "DelilahPeddler", "GabrielShop",
	}
	if idx < 0 {
		idx = -idx
	}
	return names[idx%len(names)]
}

func startTownAuctionAIWorker(ctx context.Context, market *townAuctionAIMarket) {
	if market == nil {
		return
	}
	_, _ = market.Tick(ctx, time.Now())
	go func() {
		ticker := time.NewTicker(auctionAIWorkerInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				_, _ = market.Tick(ctx, now)
			}
		}
	}()
}
