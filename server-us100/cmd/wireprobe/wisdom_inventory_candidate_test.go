package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func TestWisdomNativeInventoryCandidateCommitsAndReplies(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("Wisdom source bundle not supplied")
	}
	raw, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	var cfg struct {
		Rules  catalog.LegacyWisdomRules `json:"wisdom_simulator"`
		Source struct{ Checksum string }
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "wisdom.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := store.DevelopmentAccount(ctx, "wisdom-native-inventory")
	if err != nil {
		t.Fatal(err)
	}
	fixture := json.RawMessage(`{"fatigue":120,"level":100}`)
	newOwner := func(name string) storage.WisdomOwner {
		t.Helper()
		c, err := store.CreateCharacter(ctx, storage.Character{AccountID: a, Name: name, State: fixture, ConfigVersion: cfg.Source.Checksum}, 20)
		if err != nil {
			t.Fatal(err)
		}
		return storage.WisdomOwner{Account: a, Role: c.ID, Source: c.ConfigVersion, Season: "1796083200"}
	}
	p, q := newOwner("SimCharacter"), newOwner("SimAlternate")
	period := storage.WisdomRunPeriod{Day: "2026-12-02", Week: "2026-12-01"}
	id1, id2 := cfg.Rules.Items[0].ID, cfg.Rules.Items[1].ID
	if _, applied, err := store.MutateWisdomSimulator(ctx, p.Account, p.Role, p.Source, p.Season, "seed-inventory", func(st *events.WisdomState) error {
		if err := st.MovePeriod(period.Day, period.Week); err != nil {
			return err
		}
		if err := st.CreditRun(cfg.Rules, id1, 1); err != nil {
			return err
		}
		return st.CreditRun(cfg.Rules, id2, 1)
	}); err != nil || !applied {
		t.Fatalf("cannot provision simulator test: %v", err)
	}
	cmd := func(args ...uint32) []byte { return makeEventCMD(protocol.EventIDWisdomSimulator, args...) }
	checkAck := func(ack []byte, want ...uint32) {
		t.Helper()
		if len(ack) != 45 || ack[0] != 1 || binary.LittleEndian.Uint32(ack[1:]) != protocol.EventIDWisdomSimulator {
			t.Fatalf("bad native success header: %x", ack)
		}
		for i := range 10 {
			v := uint32(0)
			if i < len(want) {
				v = want[i]
			}
			if binary.LittleEndian.Uint32(ack[5+4*i:]) != v {
				t.Fatalf("unexpected ACK word %d: %x", i, ack)
			}
		}
	}
	id, otherID := uint32(id1), uint32(id2)
	swap := cmd(2, 1, 0, id, 1, 1, otherID)
	for _, invalid := range [][]byte{
		cmd(2, 1, 0, id, 1, 20, 0), // no inventory expansion
		cmd(2, 1, 0, otherID, 1, 1, id),
		cmd(2, 1, 0, id, 2, 1, 0), // top cannot enter shoulder slot
		cmd(3, 0, 100081862),      // real item IDs are not simulator IDs
		append(append([]byte(nil), swap...), 1),
		swap[:len(swap)-1],
	} {
		if _, ack, err := applyWisdomInventory(ctx, store, p, period, cfg.Rules, "native-move", invalid); err == nil || ack != nil {
			t.Fatalf("invalid change was accepted: %x", invalid)
		}
	}
	st, ack, err := applyWisdomInventory(ctx, store, p, period, cfg.Rules, "native-move", swap)
	if err != nil || st.Inventory[0] != id2 || st.Inventory[1] != id1 || st.Slivers != 2 {
		t.Fatalf("native move failed after invalid attempts: %+v %v", st, err)
	}
	checkAck(ack, 2, 1, 0, otherID, 1, 1, id)
	st, ack, err = applyWisdomInventory(ctx, store, q, period, cfg.Rules, "native-move", swap)
	if err != nil || ack != nil || st.Inventory[0] != id2 || st.Inventory[1] != id1 {
		t.Fatal("duplicate from another character changed the account inventory")
	}
	if _, _, err := applyWisdomInventory(ctx, store, q, period, cfg.Rules, "native-disassemble", cmd(3, 0, id)); err == nil {
		t.Fatal("stale disassembly ID spend succeeded")
	}
	st, ack, err = applyWisdomInventory(ctx, store, q, period, cfg.Rules, "native-disassemble", cmd(3, 0, otherID))
	if err != nil || st.Inventory[0] != 0 || st.Inventory[1] != id1 || st.Stones != 5 || st.WeeklyDisassembly != 1 {
		t.Fatalf("native disassembly did not make a single credit: %+v %v", st, err)
	}
	checkAck(ack, 3, 0, 0)
	st, ack, err = applyWisdomInventory(ctx, store, p, period, cfg.Rules, "native-equip", cmd(2, 1, 1, id, 2, 0, 0))
	if err != nil || st.Equipment["top"] != id1 || st.Inventory[1] != 0 {
		t.Fatalf("native equip used the wrong slot or did not move the item: %+v %v", st, err)
	}
	checkAck(ack, 2, 1, 1, 0, 2, 0, id)
	if _, _, err = applyWisdomInventory(ctx, store, q, period, cfg.Rules, "native-wrong-item", cmd(2, 1, 1, id, 2, 0, 0)); err == nil {
		t.Fatal("another role could equip an item no longer in the bag")
	}
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	st.PotionUntil[0] = now.Add(599 * time.Second).Unix()
	st.UpgradeLevels = [4]uint8{2, 1, 0, 0}
	st.Inventory[23] = id2
	st.Channel, st.DailyDrops, st.WeeklyDisassembly, st.Claimed[0] = 3, 10, 2, true
	base := protocol.WisdomSimulatorSnapshot{
		FourFlags: 5, Header8: 82, Header12: 93, Tail: 131,
		FlagValues: [4]uint32{4, 5, 6, 7},
	}.Encode()
	body, err := projectWisdomKnownSnapshotFields(base[:], cfg.Rules, st, now)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := protocol.DecodeWisdomSimulatorSnapshot(body[:])
	if err != nil || decoded.Header0 != 2 || decoded.PresetSlots[0] != byte(id1) || decoded.InventorySlots[23] != byte(id2) ||
		decoded.TimerValues[0] != 599 || decoded.OtherValues != [4]uint32{2, 1, 0, 0} || decoded.FourFlags != 1 ||
		decoded.Header8 != 82 || decoded.Header12 != 93 || decoded.Tail != 3 || decoded.FlagValues != [4]uint32{10, 2, 0, 0} {
		t.Fatalf("Wisdom snapshot mapped to the wrong offsets or overwrote unverified fields: %+v %v", decoded, err)
	}
	st.Inventory[24] = id2
	if _, err = projectWisdomKnownSnapshotFields(base[:], cfg.Rules, st, now); err == nil {
		t.Fatal("snapshot allowed an item beyond the purchased capacity")
	}
	for _, who := range []storage.WisdomOwner{p, q} {
		c, err := store.LiveCharacter(who.Account, who.Role)
		if err != nil || !bytes.Equal(fixture, c.State) {
			t.Fatal("simulator touched the ordinary character bag")
		}
	}
}
