package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
)

func setupLevelUpTicketTestWorld(t *testing.T, startLevel byte, items []inventory.BagItem) *worldSession {
	t.Helper()
	ctx := context.Background()
	prof, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progCat, err := catalog.LoadProgression("../../configs/us100/progression.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	progRules, err := progression.LoadRules("../../configs/us100/rules.experience.json")
	if err != nil {
		t.Fatal(err)
	}
	learn, err := character.LoadLearningCatalog("../../configs/us100/skills.generated.json", prof.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "levelup410.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	accID, err := store.DevelopmentAccount(ctx, "lvup_tester")
	if err != nil {
		t.Fatal(err)
	}
	p0 := prof.Professions[0]
	var startExp uint64
	if startLevel > 1 {
		startExp = progCat.Thresholds[int(startLevel)-2] + 1234
	}
	st := character.State{
		Level:         startLevel,
		Experience:    startExp,
		Advancement:   5,
		SkillPoints:   [2]uint16{100, 100},
		SourceSHA256:  p0.RawSHA256,
		Attributes:    p0.InitialAttributes,
		InitialSkills: p0.InitialSkills,
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = inventory.SaveBag(raw, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   items,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     accID,
		Name:          "LvTester",
		Profession:    0,
		ConfigVersion: prof.Source.Checksum,
		State:         raw,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 10
	return &worldSession{
		account: accID,
		role:    role,
		level:   startLevel,
		characters: &character.Service{
			Store:    store,
			Catalog:  prof,
			Learning: learn,
			V224:     true,
		},
		progression: &character.ProgressionService{
			Store:       store,
			Catalog:     progCat,
			Professions: prof,
			Rules:       progRules,
		},
	}
}

func TestUseLevelUpTicket50007821LiveFlow(t *testing.T) {
	// Live US100 ticket: 50007821 (升级券 Lv.1-99) at slot 74 on a Lv.38 character.
	w := setupLevelUpTicketTestWorld(t, 38, []inventory.BagItem{
		{Slot: 74, Template: 50007821, Amount: 1},
	})
	payload := []byte{0x4a, 0x00, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	rawFrame := []byte{0x01, 0x9a, 0x01, 0x1d, 0, 0, 0, 1, 2, 3, 4}

	plan, err := w.useLevelUpTicket(payload, rawFrame)
	if err != nil {
		t.Fatalf("useLevelUpTicket failed: %v", err)
	}
	if w.level != 39 {
		t.Fatalf("expected level 39, got %d", w.level)
	}
	var st character.State
	if err := json.Unmarshal(w.role.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.Level != 39 {
		t.Fatalf("persisted level=%d, want 39", st.Level)
	}
	wantExp := w.progression.Catalog.Thresholds[39-2]
	if st.Experience != wantExp {
		t.Fatalf("persisted exp=%d, want %d", st.Experience, wantExp)
	}
	wantSPGain := w.progression.Catalog.SkillPoints[39]
	if st.SkillPoints[0] != 100+wantSPGain || st.SkillPoints[1] != 100+wantSPGain {
		t.Fatalf("persisted SP=%v, want %d", st.SkillPoints, 100+wantSPGain)
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(bag.Items) != 0 {
		t.Fatalf("expected ticket consumed from slot 74, remaining=%+v", bag.Items)
	}

	var sawAck, sawInv, sawExp, sawSkills, sawAdd, sawRecalc bool
	for _, pkt := range plan {
		switch {
		case pkt.Kind == 1 && pkt.ID == protocol.CmdUseLevelUpTicket:
			sawAck = true
			if len(pkt.Payload) != 16 || pkt.Payload[0] != 1 || binary.LittleEndian.Uint16(pkt.Payload[1:3]) != 74 {
				t.Fatalf("unexpected ACK 410: %x", pkt.Payload)
			}
			if gotSP := binary.LittleEndian.Uint16(pkt.Payload[12:14]); gotSP != wantSPGain {
				t.Fatalf("ACK 410 spGain=%d, want %d", gotSP, wantSPGain)
			}
		case pkt.Kind == 0 && pkt.ID == 14:
			sawInv = true
		case pkt.Kind == 0 && pkt.ID == 37:
			sawExp = true
			if pkt.Payload[0] != 39 {
				t.Fatalf("NOTI 37 level=%d, want 39", pkt.Payload[0])
			}
		case pkt.Kind == 0 && pkt.ID == 19:
			sawSkills = true
		case pkt.Kind == 0 && pkt.ID == 2:
			sawAdd = true
		case pkt.Kind == 0 && pkt.ID == 33:
			sawRecalc = true
		}
	}
	if !sawAck || !sawInv || !sawExp || !sawSkills || !sawAdd || !sawRecalc {
		t.Fatalf("missing expected packets: ack=%v inv=%v exp=%v skills=%v add=%v recalc=%v",
			sawAck, sawInv, sawExp, sawSkills, sawAdd, sawRecalc)
	}

	// Idempotent replay with the same rawFrame must not level up again.
	if _, err := w.useLevelUpTicket(payload, rawFrame); err != nil {
		t.Fatalf("replay failed: %v", err)
	}
	if w.level != 39 {
		t.Fatalf("replay mutated level to %d", w.level)
	}
}

func TestUseLevelUpTicketTPAndMultiLevelAndCap(t *testing.T) {
	// 1. Lv.49 -> Lv.50 grants +1 TP.
	w := setupLevelUpTicketTestWorld(t, 49, []inventory.BagItem{
		{Slot: 74, Template: 50007821, Amount: 2},
	})
	payload := []byte{0x4a, 0x00, 0x00, 0, 0, 0, 0, 0}
	plan, err := w.useLevelUpTicket(payload, []byte("frame-lv49"))
	if err != nil {
		t.Fatalf("Lv.49 ticket failed: %v", err)
	}
	if w.level != 50 {
		t.Fatalf("level=%d, want 50", w.level)
	}
	if gotTP := binary.LittleEndian.Uint16(plan[0].Payload[14:16]); gotTP != 1 {
		t.Fatalf("ACK 410 tpGain=%d, want 1", gotTP)
	}
	bag, _ := inventory.ReadBag(w.role.State)
	if len(bag.Items) != 1 || bag.Items[0].Amount != 1 {
		t.Fatalf("expected 1 ticket remaining, got %+v", bag.Items)
	}

	// 2. +10 ticket (10319069) jumps 10 levels (Lv.50 -> Lv.60) and grants 10 TP.
	w10 := setupLevelUpTicketTestWorld(t, 50, []inventory.BagItem{
		{Slot: 70, Template: 10319069, Amount: 1},
	})
	plan10, err := w10.useLevelUpTicket([]byte{70, 0, 0}, []byte("frame-lv50-plus10"))
	if err != nil {
		t.Fatalf("+10 ticket failed: %v", err)
	}
	if w10.level != 60 {
		t.Fatalf("+10 ticket level=%d, want 60", w10.level)
	}
	if gotTP := binary.LittleEndian.Uint16(plan10[0].Payload[14:16]); gotTP != 10 {
		t.Fatalf("+10 ticket tpGain=%d, want 10", gotTP)
	}

	// 3. Refusal at LevelCap (Lv.100) leaves ticket untouched.
	wCap := setupLevelUpTicketTestWorld(t, 100, []inventory.BagItem{
		{Slot: 74, Template: 50007821, Amount: 1},
	})
	if _, err := wCap.useLevelUpTicket(payload, []byte("frame-cap")); err == nil {
		t.Fatal("expected refusal at level cap 100")
	}
	bagCap, _ := inventory.ReadBag(wCap.role.State)
	if len(bagCap.Items) != 1 || bagCap.Items[0].Amount != 1 {
		t.Fatalf("ticket must not be consumed on refusal, got %+v", bagCap.Items)
	}
}
