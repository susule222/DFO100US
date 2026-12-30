package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

const (
	dmarketAIWorkerInterval = 20 * time.Second
	dmarketAIBuyMinAgeSec   = 45
	dmarketAIBuyMaxPricePct = 135
	dmarketAISellerFeeBps   = 500
	dmarketSalesHistoryCap  = 800
	dmarketListingTTLSec    = 7 * 86400
)

var dmarketCuratedTitles = []string{
	"Arad Runway", "Crimson Velvet", "Silver Dawn", "Frost Elegance",
	"Shadow Noble", "Golden Crest", "West Coast Chic", "Hendon Vogue",
	"Moonlight Gala", "Celestial Silk", "Street Rebel", "Royal Guard",
	"Obsidian Flame", "Azure Breeze", "Starlight Look", "Vintage Classic",
	"Fantasy Couture", "Empyrean Grace", "Harlem Neon", "Blade Dancer",
}

func dmarketEmblemsForItem(rng *rand.Rand, itemID uint32, targetGrade uint32) *protocol.DMarketEmblemInfo {
	if targetGrade == 0 {
		return nil
	}
	sockets := inventory.DefaultAvatarEmblemSockets(itemID)
	colors := make([]uint32, 0, protocol.AvatarEmblemSocketCount)
	eids := make([]uint32, 0, protocol.AvatarEmblemSocketCount)
	for _, s := range sockets {
		if s.Color == 0 {
			continue
		}
		colors = append(colors, uint32(s.Color))
		g := targetGrade
		if g == 99 {
			g = uint32(1 + rng.Intn(3))
		}
		if g > 3 {
			g = 3
		}
		pool := inventory.EmblemPool(byte(g))
		if len(pool) > 0 {
			eids = append(eids, pool[rng.Intn(len(pool))])
		} else {
			eids = append(eids, 0)
		}
	}
	if len(eids) == 0 {
		return nil
	}
	return &protocol.DMarketEmblemInfo{
		SocketColors: colors,
		EmblemIDs:    eids,
	}
}

func estimateDMarketBasePrice(isRare bool, pieceCount int, emblemGrade uint32) uint32 {
	if pieceCount <= 0 {
		pieceCount = 1
	}
	perPiece := uint64(1800000)
	if isRare {
		perPiece = 9500000
	}
	base := perPiece * uint64(pieceCount)
	switch emblemGrade {
	case 1:
		base += uint64(pieceCount) * 350000
	case 2:
		base += uint64(pieceCount) * 1400000
	case 3:
		base += uint64(pieceCount) * 5200000
	case 99:
		base += uint64(pieceCount) * 2600000
	}
	if base < 1000000 {
		base = 1000000
	}
	if base > 700000000 {
		base = 700000000
	}
	return uint32(base)
}

func estimateDMarketListingBasePrice(l *dmarketListing) uint32 {
	if l == nil {
		return 10000000
	}
	return estimateDMarketBasePrice(l.Rarity == 2, len(l.Data.Items), l.Data.EmblemGrade)
}

func randomDMarketPrice(rng *rand.Rand, isRare bool, pieceCount int, emblemGrade uint32) uint32 {
	base := float64(estimateDMarketBasePrice(isRare, pieceCount, emblemGrade))
	mult := 0.82 + rng.Float64()*0.38
	p := uint64(base * mult)
	// Round to clean 100k gold steps.
	p = ((p + 50000) / 100000) * 100000
	if p < 500000 {
		p = 500000
	}
	if p > 780000000 {
		p = 780000000
	}
	return uint32(p)
}

func pickDMarketEmblemGrade(rng *rand.Rand, isRare bool) uint32 {
	r := rng.Intn(100)
	if isRare {
		switch {
		case r < 10:
			return 0
		case r < 25:
			return 1
		case r < 50:
			return 2
		case r < 80:
			return 3
		default:
			return 99
		}
	}
	switch {
	case r < 30:
		return 0
	case r < 55:
		return 1
	case r < 78:
		return 2
	case r < 90:
		return 3
	default:
		return 99
	}
}

