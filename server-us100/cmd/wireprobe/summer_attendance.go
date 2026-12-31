package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func summerStatusPacket(st events.SummerAttendanceState) outboundPacket {
	return outboundPacket{"event_612_summer_attendance_status", 0, protocol.NotiSummerAttendanceState,
		protocol.SummerAttendanceStatus(st.OnlineSeconds, st.ProperClears, st.ClaimedToday, st.WeeklyDays, st.TotalDays, st.Milestones)}
}

func (w *worldSession) updateSummerAttendance(
	ctx context.Context, policy events.Policy, now time.Time, runID string, claim func(*events.SummerAttendanceState) uint32,
) (st events.SummerAttendanceState, template uint32, inventoryUpdate []byte, active bool, err error) {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 || w.account <= 0 {
		return
	}
	start, end, active := policy.SummerAttendance.ActiveWindow(now)
	if !active {
		w.summerLastTick, w.summerSeason, w.summerLastStatus = time.Time{}, "", ""
		return
	}
	season, day := events.SummerSeasonKey(start), events.SummerAttendanceDay(start, now)
	from := w.summerLastTick
	if w.summerSeason != season || from.IsZero() || events.SummerAttendanceDay(start, from) != day {
		from = now
	}
	// Bound delayed polling (matching advanceOnlineEventTime) without dropping
	// continuous play time between clears or ticks.
	if now.Sub(from) > time.Hour {
		from = now.Add(-time.Hour)
	}
	var role storage.Character
	change := func(s *events.SummerAttendanceState, newClear bool) (uint32, bool) {
		s.AddOnline(from, now)
		credited := newClear && s.AddProperClear()
		if claim == nil {
			return 0, credited
		}
		return claim(s), credited
	}
	queued := claim != nil && w.summerMailboxCandidate
	if queued {
		if runID != "" || w.loot == nil || w.loot.Catalog.Source.Checksum != w.role.ConfigVersion {
			err = fmt.Errorf("summer mail candidate requires matching reward source")
			return
		}
		st, template, err = w.characters.Store.QueueSummerAttendanceMail(ctx, w.summerMailScope(start, end), day, now, change)
	} else {
		st, role, template, err = w.characters.Store.UpdateSummerAttendance(ctx, w.account, w.role.ID, w.role.ConfigVersion,
			season, day, runID, change, func(role storage.Character, template uint32) (json.RawMessage, error) {
				state, update, e := w.prepareSummerReward(role, template)
				inventoryUpdate = update
				return state, e
			})
	}
	if err != nil {
		inventoryUpdate = nil
		return
	}
	if now.After(w.summerLastTick) || w.summerSeason != season {
		w.summerLastTick = now
	}
	w.summerSeason = season
	if template != 0 && !queued {
		role.WireID = w.role.WireID
		w.role = role
	}
	return
}

// Refresh from the settlement/tick path, not from any client-supplied timer.
func (w *worldSession) syncSummerAttendance(policy events.Policy, now time.Time, force bool) []outboundPacket {
	if w == nil {
		return nil
	}
	start, _, active := policy.SummerAttendance.ActiveWindow(now)
	if !force && active && w.summerSeason == events.SummerSeasonKey(start) &&
		!w.summerLastTick.IsZero() && !now.Before(w.summerLastTick) && now.Sub(w.summerLastTick) < 10*time.Second &&
		events.SummerAttendanceDay(start, now) == events.SummerAttendanceDay(start, w.summerLastTick) {
		return nil
	}
	st, _, _, active, err := w.updateSummerAttendance(context.Background(), policy, now, "", nil)
	if err != nil || !active {
		return nil
	}
	pkt := summerStatusPacket(st)
	if !force && w.summerLastStatus == string(pkt.Payload) {
		return nil
	}
	w.summerLastStatus = string(pkt.Payload)
	return []outboundPacket{pkt}
}

func (w *worldSession) tickInteractiveEvents(now time.Time, send func(byte, uint16, []byte) error, event func(map[string]any)) error {
	if w == nil || w.role.ID == 0 || (w.eventsPath == "" && w.wisdom == nil && !w.legacyBatchPreview) {
		return nil
	}
	pol := w.eventPolicy()
	interactiveTicks := append(w.onInteractiveEventTick(pol, now), w.syncSummerAttendance(pol, now, false)...)
	interactiveTicks = append(interactiveTicks, w.syncLotus(pol, now, false)...)
	interactiveTicks = append(interactiveTicks, w.syncSpacetimeStatus(pol, now, false)...)
	interactiveTicks = append(interactiveTicks, w.wisdomTickPackets(now)...)
	interactiveTicks = append(interactiveTicks, w.pollHalloweenDaily(now)...)
	for _, pkt := range interactiveTicks {
		if send != nil {
			if err := send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
				return err
			}
		}
		if event != nil {
			event(map[string]any{"kind": pkt.Name, "character_id": w.role.ID, "id": pkt.ID})
		}
	}
	return nil
}

