package main

import (
	"bytes"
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
	"dfolan/internal/world"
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
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[booster]": {65, 120}, "[material]": {121, 176}},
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
			var title, subtitle, desc, notice, link string
			title, off = rd(off)
			subtitle, off = rd(off)
			desc, off = rd(off)
			off += 8 // timestamps
			link, off = rd(off)
			if id == protocol.EventIDDnf17thBirthday && link != "Live/Event/Kor/2022/0804_ThingSSpecialMission/main.xui" {
				t.Fatalf("event 878 link=%q", link)
			}
			notice, off = rd(off)
			off++ // showOnCalendar
			if wantIDs[id] {
				if title != "" {
					t.Fatalf("event %d NOTI 108 Title=%q, want empty so PVF TitleString is preserved", id, title)
				}
				for field, val := range map[string]string{"title": title, "subtitle": subtitle, "desc": desc, "notice": notice} {
					for i := 0; i < len(val); i++ {
						if val[i] >= 0x80 {
							t.Fatalf("event %d NOTI 108 %s contains non-ASCII byte %#x (%q) which garbles under CP437", id, field, val[i], val)
						}
					}
				}
			}
		}
		for id := range wantIDs {
			if !found[id] {
				t.Fatalf("missing extended event ID %d in NOTI 108", id)
			}
		}
	}

	initPkts := w.interactiveEventInitPackets(pol, now)
	wantNotis := map[uint16]int{
		protocol.NotiEv320DailyGift:     1,
		protocol.NotiEv413FriendInfo:    16,
		protocol.NotiEv511MusicStatus:   20,
		protocol.NotiEv511MusicSchedule: 9,
		protocol.NotiEv514Valentine:     38,
		protocol.NotiEv518HimanStella:   128,
		protocol.NotiEv519PresentMintai: 72,
		protocol.NotiEv599AttendanceWar: 14,
		protocol.NotiEv615JarShop:       28,
		protocol.NotiEv616EpicDropBuff:  32,
		protocol.NotiEv620WeeklyTime:    8,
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
		if p.Kind == 0 && p.ID == protocol.NotiEv514Valentine && len(p.Payload) == 38 {
			if binary.LittleEndian.Uint16(p.Payload[0:2]) != 0 || p.Payload[4] != 5 || p.Payload[5] != 2 || p.Payload[6] != 0xff {
				t.Fatalf("unexpected initial NOTI 2168 bytes: has=%d rem=%d clears=%d last0=%#x", binary.LittleEndian.Uint16(p.Payload[0:2]), p.Payload[4], p.Payload[5], p.Payload[6])
			}
		}
		if p.Kind == 0 && p.ID == protocol.NotiAradPassMain && len(p.Payload) > 0 && p.Payload[0] != 2 {
			t.Fatalf("expected Ev516 Royal Pass Prefix[0]=2, got %d", p.Payload[0])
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
	pkts511Sel, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 0, 4), tCmd)
	if err != nil {
		t.Fatalf("511 buff select failed: %v", err)
	}
	var saw511Status, saw511VBAdd bool
	for _, p := range pkts511Sel {
		if p.Kind == 0 && p.ID == protocol.NotiEv511MusicStatus && len(p.Payload) == 20 {
			saw511Status = true
			if binary.LittleEndian.Uint16(p.Payload[0:2]) != 6 ||
				binary.LittleEndian.Uint16(p.Payload[2:4]) != 4 ||
				binary.LittleEndian.Uint32(p.Payload[4:8]) != 1<<4 ||
				p.Payload[8] != 0 ||
				binary.LittleEndian.Uint16(p.Payload[9:11]) != 0 {
				t.Fatalf("unexpected NOTI 2132 after buff select: %x", p.Payload)
			}
		}
		if p.Kind == 0 && p.ID == protocol.NotiVariousBuffAdd && len(p.Payload) == 17 {
			saw511VBAdd = true
			if p.Payload[0] != 1 || binary.LittleEndian.Uint32(p.Payload[1:5]) != 357 || binary.LittleEndian.Uint32(p.Payload[5:9]) != 0 {
				t.Fatalf("unexpected NOTI 473 after buff 4 select: %x", p.Payload)
			}
		}
	}
	if !saw511Status || !saw511VBAdd {
		t.Fatalf("expected NOTI 2132 & NOTI 473 on 511 buff select, got %+v", pkts511Sel)
	}
	// Selecting another buff on the same day must be refused.
	pkts511Dup, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 0, 2), tCmd)
	if err != nil || len(pkts511Dup) == 0 || pkts511Dup[0].ID != protocol.CmdEventQuery || pkts511Dup[0].Payload[0] != 0 {
		t.Fatalf("expected second buff select on same day refused, got %+v err=%v", pkts511Dup, err)
	}
	// Encore before 75% (step < 15) must also be refused without granting or consuming.
	pkts511EarlyEncore, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 1), tCmd)
	if err != nil || len(pkts511EarlyEncore) == 0 || pkts511EarlyEncore[0].ID != protocol.CmdEventQuery || pkts511EarlyEncore[0].Payload[0] != 0 {
		t.Fatalf("expected early 511 encore refused, got %+v err=%v", pkts511EarlyEncore, err)
	}
	// Relogging on same day re-emits active NOTI 473 (357) and NOTI 2132 (selected=4).
	relog511 := w.interactiveEventInitPackets(pol, tCmd)
	var relogHas473 bool
	for _, p := range relog511 {
		if p.Kind == 0 && p.ID == protocol.NotiVariousBuffAdd && len(p.Payload) == 17 && binary.LittleEndian.Uint32(p.Payload[1:5]) == 357 {
			relogHas473 = true
		}
	}
	if !relogHas473 {
		t.Fatalf("expected relog init to re-emit NOTI 473 (357), got %+v", relog511)
	}
	// Auto-granted 25% milestone ticket (50061818 x4 in Space 0x2a) and flyers (50061837 in [material] 121..176) from 6 clears.
	if b, bErr := inventory.ReadBag(w.role.State); bErr != nil || b.Space2A[ev511TicketItem] != 4 || bagTemplateTotal(b, ev511FlyerItem) < 6 {
		t.Fatalf("expected 4x ev511TicketItem in Space2A and >=6x ev511FlyerItem after 6 clears, got space2a=%d flyer=%d err=%v", b.Space2A[ev511TicketItem], bagTemplateTotal(b, ev511FlyerItem), bErr)
	} else {
		for _, it := range b.Items {
			if it.Template == ev511TicketItem {
				t.Fatalf("ev511TicketItem %d must live only in Space 0x2a, found in Space 0 slot %d", ev511TicketItem, it.Slot)
			}
			if it.Template == ev511FlyerItem && (it.Slot < 121 || it.Slot > 176) {
				t.Fatalf("ev511FlyerItem %d placed in non-material slot %d, want [121..176]", ev511FlyerItem, it.Slot)
			}
		}
	}
	// Verify Space 0x2a restore contains Event 518/615/519/511 currencies at slots 8..11 before consumption.
	if djRestore, djErr := danjiSpaceRestorePayload(w.role.State); djErr != nil {
		t.Fatalf("danjiSpaceRestorePayload failed: %v", djErr)
	} else {
		rows2A := compatDecodeSpace2ARows(t, djRestore)
		if rows2A[8][0] != ev518CoinItem || rows2A[8][1] == 0 || rows2A[10][0] != ev519MaterialItem || rows2A[10][1] == 0 || rows2A[11] != [2]uint32{ev511TicketItem, 4} {
			t.Fatalf("expected Space 0x2a slot 8 (%d), slot 10 (%d), slot 11 (%d x4) populated, got %+v", ev518CoinItem, ev519MaterialItem, ev511TicketItem, rows2A)
		}
	}
	pkts518, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(518, 0, 0), tCmd)
	if err != nil {
		t.Fatalf("518 purchase failed: %v", err)
	}
	assertHasNoti14("518 purchase", pkts518)
	var saw518Space2A bool
	for _, p := range pkts518 {
		if p.Kind == 0 && p.ID == 14 && len(p.Payload) > 0 && p.Payload[0] == 0x2a {
			saw518Space2A = true
		}
	}
	if !saw518Space2A {
		t.Fatalf("518 purchase did not emit Space 0x2a NOTI 14 update: %+v", pkts518)
	}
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
	// Free Jar 0 (0-based jarIdx=0) draw: emits NOTI 14, ACK 680 [1, 0, tpl, cnt], NOTI 2151 (free used=1, mask[0]=0, totalDraws=0).
	pkts615Free, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(615, 1, 0), tCmd)
	if err != nil {
		t.Fatalf("615 free jar failed: %v", err)
	}
	assertHasNoti14("615 free jar", pkts615Free)
	var freeAckOK, freeNotiOK bool
	for _, p := range pkts615Free {
		if p.Kind == 1 && p.ID == protocol.CmdEventAction && len(p.Payload) == 45 && p.Payload[0] == 1 {
			sub := binary.LittleEndian.Uint32(p.Payload[5:9])
			jarIdx := binary.LittleEndian.Uint32(p.Payload[9:13])
			tpl := binary.LittleEndian.Uint32(p.Payload[13:17])
			cnt := binary.LittleEndian.Uint32(p.Payload[17:21])
			if sub == 1 && jarIdx == 0 && tpl != 0 && cnt != 0 {
				freeAckOK = true
			}
		}
		if p.Kind == 0 && p.ID == protocol.NotiEv615JarShop && len(p.Payload) == 28 {
			if binary.LittleEndian.Uint32(p.Payload[0:4]) == 0 &&
				p.Payload[16] == 1 &&
				binary.LittleEndian.Uint32(p.Payload[20:24]) == 0 {
				freeNotiOK = true
			}
		}
	}
	if !freeAckOK || !freeNotiOK {
		t.Fatalf("615 free jar unexpected packets: ack=%v noti=%v pkts=%+v", freeAckOK, freeNotiOK, pkts615Free)
	}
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
	// Test Event 516 daily PassCharTab reward (CMD 680 [516, 3]) and Royal Rental Exclusive Equipment (CMD 681 [516, 6/5])
	init516 := ev516StatusPacket(w.loadEventUIState(tCmd).Ext)
	if len(init516.Payload) != protocol.AradPassStatusBytes || init516.Payload[750] != 1 || init516.Payload[751] != 1 {
		t.Fatalf("expected initial Royal NOTI 2216 Trailer[302]=1 and Trailer[303]=1, got %v/%v", init516.Payload[750], init516.Payload[751])
	}
	cmd516Daily := make([]byte, 8)
	binary.LittleEndian.PutUint32(cmd516Daily[0:4], 516)
	binary.LittleEndian.PutUint32(cmd516Daily[4:8], 3)
	pkts516Daily, err := w.handleEventCommand(ctx, protocol.CmdEventAction, cmd516Daily, tCmd)
	if err != nil {
		t.Fatalf("516 daily claim failed: %v", err)
	}
	assertHasNoti14("516 daily claim", pkts516Daily)
	var saw516DailyFlags bool
	for _, p := range pkts516Daily {
		if p.Kind == 0 && p.ID == protocol.NotiAradPassMain && len(p.Payload) == protocol.AradPassStatusBytes {
			if p.Payload[448] == 1 && p.Payload[750] == 1 && p.Payload[751] == 1 {
				saw516DailyFlags = true
			}
		}
	}
	if !saw516DailyFlags {
		t.Fatalf("expected NOTI 2216 Trailer[0]=1 while keeping Trailer[302]=1, Trailer[303]=1 after daily claim, got %+v", pkts516Daily)
	}
	// Duplicate daily claim via CMD 680 [516, 3] on same day must be idempotent (no second NOTI 14).
	pkts516DailyDup, err := w.handleEventCommand(ctx, protocol.CmdEventAction, cmd516Daily, tCmd)
	if err != nil {
		t.Fatalf("516 daily dup failed: %v", err)
	}
	for _, p := range pkts516DailyDup {
		if p.Kind == 0 && p.ID == 14 {
			t.Fatalf("516 duplicate daily claim unexpectedly emitted NOTI 14: %+v", pkts516DailyDup)
		}
	}
	// Sending repeat action [516, 5] before initial claim must be ignored (no NOTI 14, keep Trailer[302]=1, Trailer[303]=1).
	pkts516RentEarlyRepeat, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(516, 5)[:8], tCmd)
	if err != nil {
		t.Fatalf("516 early repeat rental failed: %v", err)
	}
	var sawEarlyStatus bool
	for _, p := range pkts516RentEarlyRepeat {
		if p.Kind == 0 && p.ID == 14 {
			t.Fatalf("516 early repeat rental unexpectedly emitted NOTI 14: %+v", pkts516RentEarlyRepeat)
		}
		if p.Kind == 0 && p.ID == protocol.NotiAradPassMain && len(p.Payload) == protocol.AradPassStatusBytes {
			if p.Payload[750] == 1 && p.Payload[751] == 1 {
				sawEarlyStatus = true
			}
		}
	}
	if !sawEarlyStatus {
		t.Fatalf("expected NOTI 2216 Trailer[302]=1 Trailer[303]=1 after ignored early repeat rental, got %+v", pkts516RentEarlyRepeat)
	}
	// First Royal Rental claim via CMD 681 [516, 6] AFTER daily reward is already claimed must grant all 4 rental boxes
	// and switch Trailer[302]=1, Trailer[303]=0 ("重新接收 (1/1)").
	pkts516Rent1, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(516, 6)[:8], tCmd)
	if err != nil {
		t.Fatalf("516 first rental claim failed: %v", err)
	}
	assertHasNoti14("516 first rental claim", pkts516Rent1)
	var sawRent1Status bool
	for _, p := range pkts516Rent1 {
		if p.Kind == 0 && p.ID == protocol.NotiAradPassMain && len(p.Payload) == protocol.AradPassStatusBytes {
			if p.Payload[448] == 1 && p.Payload[750] == 1 && p.Payload[751] == 0 {
				sawRent1Status = true
			}
		}
	}
	if !sawRent1Status {
		t.Fatalf("expected NOTI 2216 Trailer[302]=1 Trailer[303]=0 after first rental claim, got %+v", pkts516Rent1)
	}
	// Duplicate initial action [516, 6] (e.g. double-click) must NOT consume the repeat rental slot.
	pkts516RentDupInitial, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(516, 6)[:8], tCmd)
	if err != nil {
		t.Fatalf("516 duplicate initial rental failed: %v", err)
	}
	var sawDupInitStatus bool
	for _, p := range pkts516RentDupInitial {
		if p.Kind == 0 && p.ID == 14 {
			t.Fatalf("516 duplicate initial rental unexpectedly emitted NOTI 14: %+v", pkts516RentDupInitial)
		}
		if p.Kind == 0 && p.ID == protocol.NotiAradPassMain && len(p.Payload) == protocol.AradPassStatusBytes {
			if p.Payload[750] == 1 && p.Payload[751] == 0 {
				sawDupInitStatus = true
			}
		}
	}
	if !sawDupInitStatus {
		t.Fatalf("expected NOTI 2216 Trailer[302]=1 Trailer[303]=0 preserved after duplicate initial rental, got %+v", pkts516RentDupInitial)
	}
	// Second (repeat) Royal Rental claim via CMD 681 [516, 5] must grant all 4 boxes again and exhaust (Trailer[302]=0, Trailer[303]=0).
	pkts516Rent2, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(516, 5)[:8], tCmd)
	if err != nil {
		t.Fatalf("516 repeat rental claim failed: %v", err)
	}
	assertHasNoti14("516 repeat rental claim", pkts516Rent2)
	var sawRent2Status bool
	for _, p := range pkts516Rent2 {
		if p.Kind == 0 && p.ID == protocol.NotiAradPassMain && len(p.Payload) == protocol.AradPassStatusBytes {
			if p.Payload[750] == 0 && p.Payload[751] == 0 {
				sawRent2Status = true
			}
		}
	}
	if !sawRent2Status {
		t.Fatalf("expected NOTI 2216 Trailer[302]=0 Trailer[303]=0 after repeat rental claim, got %+v", pkts516Rent2)
	}
	bagRent, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatalf("ReadBag after rental claims failed: %v", err)
	}
	for _, wantTpl := range []uint32{10318417, 10319254, 10318548, 10319255} {
		var gotQty uint32
		for _, it := range bagRent.Items {
			if it.Template == wantTpl {
				gotQty += it.Amount
			}
		}
		if gotQty != 2 {
			t.Fatalf("expected template %d total qty=2 after initial+repeat rental, got %d", wantTpl, gotQty)
		}
	}
	// Third rental attempt via CMD 681 [516, 5] or [516, 6] must emit zero NOTI 14 packets.
	for _, act := range []uint32{5, 6} {
		pkts516RentDup, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(516, act)[:8], tCmd)
		if err != nil {
			t.Fatalf("516 exhausted rental (%d) failed: %v", act, err)
		}
		for _, p := range pkts516RentDup {
			if p.Kind == 0 && p.ID == 14 {
				t.Fatalf("516 exhausted rental (%d) unexpectedly emitted NOTI 14: %+v", act, pkts516RentDup)
			}
		}
	}
	pkts802, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(802, 0, 0), tCmd)
	if err != nil {
		t.Fatalf("802 free claim failed: %v", err)
	}
	assertHasNoti14("802 free claim", pkts802)

	// Verify Battle Pass custom schedule (NOTI 108 Start/End + EventInitParam) & unlock gating for 802 / 516
	polPass := pol
	polPass.BattlePass.BlitzPass = events.BattlePassSchedule{Enabled: true, DurationDays: 45}
	polPass.BattlePass.AradPass = events.BattlePassSchedule{Enabled: true, StartsAt: "2026-12-01", EndsAt: "2027-01-31"}
	evBody, err := buildActiveEventsPayload(polPass, now)
	if err != nil {
		t.Fatalf("buildActiveEventsPayload: %v", err)
	}
	wantBlitzStart, wantBlitzEnd := polPass.BattlePass.BlitzPass.ResolveWindow(now, 0, 0)
	// ActiveEventEntry for 802 carries StartTime/EndTime and EventInitParam for 802 carries [blitzStart, blitzEnd].
	wantInitBytes := make([]byte, 10)
	binary.LittleEndian.PutUint16(wantInitBytes[0:2], uint16(protocol.EventIDNewCharacterPass))
	binary.LittleEndian.PutUint32(wantInitBytes[2:6], uint32(wantBlitzStart))
	binary.LittleEndian.PutUint32(wantInitBytes[6:10], uint32(wantBlitzEnd))
	if !bytes.Contains(evBody, wantInitBytes) {
		t.Fatalf("NOTI 108 missing custom EventInitParam for 802 (%d..%d)", wantBlitzStart, wantBlitzEnd)
	}
	wantCalWin := make([]byte, 8)
	binary.LittleEndian.PutUint32(wantCalWin[0:4], uint32(wantBlitzStart))
	binary.LittleEndian.PutUint32(wantCalWin[4:8], uint32(wantBlitzEnd))
	if !bytes.Contains(evBody, wantCalWin) {
		t.Fatalf("NOTI 108 missing custom calendar window for 802 (%d..%d)", wantBlitzStart, wantBlitzEnd)
	}

	// Locking 802 sets NOTI 2104 Control=0 and blocks paid-track claims; unlocking restores Control=1 and allows claim.
	stPass := w.loadEventUIState(tCmd)
	stPass.Ext.Ev802XP = 20700
	stPass.Ext.Ev802PaidSet = true
	stPass.Ext.Ev802PaidUnlock = false
	stPass.Ext.Ev802PaidMask = 0
	stPass.Ext.Ev516XP = 50000
	stPass.Ext.Ev516TierSet = true
	stPass.Ext.Ev516Tier = 0
	stPass.Ext.Ev516PlusMask = 0
	stPass.Ext.Ev516RoyalMask = 0
	if err := w.saveEventUIState(stPass); err != nil {
		t.Fatalf("saveEventUIState: %v", err)
	}
	if p802Locked := ev802StatusPacket(stPass.Ext); p802Locked.Payload[0] != 0 {
		t.Fatalf("expected locked 802 Control=0, got %d", p802Locked.Payload[0])
	}
	pkts802PaidBlocked, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(802, 1, 1), tCmd)
	if err != nil {
		t.Fatalf("802 locked paid claim err: %v", err)
	}
	for _, p := range pkts802PaidBlocked {
		if p.Kind == 0 && p.ID == 14 {
			t.Fatalf("locked 802 paid claim unexpectedly granted NOTI 14")
		}
	}
	pkts516PaidBlocked, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(516, 1, 2), tCmd)
	if err != nil {
		t.Fatalf("516 locked plus claim err: %v", err)
	}
	for _, p := range pkts516PaidBlocked {
		if p.Kind == 0 && p.ID == 14 {
			t.Fatalf("free-tier 516 plus claim unexpectedly granted NOTI 14")
		}
	}

	stPass.Ext.Ev802PaidUnlock = true
	stPass.Ext.Ev516Tier = 1
	_ = w.saveEventUIState(stPass)
	if p802Unlocked := ev802StatusPacket(stPass.Ext); p802Unlocked.Payload[0] != 1 {
		t.Fatalf("expected unlocked 802 Control=1, got %d", p802Unlocked.Payload[0])
	}
	if p516Plus := ev516StatusPacket(stPass.Ext); p516Plus.Payload[0] != 1 {
		t.Fatalf("expected 516 Plus Prefix[0]=1, got %d", p516Plus.Payload[0])
	} else if p516Plus.Payload[750] != 0 || p516Plus.Payload[751] != 0 {
		t.Fatalf("expected non-Royal 516 Plus Trailer[302..303]=0/0, got %d/%d", p516Plus.Payload[750], p516Plus.Payload[751])
	}
	stPass.Ext.Ev516RentalCount = 0
	stPass.Ext.Ev516RentalClaimed = false
	_ = w.saveEventUIState(stPass)
	for _, act := range []uint32{5, 6} {
		pktsNonRoyalRent, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(516, act)[:8], tCmd)
		if err != nil {
			t.Fatalf("non-Royal 516 rental (%d) err: %v", act, err)
		}
		for _, p := range pktsNonRoyalRent {
			if p.Kind == 0 && p.ID == 14 {
				t.Fatalf("non-Royal 516 rental (%d) unexpectedly granted NOTI 14", act)
			}
		}
	}
	pkts802PaidOK, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(802, 1, 1), tCmd)
	if err != nil {
		t.Fatalf("802 unlocked paid claim err: %v", err)
	}
	assertHasNoti14("802 unlocked paid claim", pkts802PaidOK)
	pkts516PlusOK, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(516, 1, 2), tCmd)
	if err != nil {
		t.Fatalf("516 Plus claim err: %v", err)
	}
	assertHasNoti14("516 Plus claim", pkts516PlusOK)

	// 5. Event 620 weekly playtime claim via CMD 680 [620, 3, 0] reaches target at >=2h, emits NOTI 14 + NOTI 2162, and ignores duplicate week claims.
	later := now.Add(130 * time.Minute)
	w.eventLastTickAt = now.Add(65 * time.Minute)
	tickLater := w.onInteractiveEventTick(pol, later)
	var saw620Tick bool
	for _, p := range tickLater {
		if p.Kind == 0 && p.ID == protocol.NotiEv620WeeklyTime && len(p.Payload) == 8 {
			if p.Payload[4] == 0 && p.Payload[5] == 1 {
				saw620Tick = true
			}
		}
	}
	if !saw620Tick {
		t.Fatalf("expected tick at 130m to push NOTI 2162 with unlockedStages=1, got %+v", tickLater)
	}
	pkts620, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(uint32(protocol.EventIDWeeklyTimeAttendance), 3, 0), later)
	if err != nil {
		t.Fatalf("620 weekly claim failed: %v", err)
	}
	assertHasNoti14("620 weekly claim", pkts620)
	var saw620Claimed bool
	for _, p := range pkts620 {
		if p.Kind == 0 && p.ID == protocol.NotiEv620WeeklyTime && len(p.Payload) == 8 && p.Payload[4] == 1 && (p.Payload[6]&1) != 0 {
			saw620Claimed = true
		}
	}
	if !saw620Claimed {
		t.Fatalf("expected NOTI 2162 with claimedThisWeek=1 and claimedMask&1!=0, got %+v", pkts620)
	}
	pkts620Dup, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(uint32(protocol.EventIDWeeklyTimeAttendance), 3, 0), later)
	if err != nil {
		t.Fatalf("620 duplicate claim failed: %v", err)
	}
	for _, p := range pkts620Dup {
		if p.Kind == 0 && p.ID == 14 {
			t.Fatalf("620 duplicate claim in same week unexpectedly emitted NOTI 14: %+v", pkts620Dup)
		}
	}

	// 6. Event 615 paid coin draws & milestone claim:
	// First verify refusal when <4 coins for Jar 1 (cost 4 coins), then seed enough coins for 5 paid draws across Jars 1..3 & milestone 0 claim.
	if _, err := w.grantActivityReward(ctx, "seed_ev615_coin_short", "us100-seed-coin-v1", 0, ev615CoinItem, 2, 0, later.Format("2006-01-02"), 0); err != nil {
		t.Fatalf("seed 615 short coin failed: %v", err)
	}
	pkts615Short, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(615, 1, 1), later)
	if err != nil {
		t.Fatalf("615 short coin check failed: %v", err)
	}
	if len(pkts615Short) == 0 || pkts615Short[0].Name != "event_615_no_coin" {
		t.Fatalf("expected event_615_no_coin with only 2 coins for Jar 1 (cost 4), got %+v", pkts615Short)
	}

	// Seed +19 more coins (total 21): Jar 1(4) + Jar 2(3)*3(9) + Jar 3(5) + leftover 3 coins? No, Jar 1(4) + Jar 2(3)*4(12) + Jar 3(5) = 21! Or let's use exact 2 + 17 = 19 coins:
	// 1x Jar 1 (4) + 3x Jar 2 (9) + 1x Jar 3 (5) = 18; wait: let's seed 16 coins -> total 18 coins -> 0 left after 5 draws!
	if _, err := w.grantActivityReward(ctx, "seed_ev615_coin_exact", "us100-seed-coin-v1", 0, ev615CoinItem, 16, 0, later.Format("2006-01-02"), 0); err != nil {
		t.Fatalf("seed 615 exact coin failed: %v", err)
	}
	pkts615Paid, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(615, 1, 1), later)
	if err != nil {
		t.Fatalf("615 paid jar 1 failed: %v", err)
	}
	var noti14Indices []int
	ackIdx := -1
	var paidNotiOK bool
	for i, p := range pkts615Paid {
		if p.Kind == 0 && p.ID == 14 {
			noti14Indices = append(noti14Indices, i)
		}
		if p.Kind == 1 && p.ID == protocol.CmdEventAction && ackIdx < 0 {
			ackIdx = i
		}
		if p.Kind == 0 && p.ID == protocol.NotiEv615JarShop && len(p.Payload) == 28 {
			if binary.LittleEndian.Uint32(p.Payload[4:8]) != 0 && binary.LittleEndian.Uint32(p.Payload[20:24]) == 1 {
				paidNotiOK = true
			}
		}
	}
	if len(noti14Indices) < 2 || ackIdx < 0 || noti14Indices[len(noti14Indices)-1] > ackIdx || !paidNotiOK {
		t.Fatalf("expected >=2 NOTI 14 packets before event_615_ack and Jar 1 mask/totalDraws=1, got noti14=%v ackIdx=%d paidNotiOK=%v (%+v)", noti14Indices, ackIdx, paidNotiOK, pkts615Paid)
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
	// Do 3 draws on Jar 2 (cost 3*3=9) and 1 draw on Jar 3 (cost 5) -> 5 total paid draws, 0 coins remaining.
	// Draw #5 auto-claims milestone 0 (5 draws -> 50061230) since live 2022 shop.xui removed milestone controls.
	for j := 0; j < 3; j++ {
		if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(615, 1, 2), later); err != nil {
			t.Fatalf("615 paid jar 2 #%d failed: %v", j+1, err)
		} else {
			assertHasNoti14("615 jar 2", pkts)
		}
	}
	pkts615Draw5, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(615, 1, 3), later)
	if err != nil {
		t.Fatalf("615 paid jar 3 failed: %v", err)
	}
	assertHasNoti14("615 jar 3", pkts615Draw5)
	var draw5MSOK bool
	for _, p := range pkts615Draw5 {
		if p.Kind == 0 && p.ID == protocol.NotiEv615JarShop && len(p.Payload) == 28 {
			if binary.LittleEndian.Uint32(p.Payload[20:24]) == 5 &&
				binary.LittleEndian.Uint32(p.Payload[24:28]) == 0 &&
				binary.LittleEndian.Uint32(p.Payload[8:12]) != 0 &&
				binary.LittleEndian.Uint32(p.Payload[12:16]) != 0 {
				draw5MSOK = true
			}
		}
	}
	if !draw5MSOK {
		t.Fatalf("expected draw #5 to report totalDraws=5 and wire milestoneMask=0 (2022 shop.xui crash guard), got %+v", pkts615Draw5)
	}
	// Verify milestone 0 item (50061230) is in bag, server-side Ev615MilestoneMask==1, and subsequent [615, 2] claim is idempotent (cnt=0).
	if stAfter5 := w.loadEventUIState(later); stAfter5.Ext.Ev615MilestoneMask != 1 {
		t.Fatalf("expected persisted Ev615MilestoneMask=1 after 5th paid draw, got %d", stAfter5.Ext.Ev615MilestoneMask)
	}
	if bagAfter615, berr := inventory.ReadBag(w.role.State); berr != nil {
		t.Fatal(berr)
	} else {
		leftCoin := bagTemplateTotal(bagAfter615, ev615CoinItem)
		if leftCoin != 0 {
			t.Fatalf("expected all 18 Event 615 coins consumed across 5 paid draws, still has %d", leftCoin)
		}
		if bagTemplateTotal(bagAfter615, 50061230) < 1 {
			t.Fatalf("expected milestone 0 reward 50061230 auto-granted on 5th paid draw")
		}
	}
	pkts615MS, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(615, 2), later)
	if err != nil {
		t.Fatalf("615 milestone claim failed: %v", err)
	}
	var msAckOK, msNotiOK bool
	for _, p := range pkts615MS {
		if p.Kind == 1 && p.ID == protocol.CmdEventAction && len(p.Payload) >= 13 && p.Payload[0] == 1 {
			sub := binary.LittleEndian.Uint32(p.Payload[5:9])
			cnt := binary.LittleEndian.Uint32(p.Payload[9:13])
			if sub == 2 && cnt == 0 {
				msAckOK = true
			}
		}
		if p.Kind == 0 && p.ID == protocol.NotiEv615JarShop && len(p.Payload) == 28 {
			if binary.LittleEndian.Uint32(p.Payload[20:24]) == 5 &&
				binary.LittleEndian.Uint32(p.Payload[24:28]) == 0 &&
				binary.LittleEndian.Uint32(p.Payload[8:12]) != 0 &&
				binary.LittleEndian.Uint32(p.Payload[12:16]) != 0 {
				msNotiOK = true
			}
		}
	}
	if !msAckOK || !msNotiOK {
		t.Fatalf("615 idempotent milestone claim unexpected packets: ack=%v noti=%v pkts=%+v", msAckOK, msNotiOK, pkts615MS)
	}

	// 6b. Event 616 companion Epic Drop Buff: elixir activation, CMD 681 select/set, Wisdom clear consume + bonus.
	if bt, ok := ev616ElixirBuffType(50061243); !ok || bt != 4 {
		t.Fatalf("ev616ElixirBuffType(50061243) = %d, %v", bt, ok)
	}
	elixirPkts := w.applyEv616Elixir(50061243, true, later)
	if len(elixirPkts) != 1 || elixirPkts[0].ID != protocol.NotiEv616EpicDropBuff || binary.LittleEndian.Uint16(elixirPkts[0].Payload[8:10]) != 1 {
		t.Fatalf("unexpected applyEv616Elixir(50061243) packets: %+v", elixirPkts)
	}
	pkts616Sel, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(616, 1, 4), later.Add(time.Second))
	if err != nil {
		t.Fatalf("616 select buff failed: %v", err)
	}
	pkts616Set, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(616, 2, 31), later.Add(2*time.Second))
	if err != nil {
		t.Fatalf("616 select part set failed: %v", err)
	}
	if len(pkts616Sel) < 2 || pkts616Sel[1].ID != protocol.NotiEv616EpicDropBuff || pkts616Sel[1].Payload[24] != 4 {
		t.Fatalf("unexpected 616 select packets: %+v", pkts616Sel)
	}
	if len(pkts616Set) < 2 || pkts616Set[1].ID != protocol.NotiEv616EpicDropBuff || binary.LittleEndian.Uint32(pkts616Set[1].Payload[28:32]) != 31 {
		t.Fatalf("unexpected 616 set packets: %+v", pkts616Set)
	}
	st616 := w.loadEventUIState(later.Add(3 * time.Second))
	clr616 := w.advanceExtendedEventClear(&st616, dungeonClearSummary{DungeonID: catalog.WisdomDungeonID})
	if st616.Ext.Ev616Counts[4] != 0 || st616.Ext.Ev616ActiveBuff != 0 {
		t.Fatalf("expected Event 616 buff 4 consumed on Wisdom clear, got counts=%v active=%d", st616.Ext.Ev616Counts, st616.Ext.Ev616ActiveBuff)
	}
	var got616Noti bool
	for _, p := range clr616 {
		if p.Kind == 0 && p.ID == protocol.NotiEv616EpicDropBuff && p.Payload[24] == 0 {
			got616Noti = true
		}
	}
	if !got616Noti {
		t.Fatalf("expected NOTI 2152 after Event 616 buff consumption")
	}
	if bagAfter616, berr := inventory.ReadBag(w.role.State); berr != nil {
		t.Fatal(berr)
	} else if bagTemplateTotal(bagAfter616, 50061225) < 18 {
		t.Fatalf("expected bonus 18x 50061225 from buff 4 Wisdom clear, got %d", bagTemplateTotal(bagAfter616, 50061225))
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
		if p.Kind == 0 && p.ID == protocol.NotiEv514Valentine && len(p.Payload) == 38 && p.Payload[22] == 1 {
			if pts := binary.LittleEndian.Uint16(p.Payload[2:4]); pts != 1 {
				t.Fatalf("expected Ev514 points deducted by 6 to 1, got %d", pts)
			}
			gotAccumBit = true
		}
	}
	if !gotAccumBit {
		t.Fatalf("expected NOTI 2168 p[22]==1 set after claiming cumulative emoticon")
	}

	// 8. Verify CMD 1970 (Event 599 dedicated claim), CMD 1405 (Event 320 daily gift without login duplicate), and request_scope retention.
	for _, cmd := range []uint16{protocol.CmdEv320DailyGift, protocol.CmdEv514Valentine, protocol.CmdEv599AttendanceWar} {
		if !observedGameRequest(cmd) {
			t.Fatalf("observedGameRequest(%d) = false, want true", cmd)
		}
	}
	countBagItem := func(tpl uint32) uint32 {
		t.Helper()
		curBag, berr := inventory.ReadBag(w.role.State)
		if berr != nil {
			t.Fatal(berr)
		}
		var n uint32
		for _, it := range curBag.Items {
			if it.Template == tpl {
				n += it.Amount
			}
		}
		return n
	}
	if got := countBagItem(ev320GiftItem); got != 0 {
		t.Fatalf("expected 0x ev320GiftItem before Event 320 claim, got %d", got)
	}
	_ = w.onActivityLogin(ctx)
	if got := countBagItem(ev320GiftItem); got != 0 {
		t.Fatalf("onActivityLogin unexpectedly auto-granted Event 320 gift %d (count=%d)", ev320GiftItem, got)
	}
	dayNext := last514Day.AddDate(0, 0, 1)
	_ = w.interactiveEventInitPackets(pol, dayNext)
	w.eventLastTickAt = dayNext
	_ = w.onInteractiveEventTick(pol, dayNext.Add(65*time.Minute))
	cmd1970 := make([]byte, 17)
	binary.LittleEndian.PutUint32(cmd1970[13:17], 1) // weekday 60m
	pkts599Cmd, err := w.handleEv599AttendanceWarCommand(ctx, cmd1970, dayNext.Add(65*time.Minute))
	if err != nil {
		t.Fatalf("CMD 1970 failed: %v", err)
	}
	assertHasNoti14("CMD 1970 weekday", pkts599Cmd)
	pkts320, err := w.handleEv320DailyGiftCommand(ctx, dayNext.Add(65*time.Minute))
	if err != nil {
		t.Fatalf("CMD 1405 failed: %v", err)
	}
	assertHasNoti14("CMD 1405 daily gift", pkts320)
	var saw320Noti bool
	for _, p := range pkts320 {
		if p.Kind == 0 && p.ID == protocol.NotiEv320DailyGift && len(p.Payload) == 1 && p.Payload[0] == 1 {
			saw320Noti = true
		}
	}
	if !saw320Noti {
		t.Fatalf("expected NOTI 1340 claimed=1 from CMD 1405, got %+v", pkts320)
	}
	if got := countBagItem(ev320GiftItem); got != 5 {
		t.Fatalf("expected exactly 5x ev320GiftItem after CMD 1405 claim, got %d", got)
	}
	pkts320Dup, err := w.handleEv320DailyGiftCommand(ctx, dayNext.Add(65*time.Minute))
	if err != nil {
		t.Fatalf("CMD 1405 duplicate failed: %v", err)
	}
	var saw320DupNoti1340 bool
	for _, p := range pkts320Dup {
		if p.Kind == 0 && p.ID == 14 {
			t.Fatalf("CMD 1405 duplicate on same day unexpectedly emitted NOTI 14: %+v", pkts320Dup)
		}
		if p.Kind == 0 && p.ID == protocol.NotiEv320DailyGift && len(p.Payload) == 1 && p.Payload[0] == 1 {
			saw320DupNoti1340 = true
		}
	}
	if !saw320DupNoti1340 {
		t.Fatalf("expected NOTI 1340 claimed=1 on duplicate CMD 1405, got %+v", pkts320Dup)
	}
	if got := countBagItem(ev320GiftItem); got != 5 {
		t.Fatalf("expected ev320GiftItem total unchanged at 5 after duplicate CMD 1405, got %d", got)
	}

	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	var count620 uint32
	for _, it := range bag.Items {
		if it.Template == ev620WeeklyRewards[0] {
			count620 += it.Amount
		}
	}
	if count620 != 1 {
		t.Fatalf("expected exactly 1x Event 620 reward %d in bag, got %d", ev620WeeklyRewards[0], count620)
	}
	if len(bag.Items) < 10 {
		t.Fatalf("expected >=10 distinct reward items granted across extended events, got %d (%+v)", len(bag.Items), bag.Items)
	}

	// Regression: CMD 681 [617, 14, 5] refusal must return 47-byte ACK 681 (1 + 2 + 4 + 40),
	// otherwise DFO.exe ACK 681 handler (0x14348b350) overflows, sends CMD 217, and blocks all future SendPacket calls.
	pkts617Refuse, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(617, 14, 5), later)
	if err != nil || len(pkts617Refuse) != 1 || pkts617Refuse[0].ID != protocol.CmdEventQuery ||
		len(pkts617Refuse[0].Payload) != 47 || pkts617Refuse[0].Payload[0] != 0 ||
		binary.LittleEndian.Uint32(pkts617Refuse[0].Payload[3:7]) != 617 {
		t.Fatalf("expected 47-byte ACK 681 refusal for CMD 681 [617,14,5], got %+v err=%v", pkts617Refuse, err)
	}
}

