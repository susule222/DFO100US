package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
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

func TestCombinedLegacyPreviewWorldMailboxThreeSources(t *testing.T) {
	testCombinedLegacyPreviewWorldMailbox(t, false, false, false)
}

func TestCombinedLegacyPreviewWorldMailboxFourSources(t *testing.T) {
	testCombinedLegacyPreviewWorldMailbox(t, true, false, false)
}

func TestCombinedLegacyPreviewWorldMailboxFiveSources(t *testing.T) {
	testCombinedLegacyPreviewWorldMailbox(t, true, true, false)
}

func TestCombinedLegacyPreviewWorldMailboxSixSources(t *testing.T) {
	testCombinedLegacyPreviewWorldMailbox(t, true, true, true)
}

func testCombinedLegacyPreviewWorldMailbox(t *testing.T, mining, wisdom, pixel bool) {
	t.Helper()
	f := newPassFlowFixture(t, 516)
	flows, err := loadLegacyPassMailBundle(os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"), f.flow.Source)
	if err != nil {
		t.Fatal(err)
	}
	if len(flows) != 2 || flows[0].Season != f.flow.Season || !flows[1].Season.Ends.Before(flows[0].Season.Starts) {
		t.Fatal("profile loader changed the original non-overlapping seasons")
	}
	if _, err := loadLegacyPassMailBundle(os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"), strings.Repeat("1", 64)); err == nil {
		t.Fatal("accepted an unmatched combined client source")
	}
	if _, err := loadLegacyPassMailBundle(t.TempDir(), f.flow.Source); err == nil {
		t.Fatal("accepted an absent source bundle")
	}
	// Historical operations didn't overlap. Move only the test window for
	// 516 and 612 into the original 802 period; keep every item expiry intact.
	start := flows[1].Season.Starts
	baseHours := time.Duration(0)
	if pixel {
		baseHours = 30 * 24 * time.Hour
	}
	flows[0].Season.Starts, flows[0].Season.Ends = start, start.Add(baseHours+48*time.Hour)
	end := start.Add(baseHours + 72*time.Hour)
	flows[1].Season.Ends = end
	now := start.Add(baseHours + 2*time.Hour)
	ctx := context.Background()
	role, peer := f.role(t, "PreviewInbox", 2, 5), f.role(t, "ForeignInbox", 2, 5)
	role.WireID, peer.WireID = 45, 46
	if _, err := f.store.SelectBlitzPassCharacter(ctx, flows[1], f.account, role.ID, now); err != nil {
		t.Fatal(err)
	}
	for _, flow := range flows {
		// Prove the same mailbox consumes the outbox from the real request
		// shape, not only a row inserted through the storage convenience
		// API. The opaque login status remains an explicit offline fixture.
		when, err := flow.Season.Periods(flow.Rules, now)
		if err != nil {
			t.Fatal(err)
		}
		var action []byte
		for _, r := range flow.Rules.Rewards {
			if r.Track == 0 && r.Slot == 1 {
				action = makeEventCMD(uint32(flow.Rules.Event), r.Track, r.Level)
				break
			}
		}
		base := legacyPassStatusBase{account: f.account, actor: role.ID, source: flow.Source, period: when}
		var packets []outboundPacket
		var count int
		var refresh uint16
		switch flow.Rules.Event {
		case 516:
			base.body = bytes.Repeat([]byte{0xc7}, protocol.AradPassStatusBytes)
			refresh = protocol.NotiAradPassMain
			packets, count, err = planCandidateAradPassClaim(ctx, f.store, flow, f.account, role.ID, now, base, protocol.CmdEventAction, action)
		case 802:
			base.body = bytes.Repeat([]byte{0xc7}, protocol.NewCharacterPassStatusBytes)
			refresh = protocol.NotiNewCharacterPass
			st, readErr := f.store.ReadBlitzPassProgress(ctx, flow, f.account, role.ID, now)
			if readErr != nil {
				t.Fatal(readErr)
			}
			setBlitzFixtureMissionRows(base.body, st, when)
			packets, count, err = planCandidateBlitzLevelClaim(ctx, f.store, flow, f.account, role.ID, now, base, protocol.CmdEventAction, action)
		}
		if err != nil || count != 1 || len(packets) != 2 || packets[0].ID != protocol.CmdEventAction || packets[1].ID != refresh {
			t.Fatalf("missing original-shaped %d queued claim: %d %v", flow.Rules.Event, count, err)
		}
	}
	policy := events.Neutral()
	policy.Extra.SeriaWelcomeEnabled = mining
	policy.SummerAttendance = events.SummerAttendancePolicy{
		Enabled: true, StartsAt: start.Format(time.RFC3339), EndsAt: end.Format(time.RFC3339),
	}
	cfg := filepath.Join(t.TempDir(), "events.json")
	payload, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, payload, 0600); err != nil {
		t.Fatal(err)
	}
	var lootCat catalog.LootCatalog
	lootCat.Source.Checksum = f.flow.Source
	w := worldSession{account: f.account, role: role, eventsPath: cfg,
		characters: &character.Service{Store: f.store}, loot: &loot.Service{Store: f.store, Catalog: lootCat, BagRules: f.bag.Rules},
		wisdom:             &wisdomRuntime{summerWindow: summerPreviewWindow{start, end}},
		legacyBatchPreview: true, summerMailboxCandidate: true, legacyPassMailFlows: flows}
	var extra byte
	if mining {
		root := os.Getenv("US100_TEST_LEGACY_COMBINED_PREVIEW")
		if root == "" {
			t.Skip("combined 512 mail profile required")
		}
		w.wisdom, err = loadWisdomPreview(filepath.Join(root, "wisdom-combined-profile.json"))
		if err != nil {
			t.Fatal(err)
		}
		if w.wisdom.miningMail == nil {
			t.Skip("profile has no 512 mail")
		}
		w.wisdom.summerWindow = summerPreviewWindow{start, end}
		w.spacetime, err = loadSpacetimeRuntime(os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"), f.flow.Source, 3)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.saveEventUIState(persistedEventUIState{StateVersion: eventUIStateVersion, Ev512Initialized: true,
			Ev512Pickaxes: 1, Ev512Stages: [4]uint32{1}}); err != nil {
			t.Fatal(err)
		}
		cmd := makeEventCMD(512, 0, 1)
		out, err := w.handleEventCommand(ctx, protocol.CmdEventAction, cmd, now)
		if err != nil || len(out) != 2 || out[0].ID != protocol.NotiEv512DungeonMining ||
			out[1].ID != protocol.NotiEv388MiningPing || !bytes.Equal(role.State, w.role.State) {
			t.Fatalf("expected a 512 outbox-only change: %+v %v", out, err)
		}
		if saved, err := f.store.LiveCharacter(f.account, role.ID); err != nil || !bytes.Equal(saved.State, role.State) {
			t.Fatal("512 mine awarded an item before opening mail")
		}
		rev := f.store.Database().Revision()
		other := w
		other.role = peer
		if p, e := other.handleEventCommand(ctx, protocol.CmdEventAction, cmd, now); e != nil || len(p) != 2 ||
			!bytes.Equal(p[0].Payload, protocol.EventActionRefused(2, 512)) || f.store.Database().Revision() != rev {
			t.Fatal("a role switch created a second 512 mail")
		}
		extra++
	}
	if wisdom {
		if w.wisdom.questMail == nil {
			t.Skip("profile has no paired 4165 quest mail")
		}
		// Test-only overlap with the historic pass periods. Production
		// replay is explicitly bound to its own paired private schedule.
		w.wisdom.window = policy.SummerAttendance
		if pixel {
			// 4165 does not share the entire 42-day Pixel calendar.
			w.wisdom.window.StartsAt = now.Add(-time.Hour).Format(time.RFC3339)
		}
		m := w.wisdomQuestMailScope()
		if m == nil {
			t.Fatal("five-source profile has no scoped Wisdom inbox")
		}
		_, _, err := f.store.MutateWisdomSimulator(ctx, f.account, role.ID, f.flow.Source, m.Owner.Season, "fixture-mythic",
			func(st *events.WisdomState) error { st.NaturalMythic = true; return nil })
		if err != nil {
			t.Fatal(err)
		}
		period := storage.WisdomRunPeriod{Day: w.activityDay(now), Week: w.activityDay(now)}
		if _, made, err := f.store.PrepareWisdomQuestMail(ctx, *m, period, now, w.wisdom.rules, 2, func(events.WisdomState) error { return nil }); !made || err != nil {
			t.Fatalf("could not prepare original mythic goal: %v", err)
		}
		extra++
	} else if w.wisdom != nil {
		w.wisdom.questMail = nil
	}
	if pixel {
		if w.wisdom.pixelOpen.missionMail == nil {
			t.Skip("profile has no paired 617 mission mail")
		}
		w.wisdom.pixelOpen.window = events.SummerAttendancePolicy{
			Enabled: true, StartsAt: start.Format(time.RFC3339), EndsAt: start.Add(42 * 24 * time.Hour).Format(time.RFC3339),
		}
		sc := w.pixelMissionMailScope()
		if sc == nil {
			t.Fatal("missing paired 617 mailbox")
		}
		p := w.wisdom.pixelOpen
		for i := range 1500 {
			day := w.pixelTrialDay(start.Add(time.Duration(i/50) * 24 * time.Hour))
			if _, made, err := f.store.SettlePixelEncounter(ctx, sc.Owner, day, p.fatigue, *p.encounters, 0,
				fmt.Sprintf("%032x", i+1)); err != nil || !made {
				t.Fatalf("isolated 617 earned fixture was not settled: %v", err)
			}
		}
		if _, made, err := f.store.PreparePixelKillMissionReward(ctx, sc.Owner, sc.Prize, now,
			func(storage.PixelMissionMail) error { return nil }); err != nil || !made {
			t.Fatalf("missing earned 617 reward: %v", err)
		}
		extra++
	}
	summer := w.summerMailScope(start, end)
	_, template, err := f.store.QueueSummerAttendanceMail(ctx, summer, events.SummerAttendanceDay(start, now), now,
		func(s *events.SummerAttendanceState, _ bool) (uint32, bool) {
			s.AddOnline(now.Add(-30*time.Minute), now)
			return s.ClaimDaily(), false
		})
	if err != nil || template != events.SummerDailyBox {
		t.Fatalf("missing committed 612 source mail: %v", err)
	}
	spec := storage.LegacyPreviewMailbox{Account: f.account, Role: role.ID, Source: f.flow.Source, Summer: &summer,
		Passes: flows, Mining: w.welcomeMiningMailScope(), Wisdom: w.wisdomQuestMailScope(), Pixel: w.pixelMissionMailScope()}
	before := f.store.Database().Revision()
	list, err := f.store.ListLegacyPreviewMailbox(ctx, spec, now)
	if err != nil || len(list) != int(3+extra) || !sortIDs(list) {
		t.Fatalf("mixed list lacks stable source IDs: %+v %v", list, err)
	}
	open := func(view *worldSession, at time.Time, count byte) []byte {
		t.Helper()
		p, e := view.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, at)
		if e != nil || len(p) != 2 || p[0].Kind != 0 || p[0].ID != 97 || len(p[0].Payload) < 6 ||
			p[0].Payload[0] != count || p[0].Payload[1] != 0 || p[1].ID != 96 || !bytes.Equal(p[1].Payload, []byte{1, 0, 0}) {
			t.Fatalf("bad merged open at %s, want %d attachments: %d packets, %v", at, count, len(p), e)
		}
		return p[0].Payload
	}
	body := open(&w, now, 3+extra)
	labels := []string{"Arad Pass Rewards", "Blitz Pass Rewards", "Summer Attendance"}
	if mining {
		labels = append(labels, "Welcome Mining")
	}
	if wisdom {
		labels = append(labels, "Wisdom Simulator")
	}
	if pixel {
		labels = append(labels, "Arcade Legend Online")
	}
	for _, label := range labels {
		if !bytes.Contains(body, []byte(label)) {
			t.Fatalf("missing source label %q", label)
		}
	}
	if !bytes.Equal(body, open(&w, now, 3+extra)) {
		t.Fatal("reopening changed list order or IDs")
	}
	other := w
	other.role = peer
	if p := open(&other, now, 0); !bytes.Equal(p, make([]byte, 6)) || before != f.store.Database().Revision() {
		t.Fatal("list mutated ledger or exposed another role's mail")
	}
	off := w
	off.legacyBatchPreview, off.summerMailboxCandidate = false, false
	if p, e := off.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, now); e == nil || len(p) != 0 {
		t.Fatal("attached the preview inbox to a non-preview world")
	}
	open(&w, flows[0].Season.Ends, 2+extra) // an inactive pass never suppresses other mail
	open(&w, end, 1+extra)                  // summer and mining mail remain collectible
	// Put 612 first so the temporary transaction stages a valid grant before
	// hitting an invalid or full other-source attachment and rolling back.
	source := make(map[uint16]storage.LegacyPreviewMail)
	for _, m := range list {
		source[m.Event] = m
	}
	var ids []uint64
	if wisdom {
		ids = append(ids, source[4165].ID) // stage wallet before the bad ordinary attachment
	}
	if pixel {
		ids = append(ids, source[617].ID)
	}
	ids = append(ids, source[612].ID)
	if mining {
		if x := source[512]; x.Template != catalog.SpacetimeTicketAccount || x.Amount != 10 ||
			x.Title != catalog.WelcomeMiningMailTitle || x.Body != catalog.WelcomeMiningMailBody {
			t.Fatalf("wrong 512 attachment or source UV keys: %+v", x)
		}
		ids = append(ids, source[512].ID)
	}
	ids = append(ids, source[516].ID, source[802].ID)
	pack := func(ids ...uint64) []byte {
		p := binary.LittleEndian.AppendUint32(nil, uint32(len(ids)))
		for _, id := range ids {
			p = binary.LittleEndian.AppendUint64(p, id)
		}
		return binary.LittleEndian.AppendUint16(p, 0)
	}
	reject := func(view *worldSession, at time.Time, body []byte) {
		t.Helper()
		if p, err := view.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, body, at); err == nil ||
			len(p) != 0 || f.store.Database().Revision() != before {
			t.Fatalf("invalid mixed request touched state or acknowledged success: %+v %v", p, err)
		}
	}
	reject(&other, now, pack(ids...))
	reject(&w, now, pack(ids[0], ids[0]))
	reject(&w, now, pack(ids[0], ^uint64(0)-1))
	reject(&w, flows[0].Season.Ends, pack(ids...))
	rules := w.loot.BagRules
	bad := rules
	bad.Slots = maps.Clone(rules.Slots)
	aradCat := flows[0].Items[source[516].Template].Item.StackableType
	if alias, ok := bad.SlotAliases[aradCat]; ok {
		aradCat = alias
	}
	// Deliberately leave no bag range where the original pass item belongs.
	delete(bad.Slots, aradCat)
	w.loot.BagRules = bad
	reject(&w, now, pack(ids...))
	if mining {
		bad.Slots = maps.Clone(rules.Slots)
		delete(bad.Slots, "[material]")
		w.loot.BagRules = bad
		reject(&w, now, pack(ids...))
	}
	w.loot.BagRules = rules
	grantSummer := func(role storage.Character, template uint32) (json.RawMessage, error) {
		s, _, err := w.prepareSummerReward(role, template)
		return s, err
	}
	encodeFailure := errors.New("encoding failed")
	if _, n, err := f.store.CollectLegacyPreviewMailboxWithWallet(ctx, spec, now, ids, grantSummer, (inventory.LegacyPassBag{Rules: rules}).Grant, w.grantPreviewSourceAttachment,
		func(_ storage.Character, stones *uint32) error {
			if wisdom && (stones == nil || *stones != 1000) {
				return errors.New("unexpected staged wallet")
			}
			return encodeFailure
		}); !errors.Is(err, encodeFailure) || n != 0 || f.store.Database().Revision() != before {
		t.Fatalf("encoding failure left a committed attachment: %d %v", n, err)
	}
	if !bytes.Equal(body, open(&w, now, 3+extra)) {
		t.Fatal("rolled-back mixed request removed or reordered pending mail")
	}
	claim := func() {
		t.Helper()
		p, e := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, pack(ids...), now)
		want, _ := protocol.MailboxAttachmentsCollected(ids)
		if wisdom && len(p) == 3 {
			view, _ := wisdomWalletPacket(1000)
			if p[1].ID != view.ID || !bytes.Equal(p[1].Payload, view.Payload) {
				t.Fatal("mixed collection did not refresh the authoritative wallet")
			}
			p = append(p[:1:1], p[2])
		} else if wisdom {
			t.Fatalf("missing wallet refresh: %v", e)
		}
		if e != nil || len(p) != 2 || p[0].Kind != 0 || p[0].ID != 14 || p[1].ID != 134 ||
			!bytes.Equal(p[1].Payload, want) || w.role.WireID != role.WireID {
			t.Fatalf("bad mixed collect: %+v %v", p, e)
		}
	}
	claim()
	bag, err := inventory.ReadBag(w.role.State)
	want := map[uint32]uint32{}
	for _, r := range list {
		if r.Event != 4165 {
			want[r.Template] += r.Amount
		}
	}
	if err != nil || len(bag.Items) != len(want) || bag.Gold != 0 {
		t.Fatalf("missing mixed-source items or unexpected gold: %+v %v", bag, err)
	}
	for _, item := range bag.Items {
		if want[item.Template] != item.Amount {
			t.Fatalf("incorrect attachment count: %+v", item)
		}
	}
	after := f.store.Database().Revision()
	claim()
	if f.store.Database().Revision() != after || !bytes.Equal(open(&w, now, 0), make([]byte, 6)) {
		t.Fatal("mixed retry rewrote inventory or reopened collected attachments")
	}
}

func sortIDs(list []storage.LegacyPreviewMail) bool {
	seen := map[uint16]bool{}
	var last uint64
	for _, m := range list {
		if seen[m.Event] || m.ID <= last {
			return false
		}
		seen[m.Event], last = true, m.ID
	}
	return seen[612] && seen[516] && seen[802]
}
