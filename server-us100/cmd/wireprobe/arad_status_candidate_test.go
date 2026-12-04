package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func TestAradStatusProjectsCommittedSourceRowsWithoutWriting(t *testing.T) {
	f := newRoyalFixture(t)
	ctx := context.Background()
	owner := f.role(t, "StatusA", 0, 4)
	peer := f.role(t, "StatusB", 1, 4)
	now := f.flow.Season.Starts.Add(time.Hour)
	when, err := f.flow.Season.Periods(f.flow.Rules, now)
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte{0xc7}, protocol.AradPassStatusBytes)
	// Two matching rows and two unrelated rows (one overwrites a sentinel
	// in each array). The actual order of the base must survive unchanged.
	copy(payload[34:41], []byte{2, 9, 9, 0x11, 0x12, 0x21, 0x22})
	copy(payload[48:55], []byte{9, 8, 8, 0x31, 0x32, 0x41, 0x42})
	copy(payload[252:259], []byte{1, 7, 7, 0x51, 0x52, 0x61, 0x62})
	copy(payload[259:266], []byte{10, 6, 6, 0x71, 0x72, 0x81, 0x82})
	base := legacyPassStatusBase{account: f.account, actor: owner.ID, source: f.flow.Source, period: when, body: payload}
	baseline := bytes.Clone(payload)
	project := func(c storage.Character, base legacyPassStatusBase, at time.Time) []byte {
		t.Helper()
		rev := f.store.Database().Revision()
		n, err := projectCandidateAradPassStatus(ctx, f.store, f.flow, c.AccountID, c.ID, at, base)
		if err != nil || n.ID != protocol.NotiAradPassMain || n.Kind != 0 || len(n.Payload) != protocol.AradPassStatusBytes ||
			f.store.Database().Revision() != rev {
			t.Fatalf("wrong/side-effectful 516 notification: header=%d/%d err=%v", n.Kind, n.ID, err)
		}
		return n.Payload
	}
	start := project(owner, base, now)
	if start[4] != 1 || binary.LittleEndian.Uint32(start[5:9]) != 0 || start[35] != 9 || start[253] != 7 {
		t.Fatal("empty store did not use level one or wrote unassigned mission progress")
	}
	plan := []events.LegacyPassAssignment{{Group: "normal mission", ID: 2, Period: when.Week}}
	for _, id := range []string{"first", "first", "second", "third"} {
		if _, err := f.store.RecordAradPassClear(ctx, f.flow, f.account, owner.ID, now, id, plan, events.LegacyPassClear{DungeonID: 1, Scenario: true}); err != nil {
			t.Fatal(err)
		}
	}
	unlockTestRoyal(t, f, owner, now, 1)
	unlockTestRoyal(t, f, owner, now, events.AradRoyalTrack)
	if _, err := f.store.SelectRoyalAradPassCharacter(ctx, f.flow, f.account, owner.ID, 0, owner.ID, now); err != nil {
		t.Fatal(err)
	}
	for i := range 100 {
		if _, err := f.store.RecordRoyalAradPassClear(ctx, f.flow, f.account, owner.ID, now, fmt.Sprintf("r-%d", i), events.LegacyPassClear{DungeonID: 1, Proper: true}); err != nil {
			t.Fatal(err)
		}
	}
	partial := project(owner, base, now)
	if partial[4] != 2 || binary.LittleEndian.Uint32(partial[5:9]) != 700 ||
		binary.LittleEndian.Uint16(partial[35:37]) != 3 || binary.LittleEndian.Uint16(partial[253:255]) != 100 {
		t.Fatal("normal or royal progress did not convert into the correct count and cumulative EXP")
	}
	if _, _, _, err := f.store.MutateLegacyPass(ctx, f.account, owner.ID, f.flow.Source, when.Season, "projection-level-three-fixture", f.flow.Rules,
		func(p *events.LegacyPassProgress) (catalog.LegacyPassReward, error) {
			p.XP = f.flow.Rules.Levels[2].XP + 41
			return catalog.LegacyPassReward{}, nil
		}, nil); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]uint32{{0, 3}, {1, 2}} {
		rows, n, err := f.store.EnqueueAradPassClaims(ctx, f.flow, f.account, owner.ID, now, pair[0], pair[1])
		if err != nil || n != 1 || len(rows) != 1 || rows[0].Reward.Slot != 2-pair[0] {
			t.Fatalf("original display level %v did not map to the source slot: %+v %v", pair, rows, err)
		}
	}
	want := bytes.Clone(payload)
	want[4] = 3
	binary.LittleEndian.PutUint32(want[5:9], 1241)
	binary.LittleEndian.PutUint16(want[35:37], 3)
	binary.LittleEndian.PutUint16(want[253:255], 100)
	clear(want[450:475])
	clear(want[550:575])
	clear(want[650:655])
	want[451], want[550] = 1, 1
	if got := project(owner, base, now); !bytes.Equal(got, want) {
		t.Fatal("the projected packet wrote the wrong values or changed unrelated bytes")
	}
	if !bytes.Equal(payload, baseline) {
		t.Fatal("projection mutated its baseline")
	}
	peerBase := base
	peerBase.actor = peer.ID
	copy(want[253:255], payload[253:255])
	if got := project(peer, peerBase, now); !bytes.Equal(got, want) {
		t.Fatal("same-account view lost claimed flags or projected the selected actor's Royal rows")
	}
	for _, bad := range []struct {
		name string
		role storage.Character
		base legacyPassStatusBase
		at   time.Time
	}{
		{"mismatched actor", peer, base, now},
		{"stale fixture", owner, base, now.AddDate(0, 0, 7)},
		{"expired season", owner, base, f.flow.Season.Ends},
		{"truncated baseline", owner, legacyPassStatusBase{f.account, owner.ID, f.flow.Source, when, payload[:34]}, now},
		{"synthesized zero baseline", owner, legacyPassStatusBase{f.account, owner.ID, f.flow.Source, when, make([]byte, protocol.AradPassStatusBytes)}, now},
	} {
		t.Run(bad.name, func(t *testing.T) {
			n, err := projectCandidateAradPassStatus(ctx, f.store, f.flow, bad.role.AccountID, bad.role.ID, bad.at, bad.base)
			if err == nil || n.ID != 0 || len(n.Payload) != 0 {
				t.Fatal("emitted a partial or unscoped packet")
			}
		})
	}
	wrongAccount := base
	wrongAccount.account++
	if n, err := projectCandidateAradPassStatus(ctx, f.store, f.flow, wrongAccount.account, owner.ID, now, wrongAccount); err == nil || n.ID != 0 {
		t.Fatal("a mismatched account read live-role state")
	}
	missing := base
	missing.body = bytes.Clone(payload)
	missing.body[34] = 0
	if n, err := projectCandidateAradPassStatus(ctx, f.store, f.flow, owner.AccountID, owner.ID, now, missing); err == nil || n.ID != 0 {
		t.Fatal("missing matching row was silently created or skipped")
	}
	if inv, err := f.store.LiveCharacter(f.account, owner.ID); err != nil || !bytes.Equal(inv.State, owner.State) {
		t.Fatal("candidate status/claim projection changed the real role inventory")
	}
}

