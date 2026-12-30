package main

import (
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"fmt"
)

func clearSelectedWorld(w *worldSession) {
	if w != nil {
		// Unregister BEFORE clearing role/state so BroadcastAreaLeave and
		// RemovePartyMember still observe valid WireID, town, and area.
		if w.hub != nil {
			w.hub.Unregister(w)
		}
		globalArenaRooms().LeaveSession(w)
		globalPartyP2P().RemoveSession(w)
		if w.ai != nil {
			w.ai.mu.Lock()
			w.ai.inParty = false
			w.ai.party = nil
			w.ai.leaderActor = 0
			w.ai.allies = nil
			w.ai.mu.Unlock()
		}
		w.role = storage.Character{}
		w.level = 0
		w.state = storage.WorldState{}
		w.activeDungeon = nil
		w.activeDungeonCatalog = nil
		w.arena = nil
		w.soloPartyReady = false
		w.lastKnownMailIDs = nil
		w.mailTrackerInit = false
	}
}

func (w *worldSession) returnDestination() ([]byte, error) {
	if w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("return request without selected character")
	}
	position := w.state.Position
	r := position.Return
	if r == nil {
		return nil, fmt.Errorf("character has no saved room origin")
	}
	// Reuse normal source geometry, level and ownership-backed position
	// validation. The response never accepts a client-supplied destination.
	req := protocol.AreaChangeRequest{Town: r.Town, Area: r.Area, X: r.X, Y: r.Y, PreviousTown: position.Town, PreviousArea: uint16(position.Area)}
	if _, e := w.service.Transition(w.level, position, req, w.questAccess()); e != nil {
		return nil, e
	}
	return protocol.VillageReturnSuccess(r.Town, r.Area), nil
}
