package inventory

import (
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBasicEquipmentNativeRow(t *testing.T) {
	f, e := os.ReadFile("../game/protocol/testdata/native_equipment_record.json")
	if e != nil {
		t.Fatal(e)
	}
	var r struct {
		Payload string `json:"payload_hex"`
	}
	if e = json.Unmarshal(f, &r); e != nil {
		t.Fatal(e)
	}
	body, e := protocol.InventoryRestore([][protocol.CurrentItemRecordSize]byte{EquipmentRow(BagEquipment{Slot: 9, Template: 20002, Durability: 25})})
	if e != nil || hex.EncodeToString(body) != r.Payload {
		t.Fatal("native equipment record mismatch", e)
	}
}

func TestRewardPoolExcludesNonDropPaths(t *testing.T) {
	checksum := strings.Repeat("a", 64)
	makeRow := func(id uint32, path string) EquipmentDefinition {
		return EquipmentDefinition{
			ID:     id,
			Path:   path,
			SHA256: checksum,
			Fields: map[string][]pvf.Token{
				"[attach type]":    {{Type: 6, Text: "[free]"}},
				"[equipment type]": {{Type: 6, Text: "[weapon]"}},
				"[grade]":          {{Type: 0, Value: 30}},
				"[minimum level]":  {{Type: 0, Value: 30}},
				"[rarity]":         {{Type: 0, Value: 2}},
				"[durability]":     {{Type: 0, Value: 35}},
			},
		}
	}
	fixture := EquipmentCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: checksum},
		Rows: []EquipmentDefinition{
			makeRow(1001, "equipment/character/swordman/weapon/ssword/sswd_normal.equ"),
			makeRow(1002, "equipment/character/common/shoulder/leather/shd_jumping_ranger.equ"),
			makeRow(1003, "equipment/character/swordman/weapon/club/pvp_club.equ"),
			makeRow(1004, "equipment/character/common/jacket/cloth/dummy_coat.equ"),
			makeRow(1005, "equipment/character/common/shoes/cloth/temp_shoes.equ"),
			makeRow(1006, "equipment/character/gunner/weapon/hcannon/trial_cannon.equ"),
		},
	}
	b, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	catPath := filepath.Join(t.TempDir(), "equipment.json")
	if err := os.WriteFile(catPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	cat, err := LoadEquipmentCatalog(catPath, checksum)
	if err != nil {
		t.Fatal(err)
	}
	pool := cat.RewardPool()
	if len(pool) != 1 || pool[0].ID != 1001 {
		t.Fatalf("RewardPool() = %+v, want only normal drop ID 1001", pool)
	}
	for _, id := range []uint32{1002, 1003, 1004, 1005, 1006} {
		if _, err := cat.Reward(id); err != nil {
			t.Fatalf("Reward(%d) failed: %v", id, err)
		}
	}
}
