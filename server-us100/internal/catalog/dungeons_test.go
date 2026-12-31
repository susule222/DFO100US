package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dfolan/internal/catalog/pvf"
)

func dungeonToken(v any) pvf.Token {
	switch x := v.(type) {
	case int:
		return pvf.Token{Type: 0, Value: int32(x)}
	case string:
		if len(x) > 0 && x[0] == '[' {
			return pvf.Token{Type: 3, Text: x}
		}
		return pvf.Token{Type: 6, Text: x}
	default:
		panic("unsupported token type")
	}
}

func makeDungeonScriptRecord(items ...any) ScriptRecord {
	cells := make([]pvf.Token, 0, len(items))
	for _, it := range items {
		cells = append(cells, dungeonToken(it))
	}
	return ScriptRecord{Path: "dungeon/test_hamelin.dgn", Cells: cells}
}

func TestParseDungeonMultiBossCandidatesDeduplicatesRooms(t *testing.T) {
	rec := makeDungeonScriptRecord(
		"[minimum required level]", 48,
		"[basis level]", 50,

		// Maze 0: free route matching VillageOfTemptation.dgn [boss map] 1 0 1 1 2 0
		"[maze info]",
		"[size]", 3, 2,
		"[map specification]",
		"map", 0, 0, 58901,
		"map", 0, 1, 58902,
		"map", 1, 1, 58952, 58908,
		"map", 2, 0, 58953, 58909,
		"map", 1, 0, 58954, 58910,
		"boss", 1, 1, 58911,
		"boss", 2, 0, 58912,
		"boss", 1, 0, 58913,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", 1, 0, 1, 1, 2, 0, "[/boss map]",

		// Maze 1: Quest 3344 matching VillageOfTemptation.dgn [boss map] 3 0 4 0 3 0
		"[maze info]",
		"[quest connection]", 0, 3344, -1,
		"[size]", 5, 2,
		"[map specification]",
		"map", 0, 0, 76320,
		"map", 1, 0, 76321,
		"map", 1, 1, 76322,
		"map", 2, 1, 76323,
		"map", 3, 1, 76324,
		"map", 4, 1, 76325,
		"map", 3, 0, 76327,
		"map", 4, 0, 76328, 76326,
		"boss", 3, 0, 76329,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", 3, 0, 4, 0, 3, 0, "[/boss map]",

		// Maze 2: odd-length [boss map] must still mark maze Pending.
		"[maze info]",
		"[size]", 2, 1,
		"[map specification]",
		"map", 0, 0, 90001,
		"boss", 1, 0, 90002,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", 1, 0, 1, "[/boss map]",
	)

	def, err := ParseDungeon(51, rec)
	if err != nil {
		t.Fatalf("ParseDungeon(51) unexpected error: %v", err)
	}
	if len(def.Mazes) != 3 {
		t.Fatalf("expected 3 mazes, got %d", len(def.Mazes))
	}

	// Maze 0 checks
	m0 := def.Mazes[0]
	if len(m0.Pending) != 0 {
		t.Fatalf("Maze 0 unexpected pending: %v", m0.Pending)
	}
	if m0.Boss != ([2]byte{1, 0}) {
		t.Fatalf("Maze 0 Boss=%v, want [1 0]", m0.Boss)
	}
	if len(m0.Rooms) != 5 {
		t.Fatalf("Maze 0 expected 5 deduplicated rooms, got %d (%+v)", len(m0.Rooms), m0.Rooms)
	}
	wantM0 := map[[2]byte]struct {
		id   uint32
		boss bool
	}{
		{0, 0}: {58901, false},
		{0, 1}: {58902, false},
		{1, 1}: {58952, false},
		{2, 0}: {58953, false},
		{1, 0}: {58913, true},
	}
	for _, rm := range m0.Rooms {
		w, ok := wantM0[[2]byte{rm.X, rm.Y}]
		if !ok || rm.Map != w.id || rm.Boss != w.boss {
			t.Fatalf("Maze 0 room %+v mismatch want %+v", rm, w)
		}
	}

	// Maze 1 (Q3344) checks
	m1 := def.Mazes[1]
	if len(m1.Pending) != 0 {
		t.Fatalf("Maze 1 unexpected pending: %v", m1.Pending)
	}
	if m1.Quest != 3344 || m1.Boss != ([2]byte{3, 0}) {
		t.Fatalf("Maze 1 Quest=%d Boss=%v, want Quest=3344 Boss=[3 0]", m1.Quest, m1.Boss)
	}
	if len(m1.Rooms) != 8 {
		t.Fatalf("Maze 1 expected 8 deduplicated rooms, got %d (%+v)", len(m1.Rooms), m1.Rooms)
	}
	seenCoords := map[[2]byte]bool{}
	for _, rm := range m1.Rooms {
		xy := [2]byte{rm.X, rm.Y}
		if seenCoords[xy] {
			t.Fatalf("Maze 1 duplicate room coordinate %v", xy)
		}
		seenCoords[xy] = true
		if xy == ([2]byte{3, 0}) && (rm.Map != 76329 || !rm.Boss) {
			t.Fatalf("Maze 1 boss room (3,0) got %+v, want Map=76329 Boss=true", rm)
		}
		if xy == ([2]byte{4, 0}) && (rm.Map != 76328 || rm.Boss) {
			t.Fatalf("Maze 1 room (4,0) got %+v, want Map=76328 Boss=false", rm)
		}
	}

	// Maze 2 (odd [boss map]) must be Pending.
	if len(def.Mazes[2].Pending) == 0 {
		t.Fatalf("expected Maze 2 with odd-length [boss map] to be Pending")
	}
}

