package main

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"sync"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
)

//go:embed ai_loadout_catalog.json.gz
var aiLoadoutCatalogGZ []byte

type aiCatalogItem struct {
	ID         uint32 `json:"id"`
	MinLevel   byte   `json:"lv"`
	Rarity     byte   `json:"rar"`
	Durability uint16 `json:"dur,omitempty"`
}

type aiCatalogSet struct {
	PSI      int32                    `json:"psi"`
	MinLevel byte                     `json:"lv"`
	Rarity   byte                     `json:"rar"`
	Slots    map[string]aiCatalogItem `json:"slots"`
}

type aiCatalogAvatarProf struct {
	Sets    []map[string]uint32 `json:"sets"`
	Singles map[string][]uint32 `json:"singles"`
}

type aiCatalogTalismans struct {
	U100 []uint32 `json:"u100"`
	R100 []uint32 `json:"r100"`
	U95  []uint32 `json:"u95"`
	R95  []uint32 `json:"r95"`
}

type aiCatalogRunes struct {
	U  map[string][]uint32 `json:"u"`
	R  map[string][]uint32 `json:"r"`
	UC map[string][]uint32 `json:"uc"`
}

type aiLoadoutCatalog struct {
	Avatars        map[string]aiCatalogAvatarProf        `json:"avatars"`
	Weapons        map[string][]aiCatalogItem            `json:"weapons"`
	ArmorSets      map[string][]aiCatalogSet             `json:"armor_sets"`
	ArmorSingles   map[string]map[string][]aiCatalogItem `json:"armor_singles"`
	AccSets        []aiCatalogSet                        `json:"acc_sets"`
	AccSingles     map[string][]aiCatalogItem            `json:"acc_singles"`
	SpecialSets    []aiCatalogSet                        `json:"special_sets"`
	SpecialSingles map[string][]aiCatalogItem            `json:"special_singles"`
	Titles         []uint32                              `json:"titles"`
	Talismans      map[string]aiCatalogTalismans         `json:"talismans"`
	Runes          map[string]aiCatalogRunes             `json:"runes"`
}

var (
	aiCatalogOnce   sync.Once
	aiCatalogCached *aiLoadoutCatalog
)

func loadAILoadoutCatalog() *aiLoadoutCatalog {
	aiCatalogOnce.Do(func() {
		if len(aiLoadoutCatalogGZ) == 0 {
			return
		}
		zr, err := gzip.NewReader(bytes.NewReader(aiLoadoutCatalogGZ))
		if err != nil {
			return
		}
		defer zr.Close()
		var cat aiLoadoutCatalog
		if err := json.NewDecoder(zr).Decode(&cat); err != nil {
			return
		}
		aiCatalogCached = &cat
	})
	return aiCatalogCached
}

type aiSubclassProfile struct {
	ArmorType      string
	WeaponSubtypes []string
	StatKind       string // phys_pct, mag_pct, phys_indep, mag_indep, buf_vit, buf_spr, buf_int
}

