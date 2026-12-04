package catalog

import (
	"fmt"
	"sort"

	"dfolan/internal/catalog/pvf"
)

// LegacyActivitySources enumerates only the requested eight events. The
// Wisdom Simulator uses a second table whose item IDs are simulator-local.
var LegacyActivitySources = map[uint16][]string{
	513:  {"live/event/kor/2022/0113_spacetime/artifactofspacetime.evt", LegacySpacetimeIntroQuestPath, LegacySpacetimeFinalQuestPath},
	516:  {"live/event/kor/2022/1103_newaradpass/newaradpassevent.evt"},
	612:  {"live/event/kor/2021/0722_summer2021attendance/summerattendanceevent.evt"},
	617:  {"live/event/kor/2021/1021_legendofbits/evt/legendofbitsevent.evt"},
	618:  {"live/event/kor/2021/1111_lotusgame/luckygameevent.evt"},
	651:  {"live/event/kor/2022/1027_halloween/dokkeabihalloweenevent.evt"},
	802:  {"live/event/kor/2022/0113_newcharacterpass/newcharacterpassevent.evt"},
	4165: {"event/universal/guideofwisdomsimulator.evt", "event/universal/guideofwisdomsimulatoritem.evt"},
}

type LegacyPassLevel struct {
	Level uint32 `json:"level"`
	XP    uint32 `json:"xp"`
}

type LegacyPassReward struct {
	Track    uint32 `json:"track"`
	Slot     uint32 `json:"slot"`
	Template uint32 `json:"template"`
	Amount   uint32 `json:"amount"`
	Level    uint32 `json:"level"`
	Title    string `json:"title"`
	Message  string `json:"message"`
}

type LegacyPassMission struct {
	Group  string   `json:"group"`
	ID     uint32   `json:"id"`
	Kind   string   `json:"kind"`
	Target uint32   `json:"target"`
	XP     uint32   `json:"xp"`
	Extra  []uint32 `json:"extra,omitempty"`
}

const (
	NewCharacterPassSeasonGroup = "new charac pass season mission"
	AradRoyalMissionGroup       = "season mission"
)

type LegacyPassRules struct {
	Event          uint16              `json:"event"`
	Levels         []LegacyPassLevel   `json:"levels"`
	Rewards        []LegacyPassReward  `json:"rewards"`
	Missions       []LegacyPassMission `json:"missions"`
	PassTemplates  []uint32            `json:"pass_templates"`
	WeeklyEarnedXP uint32              `json:"weekly_earned_xp,omitempty"`
	Control        LegacyPassControl   `json:"control"`
}

type LegacyHalloweenDrop struct {
	Dungeon  uint32 `json:"dungeon"`
	Template uint32 `json:"template"`
	Amount   uint32 `json:"amount"`
}

type LegacyHalloweenShop struct {
	ID    uint32                    `json:"id"`
	NPC   uint32                    `json:"npc"`
	Coin  uint32                    `json:"coin"`
	Items []LegacyHalloweenShopItem `json:"items"`
}

type LegacyHalloweenShopItem struct {
	Template uint32 `json:"template"`
	Cost     uint32 `json:"cost"`
	Limit    uint32 `json:"limit,omitempty"`
	Period   string `json:"period,omitempty"`
	Scope    string `json:"scope,omitempty"`
}

const LegacyHalloweenWispTemplate uint32 = 109015621

func ReadLegacyHalloweenWisp(a *pvf.Archive) (ScriptRecord, error) {
	const mobPath = "monster/newmonsters/event/2022_halloween/dokkaebifire/dokkaebifire.mob"
	list, err := ReadScript(a, "list/monster.lst")
	if err != nil {
		return ScriptRecord{}, err
	}
	rows, err := ParseIndex(list.Cells)
	if err != nil {
		return ScriptRecord{}, err
	}
	for _, r := range rows {
		if r.ID != LegacyHalloweenWispTemplate {
			continue
		}
		src, err := ReadScript(a, r.Path)
		if err != nil {
			return ScriptRecord{}, err
		}
		if src.Path != mobPath {
			break
		}
		return src, nil
	}
	return ScriptRecord{}, fmt.Errorf("missing Halloween wisp identity")
}

