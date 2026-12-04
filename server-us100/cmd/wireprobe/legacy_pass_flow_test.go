package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func TestLegacyPassBlitzCMD1832DoesNotWriteAdventure(t *testing.T) {
	ctx := context.Background()
	ws, _, _ := setupAdventureTestEnv(t, 100, 5)
	before := ws.characters.Store.Database().Revision()
	validBlitz := []byte{0x23, 0x22, 0x03, 0x00, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	plan, meta, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureTutorial, validBlitz, time.Now())
	if err != nil || len(plan) != 0 || meta["legacy_pass_disabled"] != true {
		t.Fatalf("Blitz action reached the wrong packet branch: %+v, %+v, %v", plan, meta, err)
	}
	for _, p := range [][]byte{nil, validBlitz[:12], append(slices.Clone(validBlitz), 1)} {
		if packets, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAradAdventureTutorial, p, time.Now()); err == nil || len(packets) != 0 {
			t.Fatal("malformed CMD1832 updated the tutorial")
		}
	}
	if ws.characters.Store.Database().Revision() != before {
		t.Fatal("disabled or malformed Blitz envelope touched the database")
	}
}

type passFlowFixture struct {
	store   *storage.Store
	account int64
	flow    storage.LegacyPassFlow
	bag     inventory.LegacyPassBag
}

func newPassFlowFixture(t *testing.T, event uint16) passFlowFixture {
	t.Helper()
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("source bundle with original pass reward and permit STKs required")
	}
	data, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	if err != nil {
		t.Fatal(err)
	}
	var release struct {
		Source struct {
			Checksum string `json:"checksum"`
		} `json:"source"`
		Rules map[uint16]catalog.LegacyPassRules           `json:"passes"`
		Items map[uint16]map[uint32]catalog.LegacyPassItem `json:"pass_items"`
	}
	if err = json.Unmarshal(data, &release); err != nil {
		t.Fatal(err)
	}
	r, items := release.Rules[event], release.Items[event]
	want := map[uint16]int{516: 39, 802: 19}[event]
	if r.Event != event || len(items) != want {
		t.Fatalf("expected %d authored pass %d items, got %d (source=%s)", want, event, len(items), bundle)
	}
	for _, item := range items {
		if item.OriginalExpiry == "" {
			t.Fatal("historical pass expiry was removed")
		}
	}
	bag, err := inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil || bag.Source != release.Source.Checksum {
		t.Fatalf("source bag rules not matched: %v", err)
	}
	parse := func(v string) time.Time {
		stamp, err := time.Parse(time.DateTime, v)
		if err != nil {
			t.Fatal(err)
		}
		return stamp
	}
	season := events.LegacyPassSeason{
		Event: event, Starts: parse(r.Control.OriginalStart), Ends: parse(r.Control.OriginalEnd),
		// 802 Tuesday 09:00 is published; 516 uses an explicit candidate
		// Thursday 06:00 week in this historical-only replay.
		WeeklyReset: time.Tuesday, ResetHourUTC: 9,
	}
	if event == 516 {
		season.WeeklyReset, season.ResetHourUTC = time.Thursday, 6
	}
	ctx := context.Background()
	s, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "passes.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := s.DevelopmentAccount(ctx, "isolated-legacy-pass")
	if err != nil {
		t.Fatal(err)
	}
	return passFlowFixture{s, account, storage.LegacyPassFlow{
		Rules: r, Season: season, Source: release.Source.Checksum, Items: items, ExpiryZone: time.UTC,
	}, inventory.LegacyPassBag{Rules: bag}}
}

