package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
)

const (
	halloweenRedForest  uint32 = 100003290
	halloweenBlueForest uint32 = 100003292
	halloweenBoss       uint32 = 109015608
)

type halloweenRuntime struct {
	catalog        catalog.DungeonCatalog
	drops          map[uint32][]loot.Award
	exchange       map[uint32]catalog.LegacyHalloweenShopItem
	wispTemplate   uint32
	dailyCandidate bool
	clientCalendar halloweenClientCalendar
}

type halloweenGatePermit struct {
	dungeon uint32
	season  string
	origin  string
	expires time.Time
}

func isHalloweenForest(id uint32) bool { return id == halloweenRedForest || id == halloweenBlueForest }

func loadHalloweenRuntime(bundle, checksum string) (*halloweenRuntime, error) {
	c, err := catalog.LoadDungeons(filepath.Join(bundle, "dungeon-overlay.json"))
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	if err != nil {
		return nil, err
	}
	var meta struct {
		Source    pvf.ArchiveSnapshot           `json:"source"`
		Halloween []catalog.LegacyHalloweenDrop `json:"halloween_drops"`
		Shop      catalog.LegacyHalloweenShop   `json:"halloween_shop"`
		Wisp      uint32                        `json:"halloween_wisp_template"`
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		return nil, err
	}
	if checksum == "" || c.Source.Checksum != checksum || meta.Source.Checksum != checksum {
		return nil, fmt.Errorf("Halloween bundle must match the active server catalog source")
	}
	// Build a separate catalog. No copies of these maps are inserted into the
	// ordinary town gate list, and the remaining legacy routes are not mounted.
	v := &halloweenRuntime{
		catalog: catalog.DungeonCatalog{Source: c.Source, Dungeons: map[uint32]catalog.DungeonDefinition{}, Maps: map[uint32]catalog.ScriptRecord{}},
		drops:   map[uint32][]loot.Award{},
	}
	for _, id := range []uint32{halloweenRedForest, halloweenBlueForest} {
		d, ok := c.Dungeons[id]
		if !ok || d.ID != id || d.DungeonType != "dokkaebi hollween" || d.MinimumLevel != 17 || !d.NoFatigue || d.Tutorial || len(d.Mazes) != 1 {
			return nil, fmt.Errorf("invalid Halloween dungeon %d", id)
		}
		if len(d.Mazes[0].Rooms) != 2 || len(d.Mazes[0].Pending) != 0 {
			return nil, fmt.Errorf("invalid Halloween room layout %d", id)
		}
		if err := dungeon.CheckEntryRoute(c, d, d.Mazes[0]); err != nil {
			return nil, fmt.Errorf("invalid Halloween route %d: %w", id, err)
		}
		for _, r := range d.Mazes[0].Rooms {
			v.catalog.Maps[r.Map] = c.Maps[r.Map]
		}
		v.catalog.Dungeons[id] = d
	}
	for _, row := range meta.Halloween {
		reward := uint32(10338210)
		if row.Dungeon == halloweenBlueForest {
			reward = 10338211
		}
		if !isHalloweenForest(row.Dungeon) ||
			!((row.Template == 10337987 && row.Amount == 10) || (row.Template == reward && row.Amount == 1)) {
			return nil, fmt.Errorf("unsupported Halloween drop %+v", row)
		}
		for _, p := range v.drops[row.Dungeon] {
			if p.Template == row.Template {
				return nil, fmt.Errorf("duplicate Halloween drop %+v", row)
			}
		}
		v.drops[row.Dungeon] = append(v.drops[row.Dungeon], loot.Award{Template: row.Template, Amount: row.Amount})
	}
	if len(v.drops[halloweenRedForest]) != 2 || len(v.drops[halloweenBlueForest]) != 2 {
		return nil, fmt.Errorf("incomplete Halloween drop table")
	}
	v.exchange, err = loadHalloweenExchange(meta.Shop)
	if err != nil {
		return nil, err
	}
	v.wispTemplate = meta.Wisp
	return v, nil
}

