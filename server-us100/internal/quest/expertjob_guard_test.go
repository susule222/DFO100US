package quest

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
)

func TestExpertJobPromotionQuestMutualExclusion(t *testing.T) {
	store, err := storage.Open(context.Background(), storage.Config{DBPath: filepath.Join(t.TempDir(), "ej-quest.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	cat, err := catalog.LoadQuests("../../configs/us100/quests.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	// Verify all 4 promotion quests are tagged with ExpertJobReward in the index.
	idx := BuildIndex(cat)
	expected := map[uint32]byte{
		2702: 1, // Enchanter
		2708: 2, // Alchemist
		2710: 3, // Disassembler
		2712: 4, // Animator
	}
	for qid, wantJob := range expected {
		en := idx.Entries[qid]
		if en == nil || en.ExpertJobReward != wantJob {
			t.Fatalf("quest %d ExpertJobReward = %+v, want %d", qid, en, wantJob)
		}
	}

	prof := catalog.Characters{
		Professions: map[byte]catalog.Profession{
			0: {Job: "[swordman]"},
		},
	}
	svc := &Service{
		Store:       store,
		Catalog:     cat,
		Professions: prof,
	}

	stateWithJob, _ := json.Marshal(map[string]any{"level": 100, "expert_job": 4})
	stateNoJob, _ := json.Marshal(map[string]any{"level": 100, "expert_job": 0})
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		if err := tx.Put("characters", "1", map[string]any{"id": 1, "account_id": 1, "wire_id": 1, "name": "HasJob", "profession": 0, "config_version": cat.Source.Checksum, "state": json.RawMessage(stateWithJob)}); err != nil {
			return err
		}
		return tx.Put("characters", "2", map[string]any{"id": 2, "account_id": 1, "wire_id": 2, "name": "NoJob", "profession": 0, "config_version": cat.Source.Checksum, "state": json.RawMessage(stateNoJob)})
	}); err != nil {
		t.Fatal(err)
	}
	roleWithJob := storage.Character{ID: 1, AccountID: 1, Profession: 0, ConfigVersion: cat.Source.Checksum, State: stateWithJob}
	roleNoJob := storage.Character{ID: 2, AccountID: 1, Profession: 0, ConfigVersion: cat.Source.Checksum, State: stateNoJob}

	// With expert_job=4, none of the 4 promotion quests may be available or acceptable.
	avail, err := svc.Available(context.Background(), roleWithJob)
	if err != nil {
		t.Fatal(err)
	}
	for qid := range expected {
		if slices.Contains(avail, qid) {
			t.Fatalf("promotion quest %d must not be available when expert_job != 0", qid)
		}
		if _, err := svc.Accept(context.Background(), roleWithJob, uint16(qid)); err == nil {
			t.Fatalf("promotion quest %d must be rejected by Accept when expert_job != 0", qid)
		}
	}

	// Without an expert job, all 4 promotion quests are available again.
	availNone, err := svc.Available(context.Background(), roleNoJob)
	if err != nil {
		t.Fatal(err)
	}
	for qid := range expected {
		if !slices.Contains(availNone, qid) {
			t.Fatalf("promotion quest %d should be available when expert_job == 0", qid)
		}
	}
}
