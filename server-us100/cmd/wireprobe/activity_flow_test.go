package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHellPartyNoti28AndActivityClearFlow(t *testing.T) {
	// 1. Verify DungeonInfo encodes RandomHell coordinates at offsets 10..11
	infoNoHell := protocol.DungeonInfo(protocol.DungeonInfoState{ID: 3, Maze: 1, Boss: [2]byte{3, 0}})
	if infoNoHell[10] != 0xff || infoNoHell[11] != 0xff {
		t.Fatalf("default DungeonInfo hell = (%d,%d), want (255,255)", infoNoHell[10], infoNoHell[11])
	}
	infoHell := protocol.DungeonInfo(protocol.DungeonInfoState{
		ID: 3, Maze: 1, Boss: [2]byte{3, 0},
		HasRandomHell: true, RandomHell: [2]byte{2, 0},
	})
	if infoHell[10] != 2 || infoHell[11] != 0 {
		t.Fatalf("hell DungeonInfo hell = (%d,%d), want (2,0)", infoHell[10], infoHell[11])
	}

	// 2. Verify Dungeon Session AssignRandomHell picks a non-start non-boss room
	ds := &dungeon.Session{
		RunID:      "0123456789abcdef0123456789abcdef",
		Definition: catalog.DungeonDefinition{ID: 3, BasisLevel: 50},
		Maze: catalog.DungeonMaze{
			Start: [2]byte{0, 0},
			Boss:  [2]byte{2, 0},
			Rooms: []catalog.DungeonRoom{
				{X: 0, Y: 0, Map: 100},
				{X: 1, Y: 0, Map: 101},
				{X: 2, Y: 0, Map: 102, Boss: true},
			},
		},
		Room: catalog.DungeonRoom{X: 1, Y: 0, Map: 101},
	}
	if !ds.AssignRandomHell(42, 100, 1) {
		t.Fatalf("expected AssignRandomHell with 100%% chance to trigger")
	}
	if ds.HellRoom != [2]byte{1, 0} || !ds.IsHellRoom() {
		t.Fatalf("expected HellRoom (1,0), got %v (IsHellRoom=%v)", ds.HellRoom, ds.IsHellRoom())
	}

	// 3. Verify onActivityKill & onActivityClear credit mileage, daily challenge, and weekly reward
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "act.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "probe-us100")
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
		Name:          "Runner",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}

	evPath := filepath.Join(dir, "events.json")
	pol := events.DefaultActive()
	pol.DailyChallenge.KillTarget = 1
	pol.DailyChallenge.ClearTarget = 1
	pol.WeeklyDungeon.WeeklyLimit = 6
	rawPol, _ := json.Marshal(pol)
	if err := os.WriteFile(evPath, rawPol, 0600); err != nil {
		t.Fatal(err)
	}

	bagRules := inventory.BagRules{
		Source:            checksum,
		EquipmentSlots:    [2]uint16{9, 64},
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{
		Items: map[uint32]catalog.LootItem{
			10327281: {ID: 10327281, Kind: "stackable", StackableType: "[material]", StackLimit: 1000},
			10327282: {ID: 10327282, Kind: "stackable", StackableType: "[material]", StackLimit: 1000},
		},
	}
	lootCat.Source.Checksum = checksum
	w := &worldSession{
		account:       acctID,
		role:          role,
		activeDungeon: ds,
		eventsPath:    evPath,
		characters:    &character.Service{Store: store},
		loot:          &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
	}

	killPkts := w.onActivityKill(ctx)
	if len(killPkts) < 2 {
		t.Fatalf("expected inventory + mileage packets on daily kill completion, got %d", len(killPkts))
	}
	var sawKillMileage bool
	for _, p := range killPkts {
		if p.Kind == 0 && p.ID == protocol.NotiMileageUpdate {
			if len(p.Payload) != 13 || p.Payload[0] != protocol.MileageReasonGeneric {
				t.Fatalf("unexpected kill NOTI 524 payload: %x", p.Payload)
			}
			if oldM, newM := binary.LittleEndian.Uint32(p.Payload[1:5]), binary.LittleEndian.Uint32(p.Payload[5:9]); oldM != 0 || newM != 10 {
				t.Fatalf("kill NOTI 524 old=%d new=%d, want 0->10", oldM, newM)
			}
			sawKillMileage = true
		}
	}
	if !sawKillMileage {
		t.Fatalf("expected NOTI 524 on daily kill mileage grant")
	}

	clearPkts := w.onActivityClear(ctx)
	if len(clearPkts) < 3 {
		t.Fatalf("expected mileage + daily clear + weekly packets, got %d", len(clearPkts))
	}
	var sawDungeonMileage bool
	for _, p := range clearPkts {
		if p.Kind == 0 && p.ID == protocol.NotiMileageUpdate && p.Payload[0] == protocol.MileageReasonDungeon {
			oldM := binary.LittleEndian.Uint32(p.Payload[1:5])
			newM := binary.LittleEndian.Uint32(p.Payload[5:9])
			dailyM := binary.LittleEndian.Uint32(p.Payload[9:13])
			if oldM != 10 || newM != 12 || dailyM != 2 {
				t.Fatalf("dungeon clear NOTI 524 old=%d new=%d daily=%d, want 10->12 daily=2", oldM, newM, dailyM)
			}
			sawDungeonMileage = true
		}
	}
	if !sawDungeonMileage {
		t.Fatalf("expected NOTI 524 (reason=%d) on dungeon clear", protocol.MileageReasonDungeon)
	}

	_, mileage, err := store.AccountBalances(ctx, acctID)
	// 10 (daily kill) + 2 (dungeon clear) + 10 (daily clear) + 15 (weekly bonus) = 37
	if err != nil || mileage != 37 {
		t.Fatalf("mileage after kill+clear = %d, want 37, err=%v", mileage, err)
	}
	dailyEarned, err := store.AccountDailyMileage(ctx, acctID, w.activityDay(time.Now()))
	if err != nil || dailyEarned != 2 {
		t.Fatalf("daily contents mileage = %d, want 2, err=%v", dailyEarned, err)
	}
	fp := fundsPayload(1234)
	if len(fp) != 9 || fp[0] != 1 || binary.LittleEndian.Uint32(fp[1:5]) != 1234 || binary.LittleEndian.Uint32(fp[5:9]) != 1 {
		t.Fatalf("unexpected NOTI 53 fundsPayload: %x", fp)
	}
}