func (s *dmarketStore) appendSaleHistoryLocked(sale *dmarketListing) {
	if sale == nil {
		return
	}
	s.salesHistory = append([]*dmarketListing{sale}, s.salesHistory...)
	if len(s.salesHistory) > dmarketSalesHistoryCap {
		s.salesHistory = s.salesHistory[:dmarketSalesHistoryCap]
	}
}

func (s *dmarketStore) buildOfficialSetListingLocked(rng *rand.Rand, sellerName string, v *dmarketOfficialVariant, nowSec uint32, title string, sold bool) *dmarketListing {
	if v == nil || v.Set == nil || len(v.Items) == 0 {
		return nil
	}
	emblemGrade := pickDMarketEmblemGrade(rng, v.Set.IsRare)
	items := make([]protocol.DMarketAvatarItem, 0, len(v.Items))
	for _, kv := range v.Items {
		if kv[1] == 0 {
			continue
		}
		items = append(items, protocol.DMarketAvatarItem{
			ItemID:        kv[1],
			SlotOrCloneID: kv[0],
			Emblems:       dmarketEmblemsForItem(rng, kv[1], emblemGrade),
		})
	}
	if len(items) == 0 {
		return nil
	}
	actualGrade := computeDMarketEmblemGrade(items)
	if actualGrade == 0 && emblemGrade != 0 {
		actualGrade = emblemGrade
	}
	price := randomDMarketPrice(rng, v.Set.IsRare, len(items), actualGrade)
	catTag := uint32(1 + rng.Intn(20))
	themeTag := uint32(1 + rng.Intn(23))
	regAge := uint32(300 + rng.Intn(86400*4))
	regTime := nowSec - regAge
	state := uint32(1)
	saleTime := uint32(0)
	lastUpd := regTime
	if sold {
		state = 2
		saleAge := uint32(120 + rng.Intn(86400*5))
		saleTime = nowSec - saleAge
		if saleTime < regTime {
			regTime = saleTime - 600
		}
		lastUpd = saleTime
	}
	gid := s.nextGoodsID
	s.nextGoodsID++
	rarity := uint32(1)
	if v.Set.IsRare {
		rarity = 2
	}
	return &dmarketListing{
		MarketType:   protocol.DMarketMarketAvatar,
		AISeeded:     true,
		Prof:         v.Set.Prof,
		GrowType:     1,
		OutfitKind:   2,
		Rarity:       rarity,
		ShowWindowID: v.Set.ShowID,
		TitleID:      v.TitleID,
		AltTitleIDs:  []uint32{dmarketPartTitleID(v.Set.Prof, boolToUint32(v.Set.IsRare)*uint32(len(items)), boolToUint32(!v.Set.IsRare)*uint32(len(items)), false)},
		Data: protocol.DMarketReturnData{
			GoodsID:         gid,
			SellerCharacID:  900000 + gid,
			SellerName:      sellerName,
			CategoryTag:     catTag,
			ThemeTag:        themeTag,
			Price:           price,
			ExpireTime:      regTime + dmarketListingTTLSec,
			SaleOrTradeTime: saleTime,
			RegTime:         regTime,
			LikeCount:       uint32(5 + rng.Intn(180)),
			EmblemGrade:     actualGrade,
			Items:           items,
			TitleID:         v.TitleID,
			Title:           title,
			Job:             v.Set.Prof,
			State:           state,
			LastUpdateTime:  lastUpd,
		},
	}
}

func boolToUint32(b bool) uint32 {
	if b {
		return 1
	}
	return 0
}