// US100 does not yet expose its exact per-area Optimal Level table server-side.
// This fallback only gives bonuses for ordinary, fatigue-consuming, level-
// appropriate clears. Training, story-only mazes and Lost Lands are excluded.
func legacyOptimalClear(run *dungeon.Session, level byte) bool {
	if run == nil || run.RunID == "" || !run.Completed() {
		return false
	}
	d := run.Definition
	return level >= 17 && !d.Tutorial && !d.NoFatigue && !d.IsLostLand() &&
		uint32(level) >= d.MinimumLevel && d.BasisLevel != 0 && uint32(level) <= d.BasisLevel+5
}

func (w *worldSession) onSummerDungeonClear(ctx context.Context, now time.Time, level byte) []outboundPacket {
	run := w.activeDungeon
	if !legacyOptimalClear(run, level) {
		return nil
	}
	st, _, _, active, err := w.updateSummerAttendance(ctx, w.eventPolicy(), now, run.RunID, nil)
	if err != nil || !active {
		return nil
	}
	pkt := summerStatusPacket(st)
	if string(pkt.Payload) == w.summerLastStatus {
		return nil
	}
	w.summerLastStatus = string(pkt.Payload)
	return []outboundPacket{pkt}
}

func (w *worldSession) prepareSummerReward(role storage.Character, template uint32) (json.RawMessage, []byte, error) {
	if w.loot == nil || role.ConfigVersion != w.loot.Catalog.Source.Checksum {
		return nil, nil, fmt.Errorf("summer reward inventory source unavailable")
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		return nil, nil, err
	}
	slot := "[etc]"
	switch template {
	case events.SummerDailyBox, 10323961, 10323962:
		slot = "[booster]"
	}
	cat := catalog.LootCatalog{
		Source: w.loot.Catalog.Source,
		Items:  map[uint32]catalog.LootItem{template: localCatalogEntryWithHint(w.loot.Catalog, w.loot.BagRules, template, 1, slot)},
	}
	bag, destination, err := bag.Add(cat, w.loot.BagRules, template, 1)
	if err != nil {
		return nil, nil, err
	}
	update, err := stackUpdate(bag, destination)
	if err != nil {
		return nil, nil, err
	}
	next, err := inventory.SaveBag(role.State, bag)
	if err != nil {
		return nil, nil, err
	}
	return next, update, nil
}

func (w *worldSession) handleSummerAttendance(ctx context.Context, cmd uint16, req protocol.EventCommand, payloadSize int, now time.Time) ([]outboundPacket, error) {
	refused := outboundPacket{"event_612_summer_attendance_refused", 1, cmd, protocol.EventCommandRefused(cmd, 2, req.EventID)}
	if cmd != protocol.CmdEventAction || payloadSize != 4+len(req.Args)*4 || len(req.Args) == 0 {
		return []outboundPacket{refused}, nil
	}
	var claim func(*events.SummerAttendanceState) uint32
	switch {
	case req.Args[0] == 1 && len(req.Args) == 1: // daily, 0x1406e1df1..0x1406e1e08
		claim = (*events.SummerAttendanceState).ClaimDaily
	case req.Args[0] == 2 && ((len(req.Args) == 2) || (len(req.Args) == 3 && req.Args[2] == 0)) && req.Args[1] < 4: // zero-based milestone (12B raw or 16B block-padded), 0x1406e1f03..0x1406e1f29
		claim = func(s *events.SummerAttendanceState) uint32 { return s.ClaimMilestone(req.Args[1]) }
	default:
		return []outboundPacket{refused}, nil
	}
	st, template, inventoryUpdate, active, err := w.updateSummerAttendance(ctx, w.eventPolicy(), now, "", claim)
	if err != nil {
		return []outboundPacket{refused}, nil // DB/bag failure leaves claim retryable.
	}
	if !active {
		return []outboundPacket{refused}, nil
	}
	status := summerStatusPacket(st)
	w.summerLastStatus = string(status.Payload)
	if template == 0 {
		return []outboundPacket{refused, status}, nil
	}
	out := []outboundPacket{
		{"event_612_summer_attendance_ack", 1, cmd, protocol.EventActionSuccess(req.EventID, [10]uint32{})},
		status,
	}
	if !w.summerMailboxCandidate {
		out = append(out, outboundPacket{"activity_reward_inventory", 0, 14, inventoryUpdate})
	}
	return out, nil
}
