package world

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
)

type Rules struct {
	RequirePortalProximity bool   `json:"require_portal_proximity"`
	PortalMargin           uint16 `json:"portal_margin"`
}
type Service struct {
	Store   *storage.Store
	Catalog catalog.WorldCatalog
	Rules   Rules
}

var ErrLevel = errors.New("destination level requirement not met")

const (
	dungeonAndLifeTown         uint32 = 136
	dungeonAndLifeLandmarkTown uint32 = 150
)

func isDungeonAndLifeTown(town uint32) bool {
	return town == dungeonAndLifeTown || town == dungeonAndLifeLandmarkTown
}

func Contains(r [4]int32, x, y uint16, margin uint16) bool {
	px, py, m := int64(int16(x)), int64(int16(y)), int64(margin)
	return r[2] >= 0 && r[3] >= 0 && px >= int64(r[0])-m && py >= int64(r[1])-m && px <= int64(r[0])+int64(r[2])+m && py <= int64(r[1])+int64(r[3])+m
}
func Walkable(a catalog.WorldArea, x, y uint16) bool {
	for _, r := range a.Walkable {
		if Contains(r, x, y, 0) {
			return true
		}
	}
	return false
}

type QuestAccess struct{ Account, Character int64 }

func (s *Service) ValidatePosition(level byte, p storage.WorldPosition, owner ...QuestAccess) error {
	return s.validatePosition(level, p, true, owner...)
}

// ValidateInAreaMove validates movement within the character's current area
// (CMD 35) without re-enforcing quest locks such as [off quest], so a player
// who completes an episode town's final quest can still walk to the exit portal.
func (s *Service) ValidateInAreaMove(level byte, p storage.WorldPosition) error {
	return s.validatePosition(level, p, false)
}

func isSpecialChannelTown(town uint32) bool {
	switch town {
	case 10, 59, 60, 83, 85, 90, 92, 98, 136, 141, 146, 150, 152, 161:
		return true
	}
	return false
}

