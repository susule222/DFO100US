package catalog

import (
	"fmt"
	"slices"
)

const (
	WisdomPillarTemplate  uint32 = 109054514
	WisdomFixtureTemplate uint32 = 109010702
)

type WisdomTerminalMob struct {
	Template uint32
	Trigger  uint8
}

type WisdomTerminalGroup struct {
	ID        uint16
	Trigger   uint8
	RawWeight uint32
	Templates []uint32
}

// WisdomTerminalSpec describes one archived normal room. The raw weights
// are retained as evidence, not interpreted as reward odds.
type WisdomTerminalSpec struct {
	source   string
	pillarHP uint32 // [hp max] from the verified passive object, not a monster grade
	mobs     []WisdomTerminalMob
	groups   []WisdomTerminalGroup
}

func (p WisdomTerminalSpec) Source() string            { return p.source }
func (p WisdomTerminalSpec) PillarHP() uint32          { return p.pillarHP }
func (p WisdomTerminalSpec) Mobs() []WisdomTerminalMob { return slices.Clone(p.mobs) }
func (p WisdomTerminalSpec) Group(id uint16) (WisdomTerminalGroup, bool) {
	for _, g := range p.groups {
		if g.ID == id {
			g.Templates = slices.Clone(g.Templates)
			return g, true
		}
	}
	return WisdomTerminalGroup{}, false
}

func (p WisdomTerminalSpec) Groups() []WisdomTerminalGroup {
	out := make([]WisdomTerminalGroup, len(p.groups))
	for i, g := range p.groups {
		g.Templates = slices.Clone(g.Templates)
		out[i] = g
	}
	return out
}

