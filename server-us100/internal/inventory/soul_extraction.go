package inventory

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
)

var (
	ErrSoulExtractionMissing = errors.New("extractor or target no longer in the selected slot")
	ErrSoulExtractionFull    = errors.New("profession material bag is full")
)

// US100 character/expertjob/*.exj [expertness exp].
var expertJobLevelThresholds = [...]uint32{20, 133, 246, 359, 472, 585, 698, 811, 939, 1067, 1195}

type extractorToolSpec struct {
	Job     byte
	MinRank int
}

// Verified from character/expertjob/{enchanter,alchemist,doll_controller}.exj
// and stackable/professional/common/ext_*.stk [expertjob only].
var professionExtractorTools = map[uint32]extractorToolSpec{
	// Enchanter (1)
	2600482: {Job: protocol.ExpertJobEnchanter, MinRank: 1},
	2600483: {Job: protocol.ExpertJobEnchanter, MinRank: 3},
	2600484: {Job: protocol.ExpertJobEnchanter, MinRank: 5},
	2600485: {Job: protocol.ExpertJobEnchanter, MinRank: 7},
	2600486: {Job: protocol.ExpertJobEnchanter, MinRank: 9},
	2600550: {Job: protocol.ExpertJobEnchanter, MinRank: 11},
	// Alchemist (2)
	2600463: {Job: protocol.ExpertJobAlchemist, MinRank: 1},
	2600464: {Job: protocol.ExpertJobAlchemist, MinRank: 3},
	2600465: {Job: protocol.ExpertJobAlchemist, MinRank: 5},
	2600466: {Job: protocol.ExpertJobAlchemist, MinRank: 7},
	2600467: {Job: protocol.ExpertJobAlchemist, MinRank: 9},
	2600547: {Job: protocol.ExpertJobAlchemist, MinRank: 11},
	// Animator (4)
	2600474: {Job: protocol.ExpertJobAnimator, MinRank: 1},
	2600475: {Job: protocol.ExpertJobAnimator, MinRank: 3},
	2600476: {Job: protocol.ExpertJobAnimator, MinRank: 5},
	2600477: {Job: protocol.ExpertJobAnimator, MinRank: 7},
	2600478: {Job: protocol.ExpertJobAnimator, MinRank: 9},
	2600549: {Job: protocol.ExpertJobAnimator, MinRank: 11},
}

func ExpertJobRank(exp uint32) int {
	rank := 1
	for _, threshold := range expertJobLevelThresholds[:len(expertJobLevelThresholds)-1] {
		if exp < threshold {
			break
		}
		rank++
	}
	return rank
}

func animatorRank(exp uint32) int {
	return ExpertJobRank(exp)
}

func baseAnimateSpiritByLevel(level uint32) uint32 {
	switch {
	case level <= 30:
		return 2610042
	case level <= 50:
		return 2610043
	case level <= 70:
		return 2610044
	default:
		return 2610048
	}
}

// resolveExtractionReward maps (job, equipment meta) to the PVF .exj base
// [extraction result] item template and minimum guaranteed count across all
// rarities 0..6.
func resolveExtractionReward(job byte, m DisjointEquipmentMeta) (uint32, uint32, bool) {
	if m.Impossible || m.Level == 0 || m.Level > 200 || m.Rarity < 0 || m.Rarity > 6 {
		return 0, 0, false
	}
	switch job {
	case protocol.ExpertJobAnimator:
		if m.Rarity <= 3 {
			return baseAnimateSpiritByLevel(m.Level), 1, true
		}
		// doll_controller.exj [extraction result]: rarity 4..6 -> 3262 (Gold Cube Fragment)
		qty := uint32(5)
		if m.Rarity == 5 {
			qty = 5
		} else if m.Rarity == 6 {
			qty = 6
		}
		return GoldCubeFragmentID, qty, true
	case protocol.ExpertJobAlchemist:
		// alchemist.exj [extraction result]: 2610024 (Life Breath)
		qty := uint32(1)
		switch m.Rarity {
		case 2:
			qty = 2
		case 3:
			qty = 3
		case 4:
			qty = 4
		case 5, 6:
			qty = 5
		}
		return 2610024, qty, true
	case protocol.ExpertJobEnchanter:
		// enchanter.exj [extraction result]: 3227 (Magic Product)
		qty := uint32(1)
		switch m.Rarity {
		case 2:
			qty = 2
		case 3:
			qty = 3
		case 4:
			qty = 4
		case 5, 6:
			qty = 5
		}
		return 3227, qty, true
	default:
		return 0, 0, false
	}
}

