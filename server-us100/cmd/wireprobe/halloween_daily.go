package main

import (
	"context"
	"errors"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func (w *worldSession) halloweenDailySeason(now time.Time) (season, day string, ok bool) {
	if w == nil || w.halloween == nil || !w.halloween.dailyCandidate || w.level < 17 {
		return "", "", false
	}
	season, ok = w.halloweenSeason(now)
	if !ok {
		return "", "", false
	}
	return season, w.activityDay(now), true
}

// The original art provides the daily target, not the spawn-rate table.
// The isolated reconstruction adds one wisp to each eligible normal room
// on its first server load, reusing a valid native spawn anchor. No quest,
// practice, special, boss, empty, layered or enemy-AI rooms are modified.
func (w *worldSession) addHalloweenWisp(s *dungeon.Session, now time.Time) {
	if s == nil || s.Room.Boss || len(s.Room.LayeredMaps) != 0 || s.EnemyAICount != 0 || len(s.Monsters) >= 255 ||
		s.NextEntity == 0 || s.NextEntity >= 65534 {
		return
	}
	season, day, ok := w.halloweenDailySeason(now)
	if !ok {
		return
	}
	d := s.Definition
	lvl := uint32(w.level)
	// Match the project's conservative "Optimal Level" fallback. A missing
	// exact source rule is not an excuse to use every available dungeon.
	if isHalloweenForest(d.ID) || d.Tutorial || d.NoFatigue || d.IsLostLand() || d.DungeonType != "" ||
		s.Maze.Quest != 0 || d.BasisLevel == 0 || lvl < d.MinimumLevel || lvl > d.BasisLevel+5 {
		return
	}
	status, err := w.characters.Store.HalloweenDailyProgress(w.account, season, day)
	if err != nil || status.Claimed || status.Wisps >= storage.HalloweenDailyGoal {
		return
	}
	for _, m := range s.Monsters {
		if m.Template == catalog.LegacyHalloweenWispTemplate {
			return
		}
	}
	for _, m := range s.Monsters {
		if m.NonCombat || m.Rank != 0 || m.Team != 100 || m.SourceIndex >= uint32(len(s.Monsters)) {
			continue
		}
		wisp := protocol.DungeonMonster{
			Entity: s.NextEntity, SourceIndex: m.SourceIndex, Level: w.level,
			Template: catalog.LegacyHalloweenWispTemplate, Rank: 0, Team: 100,
			HalloweenWispSeason: season,
		}
		s.NextEntity++
		s.Monsters = append(append([]protocol.DungeonMonster(nil), s.Monsters...), wisp)
		s.Visited[s.Room.Map] = s.Monsters
		return
	}
}

func halloweenWispInRoom(s *dungeon.Session, entity uint16) string {
	if s == nil || !s.Loaded {
		return ""
	}
	for _, m := range s.Monsters {
		if m.Entity == entity && m.Template == catalog.LegacyHalloweenWispTemplate {
			return m.HalloweenWispSeason
		}
	}
	return ""
}

func halloweenDailyPacket(st storage.HalloweenDailyState) outboundPacket {
	return outboundPacket{"halloween_daily_progress", 0, protocol.NotiNPCReturnItemStatus,
		protocol.NPCReturnItemStatus(0, 0, st.Wisps, st.Claimed)}
}

func (w *worldSession) halloweenDailySync(now time.Time) []outboundPacket {
	season, day, ok := w.halloweenDailySeason(now)
	if !ok {
		return nil
	}
	st, err := w.characters.Store.HalloweenDailyProgress(w.account, season, day)
	if err != nil {
		return nil
	}
	p := halloweenDailyPacket(st)
	w.halloweenLastProgress = season + "/" + day + "/" + string(p.Payload)
	w.halloweenNextProgressPoll = now.Add(10 * time.Second)
	return []outboundPacket{p}
}

func (w *worldSession) pollHalloweenDaily(now time.Time) []outboundPacket {
	if w == nil || now.Before(w.halloweenNextProgressPoll) || !w.halloweenCalendarActive(w.eventPolicy(), now) {
		return nil
	}
	before := w.halloweenLastProgress
	out := w.halloweenDailySync(now)
	if before == w.halloweenLastProgress {
		return nil
	}
	return out
}

func (w *worldSession) finishHalloweenWispDeath(ctx context.Context, spawnSeason string, entity uint16, now time.Time) ([]outboundPacket, error) {
	s := w.activeDungeon
	out := []outboundPacket{{"monster_death_ack", 1, 39, []byte{1}}}
	if season, day, ok := w.halloweenDailySeason(now); ok && spawnSeason == season && !s.Unowned[entity] {
		st, err := w.characters.Store.CreditHalloweenWisp(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, day, s.RunID, entity)
		if err != nil {
			return nil, err
		}
		out = append(out, halloweenDailyPacket(st))
	}
	if w.deathSent == nil || !w.deathSent[entity] {
		out = append(out, outboundPacket{"monster_death_confirmed", 0, 38, protocol.MonsterDeathConfirmed(entity)})
	}
	if s.Completed() && !w.completionSent {
		completed, err := w.completeDungeon()
		if err != nil {
			return nil, err
		}
		out = append(out, completed...)
	}
	return out, nil
}

func (w *worldSession) claimHalloweenDaily(ctx context.Context, cmd uint16, plain []byte, now time.Time) ([]outboundPacket, error) {
	refuse := func(code uint16) []outboundPacket {
		return []outboundPacket{{"halloween_daily_claim_refused", 1, cmd, protocol.EventActionRefused(code, protocol.EventNPCReturnItem)}}
	}
	season, day, ok := w.halloweenDailySeason(now)
	if !ok || w.activeDungeon != nil || cmd != protocol.CmdEventAction || (len(plain) != 4 && len(plain) != 8) {
		return refuse(2), nil
	}
	for _, b := range plain[4:] {
		if b != 0 {
			return refuse(2), nil
		}
	}
	st, count, _, err := w.characters.Store.ClaimHalloweenDaily(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, day)
	if errors.Is(err, storage.ErrHalloweenDailyNotReady) {
		return append(refuse(2), w.halloweenDailySync(now)...), nil
	}
	if err != nil {
		return nil, err
	}
	tickets, err := protocol.HalloweenTicketUpdate(count)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{
		{"halloween_daily_claim", 1, cmd, protocol.EventActionSuccess(protocol.EventNPCReturnItem, [10]uint32{})},
		halloweenDailyPacket(st),
		{"halloween_ticket_balance", 0, 14, tickets},
	}, nil
}