func TestAradClaimStatusIsPreparedInsideTheOutboxCommit(t *testing.T) {
	f := newRoyalFixture(t)
	ctx := context.Background()
	owner := f.role(t, "ClaimStatusA", 0, 4)
	peer := f.role(t, "ClaimStatusB", 1, 4)
	now := f.flow.Season.Starts.Add(time.Hour)
	when, err := f.flow.Season.Periods(f.flow.Rules, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.RecordAradPassClear(ctx, f.flow, f.account, owner.ID, now, "pending-source-mission",
		[]events.LegacyPassAssignment{{Group: "normal mission", ID: 2, Period: when.Week}},
		events.LegacyPassClear{DungeonID: 1, Scenario: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.store.MutateLegacyPass(ctx, f.account, owner.ID, f.flow.Source, when.Season, "fixture-level-five", f.flow.Rules,
		func(p *events.LegacyPassProgress) (catalog.LegacyPassReward, error) {
			p.XP = f.flow.Rules.Levels[4].XP
			return catalog.LegacyPassReward{}, nil
		}, nil); err != nil {
		t.Fatal(err)
	}

	body := bytes.Repeat([]byte{0xc7}, protocol.AradPassStatusBytes)
	copy(body[34:41], []byte{2, 9, 9, 0x11, 0x12, 0x21, 0x22})
	before := bytes.Clone(body)
	base := legacyPassStatusBase{f.account, owner.ID, f.flow.Source, when, body}
	request := make([]byte, 16) // native one-click Free [516, 0, 0] with padding
	binary.LittleEndian.PutUint32(request, protocol.EventIDAradPass)
	claim := func(actor int64, base legacyPassStatusBase, when time.Time, cmd uint16, request []byte) ([]outboundPacket, int, error) {
		return planCandidateAradPassClaim(ctx, f.store, f.flow, f.account, actor, when, base, cmd, request)
	}
	reject := func(actor int64, base legacyPassStatusBase, at time.Time, cmd uint16, data []byte) {
		t.Helper()
		rev := f.store.Database().Revision()
		plan, n, err := claim(actor, base, at, cmd, data)
		if err == nil || len(plan) != 0 || n != 0 || f.store.Database().Revision() != rev {
			t.Fatalf("bad claim wrote or emitted a response: %+v %d %v", plan, n, err)
		}
	}
	missing := base
	missing.body = bytes.Clone(body)
	missing.body[34] = 0
	reject(owner.ID, missing, now, protocol.CmdEventAction, request)
	duplicate := base
	duplicate.body = bytes.Clone(body)
	duplicate.body[41] = 2
	reject(owner.ID, duplicate, now, protocol.CmdEventAction, request)
	reject(peer.ID, base, now, protocol.CmdEventAction, request)
	reject(owner.ID, base, now.AddDate(0, 0, 7), protocol.CmdEventAction, request)
	reject(owner.ID, base, now, protocol.CmdEventQuery, request)
	odd := bytes.Clone(request)
	odd[15] = 1
	reject(owner.ID, base, now, protocol.CmdEventAction, odd)
	if out, err := f.store.PendingLegacyPassRewards(ctx, f.flow, f.account, owner.ID, now); err != nil || len(out) != 0 {
		t.Fatalf("rejected status left pending mail: %+v %v", out, err)
	}

	plan, n, err := claim(owner.ID, base, now, protocol.CmdEventAction, request)
	if err != nil || n != 3 || len(plan) != 2 || plan[0].Kind != 1 || plan[0].ID != 680 || plan[1].Kind != 0 ||
		plan[1].ID != 2216 || len(plan[1].Payload) != protocol.AradPassStatusBytes {
		t.Fatalf("native candidate plan did not reflect three queued rewards: %+v %d %v", plan, n, err)
	}
	ack := make([]byte, 45)
	ack[0] = 1
	binary.LittleEndian.PutUint32(ack[1:], 516)
	if !bytes.Equal(plan[0].Payload, ack) {
		t.Fatal("unexpected parameters for the native no-op ACK680")
	}
	want := bytes.Clone(before)
	want[4] = 5
	binary.LittleEndian.PutUint32(want[5:9], 2400)
	binary.LittleEndian.PutUint16(want[35:37], 1)
	clear(want[450:475])
	clear(want[550:575])
	clear(want[650:655])
	copy(want[450:453], []byte{1, 1, 1})
	if !bytes.Equal(want, plan[1].Payload) || !bytes.Equal(body, before) {
		t.Fatal("NOTI2216 claimed flags or preserved fields differ from the source-bound plan")
	}
	out, err := f.store.PendingLegacyPassRewards(ctx, f.flow, f.account, owner.ID, now)
	if err != nil || len(out) != 3 {
		t.Fatalf("candidate outbox disagreed with status: %+v %v", out, err)
	}
	seen := map[uint32]bool{}
	for _, row := range out {
		if row.Recipient != owner.ID || row.Reward.Track != 0 || row.Reward.Level != 2*row.Reward.Slot-1 ||
			row.Reward.Slot > 3 || seen[row.Reward.Slot] {
			t.Fatalf("wrong attachment after transaction: %+v", row)
		}
		seen[row.Reward.Slot] = true
	}
	rev := f.store.Database().Revision()
	retry, n, err := claim(owner.ID, base, now, protocol.CmdEventAction, request)
	if err != nil || n != 0 || len(retry) != 2 || !bytes.Equal(retry[1].Payload, want) || f.store.Database().Revision() != rev {
		t.Fatal("retry queued more attachments or changed refreshed status")
	}
	base.actor = peer.ID
	reject(peer.ID, base, now, protocol.CmdEventAction, request)
	if got, err := f.store.LiveCharacter(f.account, owner.ID); err != nil || !bytes.Equal(got.State, owner.State) {
		t.Fatal("outbox response replay modified the owner's actual inventory")
	}
}
