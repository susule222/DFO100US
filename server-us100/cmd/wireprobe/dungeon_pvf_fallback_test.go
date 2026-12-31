package main

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"
)

func TestDiscoverInnerPVFFromCurrentJSON(t *testing.T) {
	root := t.TempDir()
	atelier := filepath.Join(root, "runtime", "atelier-data")
	cacheDir := filepath.Join(atelier, "pvf-cache")
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(cacheDir, "deadbeef1234567890ab.inner.pvf")
	if err := os.WriteFile(want, []byte("dummy-pvf"), 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(cacheDir, "ffffffffffffffffffff.inner.pvf")
	if err := os.WriteFile(other, []byte("older-pvf"), 0600); err != nil {
		t.Fatal(err)
	}
	cur := map[string]any{"pvf": map[string]any{"key": "deadbeef1234567890ab"}}
	b, err := json.Marshal(cur)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(atelier, "current.json"), b, 0600); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(root, "runtime", "interactive")
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatal(err)
	}
	got := discoverInnerPVF(outDir)
	if got != want {
		t.Fatalf("discoverInnerPVF(%q) = %q, want %q", outDir, got, want)
	}
}

func TestIsSpecialIsolatedDungeonNeverUsesPVFFallback(t *testing.T) {
	for _, id := range []uint32{catalog.WisdomDungeonID, 100002990, halloweenRedForest, halloweenBlueForest} {
		if !isSpecialIsolatedDungeon(id) {
			t.Fatalf("expected isSpecialIsolatedDungeon(%d) == true", id)
		}
	}
	if isSpecialIsolatedDungeon(7144) || isSpecialIsolatedDungeon(45) {
		t.Fatal("ordinary/story dungeons should not be marked special isolated")
	}
}

func makeSelectDungeonPayload(id uint32) []byte {
	body := make([]byte, 17)
	binary.LittleEndian.PutUint32(body[0:4], id)
	binary.LittleEndian.PutUint16(body[8:10], 0xffff)
	return body
}

func TestPVFDungeonFallbackLiveArchiveGateAndEntry(t *testing.T) {
	pvfPath := discoverInnerPVF(filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json"))
	if pvfPath == "" {
		t.Skip("local inner PVF archive not present; skipping live PVF fallback test")
	}

	w, _ := setupScenarioTestWorld(t, 100, nil, 0)
	dir := filepath.Join("..", "..", "configs", "us100")
	wc, err := catalog.LoadWorld(filepath.Join(dir, "world.generated.json"))
	if err != nil {
		t.Fatalf("load world: %v", err)
	}
	w.service = &world.Service{Store: w.quests.Store, Catalog: wc}
	resolver := newPVFDungeonResolver(pvfPath)
	if resolver == nil {
		t.Fatalf("expected non-nil resolver for %s", pvfPath)
	}
	w.dungeonPVF = resolver

	// Locate a gate-permitted dungeon absent from static dungeons.generated.json
	// whose gate node is currently open with no quests so we can enter cleanly.
	var (
		targetGate uint32
		targetArea catalog.WorldArea
		targetID   uint32
	)
	emptyStatus := map[uint16]string{}
	areaKeys := make([]string, 0, len(wc.Areas))
	for k := range wc.Areas {
		areaKeys = append(areaKeys, k)
	}
	sort.Strings(areaKeys)
	for _, k := range areaKeys {
		area := wc.Areas[k]
		if area.Kind != "[dungeon gate]" || area.Worldmap == 0 || len(area.Walkable) == 0 {
			continue
		}
		w.state.Position.Town = area.Town
		w.state.Position.Area = area.Area
		w.state.Position.X = uint16(area.Walkable[0][0])
		w.state.Position.Y = uint16(area.Walkable[0][1])
		if w.checkTownGate() != nil {
			continue
		}
		for _, node := range w.dungeons.Gates[area.Worldmap] {
			if node.Quest > 0 || isSpecialIsolatedDungeon(node.Dungeon) || !node.Allows(emptyStatus) {
				continue
			}
			if _, ok := w.dungeons.Dungeons[node.Dungeon]; ok {
				continue
			}
			def, ok := resolver.LookupDefinition(node.Dungeon)
			if !ok || def.Tutorial || def.MinimumLevel > 100 {
				continue
			}
			m, err := dungeon.EntryMaze(def, func(uint16) bool { return false })
			if err != nil || len(m.Rooms) < 2 {
				continue
			}
			ov, err := resolver.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, node.Dungeon, nil)
			if err != nil {
				continue
			}
			if err := dungeon.CheckEntryRoute(*ov, def, *m); err != nil {
				continue
			}
			targetGate = area.Worldmap
			targetArea = area
			targetID = node.Dungeon
			break
		}
		if targetID != 0 {
			break
		}
	}
	if targetID == 0 {
		t.Skip("no eligible unimported Quest==0 gate dungeon found in archive")
	}

	staticOnlyRows := gateRowsWithResolver(w.dungeons, nil, targetGate, 100, map[uint16]string{})
	for _, r := range staticOnlyRows {
		if r.ID == targetID {
			t.Fatalf("expected %d to be absent without PVF fallback", targetID)
		}
	}
	withFallbackRows := gateRowsWithResolver(w.dungeons, resolver, targetGate, 100, map[uint16]string{})
	foundRow := false
	for _, r := range withFallbackRows {
		if r.ID == targetID && r.State == 1 {
			foundRow = true
			break
		}
	}
	if !foundRow {
		t.Fatalf("gateRowsWithResolver(gate=%d) did not include fallback dungeon %d", targetGate, targetID)
	}

	// Place character at the gate area and test selectDungeonAt + moveDungeonRoom.
	w.state.Position.Town = targetArea.Town
	w.state.Position.Area = targetArea.Area
	w.state.Position.X = uint16(targetArea.Walkable[0][0])
	w.state.Position.Y = uint16(targetArea.Walkable[0][1])
	staticCountBefore := len(w.dungeons.Dungeons)
	staticMapsBefore := len(w.dungeons.Maps)

	sess, plan, err := w.selectDungeonAt(makeSelectDungeonPayload(targetID), time.Now())
	if err != nil {
		t.Fatalf("selectDungeonAt(%d via PVF fallback) failed: %v", targetID, err)
	}
	if sess == nil || sess.Definition.ID != targetID || w.activeDungeonCatalog == nil {
		t.Fatalf("expected fallback session + activeDungeonCatalog for dungeon %d, got sess=%v overlay=%v", targetID, sess, w.activeDungeonCatalog)
	}
	if len(w.dungeons.Dungeons) != staticCountBefore || len(w.dungeons.Maps) != staticMapsBefore {
		t.Fatalf("shared static catalog mutated: dungeons %d->%d maps %d->%d", staticCountBefore, len(w.dungeons.Dungeons), staticMapsBefore, len(w.dungeons.Maps))
	}
	if !hasPacket(plan, 1, 16) || !hasPacket(plan, 0, 29) {
		t.Fatalf("expected select ack + NOTI 29 start map, got %+v", plan)
	}

	// Verify moving to an adjacent room resolves via activeDungeonCatalog.
	sess.Loaded = true
	w.activeDungeon = sess
	var nextXY [2]byte
	foundAdj := false
	for _, rm := range sess.Maze.Rooms {
		dx := int(rm.X) - int(sess.Room.X)
		dy := int(rm.Y) - int(sess.Room.Y)
		if dx*dx+dy*dy == 1 {
			nextXY = [2]byte{rm.X, rm.Y}
			foundAdj = true
			break
		}
	}
	if foundAdj && sess.RoomCleared() {
		moveBody := []byte{nextXY[0], nextXY[1], 0, 0}
		moved, movePlan, err := w.moveDungeonRoom(moveBody)
		if err != nil {
			t.Fatalf("moveDungeonRoom(%d -> %v via activeDungeonCatalog) failed: %v", targetID, nextXY, err)
		}
		if moved.Room.X != nextXY[0] || moved.Room.Y != nextXY[1] || !hasPacket(movePlan, 0, 29) {
			t.Fatalf("unexpected move result: room=%v plan=%+v", moved.Room, movePlan)
		}
	}

	// Verify CheckEntryRoute passes on quest 3248 / dungeon 7144 static entry too.
	if err := dungeon.CheckEntryRoute(*w.dungeons, w.dungeons.Dungeons[7144], w.dungeons.Dungeons[7144].Mazes[0]); err != nil {
		t.Fatalf("static dungeon 7144 CheckEntryRoute failed: %v", err)
	}

	// Concurrent lookup smoke test for thread safety.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d, ok := resolver.LookupDefinition(targetID); !ok || d.ID != targetID {
				t.Errorf("concurrent LookupDefinition(%d) failed", targetID)
			}
		}()
	}
	wg.Wait()
}

