package main

import (
	"compress/gzip"
	"dfolan/internal/catalog/pvf"
	"encoding/json"
	"flag"
	"log"
	"os"
	"path/filepath"
	"strings"
)

type materialCost struct {
	ID    uint32 `json:"id"`
	Count uint32 `json:"c"`
}

type purchaseLimit struct {
	Scope  string `json:"s"` // "account" or "character"
	Period string `json:"p"` // "accumulate", "weekly", "daily"
	Max    uint32 `json:"m"`
}

type shopItemEntry struct {
	Kind          string         `json:"k,omitempty"` // "s"=stackable, "e"=equipment
	StackType     string         `json:"t,omitempty"`
	StackLimit    uint32         `json:"sl,omitempty"`
	Gold          uint32         `json:"g,omitempty"`
	Materials     []materialCost `json:"mat,omitempty"`
	VarNeedCount  uint32         `json:"vc,omitempty"`
	VarMaterials  []materialCost `json:"vmat,omitempty"`
	Limit         *purchaseLimit `json:"lim,omitempty"`
}

type shopEntry struct {
	NPC   uint32   `json:"npc"`
	Items []uint32 `json:"items"`
}

type sellItemEntry struct {
	Price         uint32 `json:"p,omitempty"` // net [price] + [add price], clamped >= 0
	MaxDurability uint32 `json:"d,omitempty"` // [durability] for equipment (0 if none)
	Unsellable    bool   `json:"u,omitempty"` // true if blocked by US100 sell rules ([trade delete], [quest], avatar/title/creature, etc.)
}

type npcShopCatalogFile struct {
	Source string                    `json:"source"`
	Shops  map[uint32]shopEntry      `json:"shops"`
	Items  map[uint32]shopItemEntry  `json:"items"`
	Sell   map[uint32]sellItemEntry  `json:"sell,omitempty"`
}

func loadListMap(a *pvf.Archive, lstPath, prefix string) map[uint32]string {
	toks, err := a.Tokens(lstPath)
	if err != nil {
		log.Fatalf("load %s: %v", lstPath, err)
	}
	out := make(map[uint32]string, len(toks)/2)
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].Type == 0 && toks[i+1].Type == 6 && toks[i].Value > 0 && toks[i+1].Text != "" {
			rel := strings.ReplaceAll(strings.TrimSpace(toks[i+1].Text), "\\", "/")
			if prefix != "" && !strings.HasPrefix(strings.ToLower(rel), strings.ToLower(prefix)) {
				rel = prefix + rel
			}
			out[uint32(toks[i].Value)] = rel
			i++
		}
	}
	return out
}

func openTokensWithRegional(a *pvf.Archive, p string) ([]pvf.Token, error) {
	if toks, err := a.Tokens(p); err == nil {
		return toks, nil
	}
	dir, base := filepath.Split(strings.ReplaceAll(p, "\\", "/"))
	return a.Tokens(dir + "(r)" + base)
}

func parseShop(a *pvf.Archive, path string) (shopEntry, bool) {
	toks, err := openTokensWithRegional(a, path)
	if err != nil {
		return shopEntry{}, false
	}
	var e shopEntry
	seen := make(map[uint32]bool)
	for i := 0; i < len(toks); i++ {
		if toks[i].Type != 3 {
			continue
		}
		switch strings.ToLower(toks[i].Text) {
		case "[npc]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value > 0 {
				e.NPC = uint32(toks[i+1].Value)
			}
		case "[item list]":
			for j := i + 1; j < len(toks); j++ {
				if toks[j].Type == 3 {
					i = j
					break
				}
				if toks[j].Type == 0 && toks[j].Value > 0 {
					id := uint32(toks[j].Value)
					if !seen[id] {
						seen[id] = true
						e.Items = append(e.Items, id)
					}
				}
			}
		}
	}
	return e, len(e.Items) > 0
}

