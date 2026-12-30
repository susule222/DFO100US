package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

const (
	dmarketPageSize      = 6 // DFO.exe 0x14739a030 = 6; fixed 6-slot UI array at rsi+0x528
	dmarketMaxRegPerUser = 10
	dmarketStateTable    = "dmarket_state"
	dmarketStateKey      = "v1"
)

type dmarketListing struct {
	Data            protocol.DMarketReturnData `json:"data"`
	MarketType      uint32                     `json:"market_type"` // 1 = Avatar Market, 2 = Fashion Hall Showcase
	AISeeded        bool                       `json:"ai_seeded"`
	Prof            uint32                     `json:"prof"`
	GrowType        uint32                     `json:"grow_type"`
	OutfitKind      uint32                     `json:"outfit_kind"` // 1 = Custom/普通搭配, 2 = Official Set/套装
	Rarity          uint32                     `json:"rarity"`      // 1 = Normal, 2 = Rare, 4 = Mixed
	ShowWindowID    uint32                     `json:"show_window_id"`
	TitleID         uint32                     `json:"title_id"`
	AltTitleIDs     []uint32                   `json:"alt_title_ids,omitempty"`
	SellerAccountID int64                      `json:"seller_account_id,omitempty"`
	Escrowed        []inventory.BagEquipment   `json:"escrowed,omitempty"`
	purchasing      bool                       `json:"-"`
}

type dmarketPersistedState struct {
	NextGoodsID  uint32             `json:"next_goods_id"`
	Listings     []*dmarketListing  `json:"listings,omitempty"`
	SalesHistory []*dmarketListing  `json:"sales_history,omitempty"`
	Wishlist     map[int64][]uint32 `json:"wishlist,omitempty"`
	Likes        map[int64][]uint32 `json:"likes,omitempty"`
}

type dmarketStore struct {
	mu           sync.Mutex
	persistMu    sync.Mutex
	persistVer   uint64
	savedVer     uint64
	store        *storage.Store
	nextGoodsID  uint32
	listings     []*dmarketListing
	salesHistory []*dmarketListing // Completed trades for 市价 (ListType == 3), newest first
	byID         map[uint32]*dmarketListing
	wishlist     map[int64]map[uint32]bool
	likes        map[int64]map[uint32]bool
}

var (
	globalDMarketOnce     sync.Once
	globalDMarketInstance *dmarketStore
)

func globalDMarket() *dmarketStore {
	globalDMarketOnce.Do(func() {
		globalDMarketInstance = newDMarketStore(time.Now())
	})
	return globalDMarketInstance
}

func newDMarketStore(now time.Time) *dmarketStore {
	s := &dmarketStore{
		nextGoodsID: 10001,
		byID:        make(map[uint32]*dmarketListing, 2048),
		wishlist:    make(map[int64]map[uint32]bool),
		likes:       make(map[int64]map[uint32]bool),
	}
	s.seedAIAvatarMarket(now)
	return s
}

func cloneDMarketListing(l *dmarketListing) *dmarketListing {
	if l == nil {
		return nil
	}
	cp := *l
	cp.purchasing = false
	if len(l.AltTitleIDs) > 0 {
		cp.AltTitleIDs = append([]uint32(nil), l.AltTitleIDs...)
	}
	if len(l.Escrowed) > 0 {
		cp.Escrowed = make([]inventory.BagEquipment, len(l.Escrowed))
		for i, eq := range l.Escrowed {
			eqCopy := eq
			if eq.EmblemSockets != nil {
				sock := *eq.EmblemSockets
				eqCopy.EmblemSockets = &sock
			}
			cp.Escrowed[i] = eqCopy
		}
	}
	if len(l.Data.Items) > 0 {
		cp.Data.Items = make([]protocol.DMarketAvatarItem, len(l.Data.Items))
		for i, it := range l.Data.Items {
			itCopy := it
			if it.Emblems != nil {
				itCopy.Emblems = &protocol.DMarketEmblemInfo{
					SocketColors: append([]uint32(nil), it.Emblems.SocketColors...),
					EmblemIDs:    append([]uint32(nil), it.Emblems.EmblemIDs...),
				}
			}
			cp.Data.Items[i] = itCopy
		}
	}
	return &cp
}

