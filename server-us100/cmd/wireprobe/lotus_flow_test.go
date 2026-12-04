package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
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
)

func TestLotusNativeNormalCandidate(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("source-bundle-r7 required")
	}
	lootSource, err := catalog.LoadLoot(filepath.Join("..", "..", "configs", "us100", "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := loadLotusRuntime(bundle, lootSource)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint32{10325969, 10325974, catalog.PixelFatiguePotionTemplate} {
		if a := runtime.rewards.Items[id]; !a.RewardOnly || a.Weight != 0 || a.Script.Path == "" {
			t.Fatalf("ordinary drop projection leaked: %+v", a)
		}
	}
	ctx := context.Background()
	dir := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "lotus.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "lotus-normal-test")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := start
	end := start.AddDate(0, 0, 31)
	pol := events.Neutral()
	pol.Lotus = events.SummerAttendancePolicy{Enabled: true, StartsAt: start.Format(time.RFC3339), EndsAt: end.Format(time.RFC3339)}
	plain, e1 := buildActiveEventsPayload(events.Neutral(), start)
	candidate, e2 := buildActiveEventsPayload(pol, start)
	if e1 != nil || e2 != nil || !bytes.Equal(plain, candidate) {
		t.Fatalf("Lotus policy unexpectedly changed live event advertising: %v %v", e1, e2)
	}
	config := filepath.Join(dir, "events.json")
	b, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(config, b, 0600); err != nil {
		t.Fatal(err)
	}
	fixture, err := inventory.SaveBag(json.RawMessage(`{"level":100}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	spawn := func(name string) *worldSession {
		actor, err := store.CreateCharacter(ctx, storage.Character{AccountID: account, Name: name, ConfigVersion: runtime.source, State: fixture}, 20)
		if err != nil {
			t.Fatal(err)
		}
		return &worldSession{account: account, role: actor, eventsPath: config, lotus: runtime,
			characters: &character.Service{Store: store},
			loot: &loot.Service{Store: store, Catalog: lootSource, BagRules: inventory.BagRules{
				Source: runtime.source, MissingStackLimit: 1000,
				Slots:       map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}, "[material expert job]": {233, 288}},
				SlotAliases: map[string]string{"[booster]": "[throw]", "[expert town potion]": "[material expert job]"},
			}},
		}
	}
	w, alt := spawn("LotusOne"), spawn("LotusTwo")
	call := func(ws *worldSession, action uint32, args ...uint32) []outboundPacket {
		t.Helper()
		body := makeEventCMD(protocol.EventIDLotus, append([]uint32{action}, args...)...)
		plan, e := ws.handleEventCommand(ctx, protocol.CmdEventQuery, body, now)
		if e != nil || len(plan) == 0 {
			t.Fatalf("Lotus %d: %+v %v", action, plan, e)
		}
		return plan
	}
	refused := func(plan []outboundPacket) {
		t.Helper()
		if len(plan) != 1 || plan[0].ID != 681 || plan[0].Payload[0] != 0 {
			t.Fatalf("expected rejected Lotus command: %+v", plan)
		}
	}
	if p := w.syncLotus(pol, now, true); len(p) != 1 || p[0].ID != 2160 || len(p[0].Payload) != 40 || p[0].Payload[2] != 3 ||
		!bytes.Equal(p[0].Payload[5:], make([]byte, 35)) {
		t.Fatalf("bad native initial state: %+v", p)
	}
	refused(call(w, 3)) // infinite has not been opened
	if p := call(w, 0); len(p) != 2 || p[0].ID != 2160 || p[0].Payload[2] != 2 || p[1].ID != 681 || len(p[1].Payload) != 45 {
		t.Fatalf("bad start handshake: %+v", p)
	}
	refused(call(w, 0))
	refused(call(w, 1, 0)) // animation window not ready
	refused(call(alt, 1, 0))
	refused(call(alt, 0))
	season := events.SummerSeasonKey(start)
	current := func() events.LotusNormalState {
		t.Helper()
		s, _, err := w.lotusMutation(ctx, season, storage.LotusNormalMutation{Action: storage.LotusRead}, now)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	now = now.Add(2 * time.Second)
	seed := current().Answer
	failed := call(w, 1, uint32(seed[0]^1))
	if len(failed) != 1 || failed[0].Payload[13] != 0 || current().Passed != 0 {
		t.Fatalf("wrong choice was credited: %+v", failed)
	}
	now = now.Add(time.Second)
	show := call(w, 0)
	if got := show[0].Payload; got[7] != seed[0] || got[13+int(seed[0]^1)] != 1 || got[13+int(seed[0])] != 0 || !bytes.Equal(got[8:13], make([]byte, 5)) {
		t.Fatalf("wrong history or early answer disclosed: %x", got)
	}
	for i, side := range seed {
		now = now.Add(2 * time.Second)
		plan := call(w, 1, uint32(side))
		if len(plan) != 2 || plan[0].ID != 681 || binary.LittleEndian.Uint32(plan[0].Payload[9:]) != uint32(side) ||
			binary.LittleEndian.Uint32(plan[0].Payload[13:]) != 1 || plan[1].ID != 14 || current().Passed != uint8(i+1) {
			t.Fatalf("normal round %d: %+v", i, plan)
		}
		if (plan[1].Payload[0] == protocol.DanjiInventorySpace) != (i < 5) {
			t.Fatalf("round %d selected wrong inventory space", i)
		}
		refused(call(w, 1, uint32(side)))
	}
	refused(call(w, 0))
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil || len(bag.Items) != 1 {
		t.Fatalf("bad delivered Lotus awards: %+v %v", bag.Items, err)
	}
	got := map[uint32]uint32{}
	for _, it := range bag.Items {
		got[it.Template] = it.Amount
	}
	if got[10325969] != 0 || got[10325974] != 1 || current().Tokens != 5 || current().Awarded != 0x3f ||
		!w.lotusBoxAt(bag.Items[0].Slot) {
		t.Fatalf("wrong source rewards: %+v", got)
	}
	box := make([]byte, 8)
	binary.LittleEndian.PutUint16(box, bag.Items[0].Slot)
	binary.LittleEndian.PutUint32(box[2:], 1)
	if _, e := alt.openLotusFinalBox(ctx, box, now); e == nil {
		t.Fatal("second character opened another character's final reward")
	}
	if _, _, _, _, _, _, e := openBoosterBox(ctx, store, nil, w.loot, account, w.role, nil, box, nil); e == nil {
		t.Fatal("regular booster service opened a mixed account/character reward")
	}
	if plan, e := w.openLotusFinalBox(ctx, box, now); e != nil || len(plan) != 3 || plan[0].ID != 160 ||
		binary.LittleEndian.Uint16(plan[0].Payload[12:14]) != 2 || plan[1].Payload[0] != 0 || plan[2].Payload[0] != 42 ||
		current().Tokens != 6 || !current().BoxOpened {
		t.Fatalf("native final box failed: %+v %v", plan, e)
	}
	if _, e := w.openLotusFinalBox(ctx, box, now); e == nil {
		t.Fatal("final box opened twice")
	}
	bag, err = inventory.ReadBag(w.role.State)
	if err != nil || len(bag.Items) != 1 || bag.Items[0].Template != catalog.PixelFatiguePotionTemplate || bag.Items[0].Amount != 1 {
		t.Fatalf("mixed reward did not produce exactly one bagged potion: %+v %v", bag.Items, err)
	}
	use44, use507 := make([]byte, 16), make([]byte, 16)
	for _, body := range [][]byte{use44, use507} {
		binary.LittleEndian.PutUint16(body, bag.Items[0].Slot)
	}
	binary.LittleEndian.PutUint32(use44[7:], catalog.PixelFatiguePotionTemplate)
	binary.LittleEndian.PutUint32(use507[7:], 0xeb3) // even the PVF enum must not result in a stock debit
	if plan, err := w.useStackable(use44, nil); err == nil || len(plan) != 0 {
		t.Fatalf("ordinary potion command accepted a Pixel recovery item: %+v %v", plan, err)
	}
	if plan, err := w.useStackableAction(use507, nil); err == nil || len(plan) != 0 {
		t.Fatalf("generic action spent Pixel potion without Pixel recovery: %+v %v", plan, err)
	}
	now = end
	refused(call(w, 0))
	if p := w.syncLotus(pol, now, true); len(p) != 1 || p[0].ID != 14 || p[0].Payload[0] != protocol.DanjiInventorySpace ||
		binary.LittleEndian.Uint32(p[0].Payload[5:9]) != 0xffffffff {
		t.Fatalf("expired event did not clear its isolated account slot: %+v", p)
	}
	if p := w.syncLotus(pol, now, true); len(p) != 0 {
		t.Fatalf("expired event repeatedly emitted packets: %+v", p)
	}
}
