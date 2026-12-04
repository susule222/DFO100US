package catalog

import (
	"fmt"
	"strings"
)

const (
	PixelGoblinTemplate   = 9
	PixelGoblinMaterialID = 14
	pixelGoblinPath       = pixelEVT + "monster/goblin.evt"
	pixelGoblinItemPath   = pixelEVT + "item/material/13.evt"
)

// PixelGoblinMaterial is the only source-backed output admitted by the
// isolated starter scene. The third authored word is retained as evidence,
// not treated as an odds denominator or used to roll a drop.
type PixelGoblinMaterial struct {
	verified bool
}

func (p PixelGoblinMaterial) Stack() (id, amount, limit uint16, ok bool) {
	if !p.verified {
		return 0, 0, 0, false
	}
	return PixelGoblinMaterialID, 1, 9999, true
}

func ParsePixelGoblinMaterial(monster, index, item ScriptRecord) (PixelGoblinMaterial, error) {
	var p PixelGoblinMaterial
	if monster.Path != pixelGoblinPath || monster.SHA256 != "2fa22912679ca09ef00eebf8b4b2f397a4f4427403377621eb8d0041b77dc600" ||
		index.Path != pixelEVT+"item.evt" || index.SHA256 != "9b34189beeb7b1b939c965bbebadd4e920f311844f88478a09fe23f23684f067" ||
		item.Path != pixelGoblinItemPath || item.SHA256 != "1589f1770cecf838afefb3240bd702660a56a984cbdc13759096f4ac446944c0" {
		return p, fmt.Errorf("617 Goblin material source fingerprints differ")
	}
	drop, err := miniGameNums(monster.Cells, "drop item info", 3)
	if err != nil || drop[0] != PixelGoblinMaterialID || drop[1] != 1 || drop[2] != 5000 {
		return p, fmt.Errorf("617 Goblin has no matching source drop row")
	}
	rows, err := ParseIndex(sectionCells(index.Cells, "[data]"))
	if err != nil {
		return p, err
	}
	var mapped int
	for _, row := range rows {
		if row.ID == PixelGoblinMaterialID {
			if row.Path != item.Path {
				return p, fmt.Errorf("617 item 14 points at a different source")
			}
			mapped++
		}
	}
	kind := sectionCells(item.Cells, "[type]")
	limit, err := miniGameNum(item.Cells, "stack limit")
	if mapped != 1 || len(kind) != 1 || kind[0].Type != 6 || kind[0].Text != "material" || err != nil || limit != 9999 {
		return p, fmt.Errorf("617 item 14 has no confirmed material stack")
	}
	icon, err := miniGameCells(item.Cells, "icon", 2)
	if err != nil || icon[0].Type != 6 || !strings.EqualFold(icon[0].Text, "item/stackable/material.img") ||
		icon[1].Type != 0 || icon[1].Value != 54 {
		return p, fmt.Errorf("617 item 14 icon differs from the source resource")
	}
	p.verified = true
	return p, nil
}