func (s *dmarketStore) seedAIAvatarMarket(now time.Time) {
	rng := rand.New(rand.NewSource(20261222))
	aiNames := generateRandomAINames(20261222, 160)
	nameIdx := 0
	nextName := func() string {
		if len(aiNames) == 0 {
			return "AradStylist"
		}
		n := aiNames[nameIdx%len(aiNames)]
		nameIdx++
		return n
	}
	nowSec := uint32(now.Unix())
	titleIdx := 0
	nextTitle := func() string {
		t := dmarketCuratedTitles[titleIdx%len(dmarketCuratedTitles)]
		titleIdx++
		return t
	}

	setCat := loadDMarketSetCatalog()
	// 1) Seed EVERY official PVF set across all 14 professions (1-2 color variants per set).
	// Guarantees ShowWindow counts (CMD 1731 listType=4) and keyword title searches (e.g. 鬼剑士(男)幻想) always hit real stock!
	if setCat != nil && len(setCat.sets) > 0 {
		for _, os := range setCat.sets {
			if len(os.Types) == 0 {
				continue
			}
			// Seed 1 variant normally; seed 2 variants for rare sets or popular group 2 sets (first 8).
			variantCount := 1
			if (os.IsRare || (os.Prof == 0 && os.SetIdx < 10)) && len(os.Types) >= 2 {
				variantCount = 2
			}
			for ti := 0; ti < variantCount && ti < len(os.Types); ti++ {
				rec := s.buildOfficialSetListingLocked(rng, nextName(), os.Types[ti], nowSec, nextTitle(), false)
				if rec != nil {
					s.listings = append(s.listings, rec)
					s.byID[rec.Data.GoodsID] = rec
				}
			}
			// Seed ~45% into salesHistory (市价) for realistic market price coverage across professions.
			if rng.Intn(100) < 46 {
				sale := s.buildOfficialSetListingLocked(rng, nextName(), os.Types[rng.Intn(len(os.Types))], nowSec, nextTitle(), true)
				if sale != nil {
					s.salesHistory = append(s.salesHistory, sale)
				}
			}
		}
		sort.Slice(s.salesHistory, func(i, j int) bool {
			return s.salesHistory[i].Data.SaleOrTradeTime > s.salesHistory[j].Data.SaleOrTradeTime
		})
		if len(s.salesHistory) > dmarketSalesHistoryCap {
			s.salesHistory = s.salesHistory[:dmarketSalesHistoryCap]
		}
	}

	// 2) Seed custom mix/single outfits (OutfitKind=1: Normal, Rare, Mixed) + Fashion Hall Showcase (MarketType=2).
	loadoutCat := loadAILoadoutCatalog()
	if loadoutCat != nil && len(loadoutCat.Avatars) > 0 {
		profs := make([]int, 0, len(loadoutCat.Avatars))
		for k := range loadoutCat.Avatars {
			if p, err := strconv.Atoi(k); err == nil && p >= 0 && p <= 15 {
				profs = append(profs, p)
			}
		}
		sort.Ints(profs)
		for _, prof := range profs {
			avProf := loadoutCat.Avatars[strconv.Itoa(prof)]
			// Build 2 custom mix outfits for Avatar Market (Normal & Mixed) and 2 for Fashion Hall Showcase.
			for kindIdx := 0; kindIdx < 3; kindIdx++ {
				items := buildCustomMixItems(rng, avProf, setCat, uint32(prof), kindIdx)
				if len(items) < 2 {
					continue
				}
				cls := classifyDMarketOutfit(uint32(prof), items)
				emblemGrade := pickDMarketEmblemGrade(rng, cls.Rarity == 2 || cls.Rarity == 4)
				for i := range items {
					items[i].Emblems = dmarketEmblemsForItem(rng, items[i].ItemID, emblemGrade)
				}
				actualGrade := computeDMarketEmblemGrade(items)
				regAge := uint32(600 + rng.Intn(86400*3))
				catTag := uint32(1 + rng.Intn(20))
				themeTag := uint32(1 + rng.Intn(23))

				mkt := protocol.DMarketMarketAvatar
				price := randomDMarketPrice(rng, cls.Rarity == 2, len(items), actualGrade)
				if kindIdx == 2 {
					mkt = protocol.DMarketMarketHall
					price = 0
				}
				gid := s.nextGoodsID
				s.nextGoodsID++
				rec := &dmarketListing{
					MarketType:   mkt,
					AISeeded:     true,
					Prof:         uint32(prof),
					GrowType:     1,
					OutfitKind:   1, // Custom / Mix
					Rarity:       cls.Rarity,
					ShowWindowID: cls.ShowWindowID,
					TitleID:      cls.TitleID,
					AltTitleIDs:  cls.AltTitleIDs,
					Data: protocol.DMarketReturnData{
						GoodsID:        gid,
						SellerCharacID: 900000 + gid,
						SellerName:     nextName(),
						CategoryTag:    catTag,
						ThemeTag:       themeTag,
						Price:          price,
						ExpireTime:     nowSec - regAge + dmarketListingTTLSec,
						RegTime:        nowSec - regAge,
						LikeCount:      uint32(25 + rng.Intn(310)),
						EmblemGrade:    actualGrade,
						Items:          items,
						TitleID:        cls.TitleID,
						Title:          nextTitle(),
						Job:            uint32(prof),
						State:          1,
						LastUpdateTime: nowSec - regAge,
					},
				}
				s.listings = append(s.listings, rec)
				s.byID[gid] = rec
				// Mirror first outfit into Fashion Hall too so showcase is richly populated.
				if kindIdx == 0 {
					hgid := s.nextGoodsID
					s.nextGoodsID++
					hallRec := *rec
					hallRec.MarketType = protocol.DMarketMarketHall
					hallRec.Data.GoodsID = hgid
					hallRec.Data.SellerCharacID = 900000 + hgid
					hallRec.Data.Price = 0
					hallRec.Data.LikeCount = uint32(60 + rng.Intn(340))
					s.listings = append(s.listings, &hallRec)
					s.byID[hgid] = &hallRec
				}
			}
		}
	}
}

