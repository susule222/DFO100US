package catalog

import (
	"fmt"
	"sort"

	"dfolan/internal/catalog/pvf"
)

type LegacySpacetimeRules struct {
	Tickets      [2]uint32                 `json:"tickets"`
	Charge       uint32                    `json:"charge_per_clear"`
	MaxEnergy    uint32                    `json:"max_energy"`
	UpgradeCost  uint32                    `json:"upgrade_energy"`
	InitialHour  uint32                    `json:"initial_hour"`
	MaxStory     uint32                    `json:"max_story"`
	MarkGroup    uint32                    `json:"marking_group"`
	BossDropRate uint32                    `json:"boss_drop_rate"`
	BindCount    uint32                    `json:"bind_count"`
	BindDrops    uint32                    `json:"bind_drop_count"`
	StoryLimits  [3]uint32                 `json:"story_limits"`
	Story        []LegacySpacetimeStory    `json:"story"`
	Routes       []LegacySpacetimeRoute    `json:"routes"`
	DropProfiles []LegacySpacetimeDropRule `json:"drop_profiles"`
	DropPools    []LegacySpacetimePool     `json:"drop_pools"`
}

type LegacySpacetimeRoute struct {
	ID   uint32 `json:"id"`
	Band string `json:"band"`
	Era  uint8  `json:"era"`
}

type LegacySpacetimeStory struct {
	Hour    uint32 `json:"hour"`
	Dungeon uint32 `json:"dungeon"`
	Label   string `json:"label"`
}

type LegacySpacetimeDropRule struct {
	Band    string       `json:"band"`
	Weights [4]uint32    `json:"weights"`
	Indices [3][4]uint32 `json:"indices"`
}

type LegacySpacetimePool struct {
	Index  uint32                     `json:"index"`
	Items  []uint32                   `json:"items,omitempty"`
	Extras []LegacySpacetimePoolExtra `json:"weighted_items,omitempty"`
}

type LegacySpacetimePoolExtra struct {
	Template uint32 `json:"template"`
	Amount   uint32 `json:"amount"`
	Weight   uint32 `json:"weight"`
}

const (
	LegacySpacetimeIntroQuestPath        = "live/event/kor/2022/0113_spacetime/quest/20220113_spacetime_00.qst"
	LegacySpacetimeFinalQuestPath        = "live/event/kor/2022/0113_spacetime/quest/20220113_spacetime_01.qst"
	SpacetimeIntroQuestID         uint16 = 12601
	SpacetimeFinalQuestID         uint16 = 12602
	SpacetimeTravelerNPC          uint32 = 100001529
	SpacetimeFinalDungeon         uint32 = 100003040
	SpacetimeFinalReward          uint32 = 50081862
	SpacetimeFinalStoryStep       uint32 = 9
	SpacetimeFinalAura            uint32 = 101590632
	SpacetimeFinalRewardPath             = "stackable/50081001/50081862.stk"
	SpacetimeFinalAuraPath               = "equipment/character/swordman/avatar/aura/101590632.equ"
	SpacetimeTicketBound          uint32 = 50081861
	SpacetimeTicketAccount        uint32 = 50081863
)

func SpacetimeTicketScript(id uint32) string {
	switch id {
	case SpacetimeTicketBound, SpacetimeTicketAccount:
		return fmt.Sprintf("stackable/50081001/%d.stk", id)
	}
	return ""
}

// Both tickets live in the character material bag. [account] governs
// transferability, not the separate native account material container.
func ParseLegacySpacetimeTicket(id uint32, s ScriptRecord) (LootItem, error) {
	want := SpacetimeTicketScript(id)
	if want == "" || s.Path != want || len(s.SHA256) != 64 {
		return LootItem{}, fmt.Errorf("invalid Spacetime ticket identity")
	}
	kind, e1 := miniGameCells(s.Cells, "stackable type", 2)
	attach, e2 := miniGameCells(s.Cells, "attach type", 1)
	category, e3 := miniGameCells(s.Cells, "item category", 1)
	binding := "[trade]" // shipped 50081861 is explicitly described as untradable
	if id == SpacetimeTicketAccount {
		binding = "[account]"
	}
	_, accountSpace := lootInt(s.Cells, "[stack in account inventory]")
	limit, _ := lootInt(s.Cells, "[stack limit]")
	if e1 != nil || e2 != nil || e3 != nil || legacyText(kind[0]) != "[material]" || kind[1].Type != 0 || kind[1].Value != 0 ||
		legacyText(attach[0]) != binding || legacyText(category[0]) != "event" || accountSpace || limit < 0 {
		return LootItem{}, fmt.Errorf("invalid Spacetime ticket metadata")
	}
	return LootItem{ID: id, Kind: "stackable", StackableType: "[material]", StackLimit: uint32(limit), Script: s, RewardOnly: true}, nil
}

