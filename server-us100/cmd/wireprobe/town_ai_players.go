package main

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
)

const (
	townAIActorBase      uint16 = 20001
	townAIDefaultAreaPop        = 5
)

type aiAvatarSet struct {
	Hair  []uint32
	Coat  []uint32
	Pants []uint32
	Shoes []uint32
	Belt  []uint32
}

// PVF/SQLite-verified wardrobe sets (visual=1, non-clone) mapped cleanly to
// exact US100 worn avatar slots: 1=hair, 3=coat, 4=pants, 5=shoes, 7=belt.
var aiWardrobeByProf = map[byte]aiAvatarSet{
	0: {
		Hair:  []uint32{39400, 39401, 39402, 39403},
		Coat:  []uint32{40600, 40601, 40602, 40603},
		Pants: []uint32{41000, 41001, 41002, 41003},
		Shoes: []uint32{41800, 41801, 41802, 41803},
		Belt:  []uint32{41400, 41401, 41402, 41403},
	},
	1: {
		Hair:  []uint32{43400, 43401, 43402, 43403},
		Coat:  []uint32{44600, 44601, 44602, 44603},
		Pants: []uint32{45000, 45001, 45002, 45003},
		Shoes: []uint32{45800, 45801, 45802, 45803},
		Belt:  []uint32{45400, 45401, 45402, 45403},
	},
	2: {
		Hair:  []uint32{47400, 47401, 47402, 47403},
		Coat:  []uint32{48600, 48601, 48602, 48603},
		Pants: []uint32{49000, 49001, 49002, 49003},
		Shoes: []uint32{49800, 49801, 49802, 49803},
		Belt:  []uint32{49400, 49401, 49402, 49403},
	},
	3: {
		Hair:  []uint32{51400, 51401, 51402, 51403},
		Coat:  []uint32{52600, 52601, 52602, 52603},
		Pants: []uint32{53000, 53001, 53002, 53003},
		Shoes: []uint32{53800, 53801, 53802, 53803},
		Belt:  []uint32{53400, 53401, 53402, 53403},
	},
	4: {
		Hair:  []uint32{55400, 55401, 55402, 55403},
		Coat:  []uint32{56600, 56601, 56602, 56603},
		Pants: []uint32{57000, 57001, 57002, 57003},
		Shoes: []uint32{57800, 57801, 57802, 57803},
		Belt:  []uint32{57400, 57401, 57402, 57403},
	},
	5: {
		Hair:  []uint32{1610000, 1610001, 1610002, 1610003},
		Coat:  []uint32{1640000, 1640001, 1640002, 1640003},
		Pants: []uint32{1650000, 1650001, 1650002, 1650003},
		Shoes: []uint32{1670000, 1670001, 1670002, 1670003},
		Belt:  []uint32{1660000, 1660001, 1660002, 1660003},
	},
	6: {
		Hair:  []uint32{1730000, 1730001, 1730002, 1730003},
		Coat:  []uint32{1760000, 1760001, 1760002, 1760003},
		Pants: []uint32{1770000, 1770001, 1770002, 1770003},
		Shoes: []uint32{1790000, 1790001, 1790002, 1790003},
		Belt:  []uint32{1780000, 1780001, 1780002, 1780003},
	},
	7: {
		Hair:  []uint32{29201, 1970001, 1970002, 1970003},
		Coat:  []uint32{29202, 2000001, 2000002, 2000003},
		Pants: []uint32{29203, 2010001, 2010002, 2010003},
		Shoes: []uint32{29204, 2030001, 2030002, 2030003},
		Belt:  []uint32{2020000, 2020001, 2020002, 2020003},
	},
	8: {
		Hair:  []uint32{2090000, 2090001, 2090002, 2090003},
		Coat:  []uint32{2120000, 2120001, 2120002, 2120003},
		Pants: []uint32{2130000, 2130001, 2130002, 2130003},
		Shoes: []uint32{2150000, 2150001, 2150002, 2150003},
		Belt:  []uint32{2140000, 2140001, 2140002, 2140003},
	},
	9: {
		Hair:  []uint32{39400, 39401, 39402, 39403},
		Coat:  []uint32{40600, 40601, 40602, 40603},
		Pants: []uint32{41000, 41001, 41002, 41003},
		Shoes: []uint32{41800, 41801, 41802, 41803},
		Belt:  []uint32{41400, 41401, 41402, 41403},
	},
	10: {
		Hair:  []uint32{51400, 51401, 51402, 51403},
		Coat:  []uint32{52600, 52601, 52602, 52603},
		Pants: []uint32{53000, 53001, 53002, 53003},
		Shoes: []uint32{53800, 53801, 53802, 53803},
		Belt:  []uint32{53400, 53401, 53402, 53403},
	},
	11: {
		Hair:  []uint32{2296026, 112560000, 112560001, 112560002},
		Coat:  []uint32{2290036, 112500000, 112500001, 112500003},
		Pants: []uint32{2291036, 112510000, 112510001},
		Shoes: []uint32{2294050, 112540000, 112540001, 112540002},
		Belt:  []uint32{2293038, 112530001, 112530002, 112530003},
	},
	12: {
		Hair:  []uint32{5310006, 5310014, 113560000, 113560001},
		Coat:  []uint32{5310000, 5310008, 113500000, 113500001},
		Pants: []uint32{5310001, 5310009, 113510000},
		Shoes: []uint32{5310004, 5310012, 113540000, 113540001},
		Belt:  []uint32{5310003, 5310011, 113530000, 113530001},
	},
	13: {
		Hair:  []uint32{5320000, 5320008, 114560000, 114560006},
		Coat:  []uint32{5320004, 5320012, 114500000, 114500006},
		Pants: []uint32{5320005, 5320013, 114510000},
		Shoes: []uint32{5320006, 5320014, 114540000, 114540006},
		Belt:  []uint32{5320007, 5320015, 114530006, 114530007},
	},
	14: {
		Hair:  []uint32{5330000, 5330008, 115560000, 115560001},
		Coat:  []uint32{5330004, 5330012, 115500000, 115500001},
		Pants: []uint32{5330005, 5330013, 115510000},
		Shoes: []uint32{5330006, 5330014, 115540000, 115540001},
		Belt:  []uint32{5330007, 5330015, 115530000, 115530001},
	},
	15: {
		Hair:  []uint32{5340000, 5340008, 116560000, 116560001},
		Coat:  []uint32{5340004, 5340012, 116500000, 116500001},
		Pants: []uint32{5340005, 5340013, 116510000},
		Shoes: []uint32{5340006, 5340014, 116540000, 116540001},
		Belt:  []uint32{5340007, 5340015, 116530000, 116530001},
	},
}

