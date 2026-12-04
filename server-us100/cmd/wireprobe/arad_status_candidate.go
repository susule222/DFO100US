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

// legacyPassStatusBase ties the opaque bytes to the same role, source, season and
// mission period as the projection. Only trusted candidate callers can
// construct it. There is no production baseline producer yet.
type legacyPassStatusBase struct {
	account, actor int64
	source         string
	period         events.LegacyPassPeriod
	body           []byte
}

func (b legacyPassStatusBase) matches(account, actor int64, source string, when events.LegacyPassPeriod) bool {
	return account > 0 && actor > 0 && b.account == account && b.actor == actor && b.source == source && b.period == when
}

func projectCandidateAradPassStatus(ctx context.Context, store *storage.Store, flow storage.LegacyPassFlow,
	account, actor int64, now time.Time, base legacyPassStatusBase,
) (outboundPacket, error) {
	s, when, err := decodeCandidateAradPassBase(flow, account, actor, now, base)
	if err != nil {
		return outboundPacket{}, err
	}
	p, err := store.ReadAradPassProgress(ctx, flow, account, actor, now)
	if err != nil {
		return outboundPacket{}, err
	}
	if err := populateCandidateAradPassStatus(&s, p, flow.Rules, actor, when); err != nil {
		return outboundPacket{}, err
	}
	out := s.Encode()
	return outboundPacket{"event_516_candidate_status", 0, protocol.NotiAradPassMain, out[:]}, nil
}

func decodeCandidateAradPassBase(flow storage.LegacyPassFlow, account, actor int64, now time.Time,
	base legacyPassStatusBase,
) (s protocol.AradPassStatus, when events.LegacyPassPeriod, err error) {
	when, err = flow.Season.Periods(flow.Rules, now)
	if err != nil || flow.Rules.Event != 516 || !base.matches(account, actor, flow.Source, when) {
		return s, when, fmt.Errorf("516 status baseline does not match the role and period")
	}
	s, err = protocol.DecodeAradPassStatus(base.body)
	if err != nil {
		return s, when, err
	}
	var empty [protocol.AradPassStatusBytes]byte
	if bytes.Equal(base.body, empty[:]) {
		return s, when, fmt.Errorf("missing opaque 516 baseline state")
	}
	return s, when, nil
}

// planCandidateAradPassClaim is offline only. Event 516's ACK680 callbacks
// (+0x20 and +0x50) are both the native no-op, so NOTI2216 owns the UI change.
// Do not dispatch this plan to a client until native mailbox delivery is wired.
func planCandidateAradPassClaim(ctx context.Context, store *storage.Store, flow storage.LegacyPassFlow,
	account, actor int64, now time.Time, base legacyPassStatusBase, cmd uint16, body []byte,
) ([]outboundPacket, int, error) {
	action, err := protocol.DecodeAradPassClaimIntent(cmd, body)
	if err != nil {
		return nil, 0, err
	}
	s, when, err := decodeCandidateAradPassBase(flow, account, actor, now, base)
	if err != nil {
		return nil, 0, err
	}
	var status [protocol.AradPassStatusBytes]byte
	_, created, err := store.PrepareAradPassClaims(ctx, flow, account, actor, now, action.Track, action.Level,
		func(p events.LegacyPassProgress) error {
			if err := populateCandidateAradPassStatus(&s, p, flow.Rules, actor, when); err != nil {
				return err
			}
			status = s.Encode()
			return nil
		})
	if err != nil {
		return nil, 0, err
	}
	return []outboundPacket{
		{"event_516_candidate_claim_ack", 1, protocol.CmdEventAction, protocol.EventActionSuccess(protocol.EventIDAradPass, [10]uint32{})},
		{"event_516_candidate_claim_status", 0, protocol.NotiAradPassMain, status[:]},
	}, created, nil
}

