package catalog

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

const (
	ExpertJobIDEnchanter    byte = 1
	ExpertJobIDAlchemist    byte = 2
	ExpertJobIDDisassembler byte = 3
	ExpertJobIDAnimator     byte = 4
)

// ExpertJobCatalog holds PVF-backed data for all four US100 professions
// (character/expertjob/*.exj + referenced recipe and output item scripts).
type ExpertJobCatalog struct {
	Source   string                       `json:"source"`
	Jobs     map[byte]*ExpertJobDef       `json:"jobs"`
	ItemMeta map[uint32]ExpertJobItemMeta `json:"item_meta"`

	recipeByID       map[uint32]*ExpertJobRecipe
	rarityRecipeByID map[uint32]*ExpertJobRarityRecipe
	rarityByCard     map[uint32]rarityCardBinding
	beadToCard       map[uint32]uint32
	toolByID         map[uint32]toolBinding
}

type rarityCardBinding struct {
	recipe *ExpertJobRarityRecipe
	beadID uint32
}

type toolBinding struct {
	job  byte
	tool ExpertJobExtractTool
}

type ExpertJobDef struct {
	Job                 byte                      `json:"job"`
	Name                string                    `json:"name"`
	SkillID             uint32                    `json:"skill_id,omitempty"`
	ClearQuests         []uint16                  `json:"clear_quests,omitempty"`
	GiveupCost          []uint32                  `json:"giveup_cost,omitempty"`
	GiveupDeleteItems   []uint32                  `json:"giveup_delete_items,omitempty"`
	ExpThresholds       []uint32                  `json:"exp_thresholds,omitempty"`
	AutoLearnRecipes    []ExpertJobAutoLearn      `json:"auto_learn_recipes,omitempty"`
	CompoundRates       []ExpertJobCompoundRate   `json:"compound_rates,omitempty"`
	ProductExp          map[uint32]ExpertJobExp   `json:"product_exp,omitempty"`
	MonsterCardExp      []ExpertJobMonsterCardExp `json:"monster_card_exp,omitempty"`
	UpgradeCost         map[uint32]uint32         `json:"upgrade_cost,omitempty"`
	EnduranceRepairCost []ExpertJobRepairTier     `json:"endurance_repair_cost,omitempty"`
	EnduranceInitial    uint32                    `json:"endurance_initial,omitempty"`
	ExtractTools        []ExpertJobExtractTool    `json:"extract_tools,omitempty"`
	ExtractionResults   []ExpertJobExtractResult  `json:"extraction_results,omitempty"`
	AdditionalResults   []ExpertJobBonusResult    `json:"additional_results,omitempty"`
	BigWinResults       []ExpertJobBonusResult    `json:"big_win_results,omitempty"`
	EnchanterBaseItem   uint32                    `json:"enchanter_base_item,omitempty"`
	EnchanterBaseRate   uint32                    `json:"enchanter_base_rate,omitempty"`
	Recipes             []ExpertJobRecipe         `json:"recipes,omitempty"`
	RarityRecipes       []ExpertJobRarityRecipe   `json:"rarity_recipes,omitempty"`
}

type ExpertJobAutoLearn struct {
	Rank     int    `json:"rank"`
	RecipeID uint32 `json:"recipe_id"`
}

type ExpertJobCompoundRate struct {
	LevelDiff   int32 `json:"level_diff"`
	SuccessRate int32 `json:"success_rate"`
	MinExp      int32 `json:"min_exp"`
	MaxExp      int32 `json:"max_exp"`
}

type ExpertJobExp struct {
	Min uint32 `json:"min"`
	Max uint32 `json:"max"`
}

type ExpertJobMonsterCardExp struct {
	Rank   int    `json:"rank"`
	Rates  []int  `json:"rates"`
	MinExp uint32 `json:"min_exp"`
	MaxExp uint32 `json:"max_exp"`
}

type ExpertJobRepairTier struct {
	Cost         uint32 `json:"cost"`
	MaxEndurance uint32 `json:"max_endurance"`
}

type ExpertJobExtractTool struct {
	Template uint32 `json:"template"`
	NeedRank int    `json:"need_rank"`
	MinExp   uint32 `json:"min_exp"`
	MaxExp   uint32 `json:"max_exp"`
}