func getAISubclassProfile(prof, adv byte) aiSubclassProfile {
	switch prof {
	case 0: // Swordman (M)
		switch adv {
		case 1:
			return aiSubclassProfile{"larmor", []string{"beamsword", "hsword", "katana", "ssword", "club"}, "phys_pct"}
		case 2:
			return aiSubclassProfile{"cloth", []string{"katana", "ssword"}, "mag_pct"}
		case 3:
			return aiSubclassProfile{"harmor", []string{"hsword", "katana", "club"}, "phys_indep"}
		case 4:
			return aiSubclassProfile{"plate", []string{"ssword", "katana"}, "mag_indep"}
		case 5:
			return aiSubclassProfile{"leather", []string{"katana", "ssword"}, "phys_pct"}
		default:
			return aiSubclassProfile{"harmor", []string{"hsword", "katana", "ssword"}, "phys_pct"}
		}
	case 1: // Fighter (F)
		switch adv {
		case 1:
			return aiSubclassProfile{"cloth", []string{"knuckle", "tonfa"}, "mag_pct"}
		case 2:
			return aiSubclassProfile{"larmor", []string{"boxglove", "gauntlet"}, "phys_pct"}
		case 3:
			return aiSubclassProfile{"harmor", []string{"claw", "tonfa"}, "phys_indep"}
		case 4:
			return aiSubclassProfile{"larmor", []string{"gauntlet", "tonfa"}, "phys_indep"}
		default:
			return aiSubclassProfile{"larmor", []string{"knuckle", "gauntlet", "claw"}, "phys_pct"}
		}
	case 2: // Gunner (M)
		switch adv {
		case 1:
			return aiSubclassProfile{"leather", []string{"revolver"}, "phys_pct"}
		case 2:
			return aiSubclassProfile{"harmor", []string{"hcannon"}, "phys_pct"}
		case 3:
			return aiSubclassProfile{"cloth", []string{"automatic"}, "mag_pct"}
		case 4:
			return aiSubclassProfile{"leather", []string{"musket", "bowgun"}, "mag_pct"}
		case 5:
			return aiSubclassProfile{"larmor", []string{"automatic", "revolver"}, "phys_pct"}
		default:
			return aiSubclassProfile{"leather", []string{"revolver", "automatic", "musket"}, "phys_pct"}
		}
	case 3: // Mage (F)
		switch adv {
		case 1:
			return aiSubclassProfile{"cloth", []string{"staff", "rod"}, "mag_pct"}
		case 2:
			return aiSubclassProfile{"cloth", []string{"rod", "staff"}, "mag_pct"}
		case 3:
			return aiSubclassProfile{"leather", []string{"spear", "pole"}, "phys_pct"}
		case 4:
			return aiSubclassProfile{"leather", []string{"broom"}, "mag_indep"}
		case 5:
			return aiSubclassProfile{"plate", []string{"broom"}, "buf_int"}
		default:
			return aiSubclassProfile{"cloth", []string{"staff", "rod"}, "mag_pct"}
		}
	case 4: // Priest (M)
		switch adv {
		case 1:
			return aiSubclassProfile{"plate", []string{"cross"}, "buf_spr"}
		case 2:
			return aiSubclassProfile{"larmor", []string{"totem"}, "phys_pct"}
		case 3:
			return aiSubclassProfile{"plate", []string{"axe", "rosary"}, "phys_pct"}
		case 4:
			return aiSubclassProfile{"harmor", []string{"scythe"}, "mag_pct"}
		default:
			return aiSubclassProfile{"plate", []string{"cross", "totem", "axe"}, "buf_vit"}
		}
	case 5: // Gunner (F)
		switch adv {
		case 1:
			return aiSubclassProfile{"leather", []string{"revolver"}, "phys_pct"}
		case 2:
			return aiSubclassProfile{"harmor", []string{"hcannon"}, "phys_pct"}
		case 3:
			return aiSubclassProfile{"cloth", []string{"automatic"}, "mag_pct"}
		case 4:
			return aiSubclassProfile{"leather", []string{"bowgun", "musket"}, "mag_pct"}
		default:
			return aiSubclassProfile{"leather", []string{"revolver", "bowgun", "automatic"}, "phys_pct"}
		}
	case 6: // Thief
		switch adv {
		case 1:
			return aiSubclassProfile{"leather", []string{"dagger", "twinsword"}, "phys_pct"}
		case 2:
			return aiSubclassProfile{"larmor", []string{"wand"}, "mag_pct"}
		case 3:
			return aiSubclassProfile{"cloth", []string{"chakraweapon"}, "mag_pct"}
		case 4:
			return aiSubclassProfile{"leather", []string{"dagger"}, "phys_pct"}
		default:
			return aiSubclassProfile{"leather", []string{"dagger", "twinsword", "wand"}, "phys_pct"}
		}
	case 7: // Fighter (M)
		switch adv {
		case 1:
			return aiSubclassProfile{"cloth", []string{"knuckle", "tonfa"}, "mag_pct"}
		case 2:
			return aiSubclassProfile{"larmor", []string{"boxglove", "gauntlet"}, "phys_pct"}
		case 3:
			return aiSubclassProfile{"harmor", []string{"claw", "gauntlet"}, "phys_indep"}
		case 4:
			return aiSubclassProfile{"larmor", []string{"gauntlet", "tonfa"}, "phys_pct"}
		default:
			return aiSubclassProfile{"larmor", []string{"knuckle", "claw", "gauntlet"}, "phys_pct"}
		}
	case 8: // Mage (M)
		switch adv {
		case 1:
			return aiSubclassProfile{"cloth", []string{"staff", "rod"}, "mag_pct"}
		case 2:
			return aiSubclassProfile{"leather", []string{"rod", "staff"}, "mag_pct"}
		case 3:
			return aiSubclassProfile{"leather", []string{"spear", "pole"}, "phys_pct"}
		case 4:
			return aiSubclassProfile{"leather", []string{"pole", "rod"}, "phys_pct"}
		case 5:
			return aiSubclassProfile{"cloth", []string{"broom", "rod"}, "mag_indep"}
		default:
			return aiSubclassProfile{"cloth", []string{"staff", "rod", "spear"}, "mag_pct"}
		}
	case 9: // Dark Knight
		return aiSubclassProfile{"larmor", []string{"katana", "hsword", "ssword", "beamsword", "club"}, "phys_pct"}
	case 10: // Creator
		return aiSubclassProfile{"plate", []string{"broom"}, "mag_indep"}
	case 11: // Swordman (F)
		switch adv {
		case 1:
			return aiSubclassProfile{"larmor", []string{"hsword", "ssword", "katana", "club"}, "phys_pct"}
		case 2:
			return aiSubclassProfile{"plate", []string{"ssword", "katana"}, "mag_pct"}
		case 3:
			return aiSubclassProfile{"harmor", []string{"hsword", "club"}, "phys_pct"}
		case 4:
			return aiSubclassProfile{"leather", []string{"beamsword", "hsword", "katana"}, "phys_pct"}
		case 5:
			return aiSubclassProfile{"harmor", []string{"katana", "ssword"}, "phys_indep"}
		default:
			return aiSubclassProfile{"larmor", []string{"hsword", "katana", "ssword"}, "phys_pct"}
		}
	case 12: // Knight
		switch adv {
		case 1:
			return aiSubclassProfile{"plate", []string{"hsword", "ssword"}, "phys_pct"}
		case 2:
			return aiSubclassProfile{"harmor", []string{"ssword", "katana"}, "mag_indep"}
		case 3:
			return aiSubclassProfile{"plate", []string{"club", "ssword"}, "phys_pct"}
		case 4:
			return aiSubclassProfile{"larmor", []string{"katana", "ssword"}, "phys_indep"}
		default:
			return aiSubclassProfile{"plate", []string{"hsword", "ssword", "club"}, "phys_pct"}
		}
	case 13: // Demonic Lancer
		switch adv {
		case 1:
			return aiSubclassProfile{"harmor", []string{"halberd"}, "phys_pct"}
		case 2:
			return aiSubclassProfile{"larmor", []string{"pike"}, "phys_pct"}
		case 3:
			return aiSubclassProfile{"larmor", []string{"beamspear"}, "phys_pct"}
		case 4:
			return aiSubclassProfile{"leather", []string{"javelin"}, "mag_pct"}
		default:
			return aiSubclassProfile{"larmor", []string{"halberd", "pike", "beamspear"}, "phys_pct"}
		}
	case 14: // Priest (F)
		switch adv {
		case 1:
			return aiSubclassProfile{"plate", []string{"cross"}, "buf_int"}
		case 2:
			return aiSubclassProfile{"harmor", []string{"axe"}, "phys_pct"}
		case 3:
			return aiSubclassProfile{"cloth", []string{"rosary"}, "mag_pct"}
		case 4:
			return aiSubclassProfile{"harmor", []string{"scythe"}, "mag_pct"}
		default:
			return aiSubclassProfile{"plate", []string{"cross", "axe", "rosary"}, "buf_int"}
		}
	case 15: // Gunblader
		switch adv {
		case 1:
			return aiSubclassProfile{"larmor", []string{"lblade"}, "phys_pct"}
		case 2:
			return aiSubclassProfile{"leather", []string{"sblade"}, "phys_pct"}
		case 3:
			return aiSubclassProfile{"harmor", []string{"mswd"}, "phys_pct"}
		case 4:
			return aiSubclassProfile{"cloth", []string{"coreswd"}, "mag_pct"}
		default:
			return aiSubclassProfile{"larmor", []string{"lblade", "sblade", "mswd", "coreswd"}, "phys_pct"}
		}
	default:
		return aiSubclassProfile{"larmor", []string{"katana", "ssword"}, "phys_pct"}
	}
}

func aiItemDurability(it aiCatalogItem) uint16 {
	if it.Durability > 0 {
		return it.Durability
	}
	return 35
}

func pickNearLevelItem(pool []aiCatalogItem, level byte, rng *rand.Rand) (aiCatalogItem, bool) {
	if len(pool) == 0 {
		return aiCatalogItem{}, false
	}
	pickFrom := func(cands []aiCatalogItem) (aiCatalogItem, bool) {
		if len(cands) == 0 {
			return aiCatalogItem{}, false
		}
		if rng == nil {
			return cands[len(cands)-1], true
		}
		return cands[rng.Intn(len(cands))], true
	}
	if level >= 100 {
		var lv100Epic, lv95Epic, lv95High []aiCatalogItem
		for _, it := range pool {
			if it.MinLevel > level {
				continue
			}
			if it.MinLevel == 100 && it.Rarity == 4 {
				lv100Epic = append(lv100Epic, it)
			}
			if it.MinLevel >= 95 && it.Rarity == 4 {
				lv95Epic = append(lv95Epic, it)
			}
			if it.MinLevel >= 95 && (it.Rarity == 4 || it.Rarity == 6) {
				lv95High = append(lv95High, it)
			}
		}
		if it, ok := pickFrom(lv100Epic); ok {
			return it, true
		}
		if it, ok := pickFrom(lv95Epic); ok {
			return it, true
		}
		if it, ok := pickFrom(lv95High); ok {
			return it, true
		}
	} else if level >= 95 {
		var lv95Epic, lv90High []aiCatalogItem
		for _, it := range pool {
			if it.MinLevel > level {
				continue
			}
			if it.MinLevel >= 95 && it.Rarity == 4 {
				lv95Epic = append(lv95Epic, it)
			}
			if it.MinLevel >= 90 && (it.Rarity == 4 || it.Rarity == 6) {
				lv90High = append(lv90High, it)
			}
		}
		if it, ok := pickFrom(lv95Epic); ok {
			return it, true
		}
		if it, ok := pickFrom(lv90High); ok {
			return it, true
		}
	}
	var near, fallback []aiCatalogItem
	minNear := byte(1)
	if level >= 60 {
		minNear = level - 10
	} else if level > 15 {
		minNear = level - 15
	}
	for _, it := range pool {
		if it.MinLevel > level {
			continue
		}
		fallback = append(fallback, it)
		if it.MinLevel >= minNear {
			near = append(near, it)
		}
	}
	cands := near
	if len(cands) == 0 {
		cands = fallback
	}
	if len(cands) == 0 {
		// Lowest-level item available
		best := pool[0]
		for _, it := range pool[1:] {
			if it.MinLevel < best.MinLevel {
				best = it
			}
		}
		return best, true
	}
	// Prefer Epic -> Legendary -> Unique when level >= 60
	if level >= 60 {
		var epics, epicOrLeg, uniqs []aiCatalogItem
		for _, it := range cands {
			switch it.Rarity {
			case 4:
				epics = append(epics, it)
				epicOrLeg = append(epicOrLeg, it)
			case 6:
				epicOrLeg = append(epicOrLeg, it)
			case 3:
				uniqs = append(uniqs, it)
			}
		}
		if len(epics) > 0 {
			cands = epics
		} else if len(epicOrLeg) > 0 {
			cands = epicOrLeg
		} else if len(uniqs) > 0 {
			cands = uniqs
		}
	}
	return pickFrom(cands)
}

