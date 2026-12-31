package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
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

func TestSummerAttendanceNativeFlow(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "isolated.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "summer-attendance")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	init, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	seasonClock := time.FixedZone("candidate season", 8*60*60)
	seasonStart := time.Date(2026, 12, 3, 6, 0, 0, 0, seasonClock) // Thursday 06:00 in the chosen offset.
	end := seasonStart.AddDate(0, 0, 56)
	pol := events.Neutral()
	pol.SummerAttendance = events.SummerAttendancePolicy{
		Enabled: true, StartsAt: seasonStart.Format(time.RFC3339), EndsAt: end.Format(time.RFC3339),
	}
	evPath := filepath.Join(dir, "events.json")
	raw, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(evPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{}
	lootCat.Source.Checksum = checksum
	spawn := func(name string) *worldSession {
		role, err := store.CreateCharacter(ctx, storage.Character{
			AccountID: account, Name: name, ConfigVersion: checksum, State: init,
		}, 20)
		if err != nil {
			t.Fatal(err)
		}
		role.WireID = uint16(role.ID)
		return &worldSession{
			account: account, role: role, eventsPath: evPath,
			characters: &character.Service{Store: store},
			loot: &loot.Service{
				Store: store, Catalog: lootCat,
				BagRules: inventory.BagRules{
					Source: checksum, MissingStackLimit: 1000,
					Slots:       map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
					SlotAliases: map[string]string{"[booster]": "[throw]", "[etc]": "[throw]"},
				},
			},
		}
	}
	w, alt := spawn("SummerA"), spawn("SummerB")

	// NOTI 108 is scheduled, not a rolling 14-day placeholder.
	for _, c := range []struct {
		now    time.Time
		active bool
	}{{seasonStart.Add(-time.Second), false}, {seasonStart, true}, {end, false}} {
		body, err := buildActiveEventsPayload(pol, c.now)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(body, []byte("Summer Attendance")) != c.active {
			t.Fatalf("calendar active=%v at %v", c.active, c.now)
		}
	}
	initial := w.interactiveEventInitPackets(pol, seasonStart)
	if p := initial[len(initial)-1]; p.ID != 2130 || len(p.Payload) != 16 || !bytes.Equal(p.Payload, make([]byte, 16)) {
		t.Fatalf("initial native status: %+v", p)
	}
	rq := makeEventCMD(uint32(protocol.EventIDSummerAttendance), 1)
	claim := func(ws *worldSession, p []byte, now time.Time) (bool, []outboundPacket) {
		pkts, e := ws.handleEventCommand(ctx, protocol.CmdEventAction, p, now)
		if e != nil || len(pkts) == 0 || pkts[0].ID != protocol.CmdEventAction {
			t.Fatalf("claim packets=%+v err=%v", pkts, e)
		}
		return pkts[0].Payload[0] == 1, pkts
	}
	if ok, _ := claim(w, rq, seasonStart); ok {
		t.Fatal("early claim succeeded")
	}
	if ok, _ := claim(w, append(append([]byte(nil), rq...), 0x88), seasonStart); ok {
		t.Fatal("malformed claim succeeded")
	}
	if ok, _ := claim(w, makeEventCMD(612, 2, 0), seasonStart); ok {
		t.Fatal("locked milestone succeeded")
	}

	// Same settled run can be replayed, but its 60 seconds are credited once.
	for i := 0; i < 2; i++ {
		st, _, _, _, err := w.updateSummerAttendance(ctx, pol, seasonStart, "settled-run", nil)
		if err != nil || st.ProperClears != 1 {
			t.Fatalf("clear idempotence: %+v %v", st, err)
		}
	}
	alt.syncSummerAttendance(pol, seasonStart, true)
	for minute := 1; minute <= 29; minute++ {
		now := seasonStart.Add(time.Duration(minute) * time.Minute)
		w.syncSummerAttendance(pol, now, false)
		alt.syncSummerAttendance(pol, now, false)
	}
	readyAt := seasonStart.Add(29 * time.Minute)
	st, err := store.SummerAttendance(account, seasonStart)
	if err != nil || st.OnlineSeconds != 1740 || st.ProperClears != 1 || st.EligibleSeconds() != 1800 {
		t.Fatalf("account tick failed: %+v %v", st, err)
	}

	// An inventory failure rolls back the claim marker and all activity writes.
	_, _, _, err = store.UpdateSummerAttendance(ctx, account, w.role.ID, checksum, events.SummerSeasonKey(seasonStart), events.SummerAttendanceDay(seasonStart, readyAt), "",
		func(s *events.SummerAttendanceState, _ bool) (uint32, bool) { return s.ClaimDaily(), false },
		func(storage.Character, uint32) (json.RawMessage, error) { return nil, errors.New("full bag") })
	st, _ = store.SummerAttendance(account, seasonStart)
	if err == nil || st.ClaimedToday || st.TotalDays != 0 {
		t.Fatalf("failed award consumed progress: %+v %v", st, err)
	}
	// The actual wire route must also refuse if it cannot construct the
	// grant with the active catalog, without spending the ready claim.
	rev := store.Database().Revision()
	w.loot.Catalog.Source.Checksum = "inconsistent candidate"
	ok, packets := claim(w, rq, readyAt)
	w.loot.Catalog.Source.Checksum = checksum
	if ok || len(packets) != 1 || store.Database().Revision() != rev {
		t.Fatal("source mismatch consumed progress or sent a partial claim")
	}

	// One of two account characters can claim; both must see the same state.
	var wg sync.WaitGroup
	success := make(chan bool, 2)
	for _, ws := range []*worldSession{w, alt} {
		wg.Add(1)
		go func(ws *worldSession) {
			defer wg.Done()
			pkts, e := ws.handleEventCommand(ctx, protocol.CmdEventAction, rq, readyAt)
			if e != nil || len(pkts) < 2 {
				t.Errorf("concurrent claim failed: %+v %v", pkts, e)
				success <- false
				return
			}
			if pkts[1].ID != 2130 || pkts[1].Payload[8] != 1 || pkts[1].Payload[9] != 1 || pkts[1].Payload[10] != 1 {
				t.Errorf("unexpected post-claim native state: %+v", pkts[1])
			}
			accepted := pkts[0].Payload[0] == 1
			if accepted {
				if len(pkts) != 3 || pkts[2].Kind != 0 || pkts[2].ID != 14 {
					t.Errorf("success missing the pre-encoded inventory delta: %+v", pkts)
				} else if p := pkts[2].Payload; len(p) != 3+0xb1 || p[0] != 0 ||
					binary.LittleEndian.Uint16(p[1:]) != 1 || binary.LittleEndian.Uint32(p[5:]) != events.SummerDailyBox ||
					binary.LittleEndian.Uint32(p[9:]) != 1 {
					t.Errorf("unexpected summer reward inventory delta: %x", p)
				}
			} else if len(pkts) != 2 {
				t.Errorf("failed claim sent inventory side effects: %+v", pkts)
			}
			success <- accepted
		}(ws)
	}
	wg.Wait()
	if a, b := <-success, <-success; a == b {
		t.Fatal("concurrent claim must succeed exactly once")
	}
	count := func(ws *worldSession, tpl uint32) uint32 {
		role, e := store.LiveCharacter(account, ws.role.ID)
		if e != nil {
			t.Fatal(e)
		}
		bag, e := inventory.ReadBag(role.State)
		if e != nil {
			t.Fatal(e)
		}
		var n uint32
		for _, it := range bag.Items {
			if it.Template == tpl {
				n += it.Amount
			}
		}
		return n
	}
	if n := count(w, events.SummerDailyBox) + count(alt, events.SummerDailyBox); n != 1 {
		t.Fatalf("expected precisely one persisted daily reward, got %d", n)
	}

	// Four checks in the week; Thursday 06:00 resets weekly but not cumulative.
	readyDay := func(day int) time.Time {
		now := seasonStart.AddDate(0, 0, day)
		w.syncSummerAttendance(pol, now, true)
		startOfDay, err := store.SummerAttendance(account, seasonStart)
		if err != nil || startOfDay.OnlineSeconds != 0 {
			t.Fatalf("offline time incorrectly credited: %+v %v", startOfDay, err)
		}
		for m := 1; m <= 30; m++ {
			w.syncSummerAttendance(pol, now.Add(time.Duration(m)*time.Minute), false)
		}
		return now.Add(30 * time.Minute)
	}
	for d := 1; d <= 3; d++ {
		if ok, _ := claim(w, rq, readyDay(d)); !ok {
			t.Fatalf("eligible day %d refused", d)
		}
	}
	if ok, pkts := claim(w, makeEventCMD(612, 2, 0), seasonStart.Add(73*time.Hour)); !ok || binary.LittleEndian.Uint32(pkts[1].Payload[12:16]) != 1 {
		t.Fatalf("fourth-day milestone was not persisted: %+v", pkts)
	}
	if ok, _ := claim(alt, makeEventCMD(612, 2, 0), seasonStart.Add(73*time.Hour)); ok || count(w, 10323961) != 1 {
		t.Fatal("milestone was not exactly-once across characters")
	}
	if ok, _ := claim(w, rq, readyDay(4)); ok {
		t.Fatal("weekly cap was bypassed")
	}
	nextReset := seasonStart.AddDate(0, 0, 7)
	// Drive the same instant in UTC to prove the configured offset, not the
	// caller's clock/host or the gateway's normal daily reset, defines the boundary.
	w.syncSummerAttendance(pol, nextReset.Add(-time.Second).UTC(), false)
	beforeReset, err := store.SummerAttendance(account, seasonStart)
	if err != nil || beforeReset.Day != "2026-12-09" || beforeReset.WeeklyDays != 4 {
		t.Fatalf("reset early or used incorrect clock: %+v %v", beforeReset, err)
	}
	if p := w.syncSummerAttendance(pol, nextReset.UTC(), false); len(p) != 1 || p[0].ID != 2130 ||
		p[0].Payload[9] != 0 || p[0].Payload[10] != 4 {
		t.Fatalf("at reset the native state must zero only the weekly count: %+v", p)
	}
	afterReset, err := store.SummerAttendance(account, seasonStart)
	if err != nil || afterReset.Day != "2026-12-10" || afterReset.Week != "week-2026-12-10" ||
		afterReset.OnlineSeconds != 0 || afterReset.WeeklyDays != 0 || afterReset.TotalDays != 4 || afterReset.Milestones != 1 {
		t.Fatalf("invalid post-reset state: %+v %v", afterReset, err)
	}
	if ok, pkts := claim(w, rq, readyDay(7)); !ok || pkts[1].Payload[9] != 1 || pkts[1].Payload[10] != 5 {
		t.Fatal("weekly rollover lost or rejected progress")
	}
	st, err = store.SummerAttendance(account, seasonStart)
	if err != nil || st.Day != events.SummerAttendanceDay(seasonStart, nextReset) {
		t.Fatal("new week was not stored")
	}
	rev = store.Database().Revision()
	if ok, pkts := claim(alt, rq, readyAt); ok || len(pkts) != 1 || store.Database().Revision() != rev {
		t.Fatal("old connection rolled the shared account backwards")
	}
	afterOld, err := store.SummerAttendance(account, seasonStart)
	if err != nil || afterOld != st {
		t.Fatal("old request erased the new day/week or its reward marker")
	}
	if ok, _ := claim(w, rq, end); ok {
		t.Fatal("claim after season end succeeded")
	}

	t.Run("isolated native mailbox attachment", func(t *testing.T) {
		w.summerMailboxCandidate, alt.summerMailboxCandidate = true, true
		for day := 8; day <= 10; day++ {
			if ok, packets := claim(w, rq, readyDay(day)); !ok || len(packets) != 2 || packets[1].ID != 2130 {
				t.Fatalf("summer day %d didn't queue without adding to the bag: %+v", day, packets)
			}
		}
		now := seasonStart.AddDate(0, 0, 10).Add(30 * time.Minute)
		m := makeEventCMD(612, 2, 1)
		if ok, packets := claim(w, m, now); !ok || len(packets) != 2 || packets[1].Payload[12] != 3 {
			t.Fatalf("second milestone didn't queue: %+v", packets)
		}
		if ok, _ := claim(alt, m, now); ok {
			t.Fatal("peer reissued the account milestone")
		}
		scope := w.summerMailScope(seasonStart, end)
		rows, err := store.ListSummerAttendanceMail(ctx, scope, now)
		beforeDaily, beforeMilestone := count(w, events.SummerDailyBox), count(w, 10323961)
		rowCount := map[uint32]int{}
		for _, row := range rows {
			if row.Title != "event_612_1_mail_title" || row.Body != "event_612_1_mail_msg" {
				t.Fatalf("unexpected EVT mail keys: %+v", row)
			}
			rowCount[row.Template]++
		}
		if err != nil || len(rows) != 4 || rowCount[events.SummerDailyBox] != 3 || rowCount[10323961] != 1 {
			t.Fatalf("wrong owner attachment state: %+v %v", rows, err)
		}
		open, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, now)
		if err != nil || len(open) != 2 || open[0].ID != protocol.NotiMailboxList || open[0].Payload[0] != 4 || open[1].ID != protocol.CmdMailboxOpen {
			t.Fatalf("no native mailbox list/ack: %+v %v", open, err)
		}
		peer, err := alt.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, now)
		if err != nil || len(peer) != 2 || peer[0].Payload[0] != 0 {
			t.Fatalf("mail leaked to same-account peer: %+v %v", peer, err)
		}
		ids := make([]uint64, len(rows))
		body := binary.LittleEndian.AppendUint32(nil, uint32(len(rows)))
		for i, v := range rows {
			ids[i] = v.ID
			body = binary.LittleEndian.AppendUint64(body, v.ID)
		}
		body = append(body, 0, 0)
		if _, err := alt.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, body, now); err == nil {
			t.Fatal("peer collected foreign summer mail")
		}
		rules := w.loot.BagRules
		w.loot.BagRules = inventory.BagRules{Source: checksum}
		if _, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, body, now); err == nil {
			t.Fatal("missing slots should reject the whole batch")
		}
		w.loot.BagRules = rules
		rev := store.Database().Revision()
		genFailure := errors.New("simulated inventory delta encoding error")
		if _, _, err := store.CollectSummerAttendanceMail(ctx, scope, now, ids, func(role storage.Character, tpl uint32) (json.RawMessage, error) {
			state, _, e := w.prepareSummerReward(role, tpl)
			return state, e
		}, func(storage.Character) error { return genFailure }); !errors.Is(err, genFailure) || store.Database().Revision() != rev {
			t.Fatalf("batch not rolled back after preparation error: %v", err)
		}
		if left, err := store.ListSummerAttendanceMail(ctx, scope, now); err != nil || len(left) != 4 || count(w, events.SummerDailyBox) != beforeDaily || count(w, 10323961) != beforeMilestone {
			t.Fatalf("uncommitted grants or receipt after rollback: %+v %v", left, err)
		}
		// The r63 client scripts have no stale STK expiry tags. A reward
		// earned before closing doesn't vanish at the event cutoff.
		if pkts, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, end); err != nil || len(pkts) != 2 || pkts[0].Payload[0] != 4 {
			t.Fatalf("closing the earning window dropped existing mail: %+v %v", pkts, err)
		}
		for i := 0; i < 2; i++ {
			got, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, body, end)
			if err != nil || len(got) != 2 || got[0].ID != 14 || got[1].ID != protocol.CmdMailboxAttachments ||
				count(w, events.SummerDailyBox) != beforeDaily+3 || count(w, 10323961) != beforeMilestone+1 {
				t.Fatalf("incorrect mailbox collection/replay: %+v %v", got, err)
			}
		}
		open, err = w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, end)
		if err != nil || len(open) != 2 || open[0].Payload[0] != 0 {
			t.Fatalf("collection didn't remove pending attachment: %+v %v", open, err)
		}
		if _, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, seasonStart.Add(-time.Second)); err == nil {
			t.Fatal("event preview opened the inbox before the selected season")
		}
	})
}