type ExpertJobExtractResult struct {
	ToolTemplate uint32  `json:"tool_template"`
	BandOrRarity int32   `json:"band_or_rarity"`
	Flag         int32   `json:"flag"`
	ItemTemplate uint32  `json:"item_template"`
	Rate         float32 `json:"rate"`
	Min          int32   `json:"min"`
	Max          int32   `json:"max"`
	Bonus        int32   `json:"bonus"`
}

type ExpertJobBonusResult struct {
	Rarity       int32   `json:"rarity"`
	MinLevel     int32   `json:"min_level"`
	MaxLevel     int32   `json:"max_level"`
	ItemTemplate uint32  `json:"item_template"`
	Weight       int32   `json:"weight"`
	Chance       float32 `json:"chance"`
}

type ExpertJobItemCount struct {
	Template uint32 `json:"template"`
	Count    uint32 `json:"count"`
}

type ExpertJobRecipe struct {
	Job         byte                 `json:"job"`
	Index       int32                `json:"index"`
	RecipeID    uint32               `json:"recipe_id"`
	NeedRank    int                  `json:"need_rank"`
	Inputs      []ExpertJobItemCount `json:"inputs"`
	Output      ExpertJobItemCount   `json:"output"`
	OutputKind  string               `json:"output_kind"`
	GoldCost    uint32               `json:"gold_cost,omitempty"`
	ProductExp  *ExpertJobExp        `json:"product_exp,omitempty"`
	SourcePath  string               `json:"source_path,omitempty"`
	OnlySellOut bool                 `json:"only_sell_out,omitempty"`
}

type ExpertJobRarityRecipe struct {
	Job        byte                 `json:"job"`
	Rarity     byte                 `json:"rarity"`
	RecipeID   uint32               `json:"recipe_id"`
	NeedRank   int                  `json:"need_rank"`
	Inputs     []ExpertJobItemCount `json:"inputs"`
	CardToBead map[uint32]uint32    `json:"card_to_bead"`
	SourcePath string               `json:"source_path,omitempty"`
}

type ExpertJobItemMeta struct {
	ID            uint32 `json:"id"`
	Kind          string `json:"kind"`
	StackableType string `json:"stackable_type,omitempty"`
	StackLimit    uint32 `json:"stack_limit,omitempty"`
	Rarity        int32  `json:"rarity,omitempty"`
	Grade         int32  `json:"grade,omitempty"`
}

func (c *ExpertJobCatalog) buildIndex() {
	c.recipeByID = map[uint32]*ExpertJobRecipe{}
	c.rarityRecipeByID = map[uint32]*ExpertJobRarityRecipe{}
	c.rarityByCard = map[uint32]rarityCardBinding{}
	c.beadToCard = map[uint32]uint32{}
	c.toolByID = map[uint32]toolBinding{}
	for job, def := range c.Jobs {
		if def == nil {
			continue
		}
		def.Job = job
		for i := range def.Recipes {
			r := &def.Recipes[i]
			r.Job = job
			c.recipeByID[r.RecipeID] = r
		}
		for i := range def.RarityRecipes {
			rr := &def.RarityRecipes[i]
			rr.Job = job
			c.rarityRecipeByID[rr.RecipeID] = rr
			for cardID, beadID := range rr.CardToBead {
				c.rarityByCard[cardID] = rarityCardBinding{recipe: rr, beadID: beadID}
				if beadID != 0 {
					c.beadToCard[beadID] = cardID
				}
			}
		}
		for _, tool := range def.ExtractTools {
			c.toolByID[tool.Template] = toolBinding{job: job, tool: tool}
		}
	}
}

func LoadExpertJobCatalog(path string) (*ExpertJobCatalog, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cat ExpertJobCatalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return nil, fmt.Errorf("decode expert job catalog %s: %w", path, err)
	}
	if len(cat.Jobs) == 0 {
		return nil, fmt.Errorf("expert job catalog %s contains no jobs", path)
	}
	cat.buildIndex()
	return &cat, nil
}

// LoadExpertJobCatalogBestEffort resolves expertjob.generated.json next to the
// quest catalog or under configs/us100. Returns nil when absent.
func LoadExpertJobCatalogBestEffort(questCatalogPath string) *ExpertJobCatalog {
	candidates := []string{}
	if questCatalogPath != "" {
		dir := filepath.Dir(questCatalogPath)
		candidates = append(candidates, filepath.Join(dir, "expertjob.generated.json"))
	}
	candidates = append(candidates,
		filepath.Join("configs", "us100", "expertjob.generated.json"),
		filepath.Join("server-us100", "configs", "us100", "expertjob.generated.json"),
	)
	for _, p := range candidates {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		cat, err := LoadExpertJobCatalog(p)
		if err == nil {
			return cat
		}
	}
	return nil
}

