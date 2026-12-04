package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func TestLegacyBatchScheduleIsPrivateAndStrict(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "operator-schedule.json")
	fixture := `{"kind":"us100-legacy-batch-schedule-v1","summer_attendance":{"enabled":true,"starts_at":"2026-12-01T08:00:00+08:00","ends_at":"2027-01-05T08:00:00+08:00"},"welcome_mining":true}`
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(in, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(fixture)
	if _, err := loadLegacyBatchSchedule(in, false); err == nil {
		t.Fatal("non-isolated run accepted a batch schedule")
	}
	got, err := loadLegacyBatchSchedule(in, true)
	if err != nil || !got.SummerAttendance.Enabled || !got.Extra.SeriaWelcomeEnabled || got.ExpEventEnabled || got.HalloweenForest.Enabled {
		t.Fatalf("wrong isolated default policy: %+v %v", got, err)
	}
	if _, err := writeLegacyBatchSchedule(storage.Config{DBPath: filepath.Join(dir, "main.db")}, got); err == nil {
		t.Fatal("production storage path accepted the schedule")
	}
	cfg := storage.Config{DBPath: filepath.Join(dir, "preview.db"), SkipSeed: true}
	private, err := writeLegacyBatchSchedule(cfg, got)
	if err != nil || private == in {
		t.Fatalf("did not snapshot the private file: %s %v", private, err)
	}
	for _, v := range []string{fixture + ` {}`, `{"kind":"us100-legacy-batch-schedule-v1","exp_multiplier":100}`,
		`{"kind":"us100-legacy-batch-schedule-v1","lotus":{"enabled":true,"starts_at":"2026-12-01T08:00:00+08:00","ends_at":"2026-12-01T08:00:00+08:00"}}`} {
		write(v)
		if _, err := loadLegacyBatchSchedule(in, true); err == nil {
			t.Fatal("invalid, unsafe or unrecognized preview schedule accepted")
		}
	}
	if _, err := writeLegacyBatchSchedule(cfg, got); err == nil {
		t.Fatal("overwrote private snapshot")
	}
	if p, e := events.Load(private); e != nil || !p.SummerAttendance.Enabled || !p.Extra.SeriaWelcomeEnabled {
		t.Fatalf("input file edits changed the copied schedule: %+v %v", p, e)
	}
}

