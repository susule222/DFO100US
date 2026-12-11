package character

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestTacticianSlayerEight(t *testing.T) {
	ctx := context.Background()
	cat, e := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	learn, e := LoadLearningCatalog("../../configs/us100/skills.generated.json", cat.Source.Checksum)
	if e != nil {
		t.Fatal(e)
	}
	store, e := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "fixture.db")})
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	prof := cat.Professions[0]
	raw, _ := json.Marshal(State{Level: 8, SourceSHA256: prof.RawSHA256, InitialSkills: prof.InitialSkills, SkillPoints: [2]uint16{100, 210}})
	role := storage.Character{ID: 39, AccountID: 41, Profession: 0, WireID: 1, ConfigVersion: cat.Source.Checksum, State: raw}
	svc := Service{Store: store, Catalog: cat, Learning: learn}
	setEnd := func(end int64) {
		t.Helper()
		if e := store.Database().Mutate(func(tx *db100.Tx) error { return tx.Put("us224_account_premium", "41", map[byte]int64{27: end}) }); e != nil {
			t.Fatal(e)
		}
	}
	if e = store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "39", map[string]any{"id": 39, "account_id": 41, "profession": 0, "wire_id": 1, "config_version": cat.Source.Checksum, "state": json.RawMessage(raw)})
	}); e != nil {
		t.Fatal(e)
	}
	req := protocol.SkillPurchase{Entries: []protocol.SkillPurchaseEntry{{ID: 58, Delta: 1}, {ID: 65, Delta: 1}}}
	if _, _, e := svc.Learn(ctx, role, "no", req); e == nil {
		t.Fatal("without contract")
	}
	setEnd(time.Now().Unix() + 600)
	got, a, e := svc.Learn(ctx, role, "yes", req)
	if e != nil || !a {
		t.Fatal(a, e)
	}
	var st State
	json.Unmarshal(got.State, &st)
	if st.Level != 8 || st.SkillPoints[0] != 70 || st.LearnedSkills[0][58] != 1 || st.LearnedSkills[0][65] != 1 {
		t.Fatal(st)
	}
	if _, a, e = svc.Learn(ctx, got, "yes", req); e != nil || a {
		t.Fatal("duplicate", a, e)
	}
	if _, e = svc.EntrySkills(got); e != nil {
		t.Fatal(e)
	}
	setEnd(time.Now().Unix() - 1)
	got, e = svc.settleTactician(ctx, got)
	if e != nil {
		t.Fatal(e)
	}
	var after State
	json.Unmarshal(got.State, &after)
	if after.SkillPoints[0] != 100 || after.LearnedSkills[0][58] != 0 || after.LearnedSkills[0][65] != 0 || len(after.TacticianRanks) != 0 {
		t.Fatal(after)
	}
	again, e := svc.settleTactician(ctx, got)
	if e != nil || string(again.State) != string(got.State) {
		t.Fatal("double refund")
	}
}

func TestTacticianTPSkillsLearnRefundAndExpiry(t *testing.T) {
	ctx := context.Background()
	cat, e := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	learn, e := LoadLearningCatalog("../../configs/us100/skills.generated.json", cat.Source.Checksum)
	if e != nil {
		t.Fatal(e)
	}
	store, e := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "tp-tact.db")})
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()

	prof := cat.Professions[0]
	raw, _ := json.Marshal(State{
		Level:           51,
		Advancement:     5,
		SourceSHA256:    prof.RawSHA256,
		InitialSkills:   prof.InitialSkills,
		SkillPoints:     [2]uint16{180, 4320},
		TechniquePoints: [2]uint16{4, 4},
		LearnedSkills: [2]map[uint16]byte{
			{8: 2, 20: 2, 291: 6},
			{},
		},
	})
	role := storage.Character{ID: 48, AccountID: 42, Profession: 0, WireID: 1, ConfigVersion: cat.Source.Checksum, State: raw}
	svc := Service{Store: store, Catalog: cat, Learning: learn}
	if e = store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{"id": 48, "account_id": 42, "profession": 0, "wire_id": 1, "config_version": cat.Source.Checksum, "state": json.RawMessage(raw)})
	}); e != nil {
		t.Fatal(e)
	}
	setEnd := func(end int64) {
		t.Helper()
		if e := store.Database().Mutate(func(tx *db100.Tx) error { return tx.Put("us224_account_premium", "42", map[byte]int64{27: end}) }); e != nil {
			t.Fatal(e)
		}
	}

	// Without Tactician contract, Lv 51 cannot learn 161 rank 2 (requires Lv 55).
	buyReq := protocol.SkillPurchase{Entries: []protocol.SkillPurchaseEntry{{ID: 161, Delta: 2}, {ID: 143, Delta: 1}}}
	if _, _, e := svc.Learn(ctx, role, "tp-no-contract", buyReq); e == nil || e.Error() != "character level does not allow skill rank" {
		t.Fatalf("expected level gate without contract, got %v", e)
	}

	// With active Tactician (+5 => effLevel 56), buying 161x2 + 143x1 succeeds (TP 4 -> 0).
	setEnd(time.Now().Unix() + 600)
	got, applied, e := svc.Learn(ctx, role, "tp-buy-with-contract", buyReq)
	if e != nil || !applied {
		t.Fatalf("expected TP learn with Tactician to succeed, applied=%v err=%v", applied, e)
	}
	var st State
	json.Unmarshal(got.State, &st)
	if st.TechniquePoints[0] != 0 || st.LearnedSkills[0][161] != 2 || st.LearnedSkills[0][143] != 1 || st.TacticianRanks[161][2] != 1 {
		t.Fatalf("unexpected TP state after Tactician purchase: %+v", st)
	}

	// Refund 161 rank 2 cleanly restores 1 TP and clears TacticianRanks[161].
	refReq := protocol.SkillPurchase{Entries: []protocol.SkillPurchaseEntry{{ID: 161, Delta: 1, Refund: 1}}}
	got, applied, e = svc.Learn(ctx, got, "tp-refund-rank2", refReq)
	if e != nil || !applied {
		t.Fatalf("TP refund failed: applied=%v err=%v", applied, e)
	}
	st = State{}
	json.Unmarshal(got.State, &st)
	if st.TechniquePoints[0] != 1 || st.LearnedSkills[0][161] != 1 || len(st.TacticianRanks[161]) != 0 {
		t.Fatalf("unexpected TP state after rank 2 refund: %+v", st)
	}

	// Buy Lv 55 TP skill 311 (cost 1 TP), then expire Tactician and verify TP is refunded.
	buy311 := protocol.SkillPurchase{Entries: []protocol.SkillPurchaseEntry{{ID: 311, Delta: 1}}}
	got, applied, e = svc.Learn(ctx, got, "tp-buy-311", buy311)
	if e != nil || !applied {
		t.Fatalf("TP buy 311 failed: applied=%v err=%v", applied, e)
	}
	setEnd(time.Now().Unix() - 1)
	got, e = svc.settleTactician(ctx, got)
	if e != nil {
		t.Fatalf("settleTactician failed: %v", e)
	}
	var after State
	json.Unmarshal(got.State, &after)
	if after.TechniquePoints[0] != 1 || after.SkillPoints[0] != 180 || after.LearnedSkills[0][311] != 0 || after.LearnedSkills[0][161] != 1 || after.LearnedSkills[0][143] != 1 || len(after.TacticianRanks) != 0 {
		t.Fatalf("unexpected state after Tactician TP expiry: %+v", after)
	}
}
