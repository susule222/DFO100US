package dungeon

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"testing"
)

func makeHellTestCatalog() catalog.DungeonCatalog {
	hellDef := catalog.DungeonDefinition{
		ID:           85,
		MinimumLevel: 70,
		BasisLevel:   73,
		Script: catalog.ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[maze info]"},
				{Type: 3, Text: "[hell dungeon]"},
				{Type: 0, Value: 1},
				{Type: 3, Text: "[seal door pos]"},
				{Type: 0, Value: 1},
				{Type: 0, Value: 0},
				{Type: 3, Text: "[maze info]"},
				{Type: 3, Text: "[quest connection]"},
				{Type: 0, Value: 0},
				{Type: 0, Value: 3549},
				{Type: 0, Value: -1},
				{Type: 3, Text: "[escape hell]"},
				{Type: 0, Value: 1},
			},
		},
		Mazes: []catalog.DungeonMaze{
			{
				Index: 0,
				Quest: 0,
				Size:  [2]byte{3, 1},
				Start: [2]byte{0, 0},
				Boss:  [2]byte{2, 0},
				Rooms: []catalog.DungeonRoom{
					{X: 0, Y: 0, Map: 21415},
					{X: 1, Y: 0, Map: 21420},
					{X: 2, Y: 0, Map: 21428, Boss: true},
				},
			},
			{
				Index: 1,
				Quest: 3549,
				Size:  [2]byte{2, 1},
				Start: [2]byte{0, 0},
				Boss:  [2]byte{1, 0},
				Rooms: []catalog.DungeonRoom{
					{X: 0, Y: 0, Map: 92426},
					{X: 1, Y: 0, Map: 92434, Boss: true},
				},
			},
		},
	}
	infernoDef := catalog.DungeonDefinition{
		ID:           7527,
		MinimumLevel: 77,
		BasisLevel:   80,
		Script: catalog.ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[hell dungeon]"},
				{Type: 0, Value: 1},
				{Type: 3, Text: "[inferno dungeon]"},
			},
		},
		Mazes: []catalog.DungeonMaze{
			{
				Index: 0,
				Quest: 0,
				Size:  [2]byte{2, 1},
				Start: [2]byte{0, 0},
				Boss:  [2]byte{1, 0},
				Rooms: []catalog.DungeonRoom{
					{X: 0, Y: 0, Map: 80117},
					{X: 1, Y: 0, Map: 80297, Boss: true},
				},
			},
		},
	}
	emptyMap := catalog.ScriptRecord{}
	return catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{
			85:   hellDef,
			7527: infernoDef,
		},
		Maps: map[uint32]catalog.ScriptRecord{
			21415: emptyMap,
			21420: emptyMap,
			21428: emptyMap,
			92426: emptyMap,
			92434: emptyMap,
			80117: emptyMap,
			80297: emptyMap,
		},
		Expanded: map[uint32][]byte{
			85: {0},
		},
	}
}

