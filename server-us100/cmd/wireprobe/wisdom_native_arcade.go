package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"sync"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
)

const (
	// Verified V224 static/struct offsets for Event 4165 room 100000222.
	wisdomLocalPlayerSlotPrimary  = 0xa210eb8 // 0x143EFE5C4 weak_ptr<CUser>
	wisdomLocalPlayerSlotFallback = 0xa210e98 // 0x143EFE5E2 fallback weak_ptr<CUser>
	wisdomObjectHandleSub         = 0x20      // 0x143EFE5DC / 0x143E03A68
	wisdomPlayerMapHandleOffset   = 0x1d8     // 0x143BBF350 CObject::GetCurrentMap
	wisdomMapObjVecBegin          = 0xa8      // 0x143E04AC7 CMap object vector begin
	wisdomMapObjVecEnd            = 0xb0      // 0x143E04AC0 CMap object vector end
	wisdomMapObjEntryStride       = 0x20      // 0x143E03A22 weak_ptr entry size
	wisdomObjTypeOffset           = 0x1b0     // 0x1415A5810 CObject::GetType
	wisdomObjInstanceOffset       = 0x1b4     // 0x143BBFD00 ProtectedInt32 instance ID
	wisdomObjTemplateOffset       = 0x868     // 0x143D89480 CMonster template ID
	wisdomObjTeamOffset           = 0xe10     // 0x143D8A050 faction (0x64 = enemy)
	wisdomActiveObjHPOffset       = 0x4c28    // 0x143C3F630 ProtectedInt64 current HP
	wisdomActiveObjMaxHPOffset    = 0x4c50    // 0x143C3F620 ProtectedInt64 max HP
	wisdomPillarVTable            = 0x76e3208 // 0x1443067C1 CPillar vtable
	wisdomPillarPhaseOffset       = 0x1930    // 0x141165BC0 phase 0..10 (9..10 = broken)
	wisdomPillarTemplateOffset    = 0x2400    // 0x14430727F CPassiveObject template ID
	wisdomPillarCohortBegin       = 0x2958    // 0x144306AA2 trigger cohort vector begin
	wisdomPillarCohortEnd         = 0x2960    // 0x144306AAC trigger cohort vector end
	wisdomPillarCohortStride      = 0x18      // 0x144306B29 (+0x08 instance, +0x10 trigger)
	wisdomPillarTrigger8TplOffset = 0x29b8    // 0x144307EE4 109010702 terminal dummy template
	wisdomPillarStateOffset       = 0x29bc    // 0=init,1=armed,2=dummy bound,3=pillar broken,4=dummy cleared
	wisdomPillarDummyPtrOffset    = 0x29c0    // 0x144306F9C CMonster* for 109010702
	wisdomPillarScrollStageOffset = 0x29c8    // 0x144306FB7 scroll stage 0..3

	wisdomProtectedInt32XOR  = 0x1f2a025c
	wisdomProtectedInt32Sub  = 4
	wisdomProtectedInt32Salt = 0xc4
	wisdomProtectedInt64XOR  = 0x1f2a015c4bfa2b1c
	wisdomProtectedInt64Sub  = 8

	wisdomObjTypeMonster  = 0x211
	wisdomObjTeamEnemy    = 0x64
	wisdomNativeMaxObjs   = 256
	wisdomNativeMaxCohort = 128
)

type wisdomNativePillar struct {
	actor          uintptr
	Instance       uint16
	Template       uint32
	Phase          uint32
	State          uint32
	ScrollStage    uint32
	Trigger8Target uint32
	DummyPtr       uintptr
	DummyInstance  uint16
	Cohorts        map[uint16]uint8
}

type wisdomNativeMonster struct {
	actor    uintptr
	Instance uint16
	Template uint32
	HP       uint64
	MaxHP    uint64
}

type wisdomNativeRoom struct {
	Pillar   *wisdomNativePillar
	Monsters []wisdomNativeMonster
}

type wisdomLocalRoomReader func() (wisdomNativeRoom, error)

func decodeV224ProtectedInt32(raw [8]byte) (uint32, bool) {
	enc := binary.LittleEndian.Uint32(raw[0:4])
	chk := binary.LittleEndian.Uint32(raw[4:8])
	val := (enc ^ wisdomProtectedInt32XOR) - wisdomProtectedInt32Sub
	expected := enc + val + wisdomProtectedInt32Salt
	if chk != 0 && expected != 0 && chk != expected {
		return 0, false
	}
	return val, true
}

