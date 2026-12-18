package quest

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func huntEnemySlotTargets(c []pvf.Token) ([]uint32, bool) {
	if len(c) < 5 || len(c)%5 != 0 || len(c)/5 > storage.QuestTriggerMaxSlots {
		return nil, false
	}
	targets := make([]uint32, 0, len(c)/5)
	for i := 0; i < len(c); i += 5 {
		if c[i].Type != 0 || (c[i].Value <= 0 && c[i].Value != -1) ||
			c[i+1].Type != 0 || c[i+1].Value < -1 || c[i+1].Value > 5 ||
			c[i+2].Type != 0 || c[i+2].Value <= 0 ||
			c[i+3].Type != 0 || c[i+3].Value < 1 || c[i+3].Value > 3 ||
			c[i+4].Type != 0 || c[i+4].Value <= 0 || uint32(c[i+4].Value) > storage.QuestTriggerSlotMask {
			return nil, false
		}
		targets = append(targets, uint32(c[i+4].Value))
	}
	return targets, len(targets) > 0
}

func huntMonster4SlotTargets(c []pvf.Token) ([]uint32, bool) {
	if len(c) < 4 || len(c)%4 != 0 || len(c)/4 > storage.QuestTriggerMaxSlots {
		return nil, false
	}
	targets := make([]uint32, 0, len(c)/4)
	for i := 0; i < len(c); i += 4 {
		if c[i].Type != 0 || (c[i].Value <= 0 && c[i].Value != -1) ||
			c[i+1].Type != 0 || c[i+1].Value < -1 || c[i+1].Value > 5 ||
			c[i+2].Type != 0 || c[i+2].Value == 0 ||
			c[i+3].Type != 0 || c[i+3].Value <= 0 || uint32(c[i+3].Value) > storage.QuestTriggerSlotMask {
			return nil, false
		}
		targets = append(targets, uint32(c[i+3].Value))
	}
	return targets, len(targets) > 0
}

func huntMonster5SlotTargets(c []pvf.Token) ([]uint32, bool) {
	if len(c) < 5 || len(c)%5 != 0 || len(c)/5 > storage.QuestTriggerMaxSlots {
		return nil, false
	}
	targets := make([]uint32, 0, len(c)/5)
	for i := 0; i < len(c); i += 5 {
		if c[i].Type != 0 || (c[i].Value != -4 && c[i].Value != -2) ||
			c[i+4].Type != 0 || c[i+4].Value <= 0 || uint32(c[i+4].Value) > storage.QuestTriggerSlotMask {
			return nil, false
		}
		targets = append(targets, uint32(c[i+4].Value))
	}
	return targets, len(targets) > 0
}

// ObjectiveSlotTargets returns the per-slot target counts for multi-slot hunt
// quests ([hunt enemy] and [hunt monster]) that use the client's 9-bit packed
// CTriggerInfo layout. Returns nil for non-hunt quests or Mirkwood Q3157.
func ObjectiveSlotTargets(d catalog.QuestDefinition) []uint32 {
	if len(d.Pending) != 0 {
		return nil
	}
	switch d.Kind {
	case "[hunt enemy]":
		if d.ID == 3157 && d.Script.SHA256 == "bb60af65355bcfdbb69c094ceca59e11f8f503e45d81f63278564b2189862bd1" {
			return nil
		}
		if targets, ok := huntEnemySlotTargets(d.ObjectiveCells); ok {
			return targets
		}
	case "[hunt monster]":
		if targets, ok := huntMonster4SlotTargets(d.ObjectiveCells); ok {
			return targets
		}
		if targets, ok := huntMonster5SlotTargets(d.ObjectiveCells); ok {
			return targets
		}
	}
	return nil
}

func addSlotCredit(credits *[]storage.QuestKillCredit, id uint16, slot int, d catalog.QuestDefinition) {
	if slot < 0 || slot >= storage.QuestTriggerMaxSlots {
		return
	}
	bit := uint8(1 << uint(slot))
	for i := range *credits {
		if (*credits)[i].ID == id {
			(*credits)[i].SlotMask |= bit
			return
		}
	}
	targets := ObjectiveSlotTargets(d)
	initial, _ := storage.PackQuestTriggerSlots(targets)
	*credits = append(*credits, storage.QuestKillCredit{
		ID:       id,
		SlotMask: bit,
		Targets:  targets,
		Initial:  initial,
	})
}

func meetsQuestDifficulty(run *dungeon.Session, minDiff int32) bool {
	if run == nil {
		return false
	}
	if int32(run.Difficulty) >= minDiff {
		return true
	}
	return minDiff > 0 && run.Definition.SingleDifficulty()
}

