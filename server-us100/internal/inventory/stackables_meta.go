package inventory

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"sort"
	"sync"
	"time"

	"dfolan/internal/catalog"
)

//go:embed stackables_meta.bin.gz
var stackablesMetaGZ []byte

// StackableTypeNames maps compact uint8 enum IDs (1..63) stored in
// stackables_meta.bin.gz back to their exact PVF [stackable type] strings.
// Index 0 is empty/unknown. Order matches DFO_unpacked.exe 0x14518ab33..0x14518bba7.
var StackableTypeNames = [...]string{
	0:  "",
	1:  "[waste]",
	2:  "[material]",
	3:  "[material expert job]",
	4:  "[recipe]",
	5:  "[throw]",
	6:  "[set]",
	7:  "[legacy]",
	8:  "[stackable legacy]",
	9:  "[quest]",
	10: "[creature]",
	11: "[feed]",
	12: "[creature expitem]",
	13: "[etc]",
	14: "[only effect]",
	15: "[upgradable legacy]",
	16: "[cera package]",
	17: "[usable cera package]",
	18: "[cera booster]",
	19: "[booster]",
	20: "[booster random]",
	21: "[unlimited waste]",
	22: "[smart drop]",
	23: "[multi upgradable legacy]",
	24: "[multi upgradable legacy bonus cera]",
	25: "[grouped random box]",
	26: "[quest receive]",
	27: "[avatar emblem]",
	28: "[flag gem]",
	29: "[unlimited etc]",
	30: "[disguise]",
	31: "[random disguise]",
	32: "[scale effect]",
	33: "[expert town potion]",
	34: "[global effect]",
	35: "[contract]",
	36: "[enchant waste]",
	37: "[auto enchant]",
	38: "[random upgradable legacy]",
	39: "[upgrade limit cube]",
	40: "[town and dungeon]",
	41: "[unlimited town and dungeon]",
	42: "[town status potion]",
	43: "[booster selection]",
	44: "[dye]",
	45: "[auto use special buff]",
	46: "[teleport potion]",
	47: "[npc teleport potion]",
	48: "[coupon]",
	49: "[apc legacy]",
	50: "[waste instant item]",
	51: "[material instant item]",
	52: "[item upgrad buff usual upgrade]",
	53: "[item upgrad buff amplify upgrade]",
	54: "[virtual]",
	55: "[monster tarot card]",
	56: "[rune]",
	57: "[guild contents]",
	58: "[motion usable]",
	59: "[remodel lottery]",
	60: "[getitem use action]",
	61: "[dungeon and life recipe]",
	62: "[dungeon and life booster]",
	63: "[achievements item]",
	64: "[achievement item]",
	65: "[stackable]",
}

var stackableTypeEnumByNameMap = func() map[string]uint8 {
	m := make(map[string]uint8, len(StackableTypeNames))
	for i := 1; i < len(StackableTypeNames); i++ {
		m[StackableTypeNames[i]] = uint8(i)
	}
	return m
}()

// StackableTypeEnumByName returns the compact enum ID (1..63) for a PVF
// [stackable type] string, or 0 if unknown.
func StackableTypeEnumByName(name string) uint8 {
	return stackableTypeEnumByNameMap[name]
}

// StackableMeta holds authoritative PVF metadata for one stackable template.
type StackableMeta struct {
	ID         uint32
	Type       string
	StackLimit uint32
}

// IsUnlimited reports whether a stackable is an unlimited-use item that must
// never be decremented or deleted when used via CMD 44.
func (m StackableMeta) IsUnlimited() bool {
	return IsUnlimitedStackableType(m.Type)
}

// IsUnlimitedStackableType reports whether st is one of the 3 PVF unlimited types.
func IsUnlimitedStackableType(st string) bool {
	switch st {
	case "[unlimited waste]", "[unlimited etc]", "[unlimited town and dungeon]":
		return true
	default:
		return false
	}
}

// IsRawConsumableForbidden reports whether items of this stackable type must
// not be decremented/destroyed by raw CMD 44 consumption.
func (m StackableMeta) IsRawConsumableForbidden() bool {
	return IsRawConsumableForbiddenType(m.Type)
}

// IsRawConsumableForbiddenType reports whether st belongs to a non-consumable
// tab, a specialized space, or an unopened booster/package wrapper that must
// go through its own route instead of raw CMD 44 decrement.
func IsRawConsumableForbiddenType(st string) bool {
	switch st {
	case "[material]",
		"[material expert job]",
		"[quest]",
		"[avatar emblem]",
		"[flag gem]",
		"[rune]",
		"[creature]",
		"[feed]",
		"[booster]",
		"[booster random]",
		"[booster selection]",
		"[cera booster]",
		"[cera package]",
		"[usable cera package]",
		"[grouped random box]",
		"[dungeon and life booster]":
		return true
	default:
		return false
	}
}