// LegacySpacetimeFinalChain records source evidence only. It does not add
// the unindexed native quests to the normal quest service or grant the prize.
type LegacySpacetimeFinalChain struct {
	Intro, Final     uint16
	NPC, Dungeon     uint32
	Reward, Quantity uint32
	AccountShared    bool
	StringKeys       [8]string
}

// LegacySpacetimePrize preserves the frozen script facts instead of
// assuming that the character's bound aura is identical to the raw EQU.
type LegacySpacetimePrize struct {
	Box                 uint32
	Contents            uint32
	BoxAttach           string
	ContentsAttach      string
	AuraEffect          [2]string
	BoxAsset, AuraAsset ScriptRecord
}

func ParseLegacySpacetimePrize(box, aura ScriptRecord) (LegacySpacetimePrize, error) {
	if box.Path != SpacetimeFinalRewardPath || aura.Path != SpacetimeFinalAuraPath || len(box.SHA256) != 64 || len(aura.SHA256) != 64 {
		return LegacySpacetimePrize{}, fmt.Errorf("invalid Spacetime reward identities")
	}
	boxType, bErr := miniGameCells(box.Cells, "stackable type", 2)
	auraType, aErr := miniGameCells(aura.Cells, "equipment type", 2)
	if bErr != nil || aErr != nil || legacyText(boxType[0]) != "[booster selection]" || boxType[1].Type != 0 || boxType[1].Value != 0 ||
		legacyText(auraType[0]) != "[aurora avatar]" || auraType[1].Type != 0 || auraType[1].Value != 0 {
		return LegacySpacetimePrize{}, fmt.Errorf("unexpected finale reward types")
	}
	category := spacetimeSection(box.Cells, "booster select category")
	if len(category) != 6 || category[0].Type != 0 || category[0].Value != 0 || category[1].Type != 0 || category[1].Value != 0 ||
		category[2].Type != 3 || category[2].Text != "[etc]" || category[5].Type != 3 || category[5].Text != "[/etc]" {
		return LegacySpacetimePrize{}, fmt.Errorf("unexpected finale box category")
	}
	contents, err := legacyInts(category[3:5])
	if err != nil || contents[0] != SpacetimeFinalAura || contents[1] != 1 {
		return LegacySpacetimePrize{}, fmt.Errorf("unexpected finale box contents")
	}
	boxAttach, e1 := miniGameCells(box.Cells, "attach type", 1)
	auraAttach, e2 := miniGameCells(aura.Cells, "attach type", 1)
	if e1 != nil || e2 != nil || legacyText(boxAttach[0]) != "[account]" || legacyText(auraAttach[0]) != "[trade]" {
		return LegacySpacetimePrize{}, fmt.Errorf("unexpected Spacetime reward binding metadata")
	}
	effects, err := legacyRows(aura.Cells, "aurora graphic effects", 2)
	if err != nil || len(effects) != 2 || effects[0][0].Value != 0 || effects[1][0].Value != 1 {
		return LegacySpacetimePrize{}, fmt.Errorf("invalid Spacetime aura effect order")
	}
	p := LegacySpacetimePrize{Box: SpacetimeFinalReward, Contents: SpacetimeFinalAura, BoxAttach: legacyText(boxAttach[0]), ContentsAttach: legacyText(auraAttach[0]), BoxAsset: box, AuraAsset: aura}
	for i, e := range effects {
		p.AuraEffect[i] = legacyText(e[1])
		want := [2]string{"Live/Event/Kor/2022/0113_Spacetime/Effect/SpaceTimeBack_00.ani", "Live/Event/Kor/2022/0113_Spacetime/Effect/SpaceTimeFront_00.ani"}[i]
		if e[0].Type != 0 || p.AuraEffect[i] != want {
			return LegacySpacetimePrize{}, fmt.Errorf("invalid Spacetime aura effect dependency")
		}
	}
	return p, nil
}