func TestSelectDungeonAtFailureLeavesActiveDungeonCatalogUntouched(t *testing.T) {
	w, _ := setupScenarioTestWorld(t, 100, nil, 0)
	dir := filepath.Join("..", "..", "configs", "us100")
	wc, err := catalog.LoadWorld(filepath.Join(dir, "world.generated.json"))
	if err != nil {
		t.Fatalf("load world: %v", err)
	}
	w.service = &world.Service{Store: w.quests.Store, Catalog: wc}

	var (
		targetArea catalog.WorldArea
		targetID   uint32
	)
	areaKeys := make([]string, 0, len(wc.Areas))
	for k := range wc.Areas {
		areaKeys = append(areaKeys, k)
	}
	sort.Strings(areaKeys)
	emptyStatus := map[uint16]string{}
	for _, k := range areaKeys {
		area := wc.Areas[k]
		if area.Kind != "[dungeon gate]" || area.Worldmap == 0 || len(area.Walkable) == 0 {
			continue
		}
		w.state.Position.Town = area.Town
		w.state.Position.Area = area.Area
		w.state.Position.X = uint16(area.Walkable[0][0])
		w.state.Position.Y = uint16(area.Walkable[0][1])
		if w.checkTownGate() != nil {
			continue
		}
		for _, node := range w.dungeons.Gates[area.Worldmap] {
			if node.Quest > 0 || isSpecialIsolatedDungeon(node.Dungeon) || !node.Allows(emptyStatus) {
				continue
			}
			def, ok := w.dungeons.Dungeons[node.Dungeon]
			if !ok || def.Tutorial || def.NoFatigue || def.MinimumLevel > 100 {
				continue
			}
			if _, err := dungeon.EntryMaze(def, func(uint16) bool { return false }); err != nil {
				continue
			}
			targetArea = area
			targetID = node.Dungeon
			break
		}
		if targetID != 0 {
			break
		}
	}
	if targetID == 0 {
		t.Skip("no eligible static fatigue-consuming Quest==0 gate dungeon found")
	}

	now := time.Now()
	fatigueSvc := &character.FatigueService{
		Store:    w.quests.Store,
		Rules:    character.FatigueRules{DailyLimit: 1, RoomCost: 1, Timezone: "UTC", ResetHour: 6, Source: w.dungeons.Source.Checksum},
		Location: time.UTC,
	}
	if _, _, err := fatigueSvc.EnterRoom(context.Background(), w.account, w.role.ID, "0123456789abcdef0123456789abcdef", 1, false, now); err != nil {
		t.Fatalf("exhaust fatigue failed: %v", err)
	}
	w.fatigue = fatigueSvc
	w.state.Position.Town = targetArea.Town
	w.state.Position.Area = targetArea.Area
	w.state.Position.X = uint16(targetArea.Walkable[0][0])
	w.state.Position.Y = uint16(targetArea.Walkable[0][1])

	sentinel := &catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{999999: {ID: 999999}},
	}
	w.activeDungeonCatalog = sentinel

	if _, _, err := w.selectDungeonAt(makeSelectDungeonPayload(targetID), now); !errors.Is(err, storage.ErrFatigueExhausted) {
		t.Fatalf("expected ErrFatigueExhausted, got %v", err)
	} else {
		plan := w.dungeonSelectRefusalPlan(err)
		if len(plan) != 2 || plan[0].Kind != 0 || plan[0].ID != 9 || plan[1].Kind != 1 || plan[1].ID != 16 ||
			!bytes.Equal(plan[1].Payload, []byte{0x00, 0x16, 0x00, 0x00}) {
			t.Fatalf("fatigue refusal plan mismatch: %+v", plan)
		}
	}
	if w.activeDungeonCatalog != sentinel {
		t.Fatalf("selectDungeonAt failure modified activeDungeonCatalog: got %p, want sentinel %p", w.activeDungeonCatalog, sentinel)
	}
}