var aiFallbackWeaponsByProf = map[byte][]uint32{
	0:  {27002, 27004, 27005, 27006, 27008},
	1:  {29004, 29005, 29007, 29008, 29010},
	2:  {31003, 31005, 31006, 31007, 31009},
	3:  {33003, 33005, 33007, 33009, 33011},
	4:  {35004, 35006, 35008, 35010, 35012},
	5:  {31003, 31005, 31006, 31007, 31009},
	6:  {37005, 37008, 37011, 37014, 37017},
	7:  {29004, 29005, 29007, 29008, 29010},
	8:  {33003, 33005, 33007, 33009, 33011},
	9:  {27002, 27004, 27005, 27006, 27008},
	10: {33003, 33005, 33007, 33009, 33011},
	11: {27002, 27004, 27005, 27006, 27008},
	12: {27002, 27004, 27005, 27006, 27008},
	13: {114000020, 114000021, 114000022, 114000023, 114000024},
	14: {35004, 35006, 35008, 35010, 35012},
	15: {116000004, 116000005, 116000006, 116000007, 116000028},
}

// PVF-verified agile combat CAICharacter templates ([Master] PvP / auto / despair, each verified
// to have [attack damage rate] > 0, real [skill] entries, and low think/destination-change terms).
var aiCombatTemplatesByProf = map[byte][]uint32{
	0:  {1209, 1210, 1211, 1212},
	1:  {6208, 6209, 6210, 6211},
	2:  {11209, 11210, 11211, 11212},
	3:  {15129, 15130, 15131, 15132},
	4:  {21209, 21210, 21211, 21212},
	5:  {26209, 26210, 26211, 26212},
	6:  {31208, 31209, 31210, 31211},
	7:  {36208, 36209, 36210, 36211},
	8:  {41205, 41206, 41212, 41215, 41218},
	9:  {805, 902},
	10: {15806, 15903},
	11: {56208, 56209, 56210, 56211},
	12: {61202, 61205, 61208, 61211},
	13: {65125, 65126, 65803, 65804, 65001},
	14: {71202, 71205, 71208, 71211},
	15: {75002},
}

// pickAICombatTemplate aligns an AI character's combat template with its profession
// and advancement subclass, preferring Master PvP / agile AI scripts.
func pickAICombatTemplate(prof, adv byte, rng *rand.Rand) uint32 {
	pool := aiCombatTemplatesByProf[prof]
	if len(pool) == 0 {
		return 1209
	}
	if adv >= 1 && int(adv-1) < len(pool) && prof != 9 && prof != 10 && prof != 15 {
		if prof != 13 || adv <= 2 {
			return pool[adv-1]
		}
	}
	if rng == nil {
		return pool[0]
	}
	return pool[rng.Intn(len(pool))]
}

var aiTownTitleCandidates = []uint32{
	500330545, 500330546, 500330547, 500330548, 500330549,
	501330000, 501330009, 501330018, 501330027,
	26002, 26003, 26007, 26008, 26014,
}

func aiProfessionTag(prof byte) string {
	switch prof {
	case 0:
		return "[swordman]"
	case 1:
		return "[fighter]"
	case 2:
		return "[gunner]"
	case 3:
		return "[mage]"
	case 4:
		return "[priest]"
	case 5:
		return "[at gunner]"
	case 6:
		return "[thief]"
	case 7:
		return "[at fighter]"
	case 8:
		return "[at mage]"
	case 9:
		return "[demonic swordman]"
	case 10:
		return "[creator mage]"
	case 11:
		return "[at swordman]"
	case 12:
		return "[knight]"
	case 13:
		return "[demonic lancer]"
	case 14:
		return "[at priest]"
	case 15:
		return "[gun blader]"
	default:
		return "[swordman]"
	}
}

type aiWeaponCandidate struct {
	ID       uint32
	MinLevel byte
}

var aiInspectSlotTags = []struct {
	Slot     uint16
	Tag      string
	Fallback []uint32
}{
	{14, "[coat]", []uint32{10000, 10011, 10066, 10148, 100050881}},
	{15, "[shoulder]", []uint32{14000, 14011, 14065, 14800, 100150752}},
	{16, "[pants]", []uint32{12000, 12011, 12065, 12800, 100100782}},
	{17, "[shoes]", []uint32{18000, 18011, 18057, 18800, 100250744}},
	{18, "[waist]", []uint32{16000, 16011, 16056, 16800, 100200726}},
	{19, "[amulet]", []uint32{20000, 20017, 20072, 20148, 100301117}},
	{20, "[wrist]", []uint32{22000, 22016, 22059, 22070, 100312827}},
	{21, "[ring]", []uint32{24002, 24015, 24035, 24077, 100322706}},
	{22, "[support]", []uint32{100341663, 100343175, 100344903, 100345235, 500340002}},
	{23, "[magic stone]", []uint32{100350730, 100352106, 100353086, 100353396}},
	{25, "[earring]", []uint32{100390006, 100390026, 100390323}},
}

