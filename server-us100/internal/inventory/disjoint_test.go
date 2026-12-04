package inventory

import (
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"encoding/binary"
	"strings"
	"testing"
)

func TestSpacetimeAuraDisassemblyRefused(t *testing.T) {
	const id = catalog.SpacetimeFinalAura
	b := Bag{Version: "ordinary-bag-v1", Avatars: []BagEquipment{{Slot: 6, Template: id}}}
	next, _, deltas, err := DisjointBag(b, testDisjointCatalog(), protocol.DisjointRequest{
		Space: 1, DisassemblerID: 0xffff, Items: []protocol.DisjointItem{{Slot: 6, Template: id}},
	})
	if err == nil || !strings.Contains(err.Error(), "commemorative aura") || len(next.Avatars) != 1 || len(deltas) != 0 {
		t.Fatalf("expected an unchanged aura bag and no proceeds; got %+v %v %v", next.Avatars, deltas, err)
	}
}

func testDisjointCatalog() *EquipmentCatalog {
	return &EquipmentCatalog{
		index: map[uint32]EquipmentDefinition{
			20003: {
				ID: 20003,
				Fields: map[string][]pvf.Token{
					"[minimum level]": {{Type: 0, Value: 6}},
					"[rarity]":        {{Type: 0, Value: 0}},
				},
			},
			24002: {
				ID: 24002,
				Fields: map[string][]pvf.Token{
					"[minimum level]": {{Type: 0, Value: 10}},
					"[rarity]":        {{Type: 0, Value: 1}},
				},
			},
			101010374: {
				ID: 101010374,
				Fields: map[string][]pvf.Token{
					"[minimum level]": {{Type: 0, Value: 20}},
					"[rarity]":        {{Type: 0, Value: 2}},
				},
			},
			88001: {
				ID: 88001,
				Fields: map[string][]pvf.Token{
					"[minimum level]": {{Type: 0, Value: 50}},
					"[rarity]":        {{Type: 0, Value: 3}},
				},
			},
			99001: {
				ID: 99001,
				Fields: map[string][]pvf.Token{
					"[minimum level]": {{Type: 0, Value: 100}},
					"[rarity]":        {{Type: 0, Value: 4}},
				},
			},
			99006: {
				ID: 99006,
				Fields: map[string][]pvf.Token{
					"[minimum level]": {{Type: 0, Value: 100}},
					"[rarity]":        {{Type: 0, Value: 6}},
				},
			},
		},
	}
}

func TestDisjointBagRoutesCubesAndSoulsToFixedSlots363To374(t *testing.T) {
	cat := testDisjointCatalog()
	bag := Bag{
		Version: "ordinary-bag-v1",
		Items: []BagItem{
			{Slot: 121, Template: 10092947, Amount: 60},
		},
		Equipment: []BagEquipment{
			{Slot: 10, Template: 20003},     // Common Lv.6
			{Slot: 12, Template: 24002},     // Uncommon Lv.10
			{Slot: 14, Template: 101010374}, // Rare Lv.20
			{Slot: 15, Template: 99001},     // Untouched Epic
		},
	}
	req := protocol.DisjointRequest{
		Space:          0,
		DisassemblerID: 0xffff,
		Items: []protocol.DisjointItem{
			{Slot: 10, Template: 20003},
			{Slot: 12, Template: 24002},
			{Slot: 14, Template: 101010374},
		},
	}
	got, rewards, deltas, err := DisjointBag(bag, cat, req)
	if err != nil {
		t.Fatalf("DisjointBag failed: %v", err)
	}
	if len(got.Equipment) != 1 || got.Equipment[0].Slot != 15 {
		t.Fatalf("expected only slot 15 remaining, got %+v", got.Equipment)
	}
	if len(got.Items) != 1 || got.Items[0].Template != 10092947 {
		t.Fatalf("ordinary material bag should not receive cubes/souls, got %+v", got.Items)
	}
	if deltas[GoldCubeFragmentID] != 0 {
		t.Fatalf("Common/Uncommon/Rare must NOT yield Gold Cube Fragments, got %d", deltas[GoldCubeFragmentID])
	}
	if deltas[CommonSoulID] != 1 || deltas[UncommonSoulID] != 1 || deltas[RareSoulID] != 1 {
		t.Fatalf("unexpected soul yields for Common/Uncommon/Rare: %+v", deltas)
	}
	for _, r := range rewards {
		if r.Slot < 363 || r.Slot > 374 {
			t.Fatalf("reward slot %d out of Space 0 fixed warehouse range 363..374 (template=%d)", r.Slot, r.Template)
		}
		if wantSlot, ok := AccountCubeSoulSlot(r.Template); !ok || wantSlot != r.Slot {
			t.Fatalf("reward slot mismatch for template %d: got %d want %d", r.Template, r.Slot, wantSlot)
		}
		if deltas[r.Template] != r.Count {
			t.Fatalf("delta mismatch for template %d: deltas=%d reward=%d", r.Template, deltas[r.Template], r.Count)
		}
	}
	if rewards[0].Template != ClearCubeFragmentID || rewards[0].Slot != 367 {
		t.Fatalf("first reward = %+v, want ClearCubeFragmentID at slot 367", rewards[0])
	}
}

