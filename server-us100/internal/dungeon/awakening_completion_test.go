package dungeon

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"testing"
)

func TestFirstAwakeningDungeon7123Boss53546Completes(t *testing.T) {
	// Models 1_53546.map in dungeon 7123 (firstawakening.dgn):
	//   m[0]: Team 0 normal ally 107003996
	//   m[1]: Team 100 [dummy] [boss] 1 (off-screen placeholder)
	//   m[2]: Team 0 AI character 1521
	//   m[3]: Team 100 AI [boss] 2005
	mapRec := catalog.ScriptRecord{
		Path: "map/cataclysm/shelterofnorth/01_shelterofnorth/1_53546.map",
		Cells: []pvf.Token{
			{Type: 3, Text: "[monster]"},
			{Type: 0, Value: 107003996}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: -276}, {Type: 0, Value: 208}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1},
			{Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
			{Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 2080}, {Type: 0, Value: -382}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1},
			{Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[dummy]"}, {Type: 6, Text: "[boss]"},
			{Type: 3, Text: "[monster team]"},
			{Type: 0, Value: 0}, {Type: 0, Value: 100},
			{Type: 3, Text: "[ai character]"},
			{Type: 0, Value: 1521}, {Type: 0, Value: -95}, {Type: 0, Value: -277}, {Type: 0, Value: 0}, {Type: 6, Text: "[character]"}, {Type: 6, Text: "[normal]"}, {Type: 0, Value: 0}, {Type: 0, Value: 0},
			{Type: 0, Value: 2005}, {Type: 0, Value: 534}, {Type: 0, Value: 191}, {Type: 0, Value: 0}, {Type: 6, Text: "[monster]"}, {Type: 6, Text: "[boss]"}, {Type: 0, Value: 0}, {Type: 0, Value: 0},
		},
	}
	def := catalog.DungeonDefinition{ID: 7123, BasisLevel: 50}
	bossRoom := catalog.DungeonRoom{X: 2, Y: 1, Map: 53546, Boss: true}
	maze := catalog.DungeonMaze{Index: 46, Quest: 7102, Size: [2]byte{4, 2}, Start: [2]byte{0, 0}, Boss: [2]byte{2, 1}, Rooms: []catalog.DungeonRoom{bossRoom}}
	mons, err := fixedMonsters(mapRec, def.BasisLevel)
	if err != nil {
		t.Fatalf("fixedMonsters(53546): %v", err)
	}
	if len(mons) != 4 || mons[1].Template != 1 || !mons[1].NonCombat || mons[3].Template != 2005 || mons[3].Rank != 8 || mons[3].NonCombat {
		t.Fatalf("unexpected 53546 monsters: %+v", mons)
	}
	aiBoss := mons[3].Entity

	// 1a. Player kills AI boss 2005 (CMD 117 + CMD 39); dummy 1 stays alive.
	s1 := &Session{
		Definition: def,
		Maze:       maze,
		Room:       bossRoom,
		Monsters:   mons,
		Loaded:     true,
		Dead:       map[uint16]bool{},
		Visited:    map[uint32][]protocol.DungeonMonster{53546: mons},
	}
	s1.applyRoomMeta(mapRec)
	if err := s1.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: aiBoss}, 10); err != nil {
		t.Fatalf("53546 BossCheck: %v", err)
	}
	if _, err := s1.ConfirmDeath(uint32(aiBoss), 10, 10); err != nil {
		t.Fatalf("53546 ConfirmDeath: %v", err)
	}
	if !s1.Completed() || s1.CompletionTarget() != aiBoss {
		t.Fatalf("expected 53546 to complete while dummy 1 stays alive; completed=%v target=%x", s1.Completed(), s1.CompletionTarget())
	}
	var has53546 bool
	for _, id := range s1.ClearedMaps() {
		if id == 53546 {
			has53546 = true
		}
	}
	if !has53546 {
		t.Fatalf("ClearedMaps %v missing 53546", s1.ClearedMaps())
	}

	// 1b. Script-killed AI boss 2005 (killer=0xFFFF, no CMD 117).
	s2 := &Session{
		Definition: def,
		Maze:       maze,
		Room:       bossRoom,
		Monsters:   mons,
		Loaded:     true,
		Dead:       map[uint16]bool{},
		Visited:    map[uint32][]protocol.DungeonMonster{53546: mons},
	}
	s2.applyRoomMeta(mapRec)
	if _, err := s2.ConfirmDeath(uint32(aiBoss), 65535, 10); err != nil {
		t.Fatalf("53546 unowned ConfirmDeath: %v", err)
	}
	if !s2.Completed() {
		t.Fatal("expected 53546 to complete on script-killed AI boss 2005")
	}

	// 1c. Exact live sequence: player kills AI boss 2005 (killer=10, no CMD 117),
	// then Cinematic 802 finishes and destroys dummy boss 1 (killer=0xFFFF).
	sLive := &Session{
		Definition: def,
		Maze:       maze,
		Room:       bossRoom,
		Monsters:   mons,
		Loaded:     true,
		Dead:       map[uint16]bool{},
		Visited:    map[uint32][]protocol.DungeonMonster{53546: mons},
	}
	sLive.applyRoomMeta(mapRec)
	if _, err := sLive.ConfirmDeath(uint32(aiBoss), 10, 10); err != nil {
		t.Fatalf("53546 live AI boss death: %v", err)
	}
	if sLive.Completed() {
		t.Fatal("expected 53546 not to complete before cutscene destroys dummy boss 1")
	}
	if _, err := sLive.ConfirmDeath(uint32(mons[1].Entity), 65535, 10); err != nil {
		t.Fatalf("53546 live cutscene dummy death: %v", err)
	}
	if !sLive.Completed() || sLive.CompletionTarget() != 0 {
		t.Fatalf("expected 53546 to complete after cutscene dummy death without CMD 117; completed=%v target=%x", sLive.Completed(), sLive.CompletionTarget())
	}

	// 2. Also verify Q3482 map 91519 (off-screen dummy 70216 + AI boss 41102).
	if c, err := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json"); err == nil {
		d161 := c.Dungeons[161]
		var mz3482 catalog.DungeonMaze
		var rm91519 catalog.DungeonRoom
		var found bool
		for _, m := range d161.Mazes {
			if m.Quest == 3482 {
				mz3482 = m
				for _, r := range m.Rooms {
					if r.Map == 91519 {
						rm91519 = r
						found = true
					}
				}
			}
		}
		if found {
			m91519, err := fixedMonsters(c.Maps[91519], d161.BasisLevel)
			if err != nil {
				t.Fatalf("fixedMonsters(91519): %v", err)
			}
			var aiTarget uint16
			var others []uint16
			for _, mob := range m91519 {
				if protocol.IsAICharacterRank(mob.Rank) && protocol.IsBossRank(mob.Rank) {
					aiTarget = mob.Entity
				} else if !mob.NonCombat {
					others = append(others, mob.Entity)
				}
			}
			s3 := &Session{Definition: d161, Maze: mz3482, Room: rm91519, Monsters: m91519, Loaded: true, Dead: map[uint16]bool{}, Visited: map[uint32][]protocol.DungeonMonster{91519: m91519}}
			s3.applyRoomMeta(c.Maps[91519])
			for _, eid := range others {
				if _, err := s3.ConfirmDeath(uint32(eid), 10, 10); err != nil {
					t.Fatalf("91519 mob death: %v", err)
				}
			}
			if err := s3.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: aiTarget}, 10); err != nil {
				t.Fatalf("91519 BossCheck: %v", err)
			}
			if _, err := s3.ConfirmDeath(uint32(aiTarget), 10, 10); err != nil {
				t.Fatalf("91519 AI boss death: %v", err)
			}
			if !s3.Completed() {
				t.Fatal("expected Q3482 map 91519 to complete while dummy boss 70216 stayed alive")
			}
		}
	}
}

