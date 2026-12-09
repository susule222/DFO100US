package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"path/filepath"
	"testing"
)

func setupBoosterTestStore(t *testing.T, items []inventory.BagItem) (*storage.Store, *loot.Service, storage.Character) {
	t.Helper()
	c, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	r, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	bc, err := catalog.LoadBoosters("../../configs/us100/boosters.generated.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	svc := &loot.Service{Catalog: c, BagRules: r, Boosters: bc}
	path := filepath.Join(t.TempDir(), "booster.db")
	s, err := storage.Open(context.Background(), storage.Config{DBPath: path, SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	err = s.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 42, "wire_id": 1, "profession": 0,
			"config_version": r.Source,
			"state": map[string]any{
				"inventory": inventory.Bag{Version: "ordinary-bag-v1", Items: items},
			},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := s.LiveCharacter(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	return s, svc, role
}

func cmd160Choice(slot, count uint16, category uint32, chosen ...uint32) []byte {
	p := make([]byte, 8+len(chosen)*4+4)
	binary.LittleEndian.PutUint16(p[0:2], slot)
	binary.LittleEndian.PutUint16(p[2:4], count)
	binary.LittleEndian.PutUint32(p[4:8], category)
	for i, c := range chosen {
		binary.LittleEndian.PutUint32(p[8+i*4:12+i*4], c)
	}
	return p
}

func cmd160Plain(slot, count uint16, category uint32) []byte {
	p := make([]byte, 8)
	binary.LittleEndian.PutUint16(p[0:2], slot)
	binary.LittleEndian.PutUint16(p[2:4], count)
	binary.LittleEndian.PutUint32(p[4:8], category)
	return p
}

func TestOpenDanjiWeaponAvatarSelectionBox590006307(t *testing.T) {
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{{Slot: 84, Template: 590006307, Amount: 1}})
	plain := cmd160Choice(84, 1, 0, 501600810)
	saved, plan, box, award, qty, applied, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-590006307"), plain, nil,
	)
	if err != nil {
		t.Fatalf("openBoosterBox 590006307 failed: %v", err)
	}
	if !applied || box != 590006307 || award != 501600810 || qty != 1 {
		t.Fatalf("unexpected result applied=%v box=%d award=%d qty=%d", applied, box, award, qty)
	}
	bag, err := inventory.ReadBag(saved.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Items) != 0 {
		t.Fatalf("expected consumed box removed from ordinary bag, got %+v", bag.Items)
	}
	if len(bag.Avatars) != 1 || bag.Avatars[0].Template != 501600810 {
		t.Fatalf("expected weapon avatar 501600810 in Space 1 Avatar Bag, got %+v", bag.Avatars)
	}
	hasAvatarRestore := false
	for _, pkt := range plan {
		if pkt.Name == "booster_avatar_restored" && pkt.Kind == 0 && pkt.ID == 13 && len(pkt.Payload) > 0 && pkt.Payload[0] == 1 {
			hasAvatarRestore = true
		}
	}
	if !hasAvatarRestore {
		t.Fatalf("expected NOTI 13 space-1 avatar restore packet in plan, got %+v", plan)
	}
}

func TestOpenDanjiMultiCategoryWeaponAvatarBox590006308(t *testing.T) {
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{{Slot: 85, Template: 590006308, Amount: 1}})
	plain := cmd160Choice(85, 1, 2, 503600170)
	saved, _, _, award, _, applied, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-590006308"), plain, nil,
	)
	if err != nil || !applied || award != 503600170 {
		t.Fatalf("openBoosterBox 590006308 failed: err=%v applied=%v award=%d", err, applied, award)
	}
	bag, _ := inventory.ReadBag(saved.State)
	if len(bag.Avatars) != 1 || bag.Avatars[0].Template != 503600170 {
		t.Fatalf("expected avatar 503600170 in avatar bag, got %+v", bag.Avatars)
	}
}

