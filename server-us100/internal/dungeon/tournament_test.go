package dungeon

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"testing"
)

func makeTournamentMapScript(kind string, pairs [][2]int32) catalog.ScriptRecord {
	cells := []pvf.Token{
		{Type: 3, Text: "[tournament enemies]"},
		{Type: 0, Value: 1},
		{Type: 6, Text: kind},
	}
	for _, p := range pairs {
		cells = append(cells,
			pvf.Token{Type: 0, Value: p[0]},
			pvf.Token{Type: 0, Value: p[1]},
		)
	}
	cells = append(cells, pvf.Token{Type: 3, Text: "[/tournament enemies]"})
	return catalog.ScriptRecord{Cells: cells}
}

func TestTournamentEnemyParsingAndLineup(t *testing.T) {
	monsterPairs := [][2]int32{
		{56048, 900}, {56047, 300}, {56461, 900}, {56043, 900},
		{59022, 600}, {56463, 600}, {59024, 300}, {56046, 300},
		{59021, 900}, {59020, 600}, {56458, 600}, {56041, 300},
		{56040, 300}, {56465, 300}, {59027, 300},
	}
	script := makeTournamentMapScript("[monster]", monsterPairs)
	pool, isAPC := ParseTournamentEnemies(script)
	if isAPC {
		t.Fatal("expected monster pool, got APC")
	}
	if len(pool) != 15 {
		t.Fatalf("pool len = %d want 15", len(pool))
	}

	bracket, rounds, monsters := BuildTournamentLineup(pool, isAPC, 86, 42)
	wantSizes := [4]int{16, 8, 4, 2}
	for stage := 0; stage < 4; stage++ {
		if len(bracket[stage]) != wantSizes[stage] {
			t.Fatalf("stage %d len = %d want %d", stage, len(bracket[stage]), wantSizes[stage])
		}
		if bracket[stage][0].ParticipantID != 0 {
			t.Fatalf("stage %d slot 0 must be player (0), got %d", stage, bracket[stage][0].ParticipantID)
		}
		if bracket[stage][1].ParticipantID != rounds[stage].Template {
			t.Fatalf("stage %d slot 1 = %d must match round opponent %d", stage, bracket[stage][1].ParticipantID, rounds[stage].Template)
		}
	}
	if len(monsters) != 4 {
		t.Fatalf("monsters len = %d want 4", len(monsters))
	}
	for r := 0; r < 4; r++ {
		wantEnt := uint16(4096 + r)
		if rounds[r].Entity != wantEnt || monsters[r].Entity != wantEnt {
			t.Fatalf("round %d entity mismatch: round=%d monster=%d want=%d", r, rounds[r].Entity, monsters[r].Entity, wantEnt)
		}
		wantRank := byte(0)
		if r == 3 {
			wantRank = 3
		}
		if rounds[r].Rank != wantRank || monsters[r].Rank != wantRank {
			t.Fatalf("round %d rank mismatch: round=%d monster=%d want=%d", r, rounds[r].Rank, monsters[r].Rank, wantRank)
		}
		if monsters[r].Team != 100 || monsters[r].Level != 86 {
			t.Fatalf("round %d monster team/level = %d/%d", r, monsters[r].Team, monsters[r].Level)
		}
	}

	// Verify APC pool (Black Dragon 122 / map 17102) sets monster rank 5 / 8
	apcScript := makeTournamentMapScript("[apc]", [][2]int32{{20712, 300}, {20706, 300}, {11512, 300}, {30708, 300}})
	apcPool, apcFlag := ParseTournamentEnemies(apcScript)
	if !apcFlag || len(apcPool) != 4 {
		t.Fatalf("apc parse = (%v, len=%d)", apcFlag, len(apcPool))
	}
	_, apcRounds, apcMonsters := BuildTournamentLineup(apcPool, apcFlag, 85, 7)
	if apcMonsters[0].Rank != 5 || apcMonsters[2].Rank != 5 || apcMonsters[3].Rank != 8 {
		t.Fatalf("unexpected apc monster ranks: %d, %d, %d", apcMonsters[0].Rank, apcMonsters[2].Rank, apcMonsters[3].Rank)
	}
	if apcRounds[3].Rank != 3 {
		t.Fatalf("unexpected apc final round rank: %d", apcRounds[3].Rank)
	}
}

