package main

import (
	"compress/gzip"
	"dfolan/internal/catalog/pvf"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type weightedOption struct {
	ID     uint8  `json:"id"`
	Weight uint32 `json:"w"`
}

type optionQuantityRule struct {
	Rarity   uint8  `json:"r"`
	Category uint8  `json:"c"`
	Level    uint16 `json:"lv"`
	Min      uint8  `json:"min"`
	Max      uint8  `json:"max"`
}

type optionValueBand struct {
	Min    uint8  `json:"min"`
	Max    uint8  `json:"max"`
	Weight uint32 `json:"w"`
}

type magicSealItemMeta struct {
	Rarity    uint8  `json:"r"`
	MinLevel  uint16 `json:"lv,omitempty"`
	Group     string `json:"g,omitempty"`
	EquipType string `json:"et,omitempty"`
}

type magicSealCatalogFile struct {
	Source        string                       `json:"source"`
	Groups        map[uint32][]weightedOption  `json:"groups"`
	Selections    map[string][3]uint32         `json:"selections"`
	QuantityRatio map[string][3]uint32         `json:"quantity_ratio"`
	Quantities    []optionQuantityRule         `json:"quantities"`
	ValueBands    []optionValueBand            `json:"value_bands"`
	Items         map[uint32]magicSealItemMeta `json:"items"`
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

func sectionTokens(toks []pvf.Token, openTag string) [][]pvf.Token {
	closeTag := "[/" + strings.TrimPrefix(openTag, "[")
	var sections [][]pvf.Token
	for i := 0; i < len(toks); i++ {
		if toks[i].Type == 3 && strings.EqualFold(toks[i].Text, openTag) {
			j := i + 1
			for j < len(toks) {
				if toks[j].Type == 3 && strings.EqualFold(toks[j].Text, closeTag) {
					break
				}
				j++
			}
			sections = append(sections, toks[i+1:j])
			i = j
		}
	}
	return sections
}

func parseOptionGroups(a *pvf.Archive) map[uint32][]weightedOption {
	toks, err := openTokensWithRegional(a, "etc/randomoption/optiongrouping.etc")
	if err != nil {
		log.Fatalf("load optiongrouping.etc: %v", err)
	}
	out := make(map[uint32][]weightedOption)
	for _, sec := range sectionTokens(toks, "[option group]") {
		if len(sec) < 3 || sec[0].Type != 0 {
			continue
		}
		gid := uint32(sec[0].Value)
		var opts []weightedOption
		for i := 1; i+1 < len(sec); i += 2 {
			if sec[i].Type == 0 && sec[i+1].Type == 0 && sec[i].Value > 0 && sec[i].Value <= 255 && sec[i+1].Value > 0 {
				opts = append(opts, weightedOption{
					ID:     uint8(sec[i].Value),
					Weight: uint32(sec[i+1].Value),
				})
			}
		}
		if len(opts) > 0 {
			out[gid] = opts
		}
	}
	return out
}

func parseOptionSelections(a *pvf.Archive) map[string][3]uint32 {
	toks, err := openTokensWithRegional(a, "etc/randomoption/optiongroupselection.etc")
	if err != nil {
		log.Fatalf("load optiongroupselection.etc: %v", err)
	}
	out := make(map[string][3]uint32)
	secs := sectionTokens(toks, "[choose option group]")
	if len(secs) == 0 {
		return out
	}
	sec := secs[0]
	for i := 0; i+10 < len(sec); i += 11 {
		if sec[i].Type != 0 || sec[i+2].Type != 6 ||
			sec[i+5].Type != 0 || sec[i+6].Type != 0 || sec[i+7].Type != 0 {
			continue
		}
		rarity := sec[i].Value
		grpName := strings.ToLower(strings.TrimSpace(sec[i+2].Text))
		if grpName == "" {
			continue
		}
		key := fmt.Sprintf("%d:%s", rarity, grpName)
		out[key] = [3]uint32{
			uint32(sec[i+5].Value),
			uint32(sec[i+6].Value),
			uint32(sec[i+7].Value),
		}
	}
	return out
}

func parseOptionQuantities(a *pvf.Archive) (map[string][3]uint32, []optionQuantityRule) {
	toks, err := openTokensWithRegional(a, "etc/randomoption/optionquantity.etc")
	if err != nil {
		log.Fatalf("load optionquantity.etc: %v", err)
	}
	ratio := make(map[string][3]uint32)
	if qSecs := sectionTokens(toks, "[quantity ratio]"); len(qSecs) > 0 {
		for _, tag := range []string{"[common]", "[unique]"} {
			key := strings.Trim(tag, "[]")
			for _, sub := range sectionTokens(qSecs[0], tag) {
				var r [3]uint32
				for i := 0; i+1 < len(sub); i += 2 {
					if sub[i].Type == 0 && sub[i+1].Type == 0 {
						cnt := sub[i].Value
						if cnt >= 1 && cnt <= 3 && sub[i+1].Value >= 0 {
							r[cnt-1] = uint32(sub[i+1].Value)
						}
					}
				}
				ratio[key] = r
			}
		}
	}

	var rules []optionQuantityRule
	if oSecs := sectionTokens(toks, "[option quantity]"); len(oSecs) > 0 {
		sec := oSecs[0]
		for i := 0; i+5 < len(sec); i += 6 {
			ok := true
			for k := 0; k < 6; k++ {
				if sec[i+k].Type != 0 {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			rules = append(rules, optionQuantityRule{
				Rarity:   uint8(sec[i].Value),
				Category: uint8(sec[i+2].Value),
				Level:    uint16(sec[i+3].Value),
				Min:      uint8(sec[i+4].Value),
				Max:      uint8(sec[i+5].Value),
			})
		}
	}
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].Rarity != rules[j].Rarity {
			return rules[i].Rarity < rules[j].Rarity
		}
		if rules[i].Category != rules[j].Category {
			return rules[i].Category < rules[j].Category
		}
		return rules[i].Level < rules[j].Level
	})
	return ratio, rules
}

func tokenPercent(tok pvf.Token) (uint8, bool) {
	var pct float64
	switch tok.Type {
	case 2:
		pct = math.Round(float64(tok.Number) * 100)
	case 0:
		pct = float64(tok.Value) * 100
	default:
		return 0, false
	}
	if pct < 1 {
		pct = 1
	}
	if pct > 100 {
		pct = 100
	}
	return uint8(pct), true
}

func parseValueBands(a *pvf.Archive) []optionValueBand {
	toks, err := openTokensWithRegional(a, "etc/randomoption/optionnumbering.etc")
	if err != nil {
		log.Fatalf("load optionnumbering.etc: %v", err)
	}
	var out []optionValueBand
	for _, sec := range sectionTokens(toks, "[option value ratio]") {
		for i := 0; i+2 < len(sec); i += 3 {
			minPct, ok1 := tokenPercent(sec[i])
			maxPct, ok2 := tokenPercent(sec[i+1])
			if !ok1 || !ok2 || sec[i+2].Type != 0 || sec[i+2].Value <= 0 {
				continue
			}
			if maxPct < minPct {
				maxPct = minPct
			}
			out = append(out, optionValueBand{
				Min:    minPct,
				Max:    maxPct,
				Weight: uint32(sec[i+2].Value),
			})
		}
	}
	return out
}

func parseMagicSealEqu(a *pvf.Archive, path string) (magicSealItemMeta, bool) {
	toks, err := openTokensWithRegional(a, path)
	if err != nil {
		return magicSealItemMeta{}, false
	}
	var hasRandom bool
	var meta magicSealItemMeta
	var grade uint16
	for i := 0; i < len(toks); i++ {
		if toks[i].Type != 3 {
			continue
		}
		switch strings.ToLower(toks[i].Text) {
		case "[random option]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value == 1 {
				hasRandom = true
			}
		case "[rarity]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value >= 0 {
				meta.Rarity = uint8(toks[i+1].Value)
			}
		case "[minimum level]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value > 0 {
				meta.MinLevel = uint16(toks[i+1].Value)
			}
		case "[grade]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value > 0 {
				grade = uint16(toks[i+1].Value)
			}
		case "[item group name]":
			if i+1 < len(toks) && toks[i+1].Type == 6 {
				meta.Group = strings.ToLower(strings.TrimSpace(toks[i+1].Text))
			}
		case "[equipment type]":
			if i+1 < len(toks) && (toks[i+1].Type == 3 || toks[i+1].Type == 6) {
				meta.EquipType = strings.ToLower(strings.TrimSpace(toks[i+1].Text))
			}
		}
	}
	if !hasRandom {
		return magicSealItemMeta{}, false
	}
	if meta.MinLevel == 0 {
		meta.MinLevel = grade
	}
	return meta, true
}

