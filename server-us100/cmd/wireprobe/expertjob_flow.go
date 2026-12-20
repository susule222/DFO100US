package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
)

type expertJobState struct {
	ExpertJob              byte     `json:"expert_job"`
	ExpertJobExp           uint32   `json:"expert_job_exp"`
	ExpertJobGiveupCount   byte     `json:"expert_job_giveup_count"`
	ExpertJobRecipes       []uint32 `json:"expert_job_recipes"`
	ExpertJobRarityRecipes []byte   `json:"expert_job_rarity_recipes"`
	ExpertJobShopLevel     uint32   `json:"expert_job_shop_level"`
	ExpertJobShopEndurance uint32   `json:"expert_job_shop_endurance"`
}

func readExpertJobState(raw json.RawMessage) (expertJobState, error) {
	var st expertJobState
	if len(raw) == 0 {
		return st, nil
	}
	err := json.Unmarshal(raw, &st)
	return st, err
}

func writeExpertJobState(raw json.RawMessage, st expertJobState) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	put := func(k string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		fields[k] = b
		return nil
	}
	if st.ExpertJob == 0 {
		delete(fields, "expert_job")
	} else if err := put("expert_job", st.ExpertJob); err != nil {
		return nil, err
	}
	if st.ExpertJobExp == 0 {
		delete(fields, "expert_job_exp")
	} else if err := put("expert_job_exp", st.ExpertJobExp); err != nil {
		return nil, err
	}
	if st.ExpertJobGiveupCount == 0 {
		delete(fields, "expert_job_giveup_count")
	} else if err := put("expert_job_giveup_count", st.ExpertJobGiveupCount); err != nil {
		return nil, err
	}
	if len(st.ExpertJobRecipes) == 0 {
		delete(fields, "expert_job_recipes")
	} else if err := put("expert_job_recipes", st.ExpertJobRecipes); err != nil {
		return nil, err
	}
	if len(st.ExpertJobRarityRecipes) == 0 {
		delete(fields, "expert_job_rarity_recipes")
	} else if err := put("expert_job_rarity_recipes", st.ExpertJobRarityRecipes); err != nil {
		return nil, err
	}
	if st.ExpertJobShopLevel == 0 {
		delete(fields, "expert_job_shop_level")
	} else if err := put("expert_job_shop_level", st.ExpertJobShopLevel); err != nil {
		return nil, err
	}
	if st.ExpertJobShopEndurance == 0 {
		delete(fields, "expert_job_shop_endurance")
	} else if err := put("expert_job_shop_endurance", st.ExpertJobShopEndurance); err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

