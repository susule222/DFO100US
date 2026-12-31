package character

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// PvPSkillTreeState stores an isolated dual-tree Arena / PvP skill state so PvP
// learning, auto-allocate (CMD 29 mode=3), reset (CMD 483 mode=2/3), hotbar
// moves (CMD 28), custom commands (CMD 331), and Dark Knight combos (CMD 500/502)
// never mutate PvE Tree 0 or Tree 1.
type PvPSkillTreeState struct {
	SkillPoints      [2]uint16              `json:"skill_points,omitempty"`
	TechniquePoints  [2]uint16              `json:"technique_points,omitempty"`
	LearnedSkills    [2]map[uint16]byte     `json:"learned_skills,omitempty"`
	SkillSlots       [2]map[uint16]uint16   `json:"skill_slots,omitempty"`
	SkillCommands    [2]map[uint16][]byte   `json:"custom_skill_commands,omitempty"`
	DarkKnightCombos [2]map[uint16][]uint16 `json:"dark_knight_combos,omitempty"`
	TacticianRanks   map[uint16]map[int]int `json:"tactician_paid_ranks,omitempty"`
	// Internal marker (not serialized) set when unmarshaling legacy single-tree JSON
	// so Tree 1 can be lazily seeded from PvE Tree 1 on first EnsurePvPSkills call.
	legacyTree1Pending bool
}

// UnmarshalJSON decodes both the current dual-tree ([2]) format and the legacy
// single-tree format persisted before dual-tree support was added.
func (p *PvPSkillTreeState) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	isArray := func(b json.RawMessage) bool {
		for _, c := range b {
			switch c {
			case ' ', '\t', '\r', '\n':
				continue
			case '[':
				return true
			default:
				return false
			}
		}
		return false
	}

	legacy := false
	if b, ok := raw["skill_points"]; ok && len(b) > 0 && string(b) != "null" {
		if isArray(b) {
			if err := json.Unmarshal(b, &p.SkillPoints); err != nil {
				return err
			}
		} else {
			var v uint16
			if err := json.Unmarshal(b, &v); err != nil {
				return err
			}
			p.SkillPoints[0] = v
			legacy = true
		}
	}
	if b, ok := raw["technique_points"]; ok && len(b) > 0 && string(b) != "null" {
		if isArray(b) {
			if err := json.Unmarshal(b, &p.TechniquePoints); err != nil {
				return err
			}
		} else {
			var v uint16
			if err := json.Unmarshal(b, &v); err != nil {
				return err
			}
			p.TechniquePoints[0] = v
			legacy = true
		}
	}
	if b, ok := raw["learned_skills"]; ok && len(b) > 0 && string(b) != "null" {
		if isArray(b) {
			if err := json.Unmarshal(b, &p.LearnedSkills); err != nil {
				return err
			}
		} else {
			var m map[uint16]byte
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			p.LearnedSkills[0] = m
			legacy = true
		}
	}
	if b, ok := raw["skill_slots"]; ok && len(b) > 0 && string(b) != "null" {
		if isArray(b) {
			if err := json.Unmarshal(b, &p.SkillSlots); err != nil {
				return err
			}
		} else {
			var m map[uint16]uint16
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			p.SkillSlots[0] = m
			legacy = true
		}
	}
	if b, ok := raw["custom_skill_commands"]; ok && len(b) > 0 && string(b) != "null" {
		if isArray(b) {
			if err := json.Unmarshal(b, &p.SkillCommands); err != nil {
				return err
			}
		} else {
			var m map[uint16][]byte
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			p.SkillCommands[0] = m
			legacy = true
		}
	}
	if b, ok := raw["dark_knight_combos"]; ok && len(b) > 0 && string(b) != "null" {
		if err := json.Unmarshal(b, &p.DarkKnightCombos); err != nil {
			return err
		}
	}
	if b, ok := raw["tactician_paid_ranks"]; ok && len(b) > 0 && string(b) != "null" {
		if err := json.Unmarshal(b, &p.TacticianRanks); err != nil {
			return err
		}
	}
	p.legacyTree1Pending = legacy
	return nil
}