func (c *ExpertJobCatalog) Job(job byte) (*ExpertJobDef, bool) {
	if c == nil {
		return nil, false
	}
	d, ok := c.Jobs[job]
	return d, ok && d != nil
}

func (c *ExpertJobCatalog) RankForExp(job byte, exp uint32) int {
	def, ok := c.Job(job)
	if !ok || len(def.ExpThresholds) == 0 {
		// Default US100 table when job missing.
		defaults := [...]uint32{20, 133, 246, 359, 472, 585, 698, 811, 939, 1067, 1195}
		rank := 1
		for _, t := range defaults[:len(defaults)-1] {
			if exp < t {
				break
			}
			rank++
		}
		return rank
	}
	rank := 1
	for _, t := range def.ExpThresholds[:len(def.ExpThresholds)-1] {
		if exp < t {
			break
		}
		rank++
	}
	return rank
}

func (c *ExpertJobCatalog) MaxExp(job byte) uint32 {
	def, ok := c.Job(job)
	if !ok || len(def.ExpThresholds) == 0 {
		return 1195
	}
	return def.ExpThresholds[len(def.ExpThresholds)-1]
}

// AutoLearnRecipesForRank returns all normal recipe IDs and rarity bytes
// configured in PVF [auto learn recipe] with rank <= currentRank.
func (c *ExpertJobCatalog) AutoLearnRecipesForRank(job byte, currentRank int) ([]uint32, []byte) {
	def, ok := c.Job(job)
	if !ok {
		return nil, nil
	}
	var recipes []uint32
	var rarities []byte
	seenRcp := map[uint32]bool{}
	seenRar := map[byte]bool{}
	for _, a := range def.AutoLearnRecipes {
		if a.Rank > currentRank {
			continue
		}
		if rr, ok := c.rarityRecipeByID[a.RecipeID]; ok && rr.Job == job {
			if !seenRar[rr.Rarity] {
				seenRar[rr.Rarity] = true
				rarities = append(rarities, rr.Rarity)
			}
			continue
		}
		if !seenRcp[a.RecipeID] {
			seenRcp[a.RecipeID] = true
			recipes = append(recipes, a.RecipeID)
		}
	}
	sort.Slice(recipes, func(i, j int) bool { return recipes[i] < recipes[j] })
	sort.Slice(rarities, func(i, j int) bool { return rarities[i] < rarities[j] })
	return recipes, rarities
}

func (c *ExpertJobCatalog) FindRecipe(recipeID uint32) (*ExpertJobRecipe, bool) {
	if c == nil {
		return nil, false
	}
	r, ok := c.recipeByID[recipeID]
	return r, ok
}

func (c *ExpertJobCatalog) FindRarityRecipeByID(recipeID uint32) (*ExpertJobRarityRecipe, bool) {
	if c == nil {
		return nil, false
	}
	rr, ok := c.rarityRecipeByID[recipeID]
	return rr, ok
}

func (c *ExpertJobCatalog) FindRarityRecipeByCard(cardID uint32) (*ExpertJobRarityRecipe, uint32, bool) {
	if c == nil {
		return nil, 0, false
	}
	b, ok := c.rarityByCard[cardID]
	if !ok {
		return nil, 0, false
	}
	return b.recipe, b.beadID, true
}

func (c *ExpertJobCatalog) FindCardByBead(beadID uint32) (uint32, bool) {
	if c == nil || beadID == 0 {
		return 0, false
	}
	cardID, ok := c.beadToCard[beadID]
	return cardID, ok
}

// MonsterCardRateAndExp resolves the Enchanter card-to-bead success rate (0..100)
// and EXP gain range for a profession rank and card rarity. In US100 PVF
// enchanter.exj [monster card exp], Legendary (rarity 6) is stored at index 5
// (90% at rank 10, 100% at rank 11) while index 6 is 0 across all ranks.
func (c *ExpertJobCatalog) MonsterCardRateAndExp(job byte, rank int, rarity byte) (rate int, minExp, maxExp uint32) {
	if def, ok := c.Job(job); ok {
		for _, mce := range def.MonsterCardExp {
			if mce.Rank != rank {
				continue
			}
			idx := int(rarity)
			if rarity == 6 && len(mce.Rates) > 5 && (len(mce.Rates) <= 6 || mce.Rates[6] == 0) {
				idx = 5
			}
			if idx >= 0 && idx < len(mce.Rates) {
				return mce.Rates[idx], mce.MinExp, mce.MaxExp
			}
		}
	}
	return 100, 3, 6
}