func TestDungeonSelectRefusalCodeAndFatiguePlan(t *testing.T) {
	w, _ := setupScenarioTestWorld(t, 100, nil, 0)

	cases := []struct {
		name string
		err  error
		want uint16
	}{
		{"fatigue", storage.ErrFatigueExhausted, protocol.DungeonSelectErrFatigue},
		{"daily", fmt.Errorf("daily entry limit reached"), protocol.DungeonSelectErrDailyLimit},
		{"ticket", fmt.Errorf("missing admission ticket"), protocol.DungeonSelectErrMaterial},
		{"stones", fmt.Errorf("insufficient wisdom stones"), protocol.DungeonSelectErrMaterial},
		{"level", fmt.Errorf("character level too low"), protocol.DungeonSelectErrLevelTooLow},
		{"other", fmt.Errorf("dungeon not eligible"), protocol.DungeonSelectErrIneligible},
	}
	for _, tc := range cases {
		if got := dungeonSelectRefusalCode(tc.err); got != tc.want {
			t.Fatalf("%s: dungeonSelectRefusalCode = %#x, want %#x", tc.name, got, tc.want)
		}
	}

	fatiguePlan := w.dungeonSelectRefusalPlan(storage.ErrFatigueExhausted)
	if len(fatiguePlan) != 2 || fatiguePlan[0].ID != 9 || fatiguePlan[1].ID != 16 ||
		!bytes.Equal(fatiguePlan[1].Payload, []byte{0x00, 0x16, 0x00, 0x00}) {
		t.Fatalf("fatigue refusal plan = %+v, want [NOTI 9, ACK 16 (00160000)]", fatiguePlan)
	}

	otherPlan := w.dungeonSelectRefusalPlan(fmt.Errorf("dungeon not eligible"))
	if len(otherPlan) != 1 || otherPlan[0].ID != 16 ||
		!bytes.Equal(otherPlan[0].Payload, []byte{0x00, 0x13, 0x00, 0x00}) {
		t.Fatalf("non-fatigue refusal plan = %+v, want [ACK 16 (00130000)]", otherPlan)
	}
}

func TestPVFDungeonFallbackSettlementRetryPropagatesOverlay(t *testing.T) {
	pvfPath := discoverInnerPVF(filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json"))
	if pvfPath == "" {
		t.Skip("local inner PVF archive not present; skipping live PVF fallback retry test")
	}

	w, _ := setupScenarioTestWorld(t, 100, nil, 0)
	dir := filepath.Join("..", "..", "configs", "us100")
	wc, err := catalog.LoadWorld(filepath.Join(dir, "world.generated.json"))
	if err != nil {
		t.Fatalf("load world: %v", err)
	}
	w.service = &world.Service{Store: w.quests.Store, Catalog: wc}
	resolver := newPVFDungeonResolver(pvfPath)
	if resolver == nil {
		t.Fatalf("expected non-nil resolver for %s", pvfPath)
	}
	w.dungeonPVF = resolver

	var (
		targetArea catalog.WorldArea
		targetID   uint32
	)
	emptyStatus := map[uint16]string{}
	areaKeys := make([]string, 0, len(wc.Areas))
	for k := range wc.Areas {
		areaKeys = append(areaKeys, k)
	}
	sort.Strings(areaKeys)
	for _, k := range areaKeys {
		area := wc.Areas[k]
		if area.Kind != "[dungeon gate]" || area.Worldmap == 0 || len(area.Walkable) == 0 {
			continue
		}
		w.state.Position.Town = area.Town
		w.state.Position.Area = area.Area
		w.state.Position.X = uint16(area.Walkable[0][0])
		w.state.Position.Y = uint16(area.Walkable[0][1])
		if w.checkTownGate() != nil {
			continue
		}
		for _, node := range w.dungeons.Gates[area.Worldmap] {
			if node.Quest > 0 || isSpecialIsolatedDungeon(node.Dungeon) || !node.Allows(emptyStatus) {
				continue
			}
			if _, ok := w.dungeons.Dungeons[node.Dungeon]; ok {
				continue
			}
			def, ok := resolver.LookupDefinition(node.Dungeon)
			if !ok || def.Tutorial || def.MinimumLevel > 100 {
				continue
			}
			m, err := dungeon.EntryMaze(def, func(uint16) bool { return false })
			if err != nil || len(m.Rooms) < 2 {
				continue
			}
			ov, err := resolver.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, node.Dungeon, nil)
			if err != nil || dungeon.CheckEntryRoute(*ov, def, *m) != nil {
				continue
			}
			targetArea = area
			targetID = node.Dungeon
			break
		}
		if targetID != 0 {
			break
		}
	}
	if targetID == 0 {
		t.Skip("no eligible unimported Quest==0 gate dungeon found in archive")
	}

	w.state.Position.Town = targetArea.Town
	w.state.Position.Area = targetArea.Area
	w.state.Position.X = uint16(targetArea.Walkable[0][0])
	w.state.Position.Y = uint16(targetArea.Walkable[0][1])

	sess, _, err := w.selectDungeonAt(makeSelectDungeonPayload(targetID), time.Now())
	if err != nil {
		t.Fatalf("selectDungeonAt(%d) failed: %v", targetID, err)
	}

	// Mark an active boss dead so sess.Completed() holds for settlementExit.
	boss := protocol.DungeonMonster{Entity: 50001, Level: 100, Template: 9001, Rank: 3, Team: 100}
	sess.Loaded = true
	sess.Room = catalog.DungeonRoom{X: sess.Maze.Boss[0], Y: sess.Maze.Boss[1], Map: sess.Room.Map, Boss: true}
	sess.Monsters = []protocol.DungeonMonster{boss}
	if err := sess.BossCheck(protocol.BossCheckRequest{Actor: 1, Target: boss.Entity}, 1); err != nil {
		t.Fatalf("BossCheck failed: %v", err)
	}
	if _, err := sess.ConfirmDeath(uint32(boss.Entity), 1, 1); err != nil {
		t.Fatalf("ConfirmDeath failed: %v", err)
	}
	if !sess.Completed() {
		t.Fatalf("expected session completed after boss death")
	}

	// Simulate an outdated or cleared overlay before Option 0 (retry) in settlementExit.
	staleOverlay := &catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{999999: {ID: 999999}},
	}
	w.activeDungeon = sess
	w.activeDungeonCatalog = staleOverlay
	w.completionSent = true
	w.resultSent = true
	w.loot = &loot.Service{}
	w.cardPlan = &loot.CardPlan{Run: sess.RunID}
	w.cardReceipt = &loot.CardReceipt{Index: 0}

	pending, _, err := w.settlementExit([]byte{1, 0, 1})
	if err != nil {
		t.Fatalf("settlementExit Option 0 retry failed: %v", err)
	}
	if pending == nil || pending.Definition.ID != targetID {
		t.Fatalf("expected retry pending session for dungeon %d, got %+v", targetID, pending)
	}
	if w.activeDungeonCatalog == nil || w.activeDungeonCatalog == staleOverlay {
		t.Fatalf("expected w.activeDungeonCatalog updated away from stale overlay, got %p", w.activeDungeonCatalog)
	}
	if got := w.activeDungeonCatalog.Dungeons[targetID].ID; got != targetID {
		t.Fatalf("expected w.activeDungeonCatalog to contain dungeon %d, got %d", targetID, got)
	}

	pending.Loaded = true
	w.activeDungeon = pending
	for _, rm := range pending.Maze.Rooms {
		dx := int(rm.X) - int(pending.Room.X)
		dy := int(rm.Y) - int(pending.Room.Y)
		if dx*dx+dy*dy == 1 && pending.RoomCleared() {
			moved, _, err := w.moveDungeonRoom([]byte{rm.X, rm.Y, 0, 0})
			if err != nil {
				t.Fatalf("post-retry moveDungeonRoom(%d -> [%d,%d]) failed: %v", targetID, rm.X, rm.Y, err)
			}
			if moved.Room.X != rm.X || moved.Room.Y != rm.Y {
				t.Fatalf("unexpected post-retry room %v", moved.Room)
			}
			break
		}
	}
}

