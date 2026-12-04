package catalog

import (
	"fmt"
	"slices"
	"strings"
)

// PixelTownSpawn is the original first location in the isolated 617 map,
// not normal DNF town coordinates. The coordinates come from the client
// environment script and are not a NOTI2157 field.
type PixelTownSpawn struct {
	Avatar, Area uint16
	X, Y         uint32
}

type PixelTownBootstrap struct {
	spawn PixelTownSpawn
}

func (p PixelTownBootstrap) Spawn() (PixelTownSpawn, bool) {
	return p.spawn, p.spawn == (PixelTownSpawn{Avatar: 0, Area: 1000, X: 6870, Y: 4900})
}

type PixelTownSources struct {
	List, Environment, Characters, Avatar, Map, Areas, Town ScriptRecord
}

// ParsePixelTownBootstrap binds the original entry actor and position to
// one indexed, ungated town rectangle. It deliberately does not construct
// the opaque native quest/status arrays in the first login snapshot.
func ParsePixelTownBootstrap(s PixelTownSources) (PixelTownBootstrap, error) {
	for _, v := range []struct {
		record    ScriptRecord
		file, sha string
	}{
		{s.List, "clientscriptlist.evt", "00bd5ecb3914c7a95faf685eb37710e4c4c9ae25f14456d4b8037b919075cef2"},
		{s.Environment, "environment.evt", "a23c91c2b9298d34ea98d0b58232e8878f1aa709ee8f389228c1665d99c6db95"},
		{s.Characters, "character.evt", "ec2ce9a5c0b89ea2ce66ddf90bdea09e86b13e8b35eeca1eae12a9701af107e5"},
		{s.Avatar, "character/male_01.evt", "6354312567e1c6b87e245805bdef786b5df5d0f46d543be3910a12ab78fa3c57"},
		{s.Map, "map.evt", "977eb5211ad2d06010dae5b06545b4dc64ada5f31aabe73f15e2d1ebc96baff5"},
		{s.Areas, "area.evt", "de6f76d5e3856ba9b7624cafa43954930a170eaba6f75bcc6a58daa615a2a642"},
		{s.Town, "area/1000.evt", "fa45bfa8c971db87dd623c6a44ced624652a02629fed2cbea5d3397dc6fe6447"},
	} {
		if v.record.Path != pixelEVT+v.file || v.record.SHA256 != v.sha {
			return PixelTownBootstrap{}, fmt.Errorf("unverified Pixel first-town source %s", v.file)
		}
	}
	for _, link := range []struct{ tag, path string }{
		{"environment script", s.Environment.Path}, {"map script", s.Map.Path},
		{"character script", s.Characters.Path}, {"area script", s.Areas.Path},
	} {
		got, err := miniGameText(s.List.Cells, link.tag)
		if err != nil || strings.ToLower(strings.ReplaceAll(got, "\\", "/")) != link.path {
			return PixelTownBootstrap{}, fmt.Errorf("Pixel first-town script link changed: %s", link.tag)
		}
	}
	id, err := miniGameNum(s.Environment.Cells, "default character index")
	pos, errPos := miniGameNums(s.Environment.Cells, "default character position", 2)
	if err != nil || errPos != nil || id != 0 || !slices.Equal(pos, []uint32{6870, 4900}) {
		return PixelTownBootstrap{}, fmt.Errorf("unverified Pixel actor or town position")
	}
	c, err := ParseIndex(sectionCells(s.Characters.Cells, "[data]"))
	if err != nil || !slices.Contains(c, IndexEntry{ID: id, Path: s.Avatar.Path}) {
		return PixelTownBootstrap{}, fmt.Errorf("unindexed default Pixel character")
	}
	g, err := miniGameBlocks(s.Avatar.Cells, "grade")
	if err != nil || len(g[0]) == 0 || g[0][0].Type != 0 || g[0][0].Value != 0 {
		return PixelTownBootstrap{}, fmt.Errorf("missing grade-zero Pixel actor")
	}
	area, err := ParseIndex(sectionCells(s.Areas.Cells, "[data]"))
	if err != nil || !slices.Contains(area, IndexEntry{ID: 1000, Path: s.Town.Path}) {
		return PixelTownBootstrap{}, fmt.Errorf("unindexed default Pixel town")
	}
	gate, err := miniGameCells(s.Town.Cells, "open trigger event", 1)
	if err != nil || gate[0].Type != 0 || gate[0].Value != -1 {
		return PixelTownBootstrap{}, fmt.Errorf("default Pixel town has a trigger gate")
	}
	rects, err := legacyRows(s.Map.Cells, "area", 5)
	if err != nil {
		return PixelTownBootstrap{}, err
	}
	var containing int
	for _, rect := range rects {
		a, err := legacyInts(rect)
		if err != nil || a[2] == 0 || a[3] == 0 {
			return PixelTownBootstrap{}, fmt.Errorf("invalid Pixel map area")
		}
		// Subtraction avoids wraparound at the upper map boundary.
		if pos[0] >= a[0] && pos[1] >= a[1] && pos[0]-a[0] < a[2] && pos[1]-a[1] < a[3] {
			if !slices.Equal(a, []uint32{5340, 3540, 3120, 2520, 1000}) {
				return PixelTownBootstrap{}, fmt.Errorf("unverified Pixel town rectangle at first position")
			}
			containing++
		}
	}
	if containing != 1 {
		return PixelTownBootstrap{}, fmt.Errorf("ambiguous Pixel first-town position")
	}
	return PixelTownBootstrap{spawn: PixelTownSpawn{Avatar: 0, Area: 1000, X: pos[0], Y: pos[1]}}, nil
}
