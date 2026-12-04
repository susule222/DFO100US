package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

// pixelEncounterReplay is a one-scene isolated authority for the native
// result report. The wire can only confirm a result already tracked by this
// scene. It cannot stage a spawn, supply damage or mint a KO receipt.
type pixelEncounterReplay struct {
	mu       sync.Mutex
	view     pixelActivityReplay
	roster   catalog.PixelEncounterCatalog
	store    *storage.Store
	active   pixelEncounterRound
	respawns map[int]time.Time
	starter  catalog.PixelStarterCombat
	duel     pixelSourceDuel
	durable  bool // verified world scene only; older fixture replays are unchanged
	koHold   time.Duration
}

type pixelEncounterRound struct {
	key           [16]byte
	spawn         int
	day           string
	hp, sequence  uint32
	started, last time.Time
	materialAt    time.Time
	committed     bool
}

func newPixelEncounterReplay(store *storage.Store, view pixelActivityReplay, roster catalog.PixelEncounterCatalog) (*pixelEncounterReplay, error) {
	if store == nil || view.who.Role <= 0 || !view.base.OpenRefreshEnabled() ||
		len(roster.Monsters) != 26 || len(roster.Spawns) != 191 {
		return nil, fmt.Errorf("unverified Pixel encounter context")
	}
	for _, s := range roster.Spawns {
		m, ok := roster.Monsters[s.Monster]
		if !ok || m.ID != s.Monster || m.InitialHP() == 0 || m.EXP == 0 || m.RespawnMS == 0 {
			return nil, fmt.Errorf("unverified Pixel spawn definition")
		}
	}
	return &pixelEncounterReplay{view: view, store: store,
		roster:   catalog.PixelEncounterCatalog{Monsters: maps.Clone(roster.Monsters), Spawns: slices.Clone(roster.Spawns)},
		respawns: map[int]time.Time{},
	}, nil
}

// stage is called only by the trusted scene runner, not by CMD681.
// The isolated dispatcher consumes its result but never supplies contact,
// coordinates or a KO.
func (r *pixelEncounterReplay) stage(ctx context.Context, owner storage.PixelFatigueOwner, day string, spawn int, now time.Time) ([16]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var id [16]byte
	recovered := r.durable && r.koHold > 0 && !r.duel.koAt.IsZero() && !now.Before(r.duel.koAt.Add(r.koHold))
	if owner != r.view.who || spawn < 0 || spawn >= len(r.roster.Spawns) || now.IsZero() ||
		now.Before(r.respawns[spawn]) || now.Before(r.active.last) ||
		(r.active.day != "" && (!r.active.committed && !recovered || day < r.active.day)) {
		return id, fmt.Errorf("Pixel scene is not ready for this spawn")
	}
	if r.durable && r.koHold > 0 {
		if err := r.store.CheckPixelWorldKO(ctx, owner, "", now); err != nil {
			return id, err
		}
	}
	view, err := r.store.ReadPixelCandidateView(ctx, owner, day, r.view.fatigue)
	if err != nil {
		return id, err
	}
	if uint32(view.Fatigue.Left) < r.view.fatigue.Fatigue[0] {
		return id, fmt.Errorf("not enough Pixel fatigue to stage a new scene")
	}
	if r.durable {
		if err := r.store.CheckPixelWorldSpawn(ctx, owner, spawn, now); err != nil {
			return id, err
		}
	}
	mob := r.roster.Monsters[r.roster.Spawns[spawn].Monster]
	var duel pixelSourceDuel
	if stats, _, _, equipped := r.starter.Parameters(); equipped {
		lv, _, err := view.Fatigue.LevelProgress(r.view.fatigue)
		if err != nil || lv != 1 || (view.HasWeapon && view.Weapon != 1001) ||
			mob.ID != 9 || mob.Status != [4]uint32{124, 50, 1040, 500} || mob.AttackMS != 1000 ||
			mob.MeleeRange != [2]uint32{150, 150} {
			return id, fmt.Errorf("outside the proven source starter duel")
		}
		duel = pixelSourceDuel{playerHP: stats.MaxHP, nextEnemy: now.Add(time.Duration(mob.AttackMS) * time.Millisecond)}
	}
	if _, err := rand.Read(id[:]); err != nil {
		return [16]byte{}, err
	}
	r.active = pixelEncounterRound{key: id, spawn: spawn, day: day, hp: mob.InitialHP(), started: now, last: now}
	r.duel = duel
	return id, nil
}

