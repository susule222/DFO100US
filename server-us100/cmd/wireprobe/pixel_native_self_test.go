package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func TestPixelNativeSelfUsesExactTypeAndStablePointers(t *testing.T) {
	mem := map[uintptr][]byte{}
	ptr := func(key, val uintptr) { mem[key] = binary.LittleEndian.AppendUint64(nil, uint64(val)) }
	const base, manager, actor = 0x140000000, 0x00034000, 0x000a2000
	ptr(base+pixelWorldManagerSlot, manager)
	ptr(manager+pixelSelfPointer, actor)
	body := make([]byte, 0x90)
	mem[actor] = body
	mem[actor+pixelSelfHPMax] = binary.LittleEndian.AppendUint32(nil, 1000)
	binary.LittleEndian.PutUint64(body, base+pixelSelfVTable)
	binary.LittleEndian.PutUint32(body[0x10:], 4)
	binary.LittleEndian.PutUint32(body[0x30:], 6870)
	binary.LittleEndian.PutUint32(body[0x34:], 4900)
	binary.LittleEndian.PutUint32(body[0x8c:], 53)
	read := func(addr uintptr, p []byte) bool { return copy(p, mem[addr]) == len(p) }
	if got, err := readPixelNativeSelf(base, read); err != nil ||
		got != (pixelNativeSelf{actor, 6870, 4900, 53, 1000}) {
		t.Fatalf("unreadable known V224 fields: %+v %v", got, err)
	}
	binary.LittleEndian.PutUint32(body[0x10:], 5)
	if _, err := readPixelNativeSelf(base, read); err == nil {
		t.Fatal("a monster object was used as the native player's actor")
	}
	binary.LittleEndian.PutUint32(body[0x10:], 4)
	swap := func(addr uintptr, p []byte) bool {
		if addr == actor+pixelSelfHPMax {
			ptr(manager+pixelSelfPointer, actor+0x1000)
		}
		return read(addr, p)
	}
	if _, err := readPixelNativeSelf(base, swap); err == nil {
		t.Fatal("racing actor replacement passed native evidence")
	}
}

func TestPixelNativeSelfObservationRequiresRecentSameActorKO(t *testing.T) {
	const day = "2026-12-04"
	who := storage.PixelFatigueOwner{Account: 3, Role: 20}
	tap := &pixelNativeSelfTap{who: who, day: day, done: make(chan struct{})}
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	s := pixelNativeSelf{actor: 1, X: 6870, Y: 4900, Max: 100}
	tap.observe(s, at)
	if tap.recentKO(who, day, at) {
		t.Fatal("already-dead actor was accepted without transition")
	}
	s.HP = 25
	tap.observe(s, at)
	s.X++
	if k, _ := tap.observe(s, at.Add(time.Millisecond)); k != "position_changed" {
		t.Fatal("did not observe a native movement change")
	}
	s.HP = 0
	if k, _ := tap.observe(s, at.Add(2*time.Millisecond)); k != "hp_decreased" {
		t.Fatal("did not observe a native HP drop")
	}
	if !tap.recentKO(who, day, at.Add(time.Second)) || tap.recentKO(who, day, at.Add(3*time.Second)) ||
		tap.recentKO(storage.PixelFatigueOwner{Account: 3, Role: 22}, day, at) {
		t.Fatal("KO time or owner scope failed")
	}
	s.actor++
	tap.observe(s, at.Add(time.Second))
	if tap.recentKO(who, day, at.Add(time.Second)) {
		t.Fatal("previous native actor's KO leaked to its replacement")
	}
}

