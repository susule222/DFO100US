package character

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/storage"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestEpicWishPersistence(t *testing.T) {
	ctx := context.Background()
	cat, err := catalog.LoadCharacters("../../configs/us100/characters.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "epic_wish.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	prof := cat.Professions[0]
	raw, err := json.Marshal(State{
		Level:         95,
		SourceSHA256:  prof.RawSHA256,
		InitialSkills: prof.InitialSkills,
	})
	if err != nil {
		t.Fatal(err)
	}
	role := storage.Character{ID: 48, AccountID: 1, Name: "WishHero", Profession: 0, WireID: 3, ConfigVersion: cat.Source.Checksum, State: raw}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": 48, "account_id": 1, "name": "WishHero", "profession": 0,
			"wire_id": 3, "config_version": cat.Source.Checksum, "state": json.RawMessage(raw),
		})
	}); err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, Catalog: cat}

	// Reject invalid list / count.
	if _, _, err := svc.SaveEpicWish(ctx, role, "bad-list", 2, []uint32{1}); err == nil {
		t.Fatal("accepted list 2")
	}
	if _, _, err := svc.SaveEpicWish(ctx, role, "bad-count", 0, []uint32{1, 2, 3, 4, 5, 6}); err == nil {
		t.Fatal("accepted 6 items")
	}

	five := []uint32{100060758, 100160681, 100110745, 100260725, 100210705}
	saved, applied, err := svc.SaveEpicWish(ctx, role, "w1", 1, five)
	if err != nil || !applied || saved.WireID != 3 {
		t.Fatalf("save list 1: applied=%v wire=%d err=%v", applied, saved.WireID, err)
	}
	two := []uint32{100000001, 100000002}
	saved, applied, err = svc.SaveEpicWish(ctx, saved, "w2", 0, two)
	if err != nil || !applied {
		t.Fatalf("save list 0: applied=%v err=%v", applied, err)
	}
	one := []uint32{100060758}
	saved, applied, err = svc.SaveEpicWish(ctx, saved, "w3", 1, one)
	if err != nil || !applied {
		t.Fatalf("overwrite list 1: applied=%v err=%v", applied, err)
	}

	lists := EpicWishLists(saved.State)
	if !reflect.DeepEqual(lists[0], two) || !reflect.DeepEqual(lists[1], one) {
		t.Fatalf("lists=%v want [%v %v]", lists, two, one)
	}
	var st State
	if err := json.Unmarshal(saved.State, &st); err != nil {
		t.Fatal(err)
	}
	if st.Level != 95 {
		t.Fatalf("unrelated field level changed: got %d want 95", st.Level)
	}
}