func decodeV224ProtectedInt64(raw [8]byte) uint64 {
	enc := binary.LittleEndian.Uint64(raw[:])
	return (enc ^ wisdomProtectedInt64XOR) - wisdomProtectedInt64Sub
}

func derefV224WeakHandle(read func(uintptr, []byte) bool, addr uintptr) (uintptr, bool) {
	if addr == 0 || addr+0x18 <= addr {
		return 0, false
	}
	var h [0x18]byte
	if !read(addr, h[:]) {
		return 0, false
	}
	ctrl := uintptr(binary.LittleEndian.Uint64(h[8:16]))
	ptr := uintptr(binary.LittleEndian.Uint64(h[16:24]))
	if ctrl == 0 || ptr == 0 || ctrl+12 <= ctrl {
		return 0, false
	}
	var refs [4]byte
	if !read(ctrl+8, refs[:]) || binary.LittleEndian.Uint32(refs[:]) == 0 {
		return 0, false
	}
	return ptr, true
}

func readV224ObjectInstance(read func(uintptr, []byte) bool, obj uintptr) (uint16, bool) {
	var raw [8]byte
	if obj == 0 || obj+wisdomObjInstanceOffset+8 <= obj || !read(obj+wisdomObjInstanceOffset, raw[:]) {
		return 0, false
	}
	v, ok := decodeV224ProtectedInt32(raw)
	if !ok || v == 0 || v >= 65535 {
		return 0, false
	}
	return uint16(v), true
}

func readV224U32(read func(uintptr, []byte) bool, addr uintptr) (uint32, bool) {
	var raw [4]byte
	if addr == 0 || !read(addr, raw[:]) {
		return 0, false
	}
	return binary.LittleEndian.Uint32(raw[:]), true
}

func readV224Ptr(read func(uintptr, []byte) bool, addr uintptr) (uintptr, bool) {
	var raw [8]byte
	if addr == 0 || !read(addr, raw[:]) {
		return 0, false
	}
	return uintptr(binary.LittleEndian.Uint64(raw[:])), true
}

