package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

type spacetimeRuntime struct {
	catalog       catalog.DungeonCatalog
	rules         catalog.LegacySpacetimeRules
	startFP       map[uint32]uint16
	fixtures      map[uint32]uint32
	stage         uint8
	weeklyStages  bool
	prize         catalog.LegacySpacetimePrize
	client        spacetimeClientWindow
	tickets       catalog.LootCatalog
	sourceDrops   catalog.SpacetimeDropItems
	bundleSHA     string
	terminalDrops *spacetimeDropRuntime
}

type spacetimeGatePermit struct {
	id      uint32
	actor   int64
	season  string
	stage   uint8
	origin  storage.WorldPosition
	expires time.Time
}

func isSpacetimeRoute(id uint32) bool { return id >= 100002990 && id <= 100003015 || id == 100003040 }

func loadSpacetimeRuntime(bundle, checksum string, stage int) (*spacetimeRuntime, error) {
	if stage < 1 || stage > 3 {
		return nil, fmt.Errorf("spacetime requires an explicit candidate story stage 1..3")
	}
	overlay, err := catalog.LoadDungeons(filepath.Join(bundle, "dungeon-overlay.json"))
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	if err != nil {
		return nil, err
	}
	var meta struct {
		Source  pvf.ArchiveSnapshot             `json:"source"`
		Rules   catalog.LegacySpacetimeRules    `json:"spacetime"`
		Prize   catalog.LegacySpacetimePrize    `json:"spacetime_final_prize"`
		Tickets map[uint32]catalog.ScriptRecord `json:"spacetime_ticket_items"`
		Drops   catalog.SpacetimeDropItems      `json:"spacetime_drop_items"`
	}
	if err = json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	if len(checksum) != 64 || overlay.Source.Checksum != checksum || meta.Source.Checksum != checksum ||
		len(meta.Rules.Routes) != 27 || len(meta.Rules.Story) != 9 || meta.Rules.StoryLimits != [3]uint32{3, 6, 9} ||
		meta.Rules.Tickets != [2]uint32{50081861, 50081863} || meta.Rules.MaxEnergy != 100 || meta.Rules.Charge != 10 || meta.Rules.UpgradeCost != 100 {
		return nil, fmt.Errorf("spacetime candidate does not match the active server catalog")
	}
	v := &spacetimeRuntime{
		catalog: catalog.DungeonCatalog{Source: overlay.Source, Dungeons: map[uint32]catalog.DungeonDefinition{}, Maps: map[uint32]catalog.ScriptRecord{}},
		rules:   meta.Rules, startFP: map[uint32]uint16{}, fixtures: map[uint32]uint32{}, stage: uint8(stage),
		sourceDrops: meta.Drops,
		bundleSHA:   fmt.Sprintf("%x", sha256.Sum256(data)),
	}
	if meta.Prize.Box != 0 {
		v.prize, err = catalog.ParseLegacySpacetimePrize(meta.Prize.BoxAsset, meta.Prize.AuraAsset)
		if err != nil {
			return nil, err
		}
	}
	if len(meta.Tickets) != 0 {
		if len(meta.Tickets) != 2 {
			return nil, fmt.Errorf("incomplete isolated Spacetime ticket catalog")
		}
		v.tickets = catalog.LootCatalog{Source: overlay.Source, Items: map[uint32]catalog.LootItem{}}
		for _, id := range v.rules.Tickets {
			item, err := catalog.ParseLegacySpacetimeTicket(id, meta.Tickets[id])
			if err != nil {
				return nil, err
			}
			v.tickets.Items[id] = item
		}
	}
	for _, r := range v.rules.Routes {
		d, ok := overlay.Dungeons[r.ID]
		wantBand := "upgrade"
		if r.ID <= 100002998 {
			wantBand = "normal"
		}
		if !ok || v.catalog.Dungeons[r.ID].ID != 0 || !isSpacetimeRoute(r.ID) || r.Band != wantBand || r.Era > 2 ||
			d.ID != r.ID || d.DungeonType != "guidance of wisdom" || d.MinimumLevel != 17 || d.NoFatigue || d.Tutorial || len(d.Mazes) != 1 {
			return nil, fmt.Errorf("invalid spacetime route %d", r.ID)
		}
		if err := dungeon.CheckEntryRoute(overlay, d, d.Mazes[0]); err != nil {
			return nil, fmt.Errorf("spacetime route %d: %w", r.ID, err)
		}
		// The sandglass end actions destroy a fixture, not a rank-3 [boss].
		fixture := uint32(109014186) + uint32(r.Era)
		if err := dungeon.CheckScriptedTerminal(overlay, d, d.Mazes[0], fixture, 109083376); err != nil {
			return nil, fmt.Errorf("spacetime terminal %d: %w", r.ID, err)
		}
		v.fixtures[r.ID] = fixture
		for i, cell := range d.Script.Cells {
			if cell.Type != 3 || cell.Text != "[use fatigue only start dungeon]" {
				continue
			}
			if v.startFP[r.ID] != 0 || i+2 >= len(d.Script.Cells) || d.Script.Cells[i+1].Type != 0 || d.Script.Cells[i+1].Value != 8 ||
				d.Script.Cells[i+2].Type != 3 || d.Script.Cells[i+2].Text != "[/use fatigue only start dungeon]" {
				return nil, fmt.Errorf("invalid start fatigue on spacetime route %d", r.ID)
			}
			v.startFP[r.ID] = 8
		}
		if (r.ID == 100003040) != (v.startFP[r.ID] == 0) {
			return nil, fmt.Errorf("missing or unexpected spacetime start fatigue %d", r.ID)
		}
		v.catalog.Dungeons[r.ID] = d
		for _, room := range d.Mazes[0].Rooms {
			v.catalog.Maps[room.Map] = overlay.Maps[room.Map]
			for _, id := range room.LayeredMaps {
				if script, ok := overlay.Maps[id]; ok {
					v.catalog.Maps[id] = script
				}
			}
		}
	}
	return v, nil
}

