package dungeon

import (
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"sort"
)

// HellGatePillarTemplate is the classic Hell Party sealing pillar object ID
// verified in US100 PVF etc/randomhell.etc and map/counterattack_r/21451_hell.map.
const (
	HellGatePillarTemplate  uint32 = 30528
	TimeGateHellPillarLeft  uint32 = 16012
	TimeGateHellPillarRight uint32 = 16013
	TimeGateHellCrackObject uint32 = 16057
)

// Verified US100 PVF etc/hellparty.etc demon template IDs.
var hellPartyDemons = []uint32{
	10618, 25617, 15603, 10620, 20611, 15606, 10601, 10621, 30004, 10626, 30003,
}

type hellAPCTier struct {
	minLv, maxLv int
	normal       []uint32
	leader       []uint32
}

// Verified US100 PVF etc/randomhell.etc [apc list] tiers.
var hellPartyAPCTiers = []hellAPCTier{
	{
		minLv:  1,
		maxLv:  60,
		normal: []uint32{125, 126, 127, 128, 18, 78, 79, 80, 81, 82, 92, 96, 97, 99, 100, 101, 102},
		leader: []uint32{17, 19, 45, 77, 91, 93, 94, 95},
	},
	{
		minLv:  61,
		maxLv:  70,
		normal: []uint32{125, 126, 127, 128, 31, 32, 34, 36, 37, 38, 39, 40, 41},
		leader: []uint32{33, 35, 42, 43, 44},
	},
	{
		minLv:  71,
		maxLv:  80,
		normal: []uint32{116, 117, 118, 119, 120, 135, 136, 137, 138, 139, 140, 162},
		leader: []uint32{108, 109, 110, 111, 112, 113, 114, 115},
	},
	{
		minLv:  81,
		maxLv:  85,
		normal: []uint32{125, 126, 127, 128, 151, 152, 153, 154, 165, 161, 164},
		leader: []uint32{155, 157, 159, 163},
	},
	{
		minLv:  86,
		maxLv:  120,
		normal: []uint32{125, 126, 127, 128, 176, 177, 167, 168, 170, 171, 173, 174},
		leader: []uint32{166, 169, 172, 175},
	},
}

func hellAPCPoolForLevel(lv int) hellAPCTier {
	for _, tier := range hellPartyAPCTiers {
		if lv >= tier.minLv && lv <= tier.maxLv {
			return tier
		}
	}
	return hellPartyAPCTiers[len(hellPartyAPCTiers)-1]
}

// IsDedicatedHellDungeon reports whether the run is a dedicated Hell/Rift/Wisdom
// dungeon whose boss room natively serves as the Hell encounter without a
// classic Path B random-hell sealing pillar.
func (s *Session) IsDedicatedHellDungeon() bool {
	return s != nil && (s.Definition.IsInfernoDungeon() || s.Definition.IsParticularHell() || s.Definition.IsGuidanceOfWisdom())
}

// MarkHellPillarBroken records that the Hell Party sealing pillar in roomMap
// has been destroyed so revisiting the room does not respawn it.
func (s *Session) MarkHellPillarBroken(roomMap uint32) {
	if s == nil || roomMap == 0 {
		return
	}
	if s.HellPillarBroken == nil {
		s.HellPillarBroken = map[uint32]bool{}
	}
	s.HellPillarBroken[roomMap] = true
}

// AssignHellParty marks the Hell Party room for an explicit Hell Mode run or
// dedicated Inferno / Particular Hell / Guidance of Wisdom dungeon.
func (s *Session) AssignHellParty(seed uint32) bool {
	if s == nil || s.Definition.IsLostLand() || s.Definition.Tournament || s.Definition.ID == catalog.PoongjinTrainingRoomID {
		return false
	}
	if s.IsDedicatedHellDungeon() {
		s.HasHellRoom = true
		s.HellRoom = s.Maze.Boss
		s.HellMode = true
		return true
	}
	if !s.HellMode {
		return false
	}
	if pos, ok := s.Definition.SealDoorPos(s.Maze.Index); ok {
		for _, r := range s.Maze.Rooms {
			if r.X == pos[0] && r.Y == pos[1] && (pos != s.Maze.Start || len(s.Maze.Rooms) == 1) {
				s.HasHellRoom = true
				s.HellRoom = pos
				s.HellDifficulty = 2
				return true
			}
		}
	}
	var cands []catalog.DungeonRoom
	for _, r := range s.Maze.Rooms {
		if r.X == s.Maze.Start[0] && r.Y == s.Maze.Start[1] {
			continue
		}
		if r.X == s.Maze.Boss[0] && r.Y == s.Maze.Boss[1] {
			continue
		}
		cands = append(cands, r)
	}
	if len(cands) == 0 {
		for _, r := range s.Maze.Rooms {
			if r.X == s.Maze.Boss[0] && r.Y == s.Maze.Boss[1] {
				cands = append(cands, r)
			}
		}
	}
	if len(cands) == 0 {
		return false
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].X != cands[j].X {
			return cands[i].X < cands[j].X
		}
		return cands[i].Y < cands[j].Y
	})
	chosen := cands[int((seed>>8)%uint32(len(cands)))]
	s.HasHellRoom = true
	s.HellRoom = [2]byte{chosen.X, chosen.Y}
	s.HellDifficulty = 2
	return true
}

