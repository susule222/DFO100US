package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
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
