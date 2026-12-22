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

func TestSpacetimeTerminalRollNonEmpty(t *testing.T) {
	blocked := map[uint32]bool{
		10328597: true,
		10328598: true,
		10328599: true,
		10328600: true,
		10329107: true,
	}

	var r catalog.LegacySpacetimeRules
	loadedSource := false
	for _, bundle := range []string{
		os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"),
		filepath.Join("..", "..", "..", "runtime", "legacy-events-batch-20261130", "source-bundle-r15"),
	} {
		if bundle == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
		if err != nil {
			continue
		}
		var src struct {
			Rules catalog.LegacySpacetimeRules `json:"spacetime"`
		}
		if err := json.Unmarshal(data, &src); err != nil {
			t.Fatal(err)
		}
		r = src.Rules
		loadedSource = true
		break
	}
	if !loadedSource {
		r = catalog.LegacySpacetimeRules{
			Routes: []catalog.LegacySpacetimeRoute{
				{ID: 100002992, Band: "normal", Era: 1},
				{ID: 100003007, Band: "upgrade", Era: 1},
			},
			DropProfiles: []catalog.LegacySpacetimeDropRule{
				{Band: "normal", Weights: [4]uint32{494500, 250000, 5500, 250000}, Indices: [3][4]uint32{{0, 1, 4, 5}, {0, 2, 4, 5}, {0, 3, 4, 5}}},
				{Band: "upgrade", Weights: [4]uint32{0, 495000, 5500, 499500}, Indices: [3][4]uint32{{0, 1, 4, 5}, {0, 2, 4, 5}, {0, 3, 4, 5}}},
			},
			DropPools: []catalog.LegacySpacetimePool{
				{Index: 1, Items: []uint32{100050881}},
				{Index: 2, Items: []uint32{100050882}},
				{Index: 3, Items: []uint32{100050883}},
				{Index: 4, Items: []uint32{100050897}},
				{Index: 5, Extras: []catalog.LegacySpacetimePoolExtra{
					{Template: 10317419, Amount: 7, Weight: 500000},
					{Template: 10328598, Amount: 2, Weight: 175000},
					{Template: 490023251, Amount: 8, Weight: 325000},
				}},
			},
		}
	}

	normal, err := BuildSpacetimeTerminalTable(r, 100002992)
	if err != nil {
		t.Fatalf("BuildSpacetimeTerminalTable(normal): %v", err)
	}
	var allowedSum uint32
	for _, row := range normal.extra {
		if !blocked[row.Template] {
			allowedSum += row.Weight
		}
	}
	if allowedSum == 0 {
		t.Fatal("expected positive unblocked material weight")
	}

	for _, tc := range []struct {
		name  string
		table SpacetimeTerminalTable
		draws []uint32
		check func(t *testing.T, got SpacetimeDropAward)
	}{
		{
			name:  "normalZeroBucketStart",
			table: normal,
			draws: []uint32{0, 0},
			check: func(t *testing.T, got SpacetimeDropAward) {
				if got.Template == 0 || got.Amount == 0 || blocked[got.Template] || !normal.Allows(got) {
					t.Fatalf("unexpected normal r=0 drop: %+v", got)
				}
			},
		},
		{
			name:  "normalZeroBucketEnd",
			table: normal,
			draws: []uint32{494499, allowedSum - 1},
			check: func(t *testing.T, got SpacetimeDropAward) {
				if got.Template == 0 || got.Amount == 0 || blocked[got.Template] || !normal.Allows(got) {
					t.Fatalf("unexpected normal r=494499 drop: %+v", got)
				}
			},
		},
		{
			name:  "normalEpicPreserved",
			table: normal,
			draws: []uint32{494500, 0},
			check: func(t *testing.T, got SpacetimeDropAward) {
				want := SpacetimeDropAward{Template: r.DropPools[1].Items[0], Amount: 1}
				if got != want || !normal.Allows(got) {
					t.Fatalf("got %+v want %+v", got, want)
				}
			},
		},
		{
			name:  "normalMythicPreserved",
			table: normal,
			draws: []uint32{744500, 0},
			check: func(t *testing.T, got SpacetimeDropAward) {
				want := SpacetimeDropAward{Template: r.DropPools[3].Items[0], Amount: 1}
				if got != want || !normal.Allows(got) {
					t.Fatalf("got %+v want %+v", got, want)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draws := tc.draws
			got, err := tc.table.rollNonEmpty(blocked, func(limit uint32) (uint32, error) {
				if len(draws) == 0 || draws[0] >= limit {
					return 0, fmt.Errorf("unexpected draw bound %d (remaining %v)", limit, draws)
				}
				v := draws[0]
				draws = draws[1:]
				return v, nil
			})
			if err != nil || len(draws) != 0 {
				t.Fatalf("rollNonEmpty err=%v remaining=%v", err, draws)
			}
			tc.check(t, got)
		})
	}

	upgrade, err := BuildSpacetimeTerminalTable(r, 100003007)
	if err != nil {
		t.Fatalf("BuildSpacetimeTerminalTable(upgrade): %v", err)
	}
	for _, n := range []uint32{0, 1, allowedSum / 2, allowedSum - 1} {
		draws := []uint32{500500, n}
		got, err := upgrade.rollNonEmpty(blocked, func(limit uint32) (uint32, error) {
			if limit != spacetimeDropScale && limit != allowedSum {
				return 0, fmt.Errorf("unexpected limit %d", limit)
			}
			v := draws[0]
			draws = draws[1:]
			return v, nil
		})
		if err != nil || got.Template == 0 || got.Amount == 0 || blocked[got.Template] || !upgrade.Allows(got) {
			t.Fatalf("upgrade material draw n=%d: got=%+v err=%v", n, got, err)
		}
	}

	// Verify live RollNonEmpty never returns empty or blocked items over many trials.
	for i := range 200 {
		got, err := normal.RollNonEmpty(blocked)
		if err != nil || got.Template == 0 || got.Amount == 0 || blocked[got.Template] || !normal.Allows(got) {
			t.Fatalf("trial %d normal RollNonEmpty: got=%+v err=%v", i, got, err)
		}
	}
	// If every extra row is blocked, rollNonEmpty must return an error rather than silent empty.
	allBlocked := map[uint32]bool{}
	for _, row := range normal.extra {
		allBlocked[row.Template] = true
	}
	if _, err := normal.rollNonEmpty(allBlocked, func(uint32) (uint32, error) { return 0, nil }); err == nil {
		t.Fatal("expected error when all material drops are blocked")
	}
}
