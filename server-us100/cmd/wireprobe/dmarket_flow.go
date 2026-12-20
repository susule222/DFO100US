package main

import (
	"context"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	dmarketPageSize      = 8
	dmarketMaxRegPerUser = 10
)

type dmarketListing struct {
	Data       protocol.DMarketReturnData
	MarketType uint32 // 1 = Avatar Market, 2 = Fashion Hall Showcase
	AISeeded   bool
}

type dmarketStore struct {
	mu          sync.Mutex
	nextGoodsID uint32
	listings    []*dmarketListing
	byID        map[uint32]*dmarketListing
	wishlist    map[int64]map[uint32]bool
	likes       map[int64]map[uint32]bool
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

var dmarketCuratedTitles = []string{
	"Arad Runway", "Crimson Velvet", "Silver Dawn", "Frost Elegance",
	"Shadow Noble", "Golden Crest", "West Coast Chic", "Hendon Vogue",
	"Moonlight Gala", "Celestial Silk", "Street Rebel", "Royal Guard",
	"Obsidian Flame", "Azure Breeze", "Starlight Look", "Vintage Classic",
}

func newDMarketStore(now time.Time) *dmarketStore {
	s := &dmarketStore{
		nextGoodsID: 10001,
		byID:        make(map[uint32]*dmarketListing, 96),
		wishlist:    make(map[int64]map[uint32]bool),
		likes:       make(map[int64]map[uint32]bool),
	}
	s.seedCuratedOutfits(now)
	return s
}

func (s *dmarketStore) seedCuratedOutfits(now time.Time) {
	cat := loadAILoadoutCatalog()
	if cat == nil || len(cat.Avatars) == 0 {
		return
	}
	rng := rand.New(rand.NewSource(20261219))
	aiNames := generateRandomAINames(20261219, 96)
	nameIdx := 0
	nextName := func() string {
		if len(aiNames) == 0 {
			return "AradStylist"
		}
		n := aiNames[nameIdx%len(aiNames)]
		nameIdx++
		return n
	}

	profs := make([]int, 0, len(cat.Avatars))
	for k := range cat.Avatars {
		if p, err := strconv.Atoi(k); err == nil && p >= 0 && p <= 15 {
			profs = append(profs, p)
		}
	}
	sort.Ints(profs)

	nowSec := uint32(now.Unix())
	titleIdx := 0

	buildItems := func(slotMap map[string]uint32) []protocol.DMarketAvatarItem {
		type kv struct {
			slot uint32
			id   uint32
		}
		var pairs []kv
		for sk, aid := range slotMap {
			if sl, err := strconv.Atoi(sk); err == nil && sl >= 0 && sl <= 8 && aid != 0 {
				pairs = append(pairs, kv{slot: uint32(sl), id: aid})
			}
		}
		sort.Slice(pairs, func(i, j int) bool { return pairs[i].slot < pairs[j].slot })
		out := make([]protocol.DMarketAvatarItem, 0, len(pairs))
		for _, p := range pairs {
			out = append(out, protocol.DMarketAvatarItem{
				ItemID:        p.id,
				SlotOrCloneID: p.slot,
			})
		}
		return out
	}

	for _, prof := range profs {
		avProf := cat.Avatars[strconv.Itoa(prof)]
		// Build up to 3 outfits per profession: full sets first, then styled singles mix.
		var outfitMaps []map[string]uint32
		for i := 0; i < len(avProf.Sets) && len(outfitMaps) < 2; i++ {
			if len(avProf.Sets[i]) >= 4 {
				outfitMaps = append(outfitMaps, avProf.Sets[i])
			}
		}
		if len(avProf.Singles) > 0 && len(outfitMaps) < 3 {
			mix := make(map[string]uint32, 9)
			for sl := 0; sl <= 8; sl++ {
				if pool := avProf.Singles[strconv.Itoa(sl)]; len(pool) > 0 {
					mix[strconv.Itoa(sl)] = pool[rng.Intn(len(pool))]
				}
			}
			if len(mix) >= 3 {
				outfitMaps = append(outfitMaps, mix)
			}
		}
		for idx, om := range outfitMaps {
			items := buildItems(om)
			if len(items) == 0 {
				continue
			}
			// Put first 2 outfits in Avatar Market (1), and mirror / place 3rd in Fashion Hall (2).
			markets := []uint32{protocol.DMarketMarketAvatar}
			if idx == 0 || idx == 2 {
				markets = append(markets, protocol.DMarketMarketHall)
			}
			for _, mkt := range markets {
				gid := s.nextGoodsID
				s.nextGoodsID++
				price := uint32(1500000 + rng.Intn(66)*100000)
				if mkt == protocol.DMarketMarketHall {
					price = 0
				}
				likes := uint32(15 + rng.Intn(306))
				grade := uint32(2)
				if idx%2 == 1 {
					grade = 3
				}
				regAge := uint32(600 + rng.Intn(86400*3))
				title := dmarketCuratedTitles[titleIdx%len(dmarketCuratedTitles)]
				titleIdx++
				rec := &dmarketListing{
					MarketType: mkt,
					AISeeded:   true,
					Data: protocol.DMarketReturnData{
						GoodsID:        gid,
						SellerCharacID: 900000 + gid,
						SellerName:     nextName(),
						Job:            uint32(prof),
						GrowType:       1,
						Price:          price,
						ExpireTime:     nowSec + 7*86400,
						LikeCount:      likes,
						RegTime:        nowSec - regAge,
						Grade:          grade,
						Items:          items,
						Title:          title,
						State:          1,
						LastUpdateTime: nowSec - regAge,
					},
				}
				s.listings = append(s.listings, rec)
				s.byID[gid] = rec
			}
		}
	}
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
			Job:         c.Data.Job,
			Name:        c.Data.SellerName,
			LikeOrPrice: val,
			RankOrSlot:  uint32(i + 1),
			GrowType:    c.Data.GrowType,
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

	for _, l := range s.listings {
		switch listType {
		case 1:
			if l.MarketType != protocol.DMarketMarketAvatar {
				continue
			}
		case 2, 8:
			if l.MarketType != protocol.DMarketMarketHall {
				continue
			}
		case 3, 5:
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

		// Apply browse/search filters for list queries.
		if listType == 1 || listType == 2 || listType == 8 {
			if req.Job > 0 && req.Job <= 15 && l.Data.Job != req.Job {
				continue
			}
			if req.PriceMin > 0 && l.Data.Price < req.PriceMin {
				continue
			}
			if req.PriceMax > 0 && l.Data.Price > req.PriceMax {
				continue
			}
			if req.Grade > 0 && (req.Grade <= 4 || req.Grade == 99) && l.Data.Grade != req.Grade {
				continue
			}
			if len(req.Grades) > 0 {
				okGrade := false
				for _, g := range req.Grades {
					if l.Data.Grade == g {
						okGrade = true
						break
					}
				}
				if !okGrade {
					continue
				}
			}
			slotFilterOK := true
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
					slotFilterOK = false
					break
				}
			}
			if !slotFilterOK {
				continue
			}
			if search != "" {
				if !strings.Contains(strings.ToLower(l.Data.Title), search) &&
					!strings.Contains(strings.ToLower(l.Data.SellerName), search) {
					continue
				}
			}
		}
		matched = append(matched, l.Data)
	}
	s.mu.Unlock()

	sort.Slice(matched, func(i, j int) bool {
		if listType == 2 || listType == 8 {
			if matched[i].LikeCount != matched[j].LikeCount {
				return matched[i].LikeCount > matched[j].LikeCount
			}
		}
		return matched[i].GoodsID > matched[j].GoodsID
	})

	totalPages := uint32(0)
	if len(matched) > 0 {
		totalPages = uint32((len(matched) + dmarketPageSize - 1) / dmarketPageSize)
	}
	page := req.Page
	if totalPages > 0 && page >= totalPages {
		page = totalPages - 1
	}
	var pageItems []protocol.DMarketReturnData
	if len(matched) > 0 {
		start := int(page) * dmarketPageSize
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
		TotalPages:  totalPages,
		CurrentPage: page,
	})
	return []outboundPacket{
		{Name: "dmarket_goods_list", Kind: 1, ID: protocol.CmdDMarketGoodsList, Payload: body},
	}, nil
}

