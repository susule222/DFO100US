package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"dfolan/internal/world"
)

func TestSpacetimeCandidateRefusesWithoutExplicitRuntime(t *testing.T) {
	w := &worldSession{}
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if _, err := w.openSpacetimeGate(100002990, now); err == nil || w.spacetimePermit.id != 0 {
		t.Fatal("inactive candidate issued a gate permit")
	}
	if _, _, err := w.selectSpacetimeDungeon(protocol.DungeonSelection{ID: 100002990}, now); err == nil || w.spacetimeRunSeason != "" {
		t.Fatal("inactive candidate admitted a run")
	}
}

func TestSpacetimeWeeklyStageWindowBoundaries(t *testing.T) {
	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	const week = 7 * 24 * time.Hour
	v := spacetimeRuntime{stage: 3, weeklyStages: true, client: spacetimeClientWindow{start: start, end: start.Add(4 * week)}}
	for _, tc := range []struct {
		at   time.Duration
		want uint8
	}{{-1, 0}, {0, 1}, {week - 1, 1}, {week, 2}, {2*week - 1, 2}, {2 * week, 3}, {3 * week, 3}, {4*week - 1, 3}, {4 * week, 0}} {
		if got := v.stageAt(start, start.Add(tc.at)); got != tc.want {
			t.Fatalf("phase %s -> %d; expected %d", tc.at, got, tc.want)
		}
	}
	if v.stageAt(start.Add(time.Second), start.Add(week)) != 0 {
		t.Fatal("a changed policy start reused the client's weekly timetable")
	}
	v.client.end = start.Add(2 * week)
	if v.hasWeeklyWindow() || v.stageAt(start, start) != 0 {
		t.Fatal("a window with no third week advertised automatic stages")
	}
	v.weeklyStages = false
	if v.stageAt(time.Time{}, start) != 3 {
		t.Fatal("explicit manual stage behavior changed")
	}
}