type townAIPlayer struct {
	ActorID     uint16
	Name        string
	Profession  byte
	Advancement byte
	Awakening   byte
	Level       byte
	Fame        uint32
	Equipment   []protocol.Equipment
	Worn        []protocol.ActorWornUS224
	AICTemplate uint32
	Town        uint32
	Area        uint32
	X           uint16
	Y           uint16
	TargetX     uint16
	TargetY     uint16
	Moving      bool
	MoveSpeed   uint16
	PauseUntil  int64
	Flags       [3]byte
	NextMoveAt  int64
}

type townAIManager struct {
	rng        *rand.Rand
	usedNames  map[string]bool
	byID       map[uint16]*townAIPlayer
	areaRoster map[uint64][]*townAIPlayer // aiAreaKey(town, area) -> roster
	nextActor  uint16
	weapons    map[byte][]aiWeaponCandidate
	gearBySlot map[uint16][]aiWeaponCandidate
	titles     []uint32
	profCat    catalog.Characters
}

func newTownAIManager(eqCat *inventory.EquipmentCatalog, profCat catalog.Characters, seed int64) *townAIManager {
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	m := &townAIManager{
		rng:        rand.New(rand.NewSource(seed)),
		usedNames:  make(map[string]bool),
		byID:       make(map[uint16]*townAIPlayer),
		areaRoster: make(map[uint64][]*townAIPlayer),
		nextActor:  townAIActorBase,
		weapons:    make(map[byte][]aiWeaponCandidate, 16),
		gearBySlot: make(map[uint16][]aiWeaponCandidate, len(aiInspectSlotTags)),
		profCat:    profCat,
	}
	m.initEquipmentPools(eqCat)
	return m
}

func (m *townAIManager) initEquipmentPools(eqCat *inventory.EquipmentCatalog) {
	slotByTag := make(map[string]uint16, len(aiInspectSlotTags))
	for _, spec := range aiInspectSlotTags {
		slotByTag[spec.Tag] = spec.Slot
	}
	if eqCat != nil {
		for _, row := range eqCat.Rows {
			if row.ID == 0 || len(row.Fields) == 0 {
				continue
			}
			lowerPath := strings.ToLower(row.Path)
			if strings.Contains(lowerPath, "dummy") || strings.Contains(lowerPath, "pvp") ||
				strings.Contains(lowerPath, "trial") || strings.Contains(lowerPath, "temp") ||
				strings.Contains(lowerPath, "jumping") || strings.Contains(lowerPath, "avatar") {
				continue
			}
			lv := byte(1)
			if v, ok := fieldInt(row.Fields, "[minimum level]"); ok && v > 0 && v <= 100 {
				lv = byte(v)
			}
			eqType := fieldText(row.Fields, "[equipment type]")
			if slot, ok := slotByTag[eqType]; ok {
				m.gearBySlot[slot] = append(m.gearBySlot[slot], aiWeaponCandidate{ID: row.ID, MinLevel: lv})
				continue
			}
			if eqType != "[weapon]" {
				continue
			}
			jobs := row.Fields["[usable job]"]
			if len(jobs) == 0 {
				continue
			}
			for prof := byte(0); prof <= 15; prof++ {
				tag := aiProfessionTag(prof)
				matches := false
				for _, tok := range jobs {
					if tok.Text == "[all]" || tok.Text == tag {
						matches = true
						break
					}
				}
				if matches {
					m.weapons[prof] = append(m.weapons[prof], aiWeaponCandidate{ID: row.ID, MinLevel: lv})
				}
			}
		}
		for prof := range m.weapons {
			sort.Slice(m.weapons[prof], func(i, j int) bool {
				return m.weapons[prof][i].ID < m.weapons[prof][j].ID
			})
		}
		for slot := range m.gearBySlot {
			sort.Slice(m.gearBySlot[slot], func(i, j int) bool {
				return m.gearBySlot[slot][i].ID < m.gearBySlot[slot][j].ID
			})
		}
		for _, tid := range aiTownTitleCandidates {
			if _, ok := eqCat.Durability(tid); ok {
				m.titles = append(m.titles, tid)
				continue
			}
			// RewardOnly/Title items may not be in DropPool; check via Durability or allow curated PVF IDs.
			m.titles = append(m.titles, tid)
		}
		return
	}
	m.titles = append(m.titles, aiTownTitleCandidates...)
}

func (m *townAIManager) pickSlotGear(slot uint16, level byte) uint32 {
	if pool := m.gearBySlot[slot]; len(pool) > 0 {
		eligible := make([]uint32, 0, len(pool))
		for _, cand := range pool {
			if cand.MinLevel <= level {
				eligible = append(eligible, cand.ID)
			}
		}
		if len(eligible) > 0 {
			return eligible[m.rng.Intn(len(eligible))]
		}
		return pool[m.rng.Intn(len(pool))].ID
	}
	for _, spec := range aiInspectSlotTags {
		if spec.Slot == slot && len(spec.Fallback) > 0 {
			return spec.Fallback[m.rng.Intn(len(spec.Fallback))]
		}
	}
	return 0
}