// 0x14042192E checks active ID 0x313a (12602) for hour 12 before
// selecting the story dungeon. The source relationship in these two QSTs
// independently binds that ID to the route, NPC, and final reward.
func ParseLegacySpacetimeFinalChain(intro, final ScriptRecord) (LegacySpacetimeFinalChain, error) {
	r := LegacySpacetimeFinalChain{Intro: SpacetimeIntroQuestID, Final: SpacetimeFinalQuestID, NPC: SpacetimeTravelerNPC,
		Dungeon: SpacetimeFinalDungeon, Reward: SpacetimeFinalReward, Quantity: 1, AccountShared: true}
	for i, s := range []ScriptRecord{intro, final} {
		if s.Path != [2]string{LegacySpacetimeIntroQuestPath, LegacySpacetimeFinalQuestPath}[i] || len(s.SHA256) != 64 {
			return LegacySpacetimeFinalChain{}, fmt.Errorf("invalid spacetime native quest identity")
		}
		required := map[string]int32{"npc index": int32(r.NPC), "synchronization account quest": 1, "show quest on event": 513, "event": 1}
		if i == 0 {
			required["relation quest"] = int32(r.Final)
		} else {
			required["pre required quest"] = int32(r.Intro)
		}
		for tag, want := range required {
			rows, err := legacyRows(s.Cells, tag, 1)
			if err != nil || len(rows) != 1 || rows[0][0].Type != 0 || rows[0][0].Value != want {
				return LegacySpacetimeFinalChain{}, fmt.Errorf("invalid spacetime quest [%s]", tag)
			}
		}
		kind := [2]string{"[meet npc]", "[clear a dungeon]"}[i]
		rows, err := legacyRows(s.Cells, "type", 1)
		if err != nil || len(rows) != 1 || legacyText(rows[0][0]) != kind {
			return LegacySpacetimeFinalChain{}, fmt.Errorf("invalid spacetime native quest objective")
		}
		data := [][]int32{{int32(r.NPC)}, {int32(r.Dungeon), -1}}[i]
		rows, err = legacyRows(s.Cells, "int data", len(data))
		if err != nil || len(rows) != 1 {
			return LegacySpacetimeFinalChain{}, fmt.Errorf("invalid spacetime quest data")
		}
		for j, cell := range rows[0] {
			if cell.Type != 0 || cell.Value != data[j] {
				return LegacySpacetimeFinalChain{}, fmt.Errorf("invalid spacetime quest target")
			}
		}
		if i == 1 {
			rows, err = legacyRows(s.Cells, "reward int data", 2)
			if err != nil || len(rows) != 1 || rows[0][0].Type != 0 || rows[0][1].Type != 0 || rows[0][0].Value != int32(r.Reward) || rows[0][1].Value != int32(r.Quantity) {
				return LegacySpacetimeFinalChain{}, fmt.Errorf("invalid spacetime final quest reward")
			}
		}
		for j, fields := range [][2]string{{"name", ""}, {"condition message", "Condition_"}, {"depend message", "Message_"}, {"solve message", "Solve_"}} {
			key := fmt.Sprintf("20220113_Spacetime_%s%02d", fields[1], i*2)
			rows, err = legacyRows(s.Cells, fields[0], 1)
			if err != nil || len(rows) != 1 || rows[0][0].Type != 8 || rows[0][0].Reference != "<28::"+key+">" {
				return LegacySpacetimeFinalChain{}, fmt.Errorf("invalid spacetime quest display reference [%s]", fields[0])
			}
			r.StringKeys[i*4+j] = key
		}
	}
	return r, nil
}

func spacetimeSection(c []pvf.Token, name string) []pvf.Token {
	start := -1
	for i, t := range c {
		if t.Type != 3 {
			continue
		}
		if t.Text == "["+name+"]" {
			if start >= 0 {
				return nil
			}
			start = i
		} else if t.Text == "[/"+name+"]" && start >= 0 {
			return c[start+1 : i]
		}
	}
	return nil
}

func spacetimeEra(s string) (uint8, bool) {
	switch s {
	case "prev":
		return 0, true
	case "now":
		return 1, true
	case "future":
		return 2, true
	}
	return 0, false
}

// Native split at 0x140421870, with 12 in the current era.
func SpacetimeEraAtHour(hour uint32) (uint8, bool) {
	switch {
	case hour >= 2 && hour <= 5:
		return 2, true
	case hour >= 6 && hour <= 9:
		return 0, true
	case hour >= 1 && hour <= 12:
		return 1, true
	}
	return 0, false
}

