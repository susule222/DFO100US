package events

import (
	"fmt"
	"testing"
	"time"

	"dfolan/internal/catalog"
)

func wisdomTestRules() catalog.LegacyWisdomRules {
	return catalog.LegacyWisdomRules{
		EnemyHP: 900, InventorySize: 12, MoveMS: 4000, AttackMS: 1000, PickMS: 2000, DefaultStats: [4]int32{100},
		Sets: []catalog.LegacyWisdomSet{{
			ID: 1, Options: map[uint8][4]int32{2: {40, 2, 0, 2}},
		}},
		FieldDrop: catalog.LegacyWisdomFieldDrop{Scale: 10000, Weights: [3]uint32{9799, 200, 1}, RawTail: [3]uint32{3, 3, 3}},
		Channels: []catalog.LegacyWisdomChannel{
			{ID: 0}, {ID: 1, DropAdd: 10, Types: []string{"top"}},
		},
		Items: []catalog.LegacyWisdomItem{
			{ID: 1, Slot: "top", Set: 1, Stats: [4]int32{8, 1, 0, 1}, Rarity: "epic", DropValue: 10},
			{ID: 2, Slot: "bottom", Set: 1, Stats: [4]int32{8, 1, 0, 1}, Rarity: "epic", DropValue: 10},
			{ID: 3, Slot: "top", Set: 1, Rarity: "mysthic", DropValue: 1},
		},
		Economy: catalog.LegacyWisdomEconomy{
			CriticalMultiplier: 150, CriticalCap: 100,
			Potions: []catalog.LegacyWisdomEntry{
				{Value: []uint32{100}}, {Value: []uint32{15}}, {Value: []uint32{10}}, {Value: []uint32{200}},
			},
			Upgrades: []catalog.LegacyWisdomEntry{{Value: []uint32{5}}, {}, {Value: []uint32{10}}, {}},
		},
	}
}

func TestWisdomRunFieldDrawBoundaries(t *testing.T) {
	r := wisdomTestRules()
	for _, tc := range []struct {
		name          string
		rarity, equip uint64
		ch            uint32
		boost         int64
		want          catalog.WisdomItemID
	}{
		{"normalLast", 9798, 0, 0, 100, 0},
		{"epicFirst", 9799, 0, 0, 100, 1},
		{"plainSecondSlot", 9998, 15, 0, 100, 2},
		{"channelBias", 9998, 15, 1, 100, 1},
		{"channelSecondSlot", 9998, 20, 1, 100, 2},
		{"mythicFirst", 9999, 0, 0, 100, 3},
		{"boostNormalLast", 9597, 0, 0, 200, 0},
		{"boostEpicFirst", 9598, 0, 0, 200, 1},
		{"boostMythicFirst", 9998, 0, 0, 200, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draws := []uint64{tc.rarity, tc.equip}
			roll := func(n uint64) (uint64, error) {
				if len(draws) == 0 || draws[0] >= n {
					return 0, fmt.Errorf("out-of-range fixture draw for %d", n)
				}
				out := draws[0]
				draws = draws[1:]
				return out, nil
			}
			got, err := wisdomFieldItem(r, r.Channels[tc.ch], tc.boost, roll)
			if err != nil || got != tc.want {
				t.Fatalf("got %d, want %d: %v", got, tc.want, err)
			}
		})
	}
}

func TestWisdomRunBuffSnapshotAndFullBagRetry(t *testing.T) {
	r := wisdomTestRules()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	st := WisdomState{
		Day: "2026-12-01", Equipment: map[string]catalog.WisdomItemID{"top": 1, "bottom": 2},
		UpgradeLevels: [4]uint8{1, 0, 1, 0}, PotionUntil: [4]int64{now.Unix() + 1, now.Unix() + 1, now.Unix(), 0},
	}
	for i := range st.Inventory[:12] {
		st.Inventory[i] = 2
	}
	id := WisdomRunID{1}
	// 2-piece set +10 reinforcement +100 attack potion +15 percent, 4
	// percent critical chance. The speed potion expiring exactly now is off.
	roll := func(n uint64) (uint64, error) {
		if n == 10000 {
			return n - 1, nil // mythic
		}
		return 0, nil // critical and first equipment entry
	}
	if err := st.beginRun(r, WisdomRunPolicy{SliversPerBreak: 2}, id, 1, now, roll); err != nil {
		t.Fatal(err)
	}
	run := st.ActiveRun
	if run.MoveMS != 3670 || run.AttackMS != 953 || run.PickMS != 2000 || len(run.HitDamage) != 2 ||
		run.HitDamage[0] != 457 || run.HitDamage[1] != 443 || run.Drop != 3 {
		t.Fatalf("wrong candidate combat snapshot: %+v", run)
	}
	st.Equipment = nil // Only a subsequent run uses changed gear.
	end := now.Add(7576 * time.Millisecond)
	if phase, hp := run.Progress(end.Add(-time.Millisecond)); phase != WisdomPicking || hp != 0 {
		t.Fatalf("wrong timeline immediately before pickup: %d %d", phase, hp)
	}
	if err := st.SettleRun(r, id, end); err == nil || st.ActiveRun != run || st.Slivers != 0 || st.NaturalMythic || st.DailyDrops != 0 {
		t.Fatal("full bag consumed the pending drop or credited part of its result")
	}
	st.Inventory[3] = 0
	if err := st.SettleRun(r, id, end); err != nil || st.Slivers != 2 || st.Inventory[3] != 3 || !st.NaturalMythic || st.DailyDrops != 1 || st.ActiveRun != nil {
		t.Fatalf("pickup retry did not settle the same item: %+v, %v", st, err)
	}
}
