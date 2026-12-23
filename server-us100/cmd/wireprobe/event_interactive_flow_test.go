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

func makeEventCMD(eventID uint32, args ...uint32) []byte {
	b := make([]byte, 4+len(args)*4)
	binary.LittleEndian.PutUint32(b[0:4], eventID)
	for i, v := range args {
		binary.LittleEndian.PutUint32(b[4+i*4:8+i*4], v)
	}
	return b
}

func TestInteractiveEventStepByStepProgressionAndClaims(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev_ui.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "event-tester")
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
		Name:          "EventStepper",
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

	evPath := filepath.Join(dir, "events.json")
	pol := events.DefaultActive()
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

	t0 := time.Date(2026, 11, 28, 18, 0, 0, 0, time.Local)

	// 1. Fresh login starts all timers/energy/pickaxes at 0 (NOT pre-completed!)
	initPkts := w.interactiveEventInitPackets(pol, t0)
	var saw520Zero, saw512Zero, saw619Zero, saw602Zero, saw614Day1 bool
	for _, p := range initPkts {
		switch p.ID {
		case protocol.NotiEv520ReverseHotTime:
			if binary.LittleEndian.Uint32(p.Payload[0:4]) == 0 {
				saw520Zero = true
			}
		case protocol.NotiEv512DungeonMining:
			if binary.LittleEndian.Uint32(p.Payload[0:4]) == 0 {
				saw512Zero = true
			}
		case protocol.NotiEv619DailyCheck:
			if binary.LittleEndian.Uint32(p.Payload[4:8]) == 0 {
				saw619Zero = true
			}
		case protocol.NotiEv602RiaCubeLab:
			if binary.LittleEndian.Uint32(p.Payload[0x2c:0x30]) == 0 {
				saw602Zero = true
			}
		case protocol.NotiEv614Melody:
			if p.Payload[0] == 1 && p.Payload[1] == 0 && p.Payload[2] == 0 && p.Payload[3] == 0 {
				saw614Day1 = true
			}
		}
	}
	if !saw520Zero || !saw512Zero || !saw619Zero || !saw602Zero || !saw614Day1 {
		t.Fatalf("fresh login must start step-by-step from 0: 520=%v 512=%v 619=%v 602=%v 614=%v",
			saw520Zero, saw512Zero, saw619Zero, saw602Zero, saw614Day1)
	}

	// 2. Premature claims MUST be refused before prerequisites are met!
	pktsEarly520, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(520, 0), t0.Add(1*time.Minute))
	if err != nil || pktsEarly520[0].Name != "event_520_not_ready" {
		t.Fatalf("Ev520 5M at 1 min must be refused, got %+v err=%v", pktsEarly520, err)
	}
	pktsEarly512, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(512, 0, 0), t0.Add(1*time.Minute))
	if err != nil || pktsEarly512[0].Name != "event_512_not_ready" {
		t.Fatalf("Ev512 mine with 0 pickaxes must be refused, got %+v err=%v", pktsEarly512, err)
	}
	pktsEarly602, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(602, 1), t0.Add(1*time.Minute))
	if err != nil || pktsEarly602[0].Name != "event_602_search_not_ready" {
		t.Fatalf("Ev602 search at 0%% energy must be refused, got %+v err=%v", pktsEarly602, err)
	}
	pktsEarly619, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(619, 1), t0.Add(1*time.Minute))
	if err != nil || pktsEarly619[0].Name != "event_619_not_ready" {
		t.Fatalf("Ev619 daily claim at 1 min must be refused, got %+v err=%v", pktsEarly619, err)
	}
	pktsEarly614, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(614, 1, 3), t0.Add(1*time.Minute))
	if err != nil || pktsEarly614[0].Name != "event_614_not_ready" {
		t.Fatalf("Ev614 mission 3 at 0 clears must be refused, got %+v err=%v", pktsEarly614, err)
	}

	// 3. Ev520 step-by-step: at 5 min (300s) -> 5M unlocks, 10M STILL refused; at 10 min (600s) -> 10M unlocks!
	t5m := t0.Add(5 * time.Minute)
	pkts520a, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(520, 0), t5m)
	if err != nil {
		t.Fatal(err)
	}
	var got520aInv bool
	for _, p := range pkts520a {
		if p.ID == 14 {
			got520aInv = true
		}
	}
	if !got520aInv {
		t.Fatalf("Ev520 5M at 5m should succeed and grant item")
	}
	pkts520bEarly, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(520, 1), t5m)
	if err != nil || pkts520bEarly[0].Name != "event_520_not_ready" {
		t.Fatalf("Ev520 10M at 5m must still be refused, got %+v", pkts520bEarly)
	}
	t10m := t0.Add(10 * time.Minute)
	pkts520b, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(520, 1), t10m)
	if err != nil {
		t.Fatal(err)
	}
	var got520bInv bool
	for _, p := range pkts520b {
		if p.ID == 14 {
			got520bInv = true
		}
	}
	if !got520bInv {
		t.Fatalf("Ev520 10M at 10m should succeed and grant item")
	}

	// 4. Ev512/388 step-by-step: 30 min online grants 1 pickaxe; skipping node 0 -> node 1 refused; node 0 succeeds!
	t30m := t0.Add(30 * time.Minute)
	w.onInteractiveEventTick(pol, t30m)
	pktsSkip512, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(512, 0, 1), t30m)
	if err != nil || pktsSkip512[0].Name != "event_512_not_ready" {
		t.Fatalf("Ev512 skipping node 0 to node 1 must be refused, got %+v", pktsSkip512)
	}
	pktsMine0, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(512, 0, 0), t30m)
	if err != nil {
		t.Fatal(err)
	}
	var got512Inv, got512Mask bool
	for _, p := range pktsMine0 {
		if p.ID == 14 {
			got512Inv = true
		}
		if p.ID == protocol.NotiEv512DungeonMining && binary.LittleEndian.Uint32(p.Payload[0:4]) == 0 && binary.LittleEndian.Uint32(p.Payload[4:8]) == 1 {
			got512Mask = true
		}
	}
	if !got512Inv || !got512Mask {
		t.Fatalf("Ev512 node 0 should consume 1 pickaxe and set bit 0, got inv=%v mask=%v", got512Inv, got512Mask)
	}

	// 5. Ev602 step-by-step: 3 ordinary dungeon clears charge 0 -> 34 -> 68 -> 100%, then search -> save -> transfer!
	w.activeDungeon = &dungeon.Session{Definition: catalog.DungeonDefinition{ID: 3, BasisLevel: 50}}
	w.onInteractiveEventClear(t30m)
	w.onInteractiveEventClear(t30m)
	w.onInteractiveEventClear(t30m)
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(602, 1), t30m); err != nil {
		t.Fatal(err)
	}
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(602, 2, 1), t30m); err != nil {
		t.Fatal(err)
	}
	pkts602T, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(602, 1), t30m)
	if err != nil {
		t.Fatal(err)
	}
	var got602Inv bool
	for _, p := range pkts602T {
		if p.ID == 14 {
			got602Inv = true
		}
	}
	if !got602Inv {
		t.Fatalf("Ev602 transfer after charge+search+save should grant item")
	}
	// Milestone 1 (requires 2 transfers) must still be refused after 1 transfer!
	pkts602M1, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(602, 2, 1), t30m)
	if err != nil || pkts602M1[0].Name != "event_602_milestone_not_ready" {
		t.Fatalf("Ev602 milestone 1 after 1 contribution must be refused, got %+v", pkts602M1)
	}

	// 6. Ev619 step-by-step: 30m online + 3 clears (+15m) = 45m -> still locked; +15m (60m total) -> unlocks!
	// Milestone 0 (5 days) must STILL be refused after 1 day!
	t45m := t30m.Add(15 * time.Minute)
	pkts619Ok, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(619, 1), t45m)
	if err != nil {
		t.Fatal(err)
	}
	var got619Inv bool
	for _, p := range pkts619Ok {
		if p.ID == 14 {
			got619Inv = true
		}
	}
	if !got619Inv {
		t.Fatalf("Ev619 daily claim at 60m effective time (45m online + 3*5m clear bonus) should succeed")
	}
	pkts619BonusEarly, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(619, 2, 0), t45m)
	if err != nil || pkts619BonusEarly[0].Name != "event_619_bonus_not_ready" {
		t.Fatalf("Ev619 5-day bonus on day 1 must be refused, got %+v", pkts619BonusEarly)
	}

	// 7. Ev614 step-by-step: Lv95+ clear unlocks Mission 1; claiming it sets TotalCleared=1 (not 4), so Line 0 (4) stays locked!
	w.activeDungeon = &dungeon.Session{Definition: catalog.DungeonDefinition{ID: 100, BasisLevel: 100}}
	w.onInteractiveEventClear(t45m)
	pkts614M1, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(614, 1, 1), t45m)
	if err != nil {
		t.Fatal(err)
	}
	var got614Total1 bool
	for _, p := range pkts614M1 {
		if p.ID == protocol.NotiEv614Melody && p.Payload[8] == 1 {
			got614Total1 = true
		}
	}
	if !got614Total1 {
		t.Fatalf("Ev614 claiming 1 mission must increment TotalCleared to 1 (not 4)")
	}
	pkts614LineEarly, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(614, 2, 0), t45m)
	if err != nil || pkts614LineEarly[0].Name != "event_614_line_not_ready" {
		t.Fatalf("Ev614 line 0 (4 missions) must be refused at TotalCleared=1, got %+v", pkts614LineEarly)
	}

	// 8. Ev515 day 1 check-in: day 1 succeeds, day 2 stays locked; Ev367 succeeds once/day and refuses duplicate same day
	pkts515, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(515, 1, 1), t45m)
	if err != nil {
		t.Fatal(err)
	}
	var got515Day1 bool
	for _, p := range pkts515 {
		if p.ID == protocol.NotiEv515EverydayConnect && (binary.LittleEndian.Uint32(p.Payload[3:7])&(1<<1)) != 0 {
			got515Day1 = true
		}
	}
	if !got515Day1 {
		t.Fatalf("Ev515 day 1 claim should set bit 1")
	}
	pkts367, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(367, 1), t45m)
	if err != nil || len(pkts367) < 2 {
		t.Fatalf("Ev367 first daily claim should succeed, got %d pkts err=%v", len(pkts367), err)
	}
	pkts367Dup, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(367, 1), t45m)
	if err != nil || pkts367Dup[0].Name != "event_367_already_claimed" {
		t.Fatalf("Ev367 second claim same day must be refused, got %+v", pkts367Dup)
	}

	// 9. Verify all legitimately unlocked items landed in bag
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	wantTemplates := map[uint32]bool{10333092: false, 10333113: false, 50007754: false, 50007815: false, 50081693: false, 10326700: false, 50061692: false}
	ev602PoolSet := make(map[uint32]bool, len(ev602CubePool))
	for _, entry := range ev602CubePool {
		ev602PoolSet[entry.Item] = true
	}
	var gotEv602Cube bool
	for _, it := range bag.Items {
		if _, ok := wantTemplates[it.Template]; ok {
			wantTemplates[it.Template] = true
		}
		if ev602PoolSet[it.Template] {
			gotEv602Cube = true
		}
	}
	for tmpl, ok := range wantTemplates {
		if !ok {
			t.Fatalf("expected earned reward template %d in character bag", tmpl)
		}
	}
	if !gotEv602Cube {
		t.Fatalf("expected at least one earned Ev602 cube reward (50081632..50081679) in character bag")
	}

	// 10. Event 500 (Forge of Souls): CMD 643 daily gift 78 grants 50060816,
	//     and CMD 681 reinforces slot 0 (+0 -> +1 at 100% rate) consuming 35x 50060799,
	//     and CMD 680 claims milestone reward 0 (50060817).
	giftReq := make([]byte, 2)
	binary.LittleEndian.PutUint16(giftReq, ev500GiftDailyID)
	giftPkts, err := w.handleEventGiftCommand(ctx, giftReq, t45m)
	if err != nil {
		t.Fatalf("Ev500 CMD 643 daily gift failed: %v", err)
	}
	var gotGiftAck, gotGiftNoti bool
	for _, p := range giftPkts {
		// ACK 643 must NOT send claimed==1 for giftID 78 (missing from Event/EventGift.evt)
		// because DFO_unpacked.exe @ 0x142fad5b0 dereferences NULL on missing m_giftInfoMap entries.
		// ACK 643 sends claimed==2 to skip the buggy popup lookup, and NOTI 559 sets claimed==1 safely.
		if p.ID == protocol.CmdRequestEventGift && len(p.Payload) == 4 && p.Payload[0] == 1 && binary.LittleEndian.Uint16(p.Payload[1:3]) == ev500GiftDailyID && p.Payload[3] == 2 {
			gotGiftAck = true
		}
		if p.ID == protocol.NotiEventGiftUpdate && len(p.Payload) == 8 &&
			binary.LittleEndian.Uint16(p.Payload[0:2]) == 2 &&
			binary.LittleEndian.Uint16(p.Payload[2:4]) == ev500GiftBaseID && p.Payload[4] == 1 &&
			binary.LittleEndian.Uint16(p.Payload[5:7]) == ev500GiftDailyID && p.Payload[7] == 1 {
			gotGiftNoti = true
		}
	}
	if !gotGiftAck || !gotGiftNoti {
		t.Fatalf("Ev500 CMD 643 expected safe ACK 643(claimed=2) + NOTI 559(77=1,78=1), got ack=%v noti=%v pkts=%+v", gotGiftAck, gotGiftNoti, giftPkts)
	}
	// Duplicate claim same day must be refused
	dupGift, err := w.handleEventGiftCommand(ctx, giftReq, t45m)
	if err != nil || len(dupGift) == 0 || dupGift[0].Payload[0] != 0 {
		t.Fatalf("Ev500 duplicate daily gift must be refused, got %+v err=%v", dupGift, err)
	}
	// Grant 100x Soul Stone (50060799) and reinforce slot 0 via CMD 681 (Event 500, args=[0,0,0])
	if _, err := w.grantActivityReward(ctx, "ev500_test_stones", "us100-test-v1", 0, ev500MaterialItem, 100, 0, w.activityDay(t45m), 0); err != nil {
		t.Fatalf("seed Soul Stones failed: %v", err)
	}
	forgePkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 0, 0, 0), t45m)
	if err != nil {
		t.Fatalf("Ev500 CMD 681 forge failed: %v", err)
	}
	var gotForgeAck, gotNoti1870 bool
	for _, p := range forgePkts {
		if p.ID == protocol.CmdEventQuery && len(p.Payload) == 45 && p.Payload[0] == 1 && binary.LittleEndian.Uint32(p.Payload[9:13]) == 1 {
			gotForgeAck = true
		}
		if p.ID == protocol.NotiEv500SoulAnvil && len(p.Payload) == 64 && binary.LittleEndian.Uint32(p.Payload[0:4]) == 1 && binary.LittleEndian.Uint32(p.Payload[4:8]) == 1 {
			gotNoti1870 = true
		}
	}
	if !gotForgeAck || !gotNoti1870 {
		t.Fatalf("Ev500 forge expected ACK 681(success=1) + NOTI 1870(accum=1,lv=1), got ack=%v 1870=%v", gotForgeAck, gotNoti1870)
	}
	// Claim cumulative reward 0 via CMD 680
	rewPkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(500, 0), t45m)
	if err != nil {
		t.Fatalf("Ev500 CMD 680 reward claim failed: %v", err)
	}
	var gotRewMask bool
	for _, p := range rewPkts {
		if p.ID == protocol.NotiEv500SoulAnvil && (binary.LittleEndian.Uint32(p.Payload[40:44])&1) != 0 {
			gotRewMask = true
		}
	}
	if !gotRewMask {
		t.Fatalf("Ev500 reward 0 claim should set rewardMask bit 0")
	}

	// Resonance (CMD 681 args=[1, 0, 0]): first resonance is free (cost=0) and sets CharName in NOTI 1870.
	syncPkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 1, 0, 0), t45m)
	if err != nil {
		t.Fatalf("Ev500 CMD 681 resonance failed: %v", err)
	}
	var gotSyncNoti bool
	for _, p := range syncPkts {
		if p.ID == protocol.NotiEv500SoulAnvil && len(p.Payload) == 64+len(w.role.Name) && p.Payload[44] == 1 && binary.LittleEndian.Uint16(p.Payload[45:47]) == 1 {
			nameLen := binary.LittleEndian.Uint32(p.Payload[48:52])
			if string(p.Payload[52:52+nameLen]) == w.role.Name {
				gotSyncNoti = true
			}
		}
	}
	if !gotSyncNoti {
		t.Fatalf("Ev500 resonance expected NOTI 1870 with active=1, count=1, charName=%q", w.role.Name)
	}

	// Extract Soul Stone (Window 0x2ac CMD 681 args=[2, 1, 0]): grants +1 weapon reinforce ticket 50060834,
	// marks slot 0 Extracted=1, and blocks both duplicate extract and further forging on slot 0.
	extPkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 2, 1, 0), t45m)
	if err != nil {
		t.Fatalf("Ev500 CMD 681 extract failed: %v", err)
	}
	var gotExtAck, gotExtNoti bool
	for _, p := range extPkts {
		if p.ID == protocol.CmdEventQuery && len(p.Payload) == 45 && p.Payload[0] == 1 && binary.LittleEndian.Uint32(p.Payload[5:9]) == 2 {
			gotExtAck = true
		}
		if p.ID == protocol.NotiEv500SoulAnvil && len(p.Payload) >= 64 && p.Payload[4+9] == 1 {
			gotExtNoti = true
		}
	}
	if !gotExtAck || !gotExtNoti {
		t.Fatalf("Ev500 extract expected ACK 681 + NOTI 1870(extracted=1), got ack=%v noti=%v", gotExtAck, gotExtNoti)
	}
	bagAfterExt, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	var hasTicket50060834 bool
	for _, it := range bagAfterExt.Items {
		if it.Template == 50060834 && it.Amount >= 1 {
			hasTicket50060834 = true
		}
	}
	if !hasTicket50060834 {
		t.Fatalf("Ev500 extract (+1 stone) should grant weapon reinforce ticket 50060834")
	}
	if dupExt, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 2, 1, 0), t45m); err != nil || len(dupExt) == 0 || dupExt[0].Payload[0] != 0 {
		t.Fatalf("Ev500 duplicate extract must be refused, got %+v err=%v", dupExt, err)
	}
	if postExtForge, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 0, 0, 0), t45m); err != nil || len(postExtForge) == 0 || postExtForge[0].Payload[0] != 0 {
		t.Fatalf("Ev500 forging an extracted slot must be refused, got %+v err=%v", postExtForge, err)
	}

	// Dungeon clear Soul Stone drop (50060799) when HellParty.Enabled
	var stonesBefore uint32
	for _, it := range bagAfterExt.Items {
		if it.Template == ev500MaterialItem {
			stonesBefore += it.Amount
		}
	}
	w.activeDungeon = &dungeon.Session{
		RunID:      "ev500-clear-drop-test-run",
		Definition: catalog.DungeonDefinition{ID: 3, BasisLevel: 100},
	}
	clearPkts := w.onActivityClear(ctx)
	if len(clearPkts) == 0 {
		t.Fatalf("expected dungeon clear activity packets")
	}
	bagAfterClear, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	var stonesAfter uint32
	for _, it := range bagAfterClear.Items {
		if it.Template == ev500MaterialItem {
			stonesAfter += it.Amount
		}
	}
	if stonesAfter-stonesBefore != 40 {
		t.Fatalf("Ev500 high-tier dungeon clear Soul Stone drop = +%d, want +40", stonesAfter-stonesBefore)
	}

	// 11. Event 392 (Daily DFO Planner / Window 0x29f):
	//     - Init emits NOTI 1789 (unlocking Ev392UI::OnOpen readiness flags)
	//     - Claiming before selecting or clearing is refused
	//     - CMD 681 [1, 2] selects Mission 2 (proper dungeon clear, target 4)
	//     - Clearing 3 dungeons is not enough (refused); 4th clear unlocks daily reward 50031683
	//     - Step bonus 1 (req 4 completions) remains refused after 1 completion, and succeeds once 4 completions are reached
	var gotNoti1789Init bool
	for _, p := range initPkts {
		if p.ID == protocol.NotiEv392OneDayPlan && len(p.Payload) == 14 && p.Payload[1] == 0 && p.Payload[5] == 4 {
			gotNoti1789Init = true
		}
	}
	if !gotNoti1789Init {
		t.Fatalf("interactiveEventInitPackets must emit NOTI 1789 (len=14) when DailyChallenge.Enabled")
	}
	if early392, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 2), t45m); err != nil || early392[0].Name != "event_392_daily_not_ready" {
		t.Fatalf("Ev392 daily claim before selecting/clearing must be refused, got %+v err=%v", early392, err)
	}
	selPkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 2), t45m)
	if err != nil {
		t.Fatalf("Ev392 CMD 681 select mission 2 failed: %v", err)
	}
	var got392Selected bool
	for _, p := range selPkts {
		if p.ID == protocol.NotiEv392OneDayPlan && len(p.Payload) == 14 && p.Payload[1] == 2 && p.Payload[2] == 0 {
			got392Selected = true
		}
	}
	if !got392Selected {
		t.Fatalf("Ev392 select mission 2 should emit NOTI 1789 with selected=2, progress=0")
	}
	for i := 0; i < 3; i++ {
		w.onInteractiveEventClear(t45m)
	}
	if early392_3, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 2), t45m); err != nil || early392_3[0].Name != "event_392_daily_not_ready" {
		t.Fatalf("Ev392 mission 2 at 3/4 clears must still be refused, got %+v err=%v", early392_3, err)
	}
	w.onInteractiveEventClear(t45m)
	claim392, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 2), t45m)
	if err != nil {
		t.Fatalf("Ev392 mission 2 daily claim at 4/4 clears failed: %v", err)
	}
	var got392DailyNoti bool
	for _, p := range claim392 {
		if p.ID == protocol.NotiEv392OneDayPlan && len(p.Payload) == 14 && p.Payload[3] == 1 && p.Payload[8] == 1 {
			got392DailyNoti = true
		}
	}
	if !got392DailyNoti {
		t.Fatalf("Ev392 daily claim should set dailyClaimed=1 and step[1].completed=1 in NOTI 1789")
	}
	if stepEarly, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 4, 1), t45m); err != nil || stepEarly[0].Name != "event_392_step_not_ready" {
		t.Fatalf("Ev392 step bonus 1 at 1/4 completions must be refused, got %+v err=%v", stepEarly, err)
	}
	bagAfter392, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	var has392Reward bool
	for _, it := range bagAfter392.Items {
		if it.Template == 50031683 && it.Amount >= 1 {
			has392Reward = true
		}
	}
	if !has392Reward {
		t.Fatalf("Ev392 daily claim should grant reward 50031683")
	}

	// 12. Event 392 next-day coverage for:
	//     - Mission 1 ("升级!"): onInteractiveEventLevelUp advances 0/1 -> 1/1 for low-level characters
	//     - Uncompleted mission reset (CMD 681 [1, 0]) and switching (CMD 681 [1, 4])
	//     - Mission 4 ("完成有限任务!"): onInteractiveEventQuestFinish advances 0/1 -> 1/1
	//     - Mission 3 ("成长装备选项"): onInteractiveEventEquipUpgrade advances 0/1 -> 1/1
	day2 := t45m.Add(24 * time.Hour)
	if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 1), day2); err != nil || pkts[0].Name != "event_392_select_ack" {
		t.Fatalf("Ev392 day2 select mission 1 failed: %+v err=%v", pkts, err)
	}
	// Reset via blue refresh button (CMD 681 [1, 0]) while uncompleted
	if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 0), day2); err != nil || pkts[0].Name != "event_392_select_ack" || pkts[1].Payload[1] != 0 {
		t.Fatalf("Ev392 reset uncompleted mission failed: %+v err=%v", pkts, err)
	}
	// Re-select Mission 1 and complete via onInteractiveEventLevelUp
	if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 1), day2); err != nil || pkts[0].Name != "event_392_select_ack" {
		t.Fatalf("Ev392 day2 re-select mission 1 failed: %+v err=%v", pkts, err)
	}
	lvlPkts := w.onInteractiveEventLevelUp(day2)
	var gotEv392, gotStatus bool
	for _, p := range lvlPkts {
		if p.ID == protocol.NotiEv392OneDayPlan && len(p.Payload) > 2 && p.Payload[2] == 1 {
			gotEv392 = true
		}
		if p.ID == protocol.NotiBasePercentStatusRefresh {
			gotStatus = true
		}
	}
	if !gotEv392 || (w.role.ID != 0 && w.role.WireID != 0 && w.role.WireID != 0xffff && !gotStatus) {
		t.Fatalf("Ev392 level-up hook should emit NOTI 1789 with progress=1 (and NOTI 33 when role wired), got %+v", lvlPkts)
	}
	// Once completed (1/1), switching away must be refused
	if swPkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 4), day2); err != nil || swPkts[0].Name != "event_392_already_selected" {
		t.Fatalf("Ev392 switch after completion must be refused, got %+v err=%v", swPkts, err)
	}
	hasPkt := func(pkts []outboundPacket, name string) bool {
		for _, p := range pkts {
			if p.Name == name {
				return true
			}
		}
		return false
	}
	if claim1, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 1), day2); err != nil || !hasPkt(claim1, "event_392_daily_ack") {
		t.Fatalf("Ev392 mission 1 claim after level-up failed: %+v err=%v", claim1, err)
	}

	// Day 3: Mission 4 ("完成有限任务!") completes via onInteractiveEventQuestFinish
	day3 := day2.Add(24 * time.Hour)
	if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 4), day3); err != nil || pkts[0].Name != "event_392_select_ack" {
		t.Fatalf("Ev392 day3 select mission 4 failed: %+v err=%v", pkts, err)
	}
	qPkts := w.onInteractiveEventQuestFinish(day3)
	if len(qPkts) != 1 || qPkts[0].ID != protocol.NotiEv392OneDayPlan || qPkts[0].Payload[2] != 1 {
		t.Fatalf("Ev392 quest-finish hook should emit NOTI 1789 with progress=1, got %+v", qPkts)
	}
	if claim4, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 4), day3); err != nil || !hasPkt(claim4, "event_392_daily_ack") {
		t.Fatalf("Ev392 mission 4 claim after quest finish failed: %+v err=%v", claim4, err)
	}

	// Day 4: Mission 3 ("成长装备选项") completes via onInteractiveEventEquipUpgrade
	day4 := day3.Add(24 * time.Hour)
	if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 3), day4); err != nil || pkts[0].Name != "event_392_select_ack" {
		t.Fatalf("Ev392 day4 select mission 3 failed: %+v err=%v", pkts, err)
	}
	upPkts := w.onInteractiveEventEquipUpgrade(day4)
	if len(upPkts) != 1 || upPkts[0].ID != protocol.NotiEv392OneDayPlan || upPkts[0].Payload[2] != 1 {
		t.Fatalf("Ev392 equip-upgrade hook should emit NOTI 1789 with progress=1, got %+v", upPkts)
	}
	if claim3, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 3), day4); err != nil || !hasPkt(claim3, "event_392_daily_ack") {
		t.Fatalf("Ev392 mission 3 claim after equip upgrade failed: %+v err=%v", claim3, err)
	}
}

