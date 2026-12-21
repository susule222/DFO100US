package inventory

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"sync"

	"dfolan/internal/game/protocol"
)

//go:embed emblem_pools.json.gz
var emblemPoolsGZ []byte

type emblemPoolsData struct {
	Uncommon    []uint32 `json:"uncommon"`
	Rare        []uint32 `json:"rare"`
	Unique      []uint32 `json:"unique"`
	Platinum    []uint32 `json:"platinum"`
	PlatinumAll []uint32 `json:"platinum_all"`
}

var (
	emblemPoolsOnce sync.Once
	emblemPools     emblemPoolsData
	emblemGradeMap  map[uint32]byte
)

func loadEmblemPools() {
	emblemPoolsOnce.Do(func() {
		gr, err := gzip.NewReader(bytes.NewReader(emblemPoolsGZ))
		if err != nil {
			return
		}
		defer gr.Close()
		var d emblemPoolsData
		if err := json.NewDecoder(gr).Decode(&d); err != nil {
			return
		}
		m := make(map[uint32]byte, len(d.Uncommon)+len(d.Rare)+len(d.Unique)+len(d.PlatinumAll))
		for _, id := range d.PlatinumAll {
			m[id] = 4
		}
		for _, id := range d.Unique {
			m[id] = 3
		}
		for _, id := range d.Rare {
			m[id] = 2
		}
		for _, id := range d.Uncommon {
			m[id] = 1
		}
		emblemPools = d
		emblemGradeMap = m
	})
}

// EmblemGrade returns the synthesis/disassembly grade of a US100 emblem template:
//
//	1 = Uncommon (闪耀), 2 = Rare (华丽), 3 = Unique (灿烂), 4 = Platinum (白金),
//	0 = not an emblem.
func EmblemGrade(template uint32) byte {
	loadEmblemPools()
	if g, ok := emblemGradeMap[template]; ok {
		return g
	}
	if !IsEmblemTemplate(template) {
		return 0
	}
	switch {
	case template >= 490706338 && template <= 490706386: // Linglong
		return 3
	case template >= 2540000 && template <= 2549999:
		return 4
	default:
		return 2
	}
}

// EmblemPool returns the PVF-backed candidate template IDs for grade 1..4
// (defaulting to grade 2 if out of range).
func EmblemPool(grade byte) []uint32 {
	loadEmblemPools()
	switch grade {
	case 1:
		return emblemPools.Uncommon
	case 2:
		return emblemPools.Rare
	case 3:
		return emblemPools.Unique
	case 4:
		return emblemPools.Platinum
	default:
		return emblemPools.Rare
	}
}

// IsRareAvatarForDisjoint reports whether an avatar qualifies for the rare
// disassembly yield tier (3 emblems + higher Unique/Platinum rates).
func IsRareAvatarForDisjoint(template uint32, catalogRarity int32) bool {
	if IsCloneAvatarTemplate(template) || catalogRarity >= 3 {
		return true
	}
	sockets := DefaultAvatarEmblemSockets(template)
	for _, s := range sockets {
		if s.Color == protocol.EmblemColorPlatinum {
			return true
		}
	}
	return false
}