func TestOpenDanjiFullAvatarSetBox590006335AndNeoLook590005794(t *testing.T) {
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 86, Template: 590006335, Amount: 1},
		{Slot: 87, Template: 590005794, Amount: 1},
	})
	saved, plan, _, _, _, applied, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-590006335"), cmd160Plain(86, 1, 1), nil,
	)
	if err != nil || !applied {
		t.Fatalf("openBoosterBox 590006335 failed: err=%v applied=%v", err, applied)
	}
	bag, _ := inventory.ReadBag(saved.State)
	if len(bag.Avatars) != 8 {
		t.Fatalf("expected 8 avatars from set box 590006335, got %d", len(bag.Avatars))
	}
	if len(plan) < 3 {
		t.Fatalf("expected ACK 160 + NOTI 13 bag + NOTI 13 avatar restore, got %d packets", len(plan))
	}

	saved2, _, _, _, _, applied2, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, saved, []byte("raw-590005794"), cmd160Plain(87, 1, 0), nil,
	)
	if err != nil || !applied2 {
		t.Fatalf("openBoosterBox 590005794 failed: err=%v applied=%v", err, applied2)
	}
	bag2, _ := inventory.ReadBag(saved2.State)
	if len(bag2.Avatars) <= 8 {
		t.Fatalf("expected Neo look box 590005794 to add avatars to Space 1, got total %d", len(bag2.Avatars))
	}
}

func TestOpenDanjiAuraBox590006323AwardsAvatarAndTicket(t *testing.T) {
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{{Slot: 88, Template: 590006323, Amount: 1}})
	saved, _, _, _, _, applied, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-590006323"), cmd160Plain(88, 1, 0), nil,
	)
	if err != nil || !applied {
		t.Fatalf("openBoosterBox 590006323 failed: err=%v applied=%v", err, applied)
	}
	bag, _ := inventory.ReadBag(saved.State)
	if len(bag.Avatars) != 1 || bag.Avatars[0].Template != 501590308 {
		t.Fatalf("expected aura avatar 501590308 in Space 1, got %+v", bag.Avatars)
	}
	foundTicket := false
	for _, it := range bag.Items {
		if it.Template == 590006328 && it.Amount == 1 {
			foundTicket = true
		}
	}
	if !foundTicket {
		t.Fatalf("expected aura skin ticket 590006328 in Space 0, got %+v", bag.Items)
	}
}