func (w *worldSession) dmarketItemsFromRequestOrWorn(req protocol.DMarketGoodsProcRequest) []protocol.DMarketAvatarItem {
	var items []protocol.DMarketAvatarItem
	for i, e := range req.Items {
		itemID := e.ItemID
		slot := e.SlotOrIndex
		if itemID == 0 && slot > 1000 {
			itemID = slot
			slot = uint32(i)
		}
		if itemID == 0 {
			continue
		}
		items = append(items, protocol.DMarketAvatarItem{
			ItemID:        itemID,
			SlotOrCloneID: slot,
		})
	}
	if len(items) > 0 {
		return items
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		return nil
	}
	for _, av := range bag.WornAvatars {
		if av.Template == 0 {
			continue
		}
		items = append(items, protocol.DMarketAvatarItem{
			ItemID:        av.Template,
			SlotOrCloneID: uint32(av.Slot),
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
			})
			if len(items) >= 8 {
				break
			}
		}
	}
	return items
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
		s.mu.Unlock()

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
		items := w.dmarketItemsFromRequestOrWorn(req)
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
		grade := req.Grade
		if grade == 0 {
			grade = 2
		}

		s.mu.Lock()
		gid := s.nextGoodsID
		s.nextGoodsID++
		rec := &dmarketListing{
			MarketType: req.MarketType,
			AISeeded:   false,
			Data: protocol.DMarketReturnData{
				GoodsID:        gid,
				SellerCharacID: uint32(w.role.ID),
				SellerName:     w.role.Name,
				Job:            job,
				GrowType:       grow,
				Price:          price,
				ExpireTime:     nowSec + 7*86400,
				LikeCount:      0,
				RegTime:        nowSec,
				Grade:          grade,
				Items:          items,
				Title:          title,
				State:          1,
				LastUpdateTime: nowSec,
			},
		}
		s.listings = append(s.listings, rec)
		s.byID[gid] = rec
		h1, h2 := s.userRegHashesLocked(w.role.ID)
		dp := s.dpAvatarsLocked(10, false)
		top := s.dpAvatarsLocked(3, true)
		s.mu.Unlock()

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
		removed := false
		if exists && !rec.AISeeded && rec.Data.SellerCharacID == uint32(w.role.ID) {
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
		s.mu.Unlock()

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
		return []outboundPacket{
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
		}, nil
	}

	// Buy outfit from Avatar Market (ProcType == 4)
	if req.ProcType == protocol.DMarketProcBuy {
		s.mu.Lock()
		rec, exists := s.byID[req.GoodsID]
		var target protocol.DMarketReturnData
		var isAI bool
		if exists {
			target = rec.Data
			isAI = rec.AISeeded
		}
		s.mu.Unlock()

		if !exists || len(target.Items) == 0 || w.characters == nil || w.characters.Store == nil {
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
		for _, it := range target.Items {
			if it.ItemID != 0 {
				avatarIDs = append(avatarIDs, it.ItemID)
			}
		}
		if len(avatarIDs) == 0 {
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

		if !isAI {
			s.mu.Lock()
			delete(s.byID, req.GoodsID)
			for i, l := range s.listings {
				if l.Data.GoodsID == req.GoodsID {
					s.listings = append(s.listings[:i], s.listings[i+1:]...)
					break
				}
			}
			s.mu.Unlock()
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
	s.mu.Unlock()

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
	for _, gid := range req.GoodsIDs {
		var likes uint32
		if rec, ok := s.byID[gid]; ok {
			likes = rec.Data.LikeCount
		}
		pairs = append(pairs, protocol.DMarketFindDataPair{GoodsID: gid, LikeCount: likes})
	}
	s.mu.Unlock()
	return []outboundPacket{
		{Name: "dmarket_find_data", Kind: 1, ID: protocol.CmdDMarketFindData, Payload: protocol.EncodeDMarketFindDataResponse(true, listType, pairs)},
	}, nil
}
