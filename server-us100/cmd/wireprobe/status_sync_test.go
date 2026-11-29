package main

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func TestEntryPayloadsIncludesStatusRefreshBeforeWornUpdate(t *testing.T) {
	full := entryPayloads{
		Basic:           []byte{1},
		Stat:            []byte{2},
		Skills:          []byte{3},
		Experience:      []byte{11},
		CompletedQuests: []byte{12},
		AvailableQuests: []byte{13},
		Addition:        []byte{14},
		WornUpdate:      []byte{15},
	}.packets()

	statResendIdx := -1
	recalcIdx := -1
	wornIdx := -1
	for i, pkt := range full {
		switch pkt.Name {
		case "entry_stat_resend_sent":
			statResendIdx = i
		case "entry_status_recalculated":
			recalcIdx = i
			if pkt.ID != protocol.NotiBasePercentStatusRefresh || !bytes.Equal(pkt.Payload, []byte{100}) {
				t.Fatalf("unexpected status recalc packet: %+v", pkt)
			}
		case "worn_equipment_visuals_restored":
			wornIdx = i
		}
	}
	if statResendIdx < 0 || recalcIdx != statResendIdx+1 || wornIdx != recalcIdx+1 {
		t.Fatalf("bad ordering: statResend=%d recalc=%d worn=%d", statResendIdx, recalcIdx, wornIdx)
	}

	handoffOnly := entryPayloads{WornUpdate: []byte{3, 1, 0}}.packets()
	for _, pkt := range handoffOnly {
		if pkt.ID == protocol.NotiBasePercentStatusRefresh && len(pkt.Payload) > 0 {
			t.Fatalf("handoff-only WornUpdate should have empty NOTI 33 payload, got %+v", pkt)
		}
	}
}

func TestUpgradeWornSlotEmitsStatusRefresh(t *testing.T) {
	tickets, err := catalog.LoadTickets("../../configs/us100/tickets.generated.json")
	if err != nil {
		t.Fatalf("load tickets catalog: %v", err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "upgrade-sync.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "upgrade-status-sync")
	if err != nil {
		t.Fatal(err)
	}
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    100000,
		Items: []inventory.BagItem{
			{Slot: 74, Template: 590006279, Amount: 1},
		},
		Worn: []inventory.BagEquipment{
			{Slot: 14, Template: 400090164, Durability: 60},
		},
	}
	stateJSON, err := inventory.SaveBag([]byte(`{"level":100}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "SyncAmp",
		ConfigVersion: tickets.Source.Checksum,
		State:         stateJSON,
	}, 12)
	if err != nil {
		t.Fatal(err)
	}

	req := buildCmd80Payload(0, 3, 14, 400090164, 74, 0xffff, "Weapon")
	_, plan, _, err := handleUpgradeItem(ctx, store, nil, tickets, acctID, role, []byte("frame"), req, func(int) int { return 0 })
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, pkt := range plan {
		if pkt.ID == protocol.NotiBasePercentStatusRefresh {
			found = true
			if !bytes.Equal(pkt.Payload, []byte{100}) {
				t.Fatalf("upgrade NOTI 33 payload=%x want=64", pkt.Payload)
			}
		}
	}
	if !found {
		t.Fatalf("expected NOTI 33 on worn upgrade (TargetSpace=3), got %+v", plan)
	}
}

func TestWorldSessionLevelUpStatusPacketsAndHook(t *testing.T) {
	unwired := &worldSession{}
	if got := unwired.levelUpStatusPackets(); len(got) != 0 {
		t.Fatalf("unwired session emitted status packets: %+v", got)
	}

	w := &worldSession{
		role: storage.Character{ID: 7, WireID: 123},
	}
	pkts := w.onInteractiveEventLevelUp(time.Now())
	if len(pkts) != 1 || pkts[0].ID != protocol.NotiBasePercentStatusRefresh || !bytes.Equal(pkts[0].Payload, []byte{100}) {
		t.Fatalf("level-up hook without account should still emit NOTI 33, got %+v", pkts)
	}
}

func TestDungeonLoadingEmitsStatusRefreshOncePerRun(t *testing.T) {
	w := &worldSession{
		role:          storage.Character{ID: 5, WireID: 503},
		activeDungeon: &dungeon.Session{},
		state:         storage.WorldState{Position: storage.WorldPosition{Town: 38, Area: 2, X: 150, Y: 249}},
	}

	first, err := w.finishDungeonLoading(make([]byte, 16))
	if err != nil {
		t.Fatal(err)
	}
	countFirst := 0
	for _, pkt := range first {
		if pkt.ID == protocol.NotiBasePercentStatusRefresh {
			countFirst++
		}
	}
	if countFirst != 1 {
		t.Fatalf("first dungeon load NOTI 33 count=%d want=1 (%+v)", countFirst, first)
	}

	second, err := w.finishDungeonLoading(make([]byte, 16))
	if err != nil {
		t.Fatal(err)
	}
	for _, pkt := range second {
		if pkt.ID == protocol.NotiBasePercentStatusRefresh {
			t.Fatalf("second dungeon load should not emit NOTI 33, got %+v", second)
		}
	}

	if _, err := w.leaveDungeon(); err != nil {
		t.Fatal(err)
	}
	w.activeDungeon = &dungeon.Session{}
	nextRun, err := w.finishDungeonLoading(make([]byte, 16))
	if err != nil {
		t.Fatal(err)
	}
	countNext := 0
	for _, pkt := range nextRun {
		if pkt.ID == protocol.NotiBasePercentStatusRefresh {
			countNext++
		}
	}
	if countNext != 1 {
		t.Fatalf("next dungeon run after leaveDungeon NOTI 33 count=%d want=1", countNext)
	}
}
