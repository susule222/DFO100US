package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLegacyCombinedLocaleReceipt(t *testing.T) {
	receipt := os.Getenv("US100_TEST_LEGACY_CLIENT_RECEIPT")
	if receipt == "" {
		t.Skip("combined-client-zh-cn receipt is not supplied")
	}
	if _, err := loadHalloweenClientCalendar(receipt); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Paths   []string `json:"paths_changed"`
		Mission *struct {
			Path      string   `json:"path"`
			Controls  []string `json:"changed_controls"`
			Pack      string   `json:"pack"`
			PackSHA   string   `json:"pack_sha256"`
			Image     string   `json:"img"`
			Fallbacks []struct {
				Old, New int
				Size     [2]int `json:"size"`
			} `json:"fallback_frames"`
		} `json:"pass_mission_repairs"`
		Spacetime struct {
			Quests   []uint16 `json:"indexed_quests"`
			Traveler *struct {
				NPC        uint32    `json:"npc"`
				TownArea   [2]uint32 `json:"town_area"`
				XY         [2]uint16 `json:"candidate_xy"`
				Historical bool      `json:"historical_xy_verified"`
				Visible    uint16    `json:"visibility_event"`
				Steps      int       `json:"animation_steps"`
				Images     []struct {
					IMG    string `json:"img"`
					Frames []int  `json:"frames"`
				} `json:"images"`
			} `json:"traveler"`
		} `json:"spacetime_dialogue"`
	}
	if err = json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if p := c.Mission; p != nil {
		const relative = "ImagePacks2/sprite_interface2_ui_aradpass_us100_legacy516_mission_row.NPK"
		if p.Pack != relative || p.Path != "live/event/kor/2022/1103_newaradpass/aradpass.xui" || !slices.Contains(c.Paths, p.Path) ||
			p.Image != "interface2/ui/aradpass/us100_legacy516_mission_row.img" || len(p.Controls) != 14 || len(p.Fallbacks) != 2 ||
			p.Fallbacks[0].Old != 44 || p.Fallbacks[0].New != 0 || p.Fallbacks[0].Size != [2]int{22, 11} ||
			p.Fallbacks[1].Old != 45 || p.Fallbacks[1].New != 1 || p.Fallbacks[1].Size != [2]int{552, 34} {
			t.Fatalf("Arad Pass mission sprite mapping or native layout changed: %+v", p)
		}
		pack, err := os.ReadFile(filepath.Join(filepath.Dir(receipt), relative))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(pack)
		if p.PackSHA != hex.EncodeToString(digest[:]) {
			t.Fatal("Arad Pass candidate PVF is missing its matching sprite pack")
		}
	}
	if p := c.Spacetime.Traveler; p != nil {
		if !slices.Equal(c.Spacetime.Quests, []uint16{12601, 12602}) || p.NPC != 100001529 || p.TownArea != [2]uint32{39, 0} ||
			p.XY != [2]uint16{2210, 246} || p.Historical || p.Visible != 513 || p.Steps != 40 || len(p.Images) != 4 ||
			!slices.Contains(c.Paths, "list/quest.lst") || !slices.Contains(c.Paths, "map/cataclysm/town/hendonmyre/new_hendon_main.map") {
			t.Fatalf("client receipt lacks expected Spacetime index/map/animation assets: %+v", p)
		}
		last := p.Images[3]
		if last.IMG != "live/event/kor/2022/0113_spacetime/npc/traveler_idle.img" || len(last.Frames) != 20 {
			t.Fatalf("invalid Traveler IMG receipt: %+v", last)
		}
	}
}
