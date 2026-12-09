package inventory

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"sort"
	"sync"
)

//go:embed enchant_beads.bin.gz
var enchantBeadsGZ []byte

// BeadCardOption is one Monster Card target inside a US100 [enchant waste] bead.
type BeadCardOption struct {
	CardID uint32
	Weight uint32
}

type enchantBeadEntry struct {
	beadID uint32
	cards  []BeadCardOption
}

type monsterCardBand struct {
	start uint32
	end   uint32
}

var (
	enchantBeadsOnce  sync.Once
	enchantBeadRows   []enchantBeadEntry
	monsterCardRanges []monsterCardBand
)

func loadEnchantBeadTables() {
	enchantBeadsOnce.Do(func() {
		gz, err := gzip.NewReader(bytes.NewReader(enchantBeadsGZ))
		if err != nil {
			return
		}
		defer gz.Close()
		br := bufio.NewReader(gz)

		beadCount, err := binary.ReadUvarint(br)
		if err != nil || beadCount > 1<<20 {
			return
		}
		rows := make([]enchantBeadEntry, 0, beadCount)
		var prevBead uint64
		for i := uint64(0); i < beadCount; i++ {
			delta, err := binary.ReadUvarint(br)
			if err != nil {
				return
			}
			prevBead += delta
			optCount, err := binary.ReadUvarint(br)
			if err != nil || optCount > 4096 {
				return
			}
			opts := make([]BeadCardOption, 0, optCount)
			for j := uint64(0); j < optCount; j++ {
				cid, err := binary.ReadUvarint(br)
				if err != nil {
					return
				}
				w, err := binary.ReadUvarint(br)
				if err != nil {
					return
				}
				if w == 0 {
					w = 1
				}
				opts = append(opts, BeadCardOption{CardID: uint32(cid), Weight: uint32(w)})
			}
			rows = append(rows, enchantBeadEntry{beadID: uint32(prevBead), cards: opts})
		}
		enchantBeadRows = rows

		bandCount, err := binary.ReadUvarint(br)
		if err != nil || bandCount > 1<<20 {
			return
		}
		bands := make([]monsterCardBand, 0, bandCount)
		var prevEnd uint64
		for i := uint64(0); i < bandCount; i++ {
			delta, err := binary.ReadUvarint(br)
			if err != nil {
				return
			}
			span, err := binary.ReadUvarint(br)
			if err != nil {
				return
			}
			start := prevEnd + delta
			end := start + span
			bands = append(bands, monsterCardBand{start: uint32(start), end: uint32(end)})
			prevEnd = end
		}
		monsterCardRanges = bands
	})
}

func findEnchantBead(beadTemplate uint32) ([]BeadCardOption, bool) {
	if beadTemplate == 0 {
		return nil, false
	}
	loadEnchantBeadTables()
	idx := sort.Search(len(enchantBeadRows), func(i int) bool {
		return enchantBeadRows[i].beadID >= beadTemplate
	})
	if idx < len(enchantBeadRows) && enchantBeadRows[idx].beadID == beadTemplate {
		return enchantBeadRows[idx].cards, true
	}
	return nil, false
}

// IsEnchantBeadTemplate reports whether template id is one of the 2,585 native
// US100 PVF [enchant waste] beads.
func IsEnchantBeadTemplate(id uint32) bool {
	_, ok := findEnchantBead(id)
	return ok
}

// IsMonsterCardTemplate reports whether template id is one of the 6,925 native
// US100 PVF [monster card] items.
func IsMonsterCardTemplate(id uint32) bool {
	if id == 0 {
		return false
	}
	loadEnchantBeadTables()
	idx := sort.Search(len(monsterCardRanges), func(i int) bool {
		return monsterCardRanges[i].end >= id
	})
	return idx < len(monsterCardRanges) && monsterCardRanges[idx].start <= id && id <= monsterCardRanges[idx].end
}

// ResolveBeadEnchantCard resolves a US100 [enchant waste] bead template ID to
// the target Monster Card template ID stored in 0xb1[+0x0e] (EnchantCard).
//
// For single-card beads, returns its exact [monster card id].
// For multi-card / [monster card id drop prob] beads: if selectedCardID is one
// of the bead's configured cards, returns selectedCardID; otherwise selects by
// weighted distribution using seed.
func ResolveBeadEnchantCard(beadTemplate, selectedCardID uint32, seed uint64) (uint32, bool) {
	opts, ok := findEnchantBead(beadTemplate)
	if !ok || len(opts) == 0 {
		if IsMonsterCardTemplate(beadTemplate) {
			return beadTemplate, true
		}
		return 0, false
	}
	if selectedCardID != 0 {
		for _, opt := range opts {
			if opt.CardID == selectedCardID {
				return opt.CardID, true
			}
		}
	}
	if len(opts) == 1 {
		return opts[0].CardID, true
	}
	var total uint64
	for _, opt := range opts {
		total += uint64(opt.Weight)
	}
	if total == 0 {
		return opts[0].CardID, true
	}
	pick := seed % total
	var acc uint64
	for _, opt := range opts {
		acc += uint64(opt.Weight)
		if pick < acc {
			return opt.CardID, true
		}
	}
	return opts[0].CardID, true
}
