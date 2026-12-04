package events

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"dfolan/internal/catalog"
)

func TestSpacetimeSourceTerminalDropBands(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("requires Spacetime source bundle")
	}
	data, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	if err != nil {
		t.Fatal(err)
	}
	var src struct {
		Rules catalog.LegacySpacetimeRules `json:"spacetime"`
	}
	if err = json.Unmarshal(data, &src); err != nil {
		t.Fatal(err)
	}
	r := src.Rules
	if len(r.DropPools) != 5 || len(r.DropPools[2].Items) != 109 || len(r.DropPools[3].Items) != 35 {
		t.Fatal("unexpected source pool counts")
	}
	last := r.DropPools[4].Extras[len(r.DropPools[4].Extras)-1]
	for _, tc := range []struct {
		name  string
		route uint32
		draw  []uint32
		want  SpacetimeDropAward
	}{
		{"zeroSourcePool", 100002990, []uint32{494499}, SpacetimeDropAward{}},
		{"nowEpic", 100002990, []uint32{494500, 0}, SpacetimeDropAward{r.DropPools[1].Items[0], 1}},
		{"previousEpic", 100002993, []uint32{744499, 49}, SpacetimeDropAward{r.DropPools[0].Items[49], 1}},
		{"futureEpic", 100002996, []uint32{494500, 108}, SpacetimeDropAward{r.DropPools[2].Items[108], 1}},
		{"normalMythic", 100002990, []uint32{744500, 34}, SpacetimeDropAward{r.DropPools[3].Items[34], 1}},
		{"upgradeEpic", 100003007, []uint32{0, 0}, SpacetimeDropAward{r.DropPools[1].Items[0], 1}},
		{"upgradeMythic", 100003007, []uint32{495000, 0}, SpacetimeDropAward{r.DropPools[3].Items[0], 1}},
		{"weightedTail", 100003007, []uint32{500500, 999999}, SpacetimeDropAward{last.Template, last.Amount}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table, err := BuildSpacetimeTerminalTable(r, tc.route)
			if err != nil {
				t.Fatal(err)
			}
			draws := tc.draw
			got, err := table.roll(func(limit uint32) (uint32, error) {
				if len(draws) == 0 || draws[0] >= limit {
					return 0, fmt.Errorf("unexpected draw bound %d", limit)
				}
				value := draws[0]
				draws = draws[1:]
				return value, nil
			})
			if err != nil || got != tc.want || !table.Allows(got) || len(draws) != 0 {
				t.Fatalf("source roll: %+v, %v", got, err)
			}
		})
	}
	if _, err := BuildSpacetimeTerminalTable(r, catalog.SpacetimeFinalDungeon); err == nil {
		t.Fatal("final aura route was assigned a terminal loot purse")
	}
}
