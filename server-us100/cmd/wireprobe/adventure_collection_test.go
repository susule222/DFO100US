package main

import (
	"bytes"
	"context"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestAdventureCollectionShowsOwnedSubclassAndPersistsSelection(t *testing.T) {
	ws, store, acct := setupAdventureTestEnv(t, 32, 1)
	ws.channelCtx = [2]byte{7, 10}
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	other, err := store.DevelopmentAccount(ctx, "adv_other_account")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		// Use IDs distinct from levels, including the screenshot's ID 48 / Lv.32.
		for _, row := range []struct {
			id, account int64
			level, grow byte
			awakening   byte
			name        string
		}{
			{47, acct, 1, 0, 0, "Novice"},
			{48, acct, 32, 5, 0, "2"},
			{50, acct, 20, 5, 1, "BladeTwo"},
			{51, other, 100, 5, 3, "AnotherAccount"},
		} {
			if err := tx.Put("characters", fmt.Sprint(row.id), map[string]any{
				"id": row.id, "account_id": row.account, "wire_id": row.id, "profession": 0,
				"name": row.name, "config_version": ws.role.ConfigVersion,
				"state": map[string]any{"level": row.level, "advancement": row.grow, "awakening": row.awakening},
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send := func(id uint16, p []byte) []byte {
		t.Helper()
		plan, _, err := ws.handleAdventureCommand(ctx, id, p, now)
		if err != nil || len(plan) == 0 || plan[0].Kind != 1 || plan[0].ID != id {
			t.Fatalf("CMD %d failed: %v, %d packets", id, err, len(plan))
		}
		return plan[0].Payload
	}
	row := send(1468, []byte{0, 0x25})
	if len(row) != 4+2*52 || !bytes.Equal(row[:4], []byte{1, 1, 7, 2}) {
		t.Fatalf("bad list header/length: %x", row)
	}
	for i, want := range []struct {
		id, level uint32
		name      string
	}{{48, 32, "2"}, {50, 20, "BladeTwo"}} {
		r := row[4+i*52 : 4+(i+1)*52]
		if binary.LittleEndian.Uint32(r[4:]) != 0 ||
			binary.LittleEndian.Uint32(r[8:]) != want.level ||
			binary.LittleEndian.Uint32(r[12:]) != want.id ||
			!bytes.HasPrefix(r[20:], []byte(want.name+"\x00")) {
			t.Fatalf("wrong candidate %d: %x", i, r)
		}
	}
	if got := send(1468, []byte{0, 0x23}); !bytes.Equal(got, []byte{1, 0}) {
		t.Fatalf("empty class returned unrelated candidates: %x", got)
	}
	// The detail card formats Lv.%d %s from a different level field than
	// ACK 1468. Reproduce the live Ghostblade: Lv.32, character named "2".
	readMain := func(payload []byte, blobOffset int) []byte {
		t.Helper()
		blob := payload[blobOffset : blobOffset+protocol.AdventurerInfoBlobSize]
		n := int(binary.LittleEndian.Uint16(blob[0x44:]))
		for i := 0; i < n; i++ {
			r := blob[0x48+i*52 : 0x48+(i+1)*52]
			if r[0] == 0 && r[1] == 5 {
				return r
			}
		}
		t.Fatal("missing class portrait in overview packet")
		return nil
	}
	if main := readMain(send(1395, make([]byte, 16)), 19); binary.LittleEndian.Uint32(main[48:]) != 32 ||
		binary.LittleEndian.Uint32(main[8:]) != 48 || !bytes.HasPrefix(main[12:], []byte("2\x00")) {
		t.Fatalf("wrong detail card before selection: %x", main)
	}
	entry := adventurePacketsOnEntryWithContext(store, acct, ws.role.WireID, 7, ws.characters.Equipment, now)
	if len(entry) == 0 || entry[0].Kind != 0 || entry[0].ID != protocol.NotiAdventureOverview {
		t.Fatal("missing NOTI 1331 on entry")
	}
	if main := readMain(entry[0].Payload, 18); binary.LittleEndian.Uint32(main[48:]) != 32 ||
		!bytes.HasPrefix(main[12:], []byte("2\x00")) {
		t.Fatalf("wrong detail card on entry: %x", main)
	}
	st, unlocked, err := loadAdventureClub(ctx, store, acct, now)
	if err != nil {
		t.Fatal(err)
	}
	st.Markers[0] = [3]byte{27, 3, 1}
	if err := saveAdventureClub(store, acct, st); err != nil {
		t.Fatal(err)
	}
	fixture := func(server byte, id uint32, grow byte) []byte {
		return []byte{server, byte(id), byte(id >> 8), byte(id >> 16), byte(id >> 24), 0, 0x20 | grow}
	}
	for _, bad := range [][]byte{fixture(1, 50, 5), fixture(7, 51, 5), fixture(7, 50, 0), fixture(7, 99, 5)} {
		if got := send(1469, bad); !bytes.Equal(got, []byte{0, 3, 0}) {
			t.Fatalf("invalid selection accepted: request=%x result=%x", bad, got)
		}
	}
	if got := send(1469, fixture(7, 50, 5)); len(got) != 64 || !bytes.Equal(got[5:8], []byte{27, 3, 1}) ||
		binary.LittleEndian.Uint32(got[20:]) != 50 || got[54] != 7 || binary.LittleEndian.Uint16(got[56:]) != 1 ||
		binary.LittleEndian.Uint32(got[60:]) != 20 {
		t.Fatalf("bad representative ACK: %x", got)
	}
	find := func(rows []protocol.AdventureCollectionEntry) protocol.AdventureCollectionEntry {
		t.Helper()
		for _, r := range rows {
			if r.Job == 0 && r.GrowType == 5 {
				return r
			}
		}
		t.Fatal("missing class portrait")
		return protocol.AdventureCollectionEntry{}
	}
	if a, b := find(adventureRepresentatives(store, acct, unlocked)), find(unlocked); a.CharID != 50 || b.CharID != 48 || b.Level != 32 {
		t.Fatalf("representative selection leaked into earned collection: representative=%+v unlocked=%+v", a, b)
	}
	// The next normal overview must restore the chosen main, not the old fallback.
	if r := readMain(send(1395, make([]byte, 16)), 19); binary.LittleEndian.Uint32(r[8:]) != 50 ||
		!bytes.HasPrefix(r[12:], []byte("BladeTwo\x00")) || r[42] != 7 || binary.LittleEndian.Uint32(r[48:]) != 20 {
		t.Fatalf("overview did not restore saved representative: %x", r)
	}
	if p := send(1470, []byte{0, 0x25}); !bytes.Equal(p, []byte{1}) {
		t.Fatalf("clear failed: %x", p)
	}
	if r := find(adventureRepresentatives(store, acct, unlocked)); r.Name != "" || r.CharID != 0 {
		t.Fatalf("explicit clear did not preserve empty portrait: %+v", r)
	}
	if r := readMain(send(1395, make([]byte, 16)), 19); binary.LittleEndian.Uint32(r[48:]) != 0 || r[12] != 0 {
		t.Fatalf("cleared portrait still has a level or name: %x", r)
	}
	var raw json.RawMessage
	if ok, err := store.Database().Get(adventureClubTable, adventureClubKey(acct), &raw); err != nil || !ok {
		t.Fatalf("load persisted club: %v", err)
	}
	var final persistedAdventureClub
	if err := json.Unmarshal(raw, &final); err != nil || final.Markers != st.Markers {
		t.Fatalf("collection mutations changed unrelated weekly markers: %v", err)
	}
}