func (m *townAIManager) pickWeapon(prof byte, level byte) uint32 {
	pool := m.weapons[prof]
	if len(pool) > 0 {
		eligible := make([]uint32, 0, len(pool))
		for _, cand := range pool {
			if cand.MinLevel <= level {
				eligible = append(eligible, cand.ID)
			}
		}
		if len(eligible) > 0 {
			return eligible[m.rng.Intn(len(eligible))]
		}
		return pool[m.rng.Intn(len(pool))].ID
	}
	fb := aiFallbackWeaponsByProf[prof]
	if len(fb) == 0 {
		return 27002
	}
	return fb[m.rng.Intn(len(fb))]
}

func (m *townAIManager) pickAdvancement(prof byte, level byte) (byte, byte) {
	var awaken byte
	switch {
	case level >= 100:
		awaken = 3
	case level >= 75:
		awaken = 2
	case level >= 50:
		awaken = 1
	}
	if prof == 9 || prof == 10 || level < 15 {
		return 0, awaken
	}
	maxAdv := byte(4)
	return byte(1 + m.rng.Intn(int(maxAdv))), awaken
}

func (m *townAIManager) spawnRandomAI(town, area uint32, x, y uint16) *townAIPlayer {
	return m.spawnRandomAIWithLevelRange(town, area, x, y, 20, 100)
}

func (m *townAIManager) spawnRandomAIWithLevelRange(town, area uint32, x, y uint16, minLv, maxLv int) *townAIPlayer {
	if minLv < 1 {
		minLv = 1
	}
	if maxLv > 100 {
		maxLv = 100
	}
	if minLv > maxLv {
		maxLv = minLv
	}
	actorID := m.nextActor
	m.nextActor++
	if m.nextActor >= 29999 {
		m.nextActor = townAIActorBase
	}
	for actorID == 0 || actorID >= 65535 || m.byID[actorID] != nil {
		actorID++
	}
	prof := byte(m.rng.Intn(16))
	level := byte(minLv + m.rng.Intn(maxLv-minLv+1))
	adv, awaken := m.pickAdvancement(prof, level)
	name := randomAIPlayerName(m.rng, m.usedNames)

	var basicEq []protocol.Equipment
	var detailWorn []protocol.ActorWornUS224
	if av, ok := aiWardrobeByProf[prof]; ok {
		pickAv := func(slot byte, pool []uint32) {
			if len(pool) > 0 {
				tmpl := pool[m.rng.Intn(len(pool))]
				basicEq = append(basicEq, protocol.Equipment{Slot: slot, Item: tmpl})
				detailWorn = append(detailWorn, protocol.ActorWornUS224{
					Slot:       uint16(slot),
					Template:   tmpl,
					Durability: 35,
					Avatar:     true,
				})
			}
		}
		pickAv(1, av.Hair)
		pickAv(3, av.Coat)
		pickAv(4, av.Pants)
		pickAv(5, av.Shoes)
		pickAv(7, av.Belt)
	}
	if wep := m.pickWeapon(prof, level); wep != 0 {
		basicEq = append(basicEq, protocol.Equipment{Slot: 12, Item: wep})
		detailWorn = append(detailWorn, protocol.ActorWornUS224{
			Slot:       12,
			Template:   wep,
			Durability: 35,
			Upgrade:    byte(m.rng.Intn(13)),
		})
	}
	if len(m.titles) > 0 && m.rng.Intn(3) != 0 {
		tid := m.titles[m.rng.Intn(len(m.titles))]
		basicEq = append(basicEq, protocol.Equipment{Slot: 13, Item: tid})
		detailWorn = append(detailWorn, protocol.ActorWornUS224{
			Slot:       13,
			Template:   tid,
			Durability: 35,
		})
	}
	for _, spec := range aiInspectSlotTags {
		if (spec.Slot == 22 && level < 60) || (spec.Slot == 23 && level < 65) || (spec.Slot == 25 && level < 90) {
			continue
		}
		tmpl := m.pickSlotGear(spec.Slot, level)
		if tmpl == 0 {
			continue
		}
		var upg byte
		if spec.Slot == 25 {
			upg = byte(m.rng.Intn(12))
		} else if m.rng.Intn(3) == 0 {
			upg = byte(1 + m.rng.Intn(10))
		}
		detailWorn = append(detailWorn, protocol.ActorWornUS224{
			Slot:       spec.Slot,
			Template:   tmpl,
			Durability: 35,
			Upgrade:    upg,
		})
	}
	sort.Slice(detailWorn, func(i, j int) bool {
		return detailWorn[i].Slot < detailWorn[j].Slot
	})

	aicID := pickAICombatTemplate(prof, adv, m.rng)
	fame := uint32(int(level)*95 + 800 + m.rng.Intn(4200))
	moveSpeed := uint16(125 + m.rng.Intn(50))

	ai := &townAIPlayer{
		ActorID:     actorID,
		Name:        name,
		Profession:  prof,
		Advancement: adv,
		Awakening:   awaken,
		Level:       level,
		Fame:        fame,
		Equipment:   basicEq,
		Worn:        detailWorn,
		AICTemplate: aicID,
		Town:        town,
		Area:        area,
		X:           x,
		Y:           y,
		TargetX:     x,
		TargetY:     y,
		MoveSpeed:   moveSpeed,
		Flags:       [3]byte{0, 1, 1},
		NextMoveAt:  time.Now().UnixMilli() + int64(400+m.rng.Intn(1400)),
	}
	m.byID[actorID] = ai
	return ai
}

