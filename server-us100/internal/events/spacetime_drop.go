package events

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"slices"

	"dfolan/internal/catalog"
)

func (t SpacetimeTerminalTable) Allows(a SpacetimeDropAward) bool {
	if a.Template == 0 {
		return a.Amount == 0
	}
	if a.Amount == 1 && (slices.Contains(t.epic, a.Template) || slices.Contains(t.mythic, a.Template)) {
		return true
	}
	for _, row := range t.extra {
		if a.Template == row.Template && a.Amount == row.Amount {
			return true
		}
	}
	return false
}

type SpacetimeDropAward struct {
	Template, Amount uint32
}

type SpacetimeTerminalTable struct {
	route   catalog.LegacySpacetimeRoute
	weights [4]uint32
	epic    []uint32
	mythic  []uint32
	extra   []catalog.LegacySpacetimePoolExtra
}

const spacetimeDropScale = 1_000_000

func BuildSpacetimeTerminalTable(r catalog.LegacySpacetimeRules, dungeon uint32) (SpacetimeTerminalTable, error) {
	var t SpacetimeTerminalTable
	if dungeon == catalog.SpacetimeFinalDungeon {
		return t, fmt.Errorf("Spacetime finale only issues the original quest reward")
	}
	for _, route := range r.Routes {
		if route.ID == dungeon {
			if t.route.ID != 0 {
				return t, fmt.Errorf("duplicate Spacetime route")
			}
			t.route = route
		}
	}
	if t.route.ID == 0 || t.route.Era > 2 || (t.route.Band != "normal" && t.route.Band != "upgrade") {
		return t, fmt.Errorf("unknown Spacetime drop route")
	}
	pools := map[uint32]catalog.LegacySpacetimePool{}
	for _, p := range r.DropPools {
		if p.Index == 0 || pools[p.Index].Index != 0 {
			return t, fmt.Errorf("duplicate Spacetime drop pool")
		}
		pools[p.Index] = p
	}
	profiles := 0
	for _, p := range r.DropProfiles {
		if p.Band != t.route.Band {
			continue
		}
		profiles++
		ids := p.Indices[t.route.Era]
		if ids != [4]uint32{0, 1 + uint32(t.route.Era), 4, 5} {
			return t, fmt.Errorf("invalid indexed Spacetime rarity pools")
		}
		t.weights = p.Weights
		t.epic, t.mythic, t.extra = pools[ids[1]].Items, pools[ids[2]].Items, pools[ids[3]].Extras
	}
	var sum, extraSum uint64
	for _, w := range t.weights {
		sum += uint64(w)
	}
	for _, row := range t.extra {
		if row.Template == 0 || row.Amount == 0 || row.Weight == 0 {
			return t, fmt.Errorf("invalid Spacetime material pool")
		}
		extraSum += uint64(row.Weight)
	}
	if profiles != 1 || sum != spacetimeDropScale || extraSum != spacetimeDropScale ||
		len(t.epic) == 0 || len(t.mythic) == 0 {
		return t, fmt.Errorf("incomplete Spacetime drop table")
	}
	for _, ids := range [][]uint32{t.epic, t.mythic} {
		seen := map[uint32]bool{}
		for _, id := range ids {
			if id == 0 || seen[id] {
				return t, fmt.Errorf("invalid or duplicate Spacetime drop template")
			}
			seen[id] = true
		}
	}
	return t, nil
}

// Roll evaluates one isolated terminal drop. The rarity and reward weights
// come from the source. This is not a claim that the separate boss/bind
// scalars enforce the same frequency in the historical server.
func (t SpacetimeTerminalTable) Roll() (SpacetimeDropAward, error) {
	return t.roll(func(limit uint32) (uint32, error) {
		v, err := rand.Int(rand.Reader, big.NewInt(int64(limit)))
		if err != nil {
			return 0, err
		}
		return uint32(v.Int64()), nil
	})
}

