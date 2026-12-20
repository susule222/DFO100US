package inventory

import (
	"dfolan/internal/catalog"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestOrdinaryEquipmentFame(t *testing.T) {
	if got := OrdinaryEquipmentFame(14, 10, 0, 0); got != 1 {
		t.Fatalf("Lv10 common coat fame=%d want=1", got)
	}
	if got := OrdinaryEquipmentFame(16, 15, 1, 0); got != 1 {
		t.Fatalf("Lv15 uncommon pants (棉布护腿) fame=%d want=1", got)
	}
	if got := OrdinaryEquipmentFame(20, 10, 1, 0); got != 1 {
		t.Fatalf("Lv10 uncommon bracelet fame=%d want=1", got)
	}
	if got := OrdinaryEquipmentFame(14, 100, 4, 0); got != 464 {
		t.Fatalf("Lv100 epic coat fame=%d want=464", got)
	}
	if got := OrdinaryEquipmentFame(14, 100, 7, 0); got != 580 {
		t.Fatalf("Lv100 mythic coat fame=%d want=580", got)
	}
	weap7 := OrdinaryEquipmentFame(12, 100, 4, 7)
	weap12 := OrdinaryEquipmentFame(12, 100, 4, 12)
	armor7 := OrdinaryEquipmentFame(14, 100, 4, 7)
	if !(weap7 > 464 && weap12 > weap7 && armor7 > 464 && weap7 > armor7) {
		t.Fatalf("unexpected upgrade fame ordering: weap7=%d weap12=%d armor7=%d", weap7, weap12, armor7)
	}
	// Amplified (1.00) must exceed Reinforced (0.90) at +10/+12 on Lv100 Epic weapon.
	amp10 := OrdinaryEquipmentFameEx(12, 100, 4, 10, true, 0)
	reinf10 := OrdinaryEquipmentFameEx(12, 100, 4, 10, false, 0)
	if !(amp10 > reinf10) {
		t.Fatalf("expected +10 amplified (%d) > +10 reinforced (%d)", amp10, reinf10)
	}
	// Separate upgrade (Refine 8 -> normal 13 on weapon) adds refine bonus when higher.
	ref8 := OrdinaryEquipmentFameEx(12, 100, 4, 0, false, 8)
	if !(ref8 > 464 && ref8 == OrdinaryEquipmentFame(12, 100, 4, 13)) {
		t.Fatalf("expected refine +8 fame (%d) to equal +13 reinforce (%d)", ref8, OrdinaryEquipmentFame(12, 100, 4, 13))
	}
	for _, nonOrdinary := range []uint16{0, 11, 13, 24, 26} {
		if got := OrdinaryEquipmentFame(nonOrdinary, 100, 4, 0); got != 0 {
			t.Fatalf("slot %d returned %d want 0", nonOrdinary, got)
		}
	}
}

func TestAvatarFame(t *testing.T) {
	cases := []struct {
		slot   uint16
		rarity int32
		want   uint32
	}{
		{8, 0, 69},  // skin
		{0, 0, 69},  // normal / advanced avatar
		{0, 1, 69},  // advanced avatar
		{0, 2, 88},  // rare / rare clone avatar (e.g. 稀有克隆装扮鞋 42615)
		{0, 3, 116}, // unique avatar
		{0, 4, 154},
	}
	for _, tc := range cases {
		if got := AvatarFame(tc.slot, tc.rarity); got != tc.want {
			t.Fatalf("AvatarFame(%d, %d) = %d, want %d", tc.slot, tc.rarity, got, tc.want)
		}
	}
}

func TestTalismanRuneAndInsigniaFame(t *testing.T) {
	if got := TalismanFame(100, 3); got != 185 {
		t.Fatalf("Lv100 Unique Talisman = %d want 185", got)
	}
	if got := TalismanFame(100, 2); got != 134 {
		t.Fatalf("Lv100 Rare Talisman = %d want 134", got)
	}
	if got := RuneFame(100, 3); got != 46 {
		t.Fatalf("Lv100 Unique Rune = %d want 46", got)
	}
	if got := RuneFame(95, 0); got != 15 {
		t.Fatalf("Lv95 Common Rune = %d want 15", got)
	}
	wantIns := [5]uint32{169, 177, 188, 205, 274}
	for r, want := range wantIns {
		if got := InsigniaFame(int32(r)); got != want {
			t.Fatalf("InsigniaFame(%d) = %d want %d", r, got, want)
		}
	}
}

func TestBagAdventurerFameCharacter48LoadoutAndFullSystems(t *testing.T) {
	cfg := filepath.Join("..", "..", "configs", "us100")
	loot, err := catalog.LoadLoot(filepath.Join(cfg, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	gear, err := LoadEquipmentCatalog(filepath.Join(cfg, "equipment.generated.json"), loot.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	// Character 48 live Lv.26 loadout from us100.db:
	//   - slot 12: 101010938 Neo Rental Katana (+7, linear [1..84, 85..95], rarity 3) -> at Lv.26 tier 6 = 4
	//   - slot 13: 500330547 Title ([fame table] title 3) -> 491
	//   - slot 26: 500990710 Creature ([fame table] creature 5) -> 731
	//   - slot 14: 100080927 Growth Epic Coat (linear [1..100], rarity 4) -> at Lv.26 tier 6 = 4
	//   - slots 15,16,17,19,20,21: 6 Lv.10..22 armors/accessories -> 6 * 1 = 6
	//   - worn avatars: skin 42215 (69) + aura 501590378 (209) + weapon avatar 501600810 (72) + 8 rare clones (8*88 = 704)
	bag := Bag{
		Version: "ordinary-bag-v1",
		Worn: []BagEquipment{
			{Slot: 12, Template: 101010938, RentalUntil: 9999999999},
			{Slot: 13, Template: 500330547},
			{Slot: 26, Template: 500990710, CreatureID: 1},
			{Slot: 14, Template: 100080927},
			{Slot: 15, Template: 15221},
			{Slot: 16, Template: 100110147},
			{Slot: 17, Template: 400290168},
			{Slot: 19, Template: 100310840},
			{Slot: 20, Template: 100310581},
			{Slot: 21, Template: 100320649},
		},
		WornAvatars: []BagEquipment{
			{Slot: 8, Template: 42215},
			{Slot: 9, Template: 501590378},
			{Slot: 10, Template: 501600810},
			{Slot: 0, Template: 42601, CloneTemplate: 101550957},
			{Slot: 1, Template: 42603, CloneTemplate: 101561096},
			{Slot: 2, Template: 42605, CloneTemplate: 101570856},
			{Slot: 3, Template: 42609, CloneTemplate: 101501116},
			{Slot: 4, Template: 42611, CloneTemplate: 101511276},
			{Slot: 5, Template: 42615, CloneTemplate: 101541032},
			{Slot: 6, Template: 42607, CloneTemplate: 101520917},
			{Slot: 7, Template: 42613, CloneTemplate: 101530876},
		},
	}
	wantLv26 := OrdinaryEquipmentFame(12, 26, 3, 7) + 491 + 731 + OrdinaryEquipmentFame(14, 26, 4, 0) + 6 + 69 + 209 + 72 + 8*88
	if got := gear.BagAdventurerFameAtLevel(bag, 26); got != wantLv26 {
		t.Fatalf("char 48 Lv.26 fame=%d want=%d", got, wantLv26)
	}
	// At Lv.100, growth epic coat (100080927) scales to 464 and rental katana (101010938) caps at Lv.95.
	wantLv100 := OrdinaryEquipmentFame(12, 95, 3, 7) + 491 + 731 + 464 + 6 + 69 + 209 + 72 + 8*88
	if got := gear.BagAdventurerFameAtLevel(bag, 100); got != wantLv100 {
		t.Fatalf("char 48 Lv.100 fame=%d want=%d", got, wantLv100)
	}
	// Verify AdventurerFame(state) reads "level" from JSON.
	invRaw, err := json.Marshal(bag)
	if err != nil {
		t.Fatal(err)
	}
	state100 := json.RawMessage(`{"level":100,"inventory":` + string(invRaw) + `}`)
	if got := gear.AdventurerFame(state100); got != wantLv100 {
		t.Fatalf("AdventurerFame(Lv100)=%d want=%d", got, wantLv100)
	}

	// Verify [add fame value] (+43 and -3), Artifact, Insignia, Talisman, and Equipped Rune (bound to worn talisman).
	extraBag := Bag{
		Version: "ordinary-bag-v1",
		Worn: []BagEquipment{
			{Slot: 14, Template: 100050884}, // Lv.100 rarity 2 coat (279) + addFame 43 = 322
			{Slot: 31, Template: 100380017}, // Common Insignia = 169
			{Slot: 33, Template: 100401044}, // Lv.100 Unique Talisman = 185
		},
		Runes: []BagItem{
			{Slot: EquippedRuneStart, Template: 10321814, Amount: 1},     // Lv.100 Unique Rune = 46 (under slot 33)
			{Slot: EquippedRuneStart + 3, Template: 10321814, Amount: 1}, // under empty slot 34 -> 0
		},
	}
	wantExtra := OrdinaryEquipmentFame(14, 100, 2, 0) + 43 + 169 + 185 + 46
	if got := gear.BagAdventurerFameAtLevel(extraBag, 100); got != wantExtra {
		t.Fatalf("extra systems fame=%d want=%d", got, wantExtra)
	}
}

func TestLoadEquipmentCatalogFromIsolatedAtelierDirLoadsFameFallback(t *testing.T) {
	cfg := filepath.Join("..", "..", "configs", "us100")
	loot, err := catalog.LoadLoot(filepath.Join(cfg, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	eqBytes, err := os.ReadFile(filepath.Join(cfg, "equipment.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Simulate -quest-equipment-catalog pointing to runtime/atelier-data/<hash>/equipment.json (no fame.generated.json.gz beside it).
	isoDir := t.TempDir()
	isoEq := filepath.Join(isoDir, "equipment.json")
	if err := os.WriteFile(isoEq, eqBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	gear, err := LoadEquipmentCatalog(isoEq, loot.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	if gear.FameEntryCount() < 100000 {
		t.Fatalf("expected fallback fame.generated.json.gz loaded (>100000 entries), got %d", gear.FameEntryCount())
	}

	// Verify swapping title 500330547 (491 fame) -> Royal Arad Pass Limited Title 100332587 (731 fame) yields +240 fame.
	bagOld := Bag{Worn: []BagEquipment{{Slot: 13, Template: 500330547}}}
	bagNew := Bag{Worn: []BagEquipment{{Slot: 13, Template: 100332587}}}
	oldFame := gear.BagAdventurerFameAtLevel(bagOld, 46)
	newFame := gear.BagAdventurerFameAtLevel(bagNew, 46)
	if oldFame != 491 || newFame != 731 || newFame-oldFame != 240 {
		t.Fatalf("title fame mismatch: old=%d (want 491) new=%d (want 731)", oldFame, newFame)
	}

	// Verify Lv.105 Mythic (100060787, addFame=1146 -> 580+1146), Lv.100 Growth Epic (100080927), and Creature (500990710 = 731) all contribute.
	fullBag := Bag{
		Worn: []BagEquipment{
			{Slot: 13, Template: 100332587}, // 731
			{Slot: 14, Template: 100080927}, // Lv.46 rarity 4 linear [1..100] -> tier 10
			{Slot: 15, Template: 100060787}, // Lv.105 rarity 7 addFame=1146
			{Slot: 26, Template: 500990710, CreatureID: 1},
		},
	}
	wantFull := uint32(731) + OrdinaryEquipmentFame(14, 46, 4, 0) + OrdinaryEquipmentFame(15, 105, 7, 0) + 1146 + 731
	if got := gear.BagAdventurerFameAtLevel(fullBag, 46); got != wantFull {
		t.Fatalf("fullBag fame=%d want=%d", got, wantFull)
	}
}