func TestSpacetimeCandidateSourceBundle(t *testing.T) {
	root := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if root == "" {
		t.Skip("no isolated legacy activity source bundle supplied")
	}
	const source = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	r, err := loadSpacetimeRuntime(root, source, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.catalog.Dungeons) != 27 || len(r.startFP) != 26 || len(r.fixtures) != 27 {
		t.Fatalf("unexpected isolated route set: %d/%d/%d", len(r.catalog.Dungeons), len(r.startFP), len(r.fixtures))
	}
	b, err := os.ReadFile(filepath.Join(root, "source-rules.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta struct {
		Quest      catalog.LegacySpacetimeFinalChain `json:"spacetime_final_quest"`
		Prize      catalog.LegacySpacetimePrize      `json:"spacetime_final_prize"`
		Unresolved map[uint16][]uint32               `json:"unresolved_reward_templates"`
	}
	if err = json.Unmarshal(b, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Quest.Final != 0 {
		q := meta.Quest
		if q.Intro != 12601 || q.Final != 12602 || q.NPC != 100001529 || q.Dungeon != 100003040 || q.Reward != 50081862 || q.Quantity != 1 ||
			!q.AccountShared || q.StringKeys[7] != "20220113_Spacetime_Solve_02" || len(meta.Unresolved[513]) != 0 || r.startFP[q.Dungeon] != 0 {
			t.Fatalf("invalid isolated final quest chain or unverified final entry fee: %+v", q)
		}
	}
	if meta.Prize.Box != 0 {
		p, err := catalog.ParseLegacySpacetimePrize(meta.Prize.BoxAsset, meta.Prize.AuraAsset)
		if err != nil || p.Box != catalog.SpacetimeFinalReward || p.Contents != catalog.SpacetimeFinalAura ||
			p.BoxAttach != "[account]" || p.ContentsAttach != "[trade]" || len(meta.Unresolved[513]) != 0 {
			t.Fatalf("unexpected source binding or unresolved reward: %d %+v %v", p.Contents, meta.Unresolved[513], err)
		}
	}
	t.Logf("source-identified terminal fixtures: %+v", r.fixtures)
}

func TestSpacetimeIntroQuestRemoteAcceptAndHendonMeet(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 5, 2, 6, 21, 0, time.UTC)

	const digest = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	src := pvf.ArchiveSnapshot{Checksum: digest}

	s, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "spacetime_q12601.db"), SkipSeed: true})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate db: %v", err)
	}
	account, err := s.DevelopmentAccount(ctx, "spacetime-q12601")
	if err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	role, err := s.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "TravelerTest",
		ConfigVersion: digest,
		State:         json.RawMessage(`{"level":38}`),
	}, 20)
	if err != nil {
		t.Fatalf("create char: %v", err)
	}
	role.WireID = 48

	eventsPath := filepath.Join(t.TempDir(), "events.json")
	pol := events.Neutral()
	pol.Spacetime = events.SummerAttendancePolicy{Enabled: true, StartsAt: start.Format(time.RFC3339), EndsAt: end.Format(time.RFC3339)}
	rawPol, err := json.Marshal(pol)
	if err != nil {
		t.Fatalf("marshal policy: %v", err)
	}
	if err := os.WriteFile(eventsPath, rawPol, 0o600); err != nil {
		t.Fatalf("write events.json: %v", err)
	}

	worldCat := catalog.WorldCatalog{
		Source: src,
		Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(39, 0): {Town: 39, Area: 0, Walkable: [][4]int32{{16, 176, 3540, 280}}},
			catalog.AreaKey(40, 0): {Town: 40, Area: 0, Walkable: [][4]int32{{16, 176, 3540, 400}}},
		},
	}
	v := &spacetimeRuntime{
		catalog:      catalog.DungeonCatalog{Source: src},
		stage:        3,
		weeklyStages: true,
		prize:        catalog.LegacySpacetimePrize{Box: catalog.SpacetimeFinalReward},
		client:       spacetimeClientWindow{start: start, end: end},
	}
	westCoast := storage.WorldPosition{Town: 40, Area: 0, X: 1701, Y: 346}
	hendonEdge := storage.WorldPosition{Town: 39, Area: 0, X: 1850, Y: 300}
	w := &worldSession{
		account:    account,
		role:       role,
		level:      38,
		state:      storage.WorldState{Position: westCoast},
		eventsPath: eventsPath,
		spacetime:  v,
		characters: &character.Service{Store: s},
		service:    &world.Service{Store: s, Catalog: worldCat},
		fatigue:    &character.FatigueService{Store: s, Rules: character.FatigueRules{DailyLimit: 156, RoomCost: 1}, Location: time.UTC, EventsPath: eventsPath},
		loot: &loot.Service{
			Store:   s,
			Catalog: catalog.LootCatalog{Source: src, Items: map[uint32]catalog.LootItem{}},
			BagRules: inventory.BagRules{
				Source:            digest,
				MissingStackLimit: 1000,
				Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
			},
		},
	}

	const intro = catalog.SpacetimeIntroQuestID

	// 1. Accept 12601 remotely from Quest Book in West Coast (Town 40, Area 0).
	plan, err := w.handleSpacetimeQuest(ctx, intro, storage.SpacetimeQuestAccept, now)
	if err != nil || len(plan) < 4 || plan[0].Kind != 1 || plan[0].ID != 31 {
		t.Fatalf("remote accept 12601 from West Coast failed: err=%v plan=%+v", err, plan)
	}

	// 2. Abandon remotely from West Coast and re-accept.
	plan, err = w.handleSpacetimeQuest(ctx, intro, storage.SpacetimeQuestAbandon, now)
	if err != nil || len(plan) < 4 || plan[0].Kind != 1 || plan[0].ID != 32 {
		t.Fatalf("remote abandon 12601 from West Coast failed: err=%v plan=%+v", err, plan)
	}
	plan, err = w.handleSpacetimeQuest(ctx, intro, storage.SpacetimeQuestAccept, now)
	if err != nil || len(plan) < 4 || plan[0].Kind != 1 || plan[0].ID != 31 {
		t.Fatalf("re-accept 12601 from West Coast failed: err=%v plan=%+v", err, plan)
	}

	// 3. Cannot satisfy [meet npc] 100001529 or hand in while still in West Coast.
	if _, err := w.handleSpacetimeQuest(ctx, intro, storage.SpacetimeQuestMeet, now); err == nil {
		t.Fatal("expected SpacetimeQuestMeet to fail outside Hendon Myre")
	}
	if _, err := w.handleSpacetimeQuest(ctx, intro, storage.SpacetimeQuestHandIn, now); err == nil {
		t.Fatal("expected SpacetimeQuestHandIn to fail before meeting Traveler")
	}

	// 4. Moving to Hendon Myre (Town 39, Area 0) allows meeting Traveler even with CMD 35 X-offset lag.
	w.state.Position = hendonEdge
	plan, err = w.handleSpacetimeQuest(ctx, intro, storage.SpacetimeQuestMeet, now)
	if err != nil || len(plan) < 3 {
		t.Fatalf("SpacetimeQuestMeet in Hendon Myre failed: err=%v plan=%+v", err, plan)
	}

	// 5. Complete/hand-in 12601 ([complete npc index] -1) succeeds even after moving back to West Coast.
	w.state.Position = westCoast
	plan, err = w.handleSpacetimeQuest(ctx, intro, storage.SpacetimeQuestHandIn, now)
	if err != nil || len(plan) < 5 || plan[0].Kind != 1 || plan[0].ID != 34 || plan[1].Kind != 0 || plan[1].ID != 14 {
		t.Fatalf("SpacetimeQuestHandIn failed: err=%v plan=%+v", err, plan)
	}
	if bag, err := inventory.ReadBag(w.role.State); err != nil || bag.Gold != 100 {
		t.Fatalf("expected 100 gold reward from Q12601, got bag=%+v err=%v", bag, err)
	}
}

