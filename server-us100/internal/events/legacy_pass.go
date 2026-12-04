package events

import (
	"errors"
	"fmt"

	"dfolan/internal/catalog"
)

var (
	ErrLegacyPassUnbound = errors.New("legacy pass is not bound to this character")
	ErrLegacyPassClaim   = errors.New("legacy pass reward is not claimable")
)

// LegacyPassProgress is the season-scoped account row. It is intentionally
// separate from existing Arad Adventure and actor inventory state.
type LegacyPassProgress struct {
	CharacterID       int64                                `json:"character_id,omitempty"`
	RoyalCharacterID  int64                                `json:"royal_character_id,omitempty"`
	RoyalReselections uint8                                `json:"royal_reselections,omitempty"`
	XP                uint32                               `json:"xp"`
	Week              string                               `json:"week,omitempty"`
	WeeklyXP          uint32                               `json:"weekly_xp,omitempty"`
	Tracks            uint8                                `json:"tracks,omitempty"`
	Claims            map[string]bool                      `json:"claims,omitempty"`
	Missions          map[string]LegacyPassMissionProgress `json:"missions,omitempty"`
	Assignments       map[string][]uint32                  `json:"assignments,omitempty"`
	RosterDay         string                               `json:"roster_day,omitempty"`
}

type LegacyPassMissionProgress struct {
	Count   uint32 `json:"count"`
	Awarded bool   `json:"awarded"`
}

func (p LegacyPassProgress) Level(r catalog.LegacyPassRules) uint32 {
	var level uint32
	for _, v := range r.Levels {
		if p.XP < v.XP {
			break
		}
		level = v.Level
	}
	return level
}

func (p LegacyPassProgress) owns(r catalog.LegacyPassRules, characterID int64) bool {
	if characterID <= 0 {
		return false
	}
	switch r.Event {
	case 516:
		return true
	case 802:
		return p.CharacterID == characterID
	default:
		return false
	}
}

// Bind sets the once-per-season character for the 802 pass. The caller must
// separately verify the original character creation/selection rules before
// calling Bind. It cannot be changed by later progress or reward actions.
func (p *LegacyPassProgress) Bind(r catalog.LegacyPassRules, characterID int64) error {
	if r.Event != 802 || characterID <= 0 || (p.CharacterID != 0 && p.CharacterID != characterID) {
		return ErrLegacyPassUnbound
	}
	p.CharacterID = characterID
	return nil
}

// Unlock authorizes a paid track after server-confirmed consumption or order
// receipt. It is deliberately not an operation available to a wire command.
// Track 2 is kept independent; do not grant track 1 by inferring a product from
// its numeric rank or UI tab.
func (p *LegacyPassProgress) Unlock(r catalog.LegacyPassRules, track uint8) error {
	maxTrack := uint8(1)
	if r.Event == 516 {
		maxTrack = 2
	}
	if (r.Event != 516 && r.Event != 802) || track == 0 || track > maxTrack {
		return ErrLegacyPassClaim
	}
	p.Tracks |= 1 << track
	return nil
}

// CreditMission is called with server-owned, deduplicated progress for an
// assigned mission, not a client-submitted count. The period and week are the
// intended server reset keys. Mission progress is scoped by group and index,
// so daily/season rows with the same ID never credit each other.
func (p *LegacyPassProgress) CreditMission(
	r catalog.LegacyPassRules, characterID int64, group string, id uint32, period, week string, delta uint32,
) (uint32, error) {
	if !p.owns(r, characterID) {
		return 0, ErrLegacyPassUnbound
	}
	if r.Event == 516 && group == catalog.AradRoyalMissionGroup && !p.HasRoyalCharacter(characterID) {
		return 0, ErrLegacyPassUnbound
	}
	if len(r.Levels) == 0 || group == "" || id == 0 || period == "" || week == "" || delta == 0 {
		return 0, fmt.Errorf("invalid legacy pass mission credit")
	}
	var mission *catalog.LegacyPassMission
	for i := range r.Missions {
		m := &r.Missions[i]
		if m.Group == group && m.ID == id {
			if r.Event == 802 && group == catalog.NewCharacterPassSeasonGroup && (m.XP != 0 || len(m.Extra) != 3) {
				return 0, fmt.Errorf("obsolete source: New Character Pass action operands are not pass EXP")
			}
			mission = m
			break
		}
	}
	if mission == nil || mission.Target == 0 {
		return 0, fmt.Errorf("legacy pass mission missing")
	}
	deferEXP := r.Event == 802 && blitzXPClaimGroup(group)
	if deferEXP && p.XP >= r.Levels[len(r.Levels)-1].XP {
		return 0, nil
	}
	if p.Week != week {
		p.Week, p.WeeklyXP = week, 0
	}
	key := fmt.Sprintf("%s/%s/%d", group, period, id)
	current := p.Missions[key]
	if current.Awarded {
		return 0, nil
	}
	current.Count = uint32(min(uint64(mission.Target), uint64(current.Count)+uint64(delta)))
	var gain uint32
	if current.Count >= mission.Target && !deferEXP {
		gain = p.awardMissionXP(r, mission.XP, &current)
	}
	if p.Missions == nil {
		p.Missions = map[string]LegacyPassMissionProgress{}
	}
	p.Missions[key] = current
	return gain, nil
}

func (p *LegacyPassProgress) awardMissionXP(r catalog.LegacyPassRules, xp uint32, current *LegacyPassMissionProgress) uint32 {
	maxXP := r.Levels[len(r.Levels)-1].XP
	var gain uint32
	if p.XP < maxXP {
		gain = min(xp, maxXP-p.XP)
	}
	if r.WeeklyEarnedXP != 0 {
		gain = min(gain, r.WeeklyEarnedXP-min(r.WeeklyEarnedXP, p.WeeklyXP))
	}
	// Keep an uncredited mission eligible if the weekly cap blocked all XP.
	if gain > 0 || xp == 0 || p.XP >= maxXP {
		p.XP += gain
		p.WeeklyXP += gain
		current.Awarded = true
	}
	return gain
}

// Claim selects a reward by its source track and slot (not by player-provided
// item ID). The storage caller must commit the updated row and inventory
// together; an inventory error must discard this mutation.
func (p *LegacyPassProgress) Claim(
	r catalog.LegacyPassRules, characterID int64, track, slot uint32,
) (catalog.LegacyPassReward, error) {
	if !p.owns(r, characterID) {
		return catalog.LegacyPassReward{}, ErrLegacyPassUnbound
	}
	if track > 2 || slot == 0 || (track != 0 && p.Tracks&(1<<track) == 0) {
		return catalog.LegacyPassReward{}, ErrLegacyPassClaim
	}
	key := fmt.Sprintf("%d/%d", track, slot)
	if p.Claims[key] {
		return catalog.LegacyPassReward{}, ErrLegacyPassClaim
	}
	for _, reward := range r.Rewards {
		if reward.Track != track || reward.Slot != slot {
			continue
		}
		if reward.Template == 0 || reward.Amount == 0 || reward.Level == 0 || reward.Level > p.Level(r) {
			break
		}
		if p.Claims == nil {
			p.Claims = map[string]bool{}
		}
		p.Claims[key] = true
		return reward, nil
	}
	return catalog.LegacyPassReward{}, ErrLegacyPassClaim
}
