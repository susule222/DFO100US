package main

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"time"

	"dfolan/internal/catalog"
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

// PVF-verified combat CAICharacter templates (each verified to have [attack damage rate] > 0 and real [skill] entries).
var aiCombatTemplatesByProf = map[byte][]uint32{
	0:  {418, 417, 2503, 413, 414},
	1:  {5404, 5952, 5401, 5402},
	2:  {11303, 10405, 10407},
	3:  {15405, 15406, 15407},
	4:  {20410, 23002, 20409, 20411},
	5:  {26302, 29001},
	6:  {31301},
	7:  {35011, 36301},
	8:  {41301},
	9:  {902},
	10: {15903},
	11: {56300, 55806},
	12: {60901},
	13: {65001},
	14: {70003},
	15: {75002},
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

type townAIPlayer struct {
	ActorID     uint16
	Name        string
	Profession  byte
	Advancement byte
	Awakening   byte
	Level       byte
	Fame        uint32
	Equipment   []protocol.Equipment
	AICTemplate uint32
	Town        uint32
	Area        uint32
	X           uint16
	Y           uint16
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
		profCat:    profCat,
	}
	m.initEquipmentPools(eqCat)
	return m
}

func (m *townAIManager) initEquipmentPools(eqCat *inventory.EquipmentCatalog) {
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
			if fieldText(row.Fields, "[equipment type]") != "[weapon]" {
				continue
			}
			lv := byte(1)
			if v, ok := fieldInt(row.Fields, "[minimum level]"); ok && v > 0 && v <= 100 {
				lv = byte(v)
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
	actorID := m.nextActor
	m.nextActor++
	if m.nextActor >= 29999 {
		m.nextActor = townAIActorBase
	}
	for actorID == 0 || actorID >= 65535 || m.byID[actorID] != nil {
		actorID++
	}
	prof := byte(m.rng.Intn(16))
	level := byte(20 + m.rng.Intn(81)) // Lv 20..100
	adv, awaken := m.pickAdvancement(prof, level)
	name := randomAIPlayerName(m.rng, m.usedNames)

	var worn []protocol.Equipment
	if av, ok := aiWardrobeByProf[prof]; ok {
		pickAv := func(slot byte, pool []uint32) {
			if len(pool) > 0 {
				worn = append(worn, protocol.Equipment{Slot: slot, Item: pool[m.rng.Intn(len(pool))]})
			}
		}
		pickAv(1, av.Hair)
		pickAv(3, av.Coat)
		pickAv(4, av.Pants)
		pickAv(5, av.Shoes)
		pickAv(7, av.Belt)
	}
	if wep := m.pickWeapon(prof, level); wep != 0 {
		worn = append(worn, protocol.Equipment{Slot: 12, Item: wep})
	}
	if len(m.titles) > 0 && m.rng.Intn(3) != 0 {
		worn = append(worn, protocol.Equipment{Slot: 13, Item: m.titles[m.rng.Intn(len(m.titles))]})
	}

	aicPool := aiCombatTemplatesByProf[prof]
	var aicID uint32 = 418
	if len(aicPool) > 0 {
		aicID = aicPool[m.rng.Intn(len(aicPool))]
	}
	fame := uint32(int(level)*95 + 800 + m.rng.Intn(4200))

	ai := &townAIPlayer{
		ActorID:     actorID,
		Name:        name,
		Profession:  prof,
		Advancement: adv,
		Awakening:   awaken,
		Level:       level,
		Fame:        fame,
		Equipment:   worn,
		AICTemplate: aicID,
		Town:        town,
		Area:        area,
		X:           x,
		Y:           y,
		Flags:       [3]byte{0, 1, 1},
		NextMoveAt:  time.Now().UnixMilli() + int64(800+m.rng.Intn(1600)),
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
	if m == nil {
		return nil
	}
	seen := make(map[uint16]bool, 8)
	visible := make([]*townAIPlayer, 0, 8)

	// 1. Place AI party members first so they always accompany the player in town.
	for i, aid := range partyMembers {
		ai, ok := m.byID[aid]
		if !ok || ai == nil {
			continue
		}
		if ai.Town != town || ai.Area != area {
			x, y := scatterPointAroundPlayer(walkable, playerX, playerY, i, m.rng)
			ai.Town, ai.Area, ai.X, ai.Y = town, area, x, y
		} else {
			ai.X, ai.Y = clampPointToWalkable(walkable, int32(ai.X), int32(ai.Y), nil)
		}
		seen[aid] = true
		visible = append(visible, ai)
	}

	if isSeriaRoom {
		return visible
	}

	// 2. Include persistent roster for this open town area, topping up to townAIDefaultAreaPop.
	key := aiAreaKey(town, area)
	roster := m.areaRoster[key]
	kept := roster[:0]
	for _, ai := range roster {
		if ai == nil {
			continue
		}
		kept = append(kept, ai)
		if !seen[ai.ActorID] {
			ai.Town, ai.Area = town, area
			ai.X, ai.Y = clampPointToWalkable(walkable, int32(ai.X), int32(ai.Y), nil)
			seen[ai.ActorID] = true
			visible = append(visible, ai)
		}
	}
	for len(visible) < townAIDefaultAreaPop {
		x, y := scatterPointAroundPlayer(walkable, playerX, playerY, len(visible), m.rng)
		ai := m.spawnRandomAI(town, area, x, y)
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

// TickMovement picks up to 2 ready AI players in the player's current town area,
// moves them naturally within the walkable bounds, and returns NOTI 22 UserMove frames.
func (m *townAIManager) TickMovement(town, area uint32, walkable [][4]int32, isSeriaRoom bool, partyMembers []uint16, now time.Time) []outboundPacket {
	if m == nil {
		return nil
	}
	visible := m.VisibleInArea(town, area, isSeriaRoom, partyMembers)
	if len(visible) == 0 {
		return nil
	}
	nowMs := now.UnixMilli()
	var pkts []outboundPacket
	moved := 0
	start := m.rng.Intn(len(visible))
	for i := 0; i < len(visible) && moved < 2; i++ {
		ai := visible[(start+i)%len(visible)]
		if ai == nil || nowMs < ai.NextMoveAt {
			continue
		}
		dx := int32(m.rng.Intn(181)) - 90
		if dx > -35 && dx < 35 {
			if dx < 0 {
				dx = -55
			} else {
				dx = 55
			}
		}
		dy := int32(m.rng.Intn(53)) - 26
		nx, ny := clampPointToWalkable(walkable, int32(ai.X)+dx, int32(ai.Y)+dy, nil)
		ai.NextMoveAt = nowMs + int64(2200+m.rng.Intn(3000))
		if nx == ai.X && ny == ai.Y {
			continue
		}
		ai.X, ai.Y = nx, ny
		payload, err := protocol.UserMove(ai.ActorID, ai.X, ai.Y, 1, 100)
		if err != nil {
			continue
		}
		pkts = append(pkts, outboundPacket{Name: "town_ai_user_move", Kind: 0, ID: protocol.NotiUserMove, Payload: payload})
		moved++
	}
	return pkts
}
