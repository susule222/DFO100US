package inventory

import "math"

// AradAdventureSpace2ASlotStart is the first Space 0x2a slot used by Arad
// Adventure Mercenary Summon currencies (slots 0 and 1 are reserved for DANJI
// Pot 590004385 and Event 4189 Capsule Coin 590005793).
const AradAdventureSpace2ASlotStart uint16 = 2

// AradAdventureSpace2ATemplates lists all US100 PVF [stack in account inventory] 1
// templates (Arad Adventure gems/tickets + Extended Events 518/615/519/511 currencies).
// Verified from DFO_unpacked.exe (0x140fa4450, 0x140fa48a6, 0x143196400): these
// items live exclusively in Space 0x2a (0x149788e68, slots 2..11), never in Space 0
// ordinary bag tabs (Materials 121..176 or Consumables 65..120).
var AradAdventureSpace2ATemplates = []uint32{
	10316361, // slot 2: Adventure Gem / Ruby (冒险宝石, Special Shop 3 / Subjugation)
	10316410, // slot 3: Adventure Gem / Ruby (alt/event)
	10316385, // slot 4: Mercenary Summon Ticket (tutorial / limit dungeon)
	10316892, // slot 5: Mercenary Summon Ticket
	50051939, // slot 6: Mercenary Summon Ticket
	50080946, // slot 7: Mercenary Summon Ticket
	10335315, // slot 8: Event 518 Natural Note / 自然音符 ([stack in account inventory] 1)
	50061226, // slot 9: Event 615 Danjin Coin / 丹锦硬币 ([stack in account inventory] 1)
	50009379, // slot 10: Event 519 Warm Heart / 温暖心灵 ([stack in account inventory] 1)
	50061818, // slot 11: Event 511 16th Anniversary Music Festival Ticket ([stack in account inventory] 1)
	50009127, // slot 12: Event 502 Warm Greetings / 热情问候 ([stack in account inventory] 1)
	50009126, // slot 13: Event 502 Budding Sprout / 萌芽嫩芽 ([stack in account inventory] 1)
}

// AradAdventureSpace2ASlot returns the fixed Space 0x2a slot (2..7) for an Arad
// Adventure Gem or Mercenary Summon Ticket template.
func AradAdventureSpace2ASlot(id uint32) (uint16, bool) {
	for i, tpl := range AradAdventureSpace2ATemplates {
		if id == tpl {
			return AradAdventureSpace2ASlotStart + uint16(i), true
		}
	}
	return 0, false
}

// IsAradAdventureSpace2ATemplate reports whether template id is an Arad Adventure
// Gem or Mercenary Summon Ticket that belongs exclusively in Space 0x2a.
func IsAradAdventureSpace2ATemplate(id uint32) bool {
	_, ok := AradAdventureSpace2ASlot(id)
	return ok
}

func cloneUint32Map(src map[uint32]uint32) map[uint32]uint32 {
	if len(src) == 0 {
		return map[uint32]uint32{}
	}
	out := make(map[uint32]uint32, len(src))
	for k, v := range src {
		if k != 0 && v > 0 {
			out[k] = v
		}
	}
	return out
}

func (b *Bag) addSpace2ASaturating(id, amount uint32) {
	if id == 0 || amount == 0 {
		return
	}
	if b.Space2A == nil {
		b.Space2A = map[uint32]uint32{}
	}
	if sum := uint64(b.Space2A[id]) + uint64(amount); sum > math.MaxUint32 {
		b.Space2A[id] = math.MaxUint32
	} else {
		b.Space2A[id] = uint32(sum)
	}
}