func TestSpacetimeSelectAcceptsDesignatedDifficulty1AndSameAreaDrift(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("requires the source bundle")
	}
	lootData, err := catalog.LoadLoot(filepath.Join("..", "..", "configs", "us100", "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := loadSpacetimeRuntime(bundle, lootData.Source.Checksum, 3)
	if err != nil {
		t.Fatal(err)
	}
	zone := time.FixedZone("UTC+08", 8*3600)
	window := spacetimeClientWindow{
		start:         time.Date(2026, 12, 1, 8, 0, 0, 0, zone),
		end:           time.Date(2026, 12, 22, 8, 0, 0, 0, zone),
		rewardSprites: true,
	}
	v.client = window
	v.weeklyStages = v.hasWeeklyWindow()
	now := window.start.Add(time.Minute)
	ctx := context.Background()
	dir := t.TempDir()
	s, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "spacetime-diff1.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err = s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := s.DevelopmentAccount(ctx, "spacetime-diff1-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := s.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "DiffOneTester",
		ConfigVersion: v.catalog.Source.Checksum,
		State:         json.RawMessage(`{"level":85}`),
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 48
	// Grant one bound Spacetime entrance ticket (50081861).
	bagRules, err := inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	role, _, err = s.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, "seed-ticket", "test", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, e := inventory.ReadBag(cur.State)
		if e != nil {
			return nil, nil, e
		}
		b, _, e = b.Add(v.tickets, bagRules, catalog.SpacetimeTicketBound, 1)
		if e != nil {
			return nil, nil, e
		}
		ns, e := inventory.SaveBag(cur.State, b)
		return ns, json.RawMessage(`{}`), e
	})
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 48

	pol := events.Neutral()
	pol.Spacetime = events.SummerAttendancePolicy{Enabled: true, StartsAt: window.start.Format(time.RFC3339), EndsAt: window.end.Format(time.RFC3339)}
	eventsPath := filepath.Join(dir, "events.json")
	j, _ := json.Marshal(pol)
	if err = os.WriteFile(eventsPath, j, 0600); err != nil {
		t.Fatal(err)
	}
	baseWorld := catalog.WorldCatalog{
		Source: v.catalog.Source,
		Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(39, 0): {Town: 39, Area: 0, Walkable: [][4]int32{{16, 176, 3540, 280}}},
			catalog.AreaKey(40, 0): {Town: 40, Area: 0, Walkable: [][4]int32{{16, 176, 3540, 400}}},
		},
	}
	w := &worldSession{
		account:    account,
		role:       role,
		level:      85,
		state:      storage.WorldState{Position: storage.WorldPosition{Town: 39, Area: 0, X: 2345, Y: 217}},
		eventsPath: eventsPath,
		dungeons:   &v.catalog,
		spacetime:  v,
		characters: &character.Service{Store: s},
		service:    &world.Service{Store: s, Catalog: baseWorld},
		fatigue:    &character.FatigueService{Store: s, Rules: character.FatigueRules{DailyLimit: 156, RoomCost: 1}, Location: time.UTC, EventsPath: eventsPath},
		loot:       &loot.Service{Store: s, Catalog: lootData, BagRules: bagRules},
	}

	// Complete intro quest Q12601 in Hendon Myre.
	if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestAccept, now); err != nil {
		t.Fatalf("accept Q12601: %v", err)
	}
	if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestMeet, now); err != nil {
		t.Fatalf("meet Traveler: %v", err)
	}
	if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestHandIn, now); err != nil {
		t.Fatalf("hand in Q12601: %v", err)
	}

	// 1. Refuse outside Hendon Myre (Town 40).
	w.state.Position = storage.WorldPosition{Town: 40, Area: 0, X: 1701, Y: 346}
	if _, err := w.openSpacetimeGate(100002992, now); err == nil {
		t.Fatal("expected openSpacetimeGate to refuse outside Hendon Myre")
	}

	// 2. Stale selectingDungeon=true in Hendon Myre must NOT deadlock openSpacetimeGate.
	w.state.Position = storage.WorldPosition{Town: 39, Area: 0, X: 2345, Y: 217}
	w.selectingDungeon = true
	if _, err := w.openSpacetimeGate(100002992, now); err != nil {
		t.Fatalf("openSpacetimeGate deadlocked with stale selectingDungeon=true: %v", err)
	}

	// 3. Difficulty 2 must still be rejected.
	if _, _, err := w.selectSpacetimeDungeon(protocol.DungeonSelection{ID: 100002992, Difficulty: 2, Mode2: 1, Extra16: 0xffff}, now); err == nil {
		t.Fatal("expected Difficulty 2 to be rejected")
	}

	// 4. Re-open gate, drift X/Y slightly within Town 39 Area 0, then enter with Difficulty 1 (exact live wire bytes).
	gatePlan, err := w.openSpacetimeGate(100002992, now)
	if err != nil {
		t.Fatalf("re-openSpacetimeGate: %v", err)
	}
	if len(gatePlan) != 2 || gatePlan[0].Kind != 1 || gatePlan[0].ID != 15 || !bytes.Equal(gatePlan[0].Payload, []byte{1}) ||
		gatePlan[1].Kind != 0 || gatePlan[1].ID != 27 || !bytes.Equal(gatePlan[1].Payload, protocol.EnterDungeonSelectionDirect()) {
		t.Fatalf("openSpacetimeGate expected ACK 15 + direct NOTI 27, got %+v", gatePlan)
	}
	w.state.Position = storage.WorldPosition{Town: 39, Area: 0, X: 2210, Y: 246}
	run, plan, err := w.selectSpacetimeDungeon(protocol.DungeonSelection{ID: 100002992, Difficulty: 1, Mode2: 1, Extra16: 0xffff}, now)
	if err != nil || run == nil || len(plan) < 4 || plan[0].ID != 16 {
		t.Fatalf("selectSpacetimeDungeon Difficulty=1 after in-area drift failed: run=%v plan=%d err=%v", run, len(plan), err)
	}
	var sawNoti28 bool
	for _, p := range plan {
		if p.Kind == 0 && p.ID == 28 {
			sawNoti28 = true
			if len(p.Payload) < 5 || p.Payload[4] != 1 {
				t.Fatalf("expected NOTI 28 Difficulty=1, got payload=%x", p.Payload)
			}
		}
	}
	if !sawNoti28 {
		t.Fatalf("missing NOTI 28 in selectSpacetimeDungeon plan: %+v", plan)
	}

	// 5. Verify terminal drops auto-configure cleanly against the live equipment catalog.
	baseEq, err := inventory.LoadEquipmentCatalog(filepath.Join("..", "..", "configs", "us100", "equipment.generated.json"), lootData.Source.Checksum)
	if err != nil {
		t.Fatalf("LoadEquipmentCatalog: %v", err)
	}
	if _, err := v.configureTerminalDrops(baseEq, bagRules); err != nil {
		t.Fatalf("configureTerminalDrops failed: %v", err)
	}
	if v.terminalDrops == nil || len(v.terminalDrops.tables) != 26 {
		t.Fatalf("expected 26 spacetime terminal drop tables, got %+v", v.terminalDrops)
	}
}