func ParseHistoricalWisdomTerminal(admission WisdomAdmissionSpec, c DungeonCatalog, pillar, dummy, hellParty ScriptRecord) (WisdomTerminalSpec, error) {
	var out WisdomTerminalSpec
	if admission.Source() == "" || admission.Source() != c.Source.Checksum ||
		pillar.Path != "passiveobject/kcontents3/hell/obj/hellpillar.obj" || pillar.SHA256 != "8ff828a0cc58704add1332a26ec4617612b07af670c7d1cea3b72d1f61638361" ||
		dummy.Path != "monster/kcontents3/hell/dummy/dummy.mob" || dummy.SHA256 != "11c9290b36a39a302f1a83c210650d7b82dfad37bfe270909fde0341e6ccf8d1" ||
		hellParty.Path != "etc/hellparty.etc" || hellParty.SHA256 != "d3007f62e317c0fde0dc26b67106af7ad17545bc0086e242bd776b57ae6ac9f0" {
		return out, fmt.Errorf("unverified Wisdom terminal sources")
	}
	d := c.Dungeons[WisdomDungeonID].Script
	room := c.Maps[WisdomDungeonBoss]
	hunt, eh := miniGameNums(d.Cells, "hunt monster", 2)
	trigger, et := miniGameNum(pillar.Cells, "hitable arcade scroll create trigger")
	hp, ep := miniGameNum(pillar.Cells, "hp max")
	zero, ez := miniGameNum(pillar.Cells, "hp destroy")
	if room.SHA256 != "3f972bfd031560177e1e68b5e622725a687069e50139d9c1e2a5fc7961848d03" ||
		d.SHA256 != "3347379017dbc6a8a8fdf9107f19193f50a3e173982210c8b6bd94344fe66c48" ||
		eh != nil || !slices.Equal(hunt, []uint32{WisdomFixtureTemplate, 1}) ||
		et != nil || trigger != 3 || ep != nil || hp != 5000 || ez != nil || zero != 0 {
		return out, fmt.Errorf("invalid Wisdom clear target or pillar trigger")
	}
	var tags []string
	for _, cell := range sectionCells(dummy.Cells, "[category]") {
		tags = append(tags, legacyText(cell))
	}
	if !slices.Contains(tags, "[fixture]") || !slices.Contains(tags, "[unbeatable]") {
		return out, fmt.Errorf("Wisdom clear target is not the source fixture")
	}
	spawn := sectionCells(room.Cells, "[special passive object]")
	if len(spawn) != 28 || spawn[5].Type != 6 || spawn[5].Text != "[hellparty]" ||
		spawn[27].Type != 6 || spawn[27].Text != "[/hellparty]" {
		return out, fmt.Errorf("invalid Wisdom pillar spawn")
	}
	head, err := legacyInts(spawn[:5])
	grid, eg := legacyInts(spawn[6:27])
	if err != nil || eg != nil || !slices.Equal(head, []uint32{WisdomPillarTemplate, 3096, 303, 0, 1}) ||
		!slices.Equal(grid, []uint32{225, 50, 1, 226, 50, 1, 227, 50, 2, 228, 50, 2, 229, 100, 3, 230, 0, 3, 231, 100, 8}) {
		return out, fmt.Errorf("invalid Wisdom pillar groups")
	}
	mobRows, em := legacyRows(room.Cells, "monster", 10)
	triggers, er := miniGameNums(room.Cells, "monster create trigger", 20)
	if em != nil || er != nil || len(mobRows) != 20 {
		return out, fmt.Errorf("invalid Wisdom map monster roster")
	}
	for i, row := range mobRows {
		n, e := legacyInts(row[:8])
		if e != nil || (n[0] != 109010636 && n[0] != 109010637) ||
			legacyText(row[8]) != "[fixed]" || legacyText(row[9]) != "[normal]" || (triggers[i] != 1 && triggers[i] != 2) {
			return WisdomTerminalSpec{}, fmt.Errorf("unsupported Wisdom fixed mob at row %d", i)
		}
		out.mobs = append(out.mobs, WisdomTerminalMob{n[0], uint8(triggers[i])})
	}
	var index uint32
	found := map[uint32][]uint32{}
	for i, cell := range hellParty.Cells {
		if cell.Type != 3 || i+1 >= len(hellParty.Cells) {
			continue
		}
		switch cell.Text {
		case "[group index]":
			t := hellParty.Cells[i+1]
			index = 0
			if t.Type == 0 && t.Value >= 225 && t.Value <= 231 {
				index = uint32(t.Value)
			}
		case "[group]":
			if index == 0 {
				continue
			}
			end := i + 1
			for end < len(hellParty.Cells) && hellParty.Cells[end].Type != 3 {
				end++
			}
			row := hellParty.Cells[i+1 : end]
			if len(row) < 3 || len(row)%2 != 1 || legacyText(row[0]) != "A" || found[index] != nil {
				return WisdomTerminalSpec{}, fmt.Errorf("invalid Wisdom group %d", index)
			}
			n, err := legacyInts(row[1:])
			if err != nil {
				return WisdomTerminalSpec{}, err
			}
			for j := 0; j < len(n); j += 2 {
				if n[j] == 0 || n[j+1] != 0 {
					return WisdomTerminalSpec{}, fmt.Errorf("invalid Wisdom group actor")
				}
				found[index] = append(found[index], n[j])
			}
		}
	}
	want := [][]uint32{
		{109010636, 109010636, 109010636, 109010636}, {109010637, 109010637, 109010637, 109010637},
		{109010634}, {109010635}, {109010632}, {109010633}, {WisdomFixtureTemplate},
	}
	for i := 0; i < len(grid); i += 3 {
		if !slices.Equal(found[grid[i]], want[i/3]) {
			return WisdomTerminalSpec{}, fmt.Errorf("unexpected Wisdom group template %d", grid[i])
		}
		out.groups = append(out.groups, WisdomTerminalGroup{uint16(grid[i]), uint8(grid[i+2]), grid[i+1], found[grid[i]]})
	}
	out.source, out.pillarHP = admission.Source(), hp
	return out, nil
}