func mergeUniqueUint32(base, add []uint32) ([]uint32, bool) {
	seen := make(map[uint32]bool, len(base)+len(add))
	out := make([]uint32, 0, len(base)+len(add))
	for _, v := range base {
		if v != 0 && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	changed := false
	for _, v := range add {
		if v != 0 && !seen[v] {
			seen[v] = true
			out = append(out, v)
			changed = true
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, changed
}

func mergeUniqueByte(base, add []byte) ([]byte, []byte) {
	seen := make(map[byte]bool, len(base)+len(add))
	out := make([]byte, 0, len(base)+len(add))
	for _, v := range base {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	var added []byte
	for _, v := range add {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
			added = append(added, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	sort.Slice(added, func(i, j int) bool { return added[i] < added[j] })
	return out, added
}

func defaultShopStats(cat *catalog.ExpertJobCatalog, job byte, st expertJobState) (level, endurance uint32) {
	level = st.ExpertJobShopLevel
	if level == 0 {
		level = 1
	}
	endurance = st.ExpertJobShopEndurance
	if st.ExpertJobShopLevel == 0 && endurance == 0 {
		if tier, ok := cat.RepairTier(job, level); ok && tier.MaxEndurance > 0 {
			endurance = tier.MaxEndurance
		} else {
			endurance = 300
		}
	}
	return level, endurance
}

func resolveEffectiveExpertJob(st expertJobState, charSvc *character.Service, accountID, charID int64) byte {
	if st.ExpertJob != 0 {
		return st.ExpertJob
	}
	if st.ExpertJobGiveupCount > 0 || charSvc == nil || charID <= 0 {
		return 0
	}
	return charSvc.CompletedExpertJob(accountID, charID)
}

// prepareExpertJobEntry builds NOTI 205 (0x0cd) for character login, merging
// PVF [auto learn recipe] entries for the character's current profession rank.
func prepareExpertJobEntry(cat *catalog.ExpertJobCatalog, charSvc *character.Service, accountID int64, role storage.Character) []byte {
	if cat == nil || role.ID == 0 {
		return nil
	}
	st, err := readExpertJobState(role.State)
	if err != nil {
		return nil
	}
	job := resolveEffectiveExpertJob(st, charSvc, accountID, role.ID)
	if job == 0 && st.ExpertJobGiveupCount == 0 {
		return nil
	}
	var recipes []uint32
	var rarities []byte
	var shopLevel, shopEndurance uint32
	if job != 0 {
		rank := cat.RankForExp(job, st.ExpertJobExp)
		autoRcp, autoRar := cat.AutoLearnRecipesForRank(job, rank)
		recipes, _ = mergeUniqueUint32(st.ExpertJobRecipes, autoRcp)
		rarities, _ = mergeUniqueByte(st.ExpertJobRarityRecipes, autoRar)
		shopLevel, shopEndurance = defaultShopStats(cat, job, st)
	}
	return protocol.NotiExpertJobInfoPayload(st.ExpertJobGiveupCount, job, recipes, rarities, shopLevel, shopEndurance)
}

// expertJobRankUpAutoLearnNoti builds an incremental NOTI 205 after EXP gain
// ONLY when crossing a rank threshold unlocks new [auto learn recipe] entries.
// For Enchanter, only newly-unlocked rarity bytes are included because the
// client appends to ExpertJobInfo+0x38 without clearing it.
func (w *worldSession) expertJobRankUpAutoLearnNoti(ctx context.Context, prevExp uint32) []byte {
	if w == nil || w.expertJob == nil || w.role.ID == 0 {
		return nil
	}
	st, err := readExpertJobState(w.role.State)
	if err != nil {
		return nil
	}
	job := resolveEffectiveExpertJob(st, w.characters, w.account, w.role.ID)
	if job == 0 {
		return nil
	}
	prevRank := w.expertJob.RankForExp(job, prevExp)
	newRank := w.expertJob.RankForExp(job, st.ExpertJobExp)
	if newRank <= prevRank {
		return nil
	}
	prevRcp, prevRar := w.expertJob.AutoLearnRecipesForRank(job, prevRank)
	newRcp, newRar := w.expertJob.AutoLearnRecipesForRank(job, newRank)
	allRcp, _ := mergeUniqueUint32(st.ExpertJobRecipes, newRcp)
	_, rcpAdded := mergeUniqueUint32(prevRcp, newRcp)
	_, rarAdded := mergeUniqueByte(prevRar, newRar)
	if !rcpAdded && len(rarAdded) == 0 {
		return nil
	}
	shopLevel, shopEndurance := defaultShopStats(w.expertJob, job, st)
	return protocol.NotiExpertJobInfoPayload(st.ExpertJobGiveupCount, job, allRcp, rarAdded, shopLevel, shopEndurance)
}

func (w *worldSession) expertJobPromotionNoti(role storage.Character, job byte) []byte {
	if w == nil || w.expertJob == nil || job == 0 {
		return nil
	}
	st, _ := readExpertJobState(role.State)
	rank := w.expertJob.RankForExp(job, st.ExpertJobExp)
	autoRcp, autoRar := w.expertJob.AutoLearnRecipesForRank(job, rank)
	recipes, _ := mergeUniqueUint32(st.ExpertJobRecipes, autoRcp)
	rarities, _ := mergeUniqueByte(st.ExpertJobRarityRecipes, autoRar)
	shopLevel, shopEndurance := defaultShopStats(w.expertJob, job, st)
	return protocol.NotiExpertJobInfoPayload(st.ExpertJobGiveupCount, job, recipes, rarities, shopLevel, shopEndurance)
}

type expertJobRefusalErr struct {
	code   uint16
	reason string
}

func (e expertJobRefusalErr) Error() string { return e.reason }

func expertJobRefusalCode(err error) uint16 {
	var re expertJobRefusalErr
	if errors.As(err, &re) && re.code != 0 {
		return re.code
	}
	return 23
}

// tryLearnExpertJobRecipe intercepts CMD 44 on profession [recipe] stackables.
// Invalid learns return an error BEFORE consuming the item so the scroll stays in bag.
func (w *worldSession) tryLearnExpertJobRecipe(ctx context.Context, r protocol.UseStackableRequest, rawFrame []byte) ([]outboundPacket, error) {
	if w == nil || w.expertJob == nil || w.loot == nil || w.loot.Store == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("expert job catalog unavailable")
	}
	var targetJob byte
	var needRank int
	var isRarity bool
	var rarityByte byte
	if rcp, ok := w.expertJob.FindRecipe(r.Template); ok {
		targetJob = rcp.Job
		needRank = rcp.NeedRank
	} else if rr, ok := w.expertJob.FindRarityRecipeByID(r.Template); ok {
		targetJob = rr.Job
		needRank = rr.NeedRank
		isRarity = true
		rarityByte = rr.Rarity
	} else {
		return nil, fmt.Errorf("not an expert job recipe")
	}

	st, err := readExpertJobState(w.role.State)
	if err != nil {
		return nil, err
	}
	job := resolveEffectiveExpertJob(st, w.characters, w.account, w.role.ID)
	if job == 0 || job != targetJob {
		return nil, expertJobRefusalErr{code: 22, reason: fmt.Sprintf("recipe %d requires job %d (have %d)", r.Template, targetJob, job)}
	}
	rank := w.expertJob.RankForExp(job, st.ExpertJobExp)
	if needRank > rank+2 {
		return nil, expertJobRefusalErr{code: 19, reason: fmt.Sprintf("recipe %d requires rank %d (have %d)", r.Template, needRank, rank)}
	}
	autoRcp, autoRar := w.expertJob.AutoLearnRecipesForRank(job, rank)
	mergedRcp, _ := mergeUniqueUint32(st.ExpertJobRecipes, autoRcp)
	mergedRar, _ := mergeUniqueByte(st.ExpertJobRarityRecipes, autoRar)
	if isRarity {
		if slices.Contains(mergedRar, rarityByte) {
			return nil, expertJobRefusalErr{code: 23, reason: fmt.Sprintf("rarity recipe %d already learned", r.Template)}
		}
	} else {
		if slices.Contains(mergedRcp, r.Template) {
			return nil, expertJobRefusalErr{code: 23, reason: fmt.Sprintf("recipe %d already learned", r.Template)}
		}
	}

	key := ""
	if len(rawFrame) > 0 {
		key = fmt.Sprintf("learn-recipe44/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
	}
	var learnAddedRar []byte
	var learnAllRcp []uint32
	var learnGiveup byte
	var learnShopLvl, learnShopEnd uint32
	var remaining uint32
	saved, applied, err := w.loot.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "expertjob-learn-recipe-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		idx := -1
		for i := range b.Items {
			if b.Items[i].Slot == r.Slot && b.Items[i].Template == r.Template && b.Items[i].Amount > 0 {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, nil, expertJobRefusalErr{code: 17, reason: fmt.Sprintf("recipe %d missing from slot %d", r.Template, r.Slot)}
		}
		cst, err := readExpertJobState(current.State)
		if err != nil {
			return nil, nil, err
		}
		cjob := resolveEffectiveExpertJob(cst, w.characters, w.account, current.ID)
		if cjob != targetJob {
			return nil, nil, expertJobRefusalErr{code: 22, reason: "expert job mismatch"}
		}
		cst.ExpertJob = cjob
		crank := w.expertJob.RankForExp(cjob, cst.ExpertJobExp)
		cautoRcp, cautoRar := w.expertJob.AutoLearnRecipesForRank(cjob, crank)
		cmergedRcp, _ := mergeUniqueUint32(cst.ExpertJobRecipes, cautoRcp)
		cmergedRar, _ := mergeUniqueByte(cst.ExpertJobRarityRecipes, cautoRar)
		if isRarity {
			if slices.Contains(cmergedRar, rarityByte) {
				return nil, nil, expertJobRefusalErr{code: 23, reason: "rarity recipe already learned"}
			}
			cst.ExpertJobRarityRecipes, _ = mergeUniqueByte(cst.ExpertJobRarityRecipes, []byte{rarityByte})
			learnAddedRar = []byte{rarityByte}
		} else {
			if slices.Contains(cmergedRcp, r.Template) {
				return nil, nil, expertJobRefusalErr{code: 23, reason: "recipe already learned"}
			}
			cst.ExpertJobRecipes, _ = mergeUniqueUint32(cst.ExpertJobRecipes, []uint32{r.Template})
		}
		learnAllRcp, _ = mergeUniqueUint32(cst.ExpertJobRecipes, cautoRcp)
		learnGiveup = cst.ExpertJobGiveupCount
		learnShopLvl, learnShopEnd = defaultShopStats(w.expertJob, cjob, cst)

		b.Items[idx].Amount--
		remaining = b.Items[idx].Amount
		if remaining == 0 {
			b.Items = slices.Delete(b.Items, idx, idx+1)
		}
		out, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		out, err = writeExpertJobState(out, cst)
		if err != nil {
			return nil, nil, err
		}
		rec, err := json.Marshal(map[string]any{"recipe": r.Template, "slot": r.Slot, "remaining": remaining, "is_rarity": isRarity})
		return out, rec, err
	})
	if err != nil {
		return nil, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	ack, err := protocol.UseStackableSuccess(r)
	if err != nil {
		return nil, err
	}
	b, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, err
	}
	rows := b.Rows()
	if remaining == 0 {
		rows = append(rows, protocol.EmptySlotItem(r.Slot))
		sort.Slice(rows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
		})
	}
	update, err := protocol.US224InventoryUpdate(rows)
	if err != nil {
		return nil, err
	}
	plan := []outboundPacket{
		{"item_use_ack", 1, 44, ack},
		{"item_use_inventory_updated", 0, 14, update},
	}
	if applied {
		noti := protocol.NotiExpertJobInfoPayload(learnGiveup, targetJob, learnAllRcp, learnAddedRar, learnShopLvl, learnShopEnd)
		plan = append(plan, outboundPacket{"expert_job_recipe_learned", 0, protocol.NotiExpertJobInfo, noti})
	}
	return plan, nil
}

func deterministicRoll(seed []byte, iter uint32) int {
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], iter)
	h := sha256.New()
	h.Write(seed)
	h.Write(buf[:])
	sum := h.Sum(nil)
	return int(binary.LittleEndian.Uint32(sum[:4]) % 100)
}

func deterministicRange(seed []byte, iter uint32, minV, maxV uint32) uint32 {
	if maxV <= minV {
		return minV
	}
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], iter+10000)
	h := sha256.New()
	h.Write(seed)
	h.Write(buf[:])
	sum := h.Sum(nil)
	span := maxV - minV + 1
	return minV + (binary.LittleEndian.Uint32(sum[:4]) % span)
}

