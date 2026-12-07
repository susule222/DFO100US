package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/progression"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func TestQ3229QuestItemDropsStackInQuestTabSettleAndFinish(t *testing.T) {
	ctx := context.Background()
	cfgDir := filepath.Join("..", "..", "configs", "us100")

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "q3229_drops.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	qc, err := catalog.LoadQuests(filepath.Join(cfgDir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	dungeons, err := catalog.LoadDungeons(filepath.Join(cfgDir, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(cfgDir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression(filepath.Join(cfgDir, "progression.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	expRules, err := progression.LoadRules(filepath.Join(cfgDir, "rules.experience.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(cfgDir, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := loot.Parse(lootCat)
	if err != nil {
		t.Fatal(err)
	}
	dropRules, err := loot.LoadRules(filepath.Join(cfgDir, "rules.drop.json"))
	if err != nil {
		t.Fatal(err)
	}
	gearCat, err := inventory.LoadEquipmentCatalog(filepath.Join(cfgDir, "equipment.generated.json"), qc.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(cfgDir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}

	accID, err := store.DevelopmentAccount(ctx, "q3229_runner")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	initState := character.State{
		Level:         40,
		Experience:    progCat.Thresholds[38],
		Advancement:   1,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}
	rawState, err := json.Marshal(initState)
	if err != nil {
		t.Fatal(err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "AlchemistSeeker",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10

	// Pre-complete prerequisite Q3228 so Q3229 can be accepted directly.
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

	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	awarder := &inventory.Awarder{Catalog: lootCat, Equipment: gearCat, Rules: bagRules}
	questSvc := &quest.Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc, Inventory: awarder}
	lootSvc := &loot.Service{Store: store, Catalog: lootCat, Tables: tables, Rules: dropRules, BagRules: bagRules, Equipment: gearCat}

	if _, err := questSvc.Accept(ctx, role, 3229); err != nil {
		t.Fatalf("Accept Q3229: %v", err)
	}

	// Enter Dungeon 31 with Q3229 accepted -> selects Maze 3 (30 total 400/401 monsters).
	run, err := dungeon.Select(dungeons, protocol.DungeonSelection{ID: 31, Difficulty: 0}, 40, map[uint16]bool{3229: true})
	if err != nil {
		t.Fatalf("dungeon.Select(31): %v", err)
	}
	if run.Maze.Quest != 3229 {
		t.Fatalf("expected Maze.Quest=3229, got %d (index=%d)", run.Maze.Quest, run.Maze.Index)
	}

	drops := loot.NewSession(lootCat, tables, dropRules, gearCat, run.RunID, accID, role.ID, role.WireID)
	drops.GlobalDrop = &loot.GlobalDropPolicy{}

	w := &worldSession{
		account:       accID,
		role:          role,
		level:         40,
		dungeons:      &dungeons,
		progression:   progSvc,
		quests:        questSvc,
		loot:          lootSvc,
		activeDungeon: run,
		drops:         drops,
	}

	// Helper to encode CMD 39 (monster death).
	encodeDeath := func(entity uint16) []byte {
		p := make([]byte, 64)
		binary.LittleEndian.PutUint32(p[0:4], uint32(entity))
		binary.LittleEndian.PutUint16(p[4:6], w.role.WireID)
		return p
	}
	rowBytes := 12 + len(protocol.SceneDrop{}.Item)

	// Walk adjacent rooms across Maze 3 killing all monsters (30 spiders 400/401 + non-spider mobs):
	// - Quest item 10164820 must NOT spawn on the ground (NOTI 38);
	// - First 25 matching spider kills grant 10164820 directly into [quest] tab via NOTI 14;
	// - Remaining spiders after cap 25 (and non-spider mobs) must NOT emit monster_quest_drop_inventory.
	route := [][2]byte{{0, 0}, {1, 0}, {2, 0}, {2, 1}, {3, 1}, {4, 1}}
	var spiderKills int
	var directInvUpdates int
	var extraInvAfterCap int
	var groundQuestDrops int
	var gotNoti291Ready bool

	for idx, coord := range route {
		if idx > 0 {
			next, err := w.activeDungeon.Move(dungeons, coord)
			if err != nil {
				t.Fatalf("Move to %v: %v", coord, err)
			}
			w.activeDungeon = next
		}
		w.activeDungeon.Loaded = true
		for _, m := range w.activeDungeon.Monsters {
			if m.NonCombat {
				continue
			}
			isSpider := m.Template == 400 || m.Template == 401
			if isSpider {
				spiderKills++
			}
			pkts, err := w.monsterDeath(encodeDeath(m.Entity))
			if err != nil {
				t.Fatalf("monsterDeath(room=%d entity=%d tpl=%d): %v", w.activeDungeon.Room.Map, m.Entity, m.Template, err)
			}
			for _, pkt := range pkts {
				if pkt.ID == 38 && pkt.Kind == 0 && len(pkt.Payload) >= 8 {
					cnt := int(binary.LittleEndian.Uint16(pkt.Payload[2:4]))
					body := pkt.Payload[4:]
					for i := 0; i < cnt && (i+1)*rowBytes <= len(body); i++ {
						rec := body[i*rowBytes : (i+1)*rowBytes]
						tpl := binary.LittleEndian.Uint32(rec[6:10])
						if tpl == 10164820 {
							groundQuestDrops++
						}
					}
				}
				if pkt.ID == 14 && pkt.Kind == 0 && pkt.Name == "monster_quest_drop_inventory" {
					if isSpider && spiderKills <= 25 {
						directInvUpdates++
					} else {
						extraInvAfterCap++
					}
				}
				if pkt.ID == 291 && pkt.Kind == 0 {
					gotNoti291Ready = true
				}
			}
		}
	}

	if groundQuestDrops != 0 {
		t.Fatalf("expected 0 ground NOTI 38 drops for quest item 10164820, got %d", groundQuestDrops)
	}
	if spiderKills <= 25 {
		t.Fatalf("expected >25 spider kills in Maze 3 route to exercise cap 25, got %d", spiderKills)
	}
	if directInvUpdates != 25 {
		t.Fatalf("expected 25 direct NOTI 14 quest-bag updates across first 25 spider kills, got %d", directInvUpdates)
	}
	if extraInvAfterCap != 0 {
		t.Fatalf("expected 0 quest-bag updates after hitting cap 25 or from non-spiders, got %d", extraInvAfterCap)
	}
	if !gotNoti291Ready {
		t.Fatalf("expected NOTI 291 quest completion trigger when reaching 25/25 10164820")
	}

	// Verify 10164820 sits inside Space 0 [quest] tab (177..232) and QuestBook progress is 0 (ready).
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	qRange := bagRules.Slots["[quest]"]
	var foundInQuestTab bool
	for _, it := range bag.Items {
		if it.Template == 10164820 {
			if it.Slot < qRange[0] || it.Slot > qRange[1] {
				t.Fatalf("expected 10164820 in [quest] tab %v, got slot %d", qRange, it.Slot)
			}
			if it.Amount != 25 {
				t.Fatalf("expected 10164820 amount 25, got %d", it.Amount)
			}
			foundInQuestTab = true
		}
	}
	if !foundInQuestTab {
		t.Fatalf("10164820 missing from bag")
	}

	active, err := questSvc.Active(ctx, w.role)
	if err != nil {
		t.Fatal(err)
	}
	var q3229Progress uint32 = 999
	for _, q := range active {
		if q.ID == 3229 {
			q3229Progress = q.Progress
		}
	}
	if q3229Progress != 0 {
		t.Fatalf("expected Q3229 active progress == 0 (ready to submit), got %d", q3229Progress)
	}

	// Submit Q3229 and confirm all 25 quest items are consumed.
	fin, err := questSvc.Finish(ctx, w.role, protocol.QuestSubmitRequest{ID: 3229, Option: 1, RewardSelection: 65535})
	if err != nil || !fin.Applied {
		t.Fatalf("Finish Q3229 failed: err=%v applied=%v", err, fin.Applied)
	}
	afterBag, err := inventory.ReadBag(fin.Role.State)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range afterBag.Items {
		if it.Template == 10164820 {
			t.Fatalf("expected 10164820 consumed after Finish Q3229, still has %+v", it)
		}
	}
}

func TestPassiveObjectQuestItemDropQ3545(t *testing.T) {
	ctx := context.Background()
	cfgDir := filepath.Join("..", "..", "configs", "us100")

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "q3545_passive.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	qc, err := catalog.LoadQuests(filepath.Join(cfgDir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	dungeons, err := catalog.LoadDungeons(filepath.Join(cfgDir, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(cfgDir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression(filepath.Join(cfgDir, "progression.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	expRules, err := progression.LoadRules(filepath.Join(cfgDir, "rules.experience.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(cfgDir, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	dropRules, err := loot.LoadRules(filepath.Join(cfgDir, "rules.drop.json"))
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(cfgDir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}

	accID, err := store.DevelopmentAccount(ctx, "q3545_runner")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	rawState, _ := json.Marshal(character.State{
		Level:         70,
		Experience:    progCat.Thresholds[68],
		Advancement:   1,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	rawState, _ = inventory.SaveBag(rawState, inventory.Bag{Version: "ordinary-bag-v1"})
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "BoxBreaker",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 11

	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, 3544), map[string]any{
			"character_id":   role.ID,
			"quest_id":       3544,
			"config_version": qc.Source.Checksum,
			"status":         "completed",
			"completed_at":   "2026-12-06T00:00:00Z",
		})
	}); err != nil {
		t.Fatal(err)
	}

	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	questSvc := &quest.Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc}
	lootSvc := &loot.Service{Store: store, Catalog: lootCat, Rules: dropRules, BagRules: bagRules}

	if _, err := questSvc.Accept(ctx, role, 3545); err != nil {
		t.Fatalf("Accept Q3545: %v", err)
	}
	run, err := dungeon.Select(dungeons, protocol.DungeonSelection{ID: 84, Difficulty: 0}, 70, map[uint16]bool{3545: true})
	if err != nil {
		t.Fatalf("dungeon.Select(84): %v", err)
	}
	run.Loaded = true
	w := &worldSession{
		account:       accID,
		role:          role,
		level:         70,
		dungeons:      &dungeons,
		quests:        questSvc,
		loot:          lootSvc,
		activeDungeon: run,
	}
	if !w.activeDungeon.HasPassiveObject(8963) {
		for _, rm := range run.Maze.Rooms {
			for _, c := range dungeons.Maps[rm.Map].Cells {
				if c.Type == 0 && c.Value == 8963 {
					w.activeDungeon.Room = rm
					w.activeDungeon.PassiveObjects = map[uint32]int{8963: 1}
					break
				}
			}
			if w.activeDungeon.HasPassiveObject(8963) {
				break
			}
		}
	}

	cmd39 := make([]byte, 64)
	binary.LittleEndian.PutUint32(cmd39[0:4], 8963)
	binary.LittleEndian.PutUint16(cmd39[4:6], 0xFFFF)
	pkts, err := w.monsterDeath(cmd39)
	if err != nil {
		t.Fatalf("monsterDeath(passive 8963): %v", err)
	}
	var gotNoti14 bool
	for _, pkt := range pkts {
		if pkt.ID == 14 && pkt.Kind == 0 {
			gotNoti14 = true
		}
	}
	if !gotNoti14 {
		t.Fatalf("expected NOTI 14 inventory update on passive quest item drop")
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	var qty uint32
	for _, it := range bag.Items {
		if it.Template == 10164802 {
			qty += it.Amount
		}
	}
	if qty != 1 {
		t.Fatalf("expected 1x 10164802 in bag after breaking passive object 8963, got %d", qty)
	}
}

func TestDirectQuestDropBagFullDoesNotBlockMonsterDeathOrPassiveObject(t *testing.T) {
	ctx := context.Background()
	cfgDir := filepath.Join("..", "..", "configs", "us100")

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "quest_bag_full.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	qc, err := catalog.LoadQuests(filepath.Join(cfgDir, "quests.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	dungeons, err := catalog.LoadDungeons(filepath.Join(cfgDir, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters(filepath.Join(cfgDir, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression(filepath.Join(cfgDir, "progression.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	expRules, err := progression.LoadRules(filepath.Join(cfgDir, "rules.experience.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(cfgDir, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := loot.Parse(lootCat)
	if err != nil {
		t.Fatal(err)
	}
	dropRules, err := loot.LoadRules(filepath.Join(cfgDir, "rules.drop.json"))
	if err != nil {
		t.Fatal(err)
	}
	gearCat, err := inventory.LoadEquipmentCatalog(filepath.Join(cfgDir, "equipment.generated.json"), qc.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(cfgDir, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}

	qRange := bagRules.Slots["[quest]"]
	fullQuestItems := make([]inventory.BagItem, 0, qRange[1]-qRange[0]+1)
	for slot := qRange[0]; slot <= qRange[1]; slot++ {
		fullQuestItems = append(fullQuestItems, inventory.BagItem{
			Slot:     slot,
			Template: 99990001 + uint32(slot-qRange[0]),
			Amount:   1,
		})
	}

	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	awarder := &inventory.Awarder{Catalog: lootCat, Equipment: gearCat, Rules: bagRules}
	questSvc := &quest.Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc, Inventory: awarder}
	lootSvc := &loot.Service{Store: store, Catalog: lootCat, Tables: tables, Rules: dropRules, BagRules: bagRules, Equipment: gearCat}

	// Part A: Monster kill (Q3229 in Dungeon 31) with full [quest] tab still acknowledges death, drops, and XP.
	accA, err := store.DevelopmentAccount(ctx, "quest_bag_full_kill")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	rawA, err := json.Marshal(character.State{
		Level:         40,
		Experience:    progCat.Thresholds[38],
		Advancement:   1,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawA, err = inventory.SaveBag(rawA, inventory.Bag{Version: "ordinary-bag-v1", Items: fullQuestItems})
	if err != nil {
		t.Fatal(err)
	}
	roleA, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accA,
		Name:          "FullQuestKill",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawA,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	roleA.WireID = 10

	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", roleA.ID, 3228), map[string]any{
			"character_id":   roleA.ID,
			"quest_id":       3228,
			"config_version": qc.Source.Checksum,
			"status":         "completed",
			"completed_at":   "2026-12-06T00:00:00Z",
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := questSvc.Accept(ctx, roleA, 3229); err != nil {
		t.Fatalf("Accept Q3229: %v", err)
	}
	runA, err := dungeon.Select(dungeons, protocol.DungeonSelection{ID: 31, Difficulty: 0}, 40, map[uint16]bool{3229: true})
	if err != nil {
		t.Fatalf("dungeon.Select(31): %v", err)
	}
	runA.Loaded = true
	dropsA := loot.NewSession(lootCat, tables, dropRules, gearCat, runA.RunID, accA, roleA.ID, roleA.WireID)
	dropsA.GlobalDrop = &loot.GlobalDropPolicy{}
	wA := &worldSession{
		account:       accA,
		role:          roleA,
		level:         40,
		dungeons:      &dungeons,
		progression:   progSvc,
		quests:        questSvc,
		loot:          lootSvc,
		activeDungeon: runA,
		drops:         dropsA,
	}

	var spiderEntity uint16
	for _, m := range wA.activeDungeon.Monsters {
		if !m.NonCombat && (m.Template == 400 || m.Template == 401) {
			spiderEntity = m.Entity
			break
		}
	}
	if spiderEntity == 0 {
		for _, coord := range [][2]byte{{1, 0}, {2, 0}, {2, 1}, {3, 1}, {4, 1}} {
			next, merr := wA.activeDungeon.Move(dungeons, coord)
			if merr != nil {
				t.Fatalf("Move to %v: %v", coord, merr)
			}
			wA.activeDungeon = next
			wA.activeDungeon.Loaded = true
			for _, m := range wA.activeDungeon.Monsters {
				if !m.NonCombat && (m.Template == 400 || m.Template == 401) {
					spiderEntity = m.Entity
					break
				}
			}
			if spiderEntity != 0 {
				break
			}
		}
	}
	if spiderEntity == 0 {
		t.Fatalf("expected living spider monster in Dungeon 31")
	}

	cmdKill := make([]byte, 64)
	binary.LittleEndian.PutUint32(cmdKill[0:4], uint32(spiderEntity))
	binary.LittleEndian.PutUint16(cmdKill[4:6], wA.role.WireID)
	pktsKill, err := wA.monsterDeath(cmdKill)
	if err != nil {
		t.Fatalf("monsterDeath with full [quest] tab failed: %v", err)
	}
	var hasAck39, hasNoti38, hasNoti37, hasDirectInv14 bool
	for _, pkt := range pktsKill {
		if pkt.ID == 39 && pkt.Kind == 1 && pkt.Name == "monster_death_ack" {
			hasAck39 = true
		}
		if pkt.ID == 38 && pkt.Kind == 0 && pkt.Name == "monster_death_confirmed" {
			hasNoti38 = true
		}
		if pkt.ID == 37 && pkt.Kind == 0 && pkt.Name == "monster_experience_updated" {
			hasNoti37 = true
		}
		if pkt.ID == 14 && pkt.Kind == 0 && pkt.Name == "monster_quest_drop_inventory" {
			hasDirectInv14 = true
		}
	}
	if !hasAck39 || !hasNoti38 || !hasNoti37 {
		t.Fatalf("expected ACK39/NOTI38/NOTI37 even when [quest] tab full, got ack39=%v noti38=%v noti37=%v", hasAck39, hasNoti38, hasNoti37)
	}
	if hasDirectInv14 {
		t.Fatalf("expected no monster_quest_drop_inventory packet when [quest] tab is full")
	}
	bagA, err := inventory.ReadBag(wA.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bagA.Items) != len(fullQuestItems) {
		t.Fatalf("expected pre-filled [quest] slots unchanged (count=%d), got %d", len(fullQuestItems), len(bagA.Items))
	}
	for _, it := range bagA.Items {
		if it.Template == 10164820 {
			t.Fatalf("did not expect 10164820 in full bag")
		}
	}

	// Part B: Passive object break (Q3545 in Dungeon 84) with full [quest] tab still emits ACK 39.
	accB, err := store.DevelopmentAccount(ctx, "quest_bag_full_passive")
	if err != nil {
		t.Fatal(err)
	}
	rawB, err := json.Marshal(character.State{
		Level:         70,
		Experience:    progCat.Thresholds[68],
		Advancement:   1,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawB, err = inventory.SaveBag(rawB, inventory.Bag{Version: "ordinary-bag-v1", Items: fullQuestItems})
	if err != nil {
		t.Fatal(err)
	}
	roleB, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accB,
		Name:          "FullQuestPassive",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawB,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	roleB.WireID = 11

	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("character_quests", fmt.Sprintf("%d/%d", roleB.ID, 3544), map[string]any{
			"character_id":   roleB.ID,
			"quest_id":       3544,
			"config_version": qc.Source.Checksum,
			"status":         "completed",
			"completed_at":   "2026-12-06T00:00:00Z",
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := questSvc.Accept(ctx, roleB, 3545); err != nil {
		t.Fatalf("Accept Q3545: %v", err)
	}
	runB, err := dungeon.Select(dungeons, protocol.DungeonSelection{ID: 84, Difficulty: 0}, 70, map[uint16]bool{3545: true})
	if err != nil {
		t.Fatalf("dungeon.Select(84): %v", err)
	}
	runB.Loaded = true
	wB := &worldSession{
		account:       accB,
		role:          roleB,
		level:         70,
		dungeons:      &dungeons,
		quests:        questSvc,
		loot:          lootSvc,
		activeDungeon: runB,
	}
	if !wB.activeDungeon.HasPassiveObject(8963) {
		for _, rm := range runB.Maze.Rooms {
			for _, c := range dungeons.Maps[rm.Map].Cells {
				if c.Type == 0 && c.Value == 8963 {
					wB.activeDungeon.Room = rm
					wB.activeDungeon.PassiveObjects = map[uint32]int{8963: 1}
					break
				}
			}
			if wB.activeDungeon.HasPassiveObject(8963) {
				break
			}
		}
	}

	cmdPassive := make([]byte, 64)
	binary.LittleEndian.PutUint32(cmdPassive[0:4], 8963)
	binary.LittleEndian.PutUint16(cmdPassive[4:6], 0xFFFF)
	pktsPassive, err := wB.monsterDeath(cmdPassive)
	if err != nil {
		t.Fatalf("passive monsterDeath(8963) with full [quest] tab failed: %v", err)
	}
	var hasPassiveAck39, hasPassiveInv14 bool
	for _, pkt := range pktsPassive {
		if pkt.ID == 39 && pkt.Kind == 1 && pkt.Name == "monster_death_ack" {
			hasPassiveAck39 = true
		}
		if pkt.ID == 14 && pkt.Kind == 0 && pkt.Name == "passive_quest_drop_inventory" {
			hasPassiveInv14 = true
		}
	}
	if !hasPassiveAck39 {
		t.Fatalf("expected ACK39 on passive object break even when [quest] tab is full")
	}
	if hasPassiveInv14 {
		t.Fatalf("expected no passive_quest_drop_inventory packet when [quest] tab is full")
	}
	bagB, err := inventory.ReadBag(wB.role.State)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range bagB.Items {
		if it.Template == 10164802 {
			t.Fatalf("did not expect 10164802 in full bag")
		}
	}
}
