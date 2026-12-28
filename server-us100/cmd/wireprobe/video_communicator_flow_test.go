package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"dfolan/internal/world"
)

func newVideoCommunicatorTestSession(t *testing.T, gold uint32, acceptedQuest uint16, completedQuests []uint16) (*worldSession, *storage.Store) {
	t.Helper()
	ctx := context.Background()

	qc, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	wc, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	prof, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	lootCat, err := catalog.LoadLoot("../../configs/us100/loot.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	bagRules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
	if err != nil {
		t.Fatal(err)
	}
	expRules, err := progression.LoadRules("../../configs/us100/rules.experience.json")
	if err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "video_comm.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	accID, err := store.DevelopmentAccount(ctx, "video_comm_tester")
	if err != nil {
		t.Fatal(err)
	}

	p0 := prof.Professions[0]
	initState := character.State{
		Level:         82,
		Experience:    progCat.Thresholds[81],
		Advancement:   1,
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}
	rawState, err := json.Marshal(initState)
	if err != nil {
		t.Fatal(err)
	}
	rawState, err = inventory.SaveBag(rawState, inventory.Bag{
		Version: "ordinary-bag-v1",
		Gold:    gold,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "SloughTester",
		Profession:    0,
		ConfigVersion: qc.Source.Checksum,
		State:         rawState,
	}, 16)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 7

	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		for _, cid := range completedQuests {
			if err := tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, cid), map[string]any{
				"character_id":   role.ID,
				"quest_id":       cid,
				"config_version": qc.Source.Checksum,
				"status":         "completed",
				"completed_at":   "2026-12-28T08:00:00Z",
			}); err != nil {
				return err
			}
		}
		if acceptedQuest != 0 {
			if err := tx.Put("character_quests", fmt.Sprintf("%d/%d", role.ID, acceptedQuest), map[string]any{
				"character_id":   role.ID,
				"quest_id":       acceptedQuest,
				"config_version": qc.Source.Checksum,
				"status":         "accepted",
				"progress":       1,
				"progress_model": quest.SingleMeetNPC,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	progSvc := &character.ProgressionService{Store: store, Catalog: progCat, Professions: prof, Rules: expRules}
	awarder := &inventory.Awarder{Catalog: lootCat, Rules: bagRules}
	questSvc := &quest.Service{Store: store, Catalog: qc, Professions: prof, Progression: progSvc, Inventory: awarder}

	w := &worldSession{
		account:    accID,
		role:       role,
		level:      82,
		state:      storage.WorldState{Position: storage.WorldPosition{Town: 14, Area: 1, X: 500, Y: 200}},
		service:    &world.Service{Store: store, Catalog: wc},
		characters: &character.Service{Store: store, Catalog: prof},
		quests:     questSvc,
	}
	return w, store
}

func TestVideoCommunicatorQ3734FullFlow(t *testing.T) {
	if !observedGameRequest(protocol.CmdVideoCommunicator) {
		t.Fatalf("CMD %d missing from observedGameRequest", protocol.CmdVideoCommunicator)
	}
	ctx := context.Background()
	w, store := newVideoCommunicatorTestSession(t, 50000, 3734, []uint16{3733})

	plan, code, err := w.handleVideoCommunicator(ctx, []byte{0xd3, 0x01}, nil, time.Now())
	if err != nil || code != 0 {
		t.Fatalf("handleVideoCommunicator failed: code=%d err=%v", code, err)
	}
	if len(plan) < 2 {
		t.Fatalf("expected ACK 467 + NOTI 291, got %d packets: %+v", len(plan), plan)
	}
	if plan[0].Kind != 1 || plan[0].ID != protocol.CmdVideoCommunicator {
		t.Fatalf("first packet = (%d, %d), want (1, 467)", plan[0].Kind, plan[0].ID)
	}
	ack := plan[0].Payload
	if len(ack) != 9 || ack[0] != 1 {
		t.Fatalf("unexpected ACK 467 payload: %x", ack)
	}
	if fee := binary.LittleEndian.Uint32(ack[1:5]); fee != 10000 {
		t.Fatalf("ACK fee = %d, want 10000", fee)
	}
	if rem := binary.LittleEndian.Uint32(ack[5:9]); rem != 40000 {
		t.Fatalf("ACK remainingGold = %d, want 40000", rem)
	}
	if w.role.WireID != 7 {
		t.Fatalf("WireID lost: got %d, want 7", w.role.WireID)
	}

	var found291 bool
	for _, p := range plan[1:] {
		if p.Kind == 0 && p.ID == 291 {
			found291 = true
			if !hasQuestTrigger(p.Payload, 3734, 0) {
				t.Fatalf("NOTI 291 missing Q3734 progress=0: %x", p.Payload)
			}
		}
	}
	if !found291 {
		t.Fatalf("NOTI 291 not emitted in plan: %+v", plan)
	}

	savedRole, err := store.LiveCharacter(w.account, w.role.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(savedRole.State)
	if err != nil {
		t.Fatal(err)
	}
	if bag.Gold != 40000 {
		t.Fatalf("persisted bag.Gold = %d, want 40000", bag.Gold)
	}

	// Idempotent CMD 33 check for hologram NPC 2000 (Q3734 = 0x0e96).
	cmd33 := []byte{0x21, 0x00, 0x96, 0x0e, 0x00, 0x00, 0x00, 0x00}
	pkts33, err := w.questInteraction(cmd33)
	if err != nil || len(pkts33) == 0 || pkts33[0].ID != 291 {
		t.Fatalf("CMD 33 Q3734 failed: pkts=%+v err=%v", pkts33, err)
	}

	// Finish Q3734 via CMD 34 and verify Q3735 (NPC 2000) can be accepted.
	fplan, err := w.finishQuest(protocol.QuestSubmitRequest{ID: 3734, RewardSelection: 65535, Option: 1})
	if err != nil {
		t.Fatalf("finishQuest Q3734 failed: %v", err)
	}
	var finishedAck bool
	for _, p := range fplan {
		if p.Kind == 1 && p.ID == 34 {
			finishedAck = true
		}
	}
	if !finishedAck {
		t.Fatalf("missing ACK 34 for Q3734")
	}

	if _, err := w.quests.Accept(ctx, w.role, 3735); err != nil {
		t.Fatalf("Accept Q3735 failed: %v", err)
	}
}

func TestVideoCommunicatorQ3741(t *testing.T) {
	ctx := context.Background()
	w, store := newVideoCommunicatorTestSession(t, 25000, 3741, []uint16{3740})

	plan, code, err := w.handleVideoCommunicator(ctx, []byte{0xd3, 0x01, 0x00, 0x00}, make([]byte, 16), time.Now())
	if err != nil || code != 0 {
		t.Fatalf("handleVideoCommunicator Q3741 failed: code=%d err=%v", code, err)
	}
	if len(plan) < 2 || plan[0].ID != protocol.CmdVideoCommunicator {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if rem := binary.LittleEndian.Uint32(plan[0].Payload[5:9]); rem != 15000 {
		t.Fatalf("ACK remainingGold = %d, want 15000", rem)
	}
	var found3741 bool
	for _, p := range plan[1:] {
		if p.Kind == 0 && p.ID == 291 && hasQuestTrigger(p.Payload, 3741, 0) {
			found3741 = true
		}
	}
	if !found3741 {
		t.Fatalf("NOTI 291 missing Q3741 progress=0")
	}
	savedRole, err := store.LiveCharacter(w.account, w.role.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(savedRole.State)
	if err != nil {
		t.Fatal(err)
	}
	if bag.Gold != 15000 {
		t.Fatalf("persisted bag.Gold = %d, want 15000", bag.Gold)
	}
}

func TestVideoCommunicatorInsufficientGold(t *testing.T) {
	ctx := context.Background()
	w, store := newVideoCommunicatorTestSession(t, 5000, 3734, []uint16{3733})

	plan, code, err := w.handleVideoCommunicator(ctx, []byte{0xd3, 0x01}, nil, time.Now())
	if err == nil || code != 10 {
		t.Fatalf("expected insufficient gold refusal (code 10), got plan=%+v code=%d err=%v", plan, code, err)
	}

	savedRole, err := store.LiveCharacter(w.account, w.role.ID)
	if err != nil {
		t.Fatal(err)
	}
	bag, err := inventory.ReadBag(savedRole.State)
	if err != nil {
		t.Fatal(err)
	}
	if bag.Gold != 5000 {
		t.Fatalf("gold mutated on refusal: got %d, want 5000", bag.Gold)
	}

	active, err := w.quests.Active(ctx, savedRole)
	if err != nil {
		t.Fatal(err)
	}
	var stillPending bool
	for _, q := range active {
		if q.ID == 3734 && q.Progress == 1 {
			stillPending = true
		}
	}
	if !stillPending {
		t.Fatalf("Q3734 should remain pending on refusal, got %+v", active)
	}
}