func TestEv511MusicFestivalTier2AndEncoreFlow(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev511.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "ev511-tester")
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
		Name:          "Ev511Hero",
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
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[booster]": {65, 120}, "[material]": {121, 176}},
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

	now := time.Date(2026, 12, 8, 15, 0, 0, 0, time.Local)
	_ = w.interactiveEventInitPackets(pol, now)
	// Seed legacy pre-fix state (score=10 -> progress=2, buffID=4, lastDay="") and confirm migration cleans buffID & preserves progress.
	stSeed := w.loadEventUIState(now)
	stSeed.Ext.Ev511LastDay = ""
	stSeed.Ext.Ev511Progress = 0
	stSeed.Ext.Ev511Score = 10
	stSeed.Ext.Ev511BuffID = 4
	_ = w.saveEventUIState(stSeed)
	_ = w.interactiveEventInitPackets(pol, now)
	stMigrated := w.loadEventUIState(now)
	if stMigrated.Ext.Ev511Progress != 2 || stMigrated.Ext.Ev511BuffID != 0 {
		t.Fatalf("expected legacy migration progress=2 buff=0, got progress=%d buff=%d", stMigrated.Ext.Ev511Progress, stMigrated.Ext.Ev511BuffID)
	}

	// Advance 13 more clears -> progress reaches 15 (75%), unlocking Lv2 buffs, all 3 milestone tickets (12 total), and Encore.
	for i := 0; i < 13; i++ {
		_ = w.onInteractiveEventClear(now.Add(time.Minute))
	}
	b, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if b.Space2A[ev511TicketItem] != 12 {
		t.Fatalf("expected 12x milestone tickets in Space2A at 75%% progress, got %d", b.Space2A[ev511TicketItem])
	}
	for _, it := range b.Items {
		if it.Template == ev511TicketItem {
			t.Fatalf("ev511TicketItem %d must live only in Space 0x2a, found in Space 0 slot %d", ev511TicketItem, it.Slot)
		}
		if it.Template == ev511FlyerItem && (it.Slot < 121 || it.Slot > 176) {
			t.Fatalf("ev511FlyerItem %d placed in non-material slot %d, want [121..176]", ev511FlyerItem, it.Slot)
		}
	}
	flyersBefore := bagTemplateTotal(b, ev511FlyerItem)
	if flyersBefore < 13 {
		t.Fatalf("expected >=13x flyers after 13 clears, got %d", flyersBefore)
	}

	// Lv1 slot 4 must be rejected at Tier 2 (>=75%); Lv2 slot 11 succeeds and emits NOTI 473 (358) & encoreRight=1.
	tCmd := now.Add(2 * time.Minute)
	if pktsBad, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 0, 4), tCmd); err != nil || pktsBad[0].Payload[0] != 0 {
		t.Fatalf("expected Lv1 slot 4 refused at Tier 2, got %+v err=%v", pktsBad, err)
	}
	pktsLv2, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 0, 11), tCmd)
	if err != nil {
		t.Fatalf("Lv2 buff 11 select failed: %v", err)
	}
	var sawStatus11, sawVB358 bool
	for _, p := range pktsLv2 {
		if p.Kind == 0 && p.ID == protocol.NotiEv511MusicStatus && len(p.Payload) == 20 {
			sawStatus11 = true
			if binary.LittleEndian.Uint16(p.Payload[0:2]) != 15 ||
				binary.LittleEndian.Uint16(p.Payload[2:4]) != 11 ||
				binary.LittleEndian.Uint32(p.Payload[4:8]) != 1<<11 ||
				p.Payload[8] != 1 {
				t.Fatalf("unexpected NOTI 2132 at Tier 2: %x", p.Payload)
			}
		}
		if p.Kind == 0 && p.ID == protocol.NotiVariousBuffAdd && len(p.Payload) == 17 && binary.LittleEndian.Uint32(p.Payload[1:5]) == 358 {
			sawVB358 = true
		}
	}
	if !sawStatus11 || !sawVB358 {
		t.Fatalf("expected NOTI 2132 (11) and NOTI 473 (358), got %+v", pktsLv2)
	}

	// Encore [511, 1]: consumes 4 flyers, emits NOTI 474 (358) and NOTI 2132 with buff=0, usedMask=0, encoreRight=0.
	pktsEncore, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 1), tCmd)
	if err != nil {
		t.Fatalf("511 encore failed: %v", err)
	}
	var sawRem358, sawReset2132, sawNoti14 bool
	for _, p := range pktsEncore {
		if p.Kind == 0 && p.ID == 14 {
			sawNoti14 = true
		}
		if p.Kind == 0 && p.ID == protocol.NotiVariousBuffRemove && len(p.Payload) == 5 && p.Payload[0] == 1 && binary.LittleEndian.Uint32(p.Payload[1:5]) == 358 {
			sawRem358 = true
		}
		if p.Kind == 0 && p.ID == protocol.NotiEv511MusicStatus && len(p.Payload) == 20 {
			if binary.LittleEndian.Uint16(p.Payload[2:4]) == 0 &&
				binary.LittleEndian.Uint32(p.Payload[4:8]) == 0 &&
				p.Payload[8] == 0 {
				sawReset2132 = true
			}
		}
	}
	if !sawNoti14 || !sawRem358 || !sawReset2132 {
		t.Fatalf("expected NOTI 14, NOTI 474 (358), and reset NOTI 2132 after Encore, got %+v", pktsEncore)
	}
	bAfterEncore, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if got := bagTemplateTotal(bAfterEncore, ev511FlyerItem); got != flyersBefore-4 {
		t.Fatalf("expected 4x flyers consumed by Encore (%d -> %d), got %d", flyersBefore, flyersBefore-4, got)
	}

	// Immediately pick cooldown buff 8 (352) -> advance 30 dungeon clears -> removes 352 after 30th run.
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(511, 0, 8), tCmd); err != nil {
		t.Fatalf("buff 8 select failed after Encore: %v", err)
	}
	var sawCDRemove bool
	for i := 0; i < 30; i++ {
		clrPkts := w.onInteractiveEventClear(tCmd)
		for _, p := range clrPkts {
			if p.Kind == 0 && p.ID == protocol.NotiVariousBuffRemove && len(p.Payload) == 5 && binary.LittleEndian.Uint32(p.Payload[1:5]) == 352 {
				sawCDRemove = true
			}
		}
	}
	if !sawCDRemove {
		t.Fatalf("expected cooldown buff 8 (352) removal after 30 clears")
	}

	// Next day keeps usedMask but resets daily selectedBuff=0.
	nextDay := now.Add(24 * time.Hour)
	dayInit := w.interactiveEventInitPackets(pol, nextDay)
	var sawNextDay2132 bool
	for _, p := range dayInit {
		if p.Kind == 0 && p.ID == protocol.NotiEv511MusicStatus && len(p.Payload) == 20 {
			sawNextDay2132 = true
			if binary.LittleEndian.Uint16(p.Payload[2:4]) != 0 ||
				binary.LittleEndian.Uint32(p.Payload[4:8]) != 1<<8 {
				t.Fatalf("expected next-day selectedBuff=0 and usedMask=(1<<8), got %x", p.Payload)
			}
		}
		if p.Kind == 0 && p.ID == protocol.NotiVariousBuffAdd {
			t.Fatalf("expected no active 511 VariousBuff on next-day login, got %+v", p)
		}
	}
	if !sawNextDay2132 {
		t.Fatalf("missing NOTI 2132 on next-day login")
	}

	// Next week resets usedMask=0 and restores encoreRight=1.
	nextWeek := now.AddDate(0, 0, 7)
	weekInit := w.interactiveEventInitPackets(pol, nextWeek)
	var sawNextWeek2132 bool
	for _, p := range weekInit {
		if p.Kind == 0 && p.ID == protocol.NotiEv511MusicStatus && len(p.Payload) == 20 {
			sawNextWeek2132 = true
			if binary.LittleEndian.Uint16(p.Payload[2:4]) != 0 ||
				binary.LittleEndian.Uint32(p.Payload[4:8]) != 0 ||
				p.Payload[8] != 1 {
				t.Fatalf("expected next-week selectedBuff=0 usedMask=0 encoreRight=1, got %x", p.Payload)
			}
		}
	}
	if !sawNextWeek2132 {
		t.Fatalf("missing NOTI 2132 on next-week login")
	}
}

