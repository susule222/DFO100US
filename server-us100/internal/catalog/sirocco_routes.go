package catalog

import (
	"fmt"
	"strings"

	"dfolan/internal/catalog/pvf"
)

// ImportSiroccoHardRoutes is deliberately separate from the ordinary dungeon
// catalog. These fixed raid rooms require a validated raid instance; loading
// the output through LoadDungeons still must not admit them as solo routes.
func ImportSiroccoHardRoutes(a *pvf.Archive, audit RaidAuctionAudit) (DungeonCatalog, error) {
	var ids []uint32
	h := audit.SiroccoHard
	if a.Snapshot().Checksum != audit.Source.Checksum || len(h.PhaseOneAll) != 3 || len(h.PhaseTwoAny) != 3 {
		return DungeonCatalog{}, fmt.Errorf("Sirocco hard routes require their matching source audit")
	}
	pathPrefix := make(map[uint32]string)
	for phase, list := range [][]uint32{h.PhaseOneAll, h.PhaseTwoAny} {
		for _, id := range list {
			if id == 0 || pathPrefix[id] != "" {
				return DungeonCatalog{}, fmt.Errorf("duplicate or empty Sirocco hard source dungeon %d", id)
			}
			ids = append(ids, id)
			pathPrefix[id] = fmt.Sprintf("dungeon/kcontents2/siroco_raid_hard_chn/phase%d/", phase+1)
		}
	}
	return importDungeons(a, ids, func(id uint32, s ScriptRecord) (DungeonDefinition, error) {
		if !strings.HasPrefix(s.Path, pathPrefix[id]) {
			return DungeonDefinition{}, fmt.Errorf("Sirocco hard dungeon %d has unexpected source path %s", id, s.Path)
		}
		return parseSiroccoHardFixedRooms(id, s)
	})
}

func parseSiroccoHardFixedRooms(id uint32, s ScriptRecord) (DungeonDefinition, error) {
	if !raidHasMarker(s.Cells, "[is raid dungeon]") || raidHasMarker(s.Cells, "[maze info]") ||
		raidHasMarker(s.Cells, "[quest connection]") {
		return DungeonDefinition{}, fmt.Errorf("not a fixed Sirocco hard raid layout")
	}
	r, err := raidOneBlock(s.Cells, "[map specification]")
	if err != nil || len(r) == 0 || len(r)%4 != 0 {
		return DungeonDefinition{}, fmt.Errorf("invalid fixed raid map rows")
	}
	for i := 0; i < len(r); i += 4 {
		if r[i].Type != 6 || r[i].Text != "map" && r[i].Text != "boss" {
			return DungeonDefinition{}, fmt.Errorf("unexpected fixed raid map row tag")
		}
		for _, cell := range r[i+1 : i+4] {
			if cell.Type != 0 {
				return DungeonDefinition{}, fmt.Errorf("non-integer fixed raid map row")
			}
		}
	}
	for _, tag := range []string{"[size]", "[start map]", "[boss map]"} {
		v, err := raidInline(s.Cells, tag)
		if err != nil || len(v) != 2 {
			return DungeonDefinition{}, fmt.Errorf("invalid fixed raid %s", tag)
		}
	}
	// Present the verified top-level dimensions to the common decoder as one
	// virtual maze. The persisted Script retains the original typed cells
	// and SHA-256. Only the explicit raid importer can reconstruct this view.
	view := s
	view.Cells = append([]pvf.Token{{Type: 3, Text: "[maze info]"}}, s.Cells...)
	d, err := ParseDungeon(id, view)
	d.Script = s
	if err != nil {
		return d, err
	}
	m := &d.Mazes[0]
	if len(m.Rooms)*4 != len(r) || len(m.Pending) != 0 || m.Size[1] != 1 || len(m.Rooms) != int(m.Size[0]) || m.Start == m.Boss {
		return d, fmt.Errorf("unresolved fixed raid map grid")
	}
	pos := make(map[[2]byte]bool)
	start, boss := false, false
	for i := range m.Rooms {
		row := &m.Rooms[i]
		xy := [2]byte{row.X, row.Y}
		if pos[xy] || (row.Boss && xy != m.Boss) {
			return d, fmt.Errorf("ambiguous fixed raid map at (%d,%d)", row.X, row.Y)
		}
		pos[xy] = true
		start = start || xy == m.Start
		boss = boss || xy == m.Boss
		// Hard gate 100000358 uses the generic row label "map" at
		// its boss coordinate. [boss map] is the explicit source marker.
		row.Boss = xy == m.Boss
	}
	if !start || !boss {
		return d, fmt.Errorf("fixed raid source missing start or boss")
	}
	return d, nil
}
