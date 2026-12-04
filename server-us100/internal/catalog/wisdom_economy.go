package catalog

import (
	"fmt"
	"slices"

	"dfolan/internal/catalog/pvf"
)

type LegacyWisdomEntry struct {
	Kind, Name, Icon string
	Frame            uint32
	Price, Value     []uint32
	DurationSeconds  uint32
}

type LegacyWisdomGoal struct {
	Kind, Period   string
	Target, Stones uint32
}

// StoneTemplate is only reference evidence for the outer event shop. No
// simulator mutation is allowed to grant this real item to a character.
type LegacyWisdomEconomy struct {
	Potions, Upgrades    []LegacyWisdomEntry
	Goals                []LegacyWisdomGoal
	StoneTemplate        uint32
	StonesPerDisassembly uint32
	CriticalMultiplier   uint32
	CriticalCap          uint32
}

func parseLegacyWisdomEconomy(c []pvf.Token) (r LegacyWisdomEconomy, err error) {
	for i, tag := range []string{"critical damage", "critical maximum value"} {
		n, err := miniGameNum(c, tag)
		if err != nil || n == 0 || n > 1000 {
			return r, fmt.Errorf("invalid simulator combat scalar %s", tag)
		}
		*[]*uint32{&r.CriticalMultiplier, &r.CriticalCap}[i] = n
	}
	d, err := miniGameNums(c, "disassemble", 2)
	if err != nil || d[0] != 50051693 || d[1] == 0 {
		return r, fmt.Errorf("invalid simulator disassembly row")
	}
	r.StoneTemplate, r.StonesPerDisassembly = d[0], d[1]
	goals, err := parseWisdomGoalRows(c)
	if err != nil {
		return r, err
	}
	r.Goals = goals
	for _, family := range []struct {
		tag   string
		kinds [4]string
	}{
		{"potion", [4]string{"damage", "damage per", "atk mv speed", "epic drop"}},
		{"upgrade", [4]string{"master contract", "inven expansion", "reinforce", "random mysthic"}},
	} {
		blocks, err := miniGameBlocks(spacetimeSection(c, family.tag+" infos"), family.tag+" info")
		if err != nil || len(blocks) != len(family.kinds) {
			return r, fmt.Errorf("invalid simulator %s roster", family.tag)
		}
		for i, b := range blocks {
			kind, e1 := miniGameText(b, "type")
			name, e2 := miniGameText(b, "name")
			img, e3 := miniGameCells(b, "icon image", 2)
			if e1 != nil || e2 != nil || e3 != nil || kind != family.kinds[i] || legacyText(img[0]) == "" || img[1].Type != 0 || img[1].Value < 0 {
				return r, fmt.Errorf("invalid simulator %s entry %d", family.tag, i)
			}
			entry := LegacyWisdomEntry{Kind: kind, Name: name, Icon: legacyText(img[0]), Frame: uint32(img[1].Value)}
			width := 1
			if family.tag == "upgrade" {
				n, err := miniGameNum(b, "max level")
				if err != nil || n == 0 || n > 5 {
					return r, fmt.Errorf("invalid simulator upgrade limit")
				}
				width = int(n)
			} else {
				entry.DurationSeconds, err = miniGameNum(b, "duration")
				if err != nil || entry.DurationSeconds == 0 || entry.DurationSeconds > 3600 {
					return r, fmt.Errorf("invalid simulator potion duration")
				}
			}
			entry.Price, e1 = miniGameNums(b, "price", width)
			entry.Value, e2 = miniGameNums(b, "value", width)
			if e1 != nil || e2 != nil || entry.Price[0] == 0 {
				return r, fmt.Errorf("invalid simulator price/value row")
			}
			for n, price := range entry.Price {
				if price == 0 || n > 0 && (price <= entry.Price[n-1] || entry.Value[n] <= entry.Value[n-1]) {
					return r, fmt.Errorf("invalid simulator upgrade progression")
				}
			}
			if family.tag == "potion" {
				r.Potions = append(r.Potions, entry)
			} else {
				r.Upgrades = append(r.Upgrades, entry)
			}
		}
	}
	return r, nil
}

func parseWisdomGoalRows(c []pvf.Token) ([]LegacyWisdomGoal, error) {
	rows, err := legacyRows(c, "quest", 6)
	if err != nil || len(rows) != 4 {
		return nil, fmt.Errorf("invalid simulator quests")
	}
	goals := make([]LegacyWisdomGoal, 0, len(rows))
	for i, row := range rows {
		n, err := legacyInts(row[2:5])
		kind, period := legacyText(row[0]), legacyText(row[1])
		if err != nil || kind != [4]string{"item get", "disassemble", "mysthic get", "all upgrade"}[i] ||
			period != [4]string{"daily", "weekly", "accum", "accum"}[i] ||
			n[0] == 0 || n[1] != WisdomStoneTemplate || n[2] == 0 || legacyText(row[5]) == "" {
			return nil, fmt.Errorf("invalid simulator goal %d", i)
		}
		goals = append(goals, LegacyWisdomGoal{kind, period, n[0], n[2]})
	}
	return goals, nil
}

type WisdomQuestMailRules struct {
	goals [4]LegacyWisdomGoal
}

func PairWisdomQuestMail(r LegacyWisdomRules, evt, stone ScriptRecord) (WisdomQuestMailRules, error) {
	if evt.Path != "event/universal/guideofwisdomsimulator.evt" ||
		evt.SHA256 != "35f1b2c29bd78fb2d2fb0cb31b73ff3018804760ded6cf31ec59701e8062e14c" ||
		stone.Path != "stackable/50051001/50051693.stk" ||
		stone.SHA256 != "e25e0433c1b532aa84c982f3313a1b90a4aaa3d8ee370b5eb87bd81ea2907b17" {
		return WisdomQuestMailRules{}, fmt.Errorf("invalid paired 4165 quest or stone identity")
	}
	parsed, err := ParseLegacyPassItem(WisdomStoneTemplate, stone)
	space, account := lootInt(stone.Cells, "[stack in account inventory]")
	binding := sectionCells(stone.Cells, "[attach type]")
	if err != nil || !account || space != 1 || parsed.Item.StackableType != "[material]" ||
		parsed.OriginalExpiry != "" || len(binding) != 1 || legacyText(binding[0]) != "[account]" {
		return WisdomQuestMailRules{}, fmt.Errorf("4165 quest attachment is not the original wallet material")
	}
	goals, err := parseWisdomGoalRows(evt.Cells)
	want := [4]LegacyWisdomGoal{{"item get", "daily", 10, 50}, {"disassemble", "weekly", 30, 400},
		{"mysthic get", "accum", 1, 1000}, {"all upgrade", "accum", 1, 1500}}
	if err != nil || !slices.Equal(goals, want[:]) || !slices.Equal(goals, r.Economy.Goals) || r.Economy.StoneTemplate != WisdomStoneTemplate {
		return WisdomQuestMailRules{}, fmt.Errorf("4165 quest mail reward rows do not match their original source")
	}
	return WisdomQuestMailRules{goals: want}, nil
}

func (r WisdomQuestMailRules) Goal(i int) (LegacyWisdomGoal, bool) {
	if i < 0 || i >= len(r.goals) {
		return LegacyWisdomGoal{}, false
	}
	g := r.goals[i]
	return g, g.Stones > 0
}