func TestGoldCavePVFFallbackTeam120RoomMove(t *testing.T) {
	pvfPath := discoverInnerPVF(filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json"))
	if pvfPath == "" {
		t.Skip("local inner PVF archive not present; skipping Gold Cave fallback test")
	}

	w, _ := setupScenarioTestWorld(t, 40, []uint16{3248, 3258}, 3259)
	dir := filepath.Join("..", "..", "configs", "us100")
	wc, err := catalog.LoadWorld(filepath.Join(dir, "world.generated.json"))
	if err != nil {
		t.Fatalf("load world: %v", err)
	}
	w.service = &world.Service{Store: w.quests.Store, Catalog: wc}
	resolver := newPVFDungeonResolver(pvfPath)
	if resolver == nil {
		t.Fatalf("expected non-nil resolver for %s", pvfPath)
	}
	w.dungeonPVF = resolver

	// Place character at a gate whose worldmap allows dungeon 153 (Gold Cave).
	var foundArea *catalog.WorldArea
	for _, area := range wc.Areas {
		if area.Kind != "[dungeon gate]" || area.Worldmap == 0 || len(area.Walkable) == 0 {
			continue
		}
		for _, node := range w.dungeons.Gates[area.Worldmap] {
			if node.Dungeon == 153 {
				a := area
				foundArea = &a
				break
			}
		}
		if foundArea != nil {
			break
		}
	}
	if foundArea == nil {
		t.Skip("no gate node for dungeon 153 found in world catalog")
	}
	w.state.Position.Town = foundArea.Town
	w.state.Position.Area = foundArea.Area
	w.state.Position.X = uint16(foundArea.Walkable[0][0])
	w.state.Position.Y = uint16(foundArea.Walkable[0][1])

	// Verify CheckEntryRoute passes on both Gold Cave maze 0 (free, nil) and maze 1 (Q3259: 70093..70100 with team 120).
	ovFree, err := resolver.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, 153, nil)
	if err != nil {
		t.Fatalf("ResolveForSelection(153, free) failed: %v", err)
	}
	defFree := ovFree.Dungeons[153]
	mazeFree, err := dungeon.EntryMaze(defFree, func(uint16) bool { return false })
	if err != nil {
		t.Fatalf("EntryMaze(153, free) failed: %v", err)
	}
	if err := dungeon.CheckEntryRoute(*ovFree, defFree, *mazeFree); err != nil {
		t.Fatalf("Gold Cave maze 0 CheckEntryRoute failed: %v", err)
	}

	ovQ, err := resolver.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, 153, map[uint16]bool{3259: true})
	if err != nil {
		t.Fatalf("ResolveForSelection(153, Q3259) failed: %v", err)
	}
	defQ := ovQ.Dungeons[153]
	mazeQ, err := dungeon.EntryMaze(defQ, func(q uint16) bool { return q == 3259 })
	if err != nil {
		t.Fatalf("EntryMaze(153, Q3259) failed: %v", err)
	}
	if err := dungeon.CheckEntryRoute(*ovQ, defQ, *mazeQ); err != nil {
		t.Fatalf("Gold Cave maze %d (quest=%d) CheckEntryRoute failed: %v", mazeQ.Index, mazeQ.Quest, err)
	}

	// With quest 3259 accepted, selectDungeonAt selects maze 1 (start 0,1 -> 70093);
	// clear (0,1) and move to (1,1) = map 70094 (which contains [monster team] 120).
	sess, _, err := w.selectDungeonAt(makeSelectDungeonPayload(153), time.Now())
	if err != nil {
		t.Fatalf("selectDungeonAt(153) failed: %v", err)
	}
	if sess.Room.Map != 70093 {
		t.Fatalf("unexpected Gold Cave Q3259 start map = %d, want 70093", sess.Room.Map)
	}
	sess.Loaded = true
	w.activeDungeon = sess
	for _, m := range sess.Monsters {
		if !m.NonCombat {
			if _, err := sess.ConfirmDeath(uint32(m.Entity), w.role.WireID, w.role.WireID); err != nil {
				t.Fatalf("ConfirmDeath(%d) failed: %v", m.Entity, err)
			}
		}
	}
	moveBody := make([]byte, 144)
	moveBody[0], moveBody[1] = 1, 1
	moved, plan, err := w.moveDungeonRoom(moveBody)
	if err != nil {
		t.Fatalf("moveDungeonRoom(70093 -> 70094 team=120) failed: %v", err)
	}
	if moved.Room.Map != 70094 {
		t.Fatalf("moved room map = %d, want 70094", moved.Room.Map)
	}
	if !hasPacket(plan, 1, 45) || !hasPacket(plan, 0, 29) {
		t.Fatalf("expected ACK 45 + NOTI 29, got %+v", plan)
	}
}

