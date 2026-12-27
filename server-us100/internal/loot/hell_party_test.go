package loot

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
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

func loadHellLootFixture(t *testing.T) (catalog.LootCatalog, Tables, Rules, *inventory.EquipmentCatalog) {
	t.Helper()
	config := "../../configs/us100"
	c, err := catalog.LoadLoot(filepath.Join(config, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := Parse(c)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := LoadRules(filepath.Join(config, "rules.drop.compat.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog(filepath.Join(config, "equipment.generated.json"), c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	return c, tables, rules, gear
}

func TestHellWaveEnemiesDynamicEntityAndPillarBreakDrops(t *testing.T) {
	c, tables, rules, gear := loadHellLootFixture(t)
	d := &dungeon.Session{
		RunID:       "hell-wave-1",
		Definition:  catalog.DungeonDefinition{ID: 75, BasisLevel: 82},
		Difficulty:  2,
		HellMode:    true,
		HasHellRoom: true,
		HellRoom:    [2]byte{2, 1},
		Room:        catalog.DungeonRoom{X: 2, Y: 1, Map: 23392},
		NextEntity:  4200,
		Loaded:      true,
		Dead:        map[uint16]bool{},
		Monsters: []protocol.DungeonMonster{
			{Entity: 4096, Template: 64001, Level: 82, Rank: 0, CanPass: true}, // non-blocking straggler
			{Entity: 4100, Template: 10618, Level: 82, Rank: 0, Team: 100, SpecialPassiveObject: true},
			{Entity: 4101, Template: 10626, Level: 82, Rank: 0, Team: 100, SpecialPassiveObject: true},
			{Entity: 4102, Template: 15606, Level: 82, Rank: 1, Team: 100, SpecialPassiveObject: true},
			{Entity: 4103, Template: 154, Level: 82, Rank: 5, Team: 100, SpecialPassiveObject: true},
			{Entity: 4104, Template: 127, Level: 82, Rank: 5, Team: 100, SpecialPassiveObject: true},
			{Entity: 4105, Template: 159, Level: 82, Rank: 7, Team: 100, SpecialPassiveObject: true},
		},
	}
	sess := NewSession(c, tables, rules, gear, d.RunID, 1, 1, 10)

	// 1. Pillar break rolls pickable scene drops once per room map.
	pillarRows, err := sess.HellPillarBreak(d, dungeon.TimeGateHellPillarLeft)
	if err != nil {
		t.Fatalf("HellPillarBreak failed: %v", err)
	}
	if len(pillarRows) == 0 {
		t.Fatal("expected non-empty drops from HellPillarBreak")
	}
	for _, row := range pillarRows {
		if _, ok := sess.Objects[row.Object]; !ok {
			t.Fatalf("pillar drop object %d not registered in sess.Objects", row.Object)
		}
	}
	dupRows, err := sess.HellPillarBreak(d, dungeon.TimeGateHellPillarLeft)
	if err != nil || len(dupRows) != 0 {
		t.Fatalf("expected duplicate HellPillarBreak to return nil, got len=%d err=%v", len(dupRows), err)
	}

	// 2. Every attached Hell Demon/APC yields drops (even with GlobalDrop=nil, HellParty=nil),
	// and the final kill bursts Hell Party epics without deadlocking on the CanPass monster.
	for _, eid := range []uint16{4100, 4101, 4102, 4103, 4104, 4105} {
		d.Dead[eid] = true
		rows, err := sess.Death(d, eid)
		if err != nil {
			t.Fatalf("Death(%d) failed: %v", eid, err)
		}
		if len(rows) == 0 {
			t.Fatalf("expected attached Hell enemy %d to drop loot", eid)
		}
	}
	if !sess.hellRoomDropped {
		t.Fatal("expected hellRoomDropped=true after all SPO enemies died (ignoring CanPass)")
	}

	// 3. Dynamic Hell room enemy gets drops instead of erroring.
	const dynID uint16 = 4150
	d.DynamicEntities = map[uint16]bool{dynID: true}
	d.Dead[dynID] = true
	dynRows, err := sess.Death(d, dynID)
	if err != nil {
		t.Fatalf("dynamic Hell enemy Death failed: %v", err)
	}
	if len(dynRows) == 0 {
		t.Fatal("expected dynamic Hell enemy to drop loot")
	}
}

func TestHellPartyBurstHighLevelWithoutGlobalDropAndLeaderFallback(t *testing.T) {
	c, tables, rules, gear := loadHellLootFixture(t)
	lv := byte(c.MaximumGrade)
	if lv < 100 {
		lv = 100
	}
	d := &dungeon.Session{
		RunID:       "hell-high-lv",
		Definition:  catalog.DungeonDefinition{ID: 75, BasisLevel: uint32(lv)},
		Difficulty:  2,
		HellMode:    true,
		HasHellRoom: true,
		HellRoom:    [2]byte{1, 0},
		Room:        catalog.DungeonRoom{X: 1, Y: 0, Map: 21420},
		NextEntity:  4200,
		Loaded:      true,
		Dead:        map[uint16]bool{4100: true, 4101: true, 4102: true, 4105: true},
		Monsters: []protocol.DungeonMonster{
			{Entity: 4100, Template: 10618, Level: lv, Rank: 0, Team: 100, SpecialPassiveObject: true},
			{Entity: 4101, Template: 10626, Level: lv, Rank: 0, Team: 100, SpecialPassiveObject: true},
			{Entity: 4102, Template: 15606, Level: lv, Rank: 1, Team: 100, SpecialPassiveObject: true},
			{Entity: 4103, Template: 154, Level: lv, Rank: 5, Team: 100, SpecialPassiveObject: true}, // skipped by unpatched case 5
			{Entity: 4104, Template: 127, Level: lv, Rank: 5, Team: 100, SpecialPassiveObject: true}, // skipped by unpatched case 5
			{Entity: 4105, Template: 159, Level: lv, Rank: 7, Team: 100, SpecialPassiveObject: true},
		},
	}
	sess := NewSession(c, tables, rules, gear, d.RunID, 1, 1, 10)
	// Must clamp rollLevel cleanly even when GlobalDrop==nil && HellParty==nil,
	// and trigger leader fallback burst when 4/6 SPO enemies are dead and Rank 7 dies.
	rows, err := sess.Death(d, 4105)
	if err != nil {
		t.Fatalf("high-level Hell Death failed: %v", err)
	}
	if len(rows) < 3 {
		t.Fatalf("expected APC + Hell burst drops (>=3 rows), got %d", len(rows))
	}
	if !sess.hellRoomDropped {
		t.Fatal("expected leader fallback to set hellRoomDropped=true")
	}
}

func TestInfernoBossKillBurstsWithStragglersAndGuidancePillarBurst(t *testing.T) {
	c, tables, rules, gear := loadHellLootFixture(t)
	// 1. Boss kill in dedicated Inferno boss room must trigger burst even if a normal mob is still alive.
	d := &dungeon.Session{
		RunID: "inferno-boss-race",
		Definition: catalog.DungeonDefinition{
			ID:         7527,
			BasisLevel: 80,
			Script: catalog.ScriptRecord{
				Cells: []pvf.Token{{Type: 3, Text: "[hell dungeon]"}, {Type: 0, Value: 1}, {Type: 3, Text: "[inferno dungeon]"}},
			},
		},
		Maze:        catalog.DungeonMaze{Start: [2]byte{0, 0}, Boss: [2]byte{1, 0}},
		Difficulty:  2,
		HellMode:    true,
		HasHellRoom: true,
		HellRoom:    [2]byte{1, 0},
		Room:        catalog.DungeonRoom{X: 1, Y: 0, Map: 80297, Boss: true},
		NextEntity:  4200,
		Loaded:      true,
		Dead:        map[uint16]bool{4096: true},
		Monsters: []protocol.DungeonMonster{
			{Entity: 4096, Template: 80001, Level: 80, Rank: 3, Team: 100}, // boss
			{Entity: 4097, Template: 80002, Level: 80, Rank: 0, Team: 100}, // surviving straggler
		},
	}
	sess := NewSession(c, tables, rules, gear, d.RunID, 1, 1, 10)
	if _, err := sess.Death(d, 4096); err != nil {
		t.Fatalf("inferno boss Death failed: %v", err)
	}
	if !sess.hellRoomDropped {
		t.Fatal("expected Inferno boss kill to burst Hell drops even with surviving straggler")
	}

	// 2. GuidancePillarBurst is idempotent, awards Lv.100 gear + gold + Wisdom Crystal Fragments,
	// and is NOT prematurely consumed by killing preceding mobs in an embedded-pillar Wisdom boss room.
	wd := &dungeon.Session{
		RunID: "guidance-live-burst",
		Definition: catalog.DungeonDefinition{
			ID:          catalog.WisdomDungeonID,
			BasisLevel:  135,
			DungeonType: "guidance of wisdom",
		},
		Maze:        catalog.DungeonMaze{Start: [2]byte{0, 0}, Boss: [2]byte{1, 0}},
		HellMode:    true,
		HasHellRoom: true,
		HellRoom:    [2]byte{1, 0},
		Room:        catalog.DungeonRoom{X: 1, Y: 0, Map: catalog.WisdomDungeonBoss, Boss: true},
		NextEntity:  4200,
		Loaded:      true,
		Dead:        map[uint16]bool{4096: true},
		Monsters:    []protocol.DungeonMonster{{Entity: 4096, Template: 109010636, Level: 100, Rank: 0, Team: 100}},
		HellPillarTemplates: map[uint32]bool{
			109054514: true,
		},
	}
	wsess := NewSession(c, tables, rules, gear, wd.RunID, 1, 1, 10)
	if _, err := wsess.Death(wd, 4096); err != nil {
		t.Fatalf("preceding Wisdom mob Death failed: %v", err)
	}
	if wsess.hellRoomDropped {
		t.Fatal("preceding mob in embedded-pillar Guidance boss room must NOT consume hellRoomDropped before pillar breaks")
	}
	rows, err := wsess.GuidancePillarBurst(wd)
	if err != nil {
		t.Fatalf("GuidancePillarBurst failed: %v", err)
	}
	if len(rows) < 3 {
		t.Fatalf("expected >=3 scene drops from GuidancePillarBurst (gold + epics + optional fragment/soul), got %d", len(rows))
	}
	if again, err := wsess.GuidancePillarBurst(wd); err != nil || len(again) != 0 {
		t.Fatalf("expected duplicate GuidancePillarBurst to return nil, got len=%d err=%v", len(again), err)
	}
}
