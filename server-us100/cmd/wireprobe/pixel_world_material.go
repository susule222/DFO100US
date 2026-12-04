package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/storage"
)

func loadPixelWorldMaterial(path, client, source string) (catalog.PixelGoblinMaterial, error) {
	var empty catalog.PixelGoblinMaterial
	f, err := os.Open(path)
	if err != nil {
		return empty, err
	}
	defer f.Close()
	const limit = 1 << 20
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return empty, fmt.Errorf("invalid 617 material proof size")
	}
	var proof struct {
		Client  string               `json:"client_sha256"`
		Source  string               `json:"source_sha256"`
		Monster catalog.ScriptRecord `json:"monster"`
		Index   catalog.ScriptRecord `json:"index"`
		Item    catalog.ScriptRecord `json:"item"`
	}
	d := json.NewDecoder(io.LimitReader(f, limit+1))
	d.DisallowUnknownFields()
	if err := d.Decode(&proof); err != nil {
		return empty, fmt.Errorf("invalid 617 material proof: %w", err)
	}
	if d.Decode(new(any)) != io.EOF || len(client) != 64 || len(source) != 64 ||
		proof.Client != client || proof.Source != source {
		return empty, fmt.Errorf("617 material proof does not match the paired client/source")
	}
	return catalog.ParsePixelGoblinMaterial(proof.Monster, proof.Index, proof.Item)
}

// pixelWorldMaterialObserved is an isolated trusted scene input, not a new
// packet. Stock CMD681 cannot call this or provide item, amount or timing.
// There is no guessed roll or ground-pickup protocol in this bridge.
func (w *worldSession) pixelWorldMaterialObserved(key [16]byte, item, amount uint16, at time.Time) error {
	who, ok := w.pixelTrialScope(at)
	if !ok || w.pixelWorldFight == nil || w.pixelOpenedDay != w.pixelTrialDay(at) ||
		w.pixelWorldFight.store != w.characters.Store {
		return fmt.Errorf("617 material has no current local scene")
	}
	return w.pixelWorldFight.observeGoblinMaterial(who, key, w.pixelOpenedDay, item, amount, at)
}

func (r *pixelEncounterReplay) observeGoblinMaterial(who storage.PixelFatigueOwner, key [16]byte, day string,
	item, amount uint16, at time.Time,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := &r.active
	id, quantity, _, paired := r.view.material.Stack()
	_, _, _, starter := r.starter.Parameters()
	if !r.durable || !starter || !paired || item != id || amount != quantity || who != r.view.who ||
		a.key != key || a.day == "" || a.day != day || a.committed || a.hp != 0 || at.Before(a.last) ||
		!a.materialAt.IsZero() || r.roster.Spawns[a.spawn].Monster != catalog.PixelGoblinTemplate {
		return fmt.Errorf("617 material has no matching authorized starter KO")
	}
	a.materialAt = at
	return nil
}
