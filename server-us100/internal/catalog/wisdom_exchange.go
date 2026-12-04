package catalog

import (
	"fmt"
	"slices"
)

const (
	WisdomStoneTemplate  = 50051693
	WisdomTicketTemplate = 50051694
	WisdomExchangeNPC    = 500000076
	WisdomExchangeShop   = 500000027
)

func WisdomTicketBox(id uint32) bool { return id == 50051695 || id == 50051699 }

func ParseWisdomTickets(s ScriptRecord, offers map[uint32]WisdomExchangeOffer) (LootItem, map[uint32]uint32, error) {
	item, err := ParseLegacyPassItem(WisdomTicketTemplate, s)
	_, account := lootInt(s.Cells, "[stack in account inventory]")
	if err != nil || s.Path != "stackable/50051001/50051694.stk" || item.OriginalExpiry != "" ||
		item.Item.StackableType != "[material]" || account {
		return LootItem{}, nil, fmt.Errorf("invalid original Wisdom dungeon ticket")
	}
	amounts := map[uint32]uint32{50051695: 5, 50051699: 100}
	for id, n := range amounts {
		o, found := offers[id]
		groups, err := miniGameBlocks(spacetimeSection(o.Item.Script.Cells, "booster info"), "etc")
		if !found || err != nil || len(groups) != 1 || o.Item.StackableType != "[booster]" {
			return LootItem{}, nil, fmt.Errorf("invalid original Wisdom ticket box %d", id)
		}
		cells, err := legacyInts(groups[0])
		if err != nil || !slices.Equal(cells, []uint32{1, WisdomTicketTemplate, 1000, n}) {
			return LootItem{}, nil, fmt.Errorf("unexpected original Wisdom box contents %d", id)
		}
	}
	return item.Item, amounts, nil
}

type WisdomExchangeOffer struct {
	Item   LootItem
	Cost   uint32
	Max    uint32
	Period string
}

// Use the final local shop revision and its typed STK costs/limits, not the
// 2020 announcement's list (several items differ between revisions).
func ParseWisdomExchange(shop ScriptRecord, items map[uint32]ScriptRecord) (map[uint32]WisdomExchangeOffer, error) {
	const shopPath = "itemshop/500000027_univ_event_20200609_simulator_3.shp"
	want := []uint32{50051695, 50051699, 50051705, 50051706, 50051702, 50051701, 50051700, 50051698, 50051696, 50051697, 50051716}
	itemIDs, err := legacyInts(sectionCells(shop.Cells, "[item list]"))
	npc, e := miniGameNum(shop.Cells, "NPC")
	show, e2 := miniGameNum(shop.Cells, "show inventory item on itemshop")
	if shop.Path != shopPath || len(shop.SHA256) != 64 || err != nil || e != nil || e2 != nil ||
		npc != WisdomExchangeNPC || show != WisdomStoneTemplate || !slices.Equal(itemIDs, want) {
		return nil, fmt.Errorf("invalid Wisdom Simulator shop source")
	}
	stone, err := ParseLegacyPassItem(WisdomStoneTemplate, items[WisdomStoneTemplate])
	space, ok := lootInt(stone.Item.Script.Cells, "[stack in account inventory]")
	if err != nil || !ok || space != 1 || stone.Item.StackableType != "[material]" {
		return nil, fmt.Errorf("invalid Wisdom account material")
	}
	offers := make(map[uint32]WisdomExchangeOffer, len(want))
	for _, id := range want {
		src := items[id]
		parsed, err := ParseLegacyPassItem(id, src)
		cost, e := miniGameNums(src.Cells, "need material", 2)
		if err != nil || e != nil || src.Path != fmt.Sprintf("stackable/50051001/%d.stk", id) ||
			cost[0] != WisdomStoneTemplate || cost[1] == 0 || parsed.OriginalExpiry != "" {
			return nil, fmt.Errorf("invalid Wisdom exchange item %d", id)
		}
		lim, day := sectionCells(src.Cells, "[purchase limit]"), sectionCells(src.Cells, "[daily purchase limit]")
		row := WisdomExchangeOffer{Item: parsed.Item, Cost: cost[1]}
		switch {
		case len(lim) == 3 && len(day) == 0:
			if legacyText(lim[0]) != "account" || lim[2].Type != 0 || lim[2].Value <= 0 {
				return nil, fmt.Errorf("invalid Wisdom account limit %d", id)
			}
			row.Period, row.Max = legacyText(lim[1]), uint32(lim[2].Value)
			if row.Period != "daily" && row.Period != "weekly" && row.Period != "accumulate" {
				return nil, fmt.Errorf("invalid Wisdom reset %d", id)
			}
		case len(day) == 2 && len(lim) == 0:
			if legacyText(day[0]) != "account" || day[1].Type != 0 || day[1].Value <= 0 {
				return nil, fmt.Errorf("invalid Wisdom daily limit %d", id)
			}
			row.Period, row.Max = "daily", uint32(day[1].Value)
		case id == 50051716 && len(lim) == 0 && len(day) == 0:
		default:
			return nil, fmt.Errorf("missing Wisdom limit for %d", id)
		}
		offers[id] = row
	}
	return offers, nil
}