func (s *dmarketStore) snapshotPersistedLocked() (uint64, *storage.Store, dmarketPersistedState) {
	s.persistVer++
	snap := dmarketPersistedState{
		NextGoodsID: s.nextGoodsID,
		Wishlist:    make(map[int64][]uint32, len(s.wishlist)),
		Likes:       make(map[int64][]uint32, len(s.likes)),
	}
	for _, l := range s.listings {
		if l != nil && !l.AISeeded {
			snap.Listings = append(snap.Listings, cloneDMarketListing(l))
		}
	}
	for _, l := range s.salesHistory {
		if l != nil && !l.AISeeded {
			snap.SalesHistory = append(snap.SalesHistory, cloneDMarketListing(l))
		}
	}
	for cid, m := range s.wishlist {
		var ids []uint32
		for id, ok := range m {
			if ok {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			snap.Wishlist[cid] = ids
		}
	}
	for cid, m := range s.likes {
		var ids []uint32
		for id, ok := range m {
			if ok {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			snap.Likes[cid] = ids
		}
	}
	return s.persistVer, s.store, snap
}

func (s *dmarketStore) writePersisted(ver uint64, store *storage.Store, snap dmarketPersistedState) {
	if store == nil || store.Database() == nil {
		return
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	if ver <= s.savedVer {
		return
	}
	if err := store.Database().Put(dmarketStateTable, dmarketStateKey, snap); err == nil {
		s.savedVer = ver
	}
}

func (s *dmarketStore) BindStore(store *storage.Store) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.store = store
	if store == nil || store.Database() == nil {
		s.mu.Unlock()
		return
	}
	var persisted dmarketPersistedState
	ok, err := store.Database().Get(dmarketStateTable, dmarketStateKey, &persisted)
	if err != nil || !ok {
		s.mu.Unlock()
		return
	}
	kept := make([]*dmarketListing, 0, len(s.listings)+len(persisted.Listings))
	for _, l := range s.listings {
		if l != nil && l.AISeeded {
			kept = append(kept, l)
		}
	}
	s.listings = kept
	s.byID = make(map[uint32]*dmarketListing, len(s.listings)+len(persisted.Listings))
	maxID := s.nextGoodsID
	for _, l := range s.listings {
		if l.Data.GoodsID >= maxID {
			maxID = l.Data.GoodsID + 1
		}
	}
	if persisted.NextGoodsID > maxID {
		maxID = persisted.NextGoodsID
	}
	playerByID := make(map[uint32]*dmarketListing, len(persisted.Listings))
	for _, raw := range persisted.Listings {
		if raw == nil || raw.Data.GoodsID == 0 {
			continue
		}
		cp := cloneDMarketListing(raw)
		cp.AISeeded = false
		cp.purchasing = false
		playerByID[cp.Data.GoodsID] = cp
		if cp.Data.GoodsID >= maxID {
			maxID = cp.Data.GoodsID + 1
		}
	}
	for _, ai := range s.listings {
		if _, conflict := playerByID[ai.Data.GoodsID]; conflict {
			ai.Data.GoodsID = maxID
			maxID++
		}
		s.byID[ai.Data.GoodsID] = ai
	}
	for _, raw := range persisted.Listings {
		if raw == nil || raw.Data.GoodsID == 0 {
			continue
		}
		cp := playerByID[raw.Data.GoodsID]
		s.listings = append(s.listings, cp)
		s.byID[cp.Data.GoodsID] = cp
	}
	if len(persisted.SalesHistory) > 0 {
		aiSales := make([]*dmarketListing, 0, len(s.salesHistory))
		for _, sh := range s.salesHistory {
			if sh != nil && sh.AISeeded {
				aiSales = append(aiSales, sh)
			}
		}
		combined := make([]*dmarketListing, 0, len(persisted.SalesHistory)+len(aiSales))
		for _, raw := range persisted.SalesHistory {
			if raw != nil {
				combined = append(combined, cloneDMarketListing(raw))
			}
		}
		combined = append(combined, aiSales...)
		if len(combined) > dmarketSalesHistoryCap {
			combined = combined[:dmarketSalesHistoryCap]
		}
		s.salesHistory = combined
	}
	s.wishlist = make(map[int64]map[uint32]bool, len(persisted.Wishlist))
	for cid, ids := range persisted.Wishlist {
		m := make(map[uint32]bool, len(ids))
		for _, id := range ids {
			m[id] = true
		}
		s.wishlist[cid] = m
	}
	s.likes = make(map[int64]map[uint32]bool, len(persisted.Likes))
	for cid, ids := range persisted.Likes {
		m := make(map[uint32]bool, len(ids))
		for _, id := range ids {
			m[id] = true
		}
		s.likes[cid] = m
	}
	s.nextGoodsID = maxID
	s.mu.Unlock()
}

func (s *dmarketStore) dpAvatarsLocked(limit int, byLikes bool) []protocol.DMarketDPAvatar {
	cands := make([]*dmarketListing, 0, len(s.listings))
	for _, l := range s.listings {
		if len(l.Data.Items) == 0 {
			continue
		}
		if byLikes && l.MarketType != protocol.DMarketMarketHall {
			continue
		}
		cands = append(cands, l)
	}
	if len(cands) == 0 {
		for _, l := range s.listings {
			if len(l.Data.Items) > 0 {
				cands = append(cands, l)
			}
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].Data.LikeCount != cands[j].Data.LikeCount {
			return cands[i].Data.LikeCount > cands[j].Data.LikeCount
		}
		return cands[i].Data.GoodsID < cands[j].Data.GoodsID
	})
	if len(cands) > limit {
		cands = cands[:limit]
	}
	out := make([]protocol.DMarketDPAvatar, 0, len(cands))
	for i, c := range cands {
		val := c.Data.Price
		if byLikes || val == 0 {
			val = c.Data.LikeCount
		}
		out = append(out, protocol.DMarketDPAvatar{
			GoodsID:     c.Data.GoodsID,
			Items:       append([]protocol.DMarketAvatarItem(nil), c.Data.Items...),
			Job:         c.Prof,
			Name:        c.Data.SellerName,
			LikeOrPrice: val,
			RankOrSlot:  uint32(i + 1),
			GrowType:    c.GrowType,
		})
	}
	return out
}

func (s *dmarketStore) wishlistIDsLocked(charID int64) []uint32 {
	m := s.wishlist[charID]
	if len(m) == 0 {
		return nil
	}
	ids := make([]uint32, 0, len(m))
	for id := range m {
		if _, exists := s.byID[id]; exists {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func (s *dmarketStore) userRegHashesLocked(charID int64) ([]uint32, []uint32) {
	var h1, h2 []uint32
	for _, l := range s.listings {
		if l.Data.SellerCharacID != uint32(charID) {
			continue
		}
		if l.MarketType == protocol.DMarketMarketHall {
			h2 = append(h2, l.Data.GoodsID)
		} else {
			h1 = append(h1, l.Data.GoodsID)
		}
	}
	return h1, h2
}

func (s *dmarketStore) entryPackets(charID int64) []outboundPacket {
	s.mu.Lock()
	dp := s.dpAvatarsLocked(10, false)
	top := s.dpAvatarsLocked(3, true)
	wish := s.wishlistIDsLocked(charID)
	h1, h2 := s.userRegHashesLocked(charID)
	s.mu.Unlock()

	return []outboundPacket{
		{Name: "dmarket_dp_avatars", Kind: 0, ID: protocol.NotiDMarketDPAvatar, Payload: protocol.EncodeDMarketDPAvatarNoti(dp)},
		{Name: "dmarket_weekly_rank_top", Kind: 0, ID: protocol.NotiDMarketWeeklyRankTop, Payload: protocol.EncodeDMarketWeeklyRankTopNoti(top)},
		{Name: "dmarket_interest_list", Kind: 0, ID: protocol.NotiDMarketInterestList, Payload: protocol.EncodeDMarketInterestListNoti(wish)},
		{Name: "dmarket_reg_item_hash", Kind: 0, ID: protocol.NotiDMarketRegItemHash, Payload: protocol.EncodeDMarketRegItemHashNoti(uint32(len(h1)), uint32(len(h2)), 0, 0, h1, h2)},
	}
}

func (w *worldSession) dmarketEntryPackets() []outboundPacket {
	if w == nil || w.role.ID == 0 {
		return nil
	}
	return globalDMarket().entryPackets(w.role.ID)
}

func dmarketListingMatchesTitleIDs(l *dmarketListing, titleSet map[uint32]bool) bool {
	if len(titleSet) == 0 {
		return true
	}
	if titleSet[l.TitleID] || titleSet[l.Data.TitleID] {
		return true
	}
	for _, alt := range l.AltTitleIDs {
		if titleSet[alt] {
			return true
		}
	}
	return false
}

func dmarketListingMatchesEmblemFilter(l *dmarketListing, emblemSet map[uint32]bool) bool {
	if len(emblemSet) == 0 {
		return true
	}
	for _, it := range l.Data.Items {
		if it.Emblems == nil {
			continue
		}
		for _, eid := range it.Emblems.EmblemIDs {
			if emblemSet[eid] {
				return true
			}
		}
	}
	return false
}

func dmarketListingMatchesAvatarFilter(l *dmarketListing, avatarSet map[uint32]bool) bool {
	if len(avatarSet) == 0 {
		return true
	}
	for _, want := range []map[uint32]bool{avatarSet} {
		for wid := range want {
			found := false
			for _, it := range l.Data.Items {
				if it.ItemID == wid {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	return true
}

func dmarketListingMatchesFilters(l *dmarketListing, req protocol.DMarketGoodsListRequest, titleSet, emblemSet, avatarSet map[uint32]bool, search string) bool {
	if req.HasJob && req.Job <= 15 && l.Prof != req.Job {
		return false
	}
	if req.OutfitKind == 1 || req.OutfitKind == 2 {
		if l.OutfitKind != req.OutfitKind {
			return false
		}
	}
	if req.RarityFilter == 1 || req.RarityFilter == 2 || req.RarityFilter == 4 {
		if l.Rarity != req.RarityFilter {
			return false
		}
	}
	if !dmarketListingMatchesTitleIDs(l, titleSet) {
		return false
	}
	if req.HasEmblemGrade && req.EmblemGrade > 0 && req.EmblemGrade != 0xffffffff {
		if req.EmblemGrade == 99 {
			if l.Data.EmblemGrade != 99 {
				return false
			}
		} else if l.Data.EmblemGrade != req.EmblemGrade {
			return false
		}
	}
	if req.HasCategoryTag && req.CategoryTag > 0 && req.CategoryTag != 0xffffffff {
		if l.Data.CategoryTag != req.CategoryTag {
			return false
		}
	}
	if req.HasThemeTag && req.ThemeTag > 0 && req.ThemeTag != 0xffffffff {
		if l.Data.ThemeTag != req.ThemeTag {
			return false
		}
	}
	if req.HasPieceCountRange {
		cnt := uint32(len(l.Data.Items))
		if req.MinPieces > 0 && cnt < req.MinPieces {
			return false
		}
		if req.MaxPieces > 0 && cnt > req.MaxPieces {
			return false
		}
	}
	if req.HasPriceRange {
		if req.PriceMin > 0 && l.Data.Price < req.PriceMin {
			return false
		}
		if req.PriceMax > 0 && l.Data.Price > req.PriceMax {
			return false
		}
	}
	for _, wantID := range req.SlotItemIDs {
		if wantID == 0 || wantID == 0xffffffff {
			continue
		}
		found := false
		for _, it := range l.Data.Items {
			if it.ItemID == wantID {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if req.HasEmblemFilter && !dmarketListingMatchesEmblemFilter(l, emblemSet) {
		return false
	}
	if req.HasAvatarFilter && !dmarketListingMatchesAvatarFilter(l, avatarSet) {
		return false
	}
	if search != "" {
		if !strings.Contains(strings.ToLower(l.Data.Title), search) &&
			!strings.Contains(strings.ToLower(l.Data.SellerName), search) {
			return false
		}
	}
	return true
}

func (w *worldSession) handleDMarketGoodsList(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeDMarketGoodsListRequest(p)
	if err != nil {
		return nil, err
	}
	listType := req.ListType
	if listType == 0 || listType > 8 {
		listType = 1
	}
	s := globalDMarket()
	s.mu.Lock()
	var matched []protocol.DMarketReturnData
	search := strings.ToLower(strings.TrimSpace(req.SearchText))
	wishMap := s.wishlist[w.role.ID]
	var goodsIDSet, titleSet, emblemSet, avatarSet map[uint32]bool
	if len(req.GoodsIDs) > 0 {
		goodsIDSet = make(map[uint32]bool, len(req.GoodsIDs))
		for _, id := range req.GoodsIDs {
			if id != 0 {
				goodsIDSet[id] = true
			}
		}
	}
	if len(req.TitleIDs) > 0 {
		titleSet = make(map[uint32]bool, len(req.TitleIDs))
		for _, id := range req.TitleIDs {
			if id != 0 {
				titleSet[id] = true
			}
		}
	}
	if len(req.EmblemIDs) > 0 {
		emblemSet = make(map[uint32]bool, len(req.EmblemIDs))
		for _, id := range req.EmblemIDs {
			if id != 0 {
				emblemSet[id] = true
			}
		}
	}
	if len(req.AvatarItemIDs) > 0 {
		avatarSet = make(map[uint32]bool, len(req.AvatarItemIDs))
		for _, id := range req.AvatarItemIDs {
			if id != 0 {
				avatarSet[id] = true
			}
		}
	}

	source := s.listings
	if listType == 3 {
		// 市价 (Market Price) queries completed sales history!
		source = s.salesHistory
	}

	for _, l := range source {
		if len(goodsIDSet) > 0 {
			if !goodsIDSet[l.Data.GoodsID] {
				continue
			}
			matched = append(matched, l.Data)
			continue
		}
		switch listType {
		case 1:
			if l.MarketType != protocol.DMarketMarketAvatar || l.Data.State != 1 {
				continue
			}
		case 2, 8:
			if l.MarketType != protocol.DMarketMarketHall {
				continue
			}
		case 3:
			// Already scoped to salesHistory.
		case 5:
			if l.MarketType != protocol.DMarketMarketAvatar || l.Data.SellerCharacID != uint32(w.role.ID) {
				continue
			}
		case 6:
			if !wishMap[l.Data.GoodsID] {
				continue
			}
		case 7:
			if l.MarketType != protocol.DMarketMarketHall || l.Data.SellerCharacID != uint32(w.role.ID) {
				continue
			}
		case 4:
			// Preview / Lookbook: allow all listings.
		}

		if listType == 1 || listType == 2 || listType == 3 || listType == 8 {
			if !dmarketListingMatchesFilters(l, req, titleSet, emblemSet, avatarSet, search) {
				continue
			}
		}
		matched = append(matched, l.Data)
	}
	s.mu.Unlock()

	sortType := req.SortType
	sort.Slice(matched, func(i, j int) bool {
		switch sortType {
		case 4: // Price ASC (价格:低廉)
			if matched[i].Price != matched[j].Price {
				return matched[i].Price < matched[j].Price
			}
		case 5: // Price DESC (价格:高昂)
			if matched[i].Price != matched[j].Price {
				return matched[i].Price > matched[j].Price
			}
		case 7: // ExpireTime ASC
			if matched[i].ExpireTime != matched[j].ExpireTime {
				return matched[i].ExpireTime < matched[j].ExpireTime
			}
		case 10: // Last traded / updated DESC
			ti := matched[i].SaleOrTradeTime
			if ti == 0 {
				ti = matched[i].LastUpdateTime
			}
			tj := matched[j].SaleOrTradeTime
			if tj == 0 {
				tj = matched[j].LastUpdateTime
			}
			if ti != tj {
				return ti > tj
			}
		case 1, 2: // RegTime DESC
			if matched[i].RegTime != matched[j].RegTime {
				return matched[i].RegTime > matched[j].RegTime
			}
		default:
			if listType == 2 || listType == 8 {
				if matched[i].LikeCount != matched[j].LikeCount {
					return matched[i].LikeCount > matched[j].LikeCount
				}
			}
			if listType == 3 {
				if matched[i].SaleOrTradeTime != matched[j].SaleOrTradeTime {
					return matched[i].SaleOrTradeTime > matched[j].SaleOrTradeTime
				}
			}
		}
		return matched[i].GoodsID > matched[j].GoodsID
	})

	totalCount := uint32(len(matched))
	totalPages := uint32(0)
	if totalCount > 0 {
		totalPages = (totalCount + dmarketPageSize - 1) / dmarketPageSize
	}
	page := req.Page
	if page == 0 {
		page = 1
	}
	if totalPages > 0 && page > totalPages {
		page = totalPages
	}
	var pageItems []protocol.DMarketReturnData
	if totalCount > 0 {
		start := int(page-1) * dmarketPageSize
		end := start + dmarketPageSize
		if end > len(matched) {
			end = len(matched)
		}
		if start < len(matched) {
			pageItems = matched[start:end]
		}
	}

	body := protocol.EncodeDMarketGoodsListResponse(true, protocol.DMarketGoodsListResponse{
		Result:      0,
		ListType:    listType,
		Items:       pageItems,
		TotalCount:  totalCount,
		CurrentPage: page,
	})
	return []outboundPacket{
		{Name: "dmarket_goods_list", Kind: 1, ID: protocol.CmdDMarketGoodsList, Payload: body},
	}, nil
}

type dmarketParsedReqItem struct {
	BagSlot  uint16
	PartSlot uint32
	ItemID   uint32
	HasBag   bool
}

func parseDMarketProcItems(req protocol.DMarketGoodsProcRequest) []dmarketParsedReqItem {
	var out []dmarketParsedReqItem
	for i, e := range req.Items {
		// Real DFO.exe Register (0x10c8239): f1=bagSlot, f2=partSlot(0..8), f3=avatarItemID.
		if e.CountOrFlag > 1000 {
			out = append(out, dmarketParsedReqItem{
				BagSlot:  uint16(e.SlotOrIndex),
				PartSlot: e.ItemID,
				ItemID:   e.CountOrFlag,
				HasBag:   true,
			})
			continue
		}
		// Legacy / synthetic layout: f1=partSlot, f2=avatarItemID.
		itemID := e.ItemID
		partSlot := e.SlotOrIndex
		if itemID == 0 && partSlot > 1000 {
			itemID = partSlot
			partSlot = uint32(i)
		}
		if itemID == 0 {
			continue
		}
		out = append(out, dmarketParsedReqItem{
			PartSlot: partSlot,
			ItemID:   itemID,
		})
	}
	return out
}

func bagEquipmentToDMarketEmblems(eq inventory.BagEquipment) *protocol.DMarketEmblemInfo {
	if eq.EmblemSockets == nil {
		return nil
	}
	var colors []uint32
	var eids []uint32
	hasAny := false
	for _, s := range eq.EmblemSockets {
		if s.Color == 0 && s.Emblem == 0 {
			continue
		}
		colors = append(colors, uint32(s.Color))
		eids = append(eids, s.Emblem)
		if s.Emblem != 0 {
			hasAny = true
		}
	}
	if !hasAny && len(colors) == 0 {
		return nil
	}
	return &protocol.DMarketEmblemInfo{SocketColors: colors, EmblemIDs: eids}
}

func applyDMarketEmblemsToBagEq(eq *inventory.BagEquipment, info *protocol.DMarketEmblemInfo) {
	if eq == nil || info == nil || (len(info.SocketColors) == 0 && len(info.EmblemIDs) == 0) {
		return
	}
	sockets := inventory.DefaultAvatarEmblemSockets(eq.Template)
	n := len(info.SocketColors)
	if len(info.EmblemIDs) > n {
		n = len(info.EmblemIDs)
	}
	if n > protocol.AvatarEmblemSocketCount {
		n = protocol.AvatarEmblemSocketCount
	}
	for i := 0; i < n; i++ {
		if i < len(info.SocketColors) && info.SocketColors[i] != 0 {
			sockets[i].Color = uint16(info.SocketColors[i])
		}
		if i < len(info.EmblemIDs) {
			sockets[i].Emblem = info.EmblemIDs[i]
		}
	}
	eq.EmblemSockets = &sockets
}

func (w *worldSession) dmarketItemsFromRequestOrWorn(req protocol.DMarketGoodsProcRequest) ([]protocol.DMarketAvatarItem, []dmarketParsedReqItem) {
	parsed := parseDMarketProcItems(req)
	if len(parsed) > 0 {
		items := make([]protocol.DMarketAvatarItem, 0, len(parsed))
		for _, pe := range parsed {
			items = append(items, protocol.DMarketAvatarItem{
				ItemID:        pe.ItemID,
				SlotOrCloneID: pe.PartSlot,
			})
		}
		return items, parsed
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		return nil, nil
	}
	var items []protocol.DMarketAvatarItem
	for _, av := range bag.WornAvatars {
		if av.Template == 0 {
			continue
		}
		items = append(items, protocol.DMarketAvatarItem{
			ItemID:        av.Template,
			SlotOrCloneID: uint32(av.Slot),
			Emblems:       bagEquipmentToDMarketEmblems(av),
		})
	}
	if len(items) == 0 {
		for _, av := range bag.Avatars {
			if av.Template == 0 {
				continue
			}
			items = append(items, protocol.DMarketAvatarItem{
				ItemID:        av.Template,
				SlotOrCloneID: uint32(av.Slot % 9),
				Emblems:       bagEquipmentToDMarketEmblems(av),
			})
			if len(items) >= 8 {
				break
			}
		}
	}
	return items, nil
}

func (w *worldSession) roleJobAndGrow() (uint32, uint32) {
	var st character.State
	if err := json.Unmarshal(w.role.State, &st); err == nil {
		return uint32(w.role.Profession), uint32(st.Advancement)
	}
	return uint32(w.role.Profession), 0
}

func (w *worldSession) handleDMarketGoodsProc(ctx context.Context, p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeDMarketGoodsProcRequest(p)
	if err != nil {
		return nil, err
	}
	s := globalDMarket()
	nowSec := uint32(time.Now().Unix())

	// Wishlist add/remove (MarketType == 6)
	if req.MarketType == protocol.DMarketMarketWishlist {
		s.mu.Lock()
		if s.wishlist[w.role.ID] == nil {
			s.wishlist[w.role.ID] = make(map[uint32]bool)
		}
		if req.ProcType == protocol.DMarketProcCancel {
			delete(s.wishlist[w.role.ID], req.GoodsID)
		} else {
			s.wishlist[w.role.ID][req.GoodsID] = true
		}
		wish := s.wishlistIDsLocked(w.role.ID)
		ver, st, snap := s.snapshotPersistedLocked()
		s.mu.Unlock()
		s.writePersisted(ver, st, snap)

		return []outboundPacket{
			{
				Name: "dmarket_goods_proc_wishlist",
				Kind: 1,
				ID:   protocol.CmdDMarketGoodsProc,
				Payload: protocol.EncodeDMarketGoodsProcResponse(true, protocol.DMarketGoodsProcResponse{
					Result:     0,
					ProcType:   req.ProcType,
					GoodsID:    req.GoodsID,
					MarketType: req.MarketType,
				}),
			},
			{
				Name:    "dmarket_interest_list_sync",
				Kind:    0,
				ID:      protocol.NotiDMarketInterestList,
				Payload: protocol.EncodeDMarketInterestListNoti(wish),
			},
		}, nil
	}

	// Register new listing in Avatar Market (1) or Fashion Hall (2)
	if req.ProcType == protocol.DMarketProcRegister && (req.MarketType == protocol.DMarketMarketAvatar || req.MarketType == protocol.DMarketMarketHall) {
		s.mu.Lock()
		var userRegCnt uint32
		for _, l := range s.listings {
			if !l.AISeeded && l.Data.SellerCharacID == uint32(w.role.ID) {
				userRegCnt++
			}
		}
		s.mu.Unlock()
		if userRegCnt >= dmarketMaxRegPerUser {
			return []outboundPacket{
				{
					Name: "dmarket_goods_proc_reg_limit",
					Kind: 1,
					ID:   protocol.CmdDMarketGoodsProc,
					Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
						Result:     2,
						ProcType:   req.ProcType,
						MarketType: req.MarketType,
					}),
				},
			}, nil
		}

		items, parsed := w.dmarketItemsFromRequestOrWorn(req)
		if len(items) == 0 {
			return []outboundPacket{
				{
					Name: "dmarket_goods_proc_reg_fail",
					Kind: 1,
					ID:   protocol.CmdDMarketGoodsProc,
					Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
						Result:     1,
						ProcType:   req.ProcType,
						MarketType: req.MarketType,
					}),
				},
			}, nil
		}

		// Escrow Space 1 avatars when registering to Avatar Market with real bag slots.
		// Fail closed if escrow does not take every requested slot so items are never duplicated.
		var escrowed []inventory.BagEquipment
		var removedSlots []uint16
		if req.MarketType == protocol.DMarketMarketAvatar && len(parsed) > 0 {
			wantBySlot := make(map[uint16]uint32, len(parsed))
			for _, pe := range parsed {
				if pe.HasBag && pe.ItemID != 0 {
					wantBySlot[pe.BagSlot] = pe.ItemID
				}
			}
			if len(wantBySlot) > 0 {
				if w.characters == nil || w.characters.Store == nil {
					return []outboundPacket{
						{
							Name: "dmarket_goods_proc_escrow_nostore",
							Kind: 1,
							ID:   protocol.CmdDMarketGoodsProc,
							Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
								Result:     1,
								ProcType:   req.ProcType,
								MarketType: req.MarketType,
							}),
						},
					}, nil
				}
				evKey := fmt.Sprintf("dmarket-escrow:%d:%d", w.role.ID, time.Now().UnixNano())
				saved, _, applied, eerr := w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, evKey, "us100-dmarket-escrow-v1", func(current storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
					bag, berr := inventory.ReadBag(current.State)
					if berr != nil {
						return nil, nil, nil, berr
					}
					kept := make([]inventory.BagEquipment, 0, len(bag.Avatars))
					var taken []inventory.BagEquipment
					var rm []uint16
					for _, av := range bag.Avatars {
						if wantID, ok := wantBySlot[av.Slot]; ok && av.Template == wantID {
							taken = append(taken, av)
							rm = append(rm, av.Slot)
							continue
						}
						kept = append(kept, av)
					}
					if len(taken) != len(wantBySlot) {
						return nil, nil, nil, fmt.Errorf("escrow mismatch: matched %d/%d space 1 avatars", len(taken), len(wantBySlot))
					}
					bag.Avatars = kept
					nextState, serr := inventory.SaveBag(current.State, bag)
					if serr != nil {
						return nil, nil, nil, serr
					}
					escrowed = taken
					removedSlots = rm
					recJSON, _ := json.Marshal(map[string]any{"escrowed": len(taken)})
					return nextState, recJSON, nil, nil
				})
				if eerr != nil || !applied || len(escrowed) != len(wantBySlot) {
					return []outboundPacket{
						{
							Name: "dmarket_goods_proc_escrow_fail",
							Kind: 1,
							ID:   protocol.CmdDMarketGoodsProc,
							Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
								Result:     1,
								ProcType:   req.ProcType,
								MarketType: req.MarketType,
							}),
						},
					}, nil
				}
				saved.WireID = w.role.WireID
				w.role = saved
				byTmpl := make(map[uint32]inventory.BagEquipment, len(escrowed))
				for _, eq := range escrowed {
					byTmpl[eq.Template] = eq
				}
				for i := range items {
					if eq, ok := byTmpl[items[i].ItemID]; ok {
						items[i].Emblems = bagEquipmentToDMarketEmblems(eq)
					}
				}
			}
		}

		job, grow := w.roleJobAndGrow()
		if req.Job > 0 && req.Job <= 15 {
			job = req.Job
		}
		if req.GrowType > 0 {
			grow = req.GrowType
		}
		title := strings.TrimSpace(req.Title)
		if title == "" {
			title = w.role.Name + " Look"
		}
		price := req.Price
		if req.MarketType == protocol.DMarketMarketAvatar && price == 0 {
			price = 1000000
		}
		cls := classifyDMarketOutfit(job, items)
		emblemGrade := computeDMarketEmblemGrade(items)
		if emblemGrade == 0 && req.Grade > 0 {
			emblemGrade = req.Grade
		}

		s.mu.Lock()
		gid := s.nextGoodsID
		s.nextGoodsID++
		rec := &dmarketListing{
			MarketType:      req.MarketType,
			AISeeded:        false,
			Prof:            job,
			GrowType:        grow,
			OutfitKind:      cls.OutfitKind,
			Rarity:          cls.Rarity,
			ShowWindowID:    cls.ShowWindowID,
			TitleID:         cls.TitleID,
			AltTitleIDs:     cls.AltTitleIDs,
			SellerAccountID: w.account,
			Escrowed:        escrowed,
			Data: protocol.DMarketReturnData{
				GoodsID:        gid,
				SellerCharacID: uint32(w.role.ID),
				SellerName:     w.role.Name,
				CategoryTag:    req.ValF7,
				ThemeTag:       req.ValF8,
				Price:          price,
				ExpireTime:     nowSec + dmarketListingTTLSec,
				LikeCount:      0,
				RegTime:        nowSec,
				EmblemGrade:    emblemGrade,
				Items:          items,
				TitleID:        cls.TitleID,
				Title:          title,
				Job:            job,
				State:          1,
				LastUpdateTime: nowSec,
			},
		}
		s.listings = append(s.listings, rec)
		s.byID[gid] = rec
		h1, h2 := s.userRegHashesLocked(w.role.ID)
		dp := s.dpAvatarsLocked(10, false)
		top := s.dpAvatarsLocked(3, true)
		ver, st, snap := s.snapshotPersistedLocked()
		s.mu.Unlock()
		s.writePersisted(ver, st, snap)

		out := []outboundPacket{
			{
				Name: "dmarket_goods_proc_register",
				Kind: 1,
				ID:   protocol.CmdDMarketGoodsProc,
				Payload: protocol.EncodeDMarketGoodsProcResponse(true, protocol.DMarketGoodsProcResponse{
					Result:      0,
					ProcType:    protocol.DMarketProcRegister,
					GoodsID:     gid,
					MarketType:  req.MarketType,
					PriceOrGold: price,
				}),
			},
			{
				Name:    "dmarket_reg_item_hash_sync",
				Kind:    0,
				ID:      protocol.NotiDMarketRegItemHash,
				Payload: protocol.EncodeDMarketRegItemHashNoti(uint32(len(h1)), uint32(len(h2)), 0, 0, h1, h2),
			},
		}
		if len(removedSlots) > 0 {
			rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(removedSlots))
			for _, sl := range removedSlots {
				rows = append(rows, protocol.OrdinaryItem(sl, 0, 0))
			}
			if clrUpd, cerr := protocol.US224InventorySpaceUpdate(1, rows); cerr == nil {
				out = append(out, outboundPacket{Name: "dmarket_reg_escrow_clear", Kind: 0, ID: 14, Payload: clrUpd})
			}
		}
		if req.MarketType == protocol.DMarketMarketHall {
			out = append(out,
				outboundPacket{Name: "dmarket_dp_avatars_sync", Kind: 0, ID: protocol.NotiDMarketDPAvatar, Payload: protocol.EncodeDMarketDPAvatarNoti(dp)},
				outboundPacket{Name: "dmarket_weekly_rank_top_sync", Kind: 0, ID: protocol.NotiDMarketWeeklyRankTop, Payload: protocol.EncodeDMarketWeeklyRankTopNoti(top)},
			)
		}
		return out, nil
	}

	// Cancel / remove player's listing
	if req.ProcType == protocol.DMarketProcCancel && (req.MarketType == protocol.DMarketMarketAvatar || req.MarketType == protocol.DMarketMarketHall) {
		s.mu.Lock()
		rec, exists := s.byID[req.GoodsID]
		var escrowed []inventory.BagEquipment
		var dp []protocol.DMarketDPAvatar
		var top []protocol.DMarketDPAvatar
		var marketType uint32
		removed := false
		if exists && !rec.AISeeded && !rec.purchasing && rec.Data.SellerCharacID == uint32(w.role.ID) {
			marketType = rec.MarketType
			escrowed = append([]inventory.BagEquipment(nil), rec.Escrowed...)
			delete(s.byID, req.GoodsID)
			for i, l := range s.listings {
				if l.Data.GoodsID == req.GoodsID {
					s.listings = append(s.listings[:i], s.listings[i+1:]...)
					break
				}
			}
			removed = true
		}
		h1, h2 := s.userRegHashesLocked(w.role.ID)
		var ver uint64
		var st *storage.Store
		var snap dmarketPersistedState
		if removed {
			if marketType == protocol.DMarketMarketHall {
				dp = s.dpAvatarsLocked(10, false)
				top = s.dpAvatarsLocked(3, true)
			}
			ver, st, snap = s.snapshotPersistedLocked()
		}
		s.mu.Unlock()
		if removed {
			s.writePersisted(ver, st, snap)
		}

		if !removed {
			return []outboundPacket{
				{
					Name: "dmarket_goods_proc_cancel_fail",
					Kind: 1,
					ID:   protocol.CmdDMarketGoodsProc,
					Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
						Result:     1,
						ProcType:   protocol.DMarketProcCancel,
						GoodsID:    req.GoodsID,
						MarketType: req.MarketType,
					}),
				},
			}, nil
		}
		out := []outboundPacket{
			{
				Name: "dmarket_goods_proc_cancel",
				Kind: 1,
				ID:   protocol.CmdDMarketGoodsProc,
				Payload: protocol.EncodeDMarketGoodsProcResponse(true, protocol.DMarketGoodsProcResponse{
					Result:     0,
					ProcType:   protocol.DMarketProcCancel,
					GoodsID:    req.GoodsID,
					MarketType: req.MarketType,
				}),
			},
			{
				Name:    "dmarket_reg_item_hash_sync",
				Kind:    0,
				ID:      protocol.NotiDMarketRegItemHash,
				Payload: protocol.EncodeDMarketRegItemHashNoti(uint32(len(h1)), uint32(len(h2)), 0, 0, h1, h2),
			},
		}
		if marketType == protocol.DMarketMarketHall {
			out = append(out,
				outboundPacket{Name: "dmarket_dp_avatars_sync", Kind: 0, ID: protocol.NotiDMarketDPAvatar, Payload: protocol.EncodeDMarketDPAvatarNoti(dp)},
				outboundPacket{Name: "dmarket_weekly_rank_top_sync", Kind: 0, ID: protocol.NotiDMarketWeeklyRankTop, Payload: protocol.EncodeDMarketWeeklyRankTopNoti(top)},
			)
		}
		if len(escrowed) > 0 && w.characters != nil && w.characters.Store != nil {
			ids := make([]uint32, 0, len(escrowed))
			for _, eq := range escrowed {
				ids = append(ids, eq.Template)
			}
			var restoredSlots []uint16
			evKey := fmt.Sprintf("dmarket-cancel:%d:%d:%d", w.role.ID, req.GoodsID, time.Now().UnixNano())
			saved, _, applied, rerr := w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, evKey, "us100-dmarket-cancel-v1", func(current storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
				bag, berr := inventory.ReadBag(current.State)
				if berr != nil {
					return nil, nil, nil, berr
				}
				bag, slots, berr := bag.AddAvatars(ids)
				if berr != nil {
					return nil, nil, nil, berr
				}
				slotIdx := make(map[uint16]int, len(slots))
				for i, sl := range slots {
					slotIdx[sl] = i
				}
				for i := range bag.Avatars {
					if idx, ok := slotIdx[bag.Avatars[i].Slot]; ok && idx < len(escrowed) && escrowed[idx].EmblemSockets != nil {
						copied := *escrowed[idx].EmblemSockets
						bag.Avatars[i].EmblemSockets = &copied
					}
				}
				nextState, serr := inventory.SaveBag(current.State, bag)
				if serr != nil {
					return nil, nil, nil, serr
				}
				restoredSlots = slots
				recJSON, _ := json.Marshal(map[string]any{"restored": len(slots)})
				return nextState, recJSON, nil, nil
			})
			if rerr == nil && applied {
				saved.WireID = w.role.WireID
				w.role = saved
				if afterBag, berr := inventory.ReadBag(saved.State); berr == nil {
					slotSet := make(map[uint16]bool, len(restoredSlots))
					for _, sl := range restoredSlots {
						slotSet[sl] = true
					}
					var avRows [][protocol.CurrentItemRecordSize]byte
					for _, av := range afterBag.Avatars {
						if slotSet[av.Slot] {
							avRows = append(avRows, inventory.EquipmentRow(av))
						}
					}
					if len(avRows) > 0 {
						if avUpd, aerr := protocol.US224InventorySpaceUpdateWithEmblems(1, avRows, afterBag.AvatarEmblemMap()); aerr == nil {
							out = append(out, outboundPacket{Name: "dmarket_cancel_avatar_restore", Kind: 0, ID: 14, Payload: avUpd})
						}
					}
				}
			}
		}
		return out, nil
	}

	// Buy outfit from Avatar Market (ProcType == 1)
	if req.ProcType == protocol.DMarketProcBuy {
		s.mu.Lock()
		rec, exists := s.byID[req.GoodsID]
		if !exists || rec == nil || rec.purchasing || rec.Data.State != 1 || rec.MarketType != protocol.DMarketMarketAvatar {
			s.mu.Unlock()
			return []outboundPacket{
				{
					Name: "dmarket_goods_proc_buy_fail",
					Kind: 1,
					ID:   protocol.CmdDMarketGoodsProc,
					Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
						Result:     1,
						ProcType:   protocol.DMarketProcBuy,
						GoodsID:    req.GoodsID,
						MarketType: protocol.DMarketMarketAvatar,
					}),
				},
			}, nil
		}
		if !rec.AISeeded && rec.Data.SellerCharacID == uint32(w.role.ID) {
			s.mu.Unlock()
			return []outboundPacket{
				{
					Name: "dmarket_goods_proc_buy_self_refused",
					Kind: 1,
					ID:   protocol.CmdDMarketGoodsProc,
					Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
						Result:     3,
						ProcType:   protocol.DMarketProcBuy,
						GoodsID:    req.GoodsID,
						MarketType: protocol.DMarketMarketAvatar,
					}),
				},
			}, nil
		}
		rec.purchasing = true
		snapshot := *cloneDMarketListing(rec)
		target := snapshot.Data
		isAI := snapshot.AISeeded
		sellerAcct := snapshot.SellerAccountID
		s.mu.Unlock()

		releaseLock := func() {
			s.mu.Lock()
			if cur, ok := s.byID[req.GoodsID]; ok && cur == rec {
				cur.purchasing = false
			}
			s.mu.Unlock()
		}

		if len(target.Items) == 0 || w.characters == nil || w.characters.Store == nil {
			releaseLock()
			return []outboundPacket{
				{
					Name: "dmarket_goods_proc_buy_fail",
					Kind: 1,
					ID:   protocol.CmdDMarketGoodsProc,
					Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
						Result:     1,
						ProcType:   protocol.DMarketProcBuy,
						GoodsID:    req.GoodsID,
						MarketType: protocol.DMarketMarketAvatar,
					}),
				},
			}, nil
		}

		avatarIDs := make([]uint32, 0, len(target.Items))
		avatarEmblems := make([]*protocol.DMarketEmblemInfo, 0, len(target.Items))
		for _, it := range target.Items {
			if it.ItemID != 0 {
				avatarIDs = append(avatarIDs, it.ItemID)
				avatarEmblems = append(avatarEmblems, it.Emblems)
			}
		}
		if len(avatarIDs) == 0 {
			releaseLock()
			return []outboundPacket{
				{
					Name: "dmarket_goods_proc_buy_empty",
					Kind: 1,
					ID:   protocol.CmdDMarketGoodsProc,
					Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
						Result:     1,
						ProcType:   protocol.DMarketProcBuy,
						GoodsID:    req.GoodsID,
						MarketType: protocol.DMarketMarketAvatar,
					}),
				},
			}, nil
		}

		var afterGold uint32
		var addedSlots []uint16
		eventKey := fmt.Sprintf("dmarket-buy:%d:%d:%d", w.role.ID, req.GoodsID, time.Now().UnixNano())
		saved, _, applied, err := w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-dmarket-buy-v1", func(current storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
			bag, berr := inventory.ReadBag(current.State)
			if berr != nil {
				return nil, nil, nil, berr
			}
			if bag.Gold < target.Price {
				return nil, nil, nil, fmt.Errorf("insufficient gold: have %d need %d", bag.Gold, target.Price)
			}
			bag.Gold -= target.Price
			var slots []uint16
			bag, slots, berr = bag.AddAvatars(avatarIDs)
			if berr != nil {
				return nil, nil, nil, berr
			}
			slotIdx := make(map[uint16]int, len(slots))
			for i, sl := range slots {
				slotIdx[sl] = i
			}
			for i := range bag.Avatars {
				if idx, ok := slotIdx[bag.Avatars[i].Slot]; ok && idx < len(avatarEmblems) && avatarEmblems[idx] != nil {
					applyDMarketEmblemsToBagEq(&bag.Avatars[i], avatarEmblems[idx])
				}
			}
			nextState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, nil, serr
			}
			afterGold = bag.Gold
			addedSlots = slots
			recJSON, _ := json.Marshal(map[string]any{"goods_id": req.GoodsID, "price": target.Price, "items": len(avatarIDs)})
			return nextState, recJSON, nil, nil
		})
		if err != nil || !applied {
			releaseLock()
			return []outboundPacket{
				{
					Name: "dmarket_goods_proc_buy_refused",
					Kind: 1,
					ID:   protocol.CmdDMarketGoodsProc,
					Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
						Result:     2,
						ProcType:   protocol.DMarketProcBuy,
						GoodsID:    req.GoodsID,
						MarketType: protocol.DMarketMarketAvatar,
					}),
				},
			}, nil
		}

		saved.WireID = w.role.WireID
		w.role = saved

		// Record completed trade in 市价 (salesHistory) and persist atomically.
		s.mu.Lock()
		rec.purchasing = false
		snapshot.Data.State = 2
		snapshot.Data.SaleOrTradeTime = nowSec
		snapshot.Data.LastUpdateTime = nowSec
		s.appendSaleHistoryLocked(&snapshot)
		delete(s.byID, req.GoodsID)
		for i, l := range s.listings {
			if l.Data.GoodsID == req.GoodsID {
				s.listings = append(s.listings[:i], s.listings[i+1:]...)
				break
			}
		}
		ver, st, snap := s.snapshotPersistedLocked()
		s.mu.Unlock()
		s.writePersisted(ver, st, snap)

		// Pay another player seller via mailbox (95% proceeds).
		if !isAI && sellerAcct > 0 && target.SellerCharacID != uint32(w.role.ID) {
			fee := uint64(target.Price) * dmarketAISellerFeeBps / 10000
			payout := uint32(uint64(target.Price) - fee)
			if payout > 0 {
				if derr := w.characters.Store.DeliverDMarketGoldMail(ctx, sellerAcct, int64(target.SellerCharacID), payout); derr == nil && w.worldHub() != nil {
					w.worldHub().NotifyNewMail(int64(target.SellerCharacID), 1)
				}
			}
		}

		out := []outboundPacket{
			{
				Name: "dmarket_goods_proc_buy",
				Kind: 1,
				ID:   protocol.CmdDMarketGoodsProc,
				Payload: protocol.EncodeDMarketGoodsProcResponse(true, protocol.DMarketGoodsProcResponse{
					Result:      0,
					ProcType:    protocol.DMarketProcBuy,
					GoodsID:     req.GoodsID,
					MarketType:  protocol.DMarketMarketAvatar,
					PriceOrGold: target.Price,
				}),
			},
		}
		if goldUpd, gerr := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{
			protocol.OrdinaryItem(inventory.GoldSlot, inventory.GoldTemplate, afterGold),
		}); gerr == nil {
			out = append(out, outboundPacket{Name: "dmarket_buy_gold_sync", Kind: 0, ID: 14, Payload: goldUpd})
		}
		if afterBag, berr := inventory.ReadBag(saved.State); berr == nil {
			slotSet := make(map[uint16]bool, len(addedSlots))
			for _, sl := range addedSlots {
				slotSet[sl] = true
			}
			var avRows [][protocol.CurrentItemRecordSize]byte
			for _, av := range afterBag.Avatars {
				if slotSet[av.Slot] {
					avRows = append(avRows, inventory.EquipmentRow(av))
				}
			}
			if len(avRows) > 0 {
				if avUpd, aerr := protocol.US224InventorySpaceUpdateWithEmblems(1, avRows, afterBag.AvatarEmblemMap()); aerr == nil {
					out = append(out, outboundPacket{Name: "dmarket_buy_avatar_sync", Kind: 0, ID: 14, Payload: avUpd})
				}
			}
		}
		return out, nil
	}

	// Extend / re-register player's listing (ProcType == 4)
	if req.ProcType == protocol.DMarketProcExtend && (req.MarketType == protocol.DMarketMarketAvatar || req.MarketType == protocol.DMarketMarketHall) {
		s.mu.Lock()
		rec, exists := s.byID[req.GoodsID]
		var expireTime, lastUpdate uint32
		extended := false
		if exists && !rec.AISeeded && !rec.purchasing && rec.Data.SellerCharacID == uint32(w.role.ID) {
			rec.Data.ExpireTime = nowSec + dmarketListingTTLSec
			rec.Data.LastUpdateTime = nowSec
			if req.Price > 0 {
				rec.Data.Price = req.Price
			}
			expireTime = rec.Data.ExpireTime
			lastUpdate = rec.Data.LastUpdateTime
			extended = true
		}
		var ver uint64
		var st *storage.Store
		var snap dmarketPersistedState
		if extended {
			ver, st, snap = s.snapshotPersistedLocked()
		}
		s.mu.Unlock()
		if extended {
			s.writePersisted(ver, st, snap)
		}
		if !extended {
			return []outboundPacket{
				{
					Name: "dmarket_goods_proc_extend_fail",
					Kind: 1,
					ID:   protocol.CmdDMarketGoodsProc,
					Payload: protocol.EncodeDMarketGoodsProcResponse(false, protocol.DMarketGoodsProcResponse{
						Result:     1,
						ProcType:   protocol.DMarketProcExtend,
						GoodsID:    req.GoodsID,
						MarketType: req.MarketType,
					}),
				},
			}, nil
		}
		return []outboundPacket{
			{
				Name: "dmarket_goods_proc_extend",
				Kind: 1,
				ID:   protocol.CmdDMarketGoodsProc,
				Payload: protocol.EncodeDMarketGoodsProcResponse(true, protocol.DMarketGoodsProcResponse{
					Result:      0,
					ProcType:    protocol.DMarketProcExtend,
					GoodsID:     req.GoodsID,
					MarketType:  req.MarketType,
					PriceOrGold: expireTime,
					FeeOrCount:  lastUpdate,
				}),
			},
		}, nil
	}

	return []outboundPacket{
		{
			Name: "dmarket_goods_proc_ack",
			Kind: 1,
			ID:   protocol.CmdDMarketGoodsProc,
			Payload: protocol.EncodeDMarketGoodsProcResponse(true, protocol.DMarketGoodsProcResponse{
				Result:     0,
				ProcType:   req.ProcType,
				GoodsID:    req.GoodsID,
				MarketType: req.MarketType,
			}),
		},
	}, nil
}