func (m *townAIManager) Lookup(actorID uint16) (*townAIPlayer, bool) {
	if m == nil {
		return nil, false
	}
	ai, ok := m.byID[actorID]
	return ai, ok && ai != nil
}

func (m *townAIManager) LookupByName(name string) (*townAIPlayer, bool) {
	if m == nil {
		return nil, false
	}
	needle := strings.TrimSpace(name)
	if needle == "" {
		return nil, false
	}
	for _, ai := range m.byID {
		if ai != nil && strings.EqualFold(ai.Name, needle) {
			return ai, true
		}
	}
	return nil, false
}

func aiAreaKey(town, area uint32) uint64 {
	return uint64(town)<<32 | uint64(area)
}

func clampPointToWalkable(walkable [][4]int32, x, y int32, rng *rand.Rand) (uint16, uint16) {
	if len(walkable) == 0 {
		if x < 60 {
			x = 60
		}
		if y < 60 {
			y = 60
		}
		return uint16(x), uint16(y)
	}
	bestRect := walkable[0]
	bestDist := int64(1 << 60)
	for _, r := range walkable {
		if r[2] <= 0 || r[3] <= 0 {
			continue
		}
		cx := int64(r[0]) + int64(r[2])/2
		cy := int64(r[1]) + int64(r[3])/2
		dx := int64(x) - cx
		dy := int64(y) - cy
		dist := dx*dx + dy*dy
		if dist < bestDist {
			bestDist = dist
			bestRect = r
		}
	}
	minX := bestRect[0] + 12
	maxX := bestRect[0] + bestRect[2] - 12
	if minX > maxX {
		minX = bestRect[0] + bestRect[2]/2
		maxX = minX
	}
	minY := bestRect[1] + 6
	maxY := bestRect[1] + bestRect[3] - 6
	if minY > maxY {
		minY = bestRect[1] + bestRect[3]/2
		maxY = minY
	}
	px := x
	if px < minX {
		px = minX
	} else if px > maxX {
		px = maxX
	}
	py := y
	if py < minY {
		py = minY
	} else if py > maxY {
		py = maxY
	}
	if rng != nil && maxX > minX && x == px {
		// Slight scatter if exact landing matched center
		span := maxX - minX
		if span > 120 {
			px = minX + rng.Int31n(span)
		}
	}
	if px < 0 {
		px = 0
	}
	if py < 0 {
		py = 0
	}
	return uint16(px), uint16(py)
}

func scatterPointAroundPlayer(walkable [][4]int32, playerX, playerY uint16, idx int, rng *rand.Rand) (uint16, uint16) {
	if idx >= 6 && len(walkable) > 0 {
		var valid [][4]int32
		for _, r := range walkable {
			if r[2] > 0 && r[3] > 0 {
				valid = append(valid, r)
			}
		}
		if len(valid) > 0 {
			r := valid[idx%len(valid)]
			minX := r[0] + 12
			maxX := r[0] + r[2] - 12
			if minX > maxX {
				minX = r[0] + r[2]/2
				maxX = minX
			}
			minY := r[1] + 6
			maxY := r[1] + r[3] - 6
			if minY > maxY {
				minY = r[1] + r[3]/2
				maxY = minY
			}
			var px, py int32
			if rng != nil && maxX > minX {
				px = minX + rng.Int31n(maxX-minX+1)
			} else {
				px = minX + (maxX-minX)*int32((idx%7)+1)/8
			}
			if rng != nil && maxY > minY {
				py = minY + rng.Int31n(maxY-minY+1)
			} else {
				py = minY + (maxY-minY)*int32((idx%5)+1)/6
			}
			if px < 0 {
				px = 0
			}
			if py < 0 {
				py = 0
			}
			return uint16(px), uint16(py)
		}
	}
	offsetsX := [...]int32{-160, -85, 85, 165, -220, 220}
	offsetsY := [...]int32{-18, 22, -20, 18, 26, -24}
	ox := offsetsX[idx%len(offsetsX)]
	oy := offsetsY[idx%len(offsetsY)]
	if rng != nil {
		ox += rng.Int31n(41) - 20
		oy += rng.Int31n(19) - 9
	}
	tx := int32(playerX) + ox
	ty := int32(playerY) + oy
	if len(walkable) > 0 {
		// Only pick from walkable without extra rng scatter over our chosen offset
		return clampPointToWalkable(walkable, tx, ty, nil)
	}
	if tx < 80 {
		tx = 80
	}
	if ty < 120 {
		ty = 120
	}
	return uint16(tx), uint16(ty)
}

// EnsureAreaPopulation populates the current town area with AI party members
// (including in Seria's room) and, outside Seria's room, lively town AI players.
func (m *townAIManager) EnsureAreaPopulation(town, area uint32, playerX, playerY uint16, walkable [][4]int32, isSeriaRoom bool, partyMembers []uint16) []*townAIPlayer {
	return m.EnsureAreaPopulationWithConfig(town, area, playerX, playerY, walkable, isSeriaRoom, partyMembers, events.DefaultAIPolicy().Town)
}

