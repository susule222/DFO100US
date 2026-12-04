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
)

const pixelWorldArchiveFingerprint = "8dca0b45f2fdc2d25299288570a3c600295fa27afebcf05e8269d5ae7cb2795d"

func loadPixelWorldEncounter(path, client, source string) (*catalog.PixelEncounterCatalog, error) {
	read := func(path string) ([]byte, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		const limit = 1 << 20
		r, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil || len(r) > limit {
			return nil, fmt.Errorf("invalid 617 encounter evidence size")
		}
		return r, nil
	}
	raw, err := read(path)
	if err != nil {
		return nil, err
	}
	var proof struct {
		Client  string            `json:"client_sha256"`
		Source  string            `json:"source_sha256"`
		Archive string            `json:"original_archive_evidence_sha256"`
		Entries map[string]string `json:"entries"`
	}
	if err := json.Unmarshal(raw, &proof); err != nil || len(client) != 64 || len(source) != 64 ||
		proof.Client != client || proof.Source != source || proof.Archive != pixelWorldArchiveFingerprint || len(proof.Entries) != 28 {
		return nil, fmt.Errorf("617 encounter proof does not match the paired client/source")
	}
	raw, err = read(filepath.Join(filepath.Dir(path), "pixel-encounter-source.json"))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != proof.Archive {
		return nil, fmt.Errorf("617 historical encounter proof fingerprint differs")
	}
	var assets struct {
		Index, Layout catalog.ScriptRecord
		Scripts       map[string]catalog.ScriptRecord
	}
	if err := json.Unmarshal(raw, &assets); err != nil || len(assets.Scripts) != 26 ||
		proof.Entries[assets.Index.Path] != assets.Index.SHA256 || proof.Entries[assets.Layout.Path] != assets.Layout.SHA256 {
		return nil, fmt.Errorf("invalid 617 historical encounter roots")
	}
	for p, r := range assets.Scripts {
		if p != r.Path || proof.Entries[p] != r.SHA256 {
			return nil, fmt.Errorf("617 client monster proof differs for %s", p)
		}
	}
	roster, err := catalog.ParsePixelEncounterCatalog(assets.Index, assets.Layout, assets.Scripts)
	if err != nil {
		return nil, err
	}
	return &roster, nil
}

// stagePixelWorldStarter and pixelWorldContact are PRIVATE scene inputs.
// They deliberately have no wire endpoint, debug command or client-reported
// coordinates. A future authoritative mini-game driver must supply them.
// A stock client alone cannot start a trusted fight through CMD681.
func (w *worldSession) stagePixelWorldStarter(ctx context.Context, spawn int, now time.Time) ([16]byte, error) {
	var empty [16]byte
	who, ok := w.pixelTrialScope(now)
	if !ok || w.wisdom.pixelOpen.encounters == nil || !w.pixelOpenView.coldTrial || w.pixelOpenView.who != who {
		return empty, fmt.Errorf("617 encounter requires the matched world/source")
	}
	day := w.pixelTrialDay(now)
	if w.pixelOpenedDay != day {
		return empty, fmt.Errorf("617 native window has not been refreshed")
	}
	r := w.pixelWorldFight
	if r == nil {
		rt := w.wisdom.pixelOpen
		var err error
		r, err = newPixelSourceDuel(w.characters.Store, w.pixelOpenView, *rt.encounters, rt.combat)
		if err != nil {
			return empty, err
		}
		r.durable = true
		r.koHold = rt.koHold
	}
	key, err := r.stage(ctx, who, day, spawn, now)
	if err != nil {
		return empty, err
	}
	w.pixelWorldFight = r
	return key, nil
}

func (w *worldSession) pixelWorldContact(key [16]byte, sequence uint32, mobAttack bool, x, y uint32, now time.Time) (pixelDuelHit, error) {
	who, ok := w.pixelTrialScope(now)
	if !ok || w.pixelWorldFight == nil || w.pixelOpenedDay != w.pixelTrialDay(now) {
		return pixelDuelHit{}, fmt.Errorf("617 contact has no current local scene")
	}
	return w.pixelWorldFight.starterContact(who, key, sequence, mobAttack, x, y, now)
}
