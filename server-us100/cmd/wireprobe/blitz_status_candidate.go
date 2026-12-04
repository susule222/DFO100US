package main

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

// projectCandidateBlitzPassStatus is a read-only adapter for proven 802
// level/EXP, reward flags and the known words in already-present mission
// rows. It does not invent an initializer, original roster or entitlement.
func projectCandidateBlitzPassStatus(ctx context.Context, store *storage.Store, flow storage.LegacyPassFlow,
	account, actor int64, now time.Time, base legacyPassStatusBase,
) (outboundPacket, error) {
	s, when, err := decodeCandidateBlitzPassBase(flow, account, actor, now, base)
	if err != nil {
		return outboundPacket{}, err
	}
	p, err := store.ReadBlitzPassProgress(ctx, flow, account, actor, now)
	if err != nil {
		return outboundPacket{}, err
	}
	if err := populateCandidateBlitzPassStatus(&s, p, flow.Rules, when); err != nil {
		return outboundPacket{}, err
	}
	out := s.Encode()
	return outboundPacket{"event_802_candidate_status", 0, protocol.NotiNewCharacterPass, out[:]}, nil
}

func decodeCandidateBlitzPassBase(flow storage.LegacyPassFlow, account, actor int64, now time.Time,
	base legacyPassStatusBase,
) (s protocol.NewCharacterPassStatus, when events.LegacyPassPeriod, err error) {
	when, err = flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 802 || !base.matches(account, actor, flow.Source, when) {
		return s, when, fmt.Errorf("802 status baseline does not match the role and period")
	}
	s, err = protocol.DecodeNewCharacterPassStatus(base.body)
	if err != nil {
		return s, when, err
	}
	var empty [protocol.NewCharacterPassStatusBytes]byte
	if bytes.Equal(base.body, empty[:]) {
		return s, when, fmt.Errorf("missing opaque 802 baseline state")
	}
	return s, when, nil
}

// The 802 ACK680 success and failure slots resolve to the native no-op.
// Prepare the 2104 refresh atomically with the outbox, but do not register
// this plan on the live gateway until original mailbox delivery is wired.
func planCandidateBlitzLevelClaim(ctx context.Context, store *storage.Store, flow storage.LegacyPassFlow,
	account, actor int64, now time.Time, base legacyPassStatusBase, cmd uint16, body []byte,
) ([]outboundPacket, int, error) {
	track, level, err := protocol.DecodeBlitzLevelClaim(cmd, body)
	if err != nil {
		return nil, 0, err
	}
	s, when, err := decodeCandidateBlitzPassBase(flow, account, actor, now, base)
	if err != nil {
		return nil, 0, err
	}
	var status [protocol.NewCharacterPassStatusBytes]byte
	_, created, err := store.PrepareBlitzPassClaims(ctx, flow, account, actor, now, track, level,
		func(p events.LegacyPassProgress) error {
			if err := populateCandidateBlitzPassStatus(&s, p, flow.Rules, when); err != nil {
				return err
			}
			status = s.Encode()
			return nil
		})
	if err != nil {
		return nil, 0, err
	}
	return []outboundPacket{
		{"event_802_candidate_claim_ack", 1, protocol.CmdEventAction, protocol.EventActionSuccess(protocol.EventIDNewCharacterPass, [10]uint32{})},
		{"event_802_candidate_claim_status", 0, protocol.NotiNewCharacterPass, status[:]},
	}, created, nil
}

func populateCandidateBlitzPassStatus(s *protocol.NewCharacterPassStatus, p events.LegacyPassProgress,
	r catalog.LegacyPassRules, when events.LegacyPassPeriod,
) error {
	level, err := legacyStatusLevel(p, r, when, 40, 20700)
	if err != nil {
		return err
	}
	if err := s.SetLevelProgress(uint16(level), p.XP); err != nil {
		return err
	}
	if err := populateLegacyClaimFlags(p, r, level, []uint32{40, 40}, s.SetRewardClaimed); err != nil {
		return err
	}
	return populateCandidateBlitzMissionStatus(s, p, r, when)
}

func populateCandidateBlitzMissionStatus(s *protocol.NewCharacterPassStatus, p events.LegacyPassProgress, r catalog.LegacyPassRules,
	when events.LegacyPassPeriod,
) error {
	assign, err := p.BlitzAssignedMissions(when)
	if err != nil {
		return err
	}
	type missionRef struct {
		group string
		id    uint32
	}
	source := make(map[missionRef]catalog.LegacyPassMission, len(r.Missions))
	for _, m := range r.Missions {
		key := missionRef{m.Group, m.ID}
		if _, dup := source[key]; dup {
			return fmt.Errorf("ambiguous 802 authored mission %s/%d", m.Group, m.ID)
		}
		source[key] = m
	}
	for _, a := range assign {
		m, ok := source[missionRef{a.Group, a.ID}]
		if !ok || m.XP == 0 {
			return fmt.Errorf("unsupported 802 authored mission %s/%d", a.Group, a.ID)
		}
		tab := protocol.BlitzDailyMission
		if a.BlitzWeeklyMission() {
			tab = protocol.BlitzWeeklyMission
		}
		v := p.Missions[fmt.Sprintf("%s/%s/%d", a.Group, a.Period, a.ID)]
		if err := s.SetExistingMissionProgress(tab, a.ID, v.Count, m.Target, v.Awarded); err != nil {
			return err
		}
	}
	for _, m := range r.Missions {
		if m.Group != catalog.NewCharacterPassSeasonGroup {
			continue
		}
		v, exists := p.Missions[fmt.Sprintf("%s/%s/%d", m.Group, when.Season, m.ID)]
		if exists {
			if m.XP != 0 || len(m.Extra) != 3 {
				return fmt.Errorf("obsolete 802 season mission rule")
			}
			if err := s.SetExistingMissionProgress(protocol.BlitzSeasonMission, m.ID, v.Count, m.Target, v.Awarded); err != nil {
				return err
			}
		}
	}
	return nil
}

// applyCandidateBlitzMissionClaim accepts the actual stock button intent.
// Only the store's authenticated roster and accumulated facts authorize XP.
// The client cannot supply a count, a reward value, or a period override.
func applyCandidateBlitzMissionClaim(ctx context.Context, store *storage.Store, flow storage.LegacyPassFlow,
	account, actor int64, now time.Time, base legacyPassStatusBase, cmd uint16, body []byte,
) (events.LegacyPassProgress, uint32, error) {
	weekly, id, err := protocol.DecodeBlitzMissionEXPClaim(cmd, body)
	if err != nil {
		return events.LegacyPassProgress{}, 0, err
	}
	when, err := flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 802 || !base.matches(account, actor, flow.Source, when) {
		return events.LegacyPassProgress{}, 0, events.ErrBlitzMissionClaim
	}
	s, err := protocol.DecodeNewCharacterPassStatus(base.body)
	if err != nil {
		return events.LegacyPassProgress{}, 0, err
	}
	tab := protocol.BlitzDailyMission
	if weekly {
		tab = protocol.BlitzWeeklyMission
	}
	if err := s.ValidateMissionRow(tab, id); err != nil {
		return events.LegacyPassProgress{}, 0, err
	}
	return store.ClaimBlitzPassMissionXP(ctx, flow, account, actor, now, when, weekly, id)
}
