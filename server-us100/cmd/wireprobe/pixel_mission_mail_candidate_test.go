package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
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

func TestPixelStockKillRewardQueuesAndCollectsOneOrdinaryMail(t *testing.T) {
	bundle, town, rosterPath, reward := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"), os.Getenv("US100_TEST_PIXEL_TOWN_SOURCE"),
		os.Getenv("US100_TEST_PIXEL_ENCOUNTER_SOURCE"), os.Getenv("US100_TEST_PIXEL_MISSION_REWARD_SOURCE")
	if bundle == "" || town == "" || rosterPath == "" || reward == "" {
		t.Skip("pinned 617 event, encounter, and reward source required")
	}
	readJSON := func(path string, dst any) {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(raw, dst) != nil {
			t.Fatalf("bad isolated fixture %s: %v", path, err)
		}
	}
	src := func(path, entry, want string) catalog.ScriptRecord {
		t.Helper()
		raw, err := os.ReadFile(path + ".bin")
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != want {
			t.Fatalf("pinned export changed: %s %v", entry, err)
		}
		out := catalog.ScriptRecord{Path: entry, SHA256: want}
		readJSON(path+".tokens.json", &out.Cells)
		return out
	}
	event := src(filepath.Join(town, "source", "07-legendofbitsevent.evt"),
		"live/event/kor/2021/1021_legendofbits/evt/legendofbitsevent.evt",
		"7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6")
	stk := src(filepath.Join(reward, "00-50081934.stk"), "stackable/50081001/50081934.stk",
		"ee37d9330e844a2d0eb64f6557eacfedb53db41bd3e8259fe89e634084ef524c")
	prize, err := catalog.ParsePixelKillMissionReward(event, stk)
	if err != nil {
		t.Fatal(err)
	}
	for i := range stk.Cells {
		if stk.Cells[i].Value == 500010085 {
			stk.Cells[i].Value++
		}
	}
	if _, err := catalog.ParsePixelKillMissionReward(event, stk); err == nil {
		t.Fatal("wrong emoticon STK qualified")
	}
	raw, err := os.ReadFile(filepath.Join(town, "source", "07-legendofbitsevent.evt.bin"))
	if err != nil {
		t.Fatal(err)
	}
	fragment, err := catalog.CompilePixelLimitedMissionFixture(event, raw)
	if err != nil || len(fragment) != 5+11*12*5+5 {
		t.Fatalf("incorrect V224 row-shaped fixture: %d %v", len(fragment), err)
	}
	if path := os.Getenv("US100_TEST_PIXEL_CLAIM_FRAGMENT"); path != "" {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(fragment, got) {
			t.Fatalf("standalone generated table differs from paired test bytes: %v", err)
		}
	}
	binding, err := catalog.VerifyPixelMissionClaimFixture(event, raw, fragment)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := binding.RecordID()
	if !ok || id != 61703002 {
		t.Fatalf("paired table produced incorrect isolated ID: %d", id)
	}
	badFragment := bytes.Clone(fragment)
	binary.LittleEndian.PutUint32(badFragment[5+2*12*5+1:], 2)
	if _, err := catalog.VerifyPixelMissionClaimFixture(event, raw, badFragment); err == nil {
		t.Fatal("row index was accepted as paired native ID")
	}
	var b struct {
		Pixel catalog.LegacyPixelRules `json:"pixel_warrior"`
	}
	readJSON(filepath.Join(bundle, "source-rules.json"), &b)
	var r struct {
		Index, Layout catalog.ScriptRecord
		Scripts       map[string]catalog.ScriptRecord
	}
	readJSON(rosterPath, &r)
	roster, err := catalog.ParsePixelEncounterCatalog(r.Index, r.Layout, r.Scripts)
	if err != nil {
		t.Fatal(err)
	}
	f := newPassFlowFixture(t, 516)
	ctx := context.Background()
	role, peer := f.role(t, "PixelMBox", 1, 4), f.role(t, "PixelOther", 1, 4)
	role.WireID, peer.WireID = 45, 46
	owner := storage.PixelFatigueOwner{Account: role.AccountID, Role: role.ID, Source: role.ConfigVersion, Season: "1796342400"}
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	var combined *worldSession
	var walletMailID uint64
	dayAt := func(t time.Time) string { return t.Format(time.DateOnly) }
	if root := os.Getenv("US100_TEST_LEGACY_COMBINED_PREVIEW"); root != "" {
		rt, err := loadWisdomPreview(filepath.Join(root, "wisdom-combined-profile.json"))
		if err != nil {
			t.Fatal(err)
		}
		if rt.pixelOpen.missionMail != nil {
			var cat catalog.LootCatalog
			cat.Source.Checksum = rt.source
			combined = &worldSession{account: f.account, role: role, legacyBatchPreview: true, wisdom: rt,
				characters: &character.Service{Store: f.store}, loot: &loot.Service{Store: f.store, Catalog: cat, BagRules: f.bag.Rules}}
			sc := combined.pixelMissionMailScope()
			if sc == nil || !sc.Start.Before(at) || !sc.End.After(at.AddDate(0, 0, 29)) {
				t.Fatal("paired candidate period cannot reach the finite mission without extra fatigue")
			}
			owner = sc.Owner
			dayAt = combined.pixelTrialDay
			threshold := time.Date(at.Year(), at.Month(), at.Day(), 9, 0, 0, 0, time.UTC)
			if dayAt(threshold.Add(-time.Nanosecond)) == dayAt(threshold) ||
				dayAt(threshold) != dayAt(threshold.In(time.FixedZone("Unrelated", 8*3600))) {
				t.Fatal("617 daily reset is not aligned to 09:00 UTC")
			}
			ws := combined.wisdomQuestMailScope()
			if ws == nil {
				t.Fatal("missing 4165 companion to the paired Pixel mail")
			}
			if _, _, err := f.store.MutateWisdomSimulator(ctx, f.account, role.ID, rt.source, ws.Owner.Season, "mixed-quest-fixture",
				func(p *events.WisdomState) error { p.NaturalMythic = true; return nil }); err != nil {
				t.Fatal(err)
			}
			day := at.Format(time.DateOnly)
			if _, made, err := f.store.PrepareWisdomQuestMail(ctx, *ws, storage.WisdomRunPeriod{Day: day, Week: day}, at,
				rt.rules, 2, func(events.WisdomState) error { return nil }); err != nil || !made {
				t.Fatalf("could not stage the companion attachment: %v", err)
			}
			list, err := f.store.ListLegacyPreviewMailbox(ctx, storage.LegacyPreviewMailbox{Account: f.account, Role: role.ID,
				Source: rt.source, Wisdom: ws, Pixel: sc}, at)
			if err != nil || len(list) != 1 || list[0].Event != 4165 {
				t.Fatalf("invalid starting inbox: %+v %v", list, err)
			}
			walletMailID = list[0].ID
		}
	}
	base := make([]byte, protocol.PixelSnapshotSize)
	base[0], base[0x4e] = 1, 1
	base[0x708] = 0xbe
	makeView := func(body []byte) pixelActivityReplay {
		t.Helper()
		s, err := newPixelActivityReplay(owner, b.Pixel, loadPixelMedicineFixture(t), body)
		if err != nil {
			t.Fatal(err)
		}
		mission, err := catalog.ParsePixelKillMission(event)
		if err != nil {
			t.Fatal(err)
		}
		s, err = s.withKillMission(mission)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	unpaired := makeView(base)
	view, err := unpaired.withKillMissionClaim(binding)
	if err != nil {
		t.Fatal(err)
	}
	request := makeEventCMD(protocol.EventIDPixelWarrior, uint32(protocol.PixelLimitedMission), id)
	claim := func(v pixelActivityReplay, who storage.PixelFatigueOwner, cmd uint16, body []byte) ([]outboundPacket, bool, error) {
		return v.claimKillMission(ctx, f.store, who, prize, dayAt(at), at, cmd, body)
	}
	reject := func(v pixelActivityReplay, who storage.PixelFatigueOwner, cmd uint16, body []byte) {
		t.Helper()
		rev := f.store.Database().Revision()
		if p, made, err := claim(v, who, cmd, body); err == nil || made || len(p) != 0 || f.store.Database().Revision() != rev {
			t.Fatalf("unverified claim consumed the source reward: %v", err)
		}
	}
	stage := func(storage.PixelMissionMail) error { return nil }
	assertNotReady := func() {
		t.Helper()
		rev := f.store.Database().Revision()
		if _, made, err := f.store.PreparePixelKillMissionReward(ctx, owner, prize, at, stage); err == nil || made ||
			f.store.Database().Revision() != rev {
			t.Fatal("unearned attachment was staged")
		}
	}
	assertNotReady()
	// Drive real settlement rules (50 source encounters per day, 3 fatigue
	// each). No preloaded mission counter or mail; the final receipt matters.
	for i := 0; i < 1499; i++ {
		day := dayAt(at.AddDate(0, 0, i/50))
		if _, done, err := f.store.SettlePixelEncounter(ctx, owner, day, b.Pixel, roster, 0, fmt.Sprintf("%032x", i+1)); err != nil || !done {
			t.Fatalf("candidate encounter %d did not settle: %v", i, err)
		}
	}
	at = at.AddDate(0, 0, 29)
	assertNotReady()
	reject(view, owner, protocol.CmdEventAction, request)
	if _, done, err := f.store.SettlePixelEncounter(ctx, owner, dayAt(at), b.Pixel, roster, 0, fmt.Sprintf("%032x", 1500)); err != nil || !done {
		t.Fatalf("last authorized kill did not settle: %v", err)
	}
	peerOwner := owner
	peerOwner.Role = peer.ID
	if _, made, err := f.store.PreparePixelKillMissionReward(ctx, peerOwner, prize, at, stage); err == nil || made {
		t.Fatal("same account's other role inherited the kill entitlement")
	}
	reject(unpaired, owner, protocol.CmdEventAction, request)
	reject(view, peerOwner, protocol.CmdEventAction, request)
	reject(view, owner, protocol.CmdEventQuery, request)
	reject(view, owner, protocol.CmdEventAction, makeEventCMD(protocol.EventIDPixelWarrior, uint32(protocol.PixelLimitedMission), 2))
	reject(view, owner, protocol.CmdEventAction, makeEventCMD(protocol.EventIDPixelWarrior, uint32(protocol.PixelWeeklyMission), id))
	corrupt := bytes.Clone(base)
	corrupt[0x578] = 1
	foreign, err := makeView(corrupt).withKillMissionClaim(binding)
	if err != nil {
		t.Fatal(err)
	}
	reject(foreign, owner, protocol.CmdEventAction, request)
	rev := f.store.Database().Revision()
	sentinel := errors.New("candidate mail reply preparation failed")
	if _, made, err := f.store.PreparePixelKillMissionReward(ctx, owner, prize, at,
		func(storage.PixelMissionMail) error { return sentinel }); !errors.Is(err, sentinel) || made || f.store.Database().Revision() != rev {
		t.Fatal("failed attachment reply consumed the award")
	}
	var wg sync.WaitGroup
	created := make(chan bool, 6)
	for range 6 {
		wg.Go(func() {
			p, made, err := claim(view, owner, protocol.CmdEventAction, request)
			if err != nil || len(p) != 2 || p[0].ID != protocol.NotiPixelSnapshot || p[1].ID != protocol.CmdEventAction ||
				p[0].Kind != 0 || p[1].Kind != 1 || p[1].Payload[0] != 1 {
				t.Errorf("wrong paired claim UI response: %+v %v", p, err)
			} else {
				s, err := protocol.DecodePixelSnapshot(p[0].Payload)
				row, rowErr := s.Mission(protocol.PixelLimitedMission, 2)
				if err != nil || rowErr != nil || row != (protocol.PixelMissionRow{Progress: 1500, State: 1}) || p[0].Payload[0x708] != 0xbe {
					t.Error("claim did not project only its proven UI state")
				}
			}
			created <- made
		})
	}
	wg.Wait()
	close(created)
	n := 0
	for applied := range created {
		if applied {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("duplicate queues created %d rows", n)
	}
	m, pending, err := f.store.ReadPixelKillMissionMail(ctx, owner, prize, at)
	if err != nil || !pending || m.Recipient != role.ID || m.Template != 50081934 || m.Amount != 1 ||
		m.Title != "event_617_mail_title_02" || m.Body != "event_617_mail_msg_02" {
		t.Fatalf("stored attachment unavailable: %+v %v", m, err)
	}
	replay := pixelMissionMailboxReplay{f.store, owner, prize, f.bag.Rules}
	out, err := replay.open(ctx, role, at, nil)
	if err != nil || len(out) != 2 || out[0].ID != protocol.NotiMailboxList || out[1].ID != protocol.CmdMailboxOpen ||
		!bytes.Contains(out[0].Payload, binary.LittleEndian.AppendUint64(nil, m.ID)) {
		t.Fatalf("original-shaped mailbox list missing mail: %+v %v", out, err)
	}
	body := binary.LittleEndian.AppendUint32(nil, 1)
	body = binary.LittleEndian.AppendUint64(body, m.ID)
	body = binary.LittleEndian.AppendUint16(body, 0)
	if _, _, err := replay.collect(ctx, peer, at, body); err == nil {
		t.Fatal("another role could collect the original attachment")
	}
	rev = f.store.Database().Revision()
	badBag := replay
	badBag.bag.Slots = nil
	if _, _, err := badBag.collect(ctx, role, at, body); err == nil || f.store.Database().Revision() != rev {
		t.Fatal("unmapped bag consumed the stored mail")
	}
	var saved storage.Character
	if combined == nil {
		saved, out, err = replay.collect(ctx, role, at, body)
		if err != nil || len(out) != 2 || out[0].ID != 14 || out[1].ID != protocol.CmdMailboxAttachments {
			t.Fatalf("native ordinary attachment path failed: %+v %v", out, err)
		}
	} else {
		// Fixture claim remains offline. Check that even its known sidecar
		// ID cannot be used as a production/world CMD680 claim.
		combined.pixelOpenView = view
		combined.pixelOpenView.coldTrial = true
		combined.pixelOpenedDay = dayAt(at)
		if who, ok := combined.pixelTrialScope(at); !ok || who != owner {
			t.Fatal("the 617 reward outlived the 4165 clock but was incorrectly disabled")
		}
		rejectPlan, err := combined.handleEventCommand(ctx, protocol.CmdEventAction, request, at)
		if err != nil || len(rejectPlan) != 1 || rejectPlan[0].Payload[0] != 0 {
			t.Fatal("fixture record ID was accidentally exposed on the stock client route")
		}
		list, err := combined.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, at)
		if err != nil || len(list) != 2 || list[0].Payload[0] != 2 ||
			!bytes.Contains(list[0].Payload, []byte("Arcade Legend Online")) {
			t.Fatalf("paired 617 reward missing from shared inbox: %v", err)
		}
		mixed := binary.LittleEndian.AppendUint32(nil, 2)
		mixed = binary.LittleEndian.AppendUint64(mixed, walletMailID)
		mixed = binary.LittleEndian.AppendUint64(mixed, m.ID)
		mixed = append(mixed, 0, 0)
		others := *combined
		others.role = peer
		if _, err := others.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, mixed, at); err == nil {
			t.Fatal("same account's second role took the mixed mail")
		}
		keep := combined.loot.BagRules
		combined.loot.BagRules.Slots = nil
		if p, err := combined.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, mixed, at); err == nil ||
			len(p) != 0 || f.store.Database().Revision() != rev {
			t.Fatal("failed Pixel bag placement committed the already staged wallet")
		}
		combined.loot.BagRules = keep
		for i := range 2 {
			p, err := combined.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, mixed, at)
			wantWallet, _ := wisdomWalletPacket(1000)
			if err != nil || len(p) != 3 || p[0].ID != 14 || !bytes.Equal(p[1].Payload, wantWallet.Payload) ||
				p[2].ID != protocol.CmdMailboxAttachments || (i == 1 && rev != f.store.Database().Revision()) {
				t.Fatalf("mixed inbox did not commit exactly once: %v", err)
			}
			rev = f.store.Database().Revision()
		}
		saved = combined.role
	}
	bag, err := inventory.ReadBag(saved.State)
	if err != nil || len(bag.Items) != 1 || bag.Items[0].Template != 50081934 || bag.Items[0].Amount != 1 {
		t.Fatalf("original item missing from ordinary bag: %+v %v", bag, err)
	}
	rev = f.store.Database().Revision()
	again, _, err := replay.collect(ctx, role, at, body)
	if err != nil || !bytes.Equal(again.State, saved.State) || f.store.Database().Revision() != rev {
		t.Fatal("ordinary attachment replay duplicated or modified the item")
	}
	if _, pending, err := f.store.ReadPixelKillMissionMail(ctx, owner, prize, at); err != nil || pending {
		t.Fatal("collected attachment remained in the pending mailbox list")
	}
	fresh, err := unpaired.withKillMissionClaim(binding)
	if err != nil {
		t.Fatal(err)
	}
	p, err := fresh.prime(ctx, f.store, owner, dayAt(at), at)
	s, frameErr := protocol.DecodePixelSnapshot(p.Payload)
	row, rowErr := s.Mission(protocol.PixelLimitedMission, 2)
	if err != nil || frameErr != nil || rowErr != nil || row != (protocol.PixelMissionRow{Progress: 1500, State: 1}) {
		t.Fatalf("reopening the paired candidate lost its claimed row: %+v %v / %v / %v", row, err, frameErr, rowErr)
	}
}