func populateCandidateAradPassStatus(s *protocol.AradPassStatus, p events.LegacyPassProgress, r catalog.LegacyPassRules,
	actor int64, when events.LegacyPassPeriod,
) error {
	level, err := legacyStatusLevel(p, r, when, 50, 50000)
	if err != nil {
		return err
	}
	if err := s.SetLevelProgress(byte(level), p.XP); err != nil {
		return err
	}
	if err := populateLegacyClaimFlags(p, r, level, []uint32{25, 25, 5}, s.SetRewardClaimed); err != nil {
		return err
	}
	for _, group := range []string{"normal mission", "normal alter mission", catalog.AradRoyalMissionGroup} {
		royal := group == catalog.AradRoyalMissionGroup
		period := when.Week
		if royal {
			if !p.HasRoyalCharacter(actor) {
				continue
			}
			period = when.Season
		}
		assigned := make(map[uint32]bool)
		for _, id := range p.Assignments[group+"/"+period] {
			if assigned[id] || id == 0 {
				return fmt.Errorf("duplicate or invalid 516 mission assignment")
			}
			assigned[id] = true
		}
		for _, m := range r.Missions {
			if m.Group != group {
				continue
			}
			mp, hasProgress := p.Missions[fmt.Sprintf("%s/%s/%d", group, period, m.ID)]
			if (!royal && !assigned[m.ID]) || (royal && !hasProgress) {
				continue
			}
			delete(assigned, m.ID)
			if m.ID == 0 || m.ID > 255 || mp.Count > m.Target || mp.Count > 65535 {
				return fmt.Errorf("invalid 516 mission count for %s/%d", group, m.ID)
			}
			if err := s.SetExistingMissionCount(royal, byte(m.ID), uint16(mp.Count)); err != nil {
				return err
			}
		}
		if len(assigned) != 0 {
			return fmt.Errorf("unknown 516 assigned mission")
		}
	}
	return nil
}

func legacyStatusLevel(p events.LegacyPassProgress, r catalog.LegacyPassRules, when events.LegacyPassPeriod, count, maxXP uint32) (uint32, error) {
	if uint32(len(r.Levels)) != count || r.Levels[0].XP != 0 || r.Levels[count-1].XP != maxXP ||
		p.XP > maxXP || p.Week > when.Week || p.RosterDay > when.Day {
		return 0, fmt.Errorf("invalid %d status source or stale period", r.Event)
	}
	for i, step := range r.Levels {
		if step.Level != uint32(i+1) || (i > 0 && step.XP <= r.Levels[i-1].XP) {
			return 0, fmt.Errorf("invalid %d level threshold at %d", r.Event, i+1)
		}
	}
	return p.Level(r), nil
}

func populateLegacyClaimFlags(p events.LegacyPassProgress, r catalog.LegacyPassRules, level uint32, countByTrack []uint32,
	setClaimed func(protocol.LegacyPassRewardSlot, bool) error,
) error {
	var count uint32
	for _, n := range countByTrack {
		count += n
	}
	if uint32(len(r.Rewards)) != count {
		return fmt.Errorf("incorrect %d source reward count", r.Event)
	}
	slots := make(map[protocol.LegacyPassRewardSlot]bool, len(r.Rewards))
	for _, reward := range r.Rewards {
		if reward.Track >= uint32(len(countByTrack)) || reward.Slot < 1 || reward.Slot > countByTrack[reward.Track] ||
			reward.Level < 1 || reward.Level > uint32(len(r.Levels)) {
			return fmt.Errorf("invalid %d source reward address", r.Event)
		}
		addr := protocol.LegacyPassRewardSlot{Track: byte(reward.Track), Slot: byte(reward.Slot)}
		if slots[addr] {
			return fmt.Errorf("duplicate %d reward address", r.Event)
		}
		slots[addr] = true
		claimed := p.Claims[fmt.Sprintf("%d/%d", reward.Track, reward.Slot)]
		if claimed && (level < reward.Level || (reward.Track != 0 && (p.Tracks&(1<<reward.Track)) == 0)) {
			return fmt.Errorf("inconsistent %d reward claim %d/%d", r.Event, reward.Track, reward.Slot)
		}
		if err := setClaimed(addr, claimed); err != nil {
			return err
		}
	}
	return nil
}
