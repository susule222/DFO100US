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
	"strings"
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
	Mode     string                `json:"m"`           // "exp_pct", "exp_table", "lv_table", "exp_flat"
	MinLevel byte                  `json:"min,omitempty"`
	MaxLevel byte                  `json:"max,omitempty"`
	Value    uint64                `json:"v,omitempty"` // percent for exp_pct, flat EXP for exp_flat
	Ranges   []StatusIncreaseRange `json:"r,omitempty"` // for exp_table / lv_table
}

// BoosterCatalog holds all openable box definitions extracted from a US100 PVF.
type BoosterCatalog struct {
	Source          pvf.ArchiveSnapshot          `json:"source"`
	Boxes           map[uint32]BoosterBox        `json:"boxes"`
	SkinItems       map[uint32]SkinStorageItem   `json:"skin_items,omitempty"`
	CreatureEggs    map[uint32]uint32            `json:"creature_eggs,omitempty"`
	RuneRandomBoxes map[uint32]RuneRandomBoxSpec `json:"rune_random_boxes,omitempty"`
	RuneSystem      *RuneSystemCatalog           `json:"rune_system,omitempty"`
	StatusItems     map[uint32]StatusIncreaseItem `json:"status_items,omitempty"`
	FatiguePotions  map[uint32]uint16            `json:"fatigue_potions,omitempty"`
	TypeCounts      map[string]int               `json:"type_counts,omitempty"`
	BoxTagStats     map[string]int               `json:"box_tag_stats,omitempty"`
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

	return cat, nil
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
		// [etc], [stackable], [emblem], [cera]: 2-tuples (template, qty)
		// Many US100 boxes list titles, weapons, armors, avatars, creatures, talismans,
		// or insignias inside [etc]/[cera]; check eqPaths so they are never misrouted as stackables.
		for _, tag := range []string{"[etc]", "[stackable]", "[emblem]", "[cera]"} {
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
		for _, tag := range []string{"[avatar]", "[equipment]", "[etc]", "[stackable]", "[emblem]", "[cera]", "[creature]"} {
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