func (v *spacetimeRuntime) stageAt(start, now time.Time) uint8 {
	if v == nil {
		return 0
	}
	if !v.weeklyStages {
		return v.stage
	}
	// Only the artifact-paired window can seed the candidate's weekly
	// clock. The original event released three story entries per week;
	// exact maintenance times of a revival are explicit in its receipt.
	if !v.client.start.Equal(start) || !v.hasWeeklyWindow() || now.Before(start) || !now.Before(v.client.end) {
		return 0
	}
	return uint8(min(3, 1+now.Sub(start)/(7*24*time.Hour)))
}

func (v *spacetimeRuntime) hasWeeklyWindow() bool {
	return v != nil && !v.client.start.IsZero() && v.client.end.Sub(v.client.start) > 14*24*time.Hour
}

func (w *worldSession) spacetimeSeason(pol events.Policy, now time.Time) (string, uint8, bool) {
	if w == nil || w.spacetime == nil || w.characters == nil || w.characters.Store == nil || w.loot == nil || w.fatigue == nil ||
		w.account <= 0 || w.role.ID <= 0 || w.role.AccountID != w.account ||
		w.role.ConfigVersion != w.spacetime.catalog.Source.Checksum || w.loot.Catalog.Source.Checksum != w.role.ConfigVersion {
		return "", 0, false
	}
	start, end, active := pol.Spacetime.ActiveWindow(now)
	stage := w.spacetime.stageAt(start, now)
	if !active || stage < 1 || stage > 3 || (w.spacetime.weeklyStages && !w.spacetime.client.end.Equal(end)) {
		return "", 0, false
	}
	return events.SummerSeasonKey(start), stage, true
}

func (w *worldSession) nativeSpacetimeRun() bool {
	return w != nil && w.spacetime != nil && w.activeDungeon != nil && w.spacetimeRunSeason != "" &&
		w.spacetimeRunStage >= 1 && w.spacetimeRunStage <= 3 && isSpacetimeRoute(w.activeDungeon.Definition.ID)
}

func (w *worldSession) nativeLegacyDungeonRun() bool {
	return w.nativeHalloweenRun() || w.nativeSpacetimeRun()
}

func (w *worldSession) spacetimeTown() error {
	if w.service == nil || w.service.Catalog.Source.Checksum != w.role.ConfigVersion || w.inTutorial || w.activeDungeon != nil || w.level < 17 {
		return fmt.Errorf("spacetime requires a resolved level-17 town actor")
	}
	return w.service.ValidatePosition(w.level, w.state.Position, w.questAccess())
}