func TestSummerAttendanceContinuousSessionWithoutGMPolls(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "isolated.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "summer-continuous")
	if err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	init, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	seasonClock := time.FixedZone("continuous season", 8*60*60)
	seasonStart := time.Date(2026, 12, 17, 6, 0, 0, 0, seasonClock)
	end := seasonStart.AddDate(0, 0, 56)
	pol := events.Neutral()
	pol.SummerAttendance = events.SummerAttendancePolicy{
		Enabled: true, StartsAt: seasonStart.Format(time.RFC3339), EndsAt: end.Format(time.RFC3339),
	}
	evPath := filepath.Join(dir, "events.json")
	raw, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(evPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	lootCat := catalog.LootCatalog{}
	lootCat.Source.Checksum = checksum
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID: account, Name: "SummerNoGM", ConfigVersion: checksum, State: init,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = uint16(role.ID)
	w := &worldSession{
		account: account, role: role, eventsPath: evPath,
		characters: &character.Service{Store: store},
		loot: &loot.Service{
			Store: store, Catalog: lootCat,
			BagRules: inventory.BagRules{
				Source: checksum, MissingStackLimit: 1000,
				Slots:       map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
				SlotAliases: map[string]string{"[booster]": "[throw]", "[etc]": "[throw]"},
			},
		},
	}

	// 1. Login + 4 optimal clears spaced 5 minutes apart without intermediate GM polls,
	//    then wait 6 more minutes and click ClaimDaily (total 26m online + 4*1m = 30m).
	w.interactiveEventInitPackets(pol, seasonStart)
	for i := 1; i <= 4; i++ {
		at := seasonStart.Add(time.Duration(i*5) * time.Minute)
		if _, _, _, _, err := w.updateSummerAttendance(ctx, pol, at, "opt-run-"+string(rune('0'+i)), nil); err != nil {
			t.Fatalf("clear %d failed: %v", i, err)
		}
	}
	st, err := store.SummerAttendance(account, seasonStart)
	if err != nil || st.OnlineSeconds != 1200 || st.ProperClears != 4 || st.EligibleSeconds() != 1440 {
		t.Fatalf("expected full 20m online + 4 clears without GM polls, got %+v err=%v", st, err)
	}
	claimAt := seasonStart.Add(26 * time.Minute)
	pkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(uint32(protocol.EventIDSummerAttendance), 1), claimAt)
	if err != nil || len(pkts) != 3 || pkts[0].Payload[0] != 1 {
		t.Fatalf("continuous session claim failed: pkts=%+v err=%v", pkts, err)
	}
	if pkts[1].ID != 2130 || pkts[1].Payload[8] != 1 || pkts[1].Payload[9] != 1 || pkts[1].Payload[10] != 1 {
		t.Fatalf("unexpected post-claim NOTI 2130: %+v", pkts[1])
	}
	if p := pkts[2].Payload; pkts[2].ID != 14 || len(p) != 3+0xb1 ||
		binary.LittleEndian.Uint32(p[5:]) != events.SummerDailyBox || binary.LittleEndian.Uint32(p[9:]) != 1 {
		t.Fatalf("unexpected reward inventory packet: %+v", pkts[2])
	}
	// After claiming, tickInteractiveEvents emits zero duplicate NOTI 2130 packets.
	var postClaim []uint16
	if err := w.tickInteractiveEvents(claimAt.Add(time.Minute), func(_ byte, id uint16, _ []byte) error {
		postClaim = append(postClaim, id)
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	if len(postClaim) != 0 {
		t.Fatalf("expected no duplicate packets after claim, got %v", postClaim)
	}

	// 2. Next day 06:00 rollover resets online_seconds to 0 without crediting offline time,
	//    then 30s tickInteractiveEvents accrues to 1800s and stops emitting once capped.
	day2 := seasonStart.AddDate(0, 0, 1)
	if p := w.syncSummerAttendance(pol, day2, false); len(p) != 1 || p[0].ID != 2130 {
		t.Fatalf("expected day rollover status packet, got %+v", p)
	}
	st, err = store.SummerAttendance(account, seasonStart)
	if err != nil || st.OnlineSeconds != 0 || st.ProperClears != 0 || st.ClaimedToday {
		t.Fatalf("expected offline reset on day 2, got %+v err=%v", st, err)
	}
	var ticksSent int
	for step := 1; step <= 60; step++ {
		if err := w.tickInteractiveEvents(day2.Add(time.Duration(step*30)*time.Second), func(_ byte, id uint16, _ []byte) error {
			if id == 2130 {
				ticksSent++
			}
			return nil
		}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if ticksSent != 60 {
		t.Fatalf("expected 60 status updates across 30 minutes of 30s ticks, got %d", ticksSent)
	}
	st, err = store.SummerAttendance(account, seasonStart)
	if err != nil || st.OnlineSeconds != 1800 || st.EligibleSeconds() != 1800 {
		t.Fatalf("expected 1800s after 30m ticks, got %+v err=%v", st, err)
	}
	ticksSent = 0
	if err := w.tickInteractiveEvents(day2.Add(31*time.Minute), func(_ byte, id uint16, _ []byte) error {
		if id == 2130 {
			ticksSent++
		}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	if ticksSent != 0 {
		t.Fatalf("expected zero packets once 1800s cap reached, got %d", ticksSent)
	}
}

func TestSummerAttendancePaddedMilestoneAndRewardChain(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "summer-chain.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "summer-chain")
	if err != nil {
		t.Fatal(err)
	}

	seasonStart := time.Date(2026, 12, 1, 8, 0, 0, 0, time.FixedZone("CST", 8*3600))
	end := time.Date(2027, 6, 30, 8, 0, 0, 0, time.FixedZone("CST", 8*3600))
	pol := events.Neutral()
	pol.SummerAttendance = events.SummerAttendancePolicy{
		Enabled:  true,
		StartsAt: seasonStart.Format(time.RFC3339),
		EndsAt:   end.Format(time.RFC3339),
	}
	evPath := filepath.Join(dir, "events.json")
	rawPol, _ := json.Marshal(pol)
	if err := os.WriteFile(evPath, rawPol, 0600); err != nil {
		t.Fatal(err)
	}
	const checksum = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	seedState, _ := inventory.SaveBag(json.RawMessage(`{}`), inventory.Bag{Version: "ordinary-bag-v1"})
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID: account, Name: "SummerChain", ConfigVersion: checksum, State: seedState,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	boosters := &catalog.BoosterCatalog{
		Boxes: map[uint32]catalog.BoosterBox{
			10323961: {Mode: "sel", SelectNum: 1, Categories: map[uint32][]catalog.BoosterAward{0: {{Template: 10323963, Quantity: 1, StackableType: "[etc]"}, {Template: 10323964, Quantity: 1, StackableType: "[booster]"}}}},
			10323962: {Mode: "sel", SelectNum: 1, Categories: map[uint32][]catalog.BoosterAward{0: {{Template: 10323965, Quantity: 1, StackableType: "[booster]"}, {Template: 10323966, Quantity: 1, StackableType: "[booster]"}}}},
			10323963: {Mode: "bst", Groups: [][]catalog.BoosterAward{{{Template: 10323711, Quantity: 200, Weight: 1000}}}},
			10323964: {Mode: "bst", Groups: [][]catalog.BoosterAward{{{Template: 10323884, Quantity: 400, Weight: 1000}}}},
			10323965: {Mode: "bst", Groups: [][]catalog.BoosterAward{{{Template: 10323711, Quantity: 300, Weight: 1000}}}},
			10323966: {Mode: "bst", Groups: [][]catalog.BoosterAward{{{Template: 10323884, Quantity: 600, Weight: 1000}}}},
		},
	}
	lootCat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{}}
	lootCat.Source.Checksum = checksum
	lootSvc := &loot.Service{
		Store:    store,
		Boosters: boosters,
		Catalog:  lootCat,
		BagRules: inventory.BagRules{
			Source: checksum, MissingStackLimit: 1000,
			Slots:       map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}},
			SlotAliases: map[string]string{"[booster]": "[throw]", "[booster selection]": "[throw]", "[etc]": "[throw]"},
		},
	}
	w := &worldSession{
		account: account, role: role, eventsPath: evPath,
		characters: &character.Service{Store: store},
		loot:       lootSvc,
	}

	// Pre-seed 16 cumulative days so all 4 milestones are claimable.
	_, _, _, err = store.UpdateSummerAttendance(ctx, account, role.ID, checksum,
		events.SummerSeasonKey(seasonStart), events.SummerAttendanceDay(seasonStart, seasonStart), "",
		func(s *events.SummerAttendanceState, _ bool) (uint32, bool) {
			s.TotalDays = 16
			return 0, false
		}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Non-zero trailing word in 16B milestone request must be refused.
	if pkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(612, 2, 0, 1), seasonStart); err != nil || pkts[0].Payload[0] != 0 {
		t.Fatalf("expected non-zero padded milestone to be refused, got %+v err=%v", pkts, err)
	}

	// 2. All 4 block-cipher-padded 16B milestone claims succeed.
	for idx := uint32(0); idx < 4; idx++ {
		pkts, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(612, 2, idx, 0), seasonStart)
		if err != nil || len(pkts) < 3 || pkts[0].Payload[0] != 1 {
			t.Fatalf("padded milestone %d failed: %+v err=%v", idx, pkts, err)
		}
	}

	// Helper to locate a bag slot for template.
	findSlot := func(cur storage.Character, tpl uint32) uint16 {
		b, e := inventory.ReadBag(cur.State)
		if e != nil {
			t.Fatal(e)
		}
		for _, it := range b.Items {
			if it.Template == tpl && it.Amount > 0 {
				return it.Slot
			}
		}
		return 0
	}
	countTpl := func(cur storage.Character, tpl uint32) uint32 {
		b, e := inventory.ReadBag(cur.State)
		if e != nil {
			t.Fatal(e)
		}
		var n uint32
		for _, it := range b.Items {
			if it.Template == tpl {
				n += it.Amount
			}
		}
		return n
	}
	makeSel := func(slot uint16, choice uint32) []byte {
		buf := make([]byte, 14)
		binary.LittleEndian.PutUint16(buf[0:2], slot)
		binary.LittleEndian.PutUint32(buf[2:6], 1)
		binary.LittleEndian.PutUint32(buf[8:12], choice)
		return buf
	}
	makeOpen := func(slot uint16) []byte {
		buf := make([]byte, 8)
		binary.LittleEndian.PutUint16(buf[0:2], slot)
		binary.LittleEndian.PutUint32(buf[2:6], 1)
		return buf
	}

	// 3. Open 10323961 -> choose 10323963 -> yields 200x 50061225 ([活动]时间引导石).
	//    Open 10323961 -> choose 10323964 -> yields 400x 50052385 (音乐音符).
	//    Open 10323962 -> choose 10323965 -> yields 300x 50061225.
	//    Open 10323962 -> choose 10323966 -> yields 600x 50052385.
	cur := w.role
	for i, tc := range []struct {
		box, sub, award, qty uint32
	}{
		{10323961, 10323963, 50061225, 200},
		{10323961, 10323964, 50052385, 400},
		{10323962, 10323965, 50061225, 300},
		{10323962, 10323966, 50052385, 600},
	} {
		s := findSlot(cur, tc.box)
		if s == 0 {
			t.Fatalf("step %d: box %d not found in bag", i, tc.box)
		}
		var err error
		cur, _, _, _, _, _, err = openBoosterBox(ctx, store, nil, lootSvc, account, cur, []byte{byte(i), 1}, makeSel(s, tc.sub), nil)
		if err != nil {
			t.Fatalf("step %d: open selection box %d->%d failed: %v", i, tc.box, tc.sub, err)
		}
		subSlot := findSlot(cur, tc.sub)
		if subSlot == 0 || subSlot < 65 || subSlot > 120 {
			t.Fatalf("step %d: sub-box %d expected in consumable tab [65..120], got slot %d", i, tc.sub, subSlot)
		}
		cur, _, _, _, _, _, err = openBoosterBox(ctx, store, nil, lootSvc, account, cur, []byte{byte(i), 2}, makeOpen(subSlot), nil)
		if err != nil {
			t.Fatalf("step %d: open sub-box %d failed: %v", i, tc.sub, err)
		}
	}
	if got := countTpl(cur, 50061225); got != 500 {
		t.Fatalf("expected 500x 50061225, got %d", got)
	}
	if got := countTpl(cur, 50052385); got != 1000 {
		t.Fatalf("expected 1000x 50052385, got %d", got)
	}
}
