package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"time"
)

type worldSession struct {
	service                   *world.Service
	account                   int64
	role                      storage.Character
	level                     byte
	state                     storage.WorldState
	flags                     [3]byte
	dungeons                  *catalog.DungeonCatalog
	dungeonPVF                *pvfDungeonResolver
	activeDungeonCatalog      *catalog.DungeonCatalog
	tutorials                 *catalog.TutorialCatalog
	tutorialDungeons          *catalog.DungeonCatalog
	professions               catalog.Characters
	inTutorial                bool
	fatigue                   *character.FatigueService
	characters                *character.Service
	vaults                    *inventory.VaultService
	quests                    *quest.Service
	titleBook                 *catalog.TitleBookCatalog
	expertJob                 *catalog.ExpertJobCatalog
	monsterCollection         *catalog.MonsterCollectionCatalog
	epicPiece                 *catalog.EpicPieceCatalog
	mcRand                    func(int) int
	progression               *character.ProgressionService
	loot                      *loot.Service
	drops                     *loot.Session
	deathSent                 map[uint16]bool
	activeDungeon             *dungeon.Session
	selectingDungeon          bool
	wornScenePending          bool
	dungeonStatusSynced       bool
	completionSent            bool
	resultSent                bool
	tournamentReward          *tournamentRewardState
	pendingAppearanceSync     bool
	cardPlan                  *loot.CardPlan
	cardScrolled              bool
	cardLayoutSent            bool
	cardReceipt               *loot.CardReceipt
	paidCardReceipt           *loot.CardReceipt
	answeredQuests            map[uint16]bool
	soloPartyBootstrap        bool
	soloPartyReady            bool
	channelCtx                [2]byte
	gateSet                   gateSetOptions
	eventsPath                string
	aiPolicyPath              string
	lastSyncedCera            uint64
	lastSyncedMileage         uint64
	lastSyncedFatigue         [3]uint16
	lastSyncedPremium         map[byte]uint64
	lastSyncedPremiumInit     bool
	lastSyncedEvents          string
	lastSyncedPassSig         string
	lastSyncedAISig           string
	lastSyncedCompletedQuests int
	lastSyncedCompletedInit   bool
	eventLastTickAt           time.Time

	summerLastTick                 time.Time
	summerSeason, summerLastStatus string
	summerMailboxCandidate         bool // queue 612 rewards for the disposable batch inbox
	legacyPassMailFlows            []storage.LegacyPassFlow
	townAuctionEnabled             bool // merge town material auction deliveries into unified mailbox
	townAuctionAI                  *townAuctionAIMarket
	lastKnownMailIDs               map[uint64]struct{}
	mailTrackerInit                bool

	halloween                 *halloweenRuntime
	halloweenPermit           halloweenGatePermit
	halloweenRunSeason        string
	halloweenNextProgressPoll time.Time
	halloweenLastProgress     string
	spacetime                 *spacetimeRuntime
	spacetimePermit           spacetimeGatePermit
	spacetimeRunSeason        string
	spacetimeRunStage         uint8
	spacetimeLastSeason       string
	spacetimeLastStage        uint8
	lotus                     *lotusRuntime
	lotusBinding              string
	lotusLastProgress         string
	lotusPollAt               time.Time
	lotusTokenBalance         uint32
	lotusLab                  *lotusLabView
	lotusLabPeerVerified      bool // derived from the accepted loopback socket, not from the account or a packet
	wisdom                    *wisdomRuntime
	wisdomPlay                wisdomCursor
	wisdomEntryPermit         wisdomEntryPermit
	wisdomEntryRun            string
	wisdomTerminalPickup      *wisdomReplayPickupScene
	wisdomTerminalArcade      *wisdomWorldArcade
	wisdomNativeArcadeTap     *wisdomNativeArcadeTap
	pendingPeerHellTickets    map[*worldSession][]outboundPacket
	pixelOpenView             pixelActivityReplay
	pixelWorldFight           *pixelEncounterReplay
	pixelOpenedDay            string
	pixelNativeSelfTap        *pixelNativeSelfTap
	legacyBatchPreview        bool
	legacyScheduleOverlay     *events.Policy
	legacyNativeTraceCount    uint16 // per connection; does not reset on role switch
	loginCipherKey            uint32
	hasLoginCipherKey         bool
	channelType               uint32
	arena                     *arenaSessionState
	dnlFishRod                uint32
	dnlFishBait               uint32
	dnlActiveLandmarkMsg      [41]byte
	disguiseType              byte
	disguiseIndex             uint32
	disguiseItem              uint32
	pendingGuildName          string
	pendingGuildPromote       string

	hub            *worldHub
	conn           net.Conn
	pushPacket     func(kind byte, id uint16, payload []byte) error
	localIP        [4]byte
	remoteIP       [4]byte
	cachedBasic    []byte
	cachedAddition []byte
	party          *multiParty

	ai *worldAIState
}

