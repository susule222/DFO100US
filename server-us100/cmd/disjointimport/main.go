package main

import (
	"compress/gzip"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/inventory"
	"encoding/json"
	"flag"
	"log"
	"os"
	"path/filepath"
	"strings"
)

type disjointCatalogFile struct {
	Source string               `json:"source"`
	Items  map[uint32][3]uint16 `json:"items"` // [rarity, level, flags]: bit0=excludeSoul, bit1=impossibleDisjoint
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

func parseExcludeSoulSet(a *pvf.Archive) map[uint32]bool {
	toks, err := openTokensWithRegional(a, "etc/disjoint.etc")
	if err != nil {
		log.Fatalf("load etc/disjoint.etc: %v", err)
	}
	out := make(map[uint32]bool)
	for i := 0; i < len(toks); i++ {
		if toks[i].Type == 3 && strings.EqualFold(toks[i].Text, "[exclude additional result expand]") {
			for j := i + 1; j < len(toks); j++ {
				if toks[j].Type == 3 {
					break
				}
				if toks[j].Type == 0 && toks[j].Value > 0 {
					out[uint32(toks[j].Value)] = true
				}
			}
			break
		}
	}
	return out
}

func parseEquipMeta(a *pvf.Archive, path string, excludeSoul map[uint32]bool, id uint32) ([3]uint16, bool) {
	toks, err := openTokensWithRegional(a, path)
	if err != nil {
		return [3]uint16{}, false
	}
	var rarity, minLevel, grade uint16
	var flags uint16
	var isAvatar bool
	if excludeSoul[id] {
		flags |= 1
	}
	for i := 0; i < len(toks); i++ {
		if toks[i].Type != 3 {
			continue
		}
		switch strings.ToLower(toks[i].Text) {
		case "[rarity]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value >= 0 && toks[i+1].Value <= 255 {
				rarity = uint16(toks[i+1].Value)
			}
		case "[minimum level]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value > 0 && toks[i+1].Value <= 65535 {
				minLevel = uint16(toks[i+1].Value)
			}
		case "[grade]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value > 0 && toks[i+1].Value <= 65535 {
				grade = uint16(toks[i+1].Value)
			}
		case "[equipment type]":
			if i+1 < len(toks) && (toks[i+1].Type == 3 || toks[i+1].Type == 6) {
				if strings.Contains(strings.ToLower(toks[i+1].Text), "avatar") {
					isAvatar = true
				}
			}
		case "[impossible disjoint]":
			if i+1 < len(toks) && toks[i+1].Type == 0 && toks[i+1].Value == 1 {
				flags |= 2
			}
		case "[impossible contents]":
			for j := i + 1; j < len(toks) && toks[j].Type != 3; j++ {
				if (toks[j].Type == 6 || toks[j].Type == 3) && strings.Contains(strings.ToLower(toks[j].Text), "disjoint") {
					flags |= 2
				}
			}
		}
	}
	if isAvatar {
		return [3]uint16{}, false
	}
	if minLevel == 0 {
		minLevel = grade
	}
	if minLevel == 0 {
		minLevel = 1
	}
	return [3]uint16{rarity, minLevel, flags}, true
}

func main() {
	source := flag.String("source", "", "read-only US100 inner PVF")
	output := flag.String("output", "cmd/wireprobe/disjoint_us100.json.gz", "output gzipped disjoint catalog")
	flag.Parse()
	if *source == "" {
		log.Fatal("-source is required")
	}
	a, err := pvf.LoadArchive(pvf.Options{Path: *source, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		log.Fatal(err)
	}

	excludeSoul := parseExcludeSoulSet(a)
	equList := loadListMap(a, "list/equipment.lst", "equipment/")
	items := make(map[uint32][3]uint16, 32768)
	var impossibleCnt, excludeCnt int
	for id, ep := range equList {
		if inventory.IsAvatarTemplate(id) {
			continue
		}
		meta, ok := parseEquipMeta(a, ep, excludeSoul, id)
		if !ok {
			continue
		}
		items[id] = meta
		if meta[2]&1 != 0 {
			excludeCnt++
		}
		if meta[2]&2 != 0 {
			impossibleCnt++
		}
	}

	cat := disjointCatalogFile{
		Source: a.Snapshot().Checksum,
		Items:  items,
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
	log.Printf("disjoint source=%s equ_total=%d exported=%d exclude_soul=%d impossible=%d sample_101010374=%v size=%d bytes",
		cat.Source, len(equList), len(cat.Items), excludeCnt, impossibleCnt, items[101010374], info.Size())
}
