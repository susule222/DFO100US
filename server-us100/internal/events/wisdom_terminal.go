package events

import (
	"encoding/hex"
	"fmt"
	"maps"
	"strings"
	"sync"

	"dfolan/internal/catalog"
)

type WisdomTerminalScope struct {
	Account, Role int64
	Source, Run   string
	Room          uint32
}

func (s WisdomTerminalScope) Matches(source string) bool {
	raw, err := hex.DecodeString(s.Run)
	return source != "" && source == s.Source && s.Account > 0 && s.Role > 0 &&
		s.Room == catalog.WisdomDungeonBoss && err == nil && len(raw) == 16 && s.Run == strings.ToLower(s.Run)
}

type WisdomTerminalActor struct {
	Instance uint16
	Template uint32
}

type WisdomTerminalWave struct {
	Group  uint16
	Actors []WisdomTerminalActor
}

// WisdomTerminalReplay validates facts from a trusted isolated room runner.
// Do not drive these APIs from raw client death reports. The replay pins one
// explicit positive-weight group per trigger and does not choose the native
// random group, emulate the fight, or promise original drop economics.
type WisdomTerminalReplay struct {
	mu            sync.Mutex
	scope         WisdomTerminalScope
	spec          catalog.WisdomTerminalSpec
	enemies       map[uint16]uint32
	fixed         map[uint16]uint32
	dynamic       map[uint16]uint32
	ids           map[uint16]bool
	triggers      map[uint16]uint8
	arcade        catalog.WisdomArcadeSpec
	boundWaves    [3]bool
	activeTrigger uint8
	pillar        uint16
	fixture       uint16
	hp            uint32
	hitSeq        uint32
	cleared       bool
}

func OpenWisdomTerminalReplay(p catalog.WisdomTerminalSpec, s WisdomTerminalScope, pillar WisdomTerminalActor,
	fixed []WisdomTerminalActor, waves [3]WisdomTerminalWave,
) (*WisdomTerminalReplay, error) {
	if !s.Matches(p.Source()) || p.PillarHP() == 0 || pillar.Template != catalog.WisdomPillarTemplate || pillar.Instance == 0 || pillar.Instance == 65535 {
		return nil, fmt.Errorf("unverified Wisdom terminal room or pillar")
	}
	out := &WisdomTerminalReplay{
		scope: s, spec: p, pillar: pillar.Instance, hp: p.PillarHP(), enemies: map[uint16]uint32{}, fixed: map[uint16]uint32{},
		dynamic: map[uint16]uint32{}, triggers: map[uint16]uint8{}, ids: map[uint16]bool{pillar.Instance: true},
		boundWaves: [3]bool{true, true, true},
	}
	add := func(a WisdomTerminalActor, template uint32, trigger uint8) bool {
		if a.Instance == 0 || a.Instance == 65535 || out.ids[a.Instance] || a.Template != template {
			return false
		}
		out.ids[a.Instance], out.enemies[a.Instance] = true, template
		out.triggers[a.Instance] = trigger
		return true
	}
	mobs := p.Mobs()
	if len(fixed) != 20 || len(fixed) != len(mobs) {
		return nil, fmt.Errorf("incomplete Wisdom fixed room roster")
	}
	for i, a := range fixed {
		if !add(a, mobs[i].Template, mobs[i].Trigger) {
			return nil, fmt.Errorf("bad Wisdom map spawn instance %d", i)
		}
		out.fixed[a.Instance] = a.Template
	}
	for i, w := range waves {
		g, ok := p.Group(w.Group)
		if !ok || g.RawWeight == 0 || g.Trigger != uint8(i+1) || len(w.Actors) != len(g.Templates) {
			return nil, fmt.Errorf("unverified Wisdom group for trigger %d", i+1)
		}
		for j, a := range w.Actors {
			if !add(a, g.Templates[j], g.Trigger) {
				return nil, fmt.Errorf("bad Wisdom group spawn instance")
			}
			out.dynamic[a.Instance] = a.Template
		}
	}
	return out, nil
}

func OpenWisdomOrderedTerminalReplay(p catalog.WisdomTerminalSpec, arcade catalog.WisdomArcadeSpec,
	s WisdomTerminalScope, pillar WisdomTerminalActor, fixed []WisdomTerminalActor, waves [3]WisdomTerminalWave,
) (*WisdomTerminalReplay, error) {
	if arcade.Source() == "" || arcade.Source() != p.Source() {
		return nil, fmt.Errorf("missing paired 4165 arcade source")
	}
	out, err := OpenWisdomTerminalReplay(p, s, pillar, fixed, waves)
	if err != nil {
		return nil, err
	}
	out.arcade = arcade
	return out, nil
}

