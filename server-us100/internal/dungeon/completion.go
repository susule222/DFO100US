package dungeon

import (
	"dfolan/internal/game/protocol"
	"fmt"
)

func (s *Session) isLoadedBossRoom() bool {
	return s != nil && s.Loaded && s.Room.Boss && [2]byte{s.Room.X, s.Room.Y} == s.Maze.Boss && !s.Definition.MovableEvenBossDie && !s.Definition.IsLostLand()
}

func (s *Session) bossMonsterCount() int {
	n := 0
	for _, m := range s.Monsters {
		if protocol.IsBossRank(m.Rank) {
			n++
		}
	}
	return n
}

func (s *Session) hasEnemyBoss() bool {
	for _, m := range s.Monsters {
		if protocol.IsBossRank(m.Rank) && m.Team != 0 {
			return true
		}
	}
	return false
}

func (s *Session) hasCombatEnemyBoss() bool {
	for _, m := range s.Monsters {
		if protocol.IsBossRank(m.Rank) && !m.NonCombat && m.Team != 0 {
			return true
		}
	}
	return false
}

func (s *Session) hasEnemyAIBoss() bool {
	for _, m := range s.Monsters {
		if protocol.IsAICharacterRank(m.Rank) && protocol.IsBossRank(m.Rank) && !m.NonCombat && m.Team != 0 {
			return true
		}
	}
	return false
}

func (s *Session) ignoreBossForCompletion(m protocol.DungeonMonster, enemyBoss, combatEnemyBoss, enemyAIBoss bool) bool {
	if enemyBoss && m.Team == 0 {
		return true
	}
	// Off-screen [dummy] [boss] placeholders (e.g. Template 1 Goblin.mob in
	// 1st Awakening 7123 map 53546, or Template 70216 in Q3482 map 91519) never
	// die when the real enemy AI character boss (Rank=8) is defeated.
	// Preserves Lorien 76126 ([displayhuntdummy] 75099) and D17 57970 (63821)
	// which have no enemy AI boss and template != 1.
	if combatEnemyBoss && m.NonCombat && (m.Template == 1 || enemyAIBoss) {
		return true
	}
	return false
}

func (s *Session) hasCombatMonster() bool {
	for _, m := range s.Monsters {
		if !m.NonCombat && !m.SpecialPassiveObject && !IsRidableMonster(m.Template) {
			return true
		}
	}
	return false
}

// BossCheck may precede the target death. Retain its identity and wait for
// the actual room reports; do not manufacture story-dummy or actor deaths.
func (s *Session) BossCheck(r protocol.BossCheckRequest, actor uint16) error {
	if s != nil && s.Definition.Tournament && s.Completed() {
		// Tournament completion settles on final round death (CMD 39); treat any
		// trailing CMD 117 as an idempotent no-op.
		return nil
	}
	if s != nil && s.Loaded && r.Actor == actor && (s.Definition.MovableEvenBossDie || s.Definition.IsLostLand()) {
		// Forgotten Land has regional bosses rather than a single run-ending boss room;
		// killing one does not complete or end the exploration run.
		return nil
	}
	if s == nil || !s.Loaded || r.Actor != actor || !s.Room.Boss || [2]byte{s.Room.X, s.Room.Y} != s.Maze.Boss {
		return fmt.Errorf("boss check requires the owned loaded boss room")
	}
	found := false
	targetNonCombat := false
	for _, m := range s.Monsters {
		if m.Entity == r.Target && protocol.IsBossRank(m.Rank) {
			found = true
			targetNonCombat = m.NonCombat
			break
		}
	}
	if !found && s.bossMonsterCount() == 0 && (s.EnemyAIBossCount > 0 || len(s.Room.LayeredMaps) > 0 || s.Definition.Tournament) {
		// Boss rooms whose boss is an enemy [ai character] ([monster] [boss]) or
		// spawned by a layered [CHANGE MAP] overlay assign the boss entity client-side.
		if s.DynamicBosses == nil {
			s.DynamicBosses = map[uint16]bool{}
		}
		s.DynamicBosses[r.Target] = true
		found = true
	}
	if !found {
		return fmt.Errorf("boss check target is not a source boss in this room")
	}
	if s.completionTarget != 0 && s.completionTarget != r.Target {
		// Multi-boss rooms emit one CMD 117 per defeated real boss while the
		// encounter is still active. Keep the first confirmed boss target without
		// refusing subsequent live combat bosses; once completed or for a dummy
		// target, a conflicting replay is still rejected.
		if !s.completed && !targetNonCombat {
			s.tryComplete()
			return nil
		}
		return fmt.Errorf("conflicting boss completion target")
	}
	s.completionTarget = r.Target
	s.tryComplete()
	return nil
}

