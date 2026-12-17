package dungeon

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"testing"
)

func loadUS100Dungeons(t *testing.T) catalog.DungeonCatalog {
	t.Helper()
	c, err := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if err != nil {
		t.Fatalf("load US100 dungeons: %v", err)
	}
	return c
}

// TestEveryUS100MapParsesAndEncodes verifies that every room in every resolved
// US100 maze parses through fixedMonsters (including teams 50/110/200 and
// spawn option [NPC]) and encodes cleanly through protocol.StartMapUS100.
func TestEveryUS100MapParsesAndEncodes(t *testing.T) {
	c := loadUS100Dungeons(t)
	checked := 0
	for did, d := range c.Dungeons {
		for _, m := range d.Mazes {
			if len(m.Pending) > 0 {
				continue
			}
			for _, r := range m.Rooms {
				script, ok := c.Maps[r.Map]
				if !ok {
					t.Errorf("dungeon %d maze %d room (%d,%d) missing map %d", did, m.Index, r.X, r.Y, r.Map)
					continue
				}
				mons, err := fixedMonsters(script, d.BasisLevel)
				if err != nil {
					t.Errorf("dungeon %d maze %d quest %d map %d parse failed: %v", did, m.Index, m.Quest, r.Map, err)
					continue
				}
				if _, err := protocol.StartMapUS100(protocol.StartMapState{
					Position: [2]byte{r.X, r.Y},
					Seed:     1,
					Map:      r.Map,
					Monsters: mons,
				}); err != nil {
					t.Errorf("dungeon %d maze %d quest %d map %d encode failed: %v", did, m.Index, m.Quest, r.Map, err)
					continue
				}
				checked++
			}
		}
	}
	if checked < 1500 {
		t.Fatalf("expected >1500 resolved US100 rooms, checked %d", checked)
	}
}

// TestQuest3191DummyBossCompletesWithoutBossCheck replays the exact Dungeon 15
// Maze 6 (Quest 3191: 57980 -> 57981) live flow where the sole boss (63821) is
// a [dummy] [boss] destroyed by cutscene with killer=0xFFFF and no CMD 117.
func TestQuest3191DummyBossCompletesWithoutBossCheck(t *testing.T) {
	c := loadUS100Dungeons(t)
	s, err := Select(c, protocol.DungeonSelection{ID: 15}, 29, map[uint16]bool{3191: true})
	if err != nil {
		t.Fatalf("select dungeon 15 quest 3191: %v", err)
	}
	if s.Maze.Index != 6 || s.Room.Map != 57980 {
		t.Fatalf("unexpected start maze=%d map=%d", s.Maze.Index, s.Room.Map)
	}
	s.Loaded = true
	for _, m := range s.Monsters {
		if _, err := s.ConfirmDeath(uint32(m.Entity), 65535, 10); err != nil {
			t.Fatalf("clear 57980 monster %x: %v", m.Entity, err)
		}
	}
	s, err = s.Move(c, [2]byte{0, 0})
	if err != nil {
		t.Fatalf("move to boss room 57981: %v", err)
	}
	if s.Room.Map != 57981 || !s.Room.Boss {
		t.Fatalf("unexpected boss room: %+v", s.Room)
	}
	s.Loaded = true
	// Entity 0x1003 (template 63821, [dummy] [boss]) dies with killer 0xFFFF.
	var dummyBoss uint16
	for _, m := range s.Monsters {
		if m.Rank == 3 && m.NonCombat && m.Template == 63821 {
			dummyBoss = m.Entity
		}
	}
	if dummyBoss == 0 {
		t.Fatalf("expected dummy boss 63821 in map 57981, got %+v", s.Monsters)
	}
	if _, err := s.ConfirmDeath(uint32(dummyBoss), 65535, 10); err != nil {
		t.Fatalf("confirm dummy boss death: %v", err)
	}
	if !s.Completed() {
		t.Fatal("expected Quest 3191 boss room 57981 to complete after dummy boss death")
	}
	if s.CompletionTarget() != 0 {
		t.Fatalf("expected CompletionTarget=0 for script-killed dummy boss, got %d", s.CompletionTarget())
	}
	found := false
	for _, id := range s.ClearedMaps() {
		if id == 57981 {
			found = true
		}
	}
	if !found {
		t.Fatalf("ClearedMaps %v missing 57981", s.ClearedMaps())
	}
}