// OpenWisdomLiveTerminalReplay binds the room pillar and the 20 published fixed
// actors on entry into room 100000222, then admits each dynamic source-group
// wave only after its ordered scroll gate activates and the pinned local reader
// observes the spawned cohort.
func OpenWisdomLiveTerminalReplay(p catalog.WisdomTerminalSpec, arcade catalog.WisdomArcadeSpec,
	s WisdomTerminalScope, pillar WisdomTerminalActor, fixed []WisdomTerminalActor,
) (*WisdomTerminalReplay, error) {
	if arcade.Source() == "" || arcade.Source() != p.Source() {
		return nil, fmt.Errorf("missing paired 4165 arcade source")
	}
	if !s.Matches(p.Source()) || p.PillarHP() == 0 || pillar.Template != catalog.WisdomPillarTemplate ||
		pillar.Instance == 0 || pillar.Instance == 65535 {
		return nil, fmt.Errorf("unverified Wisdom terminal room or pillar")
	}
	mobs := p.Mobs()
	if len(fixed) != 20 || len(fixed) != len(mobs) {
		return nil, fmt.Errorf("incomplete Wisdom fixed room roster")
	}
	out := &WisdomTerminalReplay{
		scope: s, spec: p, arcade: arcade, pillar: pillar.Instance, hp: p.PillarHP(),
		enemies: map[uint16]uint32{}, fixed: map[uint16]uint32{}, dynamic: map[uint16]uint32{},
		triggers: map[uint16]uint8{}, ids: map[uint16]bool{pillar.Instance: true},
	}
	for i, a := range fixed {
		if a.Instance == 0 || a.Instance == 65535 || out.ids[a.Instance] || a.Template != mobs[i].Template {
			return nil, fmt.Errorf("bad Wisdom map spawn instance %d", i)
		}
		out.ids[a.Instance], out.enemies[a.Instance] = true, a.Template
		out.triggers[a.Instance] = mobs[i].Trigger
		out.fixed[a.Instance] = a.Template
	}
	return out, nil
}

// BindObservedWave admits one verified positive-weight source group for the
// currently active scroll trigger (1..3) in a live progressive replay.
func (e *WisdomTerminalReplay) BindObservedWave(s WisdomTerminalScope, trigger uint8, wave WisdomTerminalWave) bool {
	if e == nil || trigger < 1 || trigger > 3 {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if s != e.scope || e.arcade.Source() == "" || e.fixture != 0 || e.activeTrigger != trigger || e.boundWaves[trigger-1] {
		return false
	}
	g, ok := e.spec.Group(wave.Group)
	if !ok || g.RawWeight == 0 || g.Trigger != trigger || len(wave.Actors) != len(g.Templates) {
		return false
	}
	seen := make(map[uint16]bool, len(wave.Actors))
	for j, a := range wave.Actors {
		if a.Instance == 0 || a.Instance == 65535 || e.ids[a.Instance] || seen[a.Instance] || a.Template != g.Templates[j] {
			return false
		}
		seen[a.Instance] = true
	}
	for _, a := range wave.Actors {
		e.ids[a.Instance], e.enemies[a.Instance] = true, a.Template
		e.dynamic[a.Instance] = a.Template
		e.triggers[a.Instance] = trigger
	}
	e.boundWaves[trigger-1] = true
	return true
}

// ActivateArcadeTrigger is a private scene observation. It ties the isolated
// replay's cohorts to the source scroll order; it is not a packet decoder.
func (e *WisdomTerminalReplay) ActivateArcadeTrigger(s WisdomTerminalScope, trigger uint8, gate uint32) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	want, ok := e.arcade.Gate(trigger)
	if !ok || gate != want || s != e.scope || e.fixture != 0 || trigger != e.activeTrigger+1 {
		return false
	}
	if trigger > 1 && !e.boundWaves[trigger-2] {
		return false
	}
	for actor := range e.enemies {
		if e.triggers[actor] < trigger {
			return false
		}
	}
	e.activeTrigger = trigger
	return true
}

func (e *WisdomTerminalReplay) ConfirmCombatDeath(s WisdomTerminalScope, a WisdomTerminalActor) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if s != e.scope || e.fixture != 0 || e.enemies[a.Instance] != a.Template || a.Template == 0 {
		return false
	}
	if e.arcade.Source() != "" && (e.triggers[a.Instance] == 0 || e.triggers[a.Instance] > e.activeTrigger) {
		return false
	}
	delete(e.enemies, a.Instance)
	return true
}

// WitnessedFixedDeath authorizes only the generic client's confirmation of
// an already witnessed fixed actor. It cannot register a death or a drop.
func (e *WisdomTerminalReplay) WitnessedFixedDeath(s WisdomTerminalScope, actor WisdomTerminalActor) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.arcade.Source() != "" && s == e.scope && actor.Template != 0 &&
		e.fixed[actor.Instance] == actor.Template && e.enemies[actor.Instance] == 0
}

