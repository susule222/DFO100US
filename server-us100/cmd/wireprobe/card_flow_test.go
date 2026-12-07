package main

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestCardTransportPreflight(t *testing.T) {
	keys := make([]byte, wire.SessionKeyBytes)
	for i := range keys {
		keys[i] = byte(i%127 + 1)
	}
	p, _ := protocol.CardSelected(2)
	plan := []outboundPacket{{"scroll", 1, 69, []byte{1}}, {"layout", 1, 70, protocol.CardLayout()}, {"pick", 1, 71, p}, {"exit", 1, 72, protocol.SettlementExitSuccess(protocol.SettlementExit{State: 1, Option: 2})}}
	rows, e := preparePackets(keys, plan)
	if e != nil {
		t.Fatal(e)
	}
	for _, r := range rows {
		v, e := wire.DecryptPayload(keys, r.ID, r.Raw[16:])
		if e != nil || len(v) < len(r.Payload) || !bytes.Equal(v[:len(r.Payload)], r.Payload) {
			t.Fatal(r.Name, e)
		}
	}
	w := &worldSession{}
	if _, e = w.cardPick([]byte{0, 0}); e == nil {
		t.Fatal("card accepted outside session")
	}
	if _, _, e = w.settlementExit([]byte{1, 2}); e == nil {
		t.Fatal("exit accepted outside session")
	}
}