// TestAllUS100DummyOnlyBossRoomsComplete verifies that every resolved US100
// scenario boss room whose Rank==3 bosses are all NonCombat ([dummy]/team0)
// completes when those bosses die with killer=0xFFFF without CMD 117.
func TestAllUS100DummyOnlyBossRoomsComplete(t *testing.T) {
	c := loadUS100Dungeons(t)
	tested := 0
	for did, d := range c.Dungeons {
		if d.Tutorial || d.MovableEvenBossDie || d.IsLostLand() {
			continue
		}
		for _, m := range d.Mazes {
			if len(m.Pending) > 0 {
				continue
			}
			for _, r := range m.Rooms {
				if !r.Boss || [2]byte{r.X, r.Y} != m.Boss {
					continue
				}
				mons, err := fixedMonsters(c.Maps[r.Map], d.BasisLevel)
				if err != nil {
					t.Fatalf("d%d m%d map %d: %v", did, m.Index, r.Map, err)
				}
				bossCount, nonCombatBoss := 0, 0
				for _, mob := range mons {
					if protocol.IsBossRank(mob.Rank) {
						bossCount++
						if mob.NonCombat {
							nonCombatBoss++
						}
					}
				}
				if bossCount == 0 || bossCount != nonCombatBoss {
					continue
				}
				sess := &Session{
					Definition: d,
					Maze:       m,
					Room:       r,
					Monsters:   mons,
					Loaded:     true,
					Dead:       map[uint16]bool{},
					Visited:    map[uint32][]protocol.DungeonMonster{r.Map: mons},
				}
				sess.applyRoomMeta(c.Maps[r.Map])
				for _, mob := range mons {
					if protocol.IsBossRank(mob.Rank) {
						if _, err := sess.ConfirmDeath(uint32(mob.Entity), 65535, 10); err != nil {
							t.Fatalf("d%d q%d map %d death: %v", did, m.Quest, r.Map, err)
						}
					}
				}
				if !sess.Completed() {
					t.Errorf("d%d m%d q%d map %d did not complete after all %d dummy bosses died", did, m.Index, m.Quest, r.Map, bossCount)
				}
				tested++
			}
		}
	}
	if tested < 40 {
		t.Fatalf("expected >=40 dummy-only scenario boss rooms in US100 catalog, tested %d", tested)
	}
}

// TestBosslessCombatBossRoomsCompleteOnRoomClear verifies that non-tutorial
// boss rooms without a [boss] row (e.g. Q3295 map 92066, Q7906 map 655614,
// D517 free route map 15351) complete once all combat monsters are defeated.
func TestBosslessCombatBossRoomsCompleteOnRoomClear(t *testing.T) {
	c := loadUS100Dungeons(t)
	cases := []struct {
		dungeon uint32
		quest   uint16
		bossMap uint32
	}{
		{42, 3295, 92066},
		{40, 7906, 655614},
		{517, 0, 15351},
	}
	for _, tc := range cases {
		d := c.Dungeons[tc.dungeon]
		var maze *catalog.DungeonMaze
		var bossRoom catalog.DungeonRoom
		foundRoom := false
		for i := range d.Mazes {
			if d.Mazes[i].Quest != tc.quest {
				continue
			}
			for _, r := range d.Mazes[i].Rooms {
				if r.Map == tc.bossMap {
					maze = &d.Mazes[i]
					bossRoom = r
					foundRoom = true
					break
				}
			}
			if foundRoom {
				break
			}
		}
		if !foundRoom || maze == nil {
			t.Fatalf("missing maze/room for d%d q%d map %d", tc.dungeon, tc.quest, tc.bossMap)
		}
		mons, err := fixedMonsters(c.Maps[tc.bossMap], d.BasisLevel)
		if err != nil {
			t.Fatalf("parse map %d: %v", tc.bossMap, err)
		}
		s := &Session{
			Definition: d,
			Maze:       *maze,
			Room:       bossRoom,
			Monsters:   mons,
			Loaded:     true,
			Dead:       map[uint16]bool{},
			Visited:    map[uint32][]protocol.DungeonMonster{tc.bossMap: mons},
		}
		s.applyRoomMeta(c.Maps[tc.bossMap])
		for _, m := range mons {
			if !m.NonCombat {
				if _, err := s.ConfirmDeath(uint32(m.Entity), 65535, 10); err != nil {
					t.Fatalf("map %d death: %v", tc.bossMap, err)
				}
			}
		}
		if !s.Completed() {
			t.Errorf("d%d q%d map %d did not complete after clearing all combat mobs", tc.dungeon, tc.quest, tc.bossMap)
		}
	}
}

