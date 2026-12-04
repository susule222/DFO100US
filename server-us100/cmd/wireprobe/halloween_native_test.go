package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"dfolan/internal/world"
)

func TestHalloweenEarnedTicketRunsBothForestsAndExchanges(t *testing.T) {
	bundle, receipt := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"), os.Getenv("US100_TEST_LEGACY_CLIENT_RECEIPT")
	if combined := os.Getenv("US100_TEST_HALLOWEEN_COMBINED_RECEIPT"); combined != "" {
		receipt = combined
	}
	if bundle == "" || receipt == "" {
		t.Skip("requires the source bundle and matching Halloween client candidate")
	}
	window, err := loadHalloweenClientCalendar(receipt)
	if err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join("..", "..", "configs", "us100")
	base, err := catalog.LoadDungeons(filepath.Join(conf, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootData, err := catalog.LoadLoot(filepath.Join(conf, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	hw, err := loadHalloweenRuntime(bundle, lootData.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	if hw.wispTemplate != catalog.LegacyHalloweenWispTemplate {
		t.Fatal("the imported wisp does not match the opt-in source")
	}
	hw.dailyCandidate, hw.clientCalendar = true, window
	ctx := context.Background()
	work := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(work, "halloween.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "isolated-halloween-full")
	if err != nil {
		t.Fatal(err)
	}
	p := events.Neutral()
	p.HalloweenForest = events.SummerAttendancePolicy{Enabled: true, StartsAt: window.start.Format(time.RFC3339), EndsAt: window.end.Format(time.RFC3339)}
	encoded, _ := json.Marshal(p)
	policyPath := filepath.Join(work, "events.json")
	if err := os.WriteFile(policyPath, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	var ordinary uint32
	var level byte
	var ids []uint32
	for id := range base.Dungeons {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		d := base.Dungeons[id]
		if id >= 100000000 || d.BasisLevel < 17 || d.BasisLevel > 100 || d.MinimumLevel > d.BasisLevel || d.NoFatigue || d.Tutorial || d.IsLostLand() || d.DungeonType != "" {
			continue
		}
		s, err := dungeon.Select(base, protocol.DungeonSelection{ID: id}, byte(d.BasisLevel), nil)
		if err == nil && !s.Room.Boss && len(s.Room.LayeredMaps) == 0 && s.EnemyAICount == 0 &&
			slices.ContainsFunc(s.Monsters, func(m protocol.DungeonMonster) bool {
				return !m.NonCombat && m.Rank == 0 && m.Team == 100 && m.SourceIndex < uint32(len(s.Monsters))
			}) {
			ordinary, level = id, byte(d.BasisLevel)
			break
		}
	}
	if ordinary == 0 {
		t.Fatal("no real ordinary room suitable for testing the wisp source")
	}
	st, err := inventory.SaveBag(json.RawMessage(fmt.Sprintf(`{"level":%d}`, level)), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{AccountID: account, Name: "ForestTest", ConfigVersion: lootData.Source.Checksum, State: st}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 42
	pos := storage.WorldPosition{Town: 1, Area: 0, X: 120, Y: 240}
	wc := catalog.WorldCatalog{Source: base.Source, Areas: map[string]catalog.WorldArea{
		catalog.AreaKey(1, 0): {Town: 1, Area: 0, Kind: "[gate]", Imports: []string{"map/common/(r)gate_seria.map"}, Walkable: [][4]int32{{0, 180, 220, 300}}},
	}}
	w := &worldSession{account: account, role: role, state: storage.WorldState{Position: pos}, level: level, eventsPath: policyPath,
		characters: &character.Service{Store: store}, service: &world.Service{Store: store, Catalog: wc}, dungeons: &base, halloween: hw,
		loot: &loot.Service{Store: store, Catalog: lootData, Rules: loot.Rules{Model: "halloween-native-replay"},
			BagRules: inventory.BagRules{Source: role.ConfigVersion, MissingStackLimit: 1000,
				Slots:       map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}, "[consume]": {9, 64}},
				SlotAliases: map[string]string{"[booster]": "[throw]", "[booster selection]": "[throw]", "[etc]": "[material]", "[recovery]": "[consume]"}}}}
	now := window.start.Add(time.Minute)
	before, _ := buildActiveEventsPayload(p, now, false)
	open, _ := buildActiveEventsPayload(p, now, w.halloweenCalendarActive(p, now))
	if bytes.Equal(open, before) || w.halloweenCalendarActive(p, window.end) {
		t.Fatal("matching native calendar not gated to the source window")
	}
	gate := func(id uint32) []byte {
		return binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, id), 0)
	}
	if _, err := w.dungeonGateAt(gate(halloweenRedForest), now); err == nil {
		t.Fatal("red forest admitted a player without an earned ticket")
	}
	claim := func(now time.Time) ([]outboundPacket, error) {
		return w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(uint32(protocol.EventNPCReturnItem)), now)
	}
	if pkts, err := claim(now); err != nil || len(pkts) == 0 || pkts[0].Payload[0] != 0 {
		t.Fatalf("empty progress didn't refuse: %+v %v", pkts, err)
	}
	combat := func(entity uint16, now time.Time) []outboundPacket {
		t.Helper()
		// Native-shaped owner report from the isolated combat driver; not a live packet capture.
		body := make([]byte, 64)
		binary.LittleEndian.PutUint32(body, uint32(entity))
		binary.LittleEndian.PutUint16(body[4:], w.role.WireID)
		pkts, err := w.monsterDeathAt(body, now)
		if err != nil || len(pkts) == 0 || pkts[0].ID != 39 {
			t.Fatalf("scene death %d: %+v %v", entity, pkts, err)
		}
		w.deathSent[entity] = true
		return pkts
	}
	load := func(run *dungeon.Session) {
		t.Helper()
		w.activeDungeon, w.deathSent, w.completionSent = run, map[uint16]bool{}, false
		if _, err := w.finishDungeonLoading(make([]byte, 16)); err != nil {
			t.Fatal(err)
		}
		run.Loaded = true // same dispatcher transition after successful CMD37 transmission.
	}
	season := events.SummerSeasonKey(window.start)
	for day, forest := range []uint32{halloweenRedForest, halloweenBlueForest} {
		now = window.start.AddDate(0, 0, day).Add(time.Minute)
		for k := uint32(1); k <= storage.HalloweenDailyGoal; k++ {
			run, err := dungeon.Select(base, protocol.DungeonSelection{ID: ordinary}, level, nil)
			if err != nil {
				t.Fatal(err)
			}
			w.addHalloweenWisp(run, now)
			i := slices.IndexFunc(run.Monsters, func(m protocol.DungeonMonster) bool { return m.Template == catalog.LegacyHalloweenWispTemplate })
			if i < 0 {
				t.Fatalf("candidate wisp unavailable at %d", k)
			}
			w.addHalloweenWisp(run, now) // revisited spawn layout can't add a second entity.
			load(run)
			packets := combat(run.Monsters[i].Entity, now)
			if len(packets) < 2 || packets[1].ID != protocol.NotiNPCReturnItemStatus || binary.LittleEndian.Uint32(packets[1].Payload[2:]) != k {
				t.Fatalf("unexpected NOTI1334 at %d: %+v", k, packets)
			}
			w.activeDungeon = nil
		}
		if pkts, err := claim(now); err != nil || len(pkts) != 3 || pkts[0].Payload[0] != 1 || pkts[2].ID != 14 {
			t.Fatalf("earned daily ticket not synced: %+v %v", pkts, err)
		}
		if pkts, err := w.dungeonGateAt(gate(forest), now); err != nil || len(pkts) != 1 || pkts[0].ID != 15 {
			t.Fatalf("candidate native gate %d: %+v %v", forest, pkts, err)
		}
		w.selectingDungeon = true
		selectBody := make([]byte, 24)
		binary.LittleEndian.PutUint32(selectBody, forest)
		run, plan, err := w.selectDungeonAt(selectBody, now)
		if err != nil || len(plan) != 4 || plan[0].ID != 16 || plan[3].ID != 29 {
			t.Fatalf("paid native entry %d: %+v %v", forest, plan, err)
		}
		if got, err := store.HalloweenTicketBalance(account, season); err != nil || got != 0 {
			t.Fatalf("daily admission did not spend its earned ticket: %d %v", got, err)
		}
		w.selectingDungeon = false
		load(run)
		for _, actor := range run.Monsters {
			if !actor.NonCombat {
				combat(actor.Entity, now)
			}
		}
		move := make([]byte, 144)
		copy(move, run.Maze.Boss[:])
		next, plan, err := w.moveDungeonRoom(move)
		if err != nil || len(plan) != 2 || !next.Room.Boss {
			t.Fatalf("missing authored boss-room transition for %d: %+v %v", forest, plan, err)
		}
		load(next)
		boss := slices.IndexFunc(next.Monsters, func(m protocol.DungeonMonster) bool { return m.Template == halloweenBoss && m.Rank == 3 })
		if boss < 0 {
			t.Fatalf("missing source rank-3 boss %d: %+v", forest, next.Monsters)
		}
		check := make([]byte, 16)
		binary.LittleEndian.PutUint16(check, w.role.WireID)
		binary.LittleEndian.PutUint16(check[2:], next.Monsters[boss].Entity)
		if pkts, err := w.bossCheck(check); err != nil || len(pkts) != 0 || next.Completed() {
			t.Fatalf("CMD117 before death should only remember source boss: %+v %v", pkts, err)
		}
		for _, actor := range next.Monsters {
			if !actor.NonCombat && !next.Dead[actor.Entity] {
				combat(actor.Entity, now)
			}
		}
		if !next.Completed() || w.drops == nil || len(w.drops.Objects) != 2 {
			t.Fatalf("expected source coin and box after boss %d: complete=%t, drops=%+v", forest, next.Completed(), w.drops)
		}
		for id, drop := range w.drops.Objects {
			pickup := make([]byte, 24)
			binary.LittleEndian.PutUint32(pickup, id)
			for i := 0; i < 2; i++ {
				pkts, err := w.pickup(pickup)
				if err != nil || len(pkts) != 3-i || pkts[0].ID != 43 || pkts[len(pkts)-1].ID != 14 {
					t.Fatalf("boss pickup %d pass %d: %+v %v", drop.Award.Template, i, pkts, err)
				}
			}
		}
		if result, err := w.legacyDungeonResult("halloween"); err != nil || len(result) != 3 || result[2].ID != 35 {
			t.Fatalf("missing native empty clear reward: %+v %v", result, err)
		}
		// Return to the same isolated town actor instead of starting another run.
		w.activeDungeon = nil
	}
	coins, err := store.HalloweenExchangeBalance(account, season)
	if err != nil || coins.Coins != 20 {
		t.Fatalf("source boss pickups did not credit 20 account coins: %+v %v", coins, err)
	}
	shop := make([]byte, 17)
	for i, word := range []uint32{10338097, 1, halloweenShopID, halloweenShopNPC} {
		binary.LittleEndian.PutUint32(shop[4*i:], word)
	}
	if pkts, _, err := w.handleNPCShopBuy(ctx, nil, shop, shop, now); err != nil || len(pkts) == 0 || pkts[0].ID != protocol.CmdNPCShopBuy {
		t.Fatalf("native shop buy: %+v %v", pkts, err)
	}
	if _, _, err := w.handleNPCShopBuy(ctx, nil, shop, shop, now); err == nil {
		t.Fatal("duplicate native shop buy wasn't refused")
	}
	coins, err = store.HalloweenExchangeBalance(account, season)
	if err != nil || coins.Coins != 17 {
		t.Fatalf("unexpected native purchase cost: %+v %v", coins, err)
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint32]uint32{10338210: 1, 10338211: 1, 10338097: 1}
	for _, item := range bag.Items {
		if want[item.Template] != item.Amount {
			t.Fatalf("unexpected bag contents: %+v", bag.Items)
		}
		delete(want, item.Template)
	}
	if len(want) != 0 || bag.Gold != 0 {
		t.Fatalf("wrong bag settlement: %+v missing %v", bag, want)
	}
}
