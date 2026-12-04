package catalog

import (
	"fmt"
	"slices"
)

// PixelStarterEquipment describes the indexed local 617 weapon, not an
// ordinary item template. The only assignment admitted by this profile is
// the source event's starter slot and weapon.
type PixelStarterEquipment struct {
	slot, localItem uint16
}

func (p PixelStarterEquipment) Matches(r LegacyPixelRules) bool {
	return p.slot == 0 && p.localItem == 1001 &&
		r.StarterSlot == uint32(p.slot) && r.StarterEquip == uint32(p.localItem) &&
		r.StarterStack == [2]uint32{uint32(p.localItem), 1}
}

func (p PixelStarterEquipment) Assignment() (slot, localItem uint16) {
	return p.slot, p.localItem
}

// ParsePixelStarterEquipment binds the event defaults, the item index and
// the referenced equipment definition. A different local object cannot be
// projected into the native starter slot just because it fits a u16.
func ParsePixelStarterEquipment(event, index, weapon ScriptRecord) (PixelStarterEquipment, error) {
	const path = pixelEVT + "item/equipment/weapon_01.evt"
	if event.Path != pixelEVT+"legendofbitsevent.evt" ||
		event.SHA256 != "7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6" ||
		index.Path != pixelEVT+"item.evt" || index.SHA256 != "9b34189beeb7b1b939c965bbebadd4e920f311844f88478a09fe23f23684f067" ||
		weapon.Path != path || weapon.SHA256 != "0f0b7c53734809720fb349469213510b11a68ef96f69c615109896a29e6e8723" {
		return PixelStarterEquipment{}, fmt.Errorf("invalid Pixel starter source identity")
	}
	r, err := ParseLegacyPixel(event)
	rows, indexErr := ParseIndex(sectionCells(index.Cells, "[data]"))
	itemType, typeErr := miniGameText(weapon.Cells, "type")
	equipType, equipErr := miniGameText(weapon.Cells, "equip type")
	level, levelErr := miniGameNum(weapon.Cells, "lv")
	icon, iconErr := miniGameCells(weapon.Cells, "icon", 2)
	p := PixelStarterEquipment{slot: 0, localItem: 1001}
	if err != nil || indexErr != nil || !p.Matches(r) ||
		!slices.Contains(rows, IndexEntry{ID: uint32(p.localItem), Path: path}) ||
		typeErr != nil || itemType != "equipment" || equipErr != nil || equipType != "weapon" ||
		levelErr != nil || level != 1 || iconErr != nil ||
		legacyText(icon[0]) != "Item/weapon/swordman/club.img" || icon[1].Type != 0 || icon[1].Value != 12 {
		return PixelStarterEquipment{}, fmt.Errorf("unverified Pixel starter equipment definition")
	}
	return p, nil
}