// IsQuickSlotEligible reports whether this item may sit on the quickslot belt (3..8).
func (m StackableMeta) IsQuickSlotEligible(rules BagRules) bool {
	cat := ResolveCategoryAlias(rules, m.Type)
	return cat == "[throw]"
}

// CanonicalSpace0Tab maps any of the 65 real US100 PVF [stackable type]
// strings to its authoritative Space 0 tab key verified from DFO_unpacked.exe
// 0x1439af540 (GetItemTab). Returns "" for unknown/non-Space-0 types.
func CanonicalSpace0Tab(rawType string) string {
	switch rawType {
	case "[material]":
		return "[material]"
	case "[material expert job]":
		return "[material expert job]"
	case "[quest]":
		return "[quest]"
	case "[avatar emblem]":
		return EmblemBagCategory
	case "[creature]", "[feed]", "[flag gem]", "[rune]":
		return ""
	}
	if StackableTypeEnumByName(rawType) != 0 {
		return "[throw]"
	}
	return ""
}

// ResolveCategoryAlias maps a raw PVF [stackable type] through rules.SlotAliases
// into its canonical Space 0 tab key (e.g. "[throw]", "[material]", "[quest]",
// "[material expert job]", "[avatar emblem]"), or "" if unmapped.
func ResolveCategoryAlias(rules BagRules, rawType string) string {
	if rawType == "" {
		return ""
	}
	if _, ok := rules.Slots[rawType]; ok {
		return rawType
	}
	if alias, ok := rules.SlotAliases[rawType]; ok {
		if _, ok2 := rules.Slots[alias]; ok2 {
			return alias
		}
	}
	if canonical := CanonicalSpace0Tab(rawType); canonical != "" {
		if _, ok := rules.Slots[canonical]; ok {
			return canonical
		}
	}
	return ""
}

// ResolveStackableCategory returns the canonical Space 0 tab key, effective
// stack limit (0 if neither catalog nor PVF specifies an explicit [stack limit]),
// and whether template id was recognized.
//
// Resolution priority:
//  1. IsEmblemTemplate(id) -> EmblemBagCategory ("[avatar emblem]")
//  2. PVF stackables_meta.bin.gz (authoritative across all ~110k stackables)
//  3. Optional loot catalog c.Items[id] (supplements synthetic test IDs & explicit limits)
//  4. Monster Cards ("[material expert job]") & Enchant Beads ("[enchant waste]")
func ResolveStackableCategory(rules BagRules, c *catalog.LootCatalog, id uint32) (category string, stackLimit uint32, known bool) {
	if id == 0 {
		return "", 0, false
	}
	var rawType string
	var limit uint32
	if meta, ok := LookupStackableMeta(id); ok {
		rawType = meta.Type
		limit = meta.StackLimit
		known = true
	}
	if c != nil {
		if item, ok := c.Items[id]; ok && item.Kind == "stackable" {
			if rawType == "" && item.StackableType != "" {
				rawType = item.StackableType
			}
			if limit == 0 && item.StackLimit > 0 {
				limit = item.StackLimit
			}
			known = true
		}
	}
	if !known {
		if cardMeta, isCard := LookupMonsterCard(id); isCard || IsMonsterCardTemplate(id) {
			rawType = "[material expert job]"
			limit = cardMeta.StackLimit
			if limit == 0 {
				limit = 1000
			}
			known = true
		} else if IsEnchantBeadTemplate(id) {
			rawType = "[enchant waste]"
			limit = 1000
			known = true
		}
	}
	if IsEmblemTemplate(id) && rules.Slots[EmblemBagCategory][0] != 0 {
		return EmblemBagCategory, limit, true
	}
	if !known {
		return "", 0, false
	}
	category = ResolveCategoryAlias(rules, rawType)
	if category == "" {
		return "", limit, false
	}
	return category, limit, true
}

// EffectiveStackLimit returns the stack limit for an item inside canonical tab
// category, falling back to rules.DefaultStackLimitForCategory(category) when
// explicitLimit is 0.
func EffectiveStackLimit(rules BagRules, category string, explicitLimit uint32) uint32 {
	if explicitLimit > 0 {
		return explicitLimit
	}
	lim := rules.DefaultStackLimitForCategory(category)
	if lim == 0 {
		return 1000
	}
	return lim
}

type stackableMetaRecord struct {
	id         uint32
	typeEnum   uint8
	stackLimit uint32
}

type growthPotionRecord struct {
	id         uint32
	bonusMilli uint32
	durationMs uint32
}

type levelUpTicketRecord struct {
	id       uint32
	levels   uint8
	minLevel uint8
	maxLevel uint8
}

var (
	stackablesMetaOnce sync.Once
	stackablesMetaRows []stackableMetaRecord
	growthPotionRows   []growthPotionRecord
	levelUpTicketRows  []levelUpTicketRecord
)