// readWisdomNativeRoom reads only the verified V224 local room structures
// (local player -> CMap -> object vector -> CPillar + enemy CMonsters).
// Re-reads root handles and vector bounds after sampling so a concurrent room
// transition or object vector reallocation invalidates the sample.
func readWisdomNativeRoom(base uintptr, read func(uintptr, []byte) bool) (wisdomNativeRoom, error) {
	if base == 0 || read == nil || base+wisdomLocalPlayerSlotPrimary <= base {
		return wisdomNativeRoom{}, fmt.Errorf("missing Wisdom native image")
	}
	resolvePlayer := func() (uintptr, bool) {
		if raw, ok := derefV224WeakHandle(read, base+wisdomLocalPlayerSlotPrimary); ok && raw > wisdomObjectHandleSub {
			return raw - wisdomObjectHandleSub, true
		}
		if raw, ok := derefV224WeakHandle(read, base+wisdomLocalPlayerSlotFallback); ok && raw > wisdomObjectHandleSub {
			return raw - wisdomObjectHandleSub, true
		}
		return 0, false
	}
	player, ok := resolvePlayer()
	if !ok || player+wisdomPlayerMapHandleOffset+0x18 <= player {
		return wisdomNativeRoom{}, fmt.Errorf("no Wisdom local player handle")
	}
	cmap, ok := derefV224WeakHandle(read, player+wisdomPlayerMapHandleOffset)
	if !ok || cmap+wisdomMapObjVecEnd+8 <= cmap {
		return wisdomNativeRoom{}, fmt.Errorf("no Wisdom active CMap")
	}
	vecBegin, ok1 := readV224Ptr(read, cmap+wisdomMapObjVecBegin)
	vecEnd, ok2 := readV224Ptr(read, cmap+wisdomMapObjVecEnd)
	if !ok1 || !ok2 || vecBegin == 0 || vecEnd < vecBegin {
		return wisdomNativeRoom{}, fmt.Errorf("invalid Wisdom CMap object vector")
	}
	span := vecEnd - vecBegin
	if span%wisdomMapObjEntryStride != 0 || span/wisdomMapObjEntryStride > wisdomNativeMaxObjs {
		return wisdomNativeRoom{}, fmt.Errorf("implausible Wisdom CMap object count")
	}
	count := int(span / wisdomMapObjEntryStride)
	out := wisdomNativeRoom{Monsters: make([]wisdomNativeMonster, 0, count)}
	for i := 0; i < count; i++ {
		entry := vecBegin + uintptr(i)*wisdomMapObjEntryStride
		rawObj, ok := derefV224WeakHandle(read, entry)
		if !ok || rawObj <= wisdomObjectHandleSub {
			continue
		}
		obj := rawObj - wisdomObjectHandleSub
		vt, ok := readV224Ptr(read, obj)
		if !ok {
			continue
		}
		if vt == base+wisdomPillarVTable {
			inst, ok := readV224ObjectInstance(read, obj)
			if !ok {
				continue
			}
			tpl, ok := readV224U32(read, obj+wisdomPillarTemplateOffset)
			if !ok || tpl != catalog.WisdomPillarTemplate {
				if alt, ok2 := readV224U32(read, obj+wisdomObjTemplateOffset); ok2 && alt == catalog.WisdomPillarTemplate {
					tpl = alt
				} else {
					continue
				}
			}
			phase, okP := readV224U32(read, obj+wisdomPillarPhaseOffset)
			t8, okT8 := readV224U32(read, obj+wisdomPillarTrigger8TplOffset)
			state, okS := readV224U32(read, obj+wisdomPillarStateOffset)
			dummyPtr, okD := readV224Ptr(read, obj+wisdomPillarDummyPtrOffset)
			scroll, okSc := readV224U32(read, obj+wisdomPillarScrollStageOffset)
			if !okP || !okT8 || !okS || !okD || !okSc || phase > 16 || state > 8 || scroll > 3 {
				continue
			}
			var dummyInst uint16
			if dummyPtr != 0 {
				if dTpl, ok := readV224U32(read, dummyPtr+wisdomObjTemplateOffset); ok && dTpl == catalog.WisdomFixtureTemplate {
					if dInst, ok := readV224ObjectInstance(read, dummyPtr); ok {
						dummyInst = dInst
					}
				}
			}
			cohorts := map[uint16]uint8{}
			cBegin, okCB := readV224Ptr(read, obj+wisdomPillarCohortBegin)
			cEnd, okCE := readV224Ptr(read, obj+wisdomPillarCohortEnd)
			if okCB && okCE && cBegin != 0 && cEnd > cBegin && (cEnd-cBegin)%wisdomPillarCohortStride == 0 &&
				(cEnd-cBegin)/wisdomPillarCohortStride <= wisdomNativeMaxCohort {
				n := int((cEnd - cBegin) / wisdomPillarCohortStride)
				buf := make([]byte, n*wisdomPillarCohortStride)
				if read(cBegin, buf) {
					for j := 0; j < n; j++ {
						slot := buf[j*wisdomPillarCohortStride : (j+1)*wisdomPillarCohortStride]
						mInst := binary.LittleEndian.Uint32(slot[8:12])
						trig := binary.LittleEndian.Uint32(slot[16:20])
						if mInst > 0 && mInst < 65535 && trig >= 1 && trig <= 3 {
							cohorts[uint16(mInst)] = uint8(trig)
						}
					}
				}
			}
			out.Pillar = &wisdomNativePillar{
				actor:          obj,
				Instance:       inst,
				Template:       tpl,
				Phase:          phase,
				State:          state,
				ScrollStage:    scroll,
				Trigger8Target: t8,
				DummyPtr:       dummyPtr,
				DummyInstance:  dummyInst,
				Cohorts:        cohorts,
			}
			continue
		}
		typ, okT := readV224U32(read, obj+wisdomObjTypeOffset)
		team, okTeam := readV224U32(read, obj+wisdomObjTeamOffset)
		if !okT || !okTeam || typ != wisdomObjTypeMonster || team != wisdomObjTeamEnemy {
			continue
		}
		inst, okI := readV224ObjectInstance(read, obj)
		tpl, okTpl := readV224U32(read, obj+wisdomObjTemplateOffset)
		if !okI || !okTpl || tpl == 0 {
			continue
		}
		var hpRaw, maxRaw [8]byte
		if !read(obj+wisdomActiveObjHPOffset, hpRaw[:]) || !read(obj+wisdomActiveObjMaxHPOffset, maxRaw[:]) {
			continue
		}
		hp := decodeV224ProtectedInt64(hpRaw)
		maxHP := decodeV224ProtectedInt64(maxRaw)
		if maxHP == 0 || maxHP > 1000000000000 || hp > maxHP {
			continue
		}
		out.Monsters = append(out.Monsters, wisdomNativeMonster{
			actor:    obj,
			Instance: inst,
			Template: tpl,
			HP:       hp,
			MaxHP:    maxHP,
		})
	}
	player2, okP2 := resolvePlayer()
	cmap2, okM2 := derefV224WeakHandle(read, player2+wisdomPlayerMapHandleOffset)
	vb2, okVB := readV224Ptr(read, cmap2+wisdomMapObjVecBegin)
	ve2, okVE := readV224Ptr(read, cmap2+wisdomMapObjVecEnd)
	if !okP2 || player2 != player || !okM2 || cmap2 != cmap || !okVB || !okVE || vb2 != vecBegin || ve2 != vecEnd {
		return wisdomNativeRoom{}, fmt.Errorf("Wisdom native room changed during sampling")
	}
	return out, nil
}

