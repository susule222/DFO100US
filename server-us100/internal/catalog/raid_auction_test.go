package catalog

import (
	"reflect"
	"strings"
	"testing"

	"dfolan/internal/catalog/pvf"
)

// Fixture based on the typed cells, reduced to two groups. A synthetic compact
// fixture lets us mutate one format assumption at a time.
func raidAuctionFixtureTokens(values ...any) []pvf.Token {
	out := make([]pvf.Token, 0, len(values))
	for _, v := range values {
		switch v := v.(type) {
		case string:
			out = append(out, pvf.Token{Type: 3, Text: v})
		case int:
			out = append(out, pvf.Token{Type: 0, Value: int32(v)})
		default:
			panic("invalid raid auction fixture token")
		}
	}
	return out
}

func TestRaidAuctionTermsPreserveRawRates(t *testing.T) {
	c := raidAuctionFixtureTokens(
		"[BIDDING REWARD COUNT]", "[HARD]", 0, "[RATE LIST]", 1, 100000, 2, 25000, "[/RATE LIST]", "[/HARD]", "[/BIDDING REWARD COUNT]",
		"[BIDDING START DELAY TIME]", 10, "[BIDDING BREAK TIME]", 5, "[BIDDING WAIT TIME]", 18, "[BIDDING WARNING TIME]", 2, "[BIDDING TIME]", 10,
	)
	source := ScriptRecord{Path: "etc/fixture.etc", SHA256: "source-fingerprint", Cells: c}
	r, err := raidAuctionTerms(6, source)
	want := []RaidCountRates{{HardSelector: 0, Pairs: [][2]uint32{{1, 100000}, {2, 25000}}}}
	if err != nil || !reflect.DeepEqual(r.Count, want) || r.Timers["wait"] != 18 || r.Script.SHA256 != "source-fingerprint" {
		t.Fatalf("terms changed raw rates or timers: %+v err=%v", r, err)
	}
	source.Cells = append(c, raidAuctionFixtureTokens("[BIDDING TIME]", 99)...)
	if _, err := raidAuctionTerms(6, source); err == nil {
		t.Fatal("duplicate source timer accepted")
	}
	source.Cells = c[:len(c)-1]
	if _, err := raidAuctionTerms(6, source); err == nil {
		t.Fatal("truncated source timer accepted")
	}
}

func TestRaidAuctionWeeklyLotIndexAndShape(t *testing.T) {
	c := raidAuctionFixtureTokens(
		"[WEEKLY BIDDING REWARD COUNT]", "[HARD]", 0, "[RATE LIST]", 0, 90000, 1, 10000, "[/RATE LIST]", "[/HARD]", "[/WEEKLY BIDDING REWARD COUNT]",
		"[WEEKLY BIDDING RATE]", 1, 40000, 2, 60000, "[/WEEKLY BIDDING RATE]",
		"[WEEKLY BIDDING ITEM]",
		"[GROUP]", 1, "[ITEM]", 100001, 200, 1, 0, 0, 0, 0, "[/ITEM]", "[/GROUP]",
		"[GROUP]", 2, "[ITEM]", 100002, 100, 0, 0, 0, 0, 0, "[/ITEM]", "[/GROUP]",
		"[/WEEKLY BIDDING ITEM]",
	)
	lookup := func(id uint32) (string, bool) { return "stackable/mock.stk", id == 100001 || id == 100002 }
	weekly, err := raidWeeklyTerms(ScriptRecord{Cells: c}, lookup)
	if err != nil || len(weekly.Groups) != 2 || weekly.Groups[0].Rows[0].Raw != [6]uint32{200, 1, 0, 0, 0, 0} ||
		weekly.Groups[1].Rows[0].Path != "stackable/mock.stk" || weekly.Count[0].Pairs[0][0] != 0 {
		t.Fatalf("weekly terms must preserve original rows: %+v err=%v", weekly, err)
	}
	if _, err := raidWeeklyTerms(ScriptRecord{Cells: c}, func(uint32) (string, bool) { return "", false }); err == nil {
		t.Fatal("unknown template was accepted")
	}
	if _, err := raidWeeklyTerms(ScriptRecord{Cells: c[:len(c)-1]}, lookup); err == nil {
		t.Fatal("unterminated item block was accepted")
	}
	for i, v := range c {
		if v.Type == 0 && v.Value == 100002 {
			c[i].Type = 8 // a localization token is not a numeric item ID
			break
		}
	}
	if _, err := raidWeeklyTerms(ScriptRecord{Cells: c}, lookup); err == nil || !strings.Contains(err.Error(), "weekly lot") {
		t.Fatalf("wrong token type didn't fail as a malformed lot: %v", err)
	}
}
