package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

type wisdomArcadeRuntime struct {
	terminal catalog.WisdomTerminalSpec
	arcade   catalog.WisdomArcadeSpec
}

func loadWisdomArcadeProof(path, client string, entry *wisdomEntryRuntime) (*wisdomArcadeRuntime, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 4 << 20
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("invalid 4165 arcade evidence size")
	}
	var proof struct {
		Client string                 `json:"client_sha256"`
		Source string                 `json:"source_sha256"`
		Pillar catalog.ScriptRecord   `json:"pillar"`
		Dummy  catalog.ScriptRecord   `json:"dummy"`
		Groups catalog.ScriptRecord   `json:"groups"`
		Index  catalog.ScriptRecord   `json:"index"`
		Gates  []catalog.ScriptRecord `json:"gates"`
	}
	d := json.NewDecoder(io.LimitReader(f, limit+1))
	d.DisallowUnknownFields()
	if err := d.Decode(&proof); err != nil {
		return nil, fmt.Errorf("invalid 4165 arcade evidence: %w", err)
	}
	if d.Decode(new(any)) != io.EOF || entry == nil || len(client) != 64 ||
		proof.Client != client || proof.Source != entry.spec.Source() || len(proof.Gates) != 3 {
		return nil, fmt.Errorf("4165 arcade proof does not match the paired client/source")
	}
	terminal, err := catalog.ParseHistoricalWisdomTerminal(entry.spec, entry.catalog, proof.Pillar, proof.Dummy, proof.Groups)
	if err != nil {
		return nil, err
	}
	arcade, err := catalog.ParseHistoricalWisdomArcade(terminal, entry.catalog, proof.Index, [3]catalog.ScriptRecord(proof.Gates))
	if err != nil {
		return nil, err
	}
	return &wisdomArcadeRuntime{terminal: terminal, arcade: arcade}, nil
}

type wisdomWorldArcade struct {
	store *storage.Store
	room  *dungeon.Session
	scope events.WisdomTerminalScope
	actor uint16
	scene *events.WisdomTerminalReplay
}

// stageWisdomSourceArcade binds the trusted room observer to the actual
// paid room and the fixed actors that went out in NOTI29. The caller still
// needs a trusted producer for gate crossings, damage and script events.
// No network request reaches this function or chooses a dynamic group.
func (w *worldSession) stageWisdomSourceArcade(ctx context.Context, pillar events.WisdomTerminalActor,
	waves [3]events.WisdomTerminalWave,
) (*events.WisdomTerminalReplay, error) {
	if !w.nativeWisdomEntryRun() || !w.legacyBatchPreview || w.wisdom.arcade == nil ||
		w.characters == nil || w.characters.Store == nil || w.role.WireID == 0 || w.role.WireID == 65535 ||
		w.role.AccountID != w.account || w.wisdomTerminalArcade != nil {
		return nil, fmt.Errorf("no eligible paid 4165 arcade scene")
	}
	room := w.activeDungeon
	scope, err := wisdomTerminalRoomScope(room, w.role)
	if err != nil {
		return nil, err
	}
	if err := w.characters.Store.CheckWisdomReplayPaidRun(ctx, w.wisdom.entry.spec, scope); err != nil {
		return nil, err
	}
	if pillar.Instance == w.role.WireID {
		return nil, fmt.Errorf("4165 pillar overlaps the player")
	}
	fixed := make([]events.WisdomTerminalActor, len(room.Monsters))
	for i, m := range room.Monsters {
		if m.SourceIndex != uint32(i) || m.NonCombat || m.Entity == w.role.WireID || room.Dead[m.Entity] {
			return nil, fmt.Errorf("4165 fixed room roster differs from the published source order")
		}
		fixed[i] = events.WisdomTerminalActor{Instance: m.Entity, Template: m.Template}
	}
	for _, wave := range waves {
		for _, a := range wave.Actors {
			if a.Instance == w.role.WireID {
				return nil, fmt.Errorf("4165 wave actor overlaps the player")
			}
		}
	}
	rt := w.wisdom.arcade
	scene, err := events.OpenWisdomOrderedTerminalReplay(rt.terminal, rt.arcade, scope, pillar, fixed, waves)
	if err != nil {
		return nil, err
	}
	w.wisdomTerminalArcade = &wisdomWorldArcade{w.characters.Store, room, scope, w.role.WireID, scene}
	return scene, nil
}

func (w *worldSession) ownedWisdomArcade() *wisdomWorldArcade {
	if !w.nativeWisdomEntryRun() || !w.legacyBatchPreview || w.wisdom.arcade == nil || w.characters == nil ||
		w.wisdomTerminalArcade == nil || w.account != w.role.AccountID {
		return nil
	}
	s := w.wisdomTerminalArcade
	scope, err := wisdomTerminalRoomScope(w.activeDungeon, w.role)
	if err != nil || s.store != w.characters.Store || s.room != w.activeDungeon || s.scope != scope || s.actor != w.role.WireID {
		return nil
	}
	return s
}

// The only CMD39 branch enabled for this isolated room is a no-item
// confirmation of a fixed actor the bound scene has already witnessed.
// It never credits a kill, adds XP, or transitions to a terminal result.
func (w *worldSession) confirmWisdomFixedDeath(body []byte) ([]outboundPacket, error) {
	s := w.ownedWisdomArcade()
	r, err := protocol.DecodeMonsterDeath(body)
	if s == nil || err != nil || r.Entity == 0 || r.Entity >= 65535 || r.Killer != s.actor {
		return nil, fmt.Errorf("Wisdom death has no trusted fixed actor witness")
	}
	id := uint16(r.Entity)
	witnessed := false
	for _, actor := range s.room.Monsters {
		if actor.Entity == id && !actor.NonCombat && s.scene.WitnessedFixedDeath(s.scope,
			events.WisdomTerminalActor{Instance: id, Template: actor.Template}) {
			witnessed = true
			break
		}
	}
	if !witnessed {
		return nil, fmt.Errorf("Wisdom death has no trusted fixed actor witness")
	}
	out := []outboundPacket{{"monster_death_ack", 1, 39, []byte{1}}}
	if !w.deathSent[id] {
		out = append(out, outboundPacket{"monster_death_confirmed", 0, 38, protocol.MonsterDeathConfirmed(id)})
	}
	return out, nil
}