func deductBagOrAccountMaterial(b *inventory.Bag, mats map[uint32]uint32, deltas map[uint32]int64, touchedSlots map[uint16]bool, tpl, need uint32) error {
	if need == 0 {
		return nil
	}
	if acctSlot, isAcct := inventory.AccountCubeSoulSlot(tpl); isAcct {
		avail := mats[tpl]
		if uint64(avail) < uint64(need) {
			return expertJobRefusalErr{code: 17, reason: fmt.Sprintf("insufficient account material %d (need %d have %d)", tpl, need, avail)}
		}
		mats[tpl] = avail - need
		deltas[tpl] -= int64(need)
		touchedSlots[acctSlot] = true
		return nil
	}
	var total uint64
	for _, it := range b.Items {
		if it.Template == tpl {
			total += uint64(it.Amount)
		}
	}
	if total < uint64(need) {
		return expertJobRefusalErr{code: 17, reason: fmt.Sprintf("insufficient material %d (need %d have %d)", tpl, need, total)}
	}
	rem := need
	for i := 0; i < len(b.Items) && rem > 0; {
		if b.Items[i].Template != tpl {
			i++
			continue
		}
		touchedSlots[b.Items[i].Slot] = true
		if b.Items[i].Amount <= rem {
			rem -= b.Items[i].Amount
			b.Items = slices.Delete(b.Items, i, i+1)
			continue
		}
		b.Items[i].Amount -= rem
		rem = 0
		i++
	}
	return nil
}

