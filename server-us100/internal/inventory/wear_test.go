package inventory

import (
	"bytes"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"strings"
	"testing"
)

func wearFixture(t *testing.T) (*WearService, storage.Character) {
	t.Helper()
	c, e := catalog.LoadCharacters("../../configs/characters.next25.json")
	if e != nil {
		t.Fatal(e)
	}
	eq, e := LoadEquipmentCatalog("../../configs/equipment.current35.json", c.Source.Checksum)
	if e != nil {
		t.Fatal(e)
	}
	rules, e := LoadWearRules("../../configs/equipment-wear.current35.json", c.Source.Checksum)
	if e != nil {
		t.Fatal(e)
	}
	bagRules, e := LoadBagRules("../../configs/inventory.next29.json")
	if e != nil {
		t.Fatal(e)
	}
	b := Bag{Version: "ordinary-bag-v1", Gold: 345, Equipment: []BagEquipment{{Slot: 9, Template: 20002}, {Slot: 10, Template: 24002}}}
	raw, e := SaveBag(json.RawMessage(`{"level":6,"advancement":0,"quest_marker":3146}`), b)
	if e != nil {
		t.Fatal(e)
	}
	return &WearService{Catalog: eq, Professions: c, BagRules: bagRules, Rules: rules}, storage.Character{Profession: 0, ConfigVersion: c.Source.Checksum, State: raw}
}

func TestWearUnequipPreservesAssetsAndOtherModules(t *testing.T) {
	s, role := wearFixture(t)
	r := protocol.ItemMoveRequest{SourceSlot: 9, SourceItem: 20002, DestinationList: 3, DestinationSlot: 19, Count: 1, Selection: 0xffffffff}
	raw, e := s.MoveOrdinary(role, r)
	if e != nil {
		t.Fatal(e)
	}
	b, e := ReadBag(raw)
	if e != nil || len(b.Equipment) != 1 || len(b.Worn) != 1 || b.Worn[0].Template != 20002 || b.Worn[0].Slot != 19 || b.Gold != 345 {
		t.Fatal(b, e)
	}
	role.State = raw
	// Native empty-source right-click unequip: bag9 empty, worn19 occupied.
	r.SourceItem = 0
	r.DestinationItem = 20002
	raw, e = s.MoveOrdinary(role, r)
	if e != nil {
		t.Fatal(e)
	}
	b, e = ReadBag(raw)
	if e != nil || len(b.Equipment) != 2 || len(b.Worn) != 0 || b.Gold != 345 {
		t.Fatal(b, e)
	}
	var state map[string]json.RawMessage
	json.Unmarshal(raw, &state)
	if string(state["quest_marker"]) != "3146" || string(state["level"]) != "6" {
		t.Fatal("unrelated progress changed")
	}
}

func TestWearRejectsWrongSlotStaleIdentityAndBulk(t *testing.T) {
	s, role := wearFixture(t)
	base := protocol.ItemMoveRequest{SourceSlot: 9, SourceItem: 20002, DestinationList: 3, DestinationSlot: 19, Count: 1, Selection: 0xffffffff}
	for _, change := range []func(*protocol.ItemMoveRequest){func(r *protocol.ItemMoveRequest) { r.DestinationSlot = 20 }, func(r *protocol.ItemMoveRequest) { r.SourceItem = 12345 }, func(r *protocol.ItemMoveRequest) { r.Count = 2 }, func(r *protocol.ItemMoveRequest) { r.SourceList = 12 }, func(r *protocol.ItemMoveRequest) { r.Extra = 1 }} {
		r := base
		change(&r)
		before := append([]byte(nil), role.State...)
		if _, e := s.MoveOrdinary(role, r); e == nil {
			t.Fatal("invalid wear accepted", r)
		}
		if !bytes.Equal(before, role.State) {
			t.Fatal("refusal mutated state")
		}
	}
}

func TestWornBootstrapMatchesNativeReader(t *testing.T) {
	s, role := wearFixture(t)
	raw, e := s.MoveOrdinary(role, protocol.ItemMoveRequest{SourceSlot: 9, SourceItem: 20002, DestinationList: 3, DestinationSlot: 19, Count: 1, Selection: 0xffffffff})
	if e != nil {
		t.Fatal(e)
	}
	body, e := WornPayload(raw)
	if e != nil {
		t.Fatal(e)
	}
	// US224: list 3, u16 count, 177-byte ordinary record (no avatar extras).
	if len(body) != 180 || body[0] != 3 || body[1] != 1 || body[3] != 19 {
		t.Fatal("worn packet layout", len(body))
	}
	if _, e = ReadBag(raw); e != nil {
		t.Fatal(e)
	}
}

func TestWearAvatarMoveExpandedCapacity(t *testing.T) {
	s, role := wearFixture(t)
	req := protocol.ItemMoveRequest{
		SourceList:      1,
		SourceSlot:      285,
		SourceItem:      114550006,
		DestinationList: 3,
		DestinationSlot: 0,
		Count:           1,
		Selection:       0xffffffff,
	}

	// ExpandedAvatarSlots == 8 (capacity 288): avatar at slot 285 equips cleanly to worn slot 0.
	expBag := Bag{
		Version:             "ordinary-bag-v1",
		ExpandedAvatarSlots: 8,
		Avatars:             []BagEquipment{{Slot: 285, Template: 114550006}},
	}
	rawExp, err := SaveBag(json.RawMessage(`{"level":1}`), expBag)
	if err != nil {
		t.Fatal(err)
	}
	roleExp := role
	roleExp.State = rawExp
	afterWear, err := s.MoveOrdinary(roleExp, req)
	if err != nil {
		t.Fatalf("expected expanded avatar move from slot 285 to succeed, got: %v", err)
	}
	gotExp, err := ReadBag(afterWear)
	if err != nil || len(gotExp.Avatars) != 0 || len(gotExp.WornAvatars) != 1 || gotExp.WornAvatars[0].Template != 114550006 {
		t.Fatalf("unexpected expanded bag after wear: %+v err=%v", gotExp, err)
	}

	// ExpandedAvatarSlots == 0 (capacity 280): slot 285 must fail with "slot outside avatar bag".
	unexpBag := Bag{
		Version:     "ordinary-bag-v1",
		WornAvatars: []BagEquipment{{Slot: 0, Template: 114550006}},
	}
	rawUnexp, err := SaveBag(json.RawMessage(`{"level":1}`), unexpBag)
	if err != nil {
		t.Fatal(err)
	}
	roleUnexp := role
	roleUnexp.State = rawUnexp
	_, err = s.MoveOrdinary(roleUnexp, protocol.ItemMoveRequest{
		SourceList:      3,
		SourceSlot:      0,
		SourceItem:      114550006,
		DestinationList: 1,
		DestinationSlot: 285,
		Count:           1,
		Selection:       0xffffffff,
	})
	if err == nil || !strings.Contains(err.Error(), "slot outside avatar bag") {
		t.Fatalf("expected \"slot outside avatar bag\" error without expansion, got: %v", err)
	}
}