func TestUniversalBoosterCatalogAllClasses(t *testing.T) {
	// Verify catalog loaded 40,000+ US100 boxes and handles emblem, stackable-selection,
	// cera-booster, equipment-selection, and package-data boxes end-to-end.
	s, svc, _ := setupBoosterTestStore(t, nil)
	if svc.Boosters == nil || len(svc.Boosters.Boxes) < 40000 {
		t.Fatalf("expected 40,000+ boxes in US100 booster catalog, got %d", len(svc.Boosters.Boxes))
	}

	// Pick one real equipment-selection box and one real package-data box from the PVF catalog.
	var eqSelBox uint32
	var eqSelCat uint32
	var eqSelItem uint32
	var pkgBox uint32
	for id, b := range svc.Boosters.Boxes {
		if eqSelBox == 0 && b.Mode == "sel" && b.SelectNum == 1 {
			for cid, items := range b.Categories {
				for _, it := range items {
					if it.Kind == "e" && it.Quantity == 1 {
						eqSelBox, eqSelCat, eqSelItem = id, cid, it.Template
						break
					}
				}
				if eqSelBox != 0 {
					break
				}
			}
		}
		if pkgBox == 0 && b.Mode == "pkg" && len(b.Groups) >= 2 && len(b.Groups) <= 10 {
			pkgBox = id
		}
		if eqSelBox != 0 && pkgBox != 0 {
			break
		}
	}
	if eqSelBox == 0 || pkgBox == 0 {
		t.Fatalf("failed to locate sample equipment selection (%d) or package (%d) box", eqSelBox, pkgBox)
	}

	// 1. Random emblem box (590006265, st=[avatar emblem]) + CERA booster (918) + Stackable selection (10000063)
	//    + Equipment selection box (eqSelBox) + Package data box (pkgBox)
	s2, svc2, role := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 65, Template: 590006265, Amount: 1},
		{Slot: 66, Template: 10000063, Amount: 1},
		{Slot: 67, Template: 918, Amount: 1},
		{Slot: 68, Template: eqSelBox, Amount: 1},
		{Slot: 69, Template: pkgBox, Amount: 1},
	})
	_ = s
	detRand := func(n uint32) uint32 { return 0 }

	// 590006265 emblem box
	var err error
	role, _, _, _, _, _, err = openBoosterBox(context.Background(), s2, nil, svc2, 42, role, []byte("raw-emblem"), cmd160Plain(65, 1, 0), detRand)
	if err != nil {
		t.Fatalf("590006265 emblem box failed: %v", err)
	}
	// 10000063 [stackable] selection box
	role, _, _, _, _, _, err = openBoosterBox(context.Background(), s2, nil, svc2, 42, role, []byte("raw-10000063"), cmd160Choice(66, 1, 1, 10000061), detRand)
	if err != nil {
		t.Fatalf("10000063 stackable selection box failed: %v", err)
	}
	// 918 [cera booster]
	role, _, _, _, _, _, err = openBoosterBox(context.Background(), s2, nil, svc2, 42, role, []byte("raw-918"), cmd160Plain(67, 1, 0), detRand)
	if err != nil {
		t.Fatalf("918 cera booster failed: %v", err)
	}
	// Equipment selection box -> must land in Bag.Equipment (slots 9..64)
	role, _, _, _, _, _, err = openBoosterBox(context.Background(), s2, nil, svc2, 42, role, []byte("raw-eqsel"), cmd160Choice(68, 1, eqSelCat, eqSelItem), detRand)
	if err != nil {
		t.Fatalf("equipment selection box %d failed: %v", eqSelBox, err)
	}
	bag, _ := inventory.ReadBag(role.State)
	foundEq := false
	for _, eq := range bag.Equipment {
		if eq.Template == eqSelItem && eq.Slot >= 9 && eq.Slot <= 64 {
			foundEq = true
		}
	}
	if !foundEq {
		t.Fatalf("expected equipment %d from selection box %d in Space 0 equipment slots 9..64, got %+v", eqSelItem, eqSelBox, bag.Equipment)
	}
	// Package data box -> must succeed cleanly
	role, _, _, _, _, _, err = openBoosterBox(context.Background(), s2, nil, svc2, 42, role, []byte("raw-pkg"), cmd160Plain(69, 1, 0), detRand)
	if err != nil {
		t.Fatalf("package box %d failed: %v", pkgBox, err)
	}
}

func cmd160ClientChoice(slot uint16, count uint32, dim0, dim1 byte, chosen ...uint32) []byte {
	p := make([]byte, 8+len(chosen)*4+4)
	binary.LittleEndian.PutUint16(p[0:2], slot)
	binary.LittleEndian.PutUint32(p[2:6], count)
	p[6] = dim0
	p[7] = dim1
	for i, c := range chosen {
		binary.LittleEndian.PutUint32(p[8+i*4:12+i*4], c)
	}
	return p
}

func TestOpenLv100EpicSelectionBox10333090MultiDim(t *testing.T) {
	// Box 10333090 has [booster category num] 2 16 5 (16 classes x 5 subclasses) with
	// 2-tuple [equipment] blocks. Previously 2D category blocks overwrote each other
	// keeping only subclass 4, causing choice 100401044 (dim0=0, dim1=0) to be refused.
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 76, Template: 10333090, Amount: 2},
	})
	// 1. Choose 100401044 from (dim0=0, dim1=0) — exact live capture failure case
	role, _, box, award, qty, applied, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-10333090-0-0"),
		cmd160ClientChoice(76, 1, 0, 0, 100401044), nil,
	)
	if err != nil || !applied || box != 10333090 || award != 100401044 || qty != 1 {
		t.Fatalf("10333090 (0,0)->100401044 failed: err=%v applied=%v box=%d award=%d qty=%d", err, applied, box, award, qty)
	}
	// 2. Choose 100401093 from (dim0=1, dim1=2) — verifies non-zero 2D category bytes [6..7]
	role, _, _, award2, _, applied2, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-10333090-1-2"),
		cmd160ClientChoice(76, 1, 1, 2, 100401093), nil,
	)
	if err != nil || !applied2 || award2 != 100401093 {
		t.Fatalf("10333090 (1,2)->100401093 failed: err=%v applied=%v award=%d", err, applied2, award2)
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Items) != 0 {
		t.Fatalf("expected both boxes consumed, remaining items: %+v", bag.Items)
	}
	if len(bag.Equipment) != 0 {
		t.Fatalf("talisman choices 100401044/100401093 must NOT land in ordinary equipment bag, got %+v", bag.Equipment)
	}
	got := map[uint32]bool{}
	for _, tl := range bag.Talismans {
		got[tl.Template] = true
	}
	if !got[100401044] || !got[100401093] {
		t.Fatalf("expected 100401044 and 100401093 in talisman bag (space 0x2b), got %+v", bag.Talismans)
	}
}