func (w *worldSession) setLoginCipherKey(key uint32) {
	if w == nil {
		return
	}
	w.loginCipherKey = key
	w.hasLoginCipherKey = true
}

func (w *worldSession) effectivePlayerP2PCipherKey() uint32 {
	if w != nil && w.hasLoginCipherKey {
		return w.loginCipherKey
	}
	if w != nil {
		return peerP2PCipherKey(w.role.WireID)
	}
	return dfoUDPDefaultKey
}

// worldAIState is held by pointer so worldSession value copies (card_flow
// preflight, tests) never copy a sync.Mutex and share one AI roster/party.
type worldAIState struct {
	mu          sync.Mutex
	townAI      *townAIManager
	inParty     bool
	party       []uint16
	leaderActor uint16
	allies      map[uint16]uint16
	friends     map[uint16]string
	clubFriends map[uint16]string
	blacklist   map[string]byte
	viewActive  bool
	viewTown    uint32
	viewArea    uint32
	playerX     uint16 // last town position mirrored under mu for the movement ticker goroutine
	playerY     uint16
}

func (w *worldSession) aiState() *worldAIState {
	if w.ai == nil {
		w.ai = &worldAIState{}
	}
	return w.ai
}

func (w *worldSession) dmarketSpawnPosition() storage.WorldPosition {
	if w != nil && w.service != nil {
		for _, area := range []uint32{1, 0} {
			if a, ok := w.service.Catalog.Areas[catalog.AreaKey(90, area)]; ok {
				for _, r := range a.Walkable {
					if r[2] > 0 && r[3] > 0 {
						cx := r[0] + r[2]/2
						cy := r[1] + r[3]/2
						if cx >= 0 && cy >= 0 && cx <= 65535 && cy <= 65535 {
							return storage.WorldPosition{Town: 90, Area: area, X: uint16(cx), Y: uint16(cy)}
						}
					}
				}
				return storage.WorldPosition{Town: 90, Area: area, X: 600, Y: 320}
			}
		}
	}
	return storage.WorldPosition{Town: 90, Area: 1, X: 600, Y: 320}
}

func (w *worldSession) isDMarketSession() bool {
	return w != nil && (w.channelType == 70 || w.state.Position.Town == 90)
}

func isPvPChannelType(chType uint32) bool {
	switch chType {
	case 4, 5, 7, 8, 9, 10, 13, 14, 20, 31, 34, 35:
		return true
	}
	return false
}

func (w *worldSession) isArenaSession() bool {
	return w != nil && (isPvPChannelType(w.channelType) || w.state.Position.Town == 10)
}

func (w *worldSession) arenaSpawnPosition() storage.WorldPosition {
	if w != nil && w.service != nil {
		for _, area := range []uint32{1, 0} {
			if a, ok := w.service.Catalog.Areas[catalog.AreaKey(10, area)]; ok {
				for _, r := range a.Walkable {
					if r[2] > 0 && r[3] > 0 {
						cx := r[0] + r[2]/2
						cy := r[1] + r[3]/2
						if cx >= 0 && cy >= 0 && cx <= 65535 && cy <= 65535 {
							return storage.WorldPosition{Town: 10, Area: area, X: uint16(cx), Y: uint16(cy)}
						}
					}
				}
				return storage.WorldPosition{Town: 10, Area: area, X: 809, Y: 413}
			}
		}
	}
	return storage.WorldPosition{Town: 10, Area: 1, X: 809, Y: 413}
}

func specialChannelTownID(chType uint32) (uint32, bool) {
	switch chType {
	case 70:
		return 90, true // Avatar Market
	case 50:
		return 59, true // Prey Raid
	case 63:
		return 60, true // Oculus (Ashy Graveyard)
	case 67:
		return 83, true // Siroco Raid
	case 72:
		return 92, true // Mountain of Exile (Chantri)
	case 73:
		return 85, true // Black Purgatory
	case 76, 78:
		return 98, true // Ozma Raid / Guide
	case 80:
		return 141, true // Noblesse Code
	case 81:
		return 146, true // Ispins Legion
	case 82, 83:
		return 152, true // Bakal Raid / Pre-Bakal
	}
	if isPvPChannelType(chType) {
		return 10, true // Arena Lobby
	}
	return 0, false
}

func isEphemeralTownID(town uint32) bool {
	switch town {
	case 10, 59, 60, 83, 85, 90, 92, 98, 136, 141, 146, 150, 152, 161:
		return true
	}
	return false
}

func (w *worldSession) specialTownSpawnPosition(townID uint32) storage.WorldPosition {
	if w != nil && w.service != nil {
		for _, area := range []uint32{1, 0} {
			if a, ok := w.service.Catalog.Areas[catalog.AreaKey(townID, area)]; ok {
				for _, r := range a.Walkable {
					if r[2] > 0 && r[3] > 0 {
						cx := r[0] + r[2]/2
						cy := r[1] + r[3]/2
						if cx >= 0 && cy >= 0 && cx <= 65535 && cy <= 65535 {
							return storage.WorldPosition{Town: townID, Area: area, X: uint16(cx), Y: uint16(cy)}
						}
					}
				}
				return storage.WorldPosition{Town: townID, Area: area, X: 600, Y: 320}
			}
		}
	}
	return storage.WorldPosition{Town: townID, Area: 1, X: 600, Y: 320}
}

