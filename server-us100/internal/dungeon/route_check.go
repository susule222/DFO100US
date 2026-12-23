package dungeon

import (
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"fmt"
)

// Validate the actual room encoder, not just the presence of a map ID.
func CheckEntryRoute(c catalog.DungeonCatalog, d catalog.DungeonDefinition, m catalog.DungeonMaze) error {
	if len(m.Pending) > 0 {
		return fmt.Errorf("%s", m.Pending[0])
	}
	coords := map[[2]int]bool{}
	ids := map[uint32]bool{}
	for _, r := range m.Rooms {
		pos := [2]int{int(r.X), int(r.Y)}
		if coords[pos] || ids[r.Map] {
			return fmt.Errorf("repeated coordinate or map requires instance-aware rooms")
		}
		coords[pos], ids[r.Map] = true, true
		script, ok := c.Maps[r.Map]
		if !ok {
			return fmt.Errorf("missing map %d", r.Map)
		}
		actors, e := fixedMonsters(script, d.BasisLevel)
		if e != nil {
			return fmt.Errorf("map %d: %w", r.Map, e)
		}
		if _, e = protocol.StartMapUS100(protocol.StartMapState{Map: r.Map, Position: [2]byte{r.X, r.Y}, Monsters: actors}); e != nil {
			return e
		}
	}
	start, boss := [2]int{int(m.Start[0]), int(m.Start[1])}, [2]int{int(m.Boss[0]), int(m.Boss[1])}
	if !coords[start] {
		return fmt.Errorf("start outside room set")
	}
	if !d.MovableEvenBossDie && !d.IsLostLand() && !coords[boss] {
		return fmt.Errorf("start or boss outside room set")
	}
	q := [][2]int{start}
	seen := map[[2]int]bool{start: true}
	for i := 0; i < len(q); i++ {
		for _, s := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			next := [2]int{q[i][0] + s[0], q[i][1] + s[1]}
			if coords[next] && !seen[next] {
				seen[next] = true
				q = append(q, next)
			}
		}
		for _, w := range d.Warps {
			if (w.From[0] == int8(q[i][0]) && w.From[1] == int8(q[i][1])) || (w.From[0] == -1 && w.From[1] == -1) {
				next := [2]int{int(w.To[0]), int(w.To[1])}
				if coords[next] && !seen[next] {
					seen[next] = true
					q = append(q, next)
				}
			}
		}
	}
	if len(seen) != len(coords) {
		return fmt.Errorf("disconnected room set")
	}
	return nil
}

// CheckScriptedTerminal checks the exact source fixture/object pair for a
// route that ends via a scripted object rather than a rank-3 monster.
func CheckScriptedTerminal(c catalog.DungeonCatalog, d catalog.DungeonDefinition, m catalog.DungeonMaze, fixture, object uint32) error {
	for _, room := range m.Rooms {
		if !room.Boss || [2]byte{room.X, room.Y} != m.Boss {
			continue
		}
		script, ok := c.Maps[room.Map]
		if !ok {
			return fmt.Errorf("missing source terminal map %d", room.Map)
		}
		actors, err := fixedMonsters(script, d.BasisLevel)
		if err != nil {
			return err
		}
		var count int
		for _, actor := range actors {
			if protocol.IsBossRank(actor.Rank) {
				return fmt.Errorf("scripted terminal unexpectedly has a boss")
			}
			if actor.Template == fixture {
				count++
			}
		}
		objects, _, _, _, _ := parseRoomMeta(script)
		if count != 1 || objects[object] != 1 {
			return fmt.Errorf("missing or duplicated scripted terminal fixture/object")
		}
		return nil
	}
	return fmt.Errorf("source terminal room missing")
}
