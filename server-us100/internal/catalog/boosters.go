package catalog

import (
	"compress/gzip"
	"dfolan/internal/catalog/pvf"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// BoosterAward describes one reward entry inside a PVF box ([booster],
// [booster selection], or [package data]).
type BoosterAward struct {
	Template      uint32 `json:"t"`
	Quantity      uint32 `json:"q"`
	Weight        uint32 `json:"w,omitempty"`
	Kind          string `json:"k,omitempty"`  // ""|"s"=stackable, "a"=avatar, "e"=equipment, "c"=creature
	StackableType string `json:"st,omitempty"` // PVF [stackable type] for non-loot-catalog stackables
	Durability    uint16 `json:"d,omitempty"`  // PVF [durability] for equipment rewards
}

// BoosterBox is a source-backed definition of one openable box stackable.
type BoosterBox struct {
	Mode        string                    `json:"m"`            // "sel"=booster selection, "bst"=booster groups, "pkg"=package data
	CeraWrapper bool                      `json:"cw,omitempty"` // true when PVF [stackable type] is [cera booster]
	SelectNum   int                       `json:"n,omitempty"`  // for "sel": 0=all in category, >=1=pick N
	Categories  map[uint32][]BoosterAward `json:"c,omitempty"`  // for "sel"
	Groups      [][]BoosterAward          `json:"g,omitempty"`  // for "bst"/"pkg": one weighted pick per group (len=1 => guaranteed)
}

// LegacyPot is a source-backed definition of one CMD 27 (0x1b) pot/jar stackable
// ([legacy], [upgradable legacy], [stackable legacy], [apc legacy],
// [multi upgradable legacy], [multi upgradable legacy bonus cera], [remodel lottery]).
type LegacyPot struct {
	Type       string         `json:"t,omitempty"`
	GoldCost   uint32         `json:"g,omitempty"`
	MinLevel   byte           `json:"ml,omitempty"`
	FixUpgrade byte           `json:"fu,omitempty"`
	HasFixUp   bool           `json:"hfu,omitempty"`
	Pool       []BoosterAward `json:"p"`
}

// UnwrapSingleCeraWrapper resolves a deterministic single-reward [cera booster]
// checkout wrapper chain (up to 4 hops) into its inner reward entry.
// US100 DFO.exe cannot right-click [cera booster] stackables from the bag.
func (c *BoosterCatalog) UnwrapSingleCeraWrapper(tpl uint32) (BoosterAward, bool) {
	if c == nil || tpl == 0 || len(c.Boxes) == 0 {
		return BoosterAward{}, false
	}
	cur := tpl
	mult := uint32(1)
	var last BoosterAward
	found := false
	for hop := 0; hop < 4; hop++ {
		box, ok := c.Boxes[cur]
		if !ok || !box.CeraWrapper || box.Mode == "sel" || len(box.Groups) != 1 || len(box.Groups[0]) != 1 {
			break
		}
		aw := box.Groups[0][0]
		if aw.Template == 0 || aw.Template == cur {
			break
		}
		q := aw.Quantity
		if q == 0 {
			q = 1
		}
		mult *= q
		aw.Quantity = mult
		last = aw
		found = true
		cur = aw.Template
	}
	return last, found
}

// SkinStorageItem maps a stackable item with [action type] `[add skin storage]`
// to its Skin Storage category (0=DamageFont, 1=SkillCutscene, 2=PartyFrame/PartyRequestFrame,
// 3=InstantEmoticon, 4=WeaponSkin, 6=PartyRequestFrame equip-only) and skin indices in list/skin.lst.
type SkinStorageItem struct {
	Category     byte     `json:"c"`
	Index        uint32   `json:"i"`
	Indices      []uint32 `json:"is,omitempty"`
	AccountBound bool     `json:"a,omitempty"`
}

// SkinIndices returns all skin IDs granted by this item (always at least 1 when valid).
func (s SkinStorageItem) SkinIndices() []uint32 {
	if len(s.Indices) > 0 {
		return s.Indices
	}
	if s.Index != 0 {
		return []uint32{s.Index}
	}
	return nil
}

// RuneRandomBoxSpec maps a stackable item with [action type] `[rune random box]`
// <category> <ruleIndex> to its entry in etc/runesystem.etc.
type RuneRandomBoxSpec struct {
	Category  uint8  `json:"c"`
	RuleIndex uint32 `json:"r"`
}

// RuneGradeWeight represents one grade tier weight inside a [random choose info] rule.
type RuneGradeWeight struct {
	Grade  uint8  `json:"g"`
	Weight uint32 `json:"w"`
}

// RuneChooseRule represents one [random choose info] rule in etc/runesystem.etc.
// Category 0 = Rune, Category 1 = Lv95 Talisman, Category 2 = Lv100 Capella's Stigma Talisman.
type RuneChooseRule struct {
	Category   uint8             `json:"c"`
	RuleIndex  uint32            `json:"r"`
	OwnJobRate uint32            `json:"o"` // probability out of 10000 to pick from character's own job/grow pool
	Grades     []RuneGradeWeight `json:"g"`
}

// RuneJobPool holds all rune or talisman template IDs for one (job, grow, category, grade) bucket.
type RuneJobPool struct {
	Job  string   `json:"j"`
	Grow uint8    `json:"g"`
	IDs  []uint32 `json:"i"`
}

// RuneSystemCatalog holds all PVF rune/talisman random-box rules and per-job reward pools
// parsed from etc/runesystem.etc, etc/runebook.etc, and etc/itemdictionary/(r)talismandictionary.etc.
type RuneSystemCatalog struct {
	Rules []RuneChooseRule         `json:"rules"`
	Pools map[string][]RuneJobPool `json:"pools"` // key: "<category>:<grade>"
}

// StatusIncreaseRange represents one (minLevel, maxLevel, value) triple in
// [expUpByTable] or [levelUpByTable].
type StatusIncreaseRange struct {
	MinLevel byte   `json:"a"`
	MaxLevel byte   `json:"b"`
	Value    uint64 `json:"v"`
}

// StatusIncreaseItem maps a stackable with [increase status type] to its
// EXP/level effect and optional [minimum level] / [maximum level] bounds.
type StatusIncreaseItem struct {
	Mode     string                `json:"m"` // "exp_pct", "exp_table", "lv_table", "exp_flat"
	MinLevel byte                  `json:"min,omitempty"`
	MaxLevel byte                  `json:"max,omitempty"`
	Value    uint64                `json:"v,omitempty"` // percent for exp_pct, flat EXP for exp_flat
	Ranges   []StatusIncreaseRange `json:"r,omitempty"` // for exp_table / lv_table
}

// DNLObstacleSpec describes one clearable obstacle from obstacleobject.cos.
type DNLObstacleSpec struct {
	Group       byte   `json:"g,omitempty"`
	RewardItem  uint32 `json:"r,omitempty"`
	RewardCount uint32 `json:"c,omitempty"`
	RequireSeal uint32 `json:"s,omitempty"`
}

// DNLStorageTier describes one BB storage tier from storage.cos.
type DNLStorageTier struct {
	Slots uint32 `json:"slots"`
	Cost  uint32 `json:"cost"`
}

// DNLClothesSpec maps an NPC clothes consumable to its target NPC ID and skin index.
type DNLClothesSpec struct {
	NPCID uint32 `json:"npc"`
	Index byte   `json:"idx"`
}

// DNLMaterialCost describes one item cost pair inside a DNL recipe or building upgrade.
type DNLMaterialCost struct {
	ID    uint32 `json:"id"`
	Count uint32 `json:"c"`
}

// DNLRecipeSpec describes one crafting recipe from dungeonandlifeitem.cos.
type DNLRecipeSpec struct {
	No          uint32            `json:"no"`
	PlayPoint   uint32            `json:"pp,omitempty"`
	Materials   []DNLMaterialCost `json:"mats,omitempty"`
	ResultID    uint32            `json:"out"`
	ResultCount uint32            `json:"cnt"`
}

// DNLBuildingLevelSpec describes one level entry inside building.cos.
type DNLBuildingLevelSpec struct {
	Level     uint32            `json:"lv"`
	Seal      uint32            `json:"seal,omitempty"`
	Materials []DNLMaterialCost `json:"mats,omitempty"`
}

// DNLBuildingSpec describes one buildable structure from building.cos.
type DNLBuildingSpec struct {
	TypeID          uint32                 `json:"id"`
	Kind            string                 `json:"kind"`
	RequireLandmark uint32                 `json:"req_lm,omitempty"`
	Levels          []DNLBuildingLevelSpec `json:"levels,omitempty"`
}

// DNLMissionSpec describes one daily/default mission from missions.cos.
type DNLMissionSpec struct {
	ID          uint32 `json:"id"`
	Kind        string `json:"kind"`
	TargetItem  uint32 `json:"item,omitempty"`
	TargetCount uint32 `json:"cnt,omitempty"`
	RewardItem  uint32 `json:"rew,omitempty"`
	RewardCount uint32 `json:"rcnt,omitempty"`
}

// DNLCatalog holds static Dungeon & Life metadata extracted from US100 PVF .cos files.
type DNLCatalog struct {
	Items            map[uint32]string            `json:"items,omitempty"`
	SeedCrops        map[uint32]uint32            `json:"seed_crops,omitempty"`
	SeedGrowSec      map[uint32]uint32            `json:"seed_grow_sec,omitempty"`
	SeedPlayPoints   map[uint32]uint32            `json:"seed_play_points,omitempty"`
	RodPlayPoints    map[uint32]uint32            `json:"rod_play_points,omitempty"`
	PlayPointAmounts map[uint32]uint32            `json:"play_point_amounts,omitempty"`
	Clothes          map[uint32]DNLClothesSpec    `json:"clothes,omitempty"`
	GatherRewards    map[byte]uint32              `json:"gather_rewards,omitempty"`
	Obstacles        map[byte]DNLObstacleSpec     `json:"obstacles,omitempty"`
	StorageTiers     []DNLStorageTier             `json:"storage_tiers,omitempty"`
	RecipeItemToNo   map[uint32]uint32            `json:"recipe_item_to_no,omitempty"`
	Recipes          map[uint32]DNLRecipeSpec     `json:"recipes,omitempty"`
	Buildings        map[uint32]DNLBuildingSpec   `json:"buildings,omitempty"`
	ThemeByLinked    map[string]map[uint32]uint32 `json:"theme_by_linked,omitempty"`
	NPCIDs           []uint32                     `json:"npc_ids,omitempty"`
	NPCIntimacy      map[uint32]map[uint32]uint16 `json:"npc_intimacy,omitempty"`
	Missions         map[uint32]DNLMissionSpec    `json:"missions,omitempty"`
	DefaultMissions  []uint32                     `json:"default_missions,omitempty"`
	FishPool         []uint32                     `json:"fish_pool,omitempty"`
}

// KindOf returns the DNL kind string from dungeonandlifeitem.cos (e.g. "seal", "seed", "ingredient").
func (d *DNLCatalog) KindOf(id uint32) string {
	if d == nil || id == 0 {
		return ""
	}
	return d.Items[id]
}

// IsSeal reports whether id is the Dungeon & Life seal currency (490023875).
func (d *DNLCatalog) IsSeal(id uint32) bool {
	if id == 490023875 {
		return true
	}
	return d != nil && d.Items[id] == "seal"
}

// IsDNLBagItem reports whether id belongs in DNLInventory space 0 (storable DNL
// ingredients, seeds, fishing rods/baits, and town theme ingredients) rather than
// Space 0 ordinary inventory. Boosters, recipes, play point potions, NPC clothes,
// and summon items stay in Space 0 ordinary inventory so the player can activate them.
func (d *DNLCatalog) IsDNLBagItem(id uint32) bool {
	if d == nil || id == 0 {
		return false
	}
	switch d.Items[id] {
	case "ingredient", "seed", "fishingrod", "fishingbait", "tile ingredient", "background ingredient", "weather ingredient":
		return true
	default:
		return false
	}
}

// IsDNLInventoryRouted reports whether id should be credited into DNLInventory
// (either as seals via NOTI 2086 or into space 0 via NOTI 2094/2095).
func (d *DNLCatalog) IsDNLInventoryRouted(id uint32) bool {
	return d.IsSeal(id) || d.IsDNLBagItem(id)
}

// BoosterCatalog holds all openable box definitions extracted from a US100 PVF.
type BoosterCatalog struct {
	Source          pvf.ArchiveSnapshot           `json:"source"`
	Boxes           map[uint32]BoosterBox         `json:"boxes"`
	LegacyPots      map[uint32]LegacyPot          `json:"legacy_pots,omitempty"`
	SkinItems       map[uint32]SkinStorageItem    `json:"skin_items,omitempty"`
	CreatureEggs    map[uint32]uint32             `json:"creature_eggs,omitempty"`
	RuneRandomBoxes map[uint32]RuneRandomBoxSpec  `json:"rune_random_boxes,omitempty"`
	RuneSystem      *RuneSystemCatalog            `json:"rune_system,omitempty"`
	StatusItems     map[uint32]StatusIncreaseItem `json:"status_items,omitempty"`
	FatiguePotions  map[uint32]uint16             `json:"fatigue_potions,omitempty"`
	DNL             *DNLCatalog                   `json:"dnl,omitempty"`
	TypeCounts      map[string]int                `json:"type_counts,omitempty"`
	BoxTagStats     map[string]int                `json:"box_tag_stats,omitempty"`
}

func LoadBoosters(filePath string) (*BoosterCatalog, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(strings.ToLower(filePath), ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		r = gz
	}
	var c BoosterCatalog
	if err := json.NewDecoder(r).Decode(&c); err != nil {
		return nil, err
	}
	if c.Boxes == nil {
		c.Boxes = map[uint32]BoosterBox{}
	}
	if c.LegacyPots == nil {
		c.LegacyPots = map[uint32]LegacyPot{}
	}
	if c.SkinItems == nil {
		c.SkinItems = map[uint32]SkinStorageItem{}
	}
	if c.CreatureEggs == nil {
		c.CreatureEggs = map[uint32]uint32{}
	}
	if c.RuneRandomBoxes == nil {
		c.RuneRandomBoxes = map[uint32]RuneRandomBoxSpec{}
	}
	if c.StatusItems == nil {
		c.StatusItems = map[uint32]StatusIncreaseItem{}
	}
	if c.FatiguePotions == nil {
		c.FatiguePotions = map[uint32]uint16{}
	}
	return &c, nil
}

func SaveBoosters(filePath string, c *BoosterCatalog) error {
	f, err := os.Create(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	if strings.HasSuffix(strings.ToLower(filePath), ".gz") {
		gz, err := gzip.NewWriterLevel(f, gzip.BestCompression)
		if err != nil {
			return err
		}
		if err := json.NewEncoder(gz).Encode(c); err != nil {
			gz.Close()
			return err
		}
		return gz.Close()
	}
	return json.NewEncoder(f).Encode(c)
}

// ImportBoosters scans every entry in list/stackable.lst from the US100 PVF and
// extracts all [booster selection], [booster], and [package data] box definitions,
// classifying every awarded template as avatar / equipment / stackable / creature.
func ImportBoosters(a *pvf.Archive) (*BoosterCatalog, error) {
	cat := &BoosterCatalog{
		Source:          a.Snapshot(),
		Boxes:           map[uint32]BoosterBox{},
		LegacyPots:      map[uint32]LegacyPot{},
		SkinItems:       map[uint32]SkinStorageItem{},
		CreatureEggs:    map[uint32]uint32{},
		RuneRandomBoxes: map[uint32]RuneRandomBoxSpec{},
		StatusItems:     map[uint32]StatusIncreaseItem{},
		FatiguePotions:  map[uint32]uint16{},
		TypeCounts:      map[string]int{},
		BoxTagStats:     map[string]int{},
	}
	if rs, err := importRuneSystemCatalog(a); err == nil && rs != nil {
		cat.RuneSystem = rs
	}
	if dnl := importDNLCatalog(a); dnl != nil {
		cat.DNL = dnl
	}

	skinCatByID := map[uint32]byte{}
	if skinIdx, err := ResolveScript(a, "list/skin.lst"); err == nil {
		if skinRows, err := ParseIndex(skinIdx.Cells); err == nil {
			for _, r := range skinRows {
				low := strings.ToLower(r.Path)
				switch {
				case strings.Contains(low, "damagefont"):
					skinCatByID[r.ID] = 0
				case strings.Contains(low, "skillcutscene"):
					skinCatByID[r.ID] = 1
				case strings.Contains(low, "partyrequestframe"):
					skinCatByID[r.ID] = 6
				case strings.Contains(low, "partyframe"):
					skinCatByID[r.ID] = 2
				case strings.Contains(low, "instantemoticon"):
					skinCatByID[r.ID] = 3
				case strings.Contains(low, "weaponskin"):
					skinCatByID[r.ID] = 4
				}
			}
		}
	}

	stkIdx, err := ResolveScript(a, "list/stackable.lst")
	if err != nil {
		return nil, err
	}
	stkRows, err := ParseIndex(stkIdx.Cells)
	if err != nil {
		return nil, err
	}
	eqIdx, err := ResolveScript(a, "list/equipment.lst")
	if err != nil {
		return nil, err
	}
	eqRows, err := ParseIndex(eqIdx.Cells)
	if err != nil {
		return nil, err
	}

	stkPaths := make(map[uint32]string, len(stkRows))
	for _, r := range stkRows {
		p := r.Path
		if !strings.HasPrefix(p, "stackable/") {
			p = path.Join("stackable", p)
		}
		stkPaths[r.ID] = p
	}
	eqPaths := make(map[uint32]string, len(eqRows))
	for _, r := range eqRows {
		p := r.Path
		if !strings.HasPrefix(p, "equipment/") {
			p = path.Join("equipment", p)
		}
		eqPaths[r.ID] = p
	}

	// Extract all Creature Egg -> Hatched Creature mappings ([output index]) from list/equipment.lst.
	for id, p := range eqPaths {
		low := strings.ToLower(p)
		if !strings.Contains(low, "creature/") && !strings.Contains(low, "/creature") {
			continue
		}
		if s, err := ResolveScript(a, p); err == nil {
			if outCells := sectionCells(s.Cells, "[output index]"); len(outCells) > 0 && outCells[0].Type == 0 && outCells[0].Value > 0 {
				cat.CreatureEggs[id] = uint32(outCells[0].Value)
			}
		}
	}

	// Cache equipment metadata (avatar / talisman / creature / artifact / flag / ordinary equipment + durability) on demand.
	eqCache := map[uint32]boosterEquipMeta{}
	classifyEquip := func(id uint32) boosterEquipMeta {
		if m, ok := eqCache[id]; ok {
			return m
		}
		p, ok := eqPaths[id]
		if !ok {
			m := boosterEquipMeta{isAvatar: id >= 500000000 && id < 520000000}
			eqCache[id] = m
			return m
		}
		lower := strings.ToLower(p)
		isAv := strings.Contains(lower, "/avatar/") || strings.Contains(lower, "avatar/")
		isTal := strings.Contains(lower, "/talisman/") || strings.Contains(lower, "talisman/")
		var isCreature, isArtifact, isFlag, noDurability bool
		var dur uint16 = 35
		hasDur := false
		if s, err := ResolveScript(a, p); err == nil {
			if tc := sectionCells(s.Cells, "[equipment type]"); len(tc) > 0 {
				eqType := strings.ToLower(tc[0].Text)
				switch {
				case strings.Contains(eqType, "avatar"):
					isAv = true
				case eqType == "[talisman]":
					isTal = true
				case eqType == "[creature]":
					isCreature = true
				case eqType == "[artifact red]" || eqType == "[artifact blue]" || eqType == "[artifact green]":
					isArtifact = true
				case eqType == "[flag]":
					isFlag = true
				case eqType == "[title name]" || eqType == "[amulet]" || eqType == "[wrist]" || eqType == "[ring]" || eqType == "[support]" || eqType == "[magic stone]" || eqType == "[earring]" || eqType == "[support weapon]":
					noDurability = true
				}
			}
			if dc := sectionCells(s.Cells, "[durability]"); len(dc) > 0 && dc[0].Type == 0 && dc[0].Value >= 0 && dc[0].Value <= 65535 {
				dur = uint16(dc[0].Value)
				hasDur = true
			}
		}
		if isAv || isTal || isCreature || isArtifact || isFlag || (noDurability && !hasDur) {
			dur = 0
		}
		m := boosterEquipMeta{
			isAvatar:   isAv,
			isTalisman: isTal,
			isCreature: isCreature,
			isArtifact: isArtifact,
			isFlag:     isFlag,
			durability: dur,
		}
		eqCache[id] = m
		return m
	}

	// Cache stackable tab types from pass 1 so rewarded stackables know their exact tab.
	stkTypes := make(map[uint32]string, len(stkRows))

	ids := make([]uint32, 0, len(stkPaths))
	for id := range stkPaths {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, id := range ids {
		s, err := ResolveScript(a, stkPaths[id])
		if err != nil {
			continue
		}
		stType := ""
		if tc := sectionCells(s.Cells, "[stackable type]"); len(tc) > 0 && tc[0].Type == 6 {
			stType = tc[0].Text
		}
		if stType != "" {
			stkTypes[id] = stType
		}

		// Record [action type] `[add skin storage]` <skinID>... items (Damage Fonts, Cut-Scenes, Party Frames, Emoticons, Weapon Skins).
		if actCells := sectionCells(s.Cells, "[action type]"); len(actCells) >= 2 {
			for i := 0; i+1 < len(actCells); i++ {
				if actCells[i].Type == 6 && strings.EqualFold(actCells[i].Text, "[add skin storage]") {
					var skinIDs []uint32
					for j := i + 1; j < len(actCells); j++ {
						if actCells[j].Type != 0 {
							break
						}
						if actCells[j].Value > 0 {
							skinIDs = append(skinIDs, uint32(actCells[j].Value))
						}
					}
					if len(skinIDs) > 0 {
						firstID := skinIDs[0]
						skinCat, ok := skinCatByID[firstID]
						if !ok && hasSection(s.Cells, "[damage font info]") {
							skinCat = 0
							ok = true
						}
						if ok {
							acctBound := false
							if tgtCells := sectionCells(s.Cells, "[action target]"); len(tgtCells) > 0 && tgtCells[0].Type == 6 && strings.EqualFold(tgtCells[0].Text, "[account]") {
								acctBound = true
							}
							item := SkinStorageItem{
								Category:     skinCat,
								Index:        firstID,
								AccountBound: acctBound,
							}
							if len(skinIDs) > 1 {
								item.Indices = skinIDs
							}
							cat.SkinItems[id] = item
						}
					}
					break
				}
				if actCells[i].Type == 6 && strings.EqualFold(actCells[i].Text, "[rune random box]") &&
					i+2 < len(actCells) && actCells[i+1].Type == 0 && actCells[i+2].Type == 0 &&
					actCells[i+1].Value >= 0 && actCells[i+1].Value <= 255 && actCells[i+2].Value >= 0 {
					cat.RuneRandomBoxes[id] = RuneRandomBoxSpec{
						Category:  uint8(actCells[i+1].Value),
						RuleIndex: uint32(actCells[i+2].Value),
					}
					break
				}
				if actCells[i].Type == 6 && strings.EqualFold(actCells[i].Text, "[add fatigue]") &&
					i+1 < len(actCells) && actCells[i+1].Type == 0 && actCells[i+1].Value > 0 {
					v := actCells[i+1].Value
					if v > 65535 {
						v = 65535
					}
					cat.FatiguePotions[id] = uint16(v)
					break
				}
			}
		}

		if stItem, ok := parseStatusIncreaseItem(s.Cells, cat.BoxTagStats); ok {
			cat.StatusItems[id] = stItem
		}

		// Detect box sections regardless of [stackable type] spelling.
		hasSel := hasSection(s.Cells, "[booster select category]")
		hasBst := hasSection(s.Cells, "[booster info]")
		hasPkg := hasSection(s.Cells, "[package data]")
		hasRand := hasSection(s.Cells, "[random item]") || hasSection(s.Cells, "[random]")

		if _, isRune := cat.RuneRandomBoxes[id]; !isRune && !hasSel && !hasBst && !hasPkg && isLegacyPotType(stType) {
			if pot, ok := parseLegacyPot(stType, s.Cells, eqPaths, stkPaths, classifyEquip); ok {
				cat.LegacyPots[id] = pot
				cat.TypeCounts[stType]++
				cat.BoxTagStats["legacy_pot"]++
				continue
			}
		}

		if !hasSel && !hasBst && !hasPkg {
			if hasRand && (stType == "[booster]" || stType == "[random]" || stType == "[multi booster]") {
				cat.BoxTagStats["other:"+stType]++
			}
			continue
		}
		cat.TypeCounts[stType]++

		isCeraWrapper := strings.EqualFold(stType, "[cera booster]")
		if hasSel {
			box := parseBoosterSelection(s.Cells, eqPaths, stkPaths, classifyEquip)
			if len(box.Categories) > 0 {
				box.CeraWrapper = isCeraWrapper
				cat.Boxes[id] = box
				cat.BoxTagStats["sel"]++
			}
			continue
		}
		if hasBst {
			box := parseBoosterInfo(s.Cells, eqPaths, stkPaths, classifyEquip)
			if len(box.Groups) > 0 {
				box.CeraWrapper = isCeraWrapper
				cat.Boxes[id] = box
				cat.BoxTagStats["bst"]++
			}
			continue
		}
		if hasPkg {
			box := parsePackageData(s.Cells, eqPaths, stkPaths, classifyEquip)
			if len(box.Groups) > 0 {
				box.CeraWrapper = isCeraWrapper
				cat.Boxes[id] = box
				cat.BoxTagStats["pkg"]++
			}
		}
	}

	// Backfill exact PVF [stackable type] onto every stackable reward entry.
	for id, box := range cat.Boxes {
		for cid, list := range box.Categories {
			for i := range list {
				if list[i].Kind == "" {
					if st := stkTypes[list[i].Template]; st != "" && st != "[throw]" && st != "[waste]" {
						list[i].StackableType = st
					}
				}
			}
			box.Categories[cid] = list
		}
		for gi, grp := range box.Groups {
			for i := range grp {
				if grp[i].Kind == "" {
					if st := stkTypes[grp[i].Template]; st != "" && st != "[throw]" && st != "[waste]" {
						grp[i].StackableType = st
					}
				}
			}
			box.Groups[gi] = grp
		}
		cat.Boxes[id] = box
	}
	for id, pot := range cat.LegacyPots {
		for i := range pot.Pool {
			if pot.Pool[i].Template != 0 && pot.Pool[i].Kind == "" {
				if st := stkTypes[pot.Pool[i].Template]; st != "" && st != "[throw]" && st != "[waste]" {
					pot.Pool[i].StackableType = st
				}
			}
		}
		cat.LegacyPots[id] = pot
	}

	return cat, nil
}

func isLegacyPotType(stType string) bool {
	switch strings.ToLower(stType) {
	case "[legacy]",
		"[upgradable legacy]",
		"[stackable legacy]",
		"[apc legacy]",
		"[multi upgradable legacy]",
		"[multi upgradable legacy bonus cera]",
		"[remodel lottery]":
		return true
	default:
		return false
	}
}

func parseLegacyPot(stType string, cells []pvf.Token, eqPaths, stkPaths map[uint32]string, classifyEquip func(uint32) boosterEquipMeta) (LegacyPot, bool) {
	var rawToks []pvf.Token
	if blks := extractSubBlocks(cells, "[int data]"); len(blks) > 0 {
		for _, b := range blks {
			rawToks = append(rawToks, b...)
		}
	} else {
		rawToks = sectionCells(cells, "[int data]")
	}
	nums := intValues(rawToks)
	if len(nums) < 2 {
		return LegacyPot{}, false
	}

	lowType := strings.ToLower(stType)
	stride := 3
	if lowType == "[legacy]" || lowType == "[apc legacy]" {
		stride = 2
		if len(nums)%2 != 0 && len(nums)%3 == 0 {
			stride = 3
		}
	} else {
		if len(nums)%3 != 0 && len(nums)%2 == 0 {
			stride = 2
		}
	}

	var weighted []BoosterAward
	var zeroWeight []BoosterAward
	for i := 0; i+stride-1 < len(nums); i += stride {
		tplRaw := nums[i]
		wRaw := nums[i+1]
		if tplRaw < 0 || wRaw < 0 {
			continue
		}
		tpl := uint32(tplRaw)
		if tpl != 0 {
			_, isEq := eqPaths[tpl]
			_, isStk := stkPaths[tpl]
			if !isEq && !isStk {
				continue
			}
		}
		qty := uint32(1)
		if stride == 3 && nums[i+2] > 0 {
			qty = uint32(nums[i+2])
		}
		aw := BoosterAward{
			Template: tpl,
			Quantity: qty,
			Weight:   uint32(wRaw),
		}
		if tpl != 0 {
			classifyAward(&aw, "", eqPaths, stkPaths, classifyEquip)
		}
		if wRaw > 0 {
			weighted = append(weighted, aw)
		} else {
			zeroWeight = append(zeroWeight, aw)
		}
	}

	pool := weighted
	if len(pool) == 0 {
		for i := range zeroWeight {
			zeroWeight[i].Weight = 1
		}
		pool = zeroWeight
	}
	if len(pool) == 0 {
		return LegacyPot{}, false
	}

	pot := LegacyPot{
		Type: stType,
		Pool: pool,
	}
	if gc := sectionCells(cells, "[lottery use cost]"); len(gc) > 0 && gc[0].Type == 0 && gc[0].Value > 0 {
		pot.GoldCost = uint32(gc[0].Value)
	}
	if mc := sectionCells(cells, "[minimum level]"); len(mc) > 0 && mc[0].Type == 0 && mc[0].Value > 0 {
		pot.MinLevel = clampByteLevel(mc[0].Value)
	}
	if fc := sectionCells(cells, "[fix upgrade]"); len(fc) > 0 && fc[0].Type == 0 && fc[0].Value >= 0 {
		pot.HasFixUp = true
		pot.FixUpgrade = clampByteLevel(fc[0].Value)
	}
	return pot, true
}

func hasSection(cells []pvf.Token, tag string) bool {
	for _, c := range cells {
		if c.Type == 3 && c.Text == tag {
			return true
		}
	}
	return false
}

func clampByteLevel(v int32) byte {
	if v <= 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return byte(v)
}

func parseStatusIncreaseItem(cells []pvf.Token, tagStats map[string]int) (StatusIncreaseItem, bool) {
	var body []pvf.Token
	if blks := extractSubBlocks(cells, "[increase status type]"); len(blks) > 0 {
		body = blks[0]
	} else {
		body = sectionCells(cells, "[increase status type]")
	}
	if len(body) == 0 {
		return StatusIncreaseItem{}, false
	}

	tagIdx := -1
	var tag string
	for i, c := range body {
		if c.Type == 6 && c.Text != "" {
			tagIdx = i
			tag = c.Text
			break
		}
	}
	if tagIdx < 0 {
		return StatusIncreaseItem{}, false
	}
	if tagStats != nil {
		tagStats["inc:"+strings.ToLower(tag)]++
	}

	var nums []int64
	for _, c := range body[tagIdx+1:] {
		if c.Type == 0 {
			nums = append(nums, int64(c.Value))
		}
	}

	var minLv, maxLv byte
	if mc := sectionCells(cells, "[minimum level]"); len(mc) > 0 && mc[0].Type == 0 && mc[0].Value > 0 {
		minLv = clampByteLevel(mc[0].Value)
	}
	if mc := sectionCells(cells, "[maximum level]"); len(mc) > 0 && mc[0].Type == 0 && mc[0].Value > 0 {
		maxLv = clampByteLevel(mc[0].Value)
	}

	item := StatusIncreaseItem{MinLevel: minLv, MaxLevel: maxLv}
	switch {
	case strings.EqualFold(tag, "[expUpByPercent]"):
		if len(nums) >= 1 && nums[0] > 0 {
			item.Mode = "exp_pct"
			item.Value = uint64(nums[0])
			return item, true
		}
	case strings.EqualFold(tag, "[expUpByTable]"):
		for i := 0; i+2 < len(nums); i += 3 {
			if nums[i] > 0 && nums[i+1] >= nums[i] && nums[i+2] > 0 {
				item.Ranges = append(item.Ranges, StatusIncreaseRange{
					MinLevel: clampByteLevel(int32(nums[i])),
					MaxLevel: clampByteLevel(int32(nums[i+1])),
					Value:    uint64(nums[i+2]),
				})
			}
		}
		if len(item.Ranges) > 0 {
			item.Mode = "exp_table"
			return item, true
		}
	case strings.EqualFold(tag, "[levelUpByTable]"):
		for i := 0; i+2 < len(nums); i += 3 {
			if nums[i] > 0 && nums[i+1] >= nums[i] && nums[i+2] > 0 {
				item.Ranges = append(item.Ranges, StatusIncreaseRange{
					MinLevel: clampByteLevel(int32(nums[i])),
					MaxLevel: clampByteLevel(int32(nums[i+1])),
					Value:    uint64(nums[i+2]),
				})
			}
		}
		if len(item.Ranges) > 0 {
			item.Mode = "lv_table"
			return item, true
		}
	case strings.EqualFold(tag, "[exp]") || strings.EqualFold(tag, "[expUp]") || strings.EqualFold(tag, "[expUpByValue]") || strings.EqualFold(tag, "[expUpByAmount]"):
		if len(nums) >= 1 && nums[0] > 0 {
			item.Mode = "exp_flat"
			item.Value = uint64(nums[0])
			return item, true
		}
	}
	return StatusIncreaseItem{}, false
}

// extractSubBlocks returns the token slice inside each <openTag>...</closeTag> pair.
func extractSubBlocks(cells []pvf.Token, openTag string) [][]pvf.Token {
	closeTag := "[/" + strings.TrimPrefix(openTag, "[")
	var out [][]pvf.Token
	for i := 0; i < len(cells); i++ {
		if cells[i].Type == 3 && cells[i].Text == openTag {
			j := i + 1
			for j < len(cells) && !(cells[j].Type == 3 && cells[j].Text == closeTag) {
				j++
			}
			out = append(out, cells[i+1:j])
			i = j
		}
	}
	return out
}

func intValues(cells []pvf.Token) []int32 {
	out := make([]int32, 0, len(cells))
	for _, c := range cells {
		if c.Type == 0 {
			out = append(out, c.Value)
		}
	}
	return out
}

type boosterEquipMeta struct {
	isAvatar   bool
	isTalisman bool
	isCreature bool
	isArtifact bool
	isFlag     bool
	durability uint16
}

func (m boosterEquipMeta) applyToAward(aw *BoosterAward) {
	switch {
	case m.isAvatar:
		aw.Kind = "a"
	case m.isTalisman:
		aw.Kind = "t"
	case m.isCreature:
		aw.Kind = "c"
	case m.isArtifact:
		aw.Kind = "ca"
	case m.isFlag:
		aw.Kind = "f"
	default:
		aw.Kind = "e"
		aw.Durability = m.durability
	}
}

// classifyAward resolves the authoritative PVF kind of a reward template.
// US100 list/equipment.lst and list/stackable.lst have zero ID overlap, whereas
// box tags ([avatar], [equipment], [creature], [etc], [cera], [stackable]) often
// mix categories (e.g., dyes/sub-boxes under [equipment]/[avatar], or auras/titles
// under [etc]). Always trust the PVF index over the box sub-tag when present.
func classifyAward(aw *BoosterAward, fallbackKind string, eqPaths, stkPaths map[uint32]string, classifyEquip func(uint32) boosterEquipMeta) {
	if _, isEq := eqPaths[aw.Template]; isEq {
		classifyEquip(aw.Template).applyToAward(aw)
		return
	}
	if _, isStk := stkPaths[aw.Template]; isStk {
		aw.Kind = ""
		aw.Durability = 0
		return
	}
	switch fallbackKind {
	case "a", "c":
		aw.Kind = fallbackKind
	case "e":
		classifyEquip(aw.Template).applyToAward(aw)
	}
}

func parseBoosterSelection(cells []pvf.Token, eqPaths, stkPaths map[uint32]string, classifyEquip func(uint32) boosterEquipMeta) BoosterBox {
	selNum := 1
	if sn := sectionCells(cells, "[booster selection num]"); len(sn) > 0 && sn[0].Type == 0 {
		selNum = int(sn[0].Value)
	}
	cats := map[uint32][]BoosterAward{}
	for _, blk := range extractSubBlocks(cells, "[booster select category]") {
		if len(blk) < 2 || blk[0].Type != 0 {
			continue
		}
		// Collect all leading category coordinate ints before the first section tag.
		// 1D boxes: [dim0] -> cid = dim0
		// 2D boxes (e.g. [booster category num] 2 16 5): [dim0, dim1] -> cid = dim0 | (dim1<<8)
		// Directly matches US100 CMD 160 wire bytes [6]=dim0, [7]=dim1 (LittleEndian uint16).
		var dims []uint32
		for _, tok := range blk {
			if tok.Type != 0 {
				break
			}
			dims = append(dims, uint32(tok.Value))
		}
		if len(dims) == 0 {
			continue
		}
		cid := dims[0]
		if len(dims) >= 2 {
			cid = (dims[0] & 0xff) | ((dims[1] & 0xff) << 8)
		}
		if len(dims) >= 3 {
			cid |= (dims[2] & 0xff) << 16
		}
		var items []BoosterAward
		// [avatar]: 4-tuples (template, qty, flag, param)
		for _, sub := range extractSubBlocks(blk, "[avatar]") {
			nums := intValues(sub)
			for i := 0; i+3 < len(nums); i += 4 {
				if nums[i] > 0 {
					q := uint32(1)
					if nums[i+1] > 0 {
						q = uint32(nums[i+1])
					}
					aw := BoosterAward{Template: uint32(nums[i]), Quantity: q}
					classifyAward(&aw, "a", eqPaths, stkPaths, classifyEquip)
					items = append(items, aw)
				}
			}
		}
		// [equipment]: 4-tuples (template, qty, upgrade/flag, param) or 2-tuples (template, qty).
		// Note: even-item 2-tuple lists have len(nums)%4 == 0, so also inspect nums[2]:
		// a template ID (>= 1000) at index 2 proves 2-tuple layout.
		for _, sub := range extractSubBlocks(blk, "[equipment]") {
			nums := intValues(sub)
			stride := 4
			if len(nums)%2 == 0 && (len(nums)%4 != 0 || (len(nums) >= 4 && nums[2] >= 1000)) {
				stride = 2
			}
			for i := 0; i+stride-1 < len(nums); i += stride {
				if nums[i] > 0 {
					tpl := uint32(nums[i])
					q := uint32(1)
					if nums[i+1] > 0 {
						q = uint32(nums[i+1])
					}
					aw := BoosterAward{Template: tpl, Quantity: q}
					classifyAward(&aw, "e", eqPaths, stkPaths, classifyEquip)
					items = append(items, aw)
				}
			}
		}
		// [etc], [stackable], [emblem], [cera], [dungeon and life items]: 2-tuples (template, qty)
		// Many US100 boxes list titles, weapons, armors, avatars, creatures, talismans,
		// or insignias inside [etc]/[cera]; check eqPaths so they are never misrouted as stackables.
		for _, tag := range []string{"[etc]", "[stackable]", "[emblem]", "[cera]", "[dungeon and life items]"} {
			for _, sub := range extractSubBlocks(blk, tag) {
				nums := intValues(sub)
				for i := 0; i+1 < len(nums); i += 2 {
					if nums[i] > 0 {
						tpl := uint32(nums[i])
						q := uint32(1)
						if nums[i+1] > 0 {
							q = uint32(nums[i+1])
						}
						aw := BoosterAward{Template: tpl, Quantity: q}
						classifyAward(&aw, "", eqPaths, stkPaths, classifyEquip)
						items = append(items, aw)
					}
				}
			}
		}
		// [creature]: 4-tuples (template, qty, ...) or 2-tuples
		for _, sub := range extractSubBlocks(blk, "[creature]") {
			nums := intValues(sub)
			stride := 4
			if len(nums)%2 == 0 && (len(nums)%4 != 0 || (len(nums) >= 4 && nums[2] >= 1000)) {
				stride = 2
			}
			for i := 0; i+stride-1 < len(nums); i += stride {
				if nums[i] > 0 {
					q := uint32(1)
					if nums[i+1] > 0 {
						q = uint32(nums[i+1])
					}
					aw := BoosterAward{Template: uint32(nums[i]), Quantity: q}
					classifyAward(&aw, "c", eqPaths, stkPaths, classifyEquip)
					items = append(items, aw)
				}
			}
		}
		if len(items) > 0 {
			cats[cid] = append(cats[cid], items...)
		}
	}
	return BoosterBox{Mode: "sel", SelectNum: selNum, Categories: cats}
}

func parseBoosterInfo(cells []pvf.Token, eqPaths, stkPaths map[uint32]string, classifyEquip func(uint32) boosterEquipMeta) BoosterBox {
	blocks := extractSubBlocks(cells, "[booster info]")
	if len(blocks) == 0 {
		return BoosterBox{}
	}
	var groups [][]BoosterAward
	for _, blk := range blocks {
		for _, tag := range []string{"[avatar]", "[equipment]", "[etc]", "[stackable]", "[emblem]", "[cera]", "[creature]", "[dungeon and life items]"} {
			for _, sub := range extractSubBlocks(blk, tag) {
				nums := intValues(sub)
				if len(nums) < 4 {
					continue
				}
				// PVF [booster info] sub-block format:
				//   pickCount, then N tuples of (template, weight, quantity)
				//   ([avatar] may occasionally carry 5-tuples: template, weight, qty, period, flag)
				pickCount := int(nums[0])
				if pickCount <= 0 {
					pickCount = 1
				}
				if pickCount > 20 {
					pickCount = 20
				}
				rem := nums[1:]
				stride := 3
				if tag == "[avatar]" && len(rem) >= 5 && len(rem)%5 == 0 && len(rem)%3 != 0 {
					stride = 5
				}
				var entries []BoosterAward
				for i := 0; i+2 < len(rem); i += stride {
					tpl := rem[i]
					weight := rem[i+1]
					qty := rem[i+2]
					if tpl <= 0 || weight <= 0 {
						continue
					}
					if qty <= 0 {
						qty = 1
					}
					aw := BoosterAward{
						Template: uint32(tpl),
						Quantity: uint32(qty),
						Weight:   uint32(weight),
					}
					fallback := ""
					switch tag {
					case "[avatar]":
						fallback = "a"
					case "[equipment]":
						fallback = "e"
					case "[creature]":
						fallback = "c"
					}
					classifyAward(&aw, fallback, eqPaths, stkPaths, classifyEquip)
					entries = append(entries, aw)
				}
				if len(entries) > 0 {
					for p := 0; p < pickCount; p++ {
						groups = append(groups, entries)
					}
				}
			}
		}
	}
	return BoosterBox{Mode: "bst", Groups: groups}
}

func parsePackageData(cells []pvf.Token, eqPaths, stkPaths map[uint32]string, classifyEquip func(uint32) boosterEquipMeta) BoosterBox {
	blocks := extractSubBlocks(cells, "[package data]")
	if len(blocks) == 0 {
		return BoosterBox{}
	}
	var groups [][]BoosterAward
	for _, blk := range blocks {
		nums := intValues(blk)
		for i := 0; i+1 < len(nums); i += 2 {
			tpl := nums[i]
			qty := nums[i+1]
			if tpl <= 0 {
				continue
			}
			if qty <= 0 {
				qty = 1
			}
			id := uint32(tpl)
			aw := BoosterAward{Template: id, Quantity: uint32(qty), Weight: 1000}
			classifyAward(&aw, "", eqPaths, stkPaths, classifyEquip)
			groups = append(groups, []BoosterAward{aw})
		}
	}
	return BoosterBox{Mode: "pkg", Groups: groups}
}

type talismanDictMeta struct {
	rarity int32
	level  int32
}

func importRuneSystemCatalog(a *pvf.Archive) (*RuneSystemCatalog, error) {
	rsScript, err := ResolveScript(a, "etc/runesystem.etc")
	if err != nil {
		return nil, err
	}
	rbScript, err := ResolveScript(a, "etc/runebook.etc")
	if err != nil {
		return nil, err
	}

	// 1. Parse [random choose info] from etc/runesystem.etc.
	type ruleKey struct {
		cat uint8
		idx uint32
	}
	ruleMap := map[ruleKey]RuneChooseRule{}
	var ruleOrder []ruleKey
	for _, blk := range extractSubBlocks(rsScript.Cells, "[random choose info]") {
		nums := intValues(blk)
		if len(nums) < 5 || nums[0] < 0 || nums[1] < 0 || nums[2] < 0 {
			continue
		}
		var grades []RuneGradeWeight
		for i := 3; i+1 < len(nums); i += 2 {
			if nums[i] < 0 || nums[i+1] <= 0 {
				continue
			}
			grades = append(grades, RuneGradeWeight{
				Grade:  uint8(nums[i]),
				Weight: uint32(nums[i+1]),
			})
		}
		if len(grades) == 0 {
			continue
		}
		k := ruleKey{cat: uint8(nums[0]), idx: uint32(nums[1])}
		if _, seen := ruleMap[k]; !seen {
			ruleOrder = append(ruleOrder, k)
		}
		ruleMap[k] = RuneChooseRule{
			Category:   k.cat,
			RuleIndex:  k.idx,
			OwnJobRate: uint32(nums[2]),
			Grades:     grades,
		}
	}
	rules := make([]RuneChooseRule, 0, len(ruleOrder))
	for _, k := range ruleOrder {
		rules = append(rules, ruleMap[k])
	}

	// 2. Parse talisman level/rarity metadata from etc/itemdictionary/(r)talismandictionary.etc.
	talMeta := map[uint32]talismanDictMeta{}
	if dictScript, derr := ResolveScript(a, "etc/itemdictionary/(r)talismandictionary.etc"); derr == nil {
		var nums []int32
		for _, cell := range dictScript.Cells {
			if cell.Type == 0 {
				nums = append(nums, cell.Value)
				continue
			}
			if len(nums) >= 3 && nums[0] > 0 {
				talMeta[uint32(nums[0])] = talismanDictMeta{
					rarity: nums[1],
					level:  nums[2],
				}
			}
			nums = nums[:0]
		}
	}

	// 3. Parse [rune skill info] and [talisman skill info] from etc/runebook.etc into "<cat>:<grade>" pools.
	type poolKey struct {
		bucket string
		job    string
		grow   uint8
	}
	grouped := map[poolKey][]uint32{}
	addPoolID := func(bucket, job string, grow uint8, id uint32) {
		if id == 0 || job == "" {
			return
		}
		k := poolKey{bucket: bucket, job: job, grow: grow}
		grouped[k] = append(grouped[k], id)
	}

	for _, blk := range extractSubBlocks(rbScript.Cells, "[rune skill info]") {
		if len(blk) < 23 || blk[0].Text == "" {
			continue
		}
		job := blk[0].Text
		nums := intValues(blk[1:])
		if len(nums) < 22 || nums[0] < 0 {
			continue
		}
		grow := uint8(nums[0])
		ids := nums[2:]
		if len(ids) != 20 {
			continue
		}
		for grade := 0; grade < 4; grade++ {
			bucket := fmt.Sprintf("0:%d", grade)
			for _, id := range ids[grade*5 : (grade+1)*5] {
				if id > 0 {
					addPoolID(bucket, job, grow, uint32(id))
				}
			}
		}
	}

	for _, blk := range extractSubBlocks(rbScript.Cells, "[talisman skill info]") {
		if len(blk) < 5 || blk[0].Text == "" {
			continue
		}
		job := blk[0].Text
		nums := intValues(blk[1:])
		if len(nums) < 4 || nums[0] < 0 {
			continue
		}
		grow := uint8(nums[0])
		ids := nums[2:]
		for idx, rawID := range ids {
			if rawID <= 0 {
				continue
			}
			tid := uint32(rawID)
			var cat, grade uint8
			if meta, ok := talMeta[tid]; ok {
				if meta.level <= 95 {
					cat = 1
				} else {
					cat = 2
				}
				if meta.rarity <= 2 {
					grade = 2
				} else {
					grade = 3
				}
			} else if len(ids) == 4 {
				switch idx {
				case 0:
					cat, grade = 1, 3
				case 1:
					cat, grade = 1, 2
				case 2:
					cat, grade = 2, 2
				default:
					cat, grade = 2, 3
				}
			} else if len(ids) == 2 {
				if idx == 0 {
					cat, grade = 2, 2
				} else {
					cat, grade = 2, 3
				}
			} else {
				continue
			}
			addPoolID(fmt.Sprintf("%d:%d", cat, grade), job, grow, tid)
		}
	}

	pools := map[string][]RuneJobPool{}
	for k, ids := range grouped {
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		dedup := ids[:0]
		for _, id := range ids {
			if len(dedup) == 0 || dedup[len(dedup)-1] != id {
				dedup = append(dedup, id)
			}
		}
		pools[k.bucket] = append(pools[k.bucket], RuneJobPool{
			Job:  k.job,
			Grow: k.grow,
			IDs:  dedup,
		})
	}
	for b := range pools {
		sort.Slice(pools[b], func(i, j int) bool {
			if pools[b][i].Job != pools[b][j].Job {
				return pools[b][i].Job < pools[b][j].Job
			}
			return pools[b][i].Grow < pools[b][j].Grow
		})
	}

	return &RuneSystemCatalog{Rules: rules, Pools: pools}, nil
}

func decodeCOSText(raw []byte) string {
	if len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xfe {
		raw = raw[2:]
	}
	if len(raw) >= 2 && (len(raw)%2 == 0) {
		zeros := 0
		for i := 1; i < len(raw) && i < 64; i += 2 {
			if raw[i] == 0 {
				zeros++
			}
		}
		if zeros >= 4 {
			u := make([]uint16, len(raw)/2)
			for i := 0; i < len(u); i++ {
				u[i] = uint16(raw[i*2]) | (uint16(raw[i*2+1]) << 8)
			}
			return string(utf16.Decode(u))
		}
	}
	return string(raw)
}

func extractCOSBlocks(txt, openTag, closeTag string) []string {
	var out []string
	pos := 0
	for {
		s := strings.Index(txt[pos:], openTag)
		if s < 0 {
			break
		}
		start := pos + s + len(openTag)
		e := strings.Index(txt[start:], closeTag)
		if e < 0 {
			out = append(out, txt[start:])
			break
		}
		out = append(out, txt[start:start+e])
		pos = start + e + len(closeTag)
	}
	return out
}

func cosSectionBody(blk, tag string) string {
	idx := strings.Index(blk, tag)
	if idx < 0 {
		return ""
	}
	rest := blk[idx+len(tag):]
	for i := 0; i < len(rest); i++ {
		if rest[i] == '[' && i > 0 {
			return rest[:i]
		}
	}
	return rest
}

func cosInts(s string) []int64 {
	var out []int64
	for _, f := range strings.Fields(s) {
		if v, err := strconv.ParseInt(f, 10, 64); err == nil {
			out = append(out, v)
		}
	}
	return out
}

func cosBacktick(s string) string {
	a := strings.IndexByte(s, '`')
	if a < 0 {
		return ""
	}
	b := strings.IndexByte(s[a+1:], '`')
	if b < 0 {
		return ""
	}
	return s[a+1 : a+1+b]
}

func dnlBuildingTypeID(kind string) uint32 {
	switch kind {
	case "a house":
		return 1
	case "bb house":
		return 2
	case "celyn house":
		return 3
	case "item manufacturer":
		return 4
	case "landmark":
		return 5
	case "farm":
		return 6
	case "fishing":
		return 7
	case "archive":
		return 8
	case "farm field 1":
		return 9
	default:
		return 0
	}
}

func parseDNLMaterialPairs(body string) []DNLMaterialCost {
	nums := cosInts(body)
	var out []DNLMaterialCost
	for i := 0; i+1 < len(nums); i += 2 {
		if nums[i] > 0 && nums[i+1] > 0 {
			out = append(out, DNLMaterialCost{ID: uint32(nums[i]), Count: uint32(nums[i+1])})
		}
	}
	return out
}

func importDNLCatalog(a *pvf.Archive) *DNLCatalog {
	dnl := &DNLCatalog{
		Items:            map[uint32]string{},
		SeedCrops:        map[uint32]uint32{},
		SeedGrowSec:      map[uint32]uint32{},
		SeedPlayPoints:   map[uint32]uint32{},
		RodPlayPoints:    map[uint32]uint32{},
		PlayPointAmounts: map[uint32]uint32{},
		Clothes:          map[uint32]DNLClothesSpec{},
		GatherRewards:    map[byte]uint32{},
		Obstacles:        map[byte]DNLObstacleSpec{},
		RecipeItemToNo:   map[uint32]uint32{},
		Recipes:          map[uint32]DNLRecipeSpec{},
		Buildings:        map[uint32]DNLBuildingSpec{},
		ThemeByLinked:    map[string]map[uint32]uint32{},
		NPCIntimacy:      map[uint32]map[uint32]uint16{},
		Missions:         map[uint32]DNLMissionSpec{},
	}

	if raw, err := a.ReadRaw("contents/2022/dungeonandlife/item/dungeonandlifeitem.cos"); err == nil {
		txt := decodeCOSText(raw)
		for _, blk := range extractCOSBlocks(txt, "[item]", "[/item]") {
			idxNums := cosInts(cosSectionBody(blk, "[index]"))
			if len(idxNums) == 0 || idxNums[0] <= 0 {
				continue
			}
			id := uint32(idxNums[0])
			kind := cosBacktick(cosSectionBody(blk, "[kinds]"))
			if kind != "" {
				dnl.Items[id] = kind
			}
			vars := cosInts(cosSectionBody(blk, "[variables]"))
			ppNums := cosInts(cosSectionBody(blk, "[play point]"))
			switch kind {
			case "seed":
				if len(vars) >= 1 && vars[0] > 0 {
					dnl.SeedGrowSec[id] = uint32(vars[0])
				}
				if len(vars) >= 3 && vars[2] > 0 {
					dnl.SeedCrops[id] = uint32(vars[2])
				}
				if len(ppNums) >= 1 && ppNums[0] > 0 {
					dnl.SeedPlayPoints[id] = uint32(ppNums[0])
				}
			case "fishingrod":
				if len(ppNums) >= 1 && ppNums[0] > 0 {
					dnl.RodPlayPoints[id] = uint32(ppNums[0])
				}
			case "play point":
				if len(vars) >= 1 && vars[0] > 0 {
					dnl.PlayPointAmounts[id] = uint32(vars[0])
				}
			case "npc clothes":
				if len(vars) >= 2 && vars[0] > 0 && vars[1] > 0 {
					dnl.Clothes[id] = DNLClothesSpec{NPCID: uint32(vars[0]), Index: byte(vars[1])}
				}
			case "recipe":
				if len(vars) >= 1 && vars[0] > 0 {
					dnl.RecipeItemToNo[id] = uint32(vars[0])
				}
			case "background ingredient", "tile ingredient", "weather ingredient":
				if li := cosInts(cosSectionBody(blk, "[linked index]")); len(li) >= 1 && li[0] > 0 {
					tkey := "weather"
					if kind == "background ingredient" {
						tkey = "bg"
					} else if kind == "tile ingredient" {
						tkey = "tile"
					}
					if dnl.ThemeByLinked[tkey] == nil {
						dnl.ThemeByLinked[tkey] = map[uint32]uint32{}
					}
					dnl.ThemeByLinked[tkey][uint32(li[0])] = id
				}
			}
		}
		for _, blk := range extractCOSBlocks(txt, "[recipe]", "[/recipe]") {
			noNums := cosInts(cosSectionBody(blk, "[no]"))
			if len(noNums) == 0 || noNums[0] <= 0 {
				continue
			}
			rec := DNLRecipeSpec{No: uint32(noNums[0])}
			if pp := cosInts(cosSectionBody(blk, "[play point]")); len(pp) >= 1 && pp[0] > 0 {
				rec.PlayPoint = uint32(pp[0])
			}
			if matBlks := extractCOSBlocks(blk, "[material]", "[/material]"); len(matBlks) > 0 {
				rec.Materials = parseDNLMaterialPairs(matBlks[0])
			}
			if resBlks := extractCOSBlocks(blk, "[result item]", "[/result item]"); len(resBlks) > 0 {
				resNums := cosInts(resBlks[0])
				if len(resNums) >= 1 && resNums[0] > 0 {
					rec.ResultID = uint32(resNums[0])
					if len(resNums) >= 2 && resNums[1] > 0 {
						rec.ResultCount = uint32(resNums[1])
					} else {
						rec.ResultCount = 1
					}
				}
			}
			if rec.ResultID > 0 {
				dnl.Recipes[rec.No] = rec
			}
		}
	}

	if raw, err := a.ReadRaw("contents/2022/dungeonandlife/town/building.cos"); err == nil {
		txt := decodeCOSText(raw)
		for _, blk := range extractCOSBlocks(txt, "[building info]", "[/building info]") {
			kind := cosBacktick(cosSectionBody(blk, "[type]"))
			typeID := dnlBuildingTypeID(kind)
			if typeID == 0 {
				continue
			}
			spec := DNLBuildingSpec{TypeID: typeID, Kind: kind}
			condBody := cosSectionBody(blk, "[build condition]")
			if cosBacktick(condBody) == "landmark" {
				if cn := cosInts(condBody); len(cn) >= 1 && cn[0] > 0 {
					spec.RequireLandmark = uint32(cn[0])
				}
			}
			for _, bu := range extractCOSBlocks(blk, "[build up]", "[/build up]") {
				lvNums := cosInts(cosSectionBody(bu, "[level]"))
				if len(lvNums) == 0 || lvNums[0] <= 0 {
					continue
				}
				lvSpec := DNLBuildingLevelSpec{Level: uint32(lvNums[0])}
				if sl := cosInts(cosSectionBody(bu, "[seal]")); len(sl) >= 1 && sl[0] > 0 {
					lvSpec.Seal = uint32(sl[0])
				}
				if matBlks := extractCOSBlocks(bu, "[upgrade material items]", "[/upgrade material items]"); len(matBlks) > 0 {
					lvSpec.Materials = parseDNLMaterialPairs(matBlks[0])
				}
				spec.Levels = append(spec.Levels, lvSpec)
			}
			dnl.Buildings[typeID] = spec
		}
	}

	if raw, err := a.ReadRaw("contents/2022/dungeonandlife/town/dungeonandlifetown.cos"); err == nil {
		txt := decodeCOSText(raw)
		seenNPC := map[uint32]bool{}
		for _, blk := range extractCOSBlocks(txt, "[npc]", "[/npc]") {
			nidNums := cosInts(cosSectionBody(blk, "[npc index]"))
			if len(nidNums) == 0 || nidNums[0] <= 0 {
				continue
			}
			nid := uint32(nidNums[0])
			if !seenNPC[nid] {
				seenNPC[nid] = true
				dnl.NPCIDs = append(dnl.NPCIDs, nid)
			}
			if listBlks := extractCOSBlocks(blk, "[intimacy item list]", "[/intimacy item list]"); len(listBlks) > 0 {
				body := listBlks[0]
				// Entries are: <itemID> <value> <dialog...>
				for _, line := range strings.Split(body, "\n") {
					nums := cosInts(line)
					for i := 0; i+1 < len(nums); i += 2 {
						if nums[i] >= 10000000 && nums[i+1] > 0 && nums[i+1] <= 500 {
							if dnl.NPCIntimacy[nid] == nil {
								dnl.NPCIntimacy[nid] = map[uint32]uint16{}
							}
							dnl.NPCIntimacy[nid][uint32(nums[i])] = uint16(nums[i+1])
						}
					}
				}
			}
		}
	}

	if raw, err := a.ReadRaw("contents/2022/dungeonandlife/mission/missions.cos"); err == nil {
		txt := decodeCOSText(raw)
		for _, dm := range cosInts(cosSectionBody(txt, "[default mission index]")) {
			if dm > 0 {
				dnl.DefaultMissions = append(dnl.DefaultMissions, uint32(dm))
			}
		}
		for _, blk := range extractCOSBlocks(txt, "[mission]", "[/mission]") {
			idNums := cosInts(cosSectionBody(blk, "[index]"))
			if len(idNums) == 0 || idNums[0] <= 0 {
				continue
			}
			ms := DNLMissionSpec{
				ID:   uint32(idNums[0]),
				Kind: cosBacktick(cosSectionBody(blk, "[type]")),
			}
			if cn := cosInts(cosSectionBody(blk, "[condition]")); len(cn) >= 1 && cn[0] > 0 {
				ms.TargetItem = uint32(cn[0])
				if len(cn) >= 2 && cn[1] > 0 {
					ms.TargetCount = uint32(cn[1])
				} else {
					ms.TargetCount = 1
				}
			}
			if rw := cosInts(cosSectionBody(blk, "[reward]")); len(rw) >= 1 && rw[0] > 0 {
				ms.RewardItem = uint32(rw[0])
				if len(rw) >= 2 && rw[1] > 0 {
					ms.RewardCount = uint32(rw[1])
				} else {
					ms.RewardCount = 1
				}
			}
			dnl.Missions[ms.ID] = ms
		}
	}

	if raw, err := a.ReadRaw("contents/2022/dungeonandlife/fishing/fishingcontent.evt"); err == nil {
		seenFish := map[uint32]bool{}
		for pos := 0; pos+5 <= len(raw); pos += 5 {
			if raw[pos] != 0 {
				continue
			}
			val := int32(uint32(raw[pos+1]) | uint32(raw[pos+2])<<8 | uint32(raw[pos+3])<<16 | uint32(raw[pos+4])<<24)
			if val <= 0 {
				continue
			}
			id := uint32(val)
			if seenFish[id] {
				continue
			}
			if dnl.Items[id] == "ingredient" && id >= 10332595 && id <= 10332610 {
				seenFish[id] = true
				dnl.FishPool = append(dnl.FishPool, id)
			}
		}
	}

	if raw, err := a.ReadRaw("contents/2022/dungeonandlife/town/gatheringobject.cos"); err == nil {
		txt := decodeCOSText(raw)
		for _, blk := range extractCOSBlocks(txt, "[gathering info]", "[/gathering info]") {
			for _, line := range strings.Split(blk, "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				// Each row: <idx> `<ani>` <itemID> ...
				fields := strings.Fields(line)
				if len(fields) < 3 {
					continue
				}
				idx, err1 := strconv.ParseInt(fields[0], 10, 64)
				if err1 != nil || idx <= 0 || idx > 255 {
					continue
				}
				afterBT := strings.IndexByte(line, '`')
				if afterBT < 0 {
					continue
				}
				endBT := strings.IndexByte(line[afterBT+1:], '`')
				if endBT < 0 {
					continue
				}
				nums := cosInts(line[afterBT+1+endBT+1:])
				if len(nums) > 0 && nums[0] > 0 {
					dnl.GatherRewards[byte(idx)] = uint32(nums[0])
				}
			}
		}
	}

	if raw, err := a.ReadRaw("contents/2022/dungeonandlife/town/obstacleobject.cos"); err == nil {
		txt := decodeCOSText(raw)
		for _, blk := range extractCOSBlocks(txt, "[obstacle]", "[/obstacle]") {
			idxNums := cosInts(cosSectionBody(blk, "[index]"))
			if len(idxNums) == 0 || idxNums[0] <= 0 || idxNums[0] > 255 {
				continue
			}
			var spec DNLObstacleSpec
			if g := cosInts(cosSectionBody(blk, "[group]")); len(g) > 0 && g[0] >= 0 {
				spec.Group = byte(g[0])
			}
			if rew := cosInts(cosSectionBody(blk, "[reward item]")); len(rew) >= 2 && rew[0] > 0 {
				spec.RewardItem = uint32(rew[0])
				if rew[1] > 0 {
					spec.RewardCount = uint32(rew[1])
				} else {
					spec.RewardCount = 1
				}
			}
			if req := cosInts(cosSectionBody(blk, "[require seal]")); len(req) > 0 && req[0] >= 0 {
				spec.RequireSeal = uint32(req[0])
			}
			dnl.Obstacles[byte(idxNums[0])] = spec
		}
	}

	if raw, err := a.ReadRaw("contents/2022/dungeonandlife/town/storage.cos"); err == nil {
		txt := decodeCOSText(raw)
		for _, blk := range extractCOSBlocks(txt, "[storage info]", "[/storage info]") {
			nums := cosInts(blk)
			for i := 0; i+1 < len(nums); i += 2 {
				if nums[i] > 0 && nums[i+1] >= 0 {
					dnl.StorageTiers = append(dnl.StorageTiers, DNLStorageTier{
						Slots: uint32(nums[i]),
						Cost:  uint32(nums[i+1]),
					})
				}
			}
		}
	}

	if len(dnl.Items) == 0 && len(dnl.GatherRewards) == 0 && len(dnl.Obstacles) == 0 && len(dnl.StorageTiers) == 0 {
		return nil
	}
	return dnl
}