func TestEv500LockedPaybackAndResonanceBuffs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev500.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "ev500-tester")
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
		Name:          "AnvilTester",
		Profession:    0,
		ConfigVersion: checksum,
		State:         initState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 0x1234
	bagRules := inventory.BagRules{
		Source:            checksum,
		EquipmentSlots:    [2]uint16{9, 64},
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}, "[waste]": {65, 120}},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	evPath := filepath.Join(dir, "events.json")
	pol := events.DefaultActive()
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

	// Seed Soul Stones (50060799).
	if _, err := w.grantActivityReward(ctx, "ev500_seed", "us100-test-v1", 0, ev500MaterialItem, 500, 0, w.activityDay(now), 0); err != nil {
		t.Fatalf("seed Soul Stones failed: %v", err)
	}

	// 1. Locked slot 1 must be refused when Unlocked == 0.
	lockedPkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 0, 0, 1), now)
	if err != nil || len(lockedPkts) == 0 || lockedPkts[0].Name != "event_500_slot_locked" {
		t.Fatalf("locked slot 1 reinforce must be refused with event_500_slot_locked, got %+v err=%v", lockedPkts, err)
	}

	// 2. Reinforce slot 0 to +1 (guaranteed 100% -> 319+1=320, 335).
	if _, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 0, 0, 0), now); err != nil {
		t.Fatalf("reinforce +1 failed: %v", err)
	}

	hasBuffAdd := func(pkts []outboundPacket, wantIDs ...uint32) bool {
		for _, p := range pkts {
			if p.ID != protocol.NotiVariousBuffAdd || len(p.Payload) < 1 {
				continue
			}
			got := map[uint32]bool{}
			cnt := int(p.Payload[0])
			for i := 0; i < cnt && 1+(i+1)*16 <= len(p.Payload); i++ {
				id := binary.LittleEndian.Uint32(p.Payload[1+i*16 : 5+i*16])
				got[id] = true
			}
			ok := true
			for _, wID := range wantIDs {
				if !got[wID] {
					ok = false
				}
			}
			if ok {
				return true
			}
		}
		return false
	}
	hasBuffRemove := func(pkts []outboundPacket, wantIDs ...uint32) bool {
		for _, p := range pkts {
			if p.ID != protocol.NotiVariousBuffRemove || len(p.Payload) < 1 {
				continue
			}
			got := map[uint32]bool{}
			cnt := int(p.Payload[0])
			for i := 0; i < cnt && 1+(i+1)*4 <= len(p.Payload); i++ {
				id := binary.LittleEndian.Uint32(p.Payload[1+i*4 : 5+i*4])
				got[id] = true
			}
			ok := true
			for _, wID := range wantIDs {
				if !got[wID] {
					ok = false
				}
			}
			if ok {
				return true
			}
		}
		return false
	}
	hasAura := func(pkts []outboundPacket, active byte) bool {
		for _, p := range pkts {
			if p.ID == protocol.NotiEv500AuraEffect && len(p.Payload) == 3 &&
				p.Payload[0] == active &&
				binary.LittleEndian.Uint16(p.Payload[1:3]) == role.WireID {
				return true
			}
		}
		return false
	}

	// 3. Resonance on +1 slot 0 emits NOTI 473 (320, 335) and NOTI 2253 (active=1).
	syncPkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 1, 0, 0), now)
	if err != nil {
		t.Fatalf("resonance failed: %v", err)
	}
	if !hasBuffAdd(syncPkts, 320, 335) || !hasAura(syncPkts, 1) {
		t.Fatalf("resonance expected NOTI 473(320,335) + NOTI 2253(active=1), got %+v", syncPkts)
	}

	// 4. Relog world-entry init re-emits NOTI 473 (320, 335) + NOTI 2253 (active=1).
	initPkts := w.interactiveEventInitPackets(pol, now)
	if !hasBuffAdd(initPkts, 320, 335) || !hasAura(initPkts, 1) {
		t.Fatalf("world init expected NOTI 473(320,335) + NOTI 2253(active=1), got %+v", initPkts)
	}

	// 5. Reinforce resonated slot 0 from +1 -> +2 removes (320,335) and adds (321,335).
	upPkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 0, 0, 0), now)
	if err != nil {
		t.Fatalf("reinforce +2 failed: %v", err)
	}
	if !hasBuffRemove(upPkts, 320, 335) || !hasBuffAdd(upPkts, 321, 335) || !hasAura(upPkts, 1) {
		t.Fatalf("upgrade while resonated expected NOTI 474(320,335) + NOTI 473(321,335) + NOTI 2253(active=1), got %+v", upPkts)
	}

	// 6. Extract resonated slot 0 emits NOTI 474(321,335), NOTI 2253(active=0), and sets NOTI 1870 active=0.
	extPkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 2, 1, 0), now)
	if err != nil {
		t.Fatalf("extract failed: %v", err)
	}
	var gotInactive1870 bool
	for _, p := range extPkts {
		if p.ID == protocol.NotiEv500SoulAnvil && len(p.Payload) >= 48 && p.Payload[44] == 0 {
			gotInactive1870 = true
		}
	}
	if !hasBuffRemove(extPkts, 321, 335) || !hasAura(extPkts, 0) || !gotInactive1870 {
		t.Fatalf("extract resonated slot expected NOTI 474(321,335) + NOTI 2253(active=0) + NOTI 1870(active=0), got %+v", extPkts)
	}

	// 7. Verify +12 -> +13 emits NOTI 1871 upgrade notice and grants 300 Soul Stones on failure.
	if st := w.loadEventUIState(now); true {
		st.Ev500Slots[0].Extracted = 0
		st.Ev500Slots[0].Upgrade = 12
		if err := w.saveEventUIState(st); err != nil {
			t.Fatal(err)
		}
	}
	countStones := func() uint32 {
		bag, rerr := inventory.ReadBag(w.role.State)
		if rerr != nil {
			t.Fatal(rerr)
		}
		var total uint32
		for _, it := range bag.Items {
			if it.Template == ev500MaterialItem {
				total += it.Amount
			}
		}
		return total
	}
	stonesBefore := countStones()
	p13, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(500, 0, 0, 0), now)
	if err != nil {
		t.Fatalf("reinforce +13 failed: %v", err)
	}
	var gotNotice1871, gotForgeSuccess bool
	for _, p := range p13 {
		if p.ID == protocol.CmdEventQuery && len(p.Payload) == 45 && binary.LittleEndian.Uint32(p.Payload[9:13]) == 1 {
			gotForgeSuccess = true
		}
		if p.ID == protocol.NotiEv500UpgradeNotice && len(p.Payload) == 5 &&
			binary.LittleEndian.Uint16(p.Payload[1:3]) == role.WireID {
			lv := binary.LittleEndian.Uint16(p.Payload[3:5])
			if (p.Payload[0] == 1 && lv == 13) || (p.Payload[0] == 0 && lv == 12) {
				gotNotice1871 = true
			}
		}
	}
	if !gotNotice1871 {
		t.Fatalf("+13 attempt must emit NOTI 1871 with level=13 on success or level=12 on failure, got %+v", p13)
	}
	stonesAfter := countStones()
	if gotForgeSuccess {
		if stonesAfter != stonesBefore-ev500UpgradeSteps[13].Cost {
			t.Fatalf("+13 success stones mismatch: before=%d after=%d cost=%d", stonesBefore, stonesAfter, ev500UpgradeSteps[13].Cost)
		}
	} else {
		if stonesAfter != stonesBefore-ev500UpgradeSteps[13].Cost+ev500UpgradeSteps[13].Payback {
			t.Fatalf("+13 failure payback stones mismatch: before=%d after=%d cost=%d payback=%d",
				stonesBefore, stonesAfter, ev500UpgradeSteps[13].Cost, ev500UpgradeSteps[13].Payback)
		}
	}
}