type wisdomNativeArcadeTap struct {
	session    *worldSession
	scope      events.WisdomTerminalScope
	fragment   *catalog.WisdomFragmentSpec
	bagRules   inventory.BagRules
	liveMode   bool
	read       wisdomLocalRoomReader
	sendFrames func([]outboundPacket) error
	emit       func(map[string]any)
	cancel     context.CancelFunc
	done       chan struct{}

	mu              sync.Mutex
	pillar          events.WisdomTerminalActor
	fixedSet        map[uint16]uint32
	boundTrigger    uint8
	waveBound       [3]bool
	seenAlive       map[uint16]wisdomNativeMonster
	deadSent        map[uint16]bool
	dummy           events.WisdomTerminalActor
	pillarHitSeq    uint32
	pillarBroken    bool
	clearDispatched bool
	emitted         int
}

func (t *wisdomNativeArcadeTap) trace(fields map[string]any) {
	if t.emit == nil || t.emitted >= 256 {
		return
	}
	t.emitted++
	t.emit(fields)
}

func matchWisdomWaveForTrigger(spec catalog.WisdomTerminalSpec, trigger uint8, candidates []wisdomNativeMonster) (events.WisdomTerminalWave, bool) {
	if len(candidates) == 0 {
		return events.WisdomTerminalWave{}, false
	}
	for _, g := range spec.Groups() {
		if g.Trigger != trigger || g.RawWeight == 0 || len(g.Templates) != len(candidates) {
			continue
		}
		used := make([]bool, len(candidates))
		actors := make([]events.WisdomTerminalActor, len(g.Templates))
		matched := true
		for i, wantTpl := range g.Templates {
			found := -1
			for j, cand := range candidates {
				if !used[j] && cand.Template == wantTpl {
					found = j
					break
				}
			}
			if found < 0 {
				matched = false
				break
			}
			used[found] = true
			actors[i] = events.WisdomTerminalActor{Instance: candidates[found].Instance, Template: candidates[found].Template}
		}
		if matched {
			return events.WisdomTerminalWave{Group: g.ID, Actors: actors}, true
		}
	}
	return events.WisdomTerminalWave{}, false
}

func allocateWisdomGroundObject(clear events.WisdomTerminalClear, run *dungeon.Session, playerWireID uint16) (uint32, bool) {
	used := map[uint16]bool{playerWireID: true}
	if run != nil {
		for _, list := range run.Visited {
			for _, m := range list {
				used[m.Entity] = true
			}
		}
	}
	for id := uint32(7000); id < 65534; id++ {
		if !used[uint16(id)] && clear.ValidGroundObject(id) {
			return id, true
		}
	}
	return 0, false
}