func pickNearLevelSet(sets []aiCatalogSet, level byte, rng *rand.Rand) (aiCatalogSet, bool) {
	if len(sets) == 0 {
		return aiCatalogSet{}, false
	}
	pickFrom := func(cands []aiCatalogSet) (aiCatalogSet, bool) {
		if len(cands) == 0 {
			return aiCatalogSet{}, false
		}
		if rng == nil {
			return cands[len(cands)-1], true
		}
		return cands[rng.Intn(len(cands))], true
	}
	if level >= 100 {
		var lv100Epic, lv95Epic, lv95High []aiCatalogSet
		for _, s := range sets {
			if s.MinLevel > level {
				continue
			}
			if s.MinLevel == 100 && s.Rarity == 4 {
				lv100Epic = append(lv100Epic, s)
			}
			if s.MinLevel >= 95 && s.Rarity == 4 {
				lv95Epic = append(lv95Epic, s)
			}
			if s.MinLevel >= 95 && (s.Rarity == 4 || s.Rarity == 6) {
				lv95High = append(lv95High, s)
			}
		}
		if s, ok := pickFrom(lv100Epic); ok {
			return s, true
		}
		if s, ok := pickFrom(lv95Epic); ok {
			return s, true
		}
		if s, ok := pickFrom(lv95High); ok {
			return s, true
		}
	} else if level >= 95 {
		var lv95Epic, lv90High []aiCatalogSet
		for _, s := range sets {
			if s.MinLevel > level {
				continue
			}
			if s.MinLevel >= 95 && s.Rarity == 4 {
				lv95Epic = append(lv95Epic, s)
			}
			if s.MinLevel >= 90 && (s.Rarity == 4 || s.Rarity == 6) {
				lv90High = append(lv90High, s)
			}
		}
		if s, ok := pickFrom(lv95Epic); ok {
			return s, true
		}
		if s, ok := pickFrom(lv90High); ok {
			return s, true
		}
	}
	var near, fallback []aiCatalogSet
	minNear := byte(1)
	if level >= 60 {
		minNear = level - 10
	} else if level > 18 {
		minNear = level - 18
	}
	for _, s := range sets {
		if s.MinLevel > level {
			continue
		}
		fallback = append(fallback, s)
		if s.MinLevel >= minNear {
			near = append(near, s)
		}
	}
	cands := near
	if len(cands) == 0 {
		cands = fallback
	}
	if len(cands) == 0 {
		return aiCatalogSet{}, false
	}
	if level >= 60 {
		var epics, epicOrLeg, uniqs []aiCatalogSet
		for _, s := range cands {
			switch s.Rarity {
			case 4:
				epics = append(epics, s)
				epicOrLeg = append(epicOrLeg, s)
			case 6:
				epicOrLeg = append(epicOrLeg, s)
			case 3:
				uniqs = append(uniqs, s)
			}
		}
		if len(epics) > 0 {
			cands = epics
		} else if len(epicOrLeg) > 0 {
			cands = epicOrLeg
		} else if len(uniqs) > 0 {
			cands = uniqs
		}
	}
	return pickFrom(cands)
}

// aiAmplifyTypeForStatKind maps subclass primary stat to US100 PVF etc/amplifyitem.etc
// [option mapping table]: 1=VIT, 2=SPR, 3=STR, 4=INT.
func aiAmplifyTypeForStatKind(statKind string) byte {
	switch statKind {
	case "buf_vit":
		return 1
	case "buf_spr":
		return 2
	case "mag_pct", "mag_indep", "buf_int":
		return 4
	default: // phys_pct, phys_indep
		return 3
	}
}

func aiRollAmplify(statKind string, slot uint16, minLv, rarity, upg, level byte, rng *rand.Rand) (byte, uint16) {
	return aiRollAmplifyTier(statKind, slot, minLv, rarity, upg, level, 0, rng)
}

func aiRollAmplifyTier(statKind string, slot uint16, minLv, rarity, upg, level byte, gearTier int, rng *rand.Rand) (byte, uint16) {
	if level < 75 || upg < 7 {
		return 0, 0
	}
	if slot == 12 {
		isFixedOrBuf := statKind == "phys_indep" || statKind == "mag_indep" ||
			statKind == "buf_vit" || statKind == "buf_spr" || statKind == "buf_int"
		chance := 35
		if level >= 100 && gearTier >= 2 {
			chance = 85
		} else if level >= 100 && gearTier >= 1 {
			chance = 60
		}
		if !isFixedOrBuf && rng != nil && rng.Intn(100) >= chance {
			return 0, 0
		}
	} else {
		chance := 65
		if level >= 100 && gearTier >= 1 {
			chance = 100
		} else if level >= 90 {
			chance = 85
		}
		if chance < 100 && rng != nil && rng.Intn(100) >= chance {
			return 0, 0
		}
	}
	effLv := int32(minLv)
	if effLv <= 0 {
		effLv = int32(level)
	}
	ampType := aiAmplifyTypeForStatKind(statKind)
	ampVal := (*catalog.TicketCatalog)(nil).ComputeAmplifyValue(effLv, int32(rarity), upg)
	return ampType, ampVal
}

// PVF-verified US100 Mythic items (l=105, r=7, addFame=1146).
var aiMythicCoatsByArmor = map[string][]uint32{
	"cloth":   {100050897, 100050898, 100050899, 100050900, 100050901, 100050902},
	"leather": {100060770, 100060771, 100060772, 100060773, 100060774, 100060775},
	"larmor":  {100070711, 100070712, 100070713, 100070714, 100070715, 100070716},
	"harmor":  {100080734, 100080735, 100080736, 100080737, 100080738, 100080739},
	"plate":   {100090536, 100090537, 100090538, 100090539, 100090540, 100090541},
}

var aiMythicWrists = []uint32{100312842, 100312843, 100312844, 100312845, 100312846, 100312847}
var aiMythicEarrings = []uint32{100390336, 100390337, 100390338, 100390339, 100390340, 100390341}

