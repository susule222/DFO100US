package dungeon

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"strings"
	"testing"
)

func TestMirkwoodSourceQuestRoute(t *testing.T) {
	c, e := catalog.LoadDungeons("../../configs/dungeons.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	r := protocol.DungeonSelection{ID: 3}
	s, e := Select(c, r, 1, map[uint16]bool{3145: true})
	if e != nil {
		t.Fatal(e)
	}
	if s.Maze.Index != 1 || len(s.Maze.Rooms) != 5 || s.Room.Map != 76121 || len(s.Monsters) != 4 {
		t.Fatalf("wrong source quest route: %+v", s.Maze)
	}
	for i, m := range s.Monsters {
		if m.SourceIndex != uint32(i) || m.Template != 109014858 || m.Level != 3 {
			t.Fatalf("source spawn changed: %+v", m)
		}
	}
	boss := false
	for _, room := range s.Maze.Rooms {
		boss = boss || room.Boss && room.Map == 76126
	}
	if !boss {
		t.Fatal("quest clear target missing")
	}
	// The Stage3 body names no quest, so the maze comes from the dungeon
	// definition order and the accepted-quest set must not change the pick.
	if _, e = Select(c, r, 1, nil); e != nil {
		t.Fatal(e)
	}
	if _, e = Select(c, r, 0, map[uint16]bool{3145: true}); e == nil {
		t.Fatal("accepted below source level")
	}
	r.Difficulty = 6
	if _, e = Select(c, r, 1, map[uint16]bool{3145: true}); e == nil {
		t.Fatal("accepted unsupported difficulty")
	}
}

func TestRoomClearOwnershipAndBacktracking(t *testing.T) {
	c, e := catalog.LoadDungeons("../../configs/dungeons.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	s, e := Select(c, protocol.DungeonSelection{ID: 3}, 1, map[uint16]bool{3145: true})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.ConfirmDeath(4096, 3, 3); e == nil {
		t.Fatal("kill before room load accepted")
	}
	s.Loaded = true
	if _, e = s.Move(c, [2]byte{1, 1}); e == nil {
		t.Fatal("live room opened")
	}
	if _, e = s.ConfirmDeath(4096, 4, 3); e == nil {
		t.Fatal("foreign actor killed monster")
	}
	if _, e = s.ConfirmDeath(100, 3, 3); e == nil {
		t.Fatal("unknown monster accepted")
	}
	for _, m := range s.Monsters {
		fresh, e := s.ConfirmDeath(uint32(m.Entity), 3, 3)
		if e != nil || !fresh {
			t.Fatal(e)
		}
		fresh, e = s.ConfirmDeath(uint32(m.Entity), 3, 3)
		if e != nil || fresh {
			t.Fatal("duplicate kill counted")
		}
	}
	if _, e = s.Move(c, [2]byte{3, 0}); e == nil {
		t.Fatal("nonadjacent move accepted")
	}
	next, e := s.Move(c, [2]byte{1, 1})
	if e != nil {
		t.Fatal(e)
	}
	if next.Room.Map != 76123 || next.Loaded || next.RunID != s.RunID {
		t.Fatal("run/map state changed incorrectly")
	}
	next.Loaded = true
	chained := uint16(0)
	for _, m := range next.Monsters {
		if m.NonCombat {
			fresh, e := next.ConfirmDeath(uint32(m.Entity), 65535, 3)
			if e != nil || !fresh {
				t.Fatal("source cinematic sentinel", e)
			}
			continue
		}
		// A killer that names some other actor stays foreign and refused.
		if _, e := next.ConfirmDeath(uint32(m.Entity), 9, 3); e == nil {
			t.Fatal("foreign named killer accepted")
		}
		// A boss clearing its own room reports killerFFFF for the ordinary
		// monsters that go with it (live capture 20260912T001341). That
		// death has to be confirmed or the client never removes them and the
		// gate stays shut, but it is unowned: no loot, no experience.
		if chained == 0 {
			fresh, e := next.ConfirmDeath(uint32(m.Entity), 65535, 3)
			if e != nil || !fresh || !next.Unowned[m.Entity] {
				t.Fatal("boss chain death refused", e)
			}
			chained = m.Entity
		}
	}
	if chained == 0 {
		t.Fatal("room had no combat monster")
	}
	for _, m := range next.Monsters {
		if m.Entity < 4100 {
			t.Fatal("reused entity from prior room")
		}
		if _, e = next.ConfirmDeath(uint32(m.Entity), 3, 3); e != nil {
			t.Fatal(e)
		}
		if m.Entity != chained && !m.NonCombat && next.Unowned[m.Entity] {
			t.Fatal("owned kill marked unowned")
		}
	}
	back, e := next.Move(c, [2]byte{0, 1})
	if e != nil {
		t.Fatal(e)
	}
	if len(back.LivingMonsters()) != 0 {
		t.Fatal("backtracking respawned defeated monsters")
	}
}

func TestCompleteSourceRoutePreservesCinematicActors(t *testing.T) {
	c, err := catalog.LoadDungeons("../../configs/dungeons.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Select(c, protocol.DungeonSelection{ID: 3}, 1, map[uint16]bool{3145: true})
	if err != nil {
		t.Fatal(err)
	}
	rooms := []struct {
		xy              [2]byte
		id              uint32
		actors, enemies int
	}{
		{[2]byte{0, 1}, 76121, 4, 4}, {[2]byte{1, 1}, 76123, 5, 4},
		{[2]byte{1, 0}, 76124, 6, 6}, {[2]byte{2, 0}, 76125, 4, 4}, {[2]byte{3, 0}, 76126, 8, 5},
	}
	seen := map[uint16]bool{}
	for i, room := range rooms {
		if i > 0 {
			s, err = s.Move(c, room.xy)
			if err != nil {
				t.Fatalf("map %d: %v", room.id, err)
			}
		}
		if s.Room.Map != room.id || len(s.Monsters) != room.actors || s.RoomCleared() {
			t.Fatalf("incorrect unloaded room %d", room.id)
		}
		s.Loaded = true
		enemies := 0
		for index, m := range s.Monsters {
			if room.id == 76123 && index == 0 && (m.Team != 0 || !m.NonCombat) {
				t.Fatal("cinematic friend lost its source team")
			}
			if !m.NonCombat && m.Team != 100 {
				t.Fatal("enemy affiliation changed")
			}
			if seen[m.Entity] || m.SourceIndex != uint32(index) {
				t.Fatal("source index changed or runtime identity reused")
			}
			seen[m.Entity] = true
			if m.NonCombat {
				continue
			}
			enemies++
			if s.RoomCleared() {
				t.Fatal("cleared before last enemy confirmation")
			}
			if _, err = s.ConfirmDeath(uint32(m.Entity), 503, 503); err != nil {
				t.Fatal(err)
			}
		}
		if enemies != room.enemies || !s.RoomCleared() {
			t.Fatalf("map %d enemies=%d clear=%v", room.id, enemies, s.RoomCleared())
		}
	}
	if s.Monsters[0].Template != 107000903 || s.Monsters[0].Rank != 3 || s.Monsters[0].NonCombat {
		t.Fatal("source boss lost its rank or combat role")
	}
	if s.Monsters[2].Template != 75099 || s.Monsters[2].Rank != 3 || !s.Monsters[2].NonCombat {
		t.Fatal("source display dummy must remain spawned but not block clear")
	}
}

func TestFixedMonstersArbitraryNonNegativeTeams(t *testing.T) {
	makeRow := func(template int32) []pvf.Token {
		return []pvf.Token{
			{Type: 0, Value: template}, {Type: 0, Value: 1}, {Type: 0, Value: 0},
			{Type: 0, Value: 400}, {Type: 0, Value: 250}, {Type: 0, Value: 0},
			{Type: 0, Value: 1}, {Type: 0, Value: 1},
			{Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
		}
	}
	cells := []pvf.Token{{Type: 3, Text: "[monster]"}}
	for _, tmpl := range []int32{63515, 68002, 68003, 68004} {
		cells = append(cells, makeRow(tmpl)...)
	}
	cells = append(cells,
		pvf.Token{Type: 3, Text: "[monster team]"},
		pvf.Token{Type: 0, Value: 100},
		pvf.Token{Type: 0, Value: 120},
		pvf.Token{Type: 0, Value: 0},
		pvf.Token{Type: 0, Value: 130},
	)
	monsters, err := fixedMonsters(catalog.ScriptRecord{Cells: cells}, 39)
	if err != nil {
		t.Fatalf("fixedMonsters failed on valid non-negative teams: %v", err)
	}
	wantTeams := []uint32{100, 120, 0, 130}
	wantNonCombat := []bool{false, false, true, false}
	if len(monsters) != len(wantTeams) {
		t.Fatalf("len(monsters) = %d, want %d", len(monsters), len(wantTeams))
	}
	for i, m := range monsters {
		if m.Team != wantTeams[i] || m.NonCombat != wantNonCombat[i] {
			t.Fatalf("monster[%d] = {Team:%d NonCombat:%t}, want {Team:%d NonCombat:%t}", i, m.Team, m.NonCombat, wantTeams[i], wantNonCombat[i])
		}
	}

	negCells := []pvf.Token{{Type: 3, Text: "[monster]"}}
	negCells = append(negCells, makeRow(63515)...)
	negCells = append(negCells, pvf.Token{Type: 3, Text: "[monster team]"}, pvf.Token{Type: 0, Value: -1})
	if _, err := fixedMonsters(catalog.ScriptRecord{Cells: negCells}, 39); err == nil || !strings.Contains(err.Error(), "unresolved monster team") {
		t.Fatalf("negative monster team err = %v, want unresolved monster team", err)
	}
}

func TestFixedMonstersSpecialPassiveObjectAndElevatorRoomClear(t *testing.T) {
	// Models SuspiciousVillage Q3352 elevator map 3352_76384.map:
	// an off-screen Goblin (Template=1) + [special passive object] 1112 spawning Cyclops (56716, Lv.49).
	cells := []pvf.Token{
		{Type: 3, Text: "[monster]"},
		{Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 0, Value: 0},
		{Type: 0, Value: 424}, {Type: 0, Value: -364}, {Type: 0, Value: 0},
		{Type: 0, Value: 1}, {Type: 0, Value: 1},
		{Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
		{Type: 3, Text: "[special passive object]"},
		{Type: 0, Value: 1112}, {Type: 0, Value: 200}, {Type: 0, Value: 197}, {Type: 0, Value: 0}, {Type: 0, Value: 1},
		{Type: 6, Text: "[monster]"},
		{Type: 0, Value: 56716}, {Type: 0, Value: 49}, {Type: 0, Value: 5}, {Type: 0, Value: 5}, {Type: 0, Value: -1},
	}
	monsters, err := fixedMonsters(catalog.ScriptRecord{Cells: cells}, 50)
	if err != nil {
		t.Fatalf("fixedMonsters failed: %v", err)
	}
	if len(monsters) != 2 {
		t.Fatalf("len(monsters) = %d, want 2", len(monsters))
	}
	goblin, cyclops := monsters[0], monsters[1]
	if goblin.Template != 1 || goblin.SpecialPassiveObject {
		t.Fatalf("unexpected base goblin row: %+v", goblin)
	}
	if cyclops.Template != 56716 || cyclops.Level != 49 || cyclops.Rank != 0 || cyclops.Team != 100 ||
		!cyclops.SpecialPassiveObject || cyclops.SpecialPassiveObjectIndex != 0 {
		t.Fatalf("unexpected SPO cyclops row: %+v", cyclops)
	}

	// Verify elevator room clear semantics: RoomCleared stays false while off-screen Goblin lives,
	// even after Cyclops is killed, and clears once Die.act destroys Goblin (killer=0xFFFF).
	s := &Session{Loaded: true, Monsters: monsters, Dead: map[uint16]bool{}}
	if s.RoomCleared() {
		t.Fatal("elevator room cleared while gate-keeper goblin is alive")
	}
	if ok, err := s.ConfirmDeath(uint32(cyclops.Entity), 1, 1); !ok || err != nil {
		t.Fatalf("ConfirmDeath cyclops = (%t, %v), want (true, nil)", ok, err)
	}
	if s.RoomCleared() {
		t.Fatal("elevator room cleared before goblin was destroyed by Die.act")
	}
	if ok, err := s.ConfirmDeath(uint32(goblin.Entity), 65535, 1); !ok || err != nil {
		t.Fatalf("ConfirmDeath goblin = (%t, %v), want (true, nil)", ok, err)
	}
	if !s.RoomCleared() {
		t.Fatal("elevator room did not clear after goblin death")
	}

	// Multi-SPO indexing: index 0 ([hellparty]) and index 1 ([item]) must advance spoIdx
	// so index 2 ([monster]) carries SpecialPassiveObjectIndex == 2.
	multiCells := []pvf.Token{
		{Type: 3, Text: "[monster]"},
		{Type: 0, Value: 61228}, {Type: 0, Value: 1}, {Type: 0, Value: 0},
		{Type: 0, Value: 500}, {Type: 0, Value: 250}, {Type: 0, Value: 0},
		{Type: 0, Value: 1}, {Type: 0, Value: 1},
		{Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
		{Type: 3, Text: "[special passive object]"},
		{Type: 0, Value: 109054514}, {Type: 0, Value: 300}, {Type: 0, Value: 300}, {Type: 0, Value: 0}, {Type: 0, Value: 1},
		{Type: 6, Text: "[hellparty]"},
		{Type: 0, Value: 225}, {Type: 0, Value: 50}, {Type: 0, Value: 1},
		{Type: 6, Text: "[/hellparty]"},
		{Type: 0, Value: 9019}, {Type: 0, Value: 400}, {Type: 0, Value: 220}, {Type: 0, Value: 0}, {Type: 0, Value: 1},
		{Type: 6, Text: "[item]"},
		{Type: 0, Value: 100}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 0, Value: -1},
		{Type: 0, Value: 9020}, {Type: 0, Value: 600}, {Type: 0, Value: 220}, {Type: 0, Value: 0}, {Type: 0, Value: 1},
		{Type: 6, Text: "[monster]"},
		{Type: 0, Value: 62014}, {Type: 0, Value: 49}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 0, Value: -1},
	}
	multi, err := fixedMonsters(catalog.ScriptRecord{Cells: multiCells}, 50)
	if err != nil {
		t.Fatalf("fixedMonsters multi SPO failed: %v", err)
	}
	if len(multi) != 2 || !multi[1].SpecialPassiveObject || multi[1].SpecialPassiveObjectIndex != 2 || multi[1].Template != 62014 {
		t.Fatalf("unexpected multi SPO monsters: %+v", multi)
	}
	// Optional crate SPO monster must not block room clear when only the normal monster dies.
	optionalRoom := &Session{Loaded: true, Monsters: multi, Dead: map[uint16]bool{}}
	if ok, err := optionalRoom.ConfirmDeath(uint32(multi[0].Entity), 1, 1); !ok || err != nil {
		t.Fatalf("ConfirmDeath normal mob = (%t, %v), want (true, nil)", ok, err)
	}
	if !optionalRoom.RoomCleared() {
		t.Fatal("optional SPO monster blocked room clear despite crate remaining unbroken")
	}
}