// ReadLegacyHalloweenShop reconstructs the original visible exchange without
// enabling it in the generic NPC shop path. Only this shop's source items
// are included, and both cost and account limit come from the original STK.
func ReadLegacyHalloweenShop(a *pvf.Archive) (LegacyHalloweenShop, []ScriptRecord, error) {
	r := LegacyHalloweenShop{ID: 100000710, NPC: 100001806, Coin: 10337987}
	src, err := ReadScript(a, "itemshop/100000710.shp")
	if err != nil {
		return r, nil, err
	}
	assets := []ScriptRecord{src}
	oneID := func(tag string, want uint32) bool {
		rows, err := legacyRows(src.Cells, tag, 1)
		if err != nil || len(rows) != 1 {
			return false
		}
		row, err := legacyInts(rows[0])
		return err == nil && row[0] == want
	}
	if !oneID("NPC", r.NPC) || !oneID("show inventory item on itemshop", r.Coin) {
		return r, nil, fmt.Errorf("Halloween exchange NPC/currency source mismatch")
	}
	list, err := legacyRows(src.Cells, "item list", 10)
	if err != nil || len(list) != 1 {
		return r, nil, fmt.Errorf("invalid Halloween shop list: %v", err)
	}
	ids, err := legacyInts(list[0])
	if err != nil {
		return r, nil, err
	}
	seen := map[uint32]bool{}
	for _, id := range ids {
		if id < 10338088 || id > 10338097 || seen[id] {
			return r, nil, fmt.Errorf("unexpected Halloween shop item %d", id)
		}
		seen[id] = true
		stk, err := ReadScript(a, fmt.Sprintf("stackable/10338001/%d.stk", id))
		if err != nil {
			return r, nil, err
		}
		cost, err := legacyRows(stk.Cells, "need material", 2)
		if err != nil || len(cost) != 1 {
			return r, nil, fmt.Errorf("invalid Halloween shop cost for %d: %v", id, err)
		}
		units, err := legacyInts(cost[0])
		if err != nil || units[0] != r.Coin || units[1] == 0 {
			return r, nil, fmt.Errorf("invalid Halloween shop currency for %d", id)
		}
		item := LegacyHalloweenShopItem{Template: id, Cost: units[1]}
		for i, cell := range stk.Cells {
			if cell.Type != 3 || cell.Text != "[purchase limit]" {
				continue
			}
			if item.Limit != 0 || i+4 >= len(stk.Cells) || stk.Cells[i+4].Type != 3 || stk.Cells[i+4].Text != "[/purchase limit]" {
				return r, nil, fmt.Errorf("invalid Halloween shop limit for %d", id)
			}
			item.Scope, item.Period = legacyText(stk.Cells[i+1]), legacyText(stk.Cells[i+2])
			n, err := legacyInts(stk.Cells[i+3 : i+4])
			if err != nil || n[0] == 0 || item.Scope != "account" ||
				(item.Period != "weekly" && item.Period != "accumulate") {
				return r, nil, fmt.Errorf("unsupported Halloween shop limit for %d", id)
			}
			item.Limit = n[0]
		}
		if (id == 10338088) != (item.Limit == 0) {
			return r, nil, fmt.Errorf("unexpected Halloween shop limit presence for %d", id)
		}
		r.Items = append(r.Items, item)
		assets = append(assets, stk)
	}
	return r, assets, nil
}

func legacyRows(c []pvf.Token, tag string, width int) ([][]pvf.Token, error) {
	for i, t := range c {
		if t.Type != 3 || t.Text != "["+tag+"]" {
			continue
		}
		j := i + 1
		for j < len(c) && c[j].Type != 3 {
			j++
		}
		n := j - i - 1
		if n == 0 || n%width != 0 {
			return nil, fmt.Errorf("invalid legacy [%s] width=%d cells=%d", tag, width, n)
		}
		rows := make([][]pvf.Token, 0, n/width)
		for k := i + 1; k < j; k += width {
			rows = append(rows, c[k:k+width])
		}
		return rows, nil
	}
	return nil, fmt.Errorf("missing legacy tag [%s]", tag)
}

func legacyInts(c []pvf.Token) ([]uint32, error) {
	out := make([]uint32, len(c))
	for i, t := range c {
		if t.Type != 0 || t.Value < 0 {
			return nil, fmt.Errorf("expected unsigned integer in legacy row at %d", i)
		}
		out[i] = uint32(t.Value)
	}
	return out, nil
}

