package quest

import (
	"context"
	"dfolan/internal/dungeon"
	"dfolan/internal/storage"
)

func (s *Service) MonsterKilled(ctx context.Context, role storage.Character, run *dungeon.Session, entity uint16) (bool, error) {
	if run == nil || !run.Loaded || !run.Dead[entity] {
		return false, nil
	}
	x := s.Index()
	unowned := run.Unowned[entity]
	var monsterIDs []uint16
	var enemyIDs []uint16
	for _, m := range run.Monsters {
		if m.Entity != entity {
			continue
		}
		// Exact-template [hunt monster] / [hunt enemy] quests (e.g. Q3470
		// targeting [dummy] [boss] 75100 in map 70349) must credit even when
		// the target is a scenario dummy or script-destroyed (Unowned).
		for _, id := range x.ByMonster[m.Template] {
			c := s.Catalog.Quests[uint32(id)].ObjectiveCells
			for i := 0; i < len(c); i += 4 {
				if uint32(c[i].Value) == run.Definition.ID && int32(run.Difficulty) >= c[i+1].Value && uint32(c[i+2].Value) == m.Template {
					monsterIDs = appendUniqueU16(monsterIDs, id)
					break
				}
			}
		}
		for _, id := range x.ByEnemyMonster[m.Template] {
			c := s.Catalog.Quests[uint32(id)].ObjectiveCells
			for i := 0; i < len(c); i += 5 {
				if (c[i].Value == -1 || uint32(c[i].Value) == run.Definition.ID) && int32(run.Difficulty) >= c[i+1].Value && uint32(c[i+2].Value) == m.Template {
					enemyIDs = appendUniqueU16(enemyIDs, id)
					break
				}
			}
		}
		// Wildcard kill objectives still require a player-killed combat monster.
		if !m.NonCombat && !unowned {
			for _, id := range x.ByWildcardDungeon[run.Definition.ID] {
				c := s.Catalog.Quests[uint32(id)].ObjectiveCells
				for i := 0; i+3 < len(c); i += 4 {
					if (c[i].Value == -1 || uint32(c[i].Value) == run.Definition.ID) && int32(run.Difficulty) >= c[i+1].Value && c[i+2].Value < 0 {
						monsterIDs = appendUniqueU16(monsterIDs, id)
						break
					}
				}
			}
			for _, id := range x.ByAnyMonster {
				monsterIDs = appendUniqueU16(monsterIDs, id)
			}
		}
		break
	}
	changed := false
	if len(monsterIDs) > 0 {
		ok, err := s.Store.CreditQuestKill(ctx, role.AccountID, role.ID, run.RunID, run.Room.Map, entity, s.Catalog.Source.Checksum, HuntMonster, monsterIDs)
		if err != nil {
			return false, err
		}
		changed = changed || ok
	}
	if len(enemyIDs) > 0 {
		ok, err := s.Store.CreditQuestKill(ctx, role.AccountID, role.ID, run.RunID, run.Room.Map, entity, s.Catalog.Source.Checksum, HuntEnemy, enemyIDs)
		if err != nil {
			return false, err
		}
		changed = changed || ok
	}
	return changed, nil
}

// PassiveObjectDestroyed credits active [hunt enemy] quests whose objective
// targets a destructible passive object (target type 3, e.g. 80458 in Q3205,
// 80456 in Q3210, 80454 in Q3446, 8824 in Q3519).
func (s *Service) PassiveObjectDestroyed(ctx context.Context, role storage.Character, run *dungeon.Session, template uint32, seq uint16) (bool, error) {
	if run == nil || !run.Loaded || template == 0 {
		return false, nil
	}
	enemyIDs := s.passiveObjectQuestIDs(run, template)
	if len(enemyIDs) == 0 {
		return false, nil
	}
	return s.Store.CreditQuestKill(ctx, role.AccountID, role.ID, run.RunID, run.Room.Map, seq, s.Catalog.Source.Checksum, HuntEnemy, enemyIDs)
}

// HasPassiveObjectTarget reports whether template is a source [hunt enemy]
// passive-object objective (type 3) for the current dungeon run.
func (s *Service) HasPassiveObjectTarget(run *dungeon.Session, template uint32) bool {
	return run != nil && template != 0 && len(s.passiveObjectQuestIDs(run, template)) > 0
}

func (s *Service) passiveObjectQuestIDs(run *dungeon.Session, template uint32) []uint16 {
	x := s.Index()
	var enemyIDs []uint16
	for _, id := range x.ByEnemyMonster[template] {
		c := s.Catalog.Quests[uint32(id)].ObjectiveCells
		for i := 0; i+4 < len(c); i += 5 {
			if (c[i].Value == -1 || uint32(c[i].Value) == run.Definition.ID) && int32(run.Difficulty) >= c[i+1].Value && uint32(c[i+2].Value) == template && c[i+3].Value == 3 {
				enemyIDs = appendUniqueU16(enemyIDs, id)
				break
			}
		}
	}
	return enemyIDs
}
