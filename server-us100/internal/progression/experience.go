package progression

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"encoding/json"
	"fmt"
	"math"
	"os"
)

// These configurable compatibility rules originate in the supplied90 server.
// They are not asserted to be the private official rules of the current DFO.
type Rules struct {
	Model           string          `json:"model"`
	ReferenceSHA256 string          `json:"reference_sha256"`
	LevelCap        byte            `json:"level_cap"`
	NamedMultiplier float32         `json:"named_multiplier"`
	Penalty         map[int]float32 `json:"monster_minus_character_level_rates"`
	OutsidePenalty  float32         `json:"outside_level_range_rate"`
}

func LoadRules(path string) (Rules, error) {
	var r Rules
	b, e := os.ReadFile(path)
	if e != nil {
		return r, e
	}
	if e = json.Unmarshal(b, &r); e != nil {
		return r, e
	}
	if r.Model != "reference90-solo-v1" || len(r.ReferenceSHA256) != 64 || r.LevelCap < 2 || r.NamedMultiplier <= 0 || len(r.Penalty) == 0 {
		return r, fmt.Errorf("incomplete experience compatibility rules")
	}
	for _, v := range append([]float32{r.NamedMultiplier, r.OutsidePenalty}, mapValues(r.Penalty)...) {
		if !finite(v) {
			return r, fmt.Errorf("invalid rule rate")
		}
	}
	return r, nil
}
func mapValues(m map[int]float32) []float32 {
	a := make([]float32, 0, len(m))
	for _, v := range m {
		a = append(a, v)
	}
	return a
}
func finite(v float32) bool { return v >= 0 && !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) }
func section(c []pvf.Token, name string) []pvf.Token {
	var r []pvf.Token
	on := false
	for _, v := range c {
		if v.Type == 3 {
			on = v.Text == name
			continue
		}
		if on {
			r = append(r, v)
		}
	}
	return r
}

// IsNamedMonster reports whether m is classified as a named/elite monster in
// dungeon d via Rank 2 or the dungeon script's [named monster] list.
func IsNamedMonster(d catalog.DungeonDefinition, m protocol.DungeonMonster) bool {
	if protocol.CombatMonsterRank(m.Rank) == 2 {
		return true
	}
	for _, t := range section(d.Script.Cells, "[named monster]") {
		if t.Type == 0 && uint32(t.Value) == m.Template {
			return true
		}
	}
	return false
}

func MonsterGain(c catalog.Progression, r Rules, d catalog.DungeonDefinition, m protocol.DungeonMonster, level, difficulty byte) (uint64, error) {
	if m.NonCombat {
		return 0, nil
	}
	if level == 0 || m.Level == 0 || (m.Rank > 3 && !protocol.IsAICharacterRank(m.Rank)) || int(difficulty) >= len(c.DifficultyRates) || len(c.MonsterRates) == 0 {
		return 0, fmt.Errorf("invalid monster experience source")
	}
	combatRank := protocol.CombatMonsterRank(m.Rank)
	base, ok := c.MonsterExperience[uint16(m.Level)]
	if !ok {
		return 0, fmt.Errorf("missing monster level table")
	}
	weight := float32(1)
	if cells := section(d.Script.Cells, "[experience increasing point]"); len(cells) > 0 {
		if len(cells) != 1 {
			return 0, fmt.Errorf("ambiguous dungeon experience weight")
		}
		switch cells[0].Type {
		case 0:
			weight = float32(cells[0].Value)
		case 2:
			weight = cells[0].Number
		default:
			return 0, fmt.Errorf("invalid dungeon weight")
		}
	}
	rank := 0
	if int(combatRank) < len(c.MonsterRates) {
		rank = int(combatRank)
	}
	rate := c.MonsterRates[rank]
	named := combatRank == 2
	for _, t := range section(d.Script.Cells, "[named monster]") {
		if t.Type != 0 {
			return 0, fmt.Errorf("invalid named monster list")
		}
		if uint32(t.Value) == m.Template {
			named = true
		}
	}
	if named || (int(combatRank) >= len(c.MonsterRates) && combatRank > 0) {
		rate *= r.NamedMultiplier
	}
	penalty, ok := r.Penalty[int(m.Level)-int(level)]
	if !ok {
		penalty = r.OutsidePenalty
	}
	product := func(v float32, max float64) (uint64, error) {
		if !finite(v) || float64(v) > max {
			return 0, fmt.Errorf("experience product out of range")
		}
		return uint64(v), nil
	}
	// Preserve reference C# float32 truncation at each documented boundary.
	v, e := product(float32(base)*weight, math.MaxInt32)
	if e != nil {
		return 0, e
	}
	v, e = product(float32(v)*c.DifficultyRates[difficulty]*rate, math.MaxInt32)
	if e != nil {
		return 0, e
	}
	return product(float32(v)*penalty, math.MaxUint32)
}

const (
	HonorMinLevel uint32 = 1
	HonorMaxLevel uint32 = 305
	HonorExpStep  uint64 = 10_000_000
)

// AddHonorExperience advances Honor/Training level and EXP matching
// etc/honorlevel.etc (Lv.N -> Lv.N+1 requires N * 10,000,000 EXP, capped at 305).
func AddHonorExperience(level uint32, exp uint64, gain uint64) (uint32, uint64) {
	if level < HonorMinLevel {
		level = HonorMinLevel
	}
	if level > HonorMaxLevel {
		level = HonorMaxLevel
	}
	if math.MaxUint64-exp < gain {
		exp = math.MaxUint64
	} else {
		exp += gain
	}
	for level < HonorMaxLevel {
		req := uint64(level) * HonorExpStep
		if exp < req {
			break
		}
		exp -= req
		level++
	}
	if level == HonorMaxLevel {
		maxCap := uint64(HonorMaxLevel-1) * HonorExpStep
		if exp > maxCap {
			exp = maxCap
		}
	}
	return level, exp
}

type Advance struct {
	Level          byte
	Experience     uint64
	SkillPointGain uint32
	OverflowGain   uint64
}

func AddExperience(c catalog.Progression, r Rules, level byte, total, gain uint64) (Advance, error) {
	out := Advance{Level: level, Experience: total}
	if level == 0 || level > r.LevelCap || int(r.LevelCap)-1 > len(c.Thresholds) || math.MaxUint64-total < gain {
		return out, fmt.Errorf("invalid experience ledger or cap")
	}
	if level > 1 && total < c.Thresholds[int(level)-2] {
		return out, fmt.Errorf("level exceeds cumulative experience")
	}
	out.Experience += gain
	for out.Level < r.LevelCap && out.Experience >= c.Thresholds[int(out.Level)-1] {
		out.Level++
		sp, ok := c.SkillPoints[uint16(out.Level)]
		if !ok {
			return Advance{}, fmt.Errorf("missing crossed-level SP row")
		}
		out.SkillPointGain += uint32(sp)
	}
	if out.Level == r.LevelCap && int(r.LevelCap)-1 < len(c.Thresholds) {
		capTotal := c.Thresholds[int(r.LevelCap)-1]
		if level == r.LevelCap {
			out.OverflowGain = gain
		} else if out.Experience > capTotal {
			out.OverflowGain = out.Experience - capTotal
		}
		if out.Experience > capTotal {
			out.Experience = capTotal
		}
	}
	return out, nil
}
