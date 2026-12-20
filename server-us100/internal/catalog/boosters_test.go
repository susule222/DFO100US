package catalog

import (
	"dfolan/internal/catalog/pvf"
	"testing"
)

func TestParseLegacyPotUpgradableAndLegacy(t *testing.T) {
	eqPaths := map[uint32]string{
		101000196: "equipment/weapon/sword.equ",
	}
	stkPaths := map[uint32]string{
		3600: "stackable/card/3600.stk",
		3601: "stackable/card/3601.stk",
		3795: "stackable/card/3795.stk",
		3311: "stackable/material/material_3311.stk",
		1006: "stackable/1006.stk",
		6014: "stackable/6014.stk",
	}
	classify := func(id uint32) boosterEquipMeta {
		if id == 101000196 {
			return boosterEquipMeta{durability: 35}
		}
		return boosterEquipMeta{}
	}

	t.Run("upgradable legacy 3-tuple filters zero weight and reads metadata", func(t *testing.T) {
		cells := []pvf.Token{
			{Type: 3, Text: "[minimum level]"}, {Type: 0, Value: 50},
			{Type: 3, Text: "[lottery use cost]"}, {Type: 0, Value: 1000000},
			{Type: 3, Text: "[fix upgrade]"}, {Type: 0, Value: 7},
			{Type: 3, Text: "[int data]"},
			{Type: 0, Value: 3600}, {Type: 0, Value: 500}, {Type: 0, Value: 1},
			{Type: 0, Value: 3795}, {Type: 0, Value: 0}, {Type: 0, Value: 1},
			{Type: 0, Value: 101000196}, {Type: 0, Value: 100}, {Type: 0, Value: 1},
			{Type: 0, Value: 99999999}, {Type: 0, Value: 50}, {Type: 0, Value: 1}, // nonexistent -> skipped
			{Type: 0, Value: 3311}, {Type: 0, Value: 200}, {Type: 0, Value: 513},
			{Type: 3, Text: "[/int data]"},
		}
		pot, ok := parseLegacyPot("[upgradable legacy]", cells, eqPaths, stkPaths, classify)
		if !ok {
			t.Fatal("expected parseLegacyPot ok=true")
		}
		if pot.GoldCost != 1000000 || pot.MinLevel != 50 || !pot.HasFixUp || pot.FixUpgrade != 7 {
			t.Fatalf("unexpected pot metadata: %+v", pot)
		}
		if len(pot.Pool) != 3 {
			t.Fatalf("expected 3 active entries (zero-weight and unknown skipped), got %+v", pot.Pool)
		}
		if pot.Pool[0].Template != 3600 || pot.Pool[0].Weight != 500 || pot.Pool[0].Quantity != 1 {
			t.Fatalf("unexpected entry 0: %+v", pot.Pool[0])
		}
		if pot.Pool[1].Template != 101000196 || pot.Pool[1].Kind != "e" || pot.Pool[1].Durability != 35 {
			t.Fatalf("unexpected entry 1: %+v", pot.Pool[1])
		}
		if pot.Pool[2].Template != 3311 || pot.Pool[2].Quantity != 513 || pot.Pool[2].Weight != 200 {
			t.Fatalf("unexpected entry 2: %+v", pot.Pool[2])
		}
	})

	t.Run("legacy 2-tuple defaults quantity to 1", func(t *testing.T) {
		cells := []pvf.Token{
			{Type: 3, Text: "[int data]"},
			{Type: 0, Value: 1006}, {Type: 0, Value: 500},
			{Type: 0, Value: 6014}, {Type: 0, Value: 95050},
			{Type: 3, Text: "[/int data]"},
		}
		pot, ok := parseLegacyPot("[legacy]", cells, eqPaths, stkPaths, classify)
		if !ok {
			t.Fatal("expected parseLegacyPot ok=true")
		}
		if len(pot.Pool) != 2 || pot.Pool[0].Quantity != 1 || pot.Pool[1].Weight != 95050 {
			t.Fatalf("unexpected legacy pot pool: %+v", pot.Pool)
		}
	})

	t.Run("all zero-weight entries fall back to weight 1", func(t *testing.T) {
		cells := []pvf.Token{
			{Type: 3, Text: "[int data]"},
			{Type: 0, Value: 3600}, {Type: 0, Value: 0}, {Type: 0, Value: 1},
			{Type: 0, Value: 3601}, {Type: 0, Value: 0}, {Type: 0, Value: 2},
			{Type: 3, Text: "[/int data]"},
		}
		pot, ok := parseLegacyPot("[upgradable legacy]", cells, eqPaths, stkPaths, classify)
		if !ok || len(pot.Pool) != 2 || pot.Pool[0].Weight != 1 || pot.Pool[1].Weight != 1 {
			t.Fatalf("unexpected fallback pot: ok=%v pot=%+v", ok, pot)
		}
	})
}