func (s *Service) validatePosition(level byte, p storage.WorldPosition, enforceQuests bool, owner ...QuestAccess) error {
	a, ok := s.Catalog.Areas[catalog.AreaKey(p.Town, p.Area)]
	if !ok {
		return errors.New("unknown area")
	}
	if uint32(level) < a.MinimumLevel && !isSpecialChannelTown(p.Town) {
		return ErrLevel
	}
	checkQuests := false
	for _, pending := range a.Pending {
		switch pending {
		case "unsupported permission [need quest]", "unsupported permission [/need quest]",
			"unsupported permission [need quest or]", "unsupported permission [/need quest or]",
			"unsupported permission [in progress quest]", "unsupported permission [/in progress quest]",
			"unsupported permission [except quest]", "unsupported permission [/except quest]",
			"unsupported permission [off quest]", "unsupported permission [/off quest]":
			checkQuests = true
			continue
		case "unsupported permission [legend area show gate rate]",
			"unsupported permission [enterable on party except quest]":
			continue
		}
		// An unresolved outgoing dynamic portal is never selectable in the
		// catalog's authorized edge set; it does not invalidate known geometry.
		if pending != "dynamic portal destination" {
			return fmt.Errorf("area configuration unresolved: %s", pending)
		}
	}
	if !Walkable(a, p.X, p.Y) && !inPortalBounds(a, p.X, p.Y) {
		return errors.New("position outside source walkable rectangles")
	}
	if enforceQuests && checkQuests {
		if len(owner) != 1 || s.Store == nil {
			return errors.New("area requires owned quest ledger")
		}
		rows, e := s.Store.Quests(context.Background(), owner[0].Account, owner[0].Character)
		if e != nil {
			return e
		}
		status := map[uint16]string{}
		for _, q := range rows {
			if q.ConfigVersion == s.Catalog.Source.Checksum {
				status[q.ID] = q.Status
			}
		}
		var ep *catalog.EpisodeTown
		if s.Catalog.EpisodeTowns != nil {
			if v, ok := s.Catalog.EpisodeTowns[a.Town]; ok {
				ep = &v
			}
		}
		if e = checkSourceAreaQuests(a, status, ep); e != nil {
			return e
		}
	}
	return nil
}
func (s *Service) Transition(level byte, old storage.WorldPosition, r protocol.AreaChangeRequest, owner ...QuestAccess) (storage.WorldPosition, error) {
	next := old
	if r.PreviousTown != old.Town || uint32(r.PreviousArea) != old.Area {
		return next, errors.New("stale source area")
	}
	next.Town, next.Area, next.X, next.Y = r.Town, r.Area, r.X, r.Y
	dest, exists := s.Catalog.Areas[catalog.AreaKey(r.Town, r.Area)]
	if !exists {
		return old, errors.New("unknown destination area")
	}
	if uint32(level) < dest.MinimumLevel && !isSpecialChannelTown(r.Town) {
		return old, ErrLevel
	}
	src, ok := s.Catalog.Areas[catalog.AreaKey(old.Town, old.Area)]
	if !ok {
		return old, errors.New("unknown source area")
	}
	adjacent := false
	seriaWarp := false
	dockOrAirshipWarp := false
	episodeWarp := false
	seriaReturnExact := false
	seriaReturnCrossArea := false
	atReturnWarp := src.SeriaReturnWarp && inReturnWarpBoundsWithMargin(src, old.X, old.Y, s.Rules.PortalMargin)
	// Seria's Room right-side Warp Gate ("传送阵", CMD 36 Flag == 5, TailFlags[0] == 5 for
	// another town or 6 for the same town) teleports directly from any Seria's Room to any
	// valid catalog destination whose level and quest requirements are satisfied. Bottom-exit
	// return warps triggered by ACK 1418 also carry Flag == 5 (with TailFlags[0] == 0), so
	// distinguish them via TailFlags[0] and return-warp proximity.
	if isSeriaRightPortalRequest(src, old, r, atReturnWarp) {
		if !s.Rules.RequirePortalProximity || nearSeriaWarpGate(src, old.X, old.Y, s.Rules.PortalMargin) {
			adjacent = true
			seriaWarp = true
			next.Return = nil
		}
	}
	if !seriaWarp {
		for _, p := range src.Portals {
			if p.Town == r.Town && p.Area == r.Area && (!s.Rules.RequirePortalProximity || Contains(p.Bounds, old.X, old.Y, s.Rules.PortalMargin)) {
				adjacent = true
			}
		}
	}
	// Dungeon & Life (Town 136 main town & Town 150 landmark) is entered directly
	// from Seria's Room (via Ah-yi / CMD 1922) regardless of portal proximity, and
	// exits back to Seria's Room (38/1) or between 136/0 and 150/0.
	if !adjacent {
		if (isSeriaRoomArea(src) && r.Town == dungeonAndLifeTown && r.Area == 0) ||
			(isDungeonAndLifeTown(old.Town) && (isSeriaRoomArea(dest) || isDungeonAndLifeTown(r.Town))) {
			adjacent = true
			seriaWarp = true
		}
	}
	// Dock ("dock") and Philasia Airship ("airship") world travel options
	// declared under [teleport area option] in .map scripts.
	if !adjacent {
		if hasTeleportOption(dest, "dock") && nearTeleportOption(src, "dock", old.X, old.Y, s.Rules.PortalMargin, s.Rules.RequirePortalProximity) {
			adjacent = true
			dockOrAirshipWarp = true
			next.Return = nil
		} else if nearTeleportOption(src, "airship", old.X, old.Y, s.Rules.PortalMargin, s.Rules.RequirePortalProximity) {
			adjacent = true
			dockOrAirshipWarp = true
			next.Return = nil
		}
	}
	// A source Seria return warp targets the saved origin town (either the exact saved
	// origin area or that town's Seria-door entry area such as area 0). Its bottom
	// portal condition remains explicit.
	if old.Return != nil && src.SeriaReturnWarp && !seriaWarp && !protocol.IsSeriaWarpTail(r.TailFlags[0]) && old.Return.Town == r.Town {
		inReturnBounds := !s.Rules.RequirePortalProximity || atReturnWarp
		if inReturnBounds {
			if old.Return.Area == r.Area {
				adjacent = true
				seriaReturnExact = true
				// The Seria map selector may supply its generic animation landing
				// point (live17: 746,157), which is outside this source town's
				// walkable geometry. Restore this character's validated saved
				// origin instead. Destination/portal ownership is still checked.
				next.X, next.Y = old.Return.X, old.Return.Y
				next.Return = nil
			} else if r.Area == 0 || isClientSeriaWarpDest(r.Town, r.Area) || areaHasPortalTo(dest, src.Town, src.Area) {
				adjacent = true
				seriaReturnCrossArea = true
				next.Return = nil
			}
		}
	}
	if !adjacent && s.Catalog.EpisodeTowns != nil {
		if _, isEpDest := s.Catalog.EpisodeTowns[r.Town]; isEpDest {
			adjacent = true
			episodeWarp = true
			next.Return = nil
		} else if _, isEpSrc := s.Catalog.EpisodeTowns[old.Town]; isEpSrc && r.Town != old.Town {
			adjacent = true
			episodeWarp = true
			next.Return = nil
		}
	}
	if !adjacent {
		return old, errors.New("no authorized source portal to destination")
	}
	// Client portal transitions frequently supply a landing coordinate inside
	// the destination map's return-portal rectangle just outside [virtual movable area]
	// (e.g. Elvengard 38/0 -> 38/3 lands inside return portal [207,134,120,40]
	// slightly above walkable [207,165,120,30]). Clamp legitimate portal landings
	// onto the nearest walkable point while still rejecting arbitrary far-out coordinates.
	if !Walkable(dest, next.X, next.Y) && (seriaWarp || dockOrAirshipWarp || episodeWarp || seriaReturnCrossArea || (!seriaReturnExact && nearDestinationEntry(dest, next.X, next.Y))) {
		if sx, sy, ok := nearestWalkable(dest, int32(int16(next.X)), int32(int16(next.Y))); ok {
			next.X, next.Y = sx, sy
		}
	}
	if e := s.ValidatePosition(level, next, owner...); e != nil {
		return old, e
	}
	if dest.SeriaReturnWarp && !isDungeonAndLifeTown(old.Town) {
		next.Return = &storage.WorldReturn{Town: old.Town, Area: old.Area, X: old.X, Y: old.Y}
	}
	next = s.updateLastSeriaOnArrival(level, old, next, dest, owner...)
	return next, nil
}

