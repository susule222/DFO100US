package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestFatigueExpressProtocolToggle2xFPAnd2xExp(t *testing.T) {
	// 1. Protocol decode/encode contract (CMD 554, ACK 554, NOTI 476).
	if en, err := protocol.DecodeFatigueExpress([]byte{1, 0, 0, 0, 0, 0, 0, 0}); err != nil || !en {
		t.Fatalf("DecodeFatigueExpress(1) = %v, %v", en, err)
	}
	if en, err := protocol.DecodeFatigueExpress([]byte{0, 0, 0, 0, 0, 0, 0, 0}); err != nil || en {
		t.Fatalf("DecodeFatigueExpress(0) = %v, %v", en, err)
	}
	if _, err := protocol.DecodeFatigueExpress([]byte{2, 0, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("expected error for invalid flag 2")
	}
	notiOn := protocol.FatigueExpressStatus(true, 100)
	if len(notiOn) != 46 || binary.LittleEndian.Uint16(notiOn[0:2]) != 100 || notiOn[2] != 1 || notiOn[3+33] != 1 || notiOn[3+34] != 1 {
		t.Fatalf("unexpected NOTI 476 on payload: len=%d maxLv=%d mode=%d prem=%d nonPrem=%d", len(notiOn), binary.LittleEndian.Uint16(notiOn[0:2]), notiOn[2], notiOn[3+33], notiOn[3+34])
	}
	notiOff := protocol.FatigueExpressStatus(false, 100)
	if len(notiOff) != 46 || notiOff[2] != 0 {
		t.Fatalf("unexpected NOTI 476 off payload: len=%d mode=%d", len(notiOff), notiOff[2])
	}

	// Verify entry packet order: NOTI 476 comes AFTER NOTI 108 (active events) so Event 115 (0x73) is registered first.
	entryPkts := (entryPayloads{Events: []byte{1}, Fatigue: []byte{1}, FatigueExpress: notiOn}).packets()
	idx108, idx476 := -1, -1
	for i, p := range entryPkts {
		if p.ID == 108 {
			idx108 = i
		}
		if p.ID == protocol.NotiFatigueExpress {
			idx476 = i
		}
	}
	if idx108 < 0 || idx476 < 0 || idx476 <= idx108 {
		t.Fatalf("expected NOTI 476 after NOTI 108 in entry sequence, got idx108=%d idx476=%d", idx108, idx476)
	}

	// 2. End-to-end toggle, 2x room FP consumption, daily rollover preservation, and 2x monster/clear EXP.
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "fp_express.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	accID, err := store.DevelopmentAccount(ctx, "express-tester")
	if err != nil {
		t.Fatal(err)
	}

	cfg := filepath.Join("..", "..", "configs", "us100")
	charCat, err := catalog.LoadCharacters(filepath.Join(cfg, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression(filepath.Join(cfg, "progression.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	progRules, err := progression.LoadRules(filepath.Join(cfg, "rules.experience.json"))
	if err != nil {
		t.Fatal(err)
	}
	dungeonsCat, err := catalog.LoadDungeons(filepath.Join(cfg, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	var normalDungeon catalog.DungeonDefinition
	for _, d := range dungeonsCat.Dungeons {
		if !d.NoFatigue && !d.Tutorial && len(d.Mazes) > 0 && len(d.Mazes[0].Rooms) > 0 && d.BasisLevel > 0 {
			if cg, err := progression.DungeonClear(progCat, d, 0, 1); err == nil && cg.Base > 0 {
				normalDungeon = d
				break
			}
		}
	}
	if normalDungeon.ID == 0 {
		t.Fatal("could not find a fatigue-consuming dungeon with clear EXP")
	}

	prof := charCat.Professions[0]
	initState, err := json.Marshal(character.State{
		Level:         1,
		Attributes:    prof.InitialAttributes,
		InitialSkills: prof.InitialSkills,
		SourceSHA256:  prof.RawSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	roleOff, err := store.CreateCharacter(ctx, storage.Character{AccountID: accID, Name: "HeroOff", Profession: 0, ConfigVersion: charCat.Source.Checksum, State: initState}, 4)
	if err != nil {
		t.Fatal(err)
	}
	roleOn, err := store.CreateCharacter(ctx, storage.Character{AccountID: accID, Name: "HeroOn", Profession: 0, ConfigVersion: charCat.Source.Checksum, State: initState}, 4)
	if err != nil {
		t.Fatal(err)
	}

	fatigueSvc := &character.FatigueService{
		Store:    store,
		Rules:    character.FatigueRules{DailyLimit: 5, RoomCost: 1, Timezone: "UTC", ResetHour: 6, Source: charCat.Source.Checksum},
		Location: time.UTC,
	}
	progSvc := &character.ProgressionService{
		Store:       store,
		Catalog:     progCat,
		Professions: charCat,
		Rules:       progRules,
		Fatigue:     fatigueSvc,
	}

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	w := &worldSession{account: accID, role: roleOn, fatigue: fatigueSvc}

	// Toggle ON via CMD 554 in town.
	pkts, enabled, err := w.toggleFatigueExpress(ctx, []byte{1, 0, 0, 0, 0, 0, 0, 0}, now)
	if err != nil || !enabled || len(pkts) != 2 || pkts[0].ID != protocol.CmdFatigueExpress || pkts[1].ID != protocol.NotiFatigueExpress || pkts[1].Payload[2] != 1 {
		t.Fatalf("toggle ON failed: pkts=%+v enabled=%v err=%v", pkts, enabled, err)
	}

	// Refused while inside an active dungeon.
	w.activeDungeon = &dungeon.Session{RunID: "0123456789abcdef0123456789abcdef"}
	if _, _, err := w.toggleFatigueExpress(ctx, []byte{0, 0, 0, 0, 0, 0, 0, 0}, now); err == nil {
		t.Fatal("expected toggle inside active dungeon to be refused")
	}
	w.activeDungeon = nil

	// Allowed on dungeon select screen (selectingDungeon=true, activeDungeon=nil).
	w.selectingDungeon = true
	if _, enabled, err := w.toggleFatigueExpress(ctx, []byte{1, 0, 0, 0, 0, 0, 0, 0}, now); err != nil || !enabled {
		t.Fatalf("toggle on dungeon select failed: enabled=%v err=%v", enabled, err)
	}
	w.selectingDungeon = false

	// Room fatigue cost: HeroOff spends 1 FP/room, HeroOn (Express=true) spends 2 FP/room, clamped at remaining 1 FP on 3rd room.
	runA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fpOff, chargedOff, err := fatigueSvc.EnterRoom(ctx, accID, roleOff.ID, runA, 101, false, now)
	if err != nil || !chargedOff || fpOff.Used != 1 || fpOff.LastCharged != 1 {
		t.Fatalf("HeroOff room1: fp=%+v charged=%v err=%v", fpOff, chargedOff, err)
	}
	fpOn1, charged1, err := fatigueSvc.EnterRoom(ctx, accID, roleOn.ID, runA, 101, false, now)
	if err != nil || !charged1 || fpOn1.Used != 2 || fpOn1.LastCharged != 2 || !fpOn1.Express {
		t.Fatalf("HeroOn room1 (2x FP): fp=%+v charged=%v err=%v", fpOn1, charged1, err)
	}
	fpOn2, charged2, err := fatigueSvc.EnterRoom(ctx, accID, roleOn.ID, runA, 102, false, now)
	if err != nil || !charged2 || fpOn2.Used != 4 || fpOn2.LastCharged != 2 {
		t.Fatalf("HeroOn room2 (2x FP): fp=%+v charged=%v err=%v", fpOn2, charged2, err)
	}
	fpOn3, charged3, err := fatigueSvc.EnterRoom(ctx, accID, roleOn.ID, runA, 103, false, now)
	if err != nil || !charged3 || fpOn3.Used != 5 || fpOn3.LastCharged != 1 {
		t.Fatalf("HeroOn room3 (clamped to remaining 1 FP): fp=%+v charged=%v err=%v", fpOn3, charged3, err)
	}
	// Daily rollover resets Used to 0 while preserving Express=true.
	nextDay := now.Add(24 * time.Hour)
	fpNext, err := fatigueSvc.State(ctx, accID, roleOn.ID, nextDay)
	if err != nil || fpNext.Used != 0 || !fpNext.Express {
		t.Fatalf("next-day rollover did not preserve Express: fp=%+v err=%v", fpNext, err)
	}

	// Monster EXP and Dungeon Clear EXP: HeroOn gets exact 2x HeroOff on a fatigue-consuming dungeon.
	makeSession := func(runID string) *dungeon.Session {
		mon := protocol.DungeonMonster{Entity: 1, Template: 1000, Level: 1, Rank: 3}
		room := normalDungeon.Mazes[0].Rooms[0]
		room.Boss = true
		s := &dungeon.Session{
			RunID:      runID,
			Definition: normalDungeon,
			StartedAt:  nextDay.Add(-10 * time.Second),
			Loaded:     true,
			Room:       room,
			Monsters:   []protocol.DungeonMonster{mon},
			Dead:       map[uint16]bool{},
			Maze:       catalog.DungeonMaze{Rooms: []catalog.DungeonRoom{room}, Boss: [2]byte{room.X, room.Y}},
			Visited:    map[uint32][]protocol.DungeonMonster{room.Map: {mon}},
		}
		if _, err := s.ConfirmDeath(1, 10, 10); err != nil {
			t.Fatal(err)
		}
		if err := s.BossCheck(protocol.BossCheckRequest{Actor: 10, Target: 1}, 10); err != nil {
			t.Fatal(err)
		}
		return s
	}
	sessOff := makeSession("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	sessOn := makeSession("cccccccccccccccccccccccccccccccc")

	roleOffAfterMon, _, err := progSvc.Monster(ctx, roleOff, sessOff, 1)
	if err != nil {
		t.Fatal(err)
	}
	roleOnAfterMon, _, err := progSvc.Monster(ctx, roleOn, sessOn, 1)
	if err != nil {
		t.Fatal(err)
	}
	var stOff, stOn character.State
	_ = json.Unmarshal(roleOffAfterMon.State, &stOff)
	_ = json.Unmarshal(roleOnAfterMon.State, &stOn)
	if stOff.Experience == 0 || stOn.Experience != stOff.Experience*2 {
		t.Fatalf("monster EXP with FP Express=%d want 2x base=%d", stOn.Experience, stOff.Experience)
	}

	_, clearOff, _, err := progSvc.Clear(ctx, roleOffAfterMon, sessOff, 1, nextDay)
	if err != nil {
		t.Fatal(err)
	}
	_, clearOn, _, err := progSvc.Clear(ctx, roleOnAfterMon, sessOn, 1, nextDay)
	if err != nil {
		t.Fatal(err)
	}
	if clearOff.Base == 0 || clearOn.Base != clearOff.Base*2 || clearOn.Score != clearOff.Score*2 {
		t.Fatalf("clear EXP with FP Express=(base:%d,score:%d) want 2x (base:%d,score:%d)", clearOn.Base, clearOn.Score, clearOff.Base, clearOff.Score)
	}

	// Toggle OFF -> persists Express=false.
	pkts, enabled, err = w.toggleFatigueExpress(ctx, []byte{0, 0, 0, 0, 0, 0, 0, 0}, nextDay)
	if err != nil || enabled || pkts[1].Payload[2] != 0 {
		t.Fatalf("toggle OFF failed: pkts=%+v enabled=%v err=%v", pkts, enabled, err)
	}
}
