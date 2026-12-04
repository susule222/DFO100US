package catalog

import (
	"fmt"
	"time"

	"dfolan/internal/catalog/pvf"
)

// The timestamps are original EVT text, not a deployment window.
type LegacyPassControl struct {
	OriginalStart      string   `json:"original_start"`
	OriginalEnd        string   `json:"original_end"`
	GrowType           *[2]byte `json:"grow_type,omitempty"`
	MissionChangeLevel uint32   `json:"mission_change_level,omitempty"`
}

func parseLegacyPassControl(id uint16, cells []pvf.Token) (out LegacyPassControl, err error) {
	tag, width := "event period", 2
	if id == 802 {
		tag, width = "control panel", 3
	}
	rows, err := legacyRows(cells, tag, width)
	if err != nil || len(rows) != 1 {
		return out, fmt.Errorf("invalid pass %d [%s] period", id, tag)
	}
	r := rows[0]
	out.OriginalStart, out.OriginalEnd = legacyText(r[width-2]), legacyText(r[width-1])
	start, e1 := time.Parse(time.DateTime, out.OriginalStart)
	end, e2 := time.Parse(time.DateTime, out.OriginalEnd)
	if e1 != nil || e2 != nil || !start.Before(end) {
		return out, fmt.Errorf("invalid pass %d source dates", id)
	}
	if id == 802 {
		class, err := miniGameNums(cells, "grow type", 2)
		if err != nil || class[0] > 15 || class[1] == 0 || class[1] > 5 {
			return out, fmt.Errorf("invalid 802 grow type")
		}
		out.GrowType = &[2]byte{byte(class[0]), byte(class[1])}
	} else {
		out.MissionChangeLevel, err = miniGameNum(cells, "mission change level")
		if err != nil || out.MissionChangeLevel == 0 || out.MissionChangeLevel > 255 {
			return out, fmt.Errorf("invalid 516 mission change threshold")
		}
	}
	return out, nil
}
