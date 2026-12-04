package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func blitzMissionClaimBody(tab, id uint32) []byte {
	p := binary.LittleEndian.AppendUint32(nil, protocol.EventIDNewCharacterPass)
	p = binary.LittleEndian.AppendUint32(p, 4)
	p = binary.LittleEndian.AppendUint32(p, tab)
	return binary.LittleEndian.AppendUint32(p, id)
}

// Deliberately put attendance last, reverse the other rows and give the
// packet independent sentinel bytes. This is not a client capture.
func setBlitzFixtureMissionRows(body []byte, p events.LegacyPassProgress, when events.LegacyPassPeriod) {
	for i, id := range p.Assignments["daily random mission/"+when.Day] {
		body[29+16*(2-i)] = byte(id)
	}
	for i, id := range p.Assignments["weekly random mission/"+when.Week] {
		body[77+16*(3-i)] = byte(id)
	}
	body[141] = 1
	binary.LittleEndian.PutUint32(body[269:273], 1)
	binary.LittleEndian.PutUint32(body[653:657], 22)
}

func TestBlitzNativeLevelClaimAndAtomicStatus(t *testing.T) {
	f := newPassFlowFixture(t, 802)
	ctx := context.Background()
	owner := f.role(t, "BlitzLevel", 2, 5)
	peer := f.role(t, "BlitzPeer", 2, 5)
	buyer := f.role(t, "BlitzPermit", 0, 5, inventory.BagItem{Slot: 65, Template: 10327821, Amount: 1})
	start := f.flow.Season.Starts.Add(9 * time.Hour)
	final := start.Add(5 * 24 * time.Hour)
	if _, err := f.store.SelectBlitzPassCharacter(ctx, f.flow, f.account, owner.ID, start); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		if _, err := f.store.RecordBlitzPassLogin(ctx, f.flow, f.account, owner.ID, start.Add(time.Duration(i)*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	when, err := f.flow.Season.Periods(f.flow.Rules, final)
	if err != nil {
		t.Fatal(err)
	}
	p, gain, err := f.store.ClaimBlitzPassMissionXP(ctx, f.flow, f.account, owner.ID, final, when, true, 1)
	if err != nil || gain != 2000 || p.Level(f.flow.Rules) != 7 {
		t.Fatalf("real source thresholds or attendance did not match: %d %v", gain, err)
	}
	body := bytes.Repeat([]byte{0xcc}, protocol.NewCharacterPassStatusBytes)
	setBlitzFixtureMissionRows(body, p, when)
	base := legacyPassStatusBase{f.account, owner.ID, f.flow.Source, when, body}
	raw := func(s string) []byte {
		t.Helper()
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	single := raw("220300000000000005000000")
	freeAll := raw("22030000000000000000000000000000")
	paid := raw("220300000100000001000000")
	reject := func(flow storage.LegacyPassFlow, b legacyPassStatusBase, actor int64, cmd uint16, req []byte) {
		t.Helper()
		before := f.store.Database().Revision()
		out, n, err := planCandidateBlitzLevelClaim(ctx, f.store, flow, f.account, actor, final, b, cmd, req)
		if err == nil || n != 0 || len(out) != 0 || f.store.Database().Revision() != before {
			t.Fatalf("rejected level claim committed or returned success: %v, %d %+v", err, n, out)
		}
	}
	reject(f.flow, base, owner.ID, 681, single)
	reject(f.flow, base, owner.ID, 680, raw("220300000200000000000000"))
	reject(f.flow, base, owner.ID, 680, raw("220300000000000029000000"))
	reject(f.flow, base, owner.ID, 680, raw("220300000000000008000000"))
	reject(f.flow, base, owner.ID, 680, raw("22030000000000000000000001000000"))
	reject(f.flow, base, owner.ID, 680, paid)
	peerBase := base
	peerBase.actor = peer.ID
	reject(f.flow, peerBase, peer.ID, 680, single)
	badBase := base
	badBase.body = bytes.Clone(base.body)
	badBase.body[141] = 0 // Native weekly attendance row missing.
	reject(f.flow, badBase, owner.ID, 680, freeAll)
	badSource := f.flow
	badSource.Items = make(map[uint32]catalog.LegacyPassItem, len(f.flow.Items))
	for id, item := range f.flow.Items {
		badSource.Items[id] = item
	}
	delete(badSource.Items, 590704065) // The fifth attachment would fail after staging four.
	reject(badSource, base, owner.ID, 680, freeAll)

	apply := func(req []byte, created int) protocol.NewCharacterPassStatus {
		t.Helper()
		out, n, err := planCandidateBlitzLevelClaim(ctx, f.store, f.flow, f.account, owner.ID, final, base, 680, req)
		if err != nil || n != created || len(out) != 2 || out[0].Kind != 1 || out[0].ID != 680 ||
			len(out[0].Payload) != 45 || out[0].Payload[0] != 1 || binary.LittleEndian.Uint32(out[0].Payload[1:]) != 802 ||
			out[1].Kind != 0 || out[1].ID != 2104 {
			t.Fatalf("wrong 802 claim result: %d %v %+v", n, err, out)
		}
		s, err := protocol.DecodeNewCharacterPassStatus(out[1].Payload)
		if err != nil || s.LevelValue != 7 || s.SelectedRoleNode() != 0xcccccccc {
			t.Fatalf("bad status or opaque fields changed: %v", err)
		}
		return s
	}
	checkFlag := func(s protocol.NewCharacterPassStatus, track, slot byte, want bool) {
		t.Helper()
		v := s.FirstFlags[slot]
		if track == 1 {
			v = s.LastFlags[slot]
		}
		var expected byte
		if want {
			expected = 1
		}
		if v != expected {
			t.Fatalf("wrong claim flag %d/%d: %d", track, slot, v)
		}
	}
	s := apply(single, 1)
	checkFlag(s, 0, 5, true)
	checkFlag(s, 0, 4, false)
	checkFlag(s, 1, 5, false)
	s = apply(freeAll, 6)
	for slot := byte(1); slot <= 7; slot++ {
		checkFlag(s, 0, slot, true)
		checkFlag(s, 1, slot, false)
	}
	checkFlag(s, 0, 8, false)
	before := f.store.Database().Revision()
	apply(freeAll, 0)
	if f.store.Database().Revision() != before {
		t.Fatal("retry wrote additional state")
	}
	if _, ok, err := f.store.ActivateBlitzPass(ctx, f.flow, f.account, buyer.ID, final, f.bag.ConsumeOwned(65)); !ok || err != nil {
		t.Fatalf("original paid permit failed: %v", err)
	}
	s = apply(paid, 1)
	checkFlag(s, 1, 1, true)
	checkFlag(s, 1, 2, false)
	reject(f.flow, peerBase, peer.ID, 680, single)
	mails, err := f.store.PendingLegacyPassRewards(ctx, f.flow, f.account, owner.ID, final)
	if err != nil || len(mails) != 8 {
		t.Fatalf("expected seven free/one paid pending attachments: %d %v", len(mails), err)
	}
	want := map[uint32]uint32{590704064: 6, 590704065: 1, 590704071: 1}
	for _, mail := range mails {
		if mail.Recipient != owner.ID || mail.Reward.Amount != 1 || want[mail.Reward.Template] == 0 {
			t.Fatalf("wrong source attachment: %+v", mail)
		}
		want[mail.Reward.Template]--
	}
	other, err := f.store.PendingLegacyPassRewards(ctx, f.flow, f.account, peer.ID, final)
	if err != nil || len(other) != 0 {
		t.Fatalf("another role saw the attachments: %d %v", len(other), err)
	}
}

func TestBlitzStatusReflectsMissionClaimAndOnlyShowsBoundRole(t *testing.T) {
	f := newPassFlowFixture(t, 802)
	ctx := context.Background()
	owner := f.role(t, "BlitzView", 2, 5)
	peer := f.role(t, "BlitzOther", 2, 5)
	buyer := f.role(t, "BlitzPaid", 0, 5, inventory.BagItem{Slot: 65, Template: 10327821, Amount: 1})
	start := f.flow.Season.Starts.Add(9 * time.Hour)
	final := start.Add(5 * 24 * time.Hour)
	baseAt := func(c storage.Character, now time.Time) legacyPassStatusBase {
		t.Helper()
		when, err := f.flow.Season.Periods(f.flow.Rules, now)
		if err != nil {
			t.Fatal(err)
		}
		return legacyPassStatusBase{c.AccountID, c.ID, c.ConfigVersion, when, bytes.Repeat([]byte{0xc7}, protocol.NewCharacterPassStatusBytes)}
	}
	before := baseAt(owner, start)
	if n, err := projectCandidateBlitzPassStatus(ctx, f.store, f.flow, f.account, owner.ID, start, before); !errors.Is(err, events.ErrLegacyPassUnbound) || n.ID != 0 {
		t.Fatal("unbound role was given a pass status")
	}
	if _, ok, err := f.store.ActivateBlitzPass(ctx, f.flow, f.account, buyer.ID, start, f.bag.ConsumeOwned(65)); !ok || err != nil {
		t.Fatalf("could not consume source permit: %v", err)
	}
	if _, err := f.store.SelectBlitzPassCharacter(ctx, f.flow, f.account, owner.ID, start); err != nil {
		t.Fatal(err)
	}
	before = baseAt(owner, start)
	p, err := f.store.ReadBlitzPassProgress(ctx, f.flow, f.account, owner.ID, start)
	if err != nil {
		t.Fatal(err)
	}
	setBlitzFixtureMissionRows(before.body, p, before.period)
	if _, gain, err := applyCandidateBlitzMissionClaim(ctx, f.store, f.flow, f.account, owner.ID, start, before, 681, blitzMissionClaimBody(1, 1)); !errors.Is(err, events.ErrBlitzMissionClaim) || gain != 0 {
		t.Fatal("weekly EXP was awarded before attendance")
	}
	for _, id := range []string{"palace-1", "palace-1", "palace-2", "palace-3"} {
		if _, err := f.store.RecordBlitzPassClear(ctx, f.flow, f.account, owner.ID, start, id, events.LegacyPassClear{DungeonID: 100000002}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 6 {
		if _, err := f.store.RecordBlitzPassLogin(ctx, f.flow, f.account, owner.ID, start.Add(time.Duration(i)*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	base := baseAt(owner, final)
	p, err = f.store.ReadBlitzPassProgress(ctx, f.flow, f.account, owner.ID, final)
	if err != nil {
		t.Fatal(err)
	}
	setBlitzFixtureMissionRows(base.body, p, base.period)
	ready, err := projectCandidateBlitzPassStatus(ctx, f.store, f.flow, f.account, owner.ID, final, base)
	if err != nil || binary.LittleEndian.Uint32(ready.Payload[3:7]) != 0 ||
		binary.LittleEndian.Uint32(ready.Payload[145:149]) != 6 || binary.LittleEndian.Uint32(ready.Payload[149:153]) != 1 {
		t.Fatalf("six days must show claimable 6/6 without EXP: %v", err)
	}
	var wg sync.WaitGroup
	results := make(chan uint32, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, gain, err := applyCandidateBlitzMissionClaim(ctx, f.store, f.flow, f.account, owner.ID, final, base, 681, blitzMissionClaimBody(1, 1))
			if (err == nil && gain != 2000) || (err != nil && (!errors.Is(err, events.ErrBlitzMissionClaim) || gain != 0)) {
				t.Errorf("wrong XP or duplicate result: %d %v", gain, err)
			}
			results <- gain
		}()
	}
	wg.Wait()
	close(results)
	var total uint32
	for gain := range results {
		total += gain
	}
	if total != 2000 {
		t.Fatalf("concurrent native claims awarded %d EXP", total)
	}
	for _, pair := range [][2]uint32{{0, 1}, {1, 2}} {
		mail, ok, err := f.store.EnqueueLegacyPassReward(ctx, f.flow, f.account, owner.ID, final, pair[0], pair[1])
		if err != nil || !ok || mail.Reward.Track != pair[0] || mail.Reward.Slot != pair[1] {
			t.Fatalf("could not enqueue exact track %v: %+v %v", pair, mail, err)
		}
	}
	original := bytes.Clone(base.body)
	rev := f.store.Database().Revision()
	n, err := projectCandidateBlitzPassStatus(ctx, f.store, f.flow, f.account, owner.ID, final, base)
	if err != nil || n.ID != protocol.NotiNewCharacterPass || n.Kind != 0 {
		t.Fatalf("invalid 802 candidate notification: %+v %v", n, err)
	}
	want := bytes.Clone(original)
	binary.LittleEndian.PutUint16(want[1:3], 7)
	binary.LittleEndian.PutUint32(want[3:7], 2000)
	clear(want[1758:1798])
	clear(want[1858:1898])
	want[1758], want[1859] = 1, 1
	for i := range 3 {
		start := 29 + 16*i
		clear(want[start+4 : start+12])
	}
	for i := range 5 {
		start := 77 + 16*i
		clear(want[start+4 : start+12])
	}
	binary.LittleEndian.PutUint32(want[145:149], 6)
	binary.LittleEndian.PutUint32(want[149:153], 2)
	binary.LittleEndian.PutUint32(want[273:277], 1)
	binary.LittleEndian.PutUint32(want[277:281], 1)
	binary.LittleEndian.PutUint32(want[657:661], 3)
	binary.LittleEndian.PutUint32(want[661:665], 1)
	if !bytes.Equal(n.Payload, want) || !bytes.Equal(base.body, original) || f.store.Database().Revision() != rev {
		t.Fatal("802 level/flags were wrong, the unrelated 802 status changed, or projection wrote the store")
	}
	if n, err := projectCandidateBlitzPassStatus(ctx, f.store, f.flow, f.account, peer.ID, final, baseAt(peer, final)); !errors.Is(err, events.ErrLegacyPassUnbound) || n.ID != 0 {
		t.Fatal("same-account unselected role received the bound role's state")
	}
	if n, err := projectCandidateBlitzPassStatus(ctx, f.store, f.flow, f.account, owner.ID, final, before); err == nil || n.ID != 0 {
		t.Fatal("earlier day baseline passed validation")
	}
	if _, gain, err := applyCandidateBlitzMissionClaim(ctx, f.store, f.flow, f.account, owner.ID, final, before, 681, blitzMissionClaimBody(1, 1)); err == nil || gain != 0 {
		t.Fatal("stale day view authorized a claim")
	}
	missing := base
	missing.body = bytes.Clone(base.body)
	missing.body[141] = 0
	if n, err := projectCandidateBlitzPassStatus(ctx, f.store, f.flow, f.account, owner.ID, final, missing); err == nil || n.ID != 0 {
		t.Fatal("missing assigned attendance row was silently created")
	}
	if _, _, err := f.store.CommitCharacterEvent(ctx, f.account, owner.ID, f.flow.Source, "view-test-profile", "test",
		func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, err := inventory.ReadBag(c.State)
			if err != nil {
				return nil, nil, err
			}
			state, err := inventory.SaveBag(json.RawMessage(`{"level":100,"advancement":1}`), bag)
			return state, json.RawMessage(`{}`), err
		}); err != nil {
		t.Fatal(err)
	}
	if n, err := projectCandidateBlitzPassStatus(ctx, f.store, f.flow, f.account, owner.ID, final, base); !errors.Is(err, events.ErrLegacyPassProfile) || n.ID != 0 {
		t.Fatal("changed profile kept receiving the original Blitz status")
	}
}
