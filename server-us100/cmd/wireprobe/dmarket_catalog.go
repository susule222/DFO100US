package main

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"sync"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
)

//go:embed dmarket_sets.json.gz
var dmarketSetsGZ []byte

type dmarketSetJSON struct {
	Sets []dmarketSetEntryJSON `json:"sets"`
}

type dmarketSetEntryJSON struct {
	Prof   uint32                 `json:"prof"`
	Group  uint32                 `json:"group"`
	SetIdx uint32                 `json:"set_idx"`
	ShowID uint32                 `json:"show_id"`
	Types  []dmarketSetTypeJSON   `json:"types"`
}

type dmarketSetTypeJSON struct {
	TypeIdx uint32      `json:"type_idx"`
	TitleID uint32      `json:"title_id"`
	Items   [][2]uint32 `json:"items"`
}

type dmarketOfficialVariant struct {
	Set     *dmarketOfficialSet
	TypeIdx uint32
	TitleID uint32
	Items   [][2]uint32
	ItemSet map[uint32]bool
}

type dmarketOfficialSet struct {
	Prof   uint32
	Group  uint32
	SetIdx uint32
	ShowID uint32
	IsRare bool
	Types  []*dmarketOfficialVariant
}

type dmarketSetCatalog struct {
	sets        []*dmarketOfficialSet
	byShowID    map[uint32]*dmarketOfficialSet
	byTitleID   map[uint32]*dmarketOfficialVariant
	byProf      map[uint32][]*dmarketOfficialSet
	rareItemIDs map[uint32]bool
	itemToSets  map[uint32][]*dmarketOfficialVariant
}

var (
	dmarketCatalogOnce   sync.Once
	dmarketCatalogCached *dmarketSetCatalog
)

func loadDMarketSetCatalog() *dmarketSetCatalog {
	dmarketCatalogOnce.Do(func() {
		cat := &dmarketSetCatalog{
			byShowID:    make(map[uint32]*dmarketOfficialSet, 800),
			byTitleID:   make(map[uint32]*dmarketOfficialVariant, 3000),
			byProf:      make(map[uint32][]*dmarketOfficialSet, 16),
			rareItemIDs: make(map[uint32]bool, 4096),
			itemToSets:  make(map[uint32][]*dmarketOfficialVariant, 16384),
		}
		if len(dmarketSetsGZ) == 0 {
			dmarketCatalogCached = cat
			return
		}
		zr, err := gzip.NewReader(bytes.NewReader(dmarketSetsGZ))
		if err != nil {
			dmarketCatalogCached = cat
			return
		}
		defer zr.Close()
		var raw dmarketSetJSON
		if err := json.NewDecoder(zr).Decode(&raw); err != nil {
			dmarketCatalogCached = cat
			return
		}
		for _, rs := range raw.Sets {
			s := &dmarketOfficialSet{
				Prof:   rs.Prof,
				Group:  rs.Group,
				SetIdx: rs.SetIdx,
				ShowID: rs.ShowID,
				IsRare: rs.Group == 3,
				Types:  make([]*dmarketOfficialVariant, 0, len(rs.Types)),
			}
			for _, rt := range rs.Types {
				v := &dmarketOfficialVariant{
					Set:     s,
					TypeIdx: rt.TypeIdx,
					TitleID: rt.TitleID,
					Items:   rt.Items,
					ItemSet: make(map[uint32]bool, len(rt.Items)),
				}
				for _, kv := range rt.Items {
					if kv[1] == 0 {
						continue
					}
					v.ItemSet[kv[1]] = true
					if s.IsRare {
						cat.rareItemIDs[kv[1]] = true
					}
					cat.itemToSets[kv[1]] = append(cat.itemToSets[kv[1]], v)
				}
				s.Types = append(s.Types, v)
				if v.TitleID != 0 {
					cat.byTitleID[v.TitleID] = v
				}
			}
			cat.sets = append(cat.sets, s)
			cat.byShowID[s.ShowID] = s
			cat.byProf[s.Prof] = append(cat.byProf[s.Prof], s)
		}
		dmarketCatalogCached = cat
	})
	return dmarketCatalogCached
}

