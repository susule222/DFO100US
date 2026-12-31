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

	hellTicketsLoaded bool
	hellTickets       *hellTicketCatalog
	worldmapPaths     map[uint32]string
	worldmapParsed    map[uint32]bool
}

type hellTicketCatalog struct {
	hellFreePasses         []uint32
	hellFreePassExceptions map[uint32]map[uint32]bool
	hellLegendFreePasses   []uint32
	wisdomFreePasses       []uint32
	watcherFreePasses      map[uint32][]uint32
	detectionStones        []uint32
	guidanceStones         []uint32
	worldmapItemCond       map[uint32]uint32
	worldmapInfernoPasses  map[uint32][]uint32
}

type hellTicketRules struct {
	DefaultItem            uint32
	HellFreePasses         []uint32
	HellFreePassExceptions map[uint32]bool
	HellLegendFreePasses   []uint32
	WisdomFreePasses       []uint32
	WatcherFreePasses      map[uint32][]uint32
	DetectionStones        []uint32
	GuidanceStones         []uint32
	InfernoFreePasses      []uint32
}

const (
	demonInvitationItemID uint32 = 3330
	detectionStoneItemID  uint32 = 10305821
	guidanceStoneItemID   uint32 = 10312874
)

func defaultHellTicketCatalog() *hellTicketCatalog {
	return &hellTicketCatalog{
		hellFreePasses: []uint32{
			10161613, 10307590, 10300886, 8272, 8376, 8247, 10307420,
			50022182, 50022039, 50042659, 50021741, 50080512, 50031362, 501600271,
		},
		hellFreePassExceptions: map[uint32]map[uint32]bool{
			49: {10161613: true},
		},
		hellLegendFreePasses: []uint32{10307371, 10306033, 10307652, 501600217},
		wisdomFreePasses: []uint32{
			10322798, 10323322, 10325182, 50052571, 50052549,
			10314853, 10318909, 10320588, 10314123, 10320454, 10320428,
			10321013, 10322745, 590701343, 50007616, 50051907, 50051911,
			50070991, 50060110, 50060119, 50060358, 590701753, 590701867,
			50080954, 50060655, 50060671, 50060728, 50052211, 50060955,
			50081345, 50061039, 50052345,
		},
		watcherFreePasses: map[uint32][]uint32{},
		detectionStones:   []uint32{detectionStoneItemID},
		guidanceStones:    []uint32{50061225, guidanceStoneItemID},
		worldmapItemCond:  map[uint32]uint32{},
		worldmapInfernoPasses: map[uint32][]uint32{
			39: {490010749, 490701702},
		},
	}
}

func appendUniqueUint32(dst []uint32, v uint32) []uint32 {
	if v == 0 {
		return dst
	}
	for _, existing := range dst {
		if existing == v {
			return dst
		}
	}
	return append(dst, v)
}

func sectionIntValues(cells []pvf.Token, tag string) []int32 {
	var out []int32
	closeTag := "[/" + strings.TrimPrefix(tag, "[")
	for i := 0; i < len(cells); i++ {
		if cells[i].Type != 3 || cells[i].Text != tag {
			continue
		}
		for i++; i < len(cells); i++ {
			if cells[i].Type == 3 {
				if cells[i].Text != closeTag {
					i--
				}
				break
			}
			if cells[i].Type == 0 {
				out = append(out, cells[i].Value)
			}
		}
	}
	return out
}