// handleExpertJobCraft answers CMD 238 (0x0ee) for both normal recipes and
// Enchanter [rarity recipe] card-to-bead crafting.
func (w *worldSession) handleExpertJobCraft(ctx context.Context, p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.expertJob == nil || w.loot == nil || w.loot.Store == nil || w.role.ID == 0 || w.activeDungeon != nil || w.selectingDungeon {
		return nil, 22, fmt.Errorf("expert craft requires an owned town character")
	}
	req, err := protocol.DecodeExpertJobCraft(p)
	if err != nil {
		return nil, 23, err
	}
	normalRcp, isNormal := w.expertJob.FindRecipe(req.RecipeID)
	rarityRcp, isRarity := w.expertJob.FindRarityRecipeByID(req.RecipeID)
	if !isNormal && !isRarity {
		return nil, 23, fmt.Errorf("unknown recipe %d", req.RecipeID)
	}
	seed := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("expert-craft238/%d/%x", w.role.ID, seed)

	var (
		prevExp        uint32
		successCount   uint32
		failCount      uint32
		outputs        []protocol.ExpertJobCraftOutput
		touchedSlots   = map[uint16]bool{}
		finalMats      map[uint32]uint32
		savedRole      storage.Character
		applied        bool
	)
	mergedLoot := w.expertJob.MergeLootOverlay(w.loot.Catalog)
	var equipCat *inventory.EquipmentCatalog
	if w.characters != nil {
		equipCat = w.characters.Equipment
	}

	savedRole, finalMats, applied, err = w.loot.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "expertjob-craft-v1", func(current storage.Character, mats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		st, err := readExpertJobState(current.State)
		if err != nil {
			return nil, nil, nil, err
		}
		prevExp = st.ExpertJobExp
		job := resolveEffectiveExpertJob(st, w.characters, w.account, current.ID)
		if job == 0 {
			return nil, nil, nil, expertJobRefusalErr{code: 22, reason: "no expert job"}
		}
		rank := w.expertJob.RankForExp(job, st.ExpertJobExp)
		autoRcp, autoRar := w.expertJob.AutoLearnRecipesForRank(job, rank)
		ownedRcp, _ := mergeUniqueUint32(st.ExpertJobRecipes, autoRcp)
		ownedRar, _ := mergeUniqueByte(st.ExpertJobRarityRecipes, autoRar)

		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, nil, err
		}
		deltas := map[uint32]int64{}
		var totalExpGain uint32
		var outTpl, perCraftQty uint32
		outKind := "stackable"

		if isNormal {
			if normalRcp.Job != job {
				return nil, nil, nil, expertJobRefusalErr{code: 22, reason: "recipe job mismatch"}
			}
			if !slices.Contains(ownedRcp, req.RecipeID) {
				return nil, nil, nil, expertJobRefusalErr{code: 21, reason: fmt.Sprintf("recipe %d not owned", req.RecipeID)}
			}
			if rank < normalRcp.NeedRank {
				return nil, nil, nil, expertJobRefusalErr{code: 19, reason: fmt.Sprintf("rank %d < required %d", rank, normalRcp.NeedRank)}
			}
			for _, inp := range normalRcp.Inputs {
				need := uint64(inp.Count) * uint64(req.Count)
				if need > 999999 {
					return nil, nil, nil, expertJobRefusalErr{code: 17, reason: "input overflow"}
				}
				if err := deductBagOrAccountMaterial(&b, mats, deltas, touchedSlots, inp.Template, uint32(need)); err != nil {
					return nil, nil, nil, err
				}
			}
			rate, minExp, maxExp := w.expertJob.CompoundRate(job, rank, normalRcp.NeedRank)
			if normalRcp.ProductExp != nil {
				minExp, maxExp = normalRcp.ProductExp.Min, normalRcp.ProductExp.Max
			}
			for i := uint32(0); i < uint32(req.Count); i++ {
				if deterministicRoll(seed[:], i) < int(rate) {
					successCount++
					totalExpGain += deterministicRange(seed[:], i, minExp, maxExp)
				} else {
					failCount++
				}
			}
			outTpl = normalRcp.Output.Template
			perCraftQty = normalRcp.Output.Count
			if perCraftQty == 0 {
				perCraftQty = 1
			}
			outKind = normalRcp.OutputKind
		} else {
			if rarityRcp.Job != job {
				return nil, nil, nil, expertJobRefusalErr{code: 22, reason: "rarity recipe job mismatch"}
			}
			if !slices.Contains(ownedRar, rarityRcp.Rarity) {
				return nil, nil, nil, expertJobRefusalErr{code: 21, reason: fmt.Sprintf("rarity recipe %d not owned", rarityRcp.Rarity)}
			}
			if rank < rarityRcp.NeedRank {
				return nil, nil, nil, expertJobRefusalErr{code: 19, reason: fmt.Sprintf("rank %d < required %d", rank, rarityRcp.NeedRank)}
			}
			if req.CardSlot == 0 || req.CardSlot == 0xffff {
				return nil, nil, nil, expertJobRefusalErr{code: 23, reason: "card slot required for rarity recipe"}
			}
			cardIdx := -1
			for i := range b.Items {
				if b.Items[i].Slot == req.CardSlot {
					cardIdx = i
					break
				}
			}
			if cardIdx < 0 || b.Items[cardIdx].Amount < uint32(req.Count) {
				return nil, nil, nil, expertJobRefusalErr{code: 17, reason: "insufficient monster cards"}
			}
			cardTpl := b.Items[cardIdx].Template
			beadTpl, ok := rarityRcp.CardToBead[cardTpl]
			if !ok || beadTpl == 0 {
				return nil, nil, nil, expertJobRefusalErr{code: 23, reason: fmt.Sprintf("card %d not in rarity recipe %d", cardTpl, rarityRcp.Rarity)}
			}
			touchedSlots[req.CardSlot] = true
			if b.Items[cardIdx].Amount == uint32(req.Count) {
				b.Items = slices.Delete(b.Items, cardIdx, cardIdx+1)
			} else {
				b.Items[cardIdx].Amount -= uint32(req.Count)
			}
			for _, inp := range rarityRcp.Inputs {
				need := uint64(inp.Count) * uint64(req.Count)
				if err := deductBagOrAccountMaterial(&b, mats, deltas, touchedSlots, inp.Template, uint32(need)); err != nil {
					return nil, nil, nil, err
				}
			}
			rate := 100
			minExp, maxExp := uint32(3), uint32(6)
			if def, ok := w.expertJob.Job(job); ok {
				for _, mce := range def.MonsterCardExp {
					if mce.Rank == rank && int(rarityRcp.Rarity) < len(mce.Rates) {
						rate = mce.Rates[rarityRcp.Rarity]
						minExp, maxExp = mce.MinExp, mce.MaxExp
						break
					}
				}
			}
			for i := uint32(0); i < uint32(req.Count); i++ {
				if deterministicRoll(seed[:], i) < rate {
					successCount++
					totalExpGain += deterministicRange(seed[:], i, minExp, maxExp)
				} else {
					failCount++
				}
			}
			outTpl = beadTpl
			perCraftQty = 1
		}

		if successCount > 0 {
			totalOut := successCount * perCraftQty
			if outKind == "equipment" && equipCat != nil && equipCat.Has(outTpl) {
				var eqSlots []uint16
				b, eqSlots, err = b.AddEquipment(equipCat, w.loot.BagRules.EquipmentSlots, outTpl, totalOut)
				if err != nil {
					return nil, nil, nil, expertJobRefusalErr{code: 4, reason: err.Error()}
				}
				for _, sl := range eqSlots {
					touchedSlots[sl] = true
				}
			} else if acctSlot, isAcct := inventory.AccountCubeSoulSlot(outTpl); isAcct {
				mats[outTpl] += totalOut
				deltas[outTpl] += int64(totalOut)
				touchedSlots[acctSlot] = true
			} else {
				var outSlot uint16
				b, outSlot, err = b.Add(mergedLoot, w.loot.BagRules, outTpl, totalOut)
				if err != nil {
					return nil, nil, nil, expertJobRefusalErr{code: 4, reason: err.Error()}
				}
				touchedSlots[outSlot] = true
			}
			outputs = []protocol.ExpertJobCraftOutput{{Template: outTpl, PerCraftAmount: perCraftQty}}
		}

		maxExp := w.expertJob.MaxExp(job)
		st.ExpertJob = job
		if st.ExpertJobExp+totalExpGain > maxExp {
			st.ExpertJobExp = maxExp
		} else {
			st.ExpertJobExp += totalExpGain
		}
		out, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, nil, err
		}
		out, err = writeExpertJobState(out, st)
		if err != nil {
			return nil, nil, nil, err
		}
		rec, err := json.Marshal(map[string]any{
			"recipe": req.RecipeID, "count": req.Count, "success": successCount,
			"fail": failCount, "output": outTpl, "exp_gain": totalExpGain,
		})
		return out, rec, deltas, err
	})
	if err != nil {
		return nil, expertJobRefusalCode(err), err
	}
	savedRole.WireID = w.role.WireID
	w.role = savedRole
	if !applied {
		return nil, 0, nil
	}
	plan, err := w.expertJobInventoryUpdatePackets(savedRole.State, finalMats, touchedSlots)
	if err != nil {
		return nil, 23, err
	}
	ack := protocol.ExpertJobCraftSuccess(outputs, successCount, failCount, 0)
	result := append([]outboundPacket{{"expert_job_craft_ack", 1, protocol.CmdExpertJobCraft, ack}}, plan...)
	if w.characters != nil && savedRole.WireID != 0 && savedRole.WireID != 0xffff && savedRole.Name != "" {
		if profile, perr := w.characters.EntryBasicProbe(savedRole, w.channelCtx); perr == nil {
			result = append(result, outboundPacket{"expert_job_exp_updated", 0, 2, profile})
		}
	}
	if rankUpNoti := w.expertJobRankUpAutoLearnNoti(ctx, prevExp); len(rankUpNoti) > 0 {
		result = append(result, outboundPacket{"expert_job_autolearn_updated", 0, protocol.NotiExpertJobInfo, rankUpNoti})
	}
	if triggers, terr := w.refreshInventoryQuestTriggers(ctx); terr != nil {
		log.Printf("quest sync after expert craft for character %d: %v", savedRole.ID, terr)
	} else if triggers != nil {
		result = append(result, outboundPacket{"expert_job_quest_triggers", 0, 291, triggers})
	}
	result = append(result, w.checkTitleBookServerConditions(ctx)...)
	return result, 0, nil
}