// PVF-verified clean high-fame titles (Item/Title/title.img, k=100 -> 783, k=5 -> 731).
var aiHighTitles = []uint32{
	500330425, 500330426, 500330427, 500330428, // 命运承载者 [安东/卢克/普雷/希洛克] 铂金
	100332070, 100332071, 100332072, 100332084, // 使徒降临 [使徒/白金/至尊]
}

// PVF-verified [all]-job high-fame aura avatars (slot 9).
var aiTopAuras = []uint32{501590379, 501590382}                                   // k=201 -> 545 fame
var aiHighAuras = []uint32{501590223, 501590294, 501590295, 501590359, 501590360} // k=100 -> 464 fame

// aiRollMagicSeal rolls real PVF Magic Seal options for any sealed AI equipment
// so the client never displays unsealed '?' corner badges.
func aiRollMagicSeal(tmpl uint32, rng *rand.Rand) *protocol.ActorMagicSeal {
	if tmpl == 0 {
		return nil
	}
	msCat := loadMagicSealCatalog()
	if msCat == nil {
		return nil
	}
	meta, ok := msCat.lookupItem(tmpl)
	if !ok {
		return nil
	}
	rndFn := func(n int) int {
		if n <= 1 || rng == nil {
			return 0
		}
		return rng.Intn(n)
	}
	rolled, err := rollMagicSealOptions(msCat, meta, rndFn)
	if err != nil || rolled == nil || len(rolled.Options) == 0 {
		return nil
	}
	opts := make([]protocol.ActorMagicSealOption, 0, len(rolled.Options))
	for _, o := range rolled.Options {
		opts = append(opts, protocol.ActorMagicSealOption{
			ID:     o.ID,
			Ratio1: o.Ratio1,
			Ratio2: o.Ratio2,
		})
	}
	return &protocol.ActorMagicSeal{
		Options:     opts,
		RerollCount: rolled.RerollCount,
	}
}

func aiSeparateUpgradeForWeapon(statKind string, level byte, rng *rand.Rand) byte {
	if statKind != "phys_indep" && statKind != "mag_indep" {
		return 0
	}
	switch {
	case level >= 90:
		if rng == nil {
			return 8
		}
		return byte(7 + rng.Intn(2)) // +7..+8
	case level >= 70:
		if rng == nil {
			return 6
		}
		return byte(5 + rng.Intn(3)) // +5..+7
	case level >= 50:
		if rng == nil {
			return 4
		}
		return byte(3 + rng.Intn(3)) // +3..+5
	default:
		return 0
	}
}

// aiEnchantCardForSlot returns PVF-verified US100 legendary Monster Card IDs
// ([material expert job]) appropriate for the subclass primary stat and slot.
func aiEnchantCardForSlotEx(statKind string, slot uint16, level byte, gearTier int) (uint32, byte) {
	isMag := statKind == "mag_pct" || statKind == "mag_indep"
	isBuf := statKind == "buf_vit" || statKind == "buf_spr" || statKind == "buf_int"
	switch slot {
	case 13: // Title enchant (Lv.85+): universal P/M Atk cards (no single-class skill beads)
		if level < 85 {
			return 0, 0
		}
		if isMag || statKind == "buf_int" {
			return 590701443, 0 // +20 Mag Atk, +180 fame
		}
		return 590701439, 0 // +20 Phys Atk, +180 fame
	case 26: // Creature enchant (Lv.80+)
		if level < 80 {
			return 0, 0
		}
		if isBuf {
			return 50006493, 0 // +50 All Stats, +197 fame
		}
		return 50006501, 0 // +10% Atk Dmg, +211 fame
	case 12, 14, 16: // Weapon, Coat, Pants (slot-verified universal cards)
		if level >= 95 {
			switch statKind {
			case "buf_vit":
				return 10336325, 0 // +90 VIT
			case "buf_spr":
				return 10336327, 0 // +90 SPR
			case "buf_int":
				return 10335907, 0 // +90 INT
			case "phys_pct":
				return 10335895, 0 // +70 Phys Atk, +40 STR
			case "mag_pct":
				return 10335903, 0 // +70 Mag Atk, +40 INT
			default: // phys_indep, mag_indep
				return 10335905, 0 // +70 Indep Atk, +40 STR/INT
			}
		}
	case 15, 17, 18: // Shoulder, Belt, Shoes
		if level >= 95 {
			switch statKind {
			case "buf_vit":
				return 10335894, 0 // +90 VIT
			case "buf_spr":
				return 10335910, 0 // +90 SPR
			case "buf_int", "mag_pct", "mag_indep":
				return 10336330, 0 // +90 INT
			default:
				return 10336324, 0 // +90 STR
			}
		}
	case 23: // Magic Stone
		if level >= 95 {
			if isBuf {
				return 10335901, 0 // +100 All Stats, +210 fame
			}
			return 10335899, 0 // +30 All Ele, +210 fame
		}
	case 25: // Earring
		if level >= 100 && gearTier >= 1 && !isBuf {
			return 10325749, 0 // Astaros +150 All Stats, +210 fame
		}
	}
	return aiEnchantCardForSlot(statKind, slot, level), 0
}

func aiEnchantCardForSlot(statKind string, slot uint16, level byte) uint32 {
	if level < 60 {
		return 0
	}
	switch slot {
	case 12: // Weapon
		switch statKind {
		case "buf_vit":
			return 10336325 // +90 VIT
		case "buf_spr":
			return 10336327 // +90 SPR
		case "buf_int":
			return 10336622 // +80 INT
		default:
			return 10336624 // +60 P/M/I Atk, +30 STR/INT
		}
	case 14, 16: // Coat, Pants
		switch statKind {
		case "buf_vit":
			return 10336325
		case "buf_spr":
			return 10336327
		case "buf_int":
			return 10336622
		default:
			if level >= 85 {
				return 10337493 // +70 P/M/I Atk, +40 STR/INT
			}
			return 10336624
		}
	case 15, 17, 18: // Shoulder, Belt, Shoes
		switch statKind {
		case "buf_vit", "buf_spr":
			return 10336618 // +80 VIT/SPR
		case "mag_pct", "mag_indep", "buf_int":
			return 10336330 // +90 INT
		default:
			return 10336324 // +90 STR
		}
	case 19, 20, 21: // Bracelet, Necklace, Ring
		switch statKind {
		case "buf_vit", "buf_spr", "buf_int":
			return 10337645 // +70 All Stats
		default:
			return 10336632 // +28 All Elemental Damage
		}
	case 22: // Sub-Equipment
		switch statKind {
		case "buf_vit", "buf_spr", "buf_int":
			return 10337637 // +90 All Stats
		default:
			return 10337705 // Siv: +3% Crit, +12 All Ele, +3% Skill Atk
		}
	case 23: // Magic Stone
		switch statKind {
		case "buf_vit", "buf_spr", "buf_int":
			return 10337633 // +70 All Stats
		default:
			return 10336590 // +20 All Elemental Damage
		}
	case 25: // Earring
		switch statKind {
		case "buf_vit", "buf_spr", "buf_int":
			return 10337984 // +175 All Stats
		default:
			return 10337985 // +11 All Ele, +50 All Stats
		}
	default:
		return 0
	}
}