func TestPixelNativeSceneReadsMonstersAndMapObjects(t *testing.T) {
	mem := map[uintptr][]byte{}
	ptr := func(key, val uintptr) { mem[key] = binary.LittleEndian.AppendUint64(nil, uint64(val)) }
	const (
		base    = uintptr(0x140000000)
		manager = uintptr(0x00034000)
		player  = uintptr(0x000a2000)
		mobVec  = uintptr(0x000b0000)
		mob1    = uintptr(0x000c1000)
		mob2    = uintptr(0x000c2000)
		objVec  = uintptr(0x000d0000)
	)
	ptr(base+pixelWorldManagerSlot, manager)
	ptr(manager+pixelSelfPointer, player)
	ptr(manager+pixelMonsterVecFirst, mobVec)
	ptr(manager+pixelMonsterVecLast, mobVec+16)
	ptr(manager+pixelMapObjVecFirst, objVec)
	ptr(manager+pixelMapObjVecLast, objVec+pixelMapObjStride)

	pBody := make([]byte, 0x90)
	binary.LittleEndian.PutUint64(pBody, uint64(base+pixelSelfVTable))
	binary.LittleEndian.PutUint32(pBody[0x10:], 4)
	binary.LittleEndian.PutUint32(pBody[0x30:], 6870)
	binary.LittleEndian.PutUint32(pBody[0x34:], 4900)
	binary.LittleEndian.PutUint32(pBody[0x8c:], 800)
	mem[player] = pBody
	mem[player+pixelSelfHPMax] = binary.LittleEndian.AppendUint32(nil, 1000)

	vecBuf := make([]byte, 16)
	binary.LittleEndian.PutUint64(vecBuf[0:], uint64(mob1))
	binary.LittleEndian.PutUint64(vecBuf[8:], uint64(mob2))
	mem[mobVec] = vecBuf

	mBody1 := make([]byte, 0x90)
	binary.LittleEndian.PutUint64(mBody1, uint64(base+pixelMonsterVTable))
	binary.LittleEndian.PutUint32(mBody1[0x10:], pixelMonsterType)
	binary.LittleEndian.PutUint32(mBody1[0x30:], 6900)
	binary.LittleEndian.PutUint32(mBody1[0x34:], 4920)
	binary.LittleEndian.PutUint32(mBody1[pixelActorTemplateOffset:], 9)
	binary.LittleEndian.PutUint32(mBody1[0x8c:], 520)
	mem[mob1] = mBody1
	mem[mob1+pixelSelfHPMax] = binary.LittleEndian.AppendUint32(nil, 1040)

	// Invalid monster (wrong type) must be skipped cleanly without failing the scene.
	mBody2 := make([]byte, 0x90)
	binary.LittleEndian.PutUint64(mBody2, uint64(base+pixelMonsterVTable))
	binary.LittleEndian.PutUint32(mBody2[0x10:], 4)
	mem[mob2] = mBody2
	mem[mob2+pixelSelfHPMax] = binary.LittleEndian.AppendUint32(nil, 1040)

	objBuf := make([]byte, pixelMapObjStride)
	binary.LittleEndian.PutUint64(objBuf, uint64(base+pixelMapObjVTable))
	binary.LittleEndian.PutUint32(objBuf[0x10:], pixelMapObjType)
	binary.LittleEndian.PutUint32(objBuf[0x30:], 6905)
	binary.LittleEndian.PutUint32(objBuf[0x34:], 4925)
	binary.LittleEndian.PutUint32(objBuf[pixelActorTemplateOffset:], 14)
	binary.LittleEndian.PutUint32(objBuf[pixelMapObjFlagOffset:], 1)
	mem[objVec] = objBuf

	read := func(addr uintptr, p []byte) bool {
		b, ok := mem[addr]
		return ok && copy(p, b) == len(p)
	}
	scene, err := readPixelNativeScene(base, read)
	if err != nil {
		t.Fatalf("readPixelNativeScene failed: %v", err)
	}
	if len(scene.Monsters) != 1 || scene.Monsters[0] != (pixelNativeMonster{mob1, 9, 6900, 4920, 520, 1040}) {
		t.Fatalf("unexpected native monsters: %+v", scene.Monsters)
	}
	if len(scene.MapObjects) != 1 || scene.MapObjects[0] != (pixelNativeMapObject{14, 6905, 4925, 1}) {
		t.Fatalf("unexpected native map objects: %+v", scene.MapObjects)
	}
	// Racing monster vector resize during read must fail stability check.
	racy := func(addr uintptr, p []byte) bool {
		if addr == objVec {
			ptr(manager+pixelMonsterVecLast, mobVec+24)
		}
		return read(addr, p)
	}
	if _, err := readPixelNativeScene(base, racy); err == nil {
		t.Fatal("racing monster vector change passed stability check")
	}
}

