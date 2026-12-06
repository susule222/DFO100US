package inventory

import (
	"dfolan/internal/game/protocol"
	"encoding/json"
	"sort"
)

// Cumulative EXP required to enter each level in v2.24. The native setter
// at 143e4a990 indexes 14aba0580 by (level - 2); add a zero for level 1.
var creatureLevelEXP = [...]uint32{
	0, 2, 5, 9, 15, 23, 33, 44, 57, 71,
	88, 106, 126, 148, 171, 196, 223, 252, 283, 315,
	350, 388, 429, 472, 517, 565, 615, 668, 725, 785,
	849, 918, 993, 1073, 1158, 1245, 1335, 1430, 1532, 1642,
	1759, 1879, 2011, 2151, 2301, 2464, 2639, 2829, 3049, 3294,
}

// Stock pets use 1..50 unless their species script says otherwise.
// The exceptional templates below are the join of list/equipment.lst
// ([creature species]) and list/creature.lst ([start level], [max level]).
func creatureLevelRange(template uint32) (start, max byte) {
	switch template {
	case 63159, 63160, 63161, 63162:
		return 1, 16
	case 100050077, 63022, 63023, 63024, 63025, 63121, 63179, 63180, 63181, 63182, 63399:
		return 1, 20
	case 63004:
		return 15, 50
	case 63001, 63020, 63033, 63057, 63058, 63059, 63060, 63083, 63084, 63085, 63086:
		return 20, 50
	case 63029:
		return 22, 50
	case 63002:
		return 32, 50
	case 63021, 63034:
		return 35, 50
	case 63030:
		return 36, 50
	default:
		return 1, 50
	}
}

func creatureInfoEntry(item BagEquipment) protocol.CreatureInfoEntry {
	start, capLevel := creatureLevelRange(item.Template)
	exp := item.CreatureEXP
	if floor := creatureLevelEXP[start-1]; exp < floor {
		exp = floor
	}
	if capEXP := creatureLevelEXP[capLevel-1]; exp > capEXP {
		exp = capEXP
	}
	level := sort.Search(int(capLevel), func(i int) bool { return creatureLevelEXP[i] > exp })
	return protocol.CreatureInfoEntry{
		InstanceID:  item.CreatureID,
		Stamina:     100,
		Level:       byte(level),
		Exp:         exp,
		Name:        item.CreatureName,
		NameChanged: item.CreatureName != "",
	}
}

// GrowEquippedCreature awards 1 EXP per actual fatigue point charged, only
// to the physical pet in worn slot 26. Experience stays on the item across
// inventory moves. A nil state means no change, including at the level cap.
func GrowEquippedCreature(state json.RawMessage, spent uint16) (json.RawMessage, protocol.CreatureInfoEntry, error) {
	if spent == 0 {
		return nil, protocol.CreatureInfoEntry{}, nil
	}
	b, err := ReadBag(state)
	if err != nil {
		return nil, protocol.CreatureInfoEntry{}, err
	}
	for i := range b.Worn {
		pet := &b.Worn[i]
		if pet.Slot != WornCreatureSlot || pet.Template == 0 || pet.CreatureID == 0 {
			continue
		}
		info := creatureInfoEntry(*pet)
		_, maxLevel := creatureLevelRange(pet.Template)
		capEXP := creatureLevelEXP[maxLevel-1]
		if info.Exp == capEXP {
			break
		}
		pet.CreatureEXP = min(info.Exp+uint32(spent), capEXP)
		next, err := SaveBag(state, b)
		return next, creatureInfoEntry(*pet), err
	}
	return nil, protocol.CreatureInfoEntry{}, nil
}