// TestEnemyAIBossAndLayeredBossRoomsComplete verifies completion for:
// 1. Enemy [ai character] ([monster] [boss]) killed by player (CMD 117 + CMD 39)
// 2. Enemy [ai character] ([monster] [boss]) destroyed by script (killer=0xFFFF)
// 3. Layered boss map [CHANGE MAP] (D195 Q3881: 70575 -> layered 70574)
func TestEnemyAIBossAndLayeredBossRoomsComplete(t *testing.T) {
	c := loadUS100Dungeons(t)

	// 1. D24 Q3203 Map 53399 (enemy AI boss 5007, player kills it -> CMD 117 + CMD 39)
	{
		d := c.Dungeons[24]
		var maze catalog.DungeonMaze
		for _, m := range d.Mazes {
			if m.Quest == 3203 {
				maze = m
				break
			}
		}
		var bossRoom catalog.DungeonRoom
		for _, r := range maze.Rooms {
			if r.Map == 53399 {
				bossRoom = r
			}
		}
		s := &Session{Definition: d, Maze: maze, Room: bossRoom, Loaded: true, Dead: map[uint16]bool{}, Visited: map[uint32][]protocol.DungeonMonster{53399: nil}}
		s.applyRoomMeta(c.Maps[53399])
		if s.EnemyAIBossCount != 1 {
			t.Fatalf("map 53399 expected EnemyAIBossCount=1, got %d", s.EnemyAIBossCount)
		}
		if err := s.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: 0x2001}, 10); err != nil {
			t.Fatalf("map 53399 BossCheck on enemy AI boss: %v", err)
		}
		if _, err := s.ConfirmDeath(0x2001, 10, 10); err != nil {
			t.Fatalf("map 53399 ConfirmDeath on enemy AI boss: %v", err)
		}
		if !s.Completed() || s.CompletionTarget() != 0x2001 {
			t.Fatalf("map 53399 failed to complete: completed=%v target=%x", s.Completed(), s.CompletionTarget())
		}
	}

	// 2. D26 Q3213 Map 53529 (enemy AI boss 2004 Aganzo spawned via NOTI 29 Rank=8)
	{
		d := c.Dungeons[26]
		var maze catalog.DungeonMaze
		for _, m := range d.Mazes {
			if m.Quest == 3213 {
				maze = m
				break
			}
		}
		var bossRoom catalog.DungeonRoom
		for _, r := range maze.Rooms {
			if r.Map == 53529 {
				bossRoom = r
			}
		}
		mons, err := fixedMonsters(c.Maps[53529], d.BasisLevel)
		if err != nil {
			t.Fatalf("fixedMonsters(53529): %v", err)
		}
		if len(mons) != 1 || mons[0].Template != 2004 || mons[0].Rank != 8 || mons[0].Team != 100 || mons[0].SourceIndex != 0 || mons[0].NonCombat {
			t.Fatalf("map 53529 expected AI boss 2004 (Rank=8 Team=100 SourceIndex=0), got %+v", mons)
		}
		if _, err := protocol.StartMapUS100(protocol.StartMapState{Position: [2]byte{bossRoom.X, bossRoom.Y}, Seed: 1, Map: 53529, Monsters: mons}); err != nil {
			t.Fatalf("StartMapUS100(53529) failed: %v", err)
		}
		// 2a. Script-destroyed by 53529.act at HP<=50% (killer=0xFFFF, no CMD 117)
		s := &Session{Definition: d, Maze: maze, Room: bossRoom, Monsters: mons, Loaded: true, Dead: map[uint16]bool{}, Visited: map[uint32][]protocol.DungeonMonster{53529: mons}}
		s.applyRoomMeta(c.Maps[53529])
		if _, err := s.ConfirmDeath(uint32(mons[0].Entity), 65535, 10); err != nil {
			t.Fatalf("map 53529 script death on enemy AI boss: %v", err)
		}
		if !s.Completed() {
			t.Fatal("map 53529 failed to complete after script-killed enemy AI boss")
		}
		// 2b. Directly killed by player (CMD 117 + CMD 39 killer=actor)
		s2 := &Session{Definition: d, Maze: maze, Room: bossRoom, Monsters: mons, Loaded: true, Dead: map[uint16]bool{}, Visited: map[uint32][]protocol.DungeonMonster{53529: mons}}
		s2.applyRoomMeta(c.Maps[53529])
		if err := s2.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: mons[0].Entity}, 10); err != nil {
			t.Fatalf("map 53529 BossCheck on enemy AI boss: %v", err)
		}
		if _, err := s2.ConfirmDeath(uint32(mons[0].Entity), 10, 10); err != nil {
			t.Fatalf("map 53529 player kill on enemy AI boss: %v", err)
		}
		if !s2.Completed() || s2.CompletionTarget() != mons[0].Entity {
			t.Fatalf("map 53529 failed to complete on direct kill: completed=%v target=%x", s2.Completed(), s2.CompletionTarget())
		}
	}

	// 2c. D159 Q3463 Map 70300 (enemy AI boss 806 + ally AI 5009: ally is NonCombat and never blocks completion)
	{
		d := c.Dungeons[159]
		var maze catalog.DungeonMaze
		for _, m := range d.Mazes {
			if m.Quest == 3463 {
				maze = m
				break
			}
		}
		var bossRoom catalog.DungeonRoom
		for _, r := range maze.Rooms {
			if r.Map == 70300 {
				bossRoom = r
			}
		}
		mons, err := fixedMonsters(c.Maps[70300], d.BasisLevel)
		if err != nil {
			t.Fatalf("fixedMonsters(70300): %v", err)
		}
		if len(mons) != 2 || mons[0].Template != 806 || mons[0].Rank != 8 || mons[0].Team != 100 || mons[1].Template != 5009 || mons[1].Rank != 5 || mons[1].Team != 0 || !mons[1].NonCombat {
			t.Fatalf("map 70300 unexpected AI rows: %+v", mons)
		}
		s := &Session{Definition: d, Maze: maze, Room: bossRoom, Monsters: mons, Loaded: true, Dead: map[uint16]bool{}, Visited: map[uint32][]protocol.DungeonMonster{70300: mons}}
		s.applyRoomMeta(c.Maps[70300])
		if err := s.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: mons[0].Entity}, 10); err != nil {
			t.Fatalf("map 70300 BossCheck: %v", err)
		}
		if _, err := s.ConfirmDeath(uint32(mons[0].Entity), 10, 10); err != nil {
			t.Fatalf("map 70300 ConfirmDeath: %v", err)
		}
		if !s.Completed() {
			t.Fatal("map 70300 failed to complete while ally AI 5009 remained alive")
		}
	}

	// 3. D195 Q3881 Map 70575 -> layered 70574
	{
		d := c.Dungeons[195]
		var maze catalog.DungeonMaze
		for _, m := range d.Mazes {
			if m.Quest == 3881 {
				maze = m
				break
			}
		}
		var bossRoom catalog.DungeonRoom
		for _, r := range maze.Rooms {
			if r.Map == 70575 {
				bossRoom = r
			}
		}
		s := &Session{Definition: d, Maze: maze, Room: bossRoom, Loaded: true, Dead: map[uint16]bool{}, Visited: map[uint32][]protocol.DungeonMonster{70575: nil}}
		s.applyRoomMeta(c.Maps[70575])
		if err := s.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: 0x1050}, 10); err != nil {
			t.Fatalf("map 70575 layered BossCheck: %v", err)
		}
		if _, err := s.ConfirmDeath(0x1050, 10, 10); err != nil {
			t.Fatalf("map 70575 layered ConfirmDeath: %v", err)
		}
		if !s.Completed() {
			t.Fatal("map 70575 layered boss room failed to complete")
		}
		has70574 := false
		for _, id := range s.ClearedMaps() {
			if id == 70574 {
				has70574 = true
			}
		}
		if !has70574 {
			t.Fatalf("ClearedMaps %v missing layered target 70574", s.ClearedMaps())
		}
	}
}