func TestPixelNativeEnemyKOClaimAndReplayGuard(t *testing.T) {
	const day = "2026-12-04"
	who := storage.PixelFatigueOwner{Account: 3, Role: 20, Source: "src", Season: "1"}
	roster := catalog.PixelEncounterCatalog{
		Monsters: map[uint32]catalog.PixelMonsterDefinition{
			9: {ID: 9, Status: [4]uint32{124, 50, 1040, 500}, EXP: 51, RespawnMS: 30000},
		},
		Spawns: []catalog.PixelMonsterSpawn{
			{Monster: 9, X: 1000, Y: 1000},
			{Monster: 9, X: 6900, Y: 4920},
		},
	}
	tap := &pixelNativeSelfTap{who: who, day: day, done: make(chan struct{})}
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	self := pixelNativeSelf{actor: 0x100, X: 6870, Y: 4900, HP: 900, Max: 1000}

	// Already-dead monster on initial observation cannot be claimed.
	tap.observeScene(pixelNativeScene{
		Self:     self,
		Monsters: []pixelNativeMonster{{actor: 0x200, Template: 9, X: 6900, Y: 4920, HP: 0, Max: 1040}},
	}, at)
	if _, _, ok := tap.claimRecentEnemyKO(who, day, 9, roster, at); ok {
		t.Fatal("already-dead monster was claimed without a live HP transition")
	}

	// Alive -> hit -> KO transition with player alive and map object activation.
	tap.observeScene(pixelNativeScene{
		Self:       self,
		Monsters:   []pixelNativeMonster{{actor: 0x201, Template: 9, X: 6902, Y: 4918, HP: 1040, Max: 1040}},
		MapObjects: []pixelNativeMapObject{{Template: 14, X: 6902, Y: 4918, Active: 0}},
	}, at.Add(100*time.Millisecond))
	_, evHit := tap.observeScene(pixelNativeScene{
		Self:       self,
		Monsters:   []pixelNativeMonster{{actor: 0x201, Template: 9, X: 6902, Y: 4918, HP: 400, Max: 1040}},
		MapObjects: []pixelNativeMapObject{{Template: 14, X: 6902, Y: 4918, Active: 0}},
	}, at.Add(250*time.Millisecond))
	if len(evHit) != 1 || evHit[0].Change != "enemy_hp_decreased" {
		t.Fatalf("expected enemy_hp_decreased, got %+v", evHit)
	}
	_, evKO := tap.observeScene(pixelNativeScene{
		Self:       self,
		Monsters:   []pixelNativeMonster{{actor: 0x201, Template: 9, X: 6902, Y: 4918, HP: 0, Max: 1040}},
		MapObjects: []pixelNativeMapObject{{Template: 14, X: 6902, Y: 4918, Active: 1}},
	}, at.Add(400*time.Millisecond))
	if len(evKO) != 1 || evKO[0].Change != "enemy_ko" {
		t.Fatalf("expected enemy_ko, got %+v", evKO)
	}
	ko, mark, ok := tap.claimRecentEnemyKO(who, day, 9, roster, at.Add(500*time.Millisecond))
	if !ok || ko.Spawn != 1 || !ko.MaterialObserved || ko.Key == "" {
		t.Fatalf("expected nearest spawn 1 + material observed, got %+v ok=%v", ko, ok)
	}
	// Wrong template or wrong role must be denied.
	if _, _, ok := tap.claimRecentEnemyKO(who, day, 10, roster, at.Add(500*time.Millisecond)); ok {
		t.Fatal("wrong template was claimed")
	}
	if _, _, ok := tap.claimRecentEnemyKO(storage.PixelFatigueOwner{Account: 3, Role: 99, Source: "src", Season: "1"}, day, 9, roster, at.Add(500*time.Millisecond)); ok {
		t.Fatal("wrong role claimed another owner's KO")
	}
	mark()
	if _, _, ok := tap.claimRecentEnemyKO(who, day, 9, roster, at.Add(500*time.Millisecond)); ok {
		t.Fatal("consumed enemy KO was claimed twice")
	}
	// Monster KO while player HP == 0 must not be credited.
	deadSelf := self
	deadSelf.HP = 0
	tap.observeScene(pixelNativeScene{
		Self:     self,
		Monsters: []pixelNativeMonster{{actor: 0x202, Template: 9, X: 6902, Y: 4918, HP: 1040, Max: 1040}},
	}, at.Add(600*time.Millisecond))
	tap.observeScene(pixelNativeScene{
		Self:     deadSelf,
		Monsters: []pixelNativeMonster{{actor: 0x202, Template: 9, X: 6902, Y: 4918, HP: 0, Max: 1040}},
	}, at.Add(750*time.Millisecond))
	if _, _, ok := tap.claimRecentEnemyKO(who, day, 9, roster, at.Add(800*time.Millisecond)); ok {
		t.Fatal("enemy KO was credited while player was dead")
	}
}

