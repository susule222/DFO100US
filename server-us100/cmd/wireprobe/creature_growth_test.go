package main

import (
	"bytes"
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/wire"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestDungeonCreatureGrowthPersistsAndSynchronizes(t *testing.T) {
	const account, roleID, pet = 42, 48, 500990710
	const run = "0123456789abcdef0123456789abcdef"
	const src = "test-creature-progression"
	ctx := context.Background()
	db := storage.Config{DBPath: filepath.Join(t.TempDir(), "creature.db"), SkipSeed: true}
	store, err := storage.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			store.Close()
		}
	}()
	initial, err := inventory.SaveBag(json.RawMessage(`{"level":32,"untouched":{"field":"keep"}}`), inventory.Bag{
		Version: "ordinary-bag-v1",
		Worn: []inventory.BagEquipment{
			{Slot: inventory.WornCreatureSlot, Template: pet, CreatureID: 1},
			{Slot: inventory.WornCreatureSkinSlot, Template: pet, CreatureID: 2},
			{Slot: inventory.WornArtifactSlotMin, Template: 500950002},
		},
		Creatures: []inventory.BagEquipment{{Slot: 0, Template: pet, CreatureID: 3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{
			"id": roleID, "account_id": account, "wire_id": 55, "name": "PetHero",
			"profession": 0, "config_version": src, "state": initial,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.LiveCharacter(account, roleID)
	if err != nil {
		t.Fatal(err)
	}
	fatigue := &character.FatigueService{Store: store, Rules: character.FatigueRules{DailyLimit: 3, RoomCost: 1}, Location: time.UTC}
	w := &worldSession{
		account: account, role: role, fatigue: fatigue,
		activeDungeon: &dungeon.Session{RunID: run, Room: catalog.DungeonRoom{Map: 101}},
	}
	keys := bytes.Repeat([]byte{0x53}, wire.SessionKeyBytes)
	load := func(room uint32, want []byte) {
		t.Helper()
		w.activeDungeon.Room.Map = room
		plan, err := w.finishDungeonLoading(make([]byte, 16))
		if err != nil {
			t.Fatal(err)
		}
		packets, err := preparePackets(keys, plan)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, p := range packets {
			if p.Kind == 0 && p.ID == 102 {
				count++
				decoded, e := wire.DecryptPayload(keys, p.ID, p.Raw[16:])
				if want == nil || e != nil || len(decoded) < 6 || len(p.Payload) != 6 || !bytes.Equal(decoded[:6], want) {
					t.Fatalf("room %d: growth frame %x / %x, want %x: %v", room, p.Payload, decoded, want, e)
				}
			}
		}
		if count > 1 || (count == 0 && want != nil) {
			t.Fatalf("room %d: %d growth frames, want %x", room, count, want)
		}
	}
	if _, err := w.finishDungeonLoading(append([]byte{1}, make([]byte, 15)...)); err == nil {
		t.Fatal("malformed room load was accepted")
	}
	load(101, []byte{1, 0, 1, 0, 0, 0})
	load(101, nil)
	w.activeDungeon.Definition.NoFatigue = true
	load(102, nil)
	w.activeDungeon.Definition.NoFatigue = false
	load(103, []byte{2, 0, 2, 0, 0, 0})

	// Express requests 2 FP, but only 1 remains. Only that paid point counts.
	if _, err := fatigue.SetExpress(ctx, account, roleID, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	load(104, []byte{2, 0, 3, 0, 0, 0})
	w.activeDungeon.Room.Map = 105
	if _, err := w.finishDungeonLoading(make([]byte, 16)); !errors.Is(err, storage.ErrFatigueExhausted) {
		t.Fatalf("expected exhausted fatigue, got %v", err)
	}
	if !bytes.Contains(w.role.State, []byte(`"creature_exp":3`)) || !bytes.Contains(w.role.State, []byte(`"untouched":{"field":"keep"}`)) {
		t.Fatalf("session state lost committed pet EXP or unrelated state: %s", w.role.State)
	}

	store.Close()
	closed = true
	reopened, err := storage.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	role, err = reopened.LiveCharacter(account, roleID)
	if err != nil {
		t.Fatal(err)
	}
	// Decode the NOTI 105 that character entry uses, independently of the
	// packet in the dungeon: count / ID / stamina / flag / EXP / level / name.
	payload, err := inventory.CreatureInfoPayload(role.State)
	if err != nil || len(payload) != 49 || payload[0] != 3 {
		t.Fatalf("restore payload %x: %v", payload, err)
	}
	for i := 0; i < 3; i++ {
		entry := payload[1+16*i:]
		exp, lv := uint32(0), byte(1)
		if i == 0 {
			exp, lv = 3, 2
		}
		if binary.LittleEndian.Uint32(entry) != uint32(i+1) || binary.LittleEndian.Uint32(entry[6:]) != exp || entry[10] != lv {
			t.Fatalf("restored entry %d: got %x, want EXP=%d LV=%d", i, entry[:16], exp, lv)
		}
	}
}

func TestRoomFatigueRollsBackWhenCreatureSaveFails(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "rollback.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	err = store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "48", map[string]any{"id": 48, "account_id": 42, "state": json.RawMessage(`{}`)})
	})
	if err != nil {
		t.Fatal(err)
	}
	const day, run = "2026-12-02", "0123456789abcdef0123456789abcdef"
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	failure := errors.New("bad creature state")
	_, charged, err := store.ConsumeRoomFatigueWithStateUpdate(ctx, 42, 48, day, 3, run, 101, 1, now, func(json.RawMessage, uint16) (json.RawMessage, error) {
		return nil, failure
	})
	if charged || !errors.Is(err, failure) {
		t.Fatalf("failed update reported as committed: charged=%v err=%v", charged, err)
	}
	before, err := store.LoadFatigueAt(ctx, 42, 48, day, 3, now)
	if err != nil || before.Used != 0 {
		t.Fatalf("partial fatigue debit survived: %+v, %v", before, err)
	}
	after, charged, err := store.ConsumeRoomFatigueAt(ctx, 42, 48, day, 3, run, 101, 1, now)
	if err != nil || !charged || after.Used != 1 {
		t.Fatalf("failed update poisoned room retry: %+v, charged=%v err=%v", after, charged, err)
	}
}