func (t *wisdomNativeArcadeTap) step(ctx context.Context, room wisdomNativeRoom) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.liveMode {
		return t.stepLive(room)
	}
	w := t.session
	if w == nil || !w.nativeWisdomEntryRun() || w.wisdom == nil || w.wisdom.arcade == nil || t.clearDispatched {
		return nil
	}
	scope, err := wisdomTerminalRoomScope(w.activeDungeon, w.role)
	if err != nil || scope != t.scope {
		return nil
	}
	if room.Pillar == nil {
		return nil
	}
	p := room.Pillar

	// 1. Stage progressive live replay as soon as CPillar (109054514) is witnessed.
	arcade := w.ownedWisdomArcade()
	if arcade == nil {
		pillarActor := events.WisdomTerminalActor{Instance: p.Instance, Template: p.Template}
		if _, err := w.stageWisdomLiveArcade(ctx, pillarActor); err != nil {
			return nil
		}
		t.pillar = pillarActor
		t.fixedSet = make(map[uint16]uint32, len(w.activeDungeon.Monsters))
		for _, m := range w.activeDungeon.Monsters {
			t.fixedSet[m.Entity] = m.Template
		}
		t.seenAlive = map[uint16]wisdomNativeMonster{}
		t.deadSent = map[uint16]bool{}
		arcade = w.ownedWisdomArcade()
		if arcade == nil {
			return nil
		}
		t.trace(map[string]any{"kind": "event_4165_native_pillar_bound", "instance": p.Instance, "template": p.Template})
	}
	scene := arcade.scene
	rt := w.wisdom.arcade

	// 2. Index current room monsters and track HP > 0 observations + deaths.
	present := make(map[uint16]wisdomNativeMonster, len(room.Monsters))
	for _, m := range room.Monsters {
		if m.Template == catalog.WisdomFixtureTemplate {
			continue
		}
		present[m.Instance] = m
		if m.HP > 0 {
			t.seenAlive[m.Instance] = m
		}
	}

	// 3. Advance interior scroll gates 1 -> 2 -> 3 in strict source order.
	for nextTrig := t.boundTrigger + 1; nextTrig <= 3 && uint32(nextTrig) <= p.ScrollStage; nextTrig++ {
		gateID, ok := rt.arcade.Gate(nextTrig)
		if !ok {
			break
		}
		if !scene.ActivateArcadeTrigger(scope, nextTrig, gateID) {
			break
		}
		t.boundTrigger = nextTrig
		t.trace(map[string]any{"kind": "event_4165_native_gate_crossed", "trigger": nextTrig, "gate": gateID})
	}

	// 4. Bind observed dynamic source-group wave for the active trigger.
	if t.boundTrigger >= 1 && t.boundTrigger <= 3 && !t.waveBound[t.boundTrigger-1] {
		var cands []wisdomNativeMonster
		for _, m := range room.Monsters {
			if m.Instance == t.pillar.Instance || m.Instance == w.role.WireID || m.Template == catalog.WisdomFixtureTemplate {
				continue
			}
			if _, isFixed := t.fixedSet[m.Instance]; isFixed {
				continue
			}
			if len(p.Cohorts) > 0 {
				if trig, ok := p.Cohorts[m.Instance]; ok && trig != t.boundTrigger {
					continue
				}
			}
			cands = append(cands, m)
		}
		// Sort by instance ID for deterministic matching.
		slices.SortFunc(cands, func(a, b wisdomNativeMonster) int {
			if a.Instance < b.Instance {
				return -1
			}
			if a.Instance > b.Instance {
				return 1
			}
			return 0
		})
		if wave, ok := matchWisdomWaveForTrigger(rt.terminal, t.boundTrigger, cands); ok {
			if scene.BindObservedWave(scope, t.boundTrigger, wave) {
				t.waveBound[t.boundTrigger-1] = true
				t.trace(map[string]any{"kind": "event_4165_native_wave_bound", "trigger": t.boundTrigger, "group": wave.Group, "count": len(wave.Actors)})
			}
		}
	}

	// 5. Witness combat deaths for any previously-alive enemy whose HP reached 0 or despawned after damage.
	for inst, prev := range t.seenAlive {
		if t.deadSent[inst] {
			continue
		}
		cur, aliveInMap := present[inst]
		died := (aliveInMap && cur.HP == 0) || (!aliveInMap && prev.HP < prev.MaxHP)
		if !died {
			continue
		}
		if scene.ConfirmCombatDeath(scope, events.WisdomTerminalActor{Instance: inst, Template: prev.Template}) {
			t.deadSent[inst] = true
			t.trace(map[string]any{"kind": "event_4165_native_combat_death", "instance": inst, "template": prev.Template})
		}
	}

	// Retry advancing scroll gate if deaths in step 5 just cleared the previous cohort.
	for nextTrig := t.boundTrigger + 1; nextTrig <= 3 && uint32(nextTrig) <= p.ScrollStage; nextTrig++ {
		gateID, ok := rt.arcade.Gate(nextTrig)
		if !ok || !scene.ActivateArcadeTrigger(scope, nextTrig, gateID) {
			break
		}
		t.boundTrigger = nextTrig
		t.trace(map[string]any{"kind": "event_4165_native_gate_crossed", "trigger": nextTrig, "gate": gateID})
	}

	// 6. Witness trigger-8 terminal dummy (109010702) spawn once pillar binds it (state >= 2).
	if t.dummy.Instance == 0 && p.State >= 2 && p.Trigger8Target == catalog.WisdomFixtureTemplate && p.DummyInstance != 0 {
		cand := events.WisdomTerminalActor{Instance: p.DummyInstance, Template: catalog.WisdomFixtureTemplate}
		if scene.ConfirmTerminalSpawn(scope, 231, cand) {
			t.dummy = cand
			t.trace(map[string]any{"kind": "event_4165_native_terminal_spawned", "instance": cand.Instance, "template": cand.Template})
		}
	}

	// 7. Witness pillar break (phase >= 9 or state >= 3) and apply resolved hit stream.
	if t.dummy.Instance != 0 && !t.pillarBroken && (p.Phase >= 9 || p.State >= 3) {
		t.pillarHitSeq++
		res, ok := scene.ApplyResolvedPillarHit(scope, t.pillar, t.pillarHitSeq, rt.terminal.PillarHP())
		if ok && res.Broken {
			t.pillarBroken = true
			t.trace(map[string]any{"kind": "event_4165_native_pillar_broken", "instance": t.pillar.Instance, "damage": res.Damage})
		}
	}

	// 8. Witness scripted terminal dummy destroy (state == 4 && dummyPtr == 0) and publish NOTI 38 + NOTI 31.
	if t.dummy.Instance != 0 && t.pillarBroken && p.State == 4 && p.DummyPtr == 0 {
		clear, ok := scene.ConfirmFixtureClear(scope, t.dummy, true)
		if !ok {
			return nil
		}
		t.trace(map[string]any{"kind": "event_4165_native_terminal_cleared", "dummy": t.dummy.Instance})
		if t.fragment == nil {
			t.clearDispatched = true
			return nil
		}
		groundObj, ok := allocateWisdomGroundObject(clear, w.activeDungeon, w.role.WireID)
		if !ok {
			return fmt.Errorf("no free 4165 ground object id")
		}
		frames, err := w.attachWisdomTerminalClear(ctx, *t.fragment, t.bagRules, clear, groundObj)
		if err != nil {
			return err
		}
		if len(frames) > 0 && t.sendFrames != nil {
			if err := t.sendFrames(frames); err != nil {
				return err
			}
			w.completionSent = true
		}
		t.clearDispatched = true
		t.trace(map[string]any{"kind": "event_4165_native_settlement_published", "ground_object": groundObj, "frames": len(frames)})
	}
	return nil
}

