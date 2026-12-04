package inventory

import (
	"encoding/json"
	"testing"
)

func TestIsCloneAvatarTemplateAndEffectiveClone(t *testing.T) {
	for _, id := range []uint32{42601, 42603, 42605, 42607, 42609, 42611, 42613, 42615, 101600262} {
		if !IsCloneAvatarTemplate(id) {
			t.Fatalf("expected %d to be recognized as clone avatar", id)
		}
	}
	for _, id := range []uint32{0, 101550957, 101530876, 501590378, 501600810, 20002} {
		if IsCloneAvatarTemplate(id) {
			t.Fatalf("expected %d NOT to be recognized as clone avatar", id)
		}
	}

	bag := Bag{
		Version: "ordinary-bag-v1",
		Avatars: []BagEquipment{
			{Slot: 0, Template: 101530876},
		},
		WornAvatars: []BagEquipment{
			{Slot: 7, Template: 42613, CloneTemplate: 101530876},
		},
	}
	if got := bag.EffectiveCloneTemplate(bag.WornAvatars[0]); got != 101530876 {
		t.Fatalf("EffectiveCloneTemplate=%d want=101530876", got)
	}
	// If the copied source avatar disappears from the avatar bag, appearance reverts to transparent (0).
	bag.Avatars = nil
	if got := bag.EffectiveCloneTemplate(bag.WornAvatars[0]); got != 0 {
		t.Fatalf("EffectiveCloneTemplate without source in bag=%d want=0", got)
	}

	// ReadBag clears stale CloneTemplate on non-worn bag avatars and non-clone worn avatars.
	dirty, err := SaveBag(json.RawMessage(`{}`), Bag{
		Version: "ordinary-bag-v1",
		Avatars: []BagEquipment{
			{Slot: 0, Template: 42613, CloneTemplate: 101530876},
		},
		WornAvatars: []BagEquipment{
			{Slot: 7, Template: 101530876, CloneTemplate: 101550957},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	clean, err := ReadBag(dirty)
	if err != nil {
		t.Fatal(err)
	}
	if clean.Avatars[0].CloneTemplate != 0 || clean.WornAvatars[0].CloneTemplate != 0 {
		t.Fatalf("ReadBag did not sanitize stale clone templates: avatars=%+v worn=%+v", clean.Avatars, clean.WornAvatars)
	}
}
