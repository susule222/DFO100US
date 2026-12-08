package main

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/dungeon"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// pvfDungeonResolver lazily loads dungeon definitions and room scripts on demand
// from an inner PVF archive for gate-permitted dungeons absent from the static
// dungeons.generated.json catalog. Opening and parsing the archive is deferred
// until the first cache miss, and the shared static catalog is never mutated.
type pvfDungeonResolver struct {
	mu sync.RWMutex

	path         string
	initOnce     bool
	initErr      error
	archive      *pvf.Archive
	dungeonPaths map[uint32]string
	mapPaths     map[uint32]string

	defs    map[uint32]catalog.DungeonDefinition
	defMiss map[uint32]string
	maps    map[uint32]catalog.ScriptRecord
	mapMiss map[uint32]string
}

func isSpecialIsolatedDungeon(id uint32) bool {
	return id == catalog.WisdomDungeonID || isSpacetimeRoute(id) || isHalloweenForest(id)
}

func newPVFDungeonResolver(explicitPath string, hintPaths ...string) *pvfDungeonResolver {
	p := strings.TrimSpace(explicitPath)
	if p != "" {
		if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() {
			log.Printf("pvf dungeon fallback disabled: %q unavailable (%v)", p, err)
			return nil
		}
	} else {
		p = discoverInnerPVF(hintPaths...)
		if p == "" {
			return nil
		}
	}
	return &pvfDungeonResolver{
		path:    p,
		defs:    map[uint32]catalog.DungeonDefinition{},
		defMiss: map[uint32]string{},
		maps:    map[uint32]catalog.ScriptRecord{},
		mapMiss: map[uint32]string{},
	}
}

func discoverInnerPVF(hintPaths ...string) string {
	var roots []string
	seenRoot := map[string]bool{}
	addRoot := func(dir string) {
		if dir == "" {
			return
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			abs = filepath.Clean(dir)
		}
		if !seenRoot[abs] {
			seenRoot[abs] = true
			roots = append(roots, abs)
		}
	}
	for _, h := range hintPaths {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		cur, err := filepath.Abs(h)
		if err != nil {
			cur = filepath.Clean(h)
		}
		if info, err := os.Stat(cur); err == nil && !info.IsDir() {
			cur = filepath.Dir(cur)
		} else if filepath.Ext(cur) != "" {
			cur = filepath.Dir(cur)
		}
		for i := 0; i < 5; i++ {
			addRoot(cur)
			addRoot(filepath.Join(cur, "runtime"))
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	if wd, err := os.Getwd(); err == nil {
		addRoot(wd)
		addRoot(filepath.Join(wd, "runtime"))
		addRoot(filepath.Join(filepath.Dir(wd), "runtime"))
	}

	for _, root := range roots {
		atelierDir := root
		if filepath.Base(atelierDir) != "atelier-data" {
			cand := filepath.Join(root, "atelier-data")
			if info, err := os.Stat(cand); err == nil && info.IsDir() {
				atelierDir = cand
			}
		}
		if filepath.Base(atelierDir) == "atelier-data" {
			curFile := filepath.Join(atelierDir, "current.json")
			if b, err := os.ReadFile(curFile); err == nil {
				var meta struct {
					PVF struct {
						Key string `json:"key"`
					} `json:"pvf"`
				}
				if json.Unmarshal(b, &meta) == nil && meta.PVF.Key != "" {
					cand := filepath.Join(atelierDir, "pvf-cache", meta.PVF.Key+".inner.pvf")
					if info, err := os.Stat(cand); err == nil && info.Mode().IsRegular() {
						return cand
					}
				}
			}
			matches, _ := filepath.Glob(filepath.Join(atelierDir, "pvf-cache", "*.inner.pvf"))
			if best := newestRegularFile(matches); best != "" {
				return best
			}
		}
	}
	return ""
}

func newestRegularFile(paths []string) string {
	type cand struct {
		path string
		mod  int64
	}
	var valid []cand
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			valid = append(valid, cand{path: p, mod: info.ModTime().UnixNano()})
		}
	}
	if len(valid) == 0 {
		return ""
	}
	sort.Slice(valid, func(i, j int) bool {
		if valid[i].mod != valid[j].mod {
			return valid[i].mod > valid[j].mod
		}
		return valid[i].path < valid[j].path
	})
	return valid[0].path
}

func (r *pvfDungeonResolver) ensureOpenLocked() error {
	if r.initOnce {
		return r.initErr
	}
	r.initOnce = true
	a, err := pvf.LoadArchive(pvf.Options{Path: r.path, MaxBytes: 1024 * 1024 * 1024})
	if err != nil {
		r.initErr = fmt.Errorf("open pvf archive %s: %w", r.path, err)
		return r.initErr
	}
	dIdx, err := catalog.ReadScript(a, "list/dungeon.lst")
	if err != nil {
		r.initErr = fmt.Errorf("read list/dungeon.lst from %s: %w", r.path, err)
		return r.initErr
	}
	dRows, err := catalog.ParseIndex(dIdx.Cells)
	if err != nil {
		r.initErr = fmt.Errorf("parse list/dungeon.lst: %w", err)
		return r.initErr
	}
	mIdx, err := catalog.ReadScript(a, "list/map.lst")
	if err != nil {
		r.initErr = fmt.Errorf("read list/map.lst from %s: %w", r.path, err)
		return r.initErr
	}
	mRows, err := catalog.ParseIndex(mIdx.Cells)
	if err != nil {
		r.initErr = fmt.Errorf("parse list/map.lst: %w", err)
		return r.initErr
	}
	r.dungeonPaths = make(map[uint32]string, len(dRows))
	for _, row := range dRows {
		r.dungeonPaths[row.ID] = row.Path
	}
	r.mapPaths = make(map[uint32]string, len(mRows))
	for _, row := range mRows {
		r.mapPaths[row.ID] = row.Path
	}
	r.archive = a
	return nil
}