func TestAradPassMileageExpPurchaseAndStatusFields(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev516_mileage.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "ev516-mileage-tester")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AddAccountMileage(ctx, acctID, 1428, "", 0); err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "PassHero",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	bagRules := inventory.BagRules{
		Source:         checksum,
		EquipmentSlots: [2]uint16{9, 64},
		Slots:          map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
	}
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
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.Local)

	// Seed 4 clears on Normal mission 1 (goal=4, xp=300) before init packet inspection.
	stInit := w.loadEventUIState(now)
	stInit.Ext.Ev516MissionCounts[0] = 4
	_ = w.saveEventUIState(stInit)
	p0 := ev516StatusPacket(stInit.Ext)
	s0, err := protocol.DecodeAradPassStatus(p0.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if s0.BuyableMileageEXP() != 50000 {
		t.Fatalf("initial BuyableMileageEXP = %d, want 50000", s0.BuyableMileageEXP())
	}
	if g, c := s0.WeeklyEXP(); g != 300 || c != protocol.AradPassWeeklyGainableXP {
		t.Fatalf("initial WeeklyEXP = (%d, %d), want (300, %d)", g, c, protocol.AradPassWeeklyGainableXP)
	}
	if binary.LittleEndian.Uint16(s0.First[0][3:5]) != 30 || binary.LittleEndian.Uint16(s0.First[0][5:7]) != 1 {
		t.Fatalf("expected First[0] accumXP/10=30 clears=1, got %x", s0.First[0])
	}

	// Purchase 10 units (250 Mileage -> +1000 Pass EXP). Must emit ACK 681 -> NOTI 524 -> NOTI 2216.
	pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDAradPass, 3, 10), now)
	if err != nil || len(pkts) != 3 {
		t.Fatalf("CMD 681 [516, 3, 10] failed: pkts=%d err=%v", len(pkts), err)
	}
	if pkts[0].Kind != 1 || pkts[0].ID != protocol.CmdEventQuery || pkts[0].Payload[0] != 1 {
		t.Fatalf("unexpected pkts[0]: %+v", pkts[0])
	}
	if pkts[1].Kind != 0 || pkts[1].ID != protocol.NotiMileageUpdate {
		t.Fatalf("expected NOTI 524 before NOTI 2216, got pkts[1]=%+v", pkts[1])
	}
	if pkts[2].Kind != 0 || pkts[2].ID != protocol.NotiAradPassMain {
		t.Fatalf("expected NOTI 2216 as pkts[2], got pkts[2]=%+v", pkts[2])
	}
	bal, err := store.AccountMileage(ctx, acctID)
	if err != nil || bal != 1178 {
		t.Fatalf("remaining mileage = %d (err=%v), want 1178", bal, err)
	}
	s1, err := protocol.DecodeAradPassStatus(pkts[2].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if lv, xp := s1.LevelProgress(); lv != 2 || xp != 1000 {
		t.Fatalf("after buy LevelProgress = (%d, %d), want (2, 1000)", lv, xp)
	}
	if s1.BuyableMileageEXP() != 49000 {
		t.Fatalf("after buy BuyableMileageEXP = %d, want 49000", s1.BuyableMileageEXP())
	}

	// Insufficient mileage: 50 units costs 1250 (> 1178 remaining). Must fail without modifying balances or EXP.
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDAradPass, 3, 50), now); err == nil {
		t.Fatal("expected purchase exceeding mileage balance to be refused")
	}
	balAfterFail, _ := store.AccountMileage(ctx, acctID)
	stAfterFail := w.loadEventUIState(now)
	if balAfterFail != 1178 || stAfterFail.Ext.Ev516XP != 1000 {
		t.Fatalf("state mutated on refused purchase: bal=%d xp=%d", balAfterFail, stAfterFail.Ext.Ev516XP)
	}

	// Near Lv50 cap (49900 EXP -> max 1 unit allowed; 2 units must fail; buying 1 sets BuyableMileageEXP=0).
	stCap := w.loadEventUIState(now)
	stCap.Ext.Ev516XP = 49900
	_ = w.saveEventUIState(stCap)
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDAradPass, 3, 2), now); err == nil {
		t.Fatal("expected purchase exceeding remaining pass EXP cap to be refused")
	}
	pktsCap, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDAradPass, 3, 1), now)
	if err != nil || len(pktsCap) != 3 {
		t.Fatalf("final 1-unit purchase failed: pkts=%d err=%v", len(pktsCap), err)
	}
	sCap, err := protocol.DecodeAradPassStatus(pktsCap[2].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if lv, xp := sCap.LevelProgress(); lv != 50 || xp != 50000 || sCap.BuyableMileageEXP() != 0 {
		t.Fatalf("at max EXP expected (lv=50, xp=50000, buyable=0), got (%d, %d, %d)", lv, xp, sCap.BuyableMileageEXP())
	}
}

