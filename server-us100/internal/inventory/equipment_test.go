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

func TestEquipmentPoolsExcludeEventPCBangAndGrowingWeapons(t *testing.T) {
	checksum := strings.Repeat("b", 64)
	makeItem := func(id uint32, path, name, attach string, rarity, minLevel, grade int32, extra map[string][]pvf.Token, nameless bool) EquipmentDefinition {
		fields := map[string][]pvf.Token{
			"[attach type]":    {{Type: 6, Text: attach}},
			"[equipment type]": {{Type: 6, Text: "[weapon]"}},
			"[grade]":          {{Type: 0, Value: grade}},
			"[minimum level]":  {{Type: 0, Value: minLevel}},
			"[rarity]":         {{Type: 0, Value: rarity}},
			"[durability]":     {{Type: 0, Value: 35}},
		}
		for k, v := range extra {
			fields[k] = v
		}
		return EquipmentDefinition{
			ID:       id,
			Path:     path,
			Name:     name,
			Nameless: nameless,
			SHA256:   checksum,
			Fields:   fields,
		}
	}

	fixture := EquipmentCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: checksum},
		Rows: []EquipmentDefinition{
			// Legitimate normal drop items:
			makeItem(1001, "equipment/character/swordman/weapon/ssword/sswd_normal.equ", "青铜短剑", "[free]", 1, 10, 10, nil, false),
			makeItem(1002, "equipment/character/swordman/weapon/katana/kat_seal.equ", "太刀", "[sealing]", 3, 50, 54, nil, false),
			makeItem(1003, "equipment/character/common/amulet/100300907.equ", "吞噬之雷", "[trade]", 4, 90, 96, map[string][]pvf.Token{
				"[impossible contents]": {{Type: 6, Text: "cargo transport stone unserviceability"}},
			}, false),
			makeItem(1004, "equipment/character/common/earring/100390336.equ", "军神的心之所念", "[trade]", 7, 105, 112, nil, false),

			// Excluded non-drop items:
			makeItem(2001, "equipment/character/demoniclancer/weapon/halberd/114010192.equ", "不纯长戟 [活动]", "[trade delete]", 3, 50, 54, map[string][]pvf.Token{
				"[Rental Service]":      {{Type: 0, Value: 3}},
				"[impossible contents]": {{Type: 6, Text: "disjoint"}},
			}, false),
			makeItem(2002, "equipment/character/gunner/weapon/revolver/104000025.equ", "死亡舞步[活动]", "[trade]", 3, 50, 56, map[string][]pvf.Token{
				"[impossible contents]": {{Type: 6, Text: "disjoint"}},
			}, false),
			makeItem(2003, "equipment/character/demoniclancer/weapon/beamspear/114020097.equ", "红光锋芒 [网吧]", "[trade delete]", 3, 20, 24, map[string][]pvf.Token{
				"[Rental Service]": {{Type: 0, Value: 1}},
			}, false),
			makeItem(2004, "equipment/character/demoniclancer/weapon/halberd/114010172.equ", "龙跃之战戟[1星]  - 不灭战神", "[trade]", 2, 75, 73, map[string][]pvf.Token{
				"[equipment grow]": {{Type: 0, Value: 1}, {Type: 0, Value: 1}},
			}, false),
			makeItem(2005, "equipment/character/demoniclancer/weapon/halberd/114010140.equ", "凤凰独特长枪", "[trade]", 3, 1, 69, map[string][]pvf.Token{
				"[impossible contents]": {{Type: 6, Text: "disjoint"}},
			}, false),
			makeItem(2006, "equipment/character/common/amulet/100301593.equ", "冷焰之冰 - 温蒂妮 [成长型]", "[trade]", 4, 1, 106, map[string][]pvf.Token{
				"[Rental Service]": {{Type: 0, Value: 11}},
			}, false),
			makeItem(2007, "equipment/character/common/amulet/100300883.equ", "耀之荣光项链", "[trade]", 6, 35, 35, map[string][]pvf.Token{
				"[usable period]": {{Type: 0, Value: 2}},
			}, false),
			makeItem(2008, "equipment/character/common/amulet/500300000.equ", "贪婪项链", "[account]", 3, 60, 60, nil, false),
			makeItem(2009, "equipment/character/common/amulet/nameless.equ", "", "[trade]", 3, 60, 60, nil, true),
			makeItem(2010, "equipment/character/demoniclancer/weapon/beamspear/114020205.equ", "圣物 : 光枪 [决斗场]", "[trade]", 3, 50, 50, nil, false),
			makeItem(2011, "equipment/character/common/belt/harmor/100230177.equ", "[任务]赤炼腰带", "[trade]", 2, 55, 55, nil, false),
			makeItem(2012, "equipment/character/gunner/weapon/revolver/event_rev.equ", "意念左轮 (活动)", "[free]", 1, 20, 20, nil, false),
			makeItem(2013, "equipment/character/mage/weapon/pole/chn_406010090.equ", "精灵浮风棍", "[trade]", 4, 100, 100, nil, false),
			makeItem(2014, "equipment/character/swordman/weapon/katana/exp_kat.equ", "特制太刀", "[trade]", 4, 100, 100, map[string][]pvf.Token{
				"[expiration date]": {{Type: 3, Text: "2027-01-01"}},
			}, false),
			makeItem(2015, "equipment/character/swordman/weapon/katana/grow_kat.equ", "成长太刀", "[trade]", 4, 50, 50, map[string][]pvf.Token{
				"[item growtype]": {{Type: 0, Value: 1}},
			}, false),
			func() EquipmentDefinition {
				r := makeItem(2016, "equipment/character/swordman/weapon/katana/nondrop_flag.equ", "标记不可掉落太刀", "[trade]", 4, 100, 100, nil, false)
				r.NonDrop = true
				return r
			}(),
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

	gotReward := map[uint32]bool{}
	for _, d := range cat.RewardPool() {
		gotReward[d.ID] = true
	}
	wantReward := map[uint32]bool{1001: true, 1002: true, 1003: true, 1004: true}
	if len(gotReward) != len(wantReward) {
		t.Fatalf("RewardPool() IDs = %v, want %v", gotReward, wantReward)
	}
	for id := range wantReward {
		if !gotReward[id] {
			t.Fatalf("RewardPool() missing normal item %d: %v", id, gotReward)
		}
	}

	gotDrop := cat.DropPool()
	if len(gotDrop) != 1 || gotDrop[0].ID != 1001 {
		t.Fatalf("DropPool() = %+v, want only normal [free] item 1001", gotDrop)
	}

	for id := uint32(2001); id <= 2016; id++ {
		if _, err := cat.Reward(id); err != nil {
			t.Fatalf("Reward(%d) failed: %v", id, err)
		}
	}
}