func TestDungeon154Q3265LayeredBossChainCompletes(t *testing.T) {
	pvfPath := discoverInnerPVF(filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json"))
	if pvfPath == "" {
		t.Skip("local inner PVF archive not present; skipping Dungeon 154 Q3265 layered boss test")
	}

	w, _ := setupScenarioTestWorld(t, 40, []uint16{3248, 3264}, 3265)
	dir := filepath.Join("..", "..", "configs", "us100")
	wc, err := catalog.LoadWorld(filepath.Join(dir, "world.generated.json"))
	if err != nil {
		t.Fatalf("load world: %v", err)
	}
	w.service = &world.Service{Store: w.quests.Store, Catalog: wc}
	resolver := newPVFDungeonResolver(pvfPath)
	if resolver == nil {
		t.Fatalf("expected non-nil resolver for %s", pvfPath)
	}
	w.dungeonPVF = resolver

	var foundArea *catalog.WorldArea
	for _, area := range wc.Areas {
		if area.Kind != "[dungeon gate]" || area.Worldmap == 0 || len(area.Walkable) == 0 {
			continue
		}
		for _, node := range w.dungeons.Gates[area.Worldmap] {
			if node.Dungeon == 154 {
				a := area
				foundArea = &a
				break
			}
		}
		if foundArea != nil {
			break
		}
	}
	if foundArea == nil {
		t.Skip("no gate node for dungeon 154 found in world catalog")
	}
	w.state.Position.Town = foundArea.Town
	w.state.Position.Area = foundArea.Area
	w.state.Position.X = uint16(foundArea.Walkable[0][0])
	w.state.Position.Y = uint16(foundArea.Walkable[0][1])

	ov, err := resolver.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, 154, map[uint16]bool{3265: true})
	if err != nil {
		t.Fatalf("ResolveForSelection(154, Q3265) failed: %v", err)
	}
	def := ov.Dungeons[154]
	maze, err := dungeon.EntryMaze(def, func(q uint16) bool { return q == 3265 })
	if err != nil || maze.Index != 4 {
		t.Fatalf("EntryMaze(154, Q3265) = maze %+v err=%v, want index 4", maze, err)
	}
	var bossRoom catalog.DungeonRoom
	for _, r := range maze.Rooms {
		if r.X == 1 && r.Y == 0 {
			bossRoom = r
			break
		}
	}
	if !bossRoom.Boss || bossRoom.Map != 70138 || len(bossRoom.LayeredMaps) != 3 ||
		bossRoom.LayeredMaps[0] != 70172 || bossRoom.LayeredMaps[1] != 70173 || bossRoom.LayeredMaps[2] != 70174 {
		t.Fatalf("unexpected D154 Maze 4 boss room: %+v", bossRoom)
	}
	for _, mid := range []uint32{70137, 70138, 70172, 70173, 70174} {
		if _, ok := ov.Maps[mid]; !ok {
			t.Fatalf("expected map %d in ResolveForSelection overlay", mid)
		}
	}

	sess, _, err := w.selectDungeonAt(makeSelectDungeonPayload(154), time.Now())
	if err != nil {
		t.Fatalf("selectDungeonAt(154) failed: %v", err)
	}
	if sess.Room.Map != 70137 {
		t.Fatalf("start map = %d, want 70137", sess.Room.Map)
	}
	sess.Loaded = true
	w.activeDungeon = sess

	// Clear room (0,0) and move normally to (1,0) = 70138 (LayerMode=0).
	for _, m := range sess.Monsters {
		if !m.NonCombat {
			if _, err := sess.ConfirmDeath(uint32(m.Entity), w.role.WireID, w.role.WireID); err != nil {
				t.Fatalf("ConfirmDeath(%d) failed: %v", m.Entity, err)
			}
		}
	}
	moveNormal := make([]byte, 144)
	moveNormal[0], moveNormal[1], moveNormal[10] = 1, 0, 0
	next, plan, err := w.moveDungeonRoom(moveNormal)
	if err != nil {
		t.Fatalf("move (0,0)->(1,0) failed: %v", err)
	}
	if next.Room.Map != 70138 || !next.Room.Boss {
		t.Fatalf("unexpected room after (0,0)->(1,0): %+v", next.Room)
	}
	var noti29 []byte
	for _, pkt := range plan {
		if pkt.ID == 29 {
			noti29 = pkt.Payload
		}
	}
	if len(noti29) < 3 || noti29[2] != 0 {
		t.Fatalf("normal room move NOTI 29 layerMode = %v, want 0", noti29)
	}
	next.Loaded = true
	w.activeDungeon = next

	// Layered [CHANGE MAP] chain: 70138 -> 70172 -> 70173 -> 70174 (even with live scenery monsters).
	wantLayers := []struct {
		mapID     uint32
		minMobs   int
		dummyBoss uint32
	}{
		{mapID: 70172, minMobs: 8},
		{mapID: 70173, minMobs: 6},
		{mapID: 70174, minMobs: 1, dummyBoss: 109012352},
	}
	moveLayered := make([]byte, 144)
	moveLayered[0], moveLayered[1], moveLayered[10] = 1, 0, 1
	for i, want := range wantLayers {
		moved, lplan, err := w.moveDungeonRoom(moveLayered)
		if err != nil {
			t.Fatalf("layered move #%d (-> %d) failed: %v", i+1, want.mapID, err)
		}
		if moved.Room.Map != want.mapID || len(moved.Monsters) < want.minMobs {
			t.Fatalf("layered move #%d room=%d monsters=%d, want map=%d minMobs=%d", i+1, moved.Room.Map, len(moved.Monsters), want.mapID, want.minMobs)
		}
		var lnoti []byte
		for _, pkt := range lplan {
			if pkt.ID == 29 {
				lnoti = pkt.Payload
			}
		}
		if len(lnoti) < 3 || lnoti[2] != 1 {
			t.Fatalf("layered move #%d NOTI 29 layerMode = %v, want 1", i+1, lnoti)
		}
		if i < len(wantLayers)-1 {
			moved.Loaded = true
		}
		w.activeDungeon = moved
	}
	if _, _, err := w.moveDungeonRoom(moveLayered); err == nil {
		t.Fatalf("4th layered move beyond LayeredMaps unexpectedly succeeded")
	}

	// Dummy boss 109012352 self-destructs on 70174 via stay_4.act BEFORE CMD 37
	// arrives, sending CMD 39 with killer = actor WireID while Loaded == false.
	var bossEntity uint16
	for _, m := range w.activeDungeon.Monsters {
		if m.Template == 109012352 && protocol.IsBossRank(m.Rank) && m.NonCombat {
			bossEntity = m.Entity
			break
		}
	}
	if bossEntity == 0 {
		t.Fatalf("expected non-combat dummy boss 109012352 in 70174, got %+v", w.activeDungeon.Monsters)
	}
	deathBody := make([]byte, 64)
	binary.LittleEndian.PutUint32(deathBody[0:4], uint32(bossEntity))
	binary.LittleEndian.PutUint16(deathBody[4:6], w.role.WireID)
	deathPlan, err := w.monsterDeathAt(deathBody, time.Now())
	if err != nil {
		t.Fatalf("pre-load monsterDeathAt dummy boss failed: %v", err)
	}
	if !hasPacket(deathPlan, 0, 38) {
		t.Fatalf("expected NOTI 38 on pre-load dummy boss death, got %+v", deathPlan)
	}
	if !w.activeDungeon.Dead[bossEntity] || w.activeDungeon.Completed() {
		t.Fatalf("unexpected pre-load state: dead=%t completed=%t", w.activeDungeon.Dead[bossEntity], w.activeDungeon.Completed())
	}

	// CMD 37 loading-complete settles the pending boss completion immediately.
	loadPlan, err := w.finishDungeonLoading(make([]byte, 16))
	if err != nil {
		t.Fatalf("finishDungeonLoading 70174 failed: %v", err)
	}
	if !w.activeDungeon.Loaded || !w.activeDungeon.Completed() {
		t.Fatalf("expected Loaded && Completed after CMD 37, got loaded=%t completed=%t", w.activeDungeon.Loaded, w.activeDungeon.Completed())
	}
	if !hasPacket(loadPlan, 0, 30) || !hasPacket(loadPlan, 0, 291) || !hasPacket(loadPlan, 0, 31) {
		t.Fatalf("expected NOTI 30 + NOTI 291 + NOTI 31 on 70174 CMD 37 completion, got %+v", loadPlan)
	}
	active, err := w.quests.Active(context.Background(), w.role)
	if err != nil {
		t.Fatalf("quests.Active failed: %v", err)
	}
	var settled3265 bool
	for _, q := range active {
		if q.ID == 3265 && q.Progress == 0 {
			settled3265 = true
		}
	}
	if !settled3265 {
		t.Fatalf("expected Q3265 progress=0 after clearing 70174, got %+v", active)
	}
}