func (w *worldSession) handleDMarketGiveLike(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeDMarketGiveLikeRequest(p)
	if err != nil {
		return nil, err
	}
	s := globalDMarket()
	s.mu.Lock()
	rec, exists := s.byID[req.GoodsID]
	if !exists {
		s.mu.Unlock()
		return []outboundPacket{
			{Name: "dmarket_give_like_fail", Kind: 1, ID: protocol.CmdDMarketGiveLike, Payload: protocol.EncodeDMarketGiveLikeResponse(false, req.GoodsID, 0)},
		}, nil
	}
	if s.likes[w.role.ID] == nil {
		s.likes[w.role.ID] = make(map[uint32]bool)
	}
	if req.Action == protocol.DMarketLikeActionClear {
		if s.likes[w.role.ID][req.GoodsID] {
			delete(s.likes[w.role.ID], req.GoodsID)
			if rec.Data.LikeCount > 0 {
				rec.Data.LikeCount--
			}
		}
	} else {
		if !s.likes[w.role.ID][req.GoodsID] {
			s.likes[w.role.ID][req.GoodsID] = true
			rec.Data.LikeCount++
		}
	}
	newLikes := rec.Data.LikeCount
	top := s.dpAvatarsLocked(3, true)
	ver, st, snap := s.snapshotPersistedLocked()
	s.mu.Unlock()
	s.writePersisted(ver, st, snap)

	return []outboundPacket{
		{Name: "dmarket_give_like", Kind: 1, ID: protocol.CmdDMarketGiveLike, Payload: protocol.EncodeDMarketGiveLikeResponse(true, req.GoodsID, newLikes)},
		{Name: "dmarket_weekly_rank_top_sync", Kind: 0, ID: protocol.NotiDMarketWeeklyRankTop, Payload: protocol.EncodeDMarketWeeklyRankTopNoti(top)},
	}, nil
}

