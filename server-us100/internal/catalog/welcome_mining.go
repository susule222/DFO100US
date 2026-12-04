package catalog

import "fmt"

const welcomeMiningPath = "live/event/kor/2021/1014_welcomemining/welcomeminingevent.evt"

type WelcomeMiningReward struct {
	Template, Count uint32
}

type WelcomeMiningRules struct {
	rows   [4][5]WelcomeMiningReward
	paired bool
}

func (r WelcomeMiningRules) Row(stage, node uint32) (WelcomeMiningReward, bool) {
	if !r.paired || stage >= 4 || node >= 5 {
		return WelcomeMiningReward{}, false
	}
	return r.rows[stage][node], true
}

func ParseWelcomeMiningRules(s ScriptRecord) (WelcomeMiningRules, error) {
	var r WelcomeMiningRules
	if s.Path != welcomeMiningPath || s.SHA256 != "66236287050c2f34822df5f6063dbeffab95593dc96ef7b79b7118d281a854c4" {
		return r, fmt.Errorf("512 mining table does not match the source")
	}
	cave, e1 := miniGameNum(s.Cells, "last dungeon mumber")
	nodes, e2 := miniGameNum(s.Cells, "stone mine number")
	cost, e3 := miniGameNum(s.Cells, "use count for mine axes")
	rows, e4 := legacyRows(s.Cells, "mining reward info", 5)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || cave != 3 || nodes != 4 || cost != 1 || len(rows) != 20 {
		return r, fmt.Errorf("invalid 512 mining rules")
	}
	for i, row := range rows {
		stage, node := i/5, i%5
		if row[0].Type != 0 || row[1].Type != 0 || row[2].Type != 0 || row[0].Value != int32(stage*10+node) ||
			row[3].Type != 8 || row[4].Type != 8 || row[3].Reference != "<23::event_512_mail_title>" ||
			row[4].Reference != "<23::event_512_mail_msg>" {
			return WelcomeMiningRules{}, fmt.Errorf("invalid 512 mining row order")
		}
		if stage != 3 && node == 4 && row[1].Value == -1 && row[2].Value == -1 {
			continue
		}
		if row[1].Value <= 0 || row[2].Value <= 0 || row[2].Value > 20 {
			return WelcomeMiningRules{}, fmt.Errorf("invalid 512 mining reward")
		}
		r.rows[stage][node] = WelcomeMiningReward{uint32(row[1].Value), uint32(row[2].Value)}
	}
	want := [4][5]WelcomeMiningReward{
		{{50007754, 1}, {SpacetimeTicketAccount, 10}, {50007756, 1}, {50007759, 1}, {}},
		{{50007759, 1}, {50007757, 1}, {50007755, 1}, {50007758, 1}, {}},
		{{50007754, 1}, {SpacetimeTicketAccount, 20}, {50007759, 1}, {50007760, 1}, {}},
		{{50007757, 1}, {50007759, 1}, {50007755, 1}, {50007761, 1}, {50007770, 1}},
	}
	if r.rows != want {
		return WelcomeMiningRules{}, fmt.Errorf("512 reward rows differ")
	}
	r.paired = true
	return r, nil
}