func TestEvent502NewbiePartyCountersAndClaims(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev502.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "ev502-tester")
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
		Name:          "Ev502Hero",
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
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[booster]": {65, 120}, "[material]": {121, 176}},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{
		ev502WeeklyRewardItem: {ID: ev502WeeklyRewardItem, Kind: "stackable", StackableType: "[booster]", StackLimit: 100},
	}}
	lootCat.Source.Checksum = checksum

	pol := events.DefaultActive()
	rawPol, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	evPath := filepath.Join(dir, "events.json")
	if err := os.WriteFile(evPath, rawPol, 0o600); err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    acctID,
		role:       role,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Catalog: lootCat, BagRules: bagRules, Store: store},
		eventsPath: evPath,
	}

	// 1. Initial login emits NOTI 1872 (19 bytes) with userFlag=0, coin0=0, coin1=0, weeklyLogin=1.
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	initPkts := w.interactiveEventInitPackets(events.DefaultActive(), t0)
	var init1872 []byte
	for _, p := range initPkts {
		if p.Kind == 0 && p.ID == protocol.NotiEv502NewbieParty {
			init1872 = p.Payload
		}
	}
	if len(init1872) != 19 || init1872[0] != 0 ||
		binary.LittleEndian.Uint32(init1872[1:5]) != 0 ||
		binary.LittleEndian.Uint32(init1872[5:9]) != 0 ||
		binary.LittleEndian.Uint32(init1872[9:13]) != 1 ||
		binary.LittleEndian.Uint32(init1872[13:17]) != 0 {
		t.Fatalf("unexpected initial NOTI 1872: %x", init1872)
	}

	// 2. Dungeon clear increments coin0 (+2 -> 50009127), coin1 (+2 -> 50009126), weeklyDungeon (+1),
	//    stores both currencies exclusively in Space 0x2a, and emits NOTI 1872.
	clearPkts := w.onInteractiveEventClear(t0.Add(time.Minute))
	var clear1872 []byte
	for _, p := range clearPkts {
		if p.Kind == 0 && p.ID == protocol.NotiEv502NewbieParty {
			clear1872 = p.Payload
		}
	}
	if len(clear1872) != 19 ||
		binary.LittleEndian.Uint32(clear1872[1:5]) != 2 ||
		binary.LittleEndian.Uint32(clear1872[5:9]) != 2 ||
		binary.LittleEndian.Uint32(clear1872[13:17]) != 1 {
		t.Fatalf("unexpected clear NOTI 1872: %x", clear1872)
	}
	liveRole, err := store.LiveCharacter(acctID, role.ID)
	if err != nil {
		t.Fatal(err)
	}
	bagAfterClear, err := inventory.ReadBag(liveRole.State)
	if err != nil {
		t.Fatal(err)
	}
	if bagAfterClear.Space2A[ev502WarmGreetingItem] != 2 || bagAfterClear.Space2A[ev502BuddingSproutItem] != 2 {
		t.Fatalf("expected 50009127=2 and 50009126=2 in Space2A, got Space2A=%+v", bagAfterClear.Space2A)
	}
	for _, it := range bagAfterClear.Items {
		if it.Template == ev502WarmGreetingItem || it.Template == ev502BuddingSproutItem {
			t.Fatalf("expected Event 502 coins in Space2A only, found %+v in Space 0 Items", it)
		}
	}

	// 3. Weekly cap at 300 stops adding beyond 300.
	stCap := w.loadEventUIState(t0)
	stCap.Ext.Ev502Coin0 = 299
	stCap.Ext.Ev502Coin1 = 300
	stCap.Ext.Ev502DungeonClears = 29
	stCap.Ext.Ev502LoginDays = 3
	if err := w.saveEventUIState(stCap); err != nil {
		t.Fatal(err)
	}
	capPkts := w.onInteractiveEventClear(t0.Add(2 * time.Minute))
	var cap1872 []byte
	for _, p := range capPkts {
		if p.Kind == 0 && p.ID == protocol.NotiEv502NewbieParty {
			cap1872 = p.Payload
		}
	}
	if binary.LittleEndian.Uint32(cap1872[1:5]) != 300 ||
		binary.LittleEndian.Uint32(cap1872[5:9]) != 300 ||
		binary.LittleEndian.Uint32(cap1872[13:17]) != 30 {
		t.Fatalf("expected capped NOTI 1872 (300, 300, 30), got %x", cap1872)
	}

	// 4. CMD 680 [502, 0] and [502, 1] grant 50009128 idempotently once targets are reached.
	make502Cmd := func(missionIdx uint32) []byte {
		b := make([]byte, 44)
		binary.LittleEndian.PutUint32(b[0:4], uint32(protocol.EventIDNewbieParty))
		binary.LittleEndian.PutUint32(b[4:8], missionIdx)
		return b
	}
	for _, idx := range []uint32{0, 1} {
		pkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, make502Cmd(idx), t0)
		if err != nil {
			t.Fatalf("CMD 680 [502, %d] err: %v", idx, err)
		}
		var sawNoti14 bool
		for _, p := range pkts {
			if p.Kind == 0 && p.ID == 14 {
				sawNoti14 = true
			}
		}
		if !sawNoti14 {
			t.Fatalf("expected CMD 680 [502, %d] to emit NOTI 14", idx)
		}
		dupPkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, make502Cmd(idx), t0)
		if err != nil {
			t.Fatalf("duplicate CMD 680 [502, %d] err: %v", idx, err)
		}
		for _, p := range dupPkts {
			if p.Kind == 0 && p.ID == 14 {
				t.Fatalf("duplicate CMD 680 [502, %d] unexpectedly emitted NOTI 14", idx)
			}
		}
	}
	stFinal := w.loadEventUIState(t0)
	if !stFinal.Ext.Ev502LoginClaimed || !stFinal.Ext.Ev502DungeonClaimed {
		t.Fatalf("expected both weekly claim flags set, got login=%v dungeon=%v", stFinal.Ext.Ev502LoginClaimed, stFinal.Ext.Ev502DungeonClaimed)
	}

	// 5. Weekly rollover resets coin0, coin1, loginDays (to 1 for new day), clears, and claim flags.
	nextWeek := t0.AddDate(0, 0, 7)
	rollPkts := w.interactiveEventInitPackets(events.DefaultActive(), nextWeek)
	var roll1872 []byte
	for _, p := range rollPkts {
		if p.Kind == 0 && p.ID == protocol.NotiEv502NewbieParty {
			roll1872 = p.Payload
		}
	}
	if len(roll1872) != 19 ||
		binary.LittleEndian.Uint32(roll1872[1:5]) != 0 ||
		binary.LittleEndian.Uint32(roll1872[5:9]) != 0 ||
		binary.LittleEndian.Uint32(roll1872[9:13]) != 1 ||
		binary.LittleEndian.Uint32(roll1872[13:17]) != 0 ||
		roll1872[17] != 0 || roll1872[18] != 0 {
		t.Fatalf("unexpected weekly reset NOTI 1872: %x", roll1872)
	}
}