func TestDungeon51HamelinQ3344MultiBossMazeEntryAndClear(t *testing.T) {
	pvfPath := discoverInnerPVF(filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json"))
	if pvfPath == "" {
		t.Skip("local inner PVF archive not present; skipping Dungeon 51 live PVF test")
	}

	w, _ := setupScenarioTestWorld(t, 59, nil, 0)
	resolver := newPVFDungeonResolver(pvfPath)
	if resolver == nil {
		t.Fatalf("expected non-nil resolver for %s", pvfPath)
	}

	// 1. Quest 3344 route (Maze 4, [boss map] 3 0 4 0 3 0).
	overlay3344, err := resolver.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, 51, map[uint16]bool{3344: true})
	if err != nil {
		t.Fatalf("ResolveForSelection(D51, Q3344) failed: %v", err)
	}
	def51 := overlay3344.Dungeons[51]
	chosen3344, err := dungeon.EntryMaze(def51, func(q uint16) bool { return q == 3344 })
	if err != nil {
		t.Fatalf("EntryMaze(D51, Q3344) failed: %v", err)
	}
	if len(chosen3344.Pending) != 0 || chosen3344.Index != 4 || chosen3344.Start != ([2]byte{0, 0}) || chosen3344.Boss != ([2]byte{3, 0}) {
		t.Fatalf("unexpected D51 Q3344 maze: index=%d start=%v boss=%v pending=%v", chosen3344.Index, chosen3344.Start, chosen3344.Boss, chosen3344.Pending)
	}
	var bossMap uint32
	for _, rm := range chosen3344.Rooms {
		if rm.X == 3 && rm.Y == 0 {
			bossMap = rm.Map
			if !rm.Boss {
				t.Fatalf("expected room (3,0) to have Boss=true: %+v", rm)
			}
		}
	}
	if bossMap != 76329 {
		t.Fatalf("expected Q3344 boss room map 76329, got %d", bossMap)
	}
	if err := dungeon.CheckEntryRoute(*overlay3344, def51, *chosen3344); err != nil {
		t.Fatalf("CheckEntryRoute(D51, Q3344) failed: %v", err)
	}

	// 2. Free route (Maze 0, [boss map] 1 0 1 1 2 0).
	overlayFree, err := resolver.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, 51, map[uint16]bool{})
	if err != nil {
		t.Fatalf("ResolveForSelection(D51, free) failed: %v", err)
	}
	chosenFree, err := dungeon.EntryMaze(overlayFree.Dungeons[51], func(uint16) bool { return false })
	if err != nil {
		t.Fatalf("EntryMaze(D51, free) failed: %v", err)
	}
	if len(chosenFree.Pending) != 0 || chosenFree.Index != 0 {
		t.Fatalf("unexpected D51 free maze: index=%d pending=%v", chosenFree.Index, chosenFree.Pending)
	}
	if err := dungeon.CheckEntryRoute(*overlayFree, overlayFree.Dungeons[51], *chosenFree); err != nil {
		t.Fatalf("CheckEntryRoute(D51, free) failed: %v", err)
	}
}

func TestMetroCenterQuest3973TimePlazaEntryAndClear(t *testing.T) {
	pvfPath := discoverInnerPVF(filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json"))
	if pvfPath == "" {
		t.Skip("local inner PVF archive not present; skipping Metro Center live PVF test")
	}
	w, _ := setupScenarioTestWorld(t, 93, nil, 0)
	resolver := newPVFDungeonResolver(pvfPath)
	if resolver == nil {
		t.Fatalf("expected non-nil resolver for %s", pvfPath)
	}

	// Verify all 5 Metro Center dungeons' final quest mazes (before [Beast dungeon]) resolve cleanly.
	cases := []struct {
		dungeon uint32
		quest   uint16
	}{
		{310, 3973},
		{311, 7960},
		{312, 4885},
		{313, 7947},
		{314, 7949},
	}
	for _, tc := range cases {
		overlay, err := resolver.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, tc.dungeon, map[uint16]bool{tc.quest: true})
		if err != nil {
			t.Fatalf("ResolveForSelection(D%d, Q%d) failed: %v", tc.dungeon, tc.quest, err)
		}
		def := overlay.Dungeons[tc.dungeon]
		chosen, err := dungeon.EntryMaze(def, func(q uint16) bool { return q == tc.quest })
		if err != nil {
			t.Fatalf("EntryMaze(D%d, Q%d) failed: %v", tc.dungeon, tc.quest, err)
		}
		if len(chosen.Pending) != 0 {
			t.Fatalf("D%d Q%d maze %d still has pending: %v", tc.dungeon, tc.quest, chosen.Index, chosen.Pending)
		}
		if _, err := dungeon.Select(*overlay, protocol.DungeonSelection{ID: tc.dungeon}, 93, map[uint16]bool{tc.quest: true}); err != nil {
			t.Fatalf("dungeon.Select(D%d, Q%d) failed: %v", tc.dungeon, tc.quest, err)
		}
	}

	// Full run check for Dungeon 310 Q3973 (离别时刻): 76780 -> 76781 -> dummy boss 75100 death.
	overlay310, err := resolver.ResolveForSelection(w.dungeons.Source, w.dungeons.Gates, 310, map[uint16]bool{3973: true})
	if err != nil {
		t.Fatalf("ResolveForSelection(D310, Q3973) failed: %v", err)
	}
	sess, err := dungeon.Select(*overlay310, protocol.DungeonSelection{ID: 310}, 93, map[uint16]bool{3973: true})
	if err != nil {
		t.Fatalf("dungeon.Select(D310, Q3973) failed: %v", err)
	}
	if sess.Maze.Index != 5 || sess.Room.Map != 76780 || sess.Maze.Boss != ([2]byte{1, 0}) {
		t.Fatalf("unexpected D310 Q3973 session: maze=%d startMap=%d boss=%v", sess.Maze.Index, sess.Room.Map, sess.Maze.Boss)
	}
	sess.MarkLoaded()
	if !sess.RoomCleared() {
		t.Fatalf("expected start room 76780 auto-cleared (friendly Team 0 NPC only)")
	}
	sess, err = sess.Move(*overlay310, [2]byte{1, 0})
	if err != nil {
		t.Fatalf("Move(1,0) to 76781 failed: %v", err)
	}
	if sess.Room.Map != 76781 {
		t.Fatalf("expected boss map 76781, got %d", sess.Room.Map)
	}
	sess.MarkLoaded()
	var dummyBoss uint16
	for _, m := range sess.Monsters {
		if m.Template == 75100 {
			dummyBoss = m.Entity
			break
		}
	}
	if dummyBoss == 0 {
		t.Fatalf("dummy boss 75100 missing in map 76781 monsters: %+v", sess.Monsters)
	}
	if _, err := sess.ConfirmDeath(uint32(dummyBoss), 65535, 10); err != nil {
		t.Fatalf("ConfirmDeath dummy boss 75100 failed: %v", err)
	}
	if !sess.Completed() {
		t.Fatalf("expected D310 Q3973 completed after dummy boss 75100 death")
	}
	var saw76781 bool
	for _, mid := range sess.ClearedMaps() {
		if mid == 76781 {
			saw76781 = true
		}
	}
	if !saw76781 {
		t.Fatalf("expected 76781 in ClearedMaps: %v", sess.ClearedMaps())
	}
}

