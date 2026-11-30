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

// US100 character/expertjob/doll_controller.exj [expertness exp], and
// stackable/professional/common/ext_doll{1..6}.stk [expertjob only].
var animatorLevelThresholds = [...]uint32{20, 133, 246, 359, 472, 585, 698, 811, 939, 1067, 1195}

var soulExtractorRank = map[uint32]int{
	2600474: 1, 2600475: 3, 2600476: 5, 2600477: 7, 2600478: 9, 2600549: 11,
}

func animatorRank(exp uint32) int {
	rank := 1
	for _, threshold := range animatorLevelThresholds[:len(animatorLevelThresholds)-1] {
		if exp < threshold {
			break
		}
		rank++
	}
	return rank
}

// The four ordinary level bands and base material IDs come from the US100
// doll_controller.exj [extraction result] and [additional result] sections.
// Keep the first implementation to one base spirit. The native server's
// bonus rates, final multiplier, and rules for higher rarities are not known.
func baseAnimateSpirit(m DisjointEquipmentMeta) (uint32, bool) {
	if m.Impossible || m.Level == 0 || m.Level > 200 || m.Rarity < 0 || m.Rarity > 2 {
		return 0, false
	}
	switch {
	case m.Level <= 30:
		return 2610042, true
	case m.Level <= 50:
		return 2610043, true
	case m.Level <= 70:
		return 2610044, true
	default:
		return 2610048, true
	}
}

// ExtractAnimatorSoul uses the owned bag snapshot for the two wire slots and
// rechecks both identities in the write transaction. CMD 408 has no template
// or instance fields. The tool is reusable; only equipment is consumed.
func (s *WearService) ExtractAnimatorSoul(ctx context.Context, loot catalog.LootCatalog, role storage.Character, key string, legacyJob byte, req protocol.SoulExtractionRequest) (storage.Character, protocol.SoulExtractionReward, bool, error) {
	var reward protocol.SoulExtractionReward
	if s == nil || s.Store == nil || s.BagRules.Source != role.ConfigVersion || loot.Source.Checksum != role.ConfigVersion {
		return role, reward, false, fmt.Errorf("expert extraction storage or source unavailable")
	}
	bounds := s.BagRules.EquipmentSlots
	if bounds[0] == 0 || req.ItemSlot < bounds[0] || req.ItemSlot > bounds[1] || req.ToolSlot == 0 || req.ToolSlot == req.ItemSlot {
		return role, reward, false, fmt.Errorf("expert extraction requires ordinary bag equipment")
	}
	snapshot, err := ReadBag(role.State)
	if err != nil {
		return role, reward, false, err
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
	const model = "animator-soul-extraction-v1"
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, err := ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		var state struct {
			Job byte   `json:"expert_job"`
			Exp uint32 `json:"expert_job_exp"`
		}
		if err = json.Unmarshal(current.State, &state); err != nil {
			return nil, nil, err
		}
		if state.Job == 0 {
			state.Job = legacyJob
		}
		if state.Job != protocol.ExpertJobAnimator {
			return nil, nil, fmt.Errorf("expert extraction requires Animator")
		}
		tool, ok := extractor(b)
		expectedTool, _ := extractor(snapshot)
		eqIdx, expectedEqIdx := equipment(b), equipment(snapshot)
		if !ok || tool.Template != expectedTool.Template || eqIdx < 0 || expectedEqIdx < 0 || b.Equipment[eqIdx].Template != snapshot.Equipment[expectedEqIdx].Template {
			return nil, nil, ErrSoulExtractionMissing
		}
		minRank := soulExtractorRank[tool.Template]
		if minRank == 0 || animatorRank(state.Exp) < minRank {
			return nil, nil, fmt.Errorf("invalid extractor or insufficient Animator rank")
		}
		eq := b.Equipment[eqIdx]
		if eq.RentalUntil > 0 || eq.ItemLock == 1 || eq.ItemLock == 2 {
			return nil, nil, fmt.Errorf("rented or safety-locked equipment cannot be extracted")
		}
		meta, known := DisjointEquipmentMeta{}, false
		if s.DisjointMeta != nil {
			meta, known = s.DisjointMeta(eq.Template)
		}
		if !known && s.Catalog != nil && s.Catalog.Has(eq.Template) {
			meta, known = resolveDisjointMeta(s.Catalog, nil, eq.Template), true
		}
		tpl, supported := baseAnimateSpirit(meta)
		if !known || !supported {
			return nil, nil, fmt.Errorf("no verified Animator extraction result for equipment %d", eq.Template)
		}
		if item := loot.Items[tpl]; item.Kind != "stackable" || item.StackableType != "[material expert job]" {
			return nil, nil, fmt.Errorf("Animator material %d missing from live catalog", tpl)
		}
		b, slot, err := b.Add(loot, s.BagRules, tpl, 1)
		if err != nil {
			if err.Error() == "bag category is full" {
				return nil, nil, ErrSoulExtractionFull
			}
			return nil, nil, err
		}
		b.Equipment = slices.Delete(b.Equipment, eqIdx, eqIdx+1)
		for _, i := range b.Items {
			if i.Slot == slot {
				reward = protocol.SoulExtractionReward{Slot: slot, Template: tpl, Total: i.Amount}
				break
			}
		}
		out, err := SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		var fields map[string]json.RawMessage
		if err = json.Unmarshal(out, &fields); err != nil {
			return nil, nil, err
		}
		// The local PVF extract-exp rows are 0,1 for all six extractor types.
		if state.Exp < animatorLevelThresholds[len(animatorLevelThresholds)-1] {
			state.Exp++
		}
		fields["expert_job"] = json.RawMessage(strconv.FormatUint(uint64(state.Job), 10))
		fields["expert_job_exp"] = json.RawMessage(strconv.FormatUint(uint64(state.Exp), 10))
		out, err = json.Marshal(fields)
		if err != nil {
			return nil, nil, err
		}
		receipt, err := json.Marshal(struct {
			Tool, Equipment uint32
			Slot            uint16
			Reward          protocol.SoulExtractionReward
		}{tool.Template, eq.Template, eq.Slot, reward})
		return out, receipt, err
	})
	saved.WireID = role.WireID
	return saved, reward, applied, err
}
