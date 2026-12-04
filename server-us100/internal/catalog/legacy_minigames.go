package catalog

import (
	"fmt"
	"path"
	"strings"

	"dfolan/internal/catalog/pvf"
)

// The counters in the EVT are named as in the source. Their being imported
// does not authorize a client report to claim any reward.
type LegacyLotusMode struct {
	Daily, Proper, Max, Characters      uint32
	Questions, NPCMax, MoveMS, ChoiceMS uint32
}

type LegacyLotusReward struct {
	Template, Amount uint32
	Title, Message   string
}

type LegacyLotusRules struct {
	Normal, Infinite LegacyLotusMode
	NormalRewards    []LegacyLotusReward
}

const PixelFatiguePotionTemplate uint32 = 10325600

// ValidateLegacyLotusFinalBox checks the two independent source groups. Each
// has one entry and its first word is pick-count, not a total item quantity.
func ValidateLegacyLotusFinalBox(s ScriptRecord) error {
	blocks, err := miniGameBlocks(spacetimeSection(s.Cells, "booster info"), "etc")
	if err != nil || len(blocks) != 2 {
		return fmt.Errorf("Lotus final box requires two source booster groups")
	}
	for i, id := range []uint32{10325969, PixelFatiguePotionTemplate} {
		x, e := legacyInts(blocks[i])
		if e != nil || len(x) != 4 || x[0] != 1 || x[1] != id || x[2] != 1000 || x[3] != 1 {
			return fmt.Errorf("invalid Lotus final box group %d", i)
		}
	}
	return nil
}

func ParsePixelFatiguePotion(s ScriptRecord) (LootItem, uint16, error) {
	path := fmt.Sprintf("stackable/10325001/%d.stk", PixelFatiguePotionTemplate)
	if s.Path != path || len(s.SHA256) != 64 {
		return LootItem{}, 0, fmt.Errorf("Pixel FP potion source does not match")
	}
	def := sectionCells(s.Cells, "[stackable type]")
	act := sectionCells(s.Cells, "[action type]")
	place := sectionCells(s.Cells, "[action usable place]")
	limit, _ := lootInt(s.Cells, "[stack limit]")
	packet, _ := lootInt(s.Cells, "[use action packet]")
	if len(def) != 2 || legacyText(def[0]) != "[expert town potion]" || len(act) != 2 || legacyText(act[0]) != "[legend of bits event add fatigue]" ||
		act[1].Type != 0 || act[1].Value != 156 || len(place) != 1 || legacyText(place[0]) != "[village]" || limit != 1000 || packet != 1 {
		return LootItem{}, 0, fmt.Errorf("invalid Pixel FP potion action data")
	}
	return LootItem{ID: PixelFatiguePotionTemplate, Kind: "stackable", RewardOnly: true, Script: s, StackableType: "[expert town potion]", StackLimit: uint32(limit)}, uint16(act[1].Value), nil
}

// ParseLegacyLotusRewardItem is a reward-only projection, not a global
// random-drop entry. The managed server's ordinary loot list may intentionally
// omit old event items.
func ParseLegacyLotusRewardItem(id uint32, s ScriptRecord) (LootItem, error) {
	want := "[material]"
	if id == 10325974 {
		want = "[booster]"
	} else if id != 10325969 {
		return LootItem{}, fmt.Errorf("unknown Lotus reward identity")
	}
	expected := fmt.Sprintf("stackable/10325001/%d.stk", id)
	if s.Path != expected || len(s.SHA256) != 64 {
		return LootItem{}, fmt.Errorf("Lotus reward %d has wrong source script", id)
	}
	definition := sectionCells(s.Cells, "[stackable type]")
	if len(definition) == 0 || definition[0].Type != 6 || definition[0].Text != want {
		return LootItem{}, fmt.Errorf("Lotus reward %d has wrong inventory type", id)
	}
	limit, _ := lootInt(s.Cells, "[stack limit]")
	account, hasAccount := lootInt(s.Cells, "[stack in account inventory]")
	if limit < 0 || (id == 10325969 && account != 1) || (id == 10325974 && hasAccount) {
		return LootItem{}, fmt.Errorf("Lotus reward %d has invalid stack limit or inventory space", id)
	}
	return LootItem{ID: id, Kind: "stackable", RewardOnly: true, Script: s, StackableType: want, StackLimit: uint32(limit)}, nil
}