func (r *pvfDungeonResolver) ensureHellTicketCatalogLocked() *hellTicketCatalog {
	if r.hellTicketsLoaded {
		return r.hellTickets
	}
	r.hellTicketsLoaded = true
	cat := defaultHellTicketCatalog()
	r.hellTickets = cat
	r.worldmapPaths = map[uint32]string{}
	r.worldmapParsed = map[uint32]bool{}

	if err := r.ensureOpenLocked(); err != nil {
		return cat
	}
	if fpRec, err := catalog.ReadScript(r.archive, "etc/freepassitem.etc"); err == nil {
		if vals := sectionIntValues(fpRec.Cells, "[hell freepass item]"); len(vals) >= 2 {
			var parsed []uint32
			for i := 0; i+1 < len(vals); i += 2 {
				if vals[i] > 0 {
					parsed = appendUniqueUint32(parsed, uint32(vals[i]))
				}
			}
			if len(parsed) > 0 {
				cat.hellFreePasses = parsed
			}
		}
		if vals := sectionIntValues(fpRec.Cells, "[hell freepass exception item]"); len(vals) >= 2 {
			exc := map[uint32]map[uint32]bool{}
			for i := 0; i+1 < len(vals); i += 2 {
				if vals[i] > 0 && vals[i+1] > 0 {
					wm, item := uint32(vals[i]), uint32(vals[i+1])
					if exc[wm] == nil {
						exc[wm] = map[uint32]bool{}
					}
					exc[wm][item] = true
				}
			}
			if len(exc) > 0 {
				cat.hellFreePassExceptions = exc
			}
		}
		if vals := sectionIntValues(fpRec.Cells, "[hell legend freepass item]"); len(vals) >= 2 {
			var parsed []uint32
			for i := 0; i+1 < len(vals); i += 2 {
				if vals[i] > 0 {
					parsed = appendUniqueUint32(parsed, uint32(vals[i]))
				}
			}
			if len(parsed) > 0 {
				cat.hellLegendFreePasses = parsed
			}
		}
		var wisdom []uint32
		for _, tag := range []string{"[fatigue free hell guidance of wisdom freepass item]", "[hell guidance of wisdom freepass item]"} {
			vals := sectionIntValues(fpRec.Cells, tag)
			for i := 0; i+1 < len(vals); i += 2 {
				if vals[i] > 0 {
					wisdom = appendUniqueUint32(wisdom, uint32(vals[i]))
				}
			}
		}
		if len(wisdom) > 0 {
			cat.wisdomFreePasses = wisdom
		}
		if vals := sectionIntValues(fpRec.Cells, "[watcher of crack freepass item]"); len(vals) >= 3 {
			wp := map[uint32][]uint32{}
			for i := 0; i+2 < len(vals); i += 3 {
				if vals[i] > 0 && vals[i+1] > 0 {
					did, item := uint32(vals[i]), uint32(vals[i+1])
					wp[did] = appendUniqueUint32(wp[did], item)
				}
			}
			if len(wp) > 0 {
				cat.watcherFreePasses = wp
			}
		}
	}

	if dsRec, err := catalog.ReadScript(r.archive, "etc/detectionstone.etc"); err == nil {
		var det []uint32
		for _, v := range sectionIntValues(dsRec.Cells, "[detection stone list]") {
			if v > 0 {
				det = appendUniqueUint32(det, uint32(v))
			}
		}
		for _, v := range sectionIntValues(dsRec.Cells, "[default detection stone index]") {
			if v > 0 {
				det = appendUniqueUint32(det, uint32(v))
			}
		}
		if len(det) > 0 {
			cat.detectionStones = det
		}

		// Event guidance stones come before the default stone (10312874).
		var guid []uint32
		for _, v := range sectionIntValues(dsRec.Cells, "[guidance stone list]") {
			if v > 0 {
				guid = appendUniqueUint32(guid, uint32(v))
			}
		}
		for _, v := range sectionIntValues(dsRec.Cells, "[default guidance stone index]") {
			if v > 0 {
				guid = appendUniqueUint32(guid, uint32(v))
			}
		}
		if len(guid) > 0 {
			cat.guidanceStones = guid
		}
	}

	if wmIdx, err := catalog.ReadScript(r.archive, "list/worldmap.lst"); err == nil {
		if rows, err := catalog.ParseIndex(wmIdx.Cells); err == nil {
			for _, row := range rows {
				r.worldmapPaths[row.ID] = strings.ToLower(strings.ReplaceAll(row.Path, "\\", "/"))
			}
		}
	}
	return cat
}

func (r *pvfDungeonResolver) ensureWorldmapParsedLocked(worldmap uint32) {
	if worldmap == 0 || r.worldmapParsed[worldmap] {
		return
	}
	r.worldmapParsed[worldmap] = true
	path, ok := r.worldmapPaths[worldmap]
	if !ok || r.archive == nil {
		return
	}
	rec, err := catalog.ReadScript(r.archive, path)
	if err != nil {
		return
	}
	if vals := sectionIntValues(rec.Cells, "[item condition]"); len(vals) > 0 && vals[0] > 0 {
		r.hellTickets.worldmapItemCond[worldmap] = uint32(vals[0])
	}
	if vals := sectionIntValues(rec.Cells, "[inferno freepass item]"); len(vals) >= 2 {
		var passes []uint32
		for i := 0; i+1 < len(vals); i += 2 {
			if vals[i] > 0 {
				passes = appendUniqueUint32(passes, uint32(vals[i]))
			}
		}
		if len(passes) > 0 {
			r.hellTickets.worldmapInfernoPasses[worldmap] = passes
		}
	}
}

// LookupHellTicketRules returns the US100 Hell Party ticket rules for worldmap.
// When r is nil or the PVF archive lacks an entry, built-in US100 defaults are returned.
func (r *pvfDungeonResolver) LookupHellTicketRules(worldmap uint32) hellTicketRules {
	if r == nil {
		cat := defaultHellTicketCatalog()
		item := demonInvitationItemID
		if cond := cat.worldmapItemCond[worldmap]; cond > 0 {
			item = cond
		}
		return hellTicketRules{
			DefaultItem:            item,
			HellFreePasses:         cat.hellFreePasses,
			HellFreePassExceptions: cat.hellFreePassExceptions[worldmap],
			HellLegendFreePasses:   cat.hellLegendFreePasses,
			WisdomFreePasses:       cat.wisdomFreePasses,
			WatcherFreePasses:      cat.watcherFreePasses,
			DetectionStones:        cat.detectionStones,
			GuidanceStones:         cat.guidanceStones,
			InfernoFreePasses:      cat.worldmapInfernoPasses[worldmap],
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cat := r.ensureHellTicketCatalogLocked()
	r.ensureWorldmapParsedLocked(worldmap)
	item := demonInvitationItemID
	if cond := cat.worldmapItemCond[worldmap]; cond > 0 {
		item = cond
	}
	return hellTicketRules{
		DefaultItem:            item,
		HellFreePasses:         cat.hellFreePasses,
		HellFreePassExceptions: cat.hellFreePassExceptions[worldmap],
		HellLegendFreePasses:   cat.hellLegendFreePasses,
		WisdomFreePasses:       cat.wisdomFreePasses,
		WatcherFreePasses:      cat.watcherFreePasses,
		DetectionStones:        cat.detectionStones,
		GuidanceStones:         cat.guidanceStones,
		InfernoFreePasses:      cat.worldmapInfernoPasses[worldmap],
	}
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
	if sealMapID, ok := def.SealDoorMapIndex(chosen.Index); ok && sealMapID != 0 {
		if _, exists := roomMaps[sealMapID]; !exists {
			if rec, err := r.lookupMap(sealMapID); err == nil {
				roomMaps[sealMapID] = rec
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
