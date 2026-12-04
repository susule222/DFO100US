package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func decodeUS224InventoryUpdateRows(t *testing.T, payload []byte) [][0xb1]byte {
	t.Helper()
	// US224InventoryUpdate: u8 space (=0), u16 count, count * 0xb1 (177) byte rows.
	const wireRowSize = 0xb1
	if len(payload) < 3 || payload[0] != 0 {
		t.Fatalf("unexpected NOTI 14 Space 0 header: len=%d bytes=%x", len(payload), payload)
	}
	cnt := int(binary.LittleEndian.Uint16(payload[1:3]))
	if len(payload) != 3+cnt*wireRowSize {
		t.Fatalf("unexpected NOTI 14 payload len=%d for count=%d", len(payload), cnt)
	}
	rows := make([][wireRowSize]byte, cnt)
	for i := 0; i < cnt; i++ {
		copy(rows[i][:], payload[3+i*wireRowSize:3+(i+1)*wireRowSize])
	}
	return rows
}

func TestMagicSealUnsealFlow(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "magic_seal.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "ms-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "b8c2aa2dc300b42769590bbfe5605fe6b2fd84a8f43e8ea5302fb2bac7ff02d0"

	// Bag matches screenshot items at slots 14, 15, 16 plus a locked magic seal at 17,
	// non-magic-seal equip at 18, and scroll stack at slot 65.
	bag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Equipment: []inventory.BagEquipment{
			{Slot: 14, Template: 100310840},               // Copper Necklace (amulet)
			{Slot: 15, Template: 100310581},               // Bracelet (wrist)
			{Slot: 16, Template: 100320649},               // Ring (ring)
			{Slot: 17, Template: 100310840, ItemLock: 1},  // Safety locked
			{Slot: 18, Template: 100380017},               // Non-magic-seal item
		},
		Items: []inventory.BagItem{
			{Slot: 65, Template: 590001234, Amount: 1},
		},
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"advancement":1}`), bag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "SealBreaker",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    acctID,
		role:       role,
		characters: &character.Service{Store: store},
	}

	group1003 := map[byte]bool{
		96: true, 100: true, 101: true, 102: true, 103: true, 104: true, 105: true,
		117: true, 118: true, 119: true, 120: true, 130: true, 131: true, 132: true, 133: true, 134: true,
	}
	prng := rand.New(rand.NewSource(42))
	detRnd := func(n int) int {
		if n <= 1 {
			return 0
		}
		return prng.Intn(n)
	}

	// 1. Live captured payloads for slots 14, 15, 16.
	captured := []struct {
		slot    uint16
		tmpl    uint32
		hexBody string
	}{
		{14, 100310840, "0e00ffff00000000"},
		{15, 100310581, "0f00ffff00000000"},
		{16, 100320649, "1000ffff00000000"},
	}
	for _, tc := range captured {
		raw, err := hex.DecodeString(tc.hexBody)
		if err != nil {
			t.Fatal(err)
		}
		pkts, err := w.handleUnsealMagicSealWithRNG(ctx, raw, raw, detRnd)
		if err != nil {
			t.Fatalf("unseal slot %d (%d) failed: %v", tc.slot, tc.tmpl, err)
		}
		if len(pkts) != 1 || pkts[0].Kind != 0 || pkts[0].ID != 14 {
			t.Fatalf("unexpected pkts for slot %d: %+v", tc.slot, pkts)
		}
		rows := decodeUS224InventoryUpdateRows(t, pkts[0].Payload)
		if len(rows) != 1 {
			t.Fatalf("expected 1 row in NOTI 14, got %d", len(rows))
		}
		row := rows[0]
		if gotSlot := binary.LittleEndian.Uint16(row[0:2]); gotSlot != tc.slot {
			t.Fatalf("row slot=%d want %d", gotSlot, tc.slot)
		}
		if gotTmpl := binary.LittleEndian.Uint32(row[2:6]); gotTmpl != tc.tmpl {
			t.Fatalf("row template=%d want %d", gotTmpl, tc.tmpl)
		}
		optCnt := row[protocol.MagicSealOptionCountOffset]
		if optCnt < 1 || optCnt > 3 {
			t.Fatalf("slot %d optionCount=%d want 1..3", tc.slot, optCnt)
		}
		seenIDs := map[byte]bool{}
		for i := 0; i < int(optCnt); i++ {
			id := row[protocol.MagicSealOptionIDsOffset+i]
			r1 := row[protocol.MagicSealOptionRatio1Offset+i]
			r2 := row[protocol.MagicSealOptionRatio2Offset+i]
			if !group1003[id] {
				t.Fatalf("slot %d option[%d]=%d not in PVF group 1003", tc.slot, i, id)
			}
			if seenIDs[id] {
				t.Fatalf("slot %d duplicate option ID %d", tc.slot, id)
			}
			seenIDs[id] = true
			if r1 < 10 || r1 > 100 || r2 < 10 || r2 > 100 {
				t.Fatalf("slot %d option[%d] ratios=(%d,%d) out of [10..100]", tc.slot, i, r1, r2)
			}
		}
		if row[protocol.MagicSealRerollCountOffset] != 0 {
			t.Fatalf("rerollCount=%d want 0", row[protocol.MagicSealRerollCountOffset])
		}
		if row[protocol.MagicSealExtraIndexOffset] != protocol.MagicSealExtraNone {
			t.Fatalf("extraIndex=0x%02x want 0xff", row[protocol.MagicSealExtraIndexOffset])
		}
	}

	// 2. Verify DB persistence across reload and re-unseal refusal.
	reloaded, err := store.LiveCharacter(acctID, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	afterBag, err := inventory.ReadBag(reloaded.State)
	if err != nil {
		t.Fatal(err)
	}
	var unsealed14 inventory.BagEquipment
	for _, eq := range afterBag.Equipment {
		if eq.Slot == 14 {
			unsealed14 = eq
		}
	}
	if unsealed14.MagicSeal == nil || len(unsealed14.MagicSeal.Options) == 0 {
		t.Fatalf("reloaded slot 14 missing MagicSeal: %+v", unsealed14)
	}
	recheckRow := inventory.EquipmentRow(unsealed14)
	if recheckRow[protocol.MagicSealOptionCountOffset] != byte(len(unsealed14.MagicSeal.Options)) ||
		recheckRow[protocol.MagicSealExtraIndexOffset] != 0xff {
		t.Fatalf("EquipmentRow mismatch after reload: cnt=%d extra=%02x",
			recheckRow[protocol.MagicSealOptionCountOffset], recheckRow[protocol.MagicSealExtraIndexOffset])
	}

	// Re-unseal already-unsealed slot 14 must fail cleanly.
	if _, err := w.handleUnsealMagicSealWithRNG(ctx, []byte("reunseal-14"), []byte{14, 0, 0xff, 0xff}, detRnd); err == nil {
		t.Fatal("expected error re-unsealing already unsealed item")
	}
	// Safety-locked slot 17 must fail.
	if _, err := w.handleUnsealMagicSealWithRNG(ctx, []byte("locked-17"), []byte{17, 0, 0xff, 0xff}, detRnd); err == nil {
		t.Fatal("expected error unsealing safety-locked item")
	}
	// Non-magic-seal slot 18 must fail.
	if _, err := w.handleUnsealMagicSealWithRNG(ctx, []byte("nonms-18"), []byte{18, 0, 0xff, 0xff}, detRnd); err == nil {
		t.Fatal("expected error unsealing non-magic-seal item")
	}
	// Missing scroll slot 66 must fail.
	if _, err := w.handleUnsealMagicSealWithRNG(ctx, []byte("noscroll-14"), []byte{14, 0, 66, 0}, detRnd); err == nil {
		t.Fatal("expected error for missing scroll")
	}

	// 3. Test scroll consumption (slot 65) on a newly inserted sealed item at slot 19.
	var addApplied bool
	w.role, addApplied, err = w.characters.Store.CommitCharacterEvent(ctx, acctID, role.ID, checksum, "add-sealed-19", "test-add", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, err := inventory.ReadBag(cur.State)
		if err != nil {
			return nil, nil, err
		}
		b.Equipment = append(b.Equipment, inventory.BagEquipment{Slot: 19, Template: 100310840})
		st, err := inventory.SaveBag(cur.State, b)
		return st, json.RawMessage(`{}`), err
	})
	if err != nil || !addApplied {
		t.Fatalf("add sealed item failed: applied=%v err=%v", addApplied, err)
	}
	scrollPkts, err := w.handleUnsealMagicSealWithRNG(ctx, []byte("scroll-19"), []byte{19, 0, 65, 0}, detRnd)
	if err != nil {
		t.Fatalf("unseal with scroll failed: %v", err)
	}
	scrollRows := decodeUS224InventoryUpdateRows(t, scrollPkts[0].Payload)
	if len(scrollRows) != 2 {
		t.Fatalf("expected 2 rows (cleared scroll + updated equip), got %d", len(scrollRows))
	}
	if binary.LittleEndian.Uint16(scrollRows[0][0:2]) != 65 || binary.LittleEndian.Uint32(scrollRows[0][2:6]) != 0xffffffff {
		t.Fatalf("expected scroll slot 65 cleared with 0xffffffff, got tmpl=%08x", binary.LittleEndian.Uint32(scrollRows[0][2:6]))
	}
	if scrollRows[1][protocol.MagicSealOptionCountOffset] == 0 {
		t.Fatalf("expected slot 19 unsealed")
	}

	// 4. Verify WearService refuses sealed Magic Seal equipment and allows once unsealed.
	cat := inventory.EquipmentCatalog{
		Source: pvf.ArchiveSnapshot{Checksum: checksum},
		Rows: []inventory.EquipmentDefinition{
			{
				ID:     100310840,
				Path:   "equipment/character/common/amulet/copper.equ",
				SHA256: checksum,
				Fields: map[string][]pvf.Token{
					"[attach type]":    {{Type: 6, Text: "[free]"}},
					"[rarity]":         {{Type: 0, Value: 2}},
					"[equipment type]": {{Type: 3, Text: "[amulet]"}},
					"[minimum level]":  {{Type: 0, Value: 15}},
					"[usable job]":     {{Type: 3, Text: "[all]"}},
					"[random option]":  {{Type: 0, Value: 1}},
					"[grade]":          {{Type: 0, Value: 17}},
				},
			},
		},
	}
	catPath := filepath.Join(dir, "eq.json")
	rawCat, _ := json.Marshal(cat)
	if err := os.WriteFile(catPath, rawCat, 0o600); err != nil {
		t.Fatal(err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(catPath, checksum)
	if err != nil {
		t.Fatal(err)
	}
	wearSvc := &inventory.WearService{
		Catalog:     eqCat,
		Professions: catalog.Characters{Source: pvf.ArchiveSnapshot{Checksum: checksum}, Professions: map[byte]catalog.Profession{0: {Job: "[swordman]"}}},
		BagRules:    inventory.BagRules{EquipmentSlots: [2]uint16{9, 44}},
		Rules:       inventory.WearRules{Source: checksum, Slots: map[string]uint16{"[amulet]": 22}},
	}
	sealedBag := inventory.Bag{
		Version:   "ordinary-bag-v1",
		Equipment: []inventory.BagEquipment{{Slot: 14, Template: 100310840}},
	}
	sealedState, _ := inventory.SaveBag(json.RawMessage(`{"level":20,"advancement":0}`), sealedBag)
	sealedRole := storage.Character{Profession: 0, ConfigVersion: checksum, State: sealedState}
	moveReq := protocol.ItemMoveRequest{SourceSlot: 14, SourceItem: 100310840, DestinationList: 3, DestinationSlot: 22, Count: 1, Selection: 0xffffffff}
	if _, err := wearSvc.MoveOrdinary(sealedRole, moveReq); err == nil {
		t.Fatal("expected WearService to refuse equipping still-sealed equipment")
	}

	unsealedRole := sealedRole
	unsealedBag := inventory.Bag{
		Version:   "ordinary-bag-v1",
		Equipment: []inventory.BagEquipment{unsealed14},
	}
	unsealedRole.State, _ = inventory.SaveBag(json.RawMessage(`{"level":20,"advancement":0}`), unsealedBag)
	wornState, err := wearSvc.MoveOrdinary(unsealedRole, moveReq)
	if err != nil {
		t.Fatalf("WearService refused unsealed equipment: %v", err)
	}
	wornBag, err := inventory.ReadBag(wornState)
	if err != nil || len(wornBag.Worn) != 1 || wornBag.Worn[0].MagicSeal == nil || len(wornBag.Worn[0].MagicSeal.Options) == 0 {
		t.Fatalf("worn equipment lost MagicSeal: %+v err=%v", wornBag.Worn, err)
	}
}
