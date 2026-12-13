package main

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func TestAwakeningInDungeonFinishSyncsAppearanceOnLeaveDungeon(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join("..", "..", "configs", "us100")

	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	dc, err := catalog.LoadDungeons(filepath.Join(dir, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	wc, err := catalog.LoadWorld(filepath.Join(dir, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	chars, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	tree, err := character.LoadLearningCatalog(filepath.Join(dir, "skills.generated.json"), chars.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression(filepath.Join(dir, "progression.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progRules, err := progression.LoadRules(filepath.Join(dir, "rules.experience.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(dir, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(dir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(filepath.Join(dir, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "awak_flow.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	accID, err := store.DevelopmentAccount(ctx, "awk_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := chars.Professions[0]
	rawState, err := json.Marshal(character.State{
		Level:         59,
		Experience:    progCat.Thresholds[57],
		Advancement:   5,
		Awakening:     0,
		SourcePath:    p0.Path,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1", Gold: 1000})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "Ghost59",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	charSvc, err := character.New(store, chars, character.Rules{MaxCharacters: 16, InitialLevel: 1})
	if err != nil {
		t.Fatal(err)
	}
	charSvc.Learning = tree
	charSvc.V224 = true
	qSvc := &quest.Service{
		Store:       store,
		Catalog:     qc,
		Professions: chars,
		Progression: &character.ProgressionService{Store: store, Catalog: progCat, Professions: chars, Rules: progRules},
		Inventory:   &inventory.Awarder{Catalog: lootCat, Rules: bagRules, Equipment: eqCat},
	}

	// Mark Q3356 complete, accept Q7102 (Ghostblade 1st Awakening [clear map] 53546).
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, 3356), map[string]any{
			"character_id":   role.ID,
			"quest_id":       3356,
			"status":         "completed",
			"progress":       0,
			"config_version": qc.Source.Checksum,
			"progress_model": quest.SingleClearMap,
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := qSvc.Accept(ctx, role, 7102); err != nil {
		t.Fatalf("Accept(7102): %v", err)
	}

	dummyRun := &dungeon.Session{
		RunID:      "0102030405060708090a0b0c0d0e0f10",
		Definition: catalog.DungeonDefinition{ID: 7123, BasisLevel: 50},
		Maze:       catalog.DungeonMaze{Index: 46, Quest: 7102, Boss: [2]byte{2, 1}, Rooms: []catalog.DungeonRoom{{X: 2, Y: 1, Map: 53546, Boss: true}}},
		Room:       catalog.DungeonRoom{X: 2, Y: 1, Map: 53546, Boss: true},
		Loaded:     true,
		Monsters:   []protocol.DungeonMonster{{Entity: 0x1001, Rank: 8, Team: 100, Template: 2005}},
		Dead:       map[uint16]bool{},
		Visited:    map[uint32][]protocol.DungeonMonster{53546: {{Entity: 0x1001, Rank: 8, Team: 100, Template: 2005}}},
	}
	if _, err := dummyRun.ConfirmDeath(0x1001, 65535, 10); err != nil {
		t.Fatalf("ConfirmDeath: %v", err)
	}
	if !dummyRun.Completed() {
		t.Fatal("expected dummy 7123 run to be completed")
	}
	if _, err := qSvc.MapClear(ctx, role, dummyRun, dc.Source.Checksum); err != nil {
		t.Fatalf("MapClear(7102): %v", err)
	}

	w := &worldSession{
		service:       &world.Service{Store: store, Catalog: wc},
		account:       accID,
		role:          role,
		level:         59,
		state:         storage.WorldState{Position: storage.WorldPosition{Town: 39, Area: 5, X: 200, Y: 250}},
		dungeons:      &dc,
		characters:    charSvc,
		quests:        qSvc,
		progression:   qSvc.Progression,
		activeDungeon: dummyRun,
	}

	finishPlan, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 7102, Option: 1, RewardSelection: 65535})
	if err != nil {
		t.Fatalf("finishQuest(7102): %v", err)
	}
	var st character.State
	if err := json.Unmarshal(w.role.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.Awakening != 1 {
		t.Fatalf("expected Awakening=1 after Q7102, got %d", st.Awakening)
	}
	if !hasPacket(finishPlan, 0, 19) {
		t.Fatal("expected NOTI 19 (skills updated) on in-dungeon Q7102 finish")
	}
	for _, pkt := range finishPlan {
		if pkt.Kind == 0 && pkt.ID == 19 {
			requireAdvancementSkillRank(t, pkt.Payload, 297, 2) // Lv59 Ghostblade 1A active (冥夜鬼天杀)
			requireAdvancementSkillRank(t, pkt.Payload, 281, 1)
			requireAdvancementSkillRank(t, pkt.Payload, 305, 1)
		}
		if pkt.Name == "quest_awakening_appearance_updated" {
			t.Fatal("unexpected quest_awakening_appearance_updated while still inside active dungeon")
		}
	}
	if !w.pendingAppearanceSync {
		t.Fatal("expected pendingAppearanceSync=true after in-dungeon awakening finish")
	}

	// Simulate settlement exit returning to town.
	w.activeDungeon = nil
	leavePlan, err := w.leaveDungeon()
	if err != nil {
		t.Fatalf("leaveDungeon: %v", err)
	}
	if w.pendingAppearanceSync {
		t.Fatal("expected pendingAppearanceSync cleared after leaveDungeon")
	}
	var noti2 []byte
	var gotSkills bool
	for _, pkt := range leavePlan {
		if pkt.Name == "dungeon_return_appearance_updated" && pkt.Kind == 0 && pkt.ID == 2 {
			noti2 = pkt.Payload
		}
		if pkt.Name == "dungeon_return_awakening_skills_updated" && pkt.Kind == 0 && pkt.ID == 19 {
			gotSkills = true
		}
	}
	if len(noti2) == 0 {
		t.Fatal("expected dungeon_return_appearance_updated (NOTI 2) on leaveDungeon after awakening finish")
	}
	if !gotSkills {
		t.Fatal("expected dungeon_return_awakening_skills_updated (NOTI 19) on leaveDungeon after awakening finish")
	}
	wantProbe, err := charSvc.EntryBasicProbe(w.role, w.channelCtx)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(noti2, wantProbe) {
		t.Fatalf("dungeon_return_appearance_updated mismatch against EntryBasicProbe")
	}
	wantGrow := byte(1<<4) | 5 // Awakening=1, Advancement=5
	nameOff := bytes.Index(noti2, []byte("Ghost59"))
	if nameOff < 0 || nameOff+len("Ghost59")+2 >= len(noti2) || noti2[nameOff+len("Ghost59")+1] != wantGrow {
		t.Fatalf("expected NOTI 2 grow byte 0x%02x (awk=1,adv=5) after name at %d, payload=%x", wantGrow, nameOff, noti2)
	}
}

func TestAwakeningDungeonsResolveFromLocalInnerPVF(t *testing.T) {
	pvfPath := discoverInnerPVF(filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json"))
	if pvfPath == "" {
		t.Skip("local inner PVF archive not present; skipping live PVF awakening check")
	}
	dc, err := catalog.LoadDungeons(filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	resolver := newPVFDungeonResolver(pvfPath)
	if resolver == nil {
		t.Fatalf("expected resolver for %s", pvfPath)
	}

	checks := []struct {
		name      string
		worldmap  uint32
		level     byte
		questID   uint16
		dungeonID uint32
	}{
		{"1st Awakening Ghostblade", 7, 50, 7102, 7123},
		{"2nd Awakening Realize Yellow Dragon", 16, 75, 5163, 123},
		{"2nd Awakening Realize Blue Dragon", 16, 75, 5165, 124},
		{"2nd Awakening Shonan Black Dragon", 17, 75, 5166, 5100},
		{"3rd Neo Awakening Room of Memory 2", 186, 100, 6422, 100000194},
	}
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			status := map[uint16]string{tc.questID: "accepted"}
			accepted := map[uint16]bool{tc.questID: true}
			rows := gateRowsWithResolver(&dc, resolver, tc.worldmap, tc.level, status)
			var foundRow bool
			for _, r := range rows {
				if r.ID == tc.dungeonID {
					foundRow = true
					break
				}
			}
			if !foundRow {
				t.Fatalf("dungeon %d missing from worldmap %d gate rows for accepted Q%d", tc.dungeonID, tc.worldmap, tc.questID)
			}
			overlay, err := resolver.ResolveForSelection(dc.Source, dc.Gates, tc.dungeonID, accepted)
			if err != nil {
				t.Fatalf("ResolveForSelection(%d, Q%d): %v", tc.dungeonID, tc.questID, err)
			}
			sess, err := dungeon.Select(*overlay, protocol.DungeonSelection{ID: tc.dungeonID}, tc.level, accepted)
			if err != nil || sess == nil {
				t.Fatalf("Select(%d, Q%d): %v", tc.dungeonID, tc.questID, err)
			}
		})
	}
}