// aiAvatarEmblemSockets populates native avatar sockets with PVF-verified Unique
// (Lv.75+) or Rare (Lv.40..74) emblems matched to the subclass StatKind.
func aiAvatarEmblemSockets(slot uint16, tmpl uint32, statKind string, level byte) protocol.AvatarEmblemSockets {
	sockets := inventory.DefaultAvatarEmblemSockets(tmpl)
	if level >= 80 && (slot == 8 || slot == 9) && !sockets.HasAny() {
		sockets = protocol.AvatarEmblemSockets{
			{Color: protocol.EmblemColorMulti},
			{Color: protocol.EmblemColorMulti},
		}
	}
	if level < 40 {
		return sockets
	}
	isLinglong := level >= 95
	isUnique := level >= 75
	isMag := statKind == "mag_pct" || statKind == "mag_indep"
	isBuf := statKind == "buf_vit" || statKind == "buf_spr" || statKind == "buf_int"
	blueIdx := 0
	for i := range sockets {
		c := sockets[i].Color
		if c == 0 {
			continue
		}
		switch c {
		case protocol.EmblemColorRed:
			switch statKind {
			case "buf_vit":
				if isLinglong {
					sockets[i].Emblem = 490706340 // Linglong VIT
				} else if isUnique {
					sockets[i].Emblem = 2500039
				} else {
					sockets[i].Emblem = 2500026
				}
			case "buf_spr":
				if isLinglong {
					sockets[i].Emblem = 490706341 // Linglong SPR
				} else if isUnique {
					sockets[i].Emblem = 2500042
				} else {
					sockets[i].Emblem = 2500029
				}
			case "mag_pct", "mag_indep", "buf_int":
				if isLinglong {
					sockets[i].Emblem = 490706339 // Linglong INT
				} else if isUnique {
					sockets[i].Emblem = 2500036
				} else {
					sockets[i].Emblem = 2500023
				}
			default:
				if isLinglong {
					sockets[i].Emblem = 490706338 // Linglong STR
				} else if isUnique {
					sockets[i].Emblem = 2500033
				} else {
					sockets[i].Emblem = 2500020
				}
			}
		case protocol.EmblemColorYellow:
			if statKind == "phys_pct" || statKind == "phys_indep" {
				if isLinglong {
					sockets[i].Emblem = 490706346 // Linglong Atk Speed
				} else if isUnique {
					sockets[i].Emblem = 2510046
				} else {
					sockets[i].Emblem = 2510031
				}
			} else {
				if isLinglong {
					sockets[i].Emblem = 490706343 // Linglong Cast Speed
				} else if isUnique {
					sockets[i].Emblem = 2510037
				} else {
					sockets[i].Emblem = 2510022
				}
			}
		case protocol.EmblemColorGreen:
			if isBuf {
				if isLinglong {
					sockets[i].Emblem = 490706349 // Linglong HP MAX
				} else if isUnique {
					sockets[i].Emblem = 2520040
				} else {
					sockets[i].Emblem = 2520025
				}
			} else if isMag {
				if isLinglong {
					sockets[i].Emblem = 490706369 // Linglong INT + Mag Crit
				} else if isUnique {
					sockets[i].Emblem = 2550091
				} else {
					sockets[i].Emblem = 2520028
				}
			} else {
				if isLinglong {
					sockets[i].Emblem = 490706368 // Linglong STR + Phys Crit
				} else if isUnique {
					sockets[i].Emblem = 2550088
				} else {
					sockets[i].Emblem = 2520022
				}
			}
		case protocol.EmblemColorBlue:
			if isLinglong {
				switch statKind {
				case "phys_pct":
					sockets[i].Emblem = 490706358 // Linglong Phys Atk
				case "mag_pct":
					sockets[i].Emblem = 490706359 // Linglong Mag Atk
				case "phys_indep", "mag_indep":
					sockets[i].Emblem = 490706360 // Linglong Indep Atk
				default:
					sockets[i].Emblem = 490706354 // Linglong Move Speed
				}
			} else if blueIdx%2 == 0 {
				sockets[i].Emblem = 2530040 // Move Speed
			} else {
				sockets[i].Emblem = 2530037 // Hit Rate
			}
			blueIdx++
		case protocol.EmblemColorMulti:
			switch statKind {
			case "buf_vit":
				if isLinglong {
					sockets[i].Emblem = 490706340
				} else {
					sockets[i].Emblem = 2500039
				}
			case "buf_spr":
				if isLinglong {
					sockets[i].Emblem = 490706341
				} else {
					sockets[i].Emblem = 2500042
				}
			case "buf_int":
				if isLinglong {
					sockets[i].Emblem = 490706339
				} else {
					sockets[i].Emblem = 2500036
				}
			case "mag_pct", "mag_indep":
				if isLinglong {
					sockets[i].Emblem = 490706339
				} else {
					sockets[i].Emblem = 2550091
				}
			default:
				if isLinglong {
					sockets[i].Emblem = 490706338
				} else {
					sockets[i].Emblem = 2550088
				}
			}
		case protocol.EmblemColorPlatinum:
			sockets[i].Emblem = 0
		}
	}
	return sockets
}

var aiVerifiedCreatures = []uint32{500990711, 500990607} // 黎明赛丽亚 / 纯白蝴蝶公主

// computeAIAdventurerFame computes Adventurer Fame using the exact CNFameSystem
// implementation in internal/inventory/fame.go so AI fame matches real players.
func computeAIAdventurerFame(eqCat *inventory.EquipmentCatalog, worn []protocol.ActorWornUS224, equippedRunes []uint32, level byte) uint32 {
	if eqCat == nil {
		return 0
	}
	bag := inventory.Bag{Version: "ordinary-bag-v1"}
	for _, w := range worn {
		if w.Template == 0 {
			continue
		}
		if w.Avatar || w.Slot < 12 {
			emb := w.EmblemSockets
			bag.WornAvatars = append(bag.WornAvatars, inventory.BagEquipment{
				Slot:          w.Slot,
				Template:      w.Template,
				Durability:    w.Durability,
				Upgrade:       w.Upgrade,
				EmblemSockets: &emb,
			})
			continue
		}
		bag.Worn = append(bag.Worn, inventory.BagEquipment{
			Slot:            w.Slot,
			Template:        w.Template,
			Durability:      w.Durability,
			Upgrade:         w.Upgrade,
			SeparateUpgrade: w.SeparateUpgrade,
			CreatureID:      w.CreatureID,
			EnchantCard:     w.EnchantCard,
			EnchantUpgrade:  w.EnchantUpgrade,
			AmplifyType:     w.AmplifyType,
			AmplifyValue:    w.AmplifyValue,
			RuneSockets:     w.RuneSockets,
			FlagGems:        w.FlagGems,
		})
	}
	for i, rid := range equippedRunes {
		if rid == 0 || i >= 9 {
			continue
		}
		bag.Runes = append(bag.Runes, inventory.BagItem{
			Slot:     inventory.EquippedRuneStart + uint16(i),
			Template: rid,
			Amount:   1,
		})
	}
	return eqCat.BagAdventurerFameAtLevel(bag, int32(level))
}