func TestSecondAwakeningTournamentDungeons123And124ParseAndComplete(t *testing.T) {
	cases := []struct {
		dungeonID uint32
		mapID     uint32
		mapPath   string
	}{
		{123, 95265, "map/tournament/r_yellowdragon_00.map"},
		{124, 95266, "map/tournament/r_bluedragon_00.map"},
	}
	for _, tc := range cases {
		dgn := catalog.ScriptRecord{
			Path: "dungeon/shonantournament/realize.dgn",
			Cells: []pvf.Token{
				{Type: 3, Text: "[minimum required level]"}, {Type: 0, Value: 75},
				{Type: 3, Text: "[basis level]"}, {Type: 0, Value: 75},
				{Type: 3, Text: "[tournament dungeon]"}, {Type: 0, Value: 1},
				{Type: 3, Text: "[maze info]"},
				{Type: 3, Text: "[size]"}, {Type: 0, Value: 1}, {Type: 0, Value: 1},
				{Type: 3, Text: "[start map]"}, {Type: 0, Value: 0}, {Type: 0, Value: 0},
				{Type: 3, Text: "[boss map]"}, {Type: 0, Value: 0}, {Type: 0, Value: 0},
			},
		}
		def, err := catalog.ParseDungeon(tc.dungeonID, dgn)
		if err != nil {
			t.Fatalf("ParseDungeon(%d): %v", tc.dungeonID, err)
		}
		if !def.Tournament {
			t.Fatalf("expected def.Tournament=true for dungeon %d", tc.dungeonID)
		}
		if len(def.Mazes) != 1 || len(def.Mazes[0].Pending) != 0 || len(def.Mazes[0].Rooms) != 1 {
			t.Fatalf("unexpected maze parse for dungeon %d: %+v", tc.dungeonID, def.Mazes)
		}
		if rm := def.Mazes[0].Rooms[0]; rm.Map != tc.mapID || !rm.Boss {
			t.Fatalf("unexpected room for dungeon %d: %+v", tc.dungeonID, rm)
		}
		mapRec := catalog.ScriptRecord{
			Path: tc.mapPath,
			Cells: []pvf.Token{
				{Type: 3, Text: "[tournament enemies]"},
				{Type: 0, Value: 1}, {Type: 6, Text: "[monster]"},
			},
		}
		dcat := catalog.DungeonCatalog{
			Dungeons: map[uint32]catalog.DungeonDefinition{tc.dungeonID: def},
			Maps:     map[uint32]catalog.ScriptRecord{tc.mapID: mapRec},
		}

		// Player kills dynamic tournament opponent (CMD 117 + CMD 39).
		sess, err := Select(dcat, protocol.DungeonSelection{ID: tc.dungeonID}, 75, map[uint16]bool{})
		if err != nil {
			t.Fatalf("Select(%d): %v", tc.dungeonID, err)
		}
		sess.MarkLoaded()
		if err := sess.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: 0x3001}, 10); err != nil {
			t.Fatalf("tournament %d BossCheck: %v", tc.dungeonID, err)
		}
		if _, err := sess.ConfirmDeath(0x3001, 10, 10); err != nil {
			t.Fatalf("tournament %d ConfirmDeath: %v", tc.dungeonID, err)
		}
		if !sess.Completed() || sess.CompletionTarget() != 0x3001 {
			t.Fatalf("tournament %d did not complete: completed=%v target=%x", tc.dungeonID, sess.Completed(), sess.CompletionTarget())
		}
		var hasMap bool
		for _, mid := range sess.ClearedMaps() {
			if mid == tc.mapID {
				hasMap = true
			}
		}
		if !hasMap {
			t.Fatalf("tournament %d ClearedMaps %v missing %d", tc.dungeonID, sess.ClearedMaps(), tc.mapID)
		}

		// Unowned final opponent death (killer=0xFFFF) also completes.
		sess2, err := Select(dcat, protocol.DungeonSelection{ID: tc.dungeonID}, 75, map[uint16]bool{})
		if err != nil {
			t.Fatalf("Select2(%d): %v", tc.dungeonID, err)
		}
		sess2.MarkLoaded()
		if _, err := sess2.ConfirmDeath(0x3002, 65535, 10); err != nil {
			t.Fatalf("tournament %d unowned ConfirmDeath: %v", tc.dungeonID, err)
		}
		if !sess2.Completed() {
			t.Fatalf("tournament %d did not complete on unowned opponent death", tc.dungeonID)
		}
	}
}

