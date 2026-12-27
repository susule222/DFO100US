package dungeon

import (
	"crypto/rand"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sort"
	"time"
)

type Session struct {
	RunID      string
	Difficulty byte
	StartedAt  time.Time
	Definition catalog.DungeonDefinition
	Maze       catalog.DungeonMaze
	Room       catalog.DungeonRoom
	LayerStep  int
	Monsters   []protocol.DungeonMonster
	Loaded     bool
	Dead       map[uint16]bool
	// Unowned marks a monster this character did not kill. It dies and the
	// room clears, but it pays no loot and no experience.
	Unowned                 map[uint16]bool
	Visited                 map[uint32][]protocol.DungeonMonster
	NextEntity              uint16
	HasHellRoom             bool
	HellRoom                [2]byte
	HellMode                bool
	HellMode2               byte
	HellDifficulty          byte
	HellSpawned             map[uint32]bool
	HellPillarBroken        map[uint32]bool
	PassiveObjects          map[uint32]int
	HellPillarTemplates     map[uint32]bool
	DestroyedPassiveObjects map[uint32]int
	EnemyAICount            int
	EnemyAIBossCount        int
	DynamicEntities         map[uint16]bool
	DynamicBosses           map[uint16]bool
	NextPassiveSeq          uint16
	CampfireSpawned         bool
	EventMonsterPosCount    int
	TournamentBracket       [4][]protocol.TournamentBracketSlot
	TournamentRounds        [4]protocol.TournamentRoundEnemy
	completionTarget        uint16
	completed               bool
}

