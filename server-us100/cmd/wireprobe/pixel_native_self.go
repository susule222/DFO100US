package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/storage"
)

const (
	pixelWorldManagerSlot    = 0x95b5108 // original 0x14046660D
	pixelSelfPointer         = 0x118     // original 0x140466690
	pixelSelfVTable          = 0x6584260 // original 0x14047B323
	pixelSelfHPMax           = 0xb4c
	pixelMonsterVecFirst     = 0x130     // std::vector<CPixelMonster*>::_Myfirst (0x14045F9FA)
	pixelMonsterVecLast      = 0x138     // std::vector<CPixelMonster*>::_Mylast (0x14045FA01)
	pixelMonsterVTable       = 0x6584810 // original 0x140481083
	pixelMonsterType         = 5         // original 0x140476DF3
	pixelActorTemplateOffset = 0x68      // original 0x140476E0E
	pixelMapObjVecFirst      = 0x190     // std::vector<CPixelMapObject>::_Myfirst (0x140462DDC)
	pixelMapObjVecLast       = 0x198     // std::vector<CPixelMapObject>::_Mylast (0x140462DD5)
	pixelMapObjStride        = 0xa0      // original 0x140462DE9
	pixelMapObjVTable        = 0x6581468 // original 0x14047AC06
	pixelMapObjType          = 7
	pixelMapObjFlagOffset    = 0x98
	pixelNativeMaxMonsters   = 256
	pixelNativeMaxMapObjects = 256
)

type pixelNativeSelf struct {
	actor   uintptr
	X, Y    int32
	HP, Max uint32
}

type pixelNativeMonster struct {
	actor    uintptr
	Template uint32
	X, Y     int32
	HP, Max  uint32
}

type pixelNativeMapObject struct {
	Template uint32
	X, Y     int32
	Active   uint32
}

type pixelNativeScene struct {
	Self       pixelNativeSelf
	Monsters   []pixelNativeMonster
	MapObjects []pixelNativeMapObject
}

type pixelLocalReader func() (pixelNativeSelf, error)
type pixelLocalSceneReader func() (pixelNativeScene, error)

type pixelNativeEnemyEvent struct {
	Change   string
	Template uint32
	X, Y     int32
	HP, Max  uint32
}

type pixelNativeEnemyKO struct {
	Spawn            int
	Key              string
	Started          time.Time
	KOAt             time.Time
	MaterialObserved bool
}

type pixelNativeMonsterTrack struct {
	template         uint32
	x, y             int32
	lastHP, maxHP    uint32
	startedAt        time.Time
	seenAt           time.Time
	hitSeen          bool
	koAt             time.Time
	consumed         bool
	materialObserved bool
}

// Read only the evidenced V224 fields. Re-read both pointers after copying
// the values so a concurrent local scene/actor replacement invalidates the
// sample. The result is not proof of what attacked this actor or of any loot.
func readPixelNativeSelf(base uintptr, read func(uintptr, []byte) bool) (pixelNativeSelf, error) {
	if base == 0 || read == nil || base+pixelWorldManagerSlot <= base {
		return pixelNativeSelf{}, fmt.Errorf("missing Pixel native image")
	}
	getPointer := func(addr uintptr) uintptr {
		var raw [8]byte
		if !read(addr, raw[:]) {
			return 0
		}
		return uintptr(binary.LittleEndian.Uint64(raw[:]))
	}
	mgr := getPointer(base + pixelWorldManagerSlot)
	if mgr == 0 || mgr+pixelSelfPointer <= mgr {
		return pixelNativeSelf{}, fmt.Errorf("no Pixel native scene")
	}
	actor := getPointer(mgr + pixelSelfPointer)
	var body [0x90]byte
	var maxhp [4]byte
	if actor == 0 || actor+pixelSelfHPMax <= actor || !read(actor, body[:]) ||
		uintptr(binary.LittleEndian.Uint64(body[:8])) != base+pixelSelfVTable ||
		binary.LittleEndian.Uint32(body[0x10:]) != 4 || !read(actor+pixelSelfHPMax, maxhp[:]) ||
		getPointer(base+pixelWorldManagerSlot) != mgr || getPointer(mgr+pixelSelfPointer) != actor {
		return pixelNativeSelf{}, fmt.Errorf("no stable native Pixel player actor")
	}
	s := pixelNativeSelf{actor: actor, X: int32(binary.LittleEndian.Uint32(body[0x30:])),
		Y: int32(binary.LittleEndian.Uint32(body[0x34:])), HP: binary.LittleEndian.Uint32(body[0x8c:]),
		Max: binary.LittleEndian.Uint32(maxhp[:])}
	if s.X < -20000 || s.X > 30000 || s.Y < -20000 || s.Y > 30000 || s.Max == 0 || s.Max > 1000000 || s.HP > s.Max {
		return pixelNativeSelf{}, fmt.Errorf("implausible native Pixel player fields")
	}
	return s, nil
}