// TestPassiveObjectBossRoomsRecognizeTargetAndComplete verifies passive object
// parsing and completion for Q3205 (53493/80458), Q3210 (53508/80456), and
// Q3446 (53627/80454).
func TestPassiveObjectBossRoomsRecognizeTargetAndComplete(t *testing.T) {
	c := loadUS100Dungeons(t)
	cases := []struct {
		dungeon uint32
		quest   uint16
		bossMap uint32
		objTpl  uint32
	}{
		{25, 3205, 53493, 80458},
		{27, 3210, 53508, 80456},
		{146, 3446, 53627, 80454},
	}
	for _, tc := range cases {
		d := c.Dungeons[tc.dungeon]
		var maze catalog.DungeonMaze
		for _, m := range d.Mazes {
			if m.Quest == tc.quest {
				maze = m
				break
			}
		}
		var bossRoom catalog.DungeonRoom
		for _, r := range maze.Rooms {
			if r.Map == tc.bossMap {
				bossRoom = r
			}
		}
		mons, err := fixedMonsters(c.Maps[tc.bossMap], d.BasisLevel)
		if err != nil {
			t.Fatalf("parse map %d: %v", tc.bossMap, err)
		}
		s := &Session{Definition: d, Maze: maze, Room: bossRoom, Monsters: mons, Loaded: true, Dead: map[uint16]bool{}, Visited: map[uint32][]protocol.DungeonMonster{tc.bossMap: mons}}
		s.applyRoomMeta(c.Maps[tc.bossMap])
		if !s.HasPassiveObject(tc.objTpl) {
			t.Fatalf("map %d missing expected passive object %d", tc.bossMap, tc.objTpl)
		}
		if seq, ok := s.ConfirmPassiveObjectDeath(tc.objTpl, 65535); !ok || seq < 0xF000 {
			t.Fatalf("map %d ConfirmPassiveObjectDeath(%d) failed: seq=%x ok=%v", tc.bossMap, tc.objTpl, seq, ok)
		}
		if !s.CompletePassiveBossRoom() || !s.Completed() {
			t.Fatalf("map %d CompletePassiveBossRoom failed", tc.bossMap)
		}
	}
}

