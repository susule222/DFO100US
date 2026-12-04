package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func loadWisdomAdmissionFixture(t *testing.T) (catalog.DungeonCatalog, catalog.WisdomAdmissionSpec) {
	t.Helper()
	root := os.Getenv("US100_TEST_WISDOM_ADMISSION_SOURCE")
	if root == "" {
		t.Skip("historical Wisdom source evidence required")
	}
	c, err := catalog.LoadDungeons(filepath.Join(root, "world-gate-dungeon-overlay.json"))
	if err != nil {
		t.Fatal(err)
	}
	read := func(name, path, hash string) catalog.ScriptRecord {
		t.Helper()
		file := filepath.Join(root, "original-archive-rules", name)
		raw, err := os.ReadFile(file + ".bin")
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != hash {
			t.Fatalf("wrong source %s: %v", name, err)
		}
		cells, err := os.ReadFile(file + ".tokens.json")
		s := catalog.ScriptRecord{Path: path, SHA256: hash}
		if err != nil || json.Unmarshal(cells, &s.Cells) != nil {
			t.Fatalf("wrong typed evidence %s: %v", name, err)
		}
		return s
	}
	world := read("02-airship_public.wdm", "worldmap/airship_public.wdm", "7a64968479ea78d50f2bb9f97e6f648be8fd5655095c87260cdc99f45f0089d1")
	detection := read("00-detectionstone.etc", "etc/detectionstone.etc", "045568fcbb9b285f46d3d3e70baeb52aa73fe0bab1df630534b9153c0db1a797")
	archivedTicket := read("04-50051694.stk", "stackable/50051001/50051694.stk", "8835ae24263f9b0cd9b62cc1070f20e47381ee222c812d09447e1807797b834a")
	item, err := catalog.ParseLegacyPassItem(catalog.WisdomTicketTemplate, archivedTicket)
	if err != nil || item.OriginalExpiry != "2020-07-21 09:00:00" {
		t.Fatalf("missing original expiry: %+v %v", item, err)
	}
	p, err := catalog.ParseHistoricalWisdomAdmission(c, world, detection)
	if err != nil || p.Tickets() != 18 || p.Fatigue() != 8 || p.MinLevel() != 96 {
		t.Fatalf("invalid Wisdom source: %+v %v", p, err)
	}
	// Source guards distinguish current cost-table compatibility or alternate
	// route operands from the exact historical candidate data.
	for i := range world.Cells {
		if world.Cells[i].Type == 0 && world.Cells[i].Value == int32(catalog.WisdomDungeonID) {
			world.Cells[i+2].Value = 1
		}
	}
	if _, err := catalog.ParseHistoricalWisdomAdmission(c, world, detection); err == nil {
		t.Fatal("gate without source quest requirement accepted")
	}
	return c, p
}