func (f passFlowFixture) role(t *testing.T, name string, profession, adv byte, items ...inventory.BagItem) storage.Character {
	t.Helper()
	state, err := inventory.SaveBag(json.RawMessage(fmt.Sprintf("{\"level\":100,\"advancement\":%d}", adv)),
		inventory.Bag{Version: "ordinary-bag-v1", Items: items})
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.store.CreateCharacter(context.Background(), storage.Character{
		AccountID: f.account, Name: name, Profession: profession, ConfigVersion: f.flow.Source, State: state,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLegacyPassBlitzSelectionTasksAndOriginalPaidClaim(t *testing.T) {
	f := newPassFlowFixture(t, 802)
	ctx := context.Background()
	start := f.flow.Season.Starts.Add(9 * time.Hour)
	pass := f.role(t, "BlitzOwner", 2, 5)
	peer := f.role(t, "BlitzPeer", 2, 5)
	buyer := f.role(t, "BlitzBuyer", 0, 5, inventory.BagItem{Slot: 65, Template: 10327821, Amount: 2})
	if _, err := f.store.SelectBlitzPassCharacter(ctx, f.flow, f.account, buyer.ID, start); !errors.Is(err, events.ErrLegacyPassProfile) {
		t.Fatalf("wrong class + same advancement accepted: %v", err)
	}
	if _, err := f.store.SelectBlitzPassCharacter(ctx, f.flow, f.account, pass.ID, f.flow.Season.Ends); !errors.Is(err, events.ErrLegacyPassClosed) {
		t.Fatalf("closed season selection: %v", err)
	}
	if _, made, err := f.store.EnqueueLegacyPassReward(ctx, f.flow, f.account, pass.ID, start, 0, 1); made || !errors.Is(err, events.ErrLegacyPassUnbound) {
		t.Fatal("reward before role selection")
	}
	if _, applied, err := f.store.ActivateBlitzPass(ctx, f.flow, f.account, buyer.ID, start, f.bag.ConsumeOwned(66)); applied || err == nil {
		t.Fatal("activation without exact owned permit")
	}
	p, applied, err := f.store.ActivateBlitzPass(ctx, f.flow, f.account, buyer.ID, start, f.bag.ConsumeOwned(65))
	if !applied || err != nil || p.CharacterID != 0 || p.Tracks != 2 {
		t.Fatalf("paid-before-selection: %+v, %v, %v", p, applied, err)
	}
	if _, applied, err := f.store.ActivateBlitzPass(ctx, f.flow, f.account, buyer.ID, start, f.bag.ConsumeOwned(65)); applied || err != nil {
		t.Fatal("repeated activation wasn't idempotent")
	}
	left, err := f.store.LiveCharacter(f.account, buyer.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, _ := inventory.ReadBag(left.State)
	if len(bag.Items) != 1 || bag.Items[0].Template != 10327821 || bag.Items[0].Amount != 1 {
		t.Fatalf("activation spent the wrong permit quantity: %+v", bag.Items)
	}

	p, err = f.store.SelectBlitzPassCharacter(ctx, f.flow, f.account, pass.ID, start)
	period, _ := f.flow.Season.Periods(f.flow.Rules, start)
	mkey := catalog.NewCharacterPassSeasonGroup + "/" + period.Season
	if err != nil || p.CharacterID != pass.ID || p.Tracks != 2 || p.XP != 0 ||
		!p.Missions[mkey+"/1"].Awarded || len(p.Assignments["daily random mission/"+period.Day]) != 3 ||
		len(p.Assignments["weekly random mission/"+period.Week]) != 4 {
		t.Fatalf("invalid bound progress: %+v, %v", p, err)
	}
	weeklyRoster := slices.Clone(p.Assignments["weekly random mission/"+period.Week])
	if _, err := f.store.SelectBlitzPassCharacter(ctx, f.flow, f.account, peer.ID, start); !errors.Is(err, events.ErrLegacyPassUnbound) {
		t.Fatal("reselected an already bound pass")
	}
	clear := events.LegacyPassClear{DungeonID: 100000002}
	if _, err := f.store.RecordBlitzPassClear(ctx, f.flow, f.account, peer.ID, start, "peer", clear); !errors.Is(err, events.ErrLegacyPassUnbound) {
		t.Fatal("accepted another character's clear")
	}
	for _, id := range []string{"palace-1", "palace-1", "palace-2", "palace-3"} {
		p, err = f.store.RecordBlitzPassClear(ctx, f.flow, f.account, pass.ID, start, id, clear)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !p.Missions[mkey+"/22"].Awarded || p.Missions[mkey+"/22"].Count != 3 || p.XP != 0 {
		t.Fatalf("source Ghent mission or EXP is wrong: %+v", p.Missions)
	}
	for i := range 6 {
		at := start.Add(time.Duration(i) * 24 * time.Hour)
		for range 2 {
			p, err = f.store.RecordBlitzPassLogin(ctx, f.flow, f.account, pass.ID, at)
			if err != nil {
				t.Fatal(err)
			}
		}
		if p.Missions["weekly fixed mission/"+period.Week+"/1"].Count != uint32(i+1) {
			t.Fatal("retry login double-counted attendance")
		}
		if !slices.Equal(p.Assignments["weekly random mission/"+period.Week], weeklyRoster) {
			t.Fatal("weekly roster changed before reset")
		}
	}
	if p.XP != 0 || p.Missions["weekly fixed mission/"+period.Week+"/1"].Awarded {
		t.Fatal("attendance granted EXP before the native claim")
	}
	missionClaimAt := start.AddDate(0, 0, 5)
	missionClaimPeriod, _ := f.flow.Season.Periods(f.flow.Rules, missionClaimAt)
	p, gain, err := f.store.ClaimBlitzPassMissionXP(ctx, f.flow, f.account, pass.ID, missionClaimAt, missionClaimPeriod, true, 1)
	if err != nil || gain != 2000 || p.XP != 2000 || p.Level(f.flow.Rules) != 7 {
		t.Fatalf("wrong sourced attendance XP/level %d/%d, gain=%d: %v", p.XP, p.Level(f.flow.Rules), gain, err)
	}
	reset := start.AddDate(0, 0, 7)
	beforeReset, _ := f.flow.Season.Periods(f.flow.Rules, reset.Add(-time.Second))
	afterReset, _ := f.flow.Season.Periods(f.flow.Rules, reset)
	if beforeReset.Week != period.Week || afterReset.Week == period.Week {
		t.Fatal("Blitz weekly reset boundary is not Tuesday 09:00 UTC")
	}
	p, err = f.store.RecordBlitzPassLogin(ctx, f.flow, f.account, pass.ID, reset)
	if err != nil || p.Missions["weekly fixed mission/"+afterReset.Week+"/1"].Count != 1 || p.XP != 2000 {
		t.Fatalf("reset lost or regranted pass EXP: %+v, %v", p, err)
	}
	m, made, err := f.store.EnqueueLegacyPassReward(ctx, f.flow, f.account, pass.ID, reset, 1, 2)
	if err != nil || !made || m.Reward.Template != 590704072 || m.Reward.Title != "NewChrPass_lettertitle_000" || m.Recipient != pass.ID {
		t.Fatalf("wrong paid attachment: %+v, %v, %v", m, made, err)
	}
	if _, ok, err := f.store.CollectLegacyPassReward(ctx, f.flow, f.account, peer.ID, reset, 1, 2, f.bag.Grant); ok || !errors.Is(err, events.ErrLegacyPassClaim) {
		t.Fatal("foreign actor collected paid pass mail")
	}
	wantRevision := f.store.Database().Revision()
	for actor, want := range map[int64][]storage.LegacyPassRewardMail{pass.ID: {m}, peer.ID: nil} {
		pending, err := f.store.PendingLegacyPassRewards(ctx, f.flow, f.account, actor, reset)
		if err != nil || !slices.Equal(pending, want) {
			t.Fatalf("Blitz mail list for %d = %+v, %v", actor, pending, err)
		}
	}
	if f.store.Database().Revision() != wantRevision {
		t.Fatal("listing Blitz mail persisted a change")
	}
	out, collected, err := f.store.CollectLegacyPassReward(ctx, f.flow, f.account, pass.ID, reset, 1, 2, f.bag.Grant)
	if err != nil || !collected {
		t.Fatalf("could not collect exact paid attachment: %v", err)
	}
	bag, _ = inventory.ReadBag(out.State)
	if len(bag.Items) != 1 || bag.Items[0].Template != 590704072 || bag.Items[0].Amount != 1 {
		t.Fatalf("wrong paid bag item: %+v", bag.Items)
	}
	if pending, err := f.store.PendingLegacyPassRewards(ctx, f.flow, f.account, pass.ID, reset); err != nil || len(pending) != 0 {
		t.Fatalf("collected Blitz mail still pending: %+v, %v", pending, err)
	}
	_, _, err = f.store.CommitCharacterEvent(ctx, f.account, pass.ID, f.flow.Source, "change-test-profile", "test",
		func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			next, err := inventory.SaveBag(json.RawMessage(`{"level":100,"advancement":1}`), bag)
			return next, json.RawMessage("{}"), err
		})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.RecordBlitzPassClear(ctx, f.flow, f.account, pass.ID, reset, "after-profile-change", clear); !errors.Is(err, events.ErrLegacyPassProfile) {
		t.Fatal("class change no longer satisfied the original profile but still earned progress")
	}
	if _, made, err := f.store.EnqueueLegacyPassReward(ctx, f.flow, f.account, pass.ID, reset, 0, 1); made || !errors.Is(err, events.ErrLegacyPassProfile) {
		t.Fatal("class change bypassed the original profile at claim time")
	}
}

func TestLegacyPassAradStoredPlanAndAtomicMailDelivery(t *testing.T) {
	f := newPassFlowFixture(t, 516)
	ctx := context.Background()
	start := f.flow.Season.Starts
	var full []inventory.BagItem
	for slot := uint16(65); slot <= 120; slot++ {
		full = append(full, inventory.BagItem{Slot: slot, Template: 10338251, Amount: 1})
	}
	owner := f.role(t, "AradOwner", 2, 5, full...)
	peer := f.role(t, "AradPeer", 2, 5)
	clock, _ := f.flow.Season.Periods(f.flow.Rules, start)
	plan := []events.LegacyPassAssignment{{Group: "normal mission", ID: 2, Period: clock.Week}}
	for _, id := range []string{"story-1", "story-1", "story-2", "story-3"} {
		p, err := f.store.RecordAradPassClear(ctx, f.flow, f.account, owner.ID, start, id, plan, events.LegacyPassClear{
			DungeonID: 1, Scenario: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if id == "story-3" && p.XP != 100 {
			t.Fatalf("wrong original scenario EXP: %+v", p)
		}
	}
	if _, err := f.store.RecordAradPassClear(ctx, f.flow, f.account, owner.ID, start, "change",
		[]events.LegacyPassAssignment{{Group: "normal alter mission", ID: 17, Period: clock.Week}},
		events.LegacyPassClear{DungeonID: 1, Proper: true}); err == nil {
		t.Fatal("unapproved changed Arad plan accepted")
	}
	if _, made, err := f.store.EnqueueLegacyPassReward(ctx, f.flow, f.account, owner.ID, start, 1, 1); made || !errors.Is(err, events.ErrLegacyPassClaim) {
		t.Fatal("locked track reward was claimable")
	}
	mail, made, err := f.store.EnqueueLegacyPassReward(ctx, f.flow, f.account, owner.ID, start, 0, 1)
	if err != nil || !made || mail.Reward.Template != 10338217 {
		t.Fatalf("wrong free attachment %+v, %v", mail, err)
	}
	if _, made, err := f.store.EnqueueLegacyPassReward(ctx, f.flow, f.account, peer.ID, start, 0, 1); made || !errors.Is(err, events.ErrLegacyPassClaim) {
		t.Fatal("account reward was enqueued twice via another actor")
	}
	if _, delivered, err := f.store.CollectLegacyPassReward(ctx, f.flow, f.account, owner.ID, start, 0, 1, f.bag.Grant); delivered || err == nil {
		t.Fatal("successful delivery to a full inventory")
	}
	untouched, err := f.store.LiveCharacter(f.account, owner.ID)
	if err != nil || !bytes.Equal(untouched.State, owner.State) {
		t.Fatal("failed delivery mutated the inventory")
	}
	_, _, err = f.store.CommitCharacterEvent(ctx, f.account, owner.ID, f.flow.Source, "clear-test-slot", "test",
		func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			next, err := f.bag.ConsumeOwned(65)(c, f.flow.Items[10338251])
			return next, json.RawMessage("{}"), err
		})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	outcomes := make(chan bool, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, delivered, err := f.store.CollectLegacyPassReward(ctx, f.flow, f.account, owner.ID, start, 0, 1, f.bag.Grant)
			if err != nil {
				t.Errorf("concurrent claim failed: %v", err)
			}
			outcomes <- delivered
		}()
	}
	wg.Wait()
	close(outcomes)
	total := 0
	for got := range outcomes {
		if got {
			total++
		}
	}
	loaded, _ := f.store.LiveCharacter(f.account, owner.ID)
	bag, _ := inventory.ReadBag(loaded.State)
	if total != 1 || len(bag.Items) != len(full) || !slices.ContainsFunc(bag.Items, func(i inventory.BagItem) bool {
		return i.Slot == 65 && i.Template == 10338217 && i.Amount == 1
	}) {
		t.Fatalf("non-atomic or incorrect delivery: %d, %+v", total, bag.Items)
	}
	rescheduled := f.flow
	rescheduled.Season.Starts = start.AddDate(4, 0, 0)
	rescheduled.Season.Ends = start.AddDate(4, 0, 7)
	if _, made, err = f.store.EnqueueLegacyPassReward(ctx, rescheduled, f.account, owner.ID, rescheduled.Season.Starts, 0, 1); made || err == nil {
		t.Fatal("rescheduling the event unexpectedly extended the expired original item")
	}
}

func TestLegacyPassAradNativeClaimRowsAndBatchRollback(t *testing.T) {
	f := newPassFlowFixture(t, 516)
	ctx := context.Background()
	now := f.flow.Season.Starts
	owner := f.role(t, "BatchOwner", 2, 5)
	peer := f.role(t, "BatchPeer", 2, 5)
	when, err := f.flow.Season.Periods(f.flow.Rules, now)
	if err != nil {
		t.Fatal(err)
	}
	setLevel := func(level uint32, unlock bool) {
		t.Helper()
		if _, _, _, err = f.store.MutateLegacyPass(ctx, f.account, owner.ID, f.flow.Source, when.Season, "", f.flow.Rules,
			func(p *events.LegacyPassProgress) (catalog.LegacyPassReward, error) {
				p.XP = f.flow.Rules.Levels[level-1].XP
				if unlock {
					return catalog.LegacyPassReward{}, p.Unlock(f.flow.Rules, 1)
				}
				return catalog.LegacyPassReward{}, nil
			}, nil); err != nil {
			t.Fatal(err)
		}
	}
	claim := func(flow storage.LegacyPassFlow, actor int64, track, index uint32) ([]storage.LegacyPassRewardMail, int, error) {
		t.Helper()
		var request [16]byte
		binary.LittleEndian.PutUint32(request[:], 516)
		binary.LittleEndian.PutUint32(request[4:], track)
		binary.LittleEndian.PutUint32(request[8:], index)
		intent, err := protocol.DecodeAradPassClaimIntent(680, request[:])
		if err != nil {
			t.Fatal(err)
		}
		return f.store.EnqueueAradPassClaims(ctx, flow, f.account, actor, now, intent.Track, intent.Level)
	}
	setLevel(3, false)
	if _, n, err := claim(f.flow, owner.ID, 1, 0); n != 0 || !errors.Is(err, events.ErrLegacyPassClaim) {
		t.Fatal("batch bypassed Plus entitlement")
	}
	if _, n, err := claim(f.flow, owner.ID, 0, 2); n != 0 || !errors.Is(err, events.ErrLegacyPassClaim) {
		t.Fatal("native index 2 was mistaken for Free slot 2")
	}
	incomplete := f.flow
	incomplete.Items = make(map[uint32]catalog.LegacyPassItem, len(f.flow.Items))
	for id, item := range f.flow.Items {
		if id != 10338219 { // level 3, the second row after the valid level 1 reward
			incomplete.Items[id] = item
		}
	}
	rev := f.store.Database().Revision()
	if pending, n, err := claim(incomplete, owner.ID, 0, 0); err == nil || n != 0 || len(pending) != 0 {
		t.Fatal("partially valid batch was committed")
	}
	if pending, err := f.store.PendingLegacyPassRewards(ctx, f.flow, f.account, owner.ID, now); err != nil || len(pending) != 0 ||
		f.store.Database().Revision() != rev {
		t.Fatalf("failed transaction left mail or a claim: %+v, %v", pending, err)
	}
	row, n, err := claim(f.flow, owner.ID, 0, 3)
	if err != nil || n != 1 || len(row) != 1 || row[0].Reward.Slot != 2 || row[0].Reward.Template != 10338219 {
		t.Fatalf("native Free level 3 resolved to wrong EVT row: %+v, %d, %v", row, n, err)
	}
	other, n, err := claim(f.flow, peer.ID, 0, 0)
	if err != nil || n != 1 || len(other) != 1 || other[0].Reward.Slot != 1 || other[0].Reward.Template != 10338217 {
		t.Fatalf("sibling batch leaked/deduplicated the wrong row: %+v, %d, %v", other, n, err)
	}
	rev = f.store.Database().Revision()
	if replay, n, err := claim(f.flow, owner.ID, 0, 0); err != nil || n != 0 || !slices.Equal(replay, row) ||
		rev != f.store.Database().Revision() {
		t.Fatalf("replay mutated or disclosed peer mail: %+v, %d, %v", replay, n, err)
	}
	setLevel(4, true)
	plus, n, err := claim(f.flow, owner.ID, 1, 0)
	if err != nil || n != 2 || len(plus) != 2 || plus[0].Reward.Template != 10338218 || plus[1].Reward.Template != 10338220 {
		t.Fatalf("Plus batch didn't commit only the eligible source rewards: %+v, %d, %v", plus, n, err)
	}
	if received, got, err := f.store.CollectLegacyPassReward(ctx, f.flow, f.account, owner.ID, now, 1, 1, f.bag.Grant); err != nil || !got {
		t.Fatalf("no transactional delivery from batch: %+v, %v", received, err)
	}
	if pending, err := f.store.PendingLegacyPassRewards(ctx, f.flow, f.account, owner.ID, now); err != nil ||
		!slices.Equal(pending, []storage.LegacyPassRewardMail{row[0], plus[1]}) {
		t.Fatalf("pending same-role attachments mismatch: %+v, %v", pending, err)
	}
}
