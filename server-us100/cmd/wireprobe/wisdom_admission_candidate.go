package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

type wisdomEntryRuntime struct {
	catalog catalog.DungeonCatalog
	spec    catalog.WisdomAdmissionSpec
}

type wisdomEntryPermit struct {
	account, role int64
	season        string
	origin        storage.WorldPosition
	opened        time.Time
}

// loadWisdomEntryRuntime is only reachable from the opt-in, loopback-only
// preview profile. Verify the audited bytes, not just identities in JSON.
func loadWisdomEntryRuntime(dir, source string) (*wisdomEntryRuntime, error) {
	read := func(rel, expected string) ([]byte, error) {
		f, err := os.Open(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		p, err := io.ReadAll(io.LimitReader(f, 8<<20))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(p)) != expected {
			return nil, fmt.Errorf("unverified Wisdom entry artifact %s", rel)
		}
		return p, nil
	}
	script := func(stem, path, rawSHA, cellsSHA string) (catalog.ScriptRecord, error) {
		p := "original-archive-rules/" + stem
		if _, err := read(p+".bin", rawSHA); err != nil {
			return catalog.ScriptRecord{}, err
		}
		b, err := read(p+".tokens.json", cellsSHA)
		if err != nil {
			return catalog.ScriptRecord{}, err
		}
		rec := catalog.ScriptRecord{Path: path, SHA256: rawSHA}
		if err := json.Unmarshal(b, &rec.Cells); err != nil {
			return catalog.ScriptRecord{}, err
		}
		return rec, nil
	}
	b, err := read("world-gate-dungeon-overlay.json", "0df4e36321ee9ea1d58f508532d9d8b73cb19079bc3520ee48bc74b4f5562a69")
	if err != nil {
		return nil, err
	}
	var c catalog.DungeonCatalog
	if err := json.Unmarshal(b, &c); err != nil || c.Source.Checksum != source {
		return nil, fmt.Errorf("Wisdom entry overlay does not match the preview source")
	}
	d, err := catalog.ParseDungeon(catalog.WisdomDungeonID, c.Dungeons[catalog.WisdomDungeonID].Script)
	if err != nil {
		return nil, err
	}
	c.Dungeons[catalog.WisdomDungeonID] = d
	w, err := script("02-airship_public.wdm", "worldmap/airship_public.wdm",
		"7a64968479ea78d50f2bb9f97e6f648be8fd5655095c87260cdc99f45f0089d1",
		"882110aa8d75c185b4ed4780096e45102ad2e4c5a48b824aca86e9ed2c925cb4")
	if err != nil {
		return nil, err
	}
	t, err := script("00-detectionstone.etc", "etc/detectionstone.etc",
		"045568fcbb9b285f46d3d3e70baeb52aa73fe0bab1df630534b9153c0db1a797",
		"7b49881eaeef0dbd1f29ee7b6ce324ac017f394818f5a3e1753769c89c18c425")
	if err != nil {
		return nil, err
	}
	spec, err := catalog.ParseHistoricalWisdomAdmission(c, w, t)
	if err != nil {
		return nil, err
	}
	if err := dungeon.CheckEntryRoute(c, d, d.Mazes[0]); err != nil {
		return nil, err
	}
	return &wisdomEntryRuntime{c, spec}, nil
}

func (w *worldSession) wisdomEntryScope(now time.Time) (string, bool) {
	if w == nil || w.wisdom == nil || w.wisdom.entry == nil || w.service == nil || w.dungeons == nil || w.dungeons.Gates == nil ||
		w.characters == nil || w.characters.Store == nil || w.service.Store != w.characters.Store || w.fatigue == nil ||
		w.fatigue.Store != w.characters.Store || w.inTutorial || w.activeDungeon != nil || w.wisdomPlay.round != (events.WisdomRunID{}) ||
		w.account <= 0 || w.role.ID <= 0 || w.role.AccountID != w.account || w.level < w.wisdom.entry.spec.MinLevel() ||
		w.wisdom.entry.spec.Source() != w.role.ConfigVersion || w.service.Catalog.Source.Checksum != w.role.ConfigVersion ||
		w.dungeons.Source.Checksum != w.role.ConfigVersion || w.gateWorldmap() != catalog.WisdomDungeonWorldmap || w.checkTownGate() != nil {
		return "", false
	}
	start, _, ok := w.wisdom.window.ActiveWindow(now)
	if !ok {
		return "", false
	}
	return events.SummerSeasonKey(start), true
}

func (w *worldSession) primeWisdomEntryPermit(now time.Time) {
	season, ok := w.wisdomEntryScope(now)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	qs, err := w.characters.Store.Quests(ctx, w.account, w.role.ID)
	if err != nil {
		return
	}
	for _, q := range qs {
		if q.ID == catalog.WisdomDungeonQuest && q.ConfigVersion == w.role.ConfigVersion && q.Status == "completed" {
			w.wisdomEntryPermit = wisdomEntryPermit{w.account, w.role.ID, season, w.state.Position, now}
			return
		}
	}
}

