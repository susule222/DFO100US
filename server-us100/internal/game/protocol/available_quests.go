package protocol

import (
	"dfolan/internal/game/dnfpb"
	"fmt"
)

// NOTI21 current1452c3100 ->PB1401a1d70. Field2 is the character
// level; field4 is the complete list of quests available to accept. No guessed enum1.
func AvailableQuests(level byte, ids []uint32) ([]byte, error) {
	if level == 0 || len(ids) > 4000 {
		return nil, fmt.Errorf("invalid available quest list")
	}
	seen := make(map[uint32]bool, len(ids))
	for _, id := range ids {
		if id == 0 || id >= 40000 || seen[id] {
			return nil, fmt.Errorf("invalid available quest identity")
		}
		seen[id] = true
	}
	return dnfpb.AcceptableQuestListPB{
		Level:    uint32(level),
		QuestIDs: ids,
	}.MarshalWire(), nil
}