func legacyText(t pvf.Token) string {
	switch t.Type {
	case 6:
		return t.Text
	case 8:
		return t.Reference
	default:
		return ""
	}
}

func ParseLegacyPass(id uint16, source ScriptRecord) (r LegacyPassRules, err error) {
	r.Event = id
	type missionSpec struct {
		tag         string
		width, kind int
	}
	var groups []missionSpec
	switch id {
	case 516:
		groups = append(groups,
			missionSpec{"normal alter mission", 4, 1},
			missionSpec{"normal mission", 4, 1},
			missionSpec{AradRoyalMissionGroup, 4, 1},
		)
		row, err := legacyRows(source.Cells, "weekly gainable exp", 1)
		if err != nil || len(row) != 1 {
			return r, fmt.Errorf("invalid Arad Pass weekly gainable exp: %v", err)
		}
		n, err := legacyInts(row[0])
		if err != nil || n[0] == 0 {
			return r, fmt.Errorf("invalid Arad Pass weekly XP cap")
		}
		r.WeeklyEarnedXP = n[0]
	case 802:
		groups = append(groups,
			missionSpec{"daily random mission", 4, 1},
			missionSpec{"daily alter mission", 5, 1},
			missionSpec{"weekly fixed mission", 5, 1},
			missionSpec{"weekly random mission", 5, 1},
			missionSpec{"weekly alter mission", 6, 1},
			missionSpec{NewCharacterPassSeasonGroup, 6, 2},
		)
	default:
		return r, fmt.Errorf("unsupported legacy pass event %d", id)
	}
	r.Control, err = parseLegacyPassControl(id, source.Cells)
	if err != nil {
		return r, err
	}

	levelRows, err := legacyRows(source.Cells, "pass level info", 2)
	if err != nil {
		return r, err
	}
	for i, row := range levelRows {
		n, err := legacyInts(row)
		if err != nil || n[0] != uint32(i+1) || (i == 0 && n[1] != 0) ||
			(i > 0 && n[1] <= r.Levels[i-1].XP) {
			return r, fmt.Errorf("invalid event %d pass level row %d", id, i)
		}
		r.Levels = append(r.Levels, LegacyPassLevel{n[0], n[1]})
	}
	rewards, err := legacyRows(source.Cells, "reward table", 7)
	if err != nil {
		return r, err
	}
	seen := map[[2]uint32]bool{}
	for i, row := range rewards {
		n, err := legacyInts(row[:5])
		title, message := legacyText(row[5]), legacyText(row[6])
		if err != nil || n[0] > 2 || (id == 802 && n[0] > 1) || n[1] == 0 ||
			n[2] == 0 || n[3] == 0 || n[4] == 0 || n[4] > uint32(len(r.Levels)) ||
			title == "" || message == "" {
			return r, fmt.Errorf("invalid event %d pass reward row %d", id, i)
		}
		key := [2]uint32{n[0], n[1]}
		if seen[key] {
			return r, fmt.Errorf("duplicate event %d reward slot %v", id, key)
		}
		seen[key] = true
		r.Rewards = append(r.Rewards, LegacyPassReward{n[0], n[1], n[2], n[3], n[4], title, message})
	}
	permitRows, err := legacyRows(source.Cells, "pass item index", 3)
	if err != nil || len(permitRows) != 1 {
		return r, fmt.Errorf("invalid event %d pass items: %v", id, err)
	}
	r.PassTemplates, err = legacyInts(permitRows[0])
	if err != nil {
		return r, err
	}
	for _, group := range groups {
		rows, err := legacyRows(source.Cells, group.tag, group.width)
		if err != nil {
			return r, err
		}
		groupIDs := map[uint32]bool{}
		for i, row := range rows {
			n, err := legacyInts(append(append([]pvf.Token(nil), row[:group.kind]...), row[group.kind+1:]...))
			kind := legacyText(row[group.kind])
			if err != nil || n[0] == 0 || kind == "" || groupIDs[n[0]] || n[group.kind] == 0 {
				return r, fmt.Errorf("invalid [%s] mission row %d", group.tag, i)
			}
			groupIDs[n[0]] = true
			var other []uint32
			if group.kind > 1 {
				other = append(other, n[1:group.kind]...)
			}
			xp := n[group.kind+1]
			if id == 802 && group.tag == NewCharacterPassSeasonGroup {
				// This row ends in action operands, not EXP. For example,
				// row 22 is "DungeonClear_Index", count 3, dungeon 100000002;
				// row 23 is NPC 100000302, menu 43. Keep the native link
				// column and both operands, including explicit zero values.
				xp = 0
				other = append(other, n[group.kind+1:]...)
			} else {
				other = append(other, n[group.kind+2:]...)
			}
			r.Missions = append(r.Missions, LegacyPassMission{group.tag, n[0], kind, n[group.kind], xp, other})
		}
	}
	return r, nil
}

