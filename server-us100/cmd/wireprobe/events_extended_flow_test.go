package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func TestExtendedEventsBroadcastInitProgressionAndCommands(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ext_ev.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "ext-event-tester")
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
		Name:          "ExtEventsHero",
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
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum

	pol := events.DefaultActive()
	evPath := filepath.Join(dir, "events.json")
	rawPol, _ := json.Marshal(pol)
	if err := os.WriteFile(evPath, rawPol, 0600); err != nil {
		t.Fatal(err)
	}

	w := &worldSession{
		account:    acctID,
		role:       role,
		eventsPath: evPath,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
	}

	// 1. Neutral() must NOT emit extended events in NOTI 108 or extended init NOTIs.
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)
	neutralBytes, err := buildActiveEventsPayload(events.Neutral(), now)
	if err != nil {
		t.Fatal(err)
	}
	if cnt := binary.LittleEndian.Uint16(neutralBytes[0:2]); cnt >= 10 {
		t.Fatalf("expected Neutral() NOTI 108 to omit extended events, got count=%d", cnt)
	}
	if initN := w.interactiveEventInitPackets(events.Neutral(), now); len(initN) != 1 { // only 4189
		t.Fatalf("expected Neutral() init packets to only contain 4189, got %d", len(initN))
	}

	// 2. DefaultActive() must emit all 19 extended event IDs in NOTI 108 and all init NOTIs.
	activeBytes, err := buildActiveEventsPayload(pol, now)
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := map[uint16]bool{
		89: true, 320: true, 390: true, 413: true, 502: true,
		511: true, 514: true, 516: true, 518: true, 519: true,
		599: true, 615: true, 616: true, 620: true, 675: true,
		800: true, 802: true, 852: true, 878: true,
	}
	{
		rd := func(off int) (string, int) {
			n := int(binary.LittleEndian.Uint32(activeBytes[off : off+4]))
			return string(activeBytes[off+4 : off+4+n]), off + 4 + n
		}
		cnt := int(binary.LittleEndian.Uint16(activeBytes[0:2]))
		off := 2
		found := map[uint16]bool{}
		for i := 0; i < cnt; i++ {
			id := binary.LittleEndian.Uint16(activeBytes[off : off+2])
			found[id] = true
			off += 2
			hasDetail := activeBytes[off]
			off++
			if hasDetail == 0 {
				continue
			}
			off += 2
			_, off = rd(off) // title
			_, off = rd(off) // subtitle
			_, off = rd(off) // desc
			off += 8         // timestamps
			link, next := rd(off)
			off = next
			if id == protocol.EventIDDnf17thBirthday && link != "Live/Event/Kor/2022/0804_ThingSSpecialMission/main.xui" {
				t.Fatalf("event 878 link=%q", link)
			}
			_, off = rd(off) // notice
			off++            // showOnCalendar
		}
		for id := range wantIDs {
			if !found[id] {
				t.Fatalf("missing extended event ID %d in NOTI 108", id)
			}
		}
	}

	initPkts := w.interactiveEventInitPackets(pol, now)
	wantNotis := map[uint16]int{
		protocol.NotiEv511MusicStatus:   20,
		protocol.NotiEv511MusicSchedule: 9,
		protocol.NotiEv514Valentine:     38,
		protocol.NotiEv518HimanStella:   128,
		protocol.NotiEv519PresentMintai: 72,
		protocol.NotiEv599AttendanceWar: 14,
		protocol.NotiEv615JarShop:       28,
		protocol.NotiEv878Birthday17th:  164,
		protocol.NotiAradPassMain:       protocol.AradPassStatusBytes,
		protocol.NotiAradPassExtra:      protocol.AradPassAuxBytes,
		protocol.NotiNewCharacterPass:   protocol.NewCharacterPassStatusBytes,
	}
	gotNotis := map[uint16]int{}
	for _, p := range initPkts {
		if p.Kind == 0 {
			gotNotis[p.ID] = len(p.Payload)
		}
	}
	for id, wantLen := range wantNotis {
		if gotLen, ok := gotNotis[id]; !ok || gotLen != wantLen {
			t.Fatalf("NOTI %d len=%d (present=%v), want %d", id, gotLen, ok, wantLen)
		}
	}

	// 3. Online tick & dungeon clears advance timers/progress and unlock claims.
	w.eventLastTickAt = now
	if tickPkts := w.onInteractiveEventTick(pol, now.Add(65*time.Minute)); len(tickPkts) == 0 {
		t.Fatalf("expected tick after 65m to emit updated NOTI packets")
	}
	for i := 0; i < 6; i++ {
		if clrPkts := w.onInteractiveEventClear(now.Add(66 * time.Minute)); len(clrPkts) == 0 {
			t.Fatalf("expected dungeon clear %d to emit extended updates", i+1)
		}
	}

	// 4. Test CMD 680/681 & CMD 1964 interactive handlers.
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 0, 351), now); err != nil {
		t.Fatalf("511 buff failed: %v", err)
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 1), now); err != nil {
		t.Fatalf("511 claim failed: %v", err)
	}
	// Run 6 additional dungeon clears across day+1/day+2 to accumulate >= 6 points on Event 514.
	for dOff := 1; dOff <= 2; dOff++ {
		dNow := now.AddDate(0, 0, dOff)
		for i := 0; i < 6; i++ {
			if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 1), dNow); err != nil {
				t.Fatalf("warmup 511 err: %v", err)
			}
			_ = w.onInteractiveEventClear(dNow)
		}
		cmd514Day := make([]byte, 18)
		binary.LittleEndian.PutUint32(cmd514Day[13:17], 0)
		cmd514Day[17] = 3
		if _, err := w.handleEv514ValentineCommand(ctx, cmd514Day, dNow); err != nil {
			t.Fatalf("514 draw day+%d failed: %v", dOff, err)
		}
	}
	// Reset cmd514 back to base day draw + test action=0 (lottery) and action=1 (cumulative reward idx=0)
	cmd514 := make([]byte, 18)
	binary.LittleEndian.PutUint32(cmd514[13:17], 0)
	cmd514[17] = 1
	if _, err := w.handleEv514ValentineCommand(ctx, cmd514, now); err != nil {
		t.Fatalf("514 draw failed: %v", err)
	}
	cmd514Claim := make([]byte, 18)
	binary.LittleEndian.PutUint32(cmd514Claim[13:17], 1)
	cmd514Claim[17] = 0
	claimPkts514, err := w.handleEv514ValentineCommand(ctx, cmd514Claim, now)
	if err != nil {
		t.Fatalf("514 cumulative claim failed: %v", err)
	}
	var gotAccumBit bool
	for _, p := range claimPkts514 {
		if p.Kind == 0 && p.ID == protocol.NotiEv514Valentine && len(p.Payload) == 38 && (p.Payload[14]&1) != 0 {
			gotAccumBit = true
		}
	}
	if !gotAccumBit {
		t.Fatalf("expected NOTI 2168 accumClaimMask bit 0 set after claiming cumulative reward")
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(518, 0, 0), now); err != nil {
		t.Fatalf("518 purchase failed: %v", err)
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(519, 0, 0), now); err != nil {
		t.Fatalf("519 gift failed: %v", err)
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(599, 0, 0), now); err != nil {
		t.Fatalf("599 claim failed: %v", err)
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(615, 1, 1), now); err != nil {
		t.Fatalf("615 free jar failed: %v", err)
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(878, 0, 1), now); err != nil {
		t.Fatalf("878 claim failed: %v", err)
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(516, 0, 0), now); err != nil {
		t.Fatalf("516 free claim failed: %v", err)
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(802, 0, 0), now); err != nil {
		t.Fatalf("802 free claim failed: %v", err)
	}

	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Items) < 8 {
		t.Fatalf("expected >=8 distinct reward items granted across extended events, got %d (%+v)", len(bag.Items), bag.Items)
	}
}