// AuraTeleport validates and clamps a CMD 462 Aura Avatar teleport destination
// without requiring portal adjacency from the source area.
func (s *Service) AuraTeleport(level byte, old storage.WorldPosition, town, area uint32, x, y uint16, owner ...QuestAccess) (storage.WorldPosition, error) {
	dest, exists := s.Catalog.Areas[catalog.AreaKey(town, area)]
	if !exists {
		return old, errors.New("unknown destination area")
	}
	if uint32(level) < dest.MinimumLevel && !isSpecialChannelTown(town) {
		return old, ErrLevel
	}
	next := storage.WorldPosition{Town: town, Area: area, X: x, Y: y, LastSeria: cloneSeriaAnchor(old.LastSeria)}
	if !Walkable(dest, next.X, next.Y) {
		if sx, sy, ok := nearestWalkable(dest, int32(int16(next.X)), int32(int16(next.Y))); ok {
			next.X, next.Y = sx, sy
		} else {
			for _, r := range dest.Walkable {
				if r[2] >= 0 && r[3] >= 0 {
					cx, cy := r[0]+r[2]/2, r[1]+r[3]/2
					if cx >= -32768 && cy >= -32768 && cx <= 32767 && cy <= 32767 {
						next.X, next.Y = uint16(int16(cx)), uint16(int16(cy))
						break
					}
				}
			}
		}
	}
	if e := s.ValidatePosition(level, next, owner...); e != nil {
		return old, e
	}
	if dest.SeriaReturnWarp && !isDungeonAndLifeTown(old.Town) {
		next.Return = &storage.WorldReturn{Town: old.Town, Area: old.Area, X: old.X, Y: old.Y}
	}
	next = s.updateLastSeriaOnArrival(level, old, next, dest, owner...)
	return next, nil
}

func hasTeleportOption(a catalog.WorldArea, kind string) bool {
	for _, opt := range a.TeleportOptions {
		if opt.Kind == kind {
			return true
		}
	}
	return false
}

func nearTeleportOption(a catalog.WorldArea, kind string, x, y, margin uint16, requireProx bool) bool {
	found := false
	for _, opt := range a.TeleportOptions {
		if opt.Kind != kind {
			continue
		}
		found = true
		if !requireProx {
			return true
		}
		if Contains([4]int32{opt.X - 120, opt.Y - 80, 240, 180}, x, y, margin) {
			return true
		}
	}
	return found && !requireProx
}

func isSeriaRightPortalRequest(src catalog.WorldArea, old storage.WorldPosition, r protocol.AreaChangeRequest, atReturnWarp bool) bool {
	return isSeriaRoomArea(src) && (protocol.IsSeriaWarpTail(r.TailFlags[0]) || (r.Flag == protocol.AreaChangeFlagSeriaWarp && !atReturnWarp))
}

// IsSeriaRightPortalWarp reports whether CMD 36 is leaving Seria's Room via the
// right-side warp portal ("传送阵"), distinguishing it from bottom-door return warps.
func (s *Service) IsSeriaRightPortalWarp(old storage.WorldPosition, r protocol.AreaChangeRequest) bool {
	if s == nil {
		return false
	}
	src, ok := s.Catalog.Areas[catalog.AreaKey(old.Town, old.Area)]
	if !ok {
		return false
	}
	atReturnWarp := src.SeriaReturnWarp && inReturnWarpBoundsWithMargin(src, old.X, old.Y, s.Rules.PortalMargin)
	return isSeriaRightPortalRequest(src, old, r, atReturnWarp)
}
func (s *Service) Enter(ctx context.Context, account, id int64, level byte, spawn storage.WorldPosition) (storage.WorldState, error) {
	if e := s.ValidatePosition(level, spawn, QuestAccess{account, id}); e != nil {
		return storage.WorldState{}, e
	}
	state, e := s.Store.LoadWorld(ctx, account, id, spawn, s.Catalog.Source.Checksum)
	if e != nil {
		return state, e
	}
	if state.ConfigVersion != s.Catalog.Source.Checksum {
		// The row was created against an older archive. Saved coordinates are
		// only meaningful under the geometry that validated them, so they are
		// not reinterpreted: the validated spawn becomes the migrated position
		// and the row is rebound to the current source.
		if e = s.Store.SaveWorldWithVersion(ctx, account, id, spawn, s.Catalog.Source.Checksum); e != nil {
			return state, e
		}
		state.Position = spawn
		state.ConfigVersion = s.Catalog.Source.Checksum
		state.Revision++
	}
	// Every town entry places the character in the Seria's Room belonging to
	// their current town/map (or the shared Seria's Room 38/1 with Return
	// pointing back to their saved map when that town has no dedicated gate map).
	if target, changed := s.SeriaRoomEntry(level, state.Position, spawn, QuestAccess{account, id}); changed {
		saved, saveErr := s.Store.SaveWorld(ctx, account, id, state, target)
		if saveErr != nil {
			return state, saveErr
		}
		state = saved
	}
	return state, s.ValidatePosition(level, state.Position, QuestAccess{account, id})
}