func (t *wisdomNativeArcadeTap) stepLive(room wisdomNativeRoom) error {
	w := t.session
	if w == nil || t.clearDispatched || w.activeDungeon == nil || !w.activeDungeon.Loaded ||
		!w.activeDungeon.Definition.IsGuidanceOfWisdom() || w.activeDungeon.Room.Map != catalog.WisdomDungeonBoss {
		return nil
	}
	if w.completionSent {
		t.clearDispatched = true
		return nil
	}
	p := room.Pillar
	if p == nil || p.State != 4 || p.DummyPtr != 0 {
		return nil
	}
	w.activeDungeon.MarkHellPillarBroken(w.activeDungeon.Room.Map)
	var frames []outboundPacket
	if w.loot != nil {
		var rows []protocol.SceneDrop
		var err error
		partyRun, hasPartyRun := w.partyRun()
		if hasPartyRun {
			partyRun.mu.Lock()
		}
		if err = w.ensureDropSession(); err == nil {
			rows, err = w.drops.GuidancePillarBurst(w.activeDungeon)
		}
		if hasPartyRun {
			partyRun.mu.Unlock()
		}
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			anchor := p.DummyInstance
			if anchor == 0 {
				anchor = p.Instance
			}
			body, err := protocol.MonsterDeathDrops(anchor, rows)
			if err != nil {
				return err
			}
			frames = append(frames, outboundPacket{"wisdom_live_pillar_drops", 0, 38, body})
			w.partyBroadcastHellPillarDrops(anchor)
		}
	}
	if w.activeDungeon.CompleteGuidancePillarBossRoom() {
		donePkts, err := w.completeDungeon()
		if err != nil {
			return err
		}
		frames = append(frames, donePkts...)
	}
	if len(frames) > 0 && t.sendFrames != nil {
		if err := t.sendFrames(frames); err != nil {
			return err
		}
		for _, pkt := range frames {
			if pkt.Name == "dungeon_clear_enabled" {
				w.completionSent = true
				w.partyBroadcastBossComplete()
			}
		}
	}
	t.clearDispatched = true
	t.trace(map[string]any{"kind": "wisdom_live_pillar_settled", "pillar": p.Instance, "dummy": p.DummyInstance, "frames": len(frames)})
	return nil
}

