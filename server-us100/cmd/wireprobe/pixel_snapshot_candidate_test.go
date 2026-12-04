package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func TestPixelNativeRefreshFromSettlementAndPotion(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	encounters := os.Getenv("US100_TEST_PIXEL_ENCOUNTER_SOURCE")
	if bundle == "" || encounters == "" {
		t.Skip("audited Pixel encounter and activity bundles not supplied")
	}
	decode := func(path string, into any) {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, into); err != nil {
			t.Fatal(err)
		}
	}
	var src struct {
		Source pvf.ArchiveSnapshot
		Pixel  catalog.LegacyPixelRules `json:"pixel_warrior"`
		Potion catalog.ScriptRecord     `json:"pixel_fatigue_potion"`
	}
	var enc struct {
		Index, Layout catalog.ScriptRecord
		Scripts       map[string]catalog.ScriptRecord
	}
	decode(filepath.Join(bundle, "source-rules.json"), &src)
	decode(encounters, &enc)
	roster, err := catalog.ParsePixelEncounterCatalog(enc.Index, enc.Layout, enc.Scripts)
	if err != nil {
		t.Fatal(err)
	}
	spawn := -1
	for i, v := range roster.Spawns {
		if v.Monster == 9 && roster.Monsters[v.Monster].EXP == 51 {
			spawn = i
			break
		}
	}
	if spawn < 0 || len(src.Source.Checksum) != 64 {
		t.Fatal("bad original fixture source")
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "pixel-native-refresh.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "pixel-native-refresh")
	if err != nil {
		t.Fatal(err)
	}
	const slot, season, day, nextDay = 234, "1796169600", "2026-12-02", "2026-12-03"
	raw, err := inventory.SaveBag(json.RawMessage(`{"level":100,"fatigue":59}`), inventory.Bag{Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{{Slot: slot, Template: catalog.PixelFatiguePotionTemplate, Amount: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{AccountID: account, Name: "PixelRefresh", State: raw, ConfigVersion: src.Source.Checksum}, 20)
	if err != nil {
		t.Fatal(err)
	}
	who := storage.PixelFatigueOwner{Account: account, Role: role.ID, Source: src.Source.Checksum, Season: season}
	req := []byte{0x69, 0x02, 0, 0, 10, 0, 0, 0}
	base := bytes.Repeat([]byte{0xdd}, protocol.PixelSnapshotSize)
	base[0] = 1
	binary.LittleEndian.PutUint32(base[4:], src.Pixel.DefaultGold)
	binary.LittleEndian.PutUint16(base[0x6c:], 1)
	binary.LittleEndian.PutUint16(base[0x6e:], uint16(src.Pixel.StarterStack[0]))
	binary.LittleEndian.PutUint16(base[0x70:], uint16(src.Pixel.StarterStack[1]))
	before := bytes.Clone(base)
	read := func(day string, want protocol.PixelSnapshotProgress) {
		t.Helper()
		n, err := projectPixelRefresh(ctx, store, who, day, src.Pixel, req, base)
		if err != nil || n.Kind != 0 || n.ID != 2157 {
			t.Fatalf("expected offline NOTI2157, got %d/%d, %v", n.Kind, n.ID, err)
		}
		s, err := protocol.DecodePixelSnapshot(n.Payload)
		if err != nil || s.Progress() != want || s.Gold() != 500 || !bytes.Equal(n.Payload[0x58:], before[0x58:]) ||
			!bytes.Equal(n.Payload[:0x4e], before[:0x4e]) || !bytes.Equal(base, before) {
			t.Fatalf("wrong projected event state: %+v %v", s.Progress(), err)
		}
	}
	rev := store.Database().Revision()
	zero := make([]byte, len(base))
	if _, err := projectPixelRefresh(ctx, store, who, day, src.Pixel, req, zero); err == nil {
		t.Fatal("fabricated uninitialized stage as active")
	}
	if _, err := projectPixelRefresh(ctx, store, who, day, src.Pixel, []byte{0x69, 2, 0, 0, 0, 0, 0, 0}, base); err == nil {
		t.Fatal("unresolved command was promoted to a refresh")
	}
	if store.Database().Revision() != rev {
		t.Fatal("malformed refresh touched the saved day")
	}
	read(day, protocol.PixelSnapshotProgress{Level: 1, Fatigue: 156})
	for i := range 10 {
		if _, applied, err := store.SettlePixelEncounter(ctx, who, day, src.Pixel, roster, spawn, fmt.Sprintf("%032x", i+1)); err != nil || !applied {
			t.Fatalf("settled fixture kill %d: %t %v", i, applied, err)
		}
	}
	read(day, protocol.PixelSnapshotProgress{Level: 2, EXP: 10, Fatigue: 126})
	if _, _, applied, err := store.UsePixelFatiguePotion(ctx, who, day, src.Pixel, fmt.Sprintf("%032x", 100), src.Potion,
		pixelFatigueBagDebit(slot)); err != nil || !applied {
		t.Fatalf("source fatigue potion didn't commit: %v", err)
	}
	read(day, protocol.PixelSnapshotProgress{Level: 2, EXP: 10, Fatigue: 156})
	read(nextDay, protocol.PixelSnapshotProgress{Level: 2, EXP: 10, Fatigue: 156})
	if _, applied, err := store.SettlePixelEncounter(ctx, who, nextDay, src.Pixel, roster, spawn, fmt.Sprintf("%032x", 1)); err != nil || applied {
		t.Fatal("same kill re-credited at reset")
	}
	read(nextDay, protocol.PixelSnapshotProgress{Level: 2, EXP: 10, Fatigue: 156})
	saved, err := store.LiveCharacter(account, role.ID)
	var character struct{ Level, Fatigue int }
	bag, bagErr := inventory.ReadBag(saved.State)
	if err != nil || bagErr != nil || len(bag.Items) != 0 || json.Unmarshal(saved.State, &character) != nil ||
		character.Level != 100 || character.Fatigue != 59 {
		t.Fatal("minigame progress changed normal attributes or failed to debit the potion")
	}

	for _, tc := range []struct {
		total uint64
		level uint16
		xp    uint32
	}{
		{499, 1, 499}, {500, 2, 0}, {1099, 2, 599}, {1100, 3, 0},
		{^uint64(0), 300, src.Pixel.LevelXP[299]},
	} {
		lv, xp, err := (events.PixelFatigue{TotalEXP: tc.total}).LevelProgress(src.Pixel)
		if err != nil || lv != tc.level || xp != tc.xp {
			t.Fatalf("%d EXP: got level %d/%d (%v), want %d/%d", tc.total, lv, xp, err, tc.level, tc.xp)
		}
	}

	t.Run("scoped_prime_refresh_and_medicine", func(t *testing.T) {
		// A new trusted kill changes fatigue without touching either item
		// space. The two views must not overwrite each other on refresh.
		if _, ok, err := store.SettlePixelEncounter(ctx, who, nextDay, src.Pixel, roster, spawn, fmt.Sprintf("%032x", 198)); err != nil || !ok {
			t.Fatalf("could not advance the source encounter: %v", err)
		}
		verifyPixelActivityReplay(t, store, who, nextDay, src.Pixel, before)
	})
}

func verifyPixelActivityReplay(t *testing.T, store *storage.Store, who storage.PixelFatigueOwner, day string,
	fatigue catalog.LegacyPixelRules, previous []byte,
) {
	t.Helper()
	med := loadPixelMedicineFixture(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	baseline := bytes.Clone(previous)
	binary.LittleEndian.PutUint16(baseline[0x4e:], 2)
	binary.LittleEndian.PutUint16(baseline[0x6c:], 2)
	binary.LittleEndian.PutUint16(baseline[0x72:], med.LocalItem)
	binary.LittleEndian.PutUint16(baseline[0x74:], 1)
	full, err := newPixelActivityReplay(who, fatigue, med, baseline)
	if err != nil {
		t.Fatal(err)
	}
	baseBefore := bytes.Clone(baseline)
	missing := bytes.Clone(baseline)
	binary.LittleEndian.PutUint16(missing[0x6c:], 1)
	partial, err := newPixelActivityReplay(who, fatigue, med, missing)
	if err != nil {
		t.Fatal(err)
	}
	empty := make([]byte, protocol.PixelSnapshotSize)
	empty[0] = 1
	if _, err := newPixelActivityReplay(who, fatigue, med, empty); err == nil {
		t.Fatal("an empty initializer merely marked active was accepted")
	}
	baseline[0] = 0 // The view must own a copy of the trusted snapshot.
	want := baseBefore
	binary.LittleEndian.PutUint32(want[0x50:], 61)
	binary.LittleEndian.PutUint32(want[0x54:], 153)
	checkStatus := func(p outboundPacket, data []byte) {
		t.Helper()
		if p.Kind != 0 || p.ID != 2157 || !bytes.Equal(p.Payload, data) {
			t.Fatal("snapshot discarded persisted progression, stock, or untouched sections")
		}
	}
	checkACK := func(p outboundPacket, action, item uint32) {
		t.Helper()
		if p.Kind != 1 || p.ID != 681 || len(p.Payload) != 45 || p.Payload[0] != 1 ||
			binary.LittleEndian.Uint32(p.Payload[1:]) != 617 || binary.LittleEndian.Uint32(p.Payload[5:]) != action ||
			binary.LittleEndian.Uint32(p.Payload[9:]) != item {
			t.Fatal("wrong native Pixel callback")
		}
	}
	rev := store.Database().Revision()
	prime, err := full.prime(ctx, store, who, day, at)
	if err != nil || store.Database().Revision() != rev {
		t.Fatalf("open prime was not read-only: %v", err)
	}
	checkStatus(prime, want)
	packet := func(a uint32, args ...uint32) []byte {
		p := binary.LittleEndian.AppendUint32(nil, 617)
		p = binary.LittleEndian.AppendUint32(p, a)
		for _, n := range args {
			p = binary.LittleEndian.AppendUint32(p, n)
		}
		return p
	}
	refresh := packet(10)
	use := packet(11, 3000, 1)
	refill := packet(0)
	run := func(v pixelActivityReplay, owner storage.PixelFatigueOwner, op string, p []byte, now time.Time) ([]outboundPacket, error) {
		return v.query(ctx, store, owner, day, op, now, 681, p)
	}
	verifyRefresh := func(now time.Time) {
		t.Helper()
		rev := store.Database().Revision()
		plan, err := run(full, who, "", refresh, now)
		if err != nil || len(plan) != 2 || store.Database().Revision() != rev {
			t.Fatalf("refresh did not produce read-only NOTI then ACK: %v", err)
		}
		checkStatus(plan[0], want)
		checkACK(plan[1], 10, 0)
	}
	verifyRefresh(at)
	if err := store.SeedPixelBattleMedicine(ctx, who, med, 1, 200, 1500, 1, at); err != nil {
		t.Fatal(err)
	}
	op := fmt.Sprintf("%032x", 199)
	now := at.Add(time.Second)
	rev = store.Database().Revision()
	if packets, err := run(partial, who, op, use, now); err == nil || len(packets) != 0 || store.Database().Revision() != rev {
		t.Fatal("missing stack left behind a committed heal or receipt")
	}
	other := who
	other.Role++
	if packets, err := run(full, other, op, use, now); err == nil || len(packets) != 0 || store.Database().Revision() != rev {
		t.Fatal("different role inherited the replay frame")
	}
	plan, err := run(full, who, op, use, now)
	if err != nil || len(plan) != 2 {
		t.Fatalf("same receipt could not be recovered on a valid frame: %v", err)
	}
	binary.LittleEndian.PutUint32(want[0x68:], 299)
	binary.LittleEndian.PutUint16(want[0x74:], 0)
	checkStatus(plan[0], want)
	checkACK(plan[1], 11, 3000)
	st, err := store.ReadPixelCandidateView(ctx, who, day, fatigue)
	if err != nil || !st.HasMedicine || st.Medicine.HP != 1200 || st.Medicine.Stock != 0 {
		t.Fatalf("wrong committed tier-one heal: %+v %v", st, err)
	}
	rev = store.Database().Revision()
	retry, err := run(full, who, op, use, now)
	if err != nil || len(retry) != 1 || store.Database().Revision() != rev {
		t.Fatal("replayed a non-idempotent local heal ACK")
	}
	checkStatus(retry[0], want)
	verifyRefresh(now)
	now = at.Add(5 * time.Minute)
	plan, err = run(full, who, fmt.Sprintf("%032x", 200), refill, now)
	if err != nil || len(plan) != 1 {
		t.Fatalf("timed refill did not return only its authoritative status: %v", err)
	}
	binary.LittleEndian.PutUint32(want[0x68:], 300)
	binary.LittleEndian.PutUint16(want[0x74:], 1)
	checkStatus(plan[0], want)
	verifyRefresh(now)
}
