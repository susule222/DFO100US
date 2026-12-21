package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPoongjinTrainingRoomEnterPracticeAndLeave(t *testing.T) {
	pvfPath := discoverInnerPVF(filepath.Join("..", "..", "configs", "us100", "dungeons.generated.json"))
	if pvfPath == "" {
		t.Skip("local inner PVF archive not present; skipping live PVF training room check")
	}

	ctx := context.Background()
	work := t.TempDir()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(work, "training_room.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	conf := filepath.Join("..", "..", "configs", "us100")
	base, err := catalog.LoadDungeons(filepath.Join(conf, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	lootData, err := catalog.LoadLoot(filepath.Join(conf, "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	resolver := newPVFDungeonResolver(pvfPath)
	if resolver == nil {
		t.Fatalf("expected resolver for %s", pvfPath)
	}

	// Ensure Gates is populated (without worldmap 102) so the bypass is exercised.
	if len(base.Gates) == 0 {
		t.Fatal("expected generated dungeons catalog to have non-empty Gates")
	}
	wc := catalog.WorldCatalog{
		Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(39, 0): {
				Town:     39,
				Area:     0,
				Kind:     "[dungeon gate]",
				Walkable: [][4]int32{{0, 0, 2500, 1000}},
			},
		},
	}

	account, err := store.DevelopmentAccount(ctx, "training-room-tester")
	if err != nil {
		t.Fatal(err)
	}
	stJSON, err := inventory.SaveBag(json.RawMessage(`{"level":85}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "TrainingHero",
		ConfigVersion: base.Source.Checksum,
		State:         stJSON,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 12

	// Enable Random Hell (100% chance, min level 1) and Halloween/Campfire to verify they do NOT trigger in Dungeon 5000.
	now := time.Now().UTC()
	pol := events.Neutral()
	pol.HellParty.Enabled = true
	pol.HellParty.TriggerChance = 100
	pol.HellParty.MinDungeonLevel = 1
	pol.HalloweenForest = events.SummerAttendancePolicy{
		Enabled:  true,
		StartsAt: now.Add(-24 * time.Hour).Format(time.RFC3339),
		EndsAt:   now.Add(24 * time.Hour).Format(time.RFC3339),
	}
	polBytes, _ := json.Marshal(pol)
	policyPath := filepath.Join(work, "events.json")
	if err := os.WriteFile(policyPath, polBytes, 0600); err != nil {
		t.Fatal(err)
	}

	// Exhaust fatigue completely (used=limit=1) to prove Training Room needs 0 FP.
	fatigueSvc := &character.FatigueService{
		Store:    store,
		Rules:    character.FatigueRules{DailyLimit: 1, RoomCost: 1, Timezone: "UTC", ResetHour: 6, Source: base.Source.Checksum},
		Location: time.UTC,
	}
	if _, _, err := fatigueSvc.EnterRoom(ctx, account, role.ID, "0123456789abcdef0123456789abcdef", 1, false, now); err != nil {
		t.Fatal(err)
	}
	fpExhausted, err := fatigueSvc.State(ctx, account, role.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if fpExhausted.Used < fpExhausted.Limit {
		t.Fatalf("expected exhausted fatigue, got %+v", fpExhausted)
	}

	w := &worldSession{
		account:    account,
		role:       role,
		level:      85,
		eventsPath: policyPath,
		fatigue:    fatigueSvc,
		characters: &character.Service{Store: store},
		service:    &world.Service{Catalog: wc, Store: store},
		dungeons:   &base,
		dungeonPVF: resolver,
		halloween: &halloweenRuntime{
			catalog:        catalog.DungeonCatalog{Source: base.Source},
			dailyCandidate: true,
			wispTemplate:   catalog.LegacyHalloweenWispTemplate,
		},
		loot: &loot.Service{Store: store, Catalog: lootData},
	}
	w.state.Position = storage.WorldPosition{Town: 39, Area: 0, X: 1902, Y: 270}

	// 1. CMD 15 (5000) from Hendon Myre 39/0 must succeed.
	gateReq := make([]byte, 8)
	binary.LittleEndian.PutUint32(gateReq[0:4], catalog.PoongjinTrainingRoomID)
	gatePlan, err := w.dungeonGateAt(gateReq, now)
	if err != nil {
		t.Fatalf("CMD 15 (%d) failed: %v", catalog.PoongjinTrainingRoomID, err)
	}
	if len(gatePlan) == 0 {
		t.Fatal("expected non-empty enterSelectPlan for CMD 15 (5000)")
	}

	// 2. CMD 16 (5000) must succeed even with 0 remaining fatigue.
	sel := make([]byte, 17)
	binary.LittleEndian.PutUint32(sel[0:4], catalog.PoongjinTrainingRoomID)
	sel[8] = 1 // sso byte observed in live capture
	binary.LittleEndian.PutUint16(sel[9:11], 0xffff)
	run, selPlan, err := w.selectDungeonAt(sel, now)
	if err != nil {
		t.Fatalf("CMD 16 (%d) failed: %v", catalog.PoongjinTrainingRoomID, err)
	}
	if run == nil || run.Definition.ID != catalog.PoongjinTrainingRoomID {
		t.Fatalf("unexpected run: %+v", run)
	}
	if !run.Definition.NoFatigue {
		t.Fatal("expected NoFatigue=true on Training Room session")
	}
	if run.HasHellRoom {
		t.Fatal("Random Hell must NOT spawn in Training Room")
	}
	if run.CampfireSpawned {
		t.Fatal("Campfire Ember must NOT spawn in Training Room")
	}
	for _, m := range run.Monsters {
		if m.Template == catalog.LegacyHalloweenWispTemplate {
			t.Fatal("Halloween Wisp must NOT spawn in Training Room")
		}
	}
	for _, p := range selPlan {
		if p.Kind == 0 && p.ID == 28 && len(p.Payload) > 29 && p.Payload[29] != 0 {
			t.Fatalf("NOTI 28 event object count = %d, want 0 in Training Room", p.Payload[29])
		}
	}

	// 3. CMD 37 completes loading without emitting NOTI 31 or charging fatigue.
	w.activeDungeon = run
	loadPlan, err := w.finishDungeonLoading(make([]byte, 16))
	if err != nil {
		t.Fatalf("CMD 37 failed: %v", err)
	}
	for _, p := range loadPlan {
		if p.Kind == 0 && p.ID == 31 {
			t.Fatal("NOTI 31 (dungeon clear) must NOT be emitted on Training Room load")
		}
	}
	fpAfter, err := fatigueSvc.State(ctx, account, role.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if fpAfter.Used != fpExhausted.Used {
		t.Fatalf("fatigue changed in Training Room: before=%d after=%d", fpExhausted.Used, fpAfter.Used)
	}

	// 4. CMD 39 dynamic training target death is accepted, unowned (no loot/exp), and does not complete.
	deathReq := make([]byte, 64)
	binary.LittleEndian.PutUint32(deathReq[0:4], 4200)
	binary.LittleEndian.PutUint16(deathReq[4:6], role.WireID)
	deathPlan, err := w.monsterDeath(deathReq)
	if err != nil {
		t.Fatalf("CMD 39 dynamic target death failed: %v", err)
	}
	if run.Completed() {
		t.Fatal("Training Room must NOT complete after killing a dynamic target")
	}
	for _, p := range deathPlan {
		if p.Kind == 0 && p.ID == 31 {
			t.Fatal("NOTI 31 must NOT be emitted after killing a dynamic training target")
		}
		if p.Kind == 0 && p.ID == 37 {
			t.Fatal("NOTI 37 (experience) must NOT be emitted after killing a dynamic training target")
		}
	}

	// 5. CMD 42 leaves cleanly back to Hendon Myre 39/0.
	leavePlan, err := w.leaveDungeon()
	if err != nil {
		t.Fatalf("CMD 42 leaveDungeon failed: %v", err)
	}
	if len(leavePlan) < 3 {
		t.Fatalf("expected leaveDungeon plan, got %+v", leavePlan)
	}
	if w.state.Position.Town != 39 || w.state.Position.Area != 0 {
		t.Fatalf("unexpected return position after leaving Training Room: %+v", w.state.Position)
	}
}
