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

// campfireEmberTemplate is the Event 157 EventObject monster from
// event/eventobject.evt ([object index] 500000292 -> Live/Event/Univ/2023/
// 0117_Campfire/Monster/turkey.mob). On spawn, Action/Proc.act creates
// passive object 500000829; standing within 100px for 1s grants the player
// flame-aura buff 500000831 (which blasts nearby enemies for -60% HP every
// 450ms) and destroys the ember fixture.
const campfireEmberTemplate uint32 = 500000292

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
		d.BasisLevel == 0 || lvl < d.MinimumLevel || lvl > d.BasisLevel+5 {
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
	hasEligible := false
	for _, m := range s.Monsters {
		if !m.NonCombat && m.Rank == 0 && m.Team == 100 && m.SourceIndex < uint32(len(s.Monsters)) {
			hasEligible = true
			break
		}
	}
	if !hasEligible {
		return
	}
	sourceIndex, ok := eventSpawnSourceIndex(s, 0)
	if !ok {
		return
	}
	wisp := protocol.DungeonMonster{
		Entity: s.NextEntity, SourceIndex: sourceIndex, Level: w.level,
		Template: catalog.LegacyHalloweenWispTemplate, Rank: 0, Team: 100, CanPass: true,
		HalloweenWispSeason: season,
	}
	s.NextEntity++
	s.Monsters = append(append([]protocol.DungeonMonster(nil), s.Monsters...), wisp)
	s.Visited[s.Room.Map] = s.Monsters
}

// eventSpawnSourceIndex picks a safe NOTI 29 SourceIndex for injected event actors.
// When the room defines [event monster position] triples and at least one source [monster]
// row exists, SourceIndex >= 10000 routes through the native event-monster spawner (0x143b63fd0)
// so actors spawn at playable coordinates inside the room rather than behind a wall (e.g.
// Map 91461's off-screen monster #0 at SpawnX = -204). Otherwise it falls back to an on-screen
// source [monster] anchor to avoid div-by-zero in 0x143b64192.
func eventSpawnSourceIndex(s *dungeon.Session, offset uint32) (uint32, bool) {
	if s == nil {
		return 0, false
	}
	sourceMonsterCount := 0
	for _, m := range s.Monsters {
		if !m.CampfireEmber && m.HalloweenWispSeason == "" && m.Rank <= 3 && m.SourceIndex < 10000 {
			sourceMonsterCount++
		}
	}
	if sourceMonsterCount == 0 {
		return 0, false
	}
	if s.EventMonsterPosCount > 0 {
		return 10000 + offset, true
	}
	limit := uint32(sourceMonsterCount)
	predicates := []func(protocol.DungeonMonster) bool{
		func(m protocol.DungeonMonster) bool {
			return !m.NonCombat && m.Rank == 0 && m.Team == 100 && m.SpawnX >= 0 && m.SourceIndex < limit
		},
		func(m protocol.DungeonMonster) bool {
			return m.Rank <= 3 && m.SpawnX >= 0 && m.SourceIndex < limit
		},
		func(m protocol.DungeonMonster) bool {
			return !m.NonCombat && m.Rank == 0 && m.Team == 100 && m.SourceIndex < limit
		},
		func(m protocol.DungeonMonster) bool {
			return m.Rank <= 3 && m.SourceIndex < limit
		},
	}
	for _, match := range predicates {
		for _, m := range s.Monsters {
			if match(m) {
				return m.SourceIndex, true
			}
		}
	}
	return 0, false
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

func campfireEmberInRoom(s *dungeon.Session, entity uint16) bool {
	if s == nil || !s.Loaded {
		return false
	}
	for _, m := range s.Monsters {
		if m.Entity == entity && m.CampfireEmber && m.Template == campfireEmberTemplate {
			return true
		}
	}
	return false
}

// addCampfireEmber spawns one Event 157 EventObject ("余火", monster 500000292)
// in the first eligible room of a normal fatigue-consuming dungeon run (up to
// CampfireDailyGoal = 5 encounters/day), credits the account's daily counter,
// and returns the updated NOTI 1334 packet so the HUD flame orb counts down
// from 5/5 to 0/5 (0x141C02990 -> 0x141C055A0) and activates the appear glow.
func (w *worldSession) addCampfireEmber(s *dungeon.Session, now time.Time) []outboundPacket {
	if s == nil || s.CampfireSpawned || s.Room.Boss || len(s.Room.LayeredMaps) != 0 || s.EnemyAICount != 0 ||
		len(s.Monsters) >= 255 || s.NextEntity == 0 || s.NextEntity >= 65534 {
		return nil
	}
	season, day, ok := w.halloweenDailySeason(now)
	if !ok {
		return nil
	}
	d := s.Definition
	if isHalloweenForest(d.ID) || isSpacetimeRoute(d.ID) || d.Tutorial || d.NoFatigue || d.IsLostLand() || d.DungeonType != "" {
		return nil
	}
	status, err := w.characters.Store.HalloweenDailyProgress(w.account, season, day)
	if err != nil || status.Embers >= storage.CampfireDailyGoal {
		return nil
	}
	for _, m := range s.Monsters {
		if m.CampfireEmber || m.Template == campfireEmberTemplate {
			return nil
		}
	}
	offset := uint32(0)
	for _, m := range s.Monsters {
		if m.SourceIndex == 10000 {
			offset = 1
			break
		}
	}
	sourceIndex, ok := eventSpawnSourceIndex(s, offset)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, applied, err := w.characters.Store.CreditCampfireEmber(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, day, s.RunID)
	if err != nil || !applied {
		return nil
	}
	ember := protocol.DungeonMonster{
		Entity:        s.NextEntity,
		SourceIndex:   sourceIndex,
		Level:         w.level,
		Template:      campfireEmberTemplate,
		Rank:          0,
		Team:          0, // friendly fixture; Action/Proc.act switches to team 20 on frame 0
		NonCombat:     true,
		CanPass:       true, // event/eventobject.evt [can pass monster] 1 -> NOTI 29 byte 24 = 1
		CampfireEmber: true,
	}
	s.NextEntity++
	s.Monsters = append(append([]protocol.DungeonMonster(nil), s.Monsters...), ember)
	s.CampfireSpawned = true
	if s.Visited != nil {
		s.Visited[s.Room.Map] = s.Monsters
	}
	pkt := halloweenDailyPacketWithAppear(st, true)
	w.halloweenLastProgress = season + "/" + day + "/" + string(pkt.Payload)
	return []outboundPacket{pkt}
}

func (w *worldSession) finishCampfireEmberDeath(entity uint16) ([]outboundPacket, error) {
	s := w.activeDungeon
	out := []outboundPacket{{"monster_death_ack", 1, 39, []byte{1}}}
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

func halloweenDailyPacket(st storage.HalloweenDailyState) outboundPacket {
	return halloweenDailyPacketWithAppear(st, false)
}

func halloweenDailyPacketWithAppear(st storage.HalloweenDailyState, appear bool) outboundPacket {
	primary := byte(min(st.Embers, storage.CampfireDailyGoal))
	secondary := byte(0)
	if appear {
		secondary = 1
	}
	return outboundPacket{"halloween_daily_progress", 0, protocol.NotiNPCReturnItemStatus,
		protocol.NPCReturnItemStatus(primary, secondary, st.Wisps, st.Claimed)}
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
		return []outboundPacket{{"halloween_daily_claim_refused", 1, cmd, protocol.EventCommandRefused(cmd, code, protocol.EventNPCReturnItem)}}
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