// WitnessedWaveDeath is a read-only confirmation for a stage-created combat
// actor from the trusted scope. The socket cannot bind a group, advance a
// trigger, or mark a death. Pillar and terminal IDs are not in this roster.
func (e *WisdomTerminalReplay) WitnessedWaveDeath(s WisdomTerminalScope, instance uint16) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.arcade.Source() != "" && s == e.scope && e.dynamic[instance] != 0 &&
		e.triggers[instance] <= e.activeTrigger && e.enemies[instance] == 0
}

// ConfirmTerminalSpawn accepts the actual isolated room instance for group
// 231 / trigger 8. This is not another combat target, even though the native
// spawner uses the same monster path. Wait for the verified combat roster
// and the separately reported terminal spawn before allowing a clear.
func (e *WisdomTerminalReplay) ConfirmTerminalSpawn(s WisdomTerminalScope, group uint16, a WisdomTerminalActor) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if s != e.scope || group != 231 || a.Template != catalog.WisdomFixtureTemplate ||
		a.Instance == 0 || a.Instance == 65535 || e.ids[a.Instance] || len(e.enemies) != 0 || e.fixture != 0 {
		return false
	}
	if e.arcade.Source() != "" && (e.activeTrigger != 3 || e.boundWaves != [3]bool{true, true, true}) {
		return false
	}
	e.fixture = a.Instance
	return true
}

type WisdomPillarHitResult struct {
	Damage, HP uint32
	Broken     bool
}

// ApplyResolvedPillarHit is only for damage already calculated by the
// trusted room simulator. The client cannot supply damage, sequence, defeat
// or remaining HP. Only after the terminal actor is tied to the paid room
// may the isolate's ordered hit stream reduce the authored pillar HP.
// This is a conservative offline gate, not recovered hit scaling or timing.
func (e *WisdomTerminalReplay) ApplyResolvedPillarHit(s WisdomTerminalScope, a WisdomTerminalActor,
	sequence, resolvedDamage uint32,
) (WisdomPillarHitResult, bool) {
	if e == nil {
		return WisdomPillarHitResult{}, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if s != e.scope || e.fixture == 0 || e.hp == 0 || e.cleared ||
		a.Instance != e.pillar || a.Template != catalog.WisdomPillarTemplate ||
		sequence == 0 || sequence != e.hitSeq+1 || resolvedDamage == 0 {
		return WisdomPillarHitResult{}, false
	}
	applied := min(e.hp, resolvedDamage)
	e.hp, e.hitSeq = e.hp-applied, sequence
	return WisdomPillarHitResult{Damage: applied, HP: e.hp, Broken: e.hp == 0}, true
}

type WisdomTerminalClear struct {
	scope  WisdomTerminalScope
	pillar uint16
	dummy  uint16
	actors map[uint16]bool
	fixed  map[uint16]uint32
	scene  *WisdomTerminalReplay
}

func (p WisdomTerminalClear) MatchesFixedActors(fixed map[uint16]uint32) bool {
	return len(fixed) > 0 && maps.Equal(p.fixed, fixed)
}

func (e *WisdomTerminalReplay) OwnsClear(p WisdomTerminalClear) bool {
	return e != nil && p.scene == e
}

func (p WisdomTerminalClear) Facts() (WisdomTerminalScope, uint16, uint16, bool) {
	return p.scope, p.pillar, p.dummy, p.pillar != 0 && p.dummy != 0
}

// ValidGroundObject excludes every instance known to the terminal room,
// including actors already dead. The caller still owns scene allocation.
func (p WisdomTerminalClear) ValidGroundObject(object uint32) bool {
	_, _, _, ok := p.Facts()
	return ok && object > 0 && object < 65534 && object != uint32(p.dummy) && !p.actors[uint16(object)]
}

// ConfirmFixtureClear records the terminal script's confirmation, not a
// player kill or the pillar animation alone. It can be produced once.
func (e *WisdomTerminalReplay) ConfirmFixtureClear(s WisdomTerminalScope, a WisdomTerminalActor, scripted bool) (WisdomTerminalClear, bool) {
	if e == nil {
		return WisdomTerminalClear{}, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if s != e.scope || e.fixture == 0 || e.hp != 0 || e.hitSeq == 0 || e.cleared || !scripted ||
		a.Template != catalog.WisdomFixtureTemplate || a.Instance != e.fixture {
		return WisdomTerminalClear{}, false
	}
	e.cleared = true
	return WisdomTerminalClear{e.scope, e.pillar, e.fixture, maps.Clone(e.ids), maps.Clone(e.fixed), e}, true
}