// ShopLevelForJob returns the effective personal shop level (1..11).
// Enchanter shop level tracks profession rank; Disassembler shop level is persisted.
func (c *ExpertJobCatalog) ShopLevelForJob(job byte, rank int, persisted uint32) uint32 {
	if job == ExpertJobIDEnchanter {
		if rank < 1 {
			return 1
		}
		if rank > 11 {
			return 11
		}
		return uint32(rank)
	}
	if persisted < 1 {
		return 1
	}
	if persisted > 11 {
		return 11
	}
	return persisted
}

func ejSeedRoll(seed []byte, salt uint32, mod uint32) uint32 {
	if mod == 0 {
		return 0
	}
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], salt)
	h := sha256.New()
	h.Write(seed)
	h.Write(buf[:])
	sum := h.Sum(nil)
	return binary.LittleEndian.Uint32(sum[:4]) % mod
}

func pickWeightedBonus(entries []ExpertJobBonusResult, seed []byte, salt uint32) (ExpertJobBonusResult, bool) {
	if len(entries) == 0 {
		return ExpertJobBonusResult{}, false
	}
	var totalWeight uint32
	for _, e := range entries {
		if e.Weight > 0 {
			totalWeight += uint32(e.Weight)
		}
	}
	if totalWeight == 0 {
		idx := ejSeedRoll(seed, salt, uint32(len(entries)))
		return entries[idx], true
	}
	roll := ejSeedRoll(seed, salt, totalWeight)
	var acc uint32
	for _, e := range entries {
		if e.Weight <= 0 {
			continue
		}
		acc += uint32(e.Weight)
		if roll < acc {
			return e, true
		}
	}
	return entries[len(entries)-1], true
}

