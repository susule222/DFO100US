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
	if hellDef.MazeEscapesHell(0) {
		t.Fatal("expected MazeEscapesHell(0) == false")
	}
	if _, ok := hellDef.SealDoorPos(1); ok {
		t.Fatal("expected SealDoorPos(1) == false")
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
}