func TestPixelNativeEnemyKOSettlesThroughWorldDispatcher(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "pixel-native.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "pixel-native-live")
	if err != nil {
		t.Fatal(err)
	}
	const srcHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "PixelNativeLive",
		State:         json.RawMessage(`{"fatigue":156}`),
		ConfigVersion: srcHash,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 81
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := start.Add(12 * time.Hour)
	window := events.SummerAttendancePolicy{
		Enabled:  true,
		StartsAt: start.Format(time.RFC3339),
		EndsAt:   start.Add(30 * 24 * time.Hour).Format(time.RFC3339),
	}
	levelXP := make([]uint32, 300)
	for i := range levelXP {
		levelXP[i] = uint32(100 * (i + 1))
	}
	rules := catalog.LegacyPixelRules{
		DefaultGold:   0,
		DailyRecovery: uint32(events.PixelFatiguePotionRecovery),
		Fatigue:       [3]uint32{3, 0, 0},
		StarterStack:  [2]uint32{1001, 1},
		StarterSlot:   0,
		StarterEquip:  1001,
		LevelXP:       levelXP,
	}
	roster := catalog.PixelEncounterCatalog{
		Monsters: make(map[uint32]catalog.PixelMonsterDefinition, 26),
		Spawns:   make([]catalog.PixelMonsterSpawn, 191),
	}
	for id := uint32(1); id <= 26; id++ {
		roster.Monsters[id] = catalog.PixelMonsterDefinition{ID: id, Status: [4]uint32{124, 50, 1040, 500}, EXP: 51, RespawnMS: 30000}
	}
	for i := range roster.Spawns {
		roster.Spawns[i] = catalog.PixelMonsterSpawn{Monster: 9, X: uint32(1000 + i*10), Y: 2000}
	}
	roster.Spawns[7] = catalog.PixelMonsterSpawn{Monster: 9, X: 6900, Y: 4920}
	who := storage.PixelFatigueOwner{Account: account, Role: role.ID, Source: srcHash, Season: events.SummerSeasonKey(start)}
	day := at.Format(time.DateOnly)
	baseSnap := make([]byte, protocol.PixelSnapshotSize)
	baseSnap[0] = 1
	binary.LittleEndian.PutUint16(baseSnap[0x4e:], 1)
	binary.LittleEndian.PutUint16(baseSnap[0x58:], 1001)
	binary.LittleEndian.PutUint16(baseSnap[0x6c:], 1)
	binary.LittleEndian.PutUint16(baseSnap[0x6e:], 1001)
	binary.LittleEndian.PutUint16(baseSnap[0x70:], 1)
	snap, err := protocol.DecodePixelSnapshot(baseSnap)
	if err != nil {
		t.Fatal(err)
	}
	view := pixelActivityReplay{who: who, fatigue: rules, base: snap, coldTrial: true}
	var cat catalog.LootCatalog
	cat.Source.Checksum = srcHash
	w := &worldSession{
		account:            account,
		role:               role,
		characters:         &character.Service{Store: store},
		loot:               &loot.Service{Store: store, Catalog: cat},
		legacyBatchPreview: true,
		pixelOpenView:      view,
		pixelOpenedDay:     day,
		wisdom: &wisdomRuntime{
			source:         srcHash,
			combinedClient: true,
			pixelOpen: &pixelOpenTrial{
				source:     srcHash,
				window:     window,
				fatigue:    rules,
				encounters: &roster,
				koHold:     storage.PixelWorldStarterKOHold,
			},
		},
	}
	if _, err := w.pixelOpenView.prime(ctx, store, who, day, at); err != nil {
		t.Fatal(err)
	}
	if _, err := w.handlePixelOpenTrial(ctx, protocol.CmdEventQuery, makeEventCMD(617, 10), at); err != nil {
		t.Fatal(err)
	}
	// Without a witnessed native KO, CMD 681 [617,4,9] must be refused cleanly.
	out, err := w.handlePixelOpenTrial(ctx, protocol.CmdEventQuery, makeEventCMD(617, 4, 9), at)
	if err != nil || len(out) != 1 || !bytes.Equal(out[0].Payload, protocol.EventActionRefused(2, 617)) {
		t.Fatalf("unwitnessed 617 monster report was not refused: %+v %v", out, err)
	}

	// Bind native scene tap and simulate live player + Goblin 1040 -> 0 KO.
	cur := pixelNativeScene{
		Self:     pixelNativeSelf{actor: 0x100, X: 6870, Y: 4900, HP: 900, Max: 1000},
		Monsters: []pixelNativeMonster{{actor: 0x200, Template: 9, X: 6900, Y: 4920, HP: 1040, Max: 1040}},
	}
	tap := &pixelNativeSelfTap{
		who:       who,
		day:       day,
		done:      make(chan struct{}),
		readScene: func() (pixelNativeScene, error) { return cur, nil },
	}
	w.pixelNativeSelfTap = tap
	tap.observeScene(cur, at.Add(100*time.Millisecond))
	cur.Monsters[0].HP = 0
	out, err = w.handlePixelOpenTrial(ctx, protocol.CmdEventQuery, makeEventCMD(617, 4, 9), at.Add(300*time.Millisecond))
	if err != nil || len(out) != 2 || out[0].ID != protocol.NotiPixelSnapshot || out[1].Name != "event_617_native_monster_report_ack" {
		t.Fatalf("expected witnessed 617 native monster settlement, got %+v %v", out, err)
	}
	got, err := store.ReadPixelCandidateView(ctx, who, day, rules)
	if err != nil {
		t.Fatal(err)
	}
	if got.Fatigue.Left != 153 || got.Fatigue.TotalEXP != 51 {
		t.Fatalf("expected fatigue 153 and TotalEXP 51 after witnessed KO, got %+v", got.Fatigue)
	}
	// Duplicate report for the same consumed KO must be refused.
	out, err = w.handlePixelOpenTrial(ctx, protocol.CmdEventQuery, makeEventCMD(617, 4, 9), at.Add(400*time.Millisecond))
	if err != nil || len(out) != 1 || !bytes.Equal(out[0].Payload, protocol.EventActionRefused(2, 617)) {
		t.Fatalf("duplicate consumed 617 native KO was not refused: %+v %v", out, err)
	}
}
