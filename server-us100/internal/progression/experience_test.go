package progression

import (
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"testing"
)

func TestCurrentSourceWithExplicitReferenceRules(t *testing.T) {
	c, e := catalog.LoadProgression("../../configs/progression.next25.json")
	if e != nil {
		t.Fatal(e)
	}
	d, e := catalog.LoadDungeons("../../configs/dungeons.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	r, e := LoadRules("../../configs/experience.compat90.json")
	if e != nil {
		t.Fatal(e)
	}
	m := protocol.DungeonMonster{Template: 109014858, Level: 3}
	gain, e := MonsterGain(c, r, d.Dungeons[3], m, 1, 0)
	if e != nil || gain != 104 {
		t.Fatal("current base72 difficulty1.3 reference penalty1.12", gain, e)
	}
	m.NonCombat = true
	if gain, e = MonsterGain(c, r, d.Dungeons[3], m, 1, 0); e != nil || gain != 0 {
		t.Fatal("cinematic actor rewarded")
	}
	for _, tc := range []struct {
		total, gain uint64
		level       byte
		sp          uint32
	}{{999, 0, 1, 0}, {999, 1, 2, 30}, {999, 1036, 3, 60}} {
		result, e := AddExperience(c, r, 1, tc.total, tc.gain)
		if e != nil || result.Level != tc.level || result.SkillPointGain != tc.sp || result.Experience != tc.total+tc.gain {
			t.Fatal(result, e)
		}
	}
	if _, e = AddExperience(c, r, 1, ^uint64(0), 1); e == nil {
		t.Fatal("experience overflow accepted")
	}
	if _, e = AddExperience(c, r, 2, 0, 1); e == nil {
		t.Fatal("inconsistent saved level accepted")
	}
	// Same formula with changed configuration proves no hidden rate constant.
	r.Penalty[2] = 2
	m.NonCombat = false
	gain, e = MonsterGain(c, r, d.Dungeons[3], m, 1, 0)
	if e != nil || gain != 186 {
		t.Fatal(gain, e)
	}
}

func TestBossNamedChampionMultiplier(t *testing.T) {
	c, e := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	d, e := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	r, e := LoadRules("../../configs/us100/rules.experience.json")
	if e != nil {
		t.Fatal(e)
	}
	dg := d.Dungeons[22]
	// Normal mob (Rank 0, not in [named monster]) -> 1x.
	normal := protocol.DungeonMonster{Template: 500, Level: 32, Rank: 0}
	normalGain, e := MonsterGain(c, r, dg, normal, 32, 0)
	if e != nil || normalGain == 0 {
		t.Fatalf("normal gain failed: %d %v", normalGain, e)
	}
	if IsNamedMonster(dg, normal) {
		t.Fatal("normal monster unexpectedly marked named")
	}
	// Named monster listed in [named monster] (50000) -> 3x rate before uint64 truncation:
	// floor(1322 * 1.3 * 3.0) = 5155 (vs normal floor(1322 * 1.3 * 1.0) = 1718).
	named := protocol.DungeonMonster{Template: 50000, Level: 32, Rank: 0}
	namedGain, e := MonsterGain(c, r, dg, named, 32, 0)
	if e != nil || namedGain != 5155 || namedGain <= normalGain*2 {
		t.Fatalf("named gain=%d, want 5155 (normal=%d), err=%v", namedGain, normalGain, e)
	}
	if !IsNamedMonster(dg, named) {
		t.Fatal("50000 expected IsNamedMonster=true")
	}
	// Champion (Rank 1) with single-entry MonsterRates -> 3x.
	champ := protocol.DungeonMonster{Template: 500, Level: 32, Rank: 1}
	champGain, e := MonsterGain(c, r, dg, champ, 32, 0)
	if e != nil || champGain != namedGain {
		t.Fatalf("champ gain=%d, want %d, err=%v", champGain, namedGain, e)
	}
	// Boss (Rank 3) also listed in [named monster] (50095) -> 3x (applied once, not 9x).
	boss := protocol.DungeonMonster{Template: 50095, Level: 32, Rank: 3}
	bossGain, e := MonsterGain(c, r, dg, boss, 32, 0)
	if e != nil || bossGain != namedGain {
		t.Fatalf("boss gain=%d, want %d (normal=%d), err=%v", bossGain, namedGain, normalGain, e)
	}
}

func TestAddExperienceLevelCapClampAndHonorProgression(t *testing.T) {
	c, e := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	r, e := LoadRules("../../configs/us100/rules.experience.json")
	if e != nil {
		t.Fatal(e)
	}
	capTotal := c.Thresholds[int(r.LevelCap)-1] // 5,775,350,899 for Lv.100
	if capTotal != 5775350899 {
		t.Fatalf("unexpected Lv.100 capTotal=%d", capTotal)
	}
	// Crossing cap from Lv.99 clamps Experience at capTotal and reports OverflowGain.
	lv99Start := c.Thresholds[97]
	adv, e := AddExperience(c, r, 99, lv99Start, (capTotal-lv99Start)+50000)
	if e != nil {
		t.Fatal(e)
	}
	if adv.Level != 100 || adv.Experience != capTotal || adv.OverflowGain != 50000 {
		t.Fatalf("cross-cap advance=%+v want level=100 exp=%d overflow=50000", adv, capTotal)
	}
	// Gaining at Lv.100 clamps Experience and routes full gain into OverflowGain.
	adv2, e := AddExperience(c, r, 100, capTotal-1000, 3500)
	if e != nil {
		t.Fatal(e)
	}
	if adv2.Level != 100 || adv2.Experience != capTotal || adv2.OverflowGain != 3500 {
		t.Fatalf("at-cap advance=%+v want level=100 exp=%d overflow=3500", adv2, capTotal)
	}
	// Legacy save already above capTotal still clamps cleanly without error.
	adv3, e := AddExperience(c, r, 100, capTotal+999, 250)
	if e != nil {
		t.Fatal(e)
	}
	if adv3.Level != 100 || adv3.Experience != capTotal || adv3.OverflowGain != 250 {
		t.Fatalf("legacy-above-cap advance=%+v want level=100 exp=%d overflow=250", adv3, capTotal)
	}
	// Honor progression: 0 -> 1, Lv.1->2 at 10M, Lv.2->3 at 20M, clamps at 305.
	hlv, hexp := AddHonorExperience(0, 0, 10_000_000)
	if hlv != 2 || hexp != 0 {
		t.Fatalf("honor 0+10M = (%d,%d) want (2,0)", hlv, hexp)
	}
	hlv, hexp = AddHonorExperience(2, 5_000_000, 20_000_000)
	if hlv != 3 || hexp != 5_000_000 {
		t.Fatalf("honor 2(5M)+20M = (%d,%d) want (3,5000000)", hlv, hexp)
	}
	hlv, hexp = AddHonorExperience(304, 0, 999_000_000_000)
	if hlv != HonorMaxLevel || hexp != uint64(HonorMaxLevel-1)*HonorExpStep {
		t.Fatalf("honor clamp = (%d,%d) want (%d,%d)", hlv, hexp, HonorMaxLevel, uint64(HonorMaxLevel-1)*HonorExpStep)
	}
}
