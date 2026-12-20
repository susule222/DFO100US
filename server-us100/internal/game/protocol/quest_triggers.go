package protocol

import "fmt"

// NotiQuestTriggerUpdate (0x231, handler 0x1434ec6a0) clears and updates the
// client's active quest triggers and triggers automatic CMD 34 submission for
// any ready (progress == 0) non-final child of a sequential sub-quest parent
// ([quest clear] [sub type] 2).
const NotiQuestTriggerUpdate uint16 = 561

// NOTI291 clears/restores accepted quest triggers. Native1452de670 reads
// u16 count + (u16 quest,u32 remaining), then two optional u32 counts.
// This refresh does not complete or reward quests; zero means ready to submit.
func QuestTriggers(active []ActiveQuest) ([]byte, error) {
	if len(active) > 4096 {
		return nil, fmt.Errorf("too many active quest triggers")
	}
	p := add16(nil, uint16(len(active)))
	seen := map[uint16]bool{}
	for _, q := range active {
		if q.ID == 0 || q.ID == 65535 || seen[q.ID] {
			return nil, fmt.Errorf("invalid or duplicate quest trigger")
		}
		seen[q.ID] = true
		p = add32(add16(p, q.ID), q.Progress)
	}
	return add32(add32(p, 0), 0), nil
}

// QuestTriggerUpdate encodes NOTI 561 (0x231): u32 count1, count1 * [u16 id, u32 progress], u32 count2(0).
func QuestTriggerUpdate(active []ActiveQuest) ([]byte, error) {
	if len(active) > 4096 {
		return nil, fmt.Errorf("too many active quest triggers")
	}
	p := add32(nil, uint32(len(active)))
	seen := map[uint16]bool{}
	for _, q := range active {
		if q.ID == 0 || q.ID == 65535 || seen[q.ID] {
			return nil, fmt.Errorf("invalid or duplicate quest trigger")
		}
		seen[q.ID] = true
		p = add32(add16(p, q.ID), q.Progress)
	}
	return add32(p, 0), nil
}
