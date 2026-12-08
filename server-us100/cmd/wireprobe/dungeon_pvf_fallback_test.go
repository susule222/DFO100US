package main

import (
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/world"
	"encoding/binary"
	"encoding/json"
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
