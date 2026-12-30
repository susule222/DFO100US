package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestEpicDictionaryHellDropPickupAndCraftFlow(t *testing.T) {
	w, _, store := setupMCTestSession(t)
	ctx := context.Background()

	epCat, err := catalog.LoadEpicPieceCatalog(filepath.Join("..", "..", "configs", "us100", "epicpiece.generated.json"))
	if err != nil {
		t.Fatalf("load epic piece catalog: %v", err)
	}
	w.epicPiece = epCat
	w.loot.EpicPieces = epCat
	w.loot.Rules = loot.Rules{
		Model:          "US224-epic-test-v1",
		MaximumPickupX: 500,
		MaximumPickupY: 500,
	}

	// 1. Empty NOTI 1140 reset encodes valid 5-byte packet (mode=0, count=0).
	resetPkt, err := protocol.US224AccountMaterialsFromMap(true, nil)
	if err != nil || len(resetPkt) != 5 || resetPkt[0] != 0 || binary.LittleEndian.Uint32(resetPkt[1:5]) != 0 {
		t.Fatalf("empty NOTI 1140 reset invalid: %x err=%v", resetPkt, err)
	}

	// 2. Hell Pillar break drops Epic Pieces, and CMD 43 pickup routes them to account_materials + NOTI 1140.
	ds := &dungeon.Session{
		RunID:       "epic-hell-1",
		Definition:  catalog.DungeonDefinition{ID: 1, BasisLevel: 100},
		Room:        catalog.DungeonRoom{Map: 200, X: 1, Y: 0, Boss: true},
		Loaded:      true,
		HellMode:    true,
		HasHellRoom: true,
		HellRoom:    [2]byte{1, 0},
		NextEntity:  10,
	}
	ls := loot.NewSession(w.loot.Catalog, w.loot.Tables, w.loot.Rules, nil, ds.RunID, w.account, w.role.ID, w.role.WireID)
	ls.EpicPieces = epCat
	drops, err := ls.HellPillarBreak(ds, 30528)
	if err != nil {
		t.Fatalf("HellPillarBreak: %v", err)
	}
	var pieceObj uint32
	var pieceTpl, pieceAmt uint32
	for _, sd := range drops {
		d := ls.Objects[sd.Object]
		if epCat.IsEpicPiece(d.Award.Template) {
			pieceObj = sd.Object
			pieceTpl = d.Award.Template
			pieceAmt = d.Award.Amount
			break
		}
	}
	if pieceObj == 0 || pieceAmt == 0 {
		t.Fatalf("expected HellPillarBreak to drop Epic Pieces, got %d drops", len(drops))
	}
	w.activeDungeon = ds
	w.drops = ls
	pickupReq := make([]byte, 21)
	binary.LittleEndian.PutUint32(pickupReq[0:4], pieceObj)
	pkts, err := w.pickup(pickupReq)
	if err != nil {
		t.Fatalf("epic piece pickup failed: %v", err)
	}
	found1140 := false
	for _, p := range pkts {
		if p.ID == 1140 && len(p.Payload) == 13 && p.Payload[0] == 1 &&
			binary.LittleEndian.Uint32(p.Payload[5:9]) == pieceTpl &&
			binary.LittleEndian.Uint32(p.Payload[9:13]) == pieceAmt {
			found1140 = true
		}
	}
	if !found1140 {
		t.Fatalf("expected incremental NOTI 1140 for picked epic piece %d x %d, got %+v", pieceTpl, pieceAmt, pkts)
	}
	// Verify piece did NOT enter Space 0 bag.
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range bag.Items {
		if it.Template == pieceTpl {
			t.Fatalf("epic piece %d leaked into Space 0 bag slot %d", pieceTpl, it.Slot)
		}
	}

	// 3. CMD 780 Craft in town (16-byte cipher-padded frame).
	w.activeDungeon = nil
	w.selectingDungeon = false
	pad780 := make([]byte, 16)
	binary.LittleEndian.PutUint32(pad780[0:4], 450004) // needs 10300000 x1000, 10099775 x12, 10158124 x12

	// Insufficient materials -> ACK 780 (0)
	failPkts, err := w.handleEpicDictionaryCraft(ctx, pad780, []byte("craft-fail-1"))
	if err != nil || len(failPkts) != 1 || failPkts[0].ID != protocol.CmdEpicDictionaryCraft || failPkts[0].Payload[0] != 0 {
		t.Fatalf("expected fail ACK 780 on insufficient materials, got %+v err=%v", failPkts, err)
	}

	// Seed exact materials into account_materials.
	_, _, _, err = store.CommitCharacterEventWithMaterials(ctx, w.account, w.role.ID, w.role.ConfigVersion, "seed-epic-craft", "test-v1", func(c storage.Character) (json.RawMessage, json.RawMessage, map[uint32]uint32, error) {
		return c.State, json.RawMessage(`{"ok":true}`), map[uint32]uint32{
			10300000: 1000,
			10099775: 12,
			10158124: 12,
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	okPkts, err := w.handleEpicDictionaryCraft(ctx, pad780, []byte("craft-ok-1"))
	if err != nil {
		t.Fatalf("handleEpicDictionaryCraft ok failed: %v", err)
	}
	if len(okPkts) != 3 || okPkts[0].ID != protocol.CmdEpicDictionaryCraft || okPkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected craft packets: %+v", okPkts)
	}
	if okPkts[1].ID != 1140 || okPkts[1].Payload[0] != 1 ||
		binary.LittleEndian.Uint32(okPkts[1].Payload[5:9]) != 10300000 ||
		binary.LittleEndian.Uint32(okPkts[1].Payload[9:13]) != 0 {
		t.Fatalf("expected NOTI 1140 resetting piece 10300000 to 0, got %x", okPkts[1].Payload)
	}
	if okPkts[2].ID != 14 {
		t.Fatalf("expected NOTI 14 inventory update, got id=%d", okPkts[2].ID)
	}

	// Verify crafted Epic 450004 is in equipment bag and all 3 materials are 0.
	afterBag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	foundEquip := false
	for _, eq := range afterBag.Equipment {
		if eq.Template == 450004 {
			foundEquip = true
			break
		}
	}
	if !foundEquip {
		t.Fatalf("crafted epic 450004 missing from bag equipment: %+v", afterBag.Equipment)
	}
	mats, err := store.AccountMaterials(w.account)
	if err != nil {
		t.Fatal(err)
	}
	if mats[10300000] != 0 || mats[10099775] != 0 || mats[10158124] != 0 {
		t.Fatalf("expected crafted materials deducted to 0, got %v", mats)
	}
}
