package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func explorerClaimRequest(mode, target uint32) []byte {
	p := make([]byte, 8)
	binary.LittleEndian.PutUint32(p, mode)
	binary.LittleEndian.PutUint32(p[4:], target)
	return p
}

func TestExplorerAchievementSnapshotAndOverview(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	ws, store, account := setupAdventureTestEnv(t, 37, 3)
	add := func(account int64, name string, job int, level byte, title bool) uint32 {
		t.Helper()
		raw, err := json.Marshal(character.State{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		bag := inventory.Bag{Version: "ordinary-bag-v1"}
		if title {
			bag.Worn = []inventory.BagEquipment{{Slot: 13, Template: 100332381}}
		}
		raw, err = inventory.SaveBag(raw, bag)
		if err != nil {
			t.Fatal(err)
		}
		role := storage.Character{AccountID: account, Name: name, Profession: byte(job), State: raw, ConfigVersion: ws.role.ConfigVersion}
		if _, err := store.CreateCharacter(ctx, role, 20); err != nil {
			t.Fatal(err)
		}
		return ws.characters.Equipment.AdventurerFame(raw)
	}
	fame := add(account, "MagicFame", 3, 41, true)
	add(account, "OtherSlayer", 0, 21, false)
	another, err := store.DevelopmentAccount(ctx, "ach_other")
	if err != nil {
		t.Fatal(err)
	}
	add(another, "ForeignSlayer", 0, 110, true)
	if fame == 0 {
		t.Fatal("test title supplied no fame")
	}
	entry := adventurePacketsOnEntryWithContext(store, account, ws.role.WireID, 1, ws.characters.Equipment, now)
	if len(entry) < 3 || entry[2].ID != protocol.NotiAdventureAchievements {
		t.Fatal("entry did not sync achievements")
	}
	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureOverview, make([]byte, 16), now)
	if err != nil || len(plan) != 3 {
		t.Fatalf("overview: %+v / %v", plan, err)
	}
	payload := plan[2].Payload
	if !bytes.Equal(entry[2].Payload, payload) || !bytes.HasSuffix(plan[0].Payload, payload) {
		t.Fatal("entry and ACK 1395 did not carry the same 2175 data")
	}
	if len(payload) != 14+12*(3+33) || binary.LittleEndian.Uint32(payload) != 3 || binary.LittleEndian.Uint32(payload[40:]) != 33 {
		t.Fatalf("wrong COS categories/objectives: %x", payload)
	}
	for id, want := range map[uint32]uint32{101002: fame, 101003: 37, 101004: 0, 101006: 41, 101019: 0, 101022: fame} {
		start := 44 + 12*int(id-101002)
		got := payload[start : start+12]
		if binary.LittleEndian.Uint32(got) != id || binary.LittleEndian.Uint32(got[4:]) != 1 || binary.LittleEndian.Uint32(got[8:]) != want {
			t.Errorf("objective %d=%x, want tier 1 value %d", id, got, want)
		}
	}
}

func TestExplorerAchievementClaimAndStageAtomic(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	ws, store, account := setupAdventureTestEnv(t, 100, 1)
	claim := func(payload []byte, result byte) []outboundPacket {
		t.Helper()
		plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureAchievementClaim, payload, now)
		if err != nil || len(plan) == 0 || plan[0].ID != protocol.CmdAdventureAchievementClaim || plan[0].Payload[0] != result {
			t.Fatalf("claim %x = %+v / %v, want status %d", payload, plan, err, result)
		}
		return plan
	}
	for _, req := range [][]byte{
		explorerClaimRequest(2, explorerFameObjective),            // no worn gear
		explorerClaimRequest(2, explorerJobLevelFirst+1),          // wrong job
		explorerClaimRequest(2, 8),                                // obsolete placeholder
		explorerClaimRequest(1, 999),                              // invalid category
		explorerClaimRequest(3, explorerJobLevelFirst),            // invalid mode
		append(explorerClaimRequest(2, explorerJobLevelFirst), 1), // invalid tail
	} {
		claim(req, 0)
	}
	levelClaim := append(explorerClaimRequest(2, explorerJobLevelFirst), make([]byte, 8)...)
	// Force capacity failure; objective, stage tiers, and all item writes must roll back.
	rules := ws.loot.BagRules
	ws.loot.BagRules.Slots = nil
	claim(levelClaim, 0)
	claims, err := store.ExplorerAchievementClaims(account)
	if err != nil || claims.Objectives[explorerJobLevelFirst] != 0 || claims.Categories[1] != 0 || claims.Categories[explorerCharacterCategory] != 0 {
		t.Fatalf("failed reward consumed objective or stage: %+v / %v", claims, err)
	}
	ws.loot.BagRules = rules

	plan := claim(levelClaim, 1)
	if len(plan) != 3 || plan[1].Kind != 0 || plan[1].ID != protocol.NotiAdventureAchievementStage || plan[2].Kind != 0 || plan[2].ID != 14 {
		t.Fatalf("claim reaching stage thresholds did not emit stage noti + sync inventory: %+v", plan)
	}
	p := plan[0].Payload
	// Both category and objective arrays in ACK 1982 use (id, tier, value).
	want := []uint32{3, 1, 2, 111, 100, 1, 111, 101, 2, 111, 1, 101003, 10, 100}
	got := []uint32{}
	for i := 1; i+4 <= len(p); i += 4 {
		got = append(got, binary.LittleEndian.Uint32(p[i:]))
	}
	if !slices.Equal(got, want) || len(p) != 1+len(want)*4 {
		t.Fatalf("claimed achievement wire=%v want %v", got, want)
	}
	claim(levelClaim, 0)
	claim(explorerClaimRequest(1, explorerCharacterCategory), 0)
	role, err := store.LiveCharacter(account, ws.role.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		t.Fatal(err)
	}
	items := map[uint32]uint32{}
	for _, item := range bag.Items {
		items[item.Template] += item.Amount
	}
	if len(items) != 2 || items[10327325] != 1 || items[10327264] != 10 {
		t.Fatalf("stage bag=%v", items)
	}
	// Use a new store handle to verify durable claims, not session memory.
	reopened, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(filepath.Dir(store.Database().Path()), "adventure_test.db"), RequireExisting: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	claims, err = reopened.ExplorerAchievementClaims(account)
	if err != nil || claims.Objectives[101003] != 9 || claims.Categories[1] != 1 || claims.Categories[101] != 1 {
		t.Fatalf("claims after reopening: %+v / %v", claims, err)
	}
}

