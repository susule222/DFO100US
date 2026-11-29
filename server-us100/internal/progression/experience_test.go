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