// ExtractAnimatorSoul preserves the existing entry point while delegating to
// the unified multi-profession extractor.
func (s *WearService) ExtractAnimatorSoul(ctx context.Context, loot catalog.LootCatalog, role storage.Character, key string, legacyJob byte, req protocol.SoulExtractionRequest) (storage.Character, protocol.SoulExtractionReward, bool, error) {
	if req.Job == 0 {
		req.Job = protocol.ExpertJobAnimator
	}
	saved, rewards, _, applied, err := s.ExtractProfessionMaterial(ctx, loot, role, key, legacyJob, req)
	var first protocol.SoulExtractionReward
	if len(rewards) > 0 {
		first = rewards[0]
	}
	return saved, first, applied, err
}

// ExtractProfessionMaterial executes CMD 408 for Enchanter (1), Alchemist (2),
// and Animator (4) across rarities 0..6, routing account warehouse materials
// (e.g. Gold Cube Fragment 3262) atomically into account_materials.
func (s *WearService) ExtractProfessionMaterial(ctx context.Context, loot catalog.LootCatalog, role storage.Character, key string, legacyJob byte, req protocol.SoulExtractionRequest) (storage.Character, []protocol.SoulExtractionReward, map[uint32]uint32, bool, error) {
	var rewards []protocol.SoulExtractionReward
	if s == nil || s.Store == nil || s.BagRules.Source != role.ConfigVersion || loot.Source.Checksum != role.ConfigVersion {
		return role, nil, nil, false, fmt.Errorf("expert extraction storage or source unavailable")
	}
	bounds := s.BagRules.EquipmentSlots
	if bounds[0] == 0 || req.ItemSlot < bounds[0] || req.ItemSlot > bounds[1] || req.ToolSlot == 0 || req.ToolSlot == req.ItemSlot {
		return role, nil, nil, false, fmt.Errorf("expert extraction requires ordinary bag equipment")
	}
	snapshot, err := ReadBag(role.State)
	if err != nil {
		return role, nil, nil, false, err
	}
	extractor := func(b Bag) (BagItem, bool) {
		for _, i := range b.Items {
			if i.Slot == req.ToolSlot {
				return i, true
			}
		}
		return BagItem{}, false
	}
	equipment := func(b Bag) int {
		return slices.IndexFunc(b.Equipment, func(i BagEquipment) bool { return i.Slot == req.ItemSlot })
	}
	const model = "expert-extraction-v2"
	saved, mats, applied, err := s.Store.CommitCharacterEventWithMaterialDeltas(ctx, role.AccountID, role.ID, role.ConfigVersion, key, model, func(current storage.Character, currentMats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		b, err := ReadBag(current.State)
		if err != nil {
			return nil, nil, nil, err
		}
		var state struct {
			Job         byte   `json:"expert_job"`
			Exp         uint32 `json:"expert_job_exp"`
			GiveupCount byte   `json:"expert_job_giveup_count"`
		}
		if err = json.Unmarshal(current.State, &state); err != nil {
			return nil, nil, nil, err
		}
		if state.Job == 0 && state.GiveupCount == 0 {
			state.Job = legacyJob
		}
		if state.Job != req.Job || (state.Job != protocol.ExpertJobEnchanter && state.Job != protocol.ExpertJobAlchemist && state.Job != protocol.ExpertJobAnimator) {
			return nil, nil, nil, fmt.Errorf("expert extraction job mismatch: have %d req %d", state.Job, req.Job)
		}
		tool, ok := extractor(b)
		expectedTool, _ := extractor(snapshot)
		eqIdx, expectedEqIdx := equipment(b), equipment(snapshot)
		if !ok || tool.Template != expectedTool.Template || eqIdx < 0 || expectedEqIdx < 0 || b.Equipment[eqIdx].Template != snapshot.Equipment[expectedEqIdx].Template {
			return nil, nil, nil, ErrSoulExtractionMissing
		}
		spec, validTool := professionExtractorTools[tool.Template]
		if !validTool || spec.Job != state.Job || ExpertJobRank(state.Exp) < spec.MinRank {
			return nil, nil, nil, fmt.Errorf("invalid extractor or insufficient profession rank")
		}
		eq := b.Equipment[eqIdx]
		if eq.RentalUntil > 0 || eq.ItemLock == 1 || eq.ItemLock == 2 {
			return nil, nil, nil, fmt.Errorf("rented or safety-locked equipment cannot be extracted")
		}
		meta, known := DisjointEquipmentMeta{}, false
		if s.DisjointMeta != nil {
			meta, known = s.DisjointMeta(eq.Template)
		}
		if !known && s.Catalog != nil && s.Catalog.Has(eq.Template) {
			meta, known = resolveDisjointMeta(s.Catalog, nil, eq.Template), true
		}
		tpl, qty, supported := resolveExtractionReward(state.Job, meta)
		if !known || !supported {
			return nil, nil, nil, fmt.Errorf("no verified extraction result for job %d equipment %d", state.Job, eq.Template)
		}
		var deltas map[uint32]int64
		if acctSlot, isAcct := AccountCubeSoulSlot(tpl); isAcct {
			deltas = map[uint32]int64{tpl: int64(qty)}
			newTotal := currentMats[tpl] + qty
			rewards = []protocol.SoulExtractionReward{{Slot: acctSlot, Template: tpl, Total: newTotal}}
		} else {
			if item := loot.Items[tpl]; item.Kind != "stackable" || item.StackableType != "[material expert job]" {
				return nil, nil, nil, fmt.Errorf("profession material %d missing from live catalog", tpl)
			}
			var slot uint16
			b, slot, err = b.Add(loot, s.BagRules, tpl, qty)
			if err != nil {
				if err.Error() == "bag category is full" {
					return nil, nil, nil, ErrSoulExtractionFull
				}
				return nil, nil, nil, err
			}
			for _, i := range b.Items {
				if i.Slot == slot {
					rewards = []protocol.SoulExtractionReward{{Slot: slot, Template: tpl, Total: i.Amount}}
					break
				}
			}
		}
		b.Equipment = slices.Delete(b.Equipment, eqIdx, eqIdx+1)
		out, err := SaveBag(current.State, b)
		if err != nil {
			return nil, nil, nil, err
		}
		var fields map[string]json.RawMessage
		if err = json.Unmarshal(out, &fields); err != nil {
			return nil, nil, nil, err
		}
		// Local PVF extract-exp rows are 0,1 for all extractor tiers.
		if state.Exp < expertJobLevelThresholds[len(expertJobLevelThresholds)-1] {
			state.Exp++
		}
		fields["expert_job"] = json.RawMessage(strconv.FormatUint(uint64(state.Job), 10))
		fields["expert_job_exp"] = json.RawMessage(strconv.FormatUint(uint64(state.Exp), 10))
		out, err = json.Marshal(fields)
		if err != nil {
			return nil, nil, nil, err
		}
		receipt, err := json.Marshal(struct {
			Job             byte
			Tool, Equipment uint32
			Slot            uint16
			Rewards         []protocol.SoulExtractionReward
		}{state.Job, tool.Template, eq.Template, eq.Slot, rewards})
		return out, receipt, deltas, err
	})
	saved.WireID = role.WireID
	return saved, rewards, mats, applied, err
}