func TestEv514ValentineCountersAndDailyRollover(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev514.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "ev514-tester")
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
		Name:          "Ev514Hero",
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
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[booster]": {65, 120}, "[material]": {121, 176}},
		MissingStackLimit: 1000,
	}
	items := map[uint32]catalog.LootItem{}
	for _, id := range ev514LotteryPool {
		items[id] = catalog.LootItem{ID: id, Kind: "stackable", StackableType: "[booster]", StackLimit: 100}
	}
	for _, id := range ev514AccumRewards {
		items[id] = catalog.LootItem{ID: id, Kind: "stackable", StackableType: "[booster]", StackLimit: 100}
	}
	lootCat := catalog.LootCatalog{Items: items}
	lootCat.Source.Checksum = checksum

	pol := events.DefaultActive()
	rawPol, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	evPath := filepath.Join(dir, "events.json")
	if err := os.WriteFile(evPath, rawPol, 0o600); err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    acctID,
		role:       role,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Catalog: lootCat, BagRules: bagRules, Store: store},
		eventsPath: evPath,
	}

	findNoti2168 := func(pkts []outboundPacket) ([]byte, bool) {
		for _, p := range pkts {
			if p.Kind == 0 && p.ID == protocol.NotiEv514Valentine && len(p.Payload) == 38 {
				return p.Payload, true
			}
		}
		return nil, false
	}
	assert2168 := func(label string, p []byte, wantDraws, wantPts uint16, wantRemDaily, wantRemClears byte) {
		t.Helper()
		if len(p) != 38 {
			t.Fatalf("%s: NOTI 2168 len=%d, want 38", label, len(p))
		}
		gotDraws := binary.LittleEndian.Uint16(p[0:2])
		gotPts := binary.LittleEndian.Uint16(p[2:4])
		if gotDraws != wantDraws || gotPts != wantPts || p[4] != wantRemDaily || p[5] != wantRemClears {
			t.Fatalf("%s: NOTI 2168 draws=%d pts=%d remDaily=%d remClears=%d, want (%d,%d,%d,%d)",
				label, gotDraws, gotPts, p[4], p[5], wantDraws, wantPts, wantRemDaily, wantRemClears)
		}
	}
	countBagItems := func(tpls []uint32) uint32 {
		t.Helper()
		set := make(map[uint32]bool, len(tpls))
		for _, id := range tpls {
			set[id] = true
		}
		curBag, berr := inventory.ReadBag(w.role.State)
		if berr != nil {
			t.Fatal(berr)
		}
		var n uint32
		for _, it := range curBag.Items {
			if set[it.Template] {
				n += it.Amount
			}
		}
		return n
	}

	// 1. Fresh day init emits NOTI 2168 with hasCount=0, points=0, remDaily=5 (5/5), remClears=2 (2/2), lastRewards=0xff.
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.Local)
	initPkts := w.interactiveEventInitPackets(pol, t0)
	pInit, ok := findNoti2168(initPkts)
	if !ok {
		t.Fatalf("missing initial NOTI 2168")
	}
	assert2168("fresh_day_init", pInit, 0, 0, 5, 2)
	if pInit[6] != 0xff {
		t.Fatalf("fresh_day_init: p[6]=%#x, want 0xff", pInit[6])
	}

	// 2. Clears 1..10 count down remainingClears 2->1->2 per 2 clears until daily limit 5 is reached.
	p1, ok := findNoti2168(w.onInteractiveEventClear(t0.Add(time.Minute)))
	if !ok {
		t.Fatalf("clear 1 missing NOTI 2168")
	}
	assert2168("clear_1", p1, 0, 0, 5, 1)

	p2, ok := findNoti2168(w.onInteractiveEventClear(t0.Add(2 * time.Minute)))
	if !ok {
		t.Fatalf("clear 2 missing NOTI 2168")
	}
	assert2168("clear_2", p2, 1, 0, 4, 2)

	var p9 []byte
	for i := 3; i <= 9; i++ {
		var found bool
		p9, found = findNoti2168(w.onInteractiveEventClear(t0.Add(time.Duration(i) * time.Minute)))
		if !found {
			t.Fatalf("clear %d missing NOTI 2168", i)
		}
	}
	assert2168("clear_9", p9, 4, 0, 1, 1)

	p10, ok := findNoti2168(w.onInteractiveEventClear(t0.Add(10 * time.Minute)))
	if !ok {
		t.Fatalf("clear 10 missing NOTI 2168")
	}
	assert2168("clear_10", p10, 5, 0, 0, 0)

	// 3. Clear 11 past daily cap does not grant a 6th draw or wrap p[4]/p[5].
	if _, found := findNoti2168(w.onInteractiveEventClear(t0.Add(11 * time.Minute))); found {
		t.Fatalf("clear 11 past daily cap should not emit NOTI 2168 update")
	}
	pCheckCap, ok := findNoti2168(w.interactiveEventInitPackets(pol, t0.Add(12*time.Minute)))
	if !ok {
		t.Fatalf("re-init after clear 11 missing NOTI 2168")
	}
	assert2168("after_clear_11_cap", pCheckCap, 5, 0, 0, 0)

	// 4. 5x draw (CMD 1964 action=0, arg=5) returns 5 valid reward slots <8, 0xff padding, and 5 chocolate boxes.
	make514Cmd := func(action uint32, arg byte) []byte {
		b := make([]byte, 18)
		binary.LittleEndian.PutUint32(b[13:17], action)
		b[17] = arg
		return b
	}
	draw5Pkts, err := w.handleEv514ValentineCommand(ctx, make514Cmd(0, 5), t0.Add(13*time.Minute))
	if err != nil {
		t.Fatalf("5x draw failed: %v", err)
	}
	pDraw5, ok := findNoti2168(draw5Pkts)
	if !ok {
		t.Fatalf("5x draw missing NOTI 2168")
	}
	assert2168("after_5x_draw", pDraw5, 0, 5, 0, 0)
	for i := 0; i < 5; i++ {
		if pDraw5[6+i] >= 8 {
			t.Fatalf("after_5x_draw: p[%d]=%d, want <8", 6+i, pDraw5[6+i])
		}
	}
	for i := 5; i < 16; i++ {
		if pDraw5[6+i] != 0xff {
			t.Fatalf("after_5x_draw: p[%d]=%#x, want 0xff", 6+i, pDraw5[6+i])
		}
	}
	if got := countBagItems(ev514LotteryPool); got != 5 {
		t.Fatalf("after_5x_draw: bag chocolates=%d, want 5", got)
	}

	// 5. Day rollover preserves unspent draws earned on day+1 into day+2.
	t1 := t0.AddDate(0, 0, 1)
	for i := 0; i < 4; i++ {
		_ = w.onInteractiveEventClear(t1.Add(time.Duration(i) * time.Minute))
	}
	t2 := t0.AddDate(0, 0, 2)
	pRoll, ok := findNoti2168(w.interactiveEventInitPackets(pol, t2))
	if !ok {
		t.Fatalf("day+2 rollover missing NOTI 2168")
	}
	assert2168("day2_rollover_preserves_draws", pRoll, 2, 5, 5, 2)

	// 6. Draw 1 -> claim 6-point emoticon -> draw 1 more same day: draw key sequence avoids collision after points drop.
	d1Pkts, err := w.handleEv514ValentineCommand(ctx, make514Cmd(0, 1), t2.Add(time.Minute))
	if err != nil {
		t.Fatalf("day+2 draw 1 failed: %v", err)
	}
	pD1, ok := findNoti2168(d1Pkts)
	if !ok {
		t.Fatalf("day+2 draw 1 missing NOTI 2168")
	}
	assert2168("day2_after_draw1", pD1, 1, 6, 5, 2)
	if got := countBagItems(ev514LotteryPool); got != 6 {
		t.Fatalf("day2_after_draw1: bag chocolates=%d, want 6", got)
	}

	claimPkts, err := w.handleEv514ValentineCommand(ctx, make514Cmd(1, 0), t2.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("day+2 emoticon claim failed: %v", err)
	}
	pClaim, ok := findNoti2168(claimPkts)
	if !ok || pClaim[22] != 1 {
		t.Fatalf("day+2 emoticon claim missing NOTI 2168 with p[22]==1")
	}
	assert2168("day2_after_emoticon_claim", pClaim, 1, 0, 5, 2)
	if got := countBagItems(ev514AccumRewards[:1]); got != 1 {
		t.Fatalf("day2_after_emoticon_claim: bag emoticon=%d, want 1", got)
	}

	d2Pkts, err := w.handleEv514ValentineCommand(ctx, make514Cmd(0, 1), t2.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("day+2 draw 2 failed: %v", err)
	}
	pD2, ok := findNoti2168(d2Pkts)
	if !ok {
		t.Fatalf("day+2 draw 2 missing NOTI 2168")
	}
	assert2168("day2_after_draw2", pD2, 0, 1, 5, 2)
	if got := countBagItems(ev514LotteryPool); got != 7 {
		t.Fatalf("day2_after_draw2: bag chocolates=%d, want 7 (draw seq key collided?)", got)
	}
}

func TestPassSRankAndSSSRankClearProgressAndGateStates(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "srank_pass.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "srank-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"experience":0,"dungeon_clear_states":{"22":4}}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "SRankHero",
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
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[booster]": {65, 120}, "[material]": {121, 176}},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	pol := events.DefaultActive()
	evPath := filepath.Join(dir, "events.json")
	rawPol, _ := json.Marshal(pol)
	if err := os.WriteFile(evPath, rawPol, 0o600); err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    acctID,
		role:       role,
		eventsPath: evPath,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
	}
	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.Local)
	_ = w.interactiveEventInitPackets(pol, now)

	// 1. Sub-S clear (Rank=60): must increment general clears but NOT S+ (516 Normal[1], 802 Daily[1], 802 Season[3]) or SSS (516 Royal[2]).
	_ = w.onInteractiveEventClearWithResult(now.Add(time.Minute), dungeonClearSummary{DungeonID: 22, Rank: 60})
	stA := w.loadEventUIState(now.Add(time.Minute))
	if stA.Ext.Ev516MissionCounts[0] != 1 || stA.Ext.Ev516MissionCounts[1] != 0 || stA.Ext.Ev516MissionCounts[2] != 1 {
		t.Fatalf("sub-S Ev516MissionCounts=%v, want [1 0 1 ...]", stA.Ext.Ev516MissionCounts)
	}
	if stA.Ext.Ev516RoyalMissionCounts[0] != 1 || stA.Ext.Ev516RoyalMissionCounts[2] != 0 {
		t.Fatalf("sub-S Ev516RoyalMissionCounts=%v, want [1 0 0 0]", stA.Ext.Ev516RoyalMissionCounts)
	}
	if stA.Ext.Ev802DailyCounts[1] != 0 || stA.Ext.Ev802SeasonCounts[3] != 0 {
		t.Fatalf("sub-S Ev802 S+ counts=%d/%d, want 0/0", stA.Ext.Ev802DailyCounts[1], stA.Ext.Ev802SeasonCounts[3])
	}

	// 2. Three S-rank clears (Rank=80): completes 516 Normal ID 2 (3/3 -> clears=1, accumXP/10=10), 802 Daily[1]=2/2 (claimable state=1), 802 Season[3]=3/3, while Royal[2] stays 0.
	var last516, last802 []byte
	for i := 0; i < 3; i++ {
		pkts := w.onInteractiveEventClearWithResult(now.Add(time.Duration(2+i)*time.Minute), dungeonClearSummary{DungeonID: 22, Rank: 80})
		for _, p := range pkts {
			if p.Kind == 0 && p.ID == protocol.NotiAradPassMain {
				last516 = p.Payload
			}
			if p.Kind == 0 && p.ID == protocol.NotiNewCharacterPass {
				last802 = p.Payload
			}
		}
	}
	s516, err := protocol.DecodeAradPassStatus(last516)
	if err != nil {
		t.Fatal(err)
	}
	if cnt := binary.LittleEndian.Uint16(s516.First[1][1:3]); cnt != 3 {
		t.Fatalf("516 Normal[1] (S+ mission) count=%d, want 3", cnt)
	}
	if xp10 := binary.LittleEndian.Uint16(s516.First[1][3:5]); xp10 != 10 {
		t.Fatalf("516 Normal[1] accumXP/10=%d, want 10 (100 XP)", xp10)
	}
	if clears := binary.LittleEndian.Uint16(s516.First[1][5:7]); clears != 1 {
		t.Fatalf("516 Normal[1] clears=%d, want 1", clears)
	}
	if rCnt := binary.LittleEndian.Uint16(s516.Second[2][1:3]); rCnt != 0 {
		t.Fatalf("516 Royal[2] (sss_rank_clear) count=%d after S clears, want 0", rCnt)
	}
	s802, err := protocol.DecodeNewCharacterPassStatus(last802)
	if err != nil {
		t.Fatal(err)
	}
	if cnt := binary.LittleEndian.Uint32(s802.First[1][4:8]); cnt != 2 {
		t.Fatalf("802 Daily[1] (DungeonClear_rankS) count=%d, want 2", cnt)
	}
	if state := binary.LittleEndian.Uint32(s802.First[1][8:12]); state != 1 {
		t.Fatalf("802 Daily[1] (DungeonClear_rankS) state=%d, want 1 (claimable)", state)
	}
	if scnt := binary.LittleEndian.Uint32(s802.Third[3][4:8]); scnt != 3 {
		t.Fatalf("802 Season[3] (DungeonClear_rankS) count=%d, want 3", scnt)
	}

	// 3. Maxed Ev516XP (50000) + SSS clear (Rank=99): must still increment Normal[1] and Royal[2] and emit NOTI 2216.
	stMax := w.loadEventUIState(now.Add(10 * time.Minute))
	stMax.Ext.Ev516XP = protocol.AradPassMaxXP
	if err := w.saveEventUIState(stMax); err != nil {
		t.Fatal(err)
	}
	pktsSSS := w.onInteractiveEventClearWithResult(now.Add(11*time.Minute), dungeonClearSummary{DungeonID: 22, Rank: 99})
	var saw516AfterSSS []byte
	for _, p := range pktsSSS {
		if p.Kind == 0 && p.ID == protocol.NotiAradPassMain {
			saw516AfterSSS = p.Payload
		}
	}
	if len(saw516AfterSSS) != protocol.AradPassStatusBytes {
		t.Fatalf("expected NOTI 2216 emitted even when Ev516XP==50000")
	}
	sSSS, err := protocol.DecodeAradPassStatus(saw516AfterSSS)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(sSSS.First[1][1:3]) != 4 || binary.LittleEndian.Uint16(sSSS.Second[2][1:3]) != 1 {
		t.Fatalf("unexpected counts after SSS clear at max XP: First[1]=%x Second[2]=%x", sSSS.First[1], sSSS.Second[2])
	}

	// 4. Persisted dungeon_clear_states is decoded by characterDungeonClearStates.
	states := characterDungeonClearStates(w.role.State)
	if states[22] != 4 {
		t.Fatalf("characterDungeonClearStates[22]=%d, want 4", states[22])
	}
}

