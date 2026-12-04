package catalog

import (
	"fmt"
	"slices"
)

// WisdomArcadeSpec seals the three source scroll gates, not a claim that
// a corridor gate is a real-time damage source or a network command.
type WisdomArcadeSpec struct {
	source string
	gates  [3]uint32
}

func (s WisdomArcadeSpec) Source() string { return s.source }

func (s WisdomArcadeSpec) Gate(trigger uint8) (uint32, bool) {
	if s.source == "" || trigger < 1 || trigger > 3 {
		return 0, false
	}
	return s.gates[trigger-1], true
}

func ParseHistoricalWisdomArcade(terminal WisdomTerminalSpec, c DungeonCatalog, index ScriptRecord, gates [3]ScriptRecord) (WisdomArcadeSpec, error) {
	var out WisdomArcadeSpec
	boss := c.Maps[WisdomDungeonBoss]
	check, err := miniGameText(boss.Cells, "arcade scroll check type")
	objects, objErr := miniGameNums(boss.Cells, "passive object", 12)
	rows, idxErr := ParseIndex(index.Cells) // selected rows from the original passive-object index
	if terminal.Source() == "" || terminal.Source() != c.Source.Checksum ||
		boss.SHA256 != "3f972bfd031560177e1e68b5e622725a687069e50139d9c1e2a5fc7961848d03" ||
		index.Path != "list/passiveobject.lst" || index.SHA256 != "c1c35ef7a081e0d3645d0cf522d7cae42c5c4e734fc0104a9f7f7d82eb908160" || idxErr != nil || len(rows) != 3 ||
		err != nil || check != "not exist enemy" || objErr != nil ||
		!slices.Equal(objects, []uint32{109072688, 854, 279, 0, 109072689, 1752, 309, 0, 109072690, 2653, 229, 0}) {
		return out, fmt.Errorf("invalid 4165 terminal scroll map")
	}
	hashes := [3]string{
		"b851cf313262aa89995f6466854ced422fbf0c8527e2cf70daa6f3d28e63cd28",
		"1e6ca11e4b9035918bc0048370a274a8aeb40e044a087e4de3ca77f019cc4df5",
		"5d3b6b20f361584538e4b6a29232b1d329a7ceb33d0e4bf9511bf7dcc4f31a6e",
	}
	for i, gate := range gates {
		path := fmt.Sprintf("passiveobject/kcontents3/hell/move_map_renewal/%d_%d.obj", i, i+1)
		kind, k := miniGameText(gate.Cells, "passive object type")
		data, d := miniGameNums(gate.Cells, "int data", 4)
		side, q := miniGameCells(gate.Cells, "string data", 2)
		if gate.Path != path || gate.SHA256 != hashes[i] || rows[i].ID != objects[4*i] || rows[i].Path != path ||
			k != nil || kind != "[arcade scroll gate]" ||
			d != nil || !slices.Equal(data, []uint32{100, 800, uint32(i), uint32(i + 1)}) ||
			q != nil || legacyText(side[0]) != "area" || legacyText(side[1]) != "right" {
			return WisdomArcadeSpec{}, fmt.Errorf("invalid 4165 scroll gate %d", i)
		}
		out.gates[i] = objects[4*i]
	}
	out.source = terminal.Source()
	return out, nil
}
