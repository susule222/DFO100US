package character

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestSkillStyleLicenseSwitchAndLearn(t *testing.T) {
	ctx := context.Background()
	cat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	learn, err := LoadLearningCatalog("../../configs/us100/skills.generated.json", cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "skill_style.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	prof := cat.Professions[0]
	raw, err := json.Marshal(State{
		Level:         15,
		SourceSHA256:  prof.RawSHA256,
		InitialSkills: prof.InitialSkills,
		SkillPoints:   [2]uint16{200, 200},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Put 2 tickets (821) in bag slot 77 to verify only one is consumed.
	raw, err = inventory.SaveBag(raw, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 77, Template: SkillStyleLicenseTemplate, Amount: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	role := storage.Character{ID: 48, AccountID: 1, Name: "StyleTest", Profession: 0, WireID: 1, ConfigVersion: cat.Source.Checksum, State: raw}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 1, "name": "StyleTest", "profession": 0,
			"wire_id": 1, "config_version": cat.Source.Checksum, "state": json.RawMessage(raw),
		})
	}); err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, Catalog: cat, Learning: learn}

	// While locked: switch and tree-1 learn must fail.
	if _, _, _, err := svc.SwitchSkillTree(ctx, role, "sw-locked", 0); !errors.Is(err, ErrSkillStyleNotExpanded) {
		t.Fatalf("expected ErrSkillStyleNotExpanded, got %v", err)
	}
	buyTree1 := protocol.SkillPurchase{Tree: 1, Entries: []protocol.SkillPurchaseEntry{{ID: 46, Delta: 1}}}
	if _, _, err := svc.Learn(ctx, role, "learn-locked", buyTree1); !errors.Is(err, ErrSkillStyleNotExpanded) {
		t.Fatalf("expected tree-1 learn refusal while locked, got %v", err)
	}

	// Apply license: consumes exactly 1 ticket and unlocks Style II on tree 0.
	saved, slot, rem, applied, err := svc.ApplySkillStyleLicense(ctx, role)
	if err != nil || !applied || slot != 77 || rem != 1 {
		t.Fatalf("ApplySkillStyleLicense: slot=%d rem=%d applied=%v err=%v", slot, rem, applied, err)
	}
	var st State
	if err := json.Unmarshal(saved.State, &st); err != nil {
		t.Fatal(err)
	}
	if !st.SkillStyleExpanded || st.ActiveSkillTree != 0 {
		t.Fatalf("unexpected state after unlock: expanded=%v active=%d", st.SkillStyleExpanded, st.ActiveSkillTree)
	}
	// Second call is a no-op and preserves the remaining ticket.
	saved2, _, _, applied2, err := svc.ApplySkillStyleLicense(ctx, saved)
	if err != nil || applied2 {
		t.Fatalf("second ApplySkillStyleLicense: applied=%v err=%v", applied2, err)
	}
	bag, err := inventory.ReadBag(saved2.State)
	if err != nil || len(bag.Items) != 1 || bag.Items[0].Amount != 1 {
		t.Fatalf("expected 1 ticket remaining, got %+v err=%v", bag.Items, err)
	}

	// Switch 0 -> 1 -> 0 persists and emits the matching NOTI 2 byte.
	sw1, newTree, applied, err := svc.SwitchSkillTree(ctx, saved, "sw-1", 0)
	if err != nil || !applied || newTree != 1 {
		t.Fatalf("switch 0->1: tree=%d applied=%v err=%v", newTree, applied, err)
	}
	basic1, err := svc.EntryBasicProbe(sw1, [2]byte{1, 20})
	if err != nil {
		t.Fatal(err)
	}
	if got := basic1[247+len("StyleTest")]; got != 1 {
		t.Fatalf("NOTI 2 byte after switch to 1 = %#x, want 0x01", got)
	}

	// Skill 46 starts at rank 1 for Slayer; Delta=1 on tree 1 raises it to 2 while tree 0 stays untouched.
	buySel := protocol.SkillPurchase{Selected: true, Entries: []protocol.SkillPurchaseEntry{{ID: 46, Delta: 1}}}
	learned, applied, err := svc.Learn(ctx, sw1, "learn-t1", buySel)
	if err != nil || !applied {
		t.Fatalf("learn tree 1: applied=%v err=%v", applied, err)
	}
	var stLearn State
	if err := json.Unmarshal(learned.State, &stLearn); err != nil {
		t.Fatal(err)
	}
	if stLearn.LearnedSkills[1][46] != 2 || stLearn.LearnedSkills[0][46] != 0 {
		t.Fatalf("expected skill 46 learned only on tree 1 (rank 2): t0=%d t1=%d", stLearn.LearnedSkills[0][46], stLearn.LearnedSkills[1][46])
	}
	ack, err := svc.LearningResponse(learned, buySel)
	if err != nil || ack[0] != 1 || ack[1] != 1 {
		t.Fatalf("LearningResponse tree 1: ack=%x err=%v", ack, err)
	}

	sw0, backTree, applied, err := svc.SwitchSkillTree(ctx, learned, "sw-2", 1)
	if err != nil || !applied || backTree != 0 {
		t.Fatalf("switch 1->0: tree=%d applied=%v err=%v", backTree, applied, err)
	}
	basic0, err := svc.EntryBasicProbe(sw0, [2]byte{1, 20})
	if err != nil {
		t.Fatal(err)
	}
	if got := basic0[247+len("StyleTest")]; got != 0 {
		t.Fatalf("NOTI 2 byte after switch to 0 = %#x, want 0x00", got)
	}
}

func TestSkillStyleLicenseConsumesSingleEventTicketToZero(t *testing.T) {
	ctx := context.Background()
	cat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "skill_style_event.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	prof := cat.Professions[0]
	raw, _ := json.Marshal(State{Level: 10, SourceSHA256: prof.RawSHA256, InitialSkills: prof.InitialSkills})
	raw, err = inventory.SaveBag(raw, inventory.Bag{
		Version: "ordinary-bag-v1",
		Items:   []inventory.BagItem{{Slot: 12, Template: SkillStyleLicenseEventTemplate, Amount: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	role := storage.Character{ID: 49, AccountID: 1, Name: "EvtTest", Profession: 0, WireID: 2, ConfigVersion: cat.Source.Checksum, State: raw}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "49", map[string]any{
			"id": 49, "account_id": 1, "name": "EvtTest", "profession": 0,
			"wire_id": 2, "config_version": cat.Source.Checksum, "state": json.RawMessage(raw),
		})
	}); err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, Catalog: cat}
	saved, slot, rem, applied, err := svc.ApplySkillStyleLicense(ctx, role)
	if err != nil || !applied || slot != 12 || rem != 0 {
		t.Fatalf("event ticket apply: slot=%d rem=%d applied=%v err=%v", slot, rem, applied, err)
	}
	bag, err := inventory.ReadBag(saved.State)
	if err != nil || len(bag.Items) != 0 {
		t.Fatalf("expected empty bag, got %+v err=%v", bag.Items, err)
	}
}
