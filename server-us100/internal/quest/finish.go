package quest

import (
	"context"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
)

type FinishReceipt struct {
	Quest              uint16                   `json:"quest"`
	Experience         uint32                   `json:"experience"`
	Gold               uint32                   `json:"gold,omitempty"`
	Awakening          byte                     `json:"awakening,omitempty"`
	SPDiscountUnlocked bool                     `json:"sp_discount_unlocked,omitempty"`
	TP                 uint16                   `json:"tp,omitempty"`
	ExpertJob          byte                     `json:"expert_job,omitempty"`
	SlotExpansionMask  byte                     `json:"slot_expansion_mask,omitempty"`
	Source             string                   `json:"source"`
	Model              string                   `json:"model"`
	Items              []inventory.AwardReceipt `json:"items,omitempty"`
	DNLConsumed        []ItemNeed               `json:"dnl_consumed,omitempty"`
	DNLAwards          []ItemNeed               `json:"dnl_awards,omitempty"`
	Consumed           bool                     `json:"consumed,omitempty"`
}
type FinishResult struct {
	Role    storage.Character
	Receipt FinishReceipt
	Applied bool
}

func cells(c []pvf.Token, name string) []pvf.Token {
	var a []pvf.Token
	on := false
	for _, v := range c {
		if v.Type == 3 {
			on = v.Text == name
			continue
		}
		if on {
			a = append(a, v)
		}
	}
	return a
}

