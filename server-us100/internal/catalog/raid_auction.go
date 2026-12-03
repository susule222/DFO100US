package catalog

import (
	"fmt"
	"strings"

	"dfolan/internal/catalog/pvf"
)

// RaidAuctionAudit is source evidence only. Importing it neither starts a
// raid instance nor implies a particular interpretation of all rate columns.
type RaidAuctionAudit struct {
	Source       pvf.ArchiveSnapshot   `json:"source"`
	Index        RaidAuctionScript     `json:"raid_index"`
	Raids        []RaidAuctionTerms    `json:"raid_terms"`
	SiroccoHard  SiroccoHardClearRules `json:"sirocco_hard_clear"`
	SirocoWeekly RaidWeeklyAuction     `json:"siroco_weekly"`
}

type RaidAuctionScript struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type RaidAuctionTerms struct {
	ID     uint32            `json:"raid_id"`
	Script RaidAuctionScript `json:"script"`
	Timers map[string]uint32 `json:"raw_timers"`
	Count  []RaidCountRates  `json:"reward_count_rates"`
}

type RaidCountRates struct {
	HardSelector uint32      `json:"hard_selector"`
	Pairs        [][2]uint32 `json:"count_rate_pairs"`
}

type RaidWeeklyAuction struct {
	Script RaidAuctionScript `json:"script"`
	Count  []RaidCountRates  `json:"reward_count_rates"`
	Rates  [][2]uint32       `json:"group_rate_pairs"`
	Groups []RaidWeeklyGroup `json:"item_groups"`
}

type RaidWeeklyGroup struct {
	ID   uint32          `json:"group_id"`
	Rows []RaidWeeklyLot `json:"rows"`
}

type RaidWeeklyLot struct {
	ID   uint32    `json:"template_id"`
	Path string    `json:"template_path"`
	Raw  [6]uint32 `json:"raw_fields_after_id"`
}

func raidScriptInfo(s ScriptRecord) RaidAuctionScript {
	return RaidAuctionScript{Path: s.Path, SHA256: s.SHA256}
}

func raidTag(t pvf.Token, tag string) bool {
	return t.Type == 3 && t.Text == tag
}

func raidInline(c []pvf.Token, tag string) ([]pvf.Token, error) {
	var out []pvf.Token
	for i, t := range c {
		if !raidTag(t, tag) {
			continue
		}
		if out != nil {
			return nil, fmt.Errorf("duplicate %s", tag)
		}
		j := i + 1
		for j < len(c) && c[j].Type != 3 {
			j++
		}
		out = c[i+1 : j]
	}
	if out == nil {
		return nil, fmt.Errorf("missing %s", tag)
	}
	return out, nil
}

// raidBlocks handles repeated adjacent groups and refuses half-present blocks.
func raidBlocks(c []pvf.Token, tag string) ([][]pvf.Token, error) {
	closing := "[/" + strings.TrimPrefix(tag, "[")
	start := -1
	var out [][]pvf.Token
	for i, t := range c {
		switch {
		case raidTag(t, tag):
			if start != -1 {
				return nil, fmt.Errorf("nested %s", tag)
			}
			start = i + 1
		case raidTag(t, closing):
			if start == -1 {
				return nil, fmt.Errorf("unexpected %s", closing)
			}
			out = append(out, c[start:i])
			start = -1
		}
	}
	if start != -1 || len(out) == 0 {
		return nil, fmt.Errorf("missing or incomplete %s", tag)
	}
	return out, nil
}

func raidOneBlock(c []pvf.Token, tag string) ([]pvf.Token, error) {
	rows, err := raidBlocks(c, tag)
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("duplicate %s block", tag)
	}
	return rows[0], nil
}