func TestSpacetimeOpenGateEmitsDirectNoti27(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	now := start.Add(time.Hour)
	const digest = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	src := pvf.ArchiveSnapshot{Checksum: digest}

	dir := t.TempDir()
	s, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "spacetime_direct_noti27.db"), SkipSeed: true})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate db: %v", err)
	}
	account, err := s.DevelopmentAccount(ctx, "spacetime-direct-noti27")
	if err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	role, err := s.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "DirectTraveler",
		ConfigVersion: digest,
		State:         json.RawMessage(`{"level":85}`),
	}, 20)
	if err != nil {
		t.Fatalf("create char: %v", err)
	}
	role.WireID = 48

	ticketCat := catalog.LootCatalog{
		Source: src,
		Items: map[uint32]catalog.LootItem{
			catalog.SpacetimeTicketBound: {ID: catalog.SpacetimeTicketBound, Kind: "stackable", StackableType: "[throw]", StackLimit: 1000},
		},
	}
	bagRules := inventory.BagRules{
		Source:            digest,
		MissingStackLimit: 1000,
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
	}
	role, _, err = s.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, "seed-ticket", "test", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, e := inventory.ReadBag(cur.State)
		if e != nil {
			return nil, nil, e
		}
		b, _, e = b.Add(ticketCat, bagRules, catalog.SpacetimeTicketBound, 1)
		if e != nil {
			return nil, nil, e
		}
		ns, e := inventory.SaveBag(cur.State, b)
		return ns, json.RawMessage(`{}`), e
	})
	if err != nil {
		t.Fatalf("seed ticket: %v", err)
	}
	role.WireID = 48

	eventsPath := filepath.Join(dir, "events.json")
	pol := events.Neutral()
	pol.Spacetime = events.SummerAttendancePolicy{Enabled: true, StartsAt: start.Format(time.RFC3339), EndsAt: end.Format(time.RFC3339)}
	rawPol, err := json.Marshal(pol)
	if err != nil {
		t.Fatalf("marshal policy: %v", err)
	}
	if err := os.WriteFile(eventsPath, rawPol, 0o600); err != nil {
		t.Fatalf("write events.json: %v", err)
	}

	const routeID uint32 = 100002991
	const startMap uint32 = 100006500
	dgnCat := catalog.DungeonCatalog{
		Source: src,
		Dungeons: map[uint32]catalog.DungeonDefinition{
			routeID: {
				ID:           routeID,
				MinimumLevel: 17,
				BasisLevel:   17,
				DungeonType:  "guidance of wisdom",
				Mazes: []catalog.DungeonMaze{
					{
						Index: 0,
						Size:  [2]byte{1, 1},
						Start: [2]byte{0, 0},
						Boss:  [2]byte{0, 0},
						Rooms: []catalog.DungeonRoom{{X: 0, Y: 0, Map: startMap, Boss: true}},
					},
				},
			},
		},
		Maps: map[uint32]catalog.ScriptRecord{
			startMap: {Path: "live/event/kor/2022/0113_spacetime/map/icecave/presant_icecave_00.map"},
		},
	}
	v := &spacetimeRuntime{
		catalog: dgnCat,
		rules: catalog.LegacySpacetimeRules{
			Tickets:     [2]uint32{catalog.SpacetimeTicketBound, catalog.SpacetimeTicketAccount},
			MaxEnergy:   100,
			Charge:      10,
			UpgradeCost: 100,
			Routes:      []catalog.LegacySpacetimeRoute{{ID: routeID, Band: "normal", Era: 1}},
		},
		startFP:      map[uint32]uint16{routeID: 8},
		fixtures:     map[uint32]uint32{routeID: 109014187},
		stage:        3,
		weeklyStages: true,
		prize:        catalog.LegacySpacetimePrize{Box: catalog.SpacetimeFinalReward},
		tickets:      ticketCat,
		client:       spacetimeClientWindow{start: start, end: end, rewardSprites: true},
	}
	worldCat := catalog.WorldCatalog{
		Source: src,
		Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(39, 0): {Town: 39, Area: 0, Walkable: [][4]int32{{16, 176, 3540, 280}}},
		},
	}
	w := &worldSession{
		account:    account,
		role:       role,
		level:      85,
		state:      storage.WorldState{Position: storage.WorldPosition{Town: 39, Area: 0, X: 2210, Y: 246}},
		eventsPath: eventsPath,
		dungeons:   &dgnCat,
		spacetime:  v,
		characters: &character.Service{Store: s},
		service:    &world.Service{Store: s, Catalog: worldCat},
		fatigue:    &character.FatigueService{Store: s, Rules: character.FatigueRules{DailyLimit: 156, RoomCost: 1}, Location: time.UTC, EventsPath: eventsPath},
		loot:       &loot.Service{Store: s, Catalog: ticketCat, BagRules: bagRules},
	}

	if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestAccept, now); err != nil {
		t.Fatalf("accept Q12601: %v", err)
	}
	if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestMeet, now); err != nil {
		t.Fatalf("meet Traveler: %v", err)
	}
	if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestHandIn, now); err != nil {
		t.Fatalf("hand in Q12601: %v", err)
	}

	gatePlan, err := w.openSpacetimeGate(routeID, now)
	if err != nil {
		t.Fatalf("openSpacetimeGate: %v", err)
	}
	if len(gatePlan) != 2 ||
		gatePlan[0].Kind != 1 || gatePlan[0].ID != 15 || !bytes.Equal(gatePlan[0].Payload, []byte{1}) ||
		gatePlan[1].Kind != 0 || gatePlan[1].ID != 27 || !bytes.Equal(gatePlan[1].Payload, protocol.EnterDungeonSelectionDirect()) || gatePlan[1].Payload[0] != 1 {
		t.Fatalf("openSpacetimeGate returned unexpected plan: %+v", gatePlan)
	}

	w.selectingDungeon = true
	run, plan, err := w.selectSpacetimeDungeon(protocol.DungeonSelection{ID: routeID, Difficulty: 1, Mode2: 1, Extra16: 0xffff}, now)
	if err != nil || run == nil {
		t.Fatalf("selectSpacetimeDungeon: run=%v err=%v", run, err)
	}
	var sawNoti28 bool
	for _, p := range plan {
		if p.Kind == 0 && p.ID == 28 {
			sawNoti28 = true
			if len(p.Payload) < 5 || p.Payload[4] != 1 {
				t.Fatalf("NOTI 28 Difficulty = %v, want 1", p.Payload)
			}
		}
	}
	if !sawNoti28 {
		t.Fatalf("missing NOTI 28 in plan: %+v", plan)
	}
}

