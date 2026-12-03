package catalog

import (
	"fmt"
	"sort"

	"dfolan/internal/catalog/pvf"
)

// SiroccoHardClearRules records only the final conditions in the two HARD raid
// phases. It is not the complete raid script interpreter (room opening, seals,
// shared HP, party eligibility, failure and retry are separate).
type SiroccoHardClearRules struct {
	Script         RaidAuctionScript `json:"script"`
	MemberLimit    uint32            `json:"member_limit"`
	HardPartyLimit uint32            `json:"hard_party_limit"`
	PhaseOneAll    []uint32          `json:"phase_one_all"`
	PhaseTwoAny    []uint32          `json:"phase_two_any"`
}

type raidTriggerBehavior struct {
	trigger  []pvf.Token
	behavior []pvf.Token
}

func raidTriggerBehaviors(c []pvf.Token) ([]raidTriggerBehavior, error) {
	var pairs []raidTriggerBehavior
	for i := 0; i < len(c); i++ {
		if !raidTag(c[i], "[TRIGGER]") {
			continue
		}
		begin := i + 1
		for i = begin; i < len(c) && !raidTag(c[i], "[/TRIGGER]"); i++ {
			if raidTag(c[i], "[TRIGGER]") {
				return nil, fmt.Errorf("nested raid trigger")
			}
		}
		end := i
		if end+1 >= len(c) || !raidTag(c[end+1], "[BEHAVIOR]") {
			return nil, fmt.Errorf("raid trigger has no adjacent behavior")
		}
		action := end + 2
		for i = action; i < len(c) && !raidTag(c[i], "[/BEHAVIOR]"); i++ {
			if raidTag(c[i], "[TRIGGER]") || raidTag(c[i], "[BEHAVIOR]") {
				return nil, fmt.Errorf("unterminated raid behavior")
			}
		}
		if i >= len(c) {
			return nil, fmt.Errorf("unterminated raid behavior")
		}
		pairs = append(pairs, raidTriggerBehavior{trigger: c[begin:end], behavior: c[action:i]})
	}
	return pairs, nil
}

func raidHasMarker(t []pvf.Token, tag string) bool {
	for _, v := range t {
		if raidTag(v, tag) {
			return true
		}
	}
	return false
}

func raidInt(t pvf.Token, value int32) bool { return t.Type == 0 && t.Value == value }

func raidHardPhaseOne(pairs []raidTriggerBehavior) ([]uint32, error) {
	var required []uint32
	changed := map[uint32]bool{}
	for _, p := range pairs {
		if !raidHasMarker(p.behavior, "[CLEAR PHASE]") {
			continue
		}
		b := p.behavior
		// The native phase completion also commits [1PHASE SUCCESS] = 1.
		if len(b) < 4 || !raidTag(b[len(b)-4], "[SET]") ||
			!raidTag(b[len(b)-3], "[1PHASE SUCCESS]") || !raidInt(b[len(b)-2], 1) ||
			!raidTag(b[len(b)-1], "[CLEAR PHASE]") {
			return nil, fmt.Errorf("unexpected Sirocco hard phase-one success behavior")
		}
		t := p.trigger
		if len(t) != 11 || !raidTag(t[0], "[ON CHANGE DUNGEON STATE]") || t[1].Type != 0 || t[1].Value <= 0 {
			return nil, fmt.Errorf("unexpected Sirocco hard phase-one trigger")
		}
		id := uint32(t[1].Value)
		want := make([]uint32, 0, 3)
		contains := false
		seen := map[uint32]bool{}
		for i := 2; i < len(t); i += 3 {
			if !raidTag(t[i], "[CHECK DUNGEON STATE]") || t[i+1].Type != 0 || t[i+1].Value <= 0 ||
				t[i+2].Type != 6 || t[i+2].Text != "clear" {
				return nil, fmt.Errorf("Sirocco hard phase one must check dungeon state clear")
			}
			d := uint32(t[i+1].Value)
			if seen[d] {
				return nil, fmt.Errorf("duplicate Sirocco hard phase-one dungeon")
			}
			seen[d] = true
			want = append(want, d)
			contains = contains || d == id
		}
		sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
		if !contains || changed[id] {
			return nil, fmt.Errorf("invalid phase-one trigger dungeon %d", id)
		}
		changed[id] = true
		if required == nil {
			required = want
		} else if required[0] != want[0] || required[1] != want[1] || required[2] != want[2] {
			return nil, fmt.Errorf("inconsistent hard phase-one clear requirements")
		}
	}
	if len(required) != 3 || len(changed) != len(required) {
		return nil, fmt.Errorf("incomplete Sirocco hard phase-one trigger coverage")
	}
	return required, nil
}