// TestMultiBossRoomAcceptsSubsequentRealBossCheck verifies that multi-boss
// rooms (e.g. D17 Q3189 Map 57970) accept CMD 117 for additional real bosses
// while the encounter is active, then complete once all bosses die.
func TestMultiBossRoomAcceptsSubsequentRealBossCheck(t *testing.T) {
	c := loadUS100Dungeons(t)
	d := c.Dungeons[17]
	var maze catalog.DungeonMaze
	for _, m := range d.Mazes {
		if m.Quest == 3189 {
			maze = m
			break
		}
	}
	var bossRoom catalog.DungeonRoom
	for _, r := range maze.Rooms {
		if r.Map == 57970 {
			bossRoom = r
		}
	}
	mons, err := fixedMonsters(c.Maps[57970], d.BasisLevel)
	if err != nil {
		t.Fatalf("parse 57970: %v", err)
	}
	s := &Session{Definition: d, Maze: maze, Room: bossRoom, Monsters: mons, Loaded: true, Dead: map[uint16]bool{}, Visited: map[uint32][]protocol.DungeonMonster{57970: mons}}
	s.applyRoomMeta(c.Maps[57970])
	// Real bosses are index 0 and 1; dummy boss is index 2.
	if err := s.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: mons[0].Entity}, 10); err != nil {
		t.Fatalf("first BossCheck: %v", err)
	}
	if _, err := s.ConfirmDeath(uint32(mons[0].Entity), 10, 10); err != nil {
		t.Fatalf("first boss death: %v", err)
	}
	if err := s.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: mons[1].Entity}, 10); err != nil {
		t.Fatalf("second real BossCheck refused: %v", err)
	}
	if _, err := s.ConfirmDeath(uint32(mons[1].Entity), 10, 10); err != nil {
		t.Fatalf("second boss death: %v", err)
	}
	if s.Completed() {
		t.Fatal("completed before dummy boss died")
	}
	if _, err := s.ConfirmDeath(uint32(mons[2].Entity), 65535, 10); err != nil {
		t.Fatalf("dummy boss death: %v", err)
	}
	if !s.Completed() || s.CompletionTarget() != mons[0].Entity {
		t.Fatalf("expected completion with first boss target %x, got completed=%v target=%x", mons[0].Entity, s.Completed(), s.CompletionTarget())
	}
}