func TestAradAndBlitzPassAllMissionHooks(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "all_pass_hooks.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "all-pass-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":25,"experience":0,"advancement":1}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "PassAllHero",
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
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[booster]": {65, 120}, "[material]": {121, 176}},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	pol := events.DefaultActive()
	evPath := filepath.Join(dir, "events.json")
	rawPol, _ := json.Marshal(pol)
	if err := os.WriteFile(evPath, rawPol, 0o600); err != nil {
		t.Fatal(err)
	}
	w := &worldSession{
		account:    acctID,
		role:       role,
		level:      25,
		eventsPath: evPath,
		characters: &character.Service{Store: store},
		loot:       &loot.Service{Store: store, Catalog: lootCat, BagRules: bagRules},
	}
	now := time.Date(2026, 12, 11, 16, 0, 0, 0, time.Local)
	_ = w.interactiveEventInitPackets(pol, now)

	// 1. Wisdom clear x3 -> Ev516MissionCounts[3] == 3 (clears=1, accumXP/10=5) & Ev516RoyalMissionCounts[0] == 3.
	var last516 []byte
	for i := 0; i < 3; i++ {
		pkts := w.onPassWisdomClear(now.Add(time.Duration(i+1) * time.Minute))
		if len(pkts) != 1 || pkts[0].ID != protocol.NotiAradPassMain {
			t.Fatalf("wisdom clear %d unexpected packets: %+v", i+1, pkts)
		}
		last516 = pkts[0].Payload
	}
	s516, err := protocol.DecodeAradPassStatus(last516)
	if err != nil {
		t.Fatal(err)
	}
	if cnt := binary.LittleEndian.Uint16(s516.First[3][1:3]); cnt != 3 {
		t.Fatalf("516 Normal[3] (Wisdom) count=%d, want 3", cnt)
	}
	if xp10 := binary.LittleEndian.Uint16(s516.First[3][3:5]); xp10 != 5 {
		t.Fatalf("516 Normal[3] accumXP/10=%d, want 5", xp10)
	}
	if clears := binary.LittleEndian.Uint16(s516.First[3][5:7]); clears != 1 {
		t.Fatalf("516 Normal[3] clears=%d, want 1", clears)
	}
	if r0 := binary.LittleEndian.Uint16(s516.Second[0][1:3]); r0 != 3 {
		t.Fatalf("516 Royal[0] count=%d after 3 wisdom clears, want 3", r0)
	}

	// 2. Seria right portal warp predicate + onPassSeriaPortalWarp -> Ev516MissionCounts[4] == 1 (clears=1, accumXP/10=5).
	wsSvc := &world.Service{
		Catalog: catalog.WorldCatalog{Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(38, 1): {
				Town:             38,
				Area:             1,
				SeriaReturnWarp:  true,
				Walkable:         [][4]int32{{400, 100, 1000, 400}},
				ReturnWarpBounds: [][4]int32{{470, 320, 150, 40}},
			},
		}},
	}
	seriaPos := storage.WorldPosition{Town: 38, Area: 1, X: 900, Y: 200}
	if !wsSvc.IsSeriaRightPortalWarp(seriaPos, protocol.AreaChangeRequest{Town: 40, Area: 0, Flag: protocol.AreaChangeFlagSeriaWarp, TailFlags: [2]byte{5, 0}}) {
		t.Fatal("expected IsSeriaRightPortalWarp true for right portal warp")
	}
	bottomPos := storage.WorldPosition{Town: 38, Area: 1, X: 500, Y: 330}
	if wsSvc.IsSeriaRightPortalWarp(bottomPos, protocol.AreaChangeRequest{Town: 40, Area: 0, Flag: protocol.AreaChangeFlagSeriaWarp, TailFlags: [2]byte{0, 0}}) {
		t.Fatal("expected IsSeriaRightPortalWarp false for bottom-door exit")
	}
	pktsWarp := w.onPassSeriaPortalWarp(now.Add(4 * time.Minute))
	s516Warp, err := protocol.DecodeAradPassStatus(pktsWarp[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(s516Warp.First[4][1:3]) != 1 ||
		binary.LittleEndian.Uint16(s516Warp.First[4][3:5]) != 5 ||
		binary.LittleEndian.Uint16(s516Warp.First[4][5:7]) != 1 {
		t.Fatalf("unexpected 516 Normal[4] (Seria portal) row: %x", s516Warp.First[4])
	}

	// 3. Gold card flip x3 -> 516 Normal[5] count=3 clears=1 accumXP/10=5 AND 802 Weekly[4] count=3 state=1.
	var last516GC, last802GC []byte
	for i := 0; i < 3; i++ {
		pkts := w.onPassGoldCardFlip(now.Add(time.Duration(5+i) * time.Minute))
		if len(pkts) != 2 {
			t.Fatalf("gold card %d expected 2 packets (516+802), got %d", i+1, len(pkts))
		}
		last516GC = pkts[0].Payload
		last802GC = pkts[1].Payload
	}
	s516GC, _ := protocol.DecodeAradPassStatus(last516GC)
	if binary.LittleEndian.Uint16(s516GC.First[5][1:3]) != 3 ||
		binary.LittleEndian.Uint16(s516GC.First[5][3:5]) != 5 ||
		binary.LittleEndian.Uint16(s516GC.First[5][5:7]) != 1 {
		t.Fatalf("unexpected 516 Normal[5] (Gold Card) row: %x", s516GC.First[5])
	}
	s802GC, _ := protocol.DecodeNewCharacterPassStatus(last802GC)
	if binary.LittleEndian.Uint32(s802GC.Second[4][4:8]) != 3 || binary.LittleEndian.Uint32(s802GC.Second[4][8:12]) != 1 {
		t.Fatalf("unexpected 802 Weekly[4] (Gold Card) row: %x", s802GC.Second[4])
	}

	// 4. Dungeon clears x3 -> 516 Normal[6] (UseSkill), Normal[7] (KillMonster), Royal[3] (Awakening), 802 Season[6] (UseSkill).
	var last516Clr, last802Clr []byte
	for i := 0; i < 3; i++ {
		pkts := w.onInteractiveEventClearWithResult(now.Add(time.Duration(10+i)*time.Minute), dungeonClearSummary{DungeonID: 22, Rank: 90})
		for _, p := range pkts {
			if p.Kind == 0 && p.ID == protocol.NotiAradPassMain {
				last516Clr = p.Payload
			}
			if p.Kind == 0 && p.ID == protocol.NotiNewCharacterPass {
				last802Clr = p.Payload
			}
		}
	}
	s516Clr, _ := protocol.DecodeAradPassStatus(last516Clr)
	for _, slot := range []int{6, 7} {
		if binary.LittleEndian.Uint16(s516Clr.First[slot][1:3]) != 3 ||
			binary.LittleEndian.Uint16(s516Clr.First[slot][3:5]) != 10 ||
			binary.LittleEndian.Uint16(s516Clr.First[slot][5:7]) != 1 {
			t.Fatalf("unexpected 516 Normal[%d] row: %x", slot, s516Clr.First[slot])
		}
	}
	if binary.LittleEndian.Uint16(s516Clr.Second[3][1:3]) != 3 {
		t.Fatalf("expected 516 Royal[3] count=3, got %x", s516Clr.Second[3])
	}
	s802Clr, _ := protocol.DecodeNewCharacterPassStatus(last802Clr)
	if binary.LittleEndian.Uint32(s802Clr.Third[6][4:8]) != 1 {
		t.Fatalf("expected 802 Season[6] count=1, got %x", s802Clr.Third[6])
	}

	// 5. Disassembly of 100 items -> 516 Royal[1] count=100 accumXP/10=60 clears=1 (+600 XP) & Ev878Progress[11]==1.
	xpBeforeDJ := w.loadEventUIState(now).Ext.Ev516XP
	pktsDJ := w.onPassDisjoint(100, now.Add(15*time.Minute))
	if len(pktsDJ) != 2 || pktsDJ[0].ID != protocol.NotiAradPassMain || pktsDJ[1].ID != protocol.NotiEv878Birthday17th {
		t.Fatalf("unexpected disjoint pass packets: %+v", pktsDJ)
	}
	s516DJ, _ := protocol.DecodeAradPassStatus(pktsDJ[0].Payload)
	if binary.LittleEndian.Uint16(s516DJ.Second[1][1:3]) != 100 ||
		binary.LittleEndian.Uint16(s516DJ.Second[1][3:5]) != 60 ||
		binary.LittleEndian.Uint16(s516DJ.Second[1][5:7]) != 1 {
		t.Fatalf("unexpected 516 Royal[1] (disjoint) row: %x", s516DJ.Second[1])
	}
	stDJ := w.loadEventUIState(now.Add(15 * time.Minute))
	if stDJ.Ext.Ev516XP != xpBeforeDJ+600 || stDJ.Ext.Ev878Progress[11] != 1 {
		t.Fatalf("unexpected post-disjoint state xp=%d (want %d) ev878[11]=%d", stDJ.Ext.Ev516XP, xpBeforeDJ+600, stDJ.Ext.Ev878Progress[11])
	}

	// 6. Monster kill x150 -> emits NOTI 2104 only on the 150th kill, Weekly[2] count=150 state=1.
	var emittedOn150 []byte
	for i := 1; i <= 150; i++ {
		pkts := w.onPassMonsterKill(now.Add(16 * time.Minute))
		if i < 150 && len(pkts) != 0 {
			t.Fatalf("kill %d unexpectedly emitted packet before 150", i)
		}
		if i == 150 {
			if len(pkts) != 1 || pkts[0].ID != protocol.NotiNewCharacterPass {
				t.Fatalf("kill 150 unexpected packets: %+v", pkts)
			}
			emittedOn150 = pkts[0].Payload
		}
	}
	s802Kill, _ := protocol.DecodeNewCharacterPassStatus(emittedOn150)
	if binary.LittleEndian.Uint32(s802Kill.Second[2][4:8]) != 150 || binary.LittleEndian.Uint32(s802Kill.Second[2][8:12]) != 1 {
		t.Fatalf("unexpected 802 Weekly[2] (Kill_Monster) row: %x", s802Kill.Second[2])
	}

	// 7. Blitz Pass Season milestones: character selection (Season[0]==1) and Lv>=30 (Season[5]==1).
	if _, _, err := w.handleCharacterSelectEventCommand(protocol.CmdEventQuery, makeEventCMD(protocol.EventIDNewCharacterPass, 1, 7), now.Add(17*time.Minute)); err != nil {
		t.Fatalf("blitz char select failed: %v", err)
	}
	w.level = 30
	lvlPkts := w.onInteractiveEventLevelUp(now.Add(18 * time.Minute))
	var sawLvl802 bool
	for _, p := range lvlPkts {
		if p.Kind == 0 && p.ID == protocol.NotiNewCharacterPass {
			s802Lvl, _ := protocol.DecodeNewCharacterPassStatus(p.Payload)
			if binary.LittleEndian.Uint32(s802Lvl.Third[0][4:8]) == 1 &&
				binary.LittleEndian.Uint32(s802Lvl.Third[4][4:8]) == 1 &&
				binary.LittleEndian.Uint32(s802Lvl.Third[5][4:8]) == 1 {
				sawLvl802 = true
			}
		}
	}
	if !sawLvl802 {
		t.Fatalf("expected NOTI 2104 with Season[0]=1, Season[4]=1, Season[5]=1 on Lv30 levelup, got %+v", lvlPkts)
	}
}

func TestEv516IndividualRoyalTrackClaim(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev516_royal_claim.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "ev516-royal-tester")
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
		Name:          "RoyalPassHero",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	bagRules := inventory.BagRules{
		Source:            checksum,
		EquipmentSlots:    [2]uint16{9, 64},
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[booster]": {65, 120}, "[material]": {121, 176}},
		MissingStackLimit: 1000,
	}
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
	now := time.Date(2026, 12, 11, 17, 0, 0, 0, time.Local)

	st := w.loadEventUIState(now)
	st.Ext.Ev516TierSet = true
	st.Ext.Ev516Tier = 2
	st.Ext.Ev516XP = ev516LevelXP[19] // Lv.20
	if err := w.saveEventUIState(st); err != nil {
		t.Fatalf("saveEventUIState: %v", err)
	}

	makeClaim16 := func(track, lv uint32) []byte {
		var p [16]byte
		binary.LittleEndian.PutUint32(p[0:4], protocol.EventIDAradPass)
		binary.LittleEndian.PutUint32(p[4:8], track)
		binary.LittleEndian.PutUint32(p[8:12], lv)
		return p[:]
	}
	assertPackets := func(label string, pkts []outboundPacket) protocol.AradPassStatus {
		t.Helper()
		var hasAck, hasInv bool
		var status *protocol.AradPassStatus
		for _, p := range pkts {
			if p.Kind == 1 && p.ID == protocol.CmdEventAction && p.Name == "event_516_claim_ack" {
				hasAck = true
			}
			if p.Kind == 0 && p.ID == 14 && p.Name == "activity_reward_inventory" {
				hasInv = true
			}
			if p.Kind == 0 && p.ID == protocol.NotiAradPassMain {
				decoded, derr := protocol.DecodeAradPassStatus(p.Payload)
				if derr != nil {
					t.Fatalf("%s decode NOTI 2216: %v", label, derr)
				}
				status = &decoded
			}
		}
		if !hasAck || !hasInv || status == nil {
			t.Fatalf("%s missing expected packets (ack=%v inv=%v status=%v): %+v", label, hasAck, hasInv, status != nil, pkts)
		}
		return *status
	}

	// 1. Live 16-byte CMD 680 [516, 2, 10]: claims only Royal slot 1 (Lv.10: 10338325 x3).
	pkts10, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeClaim16(2, 10), now)
	if err != nil {
		t.Fatalf("CMD 680 [516, 2, 10] err: %v", err)
	}
	s10 := assertPackets("royal Lv.10", pkts10)
	if c1, err := s10.RewardClaimed(protocol.LegacyPassRewardSlot{Track: 2, Slot: 1}); err != nil || !c1 {
		t.Fatalf("royal slot 1 expected claimed: c1=%v err=%v", c1, err)
	}
	if c2, err := s10.RewardClaimed(protocol.LegacyPassRewardSlot{Track: 2, Slot: 2}); err != nil || c2 {
		t.Fatalf("royal slot 2 must remain unclaimed after Lv.10 claim: c2=%v err=%v", c2, err)
	}
	if got := w.loadEventUIState(now).Ext.Ev516RoyalMask; got != (uint64(1) << 1) {
		t.Fatalf("expected Ev516RoyalMask=%#x, got %#x", uint64(1)<<1, got)
	}

	// 2. Claim Royal Lv.20 individually: CMD 680 [516, 2, 20] -> grants 10338249 x1 and sets slot 2.
	pkts20, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeClaim16(2, 20), now)
	if err != nil {
		t.Fatalf("CMD 680 [516, 2, 20] err: %v", err)
	}
	s20 := assertPackets("royal Lv.20", pkts20)
	if c2, err := s20.RewardClaimed(protocol.LegacyPassRewardSlot{Track: 2, Slot: 2}); err != nil || !c2 {
		t.Fatalf("royal slot 2 expected claimed: c2=%v err=%v", c2, err)
	}
	if got, want := w.loadEventUIState(now).Ext.Ev516RoyalMask, uint64((1<<1)|(1<<2)); got != want {
		t.Fatalf("expected Ev516RoyalMask=%#x, got %#x", want, got)
	}

	// 3. Bump XP to Lv.30 and send batch CMD 680 [516, 2, 0] -> claims Royal slot 3 (10338327 x1).
	st30 := w.loadEventUIState(now)
	st30.Ext.Ev516XP = ev516LevelXP[29]
	if err := w.saveEventUIState(st30); err != nil {
		t.Fatalf("saveEventUIState Lv.30: %v", err)
	}
	pktsBatch, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeClaim16(2, 0), now)
	if err != nil {
		t.Fatalf("CMD 680 [516, 2, 0] err: %v", err)
	}
	s30 := assertPackets("royal batch Lv.30", pktsBatch)
	if c3, err := s30.RewardClaimed(protocol.LegacyPassRewardSlot{Track: 2, Slot: 3}); err != nil || !c3 {
		t.Fatalf("royal slot 3 expected claimed: c3=%v err=%v", c3, err)
	}
	if got, want := w.loadEventUIState(now).Ext.Ev516RoyalMask, uint64((1<<1)|(1<<2)|(1<<3)); got != want {
		t.Fatalf("expected Ev516RoyalMask=%#x, got %#x", want, got)
	}

	// Verify granted item quantities in character bag.
	reloaded, err := store.LiveCharacter(acctID, role.ID)
	if err != nil {
		t.Fatalf("LiveCharacter: %v", err)
	}
	bag, err := inventory.ReadBag(reloaded.State)
	if err != nil {
		t.Fatalf("ReadBag: %v", err)
	}
	counts := map[uint32]uint32{}
	for _, it := range bag.Items {
		counts[it.Template] += it.Amount
	}
	if counts[10338325] != 3 || counts[10338249] != 1 || counts[10338327] != 1 {
		t.Fatalf("unexpected Royal bag counts: got %+v, want {10338325:3 10338249:1 10338327:1}", counts)
	}
}

