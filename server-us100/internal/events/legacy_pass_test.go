package events

import (
	"errors"
	"testing"

	"dfolan/internal/catalog"
)

func TestBlitzDailyMissionDoesNotGrantUntilCurrentTabClaim(t *testing.T) {
	when := LegacyPassPeriod{Season: "candidate", Day: "2026-12-02", Week: "2026-12-01"}
	r := catalog.LegacyPassRules{Event: 802, Levels: []catalog.LegacyPassLevel{{Level: 1}, {Level: 2, XP: 300}},
		Missions: []catalog.LegacyPassMission{{Group: blitzDaily, ID: 5, Target: 2, XP: 100},
			{Group: blitzWeekly, ID: 5, Target: 150, XP: 700}}}
	p := LegacyPassProgress{CharacterID: 9, RosterDay: when.Day, Assignments: map[string][]uint32{
		blitzDaily + "/" + when.Day:       {3, 5, 6},
		blitzAttendance + "/" + when.Week: {1},
		blitzWeekly + "/" + when.Week:     {3, 4, 5, 7},
	}}
	for i := range 2 {
		gain, err := p.CreditMission(r, 9, blitzDaily, 5, when.Day, when.Week, 1)
		if err != nil || gain != 0 || p.XP != 0 || p.Missions[blitzDaily+"/"+when.Day+"/5"].Count != uint32(i+1) {
			t.Fatalf("daily completion counted or earned incorrectly: %d %v %+v", gain, err, p)
		}
	}
	if gain, err := p.ClaimBlitzMissionXP(r, 9, when, true, 5); !errors.Is(err, ErrBlitzMissionClaim) || gain != 0 {
		t.Fatal("another tab used the completed daily row")
	}
	if gain, err := p.ClaimBlitzMissionXP(r, 10, when, false, 5); !errors.Is(err, ErrLegacyPassUnbound) || gain != 0 {
		t.Fatal("another role used the completed daily row")
	}
	if gain, err := p.ClaimBlitzMissionXP(r, 9, when, false, 5); err != nil || gain != 100 || p.XP != 100 ||
		!p.Missions[blitzDaily+"/"+when.Day+"/5"].Awarded {
		t.Fatalf("did not grant the exact daily EXP: %d %v", gain, err)
	}
	if gain, err := p.ClaimBlitzMissionXP(r, 9, when, false, 5); !errors.Is(err, ErrBlitzMissionClaim) || gain != 0 || p.XP != 100 {
		t.Fatal("replayed daily EXP")
	}
	p.XP = 300
	if _, err := p.CreditMission(r, 9, blitzWeekly, 5, when.Week, when.Week, 150); err != nil ||
		p.Missions[blitzWeekly+"/"+when.Week+"/5"].Count != 0 {
		t.Fatal("max-level Blitz Pass kept accumulating XP missions")
	}
	if _, err := p.ClaimBlitzMissionXP(r, 9, when, true, 5); !errors.Is(err, ErrBlitzMissionClaim) {
		t.Fatal("claim accepted at max level")
	}
	p.XP = 100
	when.Day = "2026-12-03"
	if _, err := p.ClaimBlitzMissionXP(r, 9, when, false, 5); err == nil {
		t.Fatal("claimed against an uncommitted next-day roster")
	}
}