func (w *worldSession) isEphemeralTownPosition(town uint32) bool {
	if w == nil {
		return false
	}
	if _, ok := specialChannelTownID(w.channelType); ok {
		return true
	}
	return isEphemeralTownID(town)
}

func (w *worldSession) enter(role storage.Character, spawn storage.WorldPosition) error {
	w.stopPixelNativeSelfTap()
	w.stopWisdomNativeArcadeTap()
	var state character.State
	if e := json.Unmarshal(role.State, &state); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e := w.stopWisdom(ctx); e != nil {
		return e
	}
	if e := w.stopLotusWorldLab(ctx, time.Now()); e != nil {
		return e
	}
	saved, e := w.service.Enter(ctx, w.account, role.ID, state.Level, spawn)
	if e != nil {
		return e
	}
	if w.channelType == 70 {
		// Override to Avatar Market (Town 90) in memory only so normal-channel
		// persisted coordinates are never clobbered.
		saved.Position = w.dmarketSpawnPosition()
	} else if isPvPChannelType(w.channelType) {
		// Override to Arena Lobby (Town 10) in memory only so normal-channel
		// persisted coordinates are never clobbered.
		saved.Position = w.arenaSpawnPosition()
	} else if specialTown, ok := specialChannelTownID(w.channelType); ok {
		// Override to special/raid channel town in memory only so normal-channel
		// persisted coordinates are never clobbered.
		saved.Position = w.specialTownSpawnPosition(specialTown)
	} else if isEphemeralTownID(saved.Position.Town) {
		// Recover automatically if a character ever had an ephemeral special/raid/arena/homestead town persisted.
		if healed, saveErr := w.service.Store.SaveWorld(ctx, w.account, role.ID, saved, spawn); saveErr == nil {
			saved = healed
		} else {
			saved.Position = spawn
		}
	}
	if w.role.ID != 0 && !w.summerLastTick.IsZero() {
		w.syncSummerAttendance(w.eventPolicy(), time.Now(), false)
	}
	w.role, w.level, w.state = role, state.Level, saved
	w.arena = nil
	w.clearDisguiseState()
	w.summerLastTick, w.summerSeason, w.summerLastStatus = time.Time{}, "", ""
	w.halloweenPermit = halloweenGatePermit{}
	w.halloweenRunSeason = ""
	w.spacetimePermit, w.spacetimeRunSeason = spacetimeGatePermit{}, ""
	w.spacetimeRunStage, w.spacetimeLastSeason, w.spacetimeLastStage = 0, "", 0
	w.wisdomEntryPermit, w.wisdomEntryRun = wisdomEntryPermit{}, ""
	w.wisdomTerminalPickup, w.wisdomTerminalArcade = nil, nil
	w.pixelOpenView = pixelActivityReplay{}
	w.pixelWorldFight, w.pixelOpenedDay = nil, ""
	w.lotusBinding, w.lotusLastProgress, w.lotusPollAt = "", "", time.Time{}
	w.lotusTokenBalance = 0
	w.halloweenNextProgressPoll, w.halloweenLastProgress = time.Time{}, ""
	w.activeDungeon = nil
	w.activeDungeonCatalog = nil
	w.wornScenePending = true
	w.dungeonStatusSynced = false
	w.soloPartyReady = false
	w.selectingDungeon = false
	w.completionSent = false
	w.resultSent = false
	w.tournamentReward = nil
	w.resetCards()
	w.answeredQuests = nil
	w.drops = nil
	w.deathSent = nil
	st := w.aiState()
	st.mu.Lock()
	st.inParty = false
	st.party = nil
	st.leaderActor = 0
	st.allies = nil
	st.viewActive = true
	st.viewTown = saved.Position.Town
	st.viewArea = saved.Position.Area
	st.playerX, st.playerY = saved.Position.X, saved.Position.Y
	w.ensureTownAILocked()
	st.mu.Unlock()
	w.refreshTownAIForCurrentArea()
	return nil
}

func (w *worldSession) ensureTownAILocked() *townAIManager {
	st := w.aiState()
	if st.townAI != nil {
		st.townAI.SetChannelContext(w.channelCtx)
		if w != nil && w.characters != nil && w.characters.Learning != nil {
			st.townAI.SetLearningCatalog(w.characters.Learning)
		}
		return st.townAI
	}
	var eqCat *inventory.EquipmentCatalog
	if w.characters != nil {
		eqCat = w.characters.Equipment
	}
	st.townAI = newTownAIManager(eqCat, w.professions, time.Now().UnixNano())
	st.townAI.SetChannelContext(w.channelCtx)
	if w != nil && w.characters != nil && w.characters.Learning != nil {
		st.townAI.SetLearningCatalog(w.characters.Learning)
	}
	return st.townAI
}