func (w *worldSession) wisdomEntryOffered() bool {
	p := w.wisdomEntryPermit
	// Called while framing the just-opened gate; the authoritative clock
	// and complete owner scope are revalidated before taking payment.
	return p.season != "" && p.account == w.account && p.role == w.role.ID &&
		p.origin == w.state.Position && w.gateWorldmap() == catalog.WisdomDungeonWorldmap
}

func (w *worldSession) nativeWisdomEntryRun() bool {
	return w != nil && w.wisdom != nil && w.wisdom.entry != nil && w.wisdomEntryRun != "" &&
		w.activeDungeon != nil && w.activeDungeon.RunID == w.wisdomEntryRun && w.activeDungeon.Definition.ID == catalog.WisdomDungeonID
}

// The authored start-map Action/move.act maps to (1,0). The three
// subsequent scripted scroll doors are inside the destination map, not
// additional maze moves. A CMD45 must never fabricate a scroll advance.
func (w *worldSession) checkWisdomPaidArrivalMove(target [2]byte) error {
	if !w.nativeWisdomEntryRun() || w.characters == nil || w.characters.Store == nil ||
		w.role.AccountID != w.account || w.role.WireID == 0 {
		return fmt.Errorf("Wisdom move has no authenticated paid run")
	}
	run := w.activeDungeon
	dest := [2]byte{1, 0}
	if !run.Loaded || run.Room.Map != catalog.WisdomDungeonStart || run.Room.Boss ||
		[2]byte{run.Room.X, run.Room.Y} != run.Maze.Start || run.Maze.Start != ([2]byte{0, 0}) ||
		run.Maze.Boss != dest || target != dest {
		return fmt.Errorf("Wisdom CMD45 is only the authored arrival-to-terminal move")
	}
	scope := events.WisdomTerminalScope{Account: w.account, Role: w.role.ID,
		Source: w.role.ConfigVersion, Run: run.RunID, Room: catalog.WisdomDungeonBoss}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return w.characters.Store.CheckWisdomReplayPaidRun(ctx, w.wisdom.entry.spec, scope)
}