func (r *pvfDungeonResolver) LookupDefinition(id uint32) (catalog.DungeonDefinition, bool) {
	if r == nil || id == 0 {
		return catalog.DungeonDefinition{}, false
	}
	r.mu.RLock()
	if d, ok := r.defs[id]; ok {
		r.mu.RUnlock()
		return d, true
	}
	if _, missed := r.defMiss[id]; missed {
		r.mu.RUnlock()
		return catalog.DungeonDefinition{}, false
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.defs[id]; ok {
		return d, true
	}
	if _, missed := r.defMiss[id]; missed {
		return catalog.DungeonDefinition{}, false
	}
	if err := r.ensureOpenLocked(); err != nil {
		r.defMiss[id] = err.Error()
		return catalog.DungeonDefinition{}, false
	}
	path, ok := r.dungeonPaths[id]
	if !ok {
		r.defMiss[id] = "unknown dungeon"
		return catalog.DungeonDefinition{}, false
	}
	script, err := catalog.ResolveScript(r.archive, path)
	if err != nil {
		r.defMiss[id] = err.Error()
		return catalog.DungeonDefinition{}, false
	}
	d, err := catalog.ParseDungeon(id, script)
	if err != nil {
		r.defMiss[id] = err.Error()
		return catalog.DungeonDefinition{}, false
	}
	r.defs[id] = d
	return d, true
}

func (r *pvfDungeonResolver) lookupMap(mapID uint32) (catalog.ScriptRecord, error) {
	r.mu.RLock()
	if rec, ok := r.maps[mapID]; ok {
		r.mu.RUnlock()
		return rec, nil
	}
	if reason, missed := r.mapMiss[mapID]; missed {
		r.mu.RUnlock()
		return catalog.ScriptRecord{}, fmt.Errorf("%s", reason)
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	if rec, ok := r.maps[mapID]; ok {
		return rec, nil
	}
	if reason, missed := r.mapMiss[mapID]; missed {
		return catalog.ScriptRecord{}, fmt.Errorf("%s", reason)
	}
	if err := r.ensureOpenLocked(); err != nil {
		r.mapMiss[mapID] = err.Error()
		return catalog.ScriptRecord{}, err
	}
	path, ok := r.mapPaths[mapID]
	if !ok {
		msg := fmt.Sprintf("unknown map %d", mapID)
		r.mapMiss[mapID] = msg
		return catalog.ScriptRecord{}, fmt.Errorf("%s", msg)
	}
	rec, err := catalog.ResolveScript(r.archive, path)
	if err != nil {
		r.mapMiss[mapID] = err.Error()
		return catalog.ScriptRecord{}, err
	}
	r.maps[mapID] = rec
	return rec, nil
}

// ResolveForSelection builds a fresh, immutable per-selection catalog overlay
// containing the requested dungeon definition and all maps for the resolved maze.
func (r *pvfDungeonResolver) ResolveForSelection(source pvf.ArchiveSnapshot, gates map[uint32][]catalog.GateNode, id uint32, accepted map[uint16]bool) (*catalog.DungeonCatalog, error) {
	if r == nil {
		return nil, fmt.Errorf("dungeon absent from imported source")
	}
	def, ok := r.LookupDefinition(id)
	if !ok {
		return nil, fmt.Errorf("dungeon absent from imported source")
	}
	chosen, err := dungeon.EntryMaze(def, func(q uint16) bool { return accepted[q] })
	if err != nil {
		return nil, err
	}
	roomMaps := make(map[uint32]catalog.ScriptRecord, len(chosen.Rooms))
	for _, rm := range chosen.Rooms {
		if _, exists := roomMaps[rm.Map]; !exists {
			rec, err := r.lookupMap(rm.Map)
			if err != nil {
				return nil, err
			}
			roomMaps[rm.Map] = rec
		}
		for _, layerID := range rm.LayeredMaps {
			if layerID == 0 {
				continue
			}
			if _, exists := roomMaps[layerID]; !exists {
				rec, err := r.lookupMap(layerID)
				if err != nil {
					return nil, err
				}
				roomMaps[layerID] = rec
			}
		}
	}
	return &catalog.DungeonCatalog{
		Source:   source,
		Dungeons: map[uint32]catalog.DungeonDefinition{id: def},
		Maps:     roomMaps,
		Gates:    gates,
	}, nil
}
