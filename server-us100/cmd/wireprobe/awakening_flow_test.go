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
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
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

func TestDarkKnightAndCreatorFullAwakeningSeriesEndToEnd(t *testing.T) {
	pvfPath := discoverInnerPVF(filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json"))
	if pvfPath == "" {
		t.Skip("local inner PVF archive not present; skipping end-to-end gaiden awakening test")
	}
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
	resolver := newPVFDungeonResolver(pvfPath)
	if resolver == nil {
		t.Fatalf("expected resolver for %s", pvfPath)
	}

	type profSpec struct {
		name         string
		prof         byte
		q1A          uint16
		q1AFallbacks []uint16
		q2AChain     [6]uint16 // meet 126, seek 3051x5, clear 95265, seek 3052x5, clear 95266, clear 95264
		obsolete2A   []uint16
		learn3A      []uint16
		hasCombos    bool
	}
	specs := []profSpec{
		{
			name:         "DarkKnight",
			prof:         9,
			q1A:          3423,
			q1AFallbacks: []uint16{2680},
			q2AChain:     [6]uint16{5135, 6867, 6868, 6869, 6870, 5138},
			obsolete2A:   []uint16{266, 267, 268},
			learn3A:      []uint16{269, 270, 271},
			hasCombos:    true,
		},
		{
			name:         "Creator",
			prof:         10,
			q1A:          3424,
			q1AFallbacks: []uint16{2680, 5835},
			q2AChain:     [6]uint16{5139, 6871, 6872, 6873, 6874, 5142},
			obsolete2A:   []uint16{281, 282, 283},
			learn3A:      []uint16{407, 409, 411},
			hasCombos:    false,
		},
	}

	encodeAreaChange := func(town, area uint32, x, y uint16, flag byte, prevTown uint32, prevArea uint16) []byte {
		b := make([]byte, 24)
		binary.LittleEndian.PutUint32(b[0:], town)
		binary.LittleEndian.PutUint32(b[4:], area)
		binary.LittleEndian.PutUint16(b[8:], x)
		binary.LittleEndian.PutUint16(b[10:], y)
		b[12] = flag
		binary.LittleEndian.PutUint32(b[13:], prevTown)
		binary.LittleEndian.PutUint16(b[17:], prevArea)
		return b
	}
	encodePos := func(x, y uint16) []byte {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint16(b[0:], x)
		binary.LittleEndian.PutUint16(b[2:], y)
		b[4] = 0
		binary.LittleEndian.PutUint16(b[5:], 100)
		return b
	}
	encodeQuestCheck := func(qid uint16, subSlot byte) []byte {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint16(b[0:], 33)
		binary.LittleEndian.PutUint16(b[2:], qid)
		b[4] = subSlot
		return b
	}
	encodeDungeonSelect := func(did uint32, qid uint16) []byte {
		b := make([]byte, 32)
		binary.LittleEndian.PutUint32(b[0:], did)
		b[4] = 0
		binary.LittleEndian.PutUint16(b[9:], 65535)
		binary.LittleEndian.PutUint32(b[16:], uint32(qid))
		return b
	}

	for _, sp := range specs {
		t.Run(sp.name, func(t *testing.T) {
			ctx := context.Background()
			store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "gaiden.db")})
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			accID, err := store.DevelopmentAccount(ctx, "gaiden_"+sp.name)
			if err != nil {
				t.Fatal(err)
			}
			pdef := chars.Professions[sp.prof]
			rawState, err := json.Marshal(character.State{
				Level:           100,
				Experience:      progCat.Thresholds[98],
				Advancement:     0,
				Awakening:       0,
				SkillPoints:     [2]uint16{20000, 20000},
				TechniquePoints: [2]uint16{51, 51},
				SourcePath:      pdef.Path,
				SourceSHA256:    pdef.RawSHA256,
				Attributes:      pdef.InitialAttributes,
				InitialSkills:   pdef.InitialSkills,
			})
			if err != nil {
				t.Fatal(err)
			}
			rawState, err = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1", Gold: 100000})
			if err != nil {
				t.Fatal(err)
			}
			role, err := store.CreateCharacter(ctx, storage.Character{
				AccountID:     accID,
				Name:          sp.name + "Hero",
				Profession:    sp.prof,
				ConfigVersion: qc.Source.Checksum,
				State:         rawState,
			}, 16)
			if err != nil {
				t.Fatal(err)
			}
			role.WireID = 12
			charSvc, err := character.New(store, chars, character.Rules{MaxCharacters: 16, InitialLevel: 1})
			if err != nil {
				t.Fatal(err)
			}
			charSvc.Learning = tree
			charSvc.V224 = true
			awarder := &inventory.Awarder{Catalog: lootCat, Rules: bagRules, Equipment: eqCat}
			qSvc := &quest.Service{
				Store:       store,
				Catalog:     qc,
				Professions: chars,
				Learning:    tree,
				Progression: &character.ProgressionService{Store: store, Catalog: progCat, Professions: chars, Rules: progRules},
				Inventory:   awarder,
			}
			w := &worldSession{
				service:     &world.Service{Store: store, Catalog: wc},
				account:     accID,
				role:        role,
				level:       100,
				state:       storage.WorldState{Position: storage.WorldPosition{Town: 22, Area: 4, X: 566, Y: 251}},
				dungeons:    &dc,
				dungeonPVF:  resolver,
				characters:  charSvc,
				quests:      qSvc,
				progression: qSvc.Progression,
			}
			markCompleted := func(qid uint16) {
				t.Helper()
				if err := store.Database().Mutate(func(tx *db100.Tx) error {
					return tx.Put("character_quests", fmt.Sprintf("%d/%d", w.role.ID, qid), map[string]any{
						"character_id":   w.role.ID,
						"quest_id":       qid,
						"status":         "completed",
						"progress":       0,
						"config_version": qc.Source.Checksum,
						"progress_model": quest.SingleMeetNPC,
					})
				}); err != nil {
					t.Fatal(err)
				}
			}
			assertAvailable := func(qid uint16) {
				t.Helper()
				avail, err := qSvc.Available(ctx, w.role)
				if err != nil {
					t.Fatalf("Available before Q%d: %v", qid, err)
				}
				if !slices.Contains(avail, uint32(qid)) {
					t.Fatalf("Q%d missing from Available()", qid)
				}
			}
			acceptQuest := func(qid uint16) {
				t.Helper()
				if _, err := qSvc.Accept(ctx, w.role, qid); err != nil {
					t.Fatalf("Accept(%d): %v", qid, err)
				}
			}
			finishMust := func(qid uint16) []outboundPacket {
				t.Helper()
				plan, err := w.finishQuest(protocol.QuestSubmitRequest{ID: qid, Option: 1, RewardSelection: 65535})
				if err != nil {
					t.Fatalf("finishQuest(%d): %v", qid, err)
				}
				return plan
			}
			stateNow := func() character.State {
				t.Helper()
				var st character.State
				if err := json.Unmarshal(w.role.State, &st); err != nil {
					t.Fatal(err)
				}
				return st
			}
			clearDungeonMap := func(worldmap uint32, dgnID uint32, qid uint16, mapID uint32) {
				t.Helper()
				status := map[uint16]string{qid: "accepted"}
				accepted := map[uint16]bool{qid: true}
				rows := gateRowsWithResolver(&dc, resolver, worldmap, w.level, status)
				found := false
				for _, r := range rows {
					if r.ID == dgnID {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("dungeon %d missing from worldmap %d for accepted Q%d", dgnID, worldmap, qid)
				}
				overlay, err := resolver.ResolveForSelection(dc.Source, dc.Gates, dgnID, accepted)
				if err != nil {
					t.Fatalf("ResolveForSelection(%d, Q%d): %v", dgnID, qid, err)
				}
				sess, err := dungeon.Select(*overlay, protocol.DungeonSelection{ID: dgnID}, w.level, accepted)
				if err != nil || sess == nil {
					t.Fatalf("Select(%d, Q%d): %v", dgnID, qid, err)
				}
				// Ensure target mapID is recorded as a completed boss room in Visited.
				sess.Room = catalog.DungeonRoom{X: sess.Maze.Boss[0], Y: sess.Maze.Boss[1], Map: mapID, Boss: true}
				sess.Loaded = true
				sess.Monsters = []protocol.DungeonMonster{{Entity: 0x1001, Rank: 8, Team: 100, Template: 2005}}
				sess.Dead = map[uint16]bool{}
				sess.Visited = map[uint32][]protocol.DungeonMonster{mapID: sess.Monsters}
				if _, err := sess.ConfirmDeath(0x1001, 65535, 10); err != nil {
					t.Fatalf("ConfirmDeath(%d, map=%d): %v", qid, mapID, err)
				}
				if !sess.Completed() {
					t.Fatalf("expected dungeon %d map %d completed", dgnID, mapID)
				}
				if _, err := qSvc.MapClear(ctx, w.role, sess, dc.Source.Checksum); err != nil {
					t.Fatalf("MapClear(%d, map=%d): %v", qid, mapID, err)
				}
			}

			// Verify 1A fallback quests (Q2680, and Q5835 for Creator) are available if Q3427 is completed at Awakening 0.
			markCompleted(3356)
			markCompleted(3427)
			for _, fb := range sp.q1AFallbacks {
				assertAvailable(fb)
			}

			// --- 1st Awakening (Q3423 / Q3424) ---
			assertAvailable(sp.q1A)
			acceptQuest(sp.q1A)
			clearDungeonMap(7, 7123, sp.q1A, 53546)
			plan1A := finishMust(sp.q1A)
			if got := stateNow().Awakening; got != 1 {
				t.Fatalf("expected Awakening=1 after Q%d, got %d", sp.q1A, got)
			}
			if !hasPacket(plan1A, 0, 19) || !hasPacket(plan1A, 0, 2) {
				t.Fatalf("expected NOTI 19 and NOTI 2 after Q%d", sp.q1A)
			}
			if sp.hasCombos && !hasPacket(plan1A, 0, 433) {
				t.Fatalf("expected NOTI 433 for Dark Knight after Q%d", sp.q1A)
			}

			// --- 2nd Awakening ---
			// Step 1: Meet NPC 126 at 11/0 (Shonan Gymnasium).
			w.state.Position = storage.WorldPosition{Town: 11, Area: 0, X: 387, Y: 220}
			assertAvailable(sp.q2AChain[0])
			acceptQuest(sp.q2AChain[0])
			if _, err := w.questInteraction(encodeQuestCheck(sp.q2AChain[0], 0)); err != nil {
				t.Fatalf("questInteraction(%d): %v", sp.q2AChain[0], err)
			}
			finishMust(sp.q2AChain[0])

			// Step 2: Seeking 3051 x5.
			assertAvailable(sp.q2AChain[1])
			acceptQuest(sp.q2AChain[1])
			nextState, _, err := awarder.GrantMaterial(w.role.State, 3051, 5)
			if err != nil {
				t.Fatalf("grant 3051 x5: %v", err)
			}
			if _, err := store.ApplyAdminOp(ctx, storage.AdminOpRequest{
				ID: "grant-3051", AccountID: accID, CharacterID: w.role.ID, Operator: "test", Reason: "2a",
				Request: json.RawMessage(`{"item":3051}`),
			}, func(_ *storage.AdminTx, _ *storage.Character) (json.RawMessage, json.RawMessage, error) {
				return nextState, json.RawMessage(`{}`), nil
			}); err != nil {
				t.Fatal(err)
			}
			w.role.State = nextState
			if ok, err := qSvc.SettleCollection(ctx, w.role, sp.q2AChain[1]); err != nil || !ok {
				t.Fatalf("SettleCollection(%d): ok=%v err=%v", sp.q2AChain[1], ok, err)
			}
			finishMust(sp.q2AChain[1])

			// Step 3: Clear map 95265 (dgn 123, WM 16).
			assertAvailable(sp.q2AChain[2])
			acceptQuest(sp.q2AChain[2])
			clearDungeonMap(16, 123, sp.q2AChain[2], 95265)
			finishMust(sp.q2AChain[2])

			// Step 4: Seeking 3052 x5.
			assertAvailable(sp.q2AChain[3])
			acceptQuest(sp.q2AChain[3])
			nextState, _, err = awarder.GrantMaterial(w.role.State, 3052, 5)
			if err != nil {
				t.Fatalf("grant 3052 x5: %v", err)
			}
			if _, err := store.ApplyAdminOp(ctx, storage.AdminOpRequest{
				ID: "grant-3052", AccountID: accID, CharacterID: w.role.ID, Operator: "test", Reason: "2a",
				Request: json.RawMessage(`{"item":3052}`),
			}, func(_ *storage.AdminTx, _ *storage.Character) (json.RawMessage, json.RawMessage, error) {
				return nextState, json.RawMessage(`{}`), nil
			}); err != nil {
				t.Fatal(err)
			}
			w.role.State = nextState
			if ok, err := qSvc.SettleCollection(ctx, w.role, sp.q2AChain[3]); err != nil || !ok {
				t.Fatalf("SettleCollection(%d): ok=%v err=%v", sp.q2AChain[3], ok, err)
			}
			finishMust(sp.q2AChain[3])

			// Step 5: Clear map 95266 (dgn 124, WM 16).
			assertAvailable(sp.q2AChain[4])
			acceptQuest(sp.q2AChain[4])
			clearDungeonMap(16, 124, sp.q2AChain[4], 95266)
			finishMust(sp.q2AChain[4])

			// Step 6: Clear map 95264 (dgn 5100, WM 17) -> Awakening=2.
			assertAvailable(sp.q2AChain[5])
			acceptQuest(sp.q2AChain[5])
			clearDungeonMap(17, 5100, sp.q2AChain[5], 95264)
			plan2A := finishMust(sp.q2AChain[5])
			if got := stateNow().Awakening; got != 2 {
				t.Fatalf("expected Awakening=2 after Q%d, got %d", sp.q2AChain[5], got)
			}
			if !hasPacket(plan2A, 0, 19) || !hasPacket(plan2A, 0, 2) {
				t.Fatalf("expected NOTI 19 and NOTI 2 after Q%d", sp.q2AChain[5])
			}
			if sp.hasCombos && !hasPacket(plan2A, 0, 433) {
				t.Fatalf("expected NOTI 433 for Dark Knight after Q%d", sp.q2AChain[5])
			}

			// Learn 2A-only Lv.95/100 realization skills so we verify 3A prunes them.
			var learn2AEntries []protocol.SkillPurchaseEntry
			for _, sid := range sp.obsolete2A {
				learn2AEntries = append(learn2AEntries, protocol.SkillPurchaseEntry{ID: sid, Delta: 1})
			}
			learnedRole, _, err := charSvc.Learn(ctx, w.role, "learn-2a-obsolete", protocol.SkillPurchase{Tree: 0, Entries: learn2AEntries})
			if err != nil {
				t.Fatalf("Learn 2A obsolete skills %v: %v", sp.obsolete2A, err)
			}
			w.role = learnedRole

			// --- 3rd / Neo Awakening (事件：记忆之棺 / Town 82) ---
			markCompleted(12301)
			assertAvailable(12313)
			acceptQuest(12313)
			if _, err := w.questInteraction(encodeQuestCheck(12313, 0)); err != nil {
				t.Fatalf("questInteraction(12313): %v", err)
			}
			finishMust(12313)
			if !stateNow().SPDiscountUnlocked {
				t.Fatal("expected SPDiscountUnlocked after Q12313")
			}

			assertAvailable(6420)
			acceptQuest(6420)
			if _, err := w.questInteraction(encodeQuestCheck(6420, 0x10)); err != nil {
				t.Fatalf("questInteraction(6420): %v", err)
			}
			finishMust(6420)

			assertAvailable(6421)
			acceptQuest(6421)

			// Move to 22/4 (next to 学霸罗伊) and enter 事件：记忆之棺 (Town 82 Area 0) via CMD 36.
			markCompleted(3779)
			jelva := storage.WorldPosition{Town: 22, Area: 4, X: 566, Y: 251}
			loaded, err := store.LoadWorld(ctx, accID, w.role.ID, jelva, wc.Source.Checksum)
			if err != nil {
				t.Fatal(err)
			}
			w.state, err = store.SaveWorld(ctx, accID, w.role.ID, loaded, jelva)
			if err != nil {
				t.Fatal(err)
			}
			var sent []outboundPacket
			send := func(kind byte, id uint16, payload []byte) error {
				sent = append(sent, outboundPacket{Kind: kind, ID: id, Payload: payload})
				return nil
			}
			event := func(map[string]any) {}
			if err := w.handle(36, encodeAreaChange(82, 0, 383, 240, 5, 22, 4), send, event); err != nil {
				t.Fatalf("CMD 36 22/4 -> 82/0 failed: %v", err)
			}
			if w.state.Position.Town != 82 || w.state.Position.Area != 0 {
				t.Fatalf("expected position 82/0 after CMD 36, got %+v", w.state.Position)
			}

			// Q6421 inside 82/0.
			if _, err := w.questInteraction(encodeQuestCheck(6421, 0)); err != nil {
				t.Fatalf("questInteraction(6421) in 82/0: %v", err)
			}
			finishMust(6421)

			// Q6422: dungeonGate at 82/0 must list 100000194 on WM 186, selectDungeon via PVF, clear 100000442.
			assertAvailable(6422)
			acceptQuest(6422)
			gatePlan, err := w.dungeonGate(make([]byte, 8))
			if err != nil {
				t.Fatalf("dungeonGate at 82/0: %v", err)
			}
			if !hasPacket(gatePlan, 0, 5) {
				t.Fatal("expected NOTI 5 dungeon gate permissions at 82/0")
			}
			sess6422, _, err := w.selectDungeon(encodeDungeonSelect(100000194, 6422))
			if err != nil || sess6422 == nil {
				t.Fatalf("selectDungeon(100000194, 6422) at 82/0: %v", err)
			}
			sess6422.MarkLoaded()
			cat6422 := *w.activeDungeonCatalog
			if sess6422.Room.Map != 100000355 {
				sess6422, err = sess6422.MoveWithMode(cat6422, [2]byte{1, 0}, false)
				if err != nil {
					t.Fatalf("move to boss room (1,0) in 100000194: %v", err)
				}
				sess6422.MarkLoaded()
			}
			sess6422, err = sess6422.MoveWithMode(cat6422, [2]byte{1, 0}, true)
			if err != nil {
				t.Fatalf("layered move to 100000442 in 100000194: %v", err)
			}
			if sess6422.Room.Map != 100000442 {
				t.Fatalf("expected layered room map 100000442, got %d", sess6422.Room.Map)
			}
			// Simulate pre-load dummy self-destruct on 100000442 before MarkLoaded (as in Room_For_Memory3.act).
			for _, m := range sess6422.Monsters {
				if protocol.IsBossRank(m.Rank) {
					if _, err := sess6422.ConfirmDeath(uint32(m.Entity), 65535, 10); err != nil {
						t.Fatalf("dummy boss death on 100000442: %v", err)
					}
				}
			}
			sess6422.MarkLoaded()
			if !sess6422.Completed() {
				t.Fatalf("expected 100000194 completed after layered 100000442 dummy boss death")
			}
			if _, err := qSvc.MapClear(ctx, w.role, sess6422, dc.Source.Checksum); err != nil {
				t.Fatalf("MapClear(6422, 100000442): %v", err)
			}
			finishMust(6422)

			// Q6423 inside 82/0 -> Awakening=3, prunes 2A obsolete skills, 3A skills learnable.
			assertAvailable(6423)
			acceptQuest(6423)
			if _, err := w.questInteraction(encodeQuestCheck(6423, 0)); err != nil {
				t.Fatalf("questInteraction(6423) in 82/0: %v", err)
			}
			plan3A := finishMust(6423)
			st3 := stateNow()
			if st3.Awakening != 3 {
				t.Fatalf("expected Awakening=3 after Q6423, got %d", st3.Awakening)
			}
			if !hasPacket(plan3A, 0, 19) || !hasPacket(plan3A, 0, 2) {
				t.Fatal("expected NOTI 19 and NOTI 2 after Q6423")
			}
			if sp.hasCombos && !hasPacket(plan3A, 0, 433) {
				t.Fatal("expected NOTI 433 for Dark Knight after Q6423")
			}
			for _, sid := range sp.obsolete2A {
				if st3.LearnedSkills[0][sid] != 0 {
					t.Fatalf("expected obsolete 2A skill %d pruned after Q6423, got rank %d", sid, st3.LearnedSkills[0][sid])
				}
			}
			var learn3AEntries []protocol.SkillPurchaseEntry
			for _, sid := range sp.learn3A {
				learn3AEntries = append(learn3AEntries, protocol.SkillPurchaseEntry{ID: sid, Delta: 1})
			}
			if _, _, err := charSvc.Learn(ctx, w.role, "learn-3a", protocol.SkillPurchase{Tree: 0, Entries: learn3AEntries}); err != nil {
				t.Fatalf("expected 3A skills %v learnable after Q6423: %v", sp.learn3A, err)
			}

			// In-area move (CMD 35) inside 82/0 after Q6423 completes must succeed.
			if err := w.handle(35, encodePos(200, 250), send, event); err != nil {
				t.Fatalf("CMD 35 move inside 82/0 after Q6423 completed failed: %v", err)
			}
			// Exit (CMD 36) from 82/0 back to 22/4 must succeed.
			if err := w.handle(36, encodeAreaChange(22, 4, 566, 251, 5, 82, 0), send, event); err != nil {
				t.Fatalf("CMD 36 exit 82/0 -> 22/4 after Q6423 completed failed: %v", err)
			}
			if w.state.Position.Town != 22 || w.state.Position.Area != 4 {
				t.Fatalf("expected position 22/4 after exit from 82/0, got %+v", w.state.Position)
			}
		})
	}
}