func readPixelNativeScene(base uintptr, read func(uintptr, []byte) bool) (pixelNativeScene, error) {
	self, err := readPixelNativeSelf(base, read)
	if err != nil {
		return pixelNativeScene{}, err
	}
	getPointer := func(addr uintptr) uintptr {
		var raw [8]byte
		if !read(addr, raw[:]) {
			return 0
		}
		return uintptr(binary.LittleEndian.Uint64(raw[:]))
	}
	mgr := getPointer(base + pixelWorldManagerSlot)
	if mgr == 0 || mgr+pixelMapObjVecLast <= mgr {
		return pixelNativeScene{}, fmt.Errorf("no stable Pixel native manager")
	}
	mFirst, mLast := getPointer(mgr+pixelMonsterVecFirst), getPointer(mgr+pixelMonsterVecLast)
	var monsters []pixelNativeMonster
	if mFirst != 0 && mLast >= mFirst {
		span := mLast - mFirst
		if span%8 != 0 || span/8 > pixelNativeMaxMonsters {
			return pixelNativeScene{}, fmt.Errorf("implausible native Pixel monster vector")
		}
		if count := int(span / 8); count > 0 {
			ptrs := make([]byte, count*8)
			if !read(mFirst, ptrs) {
				return pixelNativeScene{}, fmt.Errorf("unreadable native Pixel monster vector")
			}
			monsters = make([]pixelNativeMonster, 0, count)
			var body [0x90]byte
			var maxhp [4]byte
			for i := 0; i < count; i++ {
				actor := uintptr(binary.LittleEndian.Uint64(ptrs[i*8:]))
				if actor == 0 || actor+pixelSelfHPMax <= actor || !read(actor, body[:]) ||
					uintptr(binary.LittleEndian.Uint64(body[:8])) != base+pixelMonsterVTable ||
					binary.LittleEndian.Uint32(body[0x10:]) != pixelMonsterType ||
					!read(actor+pixelSelfHPMax, maxhp[:]) {
					continue
				}
				m := pixelNativeMonster{
					actor:    actor,
					Template: binary.LittleEndian.Uint32(body[pixelActorTemplateOffset:]),
					X:        int32(binary.LittleEndian.Uint32(body[0x30:])),
					Y:        int32(binary.LittleEndian.Uint32(body[0x34:])),
					HP:       binary.LittleEndian.Uint32(body[0x8c:]),
					Max:      binary.LittleEndian.Uint32(maxhp[:]),
				}
				if m.Template == 0 || m.X < -20000 || m.X > 30000 || m.Y < -20000 || m.Y > 30000 ||
					m.Max == 0 || m.Max > 1000000 || m.HP > m.Max {
					continue
				}
				monsters = append(monsters, m)
			}
		}
	} else if mFirst != 0 || mLast != 0 {
		return pixelNativeScene{}, fmt.Errorf("invalid native Pixel monster vector bounds")
	}

	oFirst, oLast := getPointer(mgr+pixelMapObjVecFirst), getPointer(mgr+pixelMapObjVecLast)
	var mapObjs []pixelNativeMapObject
	if oFirst != 0 && oLast >= oFirst {
		span := oLast - oFirst
		if span%pixelMapObjStride != 0 || span/pixelMapObjStride > pixelNativeMaxMapObjects {
			return pixelNativeScene{}, fmt.Errorf("implausible native Pixel map object vector")
		}
		if count := int(span / pixelMapObjStride); count > 0 {
			rawObjs := make([]byte, count*pixelMapObjStride)
			if !read(oFirst, rawObjs) {
				return pixelNativeScene{}, fmt.Errorf("unreadable native Pixel map object vector")
			}
			mapObjs = make([]pixelNativeMapObject, 0, count)
			for i := 0; i < count; i++ {
				slot := rawObjs[i*pixelMapObjStride : (i+1)*pixelMapObjStride]
				if uintptr(binary.LittleEndian.Uint64(slot[:8])) != base+pixelMapObjVTable ||
					binary.LittleEndian.Uint32(slot[0x10:]) != pixelMapObjType {
					continue
				}
				tpl := binary.LittleEndian.Uint32(slot[pixelActorTemplateOffset:])
				x := int32(binary.LittleEndian.Uint32(slot[0x30:]))
				y := int32(binary.LittleEndian.Uint32(slot[0x34:]))
				if tpl == 0 || x < -20000 || x > 30000 || y < -20000 || y > 30000 {
					continue
				}
				mapObjs = append(mapObjs, pixelNativeMapObject{
					Template: tpl,
					X:        x,
					Y:        y,
					Active:   binary.LittleEndian.Uint32(slot[pixelMapObjFlagOffset:]),
				})
			}
		}
	} else if oFirst != 0 || oLast != 0 {
		return pixelNativeScene{}, fmt.Errorf("invalid native Pixel map object vector bounds")
	}

	if getPointer(base+pixelWorldManagerSlot) != mgr || getPointer(mgr+pixelSelfPointer) != self.actor ||
		getPointer(mgr+pixelMonsterVecFirst) != mFirst || getPointer(mgr+pixelMonsterVecLast) != mLast ||
		getPointer(mgr+pixelMapObjVecFirst) != oFirst || getPointer(mgr+pixelMapObjVecLast) != oLast {
		return pixelNativeScene{}, fmt.Errorf("native Pixel scene changed during sampling")
	}
	return pixelNativeScene{Self: self, Monsters: monsters, MapObjects: mapObjs}, nil
}