func TestWorldSessionCardFlowDropsAndGrantsEquipmentItems(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "card_flow.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	tables, err := loot.Parse(lootCat)
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	cardRules, err := loot.LoadCardRules("../../configs/us100/rules.cards.json")
	if err != nil {
		t.Fatal(err)
	}
	equipCat, err := inventory.LoadEquipmentCatalog("../../configs/us100/equipment.generated.json", lootCat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	dungeons, err := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	boss := protocol.DungeonMonster{Entity: 4096, Level: 5, Template: 1001, Rank: 3, Team: 100}
	room := catalog.DungeonRoom{X: 0, Y: 0, Map: 9001, Boss: true}
	run := &dungeon.Session{
		RunID:      "99999999999999999999999999999999",
		StartedAt:  time.Now().Add(-5 * time.Second),
		Definition: dungeons.Dungeons[0],
		Maze:       catalog.DungeonMaze{Start: [2]byte{0, 0}, Boss: [2]byte{0, 0}, Rooms: []catalog.DungeonRoom{room}},
		Room:       room,
		Monsters:   []protocol.DungeonMonster{boss},
		Loaded:     true,
		Dead:       map[uint16]bool{},
		Visited:    map[uint32][]protocol.DungeonMonster{9001: {boss}},
	}
	if err := run.BossCheck(protocol.BossCheckRequest{Actor: 1, Target: boss.Entity}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := run.ConfirmDeath(uint32(boss.Entity), 1, 1); err != nil {
		t.Fatal(err)
	}

	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "88", map[string]any{
			"id":             int64(88),
			"account_id":     int64(18),
			"profession":     0,
			"wire_id":        1,
			"config_version": lootCat.Source.Checksum,
			"state":          json.RawMessage(`{"level":5}`),
		})
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(18, 88)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 1

	lootSvc := &loot.Service{
		Store:      store,
		Catalog:    lootCat,
		BagRules:   bagRules,
		Tables:     tables,
		Equipment:  equipCat,
		CardPolicy: &cardRules,
	}
	plan, err := lootSvc.FreezeCards(ctx, role, run, cardRules, 4242)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Items) != 1 || len(plan.PaidItems) != 1 {
		t.Fatalf("expected frozen free & paid items, got %+v", plan)
	}

	w := &worldSession{
		account:        18,
		role:           role,
		loot:           lootSvc,
		activeDungeon:  run,
		completionSent: true,
		resultSent:     true,
		cardPlan:       &plan,
		cardScrolled:   true,
		cardLayoutSent: true,
	}

	// Free card pick (Side=0, Index=1) emits NOTI 13 + ACK 71 and adds free item + gold to bag.
	outFree, err := w.cardPick([]byte{0, 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(outFree) != 2 || outFree[0].ID != 13 || outFree[1].ID != 71 {
		t.Fatalf("unexpected free card packets: %+v", outFree)
	}
	if outFree[1].Payload[5] != 0 {
		t.Fatalf("expected free slot 1 owner=0 in CMD 71 snapshot, got %d", outFree[1].Payload[5])
	}

	// Fund gold and pick paid gold card (Side=1, Index=2).
	bagNow, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bagNow.Equipment) != 1 || bagNow.Equipment[0].Template != plan.Items[0].Template {
		t.Fatalf("bag after free pick=%+v, want %d", bagNow.Equipment, plan.Items[0].Template)
	}
	bagNow.Gold = 5000
	fundedState, err := inventory.SaveBag(w.role.State, bagNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "88", map[string]any{
			"id":             int64(88),
			"account_id":     int64(18),
			"profession":     0,
			"wire_id":        1,
			"config_version": lootCat.Source.Checksum,
			"state":          fundedState,
		})
	}); err != nil {
		t.Fatal(err)
	}
	w.role, _ = store.LiveCharacter(18, 88)
	w.role.WireID = 1

	outPaid, err := w.cardPick([]byte{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(outPaid) != 2 || outPaid[0].ID != 13 || outPaid[1].ID != 71 {
		t.Fatalf("unexpected paid card packets: %+v", outPaid)
	}
	// CMD 71 snapshot preserves free slot 1 (owner=0), paid slot 2 (owner=0),
	// and encodes paidRewardCount=2 [(0,0), (PaidItems[0].Template, 1)] inline on slot 2.
	ack71 := outPaid[1].Payload
	if len(ack71) != 49 || ack71[5] != 0 || ack71[10] != 0 || ack71[11] != 2 ||
		binary.LittleEndian.Uint32(ack71[12:]) != 0 ||
		binary.LittleEndian.Uint32(ack71[16:]) != 0 ||
		binary.LittleEndian.Uint32(ack71[20:]) != plan.PaidItems[0].Template ||
		binary.LittleEndian.Uint32(ack71[24:]) != plan.PaidItems[0].Amount {
		t.Fatalf("expected paid reward inline in ACK 71 slot 2 (tpl=%d), got %x", plan.PaidItems[0].Template, ack71)
	}
	bagFinal, _ := inventory.ReadBag(w.role.State)
	if len(bagFinal.Equipment) != 2 || bagFinal.Equipment[1].Template != plan.PaidItems[0].Template {
		t.Fatalf("bag after paid pick=%+v, want paid %d", bagFinal.Equipment, plan.PaidItems[0].Template)
	}
	if bagFinal.Gold != 5000-plan.GoldCardCost {
		t.Fatalf("gold after paid pick=%d, want %d", bagFinal.Gold, 5000-plan.GoldCardCost)
	}

	// Verify NOTI 35 carries Group 0 free card and GoldCardCost while leaving
	// Group 1 (native side=1 PC-Bang group) empty so it does not collide with
	// Neo card side=2; paid gold card rewards are delivered in ACK 71 (side=3).
	rewards := protocol.ClearRewardUS224State{
		BaseExperience: 100,
		GoldCardCost:   plan.GoldCardCost,
	}
	rewards.Cards[0] = []protocol.CardReward{{Template: 0, Amount: plan.Gold}, {Template: plan.Items[0].Template, Amount: 1}}
	noti35, err := protocol.ClearRewardUS224(rewards)
	if err != nil {
		t.Fatal(err)
	}
	if noti35[131] != 2 || binary.LittleEndian.Uint32(noti35[140:]) != plan.Items[0].Template {
		t.Fatalf("NOTI 35 free item encoding mismatch: %x", noti35[131:148])
	}
	if got := binary.LittleEndian.Uint32(noti35[155:]); got != plan.GoldCardCost {
		t.Fatalf("NOTI 35 gold card cost=%d, want %d", got, plan.GoldCardCost)
	}
	for slot := 0; slot < 8; slot++ {
		if noti35[159+slot] != 0 {
			t.Fatalf("expected empty NOTI 35 Group 1 slot %d, got %d", slot, noti35[159+slot])
		}
	}
}