func (m *townAIManager) EnsureAreaPopulationWithConfig(town, area uint32, playerX, playerY uint16, walkable [][4]int32, isSeriaRoom bool, partyMembers []uint16, cfg events.TownAIPolicy) []*townAIPlayer {
	if m == nil {
		return nil
	}
	seen := make(map[uint16]bool, 16)
	visible := make([]*townAIPlayer, 0, 16)

	// 1. Place AI party members first so they always accompany the player in town.
	for i, aid := range partyMembers {
		ai, ok := m.byID[aid]
		if !ok || ai == nil {
			continue
		}
		if ai.Town != town || ai.Area != area {
			x, y := scatterPointAroundPlayer(walkable, playerX, playerY, i, m.rng)
			ai.Town, ai.Area, ai.X, ai.Y = town, area, x, y
			ai.TargetX, ai.TargetY, ai.Moving, ai.PauseUntil = x, y, false, 0
		} else {
			ai.X, ai.Y = clampPointToWalkable(walkable, int32(ai.X), int32(ai.Y), nil)
			ai.TargetX, ai.TargetY, ai.Moving = ai.X, ai.Y, false
		}
		seen[aid] = true
		visible = append(visible, ai)
	}

	if isSeriaRoom {
		return visible
	}

	target := cfg.AreaPopulation
	if !cfg.Enabled {
		target = 0
	}
	if target < 0 {
		target = 0
	} else if target > 30 {
		target = 30
	}

	// 2. Include persistent roster for this open town area, trimming or topping up to target.
	key := aiAreaKey(town, area)
	roster := m.areaRoster[key]
	kept := make([]*townAIPlayer, 0, len(roster))
	for _, ai := range roster {
		if ai == nil {
			continue
		}
		if !seen[ai.ActorID] {
			if len(visible) >= target {
				delete(m.byID, ai.ActorID)
				delete(m.usedNames, ai.Name)
				continue
			}
			ai.Town, ai.Area = town, area
			ai.X, ai.Y = clampPointToWalkable(walkable, int32(ai.X), int32(ai.Y), nil)
			seen[ai.ActorID] = true
			visible = append(visible, ai)
		}
		kept = append(kept, ai)
	}
	for len(visible) < target {
		x, y := scatterPointAroundPlayer(walkable, playerX, playerY, len(visible), m.rng)
		ai := m.spawnRandomAIWithLevelRange(town, area, x, y, cfg.MinLevel, cfg.MaxLevel)
		kept = append(kept, ai)
		seen[ai.ActorID] = true
		visible = append(visible, ai)
	}
	m.areaRoster[key] = kept
	return visible
}

func (m *townAIManager) VisibleInArea(town, area uint32, isSeriaRoom bool, partyMembers []uint16) []*townAIPlayer {
	if m == nil {
		return nil
	}
	seen := make(map[uint16]bool, 8)
	out := make([]*townAIPlayer, 0, 8)
	for _, aid := range partyMembers {
		if ai, ok := m.byID[aid]; ok && ai != nil && ai.Town == town && ai.Area == area {
			seen[aid] = true
			out = append(out, ai)
		}
	}
	if isSeriaRoom {
		return out
	}
	for _, ai := range m.areaRoster[aiAreaKey(town, area)] {
		if ai != nil && !seen[ai.ActorID] {
			seen[ai.ActorID] = true
			out = append(out, ai)
		}
	}
	return out
}

func (m *townAIManager) UserInfoPackets(players []*townAIPlayer, channelCtx [2]byte) ([]outboundPacket, error) {
	if len(players) == 0 {
		return nil, nil
	}
	out := make([]outboundPacket, 0, len(players))
	for _, ai := range players {
		if ai == nil {
			continue
		}
		payload, err := protocol.UserInfoBasicProbe(protocol.EntryBasicProbe{
			ActorServerID: ai.ActorID,
			Context:       channelCtx,
			Fame:          ai.Fame,
			Character: protocol.CharacterRow{
				Name:        ai.Name,
				Profession:  ai.Profession,
				Advancement: ai.Advancement,
				Awakening:   ai.Awakening,
				Level:       ai.Level,
				Equipment:   ai.Equipment,
			},
		})
		if err != nil {
			return nil, fmt.Errorf("town ai userinfo %d (%s): %w", ai.ActorID, ai.Name, err)
		}
		out = append(out, outboundPacket{Name: "town_ai_user_info", Kind: 0, ID: 2, Payload: payload})
	}
	return out, nil
}

// AdditionPacket encodes NOTI 2 Mode 1 (detailed stats + all worn gear slots)
// so InspectUI::OnReady opens the full AI character info & equipment dialog.
func (m *townAIManager) AdditionPacket(ai *townAIPlayer, channelCtx [2]byte) (outboundPacket, error) {
	if ai == nil || ai.ActorID == 0 || ai.ActorID == 0xffff {
		return outboundPacket{}, fmt.Errorf("invalid town ai inspect target")
	}
	lv := int(ai.Level)
	if lv < 1 {
		lv = 1
	}
	hpMax := uint32((2500 + lv*380) * 10)
	mpMax := uint32((1800 + lv*240) * 10)
	core := uint16((140 + lv*12) * 10)
	defCore := uint16((110 + lv*9) * 10)
	blob := protocol.EntryStatBlobUS100{
		HPMax:          hpMax,
		MPMax:          mpMax,
		Strength:       core,
		Vitality:       defCore,
		Intelligence:   core,
		Spirit:         defCore,
		InventoryLimit: 80000,
		HPRegen:        100,
		MPRegen:        100,
		MoveSpeed:      1000,
		AttackSpeed:    1000,
		CastSpeed:      1000,
		HitRecovery:    500,
		JumpPower:      100,
		Weight:         12000,
		BasePercent:    100,
	}
	block := protocol.EntryAdditionBlock{
		Level:      uint32(lv),
		Experience: uint64(lv) * 10000,
		Value19:    ai.Fame,
	}
	payload, err := protocol.UserInfoAdditionWithWornUS224(ai.ActorID, block, blob.Bytes(), [2][]protocol.EntrySkill{}, ai.Worn)
	if err != nil {
		return outboundPacket{}, fmt.Errorf("town ai addition %d (%s): %w", ai.ActorID, ai.Name, err)
	}
	return outboundPacket{
		Name:    "town_ai_addition",
		Kind:    0,
		ID:      2,
		Payload: protocol.WithUserInfoContext(payload, channelCtx),
	}, nil
}