// SeriaRoomEntry resolves the Seria's Room spawn position corresponding to the
// character's previous Seria's Room (persisted in LastSeria) or current map/town.
// Excluded dungeon-gate towns (tagged [exclude user pretown info] in PVF .twn)
// preserve the previous valid Seria's Room instead of overwriting it.
func (s *Service) SeriaRoomEntry(level byte, cur, fallbackSpawn storage.WorldPosition, owner ...QuestAccess) (storage.WorldPosition, bool) {
	// Step A: Restore persisted LastSeria anchor when present and valid.
	if anchor := cur.LastSeria; anchor != nil {
		if seriaArea, ok := s.Catalog.Areas[catalog.AreaKey(anchor.Town, anchor.Area)]; ok && isSeriaRoomArea(seriaArea) {
			if sx, sy, ok := seriaSpawnPoint(seriaArea); ok {
				if !seriaArea.SeriaReturnWarp || (anchor.Return != nil && isClientSeriaWarpTown(anchor.Return.Town) && s.validReturnTarget(level, anchor.Return, owner...)) {
					cand := storage.WorldPosition{
						Town:      seriaArea.Town,
						Area:      seriaArea.Area,
						X:         sx,
						Y:         sy,
						LastSeria: cloneSeriaAnchor(anchor),
					}
					if seriaArea.SeriaReturnWarp {
						cand.Return = cloneWorldReturn(anchor.Return)
					}
					if s.ValidatePosition(level, cand, owner...) == nil {
						return cand, !sameWorldPosition(cur, cand)
					}
				}
			}
		}
	}

	// Step B: Already standing in a Seria's Room (e.g. legacy DB row without LastSeria).
	if curArea, ok := s.Catalog.Areas[catalog.AreaKey(cur.Town, cur.Area)]; ok && isSeriaRoomArea(curArea) {
		next := cur
		if !Walkable(curArea, next.X, next.Y) || inReturnWarpBounds(curArea, next.X, next.Y) {
			if sx, sy, ok := seriaSpawnPoint(curArea); ok {
				next.X, next.Y = sx, sy
			}
		}
		if curArea.SeriaReturnWarp {
			if !s.validReturnTarget(level, next.Return, owner...) {
				var healed *storage.WorldReturn
				if next.Return != nil && next.Return.Town != 0 {
					if r, ok := s.nearestSeriaWarpReturn(level, next.Return.Town, owner...); ok {
						healed = r
					}
				}
				if healed != nil {
					next.Return = healed
				} else {
					next.Return = s.seriaReturnOrigin(cur, curArea, fallbackSpawn, level, owner...)
				}
			} else if !isClientSeriaWarpTown(next.Return.Town) && next.Return.Town != curArea.Town {
				if r, ok := s.nearestSeriaWarpReturn(level, next.Return.Town, owner...); ok {
					next.Return = r
				}
			}
			if next.Return != nil && isClientSeriaWarpTown(next.Return.Town) {
				next.LastSeria = &storage.WorldSeriaAnchor{
					Town:   next.Town,
					Area:   next.Area,
					Return: cloneWorldReturn(next.Return),
				}
			}
		} else if !isSpecialChannelTown(next.Town) {
			next.LastSeria = &storage.WorldSeriaAnchor{Town: next.Town, Area: next.Area}
		}
		if s.ValidatePosition(level, next, owner...) == nil {
			return next, !sameWorldPosition(cur, next)
		}
		return cur, false
	}

	// Step C.1: Towns backed by the shared Seria's Room (38/1) via seriaroomwarpinfo.etc.
	if s.townUsesSharedSeriaRoom(cur.Town) {
		if shared, ok := s.findSharedSeriaRoom(); ok {
			if sx, sy, ok := seriaSpawnPoint(shared); ok {
				var ret *storage.WorldReturn
				if w, ok := seriaWarpTarget(cur.Town); ok && cur.Area == w.Area && s.ValidatePosition(level, cur, owner...) == nil {
					ret = &storage.WorldReturn{Town: cur.Town, Area: cur.Area, X: cur.X, Y: cur.Y}
				} else if r, ok := s.seriaWarpReturnForTown(level, cur.Town, owner...); ok {
					ret = r
				} else {
					ret = s.seriaReturnOrigin(cur, shared, fallbackSpawn, level, owner...)
				}
				cand := storage.WorldPosition{
					Town:   shared.Town,
					Area:   shared.Area,
					X:      sx,
					Y:      sy,
					Return: ret,
				}
				if ret != nil && isClientSeriaWarpTown(ret.Town) {
					cand.LastSeria = &storage.WorldSeriaAnchor{
						Town:   shared.Town,
						Area:   shared.Area,
						Return: cloneWorldReturn(ret),
					}
				}
				if s.ValidatePosition(level, cand, owner...) == nil {
					return cand, !sameWorldPosition(cur, cand)
				}
			}
		}
	}

	// Step C.2: Prefer a dedicated Seria's Room inside the character's own town.
	if own, ok := s.findTownSeriaRoom(cur.Town); ok {
		if cand, ok := s.buildSeriaPosition(level, cur, own, fallbackSpawn, owner...); ok {
			if !own.SeriaReturnWarp && !isSpecialChannelTown(own.Town) {
				cand.LastSeria = &storage.WorldSeriaAnchor{Town: own.Town, Area: own.Area}
			} else if own.SeriaReturnWarp && cand.Return != nil && isClientSeriaWarpTown(cand.Return.Town) {
				cand.LastSeria = &storage.WorldSeriaAnchor{Town: own.Town, Area: own.Area, Return: cloneWorldReturn(cand.Return)}
			}
			return cand, !sameWorldPosition(cur, cand)
		}
	}

	// Step C.3: Otherwise (excluded/non-warp towns like 12, 13, 44, 89, 35) use the shared
	// SeriaReturnWarp room (38/1). Prefer the nearest accessible client-warp town via BFS
	// so ACK 1418 can always exit cleanly, falling back to cur if BFS finds none.
	if shared, ok := s.findSharedSeriaRoom(); ok {
		if cur.Town != shared.Town {
			if warpRet, ok := s.nearestSeriaWarpReturn(level, cur.Town, owner...); ok {
				if sx, sy, ok := seriaSpawnPoint(shared); ok {
					cand := storage.WorldPosition{
						Town:   shared.Town,
						Area:   shared.Area,
						X:      sx,
						Y:      sy,
						Return: warpRet,
						LastSeria: &storage.WorldSeriaAnchor{
							Town:   shared.Town,
							Area:   shared.Area,
							Return: cloneWorldReturn(warpRet),
						},
					}
					if s.ValidatePosition(level, cand, owner...) == nil {
						return cand, !sameWorldPosition(cur, cand)
					}
				}
			}
		}
		if cand, ok := s.buildSeriaPosition(level, cur, shared, fallbackSpawn, owner...); ok {
			return cand, !sameWorldPosition(cur, cand)
		}
	}
	return cur, false
}

