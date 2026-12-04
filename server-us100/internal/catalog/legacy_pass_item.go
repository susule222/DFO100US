package catalog

import (
	"fmt"
	"path"
	"strings"
	"time"
)

type LegacyPassItem struct {
	Item           LootItem `json:"item"`
	OriginalExpiry string   `json:"original_expiry,omitempty"`
}

// Read only the previously indexed source script for this exact item. Don't
// promote a reward-only STK to the global drop pool.
func ParseLegacyPassItem(id uint32, s ScriptRecord) (LegacyPassItem, error) {
	kind, err := miniGameCells(s.Cells, "stackable type", 2)
	if err != nil || id == 0 || path.Ext(s.Path) != ".stk" || !strings.HasPrefix(s.Path, "stackable/") ||
		s.Path != path.Clean(s.Path) || len(s.SHA256) != 64 ||
		kind[0].Type != 6 || kind[0].Text == "" || kind[1].Type != 0 {
		return LegacyPassItem{}, fmt.Errorf("invalid pass item template %d (%s)", id, s.Path)
	}
	limit, _ := lootInt(s.Cells, "[stack limit]")
	if limit < 0 {
		return LegacyPassItem{}, fmt.Errorf("invalid pass item stack limit %d", id)
	}
	record := LegacyPassItem{Item: LootItem{ID: id, Kind: "stackable", StackableType: kind[0].Text,
		StackLimit: uint32(limit), RewardOnly: true, Script: s}}
	for i, cell := range s.Cells {
		if cell.Type != 3 || cell.Text != "[expiration date]" {
			continue
		}
		if record.OriginalExpiry != "" || i+1 == len(s.Cells) || s.Cells[i+1].Type != 6 {
			return LegacyPassItem{}, fmt.Errorf("invalid historical pass expiry %d", id)
		}
		record.OriginalExpiry = s.Cells[i+1].Text
		if _, err := time.Parse(time.DateTime, record.OriginalExpiry); err != nil {
			return LegacyPassItem{}, fmt.Errorf("invalid historical pass expiry %d: %w", id, err)
		}
	}
	return record, nil
}
