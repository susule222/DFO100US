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

	decodeNoti14Space0 := func(t *testing.T, payload []byte) map[uint16]struct {
		tpl uint32
		amt uint32
	} {
		t.Helper()
		if len(payload) < 3 || payload[0] != 0 {
			t.Fatalf("expected NOTI 14 space 0 header, got len=%d head=%x", len(payload), payload)
		}
		cnt := int(binary.LittleEndian.Uint16(payload[1:3]))
		const us224RowSize = 0xb1
		if len(payload) != 3+cnt*us224RowSize {
			t.Fatalf("NOTI 14 payload len=%d, want %d (cnt=%d)", len(payload), 3+cnt*us224RowSize, cnt)
		}
		rows := make(map[uint16]struct {
			tpl uint32
			amt uint32
		}, cnt)
		for i := 0; i < cnt; i++ {
			row := payload[3+i*us224RowSize : 3+(i+1)*us224RowSize]
			slot := binary.LittleEndian.Uint16(row[0:2])
			tpl := binary.LittleEndian.Uint32(row[2:6])
			amt := binary.LittleEndian.Uint32(row[6:10])
			rows[slot] = struct {
				tpl uint32
				amt uint32
			}{tpl: tpl, amt: amt}
		}
		return rows
	}

	// Pre-populate slot 9 with existing equipment so we can verify NOTI 14 sends only deltas.
	preBag, err := inventory.ReadBag(role.State)
	if err != nil {
		t.Fatal(err)
	}
	preBag.Equipment = []inventory.BagEquipment{{Slot: bagRules.EquipmentSlots[0], Template: equipCat.RewardPool()[0].ID, Durability: 10}}
	preState, err := inventory.SaveBag(role.State, preBag)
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
			"state":          preState,
		})
	}); err != nil {
		t.Fatal(err)
	}
	role, _ = store.LiveCharacter(18, 88)
	role.WireID = 1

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

	// Free card pick (Side=0, Index=1) emits NOTI 14 delta + ACK 71 and adds free item + gold to bag.
	outFree, err := w.cardPick([]byte{0, 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(outFree) != 2 || outFree[0].ID != 14 || outFree[0].Name != "card_inventory_updated" || outFree[1].ID != 71 {
		t.Fatalf("unexpected free card packets: %+v", outFree)
	}
	if outFree[1].Payload[5] != 0 {
		t.Fatalf("expected free slot 1 owner=0 in CMD 71 snapshot, got %d", outFree[1].Payload[5])
	}
	freeRows := decodeNoti14Space0(t, outFree[0].Payload)
	if r0, ok := freeRows[inventory.GoldSlot]; !ok || r0.amt != plan.Gold {
		t.Fatalf("expected slot 0 gold=%d in free NOTI 14, got %+v", plan.Gold, freeRows)
	}
	if _, ok := freeRows[bagRules.EquipmentSlots[0]]; ok {
		t.Fatalf("pre-existing slot %d should not be re-emitted in NOTI 14 delta: %+v", bagRules.EquipmentSlots[0], freeRows)
	}
	freeEquipSlot := bagRules.EquipmentSlots[0] + 1
	if rFree, ok := freeRows[freeEquipSlot]; !ok || rFree.tpl != plan.Items[0].Template {
		t.Fatalf("expected free equip slot %d tpl=%d in NOTI 14 delta, got %+v", freeEquipSlot, plan.Items[0].Template, freeRows)
	}

	// Idempotent replay returns NOTI 14 + ACK 71 without duplicating equipment.
	outReplay, err := w.cardPick([]byte{0, 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(outReplay) != 2 || outReplay[0].ID != 14 || outReplay[1].ID != 71 {
		t.Fatalf("unexpected replay packets: %+v", outReplay)
	}
	replayRows := decodeNoti14Space0(t, outReplay[0].Payload)
	if rFree, ok := replayRows[freeEquipSlot]; !ok || rFree.tpl != plan.Items[0].Template {
		t.Fatalf("expected replay NOTI 14 to include free equip slot %d tpl=%d, got %+v", freeEquipSlot, plan.Items[0].Template, replayRows)
	}

	// Fund gold and pick paid gold card (Side=1, Index=2).
	bagNow, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bagNow.Equipment) != 2 || bagNow.Equipment[1].Template != plan.Items[0].Template {
		t.Fatalf("bag after free pick=%+v, want free %d at index 1", bagNow.Equipment, plan.Items[0].Template)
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
	if len(outPaid) != 2 || outPaid[0].ID != 14 || outPaid[0].Name != "card_inventory_updated" || outPaid[1].ID != 71 {
		t.Fatalf("unexpected paid card packets: %+v", outPaid)
	}
	paidRows := decodeNoti14Space0(t, outPaid[0].Payload)
	if r0, ok := paidRows[inventory.GoldSlot]; !ok || r0.amt != 5000-plan.GoldCardCost {
		t.Fatalf("expected paid NOTI 14 gold=%d, got %+v", 5000-plan.GoldCardCost, paidRows)
	}
	if _, ok := paidRows[freeEquipSlot]; ok {
		t.Fatalf("already-granted free slot %d should not be re-emitted in paid NOTI 14 delta: %+v", freeEquipSlot, paidRows)
	}
	paidEquipSlot := bagRules.EquipmentSlots[0] + 2
	if rPaid, ok := paidRows[paidEquipSlot]; !ok || rPaid.tpl != plan.PaidItems[0].Template {
		t.Fatalf("expected paid equip slot %d tpl=%d in NOTI 14 delta, got %+v", paidEquipSlot, plan.PaidItems[0].Template, paidRows)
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
	if len(bagFinal.Equipment) != 3 || bagFinal.Equipment[2].Template != plan.PaidItems[0].Template {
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

func TestWorldSessionCardExitAutoGrantEmitsNoti14(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "card_exit.db")})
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
		RunID:      "88888888888888888888888888888888",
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
		return tx.Put("characters", "89", map[string]any{
			"id":             int64(89),
			"account_id":     int64(19),
			"profession":     0,
			"wire_id":        1,
			"config_version": lootCat.Source.Checksum,
			"state":          json.RawMessage(`{"level":5}`),
		})
	}); err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(19, 89)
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
	w := &worldSession{
		account:        19,
		role:           role,
		loot:           lootSvc,
		activeDungeon:  run,
		completionSent: true,
		resultSent:     true,
		cardPlan:       &plan,
		cardScrolled:   true,
		cardLayoutSent: true,
	}
	out, err := w.grantFreeCard(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].ID != 14 || out[1].ID != 71 {
		t.Fatalf("unexpected auto-grant packets: %+v", out)
	}
	bagAfter, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bagAfter.Equipment) != 1 || bagAfter.Equipment[0].Template != plan.Items[0].Template {
		t.Fatalf("auto-grant equipment=%+v, want %d", bagAfter.Equipment, plan.Items[0].Template)
	}
}
