package quest

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

func TestBuildIndexParsesQuestDropRules(t *testing.T) {
	qc, err := catalog.LoadQuests(filepath.Join("..", "..", "configs", "us100", "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	idx := BuildIndex(qc)

	// Q3229 ("寻找炼金术师") has [monster reward item] for mobs 400 and 401 in dungeon 31.
	for _, mob := range []uint32{400, 401} {
		found := false
		for _, r := range idx.ByMonsterDrop[mob] {
			if r.QuestID == 3229 && r.Dungeon == 31 && r.Item == 10164820 && r.Amount == 1 && r.RatePercent == 100 && r.Cap == 25 {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected Q3229 drop rule indexed under monster %d, got %+v", mob, idx.ByMonsterDrop[mob])
		}
	}

	// Q158 has [enemy reward item] enemyType=1 for monster 62110 in dungeon 53.
	found158 := false
	for _, r := range idx.ByMonsterDrop[62110] {
		if r.QuestID == 158 && r.EnemyType == 1 && r.Dungeon == 53 && r.Item == 10089420 {
			found158 = true
			break
		}
	}
	if !found158 {
		t.Fatalf("expected Q158 [enemy reward item] rule indexed under 62110, got %+v", idx.ByMonsterDrop[62110])
	}

	// Q3545 / Q3735 have [enemy reward item] enemyType=3 for passive objects 8963 and 16111.
	if len(idx.ByPassiveDrop[8963]) == 0 || !slices.ContainsFunc(idx.ByPassiveDrop[8963], func(r QuestDropRule) bool {
		return r.QuestID == 3545 && r.Dungeon == 84 && r.Item == 10164802 && r.Cap == 20
	}) {
		t.Fatalf("expected Q3545 passive drop rule under 8963, got %+v", idx.ByPassiveDrop[8963])
	}
	if len(idx.ByPassiveDrop[16111]) == 0 || !slices.ContainsFunc(idx.ByPassiveDrop[16111], func(r QuestDropRule) bool {
		return r.QuestID == 3735 && r.Dungeon == 102 && r.Item == 10164801 && r.Cap == 15
	}) {
		t.Fatalf("expected Q3735 passive drop rule under 16111, got %+v", idx.ByPassiveDrop[16111])
	}
}

func TestQuestDropsForKillAndPassiveObjectRespectQuestAndCap(t *testing.T) {
	ctx := context.Background()
	store, svc, prof, progSvc, qc := setupNonEpicQuestHarness(t)
	accID, err := store.DevelopmentAccount(ctx, "quest_drop_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	rawState, err := json.Marshal(struct {
		Level      byte   `json:"level"`
		Experience uint64 `json:"experience"`
		SourceSHA  string `json:"source_sha256"`
	}{40, progSvc.Catalog.Thresholds[38], p0.RawSHA256})
	if err != nil {
		t.Fatal(err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "DropTester",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	run := &dungeon.Session{
		RunID:      "11111111111111111111111111111111",
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 31},
		Room:       catalog.DungeonRoom{Map: 91311},
		Monsters:   []protocol.DungeonMonster{{Entity: 4096, Template: 400}},
		Dead:       map[uint16]bool{4096: true},
	}

	// 1. Not accepted yet -> no drop.
	drops, err := svc.QuestDropsForKill(ctx, role, run, 4096, nil)
	if err != nil || len(drops) != 0 {
		t.Fatalf("expected 0 drops before accepting Q3229, got %+v err=%v", drops, err)
	}

	// Pre-complete prerequisite Q3228, then accept Q3229.
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, 3228), map[string]any{
			"character_id":   role.ID,
			"quest_id":       3228,
			"config_version": qc.Source.Checksum,
			"status":         "completed",
			"completed_at":   "2026-12-06T00:00:00Z",
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Accept(ctx, role, 3229); err != nil {
		t.Fatalf("Accept 3229: %v", err)
	}

	// 2. Wrong dungeon -> no drop.
	wrongRun := &dungeon.Session{
		RunID:      "22222222222222222222222222222222",
		Loaded:     true,
		Definition: catalog.DungeonDefinition{ID: 32},
		Room:       catalog.DungeonRoom{Map: 91321},
		Monsters:   []protocol.DungeonMonster{{Entity: 4096, Template: 400}},
		Dead:       map[uint16]bool{4096: true},
	}
	drops, err = svc.QuestDropsForKill(ctx, role, wrongRun, 4096, nil)
	if err != nil || len(drops) != 0 {
		t.Fatalf("expected 0 drops in wrong dungeon 32, got %+v err=%v", drops, err)
	}

	// 3. Correct dungeon & mob -> drops 10164820 x1.
	drops, err = svc.QuestDropsForKill(ctx, role, run, 4096, nil)
	if err != nil || len(drops) != 1 || drops[0].Template != 10164820 || drops[0].Amount != 1 {
		t.Fatalf("expected 10164820 x1, got %+v err=%v", drops, err)
	}

	// 4. Pending unpicked drops + bag items respect cap 25.
	bagState, err := inventory.SaveBag(role.State, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 177, Template: 10164820, Amount: 20}},
	})
	if err != nil {
		t.Fatal(err)
	}
	role.State = bagState
	drops, err = svc.QuestDropsForKill(ctx, role, run, 4096, map[uint32]uint32{10164820: 4})
	if err != nil || len(drops) != 1 || drops[0].Amount != 1 {
		t.Fatalf("expected 1 more drop at 20+4=24/25, got %+v err=%v", drops, err)
	}
	drops, err = svc.QuestDropsForKill(ctx, role, run, 4096, map[uint32]uint32{10164820: 5})
	if err != nil || len(drops) != 0 {
		t.Fatalf("expected 0 drops once bag+pending hits cap 25, got %+v err=%v", drops, err)
	}
}