func TestThirdAwakeningRoomForMemory2LayeredBossCompletes(t *testing.T) {
	// Models room_for_memory2.dgn (dungeon 100000194, Q6422):
	//   (0,0) -> 100000354
	//   (1,0) -> boss 100000355 ([dummy][boss] 107009972 + 3 enemy AI) -> layered 100000442 ([dummy][boss] 107009972)
	dgnRec := catalog.ScriptRecord{
		Path: "dungeon/kcontents1/room_for_memory/room_for_memory2.dgn",
		Cells: []pvf.Token{
			{Type: 3, Text: "[minimum required level]"}, {Type: 0, Value: 100},
			{Type: 3, Text: "[basis level]"}, {Type: 0, Value: 100},
			{Type: 3, Text: "[maze info]"},
			{Type: 3, Text: "[quest connection]"}, {Type: 0, Value: 0}, {Type: 0, Value: 6422}, {Type: 0, Value: -1},
			{Type: 3, Text: "[size]"}, {Type: 0, Value: 2}, {Type: 0, Value: 1},
			{Type: 3, Text: "[start map]"}, {Type: 0, Value: 0}, {Type: 0, Value: 0},
			{Type: 3, Text: "[boss map]"}, {Type: 0, Value: 1}, {Type: 0, Value: 0},
			{Type: 3, Text: "[map specification]"},
			{Type: 6, Text: "map"}, {Type: 0, Value: 0}, {Type: 0, Value: 0}, {Type: 0, Value: 100000354},
			{Type: 6, Text: "boss"}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 100000355},
			{Type: 6, Text: "layered"}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 100000442},
		},
	}
	def, err := catalog.ParseDungeon(100000194, dgnRec)
	if err != nil {
		t.Fatalf("ParseDungeon(100000194): %v", err)
	}
	map354 := catalog.ScriptRecord{Path: "room_for_memory1.map"}
	map355 := catalog.ScriptRecord{
		Path: "room_for_memory2.map",
		Cells: []pvf.Token{
			{Type: 3, Text: "[monster]"},
			{Type: 0, Value: 107009972}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 1929}, {Type: 0, Value: 680}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1},
			{Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[dummy]"}, {Type: 6, Text: "[boss]"},
			{Type: 3, Text: "[ai character]"},
			{Type: 0, Value: 25437}, {Type: 0, Value: 1541}, {Type: 0, Value: 673}, {Type: 0, Value: 0}, {Type: 6, Text: "[monster]"}, {Type: 6, Text: "[normal]"}, {Type: 0, Value: 0}, {Type: 0, Value: 0},
			{Type: 0, Value: 5449}, {Type: 0, Value: 1645}, {Type: 0, Value: 677}, {Type: 0, Value: 0}, {Type: 6, Text: "[monster]"}, {Type: 6, Text: "[normal]"}, {Type: 0, Value: 0}, {Type: 0, Value: 0},
			{Type: 0, Value: 10456}, {Type: 0, Value: 1737}, {Type: 0, Value: 679}, {Type: 0, Value: 0}, {Type: 6, Text: "[monster]"}, {Type: 6, Text: "[normal]"}, {Type: 0, Value: 0}, {Type: 0, Value: 0},
		},
	}
	map442 := catalog.ScriptRecord{
		Path: "room_for_memory3.map",
		Cells: []pvf.Token{
			{Type: 3, Text: "[monster]"},
			{Type: 0, Value: 107009972}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 392}, {Type: 0, Value: 693}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1},
			{Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[dummy]"}, {Type: 6, Text: "[boss]"},
		},
	}
	dcat := catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{100000194: def},
		Maps: map[uint32]catalog.ScriptRecord{
			100000354: map354,
			100000355: map355,
			100000442: map442,
		},
	}
	sess, err := Select(dcat, protocol.DungeonSelection{ID: 100000194}, 100, map[uint16]bool{6422: true})
	if err != nil {
		t.Fatalf("Select(100000194): %v", err)
	}
	sess.MarkLoaded()
	sess, err = sess.MoveWithMode(dcat, [2]byte{1, 0}, false)
	if err != nil {
		t.Fatalf("Move to 100000355: %v", err)
	}
	sess.MarkLoaded()

	// Dummy boss on 100000355 dies while 3 AI mobs remain alive: must NOT complete early!
	if _, err := sess.ConfirmDeath(uint32(sess.Monsters[0].Entity), 65535, 10); err != nil {
		t.Fatalf("355 dummy death: %v", err)
	}
	if sess.Completed() {
		t.Fatal("100000355 completed prematurely before layered [CHANGE MAP] to 100000442 while AI mobs were still alive")
	}

	// Kill the 3 AI mobs or trigger [CHANGE MAP] layered transition while AI mobs live.
	sess, err = sess.MoveWithMode(dcat, [2]byte{1, 0}, true)
	if err != nil {
		t.Fatalf("MoveWithMode(layered=true) to 100000442: %v", err)
	}
	if sess.Room.Map != 100000442 || sess.LayerStep != 1 {
		t.Fatalf("unexpected layered room: map=%d step=%d", sess.Room.Map, sess.LayerStep)
	}
	// Simulate pre-load dummy self-destruct on 100000442 before CMD 37, then MarkLoaded.
	if _, err := sess.ConfirmDeath(uint32(sess.Monsters[0].Entity), 65535, 10); err != nil {
		t.Fatalf("442 pre-load dummy death: %v", err)
	}
	if sess.Completed() {
		t.Fatal("442 completed before CMD 37 MarkLoaded")
	}
	sess.MarkLoaded()
	if !sess.Completed() {
		t.Fatal("expected 100000442 to complete after MarkLoaded")
	}
	var has442 bool
	for _, mid := range sess.ClearedMaps() {
		if mid == 100000442 {
			has442 = true
		}
	}
	if !has442 {
		t.Fatalf("ClearedMaps %v missing 100000442", sess.ClearedMaps())
	}
}
