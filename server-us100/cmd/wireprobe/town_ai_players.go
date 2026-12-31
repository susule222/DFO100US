package main

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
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
	0:  {801, 802, 803, 804},                // M.Slayer: auto_swordman1..4
	1:  {5902, 5903, 5904, 5905},            // F.Fighter: auto_fighter1..4
	2:  {10800, 10801, 11211, 10803},        // M.Gunner: auto_gunner1/2/4 + gunnerAI_02[Master] (job=2, adv=3)
	3:  {15802, 15803, 15804, 15805},        // F.Mage: auto_mage1..4
	4:  {20800, 21210, 20802, 20803},        // M.Priest: auto_priest1/3/4 + priestAI_01[Master] (job=4, adv=2)
	5:  {25800, 25801, 25802, 25803},        // F.Gunner: auto_atgunner1..4
	6:  {30800, 30801, 30802, 30803},        // Thief: auto_thief1..4
	7:  {35800, 35801, 35802, 35803},        // M.Fighter: auto_atfighter1..4
	8:  {40800, 40801, 40802, 40803, 40804}, // M.Mage: auto_atmage1..5
	9:  {805},                               // Dark Knight: auto_darkswordman
	10: {15806},                             // Creator: auto_creator
	11: {55800, 55801, 55802, 55803},        // F.Slayer: auto_atswordman1..4
	12: {60800, 60801, 60802, 60803},        // Knight: auto_knight1..4
	13: {65801, 65802, 65803, 65804},        // Demonic Lancer: auto_demoniclancer1..4
	14: {71202, 71205, 71208, 71211},        // F.Priest: ATPriest {Crusader,Inquisitor,Miko,Mistress}[Master] (job=14)
	15: {75002},                             // Gunblader: despair_gunblader (job=15)
}

// pickAICombatTemplate aligns an AI character's combat template with its profession
// and advancement subclass, selecting non-FSM PvE autocharacter/Master scripts with
// full skill bars and smooth dungeon target-seeking timers.
func pickAICombatTemplate(prof, adv byte, rng *rand.Rand) uint32 {
	pool := aiCombatTemplatesByProf[prof]
	if len(pool) == 0 {
		return 801
	}
	if adv >= 1 && prof != 9 && prof != 10 && prof != 15 {
		return pool[(int(adv)-1)%len(pool)]
	}
	if rng == nil {
		return pool[0]
	}
	return pool[rng.Intn(len(pool))]
}

var aiTownTitleCandidates = []uint32{
	26596, 26597, 26598, 26599, 26600, 26601, 26602, 26603,
	26604, 26605, 26607, 26608, 26610, 26611, 26612, 26613,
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

const (
	aiBehaviorIdle uint8 = iota
	aiBehaviorStroll
	aiBehaviorVisitNPC
	aiBehaviorGateApproach
	aiBehaviorMicroShift
	aiBehaviorCrossMap
)

type townAreaPOI struct {
	X           uint16
	Y           uint16
	Kind        byte // 1=npc, 2=portal
	CanCrossMap bool
	PortalX     uint16
	PortalY     uint16
	DestTown    uint32
	DestArea    uint32
	DestX       uint16
	DestY       uint16
}

type townAIPlayer struct {
	ActorID        uint16
	Name           string
	Profession     byte
	Advancement    byte
	Awakening      byte
	Level          byte
	Fame           uint32
	Equipment      []protocol.Equipment
	Worn           []protocol.ActorWornUS224
	EquippedRunes  []uint32
	AICTemplate    uint32
	Town           uint32
	Area           uint32
	X              uint16
	Y              uint16
	TargetX        uint16
	TargetY        uint16
	Waypoints      [][2]uint16
	Moving         bool
	Motion         byte
	MoveSpeed      uint16
	ActiveSpeed    uint16
	LastMoveMs     int64
	LastSyncMs     int64
	Behavior       byte
	PauseUntil     int64
	Flags          [3]byte
	NextMoveAt     int64
	TargetPortal   *townAreaPOI
	LastCrossMapMs int64
	StuckTicks     uint8
	LastWPDist     int32
}

type townAIManager struct {
	rng              *rand.Rand
	usedNames        map[string]bool
	byID             map[uint16]*townAIPlayer
	areaRoster       map[uint64][]*townAIPlayer // aiAreaKey(town, area) -> roster
	areaPOIs         map[uint64][]townAreaPOI
	navGrids         map[uint64]*townNavGrid
	nextActor        uint16
	weapons          map[byte][]aiWeaponCandidate
	gearBySlot       map[uint16][]aiWeaponCandidate
	titles           []uint32
	eqCat            *inventory.EquipmentCatalog
	profCat          catalog.Characters
	learning         *character.LearningCatalog
	channelCtx       [2]byte
	nextArrivalMs    int64
	playerDirX       int32
	lastPlayerX      uint16
	hasLastPlayerPos bool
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
		areaPOIs:   make(map[uint64][]townAreaPOI),
		navGrids:   make(map[uint64]*townNavGrid),
		nextActor:  townAIActorBase,
		weapons:    make(map[byte][]aiWeaponCandidate, 16),
		gearBySlot: make(map[uint16][]aiWeaponCandidate, len(aiInspectSlotTags)),
		eqCat:      eqCat,
		profCat:    profCat,
		playerDirX: 1,
	}
	m.initEquipmentPools(eqCat)
	return m
}

func (m *townAIManager) SetChannelContext(ctx [2]byte) {
	if m != nil {
		m.channelCtx = ctx
	}
}

func (m *townAIManager) SetLearningCatalog(cat *character.LearningCatalog) {
	if m != nil && cat != nil {
		m.learning = cat
	}
}

func (m *townAIManager) aiSkillTrees(ai *townAIPlayer) [2][]protocol.EntrySkill {
	if m == nil || m.learning == nil || ai == nil {
		return [2][]protocol.EntrySkill{}
	}
	return m.learning.BuildAISkillTrees(ai.Profession, ai.Advancement, ai.Awakening, ai.Level)
}

func (m *townAIManager) getNavGrid(town, area uint32, walkable [][4]int32) *townNavGrid {
	if m == nil || len(walkable) == 0 {
		return nil
	}
	if m.navGrids == nil {
		m.navGrids = make(map[uint64]*townNavGrid)
	}
	key := aiAreaKey(town, area)
	fp := walkableFingerprint(walkable)
	if g := m.navGrids[key]; g != nil && g.fingerprint == fp {
		return g
	}
	g := buildTownNavGrid(walkable)
	if g != nil {
		m.navGrids[key] = g
	}
	return g
}

func (m *townAIManager) HasAreaPOIs(town, area uint32) bool {
	if m == nil || m.areaPOIs == nil {
		return false
	}
	_, ok := m.areaPOIs[aiAreaKey(town, area)]
	return ok
}

func (m *townAIManager) SetAreaPOIs(town, area uint32, pois []townAreaPOI) {
	if m == nil {
		return
	}
	if m.areaPOIs == nil {
		m.areaPOIs = make(map[uint64][]townAreaPOI)
	}
	cp := make([]townAreaPOI, len(pois))
	copy(cp, pois)
	m.areaPOIs[aiAreaKey(town, area)] = cp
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
	if prof == 0 || prof == 2 || prof == 3 || prof == 8 || prof == 11 {
		maxAdv = 5
	}
	return byte(1 + m.rng.Intn(int(maxAdv))), awaken
}

