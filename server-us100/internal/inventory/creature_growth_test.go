package inventory

import (
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"testing"
)

func TestCreatureGrowthStockThresholdsAndCaps(t *testing.T) {
	for _, tt := range []struct {
		template, exp, wantEXP uint32
		level                  byte
	}{
		{500990710, 0, 0, 1},
		{500990710, 1, 1, 1},
		{500990710, 2, 2, 2},
		{500990710, 4, 4, 2},
		{500990710, 5, 5, 3},
		{500990710, 517, 517, 25},
		{500990710, 3293, 3293, 49},
		{500990710, 3294, 3294, 50},
		{500990710, ^uint32(0), 3294, 50},
		{63160, 400, 196, 16},
		{63023, 400, 315, 20},
		{63001, 0, 315, 20},
		{63002, 0, 918, 32},
	} {
		got := creatureInfoEntry(BagEquipment{Template: tt.template, CreatureID: 1, CreatureEXP: tt.exp})
		if got.Exp != tt.wantEXP || got.Level != tt.level {
			t.Fatalf("pet %d EXP %d: got %+v, want EXP=%d LV=%d", tt.template, tt.exp, got, tt.wantEXP, tt.level)
		}
	}
}

func TestCreatureExperienceStaysOnItemThroughPetSwap(t *testing.T) {
	const template = 500990710
	state, err := SaveBag(json.RawMessage(`{}`), Bag{
		Version: "ordinary-bag-v1",
		Worn: []BagEquipment{
			{Slot: WornCreatureSlot, Template: template, CreatureID: 1, CreatureEXP: 3293},
			{Slot: WornCreatureSkinSlot, Template: template, CreatureID: 2},
		},
		Creatures: []BagEquipment{{Slot: 0, Template: template, CreatureID: 3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	state, got, err := GrowEquippedCreature(state, 20)
	if err != nil || state == nil || got.Exp != 3294 || got.Level != 50 {
		t.Fatalf("did not clamp at max level: %+v err=%v", got, err)
	}
	if next, _, err := GrowEquippedCreature(state, 1); err != nil || next != nil {
		t.Fatalf("max level pet should not change: %v %s", err, next)
	}
	s := &WearService{Catalog: &EquipmentCatalog{}}
	req := protocol.ItemMoveRequest{SourceList: protocol.CreatureSpace, SourceSlot: 0, DestinationList: 3, DestinationSlot: WornCreatureSlot, Selection: 0xffffffff}
	state, err = s.MoveOrdinary(storage.Character{State: state}, req)
	if err != nil {
		t.Fatal(err)
	}
	state, got, err = GrowEquippedCreature(state, 2)
	if err != nil || state == nil || got.InstanceID != 3 || got.Exp != 2 || got.Level != 2 {
		t.Fatalf("newly equipped pet didn't earn its own EXP: %+v err=%v", got, err)
	}
	bag, err := ReadBag(state)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Creatures) != 1 || bag.Creatures[0].CreatureID != 1 || bag.Creatures[0].CreatureEXP != 3294 {
		t.Fatalf("unequipped pet lost its own EXP: %+v", bag.Creatures)
	}
	for _, item := range bag.Worn {
		if item.Slot == WornCreatureSkinSlot && item.CreatureEXP != 0 {
			t.Fatalf("skin incorrectly earned EXP: %+v", item)
		}
	}
	// Neither spare pets nor an equipped skin can earn XP alone.
	bag.Worn = []BagEquipment{{Slot: WornCreatureSkinSlot, Template: template, CreatureID: 2}}
	state, err = SaveBag(state, bag)
	if err != nil {
		t.Fatal(err)
	}
	if next, _, err := GrowEquippedCreature(state, 1); err != nil || next != nil {
		t.Fatalf("awarded XP without a physical worn pet: %s %v", next, err)
	}
}