type pixelNativeSelfTap struct {
	who       storage.PixelFatigueOwner
	day       string
	cancel    context.CancelFunc
	done      chan struct{}
	read      pixelLocalReader
	readScene pixelLocalSceneReader

	mu         sync.Mutex
	last       pixelNativeSelf
	at         time.Time
	downAt     time.Time
	monsters   map[uintptr]*pixelNativeMonsterTrack
	mapObjects map[uint32]uint32
}

func (t *pixelNativeSelfTap) observe(s pixelNativeSelf, at time.Time) (string, pixelNativeSelf) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.observeLocked(s, at)
}

func (t *pixelNativeSelfTap) observeLocked(s pixelNativeSelf, at time.Time) (string, pixelNativeSelf) {
	previous := t.last
	if at.Before(t.at) {
		return "", previous
	}
	age := at.Sub(t.at)
	fresh := previous.actor != 0 && previous.actor == s.actor && age >= 0 && age <= 2*time.Second
	t.last, t.at = s, at
	if !fresh || s.actor == 0 {
		t.downAt = time.Time{}
		if s.actor == 0 {
			t.monsters = nil
			t.mapObjects = nil
			return "", previous
		}
		return "native_actor_seen", previous
	}
	if s.HP > 0 {
		t.downAt = time.Time{}
	} else if previous.HP > 0 {
		t.downAt = at
	}
	if s.HP < previous.HP {
		return "hp_decreased", previous
	}
	if s.X != previous.X || s.Y != previous.Y {
		return "position_changed", previous
	}
	return "", previous
}