// handleExpertJobEnchantCraft answers CMD 1929 (0x789) for Enchanter UI bead crafting.
func (w *worldSession) handleExpertJobEnchantCraft(ctx context.Context, p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.expertJob == nil || w.loot == nil || w.loot.Store == nil || w.role.ID == 0 {
		return nil, 19, fmt.Errorf("enchant craft requires an owned character")
	}
	req, err := protocol.DecodeExpertJobEnchantCraft(p)
	if err != nil {
		return nil, 19, err
	}
	b, err := inventory.ReadBag(w.role.State)
	if err != nil {
		return nil, 19, err
	}
	var cardTpl uint32
	for _, it := range b.Items {
		if uint32(it.Slot) == req.CardSlot {
			cardTpl = it.Template
			break
		}
	}
	if cardTpl == 0 {
		return nil, 17, fmt.Errorf("card missing at slot %d", req.CardSlot)
	}
	rr, _, ok := w.expertJob.FindRarityRecipeByCard(cardTpl)
	if !ok {
		return nil, 19, fmt.Errorf("card %d has no enchanter recipe", cardTpl)
	}
	synth := make([]byte, 8)
	binary.LittleEndian.PutUint32(synth[0:4], rr.RecipeID)
	binary.LittleEndian.PutUint16(synth[4:6], uint16(req.Count))
	binary.LittleEndian.PutUint16(synth[6:8], uint16(req.CardSlot))
	plan, code, err := w.handleExpertJobCraft(ctx, synth, rawFrame)
	if err != nil {
		return nil, code, err
	}
	if len(plan) == 0 {
		return nil, 0, nil
	}
	// Replace CMD 238 ACK with CMD 1929 ACK format (u8(1), u8(count), [u32 tpl, u32 amount]...).
	outTpl := uint32(0)
	var successCount uint32
	if len(plan[0].Payload) >= 14 && plan[0].Payload[0] == 1 && plan[0].Payload[1] > 0 {
		outTpl = binary.LittleEndian.Uint32(plan[0].Payload[2:6])
		successCount = binary.LittleEndian.Uint32(plan[0].Payload[10:14])
	}
	var items []protocol.ExpertJobCraftOutput
	if outTpl != 0 && successCount > 0 {
		items = []protocol.ExpertJobCraftOutput{{Template: outTpl, PerCraftAmount: successCount}}
	}
	plan[0] = outboundPacket{"expert_job_enchant_craft_ack", 1, protocol.CmdExpertJobEnchantCraft, protocol.ExpertJobEnchantCraftSuccess(items)}
	return plan, 0, nil
}