func TestMoveDungeonRoomLayeredFlashbackReturnEmitsLayerMode2Revisit(t *testing.T) {
	w, _ := setupScenarioTestWorld(t, 60, nil, 0)
	dcat := catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{
			148: {
				ID:         148,
				BasisLevel: 56,
				Mazes: []catalog.DungeonMaze{{
					Index: 3,
					Quest: 3444,
					Start: [2]byte{3, 1},
					Boss:  [2]byte{3, 2},
					Rooms: []catalog.DungeonRoom{
						{X: 3, Y: 1, Map: 53653},
						{X: 3, Y: 2, Map: 53654, Boss: true, LayeredMaps: []uint32{53662}},
					},
				}},
			},
		},
		Maps: map[uint32]catalog.ScriptRecord{
			53653: {},
			53654: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[monster]"},
					{Type: 0, Value: 107004988}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 390}, {Type: 0, Value: 257}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[boss]"},
				},
			},
			53662: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[monster]"},
					{Type: 0, Value: 65018}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 390}, {Type: 0, Value: 257}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
				},
			},
		},
	}
	w.dungeons = &dcat
	sess, err := dungeon.Select(dcat, protocol.DungeonSelection{ID: 148}, 60, map[uint16]bool{3444: true})
	if err != nil {
		t.Fatalf("dungeon.Select(148): %v", err)
	}
	sess.Loaded = true
	w.activeDungeon = sess

	// Enter base boss room (3, 2) = 53654 (LayerMode=0, roomFlag=1).
	moveBase := make([]byte, 144)
	moveBase[0], moveBase[1], moveBase[10] = 3, 2, 0
	next, _, err := w.moveDungeonRoom(moveBase)
	if err != nil {
		t.Fatalf("moveDungeonRoom -> 53654: %v", err)
	}
	next.Loaded = true
	w.activeDungeon = next

	// First layered [CHANGE MAP]: 53654 -> 53662 (LayerMode=1, roomFlag=1).
	moveLayered := make([]byte, 144)
	moveLayered[0], moveLayered[1], moveLayered[10] = 3, 2, 1
	next, plan1, err := w.moveDungeonRoom(moveLayered)
	if err != nil {
		t.Fatalf("moveDungeonRoom layered #1 -> 53662: %v", err)
	}
	if next.Room.Map != 53662 || next.LayerStep != 1 {
		t.Fatalf("after layered #1: map=%d step=%d, want 53662 step 1", next.Room.Map, next.LayerStep)
	}
	var noti1 []byte
	for _, pkt := range plan1 {
		if pkt.ID == 29 {
			noti1 = pkt.Payload
		}
	}
	if len(noti1) <= 14 || noti1[2] != 1 || noti1[13] != 1 {
		t.Fatalf("layered #1 NOTI 29 unexpected: len=%d bytes[0..14]=%x, want LayerMode=1 roomFlag=1", len(noti1), noti1[:min(len(noti1), 14)])
	}
	next.Loaded = true
	w.activeDungeon = next

	// Second layered [CHANGE MAP]: 53662 -> base 53654 (LayerMode=2, roomFlag=0, len=16).
	next, plan2, err := w.moveDungeonRoom(moveLayered)
	if err != nil {
		t.Fatalf("moveDungeonRoom layered #2 return -> 53654: %v", err)
	}
	if next.Room.Map != 53654 || next.LayerStep != 0 {
		t.Fatalf("after layered #2: map=%d step=%d, want 53654 step 0", next.Room.Map, next.LayerStep)
	}
	var noti2 []byte
	for _, pkt := range plan2 {
		if pkt.ID == 29 {
			noti2 = pkt.Payload
		}
	}
	if len(noti2) != 16 || noti2[0] != 3 || noti2[1] != 2 || noti2[2] != 2 || noti2[13] != 0 || noti2[14] != 0 || noti2[15] != 0 {
		t.Fatalf("layered #2 NOTI 29 = %x (len=%d), want 16-byte LayerMode=2 roomFlag=0", noti2, len(noti2))
	}
}