// ApplyHellSealDoorMap replaces the assigned Hell room's map ID with the maze's
// authored [seal door map index] (e.g. Dungeon 74 TopSecretArea_r room (1,1):
// 95238 -> 23373 Hell_23369_(2,1).map) so the client loads the native room with
// its embedded [special passive object] [hellparty] sealing pillar.
func (s *Session) ApplyHellSealDoorMap(c catalog.DungeonCatalog) bool {
	if s == nil || !s.HasHellRoom || s.IsDedicatedHellDungeon() {
		return false
	}
	sealMapID, ok := s.Definition.SealDoorMapIndex(s.Maze.Index)
	if !ok || sealMapID == 0 {
		return false
	}
	script, ok := c.Maps[sealMapID]
	if !ok {
		return false
	}
	rooms := make([]catalog.DungeonRoom, len(s.Maze.Rooms))
	copy(rooms, s.Maze.Rooms)
	replaced := false
	for i := range rooms {
		if rooms[i].X == s.HellRoom[0] && rooms[i].Y == s.HellRoom[1] {
			rooms[i].Map = sealMapID
			replaced = true
			break
		}
	}
	if !replaced {
		return false
	}
	s.Maze.Rooms = rooms
	if s.Room.X == s.HellRoom[0] && s.Room.Y == s.HellRoom[1] {
		s.Room.Map = sealMapID
		if monsters, err := fixedMonsters(script, s.Definition.BasisLevel); err == nil {
			s.Monsters = monsters
			if s.Visited == nil {
				s.Visited = map[uint32][]protocol.DungeonMonster{}
			}
			s.Visited[sealMapID] = monsters
			s.NextEntity = uint16(4096 + len(monsters))
		}
		s.applyRoomMeta(script)
	}
	return true
}

// HasEmbeddedHellPillar reports whether the current room's loaded .map already
// authors a [special passive object] [hellparty] sealing pillar (Path A,
// e.g. 16012 in Time Gate or 30528 in 21451_hell.map / 60083).
func (s *Session) HasEmbeddedHellPillar() bool {
	return s != nil && len(s.HellPillarTemplates) > 0
}

// NeedsHellPillar reports whether the current room requires a Hell Party wave
// spawn (3 demons + 3 APCs). Dedicated Inferno / Particular Hell / Guidance of
// Wisdom dungeons use their native room scripts and must not receive a classic wave.
func (s *Session) NeedsHellPillar() bool {
	return s != nil && s.IsHellRoom() && !s.IsDedicatedHellDungeon() && s.Definition.IsHellDungeon()
}

func (s *Session) isHellRoomCleared() bool {
	if s == nil || !s.HasHellRoom || s.HellSpawned == nil {
		return false
	}
	var hellMap uint32
	for _, r := range s.Maze.Rooms {
		if r.X == s.HellRoom[0] && r.Y == s.HellRoom[1] {
			hellMap = r.Map
			break
		}
	}
	if hellMap == 0 || !s.HellSpawned[hellMap] {
		return false
	}
	monsters := s.Visited[hellMap]
	if len(monsters) == 0 {
		return false
	}
	for _, m := range monsters {
		if m.NonCombat || m.CanPass || IsRidableMonster(m.Template) {
			continue
		}
		if !s.Dead[m.Entity] {
			return false
		}
	}
	return true
}