func TestLegacyPassDomainGuards(t *testing.T) {
	r := catalog.LegacyPassRules{
		Event: 802, WeeklyEarnedXP: 700,
		Levels: []catalog.LegacyPassLevel{{Level: 1}, {Level: 2, XP: 100}, {Level: 3, XP: 900}},
		Missions: []catalog.LegacyPassMission{
			{Group: "daily", ID: 1, Target: 3, XP: 100},
			{Group: "weekly", ID: 1, Target: 5, XP: 700},
			{Group: "season", ID: 1, Target: 1, XP: 300},
		},
		Rewards: []catalog.LegacyPassReward{
			{Track: 0, Slot: 1, Level: 2, Template: 590704064, Amount: 1},
			{Track: 1, Slot: 1, Level: 2, Template: 590704072, Amount: 2},
		},
	}
	var p LegacyPassProgress
	if _, err := p.Claim(r, 9, 0, 1); !errors.Is(err, ErrLegacyPassUnbound) {
		t.Fatal("unbound claim")
	}
	if err := p.Bind(r, 9); err != nil {
		t.Fatal(err)
	}
	if err := p.Bind(r, 10); !errors.Is(err, ErrLegacyPassUnbound) {
		t.Fatal("character changed within a season")
	}
	if _, err := p.Claim(r, 9, 0, 1); !errors.Is(err, ErrLegacyPassClaim) {
		t.Fatal("early claim")
	}
	if gain, err := p.CreditMission(r, 9, "daily", 1, "d1", "w1", 2); gain != 0 || err != nil {
		t.Fatalf("partial mission: %d %v", gain, err)
	}
	if gain, err := p.CreditMission(r, 9, "daily", 1, "d1", "w1", 1); gain != 100 || err != nil {
		t.Fatalf("mission reached: %d %v", gain, err)
	}
	if gain, err := p.CreditMission(r, 9, "daily", 1, "d1", "w1", 1); gain != 0 || err != nil {
		t.Fatalf("mission duplicate: %d %v", gain, err)
	}
	if gain, err := p.CreditMission(r, 9, "weekly", 1, "w1", "w1", 5); gain != 600 || err != nil {
		t.Fatalf("weekly account cap: %d %v", gain, err)
	}
	if gain, err := p.CreditMission(r, 9, "season", 1, "s1", "w1", 1); gain != 0 || err != nil {
		t.Fatalf("exhausted cap: %d %v", gain, err)
	}
	if gain, err := p.CreditMission(r, 9, "season", 1, "s1", "w2", 1); gain != 200 || err != nil || p.Level(r) != 3 {
		t.Fatalf("season and level cap: %d %+v %v", gain, p, err)
	}
	if reward, err := p.Claim(r, 9, 0, 1); err != nil || reward.Template != 590704064 {
		t.Fatalf("original free reward: %+v %v", reward, err)
	}
	if _, err := p.Claim(r, 9, 0, 1); !errors.Is(err, ErrLegacyPassClaim) {
		t.Fatal("free duplicate")
	}
	if _, err := p.Claim(r, 9, 1, 1); !errors.Is(err, ErrLegacyPassClaim) {
		t.Fatal("locked track")
	}
	if err := p.Unlock(r, 1); err != nil {
		t.Fatal(err)
	}
	if reward, err := p.Claim(r, 9, 1, 1); err != nil || reward.Template != 590704072 || reward.Amount != 2 {
		t.Fatalf("original paid reward: %+v %v", reward, err)
	}
}

func TestLegacyPassClearRequiresAssignedSourceAndExactDungeon(t *testing.T) {
	const seasonGroup = catalog.NewCharacterPassSeasonGroup
	r := catalog.LegacyPassRules{
		Event: 802, Levels: []catalog.LegacyPassLevel{{Level: 1}, {Level: 2, XP: 100}, {Level: 3, XP: 900}},
		Missions: []catalog.LegacyPassMission{
			{Group: "daily random mission", ID: 5, Kind: "DungeonClear_ProperLevel", Target: 2, XP: 100},
			{Group: "weekly random mission", ID: 4, Kind: "DungeonClear_ProperLevel", Target: 1, XP: 700},
			{Group: seasonGroup, ID: 22, Kind: "DungeonClear_Index", Target: 2, Extra: []uint32{22, 100000002, 0}},
		},
	}
	var p LegacyPassProgress
	if err := p.Bind(r, 9); err != nil {
		t.Fatal(err)
	}
	assigned := []LegacyPassAssignment{{"daily random mission", 5, "today"}, {seasonGroup, 22, "season"}}
	if err := p.CreditDungeonClear(r, 10, assigned, "week", LegacyPassClear{DungeonID: 100000002, Proper: true}); err != ErrLegacyPassUnbound {
		t.Fatal("cross-character progress")
	}
	wrong := LegacyPassClear{DungeonID: 100000003, Proper: true}
	if err := p.CreditDungeonClear(r, 9, assigned, "week", wrong); err != nil || len(p.Missions) != 1 || p.XP != 0 {
		t.Fatalf("unmatched source row was credited: %+v %v", p, err)
	}
	for range 2 {
		if err := p.CreditDungeonClear(r, 9, assigned, "week", LegacyPassClear{DungeonID: 100000002, Proper: true}); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.Missions) != 2 || p.XP != 0 || !p.Missions[seasonGroup+"/season/22"].Awarded || p.Level(r) != 1 ||
		p.Missions[blitzDaily+"/today/5"] != (LegacyPassMissionProgress{Count: 2}) {
		t.Fatalf("assignment/dungeon identity or deferred EXP changed: %+v", p)
	}
	r.Missions[2].XP = 100000002
	r.Missions[2].Extra = []uint32{22, 0}
	if _, err := p.CreditMission(r, 9, seasonGroup, 22, "season", "week", 1); err == nil {
		t.Fatal("obsolete source could credit a dungeon ID as XP")
	}
}