type LegacyPixelRules struct {
	DefaultGold, DailyRecovery uint32
	Fatigue                    [3]uint32
	StarterStack               [2]uint32
	StarterSlot, StarterEquip  uint32
	LevelXP                    []uint32
}

// WisdomItemID never denotes a live equipment template. Do not pass it to
// the real character award or inventory services.
type WisdomItemID uint16

type LegacyWisdomItem struct {
	ID                       WisdomItemID
	Name, Rarity, Slot, Icon string
	Set, Frame, DropValue    uint32
	Stats                    [4]int32
}

type LegacyWisdomChannel struct {
	ID, DropAdd uint32
	Name        string
	Types       []string
}

type LegacyWisdomRules struct {
	EnemyHP, InventorySize, MoveMS, AttackMS, PickMS, MinimumClear uint32
	DefaultStats                                                   [4]int32
	Channels                                                       []LegacyWisdomChannel
	Items                                                          []LegacyWisdomItem
	Economy                                                        LegacyWisdomEconomy
	Sets                                                           []LegacyWisdomSet
	FieldDrop                                                      LegacyWisdomFieldDrop
}

func miniGameCells(c []pvf.Token, tag string, width int) ([]pvf.Token, error) {
	rows, err := legacyRows(c, tag, width)
	if err != nil || len(rows) != 1 {
		return nil, fmt.Errorf("invalid minigame field [%s]", tag)
	}
	return rows[0], nil
}

func miniGameNums(c []pvf.Token, tag string, width int) ([]uint32, error) {
	n, err := miniGameCells(c, tag, width)
	if err != nil {
		return nil, err
	}
	return legacyInts(n)
}

func miniGameNum(c []pvf.Token, tag string) (uint32, error) {
	n, err := miniGameNums(c, tag, 1)
	if err != nil {
		return 0, err
	}
	return n[0], nil
}

func miniGameText(c []pvf.Token, tag string) (string, error) {
	row, err := miniGameCells(c, tag, 1)
	if err == nil {
		if s := legacyText(row[0]); s != "" {
			return s, nil
		}
	}
	return "", fmt.Errorf("invalid minigame text [%s]", tag)
}

func miniGameBlocks(c []pvf.Token, tag string) ([][]pvf.Token, error) {
	var out [][]pvf.Token
	var start int = -1
	for i, t := range c {
		if t.Type != 3 {
			continue
		}
		switch t.Text {
		case "[" + tag + "]":
			if start >= 0 {
				return nil, fmt.Errorf("nested [%s]", tag)
			}
			start = i + 1
		case "[/" + tag + "]":
			if start < 0 || i <= start {
				return nil, fmt.Errorf("empty or unpaired [%s]", tag)
			}
			out = append(out, c[start:i])
			start = -1
		}
	}
	if start >= 0 || len(out) == 0 {
		return nil, fmt.Errorf("missing or unterminated [%s]", tag)
	}
	return out, nil
}