func buildCustomMixItems(rng *rand.Rand, avProf aiCatalogAvatarProf, setCat *dmarketSetCatalog, prof uint32, mode int) []protocol.DMarketAvatarItem {
	// mode 0: Normal mix (4..7 pieces), mode 1: Mixed rare+normal (if rare set exists), mode 2: Full showcase mix
	var out []protocol.DMarketAvatarItem
	usedSlot := make(map[uint32]bool, 9)
	if mode == 1 && setCat != nil {
		// Pick 2..3 rare pieces from an official rare set + normal pieces from singles.
		var rareSets []*dmarketOfficialSet
		for _, os := range setCat.byProf[prof] {
			if os.IsRare && len(os.Types) > 0 {
				rareSets = append(rareSets, os)
			}
		}
		if len(rareSets) > 0 {
			rs := rareSets[rng.Intn(len(rareSets))]
			vt := rs.Types[rng.Intn(len(rs.Types))]
			for i, kv := range vt.Items {
				if kv[0] == 8 || kv[1] == 0 {
					continue
				}
				if i < 3 {
					usedSlot[kv[0]] = true
					out = append(out, protocol.DMarketAvatarItem{ItemID: kv[1], SlotOrCloneID: kv[0]})
				}
			}
		}
	}
	targetSlots := 5 + rng.Intn(3)
	if mode == 2 {
		targetSlots = 8
	}
	for sl := uint32(0); sl <= 8 && len(out) < targetSlots; sl++ {
		if usedSlot[sl] {
			continue
		}
		pool := avProf.Singles[strconv.Itoa(int(sl))]
		if len(pool) == 0 {
			continue
		}
		aid := pool[rng.Intn(len(pool))]
		if aid == 0 {
			continue
		}
		usedSlot[sl] = true
		out = append(out, protocol.DMarketAvatarItem{ItemID: aid, SlotOrCloneID: sl})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SlotOrCloneID < out[j].SlotOrCloneID })
	return out
}

type dmarketAIWorker struct {
	store  *storage.Store
	market *dmarketStore
	rng    *rand.Rand
	names  []string
	nameI  int
	titleI int
}

func newDMarketAIWorker(store *storage.Store, market *dmarketStore) *dmarketAIWorker {
	return &dmarketAIWorker{
		store:  store,
		market: market,
		rng:    rand.New(rand.NewSource(time.Now().UnixNano())),
		names:  generateRandomAINames(time.Now().Unix(), 120),
	}
}

