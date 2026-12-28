// monstercardimport parses etc/monstercardcontents.etc and all Monster Card /
// Card Bind Sphere stackables from the read-only US100 PVF archive and emits
// internal/inventory/monster_cards.json.gz.
package main

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/inventory"
	"flag"
	"log"
	"math"
	"os"
	"runtime/debug"
	"strings"
)

func main() {
	source := flag.String("source", "../runtime/atelier-data/pvf-cache/73e8aa9a60c950858b85.inner.pvf", "read-only US100 PVF")
	output := flag.String("output", "internal/inventory/monster_cards.json.gz", "generated gzipped monster card catalog")
	flag.Parse()

	debug.SetGCPercent(15)

	a, err := pvf.LoadArchive(pvf.Options{Path: *source, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		log.Fatal(err)
	}
	snap := a.Snapshot()

	cat := &inventory.MonsterCardCatalog{
		Source:               snap.Checksum,
		UpgradeRates:         map[byte][5]uint8{},
		StandardBindPools:    map[byte]inventory.MonsterCardBindPool{},
		BindSpherePools:      map[byte]inventory.MonsterCardBindPool{},
		BindSphereUpgradePct: map[uint8]uint32{},
		SpecialBindPools:     map[uint16]inventory.MonsterCardSpecialPool{},
		Cards:                map[uint32]inventory.MonsterCardMeta{},
		BindSpheres:          map[uint32]inventory.CardBindSphereMeta{},
	}

	// 1. Parse etc/monstercardcontents.etc.
	etcScript, err := catalog.ResolveScript(a, "etc/monstercardcontents.etc")
	if err != nil {
		log.Fatalf("resolve etc/monstercardcontents.etc: %v", err)
	}
	parseMonsterCardContents(etcScript.Cells, cat)
	log.Printf("parsed etc/monstercardcontents.etc: upgrade_rates=%d std_pools=%d sphere_pools=%d sphere_upg=%v special_pools=%d",
		len(cat.UpgradeRates), len(cat.StandardBindPools), len(cat.BindSpherePools), cat.BindSphereUpgradePct, len(cat.SpecialBindPools))

	// 2. Scan list/stackable.lst for [item category] monster card and bind spheres.
	stkIdx, err := catalog.ResolveScript(a, "list/stackable.lst")
	if err != nil {
		log.Fatalf("resolve list/stackable.lst: %v", err)
	}
	stkRefs, err := catalog.ParseIndex(stkIdx.Cells)
	if err != nil {
		log.Fatalf("parse list/stackable.lst: %v", err)
	}
	log.Printf("scanning %d stackable entries from %s", len(stkRefs), snap.Checksum)

	var skipped, uncompCount, constPctCount int
	for _, ref := range stkRefs {
		p := ref.Path
		if !strings.HasPrefix(p, "stackable/") {
			p = "stackable/" + p
		}
		s, serr := catalog.ResolveScript(a, p)
		if serr != nil {
			skipped++
			continue
		}
		if meta, ok := extractMonsterCardMeta(ref.ID, s.Cells); ok {
			cat.Cards[ref.ID] = meta
			if meta.Uncompoundable {
				uncompCount++
			}
			if meta.UpgradeConstPercent > 0 {
				constPctCount++
			}
			continue
		}
		if sp, ok := extractBindSphereMeta(ref.ID, p, s.Cells); ok {
			cat.BindSpheres[ref.ID] = sp
		}
	}

	if err := inventory.SaveMonsterCardCatalog(*output, cat); err != nil {
		log.Fatal(err)
	}
	info, _ := os.Stat(*output)
	var size int64
	if info != nil {
		size = info.Size()
	}
	log.Printf("wrote %s (%d bytes): cards=%d uncompoundable=%d const_pct=%d bind_spheres=%d skipped=%d",
		*output, size, len(cat.Cards), uncompCount, constPctCount, len(cat.BindSpheres), skipped)
	for _, sampleID := range []uint32{3600, 3619, 10309743, 10312977, 10326811} {
		if m, ok := cat.Cards[sampleID]; ok {
			log.Printf("sample card %d: rarity=%d max_upg=%d stack_limit=%d uncomp=%v fame_kind=%d fame_keys=%v add_fame=%v",
				m.ID, m.Rarity, m.MaxUpgrade, m.StackLimit, m.Uncompoundable, m.FameKind, m.FameKeys, m.AddFame)
		} else {
			log.Printf("sample card %d: NOT FOUND", sampleID)
		}
	}
	for id, sp := range cat.BindSpheres {
		log.Printf("bind sphere %d: kind=%d group=%d", id, sp.Kind, sp.GroupID)
		if len(cat.BindSpheres) > 25 {
			log.Printf("... (%d total bind spheres)", len(cat.BindSpheres))
			break
		}
	}
}

func tokenFloat(t pvf.Token) float64 {
	if t.Type == 2 {
		return float64(t.Number)
	}
	if t.Type == 0 {
		return float64(t.Value)
	}
	return 0
}

func tokenInt(t pvf.Token) (int32, bool) {
	if t.Type == 0 {
		return t.Value, true
	}
	return 0, false
}

func parseMonsterCardContents(cells []pvf.Token, cat *inventory.MonsterCardCatalog) {
	section := ""
	subTag := ""
	var buf []pvf.Token

	flushSub := func() {
		if subTag == "" || len(buf) == 0 {
			buf = buf[:0]
			return
		}
		switch section {
		case "[upgrade infos]":
			if subTag == "[upgrade info]" && len(buf) >= 6 {
				r, ok := tokenInt(buf[0])
				if ok && r >= 0 && r <= 255 {
					var rates [5]uint8
					for i := 0; i < 5; i++ {
						if v, ok := tokenInt(buf[1+i]); ok && v >= 0 {
							if v > 100 {
								v = 100
							}
							rates[i] = uint8(v)
						}
					}
					cat.UpgradeRates[byte(r)] = rates
				}
			}
		case "[bind result infos]", "[bind shpere result infos]":
			if subTag == "[bind result info]" && len(buf) >= 3 {
				r, ok := tokenInt(buf[0])
				upgPct := math.Round(tokenFloat(buf[1])*100) / 100
				maxC, ok2 := tokenInt(buf[2])
				if ok && ok2 && r >= 0 && r <= 255 && maxC > 0 {
					var entries []inventory.WeightedCard
					for i := 3; i+1 < len(buf); i += 2 {
						cid, okC := tokenInt(buf[i])
						w, okW := tokenInt(buf[i+1])
						if okC && okW && cid > 0 {
							if w <= 0 {
								w = 1
							}
							entries = append(entries, inventory.WeightedCard{CardID: uint32(cid), Weight: uint32(w)})
						}
					}
					pool := inventory.MonsterCardBindPool{
						Rarity:           byte(r),
						UpgradeChancePct: upgPct,
						MaxCards:         uint8(maxC),
						Entries:          entries,
					}
					if section == "[bind result infos]" {
						cat.StandardBindPools[byte(r)] = pool
					} else {
						cat.BindSpherePools[byte(r)] = pool
					}
				}
			}
		case "[special card bind infos]":
			if subTag == "[bind result info]" && len(buf) >= 2 {
				grp, ok := tokenInt(buf[0])
				reqN, ok2 := tokenInt(buf[1])
				if ok && ok2 && grp > 0 && reqN > 0 {
					var entries []inventory.SpecialCardEntry
					for i := 2; i+2 < len(buf); i += 3 {
						cid, okC := tokenInt(buf[i])
						w, okW := tokenInt(buf[i+1])
						gf, okG := tokenInt(buf[i+2])
						if okC && okW && okG && cid > 0 {
							if w <= 0 {
								w = 1
							}
							entries = append(entries, inventory.SpecialCardEntry{
								CardID:    uint32(cid),
								Weight:    uint32(w),
								GradeFlag: uint8(gf),
							})
						}
					}
					cat.SpecialBindPools[uint16(grp)] = inventory.MonsterCardSpecialPool{
						GroupID:       uint16(grp),
						RequiredCount: uint8(reqN),
						Entries:       entries,
					}
				}
			}
		}
		buf = buf[:0]
	}

	var upgInfoBuf []pvf.Token
	for _, t := range cells {
		if t.Type == 3 {
			switch t.Text {
			case "[upgrade infos]", "[bind result infos]", "[bind shpere result infos]", "[special card bind infos]":
				flushSub()
				section = t.Text
				subTag = ""
			case "[/upgrade infos]", "[/bind result infos]", "[/bind shpere result infos]", "[/special card bind infos]":
				flushSub()
				section = ""
				subTag = ""
			case "[bind shpere upgrade info]":
				flushSub()
				section = t.Text
				subTag = ""
				upgInfoBuf = upgInfoBuf[:0]
			case "[/bind shpere upgrade info]":
				for i := 0; i+1 < len(upgInfoBuf); i += 2 {
					cnt, okC := tokenInt(upgInfoBuf[i])
					val, okV := tokenInt(upgInfoBuf[i+1])
					if okC && okV && cnt > 0 && cnt <= 255 && val > 0 {
						cat.BindSphereUpgradePct[uint8(cnt)] = uint32(val)
					}
				}
				section = ""
			case "[upgrade info]", "[bind result info]":
				flushSub()
				subTag = t.Text
			case "[/upgrade info]", "[/bind result info]":
				flushSub()
				subTag = ""
			}
			continue
		}
		if section == "[bind shpere upgrade info]" {
			upgInfoBuf = append(upgInfoBuf, t)
		} else if subTag != "" {
			buf = append(buf, t)
		}
	}
	flushSub()
}

func extractMonsterCardMeta(id uint32, cells []pvf.Token) (inventory.MonsterCardMeta, bool) {
	meta := inventory.MonsterCardMeta{ID: id}
	isCard := inventory.IsMonsterCardTemplate(id)
	inCategory := false
	inEnchantTable := false
	inEnchantIdx := false
	curIdx := -1
	fameByIdx := map[int]int32{}
	addFameByIdx := map[int]int32{}
	var fameKind uint8
	tag := ""
	var toks []pvf.Token

	flushTag := func() {
		if tag == "" || len(toks) == 0 {
			toks = toks[:0]
			return
		}
		switch tag {
		case "[rarity]":
			if v, ok := tokenInt(toks[0]); ok && v >= 0 && v <= 255 {
				meta.Rarity = byte(v)
			}
		case "[stack limit]":
			if v, ok := tokenInt(toks[0]); ok && v > 0 {
				meta.StackLimit = uint32(v)
			}
		case "[disable card compound]", "[disable monster card compound]", "[card compound disable]", "[no compound]":
			if v, ok := tokenInt(toks[0]); ok && v != 0 {
				meta.Uncompoundable = true
			} else if len(toks) == 0 {
				meta.Uncompoundable = true
			}
		case "[card compound]":
			if v, ok := tokenInt(toks[0]); ok && v == 0 {
				meta.Uncompoundable = true
			}
		case "[monster card upgrade const percent]":
			if v, ok := tokenInt(toks[0]); ok && v > 0 {
				if v > 100 {
					v = 100
				}
				meta.UpgradeConstPercent = byte(v)
			}
		case "[fame table]":
			if len(toks) >= 2 && toks[0].Type != 0 {
				if fk, ok := inventory.ParseFameTableKind(toks[0].Text); ok {
					fameKind = uint8(fk)
					if inEnchantIdx && curIdx >= 0 {
						if v, ok := tokenInt(toks[1]); ok {
							fameByIdx[curIdx] = v
						}
					}
				}
			}
		case "[add fame value]":
			if inEnchantIdx && curIdx >= 0 {
				if v, ok := tokenInt(toks[0]); ok {
					addFameByIdx[curIdx] = v
				}
			}
		case "[enchant index]":
			if inEnchantTable {
				if v, ok := tokenInt(toks[0]); ok && v >= 0 && v <= 10 {
					curIdx = int(v)
					inEnchantIdx = true
					if byte(v) > meta.MaxUpgrade {
						meta.MaxUpgrade = byte(v)
					}
				}
			}
		}
		toks = toks[:0]
	}

	for _, t := range cells {
		if t.Type == 3 {
			flushTag()
			switch t.Text {
			case "[item category]":
				inCategory = true
				tag = ""
			case "[/item category]":
				inCategory = false
				tag = ""
			case "[enchant table]":
				inEnchantTable = true
				tag = ""
			case "[/enchant table]":
				inEnchantTable = false
				inEnchantIdx = false
				curIdx = -1
				tag = ""
			case "[/enchant index]":
				inEnchantIdx = false
				curIdx = -1
				tag = ""
			case "[disable card compound]", "[disable monster card compound]", "[card compound disable]", "[no compound]":
				meta.Uncompoundable = true
				tag = t.Text
			default:
				tag = t.Text
			}
			continue
		}
		if inCategory && t.Type == 6 && strings.EqualFold(t.Text, "monster card") {
			isCard = true
		}
		toks = append(toks, t)
	}
	flushTag()

	if !isCard {
		return inventory.MonsterCardMeta{}, false
	}
	if meta.StackLimit == 0 {
		meta.StackLimit = 1000
	}
	if fameKind != 0 && len(fameByIdx) > 0 {
		meta.FameKind = fameKind
		keys := make([]int32, int(meta.MaxUpgrade)+1)
		for idx, val := range fameByIdx {
			if idx >= 0 && idx < len(keys) {
				keys[idx] = val
			}
		}
		meta.FameKeys = keys
	}
	if len(addFameByIdx) > 0 {
		vals := make([]int32, int(meta.MaxUpgrade)+1)
		hasAny := false
		for idx, val := range addFameByIdx {
			if idx >= 0 && idx < len(vals) && val != 0 {
				vals[idx] = val
				hasAny = true
			}
		}
		if hasAny {
			meta.AddFame = vals
		}
	}
	return meta, true
}

func extractBindSphereMeta(id uint32, path string, cells []pvf.Token) (inventory.CardBindSphereMeta, bool) {
	var (
		stkType     string
		tag         string
		intData     []int32
		inIntData   bool
		isCardBind  bool
		isSpecial   bool
		hasBindTag  bool
		bindTagVals []int32
	)
	for _, t := range cells {
		if t.Type == 3 {
			switch t.Text {
			case "[int data]":
				inIntData = true
			case "[/int data]":
				inIntData = false
			case "[monstercard bind]":
				isCardBind = true
				hasBindTag = true
			}
			tag = t.Text
			continue
		}
		if tag == "[monstercard bind]" && t.Type == 0 {
			bindTagVals = append(bindTagVals, t.Value)
		}
		if tag == "[stackable type]" && t.Type == 6 {
			stkType = strings.ToLower(t.Text)
			if strings.Contains(stkType, "monstercard") || strings.Contains(stkType, "card bind") {
				isCardBind = true
			}
		}
		if tag == "[item category]" && t.Type == 6 {
			cat := strings.ToLower(t.Text)
			if strings.Contains(cat, "card bind") || strings.Contains(cat, "card compound") || strings.Contains(cat, "monstercard bind") {
				isCardBind = true
			}
		}
		if inIntData && t.Type == 0 {
			intData = append(intData, t.Value)
		}
		if t.Type == 6 {
			lt := strings.ToLower(t.Text)
			if strings.Contains(lt, "special_card_bind") || strings.Contains(lt, "special card bind") {
				isSpecial = true
				isCardBind = true
			}
		}
	}
	lp := strings.ToLower(path)
	if !isCardBind {
		if (strings.Contains(stkType, "bind") || strings.Contains(stkType, "compound")) && strings.Contains(lp, "card") {
			isCardBind = true
		} else if strings.Contains(lp, "cardbind") || strings.Contains(lp, "card_bind") || strings.Contains(lp, "cardcompound") || strings.Contains(lp, "card_compound") || strings.Contains(lp, "monstercardbind") || strings.Contains(lp, "monster_card_bind") {
			isCardBind = true
		}
	}
	if !isCardBind {
		return inventory.CardBindSphereMeta{}, false
	}
	meta := inventory.CardBindSphereMeta{ID: id, Kind: inventory.CardBindSphereStandard}
	if hasBindTag && len(bindTagVals) > 0 && bindTagVals[0] > 0 {
		// Check if [monstercard bind] carries a special group ID (> 0) or mode flag.
		if isSpecial || strings.Contains(lp, "special") || (len(bindTagVals) >= 1 && bindTagVals[0] == 1 && len(bindTagVals) >= 2 && bindTagVals[1] > 0) {
			meta.Kind = inventory.CardBindSphereSpecial
			meta.GroupID = uint16(bindTagVals[0])
		}
	}
	if isSpecial || strings.Contains(lp, "special") {
		meta.Kind = inventory.CardBindSphereSpecial
		if meta.GroupID == 0 {
			meta.GroupID = 1
		}
		if len(intData) > 0 && intData[0] > 0 && intData[0] < 100 {
			meta.GroupID = uint16(intData[0])
		}
	}
	return meta, true
}