func (t *pixelNativeSelfTap) observeScene(scene pixelNativeScene, at time.Time) (string, []pixelNativeEnemyEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	selfChange, _ := t.observeLocked(scene.Self, at)
	if scene.Self.actor == 0 || at.Before(t.at) {
		return selfChange, nil
	}
	if t.monsters == nil {
		t.monsters = make(map[uintptr]*pixelNativeMonsterTrack, len(scene.Monsters))
	}
	if t.mapObjects == nil {
		t.mapObjects = make(map[uint32]uint32, len(scene.MapObjects))
	}
	activatedObj := false
	for _, obj := range scene.MapObjects {
		prev, existed := t.mapObjects[obj.Template]
		if (!existed && obj.Active != 0) || (existed && prev == 0 && obj.Active != 0) {
			activatedObj = true
		}
		t.mapObjects[obj.Template] = obj.Active
	}
	var events []pixelNativeEnemyEvent
	seenNow := make(map[uintptr]bool, len(scene.Monsters))
	for _, m := range scene.Monsters {
		seenNow[m.actor] = true
		tr := t.monsters[m.actor]
		if tr == nil || tr.template != m.Template || tr.maxHP != m.Max || at.Sub(tr.seenAt) > 2*time.Second {
			// Fresh actor observation: do not credit an already-dead monster without seeing HP > 0 first.
			t.monsters[m.actor] = &pixelNativeMonsterTrack{
				template:  m.Template,
				x:         m.X,
				y:         m.Y,
				lastHP:    m.HP,
				maxHP:     m.Max,
				startedAt: at,
				seenAt:    at,
			}
			continue
		}
		prevHP := tr.lastHP
		tr.x, tr.y, tr.lastHP, tr.seenAt = m.X, m.Y, m.HP, at
		if m.HP > 0 && prevHP == 0 {
			// Monster respawned in the same object slot.
			tr.startedAt = at
			tr.hitSeen = false
			tr.koAt = time.Time{}
			tr.consumed = false
			tr.materialObserved = false
			continue
		}
		if m.HP < prevHP {
			tr.hitSeen = true
			if m.HP == 0 && prevHP > 0 && scene.Self.HP > 0 {
				tr.koAt = at
				if activatedObj {
					tr.materialObserved = true
				}
				events = append(events, pixelNativeEnemyEvent{
					Change: "enemy_ko", Template: m.Template, X: m.X, Y: m.Y, HP: m.HP, Max: m.Max,
				})
			} else {
				events = append(events, pixelNativeEnemyEvent{
					Change: "enemy_hp_decreased", Template: m.Template, X: m.X, Y: m.Y, HP: m.HP, Max: m.Max,
				})
			}
		} else if activatedObj && !tr.koAt.IsZero() && !tr.consumed && at.Sub(tr.koAt) <= time.Second {
			tr.materialObserved = true
		}
	}
	for actor, tr := range t.monsters {
		if !seenNow[actor] && at.Sub(tr.seenAt) > 5*time.Second {
			delete(t.monsters, actor)
		}
	}
	return selfChange, events
}