func TestCombinedLegacyPreviewClockAndPixelWorldDispatch(t *testing.T) {
	path := os.Getenv("US100_TEST_LEGACY_COMBINED_PREVIEW")
	if path == "" {
		t.Skip("combined retrospective preview evidence not supplied")
	}
	profile := filepath.Join(path, "wisdom-combined-profile.json")
	preview, err := loadWisdomPreview(profile)
	if err != nil || !preview.combinedClient || preview.entry == nil || preview.pixelOpen == nil {
		t.Fatalf("combined client and first-entry proof are unavailable: %v", err)
	}
	active, err := loadLegacyBatchSchedule(filepath.Join(path, "batch-schedule.json"), true)
	if err != nil {
		t.Fatal(err)
	}
	cal, err := loadHalloweenClientCalendar(preview.clientReceipt)
	if err != nil {
		t.Fatal(err)
	}
	st, err := loadSpacetimeClientWindow(preview.clientReceipt)
	if err != nil {
		t.Fatal(err)
	}
	hw := &halloweenRuntime{dailyCandidate: true, clientCalendar: cal}
	rt := &spacetimeRuntime{client: st}
	l := catalog.LootCatalog{}
	l.Source.Checksum = preview.source
	lt, err := loadLotusRuntime(os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"), l)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateLegacyBatchWindows(active, preview, hw, preview.clientReceipt, rt, preview.clientReceipt, lt); err != nil {
		t.Fatal(err)
	}
	for _, policy := range []events.SummerAttendancePolicy{
		{Enabled: true, StartsAt: "2026-12-01T00:00:00Z", EndsAt: "2027-01-05T00:00:00Z"},
		{Enabled: true, StartsAt: "2026-12-01T08:00:00+08:00", EndsAt: "2027-01-05T08:00:01+08:00"},
	} {
		other := active
		other.SummerAttendance = policy
		if e := validateLegacyBatchWindows(other, preview, hw, preview.clientReceipt, rt, preview.clientReceipt, lt); e == nil {
			t.Fatal("612 accepted a changed activity calendar or daily-reset offset")
		}
	}
	if err := validateLegacyBatchWindows(active, preview, hw, profile, rt, preview.clientReceipt, lt); err == nil {
		t.Fatal("a distinct receipt re-partitioned the combined batch")
	}
	f := newPassFlowFixture(t, 516)
	owner, peer := f.role(t, "PixelNetOwner", 1, 4), f.role(t, "PixelNetPeer", 1, 4)
	owner.WireID, peer.WireID = 31, 32
	private, err := writeLegacyBatchSchedule(storage.Config{DBPath: filepath.Join(t.TempDir(), "preview.db"), SkipSeed: true}, active)
	if err != nil {
		t.Fatal(err)
	}
	w := worldSession{account: f.account, role: owner, characters: &character.Service{Store: f.store}, loot: &loot.Service{Catalog: l},
		wisdom: preview, lotus: lt, eventsPath: private, legacyBatchPreview: true}
	if !w.eventPolicy().SummerAttendance.Enabled {
		t.Fatal("the verified preview swallowed its own summer period")
	}
	now, err := time.Parse(time.RFC3339, preview.window.StartsAt)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	refresh := makeEventCMD(617, 10)
	checkRefused := func(w *worldSession, at time.Time, body []byte) {
		t.Helper()
		rev := f.store.Database().Revision()
		pkts, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, body, at)
		if err != nil || len(pkts) != 1 || pkts[0].Payload[0] != 0 || f.store.Database().Revision() != rev {
			t.Fatalf("unprepared dispatch shouldn't write or accept: %+v %v", pkts, err)
		}
	}
	checkRefused(&w, now, refresh)
	w.inTutorial = true
	rev := f.store.Database().Revision()
	if w.pixelTrialAdvertised(now) || len(w.pixelTrialInitPackets(now)) != 0 || f.store.Database().Revision() != rev {
		t.Fatal("tutorial must not admit or allocate a Pixel trial")
	}
	checkRefused(&w, now, refresh)
	w.inTutorial = false
	if w.pixelTrialAdvertised(now.Add(-time.Second)) || !w.pixelTrialAdvertised(now) {
		t.Fatal("HUD gate failed to bind the first eligible character")
	}
	base, _ := buildActiveEventsPayload(events.Neutral(), now)
	calendar, err := buildActiveEventsPayload(events.Neutral(), now, false, false, false, w.pixelTrialAdvertised(now))
	row := binary.LittleEndian.AppendUint16(nil, uint16(protocol.EventIDPixelWarrior))
	if err != nil || len(calendar) != len(base)+3 || !bytes.Equal(calendar[len(calendar)-4:len(calendar)-1], append(row, 0)) {
		t.Fatalf("617 not a single hidden native NOTI108 row: %v", err)
	}
	if !w.lotusPreviewAdvertised(active, now) || w.lotusPreviewAdvertised(events.Neutral(), now) {
		t.Fatal("618 native HUD failed its preview/source window condition")
	}
	plain, _ := buildActiveEventsPayload(active, now, false, false, false, true)
	withLotus, err := buildActiveEventsPayload(active, now, false, false, false, true, w.lotusPreviewAdvertised(active, now))
	if err != nil || len(withLotus) != len(plain)+3 || !bytes.Equal(withLotus[len(withLotus)-4:len(withLotus)-1], []byte{106, 2, 0}) {
		t.Fatal("618 normal mode doesn't have exactly one hidden HUD row")
	}
	init := w.interactiveEventInitPackets(active, now)
	if j := slices.IndexFunc(init, func(p outboundPacket) bool { return p.ID == protocol.NotiLotusProgress && p.Kind == 0 }); j < 0 || len(init[j].Payload) != 40 || binary.LittleEndian.Uint16(init[j].Payload[2:4]) != 3 || init[j].Payload[26] != 0 {
		t.Fatal("618 normal HUD did not receive its native NOTI2160 quota")
	}
	i := slices.IndexFunc(init, func(p outboundPacket) bool { return p.ID == protocol.NotiPixelSnapshot && p.Kind == 0 })
	if i < 0 {
		t.Fatal("missing initial NOTI2157 after calendar")
	}
	state, err := protocol.DecodePixelSnapshot(init[i].Payload)
	if err != nil || !state.OpenRefreshEnabled() || state.Gold() != 500 || state.Progress().Fatigue != 156 || state.Equipment()[0] != 1001 {
		t.Fatalf("invalid native-facing bootstrap: %+v %v", state.Progress(), err)
	}
	check := func(w *worldSession) {
		t.Helper()
		rev := f.store.Database().Revision()
		p, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, refresh, now)
		if err != nil || len(p) != 2 || p[0].ID != 2157 || !bytes.Equal(p[0].Payload, init[i].Payload) || p[1].ID != 681 ||
			p[1].Payload[0] != 1 || f.store.Database().Revision() != rev {
			t.Fatalf("native opener/replay changed state or order: %+v %v", p, err)
		}
	}
	check(&w)
	checkRefused(&w, now, makeEventCMD(617, 4, 9))
	checkRefused(&w, now, makeEventCMD(617, 10, 0x42))
	checkRefused(&w, now, makeEventCMD(618, 3)) // do not accidentally open mode 2
	if p, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(618, 0), now); err != nil ||
		len(p) < 2 || p[0].ID != protocol.NotiLotusProgress || p[1].ID != 681 || p[1].Payload[0] != 1 {
		t.Fatalf("native 618 normal start didn't follow the combined HUD: %+v %v", p, err)
	}
	for _, ch := range []storage.Character{peer, owner} {
		reopen := w
		reopen.role, reopen.pixelOpenView = ch, pixelActivityReplay{}
		rev := f.store.Database().Revision()
		if reopen.pixelTrialAdvertised(now) != (ch.ID == owner.ID) || f.store.Database().Revision() != rev {
			t.Fatal("reopen duplicated first entry or transferred owner")
		}
		if ch.ID == owner.ID {
			check(&reopen)
		} else {
			checkRefused(&reopen, now, refresh)
		}
	}
	sharedEnd, err := time.Parse(time.RFC3339, preview.window.EndsAt)
	if err != nil || w.pixelTrialAdvertised(sharedEnd) != (preview.pixelOpen.missionMail != nil) {
		t.Fatal("617 inherited a different activity's expiry or enabled its optional clock without proof")
	}
	end, err := time.Parse(time.RFC3339, preview.pixelOpen.window.EndsAt)
	if err != nil || w.pixelTrialAdvertised(end) {
		t.Fatal("ended window still advertised 617")
	}
	checkRefused(&w, end, refresh)
}
