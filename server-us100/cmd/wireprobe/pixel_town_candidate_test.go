package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"dfolan/internal/catalog"
)

func loadPixelTownFixture(t *testing.T) (catalog.PixelTownBootstrap, catalog.PixelTownSources) {
	t.Helper()
	root := os.Getenv("US100_TEST_PIXEL_TOWN_SOURCE")
	if root == "" {
		t.Skip("original Pixel first-town sources required")
	}
	const lane = "live/event/kor/2021/1021_legendofbits/evt/"
	read := func(stem, rel, hash string) catalog.ScriptRecord {
		t.Helper()
		base := filepath.Join(root, stem)
		raw, err := os.ReadFile(base + ".bin")
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != hash {
			t.Fatalf("invalid Pixel first-town bytes %s: %v", rel, err)
		}
		cells, err := os.ReadFile(base + ".tokens.json")
		s := catalog.ScriptRecord{Path: lane + rel, SHA256: hash}
		if err != nil || json.Unmarshal(cells, &s.Cells) != nil {
			t.Fatalf("invalid Pixel first-town cells %s: %v", rel, err)
		}
		return s
	}
	src := catalog.PixelTownSources{
		List:        read("source/06-clientscriptlist.evt", "clientscriptlist.evt", "00bd5ecb3914c7a95faf685eb37710e4c4c9ae25f14456d4b8037b919075cef2"),
		Environment: read("environment/00-environment.evt", "environment.evt", "a23c91c2b9298d34ea98d0b58232e8878f1aa709ee8f389228c1665d99c6db95"),
		Characters:  read("source/00-character.evt", "character.evt", "ec2ce9a5c0b89ea2ce66ddf90bdea09e86b13e8b35eeca1eae12a9701af107e5"),
		Avatar:      read("source/01-male_01.evt", "character/male_01.evt", "6354312567e1c6b87e245805bdef786b5df5d0f46d543be3910a12ab78fa3c57"),
		Map:         read("source/05-map.evt", "map.evt", "977eb5211ad2d06010dae5b06545b4dc64ada5f31aabe73f15e2d1ebc96baff5"),
		Areas:       read("source/03-area.evt", "area.evt", "de6f76d5e3856ba9b7624cafa43954930a170eaba6f75bcc6a58daa615a2a642"),
		Town:        read("source/04-1000.evt", "area/1000.evt", "fa45bfa8c971db87dd623c6a44ced624652a02629fed2cbea5d3397dc6fe6447"),
	}
	town, err := catalog.ParsePixelTownBootstrap(src)
	if err != nil {
		t.Fatal(err)
	}
	return town, src
}

func TestPixelFirstTownResolvesDefaultAvatarAndUniqueArea(t *testing.T) {
	p, src := loadPixelTownFixture(t)
	spawn, ok := p.Spawn()
	if !ok || spawn != (catalog.PixelTownSpawn{Avatar: 0, Area: 1000, X: 6870, Y: 4900}) {
		t.Fatalf("wrong source town placement: %+v", spawn)
	}
	mutate := func(input catalog.ScriptRecord, tag string, delta int, val int32, path string) catalog.ScriptRecord {
		t.Helper()
		input.Cells = slices.Clone(input.Cells)
		for i, cell := range input.Cells {
			if cell.Type == 3 && cell.Text == tag {
				input.Cells[i+delta].Value = val
				if path != "" {
					input.Cells[i+delta].Text = path
				}
				return input
			}
		}
		t.Fatal("missing source tag", tag)
		return catalog.ScriptRecord{}
	}
	badGate := src
	badGate.Town = mutate(src.Town, "[open trigger event]", 1, 1001, "")
	badArea := src
	badArea.Map = mutate(src.Map, "[area]", 5, 1100, "")
	badIndex := src
	badIndex.List = mutate(src.List, "[character script]", 1, 0, "event/test.evt")
	badSpawn := src
	badSpawn.Environment = mutate(src.Environment, "[default character position]", 1, 200, "")
	for _, v := range []catalog.PixelTownSources{badGate, badArea, badIndex, badSpawn} {
		if _, err := catalog.ParsePixelTownBootstrap(v); err == nil {
			t.Fatal("first-town reconstruction accepted a changed dependency or map binding")
		}
	}
}