func (w *worldSession) currentAreaWalkableAndSeria(town, area uint32) ([][4]int32, bool) {
	if w == nil || w.service == nil {
		return nil, false
	}
	a, ok := w.service.Catalog.Areas[catalog.AreaKey(town, area)]
	if !ok {
		return nil, false
	}
	_, isEpisode := w.service.Catalog.EpisodeTowns[town]
	isSeria := a.SeriaReturnWarp || strings.Contains(strings.ToLower(a.MapPath), "seria") || town == 136 || isEpisode
	return a.Walkable, isSeria
}

func (w *worldSession) setTownAIView(active bool, town, area uint32) {
	if w == nil {
		return
	}
	st := w.aiState()
	st.mu.Lock()
	st.viewActive = active
	st.viewTown = town
	st.viewArea = area
	st.playerX, st.playerY = w.state.Position.X, w.state.Position.Y
	st.mu.Unlock()
}

func (w *worldSession) delayTownAIArrival(d time.Duration) {
	if w == nil || d <= 0 {
		return
	}
	st := w.ai
	if st == nil {
		return
	}
	st.mu.Lock()
	if st.townAI != nil {
		st.townAI.DelayNextArrival(time.Now().Add(d).UnixMilli())
	}
	st.mu.Unlock()
}

func (w *worldSession) aiPolicy() events.AIPolicy {
	if w == nil || w.aiPolicyPath == "" {
		return events.DefaultAIPolicy()
	}
	return events.LoadAIPolicyBestEffort(w.aiPolicyPath)
}

func extractAreaPOIs(a catalog.WorldArea) []townAreaPOI {
	return extractAreaPOIsWithCatalog(a, nil)
}

func isSeriaWorldArea(a catalog.WorldArea) bool {
	return a.SeriaReturnWarp || strings.Contains(strings.ToLower(a.MapPath), "seria")
}

func extractAreaPOIsWithCatalog(a catalog.WorldArea, cat *catalog.WorldCatalog) []townAreaPOI {
	var pois []townAreaPOI
	addUnique := func(poi townAreaPOI) {
		for _, existing := range pois {
			dx := int32(existing.X) - int32(poi.X)
			dy := int32(existing.Y) - int32(poi.Y)
			if dx*dx+dy*dy < 35*35 {
				return
			}
		}
		pois = append(pois, poi)
	}

	cells := a.Map.Cells
	inNPC := false
	for i := 0; i < len(cells); i++ {
		if cells[i].Type == 3 {
			inNPC = cells[i].Text == "[NPC]"
			continue
		}
		if !inNPC || i+4 >= len(cells) {
			continue
		}
		if cells[i].Type == 0 && cells[i+1].Type == 6 && cells[i+2].Type == 0 && cells[i+3].Type == 0 && cells[i+4].Type == 0 {
			nx, ny := clampPointToWalkable(a.Walkable, cells[i+2].Value, cells[i+3].Value+32, nil)
			addUnique(townAreaPOI{X: nx, Y: ny, Kind: 1})
			i += 4
		}
	}

	for _, portal := range a.Portals {
		b := portal.Bounds
		if b[2] <= 0 && b[3] <= 0 {
			continue
		}
		px := b[0] + b[2]/2
		py := b[1] + b[3]/2
		trigX, trigY := clampPointToWalkable(a.Walkable, px, py, nil)
		cx, cy := trigX, trigY
		idx, ix, iy := nearestWalkableRectIndex(a.Walkable, int32(cx), int32(cy))
		if idx >= 0 {
			r := a.Walkable[idx]
			midX := r[0] + r[2]/2
			midY := r[1] + r[3]/2
			dx := midX - ix
			dy := midY - iy
			if dx > 50 {
				dx = 50
			} else if dx < -50 {
				dx = -50
			}
			if dy > 24 {
				dy = 24
			} else if dy < -24 {
				dy = -24
			}
			cx, cy = clampPointToWalkable(a.Walkable, ix+dx, iy+dy, nil)
		}
		poi := townAreaPOI{
			X:       cx,
			Y:       cy,
			Kind:    2,
			PortalX: trigX,
			PortalY: trigY,
		}
		if cat != nil {
			if dest, ok := cat.Areas[catalog.AreaKey(portal.Town, portal.Area)]; ok && len(dest.Walkable) > 0 && !isSeriaWorldArea(dest) {
				destX, destY := clampPointToWalkable(dest.Walkable, dest.Walkable[0][0]+dest.Walkable[0][2]/2, dest.Walkable[0][1]+dest.Walkable[0][3]/2, nil)
				for _, ret := range dest.Portals {
					if ret.Town == a.Town && ret.Area == a.Area && (ret.Bounds[2] > 0 || ret.Bounds[3] > 0) {
						rpx := ret.Bounds[0] + ret.Bounds[2]/2
						rpy := ret.Bounds[1] + ret.Bounds[3]/2
						rx, ry := clampPointToWalkable(dest.Walkable, rpx, rpy, nil)
						ridx, rix, riy := nearestWalkableRectIndex(dest.Walkable, int32(rx), int32(ry))
						if ridx >= 0 {
							rr := dest.Walkable[ridx]
							rdx := rr[0] + rr[2]/2 - rix
							rdy := rr[1] + rr[3]/2 - riy
							if rdx > 40 {
								rdx = 40
							} else if rdx < -40 {
								rdx = -40
							}
							if rdy > 20 {
								rdy = 20
							} else if rdy < -20 {
								rdy = -20
							}
							destX, destY = clampPointToWalkable(dest.Walkable, rix+rdx, riy+rdy, nil)
						} else {
							destX, destY = rx, ry
						}
						break
					}
				}
				poi.CanCrossMap = true
				poi.DestTown = portal.Town
				poi.DestArea = portal.Area
				poi.DestX = destX
				poi.DestY = destY
			}
		}
		addUnique(poi)
	}
	return pois
}

