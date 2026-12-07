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

	// 4. Test CMD 680/681 & CMD 1964 interactive handlers in strictly monotonic time and verify NOTI 14 delivery.
	assertHasNoti14 := func(label string, pkts []outboundPacket) {
		t.Helper()
		for _, p := range pkts {
			if p.Kind == 0 && p.ID == 14 {
				return
			}
		}
		t.Fatalf("%s: expected NOTI 14 inventory update packet, got %+v", label, pkts)
	}
	tCmd := now.Add(66 * time.Minute)
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 0, 351), tCmd); err != nil {
		t.Fatalf("511 buff failed: %v", err)
	}
	pkts511, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 1), tCmd)
	if err != nil {
		t.Fatalf("511 claim failed: %v", err)
	}
	assertHasNoti14("511 claim", pkts511)
	pkts518, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(518, 0, 0), tCmd)
	if err != nil {
		t.Fatalf("518 purchase failed: %v", err)
	}
	assertHasNoti14("518 purchase", pkts518)
	pkts519, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(519, 0, 0), tCmd)
	if err != nil {
		t.Fatalf("519 gift failed: %v", err)
	}
	assertHasNoti14("519 gift", pkts519)
	pkts599, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(599, 0, 0), tCmd)
	if err != nil {
		t.Fatalf("599 claim failed: %v", err)
	}
	assertHasNoti14("599 claim", pkts599)
	pkts615Free, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(615, 1, 1), tCmd)
	if err != nil {
		t.Fatalf("615 free jar failed: %v", err)
	}
	assertHasNoti14("615 free jar", pkts615Free)
	pkts878, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(878, 0, 1), tCmd)
	if err != nil {
		t.Fatalf("878 claim failed: %v", err)
	}
	assertHasNoti14("878 claim", pkts878)
	pkts852, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(852, 0), tCmd)
	if err != nil {
		t.Fatalf("852 node claim failed: %v", err)
	}
	assertHasNoti14("852 node claim", pkts852)
	pkts516, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(516, 0, 0), tCmd)
	if err != nil {
		t.Fatalf("516 free claim failed: %v", err)
	}
	assertHasNoti14("516 free claim", pkts516)
	pkts802, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(802, 0, 0), tCmd)
	if err != nil {
		t.Fatalf("802 free claim failed: %v", err)
	}
	assertHasNoti14("802 free claim", pkts802)

	// 5. Event 620 weekly playtime claim reaches target at >=2h (same day/week), emits NOTI 14 once, and ignores duplicate week claims.
	later := now.Add(130 * time.Minute)
	w.eventLastTickAt = now.Add(65 * time.Minute)
	_ = w.onInteractiveEventTick(pol, later)
	pkts620, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(uint32(protocol.EventIDWeeklyTimeAttendance), 0, 0), later)
	if err != nil {
		t.Fatalf("620 weekly claim failed: %v", err)
	}
	assertHasNoti14("620 weekly claim", pkts620)
	pkts620Dup, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(uint32(protocol.EventIDWeeklyTimeAttendance), 0, 0), later)
	if err != nil {
		t.Fatalf("620 duplicate claim failed: %v", err)
	}
	for _, p := range pkts620Dup {
		if p.Kind == 0 && p.ID == 14 {
			t.Fatalf("620 duplicate claim in same week unexpectedly emitted NOTI 14: %+v", pkts620Dup)
		}
	}

	// 6. Event 615 paid coin draw emits coin deduction NOTI 14 followed by prize grant NOTI 14 before ACK.
	if _, err := w.grantActivityReward(ctx, "seed_ev615_coin", "us100-seed-coin-v1", 0, ev615CoinItem, 1, 0, later.Format("2006-01-02"), 0); err != nil {
		t.Fatalf("seed 615 coin failed: %v", err)
	}
	pkts615Paid, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(615, 1, 2), later)
	if err != nil {
		t.Fatalf("615 paid jar failed: %v", err)
	}
	var noti14Indices []int
	ackIdx := -1
	for i, p := range pkts615Paid {
		if p.Kind == 0 && p.ID == 14 {
			noti14Indices = append(noti14Indices, i)
		}
		if p.Kind == 1 && p.ID == protocol.CmdEventAction && ackIdx < 0 {
			ackIdx = i
		}
	}
	if len(noti14Indices) < 2 || ackIdx < 0 || noti14Indices[len(noti14Indices)-1] > ackIdx {
		t.Fatalf("expected >=2 NOTI 14 packets before event_615_ack, got noti14=%v ackIdx=%d (%+v)", noti14Indices, ackIdx, pkts615Paid)
	}
	lastNoti14 := pkts615Paid[noti14Indices[len(noti14Indices)-1]].Payload
	jarPoolTemplates := map[uint32]bool{}
	for _, entry := range ev615JarPools[1] {
		jarPoolTemplates[entry.Template] = true
	}
	foundJarRewardInNoti14 := false
	if len(lastNoti14) >= 3 && lastNoti14[0] == 0 {
		cnt := int(binary.LittleEndian.Uint16(lastNoti14[1:3]))
		const rowSize = 0xb1
		for i := 0; i < cnt && 3+(i+1)*rowSize <= len(lastNoti14); i++ {
			row := lastNoti14[3+i*rowSize : 3+(i+1)*rowSize]
			tpl := binary.LittleEndian.Uint32(row[2:6])
			amt := binary.LittleEndian.Uint32(row[6:10])
			if jarPoolTemplates[tpl] && amt > 0 {
				foundJarRewardInNoti14 = true
			}
		}
	}
	if !foundJarRewardInNoti14 {
		t.Fatalf("expected final NOTI 14 in 615 paid draw to reflect granted jar reward, got %x", lastNoti14)
	}

	// 7. Event 514 lottery draws across day+0..day+2 accumulate >= 6 points and unlock cumulative reward.
	cmd514 := make([]byte, 18)
	binary.LittleEndian.PutUint32(cmd514[13:17], 0)
	cmd514[17] = 1
	if _, err := w.handleEv514ValentineCommand(ctx, cmd514, later); err != nil {
		t.Fatalf("514 draw day+0 failed: %v", err)
	}
	var last514Day time.Time
	for dOff := 1; dOff <= 2; dOff++ {
		dNow := now.AddDate(0, 0, dOff)
		last514Day = dNow
		for i := 0; i < 6; i++ {
			_ = w.onInteractiveEventClear(dNow)
		}
		cmd514Day := make([]byte, 18)
		binary.LittleEndian.PutUint32(cmd514Day[13:17], 0)
		cmd514Day[17] = 3
		if _, err := w.handleEv514ValentineCommand(ctx, cmd514Day, dNow); err != nil {
			t.Fatalf("514 draw day+%d failed: %v", dOff, err)
		}
	}
	cmd514Claim := make([]byte, 18)
	binary.LittleEndian.PutUint32(cmd514Claim[13:17], 1)
	cmd514Claim[17] = 0
	claimPkts514, err := w.handleEv514ValentineCommand(ctx, cmd514Claim, last514Day)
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

	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	var count620, countCoin uint32
	for _, it := range bag.Items {
		if it.Template == ev620WeeklyRewards[0] {
			count620 += it.Amount
		}
		if it.Template == ev615CoinItem {
			countCoin += it.Amount
		}
	}
	if count620 != 1 {
		t.Fatalf("expected exactly 1x Event 620 reward %d in bag, got %d", ev620WeeklyRewards[0], count620)
	}
	if countCoin != 0 {
		t.Fatalf("expected Event 615 coin %d consumed, still has %d", ev615CoinItem, countCoin)
	}
	if len(bag.Items) < 10 {
		t.Fatalf("expected >=10 distinct reward items granted across extended events, got %d (%+v)", len(bag.Items), bag.Items)
	}
}