func loadStackablesMeta() {
	stackablesMetaOnce.Do(func() {
		if len(stackablesMetaGZ) == 0 {
			return
		}
		gz, err := gzip.NewReader(bytes.NewReader(stackablesMetaGZ))
		if err != nil {
			return
		}
		defer gz.Close()
		br := bufio.NewReaderSize(gz, 64*1024)
		var magic [8]byte
		if _, err := io.ReadFull(br, magic[:]); err != nil || string(magic[:]) != "US100SM1" {
			return
		}
		readUV := func() (uint64, bool) {
			v, err := binary.ReadUvarint(br)
			return v, err == nil
		}

		// Section 1: all stackables
		cnt, ok := readUV()
		if !ok || cnt > 2_000_000 {
			return
		}
		rows := make([]stackableMetaRecord, 0, cnt)
		var prev uint64
		for i := uint64(0); i < cnt; i++ {
			delta, ok1 := readUV()
			te, ok2 := readUV()
			lim, ok3 := readUV()
			if !ok1 || !ok2 || !ok3 {
				return
			}
			prev += delta
			rows = append(rows, stackableMetaRecord{
				id:         uint32(prev),
				typeEnum:   uint8(te),
				stackLimit: uint32(lim),
			})
		}

		// Section 2: growth potions
		gCnt, ok := readUV()
		if !ok || gCnt > 500_000 {
			return
		}
		gRows := make([]growthPotionRecord, 0, gCnt)
		prev = 0
		for i := uint64(0); i < gCnt; i++ {
			delta, ok1 := readUV()
			bm, ok2 := readUV()
			dm, ok3 := readUV()
			if !ok1 || !ok2 || !ok3 {
				return
			}
			prev += delta
			gRows = append(gRows, growthPotionRecord{
				id:         uint32(prev),
				bonusMilli: uint32(bm),
				durationMs: uint32(dm),
			})
		}

		// Section 3: level-up tickets
		tCnt, ok := readUV()
		if !ok || tCnt > 500_000 {
			return
		}
		tRows := make([]levelUpTicketRecord, 0, tCnt)
		prev = 0
		for i := uint64(0); i < tCnt; i++ {
			delta, ok1 := readUV()
			lv, ok2 := readUV()
			mn, ok3 := readUV()
			mx, ok4 := readUV()
			if !ok1 || !ok2 || !ok3 || !ok4 {
				return
			}
			prev += delta
			tRows = append(tRows, levelUpTicketRecord{
				id:       uint32(prev),
				levels:   uint8(lv),
				minLevel: uint8(mn),
				maxLevel: uint8(mx),
			})
		}

		stackablesMetaRows = rows
		growthPotionRows = gRows
		levelUpTicketRows = tRows
	})
}

// StackableMetaCount returns the number of loaded PVF stackable metadata rows.
func StackableMetaCount() int {
	loadStackablesMeta()
	return len(stackablesMetaRows)
}

// LookupStackableMeta returns authoritative PVF metadata for stackable template id.
func LookupStackableMeta(id uint32) (StackableMeta, bool) {
	if id == 0 {
		return StackableMeta{}, false
	}
	loadStackablesMeta()
	idx := sort.Search(len(stackablesMetaRows), func(i int) bool {
		return stackablesMetaRows[i].id >= id
	})
	if idx < len(stackablesMetaRows) && stackablesMetaRows[idx].id == id {
		r := stackablesMetaRows[idx]
		var typ string
		if int(r.typeEnum) < len(StackableTypeNames) {
			typ = StackableTypeNames[r.typeEnum]
		}
		return StackableMeta{
			ID:         r.id,
			Type:       typ,
			StackLimit: r.stackLimit,
		}, true
	}
	return StackableMeta{}, false
}

// LookupGrowthPotion returns the PVF EXP bonus rate (e.g. 2.0 = +200% = 3x EXP)
// and duration for any US100 growth potion template.
func LookupGrowthPotion(id uint32) (bonus float64, dur time.Duration, ok bool) {
	if id == 0 {
		return 0, 0, false
	}
	loadStackablesMeta()
	idx := sort.Search(len(growthPotionRows), func(i int) bool {
		return growthPotionRows[i].id >= id
	})
	if idx < len(growthPotionRows) && growthPotionRows[idx].id == id {
		r := growthPotionRows[idx]
		return float64(r.bonusMilli) / 1000.0, time.Duration(r.durationMs) * time.Millisecond, true
	}
	return 0, 0, false
}

// LookupLevelUpTicket returns (levels, minUsableLevel, maxUsableLevel, true)
// for any US100 [action type] [level up ticket] stackable.
func LookupLevelUpTicket(id uint32) (levels, minLv, maxLv byte, ok bool) {
	if id == 0 {
		return 0, 0, 0, false
	}
	loadStackablesMeta()
	idx := sort.Search(len(levelUpTicketRows), func(i int) bool {
		return levelUpTicketRows[i].id >= id
	})
	if idx < len(levelUpTicketRows) && levelUpTicketRows[idx].id == id {
		r := levelUpTicketRows[idx]
		return r.levels, r.minLevel, r.maxLevel, true
	}
	return 0, 0, 0, false
}
