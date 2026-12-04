package catalog

import (
	"fmt"
	"slices"
)

const SpacetimeNewbieWeeklyBox uint32 = 50061510

func ParseSpacetimeNewbieWeeklyBox(r ScriptRecord) (LegacyPassItem, error) {
	const path = "stackable/50061001/50061510.stk"
	const checksum = "825155c8ea659ec7a1a28237a8cc5a83358df60494f0a6e8998c5dd64d8e53cf"
	box, err := ParseLegacyPassItem(SpacetimeNewbieWeeklyBox, r)
	links, e := miniGameBlocks(spacetimeSection(r.Cells, "booster info"), "etc")
	bind := sectionCells(r.Cells, "[attach type]")
	want := [][2]uint32{{50061519, 1}, {50081872, 45}, {50081870, 400}, {SpacetimeTicketAccount, 10}}
	if err != nil || e != nil || r.Path != path || r.SHA256 != checksum || len(links) != len(want) ||
		box.Item.StackableType != "[booster]" || box.OriginalExpiry != "2022-05-31 09:00:00" ||
		len(bind) != 1 || legacyText(bind[0]) != "[account]" {
		return LegacyPassItem{}, fmt.Errorf("unmatched original Newbie weekly box or expiry")
	}
	for i, link := range links {
		row, err := legacyInts(link)
		if err != nil || !slices.Equal(row, []uint32{1, want[i][0], 1000, want[i][1]}) {
			return LegacyPassItem{}, fmt.Errorf("incorrect original Newbie weekly box attachment %d", i)
		}
	}
	return box, nil
}