func (r *pixelEncounterReplay) confirmPlayerKO(ctx context.Context, owner storage.PixelFatigueOwner, day string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := &r.active
	if !r.durable || r.koHold == 0 || owner != r.view.who || day != a.day || a.committed ||
		r.duel.playerHP != 0 || r.duel.koAt.IsZero() || now.Before(r.duel.koAt) || a.hp == 0 {
		return fmt.Errorf("617 knockout was not witnessed by this scene")
	}
	return r.store.CheckPixelWorldKO(ctx, owner, hex.EncodeToString(a.key[:]), now)
}

// noteServerHit receives a local scene result after the caller computed the
// hit. This does not implement the stock hit formula, accept a competing
// client HP value, or act as a network endpoint.
func (r *pixelEncounterReplay) noteServerHit(key [16]byte, sequence, damage uint32, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, _, _, armed := r.starter.Parameters(); armed {
		return fmt.Errorf("resolved fixture damage cannot enter a source starter duel")
	}
	return r.applyHit(key, sequence, damage, now)
}

func (r *pixelEncounterReplay) applyHit(key [16]byte, sequence, damage uint32, now time.Time) error {
	a := &r.active
	if key != a.key || a.day == "" || a.committed || a.hp == 0 || damage == 0 ||
		sequence == 0 || sequence != a.sequence+1 || now.Before(a.last) {
		return fmt.Errorf("stale or invalid Pixel scene damage event")
	}
	a.hp -= min(a.hp, damage)
	a.sequence, a.last = sequence, now
	return nil
}

func (r *pixelEncounterReplay) report(ctx context.Context, owner storage.PixelFatigueOwner, day string,
	now time.Time, cmd uint16, body []byte,
) ([]outboundPacket, bool, error) {
	monster, err := protocol.DecodePixelMonsterReport(cmd, body)
	if err != nil {
		return nil, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	a := &r.active
	if owner != r.view.who || a.day == "" || day != a.day || now.Before(a.last) ||
		now.Before(a.materialAt) || a.hp != 0 ||
		r.roster.Spawns[a.spawn].Monster != monster {
		return nil, false, fmt.Errorf("Pixel result has no matching authorized scene KO")
	}
	var status outboundPacket
	prepare := func(next storage.PixelCandidateView, _ bool) error {
		var err error
		status, err = r.view.project(next, now)
		return err
	}
	var changed bool
	if r.durable && !a.materialAt.IsZero() {
		_, changed, err = r.store.PreparePixelWorldMaterialEncounter(ctx, owner, day, r.view.fatigue, r.roster, a.spawn,
			hex.EncodeToString(a.key[:]), a.started, a.last, now, r.view.material, prepare)
	} else if r.durable {
		_, changed, err = r.store.PreparePixelWorldEncounter(ctx, owner, day, r.view.fatigue, r.roster, a.spawn, hex.EncodeToString(a.key[:]),
			a.started, a.last, now, prepare)
	} else {
		_, changed, err = r.store.PreparePixelEncounter(ctx, owner, day, r.view.fatigue, r.roster, a.spawn, hex.EncodeToString(a.key[:]), prepare)
	}
	if err != nil {
		return nil, false, err
	}
	if !a.committed {
		a.committed = true
		r.respawns[a.spawn] = a.last.Add(time.Duration(r.roster.Monsters[monster].RespawnMS) * time.Millisecond)
	}
	return []outboundPacket{status, {"event_617_candidate_monster_report_ack", 1, cmd, protocol.PixelMonsterReportACK()}}, changed, nil
}
