package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func loadWisdomFragmentFixture(t *testing.T, c catalog.DungeonCatalog, admission catalog.WisdomAdmissionSpec) catalog.WisdomFragmentSpec {
	t.Helper()
	dir := os.Getenv("US100_TEST_WISDOM_LOOT_SOURCE")
	if dir == "" {
		t.Skip("original Wisdom fragment source required")
	}
	base := filepath.Join(dir, "items", "02-10313459.stk")
	raw, err := os.ReadFile(base + ".bin")
	s := catalog.ScriptRecord{Path: "stackable/10313001/10313459.stk", SHA256: "64539c1c09bd67d5e1aa8cccee6ff0085198224f9ba39f299b48a3cf5d540d0e"}
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != s.SHA256 {
		t.Fatalf("unverified original Wisdom fragment material: %v", err)
	}
	cells, err := os.ReadFile(base + ".tokens.json")
	if err != nil || json.Unmarshal(cells, &s.Cells) != nil {
		t.Fatalf("invalid Wisdom fragment cells: %v", err)
	}
	spec, err := catalog.ParseHistoricalWisdomFragment(admission, c.Dungeons[catalog.WisdomDungeonID].Script, s)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestWisdomFragmentFitsOnlyOriginalTerminalMaterial(t *testing.T) {
	c, admission := loadWisdomAdmissionFixture(t)
	p := loadWisdomFragmentFixture(t, c, admission)
	if p.Item().ID != catalog.WisdomCrystalFragment || !p.Item().RewardOnly || p.Source() != admission.Source() {
		t.Fatalf("material identity changed: %+v", p.Item())
	}
	fake := p.Item().Script
	fake.Path = "stackable/10314001/10314858.stk"
	if _, err := catalog.ParseHistoricalWisdomFragment(admission, c.Dungeons[catalog.WisdomDungeonID].Script, fake); err == nil {
		t.Fatal("display marker treated as approved loot")
	}
	if _, err := encodeWisdomReplaySceneDrop(storage.WisdomReplayDrop{Object: 7100, Template: p.Item().ID, Amount: 2}, 1); err == nil {
		t.Fatal("unverified quantity passed scene gate")
	}
}

func verifyWisdomFragmentReplay(t *testing.T, f passFlowFixture, c catalog.DungeonCatalog, admission catalog.WisdomAdmissionSpec,
	scope events.WisdomTerminalScope, clear events.WisdomTerminalClear,
) {
	t.Helper()
	p := loadWisdomFragmentFixture(t, c, admission)
	rules, err := inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	bounds := rules.Slots["[material]"]
	// Use the real category width and make the last slot the only one that
	// can be freed for the reward. Ordinary currency and other bag data stay.
	fill := func(free bool) func(storage.Character) (json.RawMessage, json.RawMessage, error) {
		return func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, err := inventory.ReadBag(c.State)
			if err != nil {
				return nil, nil, err
			}
			if free {
				bag.Items = slices.DeleteFunc(bag.Items, func(item inventory.BagItem) bool { return item.Slot == bounds[1] })
			} else {
				for i := bounds[0]; i <= bounds[1]; i++ {
					bag.Items = append(bag.Items, inventory.BagItem{Slot: i, Template: catalog.WisdomNormalStone, Amount: 1})
				}
				bag.Gold = 93
			}
			raw, err := inventory.SaveBag(c.State, bag)
			return raw, json.RawMessage(`{}`), err
		}
	}
	if _, _, err := f.store.CommitCharacterEvent(ctx, scope.Account, scope.Role, scope.Source, "wisdom-material-fill", "wisdom-replay", fill(false)); err != nil {
		t.Fatal(err)
	}
	const object = 7100
	got, err := f.store.StageWisdomReplayFragment(ctx, p, clear, object)
	if err != nil || got.PickedInto != 0 {
		t.Fatalf("ground staging failed: %+v %v", got, err)
	}
	if row, err := encodeWisdomReplaySceneDrop(got, 15); err != nil || binary.LittleEndian.Uint32(row) != object ||
		binary.LittleEndian.Uint32(row[6:]) != catalog.WisdomCrystalFragment || binary.LittleEndian.Uint32(row[10:]) != 1 ||
		binary.LittleEndian.Uint16(row[len(row)-2:]) != 15 {
		t.Fatalf("expected supported ordinary scene item fields: %x %v", row, err)
	}
	if _, err := f.store.StageWisdomReplayFragment(ctx, p, clear, object+1); err == nil {
		t.Fatal("restaged an already issued ground object")
	}
	pick := func(who events.WisdomTerminalScope, target uint32) (storage.Character, storage.WisdomReplayDrop, bool, error) {
		return f.store.PickupWisdomReplayFragment(ctx, p, who, target, grantWisdomReplayFragment(rules))
	}
	rev := f.store.Database().Revision()
	other := scope
	other.Room = catalog.WisdomDungeonStart
	if _, _, ok, err := pick(other, object); ok || err == nil {
		t.Fatal("different room picked the fragment")
	}
	other = scope
	other.Run = "12345678901234567890123456789012"
	if _, _, ok, err := pick(other, object); ok || err == nil {
		t.Fatal("different run picked the fragment")
	}
	other = scope
	other.Account++
	if _, _, ok, err := pick(other, object); ok || err == nil {
		t.Fatal("different account picked the fragment")
	}
	if _, _, ok, err := pick(scope, object+1); ok || err == nil {
		t.Fatal("unissued scene object picked")
	}
	if _, _, ok, err := pick(scope, object); ok || err == nil || rev != f.store.Database().Revision() {
		t.Fatal("full bag removed the drop or changed inventory")
	}
	current, err := f.store.LiveCharacter(scope.Account, scope.Role)
	if err != nil {
		t.Fatal(err)
	}
	current.WireID = 15
	wrong := current
	wrong.ID++
	if _, _, err := stageWisdomReplayPickupScene(ctx, f.store, p, rules, clear, wrong, object); err == nil {
		t.Fatal("non-owner staged the ground row")
	}
	scene, row, err := stageWisdomReplayPickupScene(ctx, f.store, p, rules, clear, current, object)
	if err != nil || len(row) < 18 || binary.LittleEndian.Uint32(row) != object ||
		binary.LittleEndian.Uint16(row[len(row)-2:]) != current.WireID {
		t.Fatalf("could not recover the same scene row: %x %v", row, err)
	}
	request := func(target uint32) []byte {
		wire := make([]byte, 24) // 21 plaintext bytes plus native zero padding
		binary.LittleEndian.PutUint32(wire, target)
		copy(wire[6:], []byte{145, 0, 170, 0, 0, 0, 139, 0, 182, 0})
		wire[20] = 1
		return wire
	}
	refused := func(active events.WisdomTerminalScope, role storage.Character, data []byte) {
		t.Helper()
		saved, plan, err := scene.pickup(ctx, active, role, data)
		if err == nil || len(plan) != 0 || !bytes.Equal(saved.State, role.State) || saved.WireID != role.WireID {
			t.Fatalf("expected unchanged session and no success packets: %+v %v", plan, err)
		}
	}
	other = scope
	other.Room = catalog.WisdomDungeonStart
	refused(other, current, request(object))
	other = scope
	other.Run = "12345678901234567890123456789012"
	refused(other, current, request(object))
	wrong = current
	wrong.WireID++
	refused(scope, wrong, request(object))
	refused(scope, current, request(object+1))
	bad := request(object)
	bad[23] = 1
	refused(scope, current, bad)
	refused(scope, current, request(object)) // full material tab
	if rev != f.store.Database().Revision() {
		t.Fatal("rejected CMD43 changed storage")
	}
	if _, _, err := f.store.CommitCharacterEvent(ctx, scope.Account, scope.Role, scope.Source, "wisdom-material-free", "wisdom-replay", fill(true)); err != nil {
		t.Fatal(err)
	}
	role, plan, err := scene.pickup(ctx, scope, current, request(object))
	if err != nil || role.WireID != current.WireID {
		t.Fatalf("retry did not award the saved fragment to the active actor: %v", err)
	}
	update := verifyWisdomReplayPickupPlan(t, plan, object, current.WireID, bounds[1])
	bag, err := inventory.ReadBag(role.State)
	if err != nil || bag.Gold != 93 || len(bag.Items) != int(bounds[1]-bounds[0]+1) {
		t.Fatalf("wrong bag after pickup: %+v %v", bag, err)
	}
	count := 0
	for _, row := range bag.Items {
		if row.Template == catalog.WisdomCrystalFragment {
			if row.Slot != bounds[1] || row.Amount != 1 {
				t.Fatalf("unexpected fragment award: %+v", row)
			}
			count++
		}
	}
	if count != 1 {
		t.Fatal("missing or duplicate material")
	}
	rev = f.store.Database().Revision()
	if _, replay, err := scene.pickup(ctx, scope, role, request(object)); err != nil ||
		len(replay) != 2 || replay[0].Kind != 1 || replay[0].ID != 43 || !bytes.Equal(replay[0].Payload, []byte{1}) ||
		replay[1].Kind != 0 || replay[1].ID != 14 || !bytes.Equal(replay[1].Payload, update) ||
		rev != f.store.Database().Revision() {
		t.Fatal("repeated pickup rewrote storage or repeated the NOTI39 removal")
	}
	if _, row, err := stageWisdomReplayPickupScene(ctx, f.store, p, rules, clear, role, object); err != nil || len(row) != 0 {
		t.Fatal("already picked object was re-announced")
	}
}