// A source boss death clears its own room: the client removes the remaining
// ordinary monsters with the boss and never reports them individually, so a
// completion must not wait for those reports. Every source boss in the room
// still requires its own death report before the run is complete.
func (s *Session) tryComplete() {
	if !s.isLoadedBossRoom() {
		return
	}
	if s.Definition.Tournament && len(s.Monsters) > 0 {
		// Complete immediately once all 4 tournament round opponents (4096..4099)
		// are confirmed dead, without waiting for CMD 117.
		if s.RoomCleared() {
			s.completed = true
		}
		return
	}
	bossCount := s.bossMonsterCount()
	enemyBoss := s.hasEnemyBoss()
	combatEnemyBoss := s.hasCombatEnemyBoss()
	enemyAIBoss := s.hasEnemyAIBoss()
	if s.completionTarget != 0 {
		if !s.Dead[s.completionTarget] {
			return
		}
		// Cinematic display bosses remain in NOTI29 and require their own death
		// report for final completion, even though they do not block ordinary doors.
		// Friendly Team==0 bosses (ally NPCs / dummies) remain alive when enemy bosses exist.
		for _, m := range s.Monsters {
			if s.ignoreBossForCompletion(m, enemyBoss, combatEnemyBoss, enemyAIBoss) {
				continue
			}
			if protocol.IsBossRank(m.Rank) && !s.Dead[m.Entity] {
				return
			}
		}
		s.completed = true
		return
	}
	// Scenario boss rooms whose bosses are all [dummy]/[displayhuntdummy]/team0
	// or killed by a cutscene script (killer=0xFFFF / Unowned) never emit CMD 117
	// because the client only sends BossCheck when an actor kills a real boss.
	// Complete once every enemy-team source boss (or Team==0 boss if no enemy boss exists)
	// in the room has been confirmed dead.
	if bossCount > 0 {
		// 3rd/Neo Awakening room_for_memory2.dgn (100000194) transitions from
		// 100000355 to layered finale 100000442 (Room_For_Memory3.act destroys
		// dummy 107009972); never complete prematurely on layer 0.
		if s.Definition.ID == 100000194 && s.LayerStep < len(s.Room.LayeredMaps) {
			return
		}
		scriptDestroyedDummyBoss := false
		for _, m := range s.Monsters {
			if protocol.IsBossRank(m.Rank) && m.NonCombat && s.Dead[m.Entity] && s.Unowned[m.Entity] {
				scriptDestroyedDummyBoss = true
				break
			}
		}
		for _, m := range s.Monsters {
			if !protocol.IsBossRank(m.Rank) {
				continue
			}
			if s.ignoreBossForCompletion(m, enemyBoss, combatEnemyBoss, enemyAIBoss) {
				continue
			}
			if !s.Dead[m.Entity] {
				return
			}
			if !m.NonCombat && !s.Unowned[m.Entity] && !scriptDestroyedDummyBoss {
				// A player-killed combat boss must still pass through BossCheck (CMD 117)
				// unless the room's end-of-boss cutscene script destroyed a [dummy] [boss]
				// (killer=0xFFFF), in which case the client never emits CMD 117.
				return
			}
		}
		s.completed = true
		return
	}
	// Non-tutorial boss rooms with no [boss] row and no enemy APC / layered boss
	// (e.g. Q3295 map 92066, Q7906 map 655614, D517 map 15351) complete when all
	// combat monsters in the boss room are defeated. Guidance of Wisdom boss rooms
	// embed a [hellparty] pillar whose normal mobs precede the pillar, so they
	// wait for CompleteGuidancePillarBossRoom instead.
	if !s.Definition.Tutorial && s.EnemyAIBossCount == 0 && len(s.Room.LayeredMaps) == 0 && !(s.Definition.IsGuidanceOfWisdom() && s.HasEmbeddedHellPillar()) && s.hasCombatMonster() && s.RoomCleared() {
		s.completed = true
		return
	}
	// Boss rooms whose boss is a script-destroyed enemy [ai character] ([monster] [boss])
	// or layered-map dummy boss (killer=0xFFFF, so no CMD 117 is sent) complete once
	// a dynamic boss death has been confirmed and any source combat mobs are cleared.
	if !s.Definition.Tutorial && (s.EnemyAIBossCount > 0 || len(s.Room.LayeredMaps) > 0 || s.Definition.Tournament) && s.RoomCleared() {
		for entity := range s.DynamicEntities {
			if s.Dead[entity] && s.Unowned[entity] {
				s.completed = true
				return
			}
		}
	}
}