func parseItem(a *pvf.Archive, path, kind string) (shopItemEntry, bool) {
	toks, err := openTokensWithRegional(a, path)
	if err != nil {
		return shopItemEntry{}, false
	}
	entry := shopItemEntry{Kind: kind}
	for i := 0; i < len(toks); i++ {
		if toks[i].Type != 3 {
			continue
		}
		switch strings.ToLower(toks[i].Text) {
		case "[price]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value > 0 {
				entry.Gold = uint32(toks[i+1].Value)
			}
		case "[stack limit]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value > 0 {
				entry.StackLimit = uint32(toks[i+1].Value)
			}
		case "[stackable type]":
			if i+1 < len(toks) && toks[i+1].Type == 6 {
				entry.StackType = toks[i+1].Text
			}
		case "[need material]":
			for j := i + 1; j+1 < len(toks); j += 2 {
				if toks[j].Type == 3 {
					i = j
					break
				}
				if toks[j].Type == 0 && toks[j+1].Type == 0 && toks[j].Value > 0 && toks[j+1].Value > 0 {
					entry.Materials = append(entry.Materials, materialCost{
						ID:    uint32(toks[j].Value),
						Count: uint32(toks[j+1].Value),
					})
				} else {
					break
				}
			}
		case "[variable need material]":
			for j := i + 1; j < len(toks); j++ {
				if toks[j].Type == 3 && strings.EqualFold(toks[j].Text, "[/variable need material]") {
					i = j
					break
				}
				if toks[j].Type == 3 && strings.EqualFold(toks[j].Text, "[material count]") {
					if j+1 < len(toks) && toks[j+1].Type == 0 && toks[j+1].Value > 0 {
						entry.VarNeedCount = uint32(toks[j+1].Value)
					}
				}
				if toks[j].Type == 3 && strings.EqualFold(toks[j].Text, "[materials]") {
					for k := j + 1; k+1 < len(toks); k += 2 {
						if toks[k].Type == 3 {
							j = k
							break
						}
						if toks[k].Type == 0 && toks[k+1].Type == 0 && toks[k].Value > 0 && toks[k+1].Value > 0 {
							entry.VarMaterials = append(entry.VarMaterials, materialCost{
								ID:    uint32(toks[k].Value),
								Count: uint32(toks[k+1].Value),
							})
						} else {
							break
						}
					}
				}
			}
		case "[purchase limit]":
			if i+3 < len(toks) && toks[i+1].Type == 6 && toks[i+2].Type == 6 && toks[i+3].Type == 0 && toks[i+3].Value > 0 {
				entry.Limit = &purchaseLimit{
					Scope:  strings.ToLower(toks[i+1].Text),
					Period: strings.ToLower(toks[i+2].Text),
					Max:    uint32(toks[i+3].Value),
				}
			}
		}
	}
	return entry, true
}

type linearValueRule struct {
	Part       string
	Rarity     int32
	GradeMin   int32
	GradeMax   int32
	ValueMin   int32
	ValueMax   int32
}

func loadBasicEquipValueRules(a *pvf.Archive) map[string][]linearValueRule {
	toks, err := openTokensWithRegional(a, "etc/basicequipmentparameterformula.etc")
	if err != nil {
		return nil
	}
	out := make(map[string][]linearValueRule, 128)
	var cur linearValueRule
	inBlock := false
	hasVal := false
	for i := 0; i < len(toks); i++ {
		if toks[i].Type != 3 {
			continue
		}
		tag := strings.ToLower(toks[i].Text)
		switch tag {
		case "[upgrade linear ability]":
			cur = linearValueRule{}
			inBlock = true
			hasVal = false
		case "[/upgrade linear ability]":
			if inBlock && cur.Part != "" && hasVal && cur.GradeMax >= cur.GradeMin {
				out[cur.Part] = append(out[cur.Part], cur)
			}
			inBlock = false
		case "[part]":
			if inBlock && i+1 < len(toks) && toks[i+1].Type == 6 {
				cur.Part = strings.ToLower(strings.TrimSpace(toks[i+1].Text))
			}
		case "[rarity]":
			if inBlock && i+1 < len(toks) && toks[i+1].Type == 0 {
				cur.Rarity = toks[i+1].Value
			}
		case "[grade section]":
			if inBlock && i+2 < len(toks) && toks[i+1].Type == 0 && toks[i+2].Type == 0 {
				cur.GradeMin = toks[i+1].Value
				cur.GradeMax = toks[i+2].Value
			}
		case "[value]":
			if inBlock && i+2 < len(toks) && toks[i+1].Type == 0 && toks[i+2].Type == 0 {
				cur.ValueMin = toks[i+1].Value
				cur.ValueMax = toks[i+2].Value
				hasVal = true
			}
		}
	}
	return out
}