func (w *worldSession) startWisdomLiveClearTap(read wisdomLocalRoomReader, sendFrames func([]outboundPacket) error,
	emit func(map[string]any),
) {
	if read == nil || w == nil || w.nativeWisdomEntryRun() || w.activeDungeon == nil || !w.activeDungeon.Loaded ||
		!w.activeDungeon.Definition.IsGuidanceOfWisdom() || w.activeDungeon.Room.Map != catalog.WisdomDungeonBoss {
		return
	}
	scope, err := wisdomTerminalRoomScope(w.activeDungeon, w.role)
	if err != nil {
		return
	}
	if t := w.wisdomNativeArcadeTap; t != nil && t.liveMode && t.scope == scope {
		select {
		case <-t.done:
		default:
			return
		}
	}
	w.stopWisdomNativeArcadeTap()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	t := &wisdomNativeArcadeTap{
		session:    w,
		scope:      scope,
		liveMode:   true,
		read:       read,
		sendFrames: sendFrames,
		emit:       emit,
		cancel:     cancel,
		done:       make(chan struct{}),
	}
	w.wisdomNativeArcadeTap = t
	go func() {
		defer close(t.done)
		tick := time.NewTicker(150 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				stepCtx, stepCancel := context.WithTimeout(ctx, 3*time.Second)
				_ = t.pollNow(stepCtx)
				stepCancel()
				t.mu.Lock()
				done := t.clearDispatched
				t.mu.Unlock()
				if done {
					return
				}
			}
		}
	}()
}

func (w *worldSession) stopWisdomNativeArcadeTap() {
	if w.wisdomNativeArcadeTap != nil {
		t := w.wisdomNativeArcadeTap
		w.wisdomNativeArcadeTap = nil
		if t.cancel != nil {
			t.cancel()
			if t.done != nil {
				<-t.done
			}
		}
	}
}

func (t *wisdomNativeArcadeTap) pollNow(ctx context.Context) error {
	if t == nil || t.read == nil {
		return nil
	}
	room, err := t.read()
	if err != nil {
		return err
	}
	return t.step(ctx, room)
}

func (w *worldSession) startWisdomNativeArcadeTap(read wisdomLocalRoomReader, sendFrames func([]outboundPacket) error,
	emit func(map[string]any),
) {
	if read == nil || !w.nativeWisdomEntryRun() || !w.legacyBatchPreview || w.wisdom == nil || w.wisdom.arcade == nil {
		return
	}
	scope, err := wisdomTerminalRoomScope(w.activeDungeon, w.role)
	if err != nil {
		return
	}
	if t := w.wisdomNativeArcadeTap; t != nil && t.scope == scope {
		select {
		case <-t.done:
		default:
			return
		}
	}
	w.stopWisdomNativeArcadeTap()
	var bagRules inventory.BagRules
	if w.loot != nil {
		bagRules = w.loot.BagRules
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	t := &wisdomNativeArcadeTap{
		session:    w,
		scope:      scope,
		fragment:   w.wisdom.arcade.fragment,
		bagRules:   bagRules,
		read:       read,
		sendFrames: sendFrames,
		emit:       emit,
		cancel:     cancel,
		done:       make(chan struct{}),
	}
	w.wisdomNativeArcadeTap = t
	go func() {
		defer close(t.done)
		tick := time.NewTicker(120 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				stepCtx, stepCancel := context.WithTimeout(ctx, 3*time.Second)
				_ = t.pollNow(stepCtx)
				stepCancel()
				t.mu.Lock()
				done := t.clearDispatched
				t.mu.Unlock()
				if done {
					return
				}
			}
		}
	}()
}
