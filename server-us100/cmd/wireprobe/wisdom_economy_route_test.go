package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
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

func TestWisdomEarnedEconomyFundsOriginalEntry(t *testing.T) {
	profile := os.Getenv("US100_TEST_WISDOM_WORLD_ENTRY_PROFILE")
	if profile == "" {
		t.Skip("pinned isolated Wisdom gate profile required")
	}
	rt, err := loadWisdomPreview(profile)
	if err != nil || rt.entry == nil {
		t.Fatalf("invalid audited Wisdom profile: %v", err)
	}
	cfg := filepath.Join("..", "..", "configs", "us100")
	wc, err := catalog.LoadWorld(filepath.Join(cfg, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	dc, err := catalog.LoadDungeons(filepath.Join(cfg, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Fix only the fixture's rarity roll to get one disassemblable item
	// per completed run without flaky trials. Keep the source combat rules,
	// item definitions, shop offers, goals, and material tables untouched.
	rt.rules.FieldDrop.Weights = [3]uint32{0, rt.rules.FieldDrop.Scale, 0}
	if rt.rules.Economy.StonesPerDisassembly != 5 || rt.rules.Economy.Goals[0].Target != 10 ||
		rt.rules.Economy.Goals[0].Stones != 50 || rt.offers[50051695].Cost != 30 {
		t.Fatal("unexpected source economy")
	}
	ctx := context.Background()
	f := newPassFlowFixture(t, 516)
	raw, err := inventory.SaveBag(json.RawMessage(`{"level":100,"awakening":2}`), inventory.Bag{Version: "ordinary-bag-v1", Gold: 50})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := f.store.CreateCharacter(ctx, storage.Character{AccountID: f.account, Profession: 1,
		Name: "WisdomEarned", ConfigVersion: rt.source, State: raw}, 20)
	if err != nil {
		t.Fatal(err)
	}
	ch.WireID = 35
	w := &worldSession{account: f.account, role: ch, level: 100, dungeons: &dc, wisdom: rt,
		legacyBatchPreview: rt.arcade != nil,
		characters:         &character.Service{Store: f.store},
		service:            &world.Service{Store: f.store, Catalog: wc},
		loot:               &loot.Service{Store: f.store, Catalog: catalog.LootCatalog{Source: wc.Source}, BagRules: f.bag.Rules},
		fatigue:            &character.FatigueService{Store: f.store, Rules: character.FatigueRules{DailyLimit: 9}, Location: time.UTC},
		state:              storage.WorldState{Position: storage.WorldPosition{Town: 1, Area: 0, X: 500, Y: 310}},
		gateSet:            gateSetOptions{MinimalGate: true, ReferenceOrder: true, EnterSelect: true, GateAck: true}}
	start, err := time.Parse(time.RFC3339, rt.window.StartsAt)
	if err != nil {
		t.Fatal(err)
	}
	now := start.Add(time.Hour)
	owner, period, ok := w.wisdomScope(now)
	if !ok {
		t.Fatal("qualified isolated 4165 owner was not active")
	}
	wallet := func(p outboundPacket, stones uint32) {
		t.Helper()
		want, err := wisdomWalletPacket(stones)
		if err != nil || p.Kind != 0 || p.ID != 14 || !bytes.Equal(p.Payload, want.Payload) ||
			len(p.Payload) != 3+0xb1 || p.Payload[0] != 42 ||
			binary.LittleEndian.Uint16(p.Payload[3:]) != 11 ||
			binary.LittleEndian.Uint32(p.Payload[9:]) != stones {
			t.Fatalf("wrong wallet plan for %d stones: kind=%d id=%d size=%d %v", stones, p.Kind, p.ID, len(p.Payload), err)
		}
		wantTemplate := uint32(catalog.WisdomStoneTemplate)
		if stones == 0 {
			wantTemplate = 0xffffffff
		}
		if binary.LittleEndian.Uint32(p.Payload[5:]) != wantTemplate {
			t.Fatal("wrong currency template or empty-row sentinel")
		}
	}
	cmd := func(at time.Time, args ...uint32) []outboundPacket {
		t.Helper()
		body := nativeEventQueryPlain(t, makeEventCMD(protocol.EventIDWisdomSimulator, args...))
		p, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, body, at)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	word := func(p outboundPacket, i int) uint32 { return binary.LittleEndian.Uint32(p.Payload[5+4*i:]) }
	p, err := w.openWisdom(ctx, now)
	if err != nil || len(p) != 2 || p[0].ID != protocol.NotiWisdomSimulatorMain {
		t.Fatalf("could not open fresh simulator: %+v %v", p, err)
	}
	wallet(p[1], 0)
	if p := cmd(now, 4, 0); len(p) != 1 || p[0].Payload[0] != 0 {
		t.Fatal("unearned daily goal was accepted")
	}
	for i := range uint32(14) {
		p := cmd(now, 0)
		if len(p) != 1 || p[0].Payload[0] != 1 || word(p[0], 0) != 0 || word(p[0], 2) == 0 {
			t.Fatalf("round %d did not start with a source item: %+v", i+1, p)
		}
		item := word(p[0], 2)
		st, _, err := f.store.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "", nil)
		if err != nil || st.ActiveRun == nil || st.ActiveRun.ReadyAt().IsZero() {
			t.Fatalf("round %d has no server pickup deadline: %v", i+1, err)
		}
		ready := st.ActiveRun.ReadyAt()
		if i == 0 {
			// Simulate failure to encode only in the isolated commit. A
			// retry of the very same round must still get its original drop.
			before := f.store.Database().Revision()
			encoderFailure := errors.New("isolated pickup encoder failure")
			_, _, _, applied, err := f.store.PrepareWisdomAutoPickup(ctx, owner, period, w.wisdomPlay.session,
				w.wisdomPlay.round, ready, rt.rules, func(next events.WisdomState, slot uint32, got catalog.WisdomItemID) error {
					if next.Slivers != rt.payout.SliversPerBreak || next.DailyDrops != 1 || uint32(got) != item || slot != 0 {
						return errors.New("encoder did not see the exact staged transaction")
					}
					return encoderFailure
				})
			if !errors.Is(err, encoderFailure) || applied || f.store.Database().Revision() != before {
				t.Fatalf("failed pickup encoder consumed run, slivers or goal: %v", err)
			}
		}
		if p := cmd(ready.Add(-time.Millisecond), 1); len(p) != 0 {
			t.Fatal("pickup paid before the animation deadline")
		}
		p = w.wisdomTickPackets(ready)
		if len(p) != 2 || word(p[0], 0) != 1 || word(p[0], 1) != 0 || word(p[0], 2) != item ||
			word(p[0], 3) != (i+1)*rt.payout.SliversPerBreak || p[1].ID != protocol.NotiWisdomSimulatorAux {
			t.Fatalf("round %d pickup did not settle once: %+v", i+1, p)
		}
		now = ready.Add(time.Millisecond)
		p = cmd(now, 3, 0, item)
		if len(p) != 3 || word(p[0], 0) != 3 || word(p[0], 1) != 0 || word(p[0], 2) != 0 {
			t.Fatal("disassembly did not clear the picked item")
		}
		stones := (i + 1) * 5
		if i >= 10 {
			stones += 50
		}
		wallet(p[2], stones)
		if i == 9 {
			p = cmd(now, 4, 0)
			if len(p) < 2 || word(p[0], 0) != 4 {
				t.Fatal("ten real candidate drops did not unlock the daily goal")
			}
			if rt.questMail == nil {
				if len(p) != 3 {
					t.Fatal("older candidate did not preserve its direct wallet route")
				}
				wallet(p[2], 100)
			} else {
				if len(p) != 2 || p[1].ID != protocol.NotiWisdomSimulatorAux {
					t.Fatal("mailed goal credited the wallet before collection")
				}
				if p, err := w.openWisdom(ctx, now); err != nil || len(p) != 2 {
					t.Fatal("cannot read wallet while mail is pending")
				} else {
					wallet(p[1], 50)
				}
				if p := cmd(now, 4, 0); len(p) != 1 || p[0].Payload[0] != 0 {
					t.Fatal("the same quest was mailed twice")
				}
				mail, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, now)
				if err != nil || len(mail) != 2 || mail[0].ID != protocol.NotiMailboxList ||
					!bytes.Equal(mail[0].Payload[:2], []byte{1, 0}) || !bytes.Contains(mail[0].Payload, []byte("Wisdom Simulator")) {
					t.Fatalf("the original 4165 quest award is not a mailbox attachment: %v", err)
				}
				id := binary.LittleEndian.Uint64(mail[0].Payload[2:])
				take := func(ids ...uint64) []byte {
					body := binary.LittleEndian.AppendUint32(nil, uint32(len(ids)))
					for _, id := range ids {
						body = binary.LittleEndian.AppendUint64(body, id)
					}
					return append(body, 0, 0)
				}
				peer := *w
				peer.role = f.role(t, "WisdomMailPeer", 1, 2)
				batchRev := f.store.Database().Revision()
				if _, err := peer.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, take(id), now); err == nil {
					t.Fatal("another role could collect the role-owned attachment")
				}
				if _, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, take(id, id^1), now); err == nil ||
					f.store.Database().Revision() != batchRev {
					t.Fatal("invalid mixed selection consumed the good 4165 attachment")
				}
				m := w.wisdomQuestMailScope()
				encodeErr := errors.New("isolated wallet encoder failure")
				spec := storage.LegacyPreviewMailbox{Account: f.account, Role: ch.ID, Source: rt.source, Wisdom: m}
				if _, n, err := f.store.CollectLegacyPreviewMailboxWithWallet(ctx, spec, now, []uint64{id},
					nil, nil, nil, func(c storage.Character, stones *uint32) error {
						if stones == nil || *stones != 100 || !bytes.Equal(c.State, w.role.State) {
							return errors.New("incorrect staged mailbox wallet or role")
						}
						return encodeErr
					}); n != 0 || !errors.Is(err, encodeErr) || f.store.Database().Revision() != batchRev {
					t.Fatalf("failed response encoder committed the inbox/wallet: %v", err)
				}
				for range 2 {
					p, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, take(id), now)
					if err != nil || len(p) != 3 || p[0].ID != 14 || p[0].Payload[0] != 0 || p[2].ID != protocol.CmdMailboxAttachments {
						t.Fatalf("missing ordinary bag, wallet or attachment acknowledgement: %v", err)
					}
					wallet(p[1], 100)
				}
				empty, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, now)
				if err != nil || len(empty) != 2 || empty[0].Payload[0] != 0 {
					t.Fatal("claimed mail remained collectable")
				}
			}
		}
		now = now.Add(time.Millisecond)
	}
	buy := make([]byte, 17)
	for i, v := range []uint32{50051695, 4, catalog.WisdomExchangeShop, catalog.WisdomExchangeNPC} {
		binary.LittleEndian.PutUint32(buy[4*i:], v)
	}
	order := []byte("wisdom-earned-candidate-order")
	p, code, err := w.handleNPCShopBuy(ctx, nil, order, buy, now)
	if err != nil || code != 0 || len(p) != 4 {
		t.Fatalf("four source boxes could not be bought with earned stones: %d %+v %v", code, p, err)
	}
	wallet(p[2], 0)
	if _, _, err := w.handleNPCShopBuy(ctx, nil, order, buy, now); err == nil {
		t.Fatal("identical exchange was not rejected")
	}
	if p := w.queryWisdomShop(now, catalog.WisdomExchangeNPC); len(p) != 2 {
		t.Fatal("exchange shop did not return a limits/wallet readback")
	} else {
		wallet(p[1], 0)
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil || bag.Gold != 50 || len(bag.Items) != 1 || bag.Items[0].Amount != 4 || bag.Items[0].Template != 50051695 {
		t.Fatalf("exchange did not grant four boxes to the ordinary bag: %+v %v", bag, err)
	}
	open := make([]byte, 8)
	binary.LittleEndian.PutUint16(open, bag.Items[0].Slot)
	binary.LittleEndian.PutUint32(open[2:], 1)
	for i := byte(1); i <= 4; i++ {
		frame := []byte{'W', i, 'B'}
		p, err := w.openWisdomTicketBox(ctx, frame, open, now)
		if err != nil || len(p) != 2 || p[0].ID != 160 || binary.LittleEndian.Uint32(p[0].Payload[18:]) != 5 {
			t.Fatalf("wrong exact box grant: %+v %v", p, err)
		}
		if _, err := w.openWisdomTicketBox(ctx, frame, open, now); err == nil {
			t.Fatal("same open request consumed another box")
		}
	}
	bag, err = inventory.ReadBag(w.role.State)
	if err != nil || len(bag.Items) != 1 || bag.Items[0].Template != catalog.WisdomTicketTemplate || bag.Items[0].Amount != 20 {
		t.Fatalf("expected 20 event tickets and no seeded currency: %+v %v", bag, err)
	}
	for _, qid := range []uint16{12173, catalog.WisdomDungeonQuest} {
		const model = "wisdom-earned-route-quest-fixture"
		if _, err := f.store.AcceptQuest(ctx, f.account, ch.ID, qid, rt.source, 96, 110, nil, 0, model); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.CommitQuestReward(ctx, f.account, ch.ID, qid, rt.source, model, model,
			func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
				return c.State, json.RawMessage(`{}`), nil
			}); err != nil {
			t.Fatal(err)
		}
	}
	w.state.Position = storage.WorldPosition{Town: 78, Area: 0, X: 500, Y: 310}
	if _, err := w.dungeonGateAt(make([]byte, 8), now); err != nil || !w.wisdomEntryOffered() {
		t.Fatalf("source airship gate did not offer the route: %v", err)
	}
	w.selectingDungeon = true
	req := make([]byte, 24)
	binary.LittleEndian.PutUint32(req, catalog.WisdomDungeonID)
	binary.LittleEndian.PutUint16(req[9:], 65535)
	run, plan, err := w.selectDungeonAt(req, now)
	if err != nil || run == nil || run.Room.Map != catalog.WisdomDungeonStart || len(plan) != 5 ||
		plan[1].ID != 14 || plan[2].ID != 36 || binary.LittleEndian.Uint16(plan[2].Payload) != 8 {
		t.Fatalf("earned vouchers failed to fund native-shaped selection: %+v %v", plan, err)
	}
	saved, err := f.store.LiveCharacter(f.account, ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err = inventory.ReadBag(saved.State)
	if err != nil || bag.Gold != 50 || len(bag.Items) != 1 || bag.Items[0].Template != catalog.WisdomTicketTemplate || bag.Items[0].Amount != 2 {
		t.Fatalf("admission did not spend exactly eighteen event tickets: %+v %v", bag, err)
	}
	w.selectingDungeon, w.activeDungeon = false, run
	rev := f.store.Database().Revision()
	if p, err := w.openWisdom(ctx, now); err != nil || len(p) != 0 {
		t.Fatal("simulator open state pushed into the paid dungeon")
	}
	if p, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(4165, 0), now); err != nil ||
		len(p) != 1 || !bytes.Equal(p[0].Payload, protocol.EventActionRefused(2, protocol.EventIDWisdomSimulator)) ||
		f.store.Database().Revision() != rev {
		t.Fatal("paid world dungeon accepted a simulator start or changed its ledger")
	}
	if _, err := w.finishDungeonLoading(make([]byte, 16)); err != nil {
		t.Fatalf("paid room did not finish loading: %v", err)
	}
	run.Loaded = true // after emitting the successful CMD37 plan
	w.role = verifyWisdomPaidRoomToPickup(t, w, run, bag)
	finalBag, err := inventory.ReadBag(w.role.State)
	if err != nil || finalBag.Gold != 50 || len(finalBag.Items) != 2 {
		t.Fatalf("terminal pickup changed the ordinary gold or item rows: %+v %v", finalBag, err)
	}
	for _, row := range finalBag.Items {
		if !((row.Template == catalog.WisdomTicketTemplate && row.Amount == 2) ||
			(row.Template == catalog.WisdomCrystalFragment && row.Amount == 1)) {
			t.Fatalf("simulator currency or unrelated loot leaked into the ordinary bag: %+v", row)
		}
	}
	p, err = w.openWisdom(ctx, now)
	if err != nil || len(p) != 2 {
		t.Fatalf("could not read simulator and wallet after ordinary ticket charge: %v", err)
	}
	snapshot, err := protocol.DecodeWisdomSimulatorSnapshot(p[0].Payload)
	if err != nil || snapshot.Header0 != 14*rt.payout.SliversPerBreak || snapshot.FlagValues[0] != 14 ||
		snapshot.FlagValues[1] != 14 || snapshot.FourFlags&1 != 1 || snapshot.InventorySlots != [48]byte{} {
		t.Fatalf("shop/entry changed simulator slivers, claim, or storage: %+v %v", snapshot, err)
	}
	wallet(p[1], 0)
}
