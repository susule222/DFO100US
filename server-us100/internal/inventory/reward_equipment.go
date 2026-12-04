package inventory

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
)

// WithScriptedRewardEquipment extends lookup, durability and bag/wear
// support, but not either ordinary loot pool. This makes an event award a
// usable real item without letting it appear in unrelated dungeons.
func (c *EquipmentCatalog) WithScriptedRewardEquipment(source string, records map[uint32]catalog.ScriptRecord) (*EquipmentCatalog, error) {
	if c == nil || len(source) != 64 || c.Source.Checksum != source || len(records) == 0 {
		return nil, fmt.Errorf("reward-only equipment source mismatch")
	}
	out := *c
	out.index = maps.Clone(c.index)
	if out.index == nil {
		out.index = map[uint32]EquipmentDefinition{}
	}
	out.Rows = slices.Clone(c.Rows)
	ids := slices.Sorted(maps.Keys(records))
	for _, id := range ids {
		s := records[id]
		if id == 0 || len(s.SHA256) != 64 || path.Clean(s.Path) != s.Path ||
			!strings.HasPrefix(s.Path, "equipment/") || path.Ext(s.Path) != ".equ" {
			return nil, fmt.Errorf("invalid reward-only equipment identity %d", id)
		}
		prior, exists := out.index[id]
		if exists {
			if prior.Path != s.Path || prior.SHA256 != s.SHA256 {
				return nil, fmt.Errorf("reward-only equipment source collision %d", id)
			}
		} else {
			row := EquipmentDefinition{ID: id, Path: s.Path, SHA256: s.SHA256,
				RewardOnly: true, Fields: map[string][]pvf.Token{}}
			tag := ""
			for _, cell := range s.Cells {
				if cell.Type == 3 {
					tag = cell.Text
				} else if tag != "" {
					row.Fields[tag] = append(row.Fields[tag], cell)
				}
			}
			out.index[id] = row
			out.Rows = append(out.Rows, row)
		}
		if _, err := out.Reward(id); err != nil {
			return nil, fmt.Errorf("reward-only equipment %d: %w", id, err)
		}
	}
	return &out, nil
}