func TestSpacetimeTerminalAcceptsPlayerKillerAndCompletes(t *testing.T) {
	const routeID uint32 = 100002992
	const mapID uint32 = 100006505
	const fixtureTpl uint32 = 109014187
	const sandglassObj uint32 = 109083376
	const normalMobTpl uint32 = 109014173
	const digest = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"

	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	for _, tc := range []struct {
		name   string
		killer func(wireID uint16) uint16
	}{
		{name: "player_wire_id", killer: func(wireID uint16) uint16 { return wireID }},
		{name: "sentinel_ffff", killer: func(uint16) uint16 { return 65535 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
			end := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
			now := start.Add(time.Hour)
			src := pvf.ArchiveSnapshot{Checksum: digest}

			dir := t.TempDir()
			s, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "spacetime_terminal.db"), SkipSeed: true})
			if err != nil {
				t.Fatalf("open db: %v", err)
			}
			t.Cleanup(func() { s.Close() })
			if err := s.Migrate(ctx); err != nil {
				t.Fatalf("migrate db: %v", err)
			}
			account, err := s.DevelopmentAccount(ctx, "spacetime-terminal-"+tc.name)
			if err != nil {
				t.Fatalf("ensure account: %v", err)
			}
			role, err := s.CreateCharacter(ctx, storage.Character{
				AccountID:     account,
				Name:          "TerminalHero",
				ConfigVersion: digest,
				State:         json.RawMessage(`{"level":85}`),
			}, 20)
			if err != nil {
				t.Fatalf("create char: %v", err)
			}
			role.WireID = 10

			ticketCat := catalog.LootCatalog{
				Source: src,
				Items: map[uint32]catalog.LootItem{
					catalog.SpacetimeTicketBound: {ID: catalog.SpacetimeTicketBound, Kind: "stackable", StackableType: "[throw]", StackLimit: 1000},
				},
			}
			bagRules := inventory.BagRules{
				Source:            digest,
				MissingStackLimit: 1000,
				Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
			}
			role, _, err = s.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, "seed-ticket", "test", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
				b, e := inventory.ReadBag(cur.State)
				if e != nil {
					return nil, nil, e
				}
				b, _, e = b.Add(ticketCat, bagRules, catalog.SpacetimeTicketBound, 1)
				if e != nil {
					return nil, nil, e
				}
				ns, e := inventory.SaveBag(cur.State, b)
				return ns, json.RawMessage(`{}`), e
			})
			if err != nil {
				t.Fatalf("seed ticket: %v", err)
			}
			role.WireID = 10

			eventsPath := filepath.Join(dir, "events.json")
			pol := events.Neutral()
			pol.Spacetime = events.SummerAttendancePolicy{Enabled: true, StartsAt: start.Format(time.RFC3339), EndsAt: end.Format(time.RFC3339)}
			rawPol, _ := json.Marshal(pol)
			if err := os.WriteFile(eventsPath, rawPol, 0o600); err != nil {
				t.Fatalf("write events.json: %v", err)
			}

			var v *spacetimeRuntime
			if bundle != "" {
				v, err = loadSpacetimeRuntime(bundle, digest, 3)
				if err != nil {
					t.Fatalf("loadSpacetimeRuntime: %v", err)
				}
				v.client = spacetimeClientWindow{start: start, end: end, rewardSprites: true}
				v.weeklyStages = v.hasWeeklyWindow()
			} else {
				bossMap := catalog.ScriptRecord{
					Path: "spacetime/test_boss.map",
					Cells: []pvf.Token{
						{Type: 3, Text: "[passive object]"},
						{Type: 0, Value: int32(sandglassObj)}, {Type: 0, Value: 804}, {Type: 0, Value: 280}, {Type: 0, Value: 0},
						{Type: 3, Text: "[monster]"},
						{Type: 0, Value: int32(normalMobTpl)}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 392}, {Type: 0, Value: 278}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1},
						{Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
						{Type: 0, Value: int32(fixtureTpl)}, {Type: 0, Value: 1}, {Type: 0, Value: 0}, {Type: 0, Value: 805}, {Type: 0, Value: 276}, {Type: 0, Value: 0}, {Type: 0, Value: 1}, {Type: 0, Value: 1},
						{Type: 6, Text: "[fixed]"}, {Type: 6, Text: "[normal]"},
					},
				}
				dgnCat := catalog.DungeonCatalog{
					Source: src,
					Dungeons: map[uint32]catalog.DungeonDefinition{
						routeID: {
							ID:           routeID,
							MinimumLevel: 17,
							BasisLevel:   17,
							DungeonType:  "guidance of wisdom",
							Mazes: []catalog.DungeonMaze{
								{
									Index: 0,
									Size:  [2]byte{1, 1},
									Start: [2]byte{0, 0},
									Boss:  [2]byte{0, 0},
									Rooms: []catalog.DungeonRoom{{X: 0, Y: 0, Map: mapID, Boss: true}},
								},
							},
						},
					},
					Maps: map[uint32]catalog.ScriptRecord{mapID: bossMap},
				}
				v = &spacetimeRuntime{
					catalog: dgnCat,
					rules: catalog.LegacySpacetimeRules{
						Tickets:     [2]uint32{catalog.SpacetimeTicketBound, catalog.SpacetimeTicketAccount},
						MaxEnergy:   100,
						Charge:      10,
						UpgradeCost: 100,
						Routes:      []catalog.LegacySpacetimeRoute{{ID: routeID, Band: "normal", Era: 1}},
					},
					startFP:      map[uint32]uint16{routeID: 8},
					fixtures:     map[uint32]uint32{routeID: fixtureTpl},
					stage:        3,
					weeklyStages: true,
					prize:        catalog.LegacySpacetimePrize{Box: catalog.SpacetimeFinalReward},
					tickets:      ticketCat,
					client:       spacetimeClientWindow{start: start, end: end, rewardSprites: true},
				}
			}

			worldCat := catalog.WorldCatalog{
				Source: src,
				Areas: map[string]catalog.WorldArea{
					catalog.AreaKey(39, 0): {Town: 39, Area: 0, Walkable: [][4]int32{{16, 176, 3540, 280}}},
				},
			}
			w := &worldSession{
				account:    account,
				role:       role,
				level:      85,
				state:      storage.WorldState{Position: storage.WorldPosition{Town: 39, Area: 0, X: 2210, Y: 246}},
				eventsPath: eventsPath,
				dungeons:   &v.catalog,
				spacetime:  v,
				characters: &character.Service{Store: s},
				service:    &world.Service{Store: s, Catalog: worldCat},
				fatigue:    &character.FatigueService{Store: s, Rules: character.FatigueRules{DailyLimit: 156, RoomCost: 1}, Location: time.UTC, EventsPath: eventsPath},
				loot:       &loot.Service{Store: s, Catalog: ticketCat, BagRules: bagRules},
			}

			if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestAccept, now); err != nil {
				t.Fatalf("accept Q12601: %v", err)
			}
			if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestMeet, now); err != nil {
				t.Fatalf("meet Traveler: %v", err)
			}
			if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestHandIn, now); err != nil {
				t.Fatalf("hand in Q12601: %v", err)
			}
			if _, err := w.openSpacetimeGate(routeID, now); err != nil {
				t.Fatalf("openSpacetimeGate: %v", err)
			}
			w.selectingDungeon = true
			run, _, err := w.selectSpacetimeDungeon(protocol.DungeonSelection{ID: routeID, Difficulty: 1, Mode2: 1, Extra16: 0xffff}, now)
			if err != nil {
				t.Fatalf("selectSpacetimeDungeon: %v", err)
			}
			w.activeDungeon = run
			w.selectingDungeon = false

			// Navigate to boss room when running against the full 3-room bundle.
			for x := byte(1); x <= run.Maze.Boss[0]; x++ {
				w.activeDungeon.Loaded = true
				for _, mob := range slices.Clone(w.activeDungeon.Monsters) {
					death := make([]byte, 64)
					binary.LittleEndian.PutUint32(death, uint32(mob.Entity))
					binary.LittleEndian.PutUint16(death[4:], w.role.WireID)
					if _, err := w.monsterDeath(death); err != nil {
						t.Fatalf("clear mob before move: %v", err)
					}
				}
				move := make([]byte, 144)
				move[0] = x
				next, _, err := w.moveDungeonRoom(move)
				if err != nil {
					t.Fatalf("move to x=%d: %v", x, err)
				}
				w.activeDungeon = next
			}

			w.activeDungeon.Loaded = true
			var fixtureEntity uint16
			for _, mob := range slices.Clone(w.activeDungeon.Monsters) {
				if mob.Template == fixtureTpl {
					fixtureEntity = mob.Entity
					continue
				}
				death := make([]byte, 64)
				binary.LittleEndian.PutUint32(death, uint32(mob.Entity))
				binary.LittleEndian.PutUint16(death[4:], w.role.WireID)
				if _, err := w.monsterDeath(death); err != nil {
					t.Fatalf("kill normal mob %d: %v", mob.Entity, err)
				}
			}
			if fixtureEntity == 0 {
				t.Fatalf("fixture %d missing from boss room %d", fixtureTpl, w.activeDungeon.Room.Map)
			}

			// Foreign killer must still be refused.
			foreignDeath := make([]byte, 64)
			binary.LittleEndian.PutUint32(foreignDeath, uint32(fixtureEntity))
			binary.LittleEndian.PutUint16(foreignDeath[4:], w.role.WireID+1)
			if _, err := w.monsterDeath(foreignDeath); err == nil {
				t.Fatal("expected foreign killer to be refused on Spacetime terminal")
			}

			// Valid killer (player WireID or 0xFFFF) completes the terminal and emits ACK 39, NOTI 38, NOTI 31.
			termDeath := make([]byte, 64)
			binary.LittleEndian.PutUint32(termDeath, uint32(fixtureEntity))
			binary.LittleEndian.PutUint16(termDeath[4:], tc.killer(w.role.WireID))
			pkts, err := w.monsterDeath(termDeath)
			if err != nil {
				t.Fatalf("monsterDeath(fixture, killer=%d): %v", tc.killer(w.role.WireID), err)
			}
			var hasAck39, hasNoti38, hasNoti31 bool
			for _, p := range pkts {
				if p.Kind == 1 && p.ID == 39 {
					hasAck39 = true
				}
				if p.Kind == 0 && p.ID == 38 {
					hasNoti38 = true
				}
				if p.Kind == 0 && p.ID == 31 {
					hasNoti31 = true
				}
			}
			if !hasAck39 || !hasNoti38 || !hasNoti31 {
				t.Fatalf("expected ACK39/NOTI38/NOTI31, got %+v", pkts)
			}
			if !w.spacetimeTerminalCleared() || !w.activeDungeon.Completed() {
				t.Fatal("expected Spacetime terminal and dungeon session to be completed")
			}

			// Confirm normal settlement charges 10 energy.
			w.completionSent = true
			result := make([]byte, 113)
			result[3] = 1
			binary.LittleEndian.PutUint16(result[4:], w.role.WireID)
			resPkts, err := w.dungeonResult(result)
			if err != nil || len(resPkts) < 4 {
				t.Fatalf("dungeonResult failed: err=%v pkts=%+v", err, resPkts)
			}
			season := events.SummerSeasonKey(start)
			prog, err := s.ReadSpacetimeProgress(account, role.ID, season)
			if err != nil || prog.Energy != 10 {
				t.Fatalf("expected Energy=10 after normal clear, got prog=%+v err=%v", prog, err)
			}
		})
	}
}