func (s *Service) isExcludedPreTown(town uint32) bool {
	if isSpecialChannelTown(town) || isDungeonAndLifeTown(town) {
		return true
	}
	return s != nil && s.Catalog.ExcludedPreTowns != nil && s.Catalog.ExcludedPreTowns[town]
}

func (s *Service) townUsesSharedSeriaRoom(town uint32) bool {
	if s == nil || !isClientSeriaWarpTown(town) {
		return false
	}
	shared, ok := s.findSharedSeriaRoom()
	if !ok {
		return false
	}
	for _, a := range s.Catalog.Areas {
		if a.Town == town && areaHasPortalTo(a, shared.Town, shared.Area) {
			return true
		}
	}
	_, hasDedicated := s.findTownSeriaRoom(town)
	return !hasDedicated
}

func (s *Service) seriaWarpReturnForTown(level byte, town uint32, owner ...QuestAccess) (*storage.WorldReturn, bool) {
	if s == nil {
		return nil, false
	}
	t, ok := seriaWarpTarget(town)
	if !ok {
		return nil, false
	}
	a, ok := s.Catalog.Areas[catalog.AreaKey(t.Town, t.Area)]
	if !ok {
		return nil, false
	}
	if !Walkable(a, t.X, t.Y) {
		sx, sy, ok := nearestWalkable(a, int32(int16(t.X)), int32(int16(t.Y)))
		if !ok {
			return nil, false
		}
		t.X, t.Y = sx, sy
	}
	if s.ValidatePosition(level, storage.WorldPosition{Town: t.Town, Area: t.Area, X: t.X, Y: t.Y}, owner...) != nil {
		return nil, false
	}
	return &t, true
}

func (s *Service) nearestSeriaWarpReturn(level byte, startTown uint32, owner ...QuestAccess) (*storage.WorldReturn, bool) {
	if s == nil || startTown == 0 {
		return nil, false
	}
	adj := make(map[uint32]map[uint32]bool)
	for _, a := range s.Catalog.Areas {
		t1 := a.Town
		if t1 == 0 {
			continue
		}
		for _, p := range a.Portals {
			t2 := p.Town
			if t2 == 0 || t2 == t1 {
				continue
			}
			if adj[t1] == nil {
				adj[t1] = make(map[uint32]bool)
			}
			if adj[t2] == nil {
				adj[t2] = make(map[uint32]bool)
			}
			adj[t1][t2] = true
			adj[t2][t1] = true
		}
	}
	visited := map[uint32]bool{startTown: true}
	queue := []uint32{startTown}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		nbrs := adj[cur]
		if len(nbrs) == 0 {
			continue
		}
		sorted := make([]uint32, 0, len(nbrs))
		for nb := range nbrs {
			if !visited[nb] {
				sorted = append(sorted, nb)
			}
		}
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		for _, nb := range sorted {
			visited[nb] = true
			queue = append(queue, nb)
			if isClientSeriaWarpTown(nb) && !s.isExcludedPreTown(nb) {
				if ret, ok := s.seriaWarpReturnForTown(level, nb, owner...); ok {
					return ret, true
				}
			}
		}
	}
	return nil, false
}

func (s *Service) seriaAnchorForTown(level byte, town uint32, owner ...QuestAccess) (*storage.WorldSeriaAnchor, bool) {
	if s == nil || s.isExcludedPreTown(town) {
		return nil, false
	}
	if s.townUsesSharedSeriaRoom(town) {
		shared, ok := s.findSharedSeriaRoom()
		if !ok {
			return nil, false
		}
		ret, ok := s.seriaWarpReturnForTown(level, town, owner...)
		if !ok {
			return nil, false
		}
		return &storage.WorldSeriaAnchor{Town: shared.Town, Area: shared.Area, Return: ret}, true
	}
	if own, ok := s.findTownSeriaRoom(town); ok && !own.SeriaReturnWarp {
		sx, sy, ok := seriaSpawnPoint(own)
		if !ok {
			return nil, false
		}
		if s.ValidatePosition(level, storage.WorldPosition{Town: own.Town, Area: own.Area, X: sx, Y: sy}, owner...) != nil {
			return nil, false
		}
		return &storage.WorldSeriaAnchor{Town: own.Town, Area: own.Area}, true
	}
	return nil, false
}

func (s *Service) updateLastSeriaOnArrival(level byte, old, next storage.WorldPosition, dest catalog.WorldArea, owner ...QuestAccess) storage.WorldPosition {
	next.LastSeria = cloneSeriaAnchor(old.LastSeria)
	if isSeriaRoomArea(dest) {
		if dest.SeriaReturnWarp {
			if next.Return != nil && isClientSeriaWarpTown(next.Return.Town) && !s.isExcludedPreTown(next.Return.Town) && s.validReturnTarget(level, next.Return, owner...) {
				next.LastSeria = &storage.WorldSeriaAnchor{
					Town:   dest.Town,
					Area:   dest.Area,
					Return: cloneWorldReturn(next.Return),
				}
			}
		} else if !isSpecialChannelTown(dest.Town) {
			next.LastSeria = &storage.WorldSeriaAnchor{Town: dest.Town, Area: dest.Area}
		}
		return next
	}
	if anchor, ok := s.seriaAnchorForTown(level, dest.Town, owner...); ok {
		next.LastSeria = anchor
	}
	return next
}