func (s *Service) Finish(ctx context.Context, role storage.Character, r protocol.QuestSubmitRequest) (FinishResult, error) {
	var out FinishResult
	if s.Progression == nil {
		return out, ErrRewardPending
	}
	if r.Option != 1 {
		return out, fmt.Errorf("quest reward selection requires inventory settlement")
	}
	d, ok := s.Catalog.Quests[uint32(r.ID)]
	if !ok {
		return out, fmt.Errorf("quest source missing")
	}
	if tag := s.Index().Entries[uint32(r.ID)].Unverified; tag != "" {
		return out, fmt.Errorf("quest requires unverified source section: %s", tag)
	}
	_, model, e := InitialProgress(d)
	if e != nil {
		return out, e
	}
	// Current3145 omits reward type but supplies typed [job] item tuples.
	// Matching item tuples use the shared inventory awarder. An absent type
	// never implies a profession change or a fabricated reward. [none] carries
	// no items and settles on experience alone. The same test gates the
	// available list, so a quest that cannot settle is never offered.
	if !rewardUsable(d) {
		return out, ErrRewardPending
	}
	var preDNLConsumed []ItemNeed
	if model == CollectItems || model == SeekAndMeetNPC {
		needs := collection(d)
		if model == SeekAndMeetNPC {
			obj, _ := SeekMeet(d)
			needs = obj.Items
		}
		if s.DNL != nil {
			for _, n := range needs {
				if s.DNL.IsDNLItem(n.Template) {
					preDNLConsumed = append(preDNLConsumed, n)
				}
			}
			if len(preDNLConsumed) > 0 && !s.DNL.HasItems(role.AccountID, role.ID, preDNLConsumed) {
				return out, fmt.Errorf("required quest items missing")
			}
		}
	}
	commit, e := s.Store.CommitQuestRewardWithMaterials(ctx, role.AccountID, role.ID, r.ID, s.Catalog.Source.Checksum, model, s.Progression.Rules.Model, func(current storage.Character, currentMats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		var state character.State
		var matDeltas map[uint32]int64
		consumed := model == CollectItems || model == SeekAndMeetNPC
		var dnlConsumed []ItemNeed
		if consumed {
			needs := collection(d)
			if model == SeekAndMeetNPC {
				obj, _ := SeekMeet(d)
				needs = obj.Items
			}
			var bagNeeds []ItemNeed
			for _, n := range needs {
				if s.DNL != nil && s.DNL.IsDNLItem(n.Template) {
					dnlConsumed = append(dnlConsumed, n)
				} else {
					bagNeeds = append(bagNeeds, n)
				}
			}
			if len(bagNeeds) > 0 {
				bag, err := inventory.ReadBag(current.State)
				if err != nil {
					return nil, nil, nil, err
				}
				var enough bool
				bag, matDeltas, enough = takeItemsWithAccountMaterials(bag, currentMats, bagNeeds)
				if !enough {
					return nil, nil, nil, fmt.Errorf("required quest items missing")
				}
				current.State, err = inventory.SaveBag(current.State, bag)
				if err != nil {
					return nil, nil, nil, err
				}
			}
		}
		if e := json.Unmarshal(current.State, &state); e != nil {
			return nil, nil, nil, e
		}
		reward := d.RewardCells
		kind := cells(d.Script.Cells, "[reward type]")
		percent := len(kind) == 1 && kind[0].Text == "[percent exp]"
		isOpHope := len(kind) == 1 && kind[0].Text == "[operation hope]"
		isTitleQuest := false
		if en := s.Index().Entries[uint32(r.ID)]; en != nil && en.Grade == "[title]" {
			isTitleQuest = true
		}
		var awakeningReward byte
		var tpReward uint16
		var expertJobReward byte
		var slotExpansionReward byte
		if percent {
			reward = nil
		} else if len(kind) == 1 && kind[0].Text == "[awakening type]" && len(d.RewardCells) == 1 && d.RewardCells[0].Type == 0 && d.RewardCells[0].Value > 0 {
			awakeningReward = byte(d.RewardCells[0].Value)
			reward = nil
		} else if len(kind) == 1 && kind[0].Text == "[expert job]" && len(d.RewardCells) == 1 && d.RewardCells[0].Type == 0 && d.RewardCells[0].Value >= 1 && d.RewardCells[0].Value <= 4 {
			expertJobReward = byte(d.RewardCells[0].Value)
			if state.ExpertJob != 0 && state.ExpertJob != expertJobReward {
				return nil, nil, nil, fmt.Errorf("character already has expert job %d", state.ExpertJob)
			}
			reward = nil
		} else if len(kind) == 1 && kind[0].Text == "[slot expansion]" && len(d.RewardCells) == 1 && d.RewardCells[0].Type == 0 {
			slotExpansionReward = character.SlotExpansionBitForReward(d.RewardCells[0].Value)
			reward = nil
		} else if len(kind) == 1 {
			switch kind[0].Text {
			case "[tp]":
				tpReward = 2
				reward = nil
			case "[evolve step up]", "[slot expansion]", "[expert job]", "[hell challenge]", "[inferno challenge]", "[cosmo challenge]", "[beast dungeon challenge]", "[hell legend]":
				reward = nil
			}
		}
		awards, e := progression.ItemRewards(reward, current.Profession, state.Advancement)
		if e != nil {
			return nil, nil, nil, e
		}
		choices, e := progression.ItemRewards(cells(d.Script.Cells, "[reward selection int data]"), current.Profession, state.Advancement)
		if e != nil {
			return nil, nil, nil, e
		}
		if len(choices) > 0 {
			if int(r.RewardSelection) >= len(choices) {
				return nil, nil, nil, fmt.Errorf("choose an eligible quest reward")
			}
			awards = append(awards, choices[r.RewardSelection])
		} else if r.RewardSelection != 65535 {
			return nil, nil, nil, fmt.Errorf("unexpected reward selection")
		}
		if len(awards) > 0 && s.Inventory == nil {
			return nil, nil, nil, ErrRewardPending
		}
		// EXP, gold, inventory and completion are prepared within one
		// transaction.
		gain, e := progression.QuestExperience(s.Progression.Catalog, d, state.Level)
		if percent {
			gain, e = percentExperience(s.Progression.Catalog.Thresholds, state.Level, s.Progression.Rules.LevelCap, uint64(d.RewardCells[0].Value))
		}
		for _, attribute := range cells(d.Script.Cells, "[attribute]") {
			if attribute.Text == "not give exp quest" {
				gain = 0
			}
		}
		if e != nil {
			return nil, nil, nil, e
		}
		gold, e := progression.QuestGold(s.Progression.Catalog, d, state.Level)
		if e != nil {
			return nil, nil, nil, e
		}
		saved, _, e := s.Progression.ApplyGain(current, uint64(gain))
		if e != nil {
			return nil, nil, nil, e
		}
		var grantedAwakening byte
		var grantedExpertJob byte
		var grantedSlotMask byte
		var grantedSPDiscount bool
		questUnlocksSPDiscount := r.ID == 6413 || r.ID == 12313
		if !questUnlocksSPDiscount {
			for _, tok := range cells(d.Script.Cells, "[check skill on clear]") {
				if tok.Text == "sp discount" {
					questUnlocksSPDiscount = true
					break
				}
			}
		}
		unlockSPDiscount := (questUnlocksSPDiscount || awakeningReward >= 3) && !state.SPDiscountUnlocked
		if awakeningReward > state.Awakening || unlockSPDiscount || tpReward > 0 || (expertJobReward > 0 && expertJobReward != state.ExpertJob) || (slotExpansionReward != 0 && state.SlotExpansionMask&slotExpansionReward != slotExpansionReward) {
			var doc map[string]json.RawMessage
			if e := json.Unmarshal(saved.State, &doc); e != nil {
				return nil, nil, nil, e
			}
			if awakeningReward > state.Awakening {
				rawAwak, e := json.Marshal(awakeningReward)
				if e != nil {
					return nil, nil, nil, e
				}
				doc["awakening"] = rawAwak
				grantedAwakening = awakeningReward
			}
			if unlockSPDiscount || awakeningReward > state.Awakening {
				var nextSt character.State
				if e := json.Unmarshal(saved.State, &nextSt); e != nil {
					return nil, nil, nil, e
				}
				if awakeningReward > nextSt.Awakening {
					nextSt.Awakening = awakeningReward
				}
				skillsChanged := false
				if unlockSPDiscount && character.ApplySPDiscountTransition(s.Learning, current.Profession, &nextSt) {
					doc["sp_discount_unlocked"] = json.RawMessage("true")
					grantedSPDiscount = true
					skillsChanged = true
				} else if awakeningReward > state.Awakening && character.PruneIneligibleAwakeningSkills(s.Learning, current.Profession, &nextSt) {
					skillsChanged = true
				}
				if skillsChanged {
					if rawSP, e := json.Marshal(nextSt.SkillPoints); e == nil {
						doc["skill_points"] = rawSP
					}
					if rawTP, e := json.Marshal(nextSt.TechniquePoints); e == nil {
						doc["technique_points"] = rawTP
					}
					if rawLS, e := json.Marshal(nextSt.LearnedSkills); e == nil {
						doc["learned_skills"] = rawLS
					}
					if rawSS, e := json.Marshal(nextSt.SkillSlots); e == nil {
						doc["skill_slots"] = rawSS
					}
					if nextSt.TacticianRanks == nil {
						delete(doc, "tactician_paid_ranks")
					} else if rawTR, e := json.Marshal(nextSt.TacticianRanks); e == nil {
						doc["tactician_paid_ranks"] = rawTR
					}
					if nextSt.PvPSkills != nil {
						if rawPvP, e := json.Marshal(nextSt.PvPSkills); e == nil {
							doc["pvp_skills"] = rawPvP
						}
					}
				}
			}
			if expertJobReward > 0 && state.ExpertJob == 0 {
				rawEJ, e := json.Marshal(expertJobReward)
				if e != nil {
					return nil, nil, nil, e
				}
				doc["expert_job"] = rawEJ
				doc["expert_job_exp"] = json.RawMessage("0")
				doc["expert_job_shop_level"] = json.RawMessage("1")
				doc["expert_job_shop_endurance"] = json.RawMessage("300")
				delete(doc, "expert_job_recipes")
				delete(doc, "expert_job_rarity_recipes")
				grantedExpertJob = expertJobReward
			}
			if slotExpansionReward != 0 && state.SlotExpansionMask&slotExpansionReward != slotExpansionReward {
				nextMask := state.SlotExpansionMask | slotExpansionReward
				rawMask, e := json.Marshal(nextMask)
				if e != nil {
					return nil, nil, nil, e
				}
				doc["slot_expansion_mask"] = rawMask
				grantedSlotMask = slotExpansionReward
			}
			if tpReward > 0 {
				tp := state.TechniquePoints
				if rawCurTP, ok := doc["technique_points"]; ok {
					var curTP [2]uint16
					if json.Unmarshal(rawCurTP, &curTP) == nil {
						tp = curTP
					}
				}
				tp[0] += tpReward
				tp[1] += tpReward
				rawTP, e := json.Marshal(tp)
				if e != nil {
					return nil, nil, nil, e
				}
				doc["technique_points"] = rawTP
				if state.PvPSkills != nil {
					if rawPvP, ok := doc["pvp_skills"]; ok && len(rawPvP) > 0 {
						var fresh character.PvPSkillTreeState
						if json.Unmarshal(rawPvP, &fresh) == nil {
							state.PvPSkills = &fresh
						}
					}
					state.AddPvPSkillPoints(0, uint32(tpReward))
					if updatedPvP, e := json.Marshal(state.PvPSkills); e == nil {
						doc["pvp_skills"] = updatedPvP
					}
				}
			}
			saved.State, e = json.Marshal(doc)
			if e != nil {
				return nil, nil, nil, e
			}
		}
		// Completion gold comes from the [gold reward table], not from the
		// quest's own cells; it is credited to the wallet (award id 0) in the
		// same transaction. Item awards need the inventory service; gold does
		// not, so a quest that pays only gold still settles when items are
		// unconfigured, as long as the wallet can take it.
		if gold > 0 {
			if s.Inventory == nil {
				return nil, nil, nil, ErrRewardPending
			}
			saved.State, _, e = s.Inventory.Grant(saved.State, 0, gold)
			if e != nil {
				return nil, nil, nil, e
			}
		}
		var items []inventory.AwardReceipt
		var dnlAwards []ItemNeed
		for _, a := range awards {
			if s.DNL != nil && s.DNL.IsDNLItem(a.Template) {
				dnlAwards = append(dnlAwards, ItemNeed{Template: a.Template, Amount: a.Amount})
				continue
			}
			if inventory.IsAccountCubeOrSoul(a.Template) {
				if matDeltas == nil {
					matDeltas = map[uint32]int64{}
				}
				matDeltas[a.Template] += int64(a.Amount)
				slot, _ := inventory.AccountCubeSoulSlot(a.Template)
				items = append(items, inventory.AwardReceipt{Template: a.Template, Amount: a.Amount, Slots: []uint16{slot}})
				continue
			}
			var item inventory.AwardReceipt
			if isOpHope {
				saved.State, item, e = s.Inventory.GrantMaterial(saved.State, a.Template, a.Amount)
			} else {
				saved.State, item, e = s.Inventory.Grant(saved.State, a.Template, a.Amount)
				if e != nil && isTitleQuest {
					saved.State, item, e = s.Inventory.GrantTitleEquipment(saved.State, a.Template, a.Amount)
				}
			}
			if e != nil {
				return nil, nil, nil, e
			}
			items = append(items, item)
		}
		receipt, e := json.Marshal(FinishReceipt{Quest: r.ID, Experience: gain, Gold: gold, Awakening: grantedAwakening, SPDiscountUnlocked: grantedSPDiscount, TP: tpReward, ExpertJob: grantedExpertJob, SlotExpansionMask: grantedSlotMask, Source: s.Catalog.Source.Checksum, Model: s.Progression.Rules.Model, Items: items, DNLConsumed: dnlConsumed, DNLAwards: dnlAwards, Consumed: consumed})
		return saved.State, receipt, matDeltas, e
	}, s.Index().Entries[uint32(r.ID)].Links)
	if e != nil {
		return out, e
	}
	if e = json.Unmarshal(commit.Receipt, &out.Receipt); e != nil {
		return out, e
	}
	if out.Receipt.Quest != r.ID || out.Receipt.Source != s.Catalog.Source.Checksum {
		return out, fmt.Errorf("quest reward receipt mismatch")
	}
	if commit.Applied && s.DNL != nil && (len(out.Receipt.DNLConsumed) > 0 || len(out.Receipt.DNLAwards) > 0) {
		if _, derr := s.DNL.ConsumeAndAward(role.AccountID, role.ID, out.Receipt.DNLConsumed, out.Receipt.DNLAwards); derr != nil {
			return out, derr
		}
	}
	out.Role, out.Applied = commit.Character, commit.Applied
	return out, nil
}

func (s *Service) Completed(ctx context.Context, role storage.Character) ([]uint32, error) {
	states, e := s.Store.Quests(ctx, role.AccountID, role.ID)
	if e != nil {
		return nil, e
	}
	var ids []uint32
	for _, q := range states {
		if q.Status == "completed" {
			if q.ConfigVersion != s.Catalog.Source.Checksum {
				return nil, fmt.Errorf("completed quest source mismatch")
			}
			ids = append(ids, uint32(q.ID))
		}
	}
	return ids, nil
}
