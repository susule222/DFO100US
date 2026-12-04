package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"dfolan/internal/world"
)

func TestWisdomWorldGateNativeCandidate(t *testing.T) {
	profile := os.Getenv("US100_TEST_WISDOM_WORLD_ENTRY_PROFILE")
	if profile == "" {
		t.Skip("pinned isolated Wisdom gate profile required")
	}
	rt, err := loadWisdomPreview(profile)
	if err != nil {
		t.Fatal(err)
	}
	if rt.entry == nil {
		t.Fatal("profile did not opt into historical entry")
	}
	f := newPassFlowFixture(t, 516)
	cfg := filepath.Join("..", "..", "configs", "us100")
	wc, err := catalog.LoadWorld(filepath.Join(cfg, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	base, err := catalog.LoadDungeons(filepath.Join(cfg, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := base.Dungeons[catalog.WisdomDungeonID]; ok {
		t.Fatal("base catalog contaminated by candidate entry")
	}
	ch := f.role(t, "WisdomGate", 1, 4,
		inventory.BagItem{Slot: 65, Template: catalog.WisdomTicketTemplate, Amount: 5},
		inventory.BagItem{Slot: 66, Template: catalog.WisdomTicketTemplate, Amount: 32},
		inventory.BagItem{Slot: 67, Template: catalog.WisdomNormalStone, Amount: 40},
		inventory.BagItem{Slot: 68, Template: catalog.WisdomTicketTemplate, Amount: 30, ItemLock: 1},
		inventory.BagItem{Slot: 69, Template: catalog.WisdomStoneTemplate, Amount: 70})
	ch.WireID = 35
	w := &worldSession{account: f.account, role: ch, level: 100, dungeons: &base, wisdom: rt,
		legacyBatchPreview: rt.arcade != nil,
		characters:         &character.Service{Store: f.store},
		service:            &world.Service{Store: f.store, Catalog: wc},
		fatigue:            &character.FatigueService{Store: f.store, Rules: character.FatigueRules{DailyLimit: 9}, Location: time.UTC},
		state:              storage.WorldState{Position: storage.WorldPosition{Town: 78, Area: 0, X: 500, Y: 310}},
		gateSet:            gateSetOptions{MinimalGate: true, ReferenceOrder: true, EnterSelect: true, GateAck: true}}
	starts, err := time.Parse(time.RFC3339, rt.window.StartsAt)
	if err != nil {
		t.Fatal(err)
	}
	now := starts.Add(time.Minute)
	ctx := context.Background()
	finishQuest := func(qid uint16) {
		t.Helper()
		const model = "isolated-wisdom-episode-fixture"
		if _, err := f.store.AcceptQuest(ctx, f.account, ch.ID, qid, rt.source, 96, 110, nil, 0, model); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.CommitQuestReward(ctx, f.account, ch.ID, qid, rt.source, model, model,
			func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
				return c.State, json.RawMessage(`{}`), nil
			}); err != nil {
			t.Fatal(err)
		}
	}
	// The town's area permission and the dungeon's Episode are distinct.
	finishQuest(12173)
	gate := func(at time.Time, offered bool) {
		t.Helper()
		before := f.store.Database().Revision()
		plan, err := w.dungeonGateAt(make([]byte, 8), at)
		if err != nil || f.store.Database().Revision() != before {
			t.Fatalf("CMD15 did not produce a read-only gate response: %v", err)
		}
		rowsAt, enterAt, seen := -1, -1, 0
		for n, packet := range plan {
			if packet.Kind == 0 && packet.ID == 27 {
				enterAt = n
			}
			if packet.Kind != 0 || packet.ID != 5 {
				continue
			}
			rowsAt = n
			p := packet.Payload
			if len(p) < 2 || len(p) != 2+5*int(binary.LittleEndian.Uint16(p)) {
				t.Fatalf("invalid NOTI5 row layout: %x", p)
			}
			for i := 2; i < len(p); i += 5 {
				if binary.LittleEndian.Uint32(p[i:]) == catalog.WisdomDungeonID {
					if p[i+4] != 1 {
						t.Fatalf("unexpected Wisdom permission: %x", p[i:i+5])
					}
					seen++
				}
			}
		}
		if rowsAt < 0 || enterAt <= rowsAt || seen > 1 || offered != (seen == 1) {
			t.Fatalf("wrong or stale gate permission, seen=%d expected=%t rows=%d selector=%d", seen, offered, rowsAt, enterAt)
		}
		w.selectingDungeon = true
	}
	req := make([]byte, 24)
	binary.LittleEndian.PutUint32(req, catalog.WisdomDungeonID)
	binary.LittleEndian.PutUint16(req[9:], 65535)
	reject := func(at time.Time) {
		t.Helper()
		before := f.store.Database().Revision()
		d, p, err := w.selectDungeonAt(req, at)
		if err == nil || d != nil || len(p) != 0 || f.store.Database().Revision() != before {
			t.Fatalf("failed selection changed state or emitted packets: %v %+v", err, p)
		}
	}
	gate(now, false)
	reject(now)
	finishQuest(catalog.WisdomDungeonQuest)
	gate(now, true)
	reject(now.Add(2 * time.Minute))
	gate(now, true)
	w.state.Position.X++
	reject(now)
	w.state.Position.X--
	gate(now, true)
	req[4] = 1
	reject(now)
	req[4] = 0
	gate(now, true)
	req[11] = 1
	reject(now)
	req[11] = 0
	gate(starts.Add(-time.Second), false)
	reject(now)
	w.wisdom = nil
	gate(now, false)
	reject(now)
	w.wisdom = rt
	w.wisdomPlay.round = events.WisdomRunID{9}
	gate(now, false)
	reject(now)
	w.wisdomPlay = wisdomCursor{}
	gate(now, true)

	run, plan, err := w.selectDungeonAt(req, now)
	if err != nil {
		t.Fatal(err)
	}
	if run.Room.Map != catalog.WisdomDungeonStart || w.role.WireID != ch.WireID || len(plan) != 5 ||
		plan[0].Kind != 1 || plan[0].ID != 16 || plan[1].Kind != 0 || plan[1].ID != 14 || plan[2].ID != 36 ||
		len(plan[2].Payload) != 11 || binary.LittleEndian.Uint16(plan[2].Payload) != 8 ||
		plan[3].ID != 28 || plan[4].ID != 29 || len(plan[4].Payload) < 18 ||
		binary.LittleEndian.Uint32(plan[4].Payload[14:18]) != catalog.WisdomDungeonStart {
		t.Fatalf("incorrect native first-room plan: %+v", plan)
	}
	persisted, err := f.store.LiveCharacter(f.account, ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(persisted.State)
	want := map[uint16]uint32{66: 19, 67: 40, 68: 30, 69: 70}
	if err != nil || len(bag.Items) != len(want) {
		t.Fatalf("invalid ticket debit: %+v %v", bag, err)
	}
	for _, it := range bag.Items {
		if it.Amount != want[it.Slot] {
			t.Fatalf("wrong item debit: %+v", it)
		}
	}
	w.activeDungeon, w.selectingDungeon = run, false
	if !w.nativeWisdomEntryRun() {
		t.Fatal("run lost candidate identity before loading")
	}
	reject(now)
	before := f.store.Database().Revision()
	move := make([]byte, 144)
	move[0] = 1
	keys := bytes.Repeat([]byte{0x7a}, wire.SessionKeyBytes)
	rawMove, err := wire.BuildClientFrame(keys, wire.PacketKindCmd, 45, 12, move)
	if err != nil {
		t.Fatal(err)
	}
	wireMove, verified, err := wire.DecryptClientFrame(keys, wire.Frame{ID: 45, Raw: rawMove})
	if err != nil || !verified || !bytes.Equal(wireMove, move) {
		t.Fatalf("invalid 4165 native CMD45 fixture: %v", err)
	}
	assertRefusedMove := func(ws *worldSession, body []byte) {
		t.Helper()
		if next, out, err := ws.moveDungeonRoom(body); err == nil || next != nil || len(out) != 0 {
			t.Fatalf("invalid 4165 move emitted a room plan: %v", err)
		}
	}
	assertRefusedMove(w, wireMove) // client has not completed CMD37 for this room
	for range 2 {
		p, err := w.finishDungeonLoading(make([]byte, 16))
		if err != nil || len(p) < 3 || p[0].Kind != 1 || p[0].ID != 37 {
			t.Fatalf("failed native loading ACK: %+v %v", p, err)
		}
		for _, packet := range p {
			if packet.Kind == 0 && packet.ID == 36 {
				t.Fatal("second fatigue debit/snapshot on native loading")
			}
		}
	}
	// Mirror the UDP dispatch transition, which marks the room loaded
	// only once the CMD37 response plan has been emitted.
	run.Loaded = true
	// The actual start map uses Action/move.act and has no fixed combat
	// roster. The server must not require an invented death to cross.
	if !run.RoomCleared() {
		t.Fatal("authored Wisdom arrival is not an empty combat room")
	}
	terminal, movePlan, err := w.moveDungeonRoom(wireMove)
	if err != nil || terminal == nil || len(movePlan) != 2 || movePlan[1].ID != 29 ||
		terminal.Room.Map != catalog.WisdomDungeonBoss || terminal.RunID != run.RunID ||
		len(terminal.Monsters) != 20 || terminal.Loaded {
		t.Fatalf("4165 source arrival did not frame its terminal and fixed monsters: %v", err)
	}
	wrong := *w
	wrongRun := *run
	wrongRun.RunID = "01000000000000000000000000000000"
	wrong.activeDungeon, wrong.wisdomEntryRun = &wrongRun, wrongRun.RunID
	assertRefusedMove(&wrong, wireMove) // matching session label alone isn't payment
	wrong = *w
	wrong.activeDungeon = terminal
	terminal.Loaded = true
	back := bytes.Clone(wireMove)
	back[0] = 0
	assertRefusedMove(&wrong, back) // don't reopen the arrival to fake intra-map scrolling
	assertRefusedMove(&wrong, wireMove)
	if p, err := w.monsterDeath(nil); err == nil || len(p) != 0 {
		t.Fatal("unsupported candidate combat fell into the generic path")
	}
	if p, err := w.pickup(nil); err == nil || len(p) != 0 {
		t.Fatal("unsupported candidate pickup fell into the generic path")
	}
	if f.store.Database().Revision() != before {
		t.Fatal("loading or unsupported combat changed candidate ledger")
	}
	t.Run("paid_room_to_fragment_pickup_and_town_settlement", func(t *testing.T) {
		verifyWisdomPaidRoomToPickup(t, w, run, bag)
	})
}

func verifyWisdomPaidRoomToPickup(t *testing.T, w *worldSession, run *dungeon.Session, bag inventory.Bag) storage.Character {
	t.Helper()
	ctx := context.Background()
	cfg := filepath.Join("..", "..", "configs", "us100")
	entry := w.wisdom.entry
	term, _, _, _ := loadWisdomTerminalFixture(t, entry.catalog, entry.spec)
	spec := loadWisdomFragmentFixture(t, entry.catalog, entry.spec)
	rules, err := inventory.LoadBagRules(filepath.Join(cfg, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	// These are trusted replay facts from a fixture, not client CMD39
	// reports or proof of a running native combat implementation.
	for _, m := range run.Monsters {
		if !m.NonCombat {
			if _, err := run.ConfirmDeath(uint32(m.Entity), w.role.WireID, w.role.WireID); err != nil {
				t.Fatal(err)
			}
		}
	}
	move := make([]byte, 144)
	move[0] = 1
	boss, transition, err := w.moveDungeonRoom(move)
	if err != nil || boss.RunID != run.RunID || len(transition) != 2 || transition[0].Kind != 1 ||
		transition[0].ID != 45 || transition[1].Kind != 0 || transition[1].ID != 29 ||
		len(transition[1].Payload) < 18 || binary.LittleEndian.Uint32(transition[1].Payload[14:18]) != catalog.WisdomDungeonBoss {
		t.Fatalf("paid run did not reach source terminal room: %+v %v", transition, err)
	}
	w.activeDungeon = boss
	if _, err := w.finishDungeonLoading(make([]byte, 16)); err != nil {
		t.Fatal(err)
	}
	const object = 7100
	pillar := events.WisdomTerminalActor{Instance: 1100, Template: catalog.WisdomPillarTemplate}
	fixture := events.WisdomTerminalActor{Instance: 7000, Template: catalog.WisdomFixtureTemplate}
	fixed := make([]events.WisdomTerminalActor, 0, len(boss.Monsters))
	for _, m := range boss.Monsters {
		fixed = append(fixed, events.WisdomTerminalActor{Instance: m.Entity, Template: m.Template})
	}
	var waves [3]events.WisdomTerminalWave
	for i, id := range [...]uint16{225, 227, 229} {
		g, ok := term.Group(id)
		if !ok {
			t.Fatal("lost historical Wisdom source group")
		}
		waves[i].Group = id
		for j, template := range g.Templates {
			waves[i].Actors = append(waves[i].Actors, events.WisdomTerminalActor{Instance: uint16(6000 + 10*i + j), Template: template})
		}
	}
	wireRoster := transition[1].Payload
	if len(wireRoster) != 19+25*len(fixed)+4 || len(fixed) != 20 || int(wireRoster[18]) != len(fixed) {
		t.Fatal("4165 terminal did not send all fixed source actor rows")
	}
	for i, x := range fixed {
		row := wireRoster[19+25*i:]
		if binary.LittleEndian.Uint32(row[5:]) != uint32(i) ||
			binary.LittleEndian.Uint16(row[9:]) != x.Instance || binary.LittleEndian.Uint32(row[11:]) != x.Template {
			t.Fatalf("fixed actor %d does not match NOTI29", i)
		}
	}
	if w.wisdom.arcade != nil {
		if _, err := w.stageWisdomSourceArcade(ctx, pillar, waves); err == nil {
			t.Fatal("4165 arcade staged before NOTI30")
		}
	}
	boss.Loaded = true
	scope, err := wisdomTerminalRoomScope(boss, w.role)
	if err != nil {
		t.Fatal(err)
	}
	var replay *events.WisdomTerminalReplay
	if w.wisdom.arcade != nil {
		t.Run("source_arcade_order_and_native_fixed_actor_confirmation", func(t *testing.T) {
			replay = verifyWisdomArcadeOrdering(t, w, boss, scope, term, pillar, fixed, waves)
		})
		if replay == nil {
			t.Fatal("the paid 4165 source arcade did not stage")
		}
	} else {
		replay, err = events.OpenWisdomTerminalReplay(term, scope, pillar, fixed, waves)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range fixed {
			if !replay.ConfirmCombatDeath(scope, a) {
				t.Fatalf("trusted replay fixed actor rejected: %+v", a)
			}
		}
		for _, wave := range waves {
			for _, a := range wave.Actors {
				if !replay.ConfirmCombatDeath(scope, a) {
					t.Fatalf("trusted replay wave actor rejected: %+v", a)
				}
			}
		}
	}
	if !replay.ConfirmTerminalSpawn(scope, 231, fixture) {
		t.Fatal("trusted replay terminal actor did not bind")
	}
	if hit, applied := replay.ApplyResolvedPillarHit(scope, pillar, 1, term.PillarHP()-1); !applied || hit.HP != 1 || hit.Broken {
		t.Fatalf("trusted replay partial hit did not leave one HP: %+v %t", hit, applied)
	}
	rev := w.characters.Store.Database().Revision()
	partial, minted := replay.ConfirmFixtureClear(scope, fixture, true)
	if minted {
		t.Fatal("partial hit minted a scripted clear")
	}
	if _, p, err := publishWisdomReplayFragment(ctx, w.characters.Store, entry.spec, spec, rules, partial, boss, w.role, object); err == nil || len(p) != 0 || w.characters.Store.Database().Revision() != rev {
		t.Fatal("partial hit published a drop")
	}
	if hit, applied := replay.ApplyResolvedPillarHit(scope, pillar, 2, 1); !applied || hit.HP != 0 || !hit.Broken {
		t.Fatalf("trusted replay terminal hit did not break the pillar: %+v %t", hit, applied)
	}
	clear, ok := replay.ConfirmFixtureClear(scope, fixture, true)
	if !ok {
		t.Fatal("trusted script could not confirm clear")
	}
	rev = w.characters.Store.Database().Revision()
	_, err = w.characters.Store.PrepareWisdomReplayClearAndFragment(ctx, entry.spec, spec, clear, object,
		func(storage.WisdomReplayDrop) error { return fmt.Errorf("test scene encoder rejected packet") })
	if err == nil {
		t.Fatal("intentional encoder failure did not roll back")
	}
	if _, err := w.characters.Store.StageWisdomReplayFragment(ctx, spec, clear, object); err == nil {
		t.Fatal("failed publication left a committed clear")
	}
	foreign := *boss
	foreign.RunID = "12345678901234567890123456789012"
	for current, id := range map[*dungeon.Session]uint32{
		run: object, &foreign: object, boss: uint32(waves[0].Actors[0].Instance),
	} {
		if _, p, err := publishWisdomReplayFragment(ctx, w.characters.Store, entry.spec, spec, rules, clear, current, w.role, id); err == nil || len(p) != 0 {
			t.Fatal("unpaid run, nonterminal room, or collided ground object published")
		}
	}
	if w.characters.Store.Database().Revision() != rev {
		t.Fatal("failed publication persisted state")
	}
	pick := make([]byte, 24)
	binary.LittleEndian.PutUint32(pick, object)
	pick[20] = 1
	result := make([]byte, 113)
	result[3] = 1
	binary.LittleEndian.PutUint16(result[4:], w.role.WireID)
	exit := []byte{1, 2, 1}
	checkNoSettlement := func() {
		t.Helper()
		if p, e := w.dungeonResult(result); e == nil || len(p) != 0 {
			t.Fatal("CMD46 produced results without the owned scripted clear notification")
		}
		if next, p, e := w.settlementExit(exit); e == nil || next != nil || len(p) != 0 {
			t.Fatal("CMD72 closed an unpaid or unsettled scene")
		}
	}
	checkNoSettlement()
	if replies, err := w.pickup(pick); err == nil || len(replies) != 0 || w.characters.Store.Database().Revision() != rev {
		t.Fatal("gameplay CMD43 before trusted publication consumed or created a drop")
	}
	if replies, err := w.attachWisdomTerminalClear(ctx, spec, rules, partial, object); err == nil || len(replies) != 0 ||
		w.wisdomTerminalPickup != nil || w.characters.Store.Database().Revision() != rev {
		t.Fatal("incomplete proof armed the actual pickup route")
	}
	if w.wisdom.arcade != nil {
		// A valid-looking room copy has the same run ID and monster IDs
		// but is not the loaded room that bound the trusted driver.
		swapped := *boss
		w.activeDungeon = &swapped
		if p, e := w.attachWisdomTerminalClear(ctx, spec, rules, clear, object); e == nil || len(p) != 0 {
			t.Fatal("another loaded scene could publish the real arcade's clear")
		}
		w.activeDungeon = boss
	}
	spawn, err := w.attachWisdomTerminalClear(ctx, spec, rules, clear, object)
	if err != nil || len(spawn) != 2 || spawn[0].Kind != 0 || spawn[0].ID != 38 ||
		spawn[1].ID != 31 || spawn[1].Kind != 0 || spawn[1].Name != "dungeon_clear_enabled" ||
		!bytes.Equal(spawn[1].Payload, protocol.DungeonClearEnabled()) {
		t.Fatalf("expected terminal NOTI38 before NOTI31: %+v %v", spawn, err)
	}
	checkNoSettlement()     // NOTI31 is only prepared, not emitted yet
	w.completionSent = true // mirrors the dungeon dispatcher after successful writeBatchLocked
	if next, p, e := w.moveDungeonRoom(move); e == nil || next != nil || len(p) != 0 {
		t.Fatal("paid terminal allowed a room refresh to reset the clear announcement")
	}
	wire := spawn[0].Payload
	rowSize := 4 + protocol.CurrentItemRecordSize + 4 + 2 + 2
	if len(wire) != 4+rowSize+4 || binary.LittleEndian.Uint16(wire) != fixture.Instance ||
		binary.LittleEndian.Uint16(wire[2:]) != 1 || binary.LittleEndian.Uint32(wire[4:]) != object ||
		binary.LittleEndian.Uint32(wire[10:]) != catalog.WisdomCrystalFragment ||
		binary.LittleEndian.Uint32(wire[14:]) != 1 ||
		binary.LittleEndian.Uint16(wire[4+rowSize-2:]) != w.role.WireID ||
		!bytes.Equal(wire[4+rowSize:], []byte{0, 0, 255, 0}) {
		t.Fatalf("incorrect ordinary death-with-drop fields: %x", wire)
	}
	rev = w.characters.Store.Database().Revision()
	if p, err := w.attachWisdomTerminalClear(ctx, spec, rules, clear, object); err != nil || len(p) != 0 || w.characters.Store.Database().Revision() != rev {
		t.Fatal("terminal replay re-announced a committed drop")
	}
	w.activeDungeon = &foreign
	if p, err := w.pickup(pick); err == nil || len(p) != 0 || w.characters.Store.Database().Revision() != rev {
		t.Fatal("different dungeon run picked the material")
	}
	w.activeDungeon = boss
	wrongActor := bytes.Clone(result)
	binary.LittleEndian.PutUint16(wrongActor[4:], w.role.WireID+1)
	if p, err := w.dungeonResult(wrongActor); err == nil || len(p) != 0 || w.characters.Store.Database().Revision() != rev {
		t.Fatal("other actor requested a paid result")
	}
	if next, p, err := w.settlementExit(exit); err == nil || next != nil || len(p) != 0 {
		t.Fatal("returned to town before the result marker")
	}
	wrongObject := bytes.Clone(pick)
	binary.LittleEndian.PutUint32(wrongObject, object+1)
	if p, err := w.pickup(wrongObject); err == nil || len(p) != 0 || w.characters.Store.Database().Revision() != rev {
		t.Fatal("counterfeit ground object picked through the Wisdom world route")
	}
	pickup, err := w.pickup(pick)
	if err != nil {
		t.Fatal(err)
	}
	saved := w.role
	if err != nil {
		t.Fatal(err)
	}
	newBag, err := inventory.ReadBag(saved.State)
	if err != nil || newBag.Gold != bag.Gold || len(newBag.Items) != len(bag.Items)+1 {
		t.Fatalf("pickup did not preserve original balances/slots: %+v %v", newBag, err)
	}
	var fragmentSlot uint16
	for _, item := range newBag.Items {
		if item.Template == catalog.WisdomCrystalFragment && item.Amount == 1 {
			fragmentSlot = item.Slot
		}
	}
	if fragmentSlot == 0 {
		t.Fatal("picked fragment not found in the saved bag")
	}
	verifyWisdomReplayPickupPlan(t, pickup, object, w.role.WireID, fragmentSlot)
	rev = w.characters.Store.Database().Revision()
	if p, err := w.attachWisdomTerminalClear(ctx, spec, rules, clear, object); err != nil || len(p) != 0 || w.characters.Store.Database().Revision() != rev {
		t.Fatal("already held fragment returned to the ground")
	}
	if p, err := w.pickup(pick); err != nil || len(p) != 2 || p[0].ID != 43 || p[1].ID != 14 ||
		w.characters.Store.Database().Revision() != rev || !bytes.Equal(w.role.State, saved.State) {
		t.Fatal("actual CMD43 retry re-granted material or repeated the scene removal")
	}
	results, err := w.dungeonResult(result)
	empty, emptyErr := protocol.EmptyEventClearRewardUS224()
	if err != nil || emptyErr != nil || len(results) != 3 || results[0].Kind != 0 || results[0].ID != 34 ||
		results[1].ID != 37 || results[2].ID != 35 || results[2].Name != "dungeon_clear_reward" ||
		!bytes.Equal(results[2].Payload, empty) || w.characters.Store.Database().Revision() != rev || boss.Completed() {
		t.Fatalf("expected a non-reward Wisdom result, not typed ordinary completion: %+v %v", results, err)
	}
	w.resultSent = true // mirrors the dungeon dispatcher after publishing the result marker
	if p, e := w.dungeonResult(result); e != nil || len(p) != 0 {
		t.Fatalf("duplicate CMD46 was not a no-op: %+v %v", p, e)
	}
	if p, e := w.cardPick(nil); e == nil || len(p) != 0 {
		t.Fatal("terminal result permitted a normal card pick")
	}
	if next, p, e := w.settlementExit([]byte{1, 0, 1}); e == nil || next != nil || len(p) != 0 {
		t.Fatal("terminal result replayed the charged entry from CMD72")
	}
	w.activeDungeon = &foreign
	if next, p, e := w.settlementExit(exit); e == nil || next != nil || len(p) != 0 {
		t.Fatal("terminal result closed a different run")
	}
	w.activeDungeon = boss
	origin := w.state.Position
	if next, p, e := w.settlementExit(exit); e != nil || next != nil || len(p) != 4 ||
		p[0].Name != "settlement_exit_ack" || p[0].ID != 72 || !bytes.Equal(p[0].Payload, []byte{1, 1, 2}) ||
		p[1].ID != 3 || p[2].ID != 23 || p[3].ID != 24 || w.state.Position != origin ||
		w.wisdomEntryRun != "" || w.wisdomTerminalPickup != nil || w.wisdomTerminalArcade != nil ||
		w.characters.Store.Database().Revision() != rev {
		t.Fatalf("Wisdom CMD72 did not return to the owned origin without mutation: %+v %v", p, e)
	}
	// Mirror the gateway's successful settlement_exit_ack publication.
	w.activeDungeon, w.completionSent, w.resultSent = nil, false, false
	return saved
}

func verifyWisdomArcadeOrdering(t *testing.T, w *worldSession, room *dungeon.Session, scope events.WisdomTerminalScope,
	term catalog.WisdomTerminalSpec, pillar events.WisdomTerminalActor, fixed []events.WisdomTerminalActor, waves [3]events.WisdomTerminalWave,
) *events.WisdomTerminalReplay {
	t.Helper()
	ctx := context.Background()
	rev := w.characters.Store.Database().Revision()
	unpaid := *room
	unpaid.RunID = "12345678901234567890123456789012"
	w.activeDungeon, w.wisdomEntryRun = &unpaid, unpaid.RunID
	if _, err := w.stageWisdomSourceArcade(ctx, pillar, waves); err == nil {
		t.Fatal("an unpaid terminal room armed the source arcade")
	}
	w.activeDungeon, w.wisdomEntryRun = room, room.RunID
	scene, err := w.stageWisdomSourceArcade(ctx, pillar, waves)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.stageWisdomSourceArcade(ctx, pillar, waves); err == nil {
		t.Fatal("second room observer could replace the first")
	}
	report := func(id uint16, killer uint16) []byte {
		p := make([]byte, 64)
		binary.LittleEndian.PutUint32(p, uint32(id))
		binary.LittleEndian.PutUint16(p[4:], killer)
		return p
	}
	refuse := func(p []byte) {
		t.Helper()
		if out, err := w.monsterDeath(p); err == nil || len(out) != 0 {
			t.Fatal("unwitnessed or foreign CMD39 advanced an arcade actor")
		}
	}
	first := fixed[0]
	refuse(report(first.Instance, w.role.WireID))
	refuse(report(pillar.Instance, w.role.WireID))
	refuse(report(waves[0].Actors[0].Instance, w.role.WireID))
	if scene.ConfirmCombatDeath(scope, first) || scene.ActivateArcadeTrigger(scope, 2, 109072689) ||
		scene.ActivateArcadeTrigger(scope, 1, 109072689) {
		t.Fatal("the source arcade admitted an actor or skipped ahead before using its first gate")
	}
	mobs := term.Mobs()
	for i := range waves {
		trigger, gate := uint8(i+1), uint32(109072688+i)
		if !scene.ActivateArcadeTrigger(scope, trigger, gate) || scene.ActivateArcadeTrigger(scope, trigger, gate) {
			t.Fatal("wrong arcade trigger acceptance or duplicate")
		}
		if i+1 < len(waves) && (scene.ActivateArcadeTrigger(scope, trigger+1, gate+1) ||
			scene.ConfirmCombatDeath(scope, waves[i+1].Actors[0])) {
			t.Fatal("the next corridor opened before this one was clear")
		}
		for n, a := range fixed {
			if mobs[n].Trigger == trigger && !scene.ConfirmCombatDeath(scope, a) {
				t.Fatalf("verified fixed actor %d did not enter trigger %d", a.Instance, trigger)
			}
		}
		for _, a := range waves[i].Actors {
			refuse(report(a.Instance, w.role.WireID))
			if !scene.ConfirmCombatDeath(scope, a) {
				t.Fatal("verified dynamic wave actor did not enter its trigger")
			}
			refuse(report(a.Instance, w.role.WireID+1))
			out, err := w.monsterDeath(report(a.Instance, w.role.WireID))
			if err != nil || len(out) != 2 || out[0].ID != 39 || out[1].ID != 38 ||
				out[1].Kind != 0 || !bytes.Equal(out[1].Payload, protocol.MonsterDeathConfirmed(a.Instance)) {
				t.Fatalf("witnessed source wave did not issue an empty confirmation: %+v, %v", out, err)
			}
			if w.deathSent == nil {
				w.deathSent = make(map[uint16]bool)
			}
			w.deathSent[a.Instance] = true // the actual writer marks only sent NOTI38
			out, err = w.monsterDeath(report(a.Instance, w.role.WireID))
			if err != nil || len(out) != 1 || out[0].ID != 39 || room.Dead[a.Instance] {
				t.Fatal("dynamic confirmation replay incorrectly advanced the regular room state")
			}
		}
	}
	refuse(report(first.Instance, w.role.WireID+1))
	refuse(report(first.Instance, 65535))
	room.Monsters[0].Template++
	refuse(report(first.Instance, w.role.WireID))
	room.Monsters[0].Template--
	out, err := w.monsterDeath(report(first.Instance, w.role.WireID))
	if err != nil || len(out) != 2 || out[0].ID != 39 || out[0].Kind != 1 || out[1].ID != 38 ||
		!bytes.Equal(out[1].Payload, protocol.MonsterDeathConfirmed(first.Instance)) {
		t.Fatalf("expected only native no-item fixed actor confirmation: %+v %v", out, err)
	}
	w.deathSent = map[uint16]bool{first.Instance: true}
	out, err = w.monsterDeath(report(first.Instance, w.role.WireID))
	if err != nil || len(out) != 1 || out[0].ID != 39 || w.activeDungeon.Dead[first.Instance] ||
		w.characters.Store.Database().Revision() != rev || w.completionSent || w.wisdomTerminalSettled() {
		t.Fatal("duplicate fixed actor report changed regular monster state, payout or terminal settlement")
	}
	return scene
}

func TestWisdomArcadeProofRejectsForeignPairAndTamperedGate(t *testing.T) {
	profile := os.Getenv("US100_TEST_WISDOM_WORLD_ENTRY_PROFILE")
	if profile == "" {
		t.Skip("paired 4165 arcade profile is not supplied")
	}
	rt, err := loadWisdomPreview(profile)
	if err != nil {
		t.Fatal(err)
	}
	if rt.arcade == nil {
		t.Skip("profile did not opt into 4165 arcade")
	}
	proof := filepath.Join(filepath.Dir(profile), "wisdom-terminal-arcade-proof.json")
	if _, err := loadWisdomArcadeProof(proof, fmt.Sprintf("%064d", 1), rt.entry); err == nil {
		t.Fatal("accepted a 4165 proof for a different client")
	}
	raw, err := os.ReadFile(proof)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ label, old, next string }{
		{"wrong_object_index", `"value": 109072688`, `"value": 109072687`},
		{"wrong_gate_type", `"[arcade scroll gate]"`, `"[no arcade gate]"`},
	} {
		t.Run(tc.label, func(t *testing.T) {
			mutated := bytes.ReplaceAll(raw, []byte(tc.old), []byte(tc.next))
			if bytes.Equal(mutated, raw) {
				t.Fatal("test did not alter the actual 4165 evidence")
			}
			path := filepath.Join(t.TempDir(), "arcade-proof.json")
			if err := os.WriteFile(path, mutated, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadWisdomArcadeProof(path, rt.clientDigest, rt.entry); err == nil {
				t.Fatal("altered 4165 arcade proof accepted")
			}
		})
	}
}
