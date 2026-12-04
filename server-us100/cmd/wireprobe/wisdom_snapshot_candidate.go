package main

import (
	"fmt"
	"math"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
)

// projectWisdomKnownSnapshotFields is the verified subset of NOTI1902.
// It requires an existing exact native frame and preserves unresolved words;
// it is not a complete initializer and is deliberately not dispatched.
// The original consumer skips empty (zero) rows, so this frame isn't a
// substitute for action replies that actively clear rows in an open panel.
func projectWisdomKnownSnapshotFields(base []byte, rules catalog.LegacyWisdomRules, st events.WisdomState, now time.Time) ([127]byte, error) {
	p, err := protocol.DecodeWisdomSimulatorSnapshot(base)
	if err != nil {
		return [127]byte{}, err
	}
	capacity, err := st.Capacity(rules)
	if err != nil || len(rules.Items) != 170 || len(rules.Economy.Potions) != 4 || now.Unix() <= 0 || st.Slivers > math.MaxInt32 {
		return [127]byte{}, fmt.Errorf("invalid source for Wisdom snapshot projection")
	}
	var itemTypes [171]string
	for _, item := range rules.Items {
		if item.ID == 0 || int(item.ID) >= len(itemTypes) || item.Slot == "" || itemTypes[item.ID] != "" {
			return [127]byte{}, fmt.Errorf("invalid Wisdom snapshot item catalogue")
		}
		itemTypes[item.ID] = item.Slot
	}
	for i, item := range st.Inventory {
		if item != 0 && (int(item) >= len(itemTypes) || itemTypes[item] == "" || i >= capacity) {
			return [127]byte{}, fmt.Errorf("unknown or out-of-bounds Wisdom inventory entry")
		}
		p.InventorySlots[i] = byte(item)
	}
	equipped := 0
	for i := range p.PresetSlots {
		slot, _ := events.WisdomNativeEquippedSlot(uint32(i))
		id, exists := st.Equipment[slot]
		if exists {
			if id == 0 || int(id) >= len(itemTypes) || itemTypes[id] != slot {
				return [127]byte{}, fmt.Errorf("invalid Wisdom equipped item")
			}
			equipped++
		}
		p.PresetSlots[i] = byte(id)
	}
	if len(st.Equipment) != equipped {
		return [127]byte{}, fmt.Errorf("unknown Wisdom equipment slot")
	}
	p.Header0 = st.Slivers // ACK6 potion purchase and ACK7 upgrade purchase update the same setter.
	aux := wisdomGoals(rules, st)
	p.FourFlags, p.FlagValues = aux.Flags, aux.Values // 0x14151775E / 0x141517792
	p.Tail = st.Channel                               // same setter as the channel button ACK5
	if st.Channel >= uint32(len(rules.Channels)) {
		return [127]byte{}, fmt.Errorf("invalid Wisdom channel")
	}
	for i := range 4 {
		level, limit := st.UpgradeLevels[i], len(rules.Economy.Upgrades[i].Value)
		if int(level) > limit || limit == 0 {
			return [127]byte{}, fmt.Errorf("invalid Wisdom upgrade level")
		}
		p.OtherValues[i] = uint32(level)
		var seconds int64
		if st.PotionUntil[i] > now.Unix() {
			seconds = st.PotionUntil[i] - now.Unix()
		}
		if seconds > int64(rules.Economy.Potions[i].DurationSeconds) || seconds > math.MaxInt32/1000 {
			return [127]byte{}, fmt.Errorf("invalid Wisdom potion duration")
		}
		p.TimerValues[i] = uint32(seconds)
	}
	return p.Encode(), nil
}

func wisdomGoals(rules catalog.LegacyWisdomRules, st events.WisdomState) (aux protocol.WisdomSimulatorAux) {
	aux.Values = st.GoalProgress(rules)
	for i, checked := range st.Claimed {
		if checked {
			aux.Flags |= 1 << i
		}
	}
	return
}