func TestActiveEventsCalendarHUDAndLiveActivation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "live_act.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "probe-us100")
	if err != nil {
		t.Fatal(err)
	}
	// Grant active Neo Premium Plus so we verify event fatigue bonus stacks on top of 273!
	if err := store.ExtendPremiumContracts(ctx, acctID, map[byte]int64{storage.NeoPremiumPlusKind: 30}); err != nil {
		t.Fatal(err)
	}

	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "EventTester",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 9

	evPath := filepath.Join(dir, "events.json")
	pol := events.DefaultActive()
	pol.Extra.PCBangBonusEnabled = true
	rawPol, _ := json.Marshal(pol)
	if err := os.WriteFile(evPath, rawPol, 0600); err != nil {
		t.Fatal(err)
	}

	// 1) Verify buildActiveEventsPayload emits all active calendar/HUD entries with HasDetail=1 and ShowOnCalendar=1
	now := time.Date(2026, 11, 27, 21, 0, 0, 0, time.Local)
	evBytes, err := buildActiveEventsPayload(pol, now)
	if err != nil {
		t.Fatal(err)
	}
	if count := binary.LittleEndian.Uint16(evBytes[0:2]); count < 11 {
		t.Fatalf("expected >=11 active events (including companion 388) in NOTI 108, got %d", count)
	}
	// Verify every detailed NOTI 108 entry leaves Description (URL) empty, puts
	// [text_control] markup in Notice, registers companion 388, and includes Part-2 param for 607!
	{
		rd := func(off int) (string, int) {
			n := int(binary.LittleEndian.Uint32(evBytes[off : off+4]))
			return string(evBytes[off+4 : off+4+n]), off + 4 + n
		}
		cnt := int(binary.LittleEndian.Uint16(evBytes[0:2]))
		off := 2
		var saw115, saw388, saw131, saw4189 bool
		seen := make(map[uint16]bool)
		for i := 0; i < cnt; i++ {
			evID := binary.LittleEndian.Uint16(evBytes[off : off+2])
			seen[evID] = true
			off += 2
			hasDetail := evBytes[off]
			off++
			if hasDetail == 0 {
				switch evID {
				case protocol.EventIDFatigueExpress:
					saw115 = true
				case eventIDMiningMission:
					saw388 = true
				case eventIDMileageShop:
					saw131 = true
				case protocol.EventIDCapsuleDraw:
					saw4189 = true
				case protocol.EventIDThreeBuff,
					protocol.EventIDEpicDropBuff,
					protocol.EventIDPcRoomContractPremium,
					protocol.EventIDNewbieMinInfo,
					protocol.EventIDNewbieParty,
					protocol.EventIDNewbieChat:
				default:
					t.Fatalf("unexpected non-detail entry %d eventID=%d", i, evID)
				}
				continue
			}
			if hasDetail != 1 {
				t.Fatalf("entry %d hasDetail=%d, want 0 or 1", i, hasDetail)
			}
			off += 2 // eventType + colorType
			_, off = rd(off) // title
			_, off = rd(off) // subtitle
			descURL, next := rd(off)
			off = next
			if descURL != "" {
				t.Fatalf("entry %d Description(URL)=%q, want empty so dead hyperlink stays hidden", i, descURL)
			}
			off += 8         // start + end
			_, off = rd(off) // link
			notice, next := rd(off)
			off = next
			if len(notice) == 0 || notice[:14] != "[text_control]" {
				t.Fatalf("entry %d Notice=%q, want [text_control] markup", i, notice)
			}
			if evBytes[off] != 1 {
				t.Fatalf("entry %d ShowOnCalendar=%d, want 1", i, evBytes[off])
			}
			off++
		}
		if !saw388 {
			t.Fatalf("expected companion Event 388 in NOTI 108 when SeriaWelcomeEnabled is true")
		}
		if !saw115 {
			t.Fatalf("expected Event 115 (FP Express) in NOTI 108")
		}
		if !saw4189 {
			t.Fatalf("expected Event 4189 (Neo Capsule Machine) in NOTI 108")
		}
		if !saw131 {
			t.Fatalf("expected companion Event 131 (Mileage Shop & checkout rebate) in NOTI 108 when Mileage.Enabled is true")
		}
		paramCount := evBytes[off]
		off++
		if paramCount != 2 {
			t.Fatalf("expected Part-2 paramCount=2 (Event 607 + Event 802), got %d", paramCount)
		}
		if len(evBytes)-off != 100 {
			t.Fatalf("expected 100 bytes of Part-2 params, got %d", len(evBytes)-off)
		}
		if pEvID := binary.LittleEndian.Uint16(evBytes[off : off+2]); pEvID != eventIDReturneeCare {
			t.Fatalf("Part-2 param[0] eventID=%d, want %d", pEvID, eventIDReturneeCare)
		}
		if p0 := binary.LittleEndian.Uint32(evBytes[off+2 : off+6]); p0 != 1 {
			t.Fatalf("Part-2 param[0][0]=%d, want 1", p0)
		}
		off += 50
		if pEvID2 := binary.LittleEndian.Uint16(evBytes[off : off+2]); pEvID2 != uint16(protocol.EventIDNewCharacterPass) {
			t.Fatalf("Part-2 param[1] eventID=%d, want %d", pEvID2, protocol.EventIDNewCharacterPass)
		}
		start802 := binary.LittleEndian.Uint32(evBytes[off+2 : off+6])
		end802 := binary.LittleEndian.Uint32(evBytes[off+6 : off+10])
		if start802 == 0 || end802 <= start802 {
			t.Fatalf("Part-2 Event 802 timestamps invalid: start=%d end=%d", start802, end802)
		}
	}

	// 2) Verify syncGrantedBag hot-pushes CMD 1959 (time sync), NOTI 108 (events),
	// NOTI 36 (fatigue 156+30+117 = 303), and automatic extra.* login perks!
	bagRules := inventory.BagRules{
		Source:            checksum,
		EquipmentSlots:    [2]uint16{9, 64},
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	fatigueSvc := &character.FatigueService{
		Store:      store,
		Rules:      character.FatigueRules{DailyLimit: 156, RoomCost: 1},
		Location:   time.Local,
		EventsPath: evPath,
	}
	w := &worldSession{
		account:    acctID,
		role:       role,
		eventsPath: evPath,
		characters: &character.Service{Store: store},
		fatigue:    fatigueSvc,
		loot:       &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
	}

	var sent []outboundPacket
	err = w.syncGrantedBag(acctID, role.ID, func(kind byte, id uint16, payload []byte) error {
		sent = append(sent, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}, func(map[string]any) {})
	if err != nil {
		t.Fatal(err)
	}

	var saw1959, saw108, saw36 bool
	var fpLimit uint16
	for _, p := range sent {
		if p.Kind == 1 && p.ID == 1959 {
			saw1959 = true
		}
		if p.Kind == 0 && p.ID == 108 {
			saw108 = true
		}
		if p.Kind == 0 && p.ID == 36 && len(p.Payload) >= 4 {
			saw36 = true
			fpLimit = binary.LittleEndian.Uint16(p.Payload[2:4])
		}
	}
	if !saw1959 || !saw108 || !saw36 {
		t.Fatalf("expected live sync to push CMD 1959 + NOTI 108 + NOTI 36, got 1959=%v 108=%v 36=%v", saw1959, saw108, saw36)
	}
	// Weekday (2026-11-27 Fri): 156 base + 30 PC Bang + 117 Neo Plus = 303 (or 459 if weekend).
	if fpLimit < 303 {
		t.Fatalf("expected fatigue limit >= 303 (Neo Plus + PC Bang stacked), got %d", fpLimit)
	}

	// Verify automatic extra.* perks were granted and materials landed in [material] slots 121..176
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if bag.Gold != 950000 { // 100k + 300k + 500k + 50k
		t.Fatalf("expected 950000 gold from auto extra perks, got %d", bag.Gold)
	}
	var hasRyanMat, hasCrystalMat bool
	for _, it := range bag.Items {
		if it.Template == 10327281 && it.Amount == 20 && it.Slot >= 121 && it.Slot <= 176 {
			hasRyanMat = true
		}
		if it.Template == 10327282 && it.Amount == 50 && it.Slot >= 121 && it.Slot <= 176 {
			hasCrystalMat = true
		}
	}
	if !hasRyanMat || !hasCrystalMat {
		t.Fatalf("expected materials in [material] tab, bag=%+v", bag.Items)
	}

	// Second login/sync on same day must be strictly idempotent (no duplicate gold or items)
	dupPkts := w.onActivityLogin(ctx)
	if len(dupPkts) != 0 {
		t.Fatalf("expected idempotent second onActivityLogin to emit 0 packets, got %d", len(dupPkts))
	}

	// Verify live GM Mileage top-up syncs via NOTI 413 (9 bytes) without abusing NOTI 53
	if _, _, err := store.AddAccountMileage(ctx, acctID, 250, "", 0); err != nil {
		t.Fatal(err)
	}
	var gmSent []outboundPacket
	if err := w.syncGrantedBag(acctID, role.ID, func(kind byte, id uint16, payload []byte) error {
		gmSent = append(gmSent, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}, func(map[string]any) {}); err != nil {
		t.Fatal(err)
	}
	var saw413 bool
	for _, p := range gmSent {
		if p.Kind == 0 && p.ID == 53 {
			t.Fatalf("expected GM Mileage-only sync not to emit NOTI 53, got %x", p.Payload)
		}
		if p.Kind == 0 && p.ID == protocol.NotiMileageRestore {
			if len(p.Payload) != 9 || p.Payload[0] != 1 {
				t.Fatalf("unexpected NOTI 413 payload: %x", p.Payload)
			}
			// 10+20+30+5 (auto extra perks) + 250 = 315
			if got := binary.LittleEndian.Uint32(p.Payload[1:5]); got != 315 {
				t.Fatalf("NOTI 413 mileage = %d, want 315", got)
			}
			saw413 = true
		}
	}
	if !saw413 {
		t.Fatalf("expected NOTI 413 on GM Mileage top-up")
	}

	// Verify live contract deactivation (single kind & full clear) emits NOTI 66 with seconds=0.
	if err := store.ExtendPremiumContracts(ctx, acctID, map[byte]int64{
		storage.ConquerorContractKind: 7,
		storage.TacticianContractKind: 7,
	}); err != nil {
		t.Fatal(err)
	}
	var addPkts []outboundPacket
	if err := w.syncGrantedBag(acctID, role.ID, func(kind byte, id uint16, payload []byte) error {
		addPkts = append(addPkts, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}, func(map[string]any) {}); err != nil {
		t.Fatal(err)
	}
	// Now clear all contracts on the account (simulating Activity Center "清除全部契约").
	if _, err := store.ApplyAdminOp(ctx, storage.AdminOpRequest{
		ID:          "test-clear-all-contracts",
		AccountID:   acctID,
		CharacterID: role.ID,
		Operator:    "test",
		Reason:      "clear contracts",
		Request:     json.RawMessage(`{"action":"contract","contract_kind":255,"contract_days":0}`),
	}, func(atx *storage.AdminTx, _ *storage.Character) (json.RawMessage, json.RawMessage, error) {
		for _, k := range []byte{storage.NeoPremiumPlusKind, storage.ConquerorContractKind, storage.TacticianContractKind} {
			if _, err := atx.SetAccountPremiumContract(k, 0, time.Now().Unix()); err != nil {
				return nil, nil, err
			}
		}
		return nil, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	var clearPkts []outboundPacket
	if err := w.syncGrantedBag(acctID, role.ID, func(kind byte, id uint16, payload []byte) error {
		clearPkts = append(clearPkts, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}, func(map[string]any) {}); err != nil {
		t.Fatal(err)
	}
	clearedKinds := map[byte]bool{}
	for _, p := range clearPkts {
		if p.Kind == 0 && p.ID == 66 && len(p.Payload) == 11 && p.Payload[0] == 2 && p.Payload[1] == 0 {
			if sec := binary.LittleEndian.Uint64(p.Payload[3:11]); sec == 0 {
				clearedKinds[p.Payload[2]] = true
			}
		}
	}
	for _, want := range []byte{storage.NeoPremiumPlusKind, storage.ConquerorContractKind, storage.TacticianContractKind} {
		if !clearedKinds[want] {
			t.Fatalf("expected NOTI 66 seconds=0 for cleared contract kind %d, got %+v", want, clearedKinds)
		}
	}
}
