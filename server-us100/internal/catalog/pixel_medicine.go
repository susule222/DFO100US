package catalog

import (
	"fmt"
	"slices"
)

const PixelHealingLocalItem = 3000

// PixelMedicineRules describe an item in the Pixel minigame bag, not the
// ordinary character's activity fatigue potion (10325600).
type PixelMedicineRules struct {
	LocalItem     uint16
	RefillSeconds uint32
	Capacity      [3]uint16
	Heal          [3]uint32
}

func (r PixelMedicineRules) MatchesStock() bool {
	return r == (PixelMedicineRules{PixelHealingLocalItem, 300, [3]uint16{2, 4, 6}, [3]uint32{500, 1000, 1500}})
}

// ParsePixelMedicineRules checks the source EVT, the original item index,
// and the referenced consume script together. The first daily-item integer
// (236) is kept opaque and is not interpreted as a heal or item ID.
func ParsePixelMedicineRules(event, itemIndex, item ScriptRecord) (r PixelMedicineRules, err error) {
	const path = pixelEVT + "item/consume/testconsume.evt"
	if event.Path != pixelEVT+"legendofbitsevent.evt" || itemIndex.Path != pixelEVT+"item.evt" || item.Path != path ||
		len(event.SHA256) != 64 || len(itemIndex.SHA256) != 64 || len(item.SHA256) != 64 {
		return r, fmt.Errorf("invalid Pixel medicine sources")
	}
	daily, err := miniGameNums(event.Cells, "daily item info", 9)
	if err != nil || daily[0] != 236 || daily[1] > 65535 || daily[4] > 65535 || daily[6] > 65535 || daily[8] > 65535 ||
		daily[3] != 0 || daily[5] != 1 || daily[7] != 2 {
		return r, fmt.Errorf("invalid Pixel daily medicine row")
	}
	rows, err := ParseIndex(sectionCells(itemIndex.Cells, "[data]"))
	if err != nil || !slices.Contains(rows, IndexEntry{ID: uint32(PixelHealingLocalItem), Path: path}) {
		return r, fmt.Errorf("missing Pixel medicine item index")
	}
	itemType, e1 := miniGameText(item.Cells, "type")
	consumeType, e2 := miniGameText(item.Cells, "consume type")
	stackLimit, e3 := miniGameNum(item.Cells, "stack limit")
	heal, e4 := miniGameNums(item.Cells, "int data", 3)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || itemType != "consume" || consumeType != "potion" || stackLimit != 99 {
		return r, fmt.Errorf("invalid Pixel medicine item")
	}
	r = PixelMedicineRules{
		LocalItem: uint16(daily[1]), RefillSeconds: daily[2],
		Capacity: [3]uint16{uint16(daily[4]), uint16(daily[6]), uint16(daily[8])},
		Heal:     [3]uint32{heal[0], heal[1], heal[2]},
	}
	if !r.MatchesStock() {
		return PixelMedicineRules{}, fmt.Errorf("unsupported Pixel medicine roster")
	}
	return r, nil
}
