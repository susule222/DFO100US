package character

import (
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// LearningCatalog retains current PVF fields and provenance. No foreign-job
// skill IDs or reference-server SP table is merged into this projection.
type LearningDefinition struct {
	Job          byte
	ID           uint16
	Path, SHA256 string
	Fields       map[string][]pvf.Token
}
type LearningCatalog struct {
	Source pvf.ArchiveSnapshot  `json:"source"`
	Rows   []LearningDefinition `json:"rows"`
	index  map[byte]map[uint16]LearningDefinition
}

func LoadLearningCatalog(path string, source string) (*LearningCatalog, error) {
	p, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	var c LearningCatalog
	if e = json.Unmarshal(p, &c); e != nil {
		return nil, e
	}
	if c.Source.Checksum != source || len(c.Rows) == 0 {
		return nil, fmt.Errorf("learning source mismatch")
	}
	c.index = map[byte]map[uint16]LearningDefinition{}
	for _, d := range c.Rows {
		if d.ID == 0 || len(d.SHA256) != 64 || d.Path == "" {
			return nil, fmt.Errorf("invalid source skill")
		}
		if c.index[d.Job] == nil {
			c.index[d.Job] = map[uint16]LearningDefinition{}
		}
		if _, ok := c.index[d.Job][d.ID]; ok {
			return nil, fmt.Errorf("duplicate job skill")
		}
		c.index[d.Job][d.ID] = d
	}
	return &c, nil
}
func (d LearningDefinition) Ints(tag string) []int {
	var out []int
	for _, t := range d.Fields[tag] {
		if t.Type != 0 {
			return nil
		}
		out = append(out, int(t.Value))
	}
	return out
}
func (d LearningDefinition) Active() bool {
	ts := d.Fields["[type]"]
	if len(ts) == 1 {
		return ts[0].Text == "[active]"
	}
	return len(ts) == 0 && (len(d.Ints("[growtype maximum level]")) > 0 || len(d.Ints("[awakening maximum level]")) > 0)
}

// MaxAdvancement returns the highest valid subclass branch index for a base profession.
// Male Slayer (0), Male Gunner (2), Female Mage (3), Male Mage (8), and Female Slayer (11)
// have 5 subclasses; Dark Knight (9) and Creator (10) are Gaiden classes with 0; all others have 4.
func MaxAdvancement(profession byte) byte {
	switch profession {
	case 0, 2, 3, 8, 11:
		return 5
	case 9, 10:
		return 0
	default:
		return 4
	}
}

// IsTechnique reports whether this skill consumes TP rather than SP.
func (d LearningDefinition) IsTechnique() bool {
	return len(d.Fields["[special purchase cost]"]) > 0 || len(d.Fields["[feature skill type]"]) > 0
}

func (d LearningDefinition) validType() bool {
	t := d.Fields["[type]"]
	if len(t) == 1 {
		return t[0].Text == "[active]" || t[0].Text == "[passive]"
	}
	return len(t) == 0 && (len(d.Ints("[growtype maximum level]")) > 0 || len(d.Ints("[awakening maximum level]")) > 0)
}

func (d LearningDefinition) growCap(adv, awakening int) int {
	if caps := d.Ints("[growtype maximum level]"); len(caps) > 0 {
		if adv >= 0 && adv < len(caps) && caps[adv] > 0 {
			return caps[adv]
		}
		if acaps := d.Ints("[awakening maximum level]"); len(acaps) > 0 && awakening >= 1 && awakening <= 3 {
			idx := (awakening-1)*6 + adv
			if idx >= 0 && idx < len(acaps) && acaps[idx] > 0 {
				return acaps[idx]
			}
		}
		return 0
	}
	if acaps := d.Ints("[awakening maximum level]"); len(acaps) > 0 {
		if awakening >= 1 && awakening <= 3 {
			idx := (awakening-1)*6 + adv
			if idx >= 0 && idx < len(acaps) && acaps[idx] > 0 {
				return acaps[idx]
			}
		}
		return 0
	}
	return -1
}

// Explicit source profession eligibility for unlearned skill definitions.
// Existing .chr free grants do not depend on manual learning eligibility.
// In DNF PVF .skl files, [growtype maximum level] (and [awakening maximum level]
// for 1A/2A/3A skills) is the authoritative per-advancement rank cap (0 means
// ineligible, >0 means learnable), whereas [skill fitness growtype] only
// indicates subclass affinity/tab grouping.
func (d LearningDefinition) ForAdvancementAwakening(adv, awakening int) bool {
	if adv < 0 || adv > 5 || awakening < 0 || awakening > 3 {
		return false
	}
	if !d.validType() {
		return false
	}
	if cap := d.growCap(adv, awakening); cap >= 0 {
		return cap > 0
	}
	if grow := d.Ints("[skill fitness growtype]"); len(grow) > 0 {
		for _, g := range grow {
			if g == adv {
				return true
			}
		}
		return false
	}
	return adv >= 1
}

func (d LearningDefinition) ForAdvancement(adv int) bool {
	return d.ForAdvancementAwakening(adv, 0)
}
func (d LearningDefinition) stealParams() (pct, levelAdd int, enabled bool) {
	vals := d.Ints("[steel learning skill]")
	if len(vals) < 4 || vals[0] == 0 {
		return 0, 0, false
	}
	return vals[2], vals[3], true
}

// IsStealSkill reports whether adv/awakening treats this skill as a Steal Skill
// per DFO_unpacked.exe (0x143ee85b0): [steel learning skill][0] != 0 and adv is
// excluded from [skill fitness growtype] (and [skill fitness second growtype] when awakened).
func (d LearningDefinition) IsStealSkill(adv, awakening int) bool {
	if _, _, ok := d.stealParams(); !ok {
		return false
	}
	for _, g := range d.Ints("[skill fitness growtype]") {
		if g == adv {
			return false
		}
	}
	if awakening > 0 {
		for _, g := range d.Ints("[skill fitness second growtype]") {
			if g == adv {
				return false
			}
		}
	}
	return true
}

func applyStealCost(baseCost, pct int) int {
	if pct <= 0 {
		return baseCost
	}
	scaled := int(float32(pct) * float32(0.01) * float32(baseCost))
	if scaled < 1 {
		return 1
	}
	return scaled
}

func (d LearningDefinition) rankNeed(rank int) int {
	req := d.Ints("[required level]")
	need := 1
	if len(req) == 1 {
		need = req[0]
	} else if len(req) > 1 {
		return 1 << 30
	}
	step := d.Ints("[required level range]")
	if rank > 1 && len(step) == 1 && step[0] > 0 {
		need += (rank - 1) * step[0]
	}
	return need
}

func (d LearningDefinition) rankNeedFor(adv, awakening, rank int) int {
	need := d.rankNeed(rank)
	if d.IsStealSkill(adv, awakening) {
		_, levelAdd, _ := d.stealParams()
		need += levelAdd
	}
	return need
}

// SPDiscountQuestID returns the quest ID recorded in [sp discount quest]
// (e.g. 6413 for True Awakening 1 (4/4)), or 0 if the skill has no quest discount.
func (d LearningDefinition) SPDiscountQuestID() int {
	dq := d.Ints("[sp discount quest]")
	if len(dq) < 2 || dq[0] <= 0 {
		return 0
	}
	return dq[0]
}

// SPDiscountForRank returns the SP discount for 1-based rank, clamping to the
// last entry in [sp discount quest][1:] to match DFO_unpacked.exe 0x143ed52e0.
func (d LearningDefinition) SPDiscountForRank(rank int) int {
	if rank < 1 {
		return 0
	}
	dq := d.Ints("[sp discount quest]")
	if len(dq) < 2 {
		return 0
	}
	discounts := dq[1:]
	idx := rank - 1
	if idx >= len(discounts) {
		idx = len(discounts) - 1
	}
	if discounts[idx] <= 0 {
		return 0
	}
	return discounts[idx]
}

// IsZeroCostDiscountedAwakeningSkill reports whether the skill's SP discount
// (unlocked via Q6413/Q12313 or Awakening >= 3) reduces every rank's SP cost to 0,
// making it an auto-scaled zero-SP skill (matching DFO_unpacked.exe 0x1439deb69..0x1439decd4).
func (d LearningDefinition) IsZeroCostDiscountedAwakeningSkill(adv, awakening int, discountActive bool) bool {
	if !(discountActive || awakening >= 3) || d.IsTechnique() || !d.ForAdvancementAwakening(adv, awakening) {
		return false
	}
	if d.SPDiscountQuestID() <= 0 {
		return false
	}
	pc := d.Ints("[purchase cost]")
	if len(pc) == 0 {
		return false
	}
	for i := range pc {
		if pc[i]-d.SPDiscountForRank(i+1) > 0 {
			return false
		}
	}
	return true
}

func (d LearningDefinition) CostWithDiscount(level, advancement, awakening int, discountActive bool, target int, known map[uint16]byte) (int, bool, error) {
	if advancement < 0 || advancement > 5 || awakening < 0 || awakening > 3 || target < 1 || target > 255 || !d.ForAdvancementAwakening(advancement, awakening) {
		return 0, false, fmt.Errorf("unsupported skill advancement/level")
	}
	max := d.Ints("[maximum level]")
	if len(max) != 1 {
		return 0, false, fmt.Errorf("skill learning fields unavailable")
	}
	isTP := d.IsTechnique()
	var cost []int
	if isTP {
		cost = d.Ints("[special purchase cost]")
	} else {
		cost = d.Ints("[purchase cost]")
	}
	if len(cost) == 0 {
		return 0, false, fmt.Errorf("skill learning fields unavailable")
	}
	priceIdx := target - 1
	if priceIdx >= len(cost) {
		priceIdx = len(cost) - 1
	}
	price := cost[priceIdx]
	if price < 0 {
		return 0, false, fmt.Errorf("skill learning fields unavailable")
	}
	if !isTP && d.IsStealSkill(advancement, awakening) {
		pct, _, _ := d.stealParams()
		price = applyStealCost(price, pct)
	} else if !isTP && (discountActive || awakening >= 3) && d.SPDiscountQuestID() > 0 {
		price -= d.SPDiscountForRank(target)
		if price < 0 {
			price = 0
		}
	}
	limit := max[0]
	if gc := d.growCap(advancement, awakening); gc > 0 && gc < limit {
		limit = gc
	}
	need := d.rankNeedFor(advancement, awakening, target)
	if target > limit || level < need {
		return 0, false, fmt.Errorf("character level does not allow skill rank")
	}
	pre := d.Ints("[pre required skill]")
	if len(pre)%2 != 0 {
		return 0, false, fmt.Errorf("invalid skill prerequisite")
	}
	for i := 0; i < len(pre); i += 2 {
		if int(known[uint16(pre[i])]) < pre[i+1] {
			return 0, false, fmt.Errorf("skill prerequisite not learned")
		}
	}
	return price, isTP, nil
}
func (d LearningDefinition) CostWithAwakening(level, advancement, awakening, target int, known map[uint16]byte) (int, bool, error) {
	return d.CostWithDiscount(level, advancement, awakening, awakening >= 3, target, known)
}
func (d LearningDefinition) Cost(level, advancement, target int, known map[uint16]byte) (int, error) {
	price, _, err := d.CostWithAwakening(level, advancement, 0, target, known)
	return price, err
}

// BuildAISkillTrees builds authentic, subclass-filtered [active]+[passive] skill
// trees for a Town/Party AI character (including Armor Mastery, Weapon Mastery,
// Critical Hit, and 1A/2A/3A passives) so the client computes full real stats.
func (c *LearningCatalog) BuildAISkillTrees(prof, adv, awk, level byte) [2][]protocol.EntrySkill {
	var trees [2][]protocol.EntrySkill
	if c == nil || level == 0 {
		return trees
	}
	jobSkills := c.index[prof]
	if len(jobSkills) == 0 {
		return trees
	}
	ownGrants := advancementGrants.set[prof][adv]
	foreignGrant := make(map[uint16]bool)
	if byAdv := advancementGrants.byJobAdv[prof]; byAdv != nil {
		for otherAdv, entries := range byAdv {
			if otherAdv == adv {
				continue
			}
			for _, g := range entries {
				if ownGrants[g.ID] == "" {
					foreignGrant[g.ID] = true
				}
			}
		}
	}

	skills := make([]protocol.EntrySkill, 0, 64)
	for id, d := range jobSkills {
		if id == 504 || id == 505 {
			continue
		}
		// Exclude Holy Ghost Mace (sid=258) on M.Crusader (job=4, adv=1) because
		// learning it disables Glorious Bless (sid=45) and party-buffer mode.
		if prof == 4 && adv == 1 && id == 258 {
			continue
		}
		if d.IsTechnique() {
			continue
		}
		if !d.ForAdvancementAwakening(int(adv), int(awk)) {
			continue
		}
		if d.IsStealSkill(int(adv), int(awk)) {
			continue
		}
		if foreignGrant[id] {
			continue
		}
		if adv >= 1 && strings.Contains(strings.ToLower(d.Path), "armormastery") {
			caps := d.Ints("[growtype maximum level]")
			isOwnMastery := ownGrants[id] != "" || (len(caps) > int(adv) && caps[0] == 0 && caps[int(adv)] > 0)
			if !isOwnMastery {
				continue
			}
		}
		need1 := d.rankNeed(1)
		if int(level) < need1 {
			continue
		}
		limit := 1
		if maxLv := d.Ints("[maximum level]"); len(maxLv) == 1 && maxLv[0] > 0 {
			limit = maxLv[0]
		}
		if gc := d.growCap(int(adv), int(awk)); gc > 0 && gc < limit {
			limit = gc
		}
		rank := 1
		if ar := d.autoGrantRank(int(level), int(adv), int(awk)); ar > 0 && len(d.Ints("[interval level]")) == 1 {
			rank = int(ar)
		} else {
			step := 1
			if s := d.Ints("[required level range]"); len(s) == 1 && s[0] > 0 {
				step = s[0]
			}
			rank = 1 + (int(level)-need1)/step
		}
		if rank < 1 {
			rank = 1
		}
		if rank > limit {
			rank = limit
		}
		if rank > 255 {
			rank = 255
		}
		skills = append(skills, protocol.EntrySkill{ID: id, Level: byte(rank)})
	}
	sort.Slice(skills, func(i, j int) bool {
		return skills[i].ID < skills[j].ID
	})
	trees[0] = skills
	trees[1] = skills
	return trees
}