func TestMixedTeamZeroAndEnemyBossRoomsComplete(t *testing.T) {
	c := loadUS100Dungeons(t)

	// 1. Quest 3335 Map 76231 exact replay: friendly Team=0 Michelle (75067) + enemy Team=100 DungeonClear dummy (75100).
	{
		bossRoom := catalog.DungeonRoom{X: 1, Y: 0, Map: 76231, Boss: true}
		mons := []protocol.DungeonMonster{
			{Entity: 0x1000, SourceIndex: 0, Template: 75067, Level: 46, Rank: 3, Team: 0, NonCombat: true},
			{Entity: 0x1001, SourceIndex: 1, Template: 75100, Level: 46, Rank: 3, Team: 100, NonCombat: true},
		}
		s := &Session{
			Definition: catalog.DungeonDefinition{ID: 61, BasisLevel: 46},
			Maze:       catalog.DungeonMaze{Index: 3, Quest: 3335, Boss: [2]byte{1, 0}, Rooms: []catalog.DungeonRoom{bossRoom}},
			Room:       bossRoom,
			Monsters:   mons,
			Loaded:     true,
			Dead:       map[uint16]bool{},
			Visited:    map[uint32][]protocol.DungeonMonster{76231: mons},
		}
		if _, err := s.ConfirmDeath(0x1001, 10, 10); err != nil {
			t.Fatalf("confirm death of 75100 failed: %v", err)
		}
		if !s.Completed() {
			t.Fatal("expected Quest 3335 map 76231 to complete without killing friendly Team=0 boss 75067")
		}
		if s.CompletionTarget() != 0 {
			t.Fatalf("expected CompletionTarget=0 for dummy boss room 76231, got %d", s.CompletionTarget())
		}
		found76231 := false
		for _, id := range s.ClearedMaps() {
			if id == 76231 {
				found76231 = true
				break
			}
		}
		if !found76231 {
			t.Fatalf("ClearedMaps %v missing 76231", s.ClearedMaps())
		}
	}

	// 2. Quest 3440 Map 53625 real US100 catalog replay: Team=0 dummy boss (1) + Team=100 real boss (107003964).
	{
		var d catalog.DungeonDefinition
		var maze catalog.DungeonMaze
		var bossRoom catalog.DungeonRoom
		found := false
		for _, def := range c.Dungeons {
			for _, m := range def.Mazes {
				if m.Quest != 3440 {
					continue
				}
				for _, r := range m.Rooms {
					if r.Map == 53625 {
						d = def
						maze = m
						bossRoom = r
						found = true
						break
					}
				}
				if found {
					break
				}
			}
			if found {
				break
			}
		}
		if !found {
			t.Fatal("Q3440 map 53625 missing from US100 catalog")
		}
		mons, err := fixedMonsters(c.Maps[53625], d.BasisLevel)
		if err != nil {
			t.Fatalf("parse map 53625: %v", err)
		}
		var enemyBoss uint16
		for _, m := range mons {
			if protocol.IsBossRank(m.Rank) && m.Team != 0 {
				enemyBoss = m.Entity
				break
			}
		}
		if enemyBoss == 0 {
			t.Fatalf("expected enemy boss in map 53625, got %+v", mons)
		}
		s := &Session{
			Definition: d,
			Maze:       maze,
			Room:       bossRoom,
			Monsters:   mons,
			Loaded:     true,
			Dead:       map[uint16]bool{},
			Visited:    map[uint32][]protocol.DungeonMonster{53625: mons},
		}
		s.applyRoomMeta(c.Maps[53625])
		if err := s.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: enemyBoss}, 10); err != nil {
			t.Fatalf("BossCheck 53625: %v", err)
		}
		if _, err := s.ConfirmDeath(uint32(enemyBoss), 10, 10); err != nil {
			t.Fatalf("ConfirmDeath 53625: %v", err)
		}
		if !s.Completed() || s.CompletionTarget() != enemyBoss {
			t.Fatalf("expected Q3440 map 53625 to complete with target %x without killing Team=0 dummy boss, got completed=%v target=%x",
				enemyBoss, s.Completed(), s.CompletionTarget())
		}
	}
}

