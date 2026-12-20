package dungeon

import (
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"encoding/hex"
	"slices"
	"testing"
)

func TestUS100NextMirkwoodStoryRooms(t *testing.T) {
	c, e := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	for _, r := range []struct {
		q         uint16
		d, target uint32
	}{{3148, 9, 76156}, {3149, 7, 76166}, {3150, 8, 76176}} {
		s, e := Select(c, protocol.DungeonSelection{ID: r.d}, 20, map[uint16]bool{r.q: true})
		if e != nil {
			t.Fatal(e)
		}
		found := false
		for _, room := range s.Maze.Rooms {
			if _, e := fixedMonsters(c.Maps[room.Map], s.Definition.BasisLevel); e != nil {
				t.Fatal(e)
			}
			if room.Map == r.target && room.Boss {
				found = true
			}
		}
		if !found || s.Maze.Quest != r.q {
			t.Fatalf("quest %d missing required boss map %d", r.q, r.target)
		}
	}
}

func TestUS100DarkThunderlandLayeredBossEntryAndClearMaps(t *testing.T) {
	c, e := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	// Exact live captured CMD 16 frame for Dark Thunderland (dungeon 1000, quest 3151).
	raw, _ := hex.DecodeString("e80300000000000000ffff00000000004f0c0000000000000000000000000000")
	req, e := protocol.DecodeDungeonSelection(raw)
	if e != nil {
		t.Fatalf("decode live CMD 16: %v", e)
	}
	for _, tc := range []struct {
		quest      uint16
		bossMap    uint32
		layeredMap uint32
	}{
		{quest: 3151, bossMap: 76186, layeredMap: 76187},
		{quest: 3154, bossMap: 76196, layeredMap: 76197},
	} {
		s, err := Select(c, req, 15, map[uint16]bool{tc.quest: true})
		if err != nil {
			t.Fatalf("quest %d select dungeon 1000 failed: %v", tc.quest, err)
		}
		if err := CheckEntryRoute(c, s.Definition, s.Maze); err != nil {
			t.Fatalf("quest %d CheckEntryRoute failed: %v", tc.quest, err)
		}
		// Simulate reaching the boss room and confirm ClearedMaps includes both
		// the base boss map and its paired layered map (quest 3151 checks 76187,
		// quest 3154 checks 76196).
		s.Visited[tc.bossMap] = nil
		cleared := map[uint32]bool{}
		for _, id := range s.ClearedMaps() {
			cleared[id] = true
		}
		if !cleared[tc.bossMap] || !cleared[tc.layeredMap] {
			t.Fatalf("quest %d cleared maps=%v, want both %d and %d", tc.quest, s.ClearedMaps(), tc.bossMap, tc.layeredMap)
		}
	}
}

func TestUS100SpiderKingdomAndExpandedScenarioRoutes(t *testing.T) {
	c, e := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	// Exact live captured CMD 16 frame for Spider Kingdom (dungeon 150, quest 3237).
	raw, _ := hex.DecodeString("960000000000000000ffff0000000000a50c0000000000000000000000000000")
	req, e := protocol.DecodeDungeonSelection(raw)
	if e != nil {
		t.Fatalf("decode live CMD 16: %v", e)
	}
	s, err := Select(c, req, 42, map[uint16]bool{3237: true})
	if err != nil {
		t.Fatalf("quest 3237 select dungeon 150 failed: %v", err)
	}
	if s.Maze.Index != 2 || s.Maze.Quest != 3237 {
		t.Fatalf("unexpected Spider Kingdom maze=%d quest=%d, want maze=2 quest=3237", s.Maze.Index, s.Maze.Quest)
	}
	if err := CheckEntryRoute(c, s.Definition, s.Maze); err != nil {
		t.Fatalf("dungeon 150 maze 2 CheckEntryRoute failed: %v", err)
	}
	var boss91366 bool
	for _, rm := range s.Maze.Rooms {
		if rm.Map == 91366 && rm.Boss {
			boss91366 = true
			break
		}
	}
	if !boss91366 {
		t.Fatalf("dungeon 150 maze 2 missing boss room 91366: %+v", s.Maze.Rooms)
	}

	// Verify the other newly re-validated story routes also open and pass CheckEntryRoute.
	for _, tc := range []struct {
		dungeon uint32
		quest   uint16
		mazeIdx byte
	}{
		{dungeon: 156, quest: 3452, mazeIdx: 1},
		{dungeon: 158, quest: 3457, mazeIdx: 1},
		{dungeon: 158, quest: 3460, mazeIdx: 4},
		{dungeon: 159, quest: 3461, mazeIdx: 1},
		{dungeon: 159, quest: 3465, mazeIdx: 4},
		{dungeon: 162, quest: 3487, mazeIdx: 3},
	} {
		sr, err := Select(c, protocol.DungeonSelection{ID: tc.dungeon}, 100, map[uint16]bool{tc.quest: true})
		if err != nil {
			t.Fatalf("dungeon %d quest %d select failed: %v", tc.dungeon, tc.quest, err)
		}
		if sr.Maze.Index != tc.mazeIdx || sr.Maze.Quest != tc.quest {
			t.Fatalf("dungeon %d quest %d picked maze=%d quest=%d, want maze=%d", tc.dungeon, tc.quest, sr.Maze.Index, sr.Maze.Quest, tc.mazeIdx)
		}
		if err := CheckEntryRoute(c, sr.Definition, sr.Maze); err != nil {
			t.Fatalf("dungeon %d quest %d CheckEntryRoute failed: %v", tc.dungeon, tc.quest, err)
		}
	}
}