func TestLiveAtelierCatalogExcludesEventPCBangGrowingFromPools(t *testing.T) {
	ptrPath := filepath.Join("..", "..", "..", "runtime", "atelier-data", "current.json")
	ptrBytes, err := os.ReadFile(ptrPath)
	if err != nil {
		t.Skipf("live atelier catalog absent: %v", err)
	}
	var ptr struct {
		Generation string `json:"generation"`
	}
	if err := json.Unmarshal(ptrBytes, &ptr); err != nil || ptr.Generation == "" {
		t.Fatalf("invalid current.json: %v", err)
	}
	eqPath := filepath.Join("..", "..", "..", "runtime", "atelier-data", ptr.Generation, "equipment.json")
	lootBytes, err := os.ReadFile(filepath.Join("..", "..", "configs", "us100", "loot.generated.json"))
	if err != nil {
		t.Fatalf("read loot.generated.json: %v", err)
	}
	var lootMeta struct {
		Source struct {
			Checksum string `json:"checksum"`
		} `json:"source"`
	}
	if err := json.Unmarshal(lootBytes, &lootMeta); err != nil {
		t.Fatalf("parse loot.generated.json: %v", err)
	}

	cat, err := LoadEquipmentCatalog(eqPath, lootMeta.Source.Checksum)
	if err != nil {
		t.Fatalf("LoadEquipmentCatalog(%s): %v", eqPath, err)
	}

	banned := map[uint32]string{
		114010192: "不纯长戟 [活动]",
		104000025: "死亡舞步[活动]",
		114020097: "红光锋芒 [网吧]",
		114010172: "龙跃之战戟[1星]",
		114010140: "凤凰独特长枪",
		100301593: "冷焰之冰 - 温蒂妮 [成长型]",
		100300963: "勇气项链[租赁]",
		100230177: "[任务]赤炼腰带",
		502040002: "凤凰拳击手套",
		406010090: "精灵浮风棍 [活动]",
		101011240: "成长型吞噬本源太刀 [期限]",
		101011213: "[期限]前瞻守卫者",
		100151005: "成长型冒险家布甲护肩 [期限]",
		114010113: "孤星 [网吧]",
		100120212: "[任务]米格拉的英雄护腿",
	}
	rarCounts := map[int32]int{}
	for _, d := range cat.RewardPool() {
		if label, bad := banned[d.ID]; bad {
			t.Fatalf("non-drop item %d (%s) leaked into RewardPool()", d.ID, label)
		}
		rarCounts[d.Rarity]++
	}
	for _, d := range cat.DropPool() {
		if label, bad := banned[d.ID]; bad {
			t.Fatalf("non-drop item %d (%s) leaked into DropPool()", d.ID, label)
		}
	}
	for _, rar := range []int32{0, 1, 2, 3, 4, 6} {
		if rarCounts[rar] <= 100 {
			t.Fatalf("RewardPool rarity %d count = %d, expected > 100 (%v)", rar, rarCounts[rar], rarCounts)
		}
	}
	if rarCounts[7] <= 50 {
		t.Fatalf("RewardPool rarity 7 count = %d, expected > 50 (%v)", rarCounts[7], rarCounts)
	}
}
