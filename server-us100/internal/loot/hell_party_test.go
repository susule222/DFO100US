package loot

import (
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"path/filepath"
	"testing"
)

func TestHellModeDropsWithoutEvent500AndWaitsForWave(t *testing.T) {
	config := "../../configs/us100"
	c, err := catalog.LoadLoot(filepath.Join(config, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog(filepath.Join(config, "equipment.generated.json"), c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	var wishEpic uint32
	for _, d := range gear.RewardPool() {
		if d.Rarity == 4 {
			if _, err := gear.Reward(d.ID); err == nil {
				wishEpic = d.ID
				break
			}
		}
	}
	if wishEpic == 0 {
		t.Fatal("missing rarity-4 epic in reward pool")
	}

	m1 := protocol.DungeonMonster{Entity: 4096, Template: 10618, Level: 85, Rank: 0, Team: 100}
	m2 := protocol.DungeonMonster{Entity: 4097, Template: 166, Level: 85, Rank: 7, Team: 100}
	d := &dungeon.Session{
		RunID:       "hell-run-1",
		HellMode:    true,
		HasHellRoom: true,
		HellRoom:    [2]byte{1, 0},
		Room:        catalog.DungeonRoom{X: 1, Y: 0, Map: 21420},
		Monsters:    []protocol.DungeonMonster{m1, m2},
		Dead:        map[uint16]bool{4096: true},
		Loaded:      true,
	}
	sess := &Session{
		Catalog:   c,
		Equipment: gear,
		HellParty: nil, // Event 500 disabled
		WishEpics: []uint32{wishEpic},
	}

	// Still one living monster in Hell room: must not burst yet.
	out1 := Outcome{NextSeed: 12345}
	sess.applyHellPartyDrop(d, &m1, &out1)
	if len(out1.Awards) != 0 {
		t.Fatalf("expected no hell burst before last monster dies, got %v", out1.Awards)
	}

	// Kill last monster: must burst default 2 drops even with HellParty == nil.
	d.Dead[4097] = true
	out2 := Outcome{NextSeed: 12345}
	sess.applyHellPartyDrop(d, &m2, &out2)
	if len(out2.Awards) != 2 {
		t.Fatalf("expected 2 hell burst drops when Event 500 is disabled, got %d", len(out2.Awards))
	}
	// Second call must not drop again.
	out3 := Outcome{NextSeed: 99999}
	sess.applyHellPartyDrop(d, &m2, &out3)
	if len(out3.Awards) != 0 {
		t.Fatalf("expected hell burst only once per run, got %d", len(out3.Awards))
	}
}
