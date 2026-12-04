package catalog

import (
	"fmt"
	"path"
	"strings"
)

// SpacetimeDropItems keeps the source equipment and material definitions out
// of the regular drop catalogs. Resolve the two identity namespaces separately.
type SpacetimeDropItems struct {
	Equipment map[uint32]ScriptRecord `json:"equipment"`
	Stackable map[uint32]ScriptRecord `json:"stackable"`
}

// ParseSpacetimeDropStackable projects a tightly scoped reward-only stack. The
// caller must have resolved its ID through the original stackable index.
func ParseSpacetimeDropStackable(id uint32, s ScriptRecord) (LootItem, error) {
	t, err := miniGameCells(s.Cells, "stackable type", 2)
	if id == 0 || !strings.HasPrefix(s.Path, "stackable/") || path.Ext(s.Path) != ".stk" ||
		s.Path != path.Clean(s.Path) || len(s.SHA256) != 64 || err != nil || t[0].Type != 6 || t[0].Text == "" || t[1].Type != 0 {
		return LootItem{}, fmt.Errorf("invalid Spacetime drop stackable %d (%s)", id, s.Path)
	}
	limit, _ := lootInt(s.Cells, "[stack limit]")
	if limit < 0 {
		return LootItem{}, fmt.Errorf("invalid Spacetime drop stack limit for %d", id)
	}
	return LootItem{ID: id, Kind: "stackable", StackableType: t[0].Text, StackLimit: uint32(limit), Script: s, RewardOnly: true}, nil
}
