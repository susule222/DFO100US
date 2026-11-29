// fameimport scans all entries in list/equipment.lst and rune entries in list/stackable.lst
// from the read-only US100 PVF archive and emits configs/us100/fame.generated.json.gz
// for CNFameSystem fame calculations (titles, creatures, auras, weapon avatars, artifacts,
// rare/unique avatars, epics, mythics, growth gear, talismans, insignias, and runes).
package main

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/inventory"
	"flag"
	"log"
	"os"
	"runtime/debug"
	"strings"
)

func main() {
	source := flag.String("source", "../runtime/atelier-data/pvf-cache/ba20045c8c0cd0bdff84.inner.pvf", "read-only US100 PVF")
	output := flag.String("output", "configs/us100/fame.generated.json.gz", "generated gzipped fame metadata catalog")
	flag.Parse()

	debug.SetGCPercent(10)

	a, err := pvf.LoadArchive(pvf.Options{Path: *source, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		log.Fatal(err)
	}
	snap := a.Snapshot()
	entries := map[uint32]inventory.FameMeta{}

	// 1. Scan list/equipment.lst (all .equ templates).
	eqIdx, err := catalog.ResolveScript(a, "list/equipment.lst")
	if err != nil {
		log.Fatal(err)
	}
	eqRefs, err := catalog.ParseIndex(eqIdx.Cells)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("scanning %d equipment entries from %s", len(eqRefs), snap.Checksum)

	unknownTables := map[string]int{}
	skippedEq, compactedAvatars, keptEq := 0, 0, 0
	for _, ref := range eqRefs {
		p := ref.Path
		if !strings.HasPrefix(p, "equipment/") {
			p = "equipment/" + p
		}
		s, serr := catalog.ResolveScript(a, p)
		if serr != nil {
			skippedEq++
			continue
		}
		meta, eqType := extractFameMeta(s.Cells, unknownTables)
		if isCompactablePlainAvatar(eqType, meta) {
			compactedAvatars++
			continue
		}
		entries[ref.ID] = meta
		keptEq++
	}

	// 2. Scan list/stackable.lst for [rune] templates.
	stkIdx, err := catalog.ResolveScript(a, "list/stackable.lst")
	if err != nil {
		log.Fatal(err)
	}
	stkRefs, err := catalog.ParseIndex(stkIdx.Cells)
	if err != nil {
		log.Fatal(err)
	}
	keptRunes := 0
	for _, ref := range stkRefs {
		if !inventory.IsRuneTemplate(ref.ID) {
			continue
		}
		p := ref.Path
		if !strings.HasPrefix(p, "stackable/") {
			p = "stackable/" + p
		}
		s, serr := catalog.ResolveScript(a, p)
		if serr != nil {
			continue
		}
		meta, _ := extractFameMeta(s.Cells, unknownTables)
		entries[ref.ID] = meta
		keptRunes++
	}

	fc := &inventory.FameCatalog{
		Source:  snap.Checksum,
		Entries: entries,
	}
	if err := inventory.SaveFameCatalog(*output, fc); err != nil {
		log.Fatal(err)
	}
	info, _ := os.Stat(*output)
	var size int64
	if info != nil {
		size = info.Size()
	}
	log.Printf("wrote %s (%d bytes): eq_kept=%d compacted_avatars=%d skipped=%d runes=%d unknown_tables=%v",
		*output, size, keptEq, compactedAvatars, skippedEq, keptRunes, unknownTables)
}

func extractFameMeta(cells []pvf.Token, unknownTables map[string]int) (inventory.FameMeta, string) {
	var meta inventory.FameMeta
	var grade int32
	var eqType string
	var tag string
	var tagToks []pvf.Token
	seen := map[string]bool{}

	flushTag := func() {
		if tag == "" || len(tagToks) == 0 {
			return
		}
		if tag == "[level linear ability]" {
			if len(tagToks) >= 2 && tagToks[0].Type == 0 && tagToks[1].Type == 0 {
				meta.LinearRanges = append(meta.LinearRanges, tagToks[0].Value, tagToks[1].Value)
			}
			return
		}
		if seen[tag] {
			return
		}
		seen[tag] = true
		switch tag {
		case "[minimum level]":
			if tagToks[0].Type == 0 && tagToks[0].Value > 0 {
				meta.MinLevel = tagToks[0].Value
			}
		case "[grade]":
			if tagToks[0].Type == 0 && tagToks[0].Value > 0 {
				grade = tagToks[0].Value
			}
		case "[rarity]":
			if tagToks[0].Type == 0 && tagToks[0].Value >= 0 {
				meta.Rarity = tagToks[0].Value
			}
		case "[fame table]":
			if len(tagToks) >= 2 && tagToks[1].Type == 0 {
				if tk, ok := inventory.ParseFameTableKind(tagToks[0].Text); ok {
					meta.TableKind = tk
					meta.TableKey = tagToks[1].Value
				} else if unknownTables != nil && tagToks[0].Text != "" {
					unknownTables[tagToks[0].Text]++
				}
			}
		case "[add fame value]":
			if tagToks[0].Type == 0 {
				meta.AddFame = tagToks[0].Value
			}
		case "[equipment type]":
			if tagToks[0].Text != "" {
				eqType = tagToks[0].Text
			}
		}
	}

	for _, t := range cells {
		if t.Type == 3 {
			flushTag()
			tag = t.Text
			tagToks = tagToks[:0]
			continue
		}
		switch tag {
		case "[minimum level]", "[grade]", "[rarity]", "[fame table]", "[add fame value]", "[equipment type]", "[level linear ability]":
			tagToks = append(tagToks, t)
		}
	}
	flushTag()

	if meta.MinLevel == 0 && !strings.Contains(eqType, "avatar") {
		meta.MinLevel = grade
	}
	return meta, eqType
}

func isCompactablePlainAvatar(eqType string, meta inventory.FameMeta) bool {
	if !strings.Contains(eqType, "avatar") {
		return false
	}
	if eqType == "[aurora avatar]" || eqType == "[weapon avatar]" {
		return false
	}
	return meta.Rarity <= 1 && meta.TableKind == inventory.FameTableNone && meta.AddFame == 0 && len(meta.LinearRanges) == 0
}