func TestLayeredFlashbackReturnToBaseBossRoomCompletes(t *testing.T) {
	maze := catalog.DungeonMaze{
		Index: 3,
		Quest: 3444,
		Start: [2]byte{3, 1},
		Boss:  [2]byte{3, 2},
		Rooms: []catalog.DungeonRoom{
			{X: 3, Y: 1, Map: 53647},
			{X: 3, Y: 2, Map: 53654, Boss: true, LayeredMaps: []uint32{53662}},
		},
	}
	dcat := catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{
			148: {ID: 148, BasisLevel: 56, Mazes: []catalog.DungeonMaze{maze}},
		},
		Maps: map[uint32]catalog.ScriptRecord{
			53647: {},
			53654: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[monster]"},
					{Type: 0, Value: 107004988}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 390}, {Type: 0, Value: 257}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[boss]"},
					{Type: 0, Value: 65019}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 232}, {Type: 0, Value: 220}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
				},
			},
			53662: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[monster]"},
					{Type: 0, Value: 65018}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 390}, {Type: 0, Value: 257}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
				},
			},
		},
	}

	sess, err := Select(dcat, protocol.DungeonSelection{ID: 148}, 60, map[uint16]bool{3444: true})
	if err != nil {
		t.Fatalf("Select(148): %v", err)
	}
	sess.Loaded = true

	// Layered move on non-layered start room (3, 1) must still fail.
	if _, err := sess.MoveWithMode(dcat, [2]byte{3, 1}, true); err == nil {
		t.Fatal("MoveWithMode(layered=true) on room without LayeredMaps unexpectedly succeeded")
	}

	// Move normally into base boss room 53654.
	sess, err = sess.MoveWithMode(dcat, [2]byte{3, 2}, false)
	if err != nil {
		t.Fatalf("MoveWithMode to 53654: %v", err)
	}
	if sess.Room.Map != 53654 || sess.LayerStep != 0 {
		t.Fatalf("expected base boss room 53654 layer 0, got map=%d step=%d", sess.Room.Map, sess.LayerStep)
	}
	var bossEntity uint16
	for _, m := range sess.Monsters {
		if m.Template == 107004988 && protocol.IsBossRank(m.Rank) {
			bossEntity = m.Entity
		}
	}
	if bossEntity == 0 {
		t.Fatalf("missing boss 107004988 in 53654: %+v", sess.Monsters)
	}
	baseCount := len(sess.Monsters)
	sess.Loaded = true

	// First layered [CHANGE MAP]: 53654 -> 53662.
	sess, err = sess.MoveWithMode(dcat, [2]byte{3, 2}, true)
	if err != nil {
		t.Fatalf("first MoveWithMode(layered=true) -> 53662: %v", err)
	}
	if sess.Room.Map != 53662 || sess.LayerStep != 1 {
		t.Fatalf("expected layered map 53662 step 1, got map=%d step=%d", sess.Room.Map, sess.LayerStep)
	}
	sess.Loaded = true

	// Second layered [CHANGE MAP]: 53662 -> return to base 53654 with original boss entity.
	sess, err = sess.MoveWithMode(dcat, [2]byte{3, 2}, true)
	if err != nil {
		t.Fatalf("second MoveWithMode(layered=true) return -> 53654: %v", err)
	}
	if sess.Room.Map != 53654 || sess.LayerStep != 0 || len(sess.Monsters) != baseCount {
		t.Fatalf("unexpected returned room: map=%d step=%d monsters=%d want=%d", sess.Room.Map, sess.LayerStep, len(sess.Monsters), baseCount)
	}
	var returnedBossEntity uint16
	for _, m := range sess.Monsters {
		if m.Template == 107004988 && protocol.IsBossRank(m.Rank) {
			returnedBossEntity = m.Entity
		}
	}
	if returnedBossEntity != bossEntity {
		t.Fatalf("returned boss entity = %#x, want original %#x", returnedBossEntity, bossEntity)
	}
	sess.Loaded = true

	if err := sess.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: bossEntity}, 10); err != nil {
		t.Fatalf("BossCheck(%#x): %v", bossEntity, err)
	}
	if _, err := sess.ConfirmDeath(uint32(bossEntity), 10, 10); err != nil {
		t.Fatalf("ConfirmDeath(%#x): %v", bossEntity, err)
	}
	if !sess.Completed() {
		t.Fatal("expected dungeon session to complete after killing base boss on return")
	}
	cleared := map[uint32]bool{}
	for _, id := range sess.ClearedMaps() {
		cleared[id] = true
	}
	if !cleared[53654] || !cleared[53662] {
		t.Fatalf("ClearedMaps = %v, want both 53654 and 53662", sess.ClearedMaps())
	}
}

