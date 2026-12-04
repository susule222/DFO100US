package catalog

import "fmt"

// PixelKillMission qualifies only the original unrestricted kill mission
// in the limited list. It is not a reward or a policy for the other lanes.
type PixelKillMission struct {
	index int
	goal  uint16
}

func (m PixelKillMission) Objective() (index int, goal uint16, valid bool) {
	return m.index, m.goal, m.index == 2 && m.goal == 1500
}

func ParsePixelKillMission(event ScriptRecord) (PixelKillMission, error) {
	if event.Path != pixelEVT+"legendofbitsevent.evt" ||
		event.SHA256 != "7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6" {
		return PixelKillMission{}, fmt.Errorf("unverified Pixel mission source")
	}
	for _, spec := range []struct {
		name        string
		width, rows int
	}{
		{"daily mission", 11, 5}, {"weekly mission", 11, 6}, {"limited mission", 11, 11}, {"field mission", 12, 33},
	} {
		rows, err := legacyRows(event.Cells, spec.name, spec.width)
		if err != nil || len(rows) != spec.rows {
			return PixelKillMission{}, fmt.Errorf("unexpected Pixel [%s] source rows", spec.name)
		}
		if spec.name != "limited mission" {
			continue
		}
		first, second, kill := rows[0], rows[1], rows[2]
		if legacyText(first[0]) != "character level up" || legacyText(second[0]) != "clear field mission" ||
			legacyText(kill[0]) != "kill monster" || kill[1].Type != 0 || kill[1].Value != -1 ||
			kill[2].Type != 0 || kill[2].Value != 1500 {
			return PixelKillMission{}, fmt.Errorf("original Pixel kill objective order or target changed")
		}
	}
	return PixelKillMission{index: 2, goal: 1500}, nil
}
