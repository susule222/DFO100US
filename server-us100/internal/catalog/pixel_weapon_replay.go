package catalog

import (
	"fmt"
	"slices"
)

// PixelWeaponReplay is deliberately limited to three source-verified
// minigame weapons. It is not an ordinary item catalog or a purchase table.
type PixelWeaponReplay struct {
	levels [3]uint16
}

func (p PixelWeaponReplay) Level(item uint16) (uint16, bool) {
	if p.levels != [3]uint16{1, 15, 20} || item < 1001 || item > 1003 {
		return 0, false
	}
	return p.levels[item-1001], true
}

func ParsePixelWeaponReplay(index ScriptRecord, records [3]ScriptRecord) (PixelWeaponReplay, error) {
	if index.Path != pixelEVT+"item.evt" || index.SHA256 != "9b34189beeb7b1b939c965bbebadd4e920f311844f88478a09fe23f23684f067" {
		return PixelWeaponReplay{}, fmt.Errorf("invalid Pixel weapon index identity")
	}
	rows, err := ParseIndex(sectionCells(index.Cells, "[data]"))
	if err != nil {
		return PixelWeaponReplay{}, err
	}
	wantLevel := [...]uint32{1, 15, 20}
	wantSHA := [...]string{
		"0f0b7c53734809720fb349469213510b11a68ef96f69c615109896a29e6e8723",
		"8cc5fc07283c20c28e65e46ec279d38470599c7c7b2398ce89ad64b394105f77",
		"8a1665f12dd9df76949a5634fee27c00312fdeaf345a098303b5f053adb8ac68",
	}
	var out PixelWeaponReplay
	for i, rec := range records {
		path := fmt.Sprintf("%sitem/equipment/weapon_%02d.evt", pixelEVT, i+1)
		level, e1 := miniGameNum(rec.Cells, "lv")
		kind, e2 := miniGameText(rec.Cells, "type")
		slot, e3 := miniGameText(rec.Cells, "equip type")
		if rec.Path != path || rec.SHA256 != wantSHA[i] ||
			!slices.Contains(rows, IndexEntry{ID: uint32(1001 + i), Path: path}) ||
			e1 != nil || level != wantLevel[i] || e2 != nil || kind != "equipment" || e3 != nil || slot != "weapon" {
			return PixelWeaponReplay{}, fmt.Errorf("invalid Pixel source weapon %d", 1001+i)
		}
		out.levels[i] = uint16(level)
	}
	return out, nil
}