// HellRoomFlag reports the value to send in NOTI 29's trailing IsHellRoom byte
// (client global g_bIsHellPartyRoom, 0x14978987d). The minimap renderer requires
// this flag to be 1 to draw the Hell Pillar icon (frame 0x78) on s.HellRoom even
// before entering it, while the random-hell pillar spawner (Path B, 0x143b69496)
// spawns a second 30528 pillar if this flag is 1 inside a room whose .map
// already embeds a [hellparty] sealing pillar (Path A).
func (s *Session) HellRoomFlag() bool {
	if s == nil || !s.HasHellRoom || s.IsDedicatedHellDungeon() {
		return false
	}
	if s.IsHellRoom() {
		if s.isHellRoomCleared() || s.HasEmbeddedHellPillar() || s.HellPillarBroken[s.Room.Map] {
			return false
		}
		if s.HellSpawned[s.Room.Map] {
			return true
		}
		return s.NeedsHellPillar()
	}
	return !s.isHellRoomCleared()
}

// HellDifficultyFlag returns the NOTI 29 offset-7 g_HellDifficulty byte
// (0x149789b0a) while the Hell room remains uncleared (defaulting to 2 = Insane
// when HellDifficulty was not explicitly set). It is decoupled from HellRoomFlag
// so embedded-pillar maps keep g_HellDifficulty active while suppressing Path B.
func (s *Session) HellDifficultyFlag() byte {
	if s == nil || !s.HasHellRoom || s.IsDedicatedHellDungeon() || s.isHellRoomCleared() {
		return 0
	}
	if s.HellDifficulty != 0 {
		return s.HellDifficulty
	}
	return 2
}

// EnsureHellPartyWave appends 3 Hell Party Demons (Rank 0/1) and 3 Hell Party
// APCs (Rank 5/7, Team 100, SourceIndex DynamicAIAllySourceIndex) attached to
// the Hell Gate Pillar (SpecialPassiveObject=true, SpecialPassiveObjectIndex=-1)
// once per room map. It returns the newly appended actors (or nil if skipped).
func (s *Session) EnsureHellPartyWave(seed uint32) []protocol.DungeonMonster {
	if s == nil || !s.NeedsHellPillar() {
		return nil
	}
	if s.HellSpawned == nil {
		s.HellSpawned = map[uint32]bool{}
	}
	if s.HellSpawned[s.Room.Map] {
		return nil
	}
	s.HellSpawned[s.Room.Map] = true
	if s.PassiveObjects == nil {
		s.PassiveObjects = map[uint32]int{}
	}
	if !s.HasEmbeddedHellPillar() && s.PassiveObjects[HellGatePillarTemplate] == 0 {
		s.PassiveObjects[HellGatePillarTemplate] = 1
	}

	lv := int(s.Definition.BasisLevel)
	if lv < 1 {
		lv = 1
	} else if lv > 100 {
		lv = 100
	}
	tier := hellAPCPoolForLevel(lv)
	rng := seed ^ (s.Room.Map * 0x9e3779b1)
	nextRand := func(n int) int {
		rng ^= rng << 13
		rng ^= rng >> 17
		rng ^= rng << 5
		if n <= 1 {
			return 0
		}
		return int(rng % uint32(n))
	}

	wave := make([]protocol.DungeonMonster, 0, 6)
	allocEntity := func() uint16 {
		if s.NextEntity < 4096 {
			s.NextEntity = 4096
		}
		eid := s.NextEntity
		s.NextEntity++
		return eid
	}

	for i := 0; i < 3; i++ {
		rank := byte(0)
		if i == 2 {
			rank = 1
		}
		wave = append(wave, protocol.DungeonMonster{
			Entity:                    allocEntity(),
			SourceIndex:               0,
			Template:                  hellPartyDemons[nextRand(len(hellPartyDemons))],
			Level:                     byte(lv),
			Rank:                      rank,
			Team:                      100,
			SpecialPassiveObject:      true,
			SpecialPassiveObjectIndex: -1,
			HellWave:                  1,
		})
	}
	for i := 0; i < 3; i++ {
		pool := tier.normal
		rank := byte(5)
		if i == 2 && len(tier.leader) > 0 {
			pool = tier.leader
			rank = 7
		}
		wave = append(wave, protocol.DungeonMonster{
			Entity:                    allocEntity(),
			SourceIndex:               protocol.DynamicAIAllySourceIndex,
			Template:                  pool[nextRand(len(pool))],
			Level:                     byte(lv),
			Rank:                      rank,
			Team:                      100,
			SpecialPassiveObject:      true,
			SpecialPassiveObjectIndex: -1,
			HellWave:                  1,
		})
	}

	s.Monsters = append(s.Monsters, wave...)
	if s.Visited == nil {
		s.Visited = map[uint32][]protocol.DungeonMonster{}
	}
	s.Visited[s.Room.Map] = s.Monsters
	return wave
}
