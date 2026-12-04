package main

import (
	"encoding/binary"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
)

const legacyNativeTraceLimit = 512

// Optional observation at the authenticated TCP dispatcher. These are
// decoded client claims and reply plans, not combat witnesses. Never copy raw
// frames, session keys, credentials, packet tails or inventory contents.
func (w *worldSession) emitLegacyNativeTrace(emit func(map[string]any), cmd uint16, body []byte,
	plan []outboundPacket, dispatchErr error,
) {
	if w == nil || !w.legacyBatchPreview || w.role.ID == 0 || w.role.AccountID != w.account ||
		w.legacyNativeTraceCount >= legacyNativeTraceLimit || emit == nil {
		return
	}
	row := map[string]any{
		"kind": "legacy_native_command_observed", "cmd": cmd, "body_size": len(body),
		"dispatch_error": dispatchErr != nil,
	}
	switch cmd {
	case protocol.CmdEventQuery:
		if len(body) < 4 {
			return
		}
		eventID := binary.LittleEndian.Uint32(body)
		row["event_id"] = eventID
		switch eventID {
		case protocol.EventIDPixelWarrior:
			action, err := protocol.DecodePixelUIAction(body)
			row["schema_ok"] = err == nil
			if err == nil {
				row["action"], row["words_after_action"] = action.Action, action.Count
				row["window_refresh_seen"] = w.pixelOpenedDay != ""
				if action.Action == protocol.PixelMonsterReport {
					row["reported_local_monster_template"] = action.Args[0]
				}
			}
		case protocol.EventIDLotus:
			r, err := protocol.DecodeLotusUIAction(body)
			row["schema_ok"] = err == nil
			row["pinned_result_image"] = w.lotusLabPeerVerified
			if err == nil {
				row["mode"], row["operation"] = r.Mode, r.Op
			}
		case protocol.EventIDWisdomSimulator:
			if len(body) >= 8 {
				row["action"] = binary.LittleEndian.Uint32(body[4:])
			}
		default:
			return
		}
	case 16:
		r, err := protocol.DecodeDungeonSelection(body)
		if err != nil || r.ID != catalog.WisdomDungeonID {
			return
		}
		row["event_id"], row["dungeon_id"] = protocol.EventIDWisdomSimulator, r.ID
	case 37, 39, 43, 45, 46, 72, 117:
		if !w.nativeWisdomEntryRun() {
			return
		}
		run := w.activeDungeon
		row["event_id"], row["map"], row["loaded"] = protocol.EventIDWisdomSimulator, run.Room.Map, run.Loaded
		switch cmd {
		case 39:
			r, err := protocol.DecodeMonsterDeath(body)
			row["schema_ok"] = err == nil
			if err == nil {
				row["reported_entity_or_template"], row["killer_is_role"] = r.Entity, r.Killer == w.role.WireID
			}
		case 45:
			target, err := protocol.DecodeMoveDungeonRoom(body)
			row["schema_ok"] = err == nil
			if err == nil {
				row["maze_target"] = target
			}
		case 43:
			_, err := protocol.DecodePickup(body)
			row["schema_ok"] = err == nil
		}
	default:
		return
	}
	// First response shapes only. The normal send loop logs successful writes
	// separately; observing this row cannot be used as proof of rendered UI.
	names := make([]string, 0, min(len(plan), 8))
	for _, p := range plan[:min(len(plan), 8)] {
		names = append(names, p.Name)
	}
	w.legacyNativeTraceCount++
	row["observation"], row["reply_plan"] = w.legacyNativeTraceCount, names
	emit(row)
}
