package catalog

import (
	"reflect"
	"testing"

	"dfolan/internal/catalog/pvf"
)

func raidTestText(s string) pvf.Token { return pvf.Token{Type: 6, Text: s} }

func TestSiroccoHardClearGraphKeepsAllBeforeAny(t *testing.T) {
	start := raidAuctionFixtureTokens("[RAID MEMBER MAX]", 16, "[HARD RAID PARTY MAX]", 4, "[RAID PHASE OF HARDMODE]")
	for _, changed := range []int{357, 358, 374} {
		start = append(start, raidAuctionFixtureTokens("[TRIGGER]", "[ON CHANGE DUNGEON STATE]", changed)...)
		for _, condition := range []int{357, 358, 374} {
			start = append(start, raidAuctionFixtureTokens("[CHECK DUNGEON STATE]", condition)...)
			start = append(start, raidTestText("clear"))
		}
		start = append(start, raidAuctionFixtureTokens("[/TRIGGER]", "[BEHAVIOR]",
			"[SET]", "[1PHASE SUCCESS]", 1, "[CLEAR PHASE]", "[/BEHAVIOR]")...)
	}
	start = append(start, raidAuctionFixtureTokens("[/RAID PHASE OF HARDMODE]", "[RAID PHASE OF HARDMODE]")...)
	for _, branch := range []int{369, 367, 368} {
		start = append(start, raidAuctionFixtureTokens("[TRIGGER]", "[ON CLEAR DUNGEON]", branch, "[IF]", "[SIROCO DIE]", 0, "[/TRIGGER]",
			"[BEHAVIOR]", "[SET]", "[SIROCO DIE]", 1, "[/BEHAVIOR]")...)
	}
	start = append(start, raidAuctionFixtureTokens("[TRIGGER]", "[ON CHANGE SYMBOL]", "[SIROCO DIE]", "[IF]", "[SIROCO DIE]", 1,
		"[/TRIGGER]", "[BEHAVIOR]", "[CLEAR PHASE]", "[/BEHAVIOR]", "[/RAID PHASE OF HARDMODE]")...)
	r, err := siroccoHardRules(ScriptRecord{Cells: start})
	if err != nil || !reflect.DeepEqual(r.PhaseOneAll, []uint32{357, 358, 374}) ||
		!reflect.DeepEqual(r.PhaseTwoAny, []uint32{367, 368, 369}) || r.HardPartyLimit != 4 || r.MemberLimit != 16 {
		t.Fatalf("wrong source clear graph: %+v err=%v", r, err)
	}
	for i, c := range start {
		if c.Type == 6 && c.Text == "clear" {
			start[i].Text = "open"
			break
		}
	}
	if _, err := siroccoHardRules(ScriptRecord{Cells: start}); err == nil {
		t.Fatal("opening a room was accepted as clearing a required phase")
	}
}

func TestSiroccoHardFixedMapOnlyUsesExplicitBossCoordinate(t *testing.T) {
	c := raidAuctionFixtureTokens(
		"[minimum required level]", 100, "[basis level]", 135, "[no fatigue]", "[is raid dungeon]",
		"[size]", 3, 1, "[start map]", 2, 0, "[boss map]", 0, 0, "[map specification]",
	)
	for i := 2; i >= 0; i-- {
		c = append(c, raidTestText("map"))
		c = append(c, raidAuctionFixtureTokens(i, 0, 1000+i)...)
	}
	c = append(c, raidAuctionFixtureTokens("[/map specification]")...)
	r := ScriptRecord{Path: "raid/fixed.dgn", SHA256: "preserved-hash", Cells: c}
	d, err := parseSiroccoHardFixedRooms(100000358, r)
	if err != nil || !reflect.DeepEqual(d.Script, r) || len(d.Mazes) != 1 || len(d.Mazes[0].Rooms) != 3 ||
		!d.Mazes[0].Rooms[2].Boss || d.Mazes[0].Rooms[0].Boss || d.Mazes[0].Start != [2]byte{2, 0} {
		t.Fatalf("fixed raid room source mismatch: %+v err=%v", d, err)
	}
	if _, err := ParseDungeon(d.ID, r); err == nil {
		t.Fatal("ordinary dungeon decoder admitted the hard raid path")
	}
	for i := range c {
		if c[i].Type == 6 && c[i].Text == "map" {
			c[i].Text = "boss" // boss at the entrance contradicts [boss map]
			break
		}
	}
	if _, err := parseSiroccoHardFixedRooms(100000358, r); err == nil {
		t.Fatal("contradictory source boss markers were accepted")
	}
}