func cloneDarkKnightComboMap(src map[uint16][]uint16) map[uint16][]uint16 {
	if len(src) == 0 {
		return nil
	}
	out := make(map[uint16][]uint16, len(src))
	for k, v := range src {
		if len(v) > 0 {
			out[k] = append([]uint16(nil), v...)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneTacticianRanks(src map[uint16]map[int]int) map[uint16]map[int]int {
	if len(src) == 0 {
		return nil
	}
	out := make(map[uint16]map[int]int, len(src))
	for id, ranks := range src {
		if len(ranks) == 0 {
			continue
		}
		cp := make(map[int]int, len(ranks))
		for lv, cost := range ranks {
			cp[lv] = cost
		}
		out[id] = cp
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func copyPvETreeIntoPvP(src *State, pvp *PvPSkillTreeState, i int) {
	pvp.SkillPoints[i] = src.SkillPoints[i]
	pvp.TechniquePoints[i] = src.TechniquePoints[i]
	pvp.LearnedSkills[i] = make(map[uint16]byte, len(src.LearnedSkills[i]))
	for k, v := range src.LearnedSkills[i] {
		pvp.LearnedSkills[i][k] = v
	}
	pvp.SkillSlots[i] = make(map[uint16]uint16, len(src.SkillSlots[i]))
	for k, v := range src.SkillSlots[i] {
		pvp.SkillSlots[i][k] = v
	}
	pvp.SkillCommands[i] = make(map[uint16][]byte, len(src.SkillCommands[i]))
	for k, v := range src.SkillCommands[i] {
		pvp.SkillCommands[i][k] = append([]byte(nil), v...)
	}
	pvp.DarkKnightCombos[i] = cloneDarkKnightComboMap(src.DarkKnightCombos[i])
}

func clonePvPSkillTree(src *State) *PvPSkillTreeState {
	out := &PvPSkillTreeState{
		TacticianRanks: cloneTacticianRanks(src.TacticianRanks),
	}
	for i := 0; i < 2; i++ {
		copyPvETreeIntoPvP(src, out, i)
	}
	return out
}

// ResetPvPSkillsToState overwrites state.PvPSkills (when already initialized)
// with a fresh deep copy of state's PvE skill trees, avoiding the omitempty
// trap in mergeSkillState when clearing PvP skills on advancement/admin reset.
func ResetPvPSkillsToState(state *State) {
	if state == nil || state.PvPSkills == nil {
		return
	}
	state.PvPSkills = clonePvPSkillTree(state)
}

// EnsurePvPSkills lazily initializes state.PvPSkills by cloning both PvE trees.
// Legacy single-tree saves migrate their Tree 1 from PvE Tree 1 on first access.
func EnsurePvPSkills(state *State) *PvPSkillTreeState {
	if state.PvPSkills == nil {
		state.PvPSkills = clonePvPSkillTree(state)
	}
	if state.PvPSkills.legacyTree1Pending {
		copyPvETreeIntoPvP(state, state.PvPSkills, 1)
		state.PvPSkills.legacyTree1Pending = false
	}
	for i := 0; i < 2; i++ {
		if state.PvPSkills.LearnedSkills[i] == nil {
			state.PvPSkills.LearnedSkills[i] = map[uint16]byte{}
		}
		if state.PvPSkills.SkillSlots[i] == nil {
			state.PvPSkills.SkillSlots[i] = map[uint16]uint16{}
		}
		if state.PvPSkills.SkillCommands[i] == nil {
			state.PvPSkills.SkillCommands[i] = map[uint16][]byte{}
		}
	}
	return state.PvPSkills
}

// AddPvPSkillPoints credits SP/TP gains to both isolated PvP skill trees when
// PvPSkills has already been initialized. No-op otherwise so lazy initialization
// clones the already-updated PvE totals.
func (s *State) AddPvPSkillPoints(spGain, tpGain uint32) {
	if s == nil || s.PvPSkills == nil {
		return
	}
	if s.PvPSkills.legacyTree1Pending {
		copyPvETreeIntoPvP(s, s.PvPSkills, 1)
		s.PvPSkills.legacyTree1Pending = false
	}
	if spGain > 0 {
		for i, sp := range s.PvPSkills.SkillPoints {
			next := uint32(sp) + spGain
			if next > 65535 {
				next = 65535
			}
			s.PvPSkills.SkillPoints[i] = uint16(next)
		}
	}
	if tpGain > 0 {
		for i, tp := range s.PvPSkills.TechniquePoints {
			next := uint32(tp) + tpGain
			if next > 65535 {
				next = 65535
			}
			s.PvPSkills.TechniquePoints[i] = uint16(next)
		}
	}
}

func mergePvPSkillState(raw json.RawMessage, pvp *PvPSkillTreeState) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	enc, err := json.Marshal(pvp)
	if err != nil {
		return nil, err
	}
	obj["pvp_skills"] = enc
	return json.Marshal(obj)
}

func pvpViewState(state State) State {
	pvp := EnsurePvPSkills(&state)
	view := state
	view.SkillPoints = pvp.SkillPoints
	view.TechniquePoints = pvp.TechniquePoints
	view.LearnedSkills = pvp.LearnedSkills
	view.SkillSlots = pvp.SkillSlots
	view.SkillCommands = pvp.SkillCommands
	view.DarkKnightCombos = pvp.DarkKnightCombos
	view.TacticianRanks = pvp.TacticianRanks
	return view
}

// autoBindUnplacedPvPHotbar repairs legacy PvP saves (e.g., characters that ran
// ResetPvPSkills + LearnPvP before hotbar persistence was fixed) where learned
// skills exist but SkillSlots is completely empty.
func (s *Service) autoBindUnplacedPvPHotbar(job byte, view State, tree int, rows []protocol.LearnedSkill) {
	if s == nil || s.Learning == nil || len(view.SkillSlots[tree]) > 0 || len(view.LearnedSkills[tree]) == 0 {
		return
	}
	ids := make([]uint16, 0, len(view.LearnedSkills[tree]))
	for id, lv := range view.LearnedSkills[tree] {
		if id != 0 && lv > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	s.placeNewShortcuts(job, rows, ids)
}

// entryPvPSkillTrees resolves both isolated PvP skill trees for wire emission.
func (s *Service) entryPvPSkillTrees(role storage.Character) (byte, [2]protocol.SkillTree, error) {
	var state State
	if e := json.Unmarshal(role.State, &state); e != nil {
		return 0, [2]protocol.SkillTree{}, e
	}
	view := pvpViewState(state)
	for tree := range view.SkillCommands {
		for id, keys := range view.SkillCommands[tree] {
			if sameNativeCommand(s.nativeCommand(role.Profession, id), keys) {
				delete(view.SkillCommands[tree], id)
			}
		}
	}
	preDiscount := s.precomputedSPDiscount(role)
	var trees [2]protocol.SkillTree
	for i := range trees {
		rows, e := s.skillRowsWithDiscount(role, view, i, preDiscount)
		if e != nil {
			return 0, [2]protocol.SkillTree{}, e
		}
		s.autoBindUnplacedPvPHotbar(role.Profession, view, i, rows)
		if s.Learning != nil {
			seen := map[uint16]bool{}
			occupied := map[uint16]bool{}
			for _, r := range rows {
				seen[r.ID] = true
				occupied[r.Slot] = true
			}
			var missing []int
			for id, d := range s.Learning.index[role.Profession] {
				if !seen[id] && d.ForAdvancementAwakening(int(view.Advancement), int(view.Awakening)) {
					missing = append(missing, int(id))
				}
			}
			sort.Ints(missing)
			for _, id := range missing {
				slot := uint16(14)
				for slot < 255 && occupied[slot] {
					slot++
				}
				if slot == 255 {
					return 0, [2]protocol.SkillTree{}, fmt.Errorf("unlearned base-profession palette exceeds current wire slots")
				}
				occupied[slot] = true
				rows = append(rows, protocol.LearnedSkill{ID: uint16(id), Slot: slot})
			}
		}
		if s.ashenCommandProfile(role.Profession) {
			rows = omitUnlearnedAshen(rows)
		}
		if i == 1 {
			rows = omitStyleIICommandShadows(trees[0].Skills, rows, func(id uint16) bool {
				return s.nativeCommand(role.Profession, id) != "" || len(view.SkillCommands[0][id]) > 0
			})
		}
		trees[i] = protocol.SkillTree{
			SP:       view.SkillPoints[i],
			TP:       view.TechniquePoints[i],
			Skills:   rows,
			Commands: view.SkillCommands[i],
		}
	}
	return view.Level, trees, nil
}

// EntryPvPSkillsBinary encodes NOTI 1222 (binary PvP skill trees + SP/TP),
// which must be sent before NOTI 1223 so DFO.exe allocates PvPSkillMgr->pvp_sm
// before PvPSkillMgr::Apply runs (otherwise Apply calls ClearMaps and zeroes
// every skill level).
func (s *Service) EntryPvPSkillsBinary(role storage.Character) ([]byte, error) {
	_, trees, err := s.entryPvPSkillTrees(role)
	if err != nil {
		return nil, err
	}
	return protocol.EncodePvPSkillBinaryNoti(trees), nil
}

// EntryPvPSkills encodes NOTI 1223 (u32 len || PB_ENUM_NOTIPACKET_SKILLINFO)
// from BOTH trees of the character's isolated PvP skill state.
func (s *Service) EntryPvPSkills(role storage.Character) ([]byte, error) {
	level, trees, err := s.entryPvPSkillTrees(role)
	if err != nil {
		return nil, err
	}
	return protocol.SkillInfoTrees(level, trees)
}

// CopyPvEToPvPSkills clones both PvE skill trees (including SP, TP, learned
// skills, hotbar slots, custom commands, Dark Knight combos, and Tactician
// ranks) into state.PvPSkills (CMD 1260).
func (s *Service) CopyPvEToPvPSkills(ctx context.Context, role storage.Character, key string) (storage.Character, bool, error) {
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "pvp-skill-copy-v2", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		pvp := clonePvPSkillTree(&state)
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		return p, json.RawMessage(`{"copied":true}`), nil
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// LearnPvP applies CMD 29 purchases/refunds strictly inside state.PvPSkills,
// mirroring PvE Learn validation, prerequisites, auto-skill skipping, Tactician
// rank tracking, and hotbar shortcut auto-binding.
func (s *Service) LearnPvP(ctx context.Context, role storage.Character, key string, r protocol.SkillPurchase) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion || r.Tree > 1 || len(r.Entries) == 0 {
		return role, false, fmt.Errorf("pvp skill learning service/source unavailable")
	}
	role, e := s.settleTactician(ctx, role)
	if e != nil {
		return role, false, e
	}
	end, e := s.Store.TacticianEnd(role.AccountID)
	if e != nil {
		return role, false, e
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "pvp-skill-learn-v2", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		tree, e := resolveSkillTree(state, r.Tree, r.Selected)
		if e != nil {
			return nil, nil, e
		}
		pvp := EnsurePvPSkills(&state)
		view := pvpViewState(state)
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		known, e := s.effectiveSkillRanksWithDiscount(current, view, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		floorState := view
		floorState.LearnedSkills = [2]map[uint16]byte{}
		floor, e := s.effectiveSkillRanksWithDiscount(current, floorState, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		level := int(state.Level)
		if end > time.Now().Unix() {
			level += 5
		}
		sp := int(pvp.SkillPoints[tree])
		tp := int(pvp.TechniquePoints[tree])
		seen := map[uint16]bool{}
		changes := map[uint16]byte{}
		skippedAuto := 0
		var newlyLearned []uint16
		for _, v := range r.Entries {
			d, ok := s.Learning.index[current.Profession][v.ID]
			if !ok || seen[v.ID] || v.Delta == 0 || v.Refund > 1 {
				return nil, nil, fmt.Errorf("invalid pvp skill learning request")
			}
			if s.isUneditableAutoSkill(current, view, discountActive, v.ID, d) {
				if len(r.Entries) > 1 && v.Refund == 0 {
					seen[v.ID] = true
					skippedAuto++
					continue
				}
				return nil, nil, fmt.Errorf("cannot manually modify automatic skill rank")
			}
			if v.Refund == 0 && d.IsTechnique() {
				if len(r.Entries) > 1 {
					seen[v.ID] = true
					skippedAuto++
					continue
				}
				return nil, nil, fmt.Errorf("technique (TP) skills cannot be learned in PvP")
			}
			seen[v.ID] = true
			cur := int(known[v.ID])
			target := cur + int(v.Delta)
			if v.Refund == 1 {
				target = cur - int(v.Delta)
				if target < int(floor[v.ID]) || target < 0 {
					return nil, nil, fmt.Errorf("cannot refund source initial ranks or absent skill")
				}
				for lv := cur; lv > target; lv-- {
					cost, isTP, cerr := d.CostWithDiscount(level, int(state.Advancement), int(state.Awakening), discountActive, lv, known)
					if cerr != nil {
						return nil, nil, cerr
					}
					if tree == 0 && len(pvp.TacticianRanks[v.ID]) > 0 {
						delete(pvp.TacticianRanks[v.ID], lv)
						if len(pvp.TacticianRanks[v.ID]) == 0 {
							delete(pvp.TacticianRanks, v.ID)
						}
					}
					if isTP {
						tp += cost
						if tp > 65535 {
							return nil, nil, fmt.Errorf("PvP TP refund overflow")
						}
						continue
					}
					sp += cost
					if sp > 65535 {
						return nil, nil, fmt.Errorf("PvP SP refund overflow")
					}
				}
			} else {
				for lv := cur + 1; lv <= target; lv++ {
					cost, isTP, cerr := d.CostWithDiscount(level, int(state.Advancement), int(state.Awakening), discountActive, lv, known)
					if cerr != nil {
						return nil, nil, cerr
					}
					if isTP {
						tp -= cost
						if tp < 0 {
							return nil, nil, fmt.Errorf("not enough PvP TP")
						}
					} else {
						sp -= cost
						if sp < 0 {
							return nil, nil, fmt.Errorf("not enough PvP SP")
						}
					}
					if tree == 0 && level > int(state.Level) && int(state.Level) < d.rankNeedFor(int(state.Advancement), int(state.Awakening), lv) {
						if pvp.TacticianRanks == nil {
							pvp.TacticianRanks = map[uint16]map[int]int{}
						}
						if pvp.TacticianRanks[v.ID] == nil {
							pvp.TacticianRanks[v.ID] = map[int]int{}
						}
						pvp.TacticianRanks[v.ID][lv] = cost
					}
				}
			}
			if known[v.ID] == 0 && target > 0 {
				newlyLearned = append(newlyLearned, v.ID)
			}
			known[v.ID] = byte(target)
			changes[v.ID] = byte(target)
		}
		if len(changes) == 0 {
			if skippedAuto > 0 {
				return nil, nil, fmt.Errorf("cannot manually modify automatic skill rank")
			}
			return nil, nil, fmt.Errorf("empty pvp learning request")
		}
		// Snapshot whether this tree was a legacy empty-slot save before deleting slots.
		hadEmptySlots := len(pvp.SkillSlots[tree]) == 0 && len(pvp.LearnedSkills[tree]) > 0
		if pvp.LearnedSkills[tree] == nil {
			pvp.LearnedSkills[tree] = map[uint16]byte{}
		}
		for id, lv := range changes {
			if lv == 0 {
				delete(pvp.LearnedSkills[tree], id)
				delete(pvp.SkillSlots[tree], id)
			} else {
				pvp.LearnedSkills[tree][id] = lv
			}
		}
		view = pvpViewState(state)
		postKnown, e := s.effectiveSkillRanksWithDiscount(current, view, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		for id, lv := range postKnown {
			if lv == 0 {
				continue
			}
			pre := s.Learning.index[current.Profession][id].Ints("[pre required skill]")
			if len(pre)%2 != 0 {
				return nil, nil, fmt.Errorf("invalid skill prerequisite")
			}
			for i := 0; i < len(pre); i += 2 {
				if int(postKnown[uint16(pre[i])]) < pre[i+1] {
					return nil, nil, fmt.Errorf("refund would invalidate learned skill prerequisite")
				}
			}
		}
		pvp.SkillPoints[tree] = uint16(sp)
		pvp.TechniquePoints[tree] = uint16(tp)
		if current.Profession == DarkKnightProfession && len(pvp.DarkKnightCombos[tree]) > 0 {
			pvp.DarkKnightCombos[tree] = pruneDarkKnightCombos(pvp.DarkKnightCombos[tree], postKnown)
		}
		view = pvpViewState(state)
		rows, e := s.skillRowsWithDiscount(current, view, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		if hadEmptySlots {
			s.autoBindUnplacedPvPHotbar(current.Profession, view, int(tree), rows)
		}
		s.placeNewShortcuts(current.Profession, rows, newlyLearned)
		pvp.SkillSlots[tree] = make(map[uint16]uint16, len(rows))
		for _, row := range rows {
			pvp.SkillSlots[tree][row.ID] = row.Slot
		}
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{"pvp": true, "tree": tree, "skills": changes, "sp": sp, "tp": tp, "source": s.Learning.Source.Checksum})
		return p, receipt, e
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// LearningResponsePvP encodes ACK 29 for the isolated PvP skill tree.
func (s *Service) LearningResponsePvP(role storage.Character, r protocol.SkillPurchase) ([]byte, error) {
	var state State
	if e := json.Unmarshal(role.State, &state); e != nil {
		return nil, e
	}
	tree, e := resolveSkillTree(state, r.Tree, r.Selected)
	if e != nil {
		return nil, e
	}
	view := pvpViewState(state)
	discountActive := s.precomputedSPDiscount(role)
	rows, e := s.skillRowsWithDiscount(role, view, int(tree), discountActive)
	if e != nil {
		return nil, e
	}
	s.autoBindUnplacedPvPHotbar(role.Profession, view, int(tree), rows)
	byID := make(map[uint16]protocol.LearnedSkill, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	var out []protocol.LearnedSkill
	for _, v := range r.Entries {
		row, ok := byID[v.ID]
		if !ok {
			if v.Refund == 0 && s.Learning != nil {
				if d, exists := s.Learning.index[role.Profession][v.ID]; exists && (s.isUneditableAutoSkill(role, view, discountActive, v.ID, d) || d.IsTechnique()) {
					continue
				}
			}
			if v.Refund != 1 {
				return nil, fmt.Errorf("learned pvp response missing skill %d", v.ID)
			}
			row = protocol.LearnedSkill{ID: v.ID, Slot: 65535}
		}
		out = append(out, row)
	}
	return protocol.SkillPurchaseSuccessWithMode(tree, view.SkillPoints[tree], view.TechniquePoints[tree], out, r.Mode)
}

// ResetPvPSkills clears learned skills strictly inside state.PvPSkills[tree]
// and refunds spent PvP SP/TP while preserving initial grants.
func (s *Service) ResetPvPSkills(ctx context.Context, role storage.Character, key string, tree byte, spByLevel map[uint16]uint16) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion || tree > 1 {
		return role, false, fmt.Errorf("pvp skill reset service/source unavailable")
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "pvp-skill-reset-v2", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		if tree == 1 && !state.SkillStyleExpanded {
			return nil, nil, ErrSkillStyleNotExpanded
		}
		pvp := EnsurePvPSkills(&state)
		view := pvpViewState(state)
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		sp, tp, e := s.computeTreeRefund(current.Profession, view, int(tree), discountActive, spByLevel)
		if e != nil {
			return nil, nil, e
		}
		pvp.SkillPoints[tree] = sp
		pvp.TechniquePoints[tree] = tp
		pvp.LearnedSkills[tree] = nil
		pvp.SkillSlots[tree] = nil
		pvp.DarkKnightCombos[tree] = nil
		if tree == 0 {
			pvp.TacticianRanks = nil
		}
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		receipt, _ := json.Marshal(map[string]any{"pvp": true, "tree": tree, "sp": sp, "tp": tp})
		return p, receipt, nil
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// MovePvPSkill swaps hotbar/book slots strictly inside state.PvPSkills,
// mirroring PvE MoveSkill validation across all projected skill rows.
func (s *Service) MovePvPSkill(ctx context.Context, role storage.Character, key string, r protocol.SkillMove) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion || r.Tree > 1 || r.From == 255 || r.To == 255 || r.From == r.To {
		return role, false, fmt.Errorf("invalid pvp skill move")
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "pvp-skill-move-v2", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		tree, e := resolveSkillTree(state, r.Tree, r.Selected)
		if e != nil {
			return nil, nil, e
		}
		pvp := EnsurePvPSkills(&state)
		view := pvpViewState(state)
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		rows, e := s.skillRowsWithDiscount(current, view, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		s.autoBindUnplacedPvPHotbar(current.Profession, view, int(tree), rows)
		var from, to uint16
		slots := make(map[uint16]uint16, len(rows))
		for _, v := range rows {
			slots[v.ID] = v.Slot
			if v.Slot == uint16(r.From) {
				from = v.ID
			}
			if v.Slot == uint16(r.To) {
				to = v.ID
			}
		}
		if from == 0 {
			return nil, nil, fmt.Errorf("source slot is empty")
		}
		for _, id := range []uint16{from, to} {
			if id != 0 && !s.Learning.index[current.Profession][id].Active() {
				return nil, nil, fmt.Errorf("passive skill cannot occupy a shortcut")
			}
		}
		if current.Profession == DarkKnightProfession {
			if IsDarkKnightComboSlotSkill(from) && r.To >= 7 {
				return nil, nil, fmt.Errorf("dark knight combo skill must stay on slots 0..6")
			}
			if to != 0 && IsDarkKnightComboSlotSkill(to) && r.From >= 7 {
				return nil, nil, fmt.Errorf("dark knight combo skill must stay on slots 0..6")
			}
		}
		slots[from] = uint16(r.To)
		if to != 0 {
			slots[to] = uint16(r.From)
		}
		pvp.SkillSlots[tree] = slots
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		receipt, _ := json.Marshal(map[string]any{"pvp": true, "tree": tree, "from": r.From, "to": r.To})
		return p, receipt, nil
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// SavePvPSkillCommands saves custom command keys strictly inside state.PvPSkills,
// mirroring PvE SaveSkillCommands validation.
func (s *Service) SavePvPSkillCommands(ctx context.Context, role storage.Character, key string, r protocol.SkillCommands) (storage.Character, bool, error) {
	return s.savePvPSkillCommands(ctx, role, key, false, 0, r)
}

// SavePvPSkillCommandsTree saves custom command keys into an explicit PvP skill
// tree (used by Arena sessions to target Tree 0 even when PvE Style II is active).
func (s *Service) SavePvPSkillCommandsTree(ctx context.Context, role storage.Character, key string, tree byte, r protocol.SkillCommands) (storage.Character, bool, error) {
	if tree > 1 {
		return role, false, fmt.Errorf("invalid pvp skill command tree %d", tree)
	}
	return s.savePvPSkillCommands(ctx, role, key, true, tree, r)
}

func (s *Service) savePvPSkillCommands(ctx context.Context, role storage.Character, key string, explicitTree bool, reqTree byte, r protocol.SkillCommands) (storage.Character, bool, error) {
	if s.Learning == nil || s.Learning.Source.Checksum != role.ConfigVersion {
		return role, false, fmt.Errorf("pvp skill command source mismatch")
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "pvp-skill-commands-v2", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		tree := int(activeSkillTree(state))
		if explicitTree {
			tree = int(reqTree)
		}
		pvp := EnsurePvPSkills(&state)
		view := pvpViewState(state)
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		known, e := s.effectiveSkillRanksWithDiscount(current, view, tree, discountActive)
		if e != nil {
			return nil, nil, e
		}
		if pvp.SkillCommands[tree] == nil {
			pvp.SkillCommands[tree] = make(map[uint16][]byte)
		}
		for id, keys := range r {
			d, ok := s.Learning.index[current.Profession][id]
			if !ok || !d.Active() || known[id] == 0 || !protocol.ValidSkillCommand(keys) {
				return nil, nil, fmt.Errorf("invalid or unlearned pvp command skill %d", id)
			}
			if len(keys) == 0 {
				delete(pvp.SkillCommands[tree], id)
			} else {
				pvp.SkillCommands[tree][id] = append([]byte(nil), keys...)
			}
		}
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		return p, json.RawMessage(`{"pvp":true}`), nil
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// SavePvPDarkKnightCombos saves Dark Knight combo chains strictly inside state.PvPSkills.
func (s *Service) SavePvPDarkKnightCombos(ctx context.Context, role storage.Character, key string, req protocol.DarkKnightComboSaveRequest) (storage.Character, bool, error) {
	if s == nil || s.Store == nil || role.ID == 0 {
		return role, false, fmt.Errorf("pvp dark knight combo save unavailable")
	}
	if role.Profession != DarkKnightProfession {
		return role, false, fmt.Errorf("character profession %d is not Dark Knight", role.Profession)
	}
	preDiscount := s.precomputedSPDiscount(role)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "us100-pvp-dk-combo-save-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		tree, e := resolveSkillTree(state, req.Tree, req.Selected)
		if e != nil {
			return nil, nil, e
		}
		pvp := EnsurePvPSkills(&state)
		view := pvpViewState(state)
		discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
		known, e := s.effectiveSkillRanksWithDiscount(current, view, int(tree), discountActive)
		if e != nil {
			return nil, nil, e
		}
		if pvp.DarkKnightCombos[tree] == nil {
			pvp.DarkKnightCombos[tree] = map[uint16][]uint16{}
		}
		updated := map[uint16][]uint16{}
		for _, slot := range req.Slots {
			cleaned := sanitizeDarkKnightComboStages(slot.Stages, known)
			if len(cleaned) == 0 {
				delete(pvp.DarkKnightCombos[tree], slot.ComboSkillID)
			} else {
				pvp.DarkKnightCombos[tree][slot.ComboSkillID] = cleaned
			}
			updated[slot.ComboSkillID] = cleaned
		}
		if len(pvp.DarkKnightCombos[tree]) == 0 {
			pvp.DarkKnightCombos[tree] = nil
		}
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{"pvp": true, "tree": tree, "slots": updated})
		return p, receipt, e
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// ClearPvPDarkKnightCombos clears Dark Knight combo chains strictly inside state.PvPSkills.
func (s *Service) ClearPvPDarkKnightCombos(ctx context.Context, role storage.Character, key string, req protocol.DarkKnightComboClearRequest) (storage.Character, bool, error) {
	if s == nil || s.Store == nil || role.ID == 0 {
		return role, false, fmt.Errorf("pvp dark knight combo clear unavailable")
	}
	if role.Profession != DarkKnightProfession {
		return role, false, fmt.Errorf("character profession %d is not Dark Knight", role.Profession)
	}
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "us100-pvp-dk-combo-clear-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		var state State
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, e
		}
		tree, e := resolveSkillTree(state, req.Tree, req.Selected)
		if e != nil {
			return nil, nil, e
		}
		pvp := EnsurePvPSkills(&state)
		pvp.DarkKnightCombos[tree] = nil
		p, e := mergePvPSkillState(current.State, pvp)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{"pvp": true, "tree": tree, "cleared": true})
		return p, receipt, e
	})
	saved.WireID = role.WireID
	return saved, applied, err
}

// EntryPvPDarkKnightCombos builds the wire payload shared by NOTI 433 and NOTI 1224
// for a Dark Knight's isolated PvP combo chains. Returns nil, nil for non-DK roles.
func (s *Service) EntryPvPDarkKnightCombos(role storage.Character, refresh bool) ([]byte, error) {
	if s == nil || role.Profession != DarkKnightProfession {
		return nil, nil
	}
	var state State
	if err := json.Unmarshal(role.State, &state); err != nil {
		return nil, err
	}
	view := pvpViewState(state)
	preDiscount := s.precomputedSPDiscount(role)
	discountActive := preDiscount || state.Awakening >= 3 || state.SPDiscountUnlocked
	var pruned [2]map[uint16][]uint16
	for tree := 0; tree < 2; tree++ {
		if len(view.DarkKnightCombos[tree]) == 0 {
			continue
		}
		known, err := s.effectiveSkillRanksWithDiscount(role, view, tree, discountActive)
		if err != nil {
			return nil, err
		}
		pruned[tree] = pruneDarkKnightCombos(view.DarkKnightCombos[tree], known)
	}
	return protocol.DarkKnightComboInfoNoti(refresh, pruned)
}
