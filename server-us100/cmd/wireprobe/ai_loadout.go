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

	"dfolan/internal/game/protocol"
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
	var near, fallback []aiCatalogItem
	minNear := byte(1)
	if level > 15 {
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
	// Prefer higher rarities when level >= 60
	if level >= 60 {
		var high []aiCatalogItem
		for _, it := range cands {
			if it.Rarity == 4 || it.Rarity == 6 || it.Rarity == 3 {
				high = append(high, it)
			}
		}
		if len(high) > 0 {
			cands = high
		}
	}
	if rng == nil {
		return cands[len(cands)-1], true
	}
	return cands[rng.Intn(len(cands))], true
}

func pickNearLevelSet(sets []aiCatalogSet, level byte, rng *rand.Rand) (aiCatalogSet, bool) {
	if len(sets) == 0 {
		return aiCatalogSet{}, false
	}
	var near, fallback []aiCatalogSet
	minNear := byte(1)
	if level > 18 {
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
		var high []aiCatalogSet
		for _, s := range cands {
			if s.Rarity == 4 || s.Rarity == 6 || s.Rarity == 3 {
				high = append(high, s)
			}
		}
		if len(high) > 0 {
			cands = high
		}
	}
	if rng == nil {
		return cands[len(cands)-1], true
	}
	return cands[rng.Intn(len(cands))], true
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
		for sl := uint16(0); sl <= 10; sl++ {
			tmpl := chosen[sl]
			if tmpl == 0 {
				continue
			}
			addBasic(byte(sl), tmpl)
			addWorn(protocol.ActorWornUS224{
				Slot:       sl,
				Template:   tmpl,
				Durability: 35,
				Avatar:     true,
			})
		}
	}

	profile := getAISubclassProfile(prof, adv)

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
		upg := byte(7)
		if rng != nil {
			if level >= 90 {
				upg = byte(10 + rng.Intn(4)) // +10..+13
			} else if level >= 60 {
				upg = byte(7 + rng.Intn(6)) // +7..+12
			} else {
				upg = byte(4 + rng.Intn(7)) // +4..+10
			}
		}
		addBasic(12, wep.ID)
		addWorn(protocol.ActorWornUS224{
			Slot:       12,
			Template:   wep.ID,
			Durability: aiItemDurability(wep),
			Upgrade:    upg,
		})
	}

	// 3. Clean Title (slot 13, ~65% wear rate, zero oversized cutin titles)
	if len(cat.Titles) > 0 && (rng == nil || rng.Intn(3) != 0) {
		idx := 0
		if rng != nil {
			idx = rng.Intn(len(cat.Titles))
		}
		tid := cat.Titles[idx]
		addBasic(13, tid)
		addWorn(protocol.ActorWornUS224{
			Slot:       13,
			Template:   tid,
			Durability: 35,
		})
	}

	rollUpgrade := func(slot uint16) byte {
		if rng == nil {
			return 7
		}
		if level >= 85 {
			if slot == 25 || rng.Intn(2) == 0 {
				return byte(7 + rng.Intn(5)) // +7..+11
			}
			return byte(rng.Intn(8))
		}
		if rng.Intn(3) == 0 {
			return byte(3 + rng.Intn(7))
		}
		return 0
	}

	// 4. Armor (slots 14..18): ~60% complete 5-piece set matching ArmorType, ~40% random ArmorType pieces
	armorWearSet := rng == nil || rng.Intn(100) < 60
	if armorWearSet {
		if aset, ok := pickNearLevelSet(cat.ArmorSets[profile.ArmorType], level, rng); ok {
			for s := uint16(14); s <= 18; s++ {
				if it, exists := aset.Slots[strconv.Itoa(int(s))]; exists {
					addWorn(protocol.ActorWornUS224{
						Slot:       s,
						Template:   it.ID,
						Durability: aiItemDurability(it),
						Upgrade:    rollUpgrade(s),
					})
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
				addWorn(protocol.ActorWornUS224{
					Slot:       s,
					Template:   it.ID,
					Durability: aiItemDurability(it),
					Upgrade:    rollUpgrade(s),
				})
			}
		}
	}

	// 5. Accessories (slots 19..21): ~60% 3-piece set, ~40% random near-level
	if rng == nil || rng.Intn(100) < 60 {
		if accSet, ok := pickNearLevelSet(cat.AccSets, level, rng); ok {
			for s := uint16(19); s <= 21; s++ {
				if it, exists := accSet.Slots[strconv.Itoa(int(s))]; exists {
					addWorn(protocol.ActorWornUS224{
						Slot:       s,
						Template:   it.ID,
						Durability: aiItemDurability(it),
						Upgrade:    rollUpgrade(s),
					})
				}
			}
		}
	}
	for s := uint16(19); s <= 21; s++ {
		if usedSlots[s] {
			continue
		}
		if it, ok := pickNearLevelItem(cat.AccSingles[strconv.Itoa(int(s))], level, rng); ok {
			addWorn(protocol.ActorWornUS224{
				Slot:       s,
				Template:   it.ID,
				Durability: aiItemDurability(it),
				Upgrade:    rollUpgrade(s),
			})
		}
	}

	// 6. Special Equipment (22 Support >= Lv60, 23 Magic Stone >= Lv65, 25 Earring >= Lv90)
	if level >= 90 && (rng == nil || rng.Intn(100) < 60) {
		if spSet, ok := pickNearLevelSet(cat.SpecialSets, level, rng); ok {
			for _, s := range []uint16{22, 23, 25} {
				if it, exists := spSet.Slots[strconv.Itoa(int(s))]; exists {
					addWorn(protocol.ActorWornUS224{
						Slot:       s,
						Template:   it.ID,
						Durability: aiItemDurability(it),
						Upgrade:    rollUpgrade(s),
					})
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
			addWorn(protocol.ActorWornUS224{
				Slot:       s,
				Template:   it.ID,
				Durability: aiItemDurability(it),
				Upgrade:    rollUpgrade(s),
			})
		}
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

	// Derive coherent Fame from level, rarity, upgrades, insignia, talismans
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
