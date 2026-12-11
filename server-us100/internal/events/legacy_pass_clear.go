package events

import (
	"fmt"

	"dfolan/internal/catalog"
)

// LegacyPassAssignment is a server-selected row and period, not a command
// operand. Choosing assignments is distinct from validating a dungeon fact.
type LegacyPassAssignment struct {
	Group  string
	ID     uint32
	Period string
}

const (
	DungeonRankS   byte = 80
	DungeonRankSS  byte = 90
	DungeonRankSSS byte = 99
)

// LegacyPassClear describes a standard, durably settled run. Event dungeons
// and uncommitted clients must not be converted into this record.
type LegacyPassClear struct {
	DungeonID        uint32
	Proper, Scenario bool
	Rank             byte
}

// CreditDungeonClear updates only assigned source rows with a verified
// predicate. Unknown conditions, stat-dependent counters, and explicit
// destination mismatches stay unchanged. Call it under a per-run receipt.
func (p *LegacyPassProgress) CreditDungeonClear(r catalog.LegacyPassRules, actor int64, assigned []LegacyPassAssignment, week string, clear LegacyPassClear) error {
	if !p.owns(r, actor) {
		return ErrLegacyPassUnbound
	}
	if clear.DungeonID == 0 || week == "" || len(assigned) > len(r.Missions) {
		return fmt.Errorf("invalid pass dungeon settlement")
	}
	type key struct {
		group string
		id    uint32
	}
	missions := make(map[key]catalog.LegacyPassMission, len(r.Missions))
	for _, m := range r.Missions {
		missions[key{m.Group, m.ID}] = m
	}
	seen := make(map[key]bool, len(assigned))
	for _, a := range assigned {
		k := key{a.Group, a.ID}
		if _, exists := missions[k]; !exists || seen[k] || a.Period == "" {
			return fmt.Errorf("unknown, duplicate or undated pass assignment")
		}
		seen[k] = true
	}
	for _, a := range assigned {
		m := missions[key{a.Group, a.ID}]
		var matched bool
		switch {
		case r.Event == 516 && m.Kind == "proper_dungeon_clear":
			matched = clear.Proper
		case r.Event == 516 && m.Kind == "scenario_clear":
			matched = clear.Scenario
		case r.Event == 516 && m.Kind == "sss_rank_clear":
			matched = clear.Rank >= DungeonRankSSS
		case r.Event == 802 && m.Kind == "DungeonClear_ProperLevel":
			matched = clear.Proper
		case r.Event == 802 && m.Kind == "DungeonClear_rankS":
			matched = clear.Rank >= DungeonRankS
		case r.Event == 802 && m.Group == catalog.NewCharacterPassSeasonGroup && m.Kind == "DungeonClear_Index":
			if len(m.Extra) != 3 || m.XP != 0 || m.Extra[1] == 0 || m.Extra[2] != 0 {
				return fmt.Errorf("invalid pass dungeon condition")
			}
			matched = clear.DungeonID == m.Extra[1]
		}
		if matched {
			if _, err := p.CreditMission(r, actor, a.Group, a.ID, a.Period, week, 1); err != nil {
				return err
			}
		}
	}
	return nil
}