func (w *worldSession) selectWisdomEntry(r protocol.DungeonSelection, permit wisdomEntryPermit, now time.Time) (*dungeon.Session, []outboundPacket, error) {
	season, ok := w.wisdomEntryScope(now)
	if !ok || !w.selectingDungeon || permit.account != w.account || permit.role != w.role.ID || permit.season != season ||
		permit.origin != w.state.Position || permit.opened.IsZero() || now.Before(permit.opened) || now.Sub(permit.opened) >= 2*time.Minute {
		return nil, nil, fmt.Errorf("Wisdom selection has no matching candidate gate")
	}
	// V224 does not assign the opaque tail word to DungeonSelection.Party.
	// This preview supports only the ordinary selector envelopes already
	// used by the solo route; it does not infer a party from other words.
	if r.SSO != 0 || (r.Extra16 != 0 && r.Extra16 != 65535) || r.Extra32 != 0 || r.Tail0 != 0 || r.Tail1 != 0 {
		return nil, nil, fmt.Errorf("unsupported Wisdom ordinary selection envelope")
	}
	if (w.soloPartyReady || w.hasAIParty()) && r.Party == 1 {
		r.Party = 65535
	}
	e := w.wisdom.entry
	run, start, err := prepareWisdomReplayRoom(e.catalog, e.spec, r, w.level)
	if err != nil {
		return nil, nil, err
	}
	if w.hasAIParty() {
		w.setTownAIView(false, 0, 0)
		w.aiState().leaderActor = 0
		seed, serr := randomSeed()
		if serr != nil {
			return nil, nil, serr
		}
		if start, err = protocol.StartMapUS100(protocol.StartMapState{Position: run.Maze.Start, Seed: seed, Map: run.Room.Map, Monsters: w.appendAIAlliesForRoom(run.Monsters)}); err != nil {
			return nil, nil, err
		}
	}
	plan := []outboundPacket{{"dungeon_select_ack", 1, 16, protocol.DungeonSelectAckUS100()}}
	if w.soloPartyBootstrap || w.hasAIParty() {
		party, err := protocol.SoloPartyInfoContext(w.role.WireID, w.channelCtx)
		if err != nil {
			return nil, nil, err
		}
		plan = append(plan, outboundPacket{"solo_party_initialized", 0, 9, party})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var bagUpdate, fpUpdate []byte
	policy := w.eventPolicy()
	req := storage.WisdomReplayAdmission{Run: run.RunID, Day: w.fatigue.Day(now), Dungeon: r.ID, Worldmap: w.gateWorldmap(),
		StartMap: run.Room.Map, Now: now, Limit: policy.EffectiveFatigueLimit(w.fatigue.Rules.DailyLimit, now)}
	saved, _, err := w.characters.Store.PrepareHistoricalWisdomEntry(ctx, w.account, w.role.ID, e.spec, req,
		func(role storage.Character, count uint32) (json.RawMessage, error) {
			bag, slots, err := debitWisdomReplayTickets(role, count)
			if err != nil {
				return nil, err
			}
			bagUpdate, err = stackUpdate(bag, slots...)
			if err != nil {
				return nil, err
			}
			return inventory.SaveBag(role.State, bag)
		}, func(fp storage.FatigueState) error {
			var err error
			fpUpdate, err = protocol.Fatigue(fp.Used, fp.Limit, fp.UsedMax)
			return err
		})
	if err != nil {
		return nil, nil, err
	}
	saved.WireID = w.role.WireID
	w.role, w.wisdomEntryRun, w.dungeonStatusSynced = saved, run.RunID, false
	w.wisdomTerminalArcade, w.wisdomTerminalPickup = nil, nil
	plan = append(plan, outboundPacket{"wisdom_entry_tickets_spent", 0, 14, bagUpdate},
		outboundPacket{"wisdom_entry_fatigue_updated", 0, 36, fpUpdate},
		outboundPacket{"dungeon_info_sent", 0, 28, protocol.DungeonInfo(protocol.DungeonInfoState{ID: r.ID, Maze: run.Maze.Index, Boss: run.Maze.Boss})},
		outboundPacket{"dungeon_start_map_sent", 0, 29, start})
	return run, plan, nil
}

// prepareWisdomReplayRoom builds the original two-room route from a source
// overlay. It is called only by the gated historical entry branch and does
// not emulate the terminal pillar or its loot.
func prepareWisdomReplayRoom(c catalog.DungeonCatalog, spec catalog.WisdomAdmissionSpec, r protocol.DungeonSelection, level byte) (*dungeon.Session, []byte, error) {
	if spec.Source() == "" || c.Source.Checksum != spec.Source() || r.ID != catalog.WisdomDungeonID ||
		r.Difficulty != 0 || r.EntryOption != 0 || r.Mode2 != 0 || (r.Party != 0 && r.Party != 65535) {
		return nil, nil, fmt.Errorf("unsupported Wisdom replay selection")
	}
	d := c.Dungeons[r.ID]
	if len(d.Mazes) != 1 {
		return nil, nil, fmt.Errorf("unresolved Wisdom replay route")
	}
	if err := dungeon.CheckEntryRoute(c, d, d.Mazes[0]); err != nil {
		return nil, nil, err
	}
	s, err := dungeon.Select(c, r, level, nil)
	if err != nil {
		return nil, nil, err
	}
	if s.Room.Map != catalog.WisdomDungeonStart {
		return nil, nil, fmt.Errorf("unexpected Wisdom replay start room")
	}
	seed, err := randomSeed()
	if err != nil {
		return nil, nil, err
	}
	start, err := protocol.StartMapUS100(protocol.StartMapState{Position: s.Maze.Start, Seed: seed, Map: s.Room.Map, Monsters: s.Monsters})
	if err != nil {
		return nil, nil, err
	}
	return s, start, nil
}

// Only the 4165 event material is tender for this replay, not the account
// currency or generic/substitution materials belonging to other content.
func spendWisdomReplayTickets(role storage.Character, count uint32) (json.RawMessage, error) {
	bag, _, err := debitWisdomReplayTickets(role, count)
	if err != nil {
		return nil, err
	}
	return inventory.SaveBag(role.State, bag)
}

func debitWisdomReplayTickets(role storage.Character, count uint32) (inventory.Bag, []uint16, error) {
	if count == 0 {
		return inventory.Bag{}, nil, fmt.Errorf("empty Wisdom replay cost")
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		return inventory.Bag{}, nil, err
	}
	indices := make([]int, 0, len(bag.Items))
	seen := map[uint16]bool{}
	for i, row := range bag.Items {
		if row.Slot == 0 || seen[row.Slot] {
			return inventory.Bag{}, nil, fmt.Errorf("ambiguous Wisdom bag slot")
		}
		seen[row.Slot] = true
		if row.Template == catalog.WisdomTicketTemplate && row.Amount > 0 && row.ItemLock == 0 && row.UnlockAt == 0 {
			indices = append(indices, i)
		}
	}
	slices.SortFunc(indices, func(a, b int) int { return int(bag.Items[a].Slot) - int(bag.Items[b].Slot) })
	var changed []uint16
	for _, i := range indices {
		row := &bag.Items[i]
		changed = append(changed, row.Slot)
		n := min(count, row.Amount)
		row.Amount -= n
		count -= n
		if count == 0 {
			break
		}
	}
	if count != 0 {
		return inventory.Bag{}, nil, fmt.Errorf("insufficient unlocked Wisdom event tickets")
	}
	bag.Items = slices.DeleteFunc(bag.Items, func(row inventory.BagItem) bool {
		return row.Template == catalog.WisdomTicketTemplate && row.Amount == 0 && slices.Contains(changed, row.Slot)
	})
	return bag, changed, nil
}
