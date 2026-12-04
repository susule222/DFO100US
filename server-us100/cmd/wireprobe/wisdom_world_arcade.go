package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

type wisdomArcadeRuntime struct {
	terminal catalog.WisdomTerminalSpec
	arcade   catalog.WisdomArcadeSpec
	fragment *catalog.WisdomFragmentSpec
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
	rt := &wisdomArcadeRuntime{terminal: terminal, arcade: arcade}
	if frag, ok := tryLoadSiblingWisdomFragment(filepath.Dir(path), entry); ok {
		rt.fragment = &frag
	}
	return rt, nil
}

func tryLoadSiblingWisdomFragment(baseDir string, entry *wisdomEntryRuntime) (catalog.WisdomFragmentSpec, bool) {
	if entry == nil {
		return catalog.WisdomFragmentSpec{}, false
	}
	const wantSHA = "64539c1c09bd67d5e1aa8cccee6ff0085198224f9ba39f299b48a3cf5d540d0e"
	candidates := []string{
		filepath.Join(baseDir, "wisdom-loot-native-r32", "items", "02-10313459.stk"),
		filepath.Join(filepath.Dir(baseDir), "wisdom-loot-native-r32", "items", "02-10313459.stk"),
	}
	for _, stem := range candidates {
		raw, err := os.ReadFile(stem + ".bin")
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != wantSHA {
			continue
		}
		tok, err := os.ReadFile(stem + ".tokens.json")
		if err != nil {
			continue
		}
		rec := catalog.ScriptRecord{Path: "stackable/10313001/10313459.stk", SHA256: wantSHA}
		if json.Unmarshal(tok, &rec.Cells) != nil {
			continue
		}
		frag, err := catalog.ParseHistoricalWisdomFragment(entry.spec, entry.catalog.Dungeons[catalog.WisdomDungeonID].Script, rec)
		if err == nil {
			return frag, true
		}
	}
	return catalog.WisdomFragmentSpec{}, false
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

// stageWisdomLiveArcade binds the progressive room observer on entry into paid
// room 100000222 once the pinned local reader sees the authored pillar actor.
func (w *worldSession) stageWisdomLiveArcade(ctx context.Context, pillar events.WisdomTerminalActor) (*events.WisdomTerminalReplay, error) {
	if !w.nativeWisdomEntryRun() || !w.legacyBatchPreview || w.wisdom.arcade == nil ||
		w.characters == nil || w.characters.Store == nil || w.role.WireID == 0 || w.role.WireID == 65535 ||
		w.role.AccountID != w.account || w.wisdomTerminalArcade != nil {
		return nil, fmt.Errorf("no eligible paid 4165 live arcade scene")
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
	rt := w.wisdom.arcade
	scene, err := events.OpenWisdomLiveTerminalReplay(rt.terminal, rt.arcade, scope, pillar, fixed)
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

// CMD39 in this isolated paid room is a no-item confirmation of a fixed
// or source-group combat actor the bound scene has already witnessed.
// It never credits a kill, adds XP, or transitions to a terminal result.
func (w *worldSession) confirmWisdomCombatDeath(body []byte) ([]outboundPacket, error) {
	if w.wisdomNativeArcadeTap != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = w.wisdomNativeArcadeTap.pollNow(ctx)
		cancel()
	}
	s := w.ownedWisdomArcade()
	r, err := protocol.DecodeMonsterDeath(body)
	if s == nil || err != nil || r.Entity == 0 || r.Entity >= 65535 || r.Killer != s.actor {
		return nil, fmt.Errorf("Wisdom death has no trusted combat actor witness")
	}
	id := uint16(r.Entity)
	witnessed := false
	for _, actor := range s.room.Monsters {
		if actor.Entity == id {
			if actor.NonCombat || !s.scene.WitnessedFixedDeath(s.scope, events.WisdomTerminalActor{Instance: id, Template: actor.Template}) {
				return nil, fmt.Errorf("Wisdom fixed actor differs from the trusted death")
			}
			witnessed = true // same fixed actor sent in NOTI29
			break
		}
	}
	if !witnessed && !s.scene.WitnessedWaveDeath(s.scope, id) {
		return nil, fmt.Errorf("Wisdom death has no trusted combat actor witness")
	}
	out := []outboundPacket{{"monster_death_ack", 1, 39, []byte{1}}}
	if !w.deathSent[id] {
		out = append(out, outboundPacket{"monster_death_confirmed", 0, 38, protocol.MonsterDeathConfirmed(id)})
	}
	return out, nil
}