func TestLoadDungeonsMarksMissingImportedMapPending(t *testing.T) {
	rec := makeDungeonScriptRecord(
		"[minimum required level]", 10,
		"[basis level]", 10,
		"[maze info]",
		"[size]", 2, 1,
		"[map specification]",
		"map", 0, 0, 91001,
		"boss", 1, 0, 91002,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", 1, 0, "[/boss map]",
	)
	cat := DungeonCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: strings.Repeat("a", 64)},
		Dungeons: map[uint32]DungeonDefinition{
			4: {ID: 4, Script: rec},
		},
		Maps: map[uint32]ScriptRecord{},
	}
	b, err := json.Marshal(cat)
	if err != nil {
		t.Fatalf("marshal catalog: %v", err)
	}
	path := filepath.Join(t.TempDir(), "dungeons.json")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatalf("write catalog: %v", err)
	}
	loaded, err := LoadDungeons(path)
	if err != nil {
		t.Fatalf("LoadDungeons unexpected error: %v", err)
	}
	d := loaded.Dungeons[4]
	if len(d.Mazes) != 1 || len(d.Mazes[0].Pending) != 1 || d.Mazes[0].Pending[0] != "missing imported map" {
		t.Fatalf("expected Maze 0 Pending=[missing imported map], got %+v", d.Mazes)
	}
}

func TestParseDungeonClearDestroyObjects(t *testing.T) {
	rec := makeDungeonScriptRecord(
		"[minimum required level]", 54,
		"[basis level]", 57,

		// Maze 0: single [destroy object] condition like D7156 Q3447.
		"[maze info]",
		"[quest connection]", 0, 3447, -1,
		"[clear condition]",
		"[destroy object]", 69292, 1,
		"[/clear condition]",
		"[size]", 2, 1,
		"[map specification]",
		"map", 0, 0, 70184,
		"boss", 1, 0, 70185,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", 1, 0, "[/boss map]",

		// Maze 1: non-object [clear condition] ([hunt boss], [limit time]) plus merged duplicate object counts.
		"[maze info]",
		"[clear condition]",
		"[hunt boss]", 1, 1,
		"[destroy object]", 80454, 1, 80459, 2, 80454, 2,
		"[limit time]", 900, 1800,
		"[/clear condition]",
		"[size]", 1, 1,
		"[map specification]",
		"boss", 0, 0, 70186,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", 0, 0, "[/boss map]",
	)

	def, err := ParseDungeon(7156, rec)
	if err != nil {
		t.Fatalf("ParseDungeon(7156) unexpected error: %v", err)
	}
	if len(def.Mazes) != 2 {
		t.Fatalf("expected 2 mazes, got %d", len(def.Mazes))
	}
	if got := def.Mazes[0].ClearDestroyObjects; len(got) != 1 || got[0] != (DestroyObjectClearCondition{Template: 69292, Count: 1}) {
		t.Fatalf("Maze 0 ClearDestroyObjects = %+v, want [{Template:69292 Count:1}]", got)
	}
	if got := def.Mazes[1].ClearDestroyObjects; len(got) != 2 ||
		got[0] != (DestroyObjectClearCondition{Template: 80454, Count: 3}) ||
		got[1] != (DestroyObjectClearCondition{Template: 80459, Count: 2}) {
		t.Fatalf("Maze 1 ClearDestroyObjects = %+v, want [{80454 3} {80459 2}]", got)
	}

	genPath := filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json")
	if _, err := os.Stat(genPath); err == nil {
		cat, err := LoadDungeons(genPath)
		if err != nil {
			t.Fatalf("LoadDungeons(dungeons.generated.json): %v", err)
		}
		checks := []struct {
			dungeon uint32
			mazeIdx int
			tpl     uint32
		}{
			{25, 2, 80458},
			{26, 3, 80459},
			{27, 1, 80456},
			{146, 4, 80454},
			{517, 0, 10601},
		}
		for _, tc := range checks {
			dgn, ok := cat.Dungeons[tc.dungeon]
			if !ok || tc.mazeIdx >= len(dgn.Mazes) {
				t.Fatalf("missing dungeon %d maze %d in generated catalog", tc.dungeon, tc.mazeIdx)
			}
			got := dgn.Mazes[tc.mazeIdx].ClearDestroyObjects
			if len(got) != 1 || got[0] != (DestroyObjectClearCondition{Template: tc.tpl, Count: 1}) {
				t.Fatalf("D%d Maze %d ClearDestroyObjects = %+v, want [{Template:%d Count:1}]", tc.dungeon, tc.mazeIdx, got, tc.tpl)
			}
		}
	}
}