// CompleteGuidancePillarBossRoom completes a Guidance of Wisdom boss room
// (e.g. 100000151 map 100000222) once its embedded [hellparty] sealing pillar
// and terminal fixture have been cleared.
func (s *Session) CompleteGuidancePillarBossRoom() bool {
	if !s.isLoadedBossRoom() || s.Definition.Tutorial || s.completed || !s.Definition.IsGuidanceOfWisdom() || !s.HasEmbeddedHellPillar() {
		return false
	}
	s.completed = true
	return true
}

// CompletePassiveBossRoom completes a non-tutorial boss room that has no bosses,
// no combat monsters, no enemy AI bosses, and no layered maps (e.g. Q3205 map 53493,
// Q3210 map 53508, Q3446 map 53627) once its target passive object is destroyed.
func (s *Session) CompletePassiveBossRoom() bool {
	if !s.isLoadedBossRoom() || s.Definition.Tutorial || s.completed || s.completionTarget != 0 {
		return false
	}
	if s.bossMonsterCount() > 0 || s.EnemyAIBossCount > 0 || len(s.Room.LayeredMaps) > 0 || s.hasCombatMonster() {
		return false
	}
	s.completed = true
	return true
}

// CompleteDestroyObjectCondition completes a non-tutorial dungeon whose source
// [maze info] defines [clear condition] [destroy object] targets once every
// required passive object template has reached its destroy count (e.g. D7156
// Q3447 map 70185 object 69292, sealforest Q3449 layered map 70350 object
// 69292, D26 Q3214 map 53536 object 80459).
func (s *Session) CompleteDestroyObjectCondition() bool {
	if s == nil || !s.Loaded || s.Definition.Tutorial || s.completed || s.Definition.IsLostLand() || len(s.Maze.ClearDestroyObjects) == 0 {
		return false
	}
	hasValidReq := false
	for _, req := range s.Maze.ClearDestroyObjects {
		if req.Template == 0 || req.Count <= 0 {
			continue
		}
		hasValidReq = true
		if s.DestroyedPassiveObjects[req.Template] < req.Count {
			return false
		}
	}
	if !hasValidReq {
		return false
	}
	s.completed = true
	return true
}

func (s *Session) Completed() bool { return s != nil && s.completed }

// CompleteScriptedTerminal ends a source-checked boss room whose native ACT
// destroys a fixed fixture rather than a rank-3 boss. Only the server's
// resolved event definition supplies both template IDs.
func (s *Session) CompleteScriptedTerminal(fixture, sourceObject uint32) bool {
	if fixture == 0 || sourceObject == 0 || !s.isLoadedBossRoom() || s.Definition.Tutorial || s.completionTarget != 0 ||
		s.bossMonsterCount() != 0 || s.EnemyAIBossCount != 0 || !s.HasPassiveObject(sourceObject) || !s.RoomCleared() {
		return false
	}
	found := false
	for _, m := range s.Monsters {
		if m.Template != fixture {
			continue
		}
		if found || !s.Dead[m.Entity] {
			return false
		}
		found = true
	}
	if found {
		s.completed = true
	}
	return found
}
func (s *Session) CompletionTarget() uint16 {
	if !s.Completed() {
		return 0
	}
	return s.completionTarget
}
