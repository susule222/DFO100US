package events

import (
	"fmt"

	"dfolan/internal/catalog"
)

type SpacetimeQuestStage uint8

const (
	SpacetimeQuestNotAccepted SpacetimeQuestStage = iota
	SpacetimeQuestActive
	SpacetimeQuestReady
	SpacetimeQuestCompleted
)

// Quest 12601 and 12602 are account-shared in source. Ordinary plot
// progression remains character-owned, and cannot be borrowed from an alt.
type SpacetimeQuestState struct {
	Intro, Finale SpacetimeQuestStage
	AuraOpened    bool
}

func (s SpacetimeQuestState) Phase(q uint16) SpacetimeQuestStage {
	switch q {
	case catalog.SpacetimeIntroQuestID:
		return s.Intro
	case catalog.SpacetimeFinalQuestID:
		return s.Finale
	default:
		return SpacetimeQuestNotAccepted
	}
}

func spacetimeAtFinalStep(p SpacetimeProgress, r catalog.LegacySpacetimeRules, stage uint8) bool {
	step := catalog.SpacetimeFinalStoryStep
	return stage == 3 && int(step) == len(r.Story) && r.MaxStory == step && r.Story[step-1].Dungeon == catalog.SpacetimeFinalDungeon &&
		p.CompletedStory == step-1 && p.AuthorizeSpacetimeRoute(r, stage, catalog.SpacetimeFinalDungeon) == nil
}

func (s SpacetimeQuestState) CanOffer(q uint16, p SpacetimeProgress, r catalog.LegacySpacetimeRules, stage uint8) bool {
	switch q {
	case catalog.SpacetimeIntroQuestID:
		return s.Intro == SpacetimeQuestNotAccepted
	case catalog.SpacetimeFinalQuestID:
		return s.Intro == SpacetimeQuestCompleted && s.Finale == SpacetimeQuestNotAccepted && spacetimeAtFinalStep(p, r, stage)
	}
	return false
}

func (s SpacetimeQuestState) CanEnterFinale(p SpacetimeProgress, r catalog.LegacySpacetimeRules, stage uint8) bool {
	return s.Intro == SpacetimeQuestCompleted && s.Finale == SpacetimeQuestActive && spacetimeAtFinalStep(p, r, stage)
}

func (s *SpacetimeQuestState) Accept(q uint16, p SpacetimeProgress, r catalog.LegacySpacetimeRules, stage uint8) (bool, error) {
	if s.Phase(q) == SpacetimeQuestActive || s.Phase(q) == SpacetimeQuestReady {
		return false, nil
	}
	if !s.CanOffer(q, p, r, stage) {
		return false, fmt.Errorf("Spacetime quest is not available")
	}
	if q == catalog.SpacetimeIntroQuestID {
		s.Intro = SpacetimeQuestActive
	} else {
		s.Finale = SpacetimeQuestActive
	}
	return true, nil
}

func (s *SpacetimeQuestState) MeetTraveler(q uint16, npc uint32) (bool, error) {
	if q != catalog.SpacetimeIntroQuestID || npc != catalog.SpacetimeTravelerNPC || s.Intro < SpacetimeQuestActive {
		return false, fmt.Errorf("intro quest requires the native traveler")
	}
	if s.Intro != SpacetimeQuestActive {
		return false, nil
	}
	s.Intro = SpacetimeQuestReady
	return true, nil
}

func (s *SpacetimeQuestState) Finish(q uint16) error {
	if s.Phase(q) != SpacetimeQuestReady {
		return fmt.Errorf("Spacetime quest is not ready for reward")
	}
	if q == catalog.SpacetimeIntroQuestID {
		s.Intro = SpacetimeQuestCompleted
	} else {
		s.Finale = SpacetimeQuestCompleted
	}
	return nil
}