func raidHardPhaseTwo(pairs []raidTriggerBehavior) ([]uint32, error) {
	var finals []uint32
	seen := map[uint32]bool{}
	terminal := false
	for _, p := range pairs {
		t, b := p.trigger, p.behavior
		if raidHasMarker(b, "[CLEAR PHASE]") {
			if terminal || len(t) != 5 || !raidTag(t[0], "[ON CHANGE SYMBOL]") || !raidTag(t[1], "[SIROCO DIE]") ||
				!raidTag(t[2], "[IF]") || !raidTag(t[3], "[SIROCO DIE]") || !raidInt(t[4], 1) {
				return nil, fmt.Errorf("unexpected Sirocco hard phase-two terminal trigger")
			}
			terminal = true
			continue
		}
		if len(b) != 3 || !raidTag(b[0], "[SET]") || !raidTag(b[1], "[SIROCO DIE]") || !raidInt(b[2], 1) {
			continue
		}
		if len(t) != 5 || !raidTag(t[0], "[ON CLEAR DUNGEON]") || t[1].Type != 0 || t[1].Value <= 0 ||
			!raidTag(t[2], "[IF]") || !raidTag(t[3], "[SIROCO DIE]") || !raidInt(t[4], 0) {
			return nil, fmt.Errorf("unexpected Sirocco hard boss-clear trigger")
		}
		id := uint32(t[1].Value)
		if seen[id] {
			return nil, fmt.Errorf("duplicate Sirocco hard final dungeon")
		}
		seen[id] = true
		finals = append(finals, id)
	}
	if !terminal || len(finals) != 3 {
		return nil, fmt.Errorf("incomplete Sirocco hard phase-two terminal graph")
	}
	sort.Slice(finals, func(i, j int) bool { return finals[i] < finals[j] })
	return finals, nil
}

func siroccoHardRules(s ScriptRecord) (out SiroccoHardClearRules, err error) {
	out.Script = raidScriptInfo(s)
	for _, field := range []struct {
		tag string
		out *uint32
	}{
		{"[RAID MEMBER MAX]", &out.MemberLimit},
		{"[HARD RAID PARTY MAX]", &out.HardPartyLimit},
	} {
		value, err := raidInline(s.Cells, field.tag)
		if err != nil || len(value) != 1 || value[0].Type != 0 || value[0].Value <= 0 || value[0].Value > 64 {
			return out, fmt.Errorf("invalid Sirocco %s", field.tag)
		}
		*field.out = uint32(value[0].Value)
	}
	phases, err := raidBlocks(s.Cells, "[RAID PHASE OF HARDMODE]")
	if err != nil || len(phases) != 2 {
		return out, fmt.Errorf("expected two hard raid phase blocks: %v", err)
	}
	pairs, err := raidTriggerBehaviors(phases[0])
	if err != nil {
		return out, err
	}
	out.PhaseOneAll, err = raidHardPhaseOne(pairs)
	if err != nil {
		return out, err
	}
	pairs, err = raidTriggerBehaviors(phases[1])
	if err != nil {
		return out, err
	}
	out.PhaseTwoAny, err = raidHardPhaseTwo(pairs)
	return out, err
}