func TestWisdomHistoricalSourceRoomAndTicketAdmission(t *testing.T) {
	c, spec := loadWisdomAdmissionFixture(t)
	f := newPassFlowFixture(t, 516)
	ctx := context.Background()
	at := time.Date(2020, 7, 1, 11, 0, 0, 0, time.UTC)
	ch := f.role(t, "WisdomEntry", 1, 4,
		inventory.BagItem{Slot: 68, Template: catalog.WisdomTicketTemplate, Amount: 30, ItemLock: 1},
		inventory.BagItem{Slot: 65, Template: catalog.WisdomTicketTemplate, Amount: 5},
		inventory.BagItem{Slot: 66, Template: catalog.WisdomTicketTemplate, Amount: 32},
		inventory.BagItem{Slot: 67, Template: catalog.WisdomNormalStone, Amount: 40},
		inventory.BagItem{Slot: 69, Template: catalog.WisdomStoneTemplate, Amount: 70})
	run, start, err := prepareWisdomReplayRoom(c, spec, protocol.DungeonSelection{ID: catalog.WisdomDungeonID}, 100)
	if err != nil || run == nil || len(start) == 0 || run.Room.Map != catalog.WisdomDungeonStart {
		t.Fatalf("start room not encodable: %+v %v", run, err)
	}
	for _, selection := range []protocol.DungeonSelection{{ID: 400000927}, {ID: catalog.WisdomDungeonID, Mode2: 1}, {ID: catalog.WisdomDungeonID, Party: 2}} {
		if s, _, err := prepareWisdomReplayRoom(c, spec, selection, 100); err == nil || s != nil {
			t.Fatalf("wrong source route accepted: %+v", selection)
		}
	}
	req := storage.WisdomReplayAdmission{
		Run: run.RunID, Day: at.Format(time.DateOnly), Limit: 9, Now: at,
		Dungeon: catalog.WisdomDungeonID, Worldmap: catalog.WisdomDungeonWorldmap, StartMap: run.Room.Map,
	}
	replay := func(r storage.WisdomReplayAdmission) (storage.Character, storage.FatigueState, error) {
		return f.store.AdmitHistoricalWisdomReplay(ctx, f.account, ch.ID, spec, r, spendWisdomReplayTickets)
	}
	assertDenied := func(r storage.WisdomReplayAdmission) {
		t.Helper()
		before := f.store.Database().Revision()
		if _, _, err := replay(r); err == nil || f.store.Database().Revision() != before {
			t.Fatal("rejected or duplicate admission mutated state")
		}
	}
	assertDenied(req)
	const model = "candidate-wisdom-episode"
	qid := catalog.WisdomDungeonQuest
	if _, err := f.store.AcceptQuest(ctx, f.account, ch.ID, qid, spec.Source(), 96, 110, nil, 0, model); err != nil {
		t.Fatal(err)
	}
	assertDenied(req)
	if _, err := f.store.CommitQuestReward(ctx, f.account, ch.ID, qid, spec.Source(), model, model,
		func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			return c.State, json.RawMessage(`{}`), nil
		}); err != nil {
		t.Fatal(err)
	}
	outside := req
	outside.Worldmap = 340
	assertDenied(outside)
	outside = req
	outside.StartMap = catalog.WisdomDungeonBoss
	assertDenied(outside)
	role, fp, err := replay(req)
	if err != nil || fp.Used != 8 || fp.LastCharged != 8 {
		t.Fatalf("invalid first fee: %+v %v", fp, err)
	}
	left, err := inventory.ReadBag(role.State)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint16]uint32{66: 19, 67: 40, 68: 30, 69: 70}
	if len(left.Items) != len(want) {
		t.Fatalf("incorrect first debit: %+v", left.Items)
	}
	for _, item := range left.Items {
		if want[item.Slot] != item.Amount {
			t.Fatalf("incorrect first debit: %+v", item)
		}
	}
	assertDenied(req)
	req.Run = "12345000000000000000000000000001"
	role, fp, err = replay(req)
	if err != nil || fp.Used != 9 || fp.LastCharged != 1 {
		t.Fatalf("last one fatigue should permit a capped debit: %+v %v", fp, err)
	}
	req.Run = "12345000000000000000000000000002"
	assertDenied(req)
	if _, _, err := replay(req); !errors.Is(err, storage.ErrFatigueExhausted) {
		t.Fatalf("exhausted fatigue accepted or misclassified: %v", err)
	}
	req.Now = req.Now.AddDate(0, 0, 1)
	req.Day = req.Now.Format(time.DateOnly)
	assertDenied(req) // The attempted daily rollover is also rolled back: only 1 ticket remains.
	saved, err := f.store.LiveCharacter(ch.AccountID, ch.ID)
	if err != nil || !bytes.Equal(role.State, saved.State) {
		t.Fatal("failed admission consumed more items")
	}
}

func TestWisdomHistoricalTenderNeverUsesWalletOrLockedItems(t *testing.T) {
	raw, err := inventory.SaveBag(json.RawMessage(`{"level":100,"marker":"keep"}`), inventory.Bag{Version: "ordinary-bag-v1", Items: []inventory.BagItem{
		{Slot: 65, Template: catalog.WisdomTicketTemplate, Amount: 30, ItemLock: 1},
		{Slot: 66, Template: catalog.WisdomTicketTemplate, Amount: 17},
		{Slot: 67, Template: catalog.WisdomNormalStone, Amount: 40},
		{Slot: 68, Template: catalog.WisdomStoneTemplate, Amount: 70},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := storage.Character{State: raw}
	if out, err := spendWisdomReplayTickets(r, 18); err == nil || out != nil {
		t.Fatal("replay charged unverified substitutions")
	}
}