func buildCompleteAILoadout(prof, adv, level byte, rng *rand.Rand) ([]protocol.Equipment, []protocol.ActorWornUS224, []uint32, uint32) {
	cat := loadAILoadoutCatalog()
	if cat == nil {
		return nil, nil, nil, 0
	}

	var basicEq []protocol.Equipment
	var worn []protocol.ActorWornUS224
	usedSlots := make(map[uint16]bool, 32)
	addBasic := func(slot byte, tmpl uint32) {
		if tmpl == 0 {
			return
		}
		basicEq = append(basicEq, protocol.Equipment{Slot: slot, Item: tmpl})
	}
	addWorn := func(w protocol.ActorWornUS224) {
		if w.Template == 0 || usedSlots[w.Slot] {
			return
		}
		usedSlots[w.Slot] = true
		worn = append(worn, w)
	}

	profile := getAISubclassProfile(prof, adv)

	// Endgame build tier for Lv.100 AIs:
	//   0 (30%): Standard Lv.100 Epic graduate (~10,800-12,400 fame)
	//   1 (45%): Mythic main + amp 10/11 (~13,400-15,000 fame)
	//   2 (25%): Mythic top whale + amp 11/12 (~15,000-16,600 fame)
	gearTier := 0
	if level >= 100 {
		if rng == nil {
			gearTier = 1
		} else {
			r := rng.Intn(100)
			if r >= 75 {
				gearTier = 2
			} else if r >= 30 {
				gearTier = 1
			}
		}
	}

	// 1. Avatars (all 11 slots 0..10: ~55% full set + aura/weapon, ~45% random mix across slots)
	if avProf, ok := cat.Avatars[strconv.Itoa(int(prof))]; ok {
		useSet := len(avProf.Sets) > 0 && (rng == nil || rng.Intn(100) < 55)
		chosen := make(map[uint16]uint32, 11)
		if useSet {
			setIdx := 0
			if rng != nil {
				setIdx = rng.Intn(len(avProf.Sets))
			}
			for sKey, aid := range avProf.Sets[setIdx] {
				if sl, err := strconv.Atoi(sKey); err == nil && sl >= 0 && sl <= 10 && aid != 0 {
					chosen[uint16(sl)] = aid
				}
			}
		}
		for sl := uint16(0); sl <= 10; sl++ {
			if chosen[sl] != 0 {
				continue
			}
			if pool := avProf.Singles[strconv.Itoa(int(sl))]; len(pool) > 0 {
				idx := 0
				if rng != nil {
					idx = rng.Intn(len(pool))
				}
				chosen[sl] = pool[idx]
			}
		}
		if level >= 95 {
			if gearTier >= 2 && len(aiTopAuras) > 0 {
				idx := 0
				if rng != nil {
					idx = rng.Intn(len(aiTopAuras))
				}
				chosen[9] = aiTopAuras[idx]
			} else if len(aiHighAuras) > 0 {
				idx := 0
				if rng != nil {
					idx = rng.Intn(len(aiHighAuras))
				}
				chosen[9] = aiHighAuras[idx]
			}
		}
		for sl := uint16(0); sl <= 10; sl++ {
			tmpl := chosen[sl]
			if tmpl == 0 {
				continue
			}
			addBasic(byte(sl), tmpl)
			addWorn(protocol.ActorWornUS224{
				Slot:          sl,
				Template:      tmpl,
				Durability:    35,
				Avatar:        true,
				EmblemSockets: aiAvatarEmblemSockets(sl, tmpl, profile.StatKind, level),
			})
		}
	}

	// 2. Weapon (slot 12) matching profession + advancement weapon mastery
	var wepPool []aiCatalogItem
	if len(profile.WeaponSubtypes) > 0 {
		startSub := 0
		if rng != nil {
			startSub = rng.Intn(len(profile.WeaponSubtypes))
		}
		for i := 0; i < len(profile.WeaponSubtypes); i++ {
			sub := profile.WeaponSubtypes[(startSub+i)%len(profile.WeaponSubtypes)]
			if cand := cat.Weapons[fmt.Sprintf("%d:%s", prof, sub)]; len(cand) > 0 {
				wepPool = append(wepPool, cand...)
				if len(wepPool) >= 5 {
					break
				}
			}
		}
	}
	var wepRarity byte
	if wep, ok := pickNearLevelItem(wepPool, level, rng); ok {
		wepRarity = wep.Rarity
		upg := byte(12)
		if rng != nil {
			if level >= 100 {
				switch gearTier {
				case 2:
					upg = byte(12 + rng.Intn(2)) // +12..+13
				case 1:
					upg = 12
				default:
					upg = byte(11 + rng.Intn(2)) // +11..+12
				}
			} else if level >= 90 {
				upg = byte(11 + rng.Intn(3)) // +11..+13
			} else if level >= 60 {
				upg = byte(7 + rng.Intn(6)) // +7..+12
			} else {
				upg = byte(4 + rng.Intn(7)) // +4..+10
			}
		}
		ampType, ampVal := aiRollAmplifyTier(profile.StatKind, 12, wep.MinLevel, wep.Rarity, upg, level, gearTier, rng)
		sepUpg := aiSeparateUpgradeForWeapon(profile.StatKind, level, rng)
		encCard, encUpg := aiEnchantCardForSlotEx(profile.StatKind, 12, level, gearTier)
		addBasic(12, wep.ID)
		addWorn(protocol.ActorWornUS224{
			Slot:            12,
			Template:        wep.ID,
			Durability:      aiItemDurability(wep),
			Upgrade:         upg,
			SeparateUpgrade: sepUpg,
			EnchantCard:     encCard,
			EnchantUpgrade:  encUpg,
			AmplifyType:     ampType,
			AmplifyValue:    ampVal,
			MagicSeal:       aiRollMagicSeal(wep.ID, rng),
		})
	}

	// 3. Clean Title (slot 13): Lv.95+ always wear clean high-fame title + title enchant
	if level >= 95 && len(aiHighTitles) > 0 {
		var tid uint32
		if gearTier >= 2 {
			idx := 0
			if rng != nil {
				idx = rng.Intn(4)
			}
			tid = aiHighTitles[idx] // Platinum 783 fame
		} else {
			idx := 0
			if rng != nil {
				idx = rng.Intn(len(aiHighTitles))
			}
			tid = aiHighTitles[idx]
		}
		tEncCard, tEncUpg := aiEnchantCardForSlotEx(profile.StatKind, 13, level, gearTier)
		addBasic(13, tid)
		addWorn(protocol.ActorWornUS224{
			Slot:           13,
			Template:       tid,
			Durability:     35,
			EnchantCard:    tEncCard,
			EnchantUpgrade: tEncUpg,
		})
	} else if len(cat.Titles) > 0 && (rng == nil || rng.Intn(3) != 0) {
		idx := 0
		if rng != nil {
			idx = rng.Intn(len(cat.Titles))
		}
		tid := cat.Titles[idx]
		tEncCard, tEncUpg := aiEnchantCardForSlotEx(profile.StatKind, 13, level, gearTier)
		addBasic(13, tid)
		addWorn(protocol.ActorWornUS224{
			Slot:           13,
			Template:       tid,
			Durability:     35,
			EnchantCard:    tEncCard,
			EnchantUpgrade: tEncUpg,
		})
	}

	rollUpgrade := func(slot uint16) byte {
		if rng == nil {
			return 10
		}
		if level >= 100 {
			switch gearTier {
			case 2:
				return byte(11 + rng.Intn(2)) // +11..+12
			case 1:
				return byte(10 + rng.Intn(2)) // +10..+11
			default:
				return byte(8 + rng.Intn(3)) // +8..+10
			}
		}
		if level >= 90 {
			if slot == 25 || rng.Intn(3) != 0 {
				return byte(8 + rng.Intn(5)) // +8..+12
			}
			return byte(7 + rng.Intn(5)) // +7..+11
		}
		if level >= 80 {
			return byte(7 + rng.Intn(5)) // +7..+11
		}
		if rng.Intn(2) == 0 {
			return byte(4 + rng.Intn(7))
		}
		return 0
	}

	makeCombatWorn := func(slot uint16, it aiCatalogItem) protocol.ActorWornUS224 {
		upg := rollUpgrade(slot)
		ampType, ampVal := aiRollAmplifyTier(profile.StatKind, slot, it.MinLevel, it.Rarity, upg, level, gearTier, rng)
		encCard, encUpg := aiEnchantCardForSlotEx(profile.StatKind, slot, level, gearTier)
		return protocol.ActorWornUS224{
			Slot:           slot,
			Template:       it.ID,
			Durability:     aiItemDurability(it),
			Upgrade:        upg,
			EnchantCard:    encCard,
			EnchantUpgrade: encUpg,
			AmplifyType:    ampType,
			AmplifyValue:   ampVal,
			MagicSeal:      aiRollMagicSeal(it.ID, rng),
		}
	}

	// Optional Mythic (max 1 piece per Lv.100 Tier 1/2 AI: Coat 14, Bracelet 20, or Earring 25).
	if level >= 100 && gearTier >= 1 {
		mythicSlots := []uint16{14, 20, 25}
		mIdx := 1
		if rng != nil {
			mIdx = rng.Intn(len(mythicSlots))
		}
		mSlot := mythicSlots[mIdx]
		var mPool []uint32
		switch mSlot {
		case 14:
			mPool = aiMythicCoatsByArmor[profile.ArmorType]
		case 20:
			mPool = aiMythicWrists
		case 25:
			mPool = aiMythicEarrings
		}
		if len(mPool) > 0 {
			pIdx := 0
			if rng != nil {
				pIdx = rng.Intn(len(mPool))
			}
			mItem := aiCatalogItem{
				ID:         mPool[pIdx],
				MinLevel:   105,
				Rarity:     7,
				Durability: 35,
			}
			addWorn(makeCombatWorn(mSlot, mItem))
		}
	}

	// 4. Armor (slots 14..18): ~60% complete 5-piece set matching ArmorType, ~40% random ArmorType pieces
	armorWearSet := rng == nil || rng.Intn(100) < 60
	if armorWearSet {
		if aset, ok := pickNearLevelSet(cat.ArmorSets[profile.ArmorType], level, rng); ok {
			for s := uint16(14); s <= 18; s++ {
				if it, exists := aset.Slots[strconv.Itoa(int(s))]; exists {
					addWorn(makeCombatWorn(s, it))
				}
			}
		}
	}
	if armorSingles := cat.ArmorSingles[profile.ArmorType]; armorSingles != nil {
		for s := uint16(14); s <= 18; s++ {
			if usedSlots[s] {
				continue
			}
			if it, ok := pickNearLevelItem(armorSingles[strconv.Itoa(int(s))], level, rng); ok {
				addWorn(makeCombatWorn(s, it))
			}
		}
	}

	// 5. Accessories (slots 19..21): ~60% 3-piece set, ~40% random near-level
	if rng == nil || rng.Intn(100) < 60 {
		if accSet, ok := pickNearLevelSet(cat.AccSets, level, rng); ok {
			for s := uint16(19); s <= 21; s++ {
				if it, exists := accSet.Slots[strconv.Itoa(int(s))]; exists {
					addWorn(makeCombatWorn(s, it))
				}
			}
		}
	}
	for s := uint16(19); s <= 21; s++ {
		if usedSlots[s] {
			continue
		}
		if it, ok := pickNearLevelItem(cat.AccSingles[strconv.Itoa(int(s))], level, rng); ok {
			addWorn(makeCombatWorn(s, it))
		}
	}

	// 6. Special Equipment (22 Support >= Lv60, 23 Magic Stone >= Lv65, 25 Earring >= Lv90)
	if level >= 90 && (rng == nil || rng.Intn(100) < 60) {
		if spSet, ok := pickNearLevelSet(cat.SpecialSets, level, rng); ok {
			for _, s := range []uint16{22, 23, 25} {
				if it, exists := spSet.Slots[strconv.Itoa(int(s))]; exists {
					addWorn(makeCombatWorn(s, it))
				}
			}
		}
	}
	for _, s := range []uint16{22, 23, 25} {
		if usedSlots[s] {
			continue
		}
		if (s == 22 && level < 60) || (s == 23 && level < 65) || (s == 25 && level < 90) {
			continue
		}
		if it, ok := pickNearLevelItem(cat.SpecialSingles[strconv.Itoa(int(s))], level, rng); ok {
			addWorn(makeCombatWorn(s, it))
		}
	}

	// 6b. Creature (slot 26) & Red/Blue/Green Artifacts (slots 27..29) for Lv.50+
	if level >= 50 {
		cid := aiVerifiedCreatures[0]
		if rng != nil {
			cid = aiVerifiedCreatures[rng.Intn(len(aiVerifiedCreatures))]
		}
		cEncCard, cEncUpg := aiEnchantCardForSlotEx(profile.StatKind, 26, level, gearTier)
		addBasic(26, cid)
		addWorn(protocol.ActorWornUS224{
			Slot:           26,
			Template:       cid,
			Durability:     35,
			CreatureID:     0,
			EnchantCard:    cEncCard,
			EnchantUpgrade: cEncUpg,
		})
		addWorn(protocol.ActorWornUS224{Slot: 27, Template: 63526, Durability: 35})     // Red artifact (tail_carbuncle)
		addWorn(protocol.ActorWornUS224{Slot: 28, Template: 64019, Durability: 35})     // Blue artifact (tooth_barghest)
		addWorn(protocol.ActorWornUS224{Slot: 29, Template: 500970002, Durability: 35}) // Green artifact (apostle, +3% Crit)
	}

	// 7. Guild Insignia (slot 31) + 4 Guild Gems matching subclass stat type
	insWorn := pickAIInsignia(profile, level, rng)
	addWorn(insWorn)

	// 8. Talismans (slots 33..35) + 9 Color-Matched Runes matching profession + advancement
	talWorn, equippedRunes := pickAITalismansAndRunes(cat, prof, adv, level, rng)
	for _, tw := range talWorn {
		addWorn(tw)
	}

	sort.Slice(worn, func(i, j int) bool {
		return worn[i].Slot < worn[j].Slot
	})

	// Fallback Fame when no EquipmentCatalog is available (overridden by computeAIAdventurerFame in townAIManager).
	fame := uint32(int(level)*110 + 1200 + int(wepRarity)*350 + len(talWorn)*650 + len(equippedRunes)*95)
	if rng != nil {
		fame += uint32(rng.Intn(2200))
	}
	return basicEq, worn, equippedRunes, fame
}

