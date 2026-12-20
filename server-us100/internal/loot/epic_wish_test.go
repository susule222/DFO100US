package loot

import (
	"dfolan/internal/catalog"
	"dfolan/internal/inventory"
	"path/filepath"
	"testing"
)

func TestApplyWishBias(t *testing.T) {
	config := "../../configs/us100"
	c, err := catalog.LoadLoot(filepath.Join(config, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := inventory.LoadEquipmentCatalog(filepath.Join(config, "equipment.generated.json"), c.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	var epics []uint32
	for _, d := range gear.RewardPool() {
		if d.Rarity == 4 {
			if _, err := gear.Reward(d.ID); err == nil {
				epics = append(epics, d.ID)
				if len(epics) == 3 {
					break
				}
			}
		}
	}
	if len(epics) < 3 {
		t.Fatalf("need >=3 rarity-4 epics in pool, got %d", len(epics))
	}
	sess := &Session{
		Catalog:   c,
		Equipment: gear,
		WishEpics: []uint32{epics[0], epics[1]},
	}
	replaced := 0
	const trials = 400
	for seed := uint32(1); seed <= trials; seed++ {
		out := Outcome{
			Awards:   []Award{{Template: epics[2], Amount: 1}},
			NextSeed: seed,
		}
		sess.applyWishBias(&out)
		got := out.Awards[0].Template
		if got == epics[0] || got == epics[1] {
			replaced++
		} else if got != epics[2] {
			t.Fatalf("unexpected template %d", got)
		}
	}
	if replaced == 0 || replaced == trials {
		t.Fatalf("unexpected replacement rate: %d/%d", replaced, trials)
	}
}