func (t SpacetimeTerminalTable) roll(draw func(uint32) (uint32, error)) (SpacetimeDropAward, error) {
	r, err := draw(spacetimeDropScale)
	if err != nil || r >= spacetimeDropScale || t.route.ID == 0 {
		return SpacetimeDropAward{}, fmt.Errorf("invalid Spacetime rarity draw: %v", err)
	}
	for i, weight := range t.weights {
		if r >= weight {
			r -= weight
			continue
		}
		switch i {
		case 0:
			// The explicit index 0 has no source reward pool. No generic loot.
			return SpacetimeDropAward{}, nil
		case 1, 2:
			pool := t.epic
			if i == 2 {
				pool = t.mythic
			}
			n, err := draw(uint32(len(pool)))
			if err != nil || n >= uint32(len(pool)) {
				return SpacetimeDropAward{}, fmt.Errorf("invalid Spacetime equipment draw: %v", err)
			}
			return SpacetimeDropAward{pool[n], 1}, nil
		case 3:
			n, err := draw(spacetimeDropScale)
			if err != nil || n >= spacetimeDropScale {
				return SpacetimeDropAward{}, fmt.Errorf("invalid Spacetime material draw: %v", err)
			}
			for _, row := range t.extra {
				if n < row.Weight {
					return SpacetimeDropAward{row.Template, row.Amount}, nil
				}
				n -= row.Weight
			}
		}
	}
	return SpacetimeDropAward{}, fmt.Errorf("Spacetime drop draw did not resolve")
}

// RollNonEmpty evaluates one terminal drop guaranteed to yield a non-empty,
// unblocked reward. Rarity weights for epic/mythic are preserved, while the
// empty normal-tier mass (case 0) and etc-tier mass (case 3) draw
// proportionally from the unblocked extra material rows.
func (t SpacetimeTerminalTable) RollNonEmpty(blocked map[uint32]bool) (SpacetimeDropAward, error) {
	return t.rollNonEmpty(blocked, func(limit uint32) (uint32, error) {
		v, err := rand.Int(rand.Reader, big.NewInt(int64(limit)))
		if err != nil {
			return 0, err
		}
		return uint32(v.Int64()), nil
	})
}

func (t SpacetimeTerminalTable) rollNonEmpty(blocked map[uint32]bool, draw func(uint32) (uint32, error)) (SpacetimeDropAward, error) {
	r, err := draw(spacetimeDropScale)
	if err != nil || r >= spacetimeDropScale || t.route.ID == 0 {
		return SpacetimeDropAward{}, fmt.Errorf("invalid Spacetime rarity draw: %v", err)
	}
	drawMaterial := func() (SpacetimeDropAward, error) {
		var allowedSum uint64
		for _, row := range t.extra {
			if blocked[row.Template] {
				continue
			}
			allowedSum += uint64(row.Weight)
		}
		if allowedSum == 0 || allowedSum > spacetimeDropScale {
			return SpacetimeDropAward{}, fmt.Errorf("no unblocked Spacetime material drops available")
		}
		n, err := draw(uint32(allowedSum))
		if err != nil || uint64(n) >= allowedSum {
			return SpacetimeDropAward{}, fmt.Errorf("invalid Spacetime material draw: %v", err)
		}
		for _, row := range t.extra {
			if blocked[row.Template] {
				continue
			}
			if n < row.Weight {
				return SpacetimeDropAward{row.Template, row.Amount}, nil
			}
			n -= row.Weight
		}
		return SpacetimeDropAward{}, fmt.Errorf("Spacetime material draw did not resolve")
	}
	for i, weight := range t.weights {
		if r >= weight {
			r -= weight
			continue
		}
		switch i {
		case 0, 3:
			return drawMaterial()
		case 1, 2:
			pool := t.epic
			if i == 2 {
				pool = t.mythic
			}
			n, err := draw(uint32(len(pool)))
			if err != nil || n >= uint32(len(pool)) {
				return SpacetimeDropAward{}, fmt.Errorf("invalid Spacetime equipment draw: %v", err)
			}
			return SpacetimeDropAward{pool[n], 1}, nil
		}
	}
	return SpacetimeDropAward{}, fmt.Errorf("Spacetime drop draw did not resolve")
}