func TestEvent519DreamcatcherRepeatableCraft(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev519.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "ev519-tester")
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
		Name:          "MintaiHero",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	bagRules := inventory.BagRules{
		Source:            checksum,
		EquipmentSlots:    [2]uint16{9, 64},
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[booster]": {65, 120}, "[material]": {121, 176}},
		MissingStackLimit: 1000,
	}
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
	now := time.Date(2026, 12, 17, 12, 20, 0, 0, time.Local)
	day := w.activityDay(now)

	// Seed slots 0..7 as completed so repeatable slot 8 (dreamcatcher) is unlocked.
	st := w.loadEventUIState(now)
	for i := 0; i < 8; i++ {
		st.Ext.Ev519Progress[i] = 150
		st.Ext.Ev519Made[i] = 1
		st.Ext.Ev519MilestoneMask[i] = 0x7
	}
	if err := w.saveEventUIState(st); err != nil {
		t.Fatalf("saveEventUIState: %v", err)
	}
	if _, err := w.grantActivityReward(ctx, "ev519_seed_mat:1", "us100-ev519-mat-v1", 0, ev519MaterialItem, 325, 0, day, 0); err != nil {
		t.Fatalf("grantActivityReward seed failed: %v", err)
	}

	makeCmd519 := func(slotIdx, count uint32) []byte {
		var p [16]byte
		binary.LittleEndian.PutUint32(p[0:4], uint32(protocol.EventIDPresentForMintai))
		binary.LittleEndian.PutUint32(p[4:8], slotIdx)
		binary.LittleEndian.PutUint32(p[8:12], count)
		return p[:]
	}
	decodeNoti2224 := func(label string, pkts []outboundPacket) (ackOK, hasSpace2A, hasRewardInv bool, prog8, made8 uint32) {
		t.Helper()
		var gotNoti bool
		for _, p := range pkts {
			if p.Kind == 1 && p.ID == protocol.CmdEventQuery && len(p.Payload) > 0 && p.Payload[0] == 1 {
				ackOK = true
			}
			if p.Kind == 0 && p.ID == 14 && p.Name == "event_space2a_material_consumed" {
				hasSpace2A = true
			}
			if p.Kind == 0 && p.ID == 14 && p.Name == "activity_reward_inventory" {
				hasRewardInv = true
			}
			if p.Kind == 0 && p.ID == protocol.NotiEv519PresentMintai && len(p.Payload) == 72 {
				gotNoti = true
				prog8 = binary.LittleEndian.Uint32(p.Payload[32:36])
				made8 = binary.LittleEndian.Uint32(p.Payload[68:72])
			}
		}
		if !gotNoti {
			t.Fatalf("%s: missing NOTI 2224: %+v", label, pkts)
		}
		return
	}
	bagCounts := func() (mat uint32, reward uint32) {
		t.Helper()
		b, err := inventory.ReadBag(w.role.State)
		if err != nil {
			t.Fatalf("ReadBag: %v", err)
		}
		mat = bagTemplateTotal(b, ev519MaterialItem)
		reward = bagTemplateTotal(b, ev519SlotTiers[8][0].Reward.Template)
		return
	}

	// Craft #1: CMD 681 [519, 8, 0] -> consumes 100, progress[8]=0, made[8]=1, mat=225, reward=1.
	pkts1, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeCmd519(8, 0), now)
	if err != nil {
		t.Fatalf("craft #1 failed: %v", err)
	}
	ack1, s2a1, rew1, p1, m1 := decodeNoti2224("craft #1", pkts1)
	if !ack1 || !s2a1 || !rew1 || p1 != 0 || m1 != 1 {
		t.Fatalf("craft #1 unexpected: ack=%v s2a=%v rew=%v prog8=%d made8=%d", ack1, s2a1, rew1, p1, m1)
	}
	if mat, rew := bagCounts(); mat != 225 || rew != 1 {
		t.Fatalf("craft #1 bag counts: mat=%d rew=%d, want 225/1", mat, rew)
	}

	// Craft #2: CMD 681 [519, 8, 0] -> must NOT refuse as duplicate key; consumes 100, made[8]=2, mat=125, reward=2.
	pkts2, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeCmd519(8, 0), now)
	if err != nil {
		t.Fatalf("craft #2 failed: %v", err)
	}
	ack2, s2a2, rew2, p2, m2 := decodeNoti2224("craft #2", pkts2)
	if !ack2 || !s2a2 || !rew2 || p2 != 0 || m2 != 2 {
		t.Fatalf("craft #2 unexpected: ack=%v s2a=%v rew=%v prog8=%d made8=%d", ack2, s2a2, rew2, p2, m2)
	}
	if mat, rew := bagCounts(); mat != 125 || rew != 2 {
		t.Fatalf("craft #2 bag counts: mat=%d rew=%d, want 125/2", mat, rew)
	}

	// Craft #3 partial (40) + auto-complete (0 fills remaining 60): made[8]=3, mat=25, reward=3.
	pkts3a, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeCmd519(8, 40), now)
	if err != nil {
		t.Fatalf("craft #3 partial failed: %v", err)
	}
	ack3a, s2a3a, rew3a, p3a, m3a := decodeNoti2224("craft #3 partial", pkts3a)
	if !ack3a || !s2a3a || rew3a || p3a != 40 || m3a != 2 {
		t.Fatalf("craft #3 partial unexpected: ack=%v s2a=%v rew=%v prog8=%d made8=%d", ack3a, s2a3a, rew3a, p3a, m3a)
	}
	if mat, rew := bagCounts(); mat != 85 || rew != 2 {
		t.Fatalf("craft #3 partial bag counts: mat=%d rew=%d, want 85/2", mat, rew)
	}

	pkts3b, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeCmd519(8, 0), now)
	if err != nil {
		t.Fatalf("craft #3 complete failed: %v", err)
	}
	ack3b, s2a3b, rew3b, p3b, m3b := decodeNoti2224("craft #3 complete", pkts3b)
	if !ack3b || !s2a3b || !rew3b || p3b != 0 || m3b != 3 {
		t.Fatalf("craft #3 complete unexpected: ack=%v s2a=%v rew=%v prog8=%d made8=%d", ack3b, s2a3b, rew3b, p3b, m3b)
	}
	if mat, rew := bagCounts(); mat != 25 || rew != 3 {
		t.Fatalf("craft #3 complete bag counts: mat=%d rew=%d, want 25/3", mat, rew)
	}

	// Partial auto-fill when owned (25) < remaining (100): consumes 25, progress[8]=25, mat=0.
	pkts4a, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeCmd519(8, 0), now)
	if err != nil {
		t.Fatalf("craft #4 partial auto-fill failed: %v", err)
	}
	ack4a, s2a4a, rew4a, p4a, m4a := decodeNoti2224("craft #4 partial", pkts4a)
	if !ack4a || !s2a4a || rew4a || p4a != 25 || m4a != 3 {
		t.Fatalf("craft #4 partial unexpected: ack=%v s2a=%v rew=%v prog8=%d made8=%d", ack4a, s2a4a, rew4a, p4a, m4a)
	}
	if mat, rew := bagCounts(); mat != 0 || rew != 3 {
		t.Fatalf("craft #4 partial bag counts: mat=%d rew=%d, want 0/3", mat, rew)
	}

	// Insufficient materials (0 owned): must refuse with event_519_no_mat without burning the idempotency key.
	pktsNoMat, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeCmd519(8, 0), now)
	if err != nil {
		t.Fatalf("craft #4 no-mat check failed: %v", err)
	}
	if len(pktsNoMat) == 0 || pktsNoMat[0].Name != "event_519_no_mat" || pktsNoMat[0].Payload[0] != 0 {
		t.Fatalf("expected event_519_no_mat refusal, got %+v", pktsNoMat)
	}

	// Grant 75 more and retry CMD 681 [519, 8, 0]: must succeed and finish craft #4.
	if _, err := w.grantActivityReward(ctx, "ev519_seed_mat:2", "us100-ev519-mat-v1", 0, ev519MaterialItem, 75, 0, day, 0); err != nil {
		t.Fatalf("grantActivityReward top-up failed: %v", err)
	}
	pkts4b, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeCmd519(8, 0), now)
	if err != nil {
		t.Fatalf("craft #4 retry failed: %v", err)
	}
	ack4b, s2a4b, rew4b, p4b, m4b := decodeNoti2224("craft #4 retry", pkts4b)
	if !ack4b || !s2a4b || !rew4b || p4b != 0 || m4b != 4 {
		t.Fatalf("craft #4 retry unexpected: ack=%v s2a=%v rew=%v prog8=%d made8=%d", ack4b, s2a4b, rew4b, p4b, m4b)
	}
	if mat, rew := bagCounts(); mat != 0 || rew != 4 {
		t.Fatalf("craft #4 retry bag counts: mat=%d rew=%d, want 0/4", mat, rew)
	}
}

func TestEvent599AttendanceWarRewardsAndClockRollover(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev599.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "ev599-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"gold":10000}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID: acctID, Name: "Ev599Hero", ConfigVersion: checksum, State: initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = uint16(role.ID)

	lootItems := map[uint32]catalog.LootItem{
		10331880: {ID: 10331880, Kind: "stackable", StackableType: "[booster]", StackLimit: 100},
	}
	for _, id := range ev599WeekdayRewards {
		lootItems[id] = catalog.LootItem{ID: id, Kind: "stackable", StackableType: "[booster]", StackLimit: 100}
	}
	pol := events.Neutral()
	pol.Extra.ExtendedEventsEnabled = true
	evPath := filepath.Join(dir, "events.json")
	rawPol, _ := json.Marshal(pol)
	if err = os.WriteFile(evPath, rawPol, 0600); err != nil {
		t.Fatal(err)
	}
	lootCat599 := catalog.LootCatalog{Items: lootItems}
	lootCat599.Source.Checksum = checksum
	w := &worldSession{
		account:    acctID,
		role:       role,
		eventsPath: evPath,
		characters: &character.Service{Store: store},
		loot: &loot.Service{
			Store:   store,
			Catalog: lootCat599,
			BagRules: inventory.BagRules{
				Source: checksum, MissingStackLimit: 1000,
				Slots:       map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
				SlotAliases: map[string]string{"[booster]": "[throw]", "[etc]": "[throw]"},
			},
		},
	}

	// 02:00 AM Friday -> before 06:00 reset belongs to Thursday (weekday 4 -> 10331881).
	tStart := time.Date(2026, 12, 25, 2, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	if got := ev599Weekday(tStart); got != time.Thursday {
		t.Fatalf("ev599Weekday(02:00 Fri) = %v, want Thursday", got)
	}
	initPkts := w.interactiveEventInitPackets(pol, tStart)
	var sawDay4 bool
	for _, p := range initPkts {
		if p.Kind == 0 && p.ID == protocol.NotiEv599AttendanceWar && len(p.Payload) == 14 {
			if int32(binary.LittleEndian.Uint32(p.Payload[10:14])) == int32(time.Thursday) {
				sawDay4 = true
			}
		}
	}
	if !sawDay4 {
		t.Fatalf("expected NOTI 2169 to carry explicit Thursday(4) weekday before 06:00 reset")
	}

	// Simulate 30m elapsed with NO intermediate tick -> CMD 1970 kind=0 must advance time and grant Thursday chest 10331881.
	w.eventLastTickAt = tStart
	cmd30 := make([]byte, 17)
	binary.LittleEndian.PutUint32(cmd30[13:17], 0)
	pkts30, err := w.handleEv599AttendanceWarCommand(ctx, cmd30, tStart.Add(30*time.Minute))
	if err != nil {
		t.Fatalf("CMD 1970 30m err: %v", err)
	}
	bagHas := func(tpl uint32) uint32 {
		curBag, berr := inventory.ReadBag(w.role.State)
		if berr != nil {
			t.Fatal(berr)
		}
		var n uint32
		for _, it := range curBag.Items {
			if it.Template == tpl {
				n += it.Amount
			}
		}
		return n
	}
	if got := bagHas(10331881); got != 1 {
		t.Fatalf("30m daily claim granted Thursday chest 10331881 count=%d, want 1 (pkts=%+v)", got, pkts30)
	}
	if got := bagHas(10331880); got != 0 {
		t.Fatalf("30m claim must not grant 60m extra chest 10331880 (got %d)", got)
	}

	// Simulate 60m elapsed (59m57s -> within 5s grace) -> CMD 1970 kind=1 must grant 10331880.
	cmd60 := make([]byte, 17)
	binary.LittleEndian.PutUint32(cmd60[13:17], 1)
	pkts60, err := w.handleEv599AttendanceWarCommand(ctx, cmd60, tStart.Add(59*time.Minute+57*time.Second))
	if err != nil {
		t.Fatalf("CMD 1970 60m err: %v", err)
	}
	if got := bagHas(10331880); got != 1 {
		t.Fatalf("60m extra claim granted 10331880 count=%d, want 1 (pkts=%+v)", got, pkts60)
	}
}

func TestNPCShopBuyWithEvent502Space2ACurrencies(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev502_shop.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "ev502-shop-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Space2A: map[uint32]uint32{
			50009126: 5,  // 热情问候 (enough for 1x 50009156 @ cost 3, NOT enough for 2x)
			50009127: 10, // 萌芽嫩芽 (exact for 1x 50009180 @ cost 10)
		},
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"gold":50000}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID: acctID, Name: "Ev502Shopper", ConfigVersion: checksum, State: initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = uint16(role.ID)

	lootCat502 := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat502.Source.Checksum = checksum
	w := &worldSession{
		account:    acctID,
		role:       role,
		characters: &character.Service{Store: store},
		loot: &loot.Service{
			Store:   store,
			Catalog: lootCat502,
			BagRules: inventory.BagRules{
				Source: checksum, MissingStackLimit: 1000,
				Slots:       map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
				SlotAliases: map[string]string{"[booster]": "[throw]", "[etc]": "[throw]", "[expert town potion]": "[throw]"},
			},
		},
	}

	makeBuy := func(itemTpl, qty uint32) []byte {
		p := make([]byte, 17)
		binary.LittleEndian.PutUint32(p[0:4], itemTpl)
		binary.LittleEndian.PutUint32(p[4:8], qty)
		binary.LittleEndian.PutUint32(p[8:12], 100000610)
		binary.LittleEndian.PutUint32(p[12:16], 100001526)
		p[16] = 0
		return p
	}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))

	// 1. Buy 50009156 (costs 3x 50009126 from Space2A) -> success, Space2A[50009126] becomes 2.
	pkts1, code1, err := w.handleNPCShopBuy(ctx, nil, []byte("buy-50009156-1"), makeBuy(50009156, 1), now)
	if err != nil || code1 != 0 {
		t.Fatalf("buy 50009156 failed: code=%d err=%v", code1, err)
	}
	var sawS2A1, sawAck1 bool
	for _, p := range pkts1 {
		if p.Name == "npc_shop_buy_ack" {
			sawAck1 = true
		}
		if p.Name == "npc_shop_space2a_sync" {
			sawS2A1 = true
		}
	}
	if !sawAck1 || !sawS2A1 {
		t.Fatalf("expected buy ack + space2a sync, got %+v", pkts1)
	}
	bag1, err := inventory.ReadBag(w.role.State)
	if err != nil || bag1.Space2A[50009126] != 2 {
		t.Fatalf("Space2A[50009126] = %d, want 2 (err=%v)", bag1.Space2A[50009126], err)
	}

	// 2. Try buying another 50009156 (only 2 left, need 3) -> refused with code 4.
	if _, code2, err := w.handleNPCShopBuy(ctx, nil, []byte("buy-50009156-2"), makeBuy(50009156, 1), now); err == nil || code2 != 4 {
		t.Fatalf("expected insufficient Space2A refusal code 4, got code=%d err=%v", code2, err)
	}

	// 3. Buy 50009180 (costs 10x 50009127 from Space2A) -> success, Space2A[50009127] deleted (0).
	pkts3, code3, err := w.handleNPCShopBuy(ctx, nil, []byte("buy-50009180-1"), makeBuy(50009180, 1), now)
	if err != nil || code3 != 0 {
		t.Fatalf("buy 50009180 failed: code=%d err=%v", code3, err)
	}
	var sawS2A3 bool
	for _, p := range pkts3 {
		if p.Name == "npc_shop_space2a_sync" {
			sawS2A3 = true
		}
	}
	if !sawS2A3 {
		t.Fatalf("expected space2a sync after buying 50009180, got %+v", pkts3)
	}
	bag3, err := inventory.ReadBag(w.role.State)
	if err != nil || bag3.Space2A[50009127] != 0 {
		t.Fatalf("Space2A[50009127] = %d, want 0 (err=%v)", bag3.Space2A[50009127], err)
	}
	var got50009156, got50009180 uint32
	for _, it := range bag3.Items {
		if it.Template == 50009156 {
			got50009156 += it.Amount
		}
		if it.Template == 50009180 {
			got50009180 += it.Amount
		}
	}
	if got50009156 != 1 || got50009180 != 1 {
		t.Fatalf("expected 1x 50009156 and 1x 50009180 in bag, got %d / %d", got50009156, got50009180)
	}
	// Verify weekly limit recorded for 50009180 (max 1/week).
	acctLim := w.loadNPCShopLimits("account")
	if acctLim.currentCount(50009180, "weekly", w.activityDay(now), w.eventPolicy().WeeklyCycleKey(now)) != 1 {
		t.Fatalf("expected weekly limit count 1 for 50009180, got %+v", acctLim.Weekly)
	}
}

