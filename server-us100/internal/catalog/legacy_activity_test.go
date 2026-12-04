package catalog

import (
	"slices"
	"testing"

	"dfolan/internal/catalog/pvf"
)

func TestNewCharacterPassOperandsAreNotXP(t *testing.T) {
	num := func(v int64) pvf.Token { return pvf.Token{Type: 0, Value: int32(v)} }
	tag := func(s string) pvf.Token { return pvf.Token{Type: 3, Text: "[" + s + "]"} }
	str := func(s string) pvf.Token { return pvf.Token{Type: 6, Text: s} }
	src := ScriptRecord{Cells: []pvf.Token{
		tag("control panel"), str(""), str("2022-04-19 00:00:00"), str("2022-06-14 09:00:00"),
		tag("grow type"), num(2), num(5),
		tag("pass level info"), num(1), num(0), num(2), num(300),
		tag("reward table"), num(0), num(1), num(590704064), num(1), num(1), str("title"), str("body"),
		tag("pass item index"), num(10327821), num(0), num(0),
		tag("daily random mission"), num(5), str("DungeonClear_ProperLevel"), num(2), num(100),
		tag("daily alter mission"), num(16), str("Enter_WarpPortal"), num(1), num(100), num(1),
		tag("weekly fixed mission"), num(1), str("Attendance"), num(6), num(2000), num(1),
		tag("weekly random mission"), num(4), str("DungeonClear_ProperLevel"), num(10), num(700), num(0),
		tag("weekly alter mission"), num(17), str("Enter_WarpPortal"), num(3), num(700), num(1), num(1),
		tag(NewCharacterPassSeasonGroup),
		num(6), num(1), str("Level"), num(1), num(30), num(0),
		num(22), num(22), str("DungeonClear_Index"), num(3), num(100000002), num(0),
		num(23), num(23), str("ClickNpcMenu"), num(1), num(100000302), num(43),
	}}
	r, err := ParseLegacyPass(802, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Missions) != 8 || r.Missions[0].XP != 100 || r.Missions[2].XP != 2000 {
		t.Fatalf("regular pass XP or row count changed: %+v", r.Missions)
	}
	if r.Control.GrowType == nil || *r.Control.GrowType != [2]byte{2, 5} ||
		r.Control.OriginalEnd != "2022-06-14 09:00:00" {
		t.Fatalf("missing 802 class or control window: %+v", r.Control)
	}
	for i, e := range [][]uint32{{1, 30, 0}, {22, 100000002, 0}, {23, 100000302, 43}} {
		m := r.Missions[5+i]
		if m.XP != 0 || !slices.Equal(m.Extra, e) {
			t.Fatalf("season row %d: %+v", i, m)
		}
	}
}