func TestExplorerAchievementClaimAllSubcategory(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	ws, store, account := setupAdventureTestEnv(t, 61, 1)
	raw, err := json.Marshal(character.State{Level: 35})
	if err != nil {
		t.Fatal(err)
	}
	raw, err = inventory.SaveBag(raw, inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     account,
		Name:          "FighterTwo",
		Profession:    1,
		State:         raw,
		ConfigVersion: ws.role.ConfigVersion,
	}, 20); err != nil {
		t.Fatal(err)
	}

	plan, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureAchievementClaim, explorerClaimRequest(1, explorerCharacterCategory), now)
	if err != nil || len(plan) != 1 || plan[0].ID != protocol.CmdAdventureAchievementClaim || plan[0].Payload[0] != 1 {
		t.Fatalf("subcategory claim-all failed: plan=%+v err=%v", plan, err)
	}
	got := []uint32{}
	p := plan[0].Payload
	for i := 1; i+4 <= len(p); i += 4 {
		got = append(got, binary.LittleEndian.Uint32(p[i:]))
	}
	want := []uint32{3, 1, 1, 24, 100, 1, 24, 101, 1, 24, 2, 101003, 6, 61, 101004, 3, 35}
	if !slices.Equal(got, want) || len(p) != 1+len(want)*4 {
		t.Fatalf("claim-all wire=%v want %v", got, want)
	}

	for _, req := range [][]byte{
		explorerClaimRequest(1, explorerCharacterCategory),
		explorerClaimRequest(2, explorerJobLevelFirst),
	} {
		again, _, err := ws.handleAdventureCommand(ctx, protocol.CmdAdventureAchievementClaim, req, now)
		if err != nil || len(again) != 1 || again[0].Payload[0] != 0 {
			t.Fatalf("expected refusal after claim-all for %x: %+v / %v", req, again, err)
		}
	}
	claims, err := store.ExplorerAchievementClaims(account)
	if err != nil || claims.Objectives[101003] != 5 || claims.Objectives[101004] != 2 || explorerPoints(claims) != 24 {
		t.Fatalf("unexpected persisted claims after claim-all: %+v / %v", claims, err)
	}
}