func raidNumbers(c []pvf.Token, width int, name string) ([]uint32, error) {
	if len(c) == 0 || len(c)%width != 0 {
		return nil, fmt.Errorf("invalid %s cell count %d (row width %d)", name, len(c), width)
	}
	out := make([]uint32, 0, len(c))
	for i, t := range c {
		if t.Type != 0 || t.Value < 0 {
			return nil, fmt.Errorf("invalid %s integer at cell %d", name, i)
		}
		out = append(out, uint32(t.Value))
	}
	return out, nil
}

func raidRatePairs(c []pvf.Token, name string) ([][2]uint32, error) {
	v, err := raidNumbers(c, 2, name)
	if err != nil {
		return nil, err
	}
	seen := make(map[uint32]bool)
	out := make([][2]uint32, 0, len(v)/2)
	for i := 0; i < len(v); i += 2 {
		if seen[v[i]] || v[i+1] == 0 {
			return nil, fmt.Errorf("duplicate key or zero rate in %s", name)
		}
		seen[v[i]] = true
		out = append(out, [2]uint32{v[i], v[i+1]})
	}
	return out, nil
}

func raidRewardCount(c []pvf.Token, tag string) ([]RaidCountRates, error) {
	rows, err := raidOneBlock(c, tag)
	if err != nil {
		return nil, err
	}
	groups, err := raidBlocks(rows, "[HARD]")
	if err != nil {
		return nil, err
	}
	seen := make(map[uint32]bool)
	out := make([]RaidCountRates, 0, len(groups))
	for _, g := range groups {
		if len(g) < 4 || g[0].Type != 0 || g[0].Value < 0 || !raidTag(g[1], "[RATE LIST]") || !raidTag(g[len(g)-1], "[/RATE LIST]") {
			return nil, fmt.Errorf("invalid %s HARD selector or block", tag)
		}
		hard := uint32(g[0].Value)
		if seen[hard] {
			return nil, fmt.Errorf("duplicate %s HARD selector %d", tag, hard)
		}
		seen[hard] = true
		pairs, err := raidRatePairs(g[2:len(g)-1], tag)
		if err != nil {
			return nil, err
		}
		out = append(out, RaidCountRates{HardSelector: hard, Pairs: pairs})
	}
	return out, nil
}

func raidAuctionTerms(id uint32, source ScriptRecord) (RaidAuctionTerms, error) {
	r := RaidAuctionTerms{ID: id, Script: raidScriptInfo(source), Timers: make(map[string]uint32)}
	for _, k := range [][2]string{
		{"[BIDDING START DELAY TIME]", "start_delay"}, {"[BIDDING BREAK TIME]", "between_lots"},
		{"[BIDDING WAIT TIME]", "wait"}, {"[BIDDING WARNING TIME]", "warning"}, {"[BIDDING TIME]", "bid"},
	} {
		row, err := raidInline(source.Cells, k[0])
		if err != nil {
			return r, err
		}
		if len(row) != 1 || row[0].Type != 0 || row[0].Value <= 0 {
			return r, fmt.Errorf("invalid %s timer", k[0])
		}
		r.Timers[k[1]] = uint32(row[0].Value)
	}
	var err error
	r.Count, err = raidRewardCount(source.Cells, "[BIDDING REWARD COUNT]")
	return r, err
}

