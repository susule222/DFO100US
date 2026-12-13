package character

import (
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
)

//go:embed advancement_skill_grants.generated.json
var advancementGrantManifestJSON []byte

type advancementGrantEntry struct {
	Job         byte   `json:"job"`
	Advancement byte   `json:"advancement"`
	ID          uint16 `json:"id"`
	SHA256      string `json:"sha256"`
}

var advancementGrants = func() struct {
	source   string
	profSHA  map[byte]string
	byJobAdv map[byte]map[byte][]advancementGrantEntry
	set      map[byte]map[byte]map[uint16]string
} {
	var raw struct {
		Source           string          `json:"source"`
		ProfessionSHA256 map[byte]string `json:"profession_sha256"`
		Grants           []advancementGrantEntry
	}
	if err := json.Unmarshal(advancementGrantManifestJSON, &raw); err != nil {
		panic(fmt.Sprintf("decode advancement skill grants: %v", err))
	}
	byJobAdv := map[byte]map[byte][]advancementGrantEntry{}
	set := map[byte]map[byte]map[uint16]string{}
	for _, g := range raw.Grants {
		if byJobAdv[g.Job] == nil {
			byJobAdv[g.Job] = map[byte][]advancementGrantEntry{}
			set[g.Job] = map[byte]map[uint16]string{}
		}
		if set[g.Job][g.Advancement] == nil {
			set[g.Job][g.Advancement] = map[uint16]string{}
		}
		byJobAdv[g.Job][g.Advancement] = append(byJobAdv[g.Job][g.Advancement], g)
		set[g.Job][g.Advancement][g.ID] = g.SHA256
	}
	return struct {
		source   string
		profSHA  map[byte]string
		byJobAdv map[byte]map[byte][]advancementGrantEntry
		set      map[byte]map[byte]map[uint16]string
	}{
		source:   raw.Source,
		profSHA:  raw.ProfessionSHA256,
		byJobAdv: byJobAdv,
		set:      set,
	}
}()

func (s *Service) supportsAdvancementGrants(role storage.Character, state State) bool {
	if s == nil || !s.V224 || s.Learning == nil {
		return false
	}
	if role.ConfigVersion != advancementGrants.source ||
		s.Catalog.Source.Checksum != advancementGrants.source ||
		s.Learning.Source.Checksum != advancementGrants.source {
		return false
	}
	prof, ok := s.Catalog.Professions[role.Profession]
	if !ok || prof.RawSHA256 != advancementGrants.profSHA[role.Profession] || state.SourceSHA256 != prof.RawSHA256 {
		return false
	}
	maxAdv := MaxAdvancement(role.Profession)
	if maxAdv == 0 {
		return state.Advancement == 0 && state.Level >= 1
	}
	return state.Advancement >= 1 && state.Advancement <= maxAdv && state.Level >= 15
}

func (d LearningDefinition) autoGrantRank(level, adv, awk int) byte {
	if !d.ForAdvancementAwakening(adv, awk) {
		return 0
	}
	need := d.rankNeed(1)
	if level < need {
		return 0
	}
	limit := 1
	if maxLv := d.Ints("[maximum level]"); len(maxLv) == 1 {
		limit = maxLv[0]
	}
	if gc := d.growCap(adv, awk); gc > 0 && gc < limit {
		limit = gc
	}
	if limit < 1 {
		return 0
	}
	if il := d.Ints("[interval level]"); len(il) == 1 && il[0] > 0 {
		add := 1
		if al := d.Ints("[add level per interval]"); len(al) == 1 && al[0] > 0 {
			add = al[0]
		}
		rank := 1 + ((level-need)/il[0])*add
		if rank > limit {
			rank = limit
		}
		if rank > 255 {
			rank = 255
		}
		if rank < 1 {
			return 0
		}
		return byte(rank)
	}
	return 1
}

func (s *Service) applyAdvancementSkillGrants(role storage.Character, state State, known map[uint16]byte) {
	if !s.supportsAdvancementGrants(role, state) {
		return
	}
	entries := advancementGrants.byJobAdv[role.Profession][state.Advancement]
	if len(entries) == 0 {
		return
	}
	// Resolve prerequisite chains among projected grants up to 4 passes.
	for pass := 0; pass < 4; pass++ {
		changed := false
		for _, g := range entries {
			d, ok := s.Learning.index[role.Profession][g.ID]
			if !ok || d.SHA256 != g.SHA256 {
				continue
			}
			pre := d.Ints("[pre required skill]")
			if len(pre)%2 != 0 {
				continue
			}
			met := true
			for i := 0; i < len(pre); i += 2 {
				if int(known[uint16(pre[i])]) < pre[i+1] {
					met = false
					break
				}
			}
			if !met {
				continue
			}
			rank := d.autoGrantRank(int(state.Level), int(state.Advancement), int(state.Awakening))
			if rank > known[g.ID] {
				known[g.ID] = rank
				changed = true
			}
		}
		if !changed {
			break
		}
	}
}

func (s *Service) advancementSkillGrants(role storage.Character, state State) []protocol.EntrySkill {
	if !s.supportsAdvancementGrants(role, state) {
		return nil
	}
	known := map[uint16]byte{}
	initRanks := map[uint16]byte{}
	if base, err := initialSkills(state); err == nil {
		for _, v := range base {
			known[v.ID] = v.Level
			initRanks[v.ID] = v.Level
		}
	}
	s.applyAdvancementSkillGrants(role, state, known)
	var out []protocol.EntrySkill
	for _, g := range advancementGrants.byJobAdv[role.Profession][state.Advancement] {
		if r := known[g.ID]; r > initRanks[g.ID] {
			out = append(out, protocol.EntrySkill{ID: g.ID, Level: r})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func allIntsZero(vals []int) bool {
	for _, v := range vals {
		if v != 0 {
			return false
		}
	}
	return true
}

func (s *Service) isUneditableAutoSkill(role storage.Character, adv byte, id uint16, d LearningDefinition) bool {
	if il := d.Ints("[interval level]"); len(il) > 0 {
		return true
	}
	if d.IsTechnique() {
		spc := d.Ints("[special purchase cost]")
		if len(spc) > 0 && allIntsZero(spc) {
			return true
		}
	} else {
		pc := d.Ints("[purchase cost]")
		if len(pc) == 0 || allIntsZero(pc) {
			return true
		}
	}
	return s != nil && s.V224 && advancementGrants.set[role.Profession][adv][id] == d.SHA256
}