func (w *worldSession) ensureAreaPOIsLocked(mgr *townAIManager, town, area uint32) {
	if w == nil || mgr == nil || w.service == nil || mgr.HasAreaPOIs(town, area) {
		return
	}
	if a, ok := w.service.Catalog.Areas[catalog.AreaKey(town, area)]; ok {
		mgr.SetAreaPOIs(town, area, extractAreaPOIsWithCatalog(a, &w.service.Catalog))
	}
}

func (w *worldSession) refreshTownAIForCurrentArea() []*townAIPlayer {
	if w == nil || w.isDMarketSession() || w.isArenaSession() {
		return nil
	}
	p := w.state.Position
	walkable, isSeria := w.currentAreaWalkableAndSeria(p.Town, p.Area)
	townCfg := w.aiPolicy().Town
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.viewActive = true
	st.viewTown, st.viewArea = p.Town, p.Area
	st.playerX, st.playerY = p.X, p.Y
	mgr := w.ensureTownAILocked()
	w.ensureAreaPOIsLocked(mgr, p.Town, p.Area)
	return mgr.EnsureAreaPopulationWithConfig(p.Town, p.Area, p.X, p.Y, walkable, isSeria, st.party, townCfg)
}

func (w *worldSession) townAIUserInfoPackets() ([]outboundPacket, error) {
	if w == nil || w.isDMarketSession() || w.isArenaSession() {
		return nil, nil
	}
	p := w.state.Position
	walkable, isSeria := w.currentAreaWalkableAndSeria(p.Town, p.Area)
	townCfg := w.aiPolicy().Town
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	mgr := w.ensureTownAILocked()
	w.ensureAreaPOIsLocked(mgr, p.Town, p.Area)
	visible := mgr.EnsureAreaPopulationWithConfig(p.Town, p.Area, p.X, p.Y, walkable, isSeria, st.party, townCfg)
	return mgr.UserInfoPackets(visible, w.channelCtx)
}

func (w *worldSession) tickTownAIMovement(now time.Time) []outboundPacket {
	if w == nil || w.isDMarketSession() || w.isArenaSession() || (w.arena != nil && w.arena.Room != nil) {
		return nil
	}
	st := w.ai
	if st == nil {
		return nil
	}
	townCfg := w.aiPolicy().Town
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.viewActive || st.townAI == nil {
		return nil
	}
	w.ensureAreaPOIsLocked(st.townAI, st.viewTown, st.viewArea)
	walkable, isSeria := w.currentAreaWalkableAndSeria(st.viewTown, st.viewArea)
	return st.townAI.TickMovementWithPlayer(st.viewTown, st.viewArea, walkable, isSeria, st.party, true, st.playerX, st.playerY, now, townCfg)
}