func lookupLinearBasePrice(rules map[string][]linearValueRule, part string, rarity, grade int32) (int64, bool) {
	if len(rules) == 0 || part == "" {
		return 0, false
	}
	for _, r := range rules[part] {
		if r.Rarity == rarity && grade >= r.GradeMin && grade <= r.GradeMax {
			if r.GradeMax == r.GradeMin {
				return int64(r.ValueMin), true
			}
			t := float64(grade-r.GradeMin) / float64(r.GradeMax-r.GradeMin)
			v := float64(r.ValueMin) + t*float64(r.ValueMax-r.ValueMin)
			if v < 0 {
				v = 0
			}
			return int64(v), true
		}
	}
	return 0, false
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

func isUnsellableEquipType(eqType string) bool {
	switch strings.ToLower(strings.TrimSpace(eqType)) {
	case "[hat avatar]", "[hair avatar]", "[face avatar]", "[breast avatar]",
		"[coat avatar]", "[skin avatar]", "[pants avatar]", "[waist avatar]",
		"[shoes avatar]", "[aurora avatar]", "[weapon avatar]", "[weapon avatar2]",
		"[title name]", "[creature]":
		return true
	default:
		return false
	}
}

func parseSellMeta(a *pvf.Archive, path, kind string, formula map[string][]linearValueRule, sellTags map[string]int) (sellItemEntry, bool) {
	toks, err := openTokensWithRegional(a, path)
	if err != nil {
		return sellItemEntry{}, false
	}
	var (
		hasPrice      bool
		basePrice     int64
		addPrice      int64
		repairPrice   uint32
		durability    uint32
		attachType    string
		stackType     string
		equipType     string
		itemGroupName string
		grade         int32
		minLevel      int32
		rarity        int32
		explicitNo    bool
	)
	for i := 0; i < len(toks); i++ {
		if toks[i].Type != 3 {
			continue
		}
		tag := strings.ToLower(toks[i].Text)
		if strings.Contains(tag, "sell") {
			sellTags[tag]++
		}
		switch tag {
		case "[price]":
			if i+1 < len(toks) && toks[i+1].Type == 0 {
				basePrice = int64(toks[i+1].Value)
				hasPrice = true
			}
		case "[add price]":
			if i+1 < len(toks) && toks[i+1].Type == 0 {
				addPrice += int64(toks[i+1].Value)
			}
		case "[repair price]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value > 0 && !(i+2 < len(toks) && toks[i+2].Type == 0) {
				repairPrice = uint32(toks[i+1].Value)
			}
		case "[durability]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value > 0 {
				durability = uint32(toks[i+1].Value)
			}
		case "[attach type]":
			if i+1 < len(toks) && toks[i+1].Type == 6 {
				attachType = strings.ToLower(strings.TrimSpace(toks[i+1].Text))
			}
		case "[stackable type]":
			if i+1 < len(toks) && toks[i+1].Type == 6 {
				stackType = strings.ToLower(strings.TrimSpace(toks[i+1].Text))
			}
		case "[equipment type]":
			if i+1 < len(toks) && toks[i+1].Type == 6 {
				equipType = strings.ToLower(strings.TrimSpace(toks[i+1].Text))
			}
		case "[item group name]":
			if i+1 < len(toks) && toks[i+1].Type == 6 {
				itemGroupName = strings.ToLower(strings.TrimSpace(toks[i+1].Text))
			}
		case "[grade]":
			if i+1 < len(toks) && toks[i+1].Type == 0 {
				grade = toks[i+1].Value
			}
		case "[minimum level]":
			if i+1 < len(toks) && toks[i+1].Type == 0 {
				minLevel = toks[i+1].Value
			}
		case "[rarity]":
			if i+1 < len(toks) && toks[i+1].Type == 0 {
				rarity = toks[i+1].Value
			}
		case "[unable to sell]", "[disable sell]", "[cannot sell]":
			if i+1 < len(toks) && toks[i+1].Type == 0 {
				if toks[i+1].Value != 0 {
					explicitNo = true
				}
			} else {
				explicitNo = true
			}
		}
	}
	if !hasPrice && kind == "e" {
		if v, ok := lookupLinearBasePrice(formula, itemGroupName, rarity, grade); ok {
			basePrice = v
			hasPrice = true
		}
	}
	netPrice := basePrice + addPrice
	if netPrice < 0 {
		netPrice = 0
	}
	if netPrice > 0xffffffff {
		netPrice = 0xffffffff
	}
	unsellable := explicitNo || attachType == "[trade delete]"
	if kind == "s" && stackType == "[quest]" {
		unsellable = true
	}
	if kind == "e" && isUnsellableEquipType(equipType) {
		unsellable = true
	}
	if kind == "e" && !unsellable && netPrice == 0 {
		netPrice = int64(fallbackEquipBasePrice(repairPrice, minLevel, rarity))
	}
	e := sellItemEntry{
		Price:         uint32(netPrice),
		MaxDurability: durability,
		Unsellable:    unsellable,
	}
	if e.Price == 0 && e.MaxDurability == 0 && !e.Unsellable {
		return sellItemEntry{}, false
	}
	return e, true
}

