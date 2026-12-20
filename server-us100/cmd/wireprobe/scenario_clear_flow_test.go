package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func makeCmd39Death(entity uint32, killer uint16) []byte {
	p := make([]byte, 112)
	binary.LittleEndian.PutUint32(p[0:4], entity)
	binary.LittleEndian.PutUint16(p[4:6], killer)
	return p
}

func makeCmd33Check(questID uint16) []byte {
	p := make([]byte, 8)
	binary.LittleEndian.PutUint16(p[0:2], 33)
	binary.LittleEndian.PutUint16(p[2:4], questID)
	return p
}

func setupScenarioTestWorld(t *testing.T, level int, completedQuests []uint16, acceptedQuest uint16) (*worldSession, context.Context) {
	t.Helper()
	ctx := context.Background()
	dir := filepath.Join("..", "..", "configs", "us100")
	dc, err := catalog.LoadDungeons(filepath.Join(dir, "dungeons.generated.json"))
	if err != nil {
		t.Fatalf("load dungeons: %v", err)
	}
	qc, err := catalog.LoadQuests(filepath.Join(dir, "quests.generated.json"))
	if err != nil {
		t.Fatalf("load quests: %v", err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(dir, "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "scenario.db")})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	accID, err := store.DevelopmentAccount(ctx, "scenario_tester")
	if err != nil {
		t.Fatalf("dev account: %v", err)
	}
	p0 := prof.Professions[0]
	rawState, err := json.Marshal(character.State{
		Level:         byte(level),
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1", Gold: 1000})
	if err != nil {
		t.Fatalf("save bag: %v", err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "ScenarioHero",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatalf("create char: %v", err)
	}
	role.WireID = 10

	qSvc := &quest.Service{Store: store, Catalog: qc, Professions: prof}
	if len(completedQuests) > 0 {
		if err := store.Database().Mutate(func(tx *db100.Tx) error {
			for _, cid := range completedQuests {
				en := qSvc.Index().Entries[uint32(cid)]
				model := quest.SingleClearMap
				if en != nil && en.Model != "" {
					model = en.Model
				}
				if err := tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, cid), map[string]any{
					"character_id":   role.ID,
					"quest_id":       int(cid),
					"status":         "completed",
					"progress":       0,
					"config_version": qc.Source.Checksum,
					"progress_model": model,
				}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("mark prereqs completed: %v", err)
		}
	}
	if acceptedQuest != 0 {
		if _, err := qSvc.Accept(ctx, role, acceptedQuest); err != nil {
			t.Fatalf("accept quest %d: %v", acceptedQuest, err)
		}
	}

	w := &worldSession{
		account:  accID,
		role:     role,
		level:    byte(level),
		dungeons: &dc,
		quests:   qSvc,
	}
	return w, ctx
}

func hasPacket(plan []outboundPacket, kind byte, id uint16) bool {
	for _, p := range plan {
		if p.Kind == kind && p.ID == id {
			return true
		}
	}
	return false
}

func questProgressInActive(t *testing.T, ctx context.Context, qSvc *quest.Service, role storage.Character, qid uint16) (uint32, bool) {
	t.Helper()
	active, err := qSvc.Active(ctx, role)
	if err != nil {
		t.Fatalf("active quests: %v", err)
	}
	for _, a := range active {
		if a.ID == qid {
			return a.Progress, true
		}
	}
	return 0, false
}

// TestQuest3191LiveReplayClearsAndUpdatesTrigger reproduces the live report for
// Quest 3191 (Dungeon 15 Maze 6 Map 57981) end-to-end through wireprobe.
func TestQuest3191LiveReplayClearsAndUpdatesTrigger(t *testing.T) {
	w, ctx := setupScenarioTestWorld(t, 29, []uint16{3190}, 3191)
	s, err := dungeon.Select(*w.dungeons, protocol.DungeonSelection{ID: 15}, 29, map[uint16]bool{3191: true})
	if err != nil {
		t.Fatalf("select dungeon 15: %v", err)
	}
	s.Loaded = true
	for _, m := range s.Monsters {
		if _, err := s.ConfirmDeath(uint32(m.Entity), 65535, w.role.WireID); err != nil {
			t.Fatalf("clear room 57980: %v", err)
		}
	}
	s, err = s.Move(*w.dungeons, [2]byte{0, 0})
	if err != nil {
		t.Fatalf("move to boss room 57981: %v", err)
	}
	s.Loaded = true
	w.activeDungeon = s

	// Cutscene kills dummy boss 63821 (entity 0x1003) with killer 0xFFFF.
	var bossEntity uint32
	for _, m := range s.Monsters {
		if m.Rank == 3 && m.Template == 63821 {
			bossEntity = uint32(m.Entity)
		}
	}
	plan, err := w.monsterDeath(makeCmd39Death(bossEntity, 65535))
	if err != nil {
		t.Fatalf("monsterDeath(3191 dummy boss): %v", err)
	}
	if !hasPacket(plan, 1, 39) || !hasPacket(plan, 0, 38) || !hasPacket(plan, 0, 291) || !hasPacket(plan, 0, 31) {
		t.Fatalf("expected CMD39 ack + NOTI38 + NOTI291 + NOTI31, got %+v", plan)
	}
	if hasPacket(plan, 0, 115) {
		t.Fatal("unexpected NOTI 115 boss_check_confirmed for script-killed dummy boss")
	}
	prog, ok := questProgressInActive(t, ctx, w.quests, w.role, 3191)
	if !ok || prog != 0 {
		t.Fatalf("expected quest 3191 progress=0, got ok=%v progress=%d", ok, prog)
	}

	// Client also sends CMD 33 (2100 770c 0000 0000) right after boss death;
	// verify it no longer fails with quest_interaction_refused.
	if _, err := w.questInteraction(makeCmd33Check(3191)); err != nil {
		t.Fatalf("in-dungeon CMD 33 for clear-map quest 3191 refused: %v", err)
	}
}

// TestQuest3470DummyBossHuntCreditsAndClears verifies that Quest 3470
// ([hunt monster] 75100, which is a [dummy] [boss] in map 70349) both credits
// the hunt objective and clears the dungeon when destroyed with killer=0xFFFF.
func TestQuest3470DummyBossHuntCreditsAndClears(t *testing.T) {
	w, ctx := setupScenarioTestWorld(t, 60, []uint16{3469}, 3470)
	s, err := dungeon.Select(*w.dungeons, protocol.DungeonSelection{ID: 160}, 60, map[uint16]bool{3470: true})
	if err != nil {
		t.Fatalf("select dungeon 160 q3470: %v", err)
	}
	s.Loaded = true
	for _, m := range s.Monsters {
		if !m.NonCombat {
			if _, err := s.ConfirmDeath(uint32(m.Entity), w.role.WireID, w.role.WireID); err != nil {
				t.Fatalf("clear start room: %v", err)
			}
		}
	}
	s, err = s.Move(*w.dungeons, [2]byte{1, 0})
	if err != nil {
		t.Fatalf("move to boss room 70349: %v", err)
	}
	s.Loaded = true
	w.activeDungeon = s

	var bossEntity uint32
	for _, m := range s.Monsters {
		if m.Template == 75100 {
			bossEntity = uint32(m.Entity)
		}
	}
	if bossEntity == 0 {
		t.Fatalf("missing dummy boss 75100 in map 70349")
	}
	plan, err := w.monsterDeath(makeCmd39Death(bossEntity, 65535))
	if err != nil {
		t.Fatalf("monsterDeath(75100): %v", err)
	}
	if !hasPacket(plan, 0, 31) || !hasPacket(plan, 0, 291) {
		t.Fatalf("expected NOTI 291 + NOTI 31, got %+v", plan)
	}
	prog, ok := questProgressInActive(t, ctx, w.quests, w.role, 3470)
	if !ok || prog != 0 {
		t.Fatalf("expected quest 3470 progress=0, got ok=%v progress=%d", ok, prog)
	}
}

// TestQuest3205PassiveObjectBossRoomCreditsAndClears verifies that destroying
// passive object 80458 (CMD 39 Entity=80458, Killer=0xFFFF) in Map 53493
// credits Quest 3205 and completes the passive-object-only boss room.
func TestQuest3205PassiveObjectBossRoomCreditsAndClears(t *testing.T) {
	w, ctx := setupScenarioTestWorld(t, 40, []uint16{3204}, 3205)
	s, err := dungeon.Select(*w.dungeons, protocol.DungeonSelection{ID: 25}, 40, map[uint16]bool{3205: true})
	if err != nil {
		t.Fatalf("select dungeon 25 q3205: %v", err)
	}
	// Walk directly to boss room 53493 along the maze path.
	for _, xy := range [][2]byte{{3, 0}, {3, 1}, {2, 1}, {2, 0}, {1, 0}, {0, 0}} {
		s.Loaded = true
		for _, m := range s.Monsters {
			if !m.NonCombat {
				if _, err := s.ConfirmDeath(uint32(m.Entity), w.role.WireID, w.role.WireID); err != nil {
					t.Fatalf("clear room %d: %v", s.Room.Map, err)
				}
			}
		}
		s, err = s.Move(*w.dungeons, xy)
		if err != nil {
			t.Fatalf("move to %v: %v", xy, err)
		}
	}
	if s.Room.Map != 53493 {
		t.Fatalf("expected boss room 53493, got %d", s.Room.Map)
	}
	s.Loaded = true
	w.activeDungeon = s

	// Breaking a decorative passive object (709) acknowledges without clearing the boss room.
	decorPlan, err := w.monsterDeath(makeCmd39Death(709, 65535))
	if err != nil {
		t.Fatalf("decorative passive object 709 death failed: %v", err)
	}
	if !hasPacket(decorPlan, 1, 39) || hasPacket(decorPlan, 0, 31) {
		t.Fatalf("decorative object 709 should ack without clearing boss room: %+v", decorPlan)
	}

	// Breaking the quest target passive object (80458) credits Q3205 and clears the dungeon.
	plan, err := w.monsterDeath(makeCmd39Death(80458, 65535))
	if err != nil {
		t.Fatalf("target passive object 80458 death failed: %v", err)
	}
	if !hasPacket(plan, 1, 39) || !hasPacket(plan, 0, 291) || !hasPacket(plan, 0, 31) {
		t.Fatalf("expected CMD39 ack + NOTI291 + NOTI31 for Q3205, got %+v", plan)
	}
	prog, ok := questProgressInActive(t, ctx, w.quests, w.role, 3205)
	if !ok || prog != 0 {
		t.Fatalf("expected quest 3205 progress=0, got ok=%v progress=%d", ok, prog)
	}
}

// TestInDungeonCinematicQuestInteractionAllowed verifies that CMD 33 for an
// in-dungeon [look cinematic] epic quest (3272) succeeds while activeDungeon != nil,
// whereas town-only [meet npc] quests still require being in town.
func TestInDungeonCinematicQuestInteractionAllowed(t *testing.T) {
	w, _ := setupScenarioTestWorld(t, 45, []uint16{3271}, 3272)
	w.activeDungeon = &dungeon.Session{Loaded: true}

	plan, err := w.questInteraction(makeCmd33Check(3272))
	if err != nil || !hasPacket(plan, 0, 291) {
		t.Fatalf("expected in-dungeon CMD 33 for look-cinematic quest 3272 to emit NOTI 291, got plan=%+v err=%v", plan, err)
	}

	// Town [meet npc] quest 3161 must still be refused inside a dungeon.
	if _, err := w.questInteraction(makeCmd33Check(3161)); err == nil {
		t.Fatal("expected town meet-npc quest 3161 to be refused while inside an active dungeon")
	}
}

// TestQuest3447DestroyObjectClearConditionCompletesAndCredits verifies that
// Dungeon 7156 (Quest 3447 [condition under clear]) completes when passive
// object 69292 from [clear condition] [destroy object] is destroyed in 70185,
// emitting NOTI 291 + NOTI 31 and settling Quest 3447.
func TestQuest3447DestroyObjectClearConditionCompletesAndCredits(t *testing.T) {
	w, ctx := setupScenarioTestWorld(t, 63, []uint16{3446}, 3447)

	def, err := catalog.ParseDungeon(7156, catalog.ScriptRecord{
		Path: "dungeon/cataclysm/act9/distortional_dimension.dgn",
		Cells: []pvf.Token{
			{Type: 3, Text: "[minimum required level]"}, {Type: 0, Value: 54},
			{Type: 3, Text: "[basis level]"}, {Type: 0, Value: 57},
			{Type: 3, Text: "[maze info]"},
			{Type: 3, Text: "[quest connection]"}, {Type: 0, Value: 0}, {Type: 0, Value: 3447}, {Type: 0, Value: -1},
			{Type: 3, Text: "[clear condition]"},
			{Type: 3, Text: "[destroy object]"}, {Type: 0, Value: 69292}, {Type: 0, Value: 1},
			{Type: 3, Text: "[/clear condition]"},
			{Type: 3, Text: "[size]"}, {Type: 0, Value: 2}, {Type: 0, Value: 1},
			{Type: 3, Text: "[map specification]"},
			{Type: 6, Text: "map"}, {Type: 0, Value: 0}, {Type: 0, Value: 0}, {Type: 0, Value: 70184},
			{Type: 6, Text: "boss"}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 70185},
			{Type: 3, Text: "[/map specification]"},
			{Type: 3, Text: "[start map]"}, {Type: 0, Value: 0}, {Type: 0, Value: 0}, {Type: 3, Text: "[/start map]"},
			{Type: 3, Text: "[boss map]"}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 3, Text: "[/boss map]"},
		},
	})
	if err != nil {
		t.Fatalf("ParseDungeon(7156): %v", err)
	}
	w.dungeons.Dungeons[7156] = def
	w.dungeons.Maps[70184] = catalog.ScriptRecord{}
	w.dungeons.Maps[70185] = catalog.ScriptRecord{
		Cells: []pvf.Token{
			{Type: 3, Text: "[passive object]"},
			{Type: 0, Value: 709}, {Type: 0, Value: 100}, {Type: 0, Value: 100}, {Type: 0, Value: 0},
			{Type: 0, Value: 69292}, {Type: 0, Value: 476}, {Type: 0, Value: 234}, {Type: 0, Value: 0},
			{Type: 3, Text: "[/passive object]"},
		},
	}

	s, err := dungeon.Select(*w.dungeons, protocol.DungeonSelection{ID: 7156}, 63, map[uint16]bool{3447: true})
	if err != nil {
		t.Fatalf("select dungeon 7156 q3447: %v", err)
	}
	s.Loaded = true
	s, err = s.Move(*w.dungeons, [2]byte{1, 0})
	if err != nil {
		t.Fatalf("move to boss room 70185: %v", err)
	}
	s.Loaded = true
	w.activeDungeon = s

	// Breaking an unrelated passive object acknowledges without completing or crediting Q3447.
	decorPlan, err := w.monsterDeath(makeCmd39Death(709, 65535))
	if err != nil {
		t.Fatalf("decorative object 709 death failed: %v", err)
	}
	if !hasPacket(decorPlan, 1, 39) || hasPacket(decorPlan, 0, 31) {
		t.Fatalf("decorative object 709 should ack without clearing dungeon: %+v", decorPlan)
	}
	if prog, ok := questProgressInActive(t, ctx, w.quests, w.role, 3447); !ok || prog != 1 {
		t.Fatalf("expected quest 3447 progress=1 before 69292 destroyed, got ok=%v progress=%d", ok, prog)
	}

	// Destroying clear-condition object 69292 settles Q3447 and emits NOTI 291 + NOTI 31.
	plan, err := w.monsterDeath(makeCmd39Death(69292, 65535))
	if err != nil {
		t.Fatalf("clear-condition object 69292 death failed: %v", err)
	}
	if !hasPacket(plan, 1, 39) || !hasPacket(plan, 0, 291) || !hasPacket(plan, 0, 31) {
		t.Fatalf("expected CMD39 ack + NOTI291 + NOTI31 for D7156/Q3447, got %+v", plan)
	}
	if prog, ok := questProgressInActive(t, ctx, w.quests, w.role, 3447); !ok || prog != 0 {
		t.Fatalf("expected quest 3447 progress=0 after clear, got ok=%v progress=%d", ok, prog)
	}
}
