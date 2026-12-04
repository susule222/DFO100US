package catalog

import (
	"fmt"
	"reflect"
)

const (
	AradRoyalEVTPath   = "live/event/kor/2022/1103_newaradpass/newaradpassevent.evt"
	AradRoyalEVTSHA256 = "062ec10dd4b652fb74da020c9eabb02429ae6f233bf9b6a9fc7eb76ed2fa0b1e"
)

// AradRoyalRules comes from the exact 2022-11-03 EVT. FirstReward is
// source evidence only, not a grant definition or an approved rental.
type AradRoyalRules struct {
	stock           LegacyPassRules
	maxReselections uint8
	FirstReward     [4]AradRoyalLetter
}

type AradRoyalLetter struct {
	Template, Amount uint32
	Title, Message   string
}

func (r AradRoyalRules) MaxReselections() uint8 { return r.maxReselections }

func (r AradRoyalRules) Matches(p LegacyPassRules) bool {
	return r.maxReselections == 1 && reflect.DeepEqual(p, r.stock)
}

func ParseAradRoyalRules(s ScriptRecord) (AradRoyalRules, error) {
	var out AradRoyalRules
	if s.Path != AradRoyalEVTPath || s.SHA256 != AradRoyalEVTSHA256 {
		return out, fmt.Errorf("unexpected Arad Pass source")
	}
	p, err := ParseLegacyPass(516, s)
	if err != nil {
		return out, err
	}
	n, err := miniGameNum(s.Cells, "change charac count")
	if err != nil || n != 1 {
		return out, fmt.Errorf("invalid Royal character change count")
	}
	var titles []uint32
	for _, m := range p.Missions {
		if m.Group != AradRoyalMissionGroup {
			continue
		}
		if m.XP != 600 || (m.ID == 1 && (m.Kind != "proper_dungeon_clear" || m.Target != 100)) {
			return out, fmt.Errorf("invalid Royal season mission %d", m.ID)
		}
		titles = append(titles, m.ID)
	}
	wantTitles := []uint32{1, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 17, 18}
	fromTitles, err := legacyRows(s.Cells, "season mission title", 2)
	if err != nil || !reflect.DeepEqual(titles, wantTitles) || len(fromTitles) != len(wantTitles) {
		return out, fmt.Errorf("invalid Royal season mission roster")
	}
	for i, id := range wantTitles {
		row := fromTitles[i]
		if row[0].Type != 0 || row[0].Value != int32(id) || legacyText(row[1]) != fmt.Sprintf("<23::AradPass_MissionTitle_S%03d>", id) {
			return out, fmt.Errorf("invalid Royal season mission title %d", id)
		}
	}
	rows, err := legacyRows(s.Cells, "royalpass first reward", 4)
	if err != nil || len(rows) != len(out.FirstReward) {
		return out, fmt.Errorf("invalid Royal first-selection reward list")
	}
	for i, tpl := range [...]uint32{10318417, 10319254, 10318548, 10319255} {
		row := rows[i]
		v, e := legacyInts(row[:2])
		title, body := legacyText(row[2]), legacyText(row[3])
		if e != nil || v[0] != tpl || v[1] != 1 || title != "AradPass_Royalcharacter_lettertitle_000" || body != "AradPass_Royalcharacter_lettermsg_000" {
			return AradRoyalRules{}, fmt.Errorf("invalid Royal first-selection reward %d", i)
		}
		out.FirstReward[i] = AradRoyalLetter{tpl, v[1], title, body}
	}
	out.stock, out.maxReselections = p, uint8(n)
	return out, nil
}