// ParseLegacyEventDungeons extracts the exact source dungeon lists, not all
// dungeons with a similar numeric ID. 513 contains two era groups; 651 is flat.
func ParseLegacyEventDungeons(id uint16, source ScriptRecord) ([]uint32, error) {
	seen := map[uint32]bool{}
	tag, tuple := "list", 2
	if id == 651 {
		tag, tuple = "dungeon index", 1
	} else if id != 513 {
		return nil, fmt.Errorf("unsupported legacy dungeon event %d", id)
	}
	inside := id == 651
	for i, t := range source.Cells {
		if t.Type != 3 {
			continue
		}
		switch t.Text {
		case "[dungeon]":
			inside = true
		case "[/dungeon]":
			inside = false
		case "[" + tag + "]":
			if !inside {
				continue
			}
			j := i + 1
			for j < len(source.Cells) && source.Cells[j].Type != 3 {
				j++
			}
			if j == i+1 || (j-i-1)%tuple != 0 {
				return nil, fmt.Errorf("invalid event %d dungeon tuple", id)
			}
			for k := i + 1; k < j; k += tuple {
				entry := source.Cells[k]
				if entry.Type != 0 || entry.Value <= 0 {
					return nil, fmt.Errorf("invalid event %d dungeon ID", id)
				}
				seen[uint32(entry.Value)] = true
			}
		}
	}
	if len(seen) == 0 {
		return nil, fmt.Errorf("event %d has no dungeon IDs", id)
	}
	ids := make([]uint32, 0, len(seen))
	for key := range seen {
		ids = append(ids, key)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}

func ParseLegacyHalloweenDrops(source ScriptRecord, dungeons []uint32) ([]LegacyHalloweenDrop, error) {
	allowed := map[uint32]bool{}
	for _, id := range dungeons {
		allowed[id] = true
	}
	var drops []LegacyHalloweenDrop
	var dungeon uint32
	seen := map[[2]uint32]bool{}
	for i, t := range source.Cells {
		if t.Type != 3 {
			continue
		}
		switch t.Text {
		case "[drop info]":
			if i+1 >= len(source.Cells) {
				return nil, fmt.Errorf("missing Halloween drop map")
			}
			n, err := legacyInts(source.Cells[i+1 : i+2])
			if err != nil || !allowed[n[0]] {
				return nil, fmt.Errorf("invalid Halloween drop map")
			}
			dungeon = n[0]
		case "[/drop info]":
			dungeon = 0
		case "[drop item]":
			j := i + 1
			for j < len(source.Cells) && source.Cells[j].Type != 3 {
				j++
			}
			if dungeon == 0 || j == i+1 || (j-i-1)%2 != 0 {
				return nil, fmt.Errorf("invalid Halloween drop item scope")
			}
			for k := i + 1; k < j; k += 2 {
				n, err := legacyInts(source.Cells[k : k+2])
				if err != nil || n[0] == 0 || n[1] == 0 {
					return nil, fmt.Errorf("invalid Halloween drop item")
				}
				key := [2]uint32{dungeon, n[0]}
				if seen[key] {
					return nil, fmt.Errorf("duplicate Halloween drop item %v", key)
				}
				seen[key] = true
				drops = append(drops, LegacyHalloweenDrop{dungeon, n[0], n[1]})
			}
		}
	}
	if len(drops) == 0 {
		return nil, fmt.Errorf("no Halloween drops")
	}
	return drops, nil
}
