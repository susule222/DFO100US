package dungeon

import (
	"dfolan/internal/game/protocol"
	"testing"
)

func TestIsRidableMonster(t *testing.T) {
	if !IsRidableMonster(61235) {
		t.Fatal("expected AT-5T Walker (61235) to be recognized as ridable")
	}
	if IsRidableMonster(61801) {
		t.Fatal("expected ordinary soldier (61801) not to be ridable")
	}
	if IsRidableMonster(61803) {
		t.Fatal("expected incendiary soldier (61803) not to be ridable")
	}
}

func TestRoomClearedIgnoresLivingRidableMonster(t *testing.T) {
	s := &Session{
		Loaded: true,
		Dead:   map[uint16]bool{},
		Monsters: []protocol.DungeonMonster{
			{Entity: 0x1000, Template: 61803, Team: 100},
			{Entity: 0x1004, Template: 61235, Team: 200},
		},
	}
	if s.RoomCleared() {
		t.Fatal("expected room with living soldier 0x1000 not to be cleared")
	}
	s.Dead[0x1000] = true
	if !s.RoomCleared() {
		t.Fatal("expected room with only living AT-5T Walker 61235 to be cleared")
	}
	if s.hasCombatMonster() {
		// Still contains 61803 as a combat monster.
	} else {
		t.Fatal("expected soldier 61803 to count as a combat monster")
	}
	onlyWalker := &Session{
		Loaded:   true,
		Dead:     map[uint16]bool{},
		Monsters: []protocol.DungeonMonster{{Entity: 0x1004, Template: 61235, Team: 200}},
	}
	if !onlyWalker.RoomCleared() {
		t.Fatal("expected walker-only room to be cleared")
	}
	if onlyWalker.hasCombatMonster() {
		t.Fatal("expected ridable walker not to count as a combat monster")
	}
}
