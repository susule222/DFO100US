package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMinimalGatePreloadsPartyBeforeNoti27(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	worldCat, err := catalog.LoadWorld(filepath.Join(conf, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	base, err := catalog.LoadDungeons(filepath.Join(conf, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(context.Background(), storage.Config{DBPath: filepath.Join(t.TempDir(), "hell_gate.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "1", map[string]any{
			"id":             1,
			"account_id":     1,
			"wire_id":        10,
			"config_version": base.Source.Checksum,
			"state":          map[string]any{"level": 86},
		})
	}); err != nil {
		t.Fatal(err)
	}

	gateArea, ok := worldCat.Areas[catalog.AreaKey(38, 2)]
	if !ok || len(gateArea.Walkable) == 0 {
		t.Fatal("missing Gran Floris dungeon gate area (38,2)")
	}
	w := worldSession{
		role:     storage.Character{ID: 1, WireID: 10, AccountID: 1},
		account:  1,
		level:    86,
		dungeons: &base,
		service:  &world.Service{Catalog: worldCat, Store: store},
		gateSet: gateSetOptions{
			MinimalGate:    true,
			ReferenceOrder: true,
			GateAck:        true,
			EnterSelect:    true,
			PartyPreload:   true,
		},
	}
	w.state.Position = storage.WorldPosition{
		Town: gateArea.Town,
		Area: gateArea.Area,
		X:    uint16(gateArea.Walkable[0][0] + 1),
		Y:    uint16(gateArea.Walkable[0][1] + 1),
	}

	plan, err := w.dungeonGateAt(make([]byte, 8), time.Now())
	if err != nil {
		t.Fatalf("dungeonGateAt failed: %v", err)
	}
	noti9Idx, noti27Idx := -1, -1
	for i, pkt := range plan {
		if pkt.Kind == 0 && pkt.ID == 9 && noti9Idx < 0 {
			noti9Idx = i
		}
		if pkt.Kind == 0 && pkt.ID == 27 && noti27Idx < 0 {
			noti27Idx = i
		}
	}
	if noti9Idx < 0 || noti27Idx < 0 || noti9Idx >= noti27Idx {
		t.Fatalf("MinimalGate with PartyPreload must send NOTI 9 before NOTI 27 (got noti9=%d noti27=%d)", noti9Idx, noti27Idx)
	}
	if !w.soloPartyReady {
		t.Fatal("expected w.soloPartyReady == true after solo MinimalGate preload")
	}
}

func TestSyncAIPartyLevelPacketsClampsGap(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	mgr := newTownAIManager(nil, charsCat, 42)
	ai := mgr.spawnRandomAIWithLevelRange(1, 0, 100, 100, 100, 100)
	if ai.Level != 100 {
		t.Fatalf("expected AI level 100, got %d", ai.Level)
	}
	w := worldSession{
		role:       storage.Character{ID: 1, WireID: 10, AccountID: 1},
		level:      86,
		channelCtx: [2]byte{1, 1},
	}
	st := w.aiState()
	st.townAI = mgr
	st.party = []uint16{ai.ActorID}
	st.inParty = true

	pkts := w.syncAIPartyLevelPackets()
	if len(pkts) != 2 || pkts[0].Kind != 0 || pkts[0].ID != 2 || pkts[0].Name != "town_ai_level_synced" ||
		pkts[1].Kind != 0 || pkts[1].ID != 2 || pkts[1].Name != "town_ai_addition" {
		t.Fatalf("expected NOTI 2 level sync + addition packets, got %+v", pkts)
	}
	if ai.Level != 86 {
		t.Fatalf("expected AI level clamped to 86, got %d", ai.Level)
	}
	if again := w.syncAIPartyLevelPackets(); len(again) != 0 {
		t.Fatalf("expected no further level sync packets, got %d", len(again))
	}
}

func TestHellPillarDeathAckInHellRoom(t *testing.T) {
	w := worldSession{
		role: storage.Character{ID: 1, WireID: 10, AccountID: 1},
		activeDungeon: &dungeon.Session{
			RunID:       "hell-pillar-test",
			HellMode:    true,
			HasHellRoom: true,
			HellRoom:    [2]byte{3, 1},
			Room:        catalog.DungeonRoom{X: 3, Y: 1, Map: 21420},
			Loaded:      true,
			Dead:        map[uint16]bool{},
		},
	}
	death := make([]byte, 64)
	binary.LittleEndian.PutUint32(death[0:4], dungeon.HellGatePillarTemplate)
	binary.LittleEndian.PutUint16(death[4:6], 10)
	pkts, err := w.monsterDeathAt(death, time.Now())
	if err != nil {
		t.Fatalf("pillar death should succeed, got %v", err)
	}
	if len(pkts) != 1 || pkts[0].Kind != 1 || pkts[0].ID != 39 {
		t.Fatalf("unexpected pillar ack packets: %+v", pkts)
	}
	// Suppress unused import check if needed.
	_ = json.RawMessage(nil)
	_ = character.ExperiencePayload
	_ = protocol.DungeonSelection{}
}

func makeHellTicketFixture(t *testing.T, dungeonID uint32, def catalog.DungeonDefinition, worldmap uint32, items []inventory.BagItem, contracts map[byte]int64) (*worldSession, *storage.Store) {
	t.Helper()
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "hell_tickets.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	const checksum = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const mapID uint32 = 90001
	if len(def.Mazes) == 0 {
		def.Mazes = []catalog.DungeonMaze{{
			Index: 0,
			Size:  [2]byte{2, 1},
			Start: [2]byte{0, 0},
			Boss:  [2]byte{1, 0},
			Rooms: []catalog.DungeonRoom{
				{X: 0, Y: 0, Map: mapID},
				{X: 1, Y: 0, Map: mapID + 1, Boss: true},
			},
		}}
	}
	dcat := catalog.DungeonCatalog{
		Source:   pvf.ArchiveSnapshot{Checksum: checksum},
		Dungeons: map[uint32]catalog.DungeonDefinition{dungeonID: def},
		Maps: map[uint32]catalog.ScriptRecord{
			mapID:     {Path: "map/start.map"},
			mapID + 1: {Path: "map/boss.map"},
		},
		Gates: map[uint32][]catalog.GateNode{
			worldmap: {{Dungeon: dungeonID, Quest: -1}},
		},
	}
	wcat := catalog.WorldCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: checksum},
		Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(1, 1): {
				Town:     1,
				Area:     1,
				Kind:     "[dungeon gate]",
				Worldmap: worldmap,
				Walkable: [][4]int32{{0, 0, 100, 100}},
			},
		},
	}
	bag := inventory.Bag{Version: "ordinary-bag-v1", Items: items}
	stateRaw, err := inventory.SaveBag(json.RawMessage(`{"level":95}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		var stateMap map[string]any
		if err := json.Unmarshal(stateRaw, &stateMap); err != nil {
			return err
		}
		if err := tx.Put("characters", "1", map[string]any{
			"id":             1,
			"account_id":     1,
			"wire_id":        10,
			"config_version": checksum,
			"state":          stateMap,
		}); err != nil {
			return err
		}
		if len(contracts) > 0 {
			if err := tx.Put("us224_account_premium", "1", contracts); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	chars, err := store.Characters(ctx, 1)
	if err != nil || len(chars) == 0 {
		t.Fatalf("load fixture character: %v (len=%d)", err, len(chars))
	}
	role := chars[0]
	role.WireID = 10
	w := &worldSession{
		role:       role,
		account:    1,
		level:      95,
		dungeons:   &dcat,
		characters: &character.Service{Store: store},
		service:    &world.Service{Catalog: wcat, Store: store},
	}
	w.state.Position = storage.WorldPosition{Town: 1, Area: 1, X: 10, Y: 10}
	return w, store
}

func loadFixtureChar(t *testing.T, store *storage.Store) storage.Character {
	t.Helper()
	chars, err := store.Characters(context.Background(), 1)
	if err != nil || len(chars) == 0 {
		t.Fatalf("load character failed: %v (len=%d)", err, len(chars))
	}
	return chars[0]
}

func hellSelectReq(dungeonID uint32, diff, mode2 byte) []byte {
	req := make([]byte, 26)
	binary.LittleEndian.PutUint32(req[0:4], dungeonID)
	req[4] = diff
	req[7] = mode2
	binary.LittleEndian.PutUint16(req[9:11], 65535)
	return req
}

func bagQty(t *testing.T, state json.RawMessage, tpl uint32) uint32 {
	t.Helper()
	b, err := inventory.ReadBag(state)
	if err != nil {
		t.Fatal(err)
	}
	var total uint32
	for _, it := range b.Items {
		if it.Template == tpl {
			total += it.Amount
		}
	}
	return total
}

func classicHellDef(id, minLv uint32, explicitCount int32) catalog.DungeonDefinition {
	cells := []pvf.Token{
		{Type: 3, Text: "[hell dungeon]"},
		{Type: 0, Value: 1},
	}
	if explicitCount > 0 {
		cells = append(cells,
			pvf.Token{Type: 3, Text: "[hell party required item count]"},
			pvf.Token{Type: 0, Value: explicitCount},
		)
	}
	return catalog.DungeonDefinition{
		ID:           id,
		MinimumLevel: minLv,
		BasisLevel:   minLv,
		Script:       catalog.ScriptRecord{Cells: cells},
	}
}

func TestHellPartySelectRefusedWithoutTickets(t *testing.T) {
	w, store := makeHellTicketFixture(t, 70, classicHellDef(70, 75, 0), 17, nil, nil)
	_, _, err := w.selectDungeonAt(hellSelectReq(70, 4, 1), time.Now())
	if !errors.Is(err, ErrHellTicketInsufficient) {
		t.Fatalf("expected ErrHellTicketInsufficient, got %v", err)
	}
	if code := dungeonSelectRefusalCode(err); code != protocol.DungeonSelectErrMaterial {
		t.Fatalf("refusal code = %#x, want %#x", code, protocol.DungeonSelectErrMaterial)
	}
	refPlan := w.dungeonSelectRefusalPlan(err)
	if len(refPlan) != 2 || refPlan[0].ID != 9 || refPlan[1].ID != 16 {
		t.Fatalf("expected party bootstrap + ACK 16 refusal, got %+v", refPlan)
	}
	ch := loadFixtureChar(t, store)
	if qty := bagQty(t, ch.State, 3330); qty != 0 {
		t.Fatalf("expected 0 Demon Invitations, got %d", qty)
	}
}

func TestHellPartySelectConsumesDemonInvitationsAndVIPDiscount(t *testing.T) {
	// Without VIP 120: Dungeon 70 (MinLv 75) costs 22 Demon Invitations (3330).
	w, store := makeHellTicketFixture(t, 70, classicHellDef(70, 75, 0), 17,
		[]inventory.BagItem{{Slot: 121, Template: 3330, Amount: 50}}, nil)
	sess, plan, err := w.selectDungeonAt(hellSelectReq(70, 4, 1), time.Now())
	if err != nil {
		t.Fatalf("selectDungeonAt failed: %v", err)
	}
	if sess.HellMode2 != 1 {
		t.Fatalf("expected HellMode2=1, got %d", sess.HellMode2)
	}
	invIdx, infoIdx := -1, -1
	for i, pkt := range plan {
		if pkt.Kind == 0 && pkt.ID == 14 && pkt.Name == "hell_entry_tickets_spent" {
			invIdx = i
		}
		if pkt.Kind == 0 && pkt.ID == 28 && infoIdx < 0 {
			infoIdx = i
		}
	}
	if invIdx < 0 || infoIdx < 0 || invIdx >= infoIdx {
		t.Fatalf("expected NOTI 14 hell_entry_tickets_spent before NOTI 28 (inv=%d info=%d)", invIdx, infoIdx)
	}
	ch := loadFixtureChar(t, store)
	if got := bagQty(t, ch.State, 3330); got != 28 {
		t.Fatalf("without VIP expected 50-22=28 Demon Invitations, got %d", got)
	}

	// With active VIP contract 120: Dungeon 70 (MinLv 75) costs 22 - int(22 * 0.1f) = 20.
	now := time.Now()
	wVIP, storeVIP := makeHellTicketFixture(t, 70, classicHellDef(70, 75, 0), 17,
		[]inventory.BagItem{{Slot: 121, Template: 3330, Amount: 50}},
		map[byte]int64{vipHellDiscountContractKind: now.Unix() + 3600})
	if _, _, err := wVIP.selectDungeonAt(hellSelectReq(70, 4, 1), now); err != nil {
		t.Fatalf("VIP selectDungeonAt failed: %v", err)
	}
	chVIP := loadFixtureChar(t, storeVIP)
	if got := bagQty(t, chVIP.State, 3330); got != 30 {
		t.Fatalf("with VIP 120 expected 50-20=30 Demon Invitations, got %d", got)
	}
}

func TestHellPartySelectPrefersFreePassOverInvitations(t *testing.T) {
	// Free pass 10300886 takes priority over Demon Invitations 3330.
	w, store := makeHellTicketFixture(t, 70, classicHellDef(70, 75, 0), 17,
		[]inventory.BagItem{
			{Slot: 121, Template: 3330, Amount: 50},
			{Slot: 122, Template: 10300886, Amount: 2},
		}, nil)
	if _, _, err := w.selectDungeonAt(hellSelectReq(70, 4, 1), time.Now()); err != nil {
		t.Fatalf("selectDungeonAt with free pass failed: %v", err)
	}
	ch := loadFixtureChar(t, store)
	if got := bagQty(t, ch.State, 10300886); got != 1 {
		t.Fatalf("expected 1 free pass remaining, got %d", got)
	}
	if got := bagQty(t, ch.State, 3330); got != 50 {
		t.Fatalf("expected 50 Demon Invitations untouched, got %d", got)
	}

	// Harlem (worldmap 49) excludes 10161613; must skip it and deduct 3330.
	wHarlem, storeHarlem := makeHellTicketFixture(t, 291100268, classicHellDef(291100268, 90, 30), 49,
		[]inventory.BagItem{
			{Slot: 121, Template: 10161613, Amount: 5},
			{Slot: 122, Template: 3330, Amount: 40},
		}, nil)
	if _, _, err := wHarlem.selectDungeonAt(hellSelectReq(291100268, 0, 1), time.Now()); err != nil {
		t.Fatalf("Harlem selectDungeonAt failed: %v", err)
	}
	chH := loadFixtureChar(t, storeHarlem)
	if got := bagQty(t, chH.State, 10161613); got != 5 {
		t.Fatalf("excluded pass 10161613 must not be consumed on worldmap 49, got %d", got)
	}
	if got := bagQty(t, chH.State, 3330); got != 10 {
		t.Fatalf("expected 40-30=10 Demon Invitations on Harlem, got %d", got)
	}
}

func TestHellPartySkyRiftAndInfernoAndParticularHell(t *testing.T) {
	// 1. Sky Rift (Mode2=7): atomic failure when 10305821 is missing must NOT deduct 3330.
	harlemDef := classicHellDef(291100268, 90, 30)
	harlemDef.Script.Cells = append(harlemDef.Script.Cells,
		pvf.Token{Type: 3, Text: "[hell legend party required item count]"},
		pvf.Token{Type: 0, Value: 2},
	)
	wFail, storeFail := makeHellTicketFixture(t, 291100268, harlemDef, 49,
		[]inventory.BagItem{{Slot: 121, Template: 3330, Amount: 50}}, nil)
	if _, _, err := wFail.selectDungeonAt(hellSelectReq(291100268, 0, 7), time.Now()); !errors.Is(err, ErrHellTicketInsufficient) {
		t.Fatalf("expected Sky Rift refusal without detection stones, got %v", err)
	}
	chFail := loadFixtureChar(t, storeFail)
	if got := bagQty(t, chFail.State, 3330); got != 50 {
		t.Fatalf("atomic failure must keep 50 invitations, got %d", got)
	}

	// 2. Sky Rift (Mode2=7): consumes both 30 invitations AND 2 detection stones (10305821).
	wSky, storeSky := makeHellTicketFixture(t, 291100268, harlemDef, 49,
		[]inventory.BagItem{
			{Slot: 121, Template: 3330, Amount: 50},
			{Slot: 122, Template: 10305821, Amount: 5},
		}, nil)
	if _, _, err := wSky.selectDungeonAt(hellSelectReq(291100268, 0, 7), time.Now()); err != nil {
		t.Fatalf("Sky Rift selectDungeonAt failed: %v", err)
	}
	chSky := loadFixtureChar(t, storeSky)
	if got := bagQty(t, chSky.State, 3330); got != 20 {
		t.Fatalf("Sky Rift expected 20 invitations left, got %d", got)
	}
	if got := bagQty(t, chSky.State, 10305821); got != 3 {
		t.Fatalf("Sky Rift expected 3 detection stones left, got %d", got)
	}

	// 3. Sky Rift legend free pass 10306033 waives both invitations and detection stones.
	wLeg, storeLeg := makeHellTicketFixture(t, 291100268, harlemDef, 49,
		[]inventory.BagItem{
			{Slot: 121, Template: 10306033, Amount: 2},
			{Slot: 122, Template: 3330, Amount: 50},
			{Slot: 123, Template: 10305821, Amount: 5},
		}, nil)
	if _, _, err := wLeg.selectDungeonAt(hellSelectReq(291100268, 0, 7), time.Now()); err != nil {
		t.Fatalf("Sky Rift legend pass selectDungeonAt failed: %v", err)
	}
	chLeg := loadFixtureChar(t, storeLeg)
	if bagQty(t, chLeg.State, 10306033) != 1 || bagQty(t, chLeg.State, 3330) != 50 || bagQty(t, chLeg.State, 10305821) != 5 {
		t.Fatalf("legend pass should waive invitations and stones")
	}

	// 4. Dedicated Inferno dungeon (7527): consumes 24 invitations even with Mode2=0.
	infernoDef := catalog.DungeonDefinition{
		ID:           7527,
		MinimumLevel: 77,
		BasisLevel:   80,
		Script: catalog.ScriptRecord{Cells: []pvf.Token{
			{Type: 3, Text: "[hell dungeon]"}, {Type: 0, Value: 1},
			{Type: 3, Text: "[hell party required item count]"}, {Type: 0, Value: 24},
			{Type: 3, Text: "[inferno dungeon]"},
		}},
	}
	wInf, storeInf := makeHellTicketFixture(t, 7527, infernoDef, 17,
		[]inventory.BagItem{{Slot: 121, Template: 3330, Amount: 30}}, nil)
	if _, _, err := wInf.selectDungeonAt(hellSelectReq(7527, 0, 0), time.Now()); err != nil {
		t.Fatalf("Inferno selectDungeonAt failed: %v", err)
	}
	chInf := loadFixtureChar(t, storeInf)
	if got := bagQty(t, chInf.State, 3330); got != 6 {
		t.Fatalf("Inferno expected 30-24=6 invitations left, got %d", got)
	}

	// 5. Particular Hell (316 Pandemonium Rift): consumes 2 refined terranium (10158964).
	partDef := catalog.DungeonDefinition{
		ID:           316,
		MinimumLevel: 90,
		BasisLevel:   92,
		DungeonType:  "particular hell",
		Script: catalog.ScriptRecord{Cells: []pvf.Token{
			{Type: 3, Text: "[required item]"},
			{Type: 0, Value: 10158964}, {Type: 0, Value: 2}, {Type: 0, Value: 1},
			{Type: 3, Text: "[/required item]"},
		}},
	}
	wPart, storePart := makeHellTicketFixture(t, 316, partDef, 39,
		[]inventory.BagItem{{Slot: 121, Template: 10158964, Amount: 5}}, nil)
	if _, _, err := wPart.selectDungeonAt(hellSelectReq(316, 0, 0), time.Now()); err != nil {
		t.Fatalf("Particular Hell selectDungeonAt failed: %v", err)
	}
	chPart := loadFixtureChar(t, storePart)
	if got := bagQty(t, chPart.State, 10158964); got != 3 {
		t.Fatalf("Particular Hell expected 5-2=3 terranium left, got %d", got)
	}
}

func TestNormalRunAndRandomHellDoNotConsumeTickets(t *testing.T) {
	w, store := makeHellTicketFixture(t, 70, classicHellDef(70, 75, 0), 17, nil, nil)
	evPath := filepath.Join(t.TempDir(), "events.json")
	evBytes, err := json.Marshal(events.Policy{
		Version:   1,
		HellParty: events.HellPartyPolicy{Enabled: true, TriggerChance: 100, MinDungeonLevel: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evPath, evBytes, 0600); err != nil {
		t.Fatal(err)
	}
	w.eventsPath = evPath
	sess, plan, err := w.selectDungeonAt(hellSelectReq(70, 0, 0), time.Now())
	if err != nil {
		t.Fatalf("normal run with HellParty event enabled must not fail without tickets: %v", err)
	}
	if sess.HasHellRoom {
		t.Fatal("normal run (Mode2=0) must NOT spawn Hell Party even when HellParty event TriggerChance=100")
	}
	if sess.HellMode || sess.HellMode2 != 0 {
		t.Fatalf("normal run must keep HellMode=false HellMode2=0, got %v/%d", sess.HellMode, sess.HellMode2)
	}
	var sawInfo, sawStart bool
	for _, pkt := range plan {
		if pkt.Name == "hell_entry_tickets_spent" {
			t.Fatalf("normal run emitted hell_entry_tickets_spent")
		}
		if pkt.Name == "dungeon_info_sent" {
			sawInfo = true
			if len(pkt.Payload) < 12 || pkt.Payload[10] != 0xff || pkt.Payload[11] != 0xff {
				t.Fatalf("normal run NOTI 28 RandomHell = (%d,%d), want (255,255)", pkt.Payload[10], pkt.Payload[11])
			}
		}
		if pkt.Name == "dungeon_start_map_sent" {
			sawStart = true
			if len(pkt.Payload) < 4 || pkt.Payload[len(pkt.Payload)-3] != 0 {
				t.Fatalf("normal run NOTI 29 IsHellRoom flag = %d, want 0", pkt.Payload[len(pkt.Payload)-3])
			}
		}
	}
	if !sawInfo || !sawStart {
		t.Fatalf("expected NOTI 28 and NOTI 29 in plan, sawInfo=%v sawStart=%v", sawInfo, sawStart)
	}
	ch := loadFixtureChar(t, store)
	if got := bagQty(t, ch.State, 3330); got != 0 {
		t.Fatalf("expected 0 Demon Invitations, got %d", got)
	}

	// Explicit Hell Mode (Mode2=1) with tickets must still assign Hell Party.
	wHell, _ := makeHellTicketFixture(t, 70, classicHellDef(70, 75, 0), 17,
		[]inventory.BagItem{{Slot: 121, Template: 3330, Amount: 22}}, nil)
	wHell.eventsPath = evPath
	hellSess, _, err := wHell.selectDungeonAt(hellSelectReq(70, 0, 1), time.Now())
	if err != nil {
		t.Fatalf("explicit Hell Mode selectDungeonAt failed: %v", err)
	}
	if !hellSess.HellMode || !hellSess.HasHellRoom {
		t.Fatalf("explicit Hell Mode must set HellMode=true HasHellRoom=true, got %v/%v", hellSess.HellMode, hellSess.HasHellRoom)
	}
}

func TestRetryHellDungeonConsumesTicketsAgain(t *testing.T) {
	w, store := makeHellTicketFixture(t, 70, classicHellDef(70, 75, 0), 17,
		[]inventory.BagItem{{Slot: 121, Template: 3330, Amount: 44}}, nil)
	// Run 1: consumes 22 -> 22 left.
	sess1, _, err := w.selectDungeonAt(hellSelectReq(70, 4, 1), time.Now())
	if err != nil {
		t.Fatalf("run 1 failed: %v", err)
	}
	markBossDone := func(s *dungeon.Session) {
		s.Room.X, s.Room.Y = s.Maze.Boss[0], s.Maze.Boss[1]
		s.Room.Boss = true
		s.MarkLoaded()
		s.Monsters = []protocol.DungeonMonster{{Entity: 4096, Template: 1, Level: 75, Rank: 0}}
		if _, err := s.ConfirmDeath(4096, 10, 10); err != nil {
			t.Fatalf("ConfirmDeath: %v", err)
		}
		if !s.Completed() {
			t.Fatal("expected test session to be marked completed")
		}
	}
	markBossDone(sess1)
	w.activeDungeon = sess1
	w.completionSent = true
	w.resultSent = true
	w.loot = &loot.Service{}
	w.cardPlan = &loot.CardPlan{Run: sess1.RunID}
	w.cardReceipt = &loot.CardReceipt{Index: 0}

	// Retry (CMD 72 State=1, Option=0, Source=1): preserves Difficulty=4, HellMode2=1, consumes 22 -> 0 left.
	sess2, _, err := w.settlementExit([]byte{1, 0, 1})
	if err != nil {
		t.Fatalf("retry hell run failed: %v", err)
	}
	if sess2 == nil || sess2.HellMode2 != 1 || sess2.Difficulty != 4 {
		t.Fatalf("retry did not preserve HellMode2/Difficulty: %+v", sess2)
	}
	if got := bagQty(t, w.role.State, 3330); got != 0 {
		t.Fatalf("expected w.role to reflect 0 remaining invitations, got %d", got)
	}
	ch := loadFixtureChar(t, store)
	if got := bagQty(t, ch.State, 3330); got != 0 {
		t.Fatalf("expected DB to reflect 0 remaining invitations, got %d", got)
	}

	// Retry again with 0 tickets left -> ErrHellTicketInsufficient.
	markBossDone(sess2)
	w.activeDungeon = sess2
	w.cardPlan = &loot.CardPlan{Run: sess2.RunID}
	if _, _, err := w.settlementExit([]byte{1, 0, 1}); !errors.Is(err, ErrHellTicketInsufficient) {
		t.Fatalf("expected ErrHellTicketInsufficient on 3rd run, got %v", err)
	}
}

func TestHellModeStartMapSetsIsHellRoomFlagForMinimap(t *testing.T) {
	w, _ := makeHellTicketFixture(t, 70, classicHellDef(70, 75, 0), 17,
		[]inventory.BagItem{{Slot: 121, Template: 3330, Amount: 50}}, nil)
	sess, plan, err := w.selectDungeonAt(hellSelectReq(70, 4, 1), time.Now())
	if err != nil {
		t.Fatalf("selectDungeonAt failed: %v", err)
	}
	if !sess.HasHellRoom || sess.IsHellRoom() {
		t.Fatalf("expected HasHellRoom=true and start room != HellRoom (has=%v room=%v,%v hell=%v)", sess.HasHellRoom, sess.Room.X, sess.Room.Y, sess.HellRoom)
	}
	if sess.NeedsHellPillar() {
		t.Fatal("start room must not need Hell Gate Pillar spawn")
	}
	if !sess.HellRoomFlag() {
		t.Fatal("start room must set HellRoomFlag()=true for minimap pillar icon")
	}
	foundInfo := false
	found := false
	for _, pkt := range plan {
		if pkt.Kind == 0 && pkt.ID == 28 {
			foundInfo = true
			if len(pkt.Payload) <= 12 || pkt.Payload[12] != 0 {
				t.Fatalf("expected NOTI 28 offset 12 (practice mode) == 0, got len=%d byte=%v", len(pkt.Payload), pkt.Payload)
			}
		}
		if pkt.Kind == 0 && pkt.ID == 29 {
			found = true
			if len(pkt.Payload) <= 7 || pkt.Payload[7] != 2 {
				t.Fatalf("expected start NOTI 29 offset 7 HellDifficulty == 2, got %x", pkt.Payload[:min(12, len(pkt.Payload))])
			}
			if len(pkt.Payload) < 4 || pkt.Payload[len(pkt.Payload)-3] != 1 {
				t.Fatalf("expected NOTI 29 trailing IsHellRoom byte == 1, got %x", pkt.Payload[len(pkt.Payload)-4:])
			}
		}
	}
	if !foundInfo {
		t.Fatal("missing NOTI 28 dungeon_info_sent packet")
	}
	if !found {
		t.Fatal("missing NOTI 29 dungeon_start_map_sent packet")
	}

	// Moving into the Hell room must keep HellDifficulty=2 and trailing IsHellRoom=1 even after EnsureHellPartyWave runs.
	sess.MarkLoaded()
	w.activeDungeon = sess
	moveReq := make([]byte, 144)
	moveReq[0] = sess.HellRoom[0]
	moveReq[1] = sess.HellRoom[1]
	moved, movePlan, err := w.moveDungeonRoom(moveReq)
	if err != nil {
		t.Fatalf("moveDungeonRoom to HellRoom failed: %v", err)
	}
	if !moved.IsHellRoom() {
		t.Fatal("expected moved room to be HellRoom")
	}
	foundMove := false
	for _, pkt := range movePlan {
		if pkt.Kind == 0 && pkt.ID == 29 {
			foundMove = true
			if len(pkt.Payload) <= 7 || pkt.Payload[7] != 2 {
				t.Fatalf("expected Hell room NOTI 29 offset 7 HellDifficulty == 2, got %x", pkt.Payload[:min(12, len(pkt.Payload))])
			}
			if len(pkt.Payload) < 4 || pkt.Payload[len(pkt.Payload)-3] != 1 {
				t.Fatalf("expected Hell room NOTI 29 trailing IsHellRoom byte == 1, got %x", pkt.Payload[len(pkt.Payload)-4:])
			}
		}
	}
	if !foundMove {
		t.Fatal("missing NOTI 29 dungeon_next_map_sent packet for Hell room")
	}
}

func TestHellSealDoorMapFlowAndPillar16012DeathAck(t *testing.T) {
	def := catalog.DungeonDefinition{
		ID:           74,
		MinimumLevel: 78,
		BasisLevel:   81,
		Script: catalog.ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[maze info]"},
				{Type: 3, Text: "[hell dungeon]"},
				{Type: 0, Value: 1},
				{Type: 3, Text: "[seal door map index]"},
				{Type: 0, Value: 23373},
				{Type: 3, Text: "[seal door pos]"},
				{Type: 0, Value: 1},
				{Type: 0, Value: 0},
			},
		},
		Mazes: []catalog.DungeonMaze{{
			Index: 0,
			Size:  [2]byte{2, 1},
			Start: [2]byte{0, 0},
			Boss:  [2]byte{1, 0},
			Rooms: []catalog.DungeonRoom{
				{X: 0, Y: 0, Map: 95235},
				{X: 1, Y: 0, Map: 95238, Boss: true},
			},
		}},
	}
	w, _ := makeHellTicketFixture(t, 74, def, 17,
		[]inventory.BagItem{{Slot: 121, Template: 3330, Amount: 50}}, nil)
	w.dungeons.Maps[95235] = catalog.ScriptRecord{Path: "map/start.map"}
	w.dungeons.Maps[95238] = catalog.ScriptRecord{Path: "map/normal.map"}
	w.dungeons.Maps[23373] = catalog.ScriptRecord{
		Path: "map/hell.map",
		Cells: []pvf.Token{
			{Type: 3, Text: "[special passive object]"},
			{Type: 0, Value: 16012},
			{Type: 0, Value: 609},
			{Type: 0, Value: 329},
			{Type: 0, Value: 0},
			{Type: 0, Value: 1},
			{Type: 6, Text: "[hellparty]"},
			{Type: 0, Value: 125},
			{Type: 0, Value: 25},
			{Type: 0, Value: 1},
			{Type: 6, Text: "[/hellparty]"},
			{Type: 3, Text: "[/special passive object]"},
		},
	}
	sess, _, err := w.selectDungeonAt(hellSelectReq(74, 2, 1), time.Now())
	if err != nil {
		t.Fatalf("selectDungeonAt(74) failed: %v", err)
	}
	sess.MarkLoaded()
	w.activeDungeon = sess
	moveReq := make([]byte, 144)
	moveReq[0] = sess.HellRoom[0]
	moveReq[1] = sess.HellRoom[1]
	moved, movePlan, err := w.moveDungeonRoom(moveReq)
	if err != nil {
		t.Fatalf("moveDungeonRoom to HellRoom failed: %v", err)
	}
	if moved.Room.Map != 23373 {
		t.Fatalf("expected NOTI 29 room map 23373, got %d", moved.Room.Map)
	}
	foundNext := false
	for _, pkt := range movePlan {
		if pkt.Kind == 0 && pkt.ID == 29 {
			foundNext = true
			if len(pkt.Payload) < 23 {
				t.Fatalf("unexpected NOTI 29 payload len=%d", len(pkt.Payload))
			}
			if pkt.Payload[7] != 2 {
				t.Fatalf("expected HellDifficulty == 2 for embedded 16012 room, got %d", pkt.Payload[7])
			}
			if pkt.Payload[len(pkt.Payload)-3] != 0 {
				t.Fatalf("expected trailing IsHellRoom == 0 for embedded 16012 room (no double pillar), got %x", pkt.Payload[len(pkt.Payload)-4:])
			}
			gotMap := binary.LittleEndian.Uint32(pkt.Payload[14:18])
			if gotMap != 23373 {
				t.Fatalf("NOTI 29 map ID = %d, want 23373", gotMap)
			}
			cnt := int(pkt.Payload[18])
			if cnt < 6 {
				t.Fatalf("expected >= 6 Hell wave actors in NOTI 29, got %d", cnt)
			}
			hellWaveRows := 0
			for i := 0; i < cnt; i++ {
				row := pkt.Payload[19+i*25 : 19+(i+1)*25]
				if row[18] == 1 {
					if row[0] != 1 || row[1] != 0 {
						t.Fatalf("Hell wave row %d prefix HellWave = %x, want 0100", i, row[0:2])
					}
					hellWaveRows++
				}
			}
			if hellWaveRows != 6 {
				t.Fatalf("expected 6 Hell wave rows with HellWave=1, got %d", hellWaveRows)
			}
		}
	}
	if !foundNext {
		t.Fatal("missing NOTI 29 dungeon_next_map_sent packet")
	}
	moved.MarkLoaded()
	w.activeDungeon = moved
	for _, tpl := range []uint32{16012, 16013, 16057} {
		death := make([]byte, 64)
		binary.LittleEndian.PutUint32(death[0:4], tpl)
		binary.LittleEndian.PutUint16(death[4:6], 65535)
		pkts, err := w.monsterDeathAt(death, time.Now())
		if err != nil {
			t.Fatalf("pillar %d death should succeed, got %v", tpl, err)
		}
		if len(pkts) != 1 || pkts[0].Kind != 1 || pkts[0].ID != 39 {
			t.Fatalf("unexpected pillar %d ack packets: %+v", tpl, pkts)
		}
	}

	// Leave 23373 and re-enter with zero living normal monsters: must send Revisit=true (16 bytes, offset 13 == 0)
	// so the client reuses its cached unlocked 16012 CMap instead of soft-locking on a fresh stage-0 pillar.
	backReq := make([]byte, 144)
	backReq[0] = 0
	backReq[1] = 0
	back, _, err := w.moveDungeonRoom(backReq)
	if err != nil {
		t.Fatalf("move back to (0,0) failed: %v", err)
	}
	back.MarkLoaded()
	w.activeDungeon = back
	reenter, reenterPlan, err := w.moveDungeonRoom(moveReq)
	if err != nil {
		t.Fatalf("re-enter 23373 failed: %v", err)
	}
	foundRevisit := false
	for _, pkt := range reenterPlan {
		if pkt.Kind == 0 && pkt.ID == 29 {
			foundRevisit = true
			if len(pkt.Payload) != 16 || pkt.Payload[13] != 0 {
				t.Fatalf("expected Revisit=true 16-byte NOTI 29 on re-entering 23373, got len=%d firstLoad=%d", len(pkt.Payload), pkt.Payload[13])
			}
		}
	}
	if !foundRevisit {
		t.Fatal("missing NOTI 29 on re-entering 23373")
	}

	// Killing all 6 Hell wave actors confirms cleanly and clears Hell room flags.
	reenter.MarkLoaded()
	w.activeDungeon = reenter
	for _, m := range reenter.Monsters {
		if !m.SpecialPassiveObject {
			continue
		}
		death := make([]byte, 64)
		binary.LittleEndian.PutUint32(death[0:4], uint32(m.Entity))
		binary.LittleEndian.PutUint16(death[4:6], 10)
		if _, err := w.monsterDeathAt(death, time.Now()); err != nil {
			t.Fatalf("Hell wave monster %d death failed: %v", m.Entity, err)
		}
	}
	if w.activeDungeon.HellRoomFlag() || w.activeDungeon.HellDifficultyFlag() != 0 {
		t.Fatalf("expected cleared Hell room flags (false,0), got (%v,%d)", w.activeDungeon.HellRoomFlag(), w.activeDungeon.HellDifficultyFlag())
	}
}

func TestHellPillarAndWaveDropAndPickupFlow(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	lootCat, err := catalog.LoadLoot(filepath.Join(conf, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := loot.Parse(lootCat)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := loot.LoadRules(filepath.Join(conf, "rules.drop.compat.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog(filepath.Join(conf, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(conf, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}

	def := classicHellDef(75, 80, 0)
	def.BasisLevel = 82
	w, store := makeHellTicketFixture(t, 75, def, 17,
		[]inventory.BagItem{{Slot: 121, Template: 3330, Amount: 50}}, nil)
	w.dungeons.Source.Checksum = lootCat.Source.Checksum
	w.service.Catalog.Source.Checksum = lootCat.Source.Checksum
	w.role.ConfigVersion = lootCat.Source.Checksum
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		var m map[string]any
		ok, err := tx.Get("characters", "1", &m)
		if err != nil || !ok {
			return err
		}
		m["config_version"] = lootCat.Source.Checksum
		return tx.Put("characters", "1", m)
	}); err != nil {
		t.Fatal(err)
	}
	w.loot = &loot.Service{
		Store:     store,
		Catalog:   lootCat,
		Tables:    tables,
		Rules:     rules,
		BagRules:  bagRules,
		Equipment: gear,
	}

	sess, _, err := w.selectDungeonAt(hellSelectReq(75, 2, 1), time.Now())
	if err != nil {
		t.Fatalf("selectDungeonAt(75) failed: %v", err)
	}
	sess.MarkLoaded()
	w.activeDungeon = sess
	moveReq := make([]byte, 144)
	moveReq[0] = sess.HellRoom[0]
	moveReq[1] = sess.HellRoom[1]
	moved, _, err := w.moveDungeonRoom(moveReq)
	if err != nil {
		t.Fatalf("moveDungeonRoom failed: %v", err)
	}
	moved.MarkLoaded()
	w.activeDungeon = moved

	// 1. Breaking Hell Pillar 30528 via CMD 39 emits ack + NOTI 38 with drops.
	pillarDeath := make([]byte, 64)
	binary.LittleEndian.PutUint32(pillarDeath[0:4], dungeon.HellGatePillarTemplate)
	binary.LittleEndian.PutUint16(pillarDeath[4:6], 65535)
	pillarPkts, err := w.monsterDeathAt(pillarDeath, time.Now())
	if err != nil {
		t.Fatalf("pillar 30528 CMD 39 failed: %v", err)
	}
	var pillarNoti38 bool
	for _, pkt := range pillarPkts {
		if pkt.Kind == 0 && pkt.ID == 38 {
			pillarNoti38 = true
			if len(pkt.Payload) <= 8 {
				t.Fatalf("expected NOTI 38 with scene drops for pillar break, got len=%d", len(pkt.Payload))
			}
		}
	}
	if !pillarNoti38 {
		t.Fatal("missing NOTI 38 drop packet on Hell Pillar break")
	}

	// 2. Defeating all 6 attached Hell Demons & APCs emits NOTI 38 drops on every kill.
	waveCount := 0
	for _, m := range moved.Monsters {
		if !m.SpecialPassiveObject {
			continue
		}
		waveCount++
		death := make([]byte, 64)
		binary.LittleEndian.PutUint32(death[0:4], uint32(m.Entity))
		binary.LittleEndian.PutUint16(death[4:6], 10)
		pkts, err := w.monsterDeathAt(death, time.Now())
		if err != nil {
			t.Fatalf("wave actor %d death failed: %v", m.Entity, err)
		}
		var sawDrops bool
		for _, pkt := range pkts {
			if pkt.Kind == 0 && pkt.ID == 38 && len(pkt.Payload) > 8 {
				sawDrops = true
			}
		}
		if !sawDrops {
			t.Fatalf("expected NOTI 38 drops for Hell wave actor %d (rank=%d)", m.Entity, m.Rank)
		}
	}
	if waveCount != 6 {
		t.Fatalf("expected 6 Hell wave actors, got %d", waveCount)
	}
	if w.drops == nil || len(w.drops.Objects) < 6 {
		t.Fatalf("expected >= 6 dropped objects from pillar + wave, got %v", w.drops)
	}

	// 3. Pick up a dropped item via CMD 43 and confirm ack succeeds.
	var firstObj uint32
	for objID := range w.drops.Objects {
		firstObj = objID
		break
	}
	pickup := make([]byte, 24)
	binary.LittleEndian.PutUint32(pickup[0:4], firstObj)
	pickPkts, err := w.pickup(pickup)
	if err != nil {
		t.Fatalf("pickup(%d) failed: %v", firstObj, err)
	}
	if len(pickPkts) == 0 || pickPkts[0].ID != 43 {
		t.Fatalf("expected CMD 43 pickup ack, got %+v", pickPkts)
	}
}

func TestLiveWisdomEntryUsesGuidanceStonesAndRandomHellEvent(t *testing.T) {
	prevLive := legacyLiveModeOverride
	legacyLiveModeOverride = true
	defer func() { legacyLiveModeOverride = prevLive }()

	wisdomDef := catalog.DungeonDefinition{
		ID:           catalog.WisdomDungeonID,
		MinimumLevel: 96,
		BasisLevel:   135,
		DungeonType:  "guidance of wisdom",
		Script: catalog.ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[hell dungeon]"},
				{Type: 0, Value: 1},
				{Type: 3, Text: "[hell party required item count add]"},
				{Type: 0, Value: -2},
				{Type: 0, Value: 18},
			},
		},
	}
	w, store := makeHellTicketFixture(t, catalog.WisdomDungeonID, wisdomDef, 182,
		[]inventory.BagItem{{Slot: 10, Template: catalog.WisdomNormalStone, Amount: 40}}, nil,
	)
	w.level = 100
	w.wisdom = &wisdomRuntime{entry: &wisdomEntryRuntime{}}
	if w.useIsolatedWisdomPreview() {
		t.Fatal("expected live mode to bypass isolated 4165 Wisdom preview")
	}
	run, _, err := w.selectDungeonAt(hellSelectReq(catalog.WisdomDungeonID, 2, 0), time.Now())
	if err != nil {
		t.Fatalf("live Wisdom selectDungeonAt failed: %v", err)
	}
	if !run.HellMode || !run.HasHellRoom || run.HellRoom != [2]byte{1, 0} {
		t.Fatalf("expected live Wisdom run with HellMode and boss HellRoom, got mode=%v has=%v room=%v", run.HellMode, run.HasHellRoom, run.HellRoom)
	}
	if got := bagQty(t, loadFixtureChar(t, store).State, catalog.WisdomNormalStone); got != 22 {
		t.Fatalf("expected 40-18=22 Time's Guide Stones left, got %d", got)
	}

	// Verify normal runs (Mode2=0) never spawn random Hell even when GM TriggerChance=100 (contract 61d2de3).
	hellDef := catalog.DungeonDefinition{
		ID:           85,
		MinimumLevel: 70,
		BasisLevel:   73,
		Script: catalog.ScriptRecord{
			Cells: []pvf.Token{
				{Type: 3, Text: "[maze info]"},
				{Type: 3, Text: "[hell dungeon]"},
				{Type: 0, Value: 1},
			},
		},
	}
	rw, rstore := makeHellTicketFixture(t, 85, hellDef, 17,
		[]inventory.BagItem{{Slot: 10, Template: 3330, Amount: 50}}, nil,
	)
	evPath := filepath.Join(t.TempDir(), "events.json")
	if err := os.WriteFile(evPath, []byte(`{"version":1,"hell_party":{"enabled":true,"trigger_chance":100,"min_dungeon_level":1,"drop_count":2,"epic_weight":85,"mythic_weight":15}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rw.eventsPath = evPath
	rrun, _, err := rw.selectDungeonAt(hellSelectReq(85, 0, 0), time.Now())
	if err != nil {
		t.Fatalf("normal run selectDungeonAt failed: %v", err)
	}
	if rrun.HasHellRoom || rrun.HellMode {
		t.Fatalf("normal run (Mode2=0) must keep HasHellRoom=false and HellMode=false, got has=%v mode=%v", rrun.HasHellRoom, rrun.HellMode)
	}
	if got := bagQty(t, loadFixtureChar(t, rstore).State, 3330); got != 50 {
		t.Fatalf("normal run must not consume invitations, got %d", got)
	}
}

func TestMultiplayerHellPreflightsTicketsAndSyncsCatalog(t *testing.T) {
	hellDef := classicHellDef(85, 70, 22)
	leader, lstore := makeHellTicketFixture(t, 85, hellDef, 17,
		[]inventory.BagItem{{Slot: 10, Template: 3330, Amount: 40}}, nil,
	)
	peer, pstore := makeHellTicketFixture(t, 85, hellDef, 17,
		[]inventory.BagItem{{Slot: 10, Template: 3330, Amount: 5}}, nil,
	)
	leader.role.WireID = 10
	peer.role.WireID = 11
	hub := newWorldHub()
	leader.hub = hub
	peer.hub = hub
	party := &multiParty{
		ID:          77,
		LeaderActor: leader.role.WireID,
		Members: []partyMember{
			{ActorID: leader.role.WireID, Session: leader},
			{ActorID: peer.role.WireID, Session: peer},
		},
	}
	leader.party = party
	peer.party = party
	hub.parties[party.ID] = party

	// Peer lacks invitations -> entire party refused and leader keeps all 40 invitations.
	if _, _, err := leader.selectDungeonAt(hellSelectReq(85, 2, 1), time.Now()); !errors.Is(err, ErrHellTicketInsufficient) {
		t.Fatalf("expected ErrHellTicketInsufficient when peer lacks tickets, got %v", err)
	}
	if got := bagQty(t, loadFixtureChar(t, lstore).State, 3330); got != 40 {
		t.Fatalf("leader must not be charged when peer lacks tickets, got %d", got)
	}

	// Give peer enough invitations -> both charged, activeDungeonCatalog synced.
	ch := loadFixtureChar(t, pstore)
	bag, err := inventory.ReadBag(ch.State)
	if err != nil {
		t.Fatal(err)
	}
	bag.Items[0].Amount = 30
	st, err := inventory.SaveBag(ch.State, bag)
	if err != nil {
		t.Fatal(err)
	}
	peer.role.State = st
	if err := pstore.Database().Mutate(func(tx *db100.Tx) error {
		var stMap map[string]any
		if err := json.Unmarshal(st, &stMap); err != nil {
			return err
		}
		return tx.Put("characters", "1", map[string]any{
			"id":             ch.ID,
			"account_id":     ch.AccountID,
			"wire_id":        peer.role.WireID,
			"config_version": ch.ConfigVersion,
			"state":          stMap,
		})
	}); err != nil {
		t.Fatal(err)
	}
	run, plan, err := leader.selectDungeonAt(hellSelectReq(85, 2, 1), time.Now())
	if err != nil {
		t.Fatalf("multiplayer Hell selectDungeonAt failed: %v", err)
	}
	altCat := *leader.dungeons
	leader.activeDungeonCatalog = &altCat
	leader.partyStartDungeonRun(run, plan)
	if peer.activeDungeonCatalog != &altCat {
		t.Fatal("expected partyStartDungeonRun to sync activeDungeonCatalog to peer")
	}
	if got := bagQty(t, loadFixtureChar(t, lstore).State, 3330); got != 18 {
		t.Fatalf("leader expected 40-22=18 left, got %d", got)
	}
	if got := bagQty(t, loadFixtureChar(t, pstore).State, 3330); got != 8 {
		t.Fatalf("peer expected 30-22=8 left, got %d", got)
	}
}

func TestMultiplayerDynamicHellEnemyAndGuidanceDummyRollPeerDrops(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	lootCat, err := catalog.LoadLoot(filepath.Join(conf, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := loot.Parse(lootCat)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := loot.LoadRules(filepath.Join(conf, "rules.drop.compat.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog(filepath.Join(conf, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules(filepath.Join(conf, "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}

	wisdomDef := catalog.DungeonDefinition{
		ID:          catalog.WisdomDungeonID,
		BasisLevel:  100,
		DungeonType: "guidance of wisdom",
	}
	hub := newWorldHub()
	leader, _, _ := makeTestMPPlayer(hub, 961, 61, "WisLead", 38, 0, 100, 200)
	peer, peerGot, peerMu := makeTestMPPlayer(hub, 962, 62, "WisPeer", 38, 0, 100, 200)
	inviteAcceptMP(t, leader, peer)

	leader.loot = &loot.Service{Catalog: lootCat, Tables: tables, Rules: rules, BagRules: bagRules, Equipment: gear}
	peer.loot = &loot.Service{Catalog: lootCat, Tables: tables, Rules: rules, BagRules: bagRules, Equipment: gear}

	ds := &dungeon.Session{
		RunID:       "mp-dyn-hell-1",
		Definition:  wisdomDef,
		Maze:        catalog.DungeonMaze{Start: [2]byte{0, 0}, Boss: [2]byte{1, 0}},
		Room:        catalog.DungeonRoom{X: 1, Y: 0, Map: catalog.WisdomDungeonBoss, Boss: true},
		HellMode:    true,
		HasHellRoom: true,
		HellRoom:    [2]byte{1, 0},
		NextEntity:  4300,
		Loaded:      true,
		Dead:        map[uint16]bool{},
		Monsters:    []protocol.DungeonMonster{},
		HellPillarTemplates: map[uint32]bool{
			109054514: true,
		},
	}
	leader.activeDungeon = ds
	leader.partyStartDungeonRun(ds, nil)
	drainCaptured(peerGot, peerMu)

	// 1. Dynamic Hell enemy (entity 4210, killer = leader WireID) must roll independent drops for peer.
	dynEnemy := make([]byte, 64)
	binary.LittleEndian.PutUint32(dynEnemy[0:4], 4210)
	binary.LittleEndian.PutUint16(dynEnemy[4:6], leader.role.WireID)
	if _, err := leader.monsterDeathAt(dynEnemy, time.Now()); err != nil {
		t.Fatalf("dynamic enemy death failed: %v", err)
	}
	pkts1 := drainCaptured(peerGot, peerMu)
	if peer.drops == nil || len(peer.drops.Objects) == 0 {
		t.Fatalf("expected peer to receive independent drops for dynamic Hell enemy, pkts=%+v", pkts1)
	}
	for objID, d := range peer.drops.Objects {
		if d.Owner != peer.role.WireID {
			t.Fatalf("peer drop %d owned by %d, want peer WireID %d", objID, d.Owner, peer.role.WireID)
		}
		if _, dup := leader.drops.Objects[objID]; dup {
			t.Fatalf("drop object %d collided between leader and peer", objID)
		}
	}

	// 2. Unowned Guidance pillar dummy (entity 4211, killer = 0xFFFF) must trigger peer GuidancePillarBurst,
	// NOT forward leader's own drops.
	prevPeerCount := len(peer.drops.Objects)
	dynDummy := make([]byte, 64)
	binary.LittleEndian.PutUint32(dynDummy[0:4], 4211)
	binary.LittleEndian.PutUint16(dynDummy[4:6], 65535)
	if _, err := leader.monsterDeathAt(dynDummy, time.Now()); err != nil {
		t.Fatalf("guidance dummy death failed: %v", err)
	}
	pkts2 := drainCaptured(peerGot, peerMu)
	noti38Count := 0
	for _, p := range pkts2 {
		if p.Kind == 0 && p.ID == 38 {
			noti38Count++
		}
	}
	if noti38Count != 1 {
		t.Fatalf("expected exactly 1 NOTI 38 Guidance burst packet on peer, got %d (%+v)", noti38Count, pkts2)
	}
	if len(peer.drops.Objects) <= prevPeerCount {
		t.Fatalf("expected peer GuidancePillarBurst to add drops (%d -> %d)", prevPeerCount, len(peer.drops.Objects))
	}
	for objID, d := range peer.drops.Objects {
		if d.Owner != peer.role.WireID {
			t.Fatalf("peer burst drop %d owned by %d, want peer WireID %d", objID, d.Owner, peer.role.WireID)
		}
		if _, dup := leader.drops.Objects[objID]; dup {
			t.Fatalf("burst object %d collided between leader and peer", objID)
		}
	}
}