func verifyWisdomReplayPickupPlan(t *testing.T, plan []outboundPacket, object uint32, actor, slot uint16) []byte {
	t.Helper()
	if len(plan) != 3 || plan[0].Kind != 1 || plan[0].ID != 43 || !bytes.Equal(plan[0].Payload, []byte{1}) ||
		plan[1].Kind != 0 || plan[1].ID != 39 || plan[2].Kind != 0 || plan[2].ID != 14 {
		t.Fatalf("wrong packet order, kind or ID: %+v", plan)
	}
	removed := plan[1].Payload
	if len(removed) != 19 || binary.LittleEndian.Uint32(removed) != object ||
		binary.LittleEndian.Uint16(removed[4:]) != actor || binary.LittleEndian.Uint16(removed[14:]) != actor ||
		binary.LittleEndian.Uint16(removed[16:]) != slot || removed[18] != 0 {
		t.Fatalf("wrong ordinary NOTI39 payload: %x", removed)
	}
	update := plan[2].Payload
	const ordinaryWireSize = 0xb1
	if len(update) < 3 || update[0] != 0 || len(update) != 3+ordinaryWireSize*int(binary.LittleEndian.Uint16(update[1:])) {
		t.Fatal("malformed NOTI14 inventory layout")
	}
	fragmentRows := 0
	for at := 3; at < len(update); at += ordinaryWireSize {
		item := update[at : at+ordinaryWireSize]
		if binary.LittleEndian.Uint32(item[2:]) == catalog.WisdomCrystalFragment {
			if binary.LittleEndian.Uint16(item) != slot || binary.LittleEndian.Uint32(item[6:]) != 1 {
				t.Fatalf("wrong fragment row in NOTI14: %x", item[:10])
			}
			fragmentRows++
		}
	}
	if fragmentRows != 1 {
		t.Fatalf("NOTI14 wrote %d fragment rows", fragmentRows)
	}
	return update
}