func TestSpacetimeTerminalDropAlwaysDropsAndPicksUp(t *testing.T) {
	const (
		routeID    uint32 = 100002992
		fixtureTpl uint32 = 109014187
		digest            = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
		runs              = 20
	)
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		bundle = filepath.Join("..", "..", "..", "runtime", "legacy-events-batch-20261130", "source-bundle-r15")
	}
	if _, err := os.Stat(filepath.Join(bundle, "source-rules.json")); err != nil {
		t.Skipf("spacetime source bundle unavailable: %v", err)
	}
	eqPath := filepath.Join("..", "..", "configs", "us100", "equipment.generated.json")
	bagRulesPath := filepath.Join("..", "..", "configs", "us100", "rules.bag.json")
	lootRulesPath := filepath.Join("..", "..", "configs", "us100", "rules.drop.json")
	lootCatPath := filepath.Join("..", "..", "configs", "us100", "loot.generated.json")

	rawBag, err := os.ReadFile(bagRulesPath)
	if err != nil {
		t.Fatalf("read rules.bag.json: %v", err)
	}
	var bagRules inventory.BagRules
	if err := json.Unmarshal(rawBag, &bagRules); err != nil {
		t.Fatalf("decode rules.bag.json: %v", err)
	}
	rawLootRules, err := os.ReadFile(lootRulesPath)
	if err != nil {
		t.Fatalf("read rules.drop.json: %v", err)
	}
	var lootRules loot.Rules
	if err := json.Unmarshal(rawLootRules, &lootRules); err != nil {
		t.Fatalf("decode rules.drop.json: %v", err)
	}
	lootCat, err := catalog.LoadLoot(lootCatPath)
	if err != nil {
		t.Fatalf("load loot.generated.json: %v", err)
	}
	baseEq, err := inventory.LoadEquipmentCatalog(eqPath, digest)
	if err != nil {
		t.Fatalf("LoadEquipmentCatalog: %v", err)
	}

	ctx := context.Background()
	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	now := start.Add(time.Hour)

	v, err := loadSpacetimeRuntime(bundle, digest, 3)
	if err != nil {
		t.Fatalf("loadSpacetimeRuntime: %v", err)
	}
	v.client = spacetimeClientWindow{start: start, end: end, rewardSprites: true}
	v.weeklyStages = v.hasWeeklyWindow()
	eqCat, err := v.configureTerminalDrops(baseEq, bagRules)
	if err != nil {
		t.Fatalf("configureTerminalDrops: %v", err)
	}
	if len(v.terminalDrops.tables) != 26 || len(v.terminalDrops.material.Items) != 9 || len(v.terminalDrops.blocked) != 5 {
		t.Fatalf("unexpected terminal drop runtime: tables=%d materials=%d blocked=%d",
			len(v.terminalDrops.tables), len(v.terminalDrops.material.Items), len(v.terminalDrops.blocked))
	}

	dir := t.TempDir()
	s, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "spacetime_always_drop.db"), SkipSeed: true})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate db: %v", err)
	}
	account, err := s.DevelopmentAccount(ctx, "spacetime-always-drop")
	if err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	role, err := s.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "DropTraveler",
		ConfigVersion: digest,
		State:         json.RawMessage(`{"level":85}`),
	}, 20)
	if err != nil {
		t.Fatalf("create char: %v", err)
	}
	role, _, err = s.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, "seed-tickets", "test", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, e := inventory.ReadBag(cur.State)
		if e != nil {
			return nil, nil, e
		}
		b, _, e = b.Add(v.tickets, bagRules, catalog.SpacetimeTicketBound, runs)
		if e != nil {
			return nil, nil, e
		}
		ns, e := inventory.SaveBag(cur.State, b)
		return ns, json.RawMessage(`{}`), e
	})
	if err != nil {
		t.Fatalf("seed tickets: %v", err)
	}
	role.WireID = 10

	eventsPath := filepath.Join(dir, "events.json")
	pol := events.Neutral()
	pol.Spacetime = events.SummerAttendancePolicy{Enabled: true, StartsAt: start.Format(time.RFC3339), EndsAt: end.Format(time.RFC3339)}
	rawPol, _ := json.Marshal(pol)
	if err := os.WriteFile(eventsPath, rawPol, 0o600); err != nil {
		t.Fatalf("write events.json: %v", err)
	}
	worldCat := catalog.WorldCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: digest},
		Areas:  map[string]catalog.WorldArea{catalog.AreaKey(39, 0): {Town: 39, Area: 0, Walkable: [][4]int32{{16, 176, 3540, 280}}}},
	}
	w := &worldSession{
		account:    account,
		role:       role,
		level:      85,
		eventsPath: eventsPath,
		state:      storage.WorldState{Position: storage.WorldPosition{Town: 39, Area: 0, X: 2345, Y: 217}},
		dungeons:   &v.catalog,
		spacetime:  v,
		characters: &character.Service{Store: s, Equipment: eqCat},
		service:    &world.Service{Store: s, Catalog: worldCat},
		fatigue:    &character.FatigueService{Store: s, Rules: character.FatigueRules{DailyLimit: 500, RoomCost: 1}, Location: time.UTC, EventsPath: eventsPath},
		loot:       &loot.Service{Store: s, Catalog: lootCat, Rules: lootRules, BagRules: bagRules, Equipment: eqCat},
	}

	if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestAccept, now); err != nil {
		t.Fatalf("accept Q12601: %v", err)
	}
	if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestMeet, now); err != nil {
		t.Fatalf("meet Traveler: %v", err)
	}
	if _, err := w.handleSpacetimeQuest(ctx, catalog.SpacetimeIntroQuestID, storage.SpacetimeQuestHandIn, now); err != nil {
		t.Fatalf("hand in Q12601: %v", err)
	}

	for i := range runs {
		w.activeDungeon = nil
		w.drops = nil
		w.deathSent = map[uint16]bool{}
		w.completionSent = false
		w.resultSent = false
		w.spacetimeRunSeason, w.spacetimeRunStage = "", 0
		w.state.Position = storage.WorldPosition{Town: 39, Area: 0, X: 2345, Y: 217}
		if _, err := w.openSpacetimeGate(routeID, now); err != nil {
			t.Fatalf("run %d openSpacetimeGate: %v", i, err)
		}
		w.selectingDungeon = true
		run, _, err := w.selectSpacetimeDungeon(protocol.DungeonSelection{ID: routeID, Difficulty: 1, Mode2: 1, Extra16: 0xffff}, now)
		if err != nil {
			t.Fatalf("run %d selectSpacetimeDungeon: %v", i, err)
		}
		w.activeDungeon = run
		w.selectingDungeon = false

		for x := byte(1); x <= run.Maze.Boss[0]; x++ {
			w.activeDungeon.Loaded = true
			for _, mob := range slices.Clone(w.activeDungeon.Monsters) {
				death := make([]byte, 64)
				binary.LittleEndian.PutUint32(death, uint32(mob.Entity))
				binary.LittleEndian.PutUint16(death[4:], w.role.WireID)
				if _, err := w.monsterDeath(death); err != nil {
					t.Fatalf("run %d clear mob before move: %v", i, err)
				}
			}
			move := make([]byte, 144)
			move[0] = x
			next, _, err := w.moveDungeonRoom(move)
			if err != nil {
				t.Fatalf("run %d move to x=%d: %v", i, x, err)
			}
			w.activeDungeon = next
		}

		w.activeDungeon.Loaded = true
		var fixtureEntity uint16
		for _, mob := range slices.Clone(w.activeDungeon.Monsters) {
			if mob.Template == fixtureTpl {
				fixtureEntity = mob.Entity
				continue
			}
			death := make([]byte, 64)
			binary.LittleEndian.PutUint32(death, uint32(mob.Entity))
			binary.LittleEndian.PutUint16(death[4:], w.role.WireID)
			if _, err := w.monsterDeath(death); err != nil {
				t.Fatalf("run %d kill normal mob: %v", i, err)
			}
		}
		if fixtureEntity == 0 {
			t.Fatalf("run %d missing fixture %d", i, fixtureTpl)
		}

		termDeath := make([]byte, 64)
		binary.LittleEndian.PutUint32(termDeath, uint32(fixtureEntity))
		binary.LittleEndian.PutUint16(termDeath[4:], w.role.WireID)
		pkts, err := w.monsterDeath(termDeath)
		if err != nil {
			t.Fatalf("run %d monsterDeath(fixture): %v", i, err)
		}

		var dropObj uint32
		for _, p := range pkts {
			if p.Kind == 0 && p.ID == 38 {
				if len(p.Payload) != 4+protocol.US224SceneDropRecordSize+4 || binary.LittleEndian.Uint16(p.Payload[2:]) != 1 {
					t.Fatalf("run %d expected exactly 1 scene drop in NOTI 38, got len=%d count=%d payload=%x",
						i, len(p.Payload), binary.LittleEndian.Uint16(p.Payload[2:]), p.Payload)
				}
				dropObj = binary.LittleEndian.Uint32(p.Payload[4:])
			}
		}
		if dropObj == 0 || w.drops == nil {
			t.Fatalf("run %d produced no terminal drop object", i)
		}
		drop, ok := w.drops.Objects[dropObj]
		if !ok || drop.Award.Template == 0 || drop.Award.Amount == 0 || v.terminalDrops.blocked[drop.Award.Template] {
			t.Fatalf("run %d invalid terminal drop object: ok=%v drop=%+v", i, ok, drop)
		}

		beforeBag, err := inventory.ReadBag(w.role.State)
		if err != nil {
			t.Fatalf("run %d read bag before pickup: %v", i, err)
		}
		wirePickup := make([]byte, 21)
		binary.LittleEndian.PutUint32(wirePickup, dropObj)
		if out, err := w.pickup(wirePickup); err != nil || len(out) != 3 {
			t.Fatalf("run %d pickup drop tpl=%d amt=%d failed: out=%d err=%v", i, drop.Award.Template, drop.Award.Amount, len(out), err)
		}
		chars, err := s.Characters(ctx, account)
		if err != nil {
			t.Fatalf("run %d reload characters: %v", i, err)
		}
		var found bool
		var saved storage.Character
		for _, c := range chars {
			if c.ID == role.ID {
				saved, found = c, true
				break
			}
		}
		if !found {
			t.Fatalf("run %d character %d missing after pickup", i, role.ID)
		}
		saved.WireID = w.role.WireID
		w.role = saved
		afterBag, err := inventory.ReadBag(w.role.State)
		if err != nil {
			t.Fatalf("run %d read bag after pickup: %v", i, err)
		}
		eqDelta := len(afterBag.Equipment) - len(beforeBag.Equipment)
		var matDelta uint32
		for _, it := range afterBag.Items {
			if it.Template == drop.Award.Template {
				matDelta += it.Amount
			}
		}
		for _, it := range beforeBag.Items {
			if it.Template == drop.Award.Template {
				matDelta -= it.Amount
			}
		}
		if eqDelta != 1 && matDelta != drop.Award.Amount {
			t.Fatalf("run %d pickup did not pack tpl=%d amt=%d into bag (eqDelta=%d matDelta=%d)",
				i, drop.Award.Template, drop.Award.Amount, eqDelta, matDelta)
		}
	}
}
