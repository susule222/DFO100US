package catalog

import (
	"dfolan/internal/catalog/pvf"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const PoongjinTrainingRoomID uint32 = 5000

type DungeonRoom struct {
	X, Y        byte
	Map         uint32
	Boss        bool
	LayeredMaps []uint32 `json:"layered_maps,omitempty"`
}
type DestroyObjectClearCondition struct {
	Template uint32 `json:"template"`
	Count    int    `json:"count"`
}
type DungeonMaze struct {
	Index               byte   `json:"index"`
	Quest               uint16 `json:"quest"`
	Size, Start, Boss   [2]byte
	Rooms               []DungeonRoom                 `json:"rooms"`
	ClearDestroyObjects []DestroyObjectClearCondition `json:"clear_destroy_objects,omitempty"`
	Pending             []string                      `json:"pending,omitempty"`
}
type DungeonWarp struct {
	From [2]int8 `json:"from"`
	To   [2]byte `json:"to"`
}
type DungeonDefinition struct {
	ID                       uint32       `json:"id"`
	Script                   ScriptRecord `json:"script"`
	MinimumLevel, BasisLevel uint32
	Tutorial, NoFatigue      bool
	DungeonType              string        `json:"dungeon_type,omitempty"`
	MoveEvenEnemy            bool          `json:"move_even_enemy,omitempty"`
	MovableEvenBossDie       bool          `json:"movable_even_boss_die,omitempty"`
	DontKillMobWhenBossDie   bool          `json:"dont_kill_mob_when_boss_die,omitempty"`
	Tournament               bool          `json:"tournament,omitempty"`
	Warps                    []DungeonWarp `json:"warps,omitempty"`
	Mazes                    []DungeonMaze `json:"mazes"`
}

func (d DungeonDefinition) IsLostLand() bool {
	return d.DungeonType == "lost land"
}

// SingleDifficulty reports whether the dungeon script declares `[difficulty size] 1`,
// meaning only difficulty 0 (Normal) can be entered by the client.
func (d DungeonDefinition) SingleDifficulty() bool {
	cells := d.Script.Cells
	for i := 0; i+1 < len(cells); i++ {
		if cells[i].Type == 3 && cells[i].Text == "[difficulty size]" &&
			cells[i+1].Type == 0 && cells[i+1].Value == 1 {
			return true
		}
	}
	return false
}

// IsHellDungeon reports whether the dungeon script declares `[hell dungeon] 1`
// (either at top-level or inside a `[maze info]` block).
func (d DungeonDefinition) IsHellDungeon() bool {
	cells := d.Script.Cells
	for i := 0; i+1 < len(cells); i++ {
		if cells[i].Type == 3 && cells[i].Text == "[hell dungeon]" &&
			cells[i+1].Type == 0 && cells[i+1].Value == 1 {
			return true
		}
	}
	return false
}

// IsInfernoDungeon reports whether the dungeon script declares `[inferno dungeon]`
// (dedicated Temporal Rift / Inferno Mode dungeons whose boss room serves as the Hell room).
func (d DungeonDefinition) IsInfernoDungeon() bool {
	for _, c := range d.Script.Cells {
		if c.Type == 3 && c.Text == "[inferno dungeon]" {
			return true
		}
	}
	return false
}

// DungeonRequiredItem describes one required entry consumable declared by a
// dungeon's `[required item]` section.
type DungeonRequiredItem struct {
	Template uint32 `json:"template"`
	Count    uint32 `json:"count"`
}

// HellPartyRequiredItemCount returns the explicit `[hell party required item count]`
// value when present and positive, or 0 otherwise.
func (d DungeonDefinition) HellPartyRequiredItemCount() uint32 {
	cells := d.Script.Cells
	for i := 0; i+1 < len(cells); i++ {
		if cells[i].Type == 3 && cells[i].Text == "[hell party required item count]" &&
			cells[i+1].Type == 0 && cells[i+1].Value > 0 {
			return uint32(cells[i+1].Value)
		}
	}
	return 0
}

// HellLegendRequiredItemCount returns the explicit
// `[hell legend party required item count]` value when present and positive, or 0 otherwise.
func (d DungeonDefinition) HellLegendRequiredItemCount() uint32 {
	cells := d.Script.Cells
	for i := 0; i+1 < len(cells); i++ {
		if cells[i].Type == 3 && cells[i].Text == "[hell legend party required item count]" &&
			cells[i+1].Type == 0 && cells[i+1].Value > 0 {
			return uint32(cells[i+1].Value)
		}
	}
	return 0
}

// HellPartyRequiredItemCountAdd parses `[hell party required item count add] <mode> <count>`.
func (d DungeonDefinition) HellPartyRequiredItemCountAdd() (int32, uint32, bool) {
	cells := d.Script.Cells
	for i := 0; i+2 < len(cells); i++ {
		if cells[i].Type == 3 && cells[i].Text == "[hell party required item count add]" &&
			cells[i+1].Type == 0 && cells[i+2].Type == 0 && cells[i+2].Value > 0 {
			return cells[i+1].Value, uint32(cells[i+2].Value), true
		}
	}
	return 0, 0, false
}

// RequiredItems parses `[required item] ... [/required item]` entries.
// Standard US100 format is stride-3 tuples: `<itemID> <count> <consumeFlag>`.
// Falls back to stride-2 (`<itemID> <count>`) if the integer count is not divisible by 3.
func (d DungeonDefinition) RequiredItems() []DungeonRequiredItem {
	cells := d.Script.Cells
	var out []DungeonRequiredItem
	for i := 0; i < len(cells); i++ {
		if cells[i].Type != 3 || cells[i].Text != "[required item]" {
			continue
		}
		var vals []int32
		for i++; i < len(cells) && cells[i].Type != 3; i++ {
			if cells[i].Type == 0 {
				vals = append(vals, cells[i].Value)
			}
		}
		if i < len(cells) && cells[i].Type == 3 && cells[i].Text != "[/required item]" {
			i--
		}
		if len(vals) == 0 {
			continue
		}
		stride := 3
		if len(vals)%3 != 0 && len(vals)%2 == 0 {
			stride = 2
		}
		for j := 0; j+stride <= len(vals); j += stride {
			id, cnt := vals[j], vals[j+1]
			if id > 0 && cnt > 0 {
				out = append(out, DungeonRequiredItem{Template: uint32(id), Count: uint32(cnt)})
			}
		}
	}
	return out
}

// IsGuidanceOfWisdom reports whether the dungeon declares `[dungeon type] "guidance of wisdom"`.
func (d DungeonDefinition) IsGuidanceOfWisdom() bool {
	return d.DungeonType == "guidance of wisdom"
}

// IsParticularHell reports whether the dungeon declares `[dungeon type] "particular hell"`.
func (d DungeonDefinition) IsParticularHell() bool {
	return d.DungeonType == "particular hell"
}

// DefaultHellPartyCost returns the base Hell Party ticket count verified from
// DFO_unpacked.exe (0x14520c770): explicit `[hell party required item count]`
// if positive, otherwise `((minLevel - 45) * 40) / 100 + 10` clamped to >= 1.
func (d DungeonDefinition) DefaultHellPartyCost() uint32 {
	if n := d.HellPartyRequiredItemCount(); n > 0 {
		return n
	}
	cost := ((int(d.MinimumLevel)-45)*40)/100 + 10
	if cost < 1 {
		return 1
	}
	return uint32(cost)
}

func isMazeBlockBoundary(tok pvf.Token) bool {
	if tok.Type != 3 {
		return false
	}
	switch strings.ToLower(tok.Text) {
	case "[maze info]", "[/maze info]", "[beast dungeon]":
		return true
	}
	return false
}

func (d DungeonDefinition) mazeCells(mazeIndex byte) []pvf.Token {
	cells := d.Script.Cells
	var idx int
	for i := 0; i < len(cells); i++ {
		if cells[i].Type != 3 || cells[i].Text != "[maze info]" {
			continue
		}
		start := i + 1
		i++
		for i < len(cells) && !isMazeBlockBoundary(cells[i]) {
			i++
		}
		if idx == int(mazeIndex) {
			return cells[start:i]
		}
		idx++
		i--
	}
	return nil
}

// SealDoorPos returns the `[seal door pos]` coordinates declared inside the
// mazeIndex-th `[maze info]` block, if present and valid.
func (d DungeonDefinition) SealDoorPos(mazeIndex byte) ([2]byte, bool) {
	c := d.mazeCells(mazeIndex)
	if len(c) == 0 {
		return [2]byte{}, false
	}
	pos, err := dungeonPair(sectionCells(c, "[seal door pos]"))
	if err != nil {
		return [2]byte{}, false
	}
	return pos, true
}

// SealDoorMapIndex returns the `[seal door map index]` map ID declared inside
// the mazeIndex-th `[maze info]` block (the dedicated Hell Party room map that
// embeds the area's [special passive object] [hellparty] sealing pillar).
func (d DungeonDefinition) SealDoorMapIndex(mazeIndex byte) (uint32, bool) {
	c := d.mazeCells(mazeIndex)
	vals := sectionCells(c, "[seal door map index]")
	if len(vals) > 0 && vals[0].Type == 0 && vals[0].Value > 0 {
		return uint32(vals[0].Value), true
	}
	return 0, false
}

// MazeEscapesHell reports whether the mazeIndex-th `[maze info]` block declares
// `[escape hell] 1` (scenario mazes that suppress Hell Party encounters).
func (d DungeonDefinition) MazeEscapesHell(mazeIndex byte) bool {
	c := d.mazeCells(mazeIndex)
	for i := 0; i+1 < len(c); i++ {
		if c[i].Type == 3 && c[i].Text == "[escape hell]" &&
			c[i+1].Type == 0 && c[i+1].Value == 1 {
			return true
		}
	}
	return false
}

func (d DungeonDefinition) AllowsWarp(from, to [2]byte) bool {
	fx, fy := int8(from[0]), int8(from[1])
	for _, w := range d.Warps {
		if w.To == to && (w.From == [2]int8{fx, fy} || w.From == [2]int8{-1, -1}) {
			return true
		}
	}
	return false
}

type DungeonCatalog struct {
	Source   pvf.ArchiveSnapshot          `json:"source"`
	Dungeons map[uint32]DungeonDefinition `json:"dungeons"`
	Maps     map[uint32]ScriptRecord      `json:"maps"`
	// Expanded routes were checked against the archive and all their room
	// packets. A source maze is never renumbered when another maze is pending.
	Expanded map[uint32][]byte     `json:"validated_extra_routes,omitempty"`
	Gates    map[uint32][]GateNode `json:"source_gate_nodes,omitempty"`
}

func dungeonPair(c []pvf.Token) (r [2]byte, e error) {
	if len(c) != 2 {
		return r, fmt.Errorf("coordinate pair required")
	}
	for i, v := range c {
		if v.Type != 0 || v.Value < 0 || v.Value > 255 {
			return r, fmt.Errorf("invalid coordinate")
		}
		r[i] = byte(v.Value)
	}
	return r, nil
}

func dungeonPairs(c []pvf.Token) ([][2]byte, error) {
	if len(c) < 2 || len(c)%2 != 0 {
		return nil, fmt.Errorf("coordinate pair required")
	}
	out := make([][2]byte, 0, len(c)/2)
	for i := 0; i < len(c); i += 2 {
		p, err := dungeonPair(c[i : i+2])
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
func parseDungeonWarps(cells []pvf.Token) []DungeonWarp {
	var warps []DungeonWarp
	inBlock := false
	hasSrc := false
	var src [2]int8
	for i := 0; i < len(cells); i++ {
		if cells[i].Type != 3 {
			continue
		}
		switch cells[i].Text {
		case "[warp map condition]":
			inBlock = true
			hasSrc = false
		case "[/warp map condition]":
			inBlock = false
			hasSrc = false
		case "[source grid pos]":
			if !inBlock || i+2 >= len(cells) || cells[i+1].Type != 0 || cells[i+2].Type != 0 {
				continue
			}
			x, y := cells[i+1].Value, cells[i+2].Value
			if x >= -1 && x <= 127 && y >= -1 && y <= 127 {
				src = [2]int8{int8(x), int8(y)}
				hasSrc = true
			}
		case "[dest grid pos]":
			if !inBlock || !hasSrc || i+2 >= len(cells) || cells[i+1].Type != 0 || cells[i+2].Type != 0 {
				continue
			}
			x, y := cells[i+1].Value, cells[i+2].Value
			if x >= 0 && x <= 255 && y >= 0 && y <= 255 {
				warps = append(warps, DungeonWarp{From: src, To: [2]byte{byte(x), byte(y)}})
				hasSrc = false
			}
		}
	}
	return warps
}

func parseClearDestroyObjects(cells []pvf.Token) []DestroyObjectClearCondition {
	var out []DestroyObjectClearCondition
	indexByTemplate := map[uint32]int{}
	inClearCondition := false
	inDestroyObject := false
	for i := 0; i < len(cells); i++ {
		if cells[i].Type == 3 {
			switch cells[i].Text {
			case "[clear condition]":
				inClearCondition = true
				inDestroyObject = false
			case "[/clear condition]":
				inClearCondition = false
				inDestroyObject = false
			case "[destroy object]":
				inDestroyObject = inClearCondition
			default:
				inDestroyObject = false
			}
			continue
		}
		if inClearCondition && inDestroyObject && cells[i].Type == 0 && i+1 < len(cells) && cells[i+1].Type == 0 {
			tplVal := cells[i].Value
			cntVal := cells[i+1].Value
			i++
			if tplVal <= 0 || cntVal <= 0 {
				continue
			}
			tpl := uint32(tplVal)
			cnt := int(cntVal)
			if idx, ok := indexByTemplate[tpl]; ok {
				out[idx].Count += cnt
			} else {
				indexByTemplate[tpl] = len(out)
				out = append(out, DestroyObjectClearCondition{Template: tpl, Count: cnt})
			}
		}
	}
	return out
}

func ParseDungeon(id uint32, s ScriptRecord) (DungeonDefinition, error) {
	d := DungeonDefinition{ID: id, Script: s}
	minV := sectionCells(s.Cells, "[minimum required level]")
	if len(minV) != 1 || minV[0].Type != 0 || minV[0].Value < 1 {
		return d, fmt.Errorf("invalid [minimum required level]")
	}
	d.MinimumLevel = uint32(minV[0].Value)
	basisV := sectionCells(s.Cells, "[basis level]")
	if len(basisV) > 0 {
		if len(basisV) != 1 || basisV[0].Type != 0 || basisV[0].Value < 1 {
			return d, fmt.Errorf("invalid [basis level]")
		}
		d.BasisLevel = uint32(basisV[0].Value)
	} else {
		// Some non-combat special dungeons (e.g. PoongjinTrainingRoom 5000) omit
		// [basis level] and declare [recommended level] instead.
		d.BasisLevel = d.MinimumLevel
		if recV := sectionCells(s.Cells, "[recommended level]"); len(recV) > 0 && recV[0].Type == 0 && recV[0].Value >= 1 {
			d.BasisLevel = uint32(recV[0].Value)
		}
	}
	for _, c := range s.Cells {
		if c.Type == 3 {
			d.Tutorial = d.Tutorial || c.Text == "[tutorial dungeon]"
			d.NoFatigue = d.NoFatigue || c.Text == "[no fatigue]"
		}
	}
	if id == PoongjinTrainingRoomID {
		d.NoFatigue = true
	}
	if v := sectionCells(s.Cells, "[dungeon type]"); len(v) == 1 && v[0].Type == 6 {
		d.DungeonType = v[0].Text
	}
	for _, pair := range []struct {
		name string
		dst  *bool
	}{
		{"[move map even enemy]", &d.MoveEvenEnemy},
		{"[movable even boss die]", &d.MovableEvenBossDie},
		{"[dont kill mob when boss die]", &d.DontKillMobWhenBossDie},
		{"[tournament dungeon]", &d.Tournament},
	} {
		v := sectionCells(s.Cells, pair.name)
		if len(v) == 1 && v[0].Type == 0 && v[0].Value == 1 {
			*pair.dst = true
		}
	}
	d.Warps = parseDungeonWarps(s.Cells)
	for i := 0; i < len(s.Cells); i++ {
		if s.Cells[i].Type != 3 || s.Cells[i].Text != "[maze info]" {
			continue
		}
		start := i + 1
		i++
		for i < len(s.Cells) && !isMazeBlockBoundary(s.Cells[i]) {
			i++
		}
		c := s.Cells[start:i]
		i--
		if len(d.Mazes) >= 256 {
			return d, fmt.Errorf("too many mazes")
		}
		m := DungeonMaze{
			Index:               byte(len(d.Mazes)),
			ClearDestroyObjects: parseClearDestroyObjects(c),
		}
		q := sectionCells(c, "[quest connection]")
		if len(q) > 0 {
			if len(q) != 3 || q[0].Type != 0 || q[0].Value != 0 || q[1].Type != 0 || q[1].Value < 1 || q[1].Value > 65535 || q[2].Type != 0 || q[2].Value < -1 {
				m.Pending = append(m.Pending, "unsupported quest connection")
			} else {
				m.Quest = uint16(q[1].Value)
			}
		}
		hasBoss := false
		if v, e := dungeonPair(sectionCells(c, "[size]")); e != nil {
			m.Pending = append(m.Pending, "[size]: "+e.Error())
		} else {
			m.Size = v
		}
		var startCandidates, bossCandidates [][2]byte
		if v, e := dungeonPairs(sectionCells(c, "[start map]")); e != nil {
			m.Pending = append(m.Pending, "[start map]: "+e.Error())
		} else {
			startCandidates = v
			m.Start = v[0]
		}
		if v, e := dungeonPairs(sectionCells(c, "[boss map]")); e != nil {
			m.Pending = append(m.Pending, "[boss map]: "+e.Error())
		} else {
			bossCandidates = v
			m.Boss = v[0]
			hasBoss = true
		}
		nodes := sectionCells(c, "[map specification]")
		if len(nodes) == 0 {
			if mapID := tournamentMapID(id); d.Tournament && mapID != 0 && hasBoss && m.Start[0] < m.Size[0] && m.Start[1] < m.Size[1] {
				m.Rooms = append(m.Rooms, DungeonRoom{X: m.Start[0], Y: m.Start[1], Map: mapID, Boss: true})
			} else {
				m.Pending = append(m.Pending, "unsupported room specification")
			}
		} else {
			var order [][2]byte
			seenXY := map[[2]byte]bool{}
			normalByXY := map[[2]byte]uint32{}
			bossByXY := map[[2]byte]uint32{}
			layeredByXY := map[[2]byte][]uint32{}
			validSpec := true
			for j := 0; j < len(nodes); {
				label := nodes[j]
				if label.Type != 6 || (label.Text != "map" && label.Text != "boss" && label.Text != "layered") || j+3 >= len(nodes) {
					m.Pending = append(m.Pending, "invalid room specification")
					validSpec = false
					break
				}
				xy, e := dungeonPair(nodes[j+1 : j+3])
				if e != nil || xy[0] >= m.Size[0] || xy[1] >= m.Size[1] {
					m.Pending = append(m.Pending, "invalid room specification")
					validSpec = false
					break
				}
				k := j + 3
				var mapIDs []uint32
				for k < len(nodes) && nodes[k].Type == 0 {
					if nodes[k].Value <= 0 {
						validSpec = false
						break
					}
					mapIDs = append(mapIDs, uint32(nodes[k].Value))
					k++
				}
				if !validSpec || len(mapIDs) == 0 {
					m.Pending = append(m.Pending, "invalid room specification")
					validSpec = false
					break
				}
				switch label.Text {
				case "layered":
					layeredByXY[xy] = append(layeredByXY[xy], mapIDs...)
				case "map":
					if !seenXY[xy] {
						seenXY[xy] = true
						order = append(order, xy)
					}
					if _, exists := normalByXY[xy]; !exists {
						normalByXY[xy] = mapIDs[0]
					}
				case "boss":
					if !seenXY[xy] {
						seenXY[xy] = true
						order = append(order, xy)
					}
					if _, exists := bossByXY[xy]; !exists {
						bossByXY[xy] = mapIDs[0]
					}
				}
				j = k
			}
			if validSpec {
				if hasBoss && len(bossCandidates) > 1 {
					picked := false
					for _, cand := range bossCandidates {
						if _, ok := bossByXY[cand]; ok {
							m.Boss = cand
							picked = true
							break
						}
					}
					if !picked {
						for _, cand := range bossCandidates {
							if seenXY[cand] {
								m.Boss = cand
								break
							}
						}
					}
				}
				if len(startCandidates) > 1 {
					for _, cand := range startCandidates {
						if seenXY[cand] {
							m.Start = cand
							break
						}
					}
				}
				for _, xy := range order {
					var mapID uint32
					var isBoss bool
					if hasBoss && xy == m.Boss {
						isBoss = true
						if id, ok := bossByXY[xy]; ok {
							mapID = id
						} else {
							mapID = normalByXY[xy]
						}
					} else if id, ok := normalByXY[xy]; ok {
						mapID = id
					} else {
						mapID = bossByXY[xy]
						isBoss = true
					}
					m.Rooms = append(m.Rooms, DungeonRoom{X: xy[0], Y: xy[1], Map: mapID, Boss: isBoss})
				}
			}
			if validSpec && len(layeredByXY) > 0 {
				attached := map[[2]byte]bool{}
				for idx := range m.Rooms {
					xy := [2]byte{m.Rooms[idx].X, m.Rooms[idx].Y}
					if layers, ok := layeredByXY[xy]; ok {
						m.Rooms[idx].LayeredMaps = append(m.Rooms[idx].LayeredMaps, layers...)
						attached[xy] = true
					}
				}
				for xy := range layeredByXY {
					if !attached[xy] {
						m.Pending = append(m.Pending, "layered room without base room")
						break
					}
				}
			}
		}
		d.Mazes = append(d.Mazes, m)
	}
	if len(d.Mazes) == 0 {
		return d, fmt.Errorf("no source maze")
	}
	return d, nil
}

func tournamentMapID(dungeonID uint32) uint32 {
	switch dungeonID {
	case 120:
		return 17100 // Map/Tournament/yellowdragon_00.map
	case 121:
		return 17101 // Map/Tournament/bluedragon_00.map
	case 122:
		return 17102 // Map/Tournament/blackdragon_00.map
	case 123:
		return 95265 // Map/Tournament/r_yellowdragon_00.map (2nd Awakening step 3)
	case 124:
		return 95266 // Map/Tournament/r_bluedragon_00.map (2nd Awakening step 5)
	default:
		return 0
	}
}
func ImportDungeons(a *pvf.Archive, ids []uint32) (DungeonCatalog, error) {
	return importDungeons(a, ids, ParseDungeon)
}

func importDungeons(a *pvf.Archive, ids []uint32, parse func(uint32, ScriptRecord) (DungeonDefinition, error)) (DungeonCatalog, error) {
	out := DungeonCatalog{Source: a.Snapshot(), Dungeons: map[uint32]DungeonDefinition{}, Maps: map[uint32]ScriptRecord{}}
	indices := make([]map[uint32]string, 2)
	for i, name := range []string{"list/dungeon.lst", "list/map.lst"} {
		s, e := ReadScript(a, name)
		if e != nil {
			return out, e
		}
		rows, e := ParseIndex(s.Cells)
		if e != nil {
			return out, e
		}
		indices[i] = map[uint32]string{}
		for _, r := range rows {
			indices[i][r.ID] = r.Path
		}
	}
	for _, id := range ids {
		name, ok := indices[0][id]
		if !ok {
			return out, fmt.Errorf("unknown dungeon %d", id)
		}
		s, e := ResolveScript(a, name)
		if e != nil {
			return out, e
		}
		d, e := parse(id, s)
		if e != nil {
			return out, e
		}
		out.Dungeons[id] = d
		for _, m := range d.Mazes {
			for _, r := range m.Rooms {
				mapIDs := make([]uint32, 0, 1+len(r.LayeredMaps))
				mapIDs = append(mapIDs, r.Map)
				mapIDs = append(mapIDs, r.LayeredMaps...)
				for _, mapID := range mapIDs {
					if mapID == 0 {
						continue
					}
					if _, ok := out.Maps[mapID]; ok {
						continue
					}
					name, ok := indices[1][mapID]
					if !ok {
						return out, fmt.Errorf("unknown map %d", mapID)
					}
					s, e := ResolveScript(a, name)
					if e != nil {
						return out, e
					}
					out.Maps[mapID] = s
				}
			}
			if sealMapID, ok := d.SealDoorMapIndex(m.Index); ok && sealMapID != 0 {
				if _, exists := out.Maps[sealMapID]; !exists {
					if name, ok := indices[1][sealMapID]; ok {
						s, e := ResolveScript(a, name)
						if e != nil {
							return out, e
						}
						out.Maps[sealMapID] = s
					}
				}
			}
		}
	}
	return out, nil
}
func LoadDungeons(path string) (DungeonCatalog, error) {
	var c DungeonCatalog
	b, e := os.ReadFile(path)
	if e != nil {
		return c, e
	}
	if e = json.Unmarshal(b, &c); e != nil {
		return c, e
	}
	if len(c.Source.Checksum) != 64 || len(c.Dungeons) == 0 {
		return c, fmt.Errorf("invalid dungeon catalog")
	}
	for id, d := range c.Dungeons {
		if id != d.ID {
			return c, fmt.Errorf("dungeon key mismatch")
		}
		parsed, e := ParseDungeon(id, d.Script)
		if e != nil {
			return c, e
		}
		for i := range parsed.Mazes {
			if len(parsed.Mazes[i].Pending) != 0 {
				continue
			}
			for _, r := range parsed.Mazes[i].Rooms {
				if r.Map != 0 {
					if _, ok := c.Maps[r.Map]; !ok {
						parsed.Mazes[i].Pending = append(parsed.Mazes[i].Pending, "missing imported map")
						break
					}
				}
			}
		}
		c.Dungeons[id] = parsed
		if routes, ok := c.Expanded[id]; ok {
			seen := map[byte]bool{}
			for _, n := range routes {
				if int(n) >= len(parsed.Mazes) || len(parsed.Mazes[n].Pending) != 0 || seen[n] {
					return c, fmt.Errorf("invalid validated route %d/%d", id, n)
				}
				seen[n] = true
			}
			for i := range parsed.Mazes {
				if !seen[byte(i)] {
					parsed.Mazes[i].Pending = append(parsed.Mazes[i].Pending, "route not validated")
				}
			}
			c.Dungeons[id] = parsed
		}
	}
	return c, nil
}