// ResolveExtraction computes PVF-driven extraction outputs and EXP gain for
// Enchanter (1), Alchemist (2), and Animator (4), including tool tier bonuses,
// Animator rarity 0..3 scaling (1/2/3/4), additional_results, and big_win_results.
func (c *ExpertJobCatalog) ResolveExtraction(job byte, toolTpl uint32, equipLevel uint32, equipRarity int32, seed []byte) ([]ExpertJobItemCount, uint32, bool) {
	def, ok := c.Job(job)
	if !ok {
		return nil, 0, false
	}
	tjob, tool, ok := c.FindExtractTool(toolTpl)
	if !ok || tjob != job {
		return nil, 0, false
	}
	if equipLevel == 0 || equipLevel > 200 || equipRarity < 0 || equipRarity > 6 {
		return nil, 0, false
	}
	bandOrRarity := equipRarity
	if job == ExpertJobIDAnimator && equipRarity <= 3 {
		switch {
		case equipLevel <= 30:
			bandOrRarity = 0
		case equipLevel <= 50:
			bandOrRarity = 1
		case equipLevel <= 70:
			bandOrRarity = 2
		default:
			bandOrRarity = 3
		}
	}
	var matched *ExpertJobExtractResult
	var fallback *ExpertJobExtractResult
	for i := range def.ExtractionResults {
		r := &def.ExtractionResults[i]
		if r.BandOrRarity != bandOrRarity {
			continue
		}
		if r.ToolTemplate == toolTpl {
			matched = r
			break
		}
		if fallback == nil {
			fallback = r
		}
	}
	if matched == nil {
		matched = fallback
	}
	if matched == nil || matched.ItemTemplate == 0 {
		return nil, 0, false
	}

	var baseQty uint32
	if job == ExpertJobIDAnimator && equipRarity <= 3 {
		baseQty = uint32(equipRarity + 1) // Common=1, Uncommon=2, Rare=3, Unique=4
		if tool.NeedRank >= 5 {
			chance := uint32(matched.Rate * 10000)
			if chance == 0 && matched.Bonus > 0 {
				chance = uint32(matched.Bonus * 100)
			}
			if chance > 10000 {
				chance = 10000
			}
			if chance > 0 && ejSeedRoll(seed, 101, 10000) < chance {
				baseQty++
			}
		}
	} else {
		lo, hi := matched.Min, matched.Max
		if hi < lo {
			lo, hi = hi, lo
		}
		if lo < 1 {
			lo = 1
		}
		if hi < lo {
			hi = lo
		}
		if hi == lo {
			baseQty = uint32(lo)
		} else {
			baseQty = uint32(lo) + ejSeedRoll(seed, 102, uint32(hi-lo+1))
		}
		if matched.Rate > 0 && matched.Bonus > 0 {
			chance := uint32(matched.Rate * 10000)
			if chance > 10000 {
				chance = 10000
			}
			if ejSeedRoll(seed, 103, 10000) < chance {
				maxBonus := uint32(matched.Bonus)
				if maxBonus > 3 {
					maxBonus = 3
				}
				baseQty += 1 + ejSeedRoll(seed, 104, maxBonus)
			}
		}
	}

	out := make([]ExpertJobItemCount, 0, 3)
	outIdx := map[uint32]int{}
	addOut := func(tpl, cnt uint32) {
		if tpl == 0 || cnt == 0 {
			return
		}
		if i, exists := outIdx[tpl]; exists {
			out[i].Count += cnt
			return
		}
		outIdx[tpl] = len(out)
		out = append(out, ExpertJobItemCount{Template: tpl, Count: cnt})
	}
	addOut(matched.ItemTemplate, baseQty)

	// Filter and roll additional_results.
	var addCandidates []ExpertJobBonusResult
	for _, e := range def.AdditionalResults {
		if e.Rarity == equipRarity && int32(equipLevel) >= e.MinLevel && int32(equipLevel) <= e.MaxLevel && e.ItemTemplate != 0 {
			addCandidates = append(addCandidates, e)
		}
	}
	if chosen, ok := pickWeightedBonus(addCandidates, seed, 201); ok {
		if chosen.Chance >= 1.0 {
			qty := uint32(chosen.Chance)
			if qty == 0 {
				qty = 1
			}
			addOut(chosen.ItemTemplate, qty)
		} else if chosen.Chance > 0 {
			prob := uint32(chosen.Chance * 10000)
			if prob > 10000 {
				prob = 10000
			}
			if ejSeedRoll(seed, 202, 10000) < prob {
				addOut(chosen.ItemTemplate, 1)
			}
		}
	}

	// Filter and roll big_win_results.
	var bigCandidates []ExpertJobBonusResult
	for _, e := range def.BigWinResults {
		if e.Rarity == equipRarity && int32(equipLevel) >= e.MinLevel && int32(equipLevel) <= e.MaxLevel && e.ItemTemplate != 0 {
			bigCandidates = append(bigCandidates, e)
		}
	}
	if chosen, ok := pickWeightedBonus(bigCandidates, seed, 301); ok {
		if chosen.Chance >= 1.0 {
			if ejSeedRoll(seed, 302, 100) < 15 {
				qty := uint32(chosen.Chance)
				if qty == 0 {
					qty = 1
				}
				addOut(chosen.ItemTemplate, qty)
			}
		} else if chosen.Chance > 0 {
			prob := uint32(chosen.Chance * 10000)
			if prob > 10000 {
				prob = 10000
			}
			if ejSeedRoll(seed, 302, 10000) < prob {
				addOut(chosen.ItemTemplate, 1)
			}
		}
	}

	expGain := tool.MaxExp
	if expGain == 0 {
		expGain = 1
	}
	return out, expGain, true
}

func (c *ExpertJobCatalog) IsRecipeTemplate(recipeID uint32) bool {
	if _, ok := c.FindRecipe(recipeID); ok {
		return true
	}
	_, ok := c.FindRarityRecipeByID(recipeID)
	return ok
}

func (c *ExpertJobCatalog) FindExtractTool(template uint32) (byte, ExpertJobExtractTool, bool) {
	if c == nil {
		return 0, ExpertJobExtractTool{}, false
	}
	b, ok := c.toolByID[template]
	if !ok {
		return 0, ExpertJobExtractTool{}, false
	}
	return b.job, b.tool, true
}