func pickAIInsignia(profile aiSubclassProfile, level byte, rng *rand.Rand) protocol.ActorWornUS224 {
	legendary := level >= 75 || (rng != nil && rng.Intn(3) == 0)
	var tmpl uint32
	switch profile.StatKind {
	case "mag_pct":
		if legendary {
			tmpl = 100380059 // 魔攻+魔法攻击力百分比
		} else {
			tmpl = 100380046
		}
	case "phys_indep":
		if legendary {
			tmpl = 100380060 // 物理独立
		} else {
			tmpl = 100380047
		}
	case "mag_indep":
		if legendary {
			tmpl = 100380061 // 魔法独立
		} else {
			tmpl = 100380048
		}
	case "buf_vit":
		if legendary {
			tmpl = 100380051 // 体力/物防
		} else {
			tmpl = 100380038
		}
	case "buf_spr":
		if legendary {
			tmpl = 100380054 // 精神/双防
		} else {
			tmpl = 100380041
		}
	case "buf_int":
		if legendary {
			tmpl = 100380052 // 智力/魔攻
		} else {
			tmpl = 100380039
		}
	default: // phys_pct
		if legendary {
			tmpl = 100380058
		} else {
			tmpl = 100380045
		}
	}

	// Unique FlagGems end in 3 (900xx3); Rare end in 2 (900xx2).
	gemTier := uint32(2)
	if level >= 70 {
		gemTier = 3
	}
	eleIdx := uint32(0)
	if rng != nil {
		eleIdx = uint32(rng.Intn(4)) // 7=fire, 8=water, 9=dark, 10=light
	}
	eleGem := 90000 + (7+eleIdx)*10 + gemTier

	var gems [protocol.FlagGemSocketCount]uint32
	switch profile.StatKind {
	case "mag_pct", "mag_indep":
		gems = [protocol.FlagGemSocketCount]uint32{
			90060 + gemTier, // Mag Crit
			90040 + gemTier, // Cast Speed
			90030 + gemTier, // Move Speed
			eleGem,          // Elemental Damage
		}
	case "buf_vit", "buf_spr", "buf_int":
		gems = [protocol.FlagGemSocketCount]uint32{
			90030 + gemTier, // Move Speed
			90040 + gemTier, // Cast Speed
			90000 + gemTier, // Phys Def
			90010 + gemTier, // Mag Def
		}
	default:
		gems = [protocol.FlagGemSocketCount]uint32{
			90050 + gemTier, // Phys Crit
			90020 + gemTier, // Atk Speed
			90030 + gemTier, // Move Speed
			eleGem,          // Elemental Damage
		}
	}

	upg := byte(5)
	if rng != nil {
		if level >= 90 {
			upg = byte(6 + rng.Intn(3)) // +6..+8
		} else {
			upg = byte(3 + rng.Intn(5)) // +3..+7
		}
	}
	return protocol.ActorWornUS224{
		Slot:       31,
		Template:   tmpl,
		Durability: 35,
		Upgrade:    upg,
		FlagGems:   gems,
	}
}