func TestParseDungeonPoongjinTrainingRoom(t *testing.T) {
	rec := makeDungeonScriptRecord(
		"[minimum required level]", 1,
		"[recommended level]", 1, 85,
		"[maze info]",
		"[size]", 1, 1,
		"[map specification]",
		"map", 0, 0, 36250,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", 0, 0, "[/boss map]",
	)
	def, err := ParseDungeon(PoongjinTrainingRoomID, rec)
	if err != nil {
		t.Fatalf("ParseDungeon(%d) unexpected error: %v", PoongjinTrainingRoomID, err)
	}
	if def.MinimumLevel != 1 || def.BasisLevel != 1 {
		t.Fatalf("levels = (min=%d, basis=%d), want (1, 1)", def.MinimumLevel, def.BasisLevel)
	}
	if !def.NoFatigue {
		t.Fatalf("expected NoFatigue=true for training room %d", PoongjinTrainingRoomID)
	}
	if len(def.Mazes) != 1 || len(def.Mazes[0].Pending) != 0 {
		t.Fatalf("unexpected mazes: %+v", def.Mazes)
	}

	// Explicit invalid [basis level] must still fail validation.
	bad := makeDungeonScriptRecord(
		"[minimum required level]", 1,
		"[basis level]", 0,
		"[maze info]",
		"[size]", 1, 1,
		"[map specification]",
		"map", 0, 0, 36250,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", 0, 0, "[/boss map]",
	)
	if _, err := ParseDungeon(PoongjinTrainingRoomID, bad); err == nil {
		t.Fatal("expected error for invalid [basis level] 0")
	}
	badType := makeDungeonScriptRecord(
		"[minimum required level]", 1,
		"[basis level]", "invalid",
		"[maze info]",
		"[size]", 1, 1,
		"[map specification]",
		"map", 0, 0, 36250,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", 0, 0, "[/boss map]",
	)
	if _, err := ParseDungeon(PoongjinTrainingRoomID, badType); err == nil {
		t.Fatal("expected error for non-integer [basis level]")
	}
}

func TestParseDungeonStopsMazeInfoBeforeBeastDungeon(t *testing.T) {
	rec := makeDungeonScriptRecord(
		"[minimum required level]", 87,
		"[basis level]", 87,
		"[maze info]",
		"[quest connection]", 0, 3973, -1,
		"[size]", 2, 1,
		"[map specification]",
		"map", 0, 0, 76780,
		"boss", 1, 0, 76781,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", 1, 0, "[/boss map]",
		"[escape hell]", 1,
		"[Beast dungeon]",
		"[size]", 5, 3,
		"[map specification]",
		"map", 0, 0, 59453,
		"Beast", 3, 0, 59456,
		"[/map specification]",
		"[start map]", 0, 0, "[/start map]",
		"[boss map]", -1, -1, "[/boss map]",
	)
	def, err := ParseDungeon(310, rec)
	if err != nil {
		t.Fatalf("ParseDungeon(310) unexpected error: %v", err)
	}
	if len(def.Mazes) != 1 {
		t.Fatalf("expected 1 maze, got %d", len(def.Mazes))
	}
	m := def.Mazes[0]
	if len(m.Pending) != 0 {
		t.Fatalf("expected no pending issues, got %v", m.Pending)
	}
	if m.Quest != 3973 || m.Size != ([2]byte{2, 1}) || m.Start != ([2]byte{0, 0}) || m.Boss != ([2]byte{1, 0}) {
		t.Fatalf("unexpected maze metadata: %+v", m)
	}
	if len(m.Rooms) != 2 || m.Rooms[0].Map != 76780 || m.Rooms[1].Map != 76781 || !m.Rooms[1].Boss {
		t.Fatalf("unexpected rooms: %+v", m.Rooms)
	}
	if !def.MazeEscapesHell(0) {
		t.Fatalf("expected MazeEscapesHell(0) == true")
	}
}