func (s *Service) buildSeriaPosition(level byte, cur storage.WorldPosition, seria catalog.WorldArea, fallbackSpawn storage.WorldPosition, owner ...QuestAccess) (storage.WorldPosition, bool) {
	sx, sy, ok := seriaSpawnPoint(seria)
	if !ok {
		return storage.WorldPosition{}, false
	}
	cand := storage.WorldPosition{Town: seria.Town, Area: seria.Area, X: sx, Y: sy}
	if seria.SeriaReturnWarp {
		cand.Return = s.seriaReturnOrigin(cur, seria, fallbackSpawn, level, owner...)
	}
	if s.ValidatePosition(level, cand, owner...) != nil {
		return storage.WorldPosition{}, false
	}
	return cand, true
}

func (s *Service) validReturnTarget(level byte, ret *storage.WorldReturn, owner ...QuestAccess) bool {
	if ret == nil {
		return false
	}
	return s.ValidatePosition(level, storage.WorldPosition{Town: ret.Town, Area: ret.Area, X: ret.X, Y: ret.Y}, owner...) == nil
}

func (s *Service) seriaReturnOrigin(cur storage.WorldPosition, seria catalog.WorldArea, fallbackSpawn storage.WorldPosition, level byte, owner ...QuestAccess) *storage.WorldReturn {
	// If cur is outside the Seria room:
	// - For another town (e.g. Hendon Myre 39/0, West Coast 40/0), return directly to cur.
	// - For the same town (e.g. Elvengard 38/2 dungeon gate), prefer the area in that
	//   town that has a portal into seria (38/0) so exiting Seria's door lands right
	//   outside Seria's gate instead of inside a dungeon gate.
	if cur.Town != seria.Town || cur.Area != seria.Area {
		if cur.Town == seria.Town {
			if curArea, ok := s.Catalog.Areas[catalog.AreaKey(cur.Town, cur.Area)]; ok && areaHasPortalTo(curArea, seria.Town, seria.Area) {
				if s.ValidatePosition(level, cur, owner...) == nil {
					return &storage.WorldReturn{Town: cur.Town, Area: cur.Area, X: cur.X, Y: cur.Y}
				}
			}
			if gateRet := s.townSeriaGateOrigin(seria, fallbackSpawn, level, owner...); gateRet != nil {
				return gateRet
			}
		}
		if s.ValidatePosition(level, cur, owner...) == nil {
			return &storage.WorldReturn{Town: cur.Town, Area: cur.Area, X: cur.X, Y: cur.Y}
		}
	}
	if gateRet := s.townSeriaGateOrigin(seria, fallbackSpawn, level, owner...); gateRet != nil {
		return gateRet
	}
	if fallbackSpawn.Town != seria.Town || fallbackSpawn.Area != seria.Area {
		if s.ValidatePosition(level, fallbackSpawn, owner...) == nil {
			return &storage.WorldReturn{Town: fallbackSpawn.Town, Area: fallbackSpawn.Area, X: fallbackSpawn.X, Y: fallbackSpawn.Y}
		}
	}
	return nil
}

func (s *Service) townSeriaGateOrigin(seria catalog.WorldArea, fallbackSpawn storage.WorldPosition, level byte, owner ...QuestAccess) *storage.WorldReturn {
	if fallbackSpawn.Town == seria.Town && fallbackSpawn.Area != seria.Area {
		if a, ok := s.Catalog.Areas[catalog.AreaKey(fallbackSpawn.Town, fallbackSpawn.Area)]; ok && areaHasPortalTo(a, seria.Town, seria.Area) {
			if s.ValidatePosition(level, fallbackSpawn, owner...) == nil {
				return &storage.WorldReturn{Town: fallbackSpawn.Town, Area: fallbackSpawn.Area, X: fallbackSpawn.X, Y: fallbackSpawn.Y}
			}
		}
	}
	var best *catalog.WorldArea
	for _, a := range s.Catalog.Areas {
		if a.Town != seria.Town || a.Area == seria.Area || !areaHasPortalTo(a, seria.Town, seria.Area) {
			continue
		}
		aCopy := a
		if best == nil || aCopy.Area < best.Area {
			best = &aCopy
		}
	}
	if best != nil {
		for _, p := range best.Portals {
			if p.Town == seria.Town && p.Area == seria.Area {
				if x, y, ok := nearestWalkable(*best, p.Bounds[0]+p.Bounds[2]/2, p.Bounds[1]+p.Bounds[3]/2); ok {
					pos := storage.WorldPosition{Town: best.Town, Area: best.Area, X: x, Y: y}
					if s.ValidatePosition(level, pos, owner...) == nil {
						return &storage.WorldReturn{Town: pos.Town, Area: pos.Area, X: pos.X, Y: pos.Y}
					}
				}
			}
		}
	}
	return nil
}

func (s *Service) findTownSeriaRoom(town uint32) (catalog.WorldArea, bool) {
	var best catalog.WorldArea
	found := false
	for _, a := range s.Catalog.Areas {
		if a.Town != town || !isSeriaRoomArea(a) {
			continue
		}
		if !found || preferSeriaArea(a, best) {
			best = a
			found = true
		}
	}
	return best, found
}

func (s *Service) findSharedSeriaRoom() (catalog.WorldArea, bool) {
	// Prefer Elvengard 38/1 (universal Seria's Room) when present.
	if a, ok := s.Catalog.Areas[catalog.AreaKey(38, 1)]; ok && a.SeriaReturnWarp && len(a.Walkable) > 0 {
		return a, true
	}
	var best catalog.WorldArea
	found := false
	for _, a := range s.Catalog.Areas {
		if !a.SeriaReturnWarp || len(a.Walkable) == 0 {
			continue
		}
		if !found || a.MinimumLevel < best.MinimumLevel || (a.MinimumLevel == best.MinimumLevel && (a.Town < best.Town || (a.Town == best.Town && a.Area < best.Area))) {
			best = a
			found = true
		}
	}
	return best, found
}