func (w *worldSession) openSpacetimeGate(id uint32, now time.Time) ([]outboundPacket, error) {
	w.spacetimePermit = spacetimeGatePermit{}
	pol := w.eventPolicy()
	season, stage, active := w.spacetimeSeason(pol, now)
	if !active || w.spacetime.fixtures[id] == 0 {
		return nil, fmt.Errorf("spacetime gate unavailable")
	}
	if err := w.spacetimeTown(); err != nil {
		return nil, err
	}
	if id == catalog.SpacetimeFinalDungeon || !w.spacetime.client.start.IsZero() {
		if _, ok := w.spacetimeFinaleSeason(w.role, pol, now); !ok || !w.inHendonTravelerArea() {
			return nil, fmt.Errorf("Spacetime requires the active Hendon Traveler candidate")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		q, err := w.spacetimeQuestState(ctx, w.role, season)
		cancel()
		if err != nil || q.Intro != events.SpacetimeQuestCompleted {
			return nil, fmt.Errorf("complete the Traveler introduction before entering Spacetime")
		}
	}
	if _, err := w.previewSpacetime(id, season, stage); err != nil {
		return nil, err
	}
	w.spacetimePermit = spacetimeGatePermit{id, w.role.ID, season, stage, w.state.Position, now.Add(30 * time.Second)}
	return []outboundPacket{
		{"spacetime_gate_ack", 1, 15, []byte{1}},
		{"spacetime_selection_entered", 0, 27, protocol.EnterDungeonSelectionDirect()},
	}, nil
}

func (w *worldSession) previewSpacetime(id uint32, season string, stage uint8) (events.SpacetimeProgress, error) {
	progress, err := w.characters.Store.ReadSpacetimeProgress(w.account, w.role.ID, season)
	if err != nil {
		return progress, err
	}
	if id <= 100002998 {
		bag, err := inventory.ReadBag(w.role.State)
		if err != nil {
			return progress, err
		}
		if _, err = w.spacetimeTicket(bag); err != nil {
			return progress, err
		}
	} else {
		if err = progress.AuthorizeSpacetimeRoute(w.spacetime.rules, stage, id); err != nil {
			return progress, err
		}
		if id == catalog.SpacetimeFinalDungeon {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			q, err := w.spacetimeQuestState(ctx, w.role, season)
			if err != nil || !q.CanEnterFinale(progress, w.spacetime.rules, stage) {
				return progress, fmt.Errorf("Spacetime finale requires accepted quest 12602 and eight completed story routes")
			}
		}
		if progress.Energy < w.spacetime.rules.UpgradeCost {
			return progress, fmt.Errorf("spacetime upgrade energy required")
		}
	}
	return progress, nil
}

func (w *worldSession) spacetimeTicket(bag inventory.Bag) (inventory.BagItem, error) {
	// Source tooltip requires 50081861 before 50081863 regardless of bag order.
	for _, template := range w.spacetime.rules.Tickets {
		if w.spacetime.tickets.Items[template].Kind != "stackable" {
			continue
		}
		for _, item := range bag.Items {
			if item.Template == template && item.Slot != 0 && item.Amount != 0 && item.ItemLock == 0 && item.UnlockAt == 0 {
				return item, nil
			}
		}
	}
	return inventory.BagItem{}, fmt.Errorf("spacetime entrance ticket required")
}

func spacetimeStatus(p events.SpacetimeProgress, stage uint8) outboundPacket {
	b := protocol.SpacetimeStatus(byte(p.Energy), byte(p.CompletedStory), stage)
	return outboundPacket{"spacetime_status", 0, protocol.NotiSpacetimeStatus, b[:]}
}

func (w *worldSession) selectSpacetimeDungeon(r protocol.DungeonSelection, now time.Time) (*dungeon.Session, []outboundPacket, error) {
	permit := w.spacetimePermit
	w.spacetimePermit = spacetimeGatePermit{}
	policy := w.eventPolicy()
	season, stage, active := w.spacetimeSeason(policy, now)
	pos := w.state.Position
	partyAllowed := r.Party == 0 || ((w.soloPartyReady || w.hasAIParty()) && (r.Party == 1 || r.Party == 65535))
	if !active || !w.selectingDungeon || r.ID != permit.id || w.spacetime.fixtures[r.ID] == 0 || permit.actor != w.role.ID ||
		permit.season != season || permit.stage != stage || pos.Town != permit.origin.Town || pos.Area != permit.origin.Area ||
		!now.Before(permit.expires) || r.Difficulty > 1 || !partyAllowed {
		return nil, nil, fmt.Errorf("spacetime selection has no matching native gate")
	}
	if err := w.spacetimeTown(); err != nil {
		return nil, nil, err
	}
	if r.ID == catalog.SpacetimeFinalDungeon || !w.spacetime.client.start.IsZero() {
		if _, ok := w.spacetimeFinaleSeason(w.role, policy, now); !ok {
			return nil, nil, fmt.Errorf("Spacetime finale candidate window changed")
		}
	}
	s, err := dungeon.Select(w.spacetime.catalog, protocol.DungeonSelection{ID: r.ID}, w.level, nil)
	if err != nil {
		return nil, nil, err
	}
	seed, err := randomSeed()
	if err != nil {
		return nil, nil, err
	}
	w.setTownAIView(false, 0, 0)
	start, err := protocol.StartMapUS100(protocol.StartMapState{Position: s.Maze.Start, Seed: seed, Map: s.Room.Map, Monsters: s.Monsters})
	if err != nil {
		return nil, nil, err
	}
	plan := []outboundPacket{{"dungeon_select_ack", 1, 16, protocol.DungeonSelectAckUS100()}}
	if w.hasAIParty() {
		partyPkts, err := w.dungeonEntryPartyRestorePackets()
		if err != nil {
			return nil, nil, err
		}
		plan = append(plan, partyPkts...)
	} else if w.soloPartyBootstrap {
		party, err := w.dungeonEntrySoloPartyPacket()
		if err != nil {
			return nil, nil, err
		}
		plan = append(plan, outboundPacket{"solo_party_initialized", 0, 9, party})
	}
	var update []byte
	spend := func(role storage.Character) (json.RawMessage, error) {
		bag, err := inventory.ReadBag(role.State)
		if err != nil {
			return nil, err
		}
		item, err := w.spacetimeTicket(bag)
		if err != nil {
			return nil, err
		}
		bag, remaining, err := bag.Consume(w.spacetime.tickets, item.Slot, item.Template)
		if err != nil {
			return nil, err
		}
		row := protocol.EmptySlotItem(item.Slot)
		if remaining > 0 {
			for _, b := range bag.Rows() {
				if binary.LittleEndian.Uint16(b[:]) == item.Slot {
					row = b
					break
				}
			}
			if row == protocol.EmptySlotItem(item.Slot) {
				return nil, fmt.Errorf("spacetime ticket row unavailable")
			}
		}
		update, err = protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{row})
		if err != nil {
			return nil, err
		}
		return inventory.SaveBag(role.State, bag)
	}
	cost := policy.EffectiveRoomCost(w.spacetime.startFP[r.ID])
	if r.ID == catalog.SpacetimeFinalDungeon {
		// The original Spacetime Traveling System guide specifies eight
		// fatigue for special travel; the final story DGN omits its own tag.
		cost = policy.EffectiveRoomCost(8)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	progress, role, fp, err := w.characters.Store.AdmitSpacetimeRun(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, w.spacetime.rules, storage.SpacetimeAdmission{
		RunID: s.RunID, DungeonID: r.ID, Stage: stage, Day: w.fatigue.Day(now), Limit: policy.EffectiveFatigueLimit(w.fatigue.Rules.DailyLimit, now),
		Room: s.Room.Map, Cost: cost, Now: now,
	}, spend)
	if err != nil {
		return nil, nil, err
	}
	role.WireID = w.role.WireID
	w.role = role
	w.spacetimeRunSeason, w.spacetimeRunStage = season, stage
	w.clearDisguiseState()
	w.dungeonStatusSynced = false
	if len(update) != 0 {
		plan = append(plan, outboundPacket{"spacetime_ticket_spent", 0, 14, update})
	}
	if body, err := protocol.Fatigue(fp.Used, fp.Limit, fp.UsedMax); err == nil {
		plan = append(plan, outboundPacket{"spacetime_fatigue_updated", 0, 36, body})
	}
	plan = append(plan, spacetimeStatus(progress, stage),
		outboundPacket{"dungeon_info_sent", 0, 28, protocol.DungeonInfo(protocol.DungeonInfoState{ID: r.ID, Difficulty: r.Difficulty, Maze: s.Maze.Index, Boss: s.Maze.Boss})},
		outboundPacket{"dungeon_start_map_sent", 0, 29, start})
	return s, plan, nil
}

func (w *worldSession) settleSpacetimeNormal(ctx context.Context) ([]outboundPacket, error) {
	if !w.nativeSpacetimeRun() || w.spacetimeRunSeason == "" || !w.spacetimeTerminalCleared() {
		return nil, fmt.Errorf("Spacetime normal settlement has no current scripted clear")
	}
	run, season := w.activeDungeon, w.spacetimeRunSeason
	if run.Definition.ID < 100002990 || run.Definition.ID > 100002998 {
		return nil, nil // Special routes never charge energy.
	}
	// A run admitted just before closing can still leave after settlement.
	// The paid receipt binds the credit to the old season, not today's window.
	p, _, err := w.characters.Store.CommitSpacetimeProgress(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, w.spacetime.rules,
		storage.SpacetimeMutation{Kind: "charge", RunID: run.RunID, DungeonID: run.Definition.ID, Stage: w.spacetimeRunStage})
	if err != nil {
		return nil, err
	}
	return []outboundPacket{spacetimeStatus(p, w.spacetimeRunStage)}, nil
}

func (w *worldSession) handleSpacetimeStory(ctx context.Context, cmd uint16, body []byte, now time.Time) ([]outboundPacket, error) {
	pol := w.eventPolicy()
	season, _, ok := w.spacetimeSeason(pol, now)
	if !ok || cmd != 681 || !w.nativeSpacetimeRun() || w.spacetimeRunSeason != season || !w.activeDungeon.Completed() {
		return nil, fmt.Errorf("spacetime story requires a completed candidate run")
	}
	step, err := protocol.DecodeSpacetimeStoryStep(body, w.spacetime.rules.MaxStory)
	if err != nil {
		return nil, err
	}
	run := w.activeDungeon
	if !w.spacetimeTerminalCleared() {
		return nil, fmt.Errorf("spacetime story requires the source terminal fixture to be destroyed")
	}
	p, _, err := w.characters.Store.CommitSpacetimeProgress(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, w.spacetime.rules,
		storage.SpacetimeMutation{Kind: "story", RunID: run.RunID, DungeonID: run.Definition.ID, StoryStep: step, Stage: w.spacetimeRunStage})
	if err != nil {
		return nil, err
	}
	plan := []outboundPacket{{"spacetime_story_ack", 1, cmd, []byte{1}}, spacetimeStatus(p, w.spacetimeRunStage)}
	if w.spacetimeAdvertised(pol, now) {
		if q, err := w.spacetimeQuestNotifications(ctx, now); err == nil {
			plan = append(plan, q...)
		}
	}
	return plan, nil
}

func (w *worldSession) syncSpacetimeStatus(pol events.Policy, now time.Time, force bool) []outboundPacket {
	if w == nil || w.spacetime == nil || (!force && (!w.spacetime.weeklyStages || w.activeDungeon != nil || w.selectingDungeon)) {
		return nil
	}
	season, ok := w.spacetimeFinaleSeason(w.role, pol, now)
	if !ok {
		w.spacetimeLastSeason, w.spacetimeLastStage = "", 0
		return nil
	}
	stage := w.spacetime.stageAt(w.spacetime.client.start, now)
	if stage == 0 || (!force && season == w.spacetimeLastSeason && stage == w.spacetimeLastStage) {
		return nil
	}
	p, err := w.characters.Store.ReadSpacetimeProgress(w.account, w.role.ID, season)
	if err != nil {
		return nil
	}
	w.spacetimeLastSeason, w.spacetimeLastStage = season, stage
	return []outboundPacket{spacetimeStatus(p, stage)}
}

func (w *worldSession) spacetimeTerminalCleared() bool {
	if !w.nativeSpacetimeRun() || !w.activeDungeon.Completed() || !w.activeDungeon.Room.Boss {
		return false
	}
	run := w.activeDungeon
	for _, m := range run.Monsters {
		if m.Template == w.spacetime.fixtures[run.Definition.ID] && run.Dead[m.Entity] {
			return true
		}
	}
	return false
}
