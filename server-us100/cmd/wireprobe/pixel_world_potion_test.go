package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func TestPixelWorldFatiguePotionNative507(t *testing.T) {
	root := os.Getenv("US100_TEST_LEGACY_COMBINED_PREVIEW")
	if root == "" {
		t.Skip("paired 617 fatigue item source is not supplied")
	}
	rt, err := loadWisdomPreview(filepath.Join(root, "wisdom-combined-profile.json"))
	if err != nil || rt.pixelOpen == nil || rt.pixelOpen.potion.Path == "" || rt.pixelOpen.encounters == nil {
		t.Fatalf("invalid 617 fatigue item profile: %v", err)
	}
	f := newPassFlowFixture(t, 516)
	const good, locked, wrong = 233, 3, 121
	role := f.role(t, "PotionOwner", 1, 4,
		inventory.BagItem{Slot: good, Template: catalog.PixelFatiguePotionTemplate, Amount: 2},
		inventory.BagItem{Slot: locked, Template: catalog.PixelFatiguePotionTemplate, Amount: 1, ItemLock: 1},
		inventory.BagItem{Slot: wrong, Template: 10325969, Amount: 1})
	role.WireID = 71
	var cat catalog.LootCatalog
	cat.Source.Checksum = rt.source
	baseline := worldSession{account: f.account, role: role, characters: &character.Service{Store: f.store},
		loot: &loot.Service{Store: f.store, Catalog: cat}, wisdom: rt, legacyBatchPreview: true}
	w := baseline
	ctx := context.Background()
	start, err := time.Parse(time.RFC3339, rt.pixelOpen.window.StartsAt)
	if err != nil {
		t.Fatal(err)
	}
	now := start.Add(time.Minute)
	who, ok := w.pixelTrialScope(now)
	if !ok || !w.pixelTrialAdvertised(now) {
		t.Fatal("owner was not admitted to the trial")
	}
	initial := w.pixelTrialInitPackets(now)
	if len(initial) != 1 {
		t.Fatal("missing native status baseline")
	}
	initialView, err := protocol.DecodePixelSnapshot(initial[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	spawn := -1
	for i, s := range rt.pixelOpen.encounters.Spawns {
		if s.Monster == 9 {
			spawn = i
			break
		}
	}
	day := w.pixelTrialDay(now)
	spend := func(key string, wantEXP uint64) {
		t.Helper()
		state, applied, err := f.store.SettlePixelEncounter(ctx, who, day, rt.pixelOpen.fatigue, *rt.pixelOpen.encounters, spawn, key)
		if err != nil || !applied || state.Left != 153 || state.TotalEXP != wantEXP {
			t.Fatalf("source encounter result: %+v, %v", state, err)
		}
	}
	spend("00000000000000000000000000000001", 51)
	request := func(slot uint16, action uint32) []byte {
		body := make([]byte, 19)
		binary.LittleEndian.PutUint16(body, slot)
		binary.LittleEndian.PutUint32(body[7:], action)
		return body
	}
	keys := bytes.Repeat([]byte{0x51}, wire.SessionKeyBytes)
	framed := func(body []byte, sequence uint16) ([]byte, []byte) {
		t.Helper()
		raw, err := wire.BuildClientFrame(keys, 1, protocol.CmdUseStackableAction, sequence, body)
		if err != nil {
			t.Fatal(err)
		}
		plain, verified, err := wire.DecryptClientFrame(keys, wire.Frame{ID: protocol.CmdUseStackableAction, Raw: raw})
		if err != nil || !verified {
			t.Fatalf("native-frame fixture failed checksum: %v", err)
		}
		return plain, raw
	}
	refuse := func(ws *worldSession, when time.Time, plain, raw []byte) {
		t.Helper()
		rev := f.store.Database().Revision()
		plan, err := ws.useStackableActionAt(plain, raw, when)
		if len(plan) != 0 || err == nil || rev != f.store.Database().Revision() {
			t.Fatalf("refusal wasn't atomic: plan=%+v err=%v", plan, err)
		}
	}
	genuine := request(good, protocol.PixelFatiguePotionAction)
	p, raw := framed(genuine, 10)
	if len(p) != 32 {
		t.Fatalf("native CMD507 plaintext alignment: got %d", len(p))
	}
	unpaired := w
	without := *w.wisdom
	trial := *without.pixelOpen
	trial.potion = catalog.ScriptRecord{}
	without.pixelOpen = &trial
	unpaired.wisdom = &without
	refuse(&unpaired, now, p, raw)
	refuse(&baseline, now, p, raw) // no owner view yet
	tutorial := w
	tutorial.inTutorial = true
	refuse(&tutorial, now, p, raw)
	selecting := w
	selecting.selectingDungeon = true
	refuse(&selecting, now, p, raw)
	refuse(&w, start.Add(-time.Second), p, raw)
	refuse(&w, now, p, nil)
	for i, body := range [][]byte{
		request(good, 0xeb3), request(locked, protocol.PixelFatiguePotionAction),
		request(wrong, protocol.PixelFatiguePotionAction), request(68, protocol.PixelFatiguePotionAction),
		request(inventory.LifeTokenSlot, protocol.PixelFatiguePotionAction), request(inventory.MedalSlot, protocol.PixelFatiguePotionAction),
		genuine[:11], append(append([]byte{}, genuine...), 0, 0, 0, 0, 0, 1),
	} {
		pp, rr := framed(body, uint16(i+20))
		refuse(&w, now, pp, rr)
	}
	for i, at := range []int{2, 3, 11, 15} {
		bad := append([]byte(nil), genuine...)
		bad[at] = 1
		pp, rr := framed(bad, uint16(i+30))
		refuse(&w, now, pp, rr)
	}

	// Deliberate NOTI2157 encoder failure after the debit is staged; the
	// same raw request must remain eligible for its first successful commit.
	broken := w
	broken.pixelOpenView.fatigue.LevelXP = nil
	refuse(&broken, now, p, raw)
	viewFailure := errors.New("simulated packet builder failure")
	_, done, err := f.store.PreparePixelFatiguePotion(ctx, who, day, rt.pixelOpen.fatigue,
		"00000000000000000000000000000003", rt.pixelOpen.potion, pixelFatigueBagDebit(good),
		func(storage.Character, storage.PixelCandidateView, bool) error { return viewFailure })
	if done || !errors.Is(err, viewFailure) {
		t.Fatalf("unexpected failed preparation result: %v, %v", done, err)
	}

	use := func(ws *worldSession, plain, raw []byte, replay bool, left, wantEXP uint32) {
		t.Helper()
		rev := f.store.Database().Revision()
		plan, err := ws.useStackableActionAt(plain, raw, now)
		if err != nil {
			t.Fatal(err)
		}
		if replay {
			if len(plan) != 2 || f.store.Database().Revision() != rev {
				t.Fatalf("duplicate frame applied a second time: %+v", plan)
			}
		} else {
			if len(plan) != 3 || plan[0].ID != 507 || plan[0].Kind != 1 ||
				!bytes.Equal(plan[0].Payload, []byte{1, good, 0, 0, 0x0d, 0x01, 0, 0}) {
				t.Fatalf("native acknowledgement not before the slot update: %+v", plan)
			}
			plan = plan[1:]
		}
		if plan[0].ID != 14 || plan[0].Kind != 0 || plan[1].ID != protocol.NotiPixelSnapshot || plan[1].Kind != 0 {
			t.Fatalf("wrong slot/progress refresh sequence: %+v", plan)
		}
		snapshot, err := protocol.DecodePixelSnapshot(plan[1].Payload)
		want := protocol.PixelSnapshotProgress{Level: 1, EXP: wantEXP, Fatigue: 156}
		if err != nil || snapshot.Progress() != want || snapshot.Gold() != initialView.Gold() {
			t.Fatalf("wrong Pixel recovery snapshot: %+v (want %+v) %v", snapshot.Progress(), want, err)
		}
		bag, err := inventory.ReadBag(ws.role.State)
		if err != nil || bag.Gold != 0 || ws.role.WireID != role.WireID {
			t.Fatalf("normal bag/character identity changed: %+v %v", bag, err)
		}
		counts := map[uint16]uint32{}
		for _, row := range bag.Items {
			counts[row.Slot] = row.Amount
		}
		if counts[good] != left || counts[locked] != 1 || counts[wrong] != 1 {
			t.Fatalf("incorrect persisted potion balance: %+v", counts)
		}
		update := plan[0].Payload
		if len(update) != 3+0xb1 || !bytes.Equal(update[:5], []byte{0, 1, 0, good, 0}) {
			t.Fatal("not a native one-slot ordinary NOTI14")
		}
		template := uint32(0xffffffff)
		if left != 0 {
			template = catalog.PixelFatiguePotionTemplate
		}
		if binary.LittleEndian.Uint32(update[5:]) != template || binary.LittleEndian.Uint32(update[9:]) != left {
			t.Fatalf("incorrect slot wire quantity: %x", update[:13])
		}
	}
	use(&w, p, raw, false, 1, 51)
	reconnected := baseline
	if !reconnected.pixelTrialAdvertised(now) {
		t.Fatal("failed to reload the owner view")
	}
	use(&reconnected, p, raw, true, 1, 51)
	nextP, nextRaw := framed(genuine, 11)
	refuse(&reconnected, now, nextP, nextRaw) // full fatigue never spends an item
	spend("00000000000000000000000000000002", 102)
	use(&reconnected, nextP, nextRaw, false, 0, 102)
	use(&reconnected, nextP, nextRaw, true, 0, 102)

	// Follow the combined profile's other real source of 10325600, rather
	// than only using pre-seeded stacks: six normal 618 answers -> CMD160
	// final box -> the source expert-material slot -> this same CMD507.
	reconnected.eventsPath = filepath.Join(root, "batch-schedule.json")
	reconnected.lotus, err = loadLotusRuntime(os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"), cat)
	if err != nil {
		t.Fatal(err)
	}
	reconnected.loot.BagRules, err = inventory.LoadBagRules(filepath.Join("..", "..", "configs", "us100", "rules.bag.json"))
	if err != nil {
		t.Fatal(err)
	}
	lotus := func(args ...uint32) []outboundPacket {
		t.Helper()
		plan, err := reconnected.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(protocol.EventIDLotus, args...), now)
		for _, packet := range plan {
			if err == nil && packet.ID == protocol.CmdEventQuery && packet.Kind == 1 && len(packet.Payload) > 13 &&
				packet.Payload[0] == 1 && (args[0] != 1 || packet.Payload[13] == 1) {
				return plan
			}
		}
		t.Fatalf("isolated Lotus path failed: %+v, %v", plan, err)
		return nil
	}
	lotus(0)
	state, _, err := reconnected.lotusMutation(ctx, events.SummerSeasonKey(start), storage.LotusNormalMutation{Action: storage.LotusRead}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, side := range state.Answer {
		now = now.Add(2 * time.Second)
		lotus(1, uint32(side))
	}
	bag, err := inventory.ReadBag(reconnected.role.State)
	if err != nil {
		t.Fatal(err)
	}
	slot := uint16(0)
	for _, row := range bag.Items {
		if row.Template == protocol.LotusFinalBoxTemplate {
			slot = row.Slot
		}
	}
	if slot == 0 {
		t.Fatal("six correct source choices did not award the ordinary final-box item")
	}
	box := make([]byte, 8)
	binary.LittleEndian.PutUint16(box, slot)
	binary.LittleEndian.PutUint32(box[2:], 1)
	plan, err := reconnected.openLotusFinalBox(ctx, box, now)
	if err != nil || len(plan) != 3 || plan[0].ID != 160 {
		t.Fatalf("no original final-box attachment: %+v %v", plan, err)
	}
	spend("00000000000000000000000000000003", 153)
	boxP, boxRaw := framed(genuine, 12)
	use(&reconnected, boxP, boxRaw, false, 0, 153)
	use(&reconnected, boxP, boxRaw, true, 0, 153)
}