type dmarketClassification struct {
	OutfitKind   uint32 // 1 = Custom/普通搭配, 2 = Official Set/套装
	Rarity       uint32 // 1 = Normal, 2 = Rare, 4 = Mixed
	ShowWindowID uint32
	TitleID      uint32
	AltTitleIDs  []uint32
}

func dmarketPartTitleID(prof, rareCnt, lookCnt uint32, hasSkin bool) uint32 {
	skinBit := uint32(0)
	if hasSkin {
		skinBit = 1
	}
	return 2000000 + prof*10000 + rareCnt*100 + lookCnt*10 + skinBit
}

func classifyDMarketOutfit(prof uint32, items []protocol.DMarketAvatarItem) dmarketClassification {
	cat := loadDMarketSetCatalog()
	itemSet := make(map[uint32]bool, len(items))
	var rareCnt, lookCnt uint32
	hasSkin := false
	for _, it := range items {
		if it.ItemID == 0 {
			continue
		}
		itemSet[it.ItemID] = true
		if it.SlotOrCloneID == 8 {
			hasSkin = true
			continue
		}
		if cat.rareItemIDs[it.ItemID] || inventory.IsRareAvatarForDisjoint(it.ItemID, 0) {
			rareCnt++
		} else {
			lookCnt++
		}
	}

	partTitleID := dmarketPartTitleID(prof, rareCnt, lookCnt, hasSkin)
	cls := dmarketClassification{
		OutfitKind: 1,
		TitleID:    partTitleID,
	}
	switch {
	case rareCnt > 0 && lookCnt > 0:
		cls.Rarity = 4
	case rareCnt > 0:
		cls.Rarity = 2
	default:
		cls.Rarity = 1
	}
	if rareCnt >= 8 {
		cls.AltTitleIDs = append(cls.AltTitleIDs, 3000+prof*10+1)
	}
	if lookCnt >= 8 {
		cls.AltTitleIDs = append(cls.AltTitleIDs, 3000+prof*10+2)
	}

	// Check if items contain all non-skin pieces of an official set variant.
	var checked map[uint32]bool
	for _, it := range items {
		cands := cat.itemToSets[it.ItemID]
		for _, v := range cands {
			if v.Set == nil || v.Set.Prof != prof {
				continue
			}
			if checked == nil {
				checked = make(map[uint32]bool, 8)
			}
			if checked[v.TitleID] {
				continue
			}
			checked[v.TitleID] = true
			need := 0
			hit := 0
			for _, kv := range v.Items {
				if kv[0] == 8 || kv[1] == 0 {
					continue
				}
				need++
				if itemSet[kv[1]] {
					hit++
				}
			}
			if need >= 4 && hit == need {
				cls.OutfitKind = 2
				if v.Set.IsRare {
					cls.Rarity = 2
				} else {
					cls.Rarity = 1
				}
				cls.ShowWindowID = v.Set.ShowID
				cls.AltTitleIDs = append(cls.AltTitleIDs, partTitleID)
				cls.TitleID = v.TitleID
				return cls
			}
		}
	}
	return cls
}

// computeDMarketEmblemGrade maps socketed emblems to DMarket grade enum:
// 0 = none, 1 = Bronze (闪耀/Uncommon), 2 = Silver (华丽/Rare), 3 = Gold (灿烂/Unique or Platinum), 99 = Mixed.
func computeDMarketEmblemGrade(items []protocol.DMarketAvatarItem) uint32 {
	var seen uint8
	for _, it := range items {
		if it.Emblems == nil {
			continue
		}
		for _, eid := range it.Emblems.EmblemIDs {
			if eid == 0 {
				continue
			}
			g := inventory.EmblemGrade(eid)
			switch g {
			case 1:
				seen |= 1
			case 2:
				seen |= 2
			case 3, 4:
				seen |= 4
			}
		}
	}
	switch seen {
	case 0:
		return 0
	case 1:
		return 1
	case 2:
		return 2
	case 4:
		return 3
	default:
		return 99
	}
}
