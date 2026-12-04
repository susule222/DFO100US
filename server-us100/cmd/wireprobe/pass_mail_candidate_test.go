package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func TestLegacyPassNativeMailboxCollection(t *testing.T) {
	for _, event := range []uint16{516, 802} {
		t.Run(fmt.Sprint(event), func(t *testing.T) {
			f := newPassFlowFixture(t, event)
			ctx := context.Background()
			now := f.flow.Season.Starts.Add(time.Hour)
			owner := f.role(t, "MailboxOwner", 2, 5)
			owner.WireID = 44
			peer := f.role(t, "MailboxPeer", 2, 5)
			// Both real source tables have two distinct grant templates at
			// these slots. Expiry, category and quantity come from the STKs.
			slots := []uint32{1, 2}
			level := uint32(3)
			if event == 802 {
				slots[1], level = 5, 5
				if _, err := f.store.SelectBlitzPassCharacter(ctx, f.flow, f.account, owner.ID, now); err != nil {
					t.Fatal(err)
				}
			}
			when, err := f.flow.Season.Periods(f.flow.Rules, now)
			if err != nil {
				t.Fatal(err)
			}
			_, _, _, err = f.store.MutateLegacyPass(ctx, f.account, owner.ID, f.flow.Source, when.Season, "", f.flow.Rules,
				func(p *events.LegacyPassProgress) (catalog.LegacyPassReward, error) {
					p.XP = f.flow.Rules.Levels[level-1].XP
					return catalog.LegacyPassReward{}, nil
				}, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, slot := range slots {
				if _, made, err := f.store.EnqueueLegacyPassReward(ctx, f.flow, f.account, owner.ID, now, 0, slot); err != nil || !made {
					t.Fatalf("failed to stage source attachment %d: %v", slot, err)
				}
			}
			flows := []storage.LegacyPassFlow{f.flow}
			replay := legacyPassMailboxReplay{f.store, flows, f.bag}
			before := f.store.Database().Revision()
			mail, err := replay.list(ctx, owner, now, nil)
			again, err2 := replay.list(ctx, owner, now, nil)
			others, err3 := replay.list(ctx, peer, now, nil)
			if err != nil || err2 != nil || err3 != nil || len(mail) != 2 || !slices.Equal(mail, again) ||
				len(others) != 0 || f.store.Database().Revision() != before {
				t.Fatalf("wrong or unstable list: %+v %v %v %v", mail, err, err2, err3)
			}
			if _, err := replay.list(ctx, owner, now, []byte{0}); err == nil {
				t.Fatal("nonempty CMD96 body accepted")
			}
			open, err := replay.open(ctx, owner, now, nil)
			blank, otherErr := replay.open(ctx, peer, now, nil)
			if err != nil || otherErr != nil || len(open) != 2 || len(blank) != 2 ||
				open[0].ID != 97 || open[0].Kind != 0 || open[1].ID != 96 || open[1].Kind != 1 ||
				len(open[0].Payload) < 2 || open[0].Payload[0] != 2 || open[0].Payload[1] != 0 ||
				!bytes.Equal(open[1].Payload, []byte{1, 0, 0}) || !bytes.Equal(blank[0].Payload, make([]byte, 6)) ||
				f.store.Database().Revision() != before {
				t.Fatalf("wrong or mutating mailbox open plan: %v %v", err, otherErr)
			}
			for _, m := range mail {
				if m.Recipient != owner.ID || m.Reward.Title == "" || m.Reward.Message == "" {
					t.Fatalf("wrong scoped list data: %+v", m)
				}
			}
			if mail[0].ID == mail[1].ID || mail[0].Reward.Template == mail[1].Reward.Template {
				t.Fatal("ambiguous attachment fixture")
			}
			req := func(mode uint16, ids ...uint64) []byte {
				p := binary.LittleEndian.AppendUint32(nil, uint32(len(ids)))
				for _, id := range ids {
					p = binary.LittleEndian.AppendUint64(p, id)
				}
				return binary.LittleEndian.AppendUint16(p, mode)
			}
			ids := []uint64{mail[0].ID, mail[1].ID}
			reject := func(r legacyPassMailboxReplay, ch storage.Character, body []byte) {
				t.Helper()
				if _, p, n, err := r.collect(ctx, ch, now, body); err == nil || n != 0 || len(p) != 0 ||
					f.store.Database().Revision() != before {
					t.Fatalf("rejected request mutated inventory or emitted success: %d %v", n, err)
				}
			}
			reject(replay, peer, req(0, ids...))
			reject(replay, owner, req(0, ids[0], 1))
			reject(replay, owner, req(0, ids[0], ids[0]))
			reject(replay, owner, req(1, ids[0]))
			reject(replay, owner, req(2, ids...))
			reject(replay, owner, append(req(0, ids...), 1))
			if _, n, err := f.store.PrepareLegacyPassMailboxCollection(ctx, flows, f.account, owner.ID, now, ids, f.bag.Grant,
				func(storage.Character) error { return errors.New("test invalid output packet") }); err == nil || n != 0 ||
				f.store.Database().Revision() != before {
				t.Fatal("encoder failure committed the attachment(s)")
			}
			// The first real template fits; the second must not. If the
			// source categories differ, remove the second mapping. If
			// they match, use one real category slot to prove full-bag
			// rollback. Nothing edits the original player policy or bag.
			tiny := replay
			tiny.bag.Rules.Slots = maps.Clone(replay.bag.Rules.Slots)
			first := ""
			for i, m := range mail {
				item := f.flow.Items[m.Reward.Template].Item
				category := item.StackableType
				if alias, ok := tiny.bag.Rules.SlotAliases[category]; ok {
					category = alias
				}
				lo := tiny.bag.Rules.Slots[category][0]
				if lo == 0 {
					t.Fatal("fixture attachment does not have a source bag category")
				}
				if i == 0 {
					first = category
				}
				if first != category {
					delete(tiny.bag.Rules.Slots, category)
				} else {
					tiny.bag.Rules.Slots[category] = [2]uint16{lo, lo}
				}
			}
			reject(tiny, owner, req(0, ids...))
			if pending, err := replay.list(ctx, owner, now, nil); err != nil || !slices.Equal(mail, pending) {
				t.Fatal("failed take lost original attachments")
			}
			check := func(p []outboundPacket, expected []uint64) {
				t.Helper()
				if len(p) != 2 || p[0].ID != 14 || p[0].Kind != 0 || p[1].ID != protocol.CmdMailboxAttachments ||
					p[1].Kind != 1 || len(p[1].Payload) != 5+10*len(expected) || p[1].Payload[0] != 1 ||
					int(binary.LittleEndian.Uint32(p[1].Payload[1:])) != len(expected) {
					t.Fatalf("wrong candidate mailbox reply: %+v", p)
				}
				for i, id := range expected {
					b := p[1].Payload[5+10*i:]
					if binary.LittleEndian.Uint64(b) != id || binary.LittleEndian.Uint16(b[8:]) != 0 {
						t.Fatalf("wrong attachment key or state: %x", b[:10])
					}
				}
			}
			// Use the confirmed single-popup mode then request both IDs. A
			// valid old receipt returns state but doesn't award again.
			_, p, n, err := replay.collect(ctx, owner, now, req(2, ids[0]))
			if err != nil || n != 1 {
				t.Fatalf("single take: %d %v", n, err)
			}
			check(p, ids[:1])
			batch := append(req(0, ids...), 0, 0) // encrypted frame padding
			saved, p, n, err := replay.collect(ctx, owner, now, batch)
			if err != nil || n != 1 || saved.WireID != owner.WireID {
				t.Fatalf("mixed new and replayed batch failed: %d %v", n, err)
			}
			check(p, ids)
			bag, err := inventory.ReadBag(saved.State)
			if err != nil || len(bag.Items) != len(mail) {
				t.Fatalf("unexpected bag: %+v %v", bag, err)
			}
			want := map[uint32]uint32{}
			for _, m := range mail {
				want[m.Reward.Template] = m.Reward.Amount
			}
			for _, item := range bag.Items {
				if want[item.Template] != item.Amount {
					t.Fatalf("unexpected bag award: %+v", item)
				}
			}
			before = f.store.Database().Revision()
			againRole, p, n, err := replay.collect(ctx, owner, now, batch)
			if err != nil || n != 0 || f.store.Database().Revision() != before || !bytes.Equal(againRole.State, saved.State) {
				t.Fatalf("replay duplicated awards or failed status refresh: %d %v", n, err)
			}
			check(p, ids)
			if pending, err := replay.list(ctx, owner, now, nil); err != nil || len(pending) != 0 {
				t.Fatal("collected rows leaked back to mailbox list")
			}
			reopened, err := replay.open(ctx, owner, now, nil)
			if err != nil || len(reopened) != 2 || !bytes.Equal(reopened[0].Payload, make([]byte, 6)) {
				t.Fatal("reopening client-shaped list after collection did not clear the preview")
			}
		})
	}
}

func TestLegacyPassSharedPreviewInboxDoesNotBlockAnActivePass(t *testing.T) {
	fx, blitz := newPassFlowFixture(t, 516), newPassFlowFixture(t, 802)
	ctx := context.Background()
	role := fx.role(t, "SharedInbox", 2, 5)
	role.WireID = 51
	// The historical operations didn't overlap. A disposable explicitly
	// opted-in season lets us test the single combined NOTI97 parser path
	// without removing either original item's STK expiry.
	blitz.flow.Season.Ends = blitz.flow.Season.Starts.Add(72 * time.Hour)
	fx.flow.Season.Starts, fx.flow.Season.Ends = blitz.flow.Season.Starts, blitz.flow.Season.Starts.Add(48*time.Hour)
	now := blitz.flow.Season.Starts.Add(2 * time.Hour)
	flows := []storage.LegacyPassFlow{fx.flow, blitz.flow}
	if _, err := fx.store.SelectBlitzPassCharacter(ctx, blitz.flow, fx.account, role.ID, now); err != nil {
		t.Fatal(err)
	}
	for _, f := range flows {
		if _, ready, err := fx.store.EnqueueLegacyPassReward(ctx, f, fx.account, role.ID, now, 0, 1); err != nil || !ready {
			t.Fatalf("cannot enqueue source award for %d: %v", f.Rules.Event, err)
		}
	}
	replay := legacyPassMailboxReplay{fx.store, flows, fx.bag}
	entries, err := replay.list(ctx, role, now, nil)
	open, openErr := replay.open(ctx, role, now, nil)
	if err != nil || len(entries) != 2 || entries[0].Event == entries[1].Event || entries[0].ID == entries[1].ID ||
		openErr != nil || len(open) != 2 || open[0].ID != protocol.NotiMailboxList || open[0].Payload[0] != 2 {
		t.Fatalf("need one NOTI97 with both source attachments: %v %v", err, openErr)
	}
	// The inactive 516 flow no longer aborts the open or hides the 802 award.
	afterArad := now.Add(48 * time.Hour)
	active, err := replay.list(ctx, role, afterArad, nil)
	if err != nil || len(active) != 1 || active[0].Event != 802 {
		t.Fatalf("inactive pass suppressed the still-active mail: %+v %v", active, err)
	}
	pack := func(ids ...uint64) []byte {
		p := binary.LittleEndian.AppendUint32(nil, uint32(len(ids)))
		for _, id := range ids {
			p = binary.LittleEndian.AppendUint64(p, id)
		}
		return binary.LittleEndian.AppendUint16(p, 0)
	}
	rev := fx.store.Database().Revision()
	if _, _, _, err := replay.collect(ctx, role, afterArad, pack(entries[0].ID, entries[1].ID)); err == nil || fx.store.Database().Revision() != rev {
		t.Fatal("mixed active and inactive attachment wasn't rejected atomically")
	}
	_, packets, n, err := replay.collect(ctx, role, now, pack(entries[0].ID, entries[1].ID))
	if err != nil || n != 2 || len(packets) != 2 || packets[1].ID != protocol.CmdMailboxAttachments {
		t.Fatalf("shared mailbox batch didn't collect both original attachments: %d %v", n, err)
	}
	blank, err := replay.open(ctx, role, blitz.flow.Season.Ends, nil)
	if err != nil || len(blank) != 2 || !bytes.Equal(blank[0].Payload, make([]byte, 6)) {
		t.Fatalf("all seasons closed should yield a clean empty preview: %+v %v", blank, err)
	}
}