func (w *dmarketAIWorker) nextName() string {
	if len(w.names) == 0 {
		return "AradBuyer"
	}
	n := w.names[w.nameI%len(w.names)]
	w.nameI++
	return n
}

func (w *dmarketAIWorker) nextTitle() string {
	t := dmarketCuratedTitles[w.titleI%len(dmarketCuratedTitles)]
	w.titleI++
	return t
}

func (w *dmarketAIWorker) Tick(ctx context.Context, now time.Time, forcePlayerBuy bool) (replaced int, playerSold int) {
	if w == nil || w.market == nil {
		return 0, 0
	}
	nowSec := uint32(now.Unix())
	type pendingPayout struct {
		account int64
		charID  int64
		gold    uint32
	}
	type pendingExpiredReturn struct {
		account  int64
		charID   int64
		goodsID  uint32
		escrowed []inventory.BagEquipment
	}
	var payouts []pendingPayout
	var expiredReturns []pendingExpiredReturn
	dirty := false

	w.market.mu.Lock()
	// 1) Expire stale AI listings, return expired player listings, and track active official ShowWindow counts.
	activeByShow := make(map[uint32]int, 800)
	kept := make([]*dmarketListing, 0, len(w.market.listings))
	var aiMarketCands []*dmarketListing
	var hallCands []*dmarketListing
	for _, l := range w.market.listings {
		if l.purchasing {
			kept = append(kept, l)
			continue
		}
		if l.AISeeded && l.MarketType == protocol.DMarketMarketAvatar && l.Data.ExpireTime > 0 && l.Data.ExpireTime <= nowSec {
			delete(w.market.byID, l.Data.GoodsID)
			continue
		}
		if !l.AISeeded && l.MarketType == protocol.DMarketMarketAvatar && l.Data.ExpireTime > 0 && l.Data.ExpireTime <= nowSec {
			if l.SellerAccountID > 0 && len(l.Escrowed) > 0 {
				expiredReturns = append(expiredReturns, pendingExpiredReturn{
					account:  l.SellerAccountID,
					charID:   int64(l.Data.SellerCharacID),
					goodsID:  l.Data.GoodsID,
					escrowed: append([]inventory.BagEquipment(nil), l.Escrowed...),
				})
			}
			delete(w.market.byID, l.Data.GoodsID)
			dirty = true
			continue
		}
		// 2) AI buyout of reasonably priced player listings.
		if !l.AISeeded && l.MarketType == protocol.DMarketMarketAvatar && l.Data.State == 1 && l.SellerAccountID > 0 {
			age := uint32(0)
			if nowSec > l.Data.RegTime {
				age = nowSec - l.Data.RegTime
			}
			base := estimateDMarketListingBasePrice(l)
			maxPrice := uint64(base) * dmarketAIBuyMaxPricePct / 100
			if (forcePlayerBuy || age >= dmarketAIBuyMinAgeSec) && uint64(l.Data.Price) <= maxPrice {
				if forcePlayerBuy || w.rng.Intn(100) < 35 {
					fee := uint64(l.Data.Price) * dmarketAISellerFeeBps / 10000
					payout := uint32(uint64(l.Data.Price) - fee)
					if payout > 0 {
						payouts = append(payouts, pendingPayout{
							account: l.SellerAccountID,
							charID:  int64(l.Data.SellerCharacID),
							gold:    payout,
						})
					}
					sale := *l
					sale.Data.State = 2
					sale.Data.SaleOrTradeTime = nowSec
					sale.Data.LastUpdateTime = nowSec
					w.market.appendSaleHistoryLocked(&sale)
					delete(w.market.byID, l.Data.GoodsID)
					playerSold++
					dirty = true
					continue
				}
			}
		}
		kept = append(kept, l)
		if l.MarketType == protocol.DMarketMarketAvatar && l.Data.State == 1 && l.OutfitKind == 2 {
			activeByShow[l.ShowWindowID]++
		}
		if l.AISeeded && l.MarketType == protocol.DMarketMarketAvatar && l.OutfitKind == 2 {
			aiMarketCands = append(aiMarketCands, l)
		}
		if l.MarketType == protocol.DMarketMarketHall {
			hallCands = append(hallCands, l)
		}
	}
	w.market.listings = kept

	// 3) Simulate 1-2 AI-to-AI avatar sales per tick -> adds live 市价 entries and refreshes stock.
	if len(aiMarketCands) > 0 {
		trades := 1 + w.rng.Intn(2)
		for i := 0; i < trades && i < len(aiMarketCands); i++ {
			pick := aiMarketCands[w.rng.Intn(len(aiMarketCands))]
			if _, ok := w.market.byID[pick.Data.GoodsID]; !ok {
				continue
			}
			sale := *pick
			sale.Data.State = 2
			sale.Data.SaleOrTradeTime = nowSec
			sale.Data.LastUpdateTime = nowSec
			w.market.appendSaleHistoryLocked(&sale)
			// Gently drift active listing price by +-6% to simulate fresh market rotation.
			drift := 0.94 + w.rng.Float64()*0.12
			np := uint64(float64(pick.Data.Price) * drift)
			np = ((np + 50000) / 100000) * 100000
			if np >= 500000 && np <= 780000000 {
				pick.Data.Price = uint32(np)
				pick.Data.LastUpdateTime = nowSec
			}
		}
	}

	// 4) Replenish any depleted official sets so every ShowWindow entry always stays buyable.
	setCat := loadDMarketSetCatalog()
	if setCat != nil {
		for _, os := range setCat.sets {
			if len(os.Types) == 0 || activeByShow[os.ShowID] > 0 {
				continue
			}
			vt := os.Types[w.rng.Intn(len(os.Types))]
			rec := w.market.buildOfficialSetListingLocked(w.rng, w.nextName(), vt, nowSec, w.nextTitle(), false)
			if rec != nil {
				w.market.listings = append(w.market.listings, rec)
				w.market.byID[rec.Data.GoodsID] = rec
				activeByShow[os.ShowID]++
				replaced++
			}
			if replaced >= 12 {
				break
			}
		}
	}

	// 5) Organic AI likes on Fashion Hall showcase entries.
	if len(hallCands) > 0 && w.rng.Intn(100) < 65 {
		pick := hallCands[w.rng.Intn(len(hallCands))]
		pick.Data.LikeCount++
	}
	var ver uint64
	var st *storage.Store
	var snap dmarketPersistedState
	if dirty {
		ver, st, snap = w.market.snapshotPersistedLocked()
	}
	w.market.mu.Unlock()
	if dirty {
		w.market.writePersisted(ver, st, snap)
	}

	if w.store != nil {
		for _, p := range payouts {
			if derr := w.store.DeliverDMarketGoldMail(ctx, p.account, p.charID, p.gold); derr == nil {
				globalWorldHub().NotifyNewMail(p.charID, 1)
			}
		}
		for _, ret := range expiredReturns {
			delivered := 0
			for _, eq := range ret.escrowed {
				rawEq, merr := json.Marshal(eq)
				if merr != nil {
					continue
				}
				mailItem := &storage.PlayerMailItem{
					Template:  eq.Template,
					Count:     1,
					ItemKind:  "avatar",
					Equipment: rawEq,
				}
				title := fmt.Sprintf("Avatar Market Expired #%d", ret.goodsID)
				if _, derr := w.store.DeliverSystemMail(ctx, ret.account, ret.charID, "AvatarMarket", title, "Expired listing returned.", 0, mailItem, now); derr == nil {
					delivered++
				}
			}
			if delivered > 0 {
				globalWorldHub().NotifyNewMail(ret.charID, delivered)
			}
		}
	}
	return replaced, playerSold
}

func startDMarketAIWorker(ctx context.Context, store *storage.Store, market *dmarketStore) {
	if market == nil {
		return
	}
	worker := newDMarketAIWorker(store, market)
	go func() {
		ticker := time.NewTicker(dmarketAIWorkerInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				worker.Tick(ctx, now, false)
			}
		}
	}()
}