func TestHellModeSelectPrefersNonScenarioMazeAndAllowsExpanded(t *testing.T) {
	cat := makeHellTestCatalog()
	// With active scenario quest 3549 and Mode2=1 (Hell Party), Select must
	// pick Maze 0 (Quest==0) and allow Expanded route 85.
	s, err := Select(cat, protocol.DungeonSelection{ID: 85, Difficulty: 2, Mode2: 1}, 86, map[uint16]bool{3549: true})
	if err != nil {
		t.Fatalf("Select(85, Mode2=1) failed: %v", err)
	}
	if !s.HellMode {
		t.Fatal("expected s.HellMode == true")
	}
	if s.Maze.Index != 0 || s.Maze.Quest != 0 {
		t.Fatalf("expected non-scenario Maze 0, got index=%d quest=%d", s.Maze.Index, s.Maze.Quest)
	}
	if !s.AssignHellParty(0x12345678) {
		t.Fatal("expected AssignHellParty to succeed")
	}
	if !s.HasHellRoom || s.HellRoom != [2]byte{1, 0} {
		t.Fatalf("expected seal door pos (1,0), got has=%v pos=%v", s.HasHellRoom, s.HellRoom)
	}

	// Start room is not the Hell room, but NOTI 29 HellRoomFlag must be true so the minimap shows the pillar icon.
	if s.NeedsHellPillar() {
		t.Fatal("start room should not need hell pillar")
	}
	if !s.HellRoomFlag() {
		t.Fatal("start room should report HellRoomFlag() == true before Hell room is cleared")
	}
	s.MarkLoaded()
	next, err := s.Move(cat, [2]byte{1, 0})
	if err != nil {
		t.Fatalf("Move(1,0) failed: %v", err)
	}
	if !next.NeedsHellPillar() {
		t.Fatal("Hell room (1,0) should need hell pillar")
	}
	if !next.HellRoomFlag() {
		t.Fatal("Hell room (1,0) should report HellRoomFlag() == true")
	}
	wave := next.EnsureHellPartyWave(0xdeadbeef)
	if len(wave) != 6 {
		t.Fatalf("expected 6 Hell wave actors (3 demons + 3 APCs), got %d", len(wave))
	}
	var demons, apcs int
	for _, m := range wave {
		if !m.SpecialPassiveObject || m.SpecialPassiveObjectIndex != -1 || m.Team != 100 {
			t.Fatalf("unexpected Hell wave flags: %+v", m)
		}
		if protocol.IsAICharacterRank(m.Rank) {
			if m.SourceIndex != protocol.DynamicAIAllySourceIndex {
				t.Fatalf("expected Hell APC SourceIndex=%d, got %d", protocol.DynamicAIAllySourceIndex, m.SourceIndex)
			}
			apcs++
		} else {
			demons++
		}
	}
	if demons != 3 || apcs != 3 {
		t.Fatalf("expected 3 demons + 3 APCs, got %d + %d", demons, apcs)
	}
	// Calling EnsureHellPartyWave again on the same map must not duplicate.
	if again := next.EnsureHellPartyWave(0xdeadbeef); len(again) != 0 {
		t.Fatalf("expected no duplicate wave, got %d", len(again))
	}
	if !next.HasPassiveObject(HellGatePillarTemplate) {
		t.Fatal("expected Hell Gate Pillar 30528 registered in PassiveObjects")
	}

	// ConfirmDeath must accept Hell wave deaths and dynamic Hell room entities.
	next.MarkLoaded()
	for _, m := range wave {
		if _, err := next.ConfirmDeath(uint32(m.Entity), 10, 10); err != nil {
			t.Fatalf("ConfirmDeath(%d) failed: %v", m.Entity, err)
		}
	}
	if _, err := next.ConfirmDeath(5500, 10, 10); err != nil {
		t.Fatalf("expected dynamic entity death in Hell room to succeed, got %v", err)
	}
	// After killing all monsters in the Hell room, moving to another room must clear HellRoomFlag().
	back, err := next.Move(cat, [2]byte{0, 0})
	if err != nil {
		t.Fatalf("Move(0,0) after clearing hell room failed: %v", err)
	}
	if back.HellRoomFlag() {
		t.Fatal("expected HellRoomFlag() == false after Hell room is cleared")
	}
}

func TestHellRoomFlagNormalAndInferno(t *testing.T) {
	cat := makeHellTestCatalog()
	normal, err := Select(cat, protocol.DungeonSelection{ID: 85, Difficulty: 0, Mode2: 0}, 86, nil)
	if err != nil {
		t.Fatalf("Select(85 normal) failed: %v", err)
	}
	if normal.HellRoomFlag() {
		t.Fatal("normal run without Hell room must report HellRoomFlag() == false")
	}

	inferno, err := Select(cat, protocol.DungeonSelection{ID: 7527, Difficulty: 2, Mode2: 1}, 86, nil)
	if err != nil {
		t.Fatalf("Select(7527 inferno) failed: %v", err)
	}
	if !inferno.AssignHellParty(0x42) {
		t.Fatal("expected AssignHellParty on inferno dungeon to succeed")
	}
	if inferno.HellRoomFlag() {
		t.Fatal("inferno dungeon must report HellRoomFlag() == false")
	}
}

func TestInfernoDungeonAssignsBossRoomWithoutPillar(t *testing.T) {
	cat := makeHellTestCatalog()
	s, err := Select(cat, protocol.DungeonSelection{ID: 7527, Difficulty: 2, Mode2: 1}, 86, nil)
	if err != nil {
		t.Fatalf("Select(7527) failed: %v", err)
	}
	if !s.HellMode {
		t.Fatal("expected inferno s.HellMode == true")
	}
	if !s.AssignHellParty(0x42) {
		t.Fatal("expected AssignHellParty on inferno dungeon to succeed")
	}
	if !s.HasHellRoom || s.HellRoom != [2]byte{1, 0} {
		t.Fatalf("expected inferno HellRoom == boss (1,0), got has=%v pos=%v", s.HasHellRoom, s.HellRoom)
	}
	s.MarkLoaded()
	boss, err := s.Move(cat, [2]byte{1, 0})
	if err != nil {
		t.Fatalf("Move(boss) failed: %v", err)
	}
	if !boss.IsHellRoom() {
		t.Fatal("expected inferno boss room to report IsHellRoom() == true")
	}
	if boss.NeedsHellPillar() {
		t.Fatal("inferno boss room must NOT spawn a 30528 hell pillar")
	}
	if wave := boss.EnsureHellPartyWave(0x42); len(wave) != 0 {
		t.Fatalf("inferno boss room must NOT spawn extra hell wave, got %d", len(wave))
	}
}
