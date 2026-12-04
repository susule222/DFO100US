package main

import (
	"context"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func (v pixelActivityReplay) withKillMissionClaim(f catalog.PixelMissionClaimFixture) (pixelActivityReplay, error) {
	if _, ok := f.RecordID(); !ok {
		return pixelActivityReplay{}, fmt.Errorf("Pixel claim requires the paired isolated client table")
	}
	if _, _, ok := v.mission.Objective(); !ok || !v.townView {
		return pixelActivityReplay{}, fmt.Errorf("Pixel claim requires the authored candidate mission view")
	}
	v.claim = f
	return v, nil
}

// claimKillMission is deliberately not in the network dispatcher. It uses
// the explicit ID from the paired standalone table fixture, never a guess
// about the original running V224 client.
func (v pixelActivityReplay) claimKillMission(ctx context.Context, store *storage.Store, active storage.PixelFatigueOwner,
	prize catalog.PixelKillMissionReward, day string, now time.Time, cmd uint16, body []byte,
) ([]outboundPacket, bool, error) {
	id, paired := v.claim.RecordID()
	req, err := protocol.DecodePixelMissionClaim(cmd, body)
	if err != nil || !paired || store == nil || active != v.who || req.Lane != protocol.PixelLimitedMission || req.RecordID != id {
		return nil, false, fmt.Errorf("Pixel claimant does not match the paired limited mission")
	}
	var status outboundPacket
	_, made, err := store.PreparePixelKillMissionRewardView(ctx, active, prize, v.fatigue, day, now,
		func(st storage.PixelCandidateView, created bool) (err error) {
			known, err := v.base.Mission(protocol.PixelLimitedMission, 2)
			if err != nil || (created && known.State != 0) {
				return fmt.Errorf("Pixel base already contains an unverified claim marker")
			}
			status, err = v.project(st, now)
			return err
		})
	if err != nil {
		return nil, false, err
	}
	// Pixel's vtable slot for ACK680 is a no-op. Only NOTI2157 changes
	// the rendered state; no unknown ACK parameters or mail receipt in it.
	ack := protocol.EventActionSuccess(protocol.EventIDPixelWarrior, [10]uint32{})
	return []outboundPacket{status, {"event_617_isolated_mission_claim_ack", 1, cmd, ack}}, made, nil
}
