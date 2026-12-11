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
	lastSyncedCera            uint64
	lastSyncedMileage         uint64
	lastSyncedFatigue         [3]uint16
	lastSyncedPremium         map[byte]uint64
	lastSyncedPremiumInit     bool
	lastSyncedEvents          string
	lastSyncedPassSig         string
	lastSyncedCompletedQuests int
	lastSyncedCompletedInit   bool
	eventLastTickAt           time.Time

	summerLastTick                 time.Time
	summerSeason, summerLastStatus string
	summerMailboxCandidate         bool // queue 612 rewards for the disposable batch inbox
	legacyPassMailFlows            []storage.LegacyPassFlow
	townAuctionEnabled             bool // merge town material auction deliveries into unified mailbox
	townAuctionAI                  *townAuctionAIMarket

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
	pixelOpenView             pixelActivityReplay
	pixelWorldFight           *pixelEncounterReplay
	pixelOpenedDay            string
	pixelNativeSelfTap        *pixelNativeSelfTap
	legacyBatchPreview        bool
	legacyScheduleOverlay     *events.Policy
	legacyNativeTraceCount    uint16 // per connection; does not reset on role switch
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
	w.role, w.level, w.state = role, state.Level, saved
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
	w.resetCards()
	w.answeredQuests = nil
	w.drops = nil
	w.deathSent = nil
	return nil
}
func (w *worldSession) questAccess() world.QuestAccess {
	return world.QuestAccess{Account: w.account, Character: w.role.ID}
}
func (w *worldSession) areaPayload() ([]byte, error) {
	p := w.state.Position
	return protocol.AreaUsers(p.Town, p.Area, []protocol.AreaUser{{ActorServerID: w.role.WireID, X: p.X, Y: p.Y, Flags: w.flags}})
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
	var isSeriaWarp bool
	switch id {
	case 35:
		r, e := protocol.DecodePositionRequest(p)
		if e != nil {
			return e
		}
		next.X, next.Y = r.X, r.Y
		if e = w.service.ValidatePosition(w.level, next, w.questAccess()); e != nil {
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
	saved, e := w.service.Store.SaveWorld(ctx, w.account, w.role.ID, old, next)
	if e != nil {
		return e
	}
	w.state = saved
	event(map[string]any{"kind": "world_position_saved", "character_id": w.role.ID, "position": next, "revision": saved.Revision, "request": id})
	if id == 36 {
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
		payload, e := w.areaPayload()
		if e != nil {
			return e
		}
		if e = send(0, 24, payload); e != nil {
			return e
		}
		a := w.service.Catalog.Areas[catalog.AreaKey(next.Town, next.Area)]
		event(map[string]any{"kind": "area_change_sent", "town": next.Town, "area": next.Area, "map": a.Map.Path, "sha256": a.Map.SHA256, "client_acceptance": "pending"})
		if isSeriaWarp {
			for _, pkt := range w.onPassSeriaPortalWarp(time.Now()) {
				if e = send(pkt.Kind, pkt.ID, pkt.Payload); e != nil {
					return e
				}
			}
		}
	}
	if err := w.settleProximityObjectives(ctx, send, event); err != nil {
		return err
	}
	if id == 35 {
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
	event(map[string]any{"kind": "quest_proximity_advanced", "character_id": w.role.ID, "quests": advanced, "position": w.state.Position})
	return nil
}

func (w *worldSession) handleSeriaReturnTown(send func(byte, uint16, []byte) error, event func(map[string]any)) error {
	if w.role.ID == 0 {
		return errors.New("seria return town before character selection")
	}
	town, err := w.service.SeriaReturnTown(w.state.Position)
	if err != nil {
		event(map[string]any{"kind": "seria_return_town_refused", "character_id": w.role.ID, "position": w.state.Position, "reason": err.Error()})
		return send(1, protocol.CmdSeriaReturnTown, protocol.SeriaReturnTownRefused(4))
	}
	event(map[string]any{"kind": "seria_return_town_sent", "character_id": w.role.ID, "town": town, "position": w.state.Position})
	return send(1, protocol.CmdSeriaReturnTown, protocol.SeriaReturnTownSuccess(town))
}