// handleExpertJobGiveUp answers CMD 239 (0x0ef) to abandon the current profession.
func (w *worldSession) handleExpertJobGiveUp(ctx context.Context, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.expertJob == nil || w.loot == nil || w.loot.Store == nil || w.role.ID == 0 || w.activeDungeon != nil || w.selectingDungeon {
		return nil, 19, fmt.Errorf("give up expert job requires town character")
	}
	key := fmt.Sprintf("expert-giveup239/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
	var (
		newGold        uint32
		newGiveupCount byte
		oldJob         byte
		deletedSlots   = map[uint16]bool{}
		clearQuests    []uint16
	)
	saved, applied, err := w.loot.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "expertjob-giveup-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		st, err := readExpertJobState(current.State)
		if err != nil {
			return nil, nil, err
		}
		oldJob = resolveEffectiveExpertJob(st, w.characters, w.account, current.ID)
		if oldJob == 0 {
			return nil, nil, expertJobRefusalErr{code: 19, reason: "no expert job to abandon"}
		}
		cost := w.expertJob.GiveupCost(oldJob, st.ExpertJobGiveupCount)
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		if b.Gold < cost {
			return nil, nil, expertJobRefusalErr{code: 10, reason: fmt.Sprintf("insufficient gold for give up: need %d have %d", cost, b.Gold)}
		}
		b.Gold -= cost
		newGold = b.Gold
		deletedSlots[inventory.GoldSlot] = true
		if def, ok := w.expertJob.Job(oldJob); ok {
			clearQuests = append([]uint16(nil), def.ClearQuests...)
			for _, delTpl := range def.GiveupDeleteItems {
				for i := 0; i < len(b.Items); {
					if b.Items[i].Template == delTpl {
						deletedSlots[b.Items[i].Slot] = true
						b.Items = slices.Delete(b.Items, i, i+1)
						continue
					}
					i++
				}
			}
		}
		st.ExpertJob = 0
		st.ExpertJobExp = 0
		st.ExpertJobGiveupCount++
		st.ExpertJobRecipes = nil
		st.ExpertJobRarityRecipes = nil
		st.ExpertJobShopLevel = 1
		st.ExpertJobShopEndurance = 300
		newGiveupCount = st.ExpertJobGiveupCount
		out, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		out, err = writeExpertJobState(out, st)
		if err != nil {
			return nil, nil, err
		}
		rec, err := json.Marshal(map[string]any{"old_job": oldJob, "cost": cost, "giveup_count": newGiveupCount})
		return out, rec, err
	})
	if err != nil {
		return nil, expertJobRefusalCode(err), err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	if !applied {
		return nil, 0, nil
	}
	if len(clearQuests) > 0 {
		if derr := w.loot.Store.DeleteCharacterQuests(ctx, w.account, saved.ID, clearQuests); derr != nil {
			log.Printf("clear expert job quests for character %d: %v", saved.ID, derr)
		}
	}
	plan := []outboundPacket{
		{"expert_job_giveup_ack", 1, protocol.CmdExpertJobGiveUp, protocol.ExpertJobGiveUpSuccess(newGold, newGiveupCount)},
	}
	if invPkts, ierr := w.expertJobInventoryUpdatePackets(saved.State, nil, deletedSlots); ierr == nil {
		plan = append(plan, invPkts...)
	}
	if w.characters != nil && saved.WireID != 0 && saved.WireID != 0xffff && saved.Name != "" {
		if profile, perr := w.characters.EntryBasicProbe(saved, w.channelCtx); perr == nil {
			plan = append(plan, outboundPacket{"expert_job_giveup_profile", 0, 2, profile})
		}
	}
	if w.quests != nil {
		if qRows, qerr := w.loot.Store.Quests(ctx, w.account, saved.ID); qerr == nil {
			var completed []uint32
			for _, q := range qRows {
				if q.Status == "completed" {
					completed = append(completed, uint32(q.ID))
				}
			}
			if payload, perr := protocol.CompletedQuests(completed); perr == nil {
				plan = append(plan, outboundPacket{"completed_quests_updated", 0, 342, payload})
			}
		}
		if avail, aerr := w.availableQuestPayload(ctx); aerr == nil {
			plan = append(plan, outboundPacket{"available_quests_updated", 0, 21, avail})
		}
	}
	return plan, 0, nil
}