// aiPlayableProfessions lists keyboard-playable professions for random town/party AI.
// Creator (10) is excluded because her mouse-only gauge combat cannot use X basic attacks
// or standard keyboard UseSkill casts.
var aiPlayableProfessions = []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 11, 12, 13, 14, 15}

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
	prof := aiPlayableProfessions[m.rng.Intn(len(aiPlayableProfessions))]
	var level byte
	if maxLv == 100 && minLv < 100 {
		roll := m.rng.Intn(100)
		switch {
		case roll < 55:
			level = 100
		case roll < 75:
			lo := 95
			if minLv > lo {
				lo = minLv
			}
			level = byte(lo + m.rng.Intn(100-lo)) // 95..99
		default:
			hi := 94
			if hi < minLv {
				hi = minLv
			}
			level = byte(minLv + m.rng.Intn(hi-minLv+1))
		}
	} else {
		level = byte(minLv + m.rng.Intn(maxLv-minLv+1))
	}
	adv, awaken := m.pickAdvancement(prof, level)
	name := randomAIPlayerName(m.rng, m.usedNames)

	basicEq, detailWorn, equippedRunes, fame := buildCompleteAILoadout(prof, adv, level, m.rng)
	if len(detailWorn) == 0 {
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
		fame = uint32(int(level)*95 + 800 + m.rng.Intn(4200))
	}

	if m.eqCat != nil && len(detailWorn) > 0 {
		if realFame := computeAIAdventurerFame(m.eqCat, detailWorn, equippedRunes, level); realFame > 0 {
			fame = realFame
		}
	}

	aicID := pickAICombatTemplate(prof, adv, m.rng)
	moveSpeed := uint16(125 + m.rng.Intn(50))

	ai := &townAIPlayer{
		ActorID:       actorID,
		Name:          name,
		Profession:    prof,
		Advancement:   adv,
		Awakening:     awaken,
		Level:         level,
		Fame:          fame,
		Equipment:     basicEq,
		Worn:          detailWorn,
		EquippedRunes: equippedRunes,
		AICTemplate:   aicID,
		Town:          town,
		Area:          area,
		X:             x,
		Y:             y,
		TargetX:       x,
		TargetY:       y,
		Motion:        1,
		MoveSpeed:     moveSpeed,
		ActiveSpeed:   moveSpeed,
		Flags:         [3]byte{0, 1, 1},
		NextMoveAt:    time.Now().UnixMilli() + int64(400+m.rng.Intn(1400)),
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

// RegisterSharedPartyAI registers a party AI entity owned by another session's
// townAIManager into this manager under its canonical ActorID so mixed human+AI
// parties share a single AI identity (evicting any colliding random town AI).
func (m *townAIManager) RegisterSharedPartyAI(ai *townAIPlayer) {
	if m == nil || ai == nil || ai.ActorID == 0 {
		return
	}
	if existing, ok := m.byID[ai.ActorID]; ok && existing != ai {
		for k, roster := range m.areaRoster {
			filtered := roster[:0]
			changed := false
			for _, r := range roster {
				if r == existing {
					changed = true
					continue
				}
				filtered = append(filtered, r)
			}
			if changed {
				m.areaRoster[k] = filtered
			}
		}
		if existing != nil && existing.Name != "" && existing.Name != ai.Name {
			delete(m.usedNames, existing.Name)
		}
	}
	m.byID[ai.ActorID] = ai
	if ai.Name != "" {
		m.usedNames[ai.Name] = true
	}
	if m.nextActor <= ai.ActorID && ai.ActorID < townAIActorMax {
		m.nextActor = ai.ActorID + 1
	}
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

func rectSafeBounds(r [4]int32) (minX, minY, maxX, maxY int32) {
	minX = r[0] + 16
	maxX = r[0] + r[2] - 16
	if minX > maxX {
		minX = r[0] + r[2]/2
		maxX = minX
	}
	minY = r[1] + 10
	maxY = r[1] + r[3] - 10
	if minY > maxY {
		minY = r[1] + r[3]/2
		maxY = minY
	}
	if minX < 0 {
		minX = 0
	}
	if maxX < minX {
		maxX = minX
	}
	if minY < 0 {
		minY = 0
	}
	if maxY < minY {
		maxY = minY
	}
	return minX, minY, maxX, maxY
}

func pointDistSqToRect(r [4]int32, x, y int32) (int64, int32, int32) {
	minX, minY, maxX, maxY := rectSafeBounds(r)
	cx := x
	if cx < minX {
		cx = minX
	} else if cx > maxX {
		cx = maxX
	}
	cy := y
	if cy < minY {
		cy = minY
	} else if cy > maxY {
		cy = maxY
	}
	dx := int64(x - cx)
	dy := int64(y - cy)
	return dx*dx + dy*dy, cx, cy
}

func nearestWalkableRectIndex(walkable [][4]int32, x, y int32) (int, int32, int32) {
	bestIdx := -1
	bestDist := int64(1 << 62)
	bestArea := int64(-1)
	bestX, bestY := x, y
	for i, r := range walkable {
		if r[2] <= 0 || r[3] <= 0 {
			continue
		}
		dist, cx, cy := pointDistSqToRect(r, x, y)
		area := int64(r[2]) * int64(r[3])
		if dist < bestDist || (dist == bestDist && area > bestArea) {
			bestIdx = i
			bestDist = dist
			bestArea = area
			bestX, bestY = cx, cy
		}
	}
	return bestIdx, bestX, bestY
}

func pointInWalkable(walkable [][4]int32, x, y int32) bool {
	if len(walkable) == 0 {
		return true
	}
	for _, r := range walkable {
		if r[2] <= 0 || r[3] <= 0 {
			continue
		}
		if x >= r[0] && x <= r[0]+r[2] && y >= r[1] && y <= r[1]+r[3] {
			return true
		}
	}
	return false
}

func segmentInsideWalkable(walkable [][4]int32, x0, y0, x1, y1 int32) bool {
	if len(walkable) == 0 {
		return true
	}
	dx := float64(x1 - x0)
	dy := float64(y1 - y0)
	dist := math.Hypot(dx, dy)
	steps := int(dist / 20.0)
	if steps < 1 {
		steps = 1
	}
	for s := 0; s <= steps; s++ {
		t := float64(s) / float64(steps)
		px := int32(math.Round(float64(x0) + dx*t))
		py := int32(math.Round(float64(y0) + dy*t))
		if !pointInWalkable(walkable, px, py) {
			return false
		}
	}
	return true
}

func rectsOverlapWithTol(a, b [4]int32, tol int32) (bool, int32, int32) {
	if a[2] <= 0 || a[3] <= 0 || b[2] <= 0 || b[3] <= 0 {
		return false, 0, 0
	}
	ax0, ay0, ax1, ay1 := a[0]-tol, a[1]-tol, a[0]+a[2]+tol, a[1]+a[3]+tol
	bx0, by0, bx1, by1 := b[0]-tol, b[1]-tol, b[0]+b[2]+tol, b[1]+b[3]+tol
	ox0, oy0 := ax0, ay0
	if bx0 > ox0 {
		ox0 = bx0
	}
	if by0 > oy0 {
		oy0 = by0
	}
	ox1, oy1 := ax1, ay1
	if bx1 < ox1 {
		ox1 = bx1
	}
	if by1 < oy1 {
		oy1 = by1
	}
	if ox0 > ox1 || oy0 > oy1 {
		return false, 0, 0
	}
	return true, (ox0 + ox1) / 2, (oy0 + oy1) / 2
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
	idx, px, py := nearestWalkableRectIndex(walkable, x, y)
	if idx < 0 {
		if x < 60 {
			x = 60
		}
		if y < 60 {
			y = 60
		}
		return uint16(x), uint16(y)
	}
	if px < 0 {
		px = 0
	}
	if py < 0 {
		py = 0
	}
	return uint16(px), uint16(py)
}

func minSeparationScore(x, y uint16, others [][2]uint16) int64 {
	if len(others) == 0 {
		return 1 << 40
	}
	minDist := int64(1 << 60)
	for _, o := range others {
		dx := int64(x) - int64(o[0])
		dy := (int64(y) - int64(o[1])) * 2
		d := dx*dx + dy*dy
		if d < minDist {
			minDist = d
		}
	}
	return minDist
}

func sampleAreaWeightedRectPoint(walkable [][4]int32, rng *rand.Rand) (int32, int32, bool) {
	var valid [][4]int32
	var totalArea int64
	for _, r := range walkable {
		if r[2] > 0 && r[3] > 0 {
			valid = append(valid, r)
			totalArea += int64(r[2]) * int64(r[3])
		}
	}
	if len(valid) == 0 || totalArea <= 0 {
		return 0, 0, false
	}
	chosen := valid[0]
	if rng != nil && len(valid) > 1 {
		pick := rng.Int63n(totalArea)
		var acc int64
		for _, r := range valid {
			acc += int64(r[2]) * int64(r[3])
			if pick < acc {
				chosen = r
				break
			}
		}
	}
	minX, minY, maxX, maxY := rectSafeBounds(chosen)
	px := minX
	py := minY
	if rng != nil {
		if maxX > minX {
			px = minX + rng.Int31n(maxX-minX+1)
		}
		if maxY > minY {
			py = minY + rng.Int31n(maxY-minY+1)
		}
	} else {
		px = (minX + maxX) / 2
		py = (minY + maxY) / 2
	}
	return px, py, true
}

func pickSpacedSpawn(walkable [][4]int32, playerX, playerY uint16, occupied [][2]uint16, idx int, rng *rand.Rand) (uint16, uint16) {
	var bestX, bestY uint16
	bestScore := int64(-1)
	for attempt := 0; attempt < 8; attempt++ {
		var candX, candY int32
		if idx < 4 && (attempt < 5 || len(walkable) == 0) {
			angles := []int32{-220, -140, 140, 230, -310, 310}
			ox := angles[(idx+attempt)%len(angles)]
			oy := int32(((idx+attempt)%5)-2) * 18
			if rng != nil {
				ox += rng.Int31n(81) - 40
				oy += rng.Int31n(31) - 15
			}
			candX = int32(playerX) + ox
			candY = int32(playerY) + oy
		} else if wx, wy, ok := sampleAreaWeightedRectPoint(walkable, rng); ok {
			candX, candY = wx, wy
		} else {
			candX = int32(playerX) + int32(idx*45)
			candY = int32(playerY)
		}
		ux, uy := clampPointToWalkable(walkable, candX, candY, nil)
		score := minSeparationScore(ux, uy, occupied)
		if idx < 4 {
			dx := int64(ux) - int64(playerX)
			if dx < 0 {
				dx = -dx
			}
			if dx >= 100 && dx <= 380 {
				score += 4000
			}
		}
		if score > bestScore {
			bestScore = score
			bestX, bestY = ux, uy
		}
		if score >= 70*70 {
			break
		}
	}
	return bestX, bestY
}

func scatterPointAroundPlayer(walkable [][4]int32, playerX, playerY uint16, idx int, rng *rand.Rand) (uint16, uint16) {
	return pickSpacedSpawn(walkable, playerX, playerY, [][2]uint16{{playerX, playerY}}, idx, rng)
}

func planWalkablePath(walkable [][4]int32, sx, sy, tx, ty uint16, rng *rand.Rand) [][2]uint16 {
	return planWalkablePathWithGrid(nil, walkable, sx, sy, tx, ty, rng)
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
			occupied := [][2]uint16{{playerX, playerY}}
			for _, v := range visible {
				if v != nil {
					occupied = append(occupied, [2]uint16{v.X, v.Y})
				}
			}
			x, y := pickSpacedSpawn(walkable, playerX, playerY, occupied, i, m.rng)
			ai.Town, ai.Area, ai.X, ai.Y = town, area, x, y
			ai.TargetX, ai.TargetY, ai.Waypoints, ai.Moving, ai.Motion, ai.PauseUntil = x, y, nil, false, 1, 0
		} else {
			ai.X, ai.Y = clampPointToWalkable(walkable, int32(ai.X), int32(ai.Y), nil)
			ai.TargetX, ai.TargetY, ai.Waypoints, ai.Moving, ai.Motion = ai.X, ai.Y, nil, false, 1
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
		occupied := make([][2]uint16, 0, 1+len(visible))
		occupied = append(occupied, [2]uint16{playerX, playerY})
		for _, v := range visible {
			if v != nil {
				occupied = append(occupied, [2]uint16{v.X, v.Y})
			}
		}
		x, y := pickSpacedSpawn(walkable, playerX, playerY, occupied, len(visible), m.rng)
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

func (m *townAIManager) BasicPacket(ai *townAIPlayer, channelCtx [2]byte) ([]byte, error) {
	if ai == nil || ai.ActorID == 0 || ai.ActorID == 0xffff {
		return nil, fmt.Errorf("invalid town ai inspect target")
	}
	return protocol.UserInfoBasicProbe(protocol.EntryBasicProbe{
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
		payload, err := m.BasicPacket(ai, channelCtx)
		if err != nil {
			return nil, fmt.Errorf("town ai userinfo %d (%s): %w", ai.ActorID, ai.Name, err)
		}
		out = append(out, outboundPacket{Name: "town_ai_user_info", Kind: 0, ID: 2, Payload: payload})
	}
	return out, nil
}

func (m *townAIManager) rebuildAILoadoutForLevel(ai *townAIPlayer) {
	if m == nil || ai == nil {
		return
	}
	adv, awaken := m.pickAdvancement(ai.Profession, ai.Level)
	if ai.Level >= 15 && ai.Advancement != 0 && ai.Profession != 9 && ai.Profession != 10 {
		adv = ai.Advancement
	}
	basicEq, detailWorn, equippedRunes, fame := buildCompleteAILoadout(ai.Profession, adv, ai.Level, m.rng)
	if len(detailWorn) > 0 {
		ai.Advancement = adv
		ai.Awakening = awaken
		ai.Equipment = basicEq
		ai.Worn = detailWorn
		ai.EquippedRunes = equippedRunes
		if m.eqCat != nil {
			if realFame := computeAIAdventurerFame(m.eqCat, detailWorn, equippedRunes, ai.Level); realFame > 0 {
				fame = realFame
			}
		}
		ai.Fame = fame
	}
	ai.AICTemplate = pickAICombatTemplate(ai.Profession, ai.Advancement, m.rng)
}

func aiChrAttrWireU32(initMap, growthMap map[string]float32, key string, lv int, fallback float64) uint32 {
	val := fallback
	if base, ok := initMap[key]; ok {
		val = float64(base)
		if lv > 1 {
			val += float64(lv-1) * float64(growthMap[key])
		}
	}
	wire := math.Round(val * 10)
	if wire <= 0 || math.IsNaN(wire) || math.IsInf(wire, 0) {
		return 0
	}
	if wire > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(wire)
}

func aiChrAttrWireU16(initMap, growthMap map[string]float32, key string, lv int, fallback float64) uint16 {
	v := aiChrAttrWireU32(initMap, growthMap, key, lv, fallback)
	if v > math.MaxUint16 {
		return math.MaxUint16
	}
	return uint16(v)
}

func aiChrAttrWireS16(initMap, growthMap map[string]float32, key string, lv int, fallback float64) int16 {
	val := fallback
	if base, ok := initMap[key]; ok {
		val = float64(base)
		if lv > 1 {
			val += float64(lv-1) * float64(growthMap[key])
		}
	}
	wire := math.Round(val * 10)
	switch {
	case math.IsNaN(wire) || math.IsInf(wire, 0):
		return 0
	case wire > math.MaxInt16:
		return math.MaxInt16
	case wire < math.MinInt16:
		return math.MinInt16
	default:
		return int16(wire)
	}
}

func aiInspectData(ai *townAIPlayer) (protocol.EntryAdditionBlock, []byte) {
	return (*townAIManager)(nil).aiInspectData(ai)
}

func (m *townAIManager) aiInspectData(ai *townAIPlayer) (protocol.EntryAdditionBlock, []byte) {
	lv := int(ai.Level)
	if lv < 1 {
		lv = 1
	}
	var slotMask byte
	if lv >= 60 {
		slotMask |= 0x01 // Sub-Equipment
	}
	if lv >= 65 {
		slotMask |= 0x02 // Magic Stone
	}
	if lv >= 90 {
		slotMask |= 0x10 // Earring
	}
	var blob protocol.EntryStatBlobUS100
	if m != nil && m.profCat.Professions != nil {
		if prof, ok := m.profCat.Professions[ai.Profession]; ok {
			initM := prof.InitialAttributes
			growM := prof.BaseGrowth
			blob = protocol.EntryStatBlobUS100{
				HPMax:          aiChrAttrWireU32(initM, growM, "[hp max]", lv, float64(180+lv*45)),
				MPMax:          aiChrAttrWireU32(initM, growM, "[mp max]", lv, float64(140+lv*25)),
				Strength:       aiChrAttrWireU16(initM, growM, "[physical attack]", lv, 10+float64(lv)*4.8),
				Vitality:       aiChrAttrWireU16(initM, growM, "[physical defense]", lv, 10+float64(lv)*4.5),
				Intelligence:   aiChrAttrWireU16(initM, growM, "[magical attack]", lv, 10+float64(lv)*4.8),
				Spirit:         aiChrAttrWireU16(initM, growM, "[magical defense]", lv, 10+float64(lv)*4.5),
				Fire:           aiChrAttrWireS16(initM, growM, "[fire resistance]", lv, 0),
				Water:          aiChrAttrWireS16(initM, growM, "[water resistance]", lv, 0),
				Dark:           aiChrAttrWireS16(initM, growM, "[dark resistance]", lv, 0),
				Light:          aiChrAttrWireS16(initM, growM, "[light resistance]", lv, 0),
				InventoryLimit: aiChrAttrWireU32(initM, growM, "[inventory limit]", lv, 80000),
				HPRegen:        aiChrAttrWireU16(initM, growM, "[hp regen speed]", lv, 100),
				MPRegen:        aiChrAttrWireU16(initM, growM, "[mp regen speed]", lv, 100),
				MoveSpeed:      aiChrAttrWireU32(initM, growM, "[move speed]", lv, 850),
				AttackSpeed:    aiChrAttrWireU16(initM, growM, "[attack speed]", lv, 850),
				CastSpeed:      aiChrAttrWireU16(initM, growM, "[cast speed]", lv, 700),
				HitRecovery:    aiChrAttrWireU16(initM, growM, "[hit recovery]", lv, 600),
				JumpPower:      aiChrAttrWireU16(initM, growM, "[jump power]", lv, 430),
				Weight:         aiChrAttrWireU32(initM, growM, "[weight]", lv, 50000),
				BasePercent:    100,
			}
		}
	}
	if blob.HPMax == 0 {
		blob = protocol.EntryStatBlobUS100{
			HPMax:          uint32((180 + lv*45) * 10),
			MPMax:          uint32((140 + lv*25) * 10),
			Strength:       uint16(math.Round((10 + float64(lv)*4.8) * 10)),
			Vitality:       uint16(math.Round((10 + float64(lv)*4.5) * 10)),
			Intelligence:   uint16(math.Round((10 + float64(lv)*4.8) * 10)),
			Spirit:         uint16(math.Round((10 + float64(lv)*4.5) * 10)),
			InventoryLimit: 80000,
			HPRegen:        100,
			MPRegen:        100,
			MoveSpeed:      8500,
			AttackSpeed:    8500,
			CastSpeed:      7000,
			HitRecovery:    6000,
			JumpPower:      4300,
			Weight:         50000,
			BasePercent:    100,
		}
	}
	honorLv := uint32(1)
	if lv >= 100 {
		honorLv = 5 + uint32(ai.ActorID%25)
	} else if lv >= 90 {
		honorLv = 1 + uint32(ai.ActorID%5)
	}
	block := protocol.EntryAdditionBlock{
		Level:             uint32(lv),
		Experience:        uint64(lv) * 10000,
		HonorLevel:        honorLv,
		HasHonor:          true,
		Value19:           ai.Fame,
		SlotExpansionMask: slotMask,
	}
	return block, blob.Bytes()
}

// AdditionPacket encodes NOTI 2 Mode 1 (detailed stats + all worn gear slots)
// so InspectUI::OnReady opens the full AI character info & equipment dialog.
func (m *townAIManager) AdditionPacket(ai *townAIPlayer, channelCtx [2]byte) (outboundPacket, error) {
	if ai == nil || ai.ActorID == 0 || ai.ActorID == 0xffff {
		return outboundPacket{}, fmt.Errorf("invalid town ai inspect target")
	}
	block, blob := m.aiInspectData(ai)
	payload, err := protocol.UserInfoAdditionWithWornAndRunesUS224(ai.ActorID, block, blob, m.aiSkillTrees(ai), ai.Worn, ai.EquippedRunes)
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

// InspectMode3Packet encodes NOTI 2 Mode 3 (popup menu "角色信息" via CMD 8 mode 3)
// with stats, worn equipment, and Explorer Club name for a Town AI player.
func (m *townAIManager) InspectMode3Packet(ai *townAIPlayer, channelCtx [2]byte) (outboundPacket, error) {
	if ai == nil || ai.ActorID == 0 || ai.ActorID == 0xffff {
		return outboundPacket{}, fmt.Errorf("invalid town ai inspect target")
	}
	block, blob := m.aiInspectData(ai)
	clubName := protocol.SanitizeWireASCII(ai.Name+"Club", 31)
	payload, err := protocol.UserInfoInspectMode3WithRunesUS224(ai.ActorID, block, blob, m.aiSkillTrees(ai), ai.Worn, ai.EquippedRunes, clubName)
	if err != nil {
		return outboundPacket{}, fmt.Errorf("town ai inspect mode 3 %d (%s): %w", ai.ActorID, ai.Name, err)
	}
	return outboundPacket{
		Name:    "town_ai_inspect_mode3",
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
		return clampPointToWalkable(walkable, int32(x), int32(y), nil)
	}
	if rng.Intn(2) == 0 {
		if wx, wy, ok := sampleAreaWeightedRectPoint(walkable, rng); ok {
			return uint16(wx), uint16(wy)
		}
	}
	dx := int32(120 + rng.Intn(200))
	if rng.Intn(2) == 0 {
		dx = -dx
	}
	dy := int32(rng.Intn(110)) - 55
	return clampPointToWalkable(walkable, int32(x)+dx, int32(y)+dy, nil)
}

func ambientPauseDurationMs(behavior byte, rng *rand.Rand) int64 {
	if rng == nil {
		return 2000
	}
	switch behavior {
	case aiBehaviorVisitNPC:
		return int64(3800 + rng.Intn(4700))
	case aiBehaviorGateApproach:
		return int64(2800 + rng.Intn(3400))
	case aiBehaviorMicroShift:
		return int64(1600 + rng.Intn(2000))
	default:
		if rng.Intn(5) == 0 {
			return int64(7500 + rng.Intn(5500))
		}
		return int64(1800 + rng.Intn(3000))
	}
}

func pickAmbientDestination(rng *rand.Rand, walkable [][4]int32, pois []townAreaPOI, occupied [][2]uint16, ai *townAIPlayer) (uint16, uint16, uint16, byte) {
	if rng == nil || ai == nil {
		tx, ty := clampPointToWalkable(walkable, int32(ai.X), int32(ai.Y), nil)
		return tx, ty, 130, aiBehaviorStroll
	}
	var npcPOIs, portalPOIs []townAreaPOI
	for _, p := range pois {
		if p.Kind == 1 {
			npcPOIs = append(npcPOIs, p)
		} else if p.Kind == 2 {
			portalPOIs = append(portalPOIs, p)
		}
	}

	roll := rng.Intn(100)
	behavior := aiBehaviorStroll
	switch {
	case len(npcPOIs) > 0 && roll < 32:
		behavior = aiBehaviorVisitNPC
	case len(portalPOIs) > 0 && roll < 48:
		behavior = aiBehaviorGateApproach
	case roll >= 86:
		behavior = aiBehaviorMicroShift
	}

	var nearbyNPC, nearbyPortal []townAreaPOI
	for _, p := range npcPOIs {
		if math.Hypot(float64(int32(p.X)-int32(ai.X)), float64(int32(p.Y)-int32(ai.Y))) <= 800 {
			nearbyNPC = append(nearbyNPC, p)
		}
	}
	for _, p := range portalPOIs {
		if math.Hypot(float64(int32(p.X)-int32(ai.X)), float64(int32(p.Y)-int32(ai.Y))) <= 800 {
			nearbyPortal = append(nearbyPortal, p)
		}
	}

	var bestX, bestY uint16
	bestScore := int64(-1)
	for attempt := 0; attempt < 6; attempt++ {
		var cx, cy int32
		switch behavior {
		case aiBehaviorVisitNPC:
			pool := npcPOIs
			if len(nearbyNPC) > 0 && rng.Intn(4) != 0 {
				pool = nearbyNPC
			}
			p := pool[rng.Intn(len(pool))]
			cx = int32(p.X) + rng.Int31n(61) - 30
			cy = int32(p.Y) + rng.Int31n(17) - 8
		case aiBehaviorGateApproach:
			pool := portalPOIs
			if len(nearbyPortal) > 0 && rng.Intn(4) != 0 {
				pool = nearbyPortal
			}
			p := pool[rng.Intn(len(pool))]
			cx = int32(p.X) + rng.Int31n(49) - 24
			cy = int32(p.Y) + rng.Int31n(21) - 10
		case aiBehaviorMicroShift:
			dx := int32(45 + rng.Intn(66))
			if rng.Intn(2) == 0 {
				dx = -dx
			}
			dy := int32(rng.Intn(45)) - 22
			cx = int32(ai.X) + dx
			cy = int32(ai.Y) + dy
		default:
			if rng.Intn(3) == 0 {
				if wx, wy, ok := sampleAreaWeightedRectPoint(walkable, rng); ok {
					dx := wx - int32(ai.X)
					if dx > 750 {
						wx = int32(ai.X) + 550 + rng.Int31n(200)
					} else if dx < -750 {
						wx = int32(ai.X) - 550 - rng.Int31n(200)
					}
					cx, cy = wx, wy
					break
				}
			}
			dx := int32(140 + rng.Intn(340))
			if rng.Intn(2) == 0 {
				dx = -dx
			}
			dy := int32(rng.Intn(120)) - 60
			cx = int32(ai.X) + dx
			cy = int32(ai.Y) + dy
		}
		ux, uy := clampPointToWalkable(walkable, cx, cy, nil)
		score := minSeparationScore(ux, uy, occupied)
		dist := math.Hypot(float64(int32(ux)-int32(ai.X)), float64(int32(uy)-int32(ai.Y)))
		if dist < 35 {
			score /= 8
		}
		if score > bestScore {
			bestScore = score
			bestX, bestY = ux, uy
		}
	}

	dist := math.Hypot(float64(int32(bestX)-int32(ai.X)), float64(int32(bestY)-int32(ai.Y)))
	var speed uint16
	switch {
	case dist > 220 || behavior == aiBehaviorGateApproach:
		speed = uint16(158 + rng.Intn(48))
	case behavior == aiBehaviorMicroShift:
		speed = uint16(105 + rng.Intn(26))
	case behavior == aiBehaviorVisitNPC:
		speed = uint16(112 + rng.Intn(30))
	default:
		speed = uint16(114 + rng.Intn(31))
	}
	return bestX, bestY, speed, behavior
}

// stepAIAlongPath integrates AI movement cleanly without start teleports or wall-clipping skips.
func stepAIAlongPath(walkable [][4]int32, ai *townAIPlayer, speed uint16, nowMs int64, rng *rand.Rand) (outboundPacket, bool, bool) {
	return stepAIAlongPathWithGrid(nil, walkable, ai, speed, nowMs, rng)
}

func stepAIAlongPathWithGrid(g *townNavGrid, walkable [][4]int32, ai *townAIPlayer, speed uint16, nowMs int64, rng *rand.Rand) (outboundPacket, bool, bool) {
	if ai == nil {
		return outboundPacket{}, false, false
	}
	if speed < 100 {
		speed = 135
	}

	if !ai.Moving {
		pts := planWalkablePathWithGrid(g, walkable, ai.X, ai.Y, ai.TargetX, ai.TargetY, rng)
		if len(pts) == 0 {
			ai.Waypoints = nil
			ai.TargetX, ai.TargetY = ai.X, ai.Y
			return outboundPacket{}, false, false
		}
		ai.Waypoints = pts
		ai.TargetX, ai.TargetY = pts[len(pts)-1][0], pts[len(pts)-1][1]
		wp := ai.Waypoints[0]
		motion := townMoveMotion(int32(wp[0])-int32(ai.X), int32(wp[1])-int32(ai.Y))
		if motion == 1 {
			ai.Waypoints = nil
			ai.TargetX, ai.TargetY = ai.X, ai.Y
			return outboundPacket{}, false, false
		}
		ai.Moving = true
		ai.Motion = motion
		ai.ActiveSpeed = speed
		ai.LastMoveMs = nowMs
		ai.LastSyncMs = nowMs
		ai.NextMoveAt = nowMs + 280
		ai.StuckTicks = 0
		ai.LastWPDist = 0
		payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, motion, speed)
		if err != nil {
			ai.Moving = false
			ai.Motion = 1
			return outboundPacket{}, false, false
		}
		return outboundPacket{Name: "town_ai_user_move", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}, true, true
	}

	if len(ai.Waypoints) == 0 {
		if ai.TargetX == ai.X && ai.TargetY == ai.Y {
			ai.Moving = false
			ai.Motion = 1
			ai.StuckTicks = 0
			ai.LastWPDist = 0
			ai.PauseUntil = nowMs + ambientPauseDurationMs(ai.Behavior, rng)
			ai.NextMoveAt = ai.PauseUntil
			if payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, 1, speed); err == nil {
				return outboundPacket{Name: "town_ai_user_stop", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}, true, true
			}
			return outboundPacket{}, false, false
		}
		ai.Waypoints = planWalkablePathWithGrid(g, walkable, ai.X, ai.Y, ai.TargetX, ai.TargetY, rng)
		ai.StuckTicks = 0
		ai.LastWPDist = 0
		if len(ai.Waypoints) == 0 {
			ai.Moving = false
			ai.Motion = 1
			ai.PauseUntil = nowMs + ambientPauseDurationMs(ai.Behavior, rng)
			ai.NextMoveAt = ai.PauseUntil
			if payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, 1, speed); err == nil {
				return outboundPacket{Name: "town_ai_user_stop", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}, true, true
			}
			return outboundPacket{}, false, false
		}
	}

	dtMs := nowMs - ai.LastMoveMs
	if dtMs < 80 {
		return outboundPacket{}, false, true
	}
	if dtMs > 1200 {
		dtMs = 1200
	}
	ai.LastMoveMs = nowMs
	if ai.ActiveSpeed >= 100 {
		speed = ai.ActiveSpeed
	}

	wp := ai.Waypoints[0]
	dx := int32(wp[0]) - int32(ai.X)
	dy := int32(wp[1]) - int32(ai.Y)

	dtSec := float64(dtMs) / 1000.0
	vx := float64(speed) * 1.15
	vy := float64(speed) * 0.56
	if ai.Motion == 5 || ai.Motion == 6 || ai.Motion == 8 || ai.Motion == 9 {
		vx *= 0.85
		vy *= 0.85
	}
	maxStepX := int32(math.Round(vx * dtSec))
	if maxStepX < 1 {
		maxStepX = 1
	}
	maxStepY := int32(math.Round(vy * dtSec))
	if maxStepY < 1 {
		maxStepY = 1
	}

	absDX := dx
	if absDX < 0 {
		absDX = -absDX
	}
	absDY := dy
	if absDY < 0 {
		absDY = -absDY
	}

	var nx, ny uint16
	if absDX <= maxStepX && absDY <= maxStepY {
		nx, ny = wp[0], wp[1]
	} else {
		stepX := clampStepDelta(dx, maxStepX)
		stepY := clampStepDelta(dy, maxStepY)
		nx, ny = clampPointToWalkable(walkable, int32(ai.X)+stepX, int32(ai.Y)+stepY, nil)
	}

	stuck := nx == ai.X && ny == ai.Y
	ai.X, ai.Y = nx, ny

	remX := int32(wp[0]) - int32(ai.X)
	remY := int32(wp[1]) - int32(ai.Y)
	if remX < 0 {
		remX = -remX
	}
	if remY < 0 {
		remY = -remY
	}
	newDist := remX + remY
	if remX <= 8 && remY <= 6 {
		ai.X, ai.Y = wp[0], wp[1]
		ai.Waypoints = ai.Waypoints[1:]
		ai.StuckTicks = 0
		ai.LastWPDist = 0
	} else {
		if stuck || (ai.LastWPDist > 0 && newDist >= ai.LastWPDist-1 && dtMs >= 160) {
			ai.StuckTicks++
		} else {
			ai.StuckTicks = 0
		}
		ai.LastWPDist = newDist
	}

	if ai.StuckTicks >= 2 && ai.Behavior != aiBehaviorCrossMap {
		if escX, escY, ok := findInteriorEscapePoint(g, walkable, ai.X, ai.Y); ok {
			ai.Waypoints = planWalkablePathWithGrid(g, walkable, ai.X, ai.Y, escX, escY, rng)
			ai.TargetX, ai.TargetY = escX, escY
			ai.StuckTicks = 0
			ai.LastWPDist = 0
			if len(ai.Waypoints) > 0 {
				escMotion := townMoveMotion(int32(ai.Waypoints[0][0])-int32(ai.X), int32(ai.Waypoints[0][1])-int32(ai.Y))
				if escMotion != 1 {
					ai.Motion = escMotion
					ai.LastSyncMs = nowMs
					if payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, escMotion, speed); err == nil {
						return outboundPacket{Name: "town_ai_user_move", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}, true, true
					}
				}
			}
		}
		stuck = true
	}

	if len(ai.Waypoints) == 0 || stuck {
		ai.Waypoints = nil
		ai.TargetX, ai.TargetY = ai.X, ai.Y
		ai.Moving = false
		ai.Motion = 1
		ai.StuckTicks = 0
		ai.LastWPDist = 0
		ai.PauseUntil = nowMs + ambientPauseDurationMs(ai.Behavior, rng)
		ai.NextMoveAt = ai.PauseUntil
		payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, 1, speed)
		if err != nil {
			return outboundPacket{}, false, false
		}
		return outboundPacket{Name: "town_ai_user_stop", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}, true, true
	}

	nextWP := ai.Waypoints[0]
	newMotion := townMoveMotion(int32(nextWP[0])-int32(ai.X), int32(nextWP[1])-int32(ai.Y))
	if newMotion == 1 {
		ai.Waypoints = nil
		ai.TargetX, ai.TargetY = ai.X, ai.Y
		ai.Moving = false
		ai.Motion = 1
		ai.StuckTicks = 0
		ai.LastWPDist = 0
		ai.PauseUntil = nowMs + ambientPauseDurationMs(ai.Behavior, rng)
		ai.NextMoveAt = ai.PauseUntil
		payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, 1, speed)
		if err != nil {
			return outboundPacket{}, false, false
		}
		return outboundPacket{Name: "town_ai_user_stop", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}, true, true
	}
	if newMotion != ai.Motion || nowMs-ai.LastSyncMs >= 550 {
		ai.Motion = newMotion
		ai.LastSyncMs = nowMs
		payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, newMotion, speed)
		if err != nil {
			return outboundPacket{}, false, false
		}
		return outboundPacket{Name: "town_ai_user_move", Kind: 0, ID: protocol.NotiUserMove, Payload: payload}, true, true
	}
	return outboundPacket{}, false, true
}