func TestEv392DailyClaimWithClientDayIdxPayload(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev392_dayidx.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "ev392-dayidx-tester")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	initState, err := inventory.SaveBag(json.RawMessage(`{"level":48,"experience":0}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Ev392Client",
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
		Slots:             map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}, "[waste]": {65, 120}, "[booster]": {65, 120}},
		MissingStackLimit: 1000,
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum

	evPath := filepath.Join(dir, "events.json")
	pol := events.DefaultActive()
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

	countTpl := func(tpl uint32) uint32 {
		bag, rerr := inventory.ReadBag(w.role.State)
		if rerr != nil {
			t.Fatal(rerr)
		}
		var n uint32
		for _, it := range bag.Items {
			if it.Template == tpl {
				n += it.Amount
			}
		}
		return n
	}
	findNoti1789 := func(pkts []outboundPacket) ([]byte, bool) {
		for _, p := range pkts {
			if p.ID == protocol.NotiEv392OneDayPlan && len(p.Payload) == 14 {
				return p.Payload, true
			}
		}
		return nil, false
	}
	hasPkt := func(pkts []outboundPacket, name string) bool {
		for _, p := range pkts {
			if p.Name == name {
				return true
			}
		}
		return false
	}

	day1 := time.Date(2026, 12, 10, 14, 0, 0, 0, time.Local)
	_ = w.interactiveEventInitPackets(pol, day1)

	// Claiming before any mission is selected must return event_392_daily_not_ready.
	if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 1), day1); err != nil || len(pkts) == 0 || pkts[0].Name != "event_392_daily_not_ready" {
		t.Fatalf("claim before selection must return event_392_daily_not_ready, got %+v err=%v", pkts, err)
	}

	// 1. Select Mission 2, clear 4 optimal dungeons, and claim with real DFO.exe payload [392, 1, 1] (dayIdx=1).
	if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 2), day1); err != nil || len(pkts) == 0 || pkts[0].Name != "event_392_select_ack" {
		t.Fatalf("select mission 2 failed: %+v err=%v", pkts, err)
	}
	for i := 0; i < 4; i++ {
		w.onInteractiveEventClear(day1)
	}
	// Mismatched / out-of-range arg(1) must be refused while sel==2.
	for _, badArg := range []uint32{0, 3, 5} {
		if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, badArg), day1); err != nil || len(pkts) == 0 || pkts[0].Name != "event_392_refused" {
			t.Fatalf("expected event_392_refused for invalid arg(1)=%d while sel=2, got %+v err=%v", badArg, pkts, err)
		}
	}
	claim2, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 1), day1)
	if err != nil || !hasPkt(claim2, "event_392_daily_ack") {
		t.Fatalf("mission 2 claim via DFO.exe dayIdx=1 payload failed: %+v err=%v", claim2, err)
	}
	noti2, ok := findNoti1789(claim2)
	if !ok || noti2[1] != 2 || noti2[3] != 1 || noti2[6] != 0 || noti2[8] != 1 {
		t.Fatalf("expected NOTI 1789 selected=2 dailyClaimed=1 step[0]=0 step[1]=1, got %v (ok=%v)", noti2, ok)
	}
	if countTpl(50031683) != 1 || countTpl(50031682) != 0 {
		t.Fatalf("expected Mission 2 reward 50031683=1 and Mission 1 reward 50031682=0, got 50031683=%d 50031682=%d", countTpl(50031683), countTpl(50031682))
	}
	// Duplicate claim on the same day must be refused.
	if dup, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 1), day1); err != nil || len(dup) == 0 || dup[0].Name != "event_392_daily_not_ready" {
		t.Fatalf("duplicate daily claim must be refused, got %+v err=%v", dup, err)
	}

	// 2. Mission 3 (equip option growth) with client dayIdx=1 payload grants 50031684 and increments step[2].completed.
	day2 := day1.Add(24 * time.Hour)
	if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 3), day2); err != nil || pkts[0].Name != "event_392_select_ack" {
		t.Fatalf("select mission 3 failed: %+v err=%v", pkts, err)
	}
	if up := w.onInteractiveEventEquipUpgrade(day2); len(up) != 1 || up[0].Payload[2] != 1 {
		t.Fatalf("expected equip upgrade hook progress=1, got %+v", up)
	}
	claim3, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 1), day2)
	if err != nil || !hasPkt(claim3, "event_392_daily_ack") {
		t.Fatalf("mission 3 claim via dayIdx=1 failed: %+v err=%v", claim3, err)
	}
	noti3, ok := findNoti1789(claim3)
	if !ok || noti3[1] != 3 || noti3[3] != 1 || noti3[10] != 1 {
		t.Fatalf("expected NOTI 1789 selected=3 dailyClaimed=1 step[2]=1, got %v (ok=%v)", noti3, ok)
	}
	if countTpl(50031684) != 1 {
		t.Fatalf("expected Mission 3 reward 50031684=1, got %d", countTpl(50031684))
	}

	// 3. Mission 4 (limited mission) with client dayIdx=1 payload grants 50031685 and increments step[3].completed.
	day3 := day2.Add(24 * time.Hour)
	if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 4), day3); err != nil || pkts[0].Name != "event_392_select_ack" {
		t.Fatalf("select mission 4 failed: %+v err=%v", pkts, err)
	}
	if q := w.onInteractiveEventQuestFinish(day3); len(q) != 1 || q[0].Payload[2] != 1 {
		t.Fatalf("expected quest finish hook progress=1, got %+v", q)
	}
	claim4, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 1), day3)
	if err != nil || !hasPkt(claim4, "event_392_daily_ack") {
		t.Fatalf("mission 4 claim via dayIdx=1 failed: %+v err=%v", claim4, err)
	}
	noti4, ok := findNoti1789(claim4)
	if !ok || noti4[1] != 4 || noti4[3] != 1 || noti4[12] != 1 {
		t.Fatalf("expected NOTI 1789 selected=4 dailyClaimed=1 step[3]=1, got %v (ok=%v)", noti4, ok)
	}
	if countTpl(50031685) != 1 {
		t.Fatalf("expected Mission 4 reward 50031685=1, got %d", countTpl(50031685))
	}

	// 4. Completing 3 additional days of Mission 2 via client dayIdx=1 (4 total) unlocks repeatable step bonus [392, 4, 1].
	curDay := day3
	for d := 2; d <= 4; d++ {
		curDay = curDay.Add(24 * time.Hour)
		if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(392, 1, 2), curDay); err != nil || pkts[0].Name != "event_392_select_ack" {
			t.Fatalf("day %d select mission 2 failed: %+v err=%v", d, pkts, err)
		}
		for i := 0; i < 4; i++ {
			w.onInteractiveEventClear(curDay)
		}
		if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 1, 1), curDay); err != nil || !hasPkt(pkts, "event_392_daily_ack") {
			t.Fatalf("day %d mission 2 claim via dayIdx=1 failed: %+v err=%v", d, pkts, err)
		}
	}
	step2Claim, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(392, 4, 1), curDay)
	if err != nil || !hasPkt(step2Claim, "event_392_step_ack") {
		t.Fatalf("step bonus claim [392, 4, 1] after 4 Mission 2 clears failed: %+v err=%v", step2Claim, err)
	}
	notiStep, ok := findNoti1789(step2Claim)
	if !ok || notiStep[8] != 4 || notiStep[9] != 1 {
		t.Fatalf("expected NOTI 1789 step[1] completed=4 claimed=1, got %v (ok=%v)", notiStep, ok)
	}
	if countTpl(50031687) != 1 {
		t.Fatalf("expected Mission 2 cumulative step reward 50031687=1, got %d", countTpl(50031687))
	}
}

func TestEv602CubeLabCompleteLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "ev602.db")})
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
	acctID, err := store.DevelopmentAccount(ctx, "ev602-tester")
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
		Name:          "CubeLabTester",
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
	evPath := filepath.Join(dir, "events.json")
	pol := events.DefaultActive()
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

	find1949 := func(pkts []outboundPacket) []byte {
		t.Helper()
		for _, p := range pkts {
			if p.ID == protocol.NotiEv602RiaCubeLab && len(p.Payload) == 52 {
				return p.Payload
			}
		}
		t.Fatalf("missing 52-byte NOTI 1949 in %+v", pkts)
		return nil
	}
	containsPicked := func(p []byte, idx byte) bool {
		cnt := int(p[0x03])
		for i := 0; i < cnt && 0x04+i < 0x18; i++ {
			if p[0x04+i] == idx {
				return true
			}
		}
		return false
	}
	countBagTpl := func(tmpl uint32) uint32 {
		bag, err := inventory.ReadBag(w.role.State)
		if err != nil {
			t.Fatal(err)
		}
		var n uint32
		for _, it := range bag.Items {
			if it.Template == tmpl {
				n += it.Amount
			}
		}
		return n
	}

	// 1. NOTI 108 calendar entry for Event 602 must have empty Title so calendar.xui preserves native title.
	evBytes, err := buildActiveEventsPayload(pol, time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local))
	if err != nil {
		t.Fatal(err)
	}
	rd := func(off int) (string, int) {
		n := int(binary.LittleEndian.Uint32(evBytes[off : off+4]))
		return string(evBytes[off+4 : off+4+n]), off + 4 + n
	}
	found602 := false
	cnt := int(binary.LittleEndian.Uint16(evBytes[0:2]))
	off := 2
	for i := 0; i < cnt; i++ {
		evID := binary.LittleEndian.Uint16(evBytes[off : off+2])
		off += 2
		hasDetail := evBytes[off]
		off++
		if hasDetail == 0 {
			continue
		}
		off += 2 // eventType + colorType
		title, next := rd(off)
		off = next
		_, off = rd(off) // subtitle
		_, off = rd(off) // descURL
		off += 8         // start + end
		_, off = rd(off) // link
		_, off = rd(off) // notice
		off++            // showOnCalendar
		if evID == eventIDDropGoldBoost {
			found602 = true
			if title != "" {
				t.Fatalf("expected Event 602 NOTI 108 Title to be empty, got %q", title)
			}
		}
	}
	if !found602 {
		t.Fatalf("expected Event 602 in active event entries")
	}

	// 2. Designated dungeon (100000151) charges energy to 100% in a single clear.
	wk1 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	w.activeDungeon = &dungeon.Session{Definition: catalog.DungeonDefinition{ID: 100000151, BasisLevel: 50}}
	clearPkts := w.onInteractiveEventClear(wk1)
	p := find1949(clearPkts)
	if got := binary.LittleEndian.Uint32(p[0x2c:0x30]); got != 100 {
		t.Fatalf("expected designated dungeon clear to charge 100 energy, got %d", got)
	}
	if p[0x00] != 0 || p[0x01] != 0 || p[0x02] != 0xff || binary.LittleEndian.Uint32(p[0x1c:0x20]) != 0 {
		t.Fatalf("unexpected initial Ev602 wire state: day=%d pending=%d saved=0x%02x mask=0x%x",
			p[0x00], p[0x01], p[0x02], binary.LittleEndian.Uint32(p[0x1c:0x20]))
	}

	// 3. Search #1 -> pending=1, cur>=0 -> Save -> pending=0, cur=-1, savedIdx in PickedIndices.
	s1 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 1), wk1))
	cur1 := int32(binary.LittleEndian.Uint32(s1[0x30:0x34]))
	if s1[0x01] != 1 || cur1 < 0 || int(cur1) >= len(ev602CubePool) {
		t.Fatalf("Search #1 expected pending=1 and valid cur, got pending=%d cur=%d", s1[0x01], cur1)
	}
	if got := binary.LittleEndian.Uint32(s1[0x20:0x24]); got != 1 {
		t.Fatalf("Search #1 expected DailySearches=1, got %d", got)
	}
	save1 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 2, 1), wk1))
	if save1[0x01] != 0 || int32(binary.LittleEndian.Uint32(save1[0x30:0x34])) != -1 || int(save1[0x02]) != int(cur1) {
		t.Fatalf("Save #1 bad state: pending=%d saved=%d cur=%d (want saved=%d)",
			save1[0x01], save1[0x02], int32(binary.LittleEndian.Uint32(save1[0x30:0x34])), cur1)
	}
	if !containsPicked(save1, save1[0x02]) {
		t.Fatalf("Save #1 savedIdx=%d missing from PickedIndices", save1[0x02])
	}

	// 4. Search #2 -> Discard -> preserves saved #1.
	s2 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 1), wk1))
	if s2[0x01] != 1 || int(s2[0x02]) != int(cur1) {
		t.Fatalf("Search #2 expected pending=1 and saved=%d, got pending=%d saved=%d", cur1, s2[0x01], s2[0x02])
	}
	disc2 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 2, 0), wk1))
	if disc2[0x01] != 0 || int32(binary.LittleEndian.Uint32(disc2[0x30:0x34])) != -1 || int(disc2[0x02]) != int(cur1) {
		t.Fatalf("Discard #2 must preserve saved=%d, got pending=%d saved=%d", cur1, disc2[0x01], disc2[0x02])
	}

	// 5. Search #3 -> Save -> overwrites saved slot; Search #4 refused.
	s3 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 1), wk1))
	cur3 := int32(binary.LittleEndian.Uint32(s3[0x30:0x34]))
	save3 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 2, 1), wk1))
	if save3[0x01] != 0 || int(save3[0x02]) != int(cur3) || !containsPicked(save3, save3[0x02]) {
		t.Fatalf("Save #3 must overwrite saved to %d and keep it in PickedIndices, got saved=%d", cur3, save3[0x02])
	}
	s4Ref := mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 1), wk1)
	if s4Ref[0].Name != "event_602_search_not_ready" {
		t.Fatalf("Search #4 must be refused, got %+v", s4Ref)
	}
	// Save without pending item must also be refused.
	saveRef := mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 2, 1), wk1)
	if saveRef[0].Name != "event_602_save_not_ready" {
		t.Fatalf("Save without pending item must be refused, got %+v", saveRef)
	}

	// 6. Week 1 Transfer -> DayIndex=0, TransferredMask=0x1, grants saved cube.
	t1Pkts := mustHandleEvent(t, w, ctx, protocol.CmdEventAction, makeEventCMD(602, 1), wk1)
	t1 := find1949(t1Pkts)
	if t1[0x00] != 0 || binary.LittleEndian.Uint32(t1[0x1c:0x20]) != 0x1 || t1[0x02] != 0xff || t1[0x01] != 0 {
		t.Fatalf("Week 1 transfer bad state: day=%d mask=0x%x saved=0x%02x pending=%d",
			t1[0x00], binary.LittleEndian.Uint32(t1[0x1c:0x20]), t1[0x02], t1[0x01])
	}
	if countBagTpl(ev602CubePool[cur3].Item) < 1 {
		t.Fatalf("expected Week 1 transferred item %d in bag", ev602CubePool[cur3].Item)
	}
	// Post-transfer Search/Save/Transfer must all be refused.
	if r := mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 1), wk1); r[0].Name != "event_602_search_not_ready" {
		t.Fatalf("post-transfer Search must be refused, got %+v", r)
	}
	if r := mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 2, 1), wk1); r[0].Name != "event_602_save_not_ready" {
		t.Fatalf("post-transfer Save must be refused, got %+v", r)
	}
	if r := mustHandleEvent(t, w, ctx, protocol.CmdEventAction, makeEventCMD(602, 1), wk1); r[0].Name != "event_602_transfer_not_ready" {
		t.Fatalf("post-transfer Transfer must be refused, got %+v", r)
	}

	// 7. Milestone 0 grants 50081619 x 1 (MilestoneMask=0x1); Milestone 1 refused.
	m0 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventAction, makeEventCMD(602, 2, 0), wk1))
	if got := binary.LittleEndian.Uint32(m0[0x24:0x28]); got != 0x1 {
		t.Fatalf("expected MilestoneMask=0x1 after milestone 0, got 0x%x", got)
	}
	if got := countBagTpl(50081619); got != 1 {
		t.Fatalf("expected 50081619 count=1 after milestone 0, got %d", got)
	}
	if r := mustHandleEvent(t, w, ctx, protocol.CmdEventAction, makeEventCMD(602, 2, 1), wk1); r[0].Name != "event_602_milestone_not_ready" {
		t.Fatalf("milestone 1 after 1 contribution must be refused, got %+v", r)
	}

	// 8. +7 days weekly reset -> DayIndex=7, TransferredMask=0x1, Energy=0, Searches=0.
	wk2 := wk1.Add(7 * 24 * time.Hour)
	q2 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 3), wk2))
	if q2[0x00] != 7 || binary.LittleEndian.Uint32(q2[0x1c:0x20]) != 0x1 ||
		binary.LittleEndian.Uint32(q2[0x2c:0x30]) != 0 || binary.LittleEndian.Uint32(q2[0x20:0x24]) != 0 {
		t.Fatalf("Week 2 reset bad state: day=%d mask=0x%x energy=%d searches=%d",
			q2[0x00], binary.LittleEndian.Uint32(q2[0x1c:0x20]),
			binary.LittleEndian.Uint32(q2[0x2c:0x30]), binary.LittleEndian.Uint32(q2[0x20:0x24]))
	}

	// 9. Week 2 charge -> search -> save -> transfer -> DayIndex=7, TransferredMask=0x3.
	w.onInteractiveEventClear(wk2)
	sW2 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 1), wk2))
	curW2 := int32(binary.LittleEndian.Uint32(sW2[0x30:0x34]))
	if curW2 < 0 || int(curW2) >= len(ev602CubePool) {
		t.Fatalf("Week 2 search returned invalid index %d", curW2)
	}
	mustHandleEvent(t, w, ctx, protocol.CmdEventQuery, makeEventCMD(602, 2, 1), wk2)
	t2 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventAction, makeEventCMD(602, 1), wk2))
	if t2[0x00] != 7 || binary.LittleEndian.Uint32(t2[0x1c:0x20]) != 0x3 {
		t.Fatalf("Week 2 transfer bad state: day=%d mask=0x%x", t2[0x00], binary.LittleEndian.Uint32(t2[0x1c:0x20]))
	}

	// 10. Milestone 1 grants 2nd 50081619 (MilestoneMask=0x3); Milestone 2 refused (only 2 PVF milestones).
	m1 := find1949(mustHandleEvent(t, w, ctx, protocol.CmdEventAction, makeEventCMD(602, 2, 1), wk2))
	if got := binary.LittleEndian.Uint32(m1[0x24:0x28]); got != 0x3 {
		t.Fatalf("expected MilestoneMask=0x3 after milestone 1, got 0x%x", got)
	}
	if got := countBagTpl(50081619); got != 2 {
		t.Fatalf("expected 50081619 count=2 after milestone 1, got %d", got)
	}
	if r := mustHandleEvent(t, w, ctx, protocol.CmdEventAction, makeEventCMD(602, 2, 2), wk2); r[0].Name != "event_602_milestone_not_ready" {
		t.Fatalf("milestone 2 must be refused (only 2 PVF milestones), got %+v", r)
	}
}

func mustHandleEvent(t *testing.T, w *worldSession, ctx context.Context, cmdID uint16, payload []byte, now time.Time) []outboundPacket {
	t.Helper()
	pkts, err := w.handleEventCommand(ctx, cmdID, payload, now)
	if err != nil {
		t.Fatalf("handleEventCommand(0x%x) failed: %v", cmdID, err)
	}
	return pkts
}
