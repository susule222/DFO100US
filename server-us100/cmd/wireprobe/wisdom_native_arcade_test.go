package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func encodeTestProtectedInt32(val uint32) []byte {
	enc := (val + wisdomProtectedInt32Sub) ^ wisdomProtectedInt32XOR
	chk := enc + val + wisdomProtectedInt32Salt
	out := make([]byte, 8)
	binary.LittleEndian.PutUint32(out[0:4], enc)
	binary.LittleEndian.PutUint32(out[4:8], chk)
	return out
}

func encodeTestProtectedInt64(val uint64) []byte {
	enc := (val + wisdomProtectedInt64Sub) ^ wisdomProtectedInt64XOR
	out := make([]byte, 8)
	binary.LittleEndian.PutUint64(out, enc)
	return out
}

func TestWisdomNativeProtectedIntAndRoomReader(t *testing.T) {
	var good [8]byte
	copy(good[:], encodeTestProtectedInt32(4321))
	if got, ok := decodeV224ProtectedInt32(good); !ok || got != 4321 {
		t.Fatalf("ProtectedInt32 decode failed: got=%d ok=%v", got, ok)
	}
	bad := good
	bad[4] ^= 0xff
	if _, ok := decodeV224ProtectedInt32(bad); ok {
		t.Fatal("corrupted ProtectedInt32 checksum was accepted")
	}
	var hp64 [8]byte
	copy(hp64[:], encodeTestProtectedInt64(9876543210))
	if got := decodeV224ProtectedInt64(hp64); got != 9876543210 {
		t.Fatalf("ProtectedInt64 decode failed: got=%d", got)
	}

	mem := map[uintptr][]byte{}
	putU32 := func(addr uintptr, v uint32) { mem[addr] = binary.LittleEndian.AppendUint32(nil, v) }
	putPtr := func(addr, v uintptr) { mem[addr] = binary.LittleEndian.AppendUint64(nil, uint64(v)) }
	putWeak := func(addr, ctrl, target uintptr, refs uint32) {
		buf := make([]byte, 0x18)
		binary.LittleEndian.PutUint64(buf[8:16], uint64(ctrl))
		binary.LittleEndian.PutUint64(buf[16:24], uint64(target))
		mem[addr] = buf
		putU32(ctrl+8, refs)
	}

	const (
		base       = uintptr(0x140000000)
		playerCtrl = uintptr(0x00100000)
		playerObj  = uintptr(0x00110000)
		mapCtrl    = uintptr(0x00120000)
		cmapObj    = uintptr(0x00130000)
		vecBase    = uintptr(0x00140000)
		pillarCtrl = uintptr(0x00150000)
		pillarObj  = uintptr(0x00160000)
		cohortBase = uintptr(0x00170000)
		mobCtrl    = uintptr(0x00180000)
		mobObj     = uintptr(0x00190000)
		dummyObj   = uintptr(0x001a0000)
	)
	putWeak(base+wisdomLocalPlayerSlotPrimary, playerCtrl, playerObj+wisdomObjectHandleSub, 1)
	putWeak(playerObj+wisdomPlayerMapHandleOffset, mapCtrl, cmapObj, 1)
	putPtr(cmapObj+wisdomMapObjVecBegin, vecBase)
	putPtr(cmapObj+wisdomMapObjVecEnd, vecBase+2*wisdomMapObjEntryStride)

	// Entry 0: CPillar (109054514) with bound terminal dummy (109010702) and cohort entry.
	putWeak(vecBase, pillarCtrl, pillarObj+wisdomObjectHandleSub, 1)
	putPtr(pillarObj, base+wisdomPillarVTable)
	mem[pillarObj+wisdomObjInstanceOffset] = encodeTestProtectedInt32(900)
	putU32(pillarObj+wisdomPillarTemplateOffset, catalog.WisdomPillarTemplate)
	putU32(pillarObj+wisdomPillarPhaseOffset, 8)
	putU32(pillarObj+wisdomPillarTrigger8TplOffset, catalog.WisdomFixtureTemplate)
	putU32(pillarObj+wisdomPillarStateOffset, 2)
	putPtr(pillarObj+wisdomPillarDummyPtrOffset, dummyObj)
	putU32(pillarObj+wisdomPillarScrollStageOffset, 3)
	putPtr(pillarObj+wisdomPillarCohortBegin, cohortBase)
	putPtr(pillarObj+wisdomPillarCohortEnd, cohortBase+wisdomPillarCohortStride)
	cohortBuf := make([]byte, wisdomPillarCohortStride)
	binary.LittleEndian.PutUint32(cohortBuf[8:12], 501)
	binary.LittleEndian.PutUint32(cohortBuf[16:20], 2)
	mem[cohortBase] = cohortBuf

	// Bound terminal dummy (109010702).
	putU32(dummyObj+wisdomObjTemplateOffset, catalog.WisdomFixtureTemplate)
	mem[dummyObj+wisdomObjInstanceOffset] = encodeTestProtectedInt32(901)

	// Entry 1: Enemy CMonster (instance 501, template 109010001, HP 2500 / 5000).
	putWeak(vecBase+wisdomMapObjEntryStride, mobCtrl, mobObj+wisdomObjectHandleSub, 1)
	putPtr(mobObj, base+0x658f440)
	putU32(mobObj+wisdomObjTypeOffset, wisdomObjTypeMonster)
	putU32(mobObj+wisdomObjTeamOffset, wisdomObjTeamEnemy)
	mem[mobObj+wisdomObjInstanceOffset] = encodeTestProtectedInt32(501)
	putU32(mobObj+wisdomObjTemplateOffset, 109010001)
	mem[mobObj+wisdomActiveObjHPOffset] = encodeTestProtectedInt64(2500)
	mem[mobObj+wisdomActiveObjMaxHPOffset] = encodeTestProtectedInt64(5000)

	read := func(addr uintptr, dst []byte) bool {
		b, ok := mem[addr]
		return ok && copy(dst, b) == len(dst)
	}
	room, err := readWisdomNativeRoom(base, read)
	if err != nil {
		t.Fatalf("readWisdomNativeRoom failed: %v", err)
	}
	if room.Pillar == nil || room.Pillar.Instance != 900 || room.Pillar.ScrollStage != 3 ||
		room.Pillar.State != 2 || room.Pillar.DummyInstance != 901 || room.Pillar.Cohorts[501] != 2 {
		t.Fatalf("unexpected native pillar: %+v", room.Pillar)
	}
	if len(room.Monsters) != 1 || room.Monsters[0].Instance != 501 || room.Monsters[0].Template != 109010001 ||
		room.Monsters[0].HP != 2500 || room.Monsters[0].MaxHP != 5000 {
		t.Fatalf("unexpected native monsters: %+v", room.Monsters)
	}

	// Racing map vector change must invalidate sample.
	racy := func(addr uintptr, dst []byte) bool {
		if addr == mobObj+wisdomActiveObjMaxHPOffset {
			putPtr(cmapObj+wisdomMapObjVecEnd, vecBase+3*wisdomMapObjEntryStride)
		}
		return read(addr, dst)
	}
	if _, err := readWisdomNativeRoom(base, racy); err == nil {
		t.Fatal("racing CMap vector mutation passed stability check")
	}
}