func ParseLegacyLotus(s ScriptRecord) (r LegacyLotusRules, err error) {
	modes, err := miniGameBlocks(spacetimeSection(s.Cells, "game info"), "info")
	if err != nil || len(modes) != 2 {
		return r, fmt.Errorf("missing normal or infinite Lotus mode")
	}
	for i, name := range []string{"normal", "infinite"} {
		mode, err := miniGameText(modes[i], "mode")
		if err != nil || mode != name {
			return r, fmt.Errorf("invalid Lotus mode %q", mode)
		}
		var m LegacyLotusMode
		for j, t := range []string{"daily count", "proper count", "max count", "character count", "question count", "npc max count", "move time", "choie time"} {
			cells := modes[i]
			if j < 4 {
				cells, t = s.Cells, name+" mode "+t
			}
			n, err := miniGameNum(cells, t)
			if err != nil || n == 0 || n > 60000 {
				return r, fmt.Errorf("invalid Lotus field [%s]", t)
			}
			*[]*uint32{&m.Daily, &m.Proper, &m.Max, &m.Characters, &m.Questions, &m.NPCMax, &m.MoveMS, &m.ChoiceMS}[j] = n
		}
		if i == 0 {
			r.Normal = m
		} else {
			r.Infinite = m
		}
	}
	rows, err := legacyRows(s.Cells, "normal mode reward", 4)
	if err != nil || uint32(len(rows)) != r.Normal.Questions {
		return r, fmt.Errorf("invalid Lotus normal reward sequence")
	}
	for i, row := range rows {
		n, err := legacyInts(row[:2])
		title, msg := legacyText(row[2]), legacyText(row[3])
		if err != nil || n[0] == 0 || n[1] == 0 || title == "" || msg == "" {
			return r, fmt.Errorf("invalid Lotus reward row %d", i)
		}
		r.NormalRewards = append(r.NormalRewards, LegacyLotusReward{n[0], n[1], title, msg})
	}
	return r, nil
}

func ParseLegacyPixel(s ScriptRecord) (r LegacyPixelRules, err error) {
	if r.DefaultGold, err = miniGameNum(s.Cells, "default gold"); err != nil {
		return r, err
	}
	if r.DailyRecovery, err = miniGameNum(s.Cells, "daily recovery fatigue"); err != nil {
		return r, err
	}
	fp, err := miniGameNums(s.Cells, "fatigue", 3)
	if err != nil || r.DefaultGold == 0 || r.DailyRecovery == 0 || fp[0] == 0 {
		return r, fmt.Errorf("invalid Pixel Warrior bootstrap")
	}
	copy(r.Fatigue[:], fp)
	item, err := miniGameNums(s.Cells, "default item", 2)
	if err != nil || item[0] == 0 || item[1] == 0 {
		return r, fmt.Errorf("invalid Pixel Warrior default item")
	}
	copy(r.StarterStack[:], item)
	equip, err := miniGameNums(s.Cells, "default equip", 2)
	if err != nil || equip[1] != item[0] {
		return r, fmt.Errorf("Pixel Warrior default equip missing its starter stack")
	}
	r.StarterSlot, r.StarterEquip = equip[0], equip[1]
	rows, err := legacyRows(s.Cells, "character level exp", 2)
	if err != nil || len(rows) != 300 {
		return r, fmt.Errorf("invalid Pixel Warrior level table")
	}
	for i, row := range rows {
		n, err := legacyInts(row)
		if err != nil || n[0] != uint32(i+1) || n[1] == 0 || i > 0 && n[1] <= r.LevelXP[i-1] {
			return r, fmt.Errorf("invalid Pixel Warrior level row %d", i+1)
		}
		r.LevelXP = append(r.LevelXP, n[1])
	}
	return r, nil
}

func wisdomStats(c []pvf.Token) (r [4]int32, err error) {
	for i, tag := range []string{"damage", "movement speed", "attack speed", "critical chance"} {
		v, err := miniGameCells(c, tag, 1)
		if err != nil || v[0].Type != 0 || v[0].Value < -1000 || v[0].Value > 1000 {
			return r, fmt.Errorf("invalid Wisdom Simulator stat [%s]", tag)
		}
		r[i] = int32(v[0].Value)
	}
	return r, nil
}