func main() {
	source := flag.String("source", "", "read-only US100 inner PVF")
	output := flag.String("output", "cmd/wireprobe/npcshops_us100.json.gz", "output gzipped NPC shop catalog")
	flag.Parse()
	if *source == "" {
		log.Fatal("-source is required")
	}
	a, err := pvf.LoadArchive(pvf.Options{Path: *source, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		log.Fatal(err)
	}
	shopList := loadListMap(a, "list/itemshop.lst", "")
	stkList := loadListMap(a, "list/stackable.lst", "stackable/")
	equList := loadListMap(a, "list/equipment.lst", "equipment/")
	formula := loadBasicEquipValueRules(a)

	cat := npcShopCatalogFile{
		Source: a.Snapshot().Checksum,
		Shops:  make(map[uint32]shopEntry, len(shopList)),
		Items:  make(map[uint32]shopItemEntry, 4096),
		Sell:   make(map[uint32]sellItemEntry, 65536),
	}

	neededItems := make(map[uint32]bool, 4096)
	for sid, spath := range shopList {
		se, ok := parseShop(a, spath)
		if !ok {
			continue
		}
		cat.Shops[sid] = se
		for _, id := range se.Items {
			neededItems[id] = true
		}
	}

	for id := range neededItems {
		if sp, ok := stkList[id]; ok {
			if it, ok := parseItem(a, sp, "s"); ok {
				cat.Items[id] = it
				continue
			}
		}
		if ep, ok := equList[id]; ok {
			if it, ok := parseItem(a, ep, "e"); ok {
				cat.Items[id] = it
				continue
			}
		}
	}

	sellTags := make(map[string]int)
	var pricedCount, unsellCount int
	for id, sp := range stkList {
		if sm, ok := parseSellMeta(a, sp, "s", formula, sellTags); ok {
			cat.Sell[id] = sm
			if sm.Price > 0 {
				pricedCount++
			}
			if sm.Unsellable {
				unsellCount++
			}
		}
	}
	for id, ep := range equList {
		if sm, ok := parseSellMeta(a, ep, "e", formula, sellTags); ok {
			cat.Sell[id] = sm
			if sm.Price > 0 {
				pricedCount++
			}
			if sm.Unsellable {
				unsellCount++
			}
		}
	}

	if err := os.MkdirAll(filepath.Dir(*output), 0o755); err != nil {
		log.Fatal(err)
	}
	f, err := os.Create(*output)
	if err != nil {
		log.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	enc := json.NewEncoder(gz)
	if err := enc.Encode(cat); err != nil {
		log.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
	info, _ := os.Stat(*output)
	log.Printf("npcshops source=%s shops=%d buy_items=%d sell_entries=%d (priced=%d unsellable=%d) sell_tags=%v size=%d bytes",
		cat.Source, len(cat.Shops), len(cat.Items), len(cat.Sell), pricedCount, unsellCount, sellTags, info.Size())
}
