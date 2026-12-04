package main

import (
	"context"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

// applyPixelMedicineCandidate is an offline adapter only. The protocol
// gives a refill/use intent, not HP or a trustworthy battle context.
// Do not register the adapter until native fight/state/ACK are paired.
func applyPixelMedicineCandidate(ctx context.Context, store *storage.Store, who storage.PixelFatigueOwner, r catalog.PixelMedicineRules,
	operation string, cmd uint16, body []byte, now time.Time,
) (events.PixelMedicine, bool, error) {
	intent, err := protocol.DecodePixelMedicineRequest(cmd, body)
	if err != nil || store == nil {
		return events.PixelMedicine{}, false, fmt.Errorf("invalid Pixel medicine candidate request")
	}
	return store.ApplyPixelBattleMedicine(ctx, who, r, operation, intent.Refill, intent.LocalItem, now)
}

// projectPixelMedicineCandidate does not turn a potion request into an ACK.
// It projects the two observed refresh fields into a caller-supplied
// snapshot without guessing an HP field or initializing the minigame.
func projectPixelMedicineCandidate(base []byte, r catalog.PixelMedicineRules, s events.PixelMedicine, now time.Time) ([protocol.PixelSnapshotSize]byte, error) {
	if !r.MatchesStock() || int(s.Tier) >= len(r.Capacity) || s.Stock > r.Capacity[s.Tier] || s.NextRefillMS <= 0 ||
		s.LastChangedMS <= 0 || now.UnixMilli() < s.LastChangedMS {
		return [protocol.PixelSnapshotSize]byte{}, fmt.Errorf("invalid Pixel medicine readback")
	}
	snapshot, err := protocol.DecodePixelSnapshot(base)
	if err != nil {
		return [protocol.PixelSnapshotSize]byte{}, err
	}
	remaining := max(int64(0), s.NextRefillMS-now.UnixMilli())
	if remaining > int64(r.RefillSeconds)*1000 {
		return [protocol.PixelSnapshotSize]byte{}, fmt.Errorf("invalid Pixel medicine countdown")
	}
	if err := snapshot.SetMedicine(r.LocalItem, s.Stock, uint32((remaining+999)/1000)); err != nil {
		return [protocol.PixelSnapshotSize]byte{}, err
	}
	return snapshot.Encode(), nil
}
