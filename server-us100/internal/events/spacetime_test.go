package events

import (
	"testing"

	"dfolan/internal/catalog"
)

func TestSpacetimeUpgradeEnergyAndStoryGate(t *testing.T) {
	rules := catalog.LegacySpacetimeRules{
		Charge: 10, MaxEnergy: 100, UpgradeCost: 100, MaxStory: 3, StoryLimits: [3]uint32{1, 2, 3},
		Story: []catalog.LegacySpacetimeStory{{Hour: 6, Dungeon: 100002999}, {Hour: 9, Dungeon: 100003000}, {Hour: 11, Dungeon: 100003001}},
	}
	var p SpacetimeProgress
	for range 9 {
		if err := p.ChargeSpacetime(rules); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.SpendSpacetimeUpgrade(rules); err == nil || p.Energy != 90 {
		t.Fatalf("underfunded upgrade: %+v %v", p, err)
	}
	for range 2 {
		if err := p.ChargeSpacetime(rules); err != nil {
			t.Fatal(err)
		}
	}
	if p.Energy != 100 {
		t.Fatalf("uncapped energy %+v", p)
	}
	if err := p.SpendSpacetimeUpgrade(rules); err != nil || p.Energy != 0 {
		t.Fatalf("upgrade charge: %+v %v", p, err)
	}
	if err := p.CompleteSpacetimeStory(rules, 1, 1, 100003000); err == nil {
		t.Fatal("wrong route credited")
	}
	if err := p.CompleteSpacetimeStory(rules, 1, 1, 100002999); err != nil {
		t.Fatal(err)
	}
	if err := p.CompleteSpacetimeStory(rules, 1, 2, 100003000); err == nil {
		t.Fatal("story skipped past current stage limit")
	}
}