func main() {
	source := flag.String("source", "", "read-only US100 inner PVF")
	output := flag.String("output", "cmd/wireprobe/magicseal_us100.json.gz", "output gzipped Magic Seal catalog")
	flag.Parse()
	if *source == "" {
		log.Fatal("-source is required")
	}
	a, err := pvf.LoadArchive(pvf.Options{Path: *source, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		log.Fatal(err)
	}

	equList := loadListMap(a, "list/equipment.lst", "equipment/")
	groups := parseOptionGroups(a)
	selections := parseOptionSelections(a)
	ratio, quantities := parseOptionQuantities(a)
	bands := parseValueBands(a)

	items := make(map[uint32]magicSealItemMeta, 4096)
	for id, ep := range equList {
		if meta, ok := parseMagicSealEqu(a, ep); ok {
			items[id] = meta
		}
	}

	cat := magicSealCatalogFile{
		Source:        a.Snapshot().Checksum,
		Groups:        groups,
		Selections:    selections,
		QuantityRatio: ratio,
		Quantities:    quantities,
		ValueBands:    bands,
		Items:         items,
	}

	if err := os.MkdirAll(filepath.Dir(*output), 0o755); err != nil {
		log.Fatal(err)
	}
	f, err := os.Create(*output)
	if err != nil {
		log.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if err := json.NewEncoder(gz).Encode(cat); err != nil {
		log.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
	info, _ := os.Stat(*output)
	log.Printf("magicseal source=%s groups=%d selections=%d quantities=%d bands=%d items=%d has100310840=%v has100310581=%v has100320649=%v size=%d bytes",
		cat.Source, len(cat.Groups), len(cat.Selections), len(cat.Quantities), len(cat.ValueBands), len(cat.Items),
		items[100310840].Group != "", items[100310581].Group != "", items[100320649].Group != "", info.Size())
}
