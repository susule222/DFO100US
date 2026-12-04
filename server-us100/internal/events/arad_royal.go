package events

import (
	"errors"

	"dfolan/internal/catalog"
)

const AradRoyalTrack = 2

var (
	ErrAradRoyalEntitlement = errors.New("Royal pass entitlement required")
	ErrAradRoyalSelection   = errors.New("stale, exhausted or invalid Royal character selection")
)

func (p LegacyPassProgress) HasRoyalCharacter(id int64) bool {
	return id > 0 && p.Tracks&(1<<AradRoyalTrack) != 0 && p.RoyalCharacterID == id
}

// SelectAradRoyal expects the binding the server showed to this menu. The
// narrow candidate does not issue first-selection equipment or retake it.
func (p *LegacyPassProgress) SelectAradRoyal(policy catalog.AradRoyalRules, before, target int64) (bool, error) {
	if p.Tracks&(1<<AradRoyalTrack) == 0 {
		return false, ErrAradRoyalEntitlement
	}
	max := policy.MaxReselections()
	if target <= 0 || before < 0 || max == 0 || p.RoyalReselections > max || (p.RoyalCharacterID == 0 && p.RoyalReselections != 0) {
		return false, ErrAradRoyalSelection
	}
	if p.RoyalCharacterID == target {
		return false, nil
	}
	if p.RoyalCharacterID != before || p.RoyalReselections == max {
		return false, ErrAradRoyalSelection
	}
	if before != 0 {
		p.RoyalReselections++
	}
	p.RoyalCharacterID = target
	return true, nil
}