func (m *townAIManager) AreaUsers(player protocol.AreaUser, players []*townAIPlayer, town, area uint32) ([]byte, error) {
	users := make([]protocol.AreaUser, 0, 1+len(players))
	users = append(users, player)
	for _, ai := range players {
		if ai == nil {
			continue
		}
		users = append(users, protocol.AreaUser{
			ActorServerID: ai.ActorID,
			X:             ai.X,
			Y:             ai.Y,
			Flags:         ai.Flags,
		})
	}
	return protocol.AreaUsers(town, area, users)
}

// townMoveMotion maps a 2D town movement delta to DNF's 1..9 numpad motion byte:
// 1=stop, +1=left, +2=right, +3=up (dy<0), +6=down (dy>0).
func townMoveMotion(dx, dy int32) byte {
	if dx == 0 && dy == 0 {
		return 1
	}
	absX := dx
	if absX < 0 {
		absX = -absX
	}
	absY := dy
	if absY < 0 {
		absY = -absY
	}
	motion := byte(1)
	if absX > 4 || (dx != 0 && absY <= 4) {
		if dx < 0 {
			motion += 1
		} else if dx > 0 {
			motion += 2
		}
	}
	if absY > 3 || (dy != 0 && absX <= 4) {
		if dy < 0 {
			motion += 3
		} else if dy > 0 {
			motion += 6
		}
	}
	if motion == 1 {
		if absX >= absY {
			if dx < 0 {
				return 2
			}
			return 3
		}
		if dy < 0 {
			return 4
		}
		return 7
	}
	return motion
}

func clampStepDelta(delta, maxAbs int32) int32 {
	if delta > maxAbs {
		return maxAbs
	}
	if delta < -maxAbs {
		return -maxAbs
	}
	return delta
}

func pickAmbientWaypoint(rng *rand.Rand, walkable [][4]int32, x, y uint16) (uint16, uint16) {
	if rng == nil {
		return x, y
	}
	dx := int32(110 + rng.Intn(155))
	if rng.Intn(2) == 0 {
		dx = -dx
	}
	dy := int32(rng.Intn(96)) - 48
	if len(walkable) > 0 && rng.Intn(3) == 0 {
		rect := walkable[rng.Intn(len(walkable))]
		if rect[2] > 0 && rect[3] > 0 {
			tx := rect[0] + rng.Int31n(rect[2])
			ty := rect[1] + rng.Int31n(rect[3])
			return clampPointToWalkable(walkable, tx, ty, nil)
		}
	}
	return clampPointToWalkable(walkable, int32(x)+dx, int32(y)+dy, nil)
}

func stepAITowardTarget(walkable [][4]int32, ai *townAIPlayer, maxStepX, maxStepY int32, speed uint16, nowMs int64, rng *rand.Rand) (outboundPacket, bool) {
	if ai == nil {
		return outboundPacket{}, false
	}
	if speed < 100 {
		speed = 135
	}
	dx := int32(ai.TargetX) - int32(ai.X)
	dy := int32(ai.TargetY) - int32(ai.Y)
	if dx == 0 && dy == 0 {
		if ai.Moving {
			ai.Moving = false
			payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, 1, speed)
			if err != nil {
				return outboundPacket{}, false
			}
			if rng != nil {
				ai.PauseUntil = nowMs + int64(1500+rng.Intn(2700))
				ai.NextMoveAt = ai.PauseUntil
			}
			return outboundPacket{Name: "town_ai_user_stop", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}, true
		}
		return outboundPacket{}, false
	}

	stepX := clampStepDelta(dx, maxStepX)
	stepY := clampStepDelta(dy, maxStepY)
	nx, ny := clampPointToWalkable(walkable, int32(ai.X)+stepX, int32(ai.Y)+stepY, nil)
	if nx == ai.X && ny == ai.Y {
		ai.TargetX, ai.TargetY = ai.X, ai.Y
		if ai.Moving {
			ai.Moving = false
			payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, 1, speed)
			if err != nil {
				return outboundPacket{}, false
			}
			if rng != nil {
				ai.PauseUntil = nowMs + int64(1200+rng.Intn(2000))
				ai.NextMoveAt = ai.PauseUntil
			}
			return outboundPacket{Name: "town_ai_user_stop", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}, true
		}
		return outboundPacket{}, false
	}

	actualDX := int32(nx) - int32(ai.X)
	actualDY := int32(ny) - int32(ai.Y)
	ai.X, ai.Y = nx, ny
	ai.Moving = true
	if nx == ai.TargetX && ny == ai.TargetY {
		ai.NextMoveAt = nowMs + 280
	} else {
		ai.NextMoveAt = nowMs + 520
	}
	motion := townMoveMotion(actualDX, actualDY)
	payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, motion, speed)
	if err != nil {
		return outboundPacket{}, false
	}
	return outboundPacket{Name: "town_ai_user_move", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}, true
}

func partyFormationTarget(walkable [][4]int32, playerX, playerY uint16, slot int) (uint16, uint16) {
	offsets := [][2]int32{
		{-54, -12},
		{-88, 14},
		{-42, 24},
		{-108, -18},
	}
	off := offsets[slot%len(offsets)]
	return clampPointToWalkable(walkable, int32(playerX)+off[0], int32(playerY)+off[1], nil)
}