func TestOpenLinglongAndAttackEmblemBoxesRouteToEmblemTab(t *testing.T) {
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{
		{Slot: 79, Template: 490708983, Amount: 3}, // 玲珑徽章神秘礼盒
		{Slot: 80, Template: 490708986, Amount: 2}, // 玲珑徽章自选礼盒
		{Slot: 81, Template: 490708985, Amount: 1}, // 灿烂的徽章自选礼盒
	})

	// 1. Open 490708983 (single and multi-open) -> must land in 289..360 (never [throw] slot 79).
	seq := uint32(0)
	detRand := func(n uint32) uint32 {
		if n == 0 {
			return 0
		}
		v := seq % n
		seq++
		return v
	}
	role, _, box1, award1, qty1, applied1, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-490708983-1"), cmd160Plain(79, 1, 0), detRand,
	)
	if err != nil || !applied1 || box1 != 490708983 || qty1 != 1 || award1 < 490706338 || award1 > 490706360 {
		t.Fatalf("open 490708983 failed: err=%v applied=%v box=%d award=%d qty=%d", err, applied1, box1, award1, qty1)
	}
	role, _, _, award1b, _, applied1b, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-490708983-2"), cmd160Plain(79, 2, 0), detRand,
	)
	if err != nil || !applied1b || award1b < 490706338 || award1b > 490706360 {
		t.Fatalf("multi-open 490708983 failed: err=%v applied=%v award=%d", err, applied1b, award1b)
	}

	// 2. Open 490708986 (Linglong selection box) choosing 490706359 (Mag Atk) and 490706338 (STR).
	role, _, _, award2, _, applied2, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-490708986-359"), cmd160Choice(80, 1, 0, 490706359), detRand,
	)
	if err != nil || !applied2 || award2 != 490706359 {
		t.Fatalf("open 490708986->490706359 failed: err=%v applied=%v award=%d", err, applied2, award2)
	}
	role, _, _, award3, _, applied3, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-490708986-338"), cmd160Choice(80, 1, 0, 490706338), detRand,
	)
	if err != nil || !applied3 || award3 != 490706338 {
		t.Fatalf("open 490708986->490706338 failed: err=%v applied=%v award=%d", err, applied3, award3)
	}

	// 3. Open 490708985 (Glittering selection box) choosing 490706386 (Indep Atk).
	role, _, _, award4, _, applied4, err := openBoosterBox(
		context.Background(), s, nil, svc, 42, role, []byte("raw-490708985-386"), cmd160Choice(81, 1, 0, 490706386), detRand,
	)
	if err != nil || !applied4 || award4 != 490706386 {
		t.Fatalf("open 490708985->490706386 failed: err=%v applied=%v award=%d", err, applied4, award4)
	}

	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[uint32]uint32{}
	for _, it := range bag.Items {
		if it.Slot < inventory.EmblemSlotStart || it.Slot > inventory.EmblemSlotEnd {
			t.Fatalf("expected all opened items in emblem tab %d..%d, got misplaced item %+v", inventory.EmblemSlotStart, inventory.EmblemSlotEnd, it)
		}
		seen[it.Template] += it.Amount
	}
	if seen[490706359] != 1 || seen[490706338] < 1 || seen[490706386] != 1 {
		t.Fatalf("unexpected emblem counts in emblem tab: %+v", seen)
	}
}