func spacetimeInfos(c []pvf.Token) (map[string][]pvf.Token, error) {
	out := map[string][]pvf.Token{}
	for len(c) != 0 {
		block := spacetimeSection(c, "info")
		if c[0].Text != "[info]" || len(block) == 0 {
			return nil, fmt.Errorf("invalid spacetime [info] section")
		}
		rows, err := legacyRows(block, "type", 1)
		if err != nil || len(rows) != 1 {
			return nil, fmt.Errorf("missing spacetime mode")
		}
		mode := legacyText(rows[0][0])
		if (mode != "normal" && mode != "upgrade") || out[mode] != nil {
			return nil, fmt.Errorf("invalid spacetime mode %q", mode)
		}
		out[mode] = block
		c = c[len(block)+2:]
	}
	if len(out) != 2 {
		return nil, fmt.Errorf("missing spacetime mode")
	}
	return out, nil
}

func ParseLegacySpacetime(src ScriptRecord) (LegacySpacetimeRules, error) {
	var r LegacySpacetimeRules
	for _, field := range []struct {
		tag string
		dst *uint32
	}{
		{"clear dungeon charge energy", &r.Charge}, {"max energy", &r.MaxEnergy},
		{"need upgrade dungeon energy", &r.UpgradeCost}, {"basic hour hand", &r.InitialHour},
		{"max story step", &r.MaxStory}, {"marking group id", &r.MarkGroup},
		{"boss drop rate", &r.BossDropRate}, {"bind count", &r.BindCount}, {"bind drop count", &r.BindDrops},
	} {
		rows, err := legacyRows(src.Cells, field.tag, 1)
		if err != nil || len(rows) != 1 {
			return r, fmt.Errorf("invalid spacetime [%s]", field.tag)
		}
		n, err := legacyInts(rows[0])
		if err != nil || n[0] == 0 {
			return r, fmt.Errorf("invalid spacetime [%s] value", field.tag)
		}
		*field.dst = n[0]
	}
	if _, ok := SpacetimeEraAtHour(r.InitialHour); !ok || r.MaxEnergy > 255 || r.Charge > r.MaxEnergy ||
		r.UpgradeCost > r.MaxEnergy || r.MaxStory > 255 || r.BossDropRate > 1_000_000 || r.BindDrops > r.BindCount {
		return r, fmt.Errorf("spacetime scalar outside source domain")
	}
	rows, err := legacyRows(src.Cells, "enter ticket", 2)
	if err != nil || len(rows) != 1 {
		return r, fmt.Errorf("invalid spacetime ticket pair")
	}
	n, err := legacyInts(rows[0])
	if err != nil || n[0] == 0 || n[1] == 0 || n[0] == n[1] {
		return r, fmt.Errorf("invalid spacetime tickets")
	}
	copy(r.Tickets[:], n)
	rows, err = legacyRows(src.Cells, "limit story step", 2)
	if err != nil || len(rows) != len(r.StoryLimits) {
		return r, fmt.Errorf("invalid spacetime story limits")
	}
	var prev uint32
	for i, row := range rows {
		n, err := legacyInts(row)
		if err != nil || n[0] != uint32(i+1) || n[1] <= prev {
			return r, fmt.Errorf("invalid spacetime story limit %d", i)
		}
		r.StoryLimits[i], prev = n[1], n[1]
	}
	if prev != r.MaxStory {
		return r, fmt.Errorf("spacetime final limit disagrees with story length")
	}
	modes, err := spacetimeInfos(spacetimeSection(src.Cells, "dungeon"))
	if err != nil {
		return r, err
	}
	byID := map[uint32]LegacySpacetimeRoute{}
	for _, band := range []string{"normal", "upgrade"} {
		rows, err := legacyRows(modes[band], "list", 2)
		if err != nil {
			return r, err
		}
		for _, row := range rows {
			id, err := legacyInts(row[:1])
			era, ok := spacetimeEra(legacyText(row[1]))
			if err != nil || id[0] == 0 || !ok || byID[id[0]].ID != 0 {
				return r, fmt.Errorf("invalid or duplicate spacetime route")
			}
			q := LegacySpacetimeRoute{ID: id[0], Band: band, Era: era}
			r.Routes, byID[q.ID] = append(r.Routes, q), q
		}
	}
	sort.Slice(r.Routes, func(i, j int) bool { return r.Routes[i].ID < r.Routes[j].ID })
	rows, err = legacyRows(src.Cells, "story select timeline", 3)
	if err != nil || uint32(len(rows)) != r.MaxStory {
		return r, fmt.Errorf("wrong length of spacetime story sequence")
	}
	seen := map[uint32]bool{}
	for _, row := range rows {
		n, err := legacyInts(row[:2])
		label := legacyText(row[2])
		if err != nil || row[2].Type != 8 || label == "" {
			return r, fmt.Errorf("invalid spacetime story label/route")
		}
		era, ok := SpacetimeEraAtHour(n[0])
		q := byID[n[1]]
		if !ok || q.Band != "upgrade" || q.Era != era || seen[n[1]] {
			return r, fmt.Errorf("spacetime story route %d disagrees with native clock", n[1])
		}
		seen[n[1]] = true
		r.Story = append(r.Story, LegacySpacetimeStory{Hour: n[0], Dungeon: n[1], Label: label})
	}
	modes, err = spacetimeInfos(spacetimeSection(src.Cells, "drop info"))
	if err != nil {
		return r, err
	}
	for _, band := range []string{"normal", "upgrade"} {
		d := LegacySpacetimeDropRule{Band: band}
		weights, err := legacyRows(modes[band], "drop list", 2)
		if err != nil || len(weights) != 4 {
			return r, fmt.Errorf("invalid spacetime rarity weights")
		}
		var total uint64
		for i, label := range []string{"normal", "epic", "mythogogy", "etc"} {
			n, err := legacyInts(weights[i][:1])
			if err != nil || legacyText(weights[i][1]) != label {
				return r, fmt.Errorf("invalid spacetime rarity row %d", i)
			}
			d.Weights[i], total = n[0], total+uint64(n[0])
		}
		if total != 1_000_000 {
			return r, fmt.Errorf("spacetime rarity weights not normalized")
		}
		idx, err := legacyRows(modes[band], "drop index", 5)
		if err != nil || len(idx) != 3 {
			return r, fmt.Errorf("invalid spacetime drop indices")
		}
		for i, row := range idx {
			era, ok := spacetimeEra(legacyText(row[0]))
			n, err := legacyInts(row[1:])
			if !ok || era != uint8(i) || err != nil || n[0] != 0 || n[1] != uint32(i+1) || n[2] != 4 || n[3] != 5 {
				return r, fmt.Errorf("invalid spacetime drop pool row %d", i)
			}
			copy(d.Indices[i][:], n)
		}
		r.DropProfiles = append(r.DropProfiles, d)
	}
	pools := spacetimeSection(src.Cells, "drop item info")
	for len(pools) > 0 {
		block := spacetimeSection(pools, "drop info")
		if pools[0].Text != "[drop info]" || len(block) == 0 {
			return r, fmt.Errorf("invalid spacetime reward pool boundary")
		}
		index, err := legacyRows(block, "index", 1)
		if err != nil || len(index) != 1 {
			return r, fmt.Errorf("invalid spacetime reward pool identity")
		}
		n, err := legacyInts(index[0])
		if err != nil || n[0] != uint32(len(r.DropPools)+1) || n[0] > 5 {
			return r, fmt.Errorf("unexpected spacetime reward pool order")
		}
		p := LegacySpacetimePool{Index: n[0]}
		weighted := n[0] == 5
		width := 1
		if weighted {
			width = 3
		}
		items, err := legacyRows(block, "item list", width)
		if err != nil {
			return r, err
		}
		for _, item := range items {
			x, err := legacyInts(item)
			if err != nil || x[0] == 0 {
				return r, fmt.Errorf("invalid spacetime reward template")
			}
			if weighted {
				if x[1] == 0 || x[2] == 0 || x[2] > 1_000_000 {
					return r, fmt.Errorf("invalid spacetime weighted reward")
				}
				p.Extras = append(p.Extras, LegacySpacetimePoolExtra{Template: x[0], Amount: x[1], Weight: x[2]})
			} else {
				p.Items = append(p.Items, x[0])
			}
		}
		r.DropPools = append(r.DropPools, p)
		pools = pools[len(block)+2:]
	}
	if len(r.DropPools) != 5 {
		return r, fmt.Errorf("missing spacetime reward pools 1..5")
	}
	return r, nil
}
