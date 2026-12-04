package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func (w *worldSession) usePixelFatiguePotionAt(p, rawFrame []byte, now time.Time) ([]outboundPacket, error) {
	who, ok := w.pixelTrialScope(now)
	if !ok || !w.pixelOpenView.coldTrial || w.pixelOpenView.who != who ||
		w.wisdom.pixelOpen.potion.Path == "" || w.loot.Store != w.characters.Store {
		return nil, fmt.Errorf("617 fatigue item requires the paired town trial")
	}
	r, err := protocol.DecodePixelFatiguePotionUse(p)
	if err != nil {
		return nil, err
	}
	if r.Slot == inventory.LifeTokenSlot || r.Slot == inventory.MedalSlot {
		return nil, fmt.Errorf("invalid 617 fatigue item slot")
	}
	// The world dispatcher has already verified this exact frame. Never
	// derive an idempotency receipt from the plaintext slot alone.
	if len(rawFrame) != wire.ClientHeaderSize+32 || rawFrame[0] != 1 ||
		binary.LittleEndian.Uint16(rawFrame[1:3]) != protocol.CmdUseStackableAction ||
		binary.LittleEndian.Uint32(rawFrame[3:7]) != uint32(len(rawFrame)) {
		return nil, fmt.Errorf("617 fatigue item requires a native CMD507 frame")
	}
	input := binary.LittleEndian.AppendUint64([]byte("pixel-617-potion-v1/"), uint64(who.Role))
	sum := sha256.Sum256(append(input, rawFrame...))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var plan []outboundPacket
	trial := w.wisdom.pixelOpen
	saved, _, err := w.characters.Store.PreparePixelFatiguePotion(ctx, who, w.pixelTrialDay(now), trial.fatigue,
		fmt.Sprintf("%x", sum[:16]), trial.potion, pixelFatigueBagDebit(r.Slot),
		func(role storage.Character, view storage.PixelCandidateView, applied bool) error {
			bag, err := inventory.ReadBag(role.State)
			if err != nil {
				return err
			}
			update, err := stackUpdate(bag, r.Slot)
			if err != nil {
				return err
			}
			snapshot, err := w.pixelOpenView.project(view, now)
			if err != nil {
				return err
			}
			// ACK507 first resolves the old slot on the V224 client. A
			// duplicate may refresh, but must not play another use ACK.
			if applied {
				plan = append(plan, outboundPacket{"event_617_fatigue_item_ack", 1, protocol.CmdUseStackableAction, protocol.UseStackableActionSuccess(r)})
			}
			plan = append(plan, outboundPacket{"event_617_fatigue_item_inventory", 0, 14, update}, snapshot)
			return nil
		})
	if err != nil {
		return nil, err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	return plan, nil
}
