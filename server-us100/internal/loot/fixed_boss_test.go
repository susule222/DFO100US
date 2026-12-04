package loot

import (
	"testing"

	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
)

func TestFixedBossDropsAreOwnedAndRepeatable(t *testing.T) {
	const id, boss, coin, box = 100003290, 109015608, 10337987, 10338210
	c := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{
		coin: {Kind: "stackable"}, box: {Kind: "stackable"},
	}}
	s := NewSession(c, Tables{}, Rules{}, nil, "halloween", 1, 2, 3)
	if err := s.ConfigureFixedBossAwards(id, boss, []Award{{coin, 10}, {box, 1}}); err != nil {
		t.Fatal(err)
	}
	d := &dungeon.Session{
		RunID: s.Run, Definition: catalog.DungeonDefinition{ID: id},
		Room: catalog.DungeonRoom{Map: 100008499, Boss: true}, Loaded: true,
		Dead: map[uint16]bool{6: true, 7: true, 8: true, 9: true}, Unowned: map[uint16]bool{8: true},
		Monsters: []protocol.DungeonMonster{
			{Entity: 6, Template: boss, Rank: 3},
			{Entity: 7, Template: boss - 1, Rank: 3},
			{Entity: 8, Template: boss, Rank: 3},
			{Entity: 9, Template: boss, Rank: 3},
		},
		NextEntity: 10,
	}
	for _, entity := range []uint16{7, 8} {
		if rows, err := s.Death(d, entity); len(rows) != 0 || err != nil {
			t.Fatalf("unexpected rewards for entity %d: %v, %v", entity, rows, err)
		}
	}
	d.Definition.ID++
	if _, err := s.Death(d, 9); err == nil {
		t.Fatal("wrong source dungeon accepted")
	}
	d.Definition.ID--
	for i := range 2 {
		rows, err := s.Death(d, 9)
		if len(rows) != 2 || err != nil || d.NextEntity != 12 || len(s.Objects) != 2 {
			t.Fatalf("boss result %d: %v, %v; next=%d", i, rows, err, d.NextEntity)
		}
		if rows[0].Object != 10 || rows[1].Object != 11 ||
			s.Objects[10].Award != (Award{coin, 10}) || s.Objects[11].Award != (Award{box, 1}) {
			t.Fatal("boss replay changed its drop identities or original quantities")
		}
	}
	if rows, err := s.Death(d, 6); len(rows) != 0 || err != nil {
		t.Fatalf("a second boss instance in the same run generated rewards: %v, %v", rows, err)
	}
	if _, err := s.Owned(d, 10, s.Character, s.Actor, 10); err == nil {
		t.Fatal("foreign account can pick up fixed boss drop")
	}
}
