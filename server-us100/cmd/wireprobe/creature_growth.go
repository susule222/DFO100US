package main

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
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
	if err != nil || next == nil {
		return fp, charged, nil, err
	}
	w.role.State = next
	return fp, charged, &outboundPacket{"dungeon_creature_growth", 0, protocol.NotiCreatureGrowth, protocol.CreatureGrowth(pet.Level, pet.Exp)}, nil
}