// LootItemFor adapts PVF-backed profession item metadata to catalog.LootItem
// for Bag.Add / stack limit handling when an item is omitted from loot.generated.json.
func (c *ExpertJobCatalog) LootItemFor(tpl uint32) (LootItem, bool) {
	if c == nil {
		return LootItem{}, false
	}
	m, ok := c.ItemMeta[tpl]
	if !ok {
		return LootItem{}, false
	}
	return LootItem{
		ID:            m.ID,
		Kind:          m.Kind,
		Grade:         m.Grade,
		Rarity:        m.Rarity,
		StackableType: m.StackableType,
		StackLimit:    m.StackLimit,
	}, true
}

// MergeLootOverlay returns a shallow copy of base whose Items map includes all
// missing profession item metadata from c and synthesized Enchanter beads from
// rarity recipes. Safe to call when c is nil.
func (c *ExpertJobCatalog) MergeLootOverlay(base LootCatalog) LootCatalog {
	if c == nil {
		return base
	}
	merged := base
	merged.Items = make(map[uint32]LootItem, len(base.Items)+len(c.ItemMeta)+len(c.beadToCard))
	for k, v := range base.Items {
		merged.Items[k] = v
	}
	for id, m := range c.ItemMeta {
		if _, exists := merged.Items[id]; exists {
			continue
		}
		if m.Kind == "stackable" {
			merged.Items[id] = LootItem{
				ID:            m.ID,
				Kind:          m.Kind,
				Grade:         m.Grade,
				Rarity:        m.Rarity,
				StackableType: m.StackableType,
				StackLimit:    m.StackLimit,
			}
		}
	}
	for _, def := range c.Jobs {
		if def == nil {
			continue
		}
		for _, rr := range def.RarityRecipes {
			for _, beadID := range rr.CardToBead {
				if beadID == 0 {
					continue
				}
				if _, exists := merged.Items[beadID]; exists {
					continue
				}
				merged.Items[beadID] = LootItem{
					ID:            beadID,
					Kind:          "stackable",
					Rarity:        int32(rr.Rarity),
					StackableType: "[waste]",
					StackLimit:    1000,
				}
			}
		}
	}
	return merged
}

// GiveupCost returns the gold cost to abandon a profession given the number of
// previous abandonments.
func (c *ExpertJobCatalog) GiveupCost(job byte, giveupCount byte) uint32 {
	def, ok := c.Job(job)
	if !ok || len(def.GiveupCost) == 0 {
		defaults := [...]uint32{1000, 10000, 100000, 1000000}
		idx := int(giveupCount)
		if idx >= len(defaults) {
			idx = len(defaults) - 1
		}
		return defaults[idx]
	}
	idx := int(giveupCount)
	if idx >= len(def.GiveupCost) {
		idx = len(def.GiveupCost) - 1
	}
	return def.GiveupCost[idx]
}

// RepairTier returns the endurance repair cost and max endurance for a shop level (1-based).
func (c *ExpertJobCatalog) RepairTier(job byte, shopLevel uint32) (ExpertJobRepairTier, bool) {
	def, ok := c.Job(job)
	if !ok || len(def.EnduranceRepairCost) == 0 {
		return ExpertJobRepairTier{}, false
	}
	idx := int(shopLevel) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(def.EnduranceRepairCost) {
		idx = len(def.EnduranceRepairCost) - 1
	}
	return def.EnduranceRepairCost[idx], true
}

// CompoundRate resolves success rate (0..100) and exp range for crafting a recipe
// whose required rank is needRank at currentRank.
func (c *ExpertJobCatalog) CompoundRate(job byte, currentRank, needRank int) (rate int32, minExp, maxExp uint32) {
	def, ok := c.Job(job)
	if !ok || len(def.CompoundRates) == 0 {
		return 100, 1, 2
	}
	diff := int32(needRank - currentRank)
	// Exact match first, else clamp to nearest defined level_diff.
	best := def.CompoundRates[0]
	found := false
	for _, cr := range def.CompoundRates {
		if cr.LevelDiff == diff {
			best = cr
			found = true
			break
		}
	}
	if !found {
		for _, cr := range def.CompoundRates {
			if diff < def.CompoundRates[0].LevelDiff {
				best = def.CompoundRates[0]
				break
			}
			if cr.LevelDiff <= diff {
				best = cr
			}
		}
	}
	if best.MinExp < 0 {
		best.MinExp = 0
	}
	if best.MaxExp < best.MinExp {
		best.MaxExp = best.MinExp
	}
	return best.SuccessRate, uint32(best.MinExp), uint32(best.MaxExp)
}
