package main

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestUS100SoulExtractionCapturedClick(t *testing.T) {
	if !observedGameRequest(protocol.CmdExpertExtraction) {
		t.Fatal("CMD 408 would become undecodable after the sampling cap")
	}
	req13, _ := hex.DecodeString("044300000d0000000000000000000000")
	req15, _ := hex.DecodeString("044300000f0000000000000000000000")
	frame13 := []byte("fixture frame 13")
	frame15 := []byte("fixture frame 15")
	testBag := func() inventory.Bag {
		return inventory.Bag{
			Version: "ordinary-bag-v1",
			Items: []inventory.BagItem{
				{Slot: 67, Template: 2600474, Amount: 1},
				{Slot: 233, Template: 2610042, Amount: 7},
			},
			Equipment: []inventory.BagEquipment{
				{Slot: 13, Template: 24066},
				{Slot: 15, Template: 16453, Durability: 20},
				{Slot: 16, Template: 16453, Durability: 20},
			},
			Worn: []inventory.BagEquipment{{Slot: 13, Template: 16453}},
		}
	}
	open := func(t *testing.T, state string, bag inventory.Bag, legacyQuest bool) (*storage.Store, *inventory.WearService, *loot.Service, *worldSession) {
		t.Helper()
		store, err := storage.Open(context.Background(), storage.Config{DBPath: filepath.Join(t.TempDir(), "isolation.db")})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(store.Close)
		rules, err := inventory.LoadBagRules("../../configs/us100/rules.bag.json")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := inventory.SaveBag(json.RawMessage(state), bag)
		if err != nil {
			t.Fatal(err)
		}
		if err = store.Database().Mutate(func(tx *db100.Tx) error {
			if err := tx.Put("characters", "48", map[string]any{
				"id": 48, "account_id": 41, "wire_id": 1, "name": "TestAnimator",
				"profession": 0, "config_version": rules.Source, "state": raw,
			}); err != nil {
				return err
			}
			if legacyQuest {
				return tx.Put("character_quests", "48/2712", map[string]any{
					"character_id": 48, "quest_id": 2712, "status": "completed", "completed_at": "2026-11-29T12:28:52Z",
				})
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		role, err := store.LiveCharacter(41, 48)
		if err != nil {
			t.Fatal(err)
		}
		role.WireID = 1
		lc := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{
			2610042: {ID: 2610042, Kind: "stackable", StackableType: "[material expert job]"},
		}}
		lc.Source.Checksum = rules.Source
		return store,
			&inventory.WearService{Store: store, BagRules: rules, DisjointMeta: lookupDisjointMeta},
			&loot.Service{Catalog: lc, BagRules: rules},
			&worldSession{role: role}
	}
	ctx := context.Background()
	t.Run("legacy Animator, 2 items, existing material stack and retry", func(t *testing.T) {
		store, wear, ls, w := open(t, `{"level":100,"preserve_me":712}`, testBag(), true)
		var session soulExtractionSession
		for _, step := range []struct {
			req, frame []byte
			ack        string
		}{
			{req13, frame13, "01000d0001e9007ad3270008000000"},
			{req15, frame15, "01000f0001e9007ad3270009000000"},
		} {
			got, err := session.handle(ctx, wear, ls, w, step.req, step.frame)
			want, _ := hex.DecodeString(step.ack)
			if err != nil || len(got) != 3 || got[0].Kind != 1 || got[0].ID != 408 || !bytes.Equal(got[0].Payload, want) || got[1].ID != 14 || got[2].ID != 2 {
				t.Fatalf("unexpected extraction response: len=%d err=%v packets=%+v", len(got), err, got)
			}
		}
		if got, err := session.handle(ctx, wear, ls, w, req13, frame13); err != nil || len(got) != 0 {
			t.Fatalf("replayed extraction ACK/transaction: err=%v len=%d", err, len(got))
		}
		if got, err := session.handle(ctx, wear, ls, w, req13, []byte("fresh frame")); !errors.Is(err, inventory.ErrSoulExtractionMissing) || len(got) != 0 {
			t.Fatalf("empty equipment slot did not refuse fresh packet: err=%v len=%d", err, len(got))
		}
		role, err := store.LiveCharacter(41, 48)
		if err != nil {
			t.Fatal(err)
		}
		bag, err := inventory.ReadBag(role.State)
		if err != nil || len(bag.Equipment) != 1 || bag.Equipment[0].Slot != 16 || len(bag.Worn) != 1 ||
			len(bag.Items) != 2 || bag.Items[0].Template != 2600474 || bag.Items[0].Amount != 1 || bag.Items[1].Amount != 9 {
			t.Fatalf("unexpected persisted result: %+v (err=%v)", bag, err)
		}
		var state character.State
		if err := json.Unmarshal(role.State, &state); err != nil || state.ExpertJob != 4 || state.ExpertJobExp != 2 || !bytes.Contains(role.State, []byte(`"preserve_me":712`)) {
			t.Fatalf("unexpected profession state: job=%d exp=%d err=%v", state.ExpertJob, state.ExpertJobExp, err)
		}
	})
	for _, tc := range []struct {
		name  string
		state string
		edit  func(*inventory.Bag)
		code  byte
	}{
		{"wrong job", `{"expert_job":1}`, nil, 23},
		{"unlearned job", `{}`, nil, 23},
		{"locked", `{"expert_job":4}`, func(b *inventory.Bag) { b.Equipment[0].ItemLock = 1 }, 23},
		{"rental", `{"expert_job":4}`, func(b *inventory.Bag) { b.Equipment[0].RentalUntil = time.Now().Add(time.Hour).Unix() }, 23},
		{"no tool", `{"expert_job":4}`, func(b *inventory.Bag) { b.Items = b.Items[1:] }, 17},
		{"wrong tool", `{"expert_job":4}`, func(b *inventory.Bag) { b.Items[0].Template = 3037 }, 23},
		{"tool rank", `{"expert_job":4}`, func(b *inventory.Bag) { b.Items[0].Template = 2600475 }, 23},
		{"unverified high-rarity gear", `{"expert_job":4}`, func(b *inventory.Bag) { b.Equipment[0].Template = 24023 }, 23},
		{"full material bag", `{"expert_job":4}`, func(b *inventory.Bag) {
			b.Items = b.Items[:1]
			for i := uint16(233); i <= 288; i++ {
				b.Items = append(b.Items, inventory.BagItem{Slot: i, Template: 2610042, Amount: inventory.DefaultMaterialStackLimit})
			}
		}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := testBag()
			if tc.edit != nil {
				tc.edit(&b)
			}
			store, wear, ls, w := open(t, tc.state, b, false)
			before := append([]byte(nil), w.role.State...)
			var session soulExtractionSession
			if plan, err := session.handle(ctx, wear, ls, w, req13, frame13); err == nil || len(plan) != 0 ||
				!bytes.Equal(soulExtractionRefusal(err), []byte{0, tc.code, 0}) {
				t.Fatalf("unexpected refusal: err=%v len=%d", err, len(plan))
			}
			got, err := store.LiveCharacter(41, 48)
			if err != nil || !bytes.Equal(got.State, before) {
				t.Fatalf("refusal modified the saved inventory/profession: %v", err)
			}
		})
	}
}