func raidWeeklyTerms(source ScriptRecord, resolveStackable func(uint32) (string, bool)) (out RaidWeeklyAuction, err error) {
	out.Script = raidScriptInfo(source)
	out.Count, err = raidRewardCount(source.Cells, "[WEEKLY BIDDING REWARD COUNT]")
	if err != nil {
		return
	}
	rate, err := raidOneBlock(source.Cells, "[WEEKLY BIDDING RATE]")
	if err != nil {
		return out, err
	}
	out.Rates, err = raidRatePairs(rate, "[WEEKLY BIDDING RATE]")
	if err != nil {
		return
	}
	items, err := raidOneBlock(source.Cells, "[WEEKLY BIDDING ITEM]")
	if err != nil {
		return out, err
	}
	groups, err := raidBlocks(items, "[GROUP]")
	if err != nil {
		return out, err
	}
	expected := make(map[uint32]bool)
	for _, pair := range out.Rates {
		expected[pair[0]] = true
	}
	for _, g := range groups {
		if len(g) < 4 || g[0].Type != 0 || g[0].Value <= 0 || !raidTag(g[1], "[ITEM]") || !raidTag(g[len(g)-1], "[/ITEM]") {
			return out, fmt.Errorf("invalid weekly bidding item group")
		}
		id := uint32(g[0].Value)
		if !expected[id] {
			return out, fmt.Errorf("missing rate or duplicate weekly group %d", id)
		}
		delete(expected, id)
		values, err := raidNumbers(g[2:len(g)-1], 7, "weekly lot")
		if err != nil {
			return out, err
		}
		group := RaidWeeklyGroup{ID: id}
		seen := make(map[uint32]bool)
		for i := 0; i < len(values); i += 7 {
			item := values[i]
			resolved, found := resolveStackable(item)
			if item == 0 || seen[item] || !found {
				return out, fmt.Errorf("invalid, duplicate or missing weekly template %d", item)
			}
			seen[item] = true
			var fields [6]uint32
			copy(fields[:], values[i+1:i+7])
			group.Rows = append(group.Rows, RaidWeeklyLot{ID: item, Path: resolved, Raw: fields})
		}
		out.Groups = append(out.Groups, group)
	}
	if len(expected) != 0 {
		return out, fmt.Errorf("weekly bidding has rates without item groups")
	}
	return out, nil
}

// ImportRaidAuctionAudit resolves the three known US100 raid IDs via the
// archive index, and separately validates Sirocco's weekly lot table. It
// intentionally doesn't normalize raw rates (raid 6 sums beyond 100000).
func ImportRaidAuctionAudit(a *pvf.Archive) (RaidAuctionAudit, error) {
	out := RaidAuctionAudit{Source: a.Snapshot()}
	index, err := ResolveScript(a, "etc/raid/raid.lst")
	if err != nil {
		return out, err
	}
	out.Index = raidScriptInfo(index)
	rows, err := ParseIndex(index.Cells)
	if err != nil {
		return out, err
	}
	paths := make(map[uint32]string, len(rows))
	for _, row := range rows {
		paths[row.ID] = row.Path
	}
	for _, id := range []uint32{6, 7, 8} {
		if paths[id] == "" {
			return out, fmt.Errorf("raid %d missing from raid index", id)
		}
		s, err := ResolveScript(a, paths[id])
		if err != nil {
			return out, err
		}
		terms, err := raidAuctionTerms(id, s)
		if err != nil {
			return out, fmt.Errorf("raid %d: %w", id, err)
		}
		if id == 6 {
			out.SiroccoHard, err = siroccoHardRules(s)
			if err != nil {
				return out, fmt.Errorf("Sirocco hard clear graph: %w", err)
			}
		}
		out.Raids = append(out.Raids, terms)
	}
	stack, err := ResolveScript(a, "list/stackable.lst")
	if err != nil {
		return out, err
	}
	stackRows, err := ParseIndex(stack.Cells)
	if err != nil {
		return out, err
	}
	stackPaths := make(map[uint32]string, len(stackRows))
	for _, row := range stackRows {
		stackPaths[row.ID] = row.Path
	}
	weekly, err := ResolveScript(a, "etc/raid/siroco/sirocoweeklybidding.etc")
	if err != nil {
		return out, err
	}
	out.SirocoWeekly, err = raidWeeklyTerms(weekly, func(id uint32) (string, bool) {
		p := stackPaths[id]
		if p == "" {
			return "", false
		}
		if !strings.HasPrefix(p, "stackable/") {
			p = "stackable/" + p
		}
		_, ok := a.FindFile(p)
		return p, ok
	})
	return out, err
}
