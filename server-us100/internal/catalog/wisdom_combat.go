package catalog

import (
	"fmt"

	"dfolan/internal/catalog/pvf"
)

type LegacyWisdomSet struct {
	ID      uint32
	Options map[uint8][4]int32 // Source thresholds: 2/3/5 equipped pieces.
}

type LegacyWisdomFieldDrop struct {
	Scale   uint32
	Weights [3]uint32 // In source order: nomal, epic, mysthic.
	RawTail [3]uint32 // The meaning of the third cell of each row is unverified.
}

func parseWisdomCombatSources(c []pvf.Token) ([]LegacyWisdomSet, LegacyWisdomFieldDrop, error) {
	var drop LegacyWisdomFieldDrop
	row, err := miniGameCells(c, "field drop", 10)
	if err != nil || row[0].Type != 0 || row[0].Value <= 0 || row[0].Value > 1000000 {
		return nil, drop, fmt.Errorf("invalid Wisdom field drop scale")
	}
	drop.Scale = uint32(row[0].Value)
	var total uint64
	for i, name := range []string{"nomal", "epic", "mysthic"} {
		entry := row[1+3*i : 4+3*i]
		pair, err := legacyInts(entry[1:])
		if err != nil || legacyText(entry[0]) != name || pair[0] == 0 {
			return nil, drop, fmt.Errorf("invalid Wisdom field drop row %d", i)
		}
		drop.Weights[i], drop.RawTail[i] = pair[0], pair[1]
		total += uint64(pair[0])
	}
	if total != uint64(drop.Scale) {
		return nil, drop, fmt.Errorf("Wisdom field drop weights do not sum to scale")
	}
	blocks, err := miniGameBlocks(spacetimeSection(c, "set infos"), "set info")
	if err != nil || len(blocks) != 35 {
		return nil, drop, fmt.Errorf("invalid Wisdom set roster")
	}
	seen := map[uint32]bool{}
	sets := make([]LegacyWisdomSet, 0, len(blocks))
	for _, block := range blocks {
		id, err := miniGameNum(block, "index")
		if err != nil || id == 0 || seen[id] {
			return nil, drop, fmt.Errorf("invalid Wisdom set %d", id)
		}
		seen[id] = true
		set := LegacyWisdomSet{ID: id, Options: map[uint8][4]int32{}}
		for _, cutoff := range []uint8{2, 3, 5} {
			opt := spacetimeSection(block, fmt.Sprintf("%d set option", cutoff))
			if cutoff == 5 && len(opt) == 0 {
				continue
			}
			stats, err := wisdomStats(opt)
			if err != nil {
				return nil, drop, fmt.Errorf("invalid Wisdom set %d/%d: %w", id, cutoff, err)
			}
			set.Options[cutoff] = stats
		}
		sets = append(sets, set)
	}
	return sets, drop, nil
}