func TestDisjointBagRaritiesUniqueEpicLegendaryAndAvatar(t *testing.T) {
	cat := testDisjointCatalog()
	for _, tc := range []struct {
		name     string
		space    byte
		tpl      uint32
		wantSoul uint32
		wantGold uint32
	}{
		{"unique-lv50", 0, 88001, UniqueSoulID, 2},
		{"epic-lv100", 0, 99001, EpicSoulID, 6},
		{"legendary-lv100", 0, 99006, LegendarySoulID, 5},
		{"avatar", 1, 101500010, 0, 5},
	} {
		bag := Bag{Version: "ordinary-bag-v1"}
		if tc.space == 0 {
			bag.Equipment = []BagEquipment{{Slot: 9, Template: tc.tpl}}
		} else {
			bag.Avatars = []BagEquipment{{Slot: 1, Template: tc.tpl}}
		}
		slot := uint16(9)
		if tc.space == 1 {
			slot = 1
		}
		_, _, deltas, err := DisjointBag(bag, cat, protocol.DisjointRequest{
			Space:          tc.space,
			DisassemblerID: 0xffff,
			Items:          []protocol.DisjointItem{{Slot: slot, Template: tc.tpl}},
		})
		if err != nil {
			t.Fatalf("%s: DisjointBag failed: %v", tc.name, err)
		}
		if deltas[GoldCubeFragmentID] != tc.wantGold {
			t.Fatalf("%s: gold cube = %d, want %d", tc.name, deltas[GoldCubeFragmentID], tc.wantGold)
		}
		if tc.wantSoul != 0 && deltas[tc.wantSoul] != 1 {
			t.Fatalf("%s: soul %d = %d, want 1", tc.name, tc.wantSoul, deltas[tc.wantSoul])
		}
	}
}

func TestDisjointBagRefusesRentalSafetyLockedImpossibleAndMissingSlot(t *testing.T) {
	cat := testDisjointCatalog()
	rentalBag := Bag{
		Version:   "ordinary-bag-v1",
		Equipment: []BagEquipment{{Slot: 10, Template: 20003, RentalUntil: 9999999999}},
	}
	if _, _, _, err := DisjointBag(rentalBag, cat, protocol.DisjointRequest{
		Space: 0, DisassemblerID: 0xffff, Items: []protocol.DisjointItem{{Slot: 10, Template: 20003}},
	}); err == nil {
		t.Fatal("expected rental equipment disassembly to be refused")
	}

	lockedBag := Bag{
		Version:   "ordinary-bag-v1",
		Equipment: []BagEquipment{{Slot: 10, Template: 20003, ItemLock: 1}},
	}
	if _, _, _, err := DisjointBag(lockedBag, cat, protocol.DisjointRequest{
		Space: 0, DisassemblerID: 0xffff, Items: []protocol.DisjointItem{{Slot: 10, Template: 20003}},
	}); err == nil {
		t.Fatal("expected safety-locked equipment disassembly to be refused")
	}

	impossibleBag := Bag{
		Version:   "ordinary-bag-v1",
		Equipment: []BagEquipment{{Slot: 10, Template: 777777}},
	}
	impossibleLookup := func(tpl uint32) (DisjointEquipmentMeta, bool) {
		if tpl == 777777 {
			return DisjointEquipmentMeta{Level: 100, Rarity: 4, Impossible: true}, true
		}
		return DisjointEquipmentMeta{}, false
	}
	if _, _, _, err := DisjointBagWithMeta(impossibleBag, cat, impossibleLookup, protocol.DisjointRequest{
		Space: 0, DisassemblerID: 0xffff, Items: []protocol.DisjointItem{{Slot: 10, Template: 777777}},
	}); err == nil {
		t.Fatal("expected impossible disjoint equipment to be refused")
	}

	if _, _, _, err := DisjointBag(Bag{Version: "ordinary-bag-v1"}, cat, protocol.DisjointRequest{
		Space: 0, DisassemblerID: 0xffff, Items: []protocol.DisjointItem{{Slot: 10, Template: 20003}},
	}); err == nil {
		t.Fatal("expected missing equipment slot to be refused")
	}
}

func TestMergeAccountCubeSoulRowsOrderAndDedup(t *testing.T) {
	base := [][protocol.CurrentItemRecordSize]byte{
		protocol.OrdinaryItem(0, 0, 5000),
		protocol.OrdinaryItem(9, 20003, 1),
	}
	totals := map[uint32]uint32{
		EpicSoulID:          2,
		ClearCubeFragmentID: 45,
		10300000:            12, // EpicPiece (NOT a cube/soul slot) -> ignored
		GoldCubeFragmentID:  0,  // Zero -> ignored
	}
	merged := MergeAccountCubeSoulRows(base, totals)
	if len(merged) != 4 {
		t.Fatalf("len(merged) = %d, want 4", len(merged))
	}
	slots := make([]uint16, len(merged))
	for i, r := range merged {
		slots[i] = binary.LittleEndian.Uint16(r[:2])
	}
	wantSlots := []uint16{0, 9, 367, 374}
	for i := range wantSlots {
		if slots[i] != wantSlots[i] {
			t.Fatalf("slots = %v, want %v", slots, wantSlots)
		}
	}
}