func (w *worldSession) halloweenSeason(now time.Time) (string, bool) {
	if w == nil || w.halloween == nil || w.characters == nil || w.characters.Store == nil || w.loot == nil ||
		w.account <= 0 || w.role.ID <= 0 || w.role.AccountID != w.account ||
		w.role.ConfigVersion != w.halloween.catalog.Source.Checksum ||
		w.loot.Catalog.Source.Checksum != w.halloween.catalog.Source.Checksum {
		return "", false
	}
	start, _, active := w.eventPolicy().HalloweenForest.ActiveWindow(now)
	if !active {
		return "", false
	}
	return events.SummerSeasonKey(start), true
}

func (w *worldSession) halloweenSeriaRoom() (string, error) {
	if w.service == nil || w.halloween == nil || w.service.Catalog.Source.Checksum != w.halloween.catalog.Source.Checksum {
		return "", fmt.Errorf("Halloween entry requires a resolved town session")
	}
	p := w.state.Position
	key := catalog.AreaKey(p.Town, p.Area)
	a, ok := w.service.Catalog.Areas[key]
	if !ok || a.Kind != "[gate]" {
		return "", fmt.Errorf("Halloween entry must originate in Seria's Room")
	}
	seria := false
	for _, x := range a.Imports {
		x = strings.ToLower(filepath.ToSlash(x))
		if x == "common/gate_seria.map" || x == "map/common/gate_seria.map" || x == "map/common/(r)gate_seria.map" {
			seria = true
			break
		}
	}
	if !seria {
		return "", fmt.Errorf("Halloween entry requires Seria's source room script")
	}
	if err := w.service.ValidatePosition(w.level, p, w.questAccess()); err != nil {
		return "", err
	}
	return key, nil
}

// The native confirm callback sends CMD 15 with the u32 source dungeon ID and
// a zero u16 before its normal CMD 16. Do not send the town selector's
// NOTI 27 (which would replace the event's direct selection window).
func (w *worldSession) openHalloweenGate(id uint32, now time.Time) ([]outboundPacket, error) {
	w.halloweenPermit = halloweenGatePermit{}
	season, ok := w.halloweenSeason(now)
	if !ok || !isHalloweenForest(id) || w.activeDungeon != nil || w.level < 17 {
		return nil, fmt.Errorf("Halloween gate unavailable")
	}
	room, err := w.halloweenSeriaRoom()
	if err != nil {
		return nil, err
	}
	count, err := w.characters.Store.HalloweenTicketBalance(w.account, season)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, fmt.Errorf("Halloween ticket required")
	}
	w.halloweenPermit = halloweenGatePermit{id, season, room, now.Add(30 * time.Second)}
	return []outboundPacket{{"halloween_gate_ack", 1, 15, []byte{1}}}, nil
}

func (w *worldSession) selectHalloweenDungeon(r protocol.DungeonSelection, now time.Time) (*dungeon.Session, []outboundPacket, error) {
	permit := w.halloweenPermit
	w.halloweenPermit = halloweenGatePermit{}
	season, ok := w.halloweenSeason(now)
	partyAllowed := r.Party == 0 || ((w.soloPartyReady || w.hasAIParty()) && (r.Party == 1 || r.Party == 65535))
	if !ok || w.activeDungeon != nil || !w.selectingDungeon || !isHalloweenForest(r.ID) ||
		permit.dungeon != r.ID || permit.season != season || !now.Before(permit.expires) || r.Difficulty != 0 || !partyAllowed {
		return nil, nil, fmt.Errorf("Halloween selection has no matching native gate")
	}
	room, err := w.halloweenSeriaRoom()
	if err != nil || room != permit.origin {
		return nil, nil, fmt.Errorf("Halloween gate origin no longer matches")
	}
	s, err := dungeon.Select(w.halloween.catalog, protocol.DungeonSelection{ID: r.ID}, w.level, nil)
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	count, spent, err := w.characters.Store.SpendHalloweenTicket(ctx, w.account, season, s.RunID)
	if err != nil {
		return nil, nil, err
	}
	if !spent {
		return nil, nil, fmt.Errorf("Halloween run already billed")
	}
	ticket, err := protocol.HalloweenTicketUpdate(count)
	if err != nil {
		return nil, nil, err
	}
	w.dungeonStatusSynced = false
	w.halloweenRunSeason = season
	plan = append(plan,
		outboundPacket{"halloween_ticket_spent", 0, 14, ticket},
		outboundPacket{"dungeon_info_sent", 0, 28, protocol.DungeonInfo(protocol.DungeonInfoState{ID: r.ID, Maze: s.Maze.Index, Boss: s.Maze.Boss})},
		outboundPacket{"dungeon_start_map_sent", 0, 29, start},
	)
	return s, plan, nil
}