func (w *worldSession) handleDMarketCheckRegCnt(_ []byte) ([]outboundPacket, error) {
	s := globalDMarket()
	s.mu.Lock()
	var cnt uint32
	for _, l := range s.listings {
		if !l.AISeeded && l.Data.SellerCharacID == uint32(w.role.ID) {
			cnt++
		}
	}
	s.mu.Unlock()
	return []outboundPacket{
		{Name: "dmarket_check_reg_cnt", Kind: 1, ID: protocol.CmdDMarketCheckRegCnt, Payload: protocol.EncodeDMarketCheckRegCntResponse(true, cnt, dmarketMaxRegPerUser)},
	}, nil
}

func (w *worldSession) handleDMarketFindData(p []byte) ([]outboundPacket, error) {
	req, err := protocol.DecodeDMarketFindDataRequest(p)
	if err != nil {
		return nil, err
	}
	listType := req.ListType
	if listType == 0 || listType > 8 {
		listType = 7
	}
	s := globalDMarket()
	s.mu.Lock()
	pairs := make([]protocol.DMarketFindDataPair, 0, len(req.GoodsIDs))
	if listType == 4 {
		// ShowWindow / 装扮图鉴: return active Avatar Market listing count per official ShowWindowID.
		counts := make(map[uint32]uint32, len(req.GoodsIDs))
		for _, gid := range req.GoodsIDs {
			counts[gid] = 0
		}
		for _, l := range s.listings {
			if l.MarketType == protocol.DMarketMarketAvatar && l.Data.State == 1 && l.OutfitKind == 2 {
				if _, want := counts[l.ShowWindowID]; want {
					counts[l.ShowWindowID]++
				}
			}
		}
		for _, gid := range req.GoodsIDs {
			pairs = append(pairs, protocol.DMarketFindDataPair{GoodsID: gid, LikeCount: counts[gid]})
		}
	} else {
		for _, gid := range req.GoodsIDs {
			var likes uint32
			if rec, ok := s.byID[gid]; ok {
				likes = rec.Data.LikeCount
			}
			pairs = append(pairs, protocol.DMarketFindDataPair{GoodsID: gid, LikeCount: likes})
		}
	}
	s.mu.Unlock()
	return []outboundPacket{
		{Name: "dmarket_find_data", Kind: 1, ID: protocol.CmdDMarketFindData, Payload: protocol.EncodeDMarketFindDataResponse(true, listType, pairs)},
	}, nil
}