func (w *worldSession) tickPartyAIFollowOnMove(now time.Time) []outboundPacket {
	if w == nil {
		return nil
	}
	st := w.ai
	if st == nil {
		return nil
	}
	townCfg := w.aiPolicy().Town
	px, py := w.state.Position.X, w.state.Position.Y
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.viewActive || st.townAI == nil || len(st.party) == 0 {
		return nil
	}
	walkable, _ := w.currentAreaWalkableAndSeria(st.viewTown, st.viewArea)
	return st.townAI.TickPartyFollow(st.viewTown, st.viewArea, walkable, st.party, px, py, now, townCfg)
}
func (w *worldSession) questAccess() world.QuestAccess {
	return world.QuestAccess{Account: w.account, Character: w.role.ID}
}
func (w *worldSession) areaPayload() ([]byte, error) {
	p := w.state.Position
	player := protocol.AreaUser{ActorServerID: w.role.WireID, X: p.X, Y: p.Y, Flags: w.flags}
	realPeers := w.realPeerAreaUsers()
	if w.isDMarketSession() || w.isArenaSession() {
		users := make([]protocol.AreaUser, 0, 1+len(realPeers))
		users = append(users, player)
		users = append(users, realPeers...)
		return protocol.AreaUsers(p.Town, p.Area, users)
	}
	walkable, isSeria := w.currentAreaWalkableAndSeria(p.Town, p.Area)
	townCfg := w.aiPolicy().Town
	st := w.aiState()
	st.mu.Lock()
	defer st.mu.Unlock()
	mgr := w.ensureTownAILocked()
	w.ensureAreaPOIsLocked(mgr, p.Town, p.Area)
	visible := mgr.EnsureAreaPopulationWithConfig(p.Town, p.Area, p.X, p.Y, walkable, isSeria, st.party, townCfg)
	if len(realPeers) == 0 {
		return mgr.AreaUsers(player, visible, p.Town, p.Area)
	}
	users := make([]protocol.AreaUser, 0, 1+len(realPeers)+len(visible))
	users = append(users, player)
	users = append(users, realPeers...)
	for _, ai := range visible {
		if ai == nil {
			continue
		}
		users = append(users, protocol.AreaUser{
			ActorServerID: ai.ActorID,
			X:             ai.X,
			Y:             ai.Y,
			Flags:         ai.Flags,
		})
	}
	return protocol.AreaUsers(p.Town, p.Area, users)
}
func (w *worldSession) userAreaPayload() ([]byte, error) {
	p := w.state.Position
	return protocol.UserArea(p.Town, p.Area, protocol.AreaUser{ActorServerID: w.role.WireID, X: p.X, Y: p.Y, Flags: w.flags})
}
func (w *worldSession) handle(id uint16, p []byte, send func(byte, uint16, []byte) error, event func(map[string]any)) error {
	if w.role.ID == 0 {
		return errors.New("world request before character selection")
	}
	old := w.state
	next := old.Position
	var moveMotion byte
	var moveSpeed uint16
	var isSeriaWarp bool
	switch id {
	case 35:
		r, e := protocol.DecodePositionRequest(p)
		if e != nil {
			return e
		}
		next.X, next.Y = r.X, r.Y
		moveMotion, moveSpeed = r.Motion, r.Speed
		if e = w.service.ValidateInAreaMove(w.level, next); e != nil {
			return e
		}
	case 36:
		r, e := protocol.DecodeAreaChangeRequest(p)
		if e != nil {
			return e
		}
		isSeriaWarp = w.service.IsSeriaRightPortalWarp(old.Position, r)
		next, e = w.service.Transition(w.level, old.Position, r, w.questAccess())
		if e != nil {
			event(map[string]any{"kind": "area_refused", "town": r.Town, "area": r.Area, "x": r.X, "y": r.Y, "reason": e.Error()})
			// Code 8 is the native level refusal; code 4 reaches the generic refusal
			// and clears the client's in-flight transition at 145297a9b.
			code := uint16(4)
			if errors.Is(e, world.ErrLevel) {
				code = 8
			}
			refusal, err := protocol.AreaChangeFailure(code, r.Town, r.Area)
			if err != nil {
				return err
			}
			return send(1, 36, refusal)
		}
	default:
		return errors.New("unknown world request")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var saved storage.WorldState
	var e error
	if w.isEphemeralTownPosition(next.Town) {
		// Keep Avatar Market (Town 90) and Arena (Town 10) movement purely in
		// memory so returning to a normal channel restores the character's normal town.
		saved = old
		saved.Position = next
	} else {
		saved, e = w.service.Store.SaveWorld(ctx, w.account, w.role.ID, old, next)
		if e != nil {
			return e
		}
	}
	w.state = saved
	event(map[string]any{"kind": "world_position_saved", "character_id": w.role.ID, "position": next, "revision": saved.Revision, "request": id})
	if id == 36 {
		// Pause the Town AI background ticker while writing the area transition
		// batch so NOTI 22/23/2 frames cannot interleave before NOTI 24.
		w.setTownAIView(false, saved.Position.Town, saved.Position.Area)
		if old.Position.Town != saved.Position.Town || old.Position.Area != saved.Position.Area {
			w.closeOwnPersonalShopIfAny()
		}
		if w.hub != nil && (old.Position.Town != saved.Position.Town || old.Position.Area != saved.Position.Area) {
			w.hub.BroadcastAreaLeave(w, w.role.WireID, w.channelCtx, old.Position.Town, old.Position.Area)
		}
		if e = send(1, 36, protocol.AreaChangeSuccess()); e != nil {
			return e
		}
		// NOTI23 is a distinct transition stage: its self branch invokes
		// 146d12cd0 to refresh area-specific warp state and 144f400a0 for
		// area objectives. NOTI24 alone only populated the destination scene.
		userArea, e := w.userAreaPayload()
		if e != nil {
			return e
		}
		if e = send(0, 23, userArea); e != nil {
			return e
		}
		for _, pkt := range w.realPeerUserInfoPackets() {
			if e = send(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
				return e
			}
		}
		aiInfos, e := w.townAIUserInfoPackets()
		if e != nil {
			return e
		}
		for _, pkt := range aiInfos {
			if e = send(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
				return e
			}
		}
		payload, e := w.areaPayload()
		if e != nil {
			return e
		}
		if e = send(0, 24, payload); e != nil {
			return e
		}
		if partyPkts, perr := w.townPartyRestorePackets(); perr != nil {
			return perr
		} else {
			for _, pkt := range partyPkts {
				if e = send(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
					return e
				}
			}
		}
		if w.hub != nil && (old.Position.Town != saved.Position.Town || old.Position.Area != saved.Position.Area) {
			w.hub.BroadcastAreaEnter(w)
		}
		if shopPkt := w.townPersonalShopListPacket(); shopPkt != nil {
			if e = send(shopPkt.Kind, shopPkt.ID, shopPkt.Payload); e != nil {
				return e
			}
		}
		w.delayTownAIArrival(4 * time.Second)
		w.setTownAIView(w.activeDungeon == nil && !w.selectingDungeon, saved.Position.Town, saved.Position.Area)
		a := w.service.Catalog.Areas[catalog.AreaKey(next.Town, next.Area)]
		event(map[string]any{"kind": "area_change_sent", "town": next.Town, "area": next.Area, "map": a.Map.Path, "sha256": a.Map.SHA256, "client_acceptance": "pending"})
		if isSeriaWarp {
			for _, pkt := range w.onPassSeriaPortalWarp(time.Now()) {
				if e = send(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
					return e
				}
			}
		}
	} else {
		w.setTownAIView(w.activeDungeon == nil && !w.selectingDungeon, saved.Position.Town, saved.Position.Area)
		if w.hub != nil {
			w.hub.BroadcastTownMove(w, next.X, next.Y, moveMotion, moveSpeed)
		}
	}
	if err := w.settleProximityObjectives(ctx, send, event); err != nil {
		return err
	}
	if id == 35 {
		if w.activeDungeon == nil && !w.selectingDungeon {
			for _, pkt := range w.tickPartyAIFollowOnMove(time.Now()) {
				if e = send(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
					return e
				}
			}
		}
		return w.refreshWornAfterPosition(send, event)
	}
	return nil
}

// US224 may discard an inventory update before the local actor exists. The
// first accepted town position is a client-side readiness signal, unlike
// finishing the gateway's entry writes. Only replay once per town entry.
func (w *worldSession) refreshWornAfterPosition(send func(byte, uint16, []byte) error, event func(map[string]any)) error {
	if !w.wornScenePending || w.role.ID == 0 || w.activeDungeon != nil || w.selectingDungeon {
		return nil
	}
	p, avatars, err := inventory.AvatarSceneUpdate(w.role.State)
	if err != nil {
		return err
	}
	if len(p) > 0 {
		if err = send(0, 14, p); err != nil {
			return err
		}
		event(map[string]any{"kind": "town_avatar_slots_synced", "character_id": w.role.ID, "avatar_count": avatars, "plain_bytes": len(p)})
	}
	w.wornScenePending = false
	return nil
}

// Objectives decided by where the character stands settle after the move or
// transition is acknowledged: reaching a source rectangle, and standing at the
// NPC a quest names. Without this a [meet npc] or [reach the range] step stays
// pending forever and its whole chain halts, which reads in game as "the quest
// will not complete" and then "there are no further quests".
func (w *worldSession) settleProximityObjectives(ctx context.Context, send func(byte, uint16, []byte) error, event func(map[string]any)) error {
	if w.quests == nil || w.role.ID == 0 {
		return nil
	}
	advanced, e := w.quests.ProximityProgress(ctx, w.role, w.state.Position, func(npc uint32) ([2]uint16, bool) {
		return w.service.NPCPosition(w.state.Position, npc)
	})
	if e != nil {
		event(map[string]any{"kind": "quest_proximity_error", "character_id": w.role.ID, "error": e.Error()})
		return nil
	}
	if len(advanced) == 0 {
		return nil
	}
	active, e := w.quests.Active(ctx, w.role)
	if e != nil {
		return e
	}
	body, e := w.mergedQuestTriggers(active)
	if e != nil {
		return e
	}
	if e = send(0, 291, body); e != nil {
		return e
	}
	if body561, ok, err := w.mergedQuestTriggerUpdate(active); err == nil && ok {
		if e = send(0, protocol.NotiQuestTriggerUpdate, body561); e != nil {
			return e
		}
	}
	event(map[string]any{"kind": "quest_proximity_advanced", "character_id": w.role.ID, "quests": advanced, "position": w.state.Position})
	return nil
}

func (w *worldSession) handleSeriaReturnTown(send func(byte, uint16, []byte) error, event func(map[string]any)) error {
	if w.role.ID == 0 {
		return errors.New("seria return town before character selection")
	}
	town, healedPos, healed, err := w.service.ResolveSeriaReturnTown(w.level, w.state.Position, w.questAccess())
	if err != nil {
		event(map[string]any{"kind": "seria_return_town_refused", "character_id": w.role.ID, "position": w.state.Position, "reason": err.Error()})
		return send(1, protocol.CmdSeriaReturnTown, protocol.SeriaReturnTownRefused(4))
	}
	if healed {
		if !w.isEphemeralTownPosition(healedPos.Town) && w.service.Store != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			saved, saveErr := w.service.Store.SaveWorld(ctx, w.account, w.role.ID, w.state, healedPos)
			cancel()
			if saveErr == nil {
				w.state = saved
			} else {
				w.state.Position = healedPos
			}
		} else {
			w.state.Position = healedPos
		}
		event(map[string]any{"kind": "seria_return_town_healed", "character_id": w.role.ID, "town": town, "position": w.state.Position})
	}
	event(map[string]any{"kind": "seria_return_town_sent", "character_id": w.role.ID, "town": town, "position": w.state.Position})
	return send(1, protocol.CmdSeriaReturnTown, protocol.SeriaReturnTownSuccess(town))
}

