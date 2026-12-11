package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"testing"
)

func newTestDNLSession(t *testing.T) (*storage.Store, *worldSession) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "dnl.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "dnl-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "DNLTester",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	bagRules := inventory.BagRules{
		Source:            checksum,
		EquipmentSlots:    [2]uint16{9, 64},
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}, "[waste]": {65, 120}},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum

	return store, &worldSession{
		account:    acctID,
		role:       role,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
	}
}

func TestDNLFlowInitGreetingEnterBuildAndTutorial(t *testing.T) {
	ctx := context.Background()
	store, w := newTestDNLSession(t)

	// 1. Login bootstrap emits NOTI 2089, NOTI 2082, NOTI 2092
	initPkts := w.dnlInitPackets()
	if len(initPkts) != 3 {
		t.Fatalf("expected 3 DNL init packets, got %d", len(initPkts))
	}
	if initPkts[0].ID != protocol.NotiDNLOwnTown || initPkts[1].ID != protocol.NotiDNLNPCList || initPkts[2].ID != protocol.NotiDNLTutorialSync {
		t.Fatalf("unexpected DNL init packet IDs: %d, %d, %d", initPkts[0].ID, initPkts[1].ID, initPkts[2].ID)
	}

	// 2. Live capture CMD 1907(400001302, 1) returns ACK 1907 + NOTI 2082 with TutorialStep == 1
	greetReq, err := hex.DecodeString("1689d717010000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	pkts, err := w.handleDNLCommand(ctx, protocol.CmdDNLNPCGreeting, greetReq)
	if err != nil {
		t.Fatalf("CMD 1907 failed: %v", err)
	}
	if len(pkts) != 2 || pkts[0].ID != protocol.CmdDNLNPCGreeting || len(pkts[0].Payload) != 1 || pkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected CMD 1907 reply: %+v", pkts)
	}
	if pkts[1].ID != protocol.NotiDNLNPCList {
		t.Fatalf("expected NOTI 2082 after CMD 1907, got %d", pkts[1].ID)
	}
	reloaded := w.loadDNLState()
	if reloaded.NPCs[0].NPCID != dnlAhYiNPCID || reloaded.NPCs[0].TutorialStep != 1 || reloaded.NPCs[0].Greeted != 1 {
		t.Fatalf("unexpected persisted Ah-yi state after CMD 1907: %+v", reloaded.NPCs[0])
	}

	// 3. CMD 1922 (enter Dungeon & Life Town) returns valid ACK 1922 (ok=1, areaID=0) + NOTI 2089
	enterReq := make([]byte, 2)
	binary.LittleEndian.PutUint16(enterReq, 0)
	pkts, err = w.handleDNLCommand(ctx, protocol.CmdDNLEnterTown, enterReq)
	if err != nil {
		t.Fatalf("CMD 1922 failed: %v", err)
	}
	if len(pkts) != 2 || pkts[0].ID != protocol.CmdDNLEnterTown || pkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected CMD 1922 reply: %+v", pkts)
	}
	if gotArea := binary.LittleEndian.Uint32(pkts[0].Payload[5:9]); gotArea != 0 {
		t.Fatalf("expected areaID=0 in ACK 1922, got %d", gotArea)
	}

	// 4. CMD 1921 (place + remove building/deco) updates state and echoes exact 38-byte ACK
	buildReq := make([]byte, 37)
	binary.LittleEndian.PutUint32(buildReq[0:4], 1) // op = place
	buildReq[4] = 2                                 // category = building
	binary.LittleEndian.PutUint32(buildReq[17:21], 5)
	binary.LittleEndian.PutUint32(buildReq[21:25], 12)
	binary.LittleEndian.PutUint32(buildReq[25:29], 4)
	pkts, err = w.handleDNLCommand(ctx, protocol.CmdDNLBuildAction, buildReq)
	if err != nil || len(pkts) != 2 || len(pkts[0].Payload) != 38 {
		t.Fatalf("CMD 1921 failed: pkts=%+v err=%v", pkts, err)
	}
	if st := w.loadDNLState(); len(st.Buildings) != 1 || st.Buildings[0].TypeID != 5 || st.Buildings[0].X != 12 {
		t.Fatalf("building not persisted: %+v", st.Buildings)
	}

	// 5. CMD 1927 (tutorial save) advances step, grants 3 tutorial items idempotently, emits NOTI 2082+2092
	tutReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(tutReq[0:4], 2)
	binary.LittleEndian.PutUint32(tutReq[4:8], 0)
	pkts, err = w.handleDNLCommand(ctx, protocol.CmdDNLTutorialSave, tutReq)
	if err != nil {
		t.Fatalf("CMD 1927 failed: %v", err)
	}
	readBag := func() inventory.Bag {
		t.Helper()
		chars, gerr := store.Characters(ctx, w.account)
		if gerr != nil || len(chars) == 0 {
			t.Fatalf("load chars failed: len=%d err=%v", len(chars), gerr)
		}
		bag, rerr := inventory.ReadBag(chars[0].State)
		if rerr != nil {
			t.Fatal(rerr)
		}
		return bag
	}
	bag1 := readBag()
	countTemplate := func(b inventory.Bag, tpl uint32) uint32 {
		var total uint32
		for _, it := range b.Items {
			if it.Template == tpl {
				total += it.Amount
			}
		}
		return total
	}
	if countTemplate(bag1, 490023875) != 120 || countTemplate(bag1, 10333147) != 1 || countTemplate(bag1, 10333134) != 1 {
		t.Fatalf("expected all 3 tutorial rewards granted, bag=%+v", bag1.Items)
	}

	// Second CMD 1927 must not double-grant rewards
	_, err = w.handleDNLCommand(ctx, protocol.CmdDNLTutorialSave, tutReq)
	if err != nil {
		t.Fatal(err)
	}
	bag2 := readBag()
	if countTemplate(bag2, 490023875) != 120 || countTemplate(bag2, 10333147) != 1 || countTemplate(bag2, 10333134) != 1 {
		t.Fatalf("expected tutorial rewards to be idempotent, bag=%+v", bag2.Items)
	}
	if len(pkts) < 2 || pkts[len(pkts)-1].ID != protocol.NotiDNLTutorialSync {
		t.Fatalf("expected trailing NOTI 2092 in CMD 1927 response: %+v", pkts)
	}
}
