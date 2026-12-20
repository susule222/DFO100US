package quest

import (
	"context"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"fmt"
)

func (s *Service) MapClear(ctx context.Context, role storage.Character, run *dungeon.Session, source string) ([]protocol.ActiveQuest, error) {
	if run == nil || !run.Completed() || source != s.Catalog.Source.Checksum {
		return nil, fmt.Errorf("map clear requires confirmed owned source dungeon completion")
	}
	// A room transition requires the previous room to be cleared, so by the
	// time a run completes every room it entered is cleared. A source
	// objective naming any of those maps is satisfied; settling only the final
	// boss room silently stalls objectives set on an earlier room of the run.
	x := s.Index()
	var dungeonIDs []uint16
	dungeonIDs = append(dungeonIDs, x.ByDungeon[run.Definition.ID]...)
	dungeonIDs = append(dungeonIDs, x.ByAnyDungeon...)
	if len(dungeonIDs) > 0 {
		seen := make(map[uint16]bool, len(dungeonIDs))
		var eligible []uint16
		for _, id := range dungeonIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			d := s.Catalog.Quests[uint32(id)]
			matched := false
			switch d.Kind {
			case "[clear dungeon index]", "[clear elvenmere dungeon]":
				matched = true
			case "[clear a dungeon]":
				for i := 0; i+1 < len(d.ObjectiveCells); i += 2 {
					if uint32(d.ObjectiveCells[i].Value) == run.Definition.ID && meetsQuestDifficulty(run, d.ObjectiveCells[i+1].Value) {
						matched = true
						break
					}
				}
			default:
				if len(d.ObjectiveCells) >= 2 {
					minDiff := d.ObjectiveCells[1].Value
					if d.Kind == "[condition under clear]" && len(d.ObjectiveCells) == 2 && minDiff > 5 {
						minDiff = -1
					}
					if meetsQuestDifficulty(run, minDiff) {
						matched = true
					}
				}
			}
			if matched {
				eligible = append(eligible, id)
			}
		}
		if len(eligible) > 0 {
			if _, err := s.Store.RecordQuestDungeonClear(ctx, role.AccountID, role.ID, run.RunID, run.Definition.ID, source, ClearDungeon, eligible); err != nil {
				return nil, err
			}
		}
	}
	// [hunt enemy] quests often target destructible/passive scene objects (type 3)
	// or multi-monster groups inside a specific dungeon; clearing that dungeon at
	// the required difficulty settles the matching dungeon's slots cleanly
	// without prematurely clearing slots bound to other dungeons (e.g. Q2942).
	if enemies := x.ByEnemyDungeon[run.Definition.ID]; len(enemies) > 0 {
		for _, id := range enemies {
			d := s.Catalog.Quests[uint32(id)]
			c := d.ObjectiveCells
			var slotMask uint8
			for slot, i := 0, 0; i+4 < len(c) && slot < storage.QuestTriggerMaxSlots; slot, i = slot+1, i+5 {
				if uint32(c[i].Value) == run.Definition.ID && meetsQuestDifficulty(run, c[i+1].Value) {
					slotMask |= uint8(1 << uint(slot))
				}
			}
			if slotMask != 0 {
				targets := ObjectiveSlotTargets(d)
				initial, _ := storage.PackQuestTriggerSlots(targets)
				if _, err := s.Store.ClearQuestObjectiveSlots(ctx, role.AccountID, role.ID, id, source, HuntEnemy, slotMask, targets, initial); err != nil {
					return nil, err
				}
			}
		}
	}
	// [hunt monster] quests bound to a dungeon boss (e.g. Halidom weapon letters
	// with [-1, -1, bossID, N] + [dungeon info], or boss-scale scenario swaps)
	// cannot match by monster template when Scenario Mode replaces the room/boss
	// or clears via passive object. Fall back to 1 credit per run clear only when
	// targetMob was not already killed directly in this run.
	if huntDuns := x.ByMonsterDungeon[run.Definition.ID]; len(huntDuns) > 0 {
		var matching []uint16
		for _, id := range huntDuns {
			d := s.Catalog.Quests[uint32(id)]
			c := d.ObjectiveCells
			if len(c) < 4 {
				continue
			}
			minDiff := c[1].Value
			targetMob := c[2].Value
			if !meetsQuestDifficulty(run, minDiff) {
				continue
			}
			if targetMob > 0 && run.HasKilledTemplate(uint32(targetMob)) {
				continue
			}
			if c[0].Value > 0 && uint32(c[0].Value) == run.Definition.ID && run.Maze.Quest == 0 {
				continue
			}
			matching = append(matching, id)
		}
		if len(matching) > 0 {
			if _, err := s.Store.RecordQuestHuntDungeonClear(ctx, role.AccountID, role.ID, run.RunID, run.Definition.ID, source, HuntMonster, matching); err != nil {
				return nil, err
			}
		}
	}
	for _, mapID := range run.ClearedMaps() {
		var eligible []uint16
		for _, id := range x.ByClearMap[mapID] {
			c := s.Catalog.Quests[uint32(id)].ObjectiveCells
			if len(c) == 2 && !meetsQuestDifficulty(run, c[1].Value) {
				continue
			}
			eligible = append(eligible, id)
		}
		if _, err := s.Store.RecordQuestMapClear(ctx, role.AccountID, role.ID,
			run.RunID, mapID, source, SingleClearMap, eligible); err != nil {
			return nil, err
		}
	}
	if _, err := s.RefreshLedger(ctx, role); err != nil {
		return nil, err
	}
	return s.Active(ctx, role)
}

// SettleClearedRoomMaps records [clear map] objectives for rooms already cleared
// mid-run (before the boss room completes), returning refreshed active quests
// only when at least one map clear was newly recorded.
func (s *Service) SettleClearedRoomMaps(ctx context.Context, role storage.Character, run *dungeon.Session, source string) ([]protocol.ActiveQuest, bool, error) {
	if run == nil || source != s.Catalog.Source.Checksum {
		return nil, false, fmt.Errorf("room clear requires owned source dungeon session")
	}
	x := s.Index()
	changed := false
	for _, mapID := range run.ClearedRoomMaps() {
		var eligible []uint16
		for _, id := range x.ByClearMap[mapID] {
			c := s.Catalog.Quests[uint32(id)].ObjectiveCells
			if len(c) == 2 && !meetsQuestDifficulty(run, c[1].Value) {
				continue
			}
			eligible = append(eligible, id)
		}
		if len(eligible) == 0 {
			continue
		}
		recorded, err := s.Store.RecordQuestMapClear(ctx, role.AccountID, role.ID,
			run.RunID, mapID, source, SingleClearMap, eligible)
		if err != nil {
			return nil, false, err
		}
		if recorded {
			changed = true
		}
	}
	if !changed {
		return nil, false, nil
	}
	if _, err := s.RefreshLedger(ctx, role); err != nil {
		return nil, false, err
	}
	active, err := s.Active(ctx, role)
	return active, true, err
}