// handleExpertJobRepair answers CMD 236 (0x0ec) and CMD 603 (0x25b).
func (w *worldSession) handleExpertJobRepair(ctx context.Context, rawFrame []byte, selfFree bool) ([]outboundPacket, uint16, error) {
	if w == nil || w.expertJob == nil || w.loot == nil || w.loot.Store == nil || w.role.ID == 0 {
		return nil, 22, fmt.Errorf("expert shop repair requires owned character")
	}
	cmd := protocol.CmdExpertJobRepair
	if selfFree {
		cmd = protocol.CmdExpertJobRepairSelf
	}
	key := fmt.Sprintf("expert-repair%d/%d/%x", cmd, w.role.ID, sha256.Sum256(rawFrame))
	var newGold, newEndurance uint32
	saved, applied, err := w.loot.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "expertjob-repair-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		st, err := readExpertJobState(current.State)
		if err != nil {
			return nil, nil, err
		}
		job := resolveEffectiveExpertJob(st, w.characters, w.account, current.ID)
		if job != protocol.ExpertJobDisassembler && job != protocol.ExpertJobEnchanter {
			return nil, nil, expertJobRefusalErr{code: 22, reason: "expert shop repair requires disassembler or enchanter"}
		}
		level, _ := defaultShopStats(w.expertJob, job, st)
		tier, ok := w.expertJob.RepairTier(job, level)
		if !ok {
			tier = catalog.ExpertJobRepairTier{Cost: 10000, MaxEndurance: 300}
		}
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		if !selfFree {
			if b.Gold < tier.Cost {
				return nil, nil, expertJobRefusalErr{code: 22, reason: fmt.Sprintf("insufficient gold to repair: need %d have %d", tier.Cost, b.Gold)}
			}
			b.Gold -= tier.Cost
		}
		newGold = b.Gold
		newEndurance = tier.MaxEndurance
		st.ExpertJob = job
		st.ExpertJobShopLevel = level
		st.ExpertJobShopEndurance = newEndurance
		out, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		out, err = writeExpertJobState(out, st)
		if err != nil {
			return nil, nil, err
		}
		rec, err := json.Marshal(map[string]any{"job": job, "level": level, "endurance": newEndurance, "free": selfFree})
		return out, rec, err
	})
	if err != nil {
		return nil, expertJobRefusalCode(err), err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	if !applied {
		return nil, 0, nil
	}
	var ack []byte
	if selfFree {
		ack = protocol.ExpertJobRepairSelfSuccess()
	} else {
		ack = protocol.ExpertJobRepairSuccess(newGold, newEndurance)
	}
	return []outboundPacket{{"expert_job_repair_ack", 1, cmd, ack}}, 0, nil
}