func TestTournamentSessionCompletion(t *testing.T) {
	cat := catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{
			123: {
				ID:         123,
				BasisLevel: 86,
				Tournament: true,
				Mazes: []catalog.DungeonMaze{{
					Index: 0,
					Size:  [2]byte{1, 1},
					Start: [2]byte{0, 0},
					Boss:  [2]byte{0, 0},
					Rooms: []catalog.DungeonRoom{{X: 0, Y: 0, Map: 95265, Boss: true}},
				}},
			},
		},
		Maps: map[uint32]catalog.ScriptRecord{
			95265: makeTournamentMapScript("[monster]", [][2]int32{
				{56048, 900}, {56047, 300}, {56461, 900}, {56043, 900},
				{59022, 600}, {56463, 600}, {59024, 300}, {56046, 300},
			}),
		},
	}
	s, err := newSession(cat, cat.Dungeons[123], cat.Dungeons[123].Mazes[0])
	if err != nil {
		t.Fatalf("newSession failed: %v", err)
	}
	if len(s.Monsters) != 4 {
		t.Fatalf("expected 4 tournament round opponents, got %d", len(s.Monsters))
	}
	s.MarkLoaded()
	if s.Completed() {
		t.Fatal("tournament must not complete on MarkLoaded")
	}
	for r := 0; r < 3; r++ {
		if _, err := s.ConfirmDeath(uint32(4096+r), 1, 1); err != nil {
			t.Fatalf("round %d death failed: %v", r, err)
		}
		if s.Completed() {
			t.Fatalf("tournament completed early after round %d", r)
		}
	}
	if _, err := s.ConfirmDeath(4099, 1, 1); err != nil {
		t.Fatalf("final round death failed: %v", err)
	}
	if !s.Completed() {
		t.Fatal("tournament did not complete after final round death")
	}
	cleared := s.ClearedMaps()
	if len(cleared) != 1 || cleared[0] != 95265 {
		t.Fatalf("ClearedMaps = %v want [95265]", cleared)
	}
}

func TestTournamentEnemyParsingWithType8NameRefs(t *testing.T) {
	monsterPairs := [][2]int32{
		{56156, 900}, {56045, 600}, {56044, 900}, {63471, 900},
		{63467, 600}, {56462, 600}, {59023, 300}, {56042, 600},
		{56155, 900}, {56727, 600}, {56460, 300}, {56459, 300},
		{56464, 300}, {56729, 600}, {59026, 300},
	}
	cells := []pvf.Token{
		{Type: 3, Text: "[tournament enemies]"},
		{Type: 0, Value: 1},
		{Type: 6, Text: "[monster]"},
	}
	for _, p := range monsterPairs {
		cells = append(cells,
			pvf.Token{Type: 0, Value: p[0]},
			pvf.Token{Type: 0, Value: p[1]},
			pvf.Token{Type: 8, Reference: "<7::name>"},
		)
	}
	cells = append(cells, pvf.Token{Type: 3, Text: "[/tournament enemies]"})
	pool, isAPC := ParseTournamentEnemies(catalog.ScriptRecord{Cells: cells})
	if isAPC {
		t.Fatal("expected monster pool, got APC")
	}
	if len(pool) != 15 {
		t.Fatalf("pool len = %d want 15", len(pool))
	}
	bracket, rounds, _ := BuildTournamentLineup(pool, isAPC, 75, 12345)
	uniqueRounds := map[uint32]bool{}
	for _, r := range rounds {
		uniqueRounds[r.Template] = true
	}
	if len(uniqueRounds) != 4 {
		t.Fatalf("expected 4 distinct round opponents, got %v", rounds)
	}
	uniqueSlots := map[uint32]bool{}
	for i := 1; i < 16; i++ {
		uniqueSlots[bracket[0][i].ParticipantID] = true
	}
	if len(uniqueSlots) != 15 {
		t.Fatalf("expected 15 distinct non-player bracket slots, got %d", len(uniqueSlots))
	}

	// Verify [apc] pool with Type 8 localization references also parses all entries.
	apcPairs := [][2]int32{{20712, 300}, {20706, 300}, {11512, 300}, {30708, 300}}
	apcCells := []pvf.Token{
		{Type: 3, Text: "[tournament enemies]"},
		{Type: 0, Value: 1},
		{Type: 6, Text: "[apc]"},
	}
	for _, p := range apcPairs {
		apcCells = append(apcCells,
			pvf.Token{Type: 0, Value: p[0]},
			pvf.Token{Type: 0, Value: p[1]},
			pvf.Token{Type: 8, Reference: "<17::black_dragon_tournament_apc>"},
		)
	}
	apcCells = append(apcCells, pvf.Token{Type: 3, Text: "[/tournament enemies]"})
	apcPool, apcFlag := ParseTournamentEnemies(catalog.ScriptRecord{Cells: apcCells})
	if !apcFlag || len(apcPool) != 4 {
		t.Fatalf("apc pool with Type 8 = (%v, len=%d) want (true, 4)", apcFlag, len(apcPool))
	}
}
