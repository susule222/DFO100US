package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/storage"
)

type pixelSourceDuel struct {
	playerHP, sequence uint32
	nextEnemy          time.Time
	koAt               time.Time
}

type pixelDuelHit struct {
	Damage, PlayerHP, MonsterHP uint32
	Critical                    bool
}

func newPixelSourceDuel(store *storage.Store, view pixelActivityReplay, roster catalog.PixelEncounterCatalog,
	source catalog.PixelStarterCombat,
) (*pixelEncounterReplay, error) {
	if _, _, _, ok := source.Parameters(); !ok || !view.coldTrial || view.base.Equipment() != [4]uint16{1001} {
		return nil, fmt.Errorf("the source duel needs the authorized cold starter loadout")
	}
	r, err := newPixelEncounterReplay(store, view, roster)
	if err != nil {
		return nil, err
	}
	r.starter = source
	return r, nil
}

// starterContact is an isolated scene event, not a CMD681 request. The scene
// supplies the order, clock and authoritative player position. Range is a
// conservative precondition for the trial, not a replacement for native ANI
// motion/animation overlap. The resolver, not the caller, decides damage.
func (r *pixelEncounterReplay) starterContact(owner storage.PixelFatigueOwner, key [16]byte, sequence uint32,
	mobAttack bool, x, y uint32, at time.Time,
) (pixelDuelHit, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, d := &r.active, &r.duel
	player, scale, radius, ok := r.starter.Parameters()
	if !ok || owner != r.view.who || key != a.key || a.day == "" || a.committed || a.hp == 0 ||
		d.playerHP == 0 || sequence == 0 || sequence != d.sequence+1 || !at.After(a.last) ||
		x > 65535 || y > 65535 {
		return pixelDuelHit{}, fmt.Errorf("stale or untrusted Pixel starter contact")
	}
	spawn := r.roster.Spawns[a.spawn]
	m := r.roster.Monsters[spawn.Monster]
	mob := catalog.PixelCombatStats{Attack: m.Status[0], Defense: m.Status[1], MaxHP: m.Status[2], Critical: m.Status[3]}
	attack, defend := player, mob
	if mobAttack {
		// Grade-zero Goblin's authored melee envelope and attack interval.
		radius = m.MeleeRange
		attack, defend = mob, player
		if at.Before(d.nextEnemy) {
			return pixelDuelHit{}, fmt.Errorf("Pixel monster contact is earlier than its next attack")
		}
	}
	if max(spawn.X, x)-min(spawn.X, x) > radius[0] || max(spawn.Y, y)-min(spawn.Y, y) > radius[1] {
		return pixelDuelHit{}, fmt.Errorf("Pixel starter contact is out of range")
	}
	var rolls [4]byte
	if _, err := rand.Read(rolls[:]); err != nil {
		return pixelDuelHit{}, err
	}
	hit, crit, err := events.PixelNativeStrike(attack, defend, scale,
		binary.LittleEndian.Uint16(rolls[:])&0x7fff, binary.LittleEndian.Uint16(rolls[2:])&0x7fff)
	if err != nil {
		return pixelDuelHit{}, err
	}
	if mobAttack {
		if hit >= d.playerHP && r.durable && r.koHold > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := r.store.RecordPixelWorldKO(ctx, owner, hex.EncodeToString(a.key[:]), at)
			cancel()
			if err != nil {
				return pixelDuelHit{}, err
			}
			d.koAt = at
		}
		d.playerHP -= min(hit, d.playerHP)
		d.nextEnemy = at.Add(time.Duration(m.AttackMS) * time.Millisecond)
		a.last = at
	} else if err := r.applyHit(key, a.sequence+1, hit, at); err != nil {
		return pixelDuelHit{}, err
	}
	d.sequence = sequence
	return pixelDuelHit{Damage: hit, Critical: crit, PlayerHP: d.playerHP, MonsterHP: a.hp}, nil
}
