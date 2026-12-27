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
	if got := next.HellDifficultyFlag(); got != 2 {
		t.Fatalf("Hell room (1,0) HellDifficultyFlag() = %d, want 2", got)
	}
	wave := next.EnsureHellPartyWave(0xdeadbeef)
	if len(wave) != 6 {
		t.Fatalf("expected 6 Hell wave actors (3 demons + 3 APCs), got %d", len(wave))
	}
	if !next.HellRoomFlag() {
		t.Fatal("Hell room (1,0) must still report HellRoomFlag() == true after EnsureHellPartyWave")
	}
	if got := next.HellDifficultyFlag(); got != 2 {
		t.Fatalf("Hell room (1,0) must still report HellDifficultyFlag() == 2 after EnsureHellPartyWave, got %d", got)
	}
	var demons, apcs int
	for _, m := range wave {
		if !m.SpecialPassiveObject || m.SpecialPassiveObjectIndex != -1 || m.Team != 100 || m.HellWave != 1 {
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
	if next.HellRoomFlag() || next.HellDifficultyFlag() != 0 {
		t.Fatalf("expected HellRoomFlag=false and HellDifficultyFlag=0 once all Hell room combat monsters are dead, got %v/%d", next.HellRoomFlag(), next.HellDifficultyFlag())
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
	if normal.HellRoomFlag() || normal.HellDifficultyFlag() != 0 {
		t.Fatalf("normal run without Hell room must report HellRoomFlag=false/diff=0, got %v/%d", normal.HellRoomFlag(), normal.HellDifficultyFlag())
	}

	inferno, err := Select(cat, protocol.DungeonSelection{ID: 7527, Difficulty: 2, Mode2: 1}, 86, nil)
	if err != nil {
		t.Fatalf("Select(7527 inferno) failed: %v", err)
	}
	if !inferno.AssignHellParty(0x42) {
		t.Fatal("expected AssignHellParty on inferno dungeon to succeed")
	}
	if inferno.HellRoomFlag() || inferno.HellDifficultyFlag() != 0 {
		t.Fatalf("inferno dungeon must report HellRoomFlag=false/diff=0, got %v/%d", inferno.HellRoomFlag(), inferno.HellDifficultyFlag())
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

func makeEmbeddedPillarScript(pillarID int32) catalog.ScriptRecord {
	return catalog.ScriptRecord{
		Cells: []pvf.Token{
			{Type: 3, Text: "[special passive object]"},
			{Type: 0, Value: pillarID},
			{Type: 0, Value: 609},
			{Type: 0, Value: 329},
			{Type: 0, Value: 0},
			{Type: 0, Value: 1},
			{Type: 6, Text: "[hellparty]"},
			{Type: 0, Value: 125},
			{Type: 0, Value: 25},
			{Type: 0, Value: 1},
			{Type: 6, Text: "[/hellparty]"},
			{Type: 3, Text: "[/special passive object]"},
		},
	}
}

func TestApplyHellSealDoorMapAndEmbeddedPillarWave(t *testing.T) {
	cat := makeHellTestCatalog()
	def := cat.Dungeons[85]
	def.Script.Cells = append([]pvf.Token{
		{Type: 3, Text: "[maze info]"},
		{Type: 3, Text: "[hell dungeon]"},
		{Type: 0, Value: 1},
		{Type: 3, Text: "[seal door map index]"},
		{Type: 0, Value: 23373},
		{Type: 3, Text: "[seal door pos]"},
		{Type: 0, Value: 1},
		{Type: 0, Value: 0},
	}, def.Script.Cells[6:]...)
	cat.Dungeons[85] = def
	cat.Maps[23373] = makeEmbeddedPillarScript(16012)

	s, err := Select(cat, protocol.DungeonSelection{ID: 85, Difficulty: 2, Mode2: 1}, 86, nil)
	if err != nil {
		t.Fatalf("Select(85) failed: %v", err)
	}
	if !s.AssignHellParty(0x12345678) {
		t.Fatal("AssignHellParty failed")
	}
	if !s.ApplyHellSealDoorMap(cat) {
		t.Fatal("ApplyHellSealDoorMap should replace (1,0) with 23373")
	}
	if !s.HellRoomFlag() {
		t.Fatal("start room must keep HellRoomFlag() == true for minimap pillar icon")
	}
	if got := s.HellDifficultyFlag(); got != 2 {
		t.Fatalf("start room HellDifficultyFlag() = %d, want 2", got)
	}
	s.MarkLoaded()
	next, err := s.Move(cat, [2]byte{1, 0})
	if err != nil {
		t.Fatalf("Move(1,0) failed: %v", err)
	}
	if next.Room.Map != 23373 {
		t.Fatalf("expected Hell room map 23373, got %d", next.Room.Map)
	}
	if !next.HasEmbeddedHellPillar() {
		t.Fatal("expected HasEmbeddedHellPillar() == true for map 23373")
	}
	if next.HellRoomFlag() {
		t.Fatal("embedded-pillar map 23373 must suppress Path B (HellRoomFlag() == false)")
	}
	if got := next.HellDifficultyFlag(); got != 2 {
		t.Fatalf("embedded-pillar map 23373 must keep HellDifficultyFlag() == 2, got %d", got)
	}
	for _, tpl := range []uint32{TimeGateHellPillarLeft, TimeGateHellPillarRight, TimeGateHellCrackObject} {
		if !next.IsHellPillarTemplate(tpl) {
			t.Fatalf("expected IsHellPillarTemplate(%d) == true for Time Gate embedded pillar room", tpl)
		}
	}
	if !next.NeedsHellPillar() {
		t.Fatal("expected NeedsHellPillar() == true for embedded 16012 seal door map")
	}
	wave := next.EnsureHellPartyWave(0x11223344)
	if len(wave) != 6 {
		t.Fatalf("expected 6 Hell wave actors for map 23373, got %d", len(wave))
	}
	for _, m := range wave {
		if m.HellWave != 1 || !m.SpecialPassiveObject || m.SpecialPassiveObjectIndex != -1 {
			t.Fatalf("unexpected embedded 16012 wave flags: %+v", m)
		}
	}
	if next.PassiveObjects[HellGatePillarTemplate] != 0 {
		t.Fatalf("embedded 16012 room must not register 30528 in PassiveObjects, got %d", next.PassiveObjects[HellGatePillarTemplate])
	}
	next.MarkLoaded()
	for _, m := range wave {
		if _, err := next.ConfirmDeath(uint32(m.Entity), 10, 10); err != nil {
			t.Fatalf("ConfirmDeath(%d) failed: %v", m.Entity, err)
		}
	}
	if next.HellRoomFlag() {
		t.Fatal("cleared Hell room must report HellRoomFlag() == false")
	}
	if got := next.HellDifficultyFlag(); got != 0 {
		t.Fatalf("cleared Hell room must report HellDifficultyFlag() == 0, got %d", got)
	}

	// Verify maps embedding 30528 directly (e.g. Time Plaza 60083) also spawn their wave
	// while suppressing Path B so only the map's single 30528 spawns.
	cat2 := makeHellTestCatalog()
	def2 := cat2.Dungeons[85]
	def2.Script.Cells = append([]pvf.Token{
		{Type: 3, Text: "[maze info]"},
		{Type: 3, Text: "[hell dungeon]"},
		{Type: 0, Value: 1},
		{Type: 3, Text: "[seal door map index]"},
		{Type: 0, Value: 60083},
		{Type: 3, Text: "[seal door pos]"},
		{Type: 0, Value: 1},
		{Type: 0, Value: 0},
	}, def2.Script.Cells[6:]...)
	cat2.Dungeons[85] = def2
	cat2.Maps[60083] = makeEmbeddedPillarScript(int32(HellGatePillarTemplate))

	s2, err := Select(cat2, protocol.DungeonSelection{ID: 85, Difficulty: 2, Mode2: 1}, 86, nil)
	if err != nil {
		t.Fatalf("Select(85/60083) failed: %v", err)
	}
	if !s2.AssignHellParty(0x12345678) {
		t.Fatal("AssignHellParty(60083) failed")
	}
	if !s2.ApplyHellSealDoorMap(cat2) {
		t.Fatal("ApplyHellSealDoorMap(60083) failed")
	}
	s2.MarkLoaded()
	next2, err := s2.Move(cat2, [2]byte{1, 0})
	if err != nil {
		t.Fatalf("Move(1,0) on 60083 failed: %v", err)
	}
	if next2.Room.Map != 60083 {
		t.Fatalf("expected Hell room map 60083, got %d", next2.Room.Map)
	}
	if !next2.HasEmbeddedHellPillar() {
		t.Fatal("expected HasEmbeddedHellPillar() == true for map 60083")
	}
	if next2.HellRoomFlag() {
		t.Fatal("embedded-pillar map 60083 must suppress Path B (HellRoomFlag() == false)")
	}
	if got := next2.HellDifficultyFlag(); got != 2 {
		t.Fatalf("embedded-pillar map 60083 must keep HellDifficultyFlag() == 2, got %d", got)
	}
	if !next2.NeedsHellPillar() {
		t.Fatal("expected NeedsHellPillar() == true even when map 60083 embeds 30528")
	}
	wave2 := next2.EnsureHellPartyWave(0x55667788)
	if len(wave2) != 6 {
		t.Fatalf("expected 6 Hell wave actors for map 60083, got %d", len(wave2))
	}
	for _, m := range wave2 {
		if m.HellWave != 1 {
			t.Fatalf("expected HellWave == 1 on map 60083 wave actor, got %+v", m)
		}
	}
}

func TestDedicatedHellModesNonHellGuardAndPillarBroken(t *testing.T) {
	wisdomDef := catalog.DungeonDefinition{
		ID:           catalog.WisdomDungeonID,
		MinimumLevel: 96,
		BasisLevel:   135,
		DungeonType:  "guidance of wisdom",
		Script: catalog.ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[hell dungeon]"},
				{Type: 0, Value: 1},
			},
		},
		Mazes: []catalog.DungeonMaze{{
			Index: 0,
			Start: [2]byte{0, 0},
			Boss:  [2]byte{1, 0},
			Rooms: []catalog.DungeonRoom{
				{X: 0, Y: 0, Map: catalog.WisdomDungeonStart},
				{X: 1, Y: 0, Map: catalog.WisdomDungeonBoss, Boss: true},
			},
		}},
	}
	particularDef := catalog.DungeonDefinition{
		ID:           316,
		MinimumLevel: 90,
		BasisLevel:   92,
		DungeonType:  "particular hell",
		Mazes: []catalog.DungeonMaze{{
			Index: 0,
			Start: [2]byte{0, 0},
			Boss:  [2]byte{1, 0},
			Rooms: []catalog.DungeonRoom{
				{X: 0, Y: 0, Map: 44150},
				{X: 1, Y: 0, Map: 44151, Boss: true},
			},
		}},
	}
	plainDef := catalog.DungeonDefinition{
		ID:           999,
		MinimumLevel: 1,
		BasisLevel:   10,
		Mazes: []catalog.DungeonMaze{{
			Index: 0,
			Start: [2]byte{0, 0},
			Boss:  [2]byte{1, 0},
			Rooms: []catalog.DungeonRoom{
				{X: 0, Y: 0, Map: 55001},
				{X: 1, Y: 0, Map: 55002, Boss: true},
			},
		}},
	}
	cat := catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{
			catalog.WisdomDungeonID: wisdomDef,
			316:                     particularDef,
			999:                     plainDef,
		},
		Maps: map[uint32]catalog.ScriptRecord{
			catalog.WisdomDungeonStart: {},
			catalog.WisdomDungeonBoss:  makeEmbeddedPillarScript(109054514),
			44150:                      {},
			44151:                      {},
			55001:                      {},
			55002:                      {},
		},
	}

	// 1. Guidance of Wisdom (Mode2=0) enables HellMode/HasHellRoom, suppresses classic wave & premature normal-mob clear.
	wis, err := Select(cat, protocol.DungeonSelection{ID: catalog.WisdomDungeonID, Difficulty: 0, Mode2: 0}, 100, nil)
	if err != nil {
		t.Fatalf("Select(Wisdom) failed: %v", err)
	}
	if !wis.HellMode || !wis.AssignHellParty(0x1234) || !wis.HasHellRoom || wis.HellRoom != [2]byte{1, 0} {
		t.Fatalf("expected Wisdom HellMode/HasHellRoom at boss (1,0), got mode=%v has=%v room=%v", wis.HellMode, wis.HasHellRoom, wis.HellRoom)
	}
	wis.MarkLoaded()
	wisBoss, err := wis.Move(cat, [2]byte{1, 0})
	if err != nil {
		t.Fatalf("Move to Wisdom boss failed: %v", err)
	}
	if wisBoss.NeedsHellPillar() || wisBoss.HellRoomFlag() {
		t.Fatalf("Wisdom boss must not spawn Path B pillar or classic wave (needs=%v flag=%v)", wisBoss.NeedsHellPillar(), wisBoss.HellRoomFlag())
	}
	wisBoss.Monsters = []protocol.DungeonMonster{{Entity: 4096, Template: 109010636, Level: 100, Rank: 0, Team: 100}}
	wisBoss.MarkLoaded()
	if _, err := wisBoss.ConfirmDeath(4096, 10, 10); err != nil {
		t.Fatalf("ConfirmDeath failed: %v", err)
	}
	if wisBoss.Completed() {
		t.Fatal("Wisdom boss room with embedded pillar must NOT complete when only normal mobs die")
	}
	if !wisBoss.CompleteGuidancePillarBossRoom() || !wisBoss.Completed() {
		t.Fatal("expected CompleteGuidancePillarBossRoom to complete Wisdom boss room")
	}

	// 2. Particular Hell (316, Mode2=0) enables HellMode/HasHellRoom at boss without classic wave.
	part, err := Select(cat, protocol.DungeonSelection{ID: 316, Difficulty: 0, Mode2: 0}, 100, nil)
	if err != nil {
		t.Fatalf("Select(316) failed: %v", err)
	}
	if !part.HellMode || !part.AssignHellParty(0x5678) || !part.HasHellRoom || part.HellRoom != [2]byte{1, 0} {
		t.Fatalf("expected Particular Hell HellMode/HasHellRoom at boss, got mode=%v has=%v room=%v", part.HellMode, part.HasHellRoom, part.HellRoom)
	}
	part.MarkLoaded()
	partBoss, err := part.Move(cat, [2]byte{1, 0})
	if err != nil {
		t.Fatalf("Move to 316 boss failed: %v", err)
	}
	if partBoss.NeedsHellPillar() || partBoss.HellRoomFlag() {
		t.Fatalf("Particular Hell boss must suppress Path B/classic wave")
	}

	// 3. Non-hell dungeon with Mode2=1 must NOT set HellMode or light up minimap Hell flags.
	plain, err := Select(cat, protocol.DungeonSelection{ID: 999, Difficulty: 0, Mode2: 1}, 50, nil)
	if err != nil {
		t.Fatalf("Select(999, Mode2=1) failed: %v", err)
	}
	if plain.HellMode || plain.HellMode2 != 0 || plain.AssignHellParty(0x1) || plain.HellRoomFlag() {
		t.Fatalf("non-hell dungeon must reject HellMode flags, got mode=%v mode2=%d has=%v flag=%v", plain.HellMode, plain.HellMode2, plain.HasHellRoom, plain.HellRoomFlag())
	}

	// 4. MarkHellPillarBroken suppresses Path B HellRoomFlag on revisit.
	hellCat := makeHellTestCatalog()
	hs, err := Select(hellCat, protocol.DungeonSelection{ID: 85, Difficulty: 2, Mode2: 1}, 86, nil)
	if err != nil {
		t.Fatal(err)
	}
	hs.AssignHellParty(0x1234)
	hs.MarkLoaded()
	hr, err := hs.Move(hellCat, [2]byte{1, 0})
	if err != nil {
		t.Fatal(err)
	}
	if !hr.HellRoomFlag() {
		t.Fatal("expected HellRoomFlag=true before pillar broken")
	}
	hr.MarkHellPillarBroken(hr.Room.Map)
	if hr.HellRoomFlag() {
		t.Fatal("expected HellRoomFlag=false after MarkHellPillarBroken")
	}
}