func partyFormationTargetWithHeading(walkable [][4]int32, playerX, playerY uint16, dirX int32, slot int) (uint16, uint16) {
	if dirX >= 0 {
		dirX = 1
	} else {
		dirX = -1
	}
	offsets := [][2]int32{
		{-54, -16},
		{-92, 18},
		{-68, 32},
		{-112, -24},
	}
	off := offsets[slot%len(offsets)]
	return clampPointToWalkable(walkable, int32(playerX)+off[0]*dirX, int32(playerY)+off[1], nil)
}

func (m *townAIManager) updatePlayerHeading(playerX uint16) {
	if m.hasLastPlayerPos {
		dx := int32(playerX) - int32(m.lastPlayerX)
		if dx >= 12 {
			m.playerDirX = 1
		} else if dx <= -12 {
			m.playerDirX = -1
		}
	}
	m.lastPlayerX = playerX
	m.hasLastPlayerPos = true
}

func (m *townAIManager) stepPartyMembersLocked(town, area uint32, walkable [][4]int32, partyMembers []uint16, playerX, playerY uint16, nowMs, minCooldownMs int64) []outboundPacket {
	var pkts []outboundPacket
	dirX := m.playerDirX
	if dirX == 0 {
		dirX = 1
	}
	navGrid := m.getNavGrid(town, area, walkable)
	for slot, aid := range partyMembers {
		ai, ok := m.byID[aid]
		if !ok || ai == nil || ai.Town != town || ai.Area != area {
			continue
		}
		if !ai.Moving && nowMs < ai.NextMoveAt {
			continue
		}
		tx, ty := partyFormationTargetWithHeading(walkable, playerX, playerY, dirX, slot)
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
		if baseSpeed < 140 {
			baseSpeed = 148
		}
		if absDX <= 18 && absDY <= 12 {
			ai.TargetX, ai.TargetY, ai.Waypoints = ai.X, ai.Y, nil
			if ai.Moving {
				ai.Moving = false
				ai.Motion = 1
				if payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, 1, baseSpeed); err == nil {
					pkts = append(pkts, outboundPacket{Name: "town_ai_party_stop", Kind: 0, ID: protocol.NotiUserMove, Payload: payload})
				}
			}
			ai.NextMoveAt = nowMs + minCooldownMs
			continue
		}
		speed := baseSpeed
		if absDX > 140 || absDY > 52 {
			if speed < 175 {
				speed += 35
			}
			if speed > 210 {
				speed = 210
			}
		} else if speed < 145 {
			speed = 145
		}
		if !ai.Moving || math.Abs(float64(int32(ai.TargetX)-int32(tx))) > 24 || math.Abs(float64(int32(ai.TargetY)-int32(ty))) > 14 {
			ai.TargetX, ai.TargetY = tx, ty
			ai.Waypoints = planWalkablePathWithGrid(navGrid, walkable, ai.X, ai.Y, tx, ty, nil)
			ai.ActiveSpeed = speed
		}
		if pkt, emitted, _ := stepAIAlongPathWithGrid(navGrid, walkable, ai, speed, nowMs, nil); emitted {
			if !ai.Moving {
				ai.NextMoveAt = nowMs + minCooldownMs
			}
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
	m.updatePlayerHeading(playerX)
	return m.stepPartyMembersLocked(town, area, walkable, partyMembers, playerX, playerY, now.UnixMilli(), 260)
}

func (m *townAIManager) removeFromAreaRoster(town, area uint32, actorID uint16) {
	key := aiAreaKey(town, area)
	roster := m.areaRoster[key]
	if len(roster) == 0 {
		return
	}
	kept := roster[:0]
	for _, item := range roster {
		if item != nil && item.ActorID != actorID {
			kept = append(kept, item)
		}
	}
	m.areaRoster[key] = kept
}

func (m *townAIManager) transferAIAcrossPortal(srcTown, srcArea uint32, ai *townAIPlayer, portal *townAreaPOI, nowMs int64) (outboundPacket, bool) {
	if m == nil || ai == nil || portal == nil || !portal.CanCrossMap {
		return outboundPacket{}, false
	}
	payload, err := protocol.UserArea(portal.DestTown, portal.DestArea, protocol.AreaUser{
		ActorServerID: ai.ActorID,
		X:             portal.DestX,
		Y:             portal.DestY,
		Flags:         [3]byte{1, 1, 0},
	})
	if err != nil {
		return outboundPacket{}, false
	}
	m.removeFromAreaRoster(srcTown, srcArea, ai.ActorID)
	ai.Town = portal.DestTown
	ai.Area = portal.DestArea
	ai.X = portal.DestX
	ai.Y = portal.DestY
	ai.TargetX = portal.DestX
	ai.TargetY = portal.DestY
	ai.Waypoints = nil
	ai.Moving = false
	ai.Motion = 1
	ai.Behavior = aiBehaviorIdle
	ai.TargetPortal = nil
	ai.StuckTicks = 0
	ai.LastWPDist = 0
	ai.LastCrossMapMs = nowMs
	ai.PauseUntil = nowMs + 3200
	ai.NextMoveAt = ai.PauseUntil

	destKey := aiAreaKey(portal.DestTown, portal.DestArea)
	destRoster := m.areaRoster[destKey]
	if len(destRoster) >= 16 {
		evictIdx := -1
		for i, cand := range destRoster {
			if cand != nil && !cand.Moving {
				evictIdx = i
				break
			}
		}
		if evictIdx >= 0 {
			evicted := destRoster[evictIdx]
			destRoster = append(destRoster[:evictIdx], destRoster[evictIdx+1:]...)
			delete(m.byID, evicted.ActorID)
			delete(m.usedNames, evicted.Name)
		}
	}
	m.areaRoster[destKey] = append(destRoster, ai)
	return outboundPacket{Name: "town_ai_leave_area", Kind: 0, ID: 23, Payload: payload}, true
}

// DelayNextArrival defers Pass-3 portal newcomers until untilMs (used after area transitions).
func (m *townAIManager) DelayNextArrival(untilMs int64) {
	if m != nil && untilMs > m.nextArrivalMs {
		m.nextArrivalMs = untilMs
	}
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
	navGrid := m.getNavGrid(town, area, walkable)

	partySet := make(map[uint16]bool, len(partyMembers))
	for _, aid := range partyMembers {
		partySet[aid] = true
	}
	if hasPlayerPos {
		m.updatePlayerHeading(playerX)
		if len(partyMembers) > 0 {
			pkts = append(pkts, m.stepPartyMembersLocked(town, area, walkable, partyMembers, playerX, playerY, nowMs, 350)...)
		}
	}

	pois := m.areaPOIs[aiAreaKey(town, area)]
	var crossPortals []townAreaPOI
	if !isSeriaRoom {
		for _, p := range pois {
			if p.Kind == 2 && p.CanCrossMap {
				crossPortals = append(crossPortals, p)
			}
		}
	}

	occupied := make([][2]uint16, 0, len(visible)+1)
	if hasPlayerPos {
		occupied = append(occupied, [2]uint16{playerX, playerY})
	}
	ambientCount := 0
	for _, v := range visible {
		if v != nil {
			occupied = append(occupied, [2]uint16{v.X, v.Y})
			if !partySet[v.ActorID] {
				ambientCount++
			}
		}
	}

	// Pass 1: advance every currently moving ambient AI first so none ever
	// gets stranded and drifts through walls on the client.
	activeMoving := 0
	ambientPkts := 0
	for _, ai := range visible {
		if ai == nil || partySet[ai.ActorID] || !ai.Moving {
			continue
		}
		pkt, emitted, stillMoving := stepAIAlongPathWithGrid(navGrid, walkable, ai, ai.ActiveSpeed, nowMs, m.rng)
		if ai.Behavior == aiBehaviorCrossMap && ai.TargetPortal != nil {
			dx := int32(ai.X) - int32(ai.TargetPortal.PortalX)
			dy := int32(ai.Y) - int32(ai.TargetPortal.PortalY)
			if dx < 0 {
				dx = -dx
			}
			if dy < 0 {
				dy = -dy
			}
			if (dx <= 32 && dy <= 24) || (!ai.Moving && dx <= 56 && dy <= 40) {
				if leavePkt, ok := m.transferAIAcrossPortal(town, area, ai, ai.TargetPortal, nowMs); ok {
					pkts = append(pkts, leavePkt)
					ambientCount--
					ambientPkts++
					continue
				}
			} else if !ai.Moving {
				ai.Behavior = aiBehaviorIdle
				ai.TargetPortal = nil
			}
		}
		if emitted {
			pkts = append(pkts, pkt)
			ambientPkts++
		}
		if stillMoving && ai.Moving {
			activeMoving++
		}
	}

	// Pass 2: start ready idle ambient AIs within MaxMovingPerTick concurrency.
	start := m.rng.Intn(len(visible))
	for i := 0; i < len(visible) && activeMoving < maxMove && ambientPkts < maxMove; i++ {
		ai := visible[(start+i)%len(visible)]
		if ai == nil || partySet[ai.ActorID] || ai.Moving {
			continue
		}
		if nowMs < ai.NextMoveAt || nowMs < ai.PauseUntil {
			continue
		}
		others := make([][2]uint16, 0, len(occupied))
		for _, o := range occupied {
			if o != [2]uint16{ai.X, ai.Y} {
				others = append(others, o)
			}
		}
		var tx, ty, speed uint16
		var behavior byte
		if ai.Behavior == aiBehaviorCrossMap && ai.TargetPortal != nil && ai.TargetPortal.CanCrossMap {
			tx, ty = ai.TargetPortal.PortalX, ai.TargetPortal.PortalY
			speed = uint16(158 + m.rng.Intn(42))
			behavior = aiBehaviorCrossMap
		} else if !isSeriaRoom && len(crossPortals) > 0 && ambientCount >= 2 && nowMs-ai.LastCrossMapMs >= 20000 && m.rng.Intn(100) < 22 {
			portal := crossPortals[m.rng.Intn(len(crossPortals))]
			portalCopy := portal
			ai.TargetPortal = &portalCopy
			tx, ty = portal.PortalX, portal.PortalY
			speed = uint16(158 + m.rng.Intn(42))
			behavior = aiBehaviorCrossMap
		} else {
			ai.TargetPortal = nil
			tx, ty, speed, behavior = pickAmbientDestination(m.rng, walkable, pois, others, ai)
		}
		ai.TargetX, ai.TargetY = tx, ty
		ai.ActiveSpeed = speed
		ai.Behavior = behavior
		pkt, emitted, stillMoving := stepAIAlongPathWithGrid(navGrid, walkable, ai, speed, nowMs, m.rng)
		if emitted {
			pkts = append(pkts, pkt)
			ambientPkts++
			if stillMoving {
				activeMoving++
			}
		} else {
			ai.TargetPortal = nil
			ai.PauseUntil = nowMs + int64(1400+m.rng.Intn(2200))
			ai.NextMoveAt = ai.PauseUntil
		}
	}

	// Pass 3: periodically let an adjacent-area AI (or new traveler) walk in through a portal.
	maxPop := cfg.AreaPopulation
	if maxPop < 0 {
		maxPop = 0
	} else if maxPop > 30 {
		maxPop = 30
	}
	if !isSeriaRoom && cfg.Enabled && len(crossPortals) > 0 && ambientCount < maxPop+1 && nowMs >= m.nextArrivalMs {
		portal := crossPortals[m.rng.Intn(len(crossPortals))]
		destKey := aiAreaKey(portal.DestTown, portal.DestArea)
		var newcomer *townAIPlayer
		for _, cand := range m.areaRoster[destKey] {
			if cand != nil && !partySet[cand.ActorID] && !cand.Moving && nowMs-cand.LastCrossMapMs >= 10000 {
				newcomer = cand
				m.removeFromAreaRoster(portal.DestTown, portal.DestArea, cand.ActorID)
				break
			}
		}
		if newcomer == nil && ambientCount < maxPop {
			newcomer = m.spawnRandomAIWithLevelRange(town, area, portal.PortalX, portal.PortalY, cfg.MinLevel, cfg.MaxLevel)
		}
		if newcomer != nil {
			newcomer.Town = town
			newcomer.Area = area
			newcomer.X = portal.PortalX
			newcomer.Y = portal.PortalY
			newcomer.TargetX = portal.PortalX
			newcomer.TargetY = portal.PortalY
			newcomer.Waypoints = nil
			newcomer.Moving = false
			newcomer.Motion = 1
			newcomer.Behavior = aiBehaviorStroll
			newcomer.TargetPortal = nil
			newcomer.LastCrossMapMs = nowMs
			newcomer.PauseUntil = 0
			newcomer.NextMoveAt = 0

			currKey := aiAreaKey(town, area)
			m.areaRoster[currKey] = append(m.areaRoster[currKey], newcomer)

			if basicPayload, berr := m.BasicPacket(newcomer, m.channelCtx); berr == nil {
				if addPkt, aerr := m.AdditionPacket(newcomer, m.channelCtx); aerr == nil {
					if areaPayload, uerr := protocol.UserArea(town, area, protocol.AreaUser{
						ActorServerID: newcomer.ActorID,
						X:             newcomer.X,
						Y:             newcomer.Y,
						Flags:         newcomer.Flags,
					}); uerr == nil {
						pkts = append(pkts,
							outboundPacket{Name: "town_ai_enter_basic", Kind: 0, ID: 2, Payload: basicPayload},
							addPkt,
							outboundPacket{Name: "town_ai_enter_area", Kind: 0, ID: 23, Payload: areaPayload},
						)
						itx, ity, ispeed, ibeh := pickAmbientDestination(m.rng, walkable, pois, occupied, newcomer)
						newcomer.TargetX, newcomer.TargetY = itx, ity
						newcomer.ActiveSpeed = ispeed
						newcomer.Behavior = ibeh
						if movePkt, memitted, _ := stepAIAlongPathWithGrid(navGrid, walkable, newcomer, ispeed, nowMs, m.rng); memitted {
							pkts = append(pkts, movePkt)
						}
					}
				}
			}
			m.nextArrivalMs = nowMs + int64(7000+m.rng.Intn(7000))
		}
	}

	return pkts
}
