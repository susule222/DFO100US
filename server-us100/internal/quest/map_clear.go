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
					if uint32(d.ObjectiveCells[i].Value) == run.Definition.ID && int32(run.Difficulty) >= d.ObjectiveCells[i+1].Value {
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
					if int32(run.Difficulty) >= minDiff {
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
	// the required difficulty settles any remaining progress cleanly.
	if enemies := x.ByEnemyDungeon[run.Definition.ID]; len(enemies) > 0 {
		for _, id := range enemies {
			c := s.Catalog.Quests[uint32(id)].ObjectiveCells
			matched := false
			for i := 0; i < len(c); i += 5 {
				if uint32(c[i].Value) == run.Definition.ID && int32(run.Difficulty) >= c[i+1].Value {
					matched = true
					break
				}
			}
			if matched {
				if _, err := s.Store.CompleteQuestObjective(ctx, role.AccountID, role.ID, id, source, HuntEnemy); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, mapID := range run.ClearedMaps() {
		var eligible []uint16
		for _, id := range x.ByClearMap[mapID] {
			c := s.Catalog.Quests[uint32(id)].ObjectiveCells
			if len(c) == 2 && int32(run.Difficulty) < c[1].Value {
				continue
			}
			eligible = append(eligible, id)
		}
		if _, err := s.Store.RecordQuestMapClear(ctx, role.AccountID, role.ID,
			run.RunID, mapID, source, SingleClearMap, eligible); err != nil {
			return nil, err
		}
	}
	return s.Active(ctx, role)
}
