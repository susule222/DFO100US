package character

import (
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"math"
)

// ApplyGain is pure: monster/quest transaction owners use the same current
// source growth and wire bounds before committing their own durable receipt.
func (s *ProgressionService) ApplyGain(current storage.Character, gain uint64) (storage.Character, progression.Advance, error) {
	var state State
	var result progression.Advance
	fail := func(e error) (storage.Character, progression.Advance, error) { return current, result, e }
	if current.ConfigVersion != s.Catalog.Source.Checksum || s.Professions.Source.Checksum != s.Catalog.Source.Checksum {
		return fail(fmt.Errorf("progression source mismatch"))
	}
	if e := json.Unmarshal(current.State, &state); e != nil {
		return fail(e)
	}
	prof, ok := s.Professions.Professions[current.Profession]
	if !ok || prof.RawSHA256 != state.SourceSHA256 || state.Attributes == nil {
		return fail(fmt.Errorf("missing source character attributes"))
	}
	var e error
	result, e = progression.AddExperience(s.Catalog, s.Rules, state.Level, state.Experience, gain)
	if e != nil {
		return fail(e)
	}
	levels := int(result.Level) - int(state.Level)
	if levels > 0 {
		if state.Advancement > 5 {
			return fail(fmt.Errorf("unsupported advancement %d", state.Advancement))
		}
		if len(prof.BaseGrowth) == 0 {
			return fail(fmt.Errorf("missing source base profession growth"))
		}
		for name, v := range prof.BaseGrowth {
			state.Attributes[name] = float32((math.Round(float64(state.Attributes[name])*10) + float64(levels)*math.Round(float64(v)*10)) / 10)
		}
	}
	var tpGain uint32
	for lv := int(state.Level) + 1; lv <= int(result.Level); lv++ {
		if lv >= 50 && lv <= 100 {
			tpGain++
		}
	}
	var nextSP [2]uint16
	for i, sp := range state.SkillPoints {
		next := uint32(sp) + result.SkillPointGain
		if next > 65535 {
			return fail(fmt.Errorf("skill point ledger overflow"))
		}
		nextSP[i] = uint16(next)
	}
	// Credit PvP trees BEFORE mutating PvE SP/TP so legacy single-tree saves
	// migrating Tree 1 from PvE do not receive the same gain twice.
	state.AddPvPSkillPoints(result.SkillPointGain, tpGain)
	state.SkillPoints = nextSP
	if tpGain > 0 {
		for i, tp := range state.TechniquePoints {
			next := uint32(tp) + tpGain
			if next > 65535 {
				next = 65535
			}
			state.TechniquePoints[i] = uint16(next)
		}
	}
	state.Level, state.Experience = result.Level, result.Experience
	if state.HonorLevel == 0 {
		state.HonorLevel = progression.HonorMinLevel
	}
	if result.OverflowGain > 0 {
		state.HonorLevel, state.HonorExp = progression.AddHonorExperience(state.HonorLevel, state.HonorExp, result.OverflowGain)
	}
	updated, e := json.Marshal(state)
	if e != nil {
		return fail(e)
	}
	var previous, fields map[string]json.RawMessage
	if e = json.Unmarshal(current.State, &previous); e != nil {
		return fail(e)
	}
	if e = json.Unmarshal(updated, &fields); e != nil {
		return fail(e)
	}
	for key, value := range fields {
		previous[key] = value
	}
	updated, e = json.Marshal(previous)
	if e != nil {
		return fail(e)
	}
	current.State = updated
	if _, e = (&Service{Catalog: s.Professions}).EntryAddition(current); e != nil {
		return fail(e)
	}
	return current, result, nil
}