// AssignRandomHell picks a non-start combat room as a native NOTI 28 Random Hell
// room according to the configured trigger chance (0..100) and minimum level.
func (s *Session) AssignRandomHell(seed uint32, chance, minLevel int) bool {
	if s == nil || s.Definition.IsLostLand() || chance <= 0 || int(s.Definition.BasisLevel) < minLevel {
		return false
	}
	if chance < 100 && int(seed%100) >= chance {
		return false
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
	return true
}

// IsHellRoom reports whether the currently loaded room is the run's Random Hell room.
func (s *Session) IsHellRoom() bool {
	return s != nil && s.HasHellRoom && s.Room.X == s.HellRoom[0] && s.Room.Y == s.HellRoom[1]
}

func Select(c catalog.DungeonCatalog, r protocol.DungeonSelection, level byte, accepted map[uint16]bool) (*Session, error) {
	d, ok := c.Dungeons[r.ID]
	if !ok {
		return nil, fmt.Errorf("dungeon absent from imported source")
	}
	if uint32(level) < d.MinimumLevel {
		return nil, fmt.Errorf("dungeon minimum level not met")
	}
	// Only the fields the entry consumes are validated. The reference's live
	// Stage3 bodies (flow-dungeon_enter.parse_0010_plain, 90 US) show the rest
	// carrying client-side state that is not ours to police: extra16 is the
	// entry sentinel and is 0xFFFF in every capture, and the "sso" helper byte
	// is 0x00 on the ordinary pages and 0x01 on special ones. Rejecting those
	// values refused the client's own select outright, which left the actor in
	// the dungeon transition with no room data behind it.
	// entry_option is the special-difficulty page's one-based UI choice and is
	// not consumed here, so it is deliberately left unchecked.
	if d.Tutorial || r.Difficulty > 5 {
		return nil, fmt.Errorf("unsupported dungeon option")
	}
	// Never reinterpret a practice/special selection as an ordinary run;
	// ordinary difficulty tiers (0..5) and Hell Party modes (1, 7) remain
	// permitted on expanded routes.
	if _, expanded := c.Expanded[r.ID]; expanded && (r.EntryOption != 0 || (r.Mode2 != 0 && r.Mode2 != 1 && r.Mode2 != 7) || r.SSO != 0) {
		return nil, fmt.Errorf("special mode not verified for dungeon %d", r.ID)
	}
	isDedicatedHell := d.IsInfernoDungeon() || d.IsParticularHell() || d.IsGuidanceOfWisdom()
	hellRequested := isDedicatedHell || ((r.Mode2 == 1 || r.Mode2 == 7) && d.IsHellDungeon())
	// The Stage3 body carries no quest id, so the maze is the one a currently
	// accepted quest connects to; the reference's start-room resolver does the
	// same from the character's own quest sets. When Hell Party is explicitly
	// requested (and ScenarioMode == 0), prefer the non-scenario (Quest == 0)
	// maze because scenario mazes carry `[escape hell] 1`.
	var chosen *catalog.DungeonMaze
	var err error
	if hellRequested && r.SSO == 0 {
		chosen, err = EntryMaze(d, func(uint16) bool { return false })
	}
	if chosen == nil || err != nil {
		chosen, err = EntryMaze(d, func(id uint16) bool { return accepted[id] })
	}
	if err != nil {
		return nil, err
	}
	s, err := newSession(c, d, *chosen)
	if err != nil {
		return nil, err
	}
	s.Difficulty = byte(r.Difficulty)
	s.HellMode = hellRequested
	if hellRequested && (r.Mode2 == 1 || r.Mode2 == 7) {
		s.HellMode2 = r.Mode2
	}
	return s, nil
}

func EntryMaze(d catalog.DungeonDefinition, accepted func(uint16) bool) (*catalog.DungeonMaze, error) {
	var chosen *catalog.DungeonMaze
	for i := range d.Mazes {
		m := d.Mazes[i]
		if m.Quest == 0 || !accepted(m.Quest) {
			continue
		}
		if len(m.Pending) > 0 {
			return nil, fmt.Errorf("quest %d requires unresolved source maze %d", m.Quest, m.Index)
		}
		copy := m
		chosen = &copy
		break
	}
	if chosen == nil {
		for i := range d.Mazes {
			m := d.Mazes[i]
			if m.Quest != 0 || len(m.Pending) > 0 {
				continue
			}
			copy := m
			chosen = &copy
			break
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("no resolved source maze for this dungeon")
	}
	return chosen, nil
}

// newSession builds the owned run for an already-resolved maze. Both the
// ordinary quest/town entry and the job tutorial entry share it so a tutorial
// room is spawned by exactly the same verified source rules.
func newSession(c catalog.DungeonCatalog, d catalog.DungeonDefinition, chosen catalog.DungeonMaze) (*Session, error) {
	s := &Session{Definition: d, Maze: chosen, StartedAt: time.Now()}
	var run [16]byte
	if _, e := rand.Read(run[:]); e != nil {
		return nil, e
	}
	s.RunID = hex.EncodeToString(run[:])
	found := false
	for _, room := range chosen.Rooms {
		if [2]byte{room.X, room.Y} == chosen.Start {
			if found {
				return nil, fmt.Errorf("ambiguous start room")
			}
			s.Room = room
			found = true
		}
	}
	if !found {
		return nil, fmt.Errorf("missing source start room")
	}
	script, ok := c.Maps[s.Room.Map]
	if !ok {
		return nil, fmt.Errorf("start map not imported")
	}
	var monsters []protocol.DungeonMonster
	var e error
	if d.Tournament {
		if pool, isAPC := ParseTournamentEnemies(script); len(pool) > 0 {
			seed := binary.LittleEndian.Uint32(run[:4])
			s.TournamentBracket, s.TournamentRounds, monsters = BuildTournamentLineup(pool, isAPC, d.BasisLevel, seed)
		} else {
			monsters, e = fixedMonsters(script, d.BasisLevel)
		}
	} else {
		monsters, e = fixedMonsters(script, d.BasisLevel)
	}
	if e != nil {
		return nil, e
	}
	s.Monsters = monsters
	s.Dead = map[uint16]bool{}
	s.Visited = map[uint32][]protocol.DungeonMonster{s.Room.Map: monsters}
	s.DestroyedPassiveObjects = map[uint32]int{}
	s.NextEntity = uint16(4096 + len(monsters))
	s.NextPassiveSeq = 0xF000
	s.applyRoomMeta(script)
	return s, nil
}

func (s *Session) applyRoomMeta(script catalog.ScriptRecord) {
	s.PassiveObjects, s.HellPillarTemplates, s.EnemyAICount, s.EnemyAIBossCount, s.EventMonsterPosCount = parseRoomMeta(script)
	s.DynamicEntities = map[uint16]bool{}
	s.DynamicBosses = map[uint16]bool{}
}

func parseRoomMeta(script catalog.ScriptRecord) (passive map[uint32]int, hellPillars map[uint32]bool, enemyAI, enemyAIBoss, eventMonsterPos int) {
	c := script.Cells
	sec := ""
	var poCells, spoCells, aiCells []int
	var evIntCount int
	for i := range c {
		if c[i].Type == 3 {
			sec = c[i].Text
			continue
		}
		switch sec {
		case "[passive object]":
			poCells = append(poCells, i)
		case "[special passive object]":
			spoCells = append(spoCells, i)
		case "[ai character]":
			aiCells = append(aiCells, i)
		case "[event monster position]":
			if c[i].Type == 0 {
				evIntCount++
			}
		}
	}
	eventMonsterPos = evIntCount / 3
	if len(poCells) >= 4 {
		passive = map[uint32]int{}
		for i := 0; i+3 < len(poCells); i += 4 {
			tok := c[poCells[i]]
			if tok.Type == 0 && tok.Value > 0 {
				passive[uint32(tok.Value)]++
			}
		}
	}
	if len(spoCells) >= 6 {
		for i := 0; i+5 < len(spoCells); i++ {
			if c[spoCells[i]].Type == 0 && c[spoCells[i]].Value > 0 &&
				c[spoCells[i+1]].Type == 0 && c[spoCells[i+2]].Type == 0 &&
				c[spoCells[i+3]].Type == 0 && c[spoCells[i+4]].Type == 0 &&
				c[spoCells[i+5]].Type == 6 {
				if passive == nil {
					passive = map[uint32]int{}
				}
				passive[uint32(c[spoCells[i]].Value)]++
			}
		}
		for i := 0; i+5 <= len(spoCells); {
			validHeader := true
			for j := 0; j < 5; j++ {
				if c[spoCells[i+j]].Type != 0 {
					validHeader = false
					break
				}
			}
			if !validHeader {
				break
			}
			templateID := c[spoCells[i]].Value
			childCount := int(c[spoCells[i+4]].Value)
			i += 5
			if childCount < 0 {
				break
			}
			malformed := false
			for k := 0; k < childCount && i < len(spoCells); k++ {
				tag := c[spoCells[i]]
				if tag.Type != 6 {
					malformed = true
					break
				}
				i++
				if tag.Text == "[hellparty]" {
					if templateID > 0 {
						if hellPillars == nil {
							hellPillars = map[uint32]bool{}
						}
						hellPillars[uint32(templateID)] = true
					}
					for i < len(spoCells) {
						tok := c[spoCells[i]]
						i++
						if tok.Type == 6 && tok.Text == "[/hellparty]" {
							break
						}
					}
					continue
				}
				if i+5 > len(spoCells) {
					malformed = true
					break
				}
				for j := 0; j < 5; j++ {
					if c[spoCells[i+j]].Type != 0 {
						malformed = true
						break
					}
				}
				if malformed {
					break
				}
				i += 5
			}
			if malformed {
				break
			}
		}
	}
	for i := 0; i+7 < len(aiCells); i += 8 {
		teamTok := c[aiCells[i+4]]
		rankTok := c[aiCells[i+5]]
		if teamTok.Type == 6 && teamTok.Text == "[monster]" {
			enemyAI++
			if rankTok.Type == 6 && rankTok.Text == "[boss]" {
				enemyAIBoss++
			}
		}
	}
	return passive, hellPillars, enemyAI, enemyAIBoss, eventMonsterPos
}

// HasMonster reports whether entity is a server-spawned source monster in the
// current room.
func (s *Session) HasMonster(entity uint16) bool {
	if s == nil {
		return false
	}
	for _, m := range s.Monsters {
		if m.Entity == entity {
			return true
		}
	}
	return false
}

// HasKilledTemplate reports whether any monster with the given template ID was
// confirmed dead during this dungeon run.
func (s *Session) HasKilledTemplate(template uint32) bool {
	if s == nil || template == 0 {
		return false
	}
	for _, monsters := range s.Visited {
		for _, m := range monsters {
			if m.Template == template && s.Dead[m.Entity] {
				return true
			}
		}
	}
	for _, m := range s.Monsters {
		if m.Template == template && s.Dead[m.Entity] {
			return true
		}
	}
	return false
}

// HasPassiveObject reports whether template appears in the current room's
// source [passive object] / [special passive object] lists.
func (s *Session) HasPassiveObject(template uint32) bool {
	return s != nil && s.PassiveObjects != nil && s.PassiveObjects[template] > 0
}

// IsHellPillarTemplate reports whether template is a Hell Gate sealing pillar
// (either the classic random-hell pillar 30528, an area-specific [hellparty]
// special passive object such as Time Gate 16012, or Time Gate companion
// objects 16013/16057 dynamically spawned by 16012).
func (s *Session) IsHellPillarTemplate(template uint32) bool {
	if template == HellGatePillarTemplate {
		return true
	}
	if s == nil || s.HellPillarTemplates == nil {
		return false
	}
	if s.HellPillarTemplates[template] {
		return true
	}
	if s.HellPillarTemplates[TimeGateHellPillarLeft] &&
		(template == TimeGateHellPillarRight || template == TimeGateHellCrackObject) {
		return true
	}
	return false
}

// ConfirmPassiveObjectDeath validates a client-reported passive-object death
// (CMD 39 with Entity=templateID, Killer=0xFFFF) against the current room's
// source passive objects and allocates a per-run monotonic sequence ID for
// durable quest-kill deduplication.
func (s *Session) ConfirmPassiveObjectDeath(template uint32, killer uint16) (uint16, bool) {
	if s == nil || !s.Loaded || killer != 65535 || !s.HasPassiveObject(template) {
		return 0, false
	}
	if s.NextPassiveSeq < 0xF000 || s.NextPassiveSeq >= 0xFFFE {
		s.NextPassiveSeq = 0xF000
	}
	seq := s.NextPassiveSeq
	s.NextPassiveSeq++
	if s.DestroyedPassiveObjects == nil {
		s.DestroyedPassiveObjects = map[uint32]int{}
	}
	s.DestroyedPassiveObjects[template]++
	return seq, true
}

func (s *Session) ConfirmDeath(entity uint32, killer, actor uint16) (bool, error) {
	if s == nil || actor == 0 || actor == 65535 {
		return false, fmt.Errorf("death does not belong to loaded solo actor")
	}
	for _, m := range s.Monsters {
		if uint32(m.Entity) == entity {
			if !s.Loaded && !m.NonCombat {
				return false, fmt.Errorf("death does not belong to loaded solo actor")
			}
			// killerFFFF means the client attributes the death to nobody.
			// Live capture 20260912T001341 shows the whole boss room report
			// six deaths inside three milliseconds: 0x1015, 0x1019 and 0x101a
			// with this actor as killer, and 0x1018, 0x101b and 0x101c with
			// FFFF, because the boss dying clears the rest of its room. The
			// same sentinel carries the cinematic despawn already seen in
			// live76123. Refusing it withheld the death confirmation, so the
			// client kept those monsters alive, the gate never opened, and
			// the room could only be left by returning to town.
			//
			// A death with no killer is therefore accepted and clears the
			// room, but it stays unowned: no loot, no experience. A foreign
			// killer that names some other actor is still refused.
			// Likewise, a pre-load NonCombat dummy self-destruction (e.g.
			// 70174 questdummy5.mob before CMD 37) is accepted as unowned
			// and settles once MarkLoaded confirms CMD 37.
			if killer != actor && killer != 65535 {
				return false, fmt.Errorf("foreign combat killer")
			}
			unowned := killer == 65535 || !s.Loaded
			if s.Dead[m.Entity] {
				return false, nil
			}
			if unowned {
				if s.Unowned == nil {
					s.Unowned = map[uint16]bool{}
				}
				s.Unowned[m.Entity] = true
			}
			s.Dead[m.Entity] = true
			s.tryComplete()
			return true, nil
		}
	}
	if !s.Loaded {
		return false, fmt.Errorf("death does not belong to loaded solo actor")
	}
	// Enemy [ai character] rows ([monster] / [boss]) and layered [CHANGE MAP]
	// overlays are spawned locally by the client with entity IDs outside
	// s.Monsters. Accept their death reports when the current source room
	// actually defines enemy AI characters, a layered overlay, or a prior
	// dynamic boss check for that entity.
	if entity > 0 && entity < 65535 {
		eid := uint16(entity)
		if (s.DynamicBosses != nil && s.DynamicBosses[eid]) || s.EnemyAICount > 0 || len(s.Room.LayeredMaps) > 0 || s.Definition.Tournament || s.Definition.ID == catalog.PoongjinTrainingRoomID || s.IsHellRoom() {
			unowned := killer == 65535 || s.Definition.ID == catalog.PoongjinTrainingRoomID
			if killer != actor && killer != 65535 {
				return false, fmt.Errorf("foreign combat killer")
			}
			if s.Dead[eid] {
				return false, nil
			}
			if s.DynamicEntities == nil {
				s.DynamicEntities = map[uint16]bool{}
			}
			s.DynamicEntities[eid] = true
			if unowned {
				if s.Unowned == nil {
					s.Unowned = map[uint16]bool{}
				}
				s.Unowned[eid] = true
			}
			s.Dead[eid] = true
			s.tryComplete()
			return true, nil
		}
	}
	return false, fmt.Errorf("monster absent from current source room")
}

// MarkLoaded marks the current room loaded after CMD 37 and evaluates boss
// completion in case a NonCombat dummy boss self-destructed during room load.
func (s *Session) MarkLoaded() {
	if s == nil {
		return
	}
	s.Loaded = true
	s.tryComplete()
}

func (s *Session) RoomCleared() bool {
	if s == nil || !s.Loaded {
		return false
	}
	for _, m := range s.Monsters {
		if !m.NonCombat && !m.CanPass && !m.SpecialPassiveObject && !IsRidableMonster(m.Template) && !s.Dead[m.Entity] {
			return false
		}
	}
	return true
}
func (s *Session) Move(c catalog.DungeonCatalog, target [2]byte) (*Session, error) {
	return s.MoveWithMode(c, target, false)
}

func (s *Session) MoveWithMode(c catalog.DungeonCatalog, target [2]byte, layered bool) (*Session, error) {
	if s.Completed() || s.completionTarget != 0 {
		return nil, fmt.Errorf("boss completion is pending or already accepted")
	}
	if !s.Loaded {
		return nil, fmt.Errorf("current room not loaded or still has live enemies")
	}
	next := *s
	if layered && target == [2]byte{s.Room.X, s.Room.Y} {
		// Flashback/event [CHANGE MAP] layered transitions advance even while
		// scenery combat monsters remain alive in the previous layer, and a final
		// [CHANGE MAP] returns from the layered overlay back to the base room.
		if s.LayerStep < len(s.Room.LayeredMaps) {
			next.LayerStep = s.LayerStep + 1
			next.Room.Map = s.Room.LayeredMaps[s.LayerStep]
		} else if s.LayerStep > 0 {
			// Return from the final layered flashback/cutscene map back to the base
			// room (e.g. D148 Q3444 Prison1: 53654 -> 53662 -> 53654).
			var baseRoom *catalog.DungeonRoom
			for _, r := range s.Maze.Rooms {
				if [2]byte{r.X, r.Y} == target {
					v := r
					baseRoom = &v
					break
				}
			}
			if baseRoom == nil {
				return nil, fmt.Errorf("target absent from source maze")
			}
			next.Room = *baseRoom
			next.LayerStep = 0
		} else {
			return nil, fmt.Errorf("no remaining layered map for room")
		}
	} else {
		if !s.Definition.MoveEvenEnemy && !s.RoomCleared() {
			return nil, fmt.Errorf("current room not loaded or still has live enemies")
		}
		dx, dy := int(target[0])-int(s.Room.X), int(target[1])-int(s.Room.Y)
		if dx*dx+dy*dy != 1 && !s.Definition.AllowsWarp([2]byte{s.Room.X, s.Room.Y}, target) {
			return nil, fmt.Errorf("target is not adjacent")
		}
		var room *catalog.DungeonRoom
		for _, r := range s.Maze.Rooms {
			if [2]byte{r.X, r.Y} == target {
				v := r
				room = &v
				break
			}
		}
		if room == nil {
			return nil, fmt.Errorf("target absent from source maze")
		}
		next.Room = *room
		next.LayerStep = 0
	}
	next.Loaded = false
	next.Visited = map[uint32][]protocol.DungeonMonster{}
	for id, m := range s.Visited {
		next.Visited[id] = m
	}
	next.DestroyedPassiveObjects = make(map[uint32]int, len(s.DestroyedPassiveObjects))
	for tpl, cnt := range s.DestroyedPassiveObjects {
		next.DestroyedPassiveObjects[tpl] = cnt
	}
	monsters, seen := next.Visited[next.Room.Map]
	if !seen {
		script, ok := c.Maps[next.Room.Map]
		if !ok {
			return nil, fmt.Errorf("target map not imported")
		}
		var e error
		monsters, e = fixedMonsters(script, s.Definition.BasisLevel)
		if e != nil {
			return nil, e
		}
		for i := range monsters {
			if next.NextEntity >= 65535 {
				return nil, fmt.Errorf("monster identity exhausted")
			}
			monsters[i].Entity = next.NextEntity
			next.NextEntity++
		}
		next.Visited[next.Room.Map] = monsters
	}
	next.Monsters = monsters
	if script, ok := c.Maps[next.Room.Map]; ok {
		next.applyRoomMeta(script)
	} else {
		next.PassiveObjects = nil
		next.HellPillarTemplates = nil
		next.EnemyAICount = 0
		next.EnemyAIBossCount = 0
		next.EventMonsterPosCount = 0
		next.DynamicEntities = map[uint16]bool{}
		next.DynamicBosses = map[uint16]bool{}
	}
	return &next, nil
}

// ClearedMaps lists every source map this run actually entered. A room
// transition requires the previous room to be cleared, so a completed run has
// cleared each of them; a source [clear map] objective may name any one, not
// only the final boss room.
func (s *Session) ClearedMaps() []uint32 {
	if s == nil {
		return nil
	}
	seen := map[uint32]bool{}
	for id := range s.Visited {
		seen[id] = true
	}
	// A run that never moved has no visit history but has still cleared the
	// room it is standing in.
	if s.Room.Map != 0 {
		seen[s.Room.Map] = true
	}
	// Story boss/event rooms paired with a PVF "layered" overlay map (e.g.
	// Dark Thunderland quest 3151: boss 76186 + layered 76187) satisfy [clear map]
	// objectives naming either the base room or its layered overlay once cleared.
	for _, r := range s.Maze.Rooms {
		if seen[r.Map] {
			for _, layerID := range r.LayeredMaps {
				if layerID != 0 {
					seen[layerID] = true
				}
			}
		}
	}
	out := make([]uint32, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ClearedRoomMaps returns visited room map IDs (plus their layered overlays)
// whose combat monsters are all dead, usable mid-run before the boss room is
// cleared so non-final [clear map] sub-quests can settle immediately.
func (s *Session) ClearedRoomMaps() []uint32 {
	if s == nil {
		return nil
	}
	seen := map[uint32]bool{}
	for mapID, monsters := range s.Visited {
		if mapID == s.Room.Map && !s.Loaded {
			continue
		}
		cleared := true
		for _, m := range monsters {
			if !m.NonCombat && !m.CanPass && !m.SpecialPassiveObject && !IsRidableMonster(m.Template) && !s.Dead[m.Entity] {
				cleared = false
				break
			}
		}
		if cleared {
			seen[mapID] = true
		}
	}
	for _, r := range s.Maze.Rooms {
		if seen[r.Map] {
			for _, layerID := range r.LayeredMaps {
				if layerID != 0 {
					seen[layerID] = true
				}
			}
		}
	}
	out := make([]uint32, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (s *Session) LivingMonsters() []protocol.DungeonMonster {
	var out []protocol.DungeonMonster
	for _, m := range s.Monsters {
		if !s.Dead[m.Entity] {
			out = append(out, m)
		}
	}
	return out
}

// Preserve source indices: the native map parser uses them to retrieve spawn
// coordinates, behavior and cinematic flags from its matching PVF map row.
// Only fixed, exactly-one spawns are supported here; random rows are refused.
func fixedMonsters(script catalog.ScriptRecord, basis uint32) ([]protocol.DungeonMonster, error) {
	var out []protocol.DungeonMonster
	active := false
	c := script.Cells
	for i := 0; i < len(c); i++ {
		if c[i].Type == 3 {
			active = c[i].Text == "[monster]"
			continue
		}
		if !active {
			continue
		}
		if i+8 > len(c) {
			return nil, fmt.Errorf("short monster row")
		}
		var v [8]int32
		for j := range v {
			if c[i+j].Type != 0 {
				return nil, fmt.Errorf("unsupported monster row")
			}
			v[j] = c[i+j].Value
		}
		i += 8
		fixed, rankSeen, nonCombat := false, false, false
		var rank byte
		for i < len(c) && c[i].Type == 6 {
			switch c[i].Text {
			case "[fixed]":
				fixed = true
			case "[normal]", "[champion]", "[boss]":
				// Monster ranks: normal 0, champion 1, boss 3. Live capture
				// 20260912T025417 refused CMD45 (move to the next room) with
				// "unresolved monster spawn option [champion]" - a champion in
				// the target room stalled dungeon progression entirely because
				// the parser only knew [normal] and [boss].
				if rankSeen {
					return nil, fmt.Errorf("duplicate source monster rank")
				}
				rankSeen = true
				switch c[i].Text {
				case "[champion]":
					rank = 1
				case "[boss]":
					rank = 3
				}
			case "[cinematic]": // The native source index retains animation/event behavior.
			case "[NPC]":
				// Map 91548 (Q3487) pairs [NPC] with a single integer argument
				// before trailing [dummy]/[boss] flags.
				if i+1 < len(c) && c[i+1].Type == 0 {
					i++
				}
			case "[dummy]", "[displayhuntdummy]":
				nonCombat = true
			default:
				return nil, fmt.Errorf("unresolved monster spawn option %q", c[i].Text)
			}
			i++
		}
		// A champion row carries one extra trailing field after its options
		// that normal and boss rows do not. The sole champion in the runtime
		// catalog (map 58570) shows a single 0 here; without consuming it the
		// next row is read from the wrong offset and reports a template-0
		// "invalid source row". Consume exactly one trailing zero for a
		// champion so the rest of the room aligns.
		if rank == 1 && i < len(c) && c[i].Type == 0 && c[i].Value == 0 {
			i++
		}
		i--
		if !fixed || !rankSeen || v[0] <= 0 || v[6] < 0 || v[7] < 0 || len(out) >= 255 {
			return nil, fmt.Errorf("unsupported random monster placement or invalid source row")
		}
		level := int64(v[2])
		if v[1] == 1 {
			level += int64(basis)
		} else if v[1] != 0 {
			return nil, fmt.Errorf("unsupported monster level expression")
		}
		if level < 1 || level > 255 {
			return nil, fmt.Errorf("invalid monster level")
		}
		out = append(out, protocol.DungeonMonster{Entity: uint16(4096 + len(out)), SourceIndex: uint32(len(out)), Level: byte(level), Template: uint32(v[0]), Rank: rank, Team: 100, NonCombat: nonCombat, SourceTail: [2]int32{v[6], v[7]}, SpawnX: v[3]})
	}
	// Source teams are parallel to monster rows. DNF maps use arbitrary
	// non-negative faction IDs (e.g. 0 for friendly allies, 100/110/120/150/
	// 151/200 for hostile or rival monster factions). Team 0 is NonCombat; any
	// positive team ID is hostile to team 0 and passed through verbatim to NOTI 29.
	var teams []int32
	active = false
	for _, cell := range c {
		if cell.Type == 3 {
			active = cell.Text == "[monster team]"
			continue
		}
		if !active {
			continue
		}
		if cell.Type != 0 || cell.Value < 0 {
			return nil, fmt.Errorf("unresolved monster team")
		}
		teams = append(teams, cell.Value)
	}
	if len(teams) > 0 {
		if len(teams) != len(out) {
			return nil, fmt.Errorf("source monster/team count mismatch")
		}
		for i, team := range teams {
			out[i].Team = uint32(team)
			out[i].NonCombat = out[i].NonCombat || team == 0
		}
	}
	// In online mode (0x143b65e4f), the US100 client skips its local .map
	// [ai character] spawn loop and spawns every [ai character] row strictly
	// from NOTI 29 (0x143b67307 -> 0x145640440 -> 0x143b62190) when Rank is in
	// 5..8 (5=normal, 6=champion, 7=named, 8=boss) and SourceIndex indexes the
	// map's [ai character] table (0..63). Omitting these rows prevents story
	// AI bosses (e.g. Q3213 map 53529 Aganzo, Q3203 map 53399, Q3463 map 70300)
	// and ally APCs from spawning at all, permanently stalling the boss room.
	var aiCells []int
	active = false
	for i := range c {
		if c[i].Type == 3 {
			active = c[i].Text == "[ai character]"
			continue
		}
		if active {
			aiCells = append(aiCells, i)
		}
	}
	aiLevel := basis
	if aiLevel < 1 {
		aiLevel = 1
	}
	if aiLevel > 255 {
		aiLevel = 255
	}
	for rowIdx, i := 0, 0; i+7 < len(aiCells) && rowIdx < 64 && len(out) < 255; rowIdx, i = rowIdx+1, i+8 {
		idTok := c[aiCells[i]]
		teamTok := c[aiCells[i+4]]
		rankTok := c[aiCells[i+5]]
		if idTok.Type != 0 || idTok.Value <= 0 || teamTok.Type != 6 || rankTok.Type != 6 {
			continue
		}
		var team uint32
		var nonCombat bool
		switch teamTok.Text {
		case "[character]":
			team = 0
			nonCombat = true
		case "[monster]":
			team = 100
		default:
			continue
		}
		var rank byte
		switch rankTok.Text {
		case "[normal]":
			rank = 5
		case "[champion]":
			rank = 6
		case "[named]", "[super]":
			rank = 7
		case "[boss]":
			rank = 8
		default:
			rank = 5
		}
		out = append(out, protocol.DungeonMonster{
			Entity:      uint16(4096 + len(out)),
			SourceIndex: uint32(rowIdx),
			Level:       byte(aiLevel),
			Template:    uint32(idTok.Value),
			Rank:        rank,
			Team:        team,
			NonCombat:   nonCombat,
		})
	}
	// Parse [special passive object] entries (0x14511be70..0x14511bfad + 0x145129c00..0x145129f90)
	// so the client receives NOTI 29 monster attachments (flag=1, index=spoIdx) for [monster]
	// children inside ElevatorSummon (1112) and similar scripted passive objects.
	var spoCells []int
	active = false
	for i := range c {
		if c[i].Type == 3 {
			active = c[i].Text == "[special passive object]"
			continue
		}
		if active {
			spoCells = append(spoCells, i)
		}
	}
	spoIdx := 0
	for i := 0; i+5 <= len(spoCells); {
		validHeader := true
		for j := 0; j < 5; j++ {
			if c[spoCells[i+j]].Type != 0 {
				validHeader = false
				break
			}
		}
		if !validHeader {
			break
		}
		childCount := int(c[spoCells[i+4]].Value)
		i += 5
		if childCount < 0 {
			break
		}
		malformed := false
		for k := 0; k < childCount && i < len(spoCells); k++ {
			tag := c[spoCells[i]]
			if tag.Type != 6 {
				malformed = true
				break
			}
			i++
			if tag.Text == "[hellparty]" {
				for i < len(spoCells) {
					tok := c[spoCells[i]]
					i++
					if tok.Type == 6 && tok.Text == "[/hellparty]" {
						break
					}
				}
				continue
			}
			if i+5 > len(spoCells) {
				malformed = true
				break
			}
			var v [5]int32
			for j := range v {
				tok := c[spoCells[i+j]]
				if tok.Type != 0 {
					malformed = true
					break
				}
				v[j] = tok.Value
			}
			if malformed {
				break
			}
			i += 5
			if tag.Text == "[monster]" && spoIdx < 128 && len(out) < 255 {
				templateID, rawLevel, probNum := v[0], v[1], v[2]
				if templateID > 0 && probNum > 0 {
					lvl := int64(rawLevel)
					if lvl < 1 || lvl > 255 {
						lvl = int64(aiLevel)
					}
					out = append(out, protocol.DungeonMonster{
						Entity:                    uint16(4096 + len(out)),
						SourceIndex:               0,
						Level:                     byte(lvl),
						Template:                  uint32(templateID),
						Rank:                      0,
						Team:                      100,
						SpecialPassiveObject:      true,
						SpecialPassiveObjectIndex: int8(spoIdx),
					})
				}
			}
		}
		if malformed {
			break
		}
		spoIdx++
	}
	return out, nil
}