func (t *pixelNativeSelfTap) recentKO(who storage.PixelFatigueOwner, day string, now time.Time) bool {
	if t == nil || t.who != who || t.day != day {
		return false
	}
	select {
	case <-t.done:
		return false
	default:
	}
	if t.readScene != nil {
		scene, err := t.readScene()
		if err != nil {
			t.observe(pixelNativeSelf{}, now)
			return false
		}
		t.observeScene(scene, now)
	} else if t.read != nil {
		s, err := t.read()
		if err != nil {
			t.observe(pixelNativeSelf{}, now)
			return false
		}
		t.observe(s, now)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.last.actor != 0 && t.last.HP == 0 && !t.downAt.IsZero() &&
		!now.Before(t.downAt) && now.Sub(t.downAt) <= 3*time.Second && now.Sub(t.at) >= 0 && now.Sub(t.at) <= time.Second
}

func nearestPixelSpawn(roster catalog.PixelEncounterCatalog, template uint32, x, y int32) (int, bool) {
	best := -1
	var bestDist int64
	for i, s := range roster.Spawns {
		if s.Monster != template {
			continue
		}
		dx := int64(s.X) - int64(x)
		if dx < 0 {
			dx = -dx
		}
		dy := int64(s.Y) - int64(y)
		if dy < 0 {
			dy = -dy
		}
		dist := dx + dy
		if best < 0 || dist < bestDist {
			best, bestDist = i, dist
		}
	}
	return best, best >= 0
}

func (t *pixelNativeSelfTap) claimRecentEnemyKO(who storage.PixelFatigueOwner, day string, template uint32,
	roster catalog.PixelEncounterCatalog, now time.Time,
) (pixelNativeEnemyKO, func(), bool) {
	if t == nil || t.who != who || t.day != day || template == 0 {
		return pixelNativeEnemyKO{}, nil, false
	}
	mob, ok := roster.Monsters[template]
	if !ok || mob.InitialHP() == 0 {
		return pixelNativeEnemyKO{}, nil, false
	}
	select {
	case <-t.done:
		return pixelNativeEnemyKO{}, nil, false
	default:
	}
	if t.readScene != nil {
		scene, err := t.readScene()
		if err != nil {
			t.observe(pixelNativeSelf{}, now)
			return pixelNativeEnemyKO{}, nil, false
		}
		t.observeScene(scene, now)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.last.actor == 0 || t.last.HP == 0 || now.Sub(t.at) < 0 || now.Sub(t.at) > time.Second {
		return pixelNativeEnemyKO{}, nil, false
	}
	var bestActor uintptr
	var bestTrack *pixelNativeMonsterTrack
	for actor, tr := range t.monsters {
		if tr.consumed || tr.template != template || tr.maxHP != mob.InitialHP() || tr.koAt.IsZero() ||
			now.Before(tr.koAt) || now.Sub(tr.koAt) > 3*time.Second || tr.startedAt.After(tr.koAt) {
			continue
		}
		if bestTrack == nil || tr.koAt.After(bestTrack.koAt) {
			bestActor, bestTrack = actor, tr
		}
	}
	if bestTrack == nil {
		return pixelNativeEnemyKO{}, nil, false
	}
	spawn, found := nearestPixelSpawn(roster, template, bestTrack.x, bestTrack.y)
	if !found {
		return pixelNativeEnemyKO{}, nil, false
	}
	raw := []byte("pixel-native-ko-v1/")
	raw = binary.LittleEndian.AppendUint64(raw, uint64(who.Role))
	raw = binary.LittleEndian.AppendUint64(raw, uint64(bestActor))
	raw = binary.LittleEndian.AppendUint32(raw, template)
	raw = binary.LittleEndian.AppendUint32(raw, uint32(spawn))
	raw = binary.LittleEndian.AppendUint64(raw, uint64(bestTrack.koAt.UnixNano()))
	sum := sha256.Sum256(raw)
	koAt := bestTrack.koAt
	ko := pixelNativeEnemyKO{
		Spawn:            spawn,
		Key:              fmt.Sprintf("%x", sum[:16]),
		Started:          bestTrack.startedAt,
		KOAt:             koAt,
		MaterialObserved: bestTrack.materialObserved,
	}
	mark := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if cur := t.monsters[bestActor]; cur != nil && cur.koAt.Equal(koAt) {
			cur.consumed = true
		}
	}
	return ko, mark, true
}

func (w *worldSession) stopPixelNativeSelfTap() {
	if w.pixelNativeSelfTap != nil {
		t := w.pixelNativeSelfTap
		w.pixelNativeSelfTap = nil
		if t.cancel != nil {
			t.cancel()
			if t.done != nil {
				<-t.done
			}
		}
	}
}

// Only called after the natively requested opening refresh was written by
// the actual socket dispatcher. The reader is pinned to the same client
// process and can neither grant rewards nor write its memory.
func (w *worldSession) startPixelNativeSelfTap(read pixelLocalReader, now time.Time, emit func(map[string]any)) {
	if read == nil || emit == nil {
		return
	}
	w.startPixelNativeSceneTap(func() (pixelNativeScene, error) {
		s, err := read()
		if err != nil {
			return pixelNativeScene{}, err
		}
		return pixelNativeScene{Self: s}, nil
	}, now, emit)
}

func (w *worldSession) startPixelNativeSceneTap(read pixelLocalSceneReader, now time.Time, emit func(map[string]any)) {
	if read == nil || emit == nil {
		return
	}
	who, ok := w.pixelTrialScope(now)
	day := w.pixelTrialDay(now)
	if !ok || w.pixelOpenedDay != day {
		return
	}
	if t := w.pixelNativeSelfTap; t != nil && t.who == who && t.day == day {
		select {
		case <-t.done:
		default:
			return
		}
	}
	w.stopPixelNativeSelfTap()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	t := &pixelNativeSelfTap{who: who, day: day, readScene: read, cancel: cancel, done: make(chan struct{})}
	w.pixelNativeSelfTap = t
	go func() {
		defer close(t.done)
		tick := time.NewTicker(150 * time.Millisecond)
		defer tick.Stop()
		for emitted := 0; ; {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				scene, err := read()
				if err != nil {
					t.observe(pixelNativeSelf{}, now)
					continue
				}
				kind, enemyEvents := t.observeScene(scene, now)
				if kind != "" && emitted < 256 {
					emitted++
					emit(map[string]any{"kind": "event_617_native_self_observed", "change": kind, "x": scene.Self.X, "y": scene.Self.Y,
						"hp": scene.Self.HP, "max_hp": scene.Self.Max, "evidence": "local_pinned_v224_scene"})
				}
				for _, ev := range enemyEvents {
					if emitted >= 256 {
						break
					}
					emitted++
					emit(map[string]any{"kind": "event_617_native_enemy_observed", "change": ev.Change, "template": ev.Template,
						"x": ev.X, "y": ev.Y, "hp": ev.HP, "max_hp": ev.Max, "evidence": "local_pinned_v224_scene"})
				}
			}
		}
	}()
}