func (w *worldSession) halloweenInventorySync(now time.Time) []outboundPacket {
	if w == nil || w.halloween == nil || w.characters == nil || w.characters.Store == nil || w.role.ID <= 0 {
		return nil
	}
	season, ok := w.halloweenSeason(now)
	var tickets, coins uint32
	if ok {
		var err error
		tickets, err = w.characters.Store.HalloweenTicketBalance(w.account, season)
		if err != nil {
			return nil
		}
		exchange, err := w.characters.Store.HalloweenExchangeBalance(w.account, season)
		if err != nil {
			return nil
		}
		coins = exchange.Coins
	}
	body, err := protocol.HalloweenAccountInventory(tickets, coins)
	if err != nil {
		return nil
	}
	return []outboundPacket{{"halloween_inventory_synced", 0, 14, body}}
}

func (w *worldSession) nativeHalloweenRun() bool {
	return w != nil && w.halloween != nil && w.activeDungeon != nil &&
		isHalloweenForest(w.activeDungeon.Definition.ID)
}

func (w *worldSession) halloweenLootSession() (*loot.Session, error) {
	if !w.nativeHalloweenRun() || w.loot == nil {
		return nil, fmt.Errorf("Halloween loot requires an owned event run")
	}
	c := w.loot.Catalog
	c.Items = map[uint32]catalog.LootItem{}
	awards := w.halloween.drops[w.activeDungeon.Definition.ID]
	for _, a := range awards {
		slot := "[booster]"
		if a.Template == 10337987 {
			slot = "[material]"
		}
		c.Items[a.Template] = localCatalogEntryWithHint(w.loot.Catalog, w.loot.BagRules, a.Template, a.Amount, slot)
	}
	s := loot.NewSession(c, w.loot.Tables, w.loot.Rules, w.loot.Equipment, w.activeDungeon.RunID, w.account, w.role.ID, w.role.WireID)
	if err := s.ConfigureFixedBossAwards(w.activeDungeon.Definition.ID, halloweenBoss, awards); err != nil {
		return nil, err
	}
	return s, nil
}

// The forest pays its source boss drops, not a second ordinary clear, card,
// mileage, fatigue or Explorer Club reward.
func (w *worldSession) legacyDungeonResult(kind string) ([]outboundPacket, error) {
	elapsed := uint32(max(1, min(int64(time.Since(w.activeDungeon.StartedAt).Seconds()), int64(86400))))
	summary, err := protocol.PlayResultNoticeRecord(w.role.WireID, 0, 0, elapsed, elapsed, true, false)
	if err != nil {
		return nil, err
	}
	reward, err := protocol.EmptyEventClearRewardUS224()
	if err != nil {
		return nil, err
	}
	experience, err := character.ExperiencePayload(w.role)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{
		{kind + "_play_result", 0, 34, summary},
		{kind + "_experience_unchanged", 0, 37, experience},
		// The main dispatch sets resultSent on this marker, including the
		// zero-reward result for a run that already paid physical drops.
		{"dungeon_clear_reward", 0, 35, reward},
	}, nil
}

func (w *worldSession) legacyDungeonExit(r protocol.SettlementExit) (*dungeon.Session, []outboundPacket, error) {
	if !w.activeDungeon.Completed() || !w.resultSent {
		return nil, nil, fmt.Errorf("event dungeon exit before owned settlement")
	}
	return w.legacyResultExit(r)
}

func (w *worldSession) legacyResultExit(r protocol.SettlementExit) (*dungeon.Session, []outboundPacket, error) {
	if r.State == 2 {
		return nil, []outboundPacket{{"settlement_focus_ack", 1, 72, protocol.SettlementExitSuccess(r)}}, nil
	}
	// Do not let the normal replay button reopen a charged instance.
	if r.Option != 2 && r.Option != 3 {
		return nil, nil, fmt.Errorf("event dungeon must return to town and reopen its gate")
	}
	leave, err := w.leaveDungeon()
	if err != nil {
		return nil, nil, err
	}
	reply := outboundPacket{"settlement_exit_ack", 1, 72, protocol.SettlementExitSuccess(r)}
	return nil, append([]outboundPacket{reply}, leave[1:]...), nil
}
