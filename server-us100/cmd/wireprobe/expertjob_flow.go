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
	rank := cat.RankForExp(job, st.ExpertJobExp)
	level = cat.ShopLevelForJob(job, rank, st.ExpertJobShopLevel)
	endurance = st.ExpertJobShopEndurance
	tier, hasTier := cat.RepairTier(job, level)
	maxEnd := uint32(300)
	if hasTier && tier.MaxEndurance > 0 {
		maxEnd = tier.MaxEndurance
	}
	if st.ExpertJobShopLevel == 0 && endurance == 0 {
		endurance = maxEnd
	} else if endurance > maxEnd {
		endurance = maxEnd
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
// when crossing a rank threshold unlocks new [auto learn recipe] entries OR
// updates Enchanter shop level / max endurance (ranks 1..11, 300..700).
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
	if !rcpAdded && len(rarAdded) == 0 && job != protocol.ExpertJobEnchanter {
		return nil
	}
	if job == protocol.ExpertJobEnchanter {
		oldTier, _ := w.expertJob.RepairTier(job, uint32(prevRank))
		newTier, _ := w.expertJob.RepairTier(job, uint32(newRank))
		if newTier.MaxEndurance > oldTier.MaxEndurance && st.ExpertJobShopEndurance > 0 {
			st.ExpertJobShopEndurance += newTier.MaxEndurance - oldTier.MaxEndurance
		} else if st.ExpertJobShopEndurance == 0 && newTier.MaxEndurance > 0 {
			st.ExpertJobShopEndurance = newTier.MaxEndurance
		}
		st.ExpertJobShopLevel = uint32(newRank)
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
		prevExp      uint32
		successCount uint32
		failCount    uint32
		bonusCount   byte
		outputs      []protocol.ExpertJobCraftOutput
		touchedSlots = map[uint16]bool{}
		finalMats    map[uint32]uint32
		savedRole    storage.Character
		applied      bool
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
		var cardUpgrade byte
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
			cardUpgrade = b.Items[cardIdx].Upgrade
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
			rate, minExp, maxExp := w.expertJob.MonsterCardRateAndExp(job, rank, rarityRcp.Rarity)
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

		if isNormal && outKind != "equipment" && successCount > 0 && rank > normalRcp.NeedRank {
			bonusChance := (rank - normalRcp.NeedRank) * 3
			if bonusChance > 20 {
				bonusChance = 20
			}
			for i := uint32(0); i < successCount && bonusCount < 255; i++ {
				if deterministicRoll(seed[:], 50000+i) < bonusChance {
					bonusCount++
				}
			}
		}

		if successCount > 0 {
			totalOut := (successCount + uint32(bonusCount)) * perCraftQty
			if outKind == "equipment" {
				var eqSlots []uint16
				if equipCat != nil && equipCat.Has(outTpl) {
					b, eqSlots, err = b.AddEquipment(equipCat, w.loot.BagRules.EquipmentSlots, outTpl, totalOut)
				} else {
					b, eqSlots, err = b.AddRawEquipment(w.loot.BagRules.EquipmentSlots, outTpl, 35, totalOut)
				}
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
				b, outSlot, err = b.AddWithUpgrade(mergedLoot, w.loot.BagRules, outTpl, totalOut, cardUpgrade)
				if err != nil {
					return nil, nil, nil, expertJobRefusalErr{code: 4, reason: err.Error()}
				}
				touchedSlots[outSlot] = true
			}
			outputs = []protocol.ExpertJobCraftOutput{{Template: outTpl, PerCraftAmount: perCraftQty}}
		}

		maxExp := w.expertJob.MaxExp(job)
		prevRank := w.expertJob.RankForExp(job, st.ExpertJobExp)
		st.ExpertJob = job
		if st.ExpertJobExp+totalExpGain > maxExp {
			st.ExpertJobExp = maxExp
		} else {
			st.ExpertJobExp += totalExpGain
		}
		if job == protocol.ExpertJobEnchanter {
			newRank := w.expertJob.RankForExp(job, st.ExpertJobExp)
			if newRank > prevRank {
				oldTier, _ := w.expertJob.RepairTier(job, uint32(prevRank))
				newTier, _ := w.expertJob.RepairTier(job, uint32(newRank))
				if newTier.MaxEndurance > oldTier.MaxEndurance && st.ExpertJobShopEndurance > 0 {
					st.ExpertJobShopEndurance += newTier.MaxEndurance - oldTier.MaxEndurance
				} else if st.ExpertJobShopEndurance == 0 && newTier.MaxEndurance > 0 {
					st.ExpertJobShopEndurance = newTier.MaxEndurance
				}
			}
			st.ExpertJobShopLevel = uint32(newRank)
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
			"bonus": bonusCount, "fail": failCount, "output": outTpl, "exp_gain": totalExpGain,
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
	ack := protocol.ExpertJobCraftSuccess(outputs, successCount, failCount, bonusCount)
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
	if req.CardSlot == 0 && req.TargetSlot != 0 && req.TargetSlot != 0xffffffff {
		return nil, 17, fmt.Errorf("invalid card slot 0 (target slot %d)", req.TargetSlot)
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
	// Replace CMD 238 ACK with CMD 1929 ACK format (u8(1), u8(entryCount), [u32 tpl, u32 qty]...).
	// Client 0x1404a1444 formats DSTR 0x5f73875 ("成功 x%d 次") using entryCount, so emit
	// one entry per successful craft (up to 255).
	outTpl := uint32(0)
	var successCount uint32
	if len(plan[0].Payload) >= 14 && plan[0].Payload[0] == 1 && plan[0].Payload[1] > 0 {
		outTpl = binary.LittleEndian.Uint32(plan[0].Payload[2:6])
		successCount = binary.LittleEndian.Uint32(plan[0].Payload[10:14])
	}
	var items []protocol.ExpertJobCraftOutput
	if outTpl != 0 && successCount > 0 {
		n := successCount
		if n > 255 {
			n = 255
		}
		items = make([]protocol.ExpertJobCraftOutput, 0, n)
		for i := uint32(0); i < n; i++ {
			items = append(items, protocol.ExpertJobCraftOutput{Template: outTpl, PerCraftAmount: 1})
		}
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
			delSet := make(map[uint32]bool, len(def.GiveupDeleteItems)+len(def.ExtractTools))
			for _, delTpl := range def.GiveupDeleteItems {
				delSet[delTpl] = true
			}
			for _, tool := range def.ExtractTools {
				delSet[tool.Template] = true
			}
			for i := 0; i < len(b.Items); {
				if delSet[b.Items[i].Template] {
					deletedSlots[b.Items[i].Slot] = true
					b.Items = slices.Delete(b.Items, i, i+1)
					continue
				}
				i++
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
		{"expert_job_giveup_info", 0, protocol.NotiExpertJobInfo, protocol.NotiExpertJobInfoPayload(newGiveupCount, 0, nil, nil, 0, 0)},
	}
	if closed := w.closeOwnPersonalShopIfAny(); closed != nil {
		plan = append(plan, *closed)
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
		if active, aerr := w.quests.Active(ctx, saved); aerr == nil {
			if trig, terr := w.mergedQuestTriggers(active); terr == nil && trig != nil {
				plan = append(plan, outboundPacket{"active_quests_triggers_updated", 0, 291, trig})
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

// --- Batch 2: Personal Disassembler & Enchanter Shops ---

func (w *worldSession) closeOwnPersonalShopIfAny() *outboundPacket {
	if w == nil || w.role.WireID == 0 || w.role.WireID == 0xffff {
		return nil
	}
	hub := w.worldHub()
	closed, ok := hub.ClosePersonalShop(w.role.WireID)
	if !ok {
		return nil
	}
	pkt := outboundPacket{
		Name:    "personal_shop_closed",
		Kind:    0,
		ID:      protocol.NotiPersonalShopClosed,
		Payload: protocol.NotiPersonalShopClosedPayload(closed.OwnerWireID),
	}
	hub.BroadcastTownPacket(w, closed.ChannelCtx, closed.TownID, closed.AreaID, pkt)
	return &pkt
}

func (w *worldSession) townPersonalShopListPacket() *outboundPacket {
	if w == nil || w.role.ID == 0 || w.activeDungeon != nil || w.selectingDungeon {
		return nil
	}
	shops := w.worldHub().ShopsInTown(w.channelCtx, w.state.Position.Town, w.state.Position.Area, w.role.WireID)
	if len(shops) == 0 {
		return nil
	}
	return &outboundPacket{
		Name:    "personal_shop_list",
		Kind:    0,
		ID:      protocol.NotiPersonalShopList,
		Payload: protocol.NotiPersonalShopListPayload(shops),
	}
}

// handlePersonalShopOpen answers CMD 590 (0x24e) for Disassembler (type 0) and Enchanter (type 3).
func (w *worldSession) handlePersonalShopOpen(ctx context.Context, p []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.expertJob == nil || w.role.ID == 0 || w.activeDungeon != nil || w.selectingDungeon {
		return nil, 19, fmt.Errorf("personal shop requires town character")
	}
	req, err := protocol.DecodePersonalShopOpen(p)
	if err != nil {
		return nil, 19, err
	}
	st, err := readExpertJobState(w.role.State)
	if err != nil {
		return nil, 19, err
	}
	job := resolveEffectiveExpertJob(st, w.characters, w.account, w.role.ID)
	var rarities []byte
	switch req.ShopType {
	case protocol.PersonalShopTypeDisassembler:
		if job != protocol.ExpertJobDisassembler {
			return nil, 22, fmt.Errorf("disassembler shop requires job 3 (have %d)", job)
		}
	case protocol.PersonalShopTypeEnchanter:
		if job != protocol.ExpertJobEnchanter {
			return nil, 22, fmt.Errorf("enchanter shop requires job 1 (have %d)", job)
		}
		rank := w.expertJob.RankForExp(job, st.ExpertJobExp)
		_, autoRar := w.expertJob.AutoLearnRecipesForRank(job, rank)
		rarities, _ = mergeUniqueByte(st.ExpertJobRarityRecipes, autoRar)
	default:
		return nil, 22, fmt.Errorf("unsupported personal shop type %d", req.ShopType)
	}
	shopLevel, endurance := defaultShopStats(w.expertJob, job, st)
	if endurance == 0 {
		return nil, 19, fmt.Errorf("personal shop endurance depleted")
	}
	fee := req.Fee
	if fee > 10_000_000 {
		fee = 10_000_000
	}
	posX, posY := req.X, req.Y
	if posX == 0 && posY == 0 {
		posX, posY = w.state.Position.X, w.state.Position.Y
	}
	shop := &activePersonalShop{
		OwnerWireID:  w.role.WireID,
		OwnerCharID:  w.role.ID,
		OwnerSession: w,
		ChannelCtx:   w.channelCtx,
		ShopType:     req.ShopType,
		ShopLevel:    byte(shopLevel),
		Fee:          fee,
		Endurance:    endurance,
		TownID:       w.state.Position.Town,
		AreaID:       w.state.Position.Area,
		X:            posX,
		Y:            posY,
		SkinParam:    byte(req.SkinParam),
		Rarities:     rarities,
	}
	hub := w.worldHub()
	info := hub.OpenPersonalShop(shop)
	opened := outboundPacket{
		Name:    "personal_shop_opened",
		Kind:    0,
		ID:      protocol.NotiPersonalShopOpened,
		Payload: protocol.NotiPersonalShopOpenedPayload(info),
	}
	hub.BroadcastTownPacket(w, shop.ChannelCtx, shop.TownID, shop.AreaID, opened)
	return []outboundPacket{
		{"personal_shop_open_ack", 1, protocol.CmdPersonalShopOpen, protocol.PersonalShopOpenSuccess()},
		opened,
	}, 0, nil
}

// handlePersonalShopEnter answers CMD 591 (0x24f).
func (w *worldSession) handlePersonalShopEnter(ctx context.Context, p []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.role.ID == 0 || w.activeDungeon != nil || w.selectingDungeon {
		return nil, 22, fmt.Errorf("cannot enter personal shop outside town")
	}
	req, err := protocol.DecodePersonalShopEnter(p)
	if err != nil {
		return nil, 22, err
	}
	shop, ok := w.worldHub().GetPersonalShop(req.OwnerWireID)
	if !ok || shop.Endurance == 0 {
		return nil, 22, fmt.Errorf("personal shop %d not open", req.OwnerWireID)
	}
	var ack []byte
	if shop.ShopType == protocol.PersonalShopTypeDisassembler {
		ack = protocol.PersonalShopEnterDisassemblerSuccess(shop.ShopLevel, shop.Fee, shop.Endurance)
	} else {
		ack = protocol.PersonalShopEnterEnchanterSuccess(shop.OwnerWireID, shop.Endurance)
	}
	return []outboundPacket{{"personal_shop_enter_ack", 1, protocol.CmdPersonalShopEnter, ack}}, 0, nil
}

// handlePersonalShopClose answers CMD 592 (0x250) with NOTI 526 (no CMD ACK registered in client).
func (w *worldSession) handlePersonalShopClose() ([]outboundPacket, uint16, error) {
	if closed := w.closeOwnPersonalShopIfAny(); closed != nil {
		return []outboundPacket{*closed}, 0, nil
	}
	return nil, 0, nil
}

// handleExpertJobAction answers CMD 237 (0x0ed).
func (w *worldSession) handleExpertJobAction(p []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.role.ID == 0 || w.activeDungeon != nil || w.selectingDungeon {
		return nil, 0x13, fmt.Errorf("expert job action unavailable outside town")
	}
	req, err := protocol.DecodeExpertJobAction(p)
	if err != nil {
		return nil, 0x13, err
	}
	st, err := readExpertJobState(w.role.State)
	if err != nil {
		return nil, 0x13, err
	}
	job := resolveEffectiveExpertJob(st, w.characters, w.account, w.role.ID)
	if job == 0 {
		return nil, 0x13, fmt.Errorf("character has no expert job")
	}
	return []outboundPacket{
		{"expert_job_action_ack", 1, protocol.CmdExpertJobAction, protocol.ExpertJobActionSuccess(req.Slot, req.ItemIndex, job)},
	}, 0, nil
}

// handlePersonalDisassemble answers CMD 235 (0x0eb) for disassembling at a player's shop.
func (w *worldSession) handlePersonalDisassemble(ctx context.Context, wear *inventory.WearService, p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.expertJob == nil || w.loot == nil || w.loot.Store == nil || w.role.ID == 0 || w.activeDungeon != nil || w.selectingDungeon {
		return nil, 22, fmt.Errorf("personal disassemble requires town character")
	}
	req, err := protocol.DecodePersonalDisassemble(p)
	if err != nil {
		return nil, 23, err
	}
	hub := w.worldHub()
	shop, ok := hub.GetPersonalShop(req.OwnerWireID)
	if !ok || shop.ShopType != protocol.PersonalShopTypeDisassembler || shop.Endurance == 0 {
		return nil, 22, fmt.Errorf("disassembler shop %d unavailable", req.OwnerWireID)
	}
	isSelf := shop.OwnerCharID == w.role.ID
	var totalFee uint32
	if !isSelf {
		fee64 := uint64(shop.Fee) * uint64(len(req.Items))
		if fee64 > 0xffffffff {
			return nil, 10, fmt.Errorf("disassemble fee overflow")
		}
		totalFee = uint32(fee64)
	}
	enduranceCost := uint32(len(req.Items))
	if enduranceCost > shop.Endurance {
		enduranceCost = shop.Endurance
	}
	seed := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("personal-disassemble235/%d/%x", w.role.ID, seed)

	var equipCat *inventory.EquipmentCatalog
	var disjointMeta inventory.DisjointMetaLookup
	if wear != nil {
		equipCat = wear.Catalog
		disjointMeta = wear.DisjointMeta
	} else if w.characters != nil {
		equipCat = w.characters.Equipment
	}

	var (
		prevExp      uint32
		expGain      uint32
		newUserGold  uint32
		newEndurance uint32
		rewards      []protocol.DisjointReward
		touchedSlots = map[uint16]bool{}
		finalMats    map[uint32]uint32
		savedRole    storage.Character
		applied      bool
	)
	removeSlots := make(map[uint16]uint32, len(req.Items))
	removedSlotList := make([]uint16, 0, len(req.Items))
	for _, it := range req.Items {
		removeSlots[it.Slot] = it.Template
		removedSlotList = append(removedSlotList, it.Slot)
	}

	savedRole, finalMats, applied, err = w.loot.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "personal-disassemble-v1", func(current storage.Character, mats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, nil, err
		}
		if b.Gold < totalFee {
			return nil, nil, nil, expertJobRefusalErr{code: 10, reason: fmt.Sprintf("insufficient gold: need %d have %d", totalFee, b.Gold)}
		}
		if req.Space == 0 {
			kept := make([]inventory.BagEquipment, 0, len(b.Equipment))
			matched := 0
			for _, eq := range b.Equipment {
				wantTpl, rm := removeSlots[eq.Slot]
				if !rm {
					kept = append(kept, eq)
					continue
				}
				if eq.Template != wantTpl {
					return nil, nil, nil, expertJobRefusalErr{code: 17, reason: fmt.Sprintf("stale equipment at slot %d", eq.Slot)}
				}
				if eq.RentalUntil > 0 || eq.ItemLock == 1 || eq.ItemLock == 2 {
					return nil, nil, nil, expertJobRefusalErr{code: 23, reason: "locked or rental equipment cannot be disassembled"}
				}
				if meta := inventory.ResolveDisjointMeta(equipCat, disjointMeta, eq.Template); meta.Impossible {
					return nil, nil, nil, expertJobRefusalErr{code: 23, reason: "equipment cannot be disassembled"}
				}
				touchedSlots[eq.Slot] = true
				matched++
			}
			if matched != len(req.Items) {
				return nil, nil, nil, expertJobRefusalErr{code: 17, reason: "disassemble equipment slot missing"}
			}
			b.Equipment = kept
		} else {
			kept := make([]inventory.BagEquipment, 0, len(b.Avatars))
			matched := 0
			for _, av := range b.Avatars {
				wantTpl, rm := removeSlots[av.Slot]
				if !rm {
					kept = append(kept, av)
					continue
				}
				if av.Template != wantTpl || av.ItemLock == 1 || av.ItemLock == 2 {
					return nil, nil, nil, expertJobRefusalErr{code: 23, reason: "avatar cannot be disassembled"}
				}
				matched++
			}
			if matched != len(req.Items) {
				return nil, nil, nil, expertJobRefusalErr{code: 17, reason: "disassemble avatar slot missing"}
			}
			b.Avatars = kept
			b.PruneMissingCloneAppearances()
		}
		if totalFee > 0 {
			b.Gold -= totalFee
			touchedSlots[inventory.GoldSlot] = true
		}
		newUserGold = b.Gold

		yields, rew, gain := inventory.PersonalDisassemblerYields(equipCat, disjointMeta, req.Space, req.Items, uint32(shop.ShopLevel), seed[:])
		rewards = rew
		expGain = gain
		deltas := map[uint32]int64{}
		for tpl, delta := range yields {
			deltas[tpl] += int64(delta)
			mats[tpl] += delta
			if slot, ok := inventory.AccountCubeSoulSlot(tpl); ok {
				touchedSlots[slot] = true
			}
		}

		out, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, nil, err
		}
		if isSelf {
			st, err := readExpertJobState(current.State)
			if err != nil {
				return nil, nil, nil, err
			}
			prevExp = st.ExpertJobExp
			_, curEnd := defaultShopStats(w.expertJob, protocol.ExpertJobDisassembler, st)
			if curEnd <= enduranceCost {
				newEndurance = 0
			} else {
				newEndurance = curEnd - enduranceCost
			}
			st.ExpertJob = protocol.ExpertJobDisassembler
			st.ExpertJobShopLevel = uint32(shop.ShopLevel)
			st.ExpertJobShopEndurance = newEndurance
			maxExp := w.expertJob.MaxExp(protocol.ExpertJobDisassembler)
			if st.ExpertJobExp+expGain > maxExp {
				st.ExpertJobExp = maxExp
			} else {
				st.ExpertJobExp += expGain
			}
			out, err = writeExpertJobState(out, st)
			if err != nil {
				return nil, nil, nil, err
			}
		}
		rec, err := json.Marshal(map[string]any{
			"owner": req.OwnerWireID, "space": req.Space, "count": len(req.Items),
			"fee": totalFee, "endurance_cost": enduranceCost, "exp_gain": expGain,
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

	var ownerNewGold uint32
	if !isSelf && shop.OwnerSession != nil && shop.OwnerSession.role.ID != 0 {
		ownerKey := fmt.Sprintf("personal-disassemble235-owner/%d/%x", shop.OwnerCharID, seed)
		ownerRole, oApplied, oErr := w.loot.Store.CommitCharacterEvent(ctx, shop.OwnerSession.account, shop.OwnerSession.role.ID, shop.OwnerSession.role.ConfigVersion, ownerKey, "personal-disassemble-owner-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			ob, err := inventory.ReadBag(current.State)
			if err != nil {
				return nil, nil, err
			}
			ob.Gold += totalFee
			ownerNewGold = ob.Gold
			ost, err := readExpertJobState(current.State)
			if err != nil {
				return nil, nil, err
			}
			_, curEnd := defaultShopStats(w.expertJob, protocol.ExpertJobDisassembler, ost)
			if curEnd <= enduranceCost {
				newEndurance = 0
			} else {
				newEndurance = curEnd - enduranceCost
			}
			ost.ExpertJob = protocol.ExpertJobDisassembler
			ost.ExpertJobShopEndurance = newEndurance
			maxExp := w.expertJob.MaxExp(protocol.ExpertJobDisassembler)
			if ost.ExpertJobExp+expGain > maxExp {
				ost.ExpertJobExp = maxExp
			} else {
				ost.ExpertJobExp += expGain
			}
			out, err := inventory.SaveBag(current.State, ob)
			if err != nil {
				return nil, nil, err
			}
			out, err = writeExpertJobState(out, ost)
			if err != nil {
				return nil, nil, err
			}
			rec, _ := json.Marshal(map[string]any{"fee": totalFee, "endurance": newEndurance, "exp_gain": expGain})
			return out, rec, nil
		})
		if oErr == nil && oApplied {
			ownerRole.WireID = shop.OwnerSession.role.WireID
			shop.OwnerSession.role = ownerRole
			ownerPkts := []outboundPacket{
				{"personal_shop_owner_update", 0, protocol.NotiPersonalShopUpdate, protocol.NotiPersonalShopOwnerUpdatePayload(ownerNewGold, newEndurance, totalFee)},
			}
			if shop.OwnerSession.characters != nil && ownerRole.WireID != 0 && ownerRole.WireID != 0xffff && ownerRole.Name != "" {
				if prof, perr := shop.OwnerSession.characters.EntryBasicProbe(ownerRole, shop.OwnerSession.channelCtx); perr == nil {
					ownerPkts = append(ownerPkts, outboundPacket{"personal_shop_owner_exp", 0, 2, prof})
				}
			}
			hub.pushPackets(shop.OwnerSession, ownerPkts)
		}
	} else if !isSelf {
		if shop.Endurance <= enduranceCost {
			newEndurance = 0
		} else {
			newEndurance = shop.Endurance - enduranceCost
		}
	}

	totalEarned, _ := hub.UpdatePersonalShopStats(shop.OwnerWireID, newEndurance, totalFee)

	ack := protocol.PersonalDisassembleSuccess(removedSlotList, req.Space, req.OwnerWireID, rewards, newUserGold, newEndurance)
	plan := []outboundPacket{{"personal_disassemble_ack", 1, protocol.CmdPersonalDisassemble, ack}}
	if req.Space == 0 {
		if invPkts, ierr := w.expertJobInventoryUpdatePackets(savedRole.State, finalMats, touchedSlots); ierr == nil {
			plan = append(plan, invPkts...)
		}
	} else {
		avRows := make([][protocol.CurrentItemRecordSize]byte, 0, len(req.Items))
		for _, it := range req.Items {
			avRows = append(avRows, protocol.EmptySlotItem(it.Slot))
		}
		sort.Slice(avRows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(avRows[i][:]) < binary.LittleEndian.Uint16(avRows[j][:])
		})
		if avUpd, aerr := protocol.US224InventorySpaceUpdate(1, avRows); aerr == nil {
			plan = append(plan, outboundPacket{"personal_disassemble_avatars_updated", 0, 14, avUpd})
		}
		if invPkts, ierr := w.expertJobInventoryUpdatePackets(savedRole.State, finalMats, touchedSlots); ierr == nil {
			plan = append(plan, invPkts...)
		}
	}
	if isSelf && w.characters != nil && savedRole.WireID != 0 && savedRole.WireID != 0xffff && savedRole.Name != "" {
		if profile, perr := w.characters.EntryBasicProbe(savedRole, w.channelCtx); perr == nil {
			plan = append(plan, outboundPacket{"personal_disassemble_exp_updated", 0, 2, profile})
		}
	}
	if isSelf {
		if rankUp := w.expertJobRankUpAutoLearnNoti(ctx, prevExp); len(rankUp) > 0 {
			plan = append(plan, outboundPacket{"expert_job_autolearn_updated", 0, protocol.NotiExpertJobInfo, rankUp})
		}
	}
	if newEndurance == 0 {
		if closed, ok := hub.ClosePersonalShop(shop.OwnerWireID); ok {
			closePkt := outboundPacket{
				Name:    "personal_shop_closed",
				Kind:    0,
				ID:      protocol.NotiPersonalShopClosed,
				Payload: protocol.NotiPersonalShopClosedPayload(closed.OwnerWireID),
			}
			plan = append(plan, closePkt)
			hub.BroadcastTownPacket(w, closed.ChannelCtx, closed.TownID, closed.AreaID, closePkt)
			if !isSelf && shop.OwnerSession != nil {
				hub.pushPackets(shop.OwnerSession, []outboundPacket{
					{"personal_shop_depleted", 0, protocol.NotiPersonalShopUpdate, protocol.NotiPersonalShopOwnerClosedPayload(0x0a, totalEarned)},
				})
			} else if isSelf {
				plan = append(plan, outboundPacket{"personal_shop_depleted", 0, protocol.NotiPersonalShopUpdate, protocol.NotiPersonalShopOwnerClosedPayload(0x0a, totalEarned)})
			}
		}
	}
	if triggers, terr := w.refreshInventoryQuestTriggers(ctx); terr == nil && triggers != nil {
		plan = append(plan, outboundPacket{"personal_disassemble_quest_triggers", 0, 291, triggers})
	}
	plan = append(plan, w.checkTitleBookAfterDisjoint(uint16(len(req.Items)), rewards)...)
	plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
	return plan, 0, nil
}

// handlePersonalEnchant answers CMD 593 (0x251) for enchanting via an Enchanter booth.
func (w *worldSession) handlePersonalEnchant(ctx context.Context, p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	if w == nil || w.expertJob == nil || w.loot == nil || w.loot.Store == nil || w.role.ID == 0 || w.activeDungeon != nil || w.selectingDungeon {
		return nil, 22, fmt.Errorf("personal enchant requires town character")
	}
	req, err := protocol.DecodePersonalEnchant(p)
	if err != nil {
		return nil, 19, err
	}
	hub := w.worldHub()
	shop, ok := hub.GetPersonalShop(req.OwnerWireID)
	if !ok || shop.ShopType != protocol.PersonalShopTypeEnchanter || shop.Endurance == 0 {
		return nil, 22, fmt.Errorf("enchanter shop %d unavailable", req.OwnerWireID)
	}
	isSelf := shop.OwnerCharID == w.role.ID
	fee := shop.Fee
	if isSelf {
		fee = 0
	}
	seed := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("personal-enchant593/%d/%x", w.role.ID, seed)

	var (
		prevExp       uint32
		succeeded     bool
		cardTpl       uint32
		expGain       uint32
		ownerGold     uint32
		newEndurance  uint32
		touchedSpace0 = map[uint16]bool{}
		touchedWorn   = map[uint16]bool{}
	)
	savedRole, applied, err := w.loot.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "personal-enchant-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		if b.Gold < fee {
			return nil, nil, expertJobRefusalErr{code: 10, reason: fmt.Sprintf("insufficient gold: need %d have %d", fee, b.Gold)}
		}
		cardIdx := -1
		for i := range b.Items {
			if b.Items[i].Slot == req.CardSlot && b.Items[i].Amount > 0 {
				cardIdx = i
				break
			}
		}
		if cardIdx < 0 {
			return nil, nil, expertJobRefusalErr{code: 17, reason: fmt.Sprintf("monster card missing at slot %d", req.CardSlot)}
		}
		cardTpl = b.Items[cardIdx].Template
		var cardRarity byte
		if rr, _, validCard := w.expertJob.FindRarityRecipeByCard(cardTpl); validCard {
			cardRarity = rr.Rarity
		} else if meta, ok := inventory.LookupMonsterCard(cardTpl); ok {
			cardRarity = meta.Rarity
		} else {
			return nil, nil, expertJobRefusalErr{code: 23, reason: fmt.Sprintf("item %d is not a valid monster card", cardTpl)}
		}
		if len(shop.Rarities) > 0 && !slices.Contains(shop.Rarities, cardRarity) {
			return nil, nil, expertJobRefusalErr{code: 21, reason: fmt.Sprintf("enchanter shop does not support card rarity %d", cardRarity)}
		}
		var targetList *[]inventory.BagEquipment
		if req.TargetSpace == 0 {
			b.Equipment = append([]inventory.BagEquipment(nil), b.Equipment...)
			targetList = &b.Equipment
		} else {
			b.Worn = append([]inventory.BagEquipment(nil), b.Worn...)
			targetList = &b.Worn
		}
		targetIdx := -1
		for i := range *targetList {
			if (*targetList)[i].Slot == req.TargetSlot {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			return nil, nil, expertJobRefusalErr{code: 17, reason: fmt.Sprintf("enchant target missing at space=%d slot=%d", req.TargetSpace, req.TargetSlot)}
		}
		rate, minExp, maxExp := w.expertJob.MonsterCardRateAndExp(protocol.ExpertJobEnchanter, int(shop.ShopLevel), cardRarity)
		succeeded = deterministicRoll(seed[:], 0) < rate
		if succeeded {
			(*targetList)[targetIdx].EnchantCard = cardTpl
			(*targetList)[targetIdx].EnchantUpgrade = b.Items[cardIdx].Upgrade
			expGain = deterministicRange(seed[:], 0, minExp, maxExp)
		}
		if b.Items[cardIdx].Amount == 1 {
			b.Items = slices.Delete(b.Items, cardIdx, cardIdx+1)
		} else {
			b.Items[cardIdx].Amount--
		}
		touchedSpace0[req.CardSlot] = true
		if req.TargetSpace == 0 {
			touchedSpace0[req.TargetSlot] = true
		} else {
			touchedWorn[req.TargetSlot] = true
		}
		if fee > 0 {
			b.Gold -= fee
			touchedSpace0[inventory.GoldSlot] = true
		}
		out, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		if isSelf {
			st, err := readExpertJobState(current.State)
			if err != nil {
				return nil, nil, err
			}
			prevExp = st.ExpertJobExp
			ownerGold = b.Gold
			_, curEnd := defaultShopStats(w.expertJob, protocol.ExpertJobEnchanter, st)
			if curEnd <= 1 {
				newEndurance = 0
			} else {
				newEndurance = curEnd - 1
			}
			prevRank := w.expertJob.RankForExp(protocol.ExpertJobEnchanter, st.ExpertJobExp)
			maxExp := w.expertJob.MaxExp(protocol.ExpertJobEnchanter)
			if st.ExpertJobExp+expGain > maxExp {
				st.ExpertJobExp = maxExp
			} else {
				st.ExpertJobExp += expGain
			}
			newRank := w.expertJob.RankForExp(protocol.ExpertJobEnchanter, st.ExpertJobExp)
			if newRank > prevRank {
				oldTier, _ := w.expertJob.RepairTier(protocol.ExpertJobEnchanter, uint32(prevRank))
				newTier, _ := w.expertJob.RepairTier(protocol.ExpertJobEnchanter, uint32(newRank))
				if newTier.MaxEndurance > oldTier.MaxEndurance {
					newEndurance += newTier.MaxEndurance - oldTier.MaxEndurance
				}
			}
			st.ExpertJob = protocol.ExpertJobEnchanter
			st.ExpertJobShopLevel = uint32(newRank)
			st.ExpertJobShopEndurance = newEndurance
			out, err = writeExpertJobState(out, st)
			if err != nil {
				return nil, nil, err
			}
		}
		rec, _ := json.Marshal(map[string]any{"card": cardTpl, "succeeded": succeeded, "fee": fee, "exp_gain": expGain})
		return out, rec, nil
	})
	if err != nil {
		return nil, expertJobRefusalCode(err), err
	}
	savedRole.WireID = w.role.WireID
	w.role = savedRole
	if !applied {
		return nil, 0, nil
	}

	if !isSelf && shop.OwnerSession != nil && shop.OwnerSession.role.ID != 0 {
		ownerKey := fmt.Sprintf("personal-enchant593-owner/%d/%x", shop.OwnerCharID, seed)
		ownerRole, oApplied, oErr := w.loot.Store.CommitCharacterEvent(ctx, shop.OwnerSession.account, shop.OwnerSession.role.ID, shop.OwnerSession.role.ConfigVersion, ownerKey, "personal-enchant-owner-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			ob, err := inventory.ReadBag(current.State)
			if err != nil {
				return nil, nil, err
			}
			ob.Gold += fee
			ownerGold = ob.Gold
			ost, err := readExpertJobState(current.State)
			if err != nil {
				return nil, nil, err
			}
			_, curEnd := defaultShopStats(w.expertJob, protocol.ExpertJobEnchanter, ost)
			if curEnd <= 1 {
				newEndurance = 0
			} else {
				newEndurance = curEnd - 1
			}
			maxExp := w.expertJob.MaxExp(protocol.ExpertJobEnchanter)
			if ost.ExpertJobExp+expGain > maxExp {
				ost.ExpertJobExp = maxExp
			} else {
				ost.ExpertJobExp += expGain
			}
			ost.ExpertJob = protocol.ExpertJobEnchanter
			ost.ExpertJobShopEndurance = newEndurance
			out, err := inventory.SaveBag(current.State, ob)
			if err != nil {
				return nil, nil, err
			}
			out, err = writeExpertJobState(out, ost)
			if err != nil {
				return nil, nil, err
			}
			rec, _ := json.Marshal(map[string]any{"fee": fee, "endurance": newEndurance, "exp_gain": expGain})
			return out, rec, nil
		})
		if oErr == nil && oApplied {
			ownerRole.WireID = shop.OwnerSession.role.WireID
			shop.OwnerSession.role = ownerRole
			ownerPkts := []outboundPacket{
				{"personal_shop_owner_update", 0, protocol.NotiPersonalShopUpdate, protocol.NotiPersonalShopOwnerUpdatePayload(ownerGold, newEndurance, fee)},
			}
			if shop.OwnerSession.characters != nil && ownerRole.WireID != 0 && ownerRole.WireID != 0xffff && ownerRole.Name != "" {
				if prof, perr := shop.OwnerSession.characters.EntryBasicProbe(ownerRole, shop.OwnerSession.channelCtx); perr == nil {
					ownerPkts = append(ownerPkts, outboundPacket{"personal_shop_owner_exp", 0, 2, prof})
				}
			}
			hub.pushPackets(shop.OwnerSession, ownerPkts)
		}
	} else if !isSelf {
		if shop.Endurance <= 1 {
			newEndurance = 0
		} else {
			newEndurance = shop.Endurance - 1
		}
	}

	totalEarned, _ := hub.UpdatePersonalShopStats(shop.OwnerWireID, newEndurance, fee)
	plan := []outboundPacket{
		{"personal_enchant_ack", 1, protocol.CmdPersonalEnchant, protocol.PersonalEnchantSuccess(succeeded, cardTpl, req.TargetSpace, newEndurance, fee, ownerGold)},
	}
	if invPkts, ierr := w.expertJobInventoryUpdatePackets(savedRole.State, nil, touchedSpace0); ierr == nil {
		plan = append(plan, invPkts...)
	}
	if len(touchedWorn) > 0 {
		if b, berr := inventory.ReadBag(savedRole.State); berr == nil {
			var wornRows [][protocol.CurrentItemRecordSize]byte
			for _, wq := range b.Worn {
				if touchedWorn[wq.Slot] {
					wornRows = append(wornRows, inventory.EquipmentRow(wq))
				}
			}
			if len(wornRows) > 0 {
				if wu, werr := protocol.US224WornUpdateWithEmblems(wornRows, b.WornAvatarEmblemMap()); werr == nil {
					plan = append(plan, outboundPacket{"personal_enchant_worn_updated", 0, 14, wu})
				}
				plan = append(plan, statusRecalcPacket("personal_enchant_status_recalculated"))
				if succeeded && w.characters != nil && w.characters.Equipment != nil && savedRole.WireID != 0 && savedRole.WireID != 0xffff {
					if fameBody, ferr := protocol.AdventurerFameUpdate(savedRole.WireID, w.characters.Equipment.AdventurerFame(savedRole.State)); ferr == nil {
						plan = append(plan, outboundPacket{"personal_enchant_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
					}
				}
			}
		}
	}
	if isSelf && w.characters != nil && savedRole.WireID != 0 && savedRole.WireID != 0xffff && savedRole.Name != "" {
		if profile, perr := w.characters.EntryBasicProbe(savedRole, w.channelCtx); perr == nil {
			plan = append(plan, outboundPacket{"personal_enchant_exp_updated", 0, 2, profile})
		}
		if rankUp := w.expertJobRankUpAutoLearnNoti(ctx, prevExp); len(rankUp) > 0 {
			plan = append(plan, outboundPacket{"expert_job_autolearn_updated", 0, protocol.NotiExpertJobInfo, rankUp})
		}
	}
	if newEndurance == 0 {
		if closed, ok := hub.ClosePersonalShop(shop.OwnerWireID); ok {
			closePkt := outboundPacket{
				Name:    "personal_shop_closed",
				Kind:    0,
				ID:      protocol.NotiPersonalShopClosed,
				Payload: protocol.NotiPersonalShopClosedPayload(closed.OwnerWireID),
			}
			plan = append(plan, closePkt)
			hub.BroadcastTownPacket(w, closed.ChannelCtx, closed.TownID, closed.AreaID, closePkt)
			if !isSelf && shop.OwnerSession != nil {
				hub.pushPackets(shop.OwnerSession, []outboundPacket{
					{"personal_shop_depleted", 0, protocol.NotiPersonalShopUpdate, protocol.NotiPersonalShopOwnerClosedPayload(0x0a, totalEarned)},
				})
			} else if isSelf {
				plan = append(plan, outboundPacket{"personal_shop_depleted", 0, protocol.NotiPersonalShopUpdate, protocol.NotiPersonalShopOwnerClosedPayload(0x0a, totalEarned)})
			}
		}
	}
	return plan, 0, nil
}
