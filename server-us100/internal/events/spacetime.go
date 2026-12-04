package events

import (
	"fmt"

	"dfolan/internal/catalog"
)

type SpacetimeProgress struct {
	Energy         uint32
	CompletedStory uint32
}

func (p SpacetimeProgress) AuthorizeSpacetimeRoute(r catalog.LegacySpacetimeRules, stage uint8, dungeon uint32) error {
	if stage == 0 || int(stage) > len(r.StoryLimits) || p.CompletedStory > r.MaxStory {
		return fmt.Errorf("invalid spacetime timeline stage")
	}
	for i, story := range r.Story {
		if story.Dungeon == dungeon {
			step := uint32(i) + 1
			if step != p.CompletedStory+1 || step > r.StoryLimits[stage-1] {
				return fmt.Errorf("spacetime story route has not unlocked")
			}
			break
		}
	}
	return nil
}

// ChargeSpacetime must only be called after the transaction has checked
// a unique eligible clear receipt. Preview and entry do not charge energy.
func (p *SpacetimeProgress) ChargeSpacetime(r catalog.LegacySpacetimeRules) error {
	if r.Charge == 0 || r.Charge > r.MaxEnergy || r.MaxEnergy > 255 || p.Energy > r.MaxEnergy {
		return fmt.Errorf("invalid spacetime clear energy")
	}
	p.Energy = min(r.MaxEnergy, p.Energy+r.Charge)
	return nil
}

// SpendSpacetimeUpgrade is separate from normal-entrance ticket consumption.
// The gateway must build the selected run/packets before committing either.
func (p *SpacetimeProgress) SpendSpacetimeUpgrade(r catalog.LegacySpacetimeRules) error {
	if r.UpgradeCost == 0 || r.UpgradeCost > r.MaxEnergy || p.Energy > r.MaxEnergy || p.Energy < r.UpgradeCost {
		return fmt.Errorf("spacetime upgrade energy required")
	}
	p.Energy -= r.UpgradeCost
	return nil
}

// CompleteSpacetimeStory takes a server-owned cleared dungeon ID. Never
// derive clearedDungeon from the CMD 681 arguments.
func (p *SpacetimeProgress) CompleteSpacetimeStory(r catalog.LegacySpacetimeRules, stage uint8, step, clearedDungeon uint32) error {
	if stage == 0 || int(stage) > len(r.StoryLimits) || step == 0 || step > r.StoryLimits[stage-1] ||
		step > r.MaxStory || int(step) > len(r.Story) || p.CompletedStory >= r.MaxStory ||
		step != p.CompletedStory+1 || clearedDungeon == 0 || clearedDungeon != r.Story[step-1].Dungeon {
		return fmt.Errorf("spacetime clear does not match the unlocked story step")
	}
	p.CompletedStory = step
	return nil
}