func preferSeriaArea(cand, cur catalog.WorldArea) bool {
	if cand.SeriaReturnWarp != cur.SeriaReturnWarp {
		return cand.SeriaReturnWarp
	}
	if (cand.Kind == "[gate]") != (cur.Kind == "[gate]") {
		return cand.Kind == "[gate]"
	}
	return cand.Area < cur.Area
}

func isSeriaRoomArea(a catalog.WorldArea) bool {
	if len(a.Walkable) == 0 {
		return false
	}
	if a.SeriaReturnWarp {
		return true
	}
	mp := strings.ToLower(strings.ReplaceAll(a.MapPath, "\\", "/"))
	base := path.Base(mp)
	if strings.Contains(mp, "seria") {
		return true
	}
	if strings.HasPrefix(base, "gate_") || strings.HasPrefix(base, "(f)gate_") || base == "gate.map" {
		return true
	}
	if a.Kind == "[gate]" {
		r := a.Walkable[0]
		if r[0] >= 350 && r[0] <= 520 && r[1] >= 110 && r[1] <= 210 && r[2] >= 140 && r[2] <= 200 && r[3] >= 150 && r[3] <= 240 {
			return true
		}
	}
	return false
}

func areaHasPortalTo(a catalog.WorldArea, town, area uint32) bool {
	for _, p := range a.Portals {
		if p.Town == town && p.Area == area {
			return true
		}
	}
	return false
}

func inReturnWarpBounds(a catalog.WorldArea, x, y uint16) bool {
	return inReturnWarpBoundsWithMargin(a, x, y, 0)
}

func inReturnWarpBoundsWithMargin(a catalog.WorldArea, x, y, margin uint16) bool {
	for _, rw := range a.ReturnWarpBounds {
		if Contains(rw, x, y, margin) {
			return true
		}
	}
	return false
}

// ResolveSeriaReturnTown resolves the destination town for CMD 1418 (0x58a) when
// exiting Seria's Room via its bottom exit trigger, healing Return via LastSeria
// or the nearest client-supported seriaroomwarpinfo.etc town when needed.
func (s *Service) ResolveSeriaReturnTown(level byte, pos storage.WorldPosition, owner ...QuestAccess) (uint32, storage.WorldPosition, bool, error) {
	src, ok := s.Catalog.Areas[catalog.AreaKey(pos.Town, pos.Area)]
	if !ok || !isSeriaRoomArea(src) {
		return 0, pos, false, errors.New("not in a Seria room")
	}
	if src.SeriaReturnWarp {
		if pos.Return != nil && isClientSeriaWarpTown(pos.Return.Town) {
			return pos.Return.Town, pos, false, nil
		}
		if pos.LastSeria != nil && pos.LastSeria.Return != nil && isClientSeriaWarpTown(pos.LastSeria.Return.Town) {
			healed := pos
			healed.Return = cloneWorldReturn(pos.LastSeria.Return)
			return healed.Return.Town, healed, true, nil
		}
		if pos.Return != nil && pos.Return.Town != 0 {
			if warpRet, ok := s.nearestSeriaWarpReturn(level, pos.Return.Town, owner...); ok {
				healed := pos
				healed.Return = warpRet
				healed.LastSeria = &storage.WorldSeriaAnchor{
					Town:   pos.Town,
					Area:   pos.Area,
					Return: cloneWorldReturn(warpRet),
				}
				return warpRet.Town, healed, true, nil
			}
		}
	}
	town, err := s.SeriaReturnTown(pos)
	return town, pos, false, err
}

// SeriaReturnTown resolves the destination town for CMD 1418 (0x58a) when exiting
// Seria's Room via its bottom exit trigger.
func (s *Service) SeriaReturnTown(pos storage.WorldPosition) (uint32, error) {
	src, ok := s.Catalog.Areas[catalog.AreaKey(pos.Town, pos.Area)]
	if !ok || !isSeriaRoomArea(src) {
		return 0, errors.New("not in a Seria room")
	}
	if src.SeriaReturnWarp && pos.Return != nil && pos.Return.Town != 0 {
		return pos.Return.Town, nil
	}
	for _, p := range src.Portals {
		if p.Town != 0 {
			return p.Town, nil
		}
	}
	if pos.Town != 0 {
		return pos.Town, nil
	}
	return 0, errors.New("seria return town unresolved")
}

// nearSeriaWarpGate reports whether (x, y) is near the right-side Warp Gate
// ("传送阵") alcove of a Seria's Room map (in standard US100 Seria maps, the
// rightmost walkable rectangles span x=[711..981], y=[224..349]).
func nearSeriaWarpGate(a catalog.WorldArea, x, y, margin uint16) bool {
	if len(a.Walkable) == 0 {
		return false
	}
	var maxRight int64
	for _, r := range a.Walkable {
		if r[2] >= 0 && r[3] >= 0 {
			if right := int64(r[0]) + int64(r[2]); right > maxRight {
				maxRight = right
			}
		}
	}
	if maxRight == 0 {
		return false
	}
	if int64(int16(x)) < maxRight-270-int64(margin) {
		return false
	}
	for _, r := range a.Walkable {
		if Contains(r, x, y, margin) {
			return true
		}
	}
	return false
}