func (s *Service) MonsterKilled(ctx context.Context, role storage.Character, run *dungeon.Session, entity uint16) (bool, error) {
	if run == nil || !run.Loaded || !run.Dead[entity] {
		return false, nil
	}
	x := s.Index()
	unowned := run.Unowned[entity]
	var monsterCredits []storage.QuestKillCredit
	var enemyCredits []storage.QuestKillCredit
	for _, m := range run.Monsters {
		if m.Entity != entity {
			continue
		}
		// Exact-template [hunt monster] / [hunt enemy] quests (e.g. Q3470
		// targeting [dummy] [boss] 75100 in map 70349) must credit even when
		// the target is a scenario dummy or script-destroyed (Unowned).
		for _, id := range x.ByMonster[m.Template] {
			d := s.Catalog.Quests[uint32(id)]
			c := d.ObjectiveCells
			for slot, i := 0, 0; i+3 < len(c); slot, i = slot+1, i+4 {
				if (c[i].Value == -1 || uint32(c[i].Value) == run.Definition.ID) && meetsQuestDifficulty(run, c[i+1].Value) && uint32(c[i+2].Value) == m.Template {
					addSlotCredit(&monsterCredits, id, slot, d)
				}
			}
		}
		for _, id := range x.ByEnemyMonster[m.Template] {
			d := s.Catalog.Quests[uint32(id)]
			c := d.ObjectiveCells
			for slot, i := 0, 0; i+4 < len(c); slot, i = slot+1, i+5 {
				if (c[i].Value == -1 || uint32(c[i].Value) == run.Definition.ID) && meetsQuestDifficulty(run, c[i+1].Value) && uint32(c[i+2].Value) == m.Template {
					addSlotCredit(&enemyCredits, id, slot, d)
				}
			}
		}
		// Wildcard kill objectives still require a player-killed combat monster.
		if !m.NonCombat && !unowned {
			for _, id := range x.ByWildcardDungeon[run.Definition.ID] {
				d := s.Catalog.Quests[uint32(id)]
				c := d.ObjectiveCells
				for slot, i := 0, 0; i+3 < len(c); slot, i = slot+1, i+4 {
					if (c[i].Value == -1 || uint32(c[i].Value) == run.Definition.ID) && meetsQuestDifficulty(run, c[i+1].Value) && c[i+2].Value < 0 {
						addSlotCredit(&monsterCredits, id, slot, d)
					}
				}
			}
			for _, id := range x.ByAnyMonster {
				d := s.Catalog.Quests[uint32(id)]
				c := d.ObjectiveCells
				for slot, i := 0, 0; i+4 < len(c); slot, i = slot+1, i+5 {
					// targetClass -3 requires a boss monster (Rank == 3 or AI Boss Rank == 8);
					// -1 / other values accept any combat monster kill.
					if c[i+3].Value == -3 && !protocol.IsBossRank(m.Rank) {
						continue
					}
					addSlotCredit(&monsterCredits, id, slot, d)
				}
			}
		}
		break
	}
	changed := false
	if len(monsterCredits) > 0 {
		ok, err := s.Store.CreditQuestSlotKills(ctx, role.AccountID, role.ID, run.RunID, run.Room.Map, entity, s.Catalog.Source.Checksum, HuntMonster, monsterCredits)
		if err != nil {
			return false, err
		}
		changed = changed || ok
	}
	if len(enemyCredits) > 0 {
		ok, err := s.Store.CreditQuestSlotKills(ctx, role.AccountID, role.ID, run.RunID, run.Room.Map, entity, s.Catalog.Source.Checksum, HuntEnemy, enemyCredits)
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
	credits := s.passiveObjectQuestCredits(run, template)
	if len(credits) == 0 {
		return false, nil
	}
	return s.Store.CreditQuestSlotKills(ctx, role.AccountID, role.ID, run.RunID, run.Room.Map, seq, s.Catalog.Source.Checksum, HuntEnemy, credits)
}

// HasPassiveObjectTarget reports whether template is a source [hunt enemy]
// passive-object objective (type 3) for the current dungeon run.
func (s *Service) HasPassiveObjectTarget(run *dungeon.Session, template uint32) bool {
	return run != nil && template != 0 && len(s.passiveObjectQuestCredits(run, template)) > 0
}

func (s *Service) passiveObjectQuestCredits(run *dungeon.Session, template uint32) []storage.QuestKillCredit {
	x := s.Index()
	var credits []storage.QuestKillCredit
	for _, id := range x.ByEnemyMonster[template] {
		d := s.Catalog.Quests[uint32(id)]
		c := d.ObjectiveCells
		for slot, i := 0, 0; i+4 < len(c); slot, i = slot+1, i+5 {
			if (c[i].Value == -1 || uint32(c[i].Value) == run.Definition.ID) && meetsQuestDifficulty(run, c[i+1].Value) && uint32(c[i+2].Value) == template && c[i+3].Value == 3 {
				addSlotCredit(&credits, id, slot, d)
			}
		}
	}
	return credits
}
