package catalog

import (
	"fmt"
	"slices"
)

const WisdomCrystalFragment uint32 = 10313459

// WisdomFragmentSpec admits a source material, not a native loot roll.
// The archived DGN lists items but does not encode this material's quantity
// or probability; neither is inferred from the support-drop table.
type WisdomFragmentSpec struct {
	source string
	item   LootItem
}

func (p WisdomFragmentSpec) Source() string { return p.source }
func (p WisdomFragmentSpec) Item() LootItem { return p.item }

func ParseHistoricalWisdomFragment(admission WisdomAdmissionSpec, dgn, fragment ScriptRecord) (WisdomFragmentSpec, error) {
	if admission.Source() == "" || dgn.Path != "dungeon/kcontents3/hell/hell.dgn" ||
		dgn.SHA256 != "3347379017dbc6a8a8fdf9107f19193f50a3e173982210c8b6bd94344fe66c48" ||
		fragment.Path != "stackable/10313001/10313459.stk" ||
		fragment.SHA256 != "64539c1c09bd67d5e1aa8cccee6ff0085198224f9ba39f299b48a3cf5d540d0e" {
		return WisdomFragmentSpec{}, fmt.Errorf("invalid Wisdom material sources")
	}
	start, rows := false, 0
	want := []uint32{10314858, 10315219, 10313659, WisdomNormalStone, 10313633, WisdomCrystalFragment}
	for i, cell := range dgn.Cells {
		if cell.Type != 3 {
			continue
		}
		switch cell.Text {
		case "[difficulty dropitem list]":
			start = true
		case "[/difficulty dropitem list]":
			start = false
		case "[item info]":
			if start {
				j := i + 1
				for j < len(dgn.Cells) && dgn.Cells[j].Type != 3 {
					j++
				}
				src, err := legacyInts(dgn.Cells[i+1 : j])
				if err != nil || !slices.Equal(src, want) {
					return WisdomFragmentSpec{}, fmt.Errorf("unknown Wisdom material row")
				}
				rows++
			}
		}
	}
	if rows != 2 || start {
		return WisdomFragmentSpec{}, fmt.Errorf("missing Wisdom authored difficulty rows")
	}
	p, err := ParseLegacyPassItem(WisdomCrystalFragment, fragment)
	attach, e1 := miniGameText(fragment.Cells, "attach type")
	name, e2 := miniGameText(fragment.Cells, "name")
	icon, e3 := miniGameCells(fragment.Cells, "icon", 2)
	field, e4 := miniGameCells(fragment.Cells, "field image", 2)
	_, accountWallet := lootInt(fragment.Cells, "[stack in account inventory]")
	if err != nil || e1 != nil || e2 != nil || e3 != nil || e4 != nil || accountWallet || p.OriginalExpiry != "" ||
		p.Item.StackableType != "[material]" || attach != "[account]" || name != "<13::name_10313459>" ||
		legacyText(icon[0]) != "Item/stackable/material.img" || icon[1].Type != 0 || icon[1].Value != 718 ||
		legacyText(field[0]) != "Item/field_material.img" || field[1].Type != 0 || field[1].Value != 150 {
		return WisdomFragmentSpec{}, fmt.Errorf("invalid Wisdom Crystal Fragment definition")
	}
	return WisdomFragmentSpec{admission.Source(), p.Item}, nil
}
