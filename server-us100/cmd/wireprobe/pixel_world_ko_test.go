package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
)

func TestPixelWorldPlayerKOIsWitnessedAndCannotPayAKill(t *testing.T) {
	dir := os.Getenv("US100_TEST_PIXEL_WORLD_PREVIEW")
	if dir == "" {
		t.Skip("paired original 617 starter source required")
	}
	rt, err := loadWisdomPreview(filepath.Join(dir, "wisdom-combined-profile.json"))
	if err != nil || rt.pixelOpen == nil || rt.pixelOpen.encounters == nil || rt.pixelOpen.koHold != 90*time.Second {
		t.Fatalf("missing paired starter KO proof: %v", err)
	}
	start, err := time.Parse(time.RFC3339, rt.pixelOpen.window.StartsAt)
	if err != nil {
		t.Fatal(err)
	}
	at := start.Add(12 * time.Hour)
	f := newPassFlowFixture(t, 516)
	role := f.role(t, "PixelDown", 1, 4)
	role.WireID = 37
	var cat catalog.LootCatalog
	cat.Source.Checksum = rt.source
	base := worldSession{account: f.account, role: role, legacyBatchPreview: true, wisdom: rt,
		characters: &character.Service{Store: f.store}, loot: &loot.Service{Store: f.store, Catalog: cat}}
	w := base
	ctx := context.Background()
	open := func(ws *worldSession, now time.Time) {
		t.Helper()
		if !ws.pixelTrialAdvertised(now) {
			t.Fatal("no paired first-entry owner")
		}
		out, err := ws.handleEventCommand(ctx, protocol.CmdEventQuery, nativeEventQueryPlain(t, makeEventCMD(617, 10)), now)
		if err != nil || len(out) != 2 || out[0].ID != protocol.NotiPixelSnapshot {
			t.Fatalf("no native opening snapshot: %v", err)
		}
	}
	open(&w, at)
	who, ok := w.pixelTrialScope(at)
	if !ok {
		t.Fatal("not the paired role")
	}
	t.Run("stock_self_signal_is_ack_only", func(t *testing.T) {
		live := w
		live.pixelNativeSelfTap = &pixelNativeSelfTap{who: who, day: live.pixelTrialDay(at), done: make(chan struct{})}
		live.pixelNativeSelfTap.observe(pixelNativeSelf{actor: 1, HP: 500, Max: 1000}, at.Add(-time.Second))
		live.pixelNativeSelfTap.observe(pixelNativeSelf{actor: 1, HP: 0, Max: 1000}, at)
		rev := f.store.Database().Revision()
		out, err := live.handleEventCommand(ctx, protocol.CmdEventQuery, nativeEventQueryPlain(t, makeEventCMD(617, 3)), at)
		if err != nil || len(out) != 1 || out[0].Name != "event_617_native_self_ko_ack" ||
			!bytes.Equal(out[0].Payload, protocol.PixelPlayerKOACK()) || f.store.Database().Revision() != rev {
			t.Fatalf("expected acknowledgement without a persisted reward or replay receipt: %v", err)
		}
		out, err = live.handleEventCommand(ctx, protocol.CmdEventQuery, nativeEventQueryPlain(t, makeEventCMD(617, 4, 9)), at)
		if err != nil || len(out) != 1 || !bytes.Equal(out[0].Payload, protocol.EventActionRefused(2, 617)) ||
			f.store.Database().Revision() != rev {
			t.Fatal("the self witness cannot claim an enemy kill")
		}
	})
	spawn := -1
	for i, a := range rt.pixelOpen.encounters.Spawns {
		if a.Monster == catalog.PixelGoblinTemplate {
			spawn = i
			break
		}
	}
	if spawn < 0 {
		t.Fatal("starter opponent missing")
	}
	goblin := rt.pixelOpen.encounters.Spawns[spawn]
	scene, err := w.stagePixelWorldStarter(ctx, spawn, at)
	if err != nil {
		t.Fatal(err)
	}
	request := makeEventCMD(617, protocol.PixelPlayerKOReport)
	refuse := func(ws *worldSession, when time.Time, request []byte) {
		t.Helper()
		rev := f.store.Database().Revision()
		out, err := ws.handleEventCommand(ctx, protocol.CmdEventQuery, nativeEventQueryPlain(t, request), when)
		if err != nil || len(out) != 1 || !bytes.Equal(out[0].Payload, protocol.EventActionRefused(2, 617)) ||
			f.store.Database().Revision() != rev {
			t.Fatalf("unwitnessed report advanced 617: %v", err)
		}
	}
	refuse(&w, at, request)
	var hp uint32 = 1000
	for sequence := uint32(1); hp != 0 && sequence <= 50; sequence++ {
		at = at.Add(time.Second)
		hit, err := w.pixelWorldContact(scene, sequence, true, goblin.X, goblin.Y, at)
		if err != nil || hit.PlayerHP >= hp || hit.MonsterHP != 1040 {
			t.Fatalf("source monster did not produce a normal hit: %+v %v", hit, err)
		}
		hp = hit.PlayerHP
	}
	if hp != 0 {
		t.Fatal("isolated repeated source hits did not prove a knockout")
	}
	for range 2 {
		rev := f.store.Database().Revision()
		out, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, nativeEventQueryPlain(t, request), at)
		if err != nil || len(out) != 1 || out[0].ID != protocol.CmdEventQuery ||
			!bytes.Equal(out[0].Payload, protocol.PixelPlayerKOACK()) || f.store.Database().Revision() != rev {
			t.Fatalf("witnessed transition needs a read-only action-3 ACK: %v", err)
		}
	}
	refuse(&w, at, makeEventCMD(617, 4, catalog.PixelGoblinTemplate))
	refuse(&w, at, makeEventCMD(617, 3, 1)) // native death has no argument
	view, err := f.store.ReadPixelCandidateView(ctx, who, w.pixelTrialDay(at), rt.pixelOpen.fatigue)
	if err != nil || view.Fatigue.Left != 156 || view.Fatigue.TotalEXP != 0 || view.EncounterKills != 0 {
		t.Fatalf("player loss was counted as a monster win: %+v %v", view, err)
	}
	reconnected := base
	open(&reconnected, at)
	refuse(&reconnected, at, request)
	if _, err := reconnected.stagePixelWorldStarter(ctx, spawn, at.Add(90*time.Second-time.Nanosecond)); err == nil {
		t.Fatal("reconnect bypassed the persisted starter hold")
	}
	next, err := reconnected.stagePixelWorldStarter(ctx, spawn, at.Add(90*time.Second))
	if err != nil || next == scene {
		t.Fatalf("trusted restart did not allocate a clean scene: %v", err)
	}
	refuse(&reconnected, at.Add(90*time.Second), request)
}