func TestEvent615JarShopUsesMigratedAccountSpace2ACoins(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev615_s2a.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err = store.MigrateCharacterEvents(ctx); err != nil {
		t.Fatal(err)
	}
	acctID, err := store.DevelopmentAccount(ctx, "ev615-s2a-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initBag := inventory.Bag{
		Version: "ordinary-bag-v1",
		Space2A: map[uint32]uint32{
			ev615CoinItem: 20, // slot 9: Danjin Coin
			50009126:      5,  // slot 13: Event 502 Warm Greetings
		},
	}
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":100,"gold":50000}`), initBag)
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID: acctID, Name: "Ev615JarTester", ConfigVersion: checksum, State: initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = uint16(role.ID)

	// Run exact login migration from main.go:5740.
	migrated, _, merr := store.MigrateCharacterSpace2A(ctx, acctID, role.ID, extractLegacySpace2A)
	if merr != nil {
		t.Fatalf("MigrateCharacterSpace2A failed: %v", merr)
	}
	migrated.WireID = role.WireID
	role = migrated

	bagAfterMig, err := inventory.ReadBag(role.State)
	if err != nil {
		t.Fatal(err)
	}
	if bagAfterMig.Space2A[ev615CoinItem] != 0 || bagAfterMig.Space2A[50009126] != 0 {
		t.Fatalf("expected migrated per-character Space2A to be cleared, got %+v", bagAfterMig.Space2A)
	}
	acct2A, err := store.AccountSpace2A(acctID)
	if err != nil || acct2A[ev615CoinItem] != 20 || acct2A[50009126] != 5 {
		t.Fatalf("expected AccountSpace2A {50061226:20, 50009126:5}, got %+v err=%v", acct2A, err)
	}

	pol := events.DefaultActive()
	evPath := filepath.Join(dir, "events.json")
	rawPol, _ := json.Marshal(pol)
	if err := os.WriteFile(evPath, rawPol, 0600); err != nil {
		t.Fatal(err)
	}

	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	w := &worldSession{
		account:    acctID,
		role:       role,
		eventsPath: evPath,
		characters: &character.Service{Store: store},
		loot: &loot.Service{
			Store:   store,
			Catalog: lootCat,
			BagRules: inventory.BagRules{
				Source: checksum, MissingStackLimit: 1000,
				Slots:       map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
				SlotAliases: map[string]string{"[booster]": "[throw]", "[etc]": "[throw]", "[expert town potion]": "[throw]"},
			},
		},
	}

	coinSlot, ok := inventory.AradAdventureSpace2ASlot(ev615CoinItem)
	if !ok {
		t.Fatalf("missing Space 0x2a slot for ev615CoinItem %d", ev615CoinItem)
	}
	ev502Slot, ok := inventory.AradAdventureSpace2ASlot(50009126)
	if !ok {
		t.Fatalf("missing Space 0x2a slot for 50009126")
	}
	makeEv615Open := func(jarIdx uint32) []byte {
		p := make([]byte, 16)
		binary.LittleEndian.PutUint32(p[0:4], uint32(protocol.EventIDJarShop))
		binary.LittleEndian.PutUint32(p[4:8], 1)
		binary.LittleEndian.PutUint32(p[8:12], jarIdx)
		return p
	}
	findPkt := func(pkts []outboundPacket, name string) (outboundPacket, bool) {
		for _, p := range pkts {
			if p.Name == name {
				return p, true
			}
		}
		return outboundPacket{}, false
	}
	checkEv615Ack := func(label string, pkts []outboundPacket, wantJar uint32) {
		t.Helper()
		ack, ok := findPkt(pkts, "event_615_ack")
		if !ok {
			t.Fatalf("%s: expected event_615_ack, got %+v", label, pkts)
		}
		if len(ack.Payload) < 1+4+16 || ack.Payload[0] != 1 {
			t.Fatalf("%s: bad event_615_ack payload %x", label, ack.Payload)
		}
		if gotSub := binary.LittleEndian.Uint32(ack.Payload[5:9]); gotSub != 1 {
			t.Fatalf("%s: ack params[0]=%d want 1", label, gotSub)
		}
		if gotJar := binary.LittleEndian.Uint32(ack.Payload[9:13]); gotJar != wantJar {
			t.Fatalf("%s: ack params[1]=%d want %d", label, gotJar, wantJar)
		}
		if gotTpl := binary.LittleEndian.Uint32(ack.Payload[13:17]); gotTpl == 0 {
			t.Fatalf("%s: ack params[2] template is 0", label)
		}
		if gotCnt := binary.LittleEndian.Uint32(ack.Payload[17:21]); gotCnt == 0 {
			t.Fatalf("%s: ack params[3] count is 0", label)
		}
	}

	now := time.Date(2026, 12, 31, 14, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))

	// 1. Free first draw on Jar 0 spends 0 coins.
	pktsFree, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEv615Open(0), now)
	if err != nil {
		t.Fatalf("free jar 0 err: %v", err)
	}
	checkEv615Ack("free jar 0", pktsFree, 0)
	if acct2A, _ = store.AccountSpace2A(acctID); acct2A[ev615CoinItem] != 20 {
		t.Fatalf("free draw changed coins: got %d want 20", acct2A[ev615CoinItem])
	}

	// 2. Paid draw on Jar 0 costs 5 coins -> AccountSpace2A drops 20 -> 15 and NOTI 14 matches.
	pktsPaid0, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEv615Open(0), now)
	if err != nil {
		t.Fatalf("paid jar 0 err: %v", err)
	}
	checkEv615Ack("paid jar 0", pktsPaid0, 0)
	if acct2A, _ = store.AccountSpace2A(acctID); acct2A[ev615CoinItem] != 15 {
		t.Fatalf("paid jar 0 coins = %d, want 15", acct2A[ev615CoinItem])
	}
	if s2aPkt, ok := findPkt(pktsPaid0, "event_space2a_material_consumed"); !ok {
		t.Fatalf("paid jar 0 missing event_space2a_material_consumed, got %+v", pktsPaid0)
	} else if row := compatDecodeSpace2ARows(t, s2aPkt.Payload)[coinSlot]; row != [2]uint32{ev615CoinItem, 15} {
		t.Fatalf("paid jar 0 space2a slot %d = %+v, want {%d 15}", coinSlot, row, ev615CoinItem)
	}

	// 3. Paid draw on Jar 1 costs 4 coins -> AccountSpace2A drops 15 -> 11.
	pktsPaid1, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEv615Open(1), now)
	if err != nil {
		t.Fatalf("paid jar 1 err: %v", err)
	}
	checkEv615Ack("paid jar 1", pktsPaid1, 1)
	if acct2A, _ = store.AccountSpace2A(acctID); acct2A[ev615CoinItem] != 11 {
		t.Fatalf("paid jar 1 coins = %d, want 11", acct2A[ev615CoinItem])
	}

	// 4. Granting 6 more coins merges with AccountSpace2A (11 + 6 = 17) in activity_reward_space2a.
	pktsGrant, err := w.grantActivityReward(ctx, "test_ev615_grant_6", "us100-test-v1", 0, ev615CoinItem, 6, 0, w.activityDay(now), 0)
	if err != nil {
		t.Fatalf("grant 6 coins err: %v", err)
	}
	if s2aPkt, ok := findPkt(pktsGrant, "activity_reward_space2a"); !ok {
		t.Fatalf("grant 6 coins missing activity_reward_space2a, got %+v", pktsGrant)
	} else if row := compatDecodeSpace2ARows(t, s2aPkt.Payload)[coinSlot]; row != [2]uint32{ev615CoinItem, 17} {
		t.Fatalf("grant 6 coins space2a slot %d = %+v, want {%d 17}", coinSlot, row, ev615CoinItem)
	}

	// 5. Simulate relogin migration of the newly granted 6 coins into AccountSpace2A (total 17),
	// then spend down to 3 coins: Jar 0 (cost 5) returns event_615_no_coin without burning idempotency key.
	migrated2, acct2A, err := store.MigrateCharacterSpace2A(ctx, acctID, w.role.ID, extractLegacySpace2A)
	if err != nil {
		t.Fatalf("relogin MigrateCharacterSpace2A failed: %v", err)
	}
	if acct2A[ev615CoinItem] != 17 {
		t.Fatalf("after relogin migration coins = %d, want 17", acct2A[ev615CoinItem])
	}
	migrated2.WireID = w.role.WireID
	w.role = migrated2
	if _, err := store.UpdateAccountSpace2A(acctID, map[uint32]int64{ev615CoinItem: -14}); err != nil {
		t.Fatal(err)
	}
	pktsNoCoin, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEv615Open(0), now)
	if err != nil {
		t.Fatalf("no-coin jar 0 err: %v", err)
	}
	if _, ok := findPkt(pktsNoCoin, "event_615_no_coin"); !ok {
		t.Fatalf("expected event_615_no_coin with 3 coins, got %+v", pktsNoCoin)
	}
	if acct2A, _ = store.AccountSpace2A(acctID); acct2A[ev615CoinItem] != 3 {
		t.Fatalf("no-coin draw mutated coins: got %d want 3", acct2A[ev615CoinItem])
	}

	// Grant 2 more coins (total 5) and retry Jar 0 -> succeeds and clears slot 9 to 0.
	if _, err := store.UpdateAccountSpace2A(acctID, map[uint32]int64{ev615CoinItem: 2}); err != nil {
		t.Fatal(err)
	}
	pktsRetry, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEv615Open(0), now)
	if err != nil {
		t.Fatalf("retry jar 0 err: %v", err)
	}
	checkEv615Ack("retry jar 0", pktsRetry, 0)
	if acct2A, _ = store.AccountSpace2A(acctID); acct2A[ev615CoinItem] != 0 {
		t.Fatalf("retry jar 0 coins = %d, want 0", acct2A[ev615CoinItem])
	}
	if s2aPkt, ok := findPkt(pktsRetry, "event_space2a_material_consumed"); !ok {
		t.Fatalf("retry jar 0 missing event_space2a_material_consumed, got %+v", pktsRetry)
	} else if row := compatDecodeSpace2ARows(t, s2aPkt.Payload)[coinSlot]; row != [2]uint32{0xffffffff, 0} {
		t.Fatalf("retry jar 0 expected cleared slot %d, got %+v", coinSlot, row)
	}

	// 6. NPC shop buy with migrated AccountSpace2A Event 502 currency (5 -> buy 1x 50009156 @ cost 3 -> 2).
	buyPkt := make([]byte, 17)
	binary.LittleEndian.PutUint32(buyPkt[0:4], 50009156)
	binary.LittleEndian.PutUint32(buyPkt[4:8], 1)
	binary.LittleEndian.PutUint32(buyPkt[8:12], 100000610)
	binary.LittleEndian.PutUint32(buyPkt[12:16], 100001526)
	pktsShop, code, err := w.handleNPCShopBuy(ctx, nil, []byte("buy-50009156-migrated"), buyPkt, now)
	if err != nil || code != 0 {
		t.Fatalf("migrated npc shop buy failed: code=%d err=%v", code, err)
	}
	if acct2A, _ = store.AccountSpace2A(acctID); acct2A[50009126] != 2 {
		t.Fatalf("migrated AccountSpace2A[50009126] = %d, want 2", acct2A[50009126])
	}
	if s2aPkt, ok := findPkt(pktsShop, "npc_shop_space2a_sync"); !ok {
		t.Fatalf("migrated npc shop buy missing npc_shop_space2a_sync, got %+v", pktsShop)
	} else if row := compatDecodeSpace2ARows(t, s2aPkt.Payload)[ev502Slot]; row != [2]uint32{50009126, 2} {
		t.Fatalf("migrated npc shop buy space2a slot %d = %+v, want {50009126 2}", ev502Slot, row)
	}
}