func TestMoveDungeonRoomClearedRevisitEmitsFlag0ForStrongleg235(t *testing.T) {
	w, _ := setupScenarioTestWorld(t, 84, nil, 0)
	dcat := catalog.DungeonCatalog{
		Dungeons: map[uint32]catalog.DungeonDefinition{
			235: {
				ID:           235,
				MinimumLevel: 84,
				BasisLevel:   84,
				Mazes: []catalog.DungeonMaze{{
					Index: 0,
					Quest: 3772,
					Size:  [2]byte{3, 2},
					Start: [2]byte{1, 1},
					Boss:  [2]byte{1, 0},
					Rooms: []catalog.DungeonRoom{
						{X: 1, Y: 1, Map: 310023},
						{X: 0, Y: 1, Map: 310024},
						{X: 2, Y: 1, Map: 310025},
						{X: 1, Y: 0, Map: 310026, Boss: true},
					},
				}},
			},
			236: {
				ID:            236,
				MinimumLevel:  84,
				BasisLevel:    84,
				MoveEvenEnemy: true,
				Mazes: []catalog.DungeonMaze{{
					Index: 0,
					Size:  [2]byte{2, 1},
					Start: [2]byte{0, 0},
					Boss:  [2]byte{1, 0},
					Rooms: []catalog.DungeonRoom{
						{X: 0, Y: 0, Map: 410001},
						{X: 1, Y: 0, Map: 410002, Boss: true},
					},
				}},
			},
		},
		Maps: map[uint32]catalog.ScriptRecord{
			310023: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[monster]"},
					{Type: 0, Value: 107005000}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 614}, {Type: 0, Value: 319}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
					{Type: 3, Text: "[monster team]"},
					{Type: 0, Value: 0},
				},
			},
			310024: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[monster]"},
					{Type: 0, Value: 56306}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 672}, {Type: 0, Value: 341}, {Type: 0, Value: 20000}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
				},
			},
			310025: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[monster]"},
					{Type: 0, Value: 56307}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 852}, {Type: 0, Value: 334}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
				},
			},
			310026: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[monster]"},
					{Type: 0, Value: 107005000}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 916}, {Type: 0, Value: 460}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
					{Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 1502}, {Type: 0, Value: -81}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[dummy]"}, {Type: 6, Text: "[boss]"},
					{Type: 3, Text: "[monster team]"},
					{Type: 0, Value: 0}, {Type: 0, Value: 100},
				},
			},
			410001: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[monster]"},
					{Type: 0, Value: 56306}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 500}, {Type: 0, Value: 300}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
				},
			},
			410002: {
				Cells: []pvf.Token{
					{Type: 3, Text: "[monster]"},
					{Type: 0, Value: 56307}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 500}, {Type: 0, Value: 300}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1}, {Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[boss]"},
				},
			},
		},
	}
	w.dungeons = &dcat

	findNoti29 := func(plan []outboundPacket) []byte {
		for _, pkt := range plan {
			if pkt.Kind == 0 && pkt.ID == 29 {
				return pkt.Payload
			}
		}
		t.Fatalf("missing NOTI 29 in plan: %+v", plan)
		return nil
	}
	move := func(x, y byte) (*dungeon.Session, []byte) {
		body := make([]byte, 144)
		body[0], body[1] = x, y
		next, plan, err := w.moveDungeonRoom(body)
		if err != nil {
			t.Fatalf("moveDungeonRoom(%d,%d): %v", x, y, err)
		}
		return next, findNoti29(plan)
	}

	// 1. Start in (1,1) map 310023 (Team-0 bomb_soldier only).
	sess, err := dungeon.Select(dcat, protocol.DungeonSelection{ID: 235}, 84, map[uint16]bool{3772: true})
	if err != nil {
		t.Fatalf("dungeon.Select(235): %v", err)
	}
	sess.MarkLoaded()
	w.activeDungeon = sess

	// 2. Move left to (0,1) map 310024: first load (flag=1, len>16). Kill 56306.
	next, n29 := move(0, 1)
	if len(n29) <= 16 || n29[13] != 1 {
		t.Fatalf("310024 first load expected flag=1 len>16, got len=%d flag=%d", len(n29), n29[13])
	}
	next.MarkLoaded()
	if _, err := next.ConfirmDeath(uint32(next.Monsters[0].Entity), w.role.WireID, w.role.WireID); err != nil {
		t.Fatalf("kill 56306: %v", err)
	}
	w.activeDungeon = next

	// 3. Return to (1,1) map 310023: cleared revisit must emit 16-byte flag=0 LayerMode=0.
	next, n29 = move(1, 1)
	if len(n29) != 16 || n29[0] != 1 || n29[1] != 1 || n29[2] != 0 || n29[13] != 0 {
		t.Fatalf("310023 first return = %x (len=%d), want 16-byte LayerMode=0 flag=0", n29, len(n29))
	}
	next.MarkLoaded()
	w.activeDungeon = next

	// 4. Move right to (2,1) map 310025: first load (flag=1). Kill 56307.
	next, n29 = move(2, 1)
	if len(n29) <= 16 || n29[13] != 1 {
		t.Fatalf("310025 first load expected flag=1 len>16, got len=%d flag=%d", len(n29), n29[13])
	}
	next.MarkLoaded()
	if _, err := next.ConfirmDeath(uint32(next.Monsters[0].Entity), w.role.WireID, w.role.WireID); err != nil {
		t.Fatalf("kill 56307: %v", err)
	}
	w.activeDungeon = next

	// 5. Return to (1,1) map 310023: cleared revisit must emit 16-byte flag=0 LayerMode=0.
	next, n29 = move(1, 1)
	if len(n29) != 16 || n29[0] != 1 || n29[1] != 1 || n29[2] != 0 || n29[13] != 0 {
		t.Fatalf("310023 second return = %x (len=%d), want 16-byte LayerMode=0 flag=0", n29, len(n29))
	}
	next.MarkLoaded()
	w.activeDungeon = next

	// 6. Enter boss room (1,0) map 310026: first load (flag=1); script destroys dummy boss 1 -> Completed.
	next, n29 = move(1, 0)
	if len(n29) <= 16 || n29[13] != 1 {
		t.Fatalf("310026 boss first load expected flag=1 len>16, got len=%d flag=%d", len(n29), n29[13])
	}
	next.MarkLoaded()
	var dummyBoss uint16
	for _, m := range next.Monsters {
		if m.Template == 1 && m.Rank == 3 {
			dummyBoss = m.Entity
			break
		}
	}
	if dummyBoss == 0 {
		t.Fatalf("missing dummy boss in 310026: %+v", next.Monsters)
	}
	if _, err := next.ConfirmDeath(uint32(dummyBoss), 65535, w.role.WireID); err != nil {
		t.Fatalf("dummy boss death: %v", err)
	}
	if !next.Completed() {
		t.Fatal("expected dungeon 235 to complete after dummy boss 1 dies with killer=65535")
	}

	// 7. Revisit while normal combat monsters remain alive (MoveEvenEnemy=true): must stay flag=1.
	sess2, err := dungeon.Select(dcat, protocol.DungeonSelection{ID: 236}, 84, nil)
	if err != nil {
		t.Fatalf("dungeon.Select(236): %v", err)
	}
	sess2.MarkLoaded()
	w.activeDungeon = sess2
	next2, n29 := move(1, 0)
	if len(n29) <= 16 || n29[13] != 1 {
		t.Fatalf("410002 first load expected flag=1 len>16, got len=%d flag=%d", len(n29), n29[13])
	}
	next2.MarkLoaded()
	w.activeDungeon = next2
	_, n29 = move(0, 0)
	if len(n29) <= 16 || n29[13] != 1 {
		t.Fatalf("410001 revisit with live normal monster expected flag=1 len>16, got len=%d flag=%d", len(n29), n29[13])
	}
}