func TestUS100UnderfootOutskirts7144StoryEntryAndClear(t *testing.T) {
	c, e := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	// Exact live captured CMD 16 frame for Underfoot Outskirts (dungeon 7144, quest 3248).
	raw, _ := hex.DecodeString("e81b00000000000000ffff0000000000b00c0000000000000000000000000000")
	req, e := protocol.DecodeDungeonSelection(raw)
	if e != nil {
		t.Fatalf("decode live CMD 16: %v", e)
	}
	s, err := Select(c, req, 46, map[uint16]bool{3248: true})
	if err != nil {
		t.Fatalf("quest 3248 select dungeon 7144 failed: %v", err)
	}
	if s.Maze.Index != 0 || s.Maze.Quest != 3248 || s.Room.Map != 91472 {
		t.Fatalf("unexpected maze=%d quest=%d startMap=%d, want 0/3248/91472", s.Maze.Index, s.Maze.Quest, s.Room.Map)
	}
	if err := CheckEntryRoute(c, s.Definition, s.Maze); err != nil {
		t.Fatalf("dungeon 7144 CheckEntryRoute failed: %v", err)
	}
	s.Loaded = true
	if !s.RoomCleared() {
		t.Fatalf("expected start room 91472 (team-0 only) to be cleared, monsters=%+v", s.Monsters)
	}
	s, err = s.Move(c, [2]byte{1, 0})
	if err != nil {
		t.Fatalf("move to boss room 91473 failed: %v", err)
	}
	if !s.Room.Boss || s.Room.Map != 91473 {
		t.Fatalf("expected boss room 91473, got %+v", s.Room)
	}
	s.Loaded = true
	var bossEntity uint32
	for _, m := range s.Monsters {
		if protocol.IsBossRank(m.Rank) && m.Template == 107000153 {
			bossEntity = uint32(m.Entity)
			break
		}
	}
	if bossEntity == 0 {
		t.Fatalf("boss template 107000153 missing from room 91473: %+v", s.Monsters)
	}
	if _, err := s.ConfirmDeath(bossEntity, 65535, 10); err != nil {
		t.Fatalf("confirm dummy boss death failed: %v", err)
	}
	if !s.Completed() {
		t.Fatalf("expected dungeon 7144 to be completed after boss 107000153 death")
	}
	cleared := map[uint32]bool{}
	for _, id := range s.ClearedMaps() {
		cleared[id] = true
	}
	if !cleared[91472] || !cleared[91473] {
		t.Fatalf("cleared maps=%v, want both 91472 and 91473", s.ClearedMaps())
	}
}

func TestExpandedDungeonPermitsDifficultyTiers(t *testing.T) {
	c, err := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	var ids []uint32
	for id, indices := range c.Expanded {
		if len(indices) > 0 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if len(ids) == 0 {
		t.Fatal("expected at least one expanded dungeon in dungeons.generated.json")
	}
	expandedID := ids[0]
	d := c.Dungeons[expandedID]
	maze := d.Mazes[c.Expanded[expandedID][0]]
	accepted := map[uint16]bool{}
	if maze.Quest != 0 {
		accepted[maze.Quest] = true
	}
	for diff := byte(0); diff <= 5; diff++ {
		s, err := Select(c, protocol.DungeonSelection{ID: expandedID, Difficulty: diff}, 100, accepted)
		if err != nil {
			t.Fatalf("expanded dungeon %d rejected difficulty %d: %v", expandedID, diff, err)
		}
		if s.Difficulty != diff {
			t.Fatalf("expanded dungeon %d diff=%d, want %d", expandedID, s.Difficulty, diff)
		}
	}
	if _, err := Select(c, protocol.DungeonSelection{ID: expandedID, Difficulty: 6}, byte(d.MinimumLevel), accepted); err == nil {
		t.Fatalf("expanded dungeon %d accepted out-of-range difficulty 6", expandedID)
	}
	if _, err := Select(c, protocol.DungeonSelection{ID: expandedID, SSO: 1}, 100, accepted); err == nil {
		t.Fatalf("expanded dungeon %d accepted special mode SSO=1", expandedID)
	}
}