func (w *worldSession) handleAuraTeleport(p []byte, send func(byte, uint16, []byte) error, event func(map[string]any)) error {
	if w.role.ID == 0 {
		return errors.New("aura teleport before character selection")
	}
	req, err := protocol.DecodeAuraTeleportRequest(p)
	if err != nil {
		return err
	}
	if w.activeDungeon != nil || w.selectingDungeon || w.isArenaSession() {
		event(map[string]any{"kind": "aura_teleport_refused", "character_id": w.role.ID, "reason": "in dungeon, select, or arena"})
		return send(1, protocol.CmdAuraTeleport, protocol.AuraTeleportFailure(4, 0))
	}
	destTown, destArea, destX, destY := req.Town, uint32(req.Area), req.X, req.Y
	if req.Town == 0xffffffff && req.TargetActorID != 0xffffffff && req.TargetActorID <= 0xffff {
		st := w.aiState()
		st.mu.Lock()
		var ai *townAIPlayer
		var ok bool
		if st.townAI != nil {
			ai, ok = st.townAI.Lookup(uint16(req.TargetActorID))
		}
		if ok && ai != nil {
			destTown, destArea, destX, destY = ai.Town, ai.Area, ai.X, ai.Y
		}
		st.mu.Unlock()
		if !ok || ai == nil {
			event(map[string]any{"kind": "aura_teleport_refused", "character_id": w.role.ID, "target_actor": req.TargetActorID, "reason": "target actor unavailable"})
			return send(1, protocol.CmdAuraTeleport, protocol.AuraTeleportFailure(17, 0))
		}
	}
	old := w.state
	next, e := w.service.AuraTeleport(w.level, old.Position, destTown, destArea, destX, destY, w.questAccess())
	if e != nil {
		code := uint16(4)
		if errors.Is(e, world.ErrLevel) {
			code = 8
		}
		event(map[string]any{"kind": "aura_teleport_refused", "character_id": w.role.ID, "town": destTown, "area": destArea, "x": destX, "y": destY, "code": code, "reason": e.Error()})
		return send(1, protocol.CmdAuraTeleport, protocol.AuraTeleportFailure(code, 0))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var saved storage.WorldState
	if w.isEphemeralTownPosition(next.Town) {
		saved = old
		saved.Position = next
	} else {
		saved, e = w.service.Store.SaveWorld(ctx, w.account, w.role.ID, old, next)
		if e != nil {
			return e
		}
	}
	w.state = saved
	event(map[string]any{"kind": "aura_teleport_committed", "character_id": w.role.ID, "position": next, "revision": saved.Revision, "mode": req.Mode, "target_actor": req.TargetActorID})

	w.setTownAIView(false, saved.Position.Town, saved.Position.Area)
	if e = send(1, protocol.CmdAuraTeleport, protocol.AuraTeleportSuccess()); e != nil {
		return e
	}
	userArea, e := w.userAreaPayload()
	if e != nil {
		return e
	}
	if e = send(0, 23, userArea); e != nil {
		return e
	}
	aiInfos, e := w.townAIUserInfoPackets()
	if e != nil {
		return e
	}
	for _, pkt := range aiInfos {
		if e = send(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
			return e
		}
	}
	payload, e := w.areaPayload()
	if e != nil {
		return e
	}
	if e = send(0, 24, payload); e != nil {
		return e
	}
	if partyPkts, perr := w.townPartyRestorePackets(); perr != nil {
		return perr
	} else {
		for _, pkt := range partyPkts {
			if e = send(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
				return e
			}
		}
	}
	if old.Position.Town == saved.Position.Town && old.Position.Area == saved.Position.Area {
		if mv, merr := protocol.UserMove(w.role.WireID, saved.Position.X, saved.Position.Y, 0, 100); merr == nil {
			if e = send(0, protocol.NotiUserMove, mv); e != nil {
				return e
			}
		}
	}
	w.delayTownAIArrival(4 * time.Second)
	w.setTownAIView(w.activeDungeon == nil && !w.selectingDungeon, saved.Position.Town, saved.Position.Area)
	return w.settleProximityObjectives(ctx, send, event)
}