// handleExpertJobUpgrade answers CMD 240 (0x0f0) for Disassembler shop level upgrade.
func (w *worldSession) handleExpertJobUpgrade(ctx context.Context, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.expertJob == nil || w.loot == nil || w.loot.Store == nil || w.role.ID == 0 {
		return nil, 22, fmt.Errorf("expert shop upgrade requires owned character")
	}
	key := fmt.Sprintf("expert-upgrade240/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
	var newGold, newLevel, newEndurance uint32
	saved, applied, err := w.loot.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "expertjob-upgrade-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		st, err := readExpertJobState(current.State)
		if err != nil {
			return nil, nil, err
		}
		job := resolveEffectiveExpertJob(st, w.characters, w.account, current.ID)
		if job != protocol.ExpertJobDisassembler {
			return nil, nil, expertJobRefusalErr{code: 22, reason: "disassembler upgrade requires disassembler"}
		}
		curLevel, _ := defaultShopStats(w.expertJob, job, st)
		if curLevel >= 11 {
			return nil, nil, expertJobRefusalErr{code: 19, reason: "disassembler already max level"}
		}
		targetLevel := curLevel + 1
		rank := w.expertJob.RankForExp(job, st.ExpertJobExp)
		if int(targetLevel) > rank {
			return nil, nil, expertJobRefusalErr{code: 19, reason: fmt.Sprintf("rank %d insufficient for shop level %d", rank, targetLevel)}
		}
		def, _ := w.expertJob.Job(job)
		cost := def.UpgradeCost[targetLevel]
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		if b.Gold < cost {
			return nil, nil, expertJobRefusalErr{code: 22, reason: fmt.Sprintf("insufficient gold to upgrade: need %d have %d", cost, b.Gold)}
		}
		b.Gold -= cost
		newGold = b.Gold
		newLevel = targetLevel
		if tier, ok := w.expertJob.RepairTier(job, targetLevel); ok && tier.MaxEndurance > 0 {
			newEndurance = tier.MaxEndurance
		} else {
			newEndurance = 300
		}
		st.ExpertJob = job
		st.ExpertJobShopLevel = newLevel
		st.ExpertJobShopEndurance = newEndurance
		out, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		out, err = writeExpertJobState(out, st)
		if err != nil {
			return nil, nil, err
		}
		rec, err := json.Marshal(map[string]any{"level": newLevel, "cost": cost, "endurance": newEndurance})
		return out, rec, err
	})
	if err != nil {
		return nil, expertJobRefusalCode(err), err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	if !applied {
		return nil, 0, nil
	}
	return []outboundPacket{
		{"expert_job_upgrade_ack", 1, protocol.CmdExpertJobUpgrade, protocol.ExpertJobUpgradeSuccess(newGold, newLevel, newEndurance)},
	}, 0, nil
}

func (w *worldSession) expertJobInventoryUpdatePackets(state json.RawMessage, mats map[uint32]uint32, touched map[uint16]bool) ([]outboundPacket, error) {
	if len(touched) == 0 {
		return nil, nil
	}
	b, err := inventory.ReadBag(state)
	if err != nil {
		return nil, err
	}
	bySlot := map[uint16][protocol.CurrentItemRecordSize]byte{}
	for _, row := range b.Rows() {
		sl := binary.LittleEndian.Uint16(row[:2])
		if touched[sl] {
			bySlot[sl] = row
		}
	}
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(touched))
	for sl := range touched {
		if sl == inventory.GoldSlot {
			rows = append(rows, protocol.OrdinaryItem(inventory.GoldSlot, inventory.GoldTemplate, b.Gold))
			continue
		}
		if tpl, isAcct := inventory.AccountCubeSoulTemplate(sl); isAcct && mats != nil {
			amt := mats[tpl]
			if amt == 0 {
				rows = append(rows, protocol.EmptySlotItem(sl))
			} else {
				rows = append(rows, protocol.OrdinaryItem(sl, tpl, amt))
			}
			continue
		}
		if row, ok := bySlot[sl]; ok {
			rows = append(rows, row)
		} else {
			rows = append(rows, protocol.EmptySlotItem(sl))
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
	})
	update, err := protocol.US224InventorySpaceUpdate(0, rows)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{{"expert_job_inventory_updated", 0, 14, update}}, nil
}