func TestLegacyPassClearRankRequirements(t *testing.T) {
	// Event 802 DungeonClear_rankS requires rank >= 80 (S/SS/SSS).
	r802 := catalog.LegacyPassRules{
		Event: 802,
		Levels: []catalog.LegacyPassLevel{
			{Level: 1}, {Level: 2, XP: 100},
		},
		Missions: []catalog.LegacyPassMission{
			{Group: blitzDaily, ID: 2, Kind: "DungeonClear_rankS", Target: 2, XP: 100},
		},
	}
	var p802 LegacyPassProgress
	if err := p802.Bind(r802, 9); err != nil {
		t.Fatal(err)
	}
	assigned802 := []LegacyPassAssignment{{blitzDaily, 2, "today"}}
	if err := p802.CreditDungeonClear(r802, 9, assigned802, "week", LegacyPassClear{DungeonID: 3, Rank: 60}); err != nil {
		t.Fatal(err)
	}
	if got := p802.Missions[blitzDaily+"/today/2"].Count; got != 0 {
		t.Fatalf("rank 60 unexpectedly credited DungeonClear_rankS: %d", got)
	}
	for _, rk := range []byte{DungeonRankS, DungeonRankSSS} {
		if err := p802.CreditDungeonClear(r802, 9, assigned802, "week", LegacyPassClear{DungeonID: 3, Rank: rk}); err != nil {
			t.Fatal(err)
		}
	}
	if got := p802.Missions[blitzDaily+"/today/2"].Count; got != 2 {
		t.Fatalf("expected 2 credits for S/SSS ranks, got %d", got)
	}

	// Event 516 sss_rank_clear requires rank >= 99 (SSS).
	r516 := catalog.LegacyPassRules{
		Event: 516,
		Levels: []catalog.LegacyPassLevel{
			{Level: 1}, {Level: 2, XP: 600},
		},
		Missions: []catalog.LegacyPassMission{
			{Group: catalog.AradRoyalMissionGroup, ID: 9, Kind: "sss_rank_clear", Target: 1, XP: 600},
		},
	}
	var p516 LegacyPassProgress
	if err := p516.Unlock(r516, AradRoyalTrack); err != nil {
		t.Fatal(err)
	}
	p516.RoyalCharacterID = 9
	assigned516 := []LegacyPassAssignment{{catalog.AradRoyalMissionGroup, 9, "season"}}
	for _, rk := range []byte{60, DungeonRankS, DungeonRankSS} {
		if err := p516.CreditDungeonClear(r516, 9, assigned516, "week", LegacyPassClear{DungeonID: 3, Rank: rk}); err != nil {
			t.Fatal(err)
		}
	}
	if got := p516.Missions[catalog.AradRoyalMissionGroup+"/season/9"].Count; got != 0 || p516.XP != 0 {
		t.Fatalf("non-SSS rank unexpectedly credited sss_rank_clear: %+v", p516)
	}
	if err := p516.CreditDungeonClear(r516, 9, assigned516, "week", LegacyPassClear{DungeonID: 3, Rank: DungeonRankSSS}); err != nil {
		t.Fatal(err)
	}
	if got := p516.Missions[catalog.AradRoyalMissionGroup+"/season/9"].Count; got != 1 || p516.XP != 600 {
		t.Fatalf("SSS rank did not credit sss_rank_clear: %+v", p516)
	}
}