func seriaSpawnPoint(a catalog.WorldArea) (uint16, uint16, bool) {
	if len(a.Walkable) == 0 {
		return 0, 0, false
	}
	r := a.Walkable[0]
	if r[2] < 0 || r[3] < 0 {
		return 0, 0, false
	}
	x := r[0] + r[2]/2
	y := r[1] + (r[3]*2)/3
	// Keep spawn cleanly above any bottom return-warp trigger rectangle.
	for _, rw := range a.ReturnWarpBounds {
		if y >= rw[1] && rw[1]-12 >= r[1] {
			y = rw[1] - 12
		}
	}
	if x >= 0 && y >= 0 && x <= 65535 && y <= 65535 && Walkable(a, uint16(x), uint16(y)) {
		return uint16(x), uint16(y), true
	}
	cx, cy := r[0]+r[2]/2, r[1]+r[3]/2
	if cx >= 0 && cy >= 0 && cx <= 65535 && cy <= 65535 && Walkable(a, uint16(cx), uint16(cy)) {
		return uint16(cx), uint16(cy), true
	}
	return 0, 0, false
}

func nearestWalkable(a catalog.WorldArea, tx, ty int32) (uint16, uint16, bool) {
	if tx >= -32768 && ty >= -32768 && tx <= 32767 && ty <= 32767 && Walkable(a, uint16(int16(tx)), uint16(int16(ty))) {
		return uint16(int16(tx)), uint16(int16(ty)), true
	}
	for _, r := range a.Walkable {
		if r[2] < 0 || r[3] < 0 {
			continue
		}
		x := tx
		if x < r[0] {
			x = r[0]
		} else if x > r[0]+r[2] {
			x = r[0] + r[2]
		}
		y := ty
		if y < r[1] {
			y = r[1]
		} else if y > r[1]+r[3] {
			y = r[1] + r[3]
		}
		if x >= -32768 && y >= -32768 && x <= 32767 && y <= 32767 && Walkable(a, uint16(int16(x)), uint16(int16(y))) {
			return uint16(int16(x)), uint16(int16(y)), true
		}
	}
	return 0, 0, false
}

func sameWorldPosition(a, b storage.WorldPosition) bool {
	if a.Town != b.Town || a.Area != b.Area || a.X != b.X || a.Y != b.Y {
		return false
	}
	if (a.Return == nil) != (b.Return == nil) {
		return false
	}
	if a.Return != nil && *a.Return != *b.Return {
		return false
	}
	if (a.LastSeria == nil) != (b.LastSeria == nil) {
		return false
	}
	if a.LastSeria != nil {
		if a.LastSeria.Town != b.LastSeria.Town || a.LastSeria.Area != b.LastSeria.Area {
			return false
		}
		if (a.LastSeria.Return == nil) != (b.LastSeria.Return == nil) {
			return false
		}
		if a.LastSeria.Return != nil && *a.LastSeria.Return != *b.LastSeria.Return {
			return false
		}
	}
	return true
}

func inPortalBounds(a catalog.WorldArea, x, y uint16) bool {
	for _, p := range a.Portals {
		if p.Bounds[2] > 0 && p.Bounds[3] > 0 && Contains(p.Bounds, x, y, 0) {
			return true
		}
	}
	return false
}

func nearDestinationEntry(dest catalog.WorldArea, x, y uint16) bool {
	for _, p := range dest.Portals {
		if Contains(p.Bounds, x, y, 64) {
			return true
		}
	}
	for _, r := range dest.Walkable {
		if Contains(r, x, y, 80) {
			return true
		}
	}
	return false
}

func checkSourceAreaQuests(a catalog.WorldArea, status map[uint16]string, ep *catalog.EpisodeTown) error {
	hasOffQuest := false
	for _, t := range a.Definition {
		if t.Type == 3 && t.Text == "[off quest]" {
			hasOffQuest = true
			break
		}
	}
	found := false
	for i := 0; i < len(a.Definition); i++ {
		t := a.Definition[i]
		if t.Type != 3 || (t.Text != "[need quest]" && t.Text != "[need quest or]" && t.Text != "[in progress quest]" && t.Text != "[except quest]" && t.Text != "[off quest]") {
			continue
		}
		found = true
		matched, count := false, 0
		end := "[/" + t.Text[1:]
		for i++; i < len(a.Definition) && a.Definition[i].Type != 3; i++ {
			v := a.Definition[i]
			if v.Type != 0 || v.Value <= 0 || v.Value >= 40000 {
				return fmt.Errorf("unsupported %s identity", t.Text)
			}
			var ok bool
			switch t.Text {
			case "[except quest]", "[off quest]":
				ok = status[uint16(v.Value)] != "completed"
				if !ok {
					return fmt.Errorf("area blocked by completed quest %d", v.Value)
				}
			case "[in progress quest]":
				if hasOffQuest {
					ok = status[uint16(v.Value)] == "accepted" || status[uint16(v.Value)] == "completed"
				} else {
					ok = status[uint16(v.Value)] == "accepted"
				}
			default:
				ok = status[uint16(v.Value)] == "completed"
				if !ok && t.Text != "[need quest or]" {
					return fmt.Errorf("area requires quest %d completed", v.Value)
				}
			}
			matched = matched || ok
			count++
		}
		if t.Text == "[in progress quest]" && !matched && ep != nil && len(ep.GuideQuests) > 0 {
			for _, gq := range ep.GuideQuests {
				if status[gq] == "accepted" {
					matched = true
					break
				}
			}
			if !matched && len(ep.GuideQuests) == 2 && ep.GuideQuests[0] < ep.GuideQuests[1] {
				for gq := ep.GuideQuests[0]; gq <= ep.GuideQuests[1]; gq++ {
					if status[gq] == "accepted" {
						matched = true
						break
					}
				}
			}
		}
		if i >= len(a.Definition) || a.Definition[i].Text != end || count == 0 || !matched {
			return fmt.Errorf("area quest condition not met: %s", t.Text)
		}
	}
	if !found {
		return fmt.Errorf("area lacks resolvable quest conditions")
	}
	return nil
}