func (m *townAIManager) stepPartyMembersLocked(town, area uint32, walkable [][4]int32, partyMembers []uint16, playerX, playerY uint16, nowMs, minCooldownMs int64) []outboundPacket {
	var pkts []outboundPacket
	for slot, aid := range partyMembers {
		ai, ok := m.byID[aid]
		if !ok || ai == nil || ai.Town != town || ai.Area != area {
			continue
		}
		if nowMs < ai.NextMoveAt {
			continue
		}
		tx, ty := partyFormationTarget(walkable, playerX, playerY, slot)
		dx := int32(tx) - int32(ai.X)
		dy := int32(ty) - int32(ai.Y)
		absDX := dx
		if absDX < 0 {
			absDX = -absDX
		}
		absDY := dy
		if absDY < 0 {
			absDY = -absDY
		}
		baseSpeed := ai.MoveSpeed
		if baseSpeed < 120 {
			baseSpeed = 145
		}
		if absDX <= 14 && absDY <= 10 {
			ai.TargetX, ai.TargetY = ai.X, ai.Y
			if ai.Moving {
				ai.Moving = false
				if payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, 1, baseSpeed); err == nil {
					pkts = append(pkts, outboundPacket{Name: "town_ai_party_stop", Kind: 0, ID: protocol.NotiUserMove, Payload: payload})
				}
			}
			ai.NextMoveAt = nowMs + minCooldownMs
			continue
		}
		ai.TargetX, ai.TargetY = tx, ty
		speed := baseSpeed
		maxX, maxY := int32(78), int32(32)
		if absDX > 160 || absDY > 64 {
			if speed < 175 {
				speed += 40
			}
			if speed > 210 {
				speed = 210
			}
			maxX, maxY = 120, 48
		}
		if pkt, ok := stepAITowardTarget(walkable, ai, maxX, maxY, speed, nowMs, nil); ok {
			ai.NextMoveAt = nowMs + minCooldownMs
			pkts = append(pkts, pkt)
		}
	}
	return pkts
}

// TickPartyFollow immediately steers AI teammates toward the player's current
// town position in formation when the player moves (with light burst debounce).
func (m *townAIManager) TickPartyFollow(town, area uint32, walkable [][4]int32, partyMembers []uint16, playerX, playerY uint16, now time.Time, cfg events.TownAIPolicy) []outboundPacket {
	if m == nil || !cfg.MovementEnabled || len(partyMembers) == 0 {
		return nil
	}
	return m.stepPartyMembersLocked(town, area, walkable, partyMembers, playerX, playerY, now.UnixMilli(), 260)
}

// TickMovement picks up to MaxMovingPerTick ready AI players in the player's current town area,
// moves them naturally within the walkable bounds, and returns NOTI 22 UserMove frames.
func (m *townAIManager) TickMovement(town, area uint32, walkable [][4]int32, isSeriaRoom bool, partyMembers []uint16, now time.Time) []outboundPacket {
	return m.TickMovementWithPlayer(town, area, walkable, isSeriaRoom, partyMembers, false, 0, 0, now, events.DefaultAIPolicy().Town)
}

func (m *townAIManager) TickMovementWithConfig(town, area uint32, walkable [][4]int32, isSeriaRoom bool, partyMembers []uint16, now time.Time, cfg events.TownAIPolicy) []outboundPacket {
	return m.TickMovementWithPlayer(town, area, walkable, isSeriaRoom, partyMembers, false, 0, 0, now, cfg)
}

func (m *townAIManager) TickMovementWithPlayer(town, area uint32, walkable [][4]int32, isSeriaRoom bool, partyMembers []uint16, hasPlayerPos bool, playerX, playerY uint16, now time.Time, cfg events.TownAIPolicy) []outboundPacket {
	if m == nil || !cfg.MovementEnabled {
		return nil
	}
	maxMove := cfg.MaxMovingPerTick
	if maxMove < 1 {
		maxMove = 1
	} else if maxMove > 8 {
		maxMove = 8
	}
	visible := m.VisibleInArea(town, area, isSeriaRoom, partyMembers)
	if len(visible) == 0 {
		return nil
	}
	nowMs := now.UnixMilli()
	var pkts []outboundPacket

	partySet := make(map[uint16]bool, len(partyMembers))
	for _, aid := range partyMembers {
		partySet[aid] = true
	}
	if hasPlayerPos && len(partyMembers) > 0 {
		pkts = append(pkts, m.stepPartyMembersLocked(town, area, walkable, partyMembers, playerX, playerY, nowMs, 350)...)
	}

	moved := 0
	start := m.rng.Intn(len(visible))
	for i := 0; i < len(visible) && moved < maxMove; i++ {
		ai := visible[(start+i)%len(visible)]
		if ai == nil || (hasPlayerPos && partySet[ai.ActorID]) || nowMs < ai.NextMoveAt {
			continue
		}
		if ai.MoveSpeed < 100 {
			ai.MoveSpeed = uint16(125 + m.rng.Intn(50))
		}
		if !ai.Moving && ai.X == ai.TargetX && ai.Y == ai.TargetY {
			if nowMs < ai.PauseUntil {
				continue
			}
			ai.TargetX, ai.TargetY = pickAmbientWaypoint(m.rng, walkable, ai.X, ai.Y)
		}
		if pkt, ok := stepAITowardTarget(walkable, ai, 72, 28, ai.MoveSpeed, nowMs, m.rng); ok {
			pkts = append(pkts, pkt)
			moved++
		} else {
			ai.PauseUntil = nowMs + int64(1400+m.rng.Intn(2200))
			ai.NextMoveAt = ai.PauseUntil
		}
	}
	return pkts
}
