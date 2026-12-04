package catalog

import (
	"fmt"
	"strings"
)

const pixelEVT = "live/event/kor/2021/1021_legendofbits/evt/"

type PixelMonsterDefinition struct {
	ID         uint32
	Path       string
	Status     [4]uint32 // index 2 is initial HP; other source operands remain verbatim
	EXP        uint32
	RespawnMS  uint32
	AttackMS   uint32
	MeleeRange [2]uint32 // optional for rosters used only by older result replays
}

// InitialHP is the third [status] value, read at 0x1455CF4B0 to
// grade+0x9a4. 0x140481F0F reads grade-node+0x28+0x9a4 and installs
// it in the current-HP field used by the native death handler.
func (m PixelMonsterDefinition) InitialHP() uint32 { return m.Status[2] }

type PixelMonsterSpawn struct {
	X, Y, Monster uint32
}

type PixelEncounterCatalog struct {
	Monsters map[uint32]PixelMonsterDefinition
	Spawns   []PixelMonsterSpawn
}

// Read the stock map roster and the stock index, and refuse dangling
// references before a backend can use a spawn. A file on disk (test.evt)
// does not grant it an ID or make it selectable.
func ParsePixelEncounterCatalog(index, layout ScriptRecord, scripts map[string]ScriptRecord) (PixelEncounterCatalog, error) {
	out := PixelEncounterCatalog{Monsters: map[uint32]PixelMonsterDefinition{}}
	if index.Path != pixelEVT+"monster.evt" || layout.Path != pixelEVT+"map.evt" || len(index.SHA256) != 64 || len(layout.SHA256) != 64 {
		return out, fmt.Errorf("invalid Pixel encounter roots")
	}
	rows, err := ParseIndex(sectionCells(index.Cells, "[data]"))
	if err != nil || len(rows) != 26 {
		return out, fmt.Errorf("invalid Pixel monster index")
	}
	for i, row := range rows {
		want := uint32(i)
		if i >= 19 {
			want = uint32(i-19) + 100
		}
		s := scripts[row.Path]
		if row.ID != want || !strings.HasPrefix(row.Path, pixelEVT+"monster/") || s.Path != row.Path || len(s.SHA256) != 64 {
			return PixelEncounterCatalog{}, fmt.Errorf("missing or unindexed Pixel monster %d", row.ID)
		}
		status, e := miniGameNums(s.Cells, "status", 4)
		exp, xp := miniGameNum(s.Cells, "exp")
		respawn, respawnErr := miniGameNum(s.Cells, "respawn time")
		attack, attackErr := miniGameNum(s.Cells, "attack interval")
		if e != nil || xp != nil || respawnErr != nil || attackErr != nil || exp == 0 || attack == 0 || respawn == 0 {
			return PixelEncounterCatalog{}, fmt.Errorf("invalid Pixel monster timings or stats for %d", row.ID)
		}
		v := PixelMonsterDefinition{ID: row.ID, Path: row.Path, EXP: exp, RespawnMS: respawn, AttackMS: attack}
		copy(v.Status[:], status)
		if box, e := miniGameNums(s.Cells, "attack range", 2); e == nil {
			copy(v.MeleeRange[:], box)
		}
		if v.InitialHP() == 0 || v.InitialHP() > 0x7fffffff {
			return PixelEncounterCatalog{}, fmt.Errorf("unusable Pixel source HP for monster %d", row.ID)
		}
		out.Monsters[row.ID] = v
	}
	spawnRows, err := legacyRows(layout.Cells, "monster", 3)
	if err != nil || len(spawnRows) != 191 {
		return PixelEncounterCatalog{}, fmt.Errorf("invalid Pixel monster spawn roster")
	}
	for _, row := range spawnRows {
		n, err := legacyInts(row)
		if err != nil {
			return PixelEncounterCatalog{}, err
		}
		if _, ok := out.Monsters[n[2]]; !ok || n[0] > 65535 || n[1] > 65535 {
			return PixelEncounterCatalog{}, fmt.Errorf("unknown Pixel spawn ID or invalid position")
		}
		out.Spawns = append(out.Spawns, PixelMonsterSpawn{n[0], n[1], n[2]})
	}
	return out, nil
}