func TestDestroyObjectClearConditionCompletesWithLayeredAndMultiCount(t *testing.T) {
	// 1. Single-object destroy condition (like D7156 Q3447 map 70185 object 69292).
	mazeSingle := catalog.DungeonMaze{
		Index:               0,
		Quest:               3447,
		Start:               [2]byte{0, 0},
		Boss:                [2]byte{1, 0},
		ClearDestroyObjects: []catalog.DestroyObjectClearCondition{{Template: 69292, Count: 1}},
		Rooms: []catalog.DungeonRoom{
			{X: 0, Y: 0, Map: 70184},
			{X: 1, Y: 0, Map: 70185, Boss: true},
		},
	}
	dcatSingle := catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{
			7156: {ID: 7156, BasisLevel: 57, Mazes: []catalog.DungeonMaze{mazeSingle}},
		},
		Maps: map[uint32]catalog.ScriptRecord{
			70184: {},
			70185: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[passive object]"},
					{Type: 0, Value: 709}, {Type: 0, Value: 100}, {Type: 0, Value: 100}, {Type: 0, Value: 0},
					{Type: 0, Value: 69292}, {Type: 0, Value: 476}, {Type: 0, Value: 234}, {Type: 0, Value: 0},
					{Type: 3, Text: "[/passive object]"},
				},
			},
		},
	}
	sess, err := Select(dcatSingle, protocol.DungeonSelection{ID: 7156}, 63, map[uint16]bool{3447: true})
	if err != nil {
		t.Fatalf("Select(7156): %v", err)
	}
	sess.Loaded = true
	sess, err = sess.MoveWithMode(dcatSingle, [2]byte{1, 0}, false)
	if err != nil {
		t.Fatalf("MoveWithMode(1,0): %v", err)
	}
	sess.Loaded = true
	if _, ok := sess.ConfirmPassiveObjectDeath(709, 65535); !ok {
		t.Fatal("expected decorative object 709 confirmation")
	}
	if sess.CompleteDestroyObjectCondition() || sess.Completed() {
		t.Fatal("decorative object 709 must not complete D7156")
	}
	if _, ok := sess.ConfirmPassiveObjectDeath(69292, 65535); !ok {
		t.Fatal("expected target object 69292 confirmation")
	}
	if !sess.CompleteDestroyObjectCondition() || !sess.Completed() {
		t.Fatal("destroying 69292 must complete D7156 via CompleteDestroyObjectCondition")
	}

	// 2. Layered boss room & multi-count condition across MoveWithMode (like sealforest Q3449).
	mazeLayered := catalog.DungeonMaze{
		Index:               0,
		Quest:               3449,
		Start:               [2]byte{5, 0},
		Boss:                [2]byte{6, 0},
		ClearDestroyObjects: []catalog.DestroyObjectClearCondition{{Template: 69292, Count: 2}},
		Rooms: []catalog.DungeonRoom{
			{X: 5, Y: 0, Map: 70191},
			{X: 6, Y: 0, Map: 70192, Boss: true, LayeredMaps: []uint32{70350}},
		},
	}
	dcatLayered := catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{
			7157: {ID: 7157, BasisLevel: 58, Mazes: []catalog.DungeonMaze{mazeLayered}},
		},
		Maps: map[uint32]catalog.ScriptRecord{
			70191: {},
			70192: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[passive object]"},
					{Type: 0, Value: 69292}, {Type: 0, Value: 580}, {Type: 0, Value: 218}, {Type: 0, Value: 0},
					{Type: 3, Text: "[/passive object]"},
				},
			},
			70350: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[passive object]"},
					{Type: 0, Value: 69292}, {Type: 0, Value: 580}, {Type: 0, Value: 218}, {Type: 0, Value: 0},
					{Type: 3, Text: "[/passive object]"},
				},
			},
		},
	}
	sess2, err := Select(dcatLayered, protocol.DungeonSelection{ID: 7157}, 63, map[uint16]bool{3449: true})
	if err != nil {
		t.Fatalf("Select(7157): %v", err)
	}
	sess2.Loaded = true
	sess2, err = sess2.MoveWithMode(dcatLayered, [2]byte{6, 0}, false)
	if err != nil {
		t.Fatalf("MoveWithMode(6,0): %v", err)
	}
	sess2.Loaded = true
	if _, ok := sess2.ConfirmPassiveObjectDeath(69292, 65535); !ok {
		t.Fatal("first 69292 destruction failed")
	}
	if sess2.CompleteDestroyObjectCondition() || sess2.Completed() {
		t.Fatal("expected Count=2 condition not to complete after 1 death")
	}
	sess2, err = sess2.MoveWithMode(dcatLayered, [2]byte{6, 0}, true)
	if err != nil {
		t.Fatalf("MoveWithMode(6,0 layered): %v", err)
	}
	sess2.Loaded = true
	if _, ok := sess2.ConfirmPassiveObjectDeath(69292, 65535); !ok {
		t.Fatal("second 69292 destruction on layered map failed")
	}
	if !sess2.CompleteDestroyObjectCondition() || !sess2.Completed() {
		t.Fatal("expected layered room + preserved count=2 destroy condition to complete")
	}
}