func TestWisdomNativeArcadeEndToEndProgressionAndSettlement(t *testing.T) {
	profilePath := filepath.Join("..", "..", "..", "runtime", "legacy-events-batch-20261130",
		"combined-preview-r76-verified", "wisdom-combined-profile.json")
	clientDir := `D:\DNF\client\100US\DFO`
	if _, err := os.Stat(profilePath); err != nil {
		t.Skipf("paired Wisdom preview profile not present: %v", err)
	}
	if _, err := os.Stat(clientDir); err != nil {
		t.Skipf("live client directory not present: %v", err)
	}
	rt, err := loadWisdomPreviewWithOptions(profilePath, clientDir, true)
	if err != nil {
		t.Fatalf("loadWisdomPreview failed: %v", err)
	}
	if rt.entry == nil || rt.arcade == nil || rt.arcade.fragment == nil {
		t.Fatalf("expected paired entry, arcade, and verified fragment spec")
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "wisdom-native.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "wisdom-native-arcade")
	if err != nil {
		t.Fatal(err)
	}
	bagJSON, err := inventory.SaveBag(json.RawMessage(`{"level":100,"awakening":2,"fatigue":156}`), inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 234, Template: rt.ticket.ID, Amount: 36}},
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "WisdomLiveHero",
		State:         bagJSON,
		ConfigVersion: rt.source,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 15

	// Record a real paid Wisdom run in storage matching room 100000222.
	def := rt.entry.catalog.Dungeons[catalog.WisdomDungeonID]
	maze := def.Mazes[0]
	bossMap := rt.entry.catalog.Maps[catalog.WisdomDungeonBoss]
	mobs := rt.arcade.terminal.Mobs()
	if len(mobs) != 20 {
		t.Fatalf("expected 20 fixed Wisdom mobs, got %d", len(mobs))
	}
	runID := "0123456789abcdef0123456789abcdef"
	fixedMonsters := make([]protocol.DungeonMonster, len(mobs))
	for i, m := range mobs {
		fixedMonsters[i] = protocol.DungeonMonster{
			Entity:      uint16(100 + i),
			Template:    m.Template,
			SourceIndex: uint32(i),
		}
	}
	bossSession := &dungeon.Session{
		RunID:      runID,
		Definition: def,
		Maze:       maze,
		Room:       catalog.DungeonRoom{X: maze.Boss[0], Y: maze.Boss[1], Map: catalog.WisdomDungeonBoss, Boss: true},
		Monsters:   fixedMonsters,
		Dead:       map[uint16]bool{},
		Visited:    map[uint32][]protocol.DungeonMonster{catalog.WisdomDungeonBoss: fixedMonsters},
		Loaded:     true,
	}
	paidScope := events.WisdomTerminalScope{
		Account: account, Role: role.ID, Source: rt.source, Run: runID, Room: catalog.WisdomDungeonBoss,
	}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	const questModel = "isolated-wisdom-native-arcade-test"
	if _, err := store.AcceptQuest(ctx, account, role.ID, catalog.WisdomDungeonQuest, rt.source, 96, 110, nil, 0, questModel); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitQuestReward(ctx, account, role.ID, catalog.WisdomDungeonQuest, rt.source, questModel, questModel,
		func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			return c.State, json.RawMessage(`{}`), nil
		}); err != nil {
		t.Fatal(err)
	}
	savedRole, _, err := store.AdmitHistoricalWisdomReplay(ctx, account, role.ID, rt.entry.spec, storage.WisdomReplayAdmission{
		Run:      runID,
		Day:      "2026-12-04",
		Limit:    156,
		Worldmap: catalog.WisdomDungeonWorldmap,
		Dungeon:  catalog.WisdomDungeonID,
		StartMap: catalog.WisdomDungeonStart,
		Now:      now,
	}, func(c storage.Character, cost uint32) (json.RawMessage, error) {
		bag, _, err := debitWisdomReplayTickets(c, cost)
		if err != nil {
			return nil, err
		}
		return inventory.SaveBag(c.State, bag)
	})
	if err != nil {
		t.Fatalf("AdmitHistoricalWisdomReplay failed: %v", err)
	}
	savedRole.WireID = role.WireID
	role = savedRole
	_ = bossMap

	var cat catalog.LootCatalog
	cat.Source.Checksum = rt.source
	w := &worldSession{
		account:            account,
		role:               role,
		characters:         &character.Service{Store: store},
		loot:               &loot.Service{Store: store, Catalog: cat, BagRules: bagRules},
		wisdom:             rt,
		legacyBatchPreview: true,
		activeDungeon:      bossSession,
		wisdomEntryRun:     runID,
		deathSent:          map[uint16]bool{},
	}

	// Pick one real positive-weight dynamic group for each trigger (1, 2, 3).
	var groups [3]catalog.WisdomTerminalGroup
	for _, g := range rt.arcade.terminal.Groups() {
		if g.Trigger >= 1 && g.Trigger <= 3 && g.RawWeight > 0 && groups[g.Trigger-1].ID == 0 {
			groups[g.Trigger-1] = g
		}
	}
	for i, g := range groups {
		if g.ID == 0 {
			t.Fatalf("missing positive-weight group for trigger %d", i+1)
		}
	}

	var sent []outboundPacket
	var traces []string
	tap := &wisdomNativeArcadeTap{
		session:  w,
		scope:    paidScope,
		fragment: rt.arcade.fragment,
		bagRules: bagRules,
		sendFrames: func(frames []outboundPacket) error {
			sent = append(sent, frames...)
			return nil
		},
		emit: func(ev map[string]any) {
			if k, ok := ev["kind"].(string); ok {
				traces = append(traces, k)
			}
		},
		done: make(chan struct{}),
	}
	w.wisdomNativeArcadeTap = tap

	cmd39 := func(entity uint16) []byte {
		b := make([]byte, 64)
		binary.LittleEndian.PutUint32(b[0:], uint32(entity))
		binary.LittleEndian.PutUint16(b[4:], w.role.WireID)
		return b
	}

	// Build initial room snapshot: pillar + all 20 fixed monsters alive, scrollStage 0.
	pillar := wisdomNativePillar{
		actor:          0x5000,
		Instance:       900,
		Template:       catalog.WisdomPillarTemplate,
		Phase:          0,
		State:          0,
		ScrollStage:    0,
		Trigger8Target: catalog.WisdomFixtureTemplate,
		Cohorts:        map[uint16]uint8{},
	}
	live := map[uint16]wisdomNativeMonster{}
	for _, m := range fixedMonsters {
		live[m.Entity] = wisdomNativeMonster{Instance: m.Entity, Template: m.Template, HP: 1000, MaxHP: 1000}
	}
	snapshot := func() wisdomNativeRoom {
		pCopy := pillar
		ms := make([]wisdomNativeMonster, 0, len(live))
		for _, m := range live {
			ms = append(ms, m)
		}
		return wisdomNativeRoom{Pillar: &pCopy, Monsters: ms}
	}

	// Step 1: arrival binds pillar; unwitnessed CMD 39 must be refused.
	if err := tap.step(ctx, snapshot()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.confirmWisdomCombatDeath(cmd39(fixedMonsters[0].Entity)); err == nil {
		t.Fatal("unwitnessed fixed monster CMD 39 was accepted before scroll gate 1")
	}

	// Step 2: cross each scroll gate 1 -> 2 -> 3, spawn its dynamic source group, kill fixed+wave actors, verify CMD 39.
	nextDynID := uint16(300)
	for trig := uint8(1); trig <= 3; trig++ {
		pillar.ScrollStage = uint32(trig)
		g := groups[trig-1]
		var waveIDs []uint16
		for _, tpl := range g.Templates {
			id := nextDynID
			nextDynID++
			waveIDs = append(waveIDs, id)
			pillar.Cohorts[id] = trig
			live[id] = wisdomNativeMonster{Instance: id, Template: tpl, HP: 2000, MaxHP: 2000}
		}
		if err := tap.step(ctx, snapshot()); err != nil {
			t.Fatal(err)
		}
		// Kill all fixed monsters belonging to this trigger + all dynamic wave monsters.
		var killIDs []uint16
		for i, m := range mobs {
			if m.Trigger == trig {
				id := fixedMonsters[i].Entity
				mob := live[id]
				mob.HP = 0
				live[id] = mob
				killIDs = append(killIDs, id)
			}
		}
		for _, id := range waveIDs {
			mob := live[id]
			mob.HP = 0
			live[id] = mob
			killIDs = append(killIDs, id)
		}
		if err := tap.step(ctx, snapshot()); err != nil {
			t.Fatal(err)
		}
		for _, id := range killIDs {
			out, err := w.confirmWisdomCombatDeath(cmd39(id))
			if err != nil || len(out) != 2 || out[0].ID != 39 || out[1].ID != 38 {
				t.Fatalf("trigger %d witnessed actor %d CMD 39 failed: %+v %v", trig, id, out, err)
			}
		}
	}

	// Step 3: trigger-8 terminal dummy (109010702) spawns and binds on CPillar (state=2).
	pillar.State = 2
	pillar.DummyPtr = 0x6000
	pillar.DummyInstance = 901
	if err := tap.step(ctx, snapshot()); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 0 || w.completionSent {
		t.Fatal("settlement published before pillar broke and dummy was destroyed")
	}

	// Step 4: pillar breaks (phase=9, state=3), still waiting for scripted dummy destroy (state=4).
	pillar.Phase = 9
	pillar.State = 3
	if err := tap.step(ctx, snapshot()); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 0 || w.completionSent {
		t.Fatal("settlement published before scripted dummy state 4")
	}

	// Step 5: scripted dummy destroyed (state=4, dummyPtr=0) -> publishes NOTI 38 + NOTI 31 automatically!
	pillar.State = 4
	pillar.DummyPtr = 0
	if err := tap.step(ctx, snapshot()); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0].ID != 38 || sent[1].ID != 31 || !w.completionSent {
		t.Fatalf("expected NOTI 38 + NOTI 31 after scripted clear, got %+v completionSent=%v", sent, w.completionSent)
	}
	groundObj := binary.LittleEndian.Uint32(sent[0].Payload[4:8])

	// Step 6: real CMD 43 pickup -> bag gets 1x Wisdom Crystal Fragment (10313459).
	pick := make([]byte, 21)
	binary.LittleEndian.PutUint32(pick[0:], groundObj)
	pick[20] = 1
	pickOut, err := w.pickup(pick)
	if err != nil || len(pickOut) != 3 || pickOut[0].ID != 43 || pickOut[2].ID != 14 {
		t.Fatalf("real CMD 43 pickup after native clear failed: %+v %v", pickOut, err)
	}
	bagAfter, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	foundFrag := false
	for _, it := range bagAfter.Items {
		if it.Template == catalog.WisdomCrystalFragment && it.Amount == 1 {
			foundFrag = true
		}
	}
	if !foundFrag {
		t.Fatalf("expected 1x Wisdom Crystal Fragment (10313459) in bag after CMD 43, got %+v", bagAfter.Items)
	}

	// Step 7: real CMD 46 dungeon results + CMD 72 settlement exit.
	resBody := make([]byte, 113)
	resBody[3] = 1
	binary.LittleEndian.PutUint16(resBody[4:], w.role.WireID)
	resOut, err := w.dungeonResult(resBody)
	if err != nil || len(resOut) == 0 {
		t.Fatalf("real CMD 46 dungeonResult after native clear failed: %+v %v", resOut, err)
	}
	if _, _, err := w.settlementExit([]byte{1, 2, 1}); err == nil {
		t.Fatal("CMD 72 succeeded before result frame was written")
	}
	w.resultSent = true // mirrors main.go after writeBatchLocked succeeds for CMD 46
	next, exitOut, err := w.settlementExit([]byte{1, 2, 1})
	if err != nil || next != nil || len(exitOut) == 0 {
		t.Fatalf("real CMD 72 settlementExit after native clear failed: next=%v out=%+v err=%v", next, exitOut, err)
	}
}