func ParseLegacyWisdom(s, items ScriptRecord) (r LegacyWisdomRules, err error) {
	for i, tag := range []string{"enemy hp", "default inven size", "movement time", "attack interval time", "pick waiting time", "minimum clear time"} {
		n, err := miniGameNum(s.Cells, tag)
		if err != nil || n == 0 {
			return r, fmt.Errorf("invalid Wisdom Simulator scalar [%s]", tag)
		}
		*[]*uint32{&r.EnemyHP, &r.InventorySize, &r.MoveMS, &r.AttackMS, &r.PickMS, &r.MinimumClear}[i] = n
	}
	r.DefaultStats, err = wisdomStats(spacetimeSection(s.Cells, "default character stat"))
	if err != nil {
		return r, err
	}
	r.Sets, r.FieldDrop, err = parseWisdomCombatSources(s.Cells)
	if err != nil {
		return r, err
	}
	sets := make(map[uint32]bool, len(r.Sets))
	for _, set := range r.Sets {
		sets[set.ID] = true
	}
	channels, err := miniGameBlocks(spacetimeSection(s.Cells, "channel infos"), "channel info")
	if err != nil || len(channels) != 4 {
		return r, fmt.Errorf("invalid Wisdom Simulator channels")
	}
	for i, cells := range channels {
		id, e1 := miniGameNum(cells, "index")
		add, e2 := miniGameNum(cells, "drop add value")
		name, e3 := miniGameText(cells, "name")
		if e1 != nil || e2 != nil || e3 != nil || id != uint32(i) {
			return r, fmt.Errorf("invalid Wisdom Simulator channel %d", i)
		}
		channel := LegacyWisdomChannel{ID: id, DropAdd: add, Name: name}
		for _, cell := range spacetimeSection(cells, "drop type") {
			if slot := legacyText(cell); slot != "" {
				channel.Types = append(channel.Types, slot)
			} else {
				return r, fmt.Errorf("invalid Wisdom Simulator channel type %d", i)
			}
		}
		r.Channels = append(r.Channels, channel)
	}
	blocks, err := miniGameBlocks(items.Cells, "item info")
	if err != nil || len(blocks) != 170 {
		return r, fmt.Errorf("invalid Wisdom Simulator item roster")
	}
	seen := map[WisdomItemID]bool{}
	for _, cells := range blocks {
		var item LegacyWisdomItem
		id, err := miniGameNum(cells, "index")
		item.ID = WisdomItemID(id)
		if err != nil || id == 0 || id > 65535 || seen[item.ID] {
			return r, fmt.Errorf("invalid Wisdom Simulator item identity %d", id)
		}
		for j, tag := range []string{"name", "rarity", "equip type", "icon image"} {
			v, err := miniGameText(cells, tag)
			if err != nil {
				return r, err
			}
			*[]*string{&item.Name, &item.Rarity, &item.Slot, &item.Icon}[j] = v
		}
		item.Icon = strings.ToLower(strings.ReplaceAll(item.Icon, "\\", "/"))
		if path.Ext(item.Icon) != ".img" || path.Clean(item.Icon) != item.Icon || !strings.HasPrefix(item.Icon, "item/") ||
			(item.Rarity != "epic" && item.Rarity != "mysthic") {
			return r, fmt.Errorf("invalid Wisdom Simulator asset %d", id)
		}
		for j, tag := range []string{"set idx", "icon image index", "drop value"} {
			v, err := miniGameNum(cells, tag)
			if err != nil {
				return r, err
			}
			*[]*uint32{&item.Set, &item.Frame, &item.DropValue}[j] = v
		}
		item.Stats, err = wisdomStats(spacetimeSection(cells, "stat"))
		if err != nil || item.DropValue == 0 || !sets[item.Set] {
			return r, fmt.Errorf("invalid Wisdom Simulator item stats %d", id)
		}
		seen[item.ID] = true
		r.Items = append(r.Items, item)
	}
	r.Economy, err = parseLegacyWisdomEconomy(s.Cells)
	return r, err
}