func resolveRuneSystemKey(prof, adv byte) string {
	if prof == 9 || prof == 10 {
		return fmt.Sprintf("%d:0", prof)
	}
	if adv == 0 {
		return fmt.Sprintf("%d:1", prof)
	}
	return fmt.Sprintf("%d:%d", prof, adv)
}

func pickAITalismansAndRunes(cat *aiLoadoutCatalog, prof, adv, level byte, rng *rand.Rand) ([]protocol.ActorWornUS224, []uint32) {
	if cat == nil {
		return nil, nil
	}
	key := resolveRuneSystemKey(prof, adv)
	talPool, tok := cat.Talismans[key]
	if !tok {
		key = fmt.Sprintf("%d:1", prof)
		talPool, tok = cat.Talismans[key]
		if !tok {
			return nil, nil
		}
	}

	// Build candidate talisman list in tier preference order for the AI's level
	var candidates []uint32
	appendUnique := func(src []uint32) {
		for _, id := range src {
			seen := false
			for _, existing := range candidates {
				if existing == id {
					seen = true
					break
				}
			}
			if !seen && id != 0 {
				candidates = append(candidates, id)
			}
		}
	}
	if level >= 95 {
		appendUnique(talPool.U100)
		appendUnique(talPool.U95)
		appendUnique(talPool.R100)
		appendUnique(talPool.R95)
	} else if level >= 70 {
		appendUnique(talPool.U95)
		appendUnique(talPool.R100)
		appendUnique(talPool.U100)
		appendUnique(talPool.R95)
	} else {
		appendUnique(talPool.R95)
		appendUnique(talPool.R100)
		appendUnique(talPool.U95)
		appendUnique(talPool.U100)
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	// Shuffle within small tier slices when rng != nil while keeping tier preference
	talCount := 3
	if len(candidates) < 3 {
		talCount = len(candidates)
	}
	pickedTals := make([]uint32, 0, talCount)
	avail := append([]uint32(nil), candidates...)
	for len(pickedTals) < talCount && len(avail) > 0 {
		topSpan := len(avail)
		if topSpan > 7 {
			topSpan = 7
		}
		idx := 0
		if rng != nil {
			idx = rng.Intn(topSpan)
		}
		pickedTals = append(pickedTals, avail[idx])
		avail = append(avail[:idx], avail[idx+1:]...)
	}

	// Color enum verified from DFO_unpacked.exe (0x1453d8990):
	// 1=terracotta (Purple), 2=circlemage (Green), 3=guardians (Blue),
	// 4=antiquitylibrary (Yellow), 5=secondpact (Red).
	socketPresets := [][3]byte{
		{1, 3, 5}, // Purple + Blue + Red (classic meta)
		{1, 2, 5}, // Purple + Green + Red
		{1, 3, 4}, // Purple + Blue + Yellow
		{1, 2, 3}, // Purple + Green + Blue
		{2, 3, 5}, // Green + Blue + Red
	}

	runeBuckets := cat.Runes[key]
	pickRuneForColor := func(color byte) uint32 {
		cKey := strconv.Itoa(int(color))
		var pools []map[string][]uint32
		if level >= 85 {
			pools = []map[string][]uint32{runeBuckets.U, runeBuckets.R, runeBuckets.UC}
		} else if level >= 60 {
			pools = []map[string][]uint32{runeBuckets.R, runeBuckets.U, runeBuckets.UC}
		} else {
			pools = []map[string][]uint32{runeBuckets.UC, runeBuckets.R, runeBuckets.U}
		}
		for _, p := range pools {
			if ids := p[cKey]; len(ids) > 0 {
				if rng == nil {
					return ids[0]
				}
				return ids[rng.Intn(len(ids))]
			}
		}
		return 0
	}

	var availColors []byte
	for c := byte(1); c <= 5; c++ {
		if pickRuneForColor(c) != 0 {
			availColors = append(availColors, c)
		}
	}
	var validPresets [][3]byte
	for _, p := range socketPresets {
		if pickRuneForColor(p[0]) != 0 && pickRuneForColor(p[1]) != 0 && pickRuneForColor(p[2]) != 0 {
			validPresets = append(validPresets, p)
		}
	}
	if len(validPresets) == 0 && len(availColors) > 0 {
		validPresets = append(validPresets, [3]byte{
			availColors[0],
			availColors[1%len(availColors)],
			availColors[2%len(availColors)],
		})
	}
	if len(validPresets) == 0 {
		return nil, nil
	}

	talWorn := make([]protocol.ActorWornUS224, 0, len(pickedTals))
	runes := make([]uint32, 0, len(pickedTals)*3)
	for i, tid := range pickedTals {
		preset := validPresets[i%len(validPresets)]
		if rng != nil {
			preset = validPresets[rng.Intn(len(validPresets))]
		}
		r0 := pickRuneForColor(preset[0])
		r1 := pickRuneForColor(preset[1])
		r2 := pickRuneForColor(preset[2])
		talWorn = append(talWorn, protocol.ActorWornUS224{
			Slot:        uint16(33 + i),
			Template:    tid,
			Durability:  35,
			RuneSockets: preset,
		})
		if r0 != 0 && r1 != 0 && r2 != 0 {
			runes = append(runes, r0, r1, r2)
		}
	}
	return talWorn, runes
}
