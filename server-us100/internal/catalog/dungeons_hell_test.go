package catalog

import (
	"dfolan/internal/catalog/pvf"
	"testing"
)

func TestDungeonHellMetadata(t *testing.T) {
	hellDef := DungeonDefinition{
		ID: 85,
		Script: ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[maze info]"},
				{Type: 3, Text: "[hell dungeon]"},
				{Type: 0, Value: 1},
				{Type: 3, Text: "[seal door map index]"},
				{Type: 0, Value: 23373},
				{Type: 3, Text: "[seal door pos]"},
				{Type: 0, Value: 3},
				{Type: 0, Value: 1},
				{Type: 3, Text: "[maze info]"},
				{Type: 3, Text: "[quest connection]"},
				{Type: 0, Value: 0},
				{Type: 0, Value: 3549},
				{Type: 0, Value: -1},
				{Type: 3, Text: "[escape hell]"},
				{Type: 0, Value: 1},
			},
		},
	}
	if !hellDef.IsHellDungeon() {
		t.Fatal("expected IsHellDungeon() == true")
	}
	if hellDef.IsInfernoDungeon() {
		t.Fatal("expected IsInfernoDungeon() == false")
	}
	if pos, ok := hellDef.SealDoorPos(0); !ok || pos != [2]byte{3, 1} {
		t.Fatalf("expected SealDoorPos(0) == (3,1), true; got %v, %v", pos, ok)
	}
	if mapID, ok := hellDef.SealDoorMapIndex(0); !ok || mapID != 23373 {
		t.Fatalf("expected SealDoorMapIndex(0) == (23373, true); got (%d, %v)", mapID, ok)
	}
	if hellDef.MazeEscapesHell(0) {
		t.Fatal("expected MazeEscapesHell(0) == false")
	}
	if _, ok := hellDef.SealDoorPos(1); ok {
		t.Fatal("expected SealDoorPos(1) == false")
	}
	if mapID, ok := hellDef.SealDoorMapIndex(1); ok || mapID != 0 {
		t.Fatalf("expected SealDoorMapIndex(1) == (0, false); got (%d, %v)", mapID, ok)
	}
	if !hellDef.MazeEscapesHell(1) {
		t.Fatal("expected MazeEscapesHell(1) == true")
	}

	infernoDef := DungeonDefinition{
		ID: 7527,
		Script: ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[hell dungeon]"},
				{Type: 0, Value: 1},
				{Type: 3, Text: "[inferno dungeon]"},
			},
		},
	}
	if !infernoDef.IsHellDungeon() {
		t.Fatal("expected inferno IsHellDungeon() == true")
	}
	if !infernoDef.IsInfernoDungeon() {
		t.Fatal("expected inferno IsInfernoDungeon() == true")
	}
	if _, ok := infernoDef.SealDoorPos(0); ok {
		t.Fatal("expected inferno SealDoorPos(0) == false")
	}

	normalDef := DungeonDefinition{ID: 1}
	if normalDef.IsHellDungeon() || normalDef.IsInfernoDungeon() || normalDef.MazeEscapesHell(0) {
		t.Fatal("expected normal dungeon to report no hell metadata")
	}

	// Verify DefaultHellPartyCost formula (DFO_unpacked.exe 0x14520c770)
	for _, tc := range []struct {
		minLv uint32
		want  uint32
	}{
		{75, 22},
		{81, 24},
		{85, 26},
		{1, 1},
	} {
		def := DungeonDefinition{MinimumLevel: tc.minLv}
		if got := def.DefaultHellPartyCost(); got != tc.want {
			t.Fatalf("DefaultHellPartyCost(minLv=%d) = %d, want %d", tc.minLv, got, tc.want)
		}
	}

	explicitHell := DungeonDefinition{
		ID:           310,
		MinimumLevel: 87,
		Script: ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[hell party required item count]"},
				{Type: 0, Value: 28},
				{Type: 3, Text: "[hell legend party required item count]"},
				{Type: 0, Value: 2},
			},
		},
	}
	if got := explicitHell.DefaultHellPartyCost(); got != 28 {
		t.Fatalf("explicit DefaultHellPartyCost() = %d, want 28", got)
	}
	if got := explicitHell.HellLegendRequiredItemCount(); got != 2 {
		t.Fatalf("HellLegendRequiredItemCount() = %d, want 2", got)
	}

	particular := DungeonDefinition{
		ID:          316,
		DungeonType: "particular hell",
		Script: ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[required item]"},
				{Type: 0, Value: 10158964},
				{Type: 0, Value: 2},
				{Type: 0, Value: 1},
				{Type: 3, Text: "[/required item]"},
			},
		},
	}
	if !particular.IsParticularHell() || particular.IsGuidanceOfWisdom() {
		t.Fatal("expected IsParticularHell() == true and IsGuidanceOfWisdom() == false")
	}
	reqs := particular.RequiredItems()
	if len(reqs) != 1 || reqs[0] != (DungeonRequiredItem{Template: 10158964, Count: 2}) {
		t.Fatalf("RequiredItems() = %+v, want [{10158964 2}]", reqs)
	}

	wisdom := DungeonDefinition{
		ID:          100002511,
		DungeonType: "guidance of wisdom",
		Script: ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[hell party required item count add]"},
				{Type: 0, Value: -2},
				{Type: 0, Value: 27},
			},
		},
	}
	if !wisdom.IsGuidanceOfWisdom() || wisdom.IsParticularHell() {
		t.Fatal("expected IsGuidanceOfWisdom() == true and IsParticularHell() == false")
	}
	if mode, cnt, ok := wisdom.HellPartyRequiredItemCountAdd(); !ok || mode != -2 || cnt != 27 {
		t.Fatalf("HellPartyRequiredItemCountAdd() = (%d, %d, %v), want (-2, 27, true)", mode, cnt, ok)
	}
}
