package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
