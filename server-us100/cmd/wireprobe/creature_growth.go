package main

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"errors"
	"time"
)

func (w *worldSession) chargeDungeonRoomFatigue(ctx context.Context, now time.Time) (storage.FatigueState, bool, *outboundPacket, error) {
	d := w.activeDungeon
	var next json.RawMessage
	var pet protocol.CreatureInfoEntry
	fp, charged, err := w.fatigue.EnterRoomWithStateUpdate(ctx, w.account, w.role.ID, d.RunID, d.Room.Map, d.Definition.NoFatigue, now, func(state json.RawMessage, spent uint16) (json.RawMessage, error) {
		var e error
		next, pet, e = inventory.GrowEquippedCreature(state, spent)
		return next, e
	})
	if errors.Is(err, storage.ErrFatigueExhausted) {
		// Once inside a dungeon, subsequent rooms at 0 FP remain enterable at 0 cost
		// and are recorded as 0-cost in the ledger so mid-run refills do not retroactively charge.
		fp, _, err = w.fatigue.EnterRoom(ctx, w.account, w.role.ID, d.RunID, d.Room.Map, true, now)
		if err != nil {
			return fp, false, nil, err
		}
		return fp, false, nil, nil
	}
	if err != nil || next == nil {
		return fp, charged, nil, err
	}
	w.role.State = next
	return fp, charged, &outboundPacket{"dungeon_creature_growth", 0, protocol.NotiCreatureGrowth, protocol.CreatureGrowth(pet.Level, pet.Exp)}, nil
}
