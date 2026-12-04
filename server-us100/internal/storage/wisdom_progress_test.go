package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
)

func TestWisdomSourceEconomyStateAndReceiptIsolation(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("bundle with the audited Wisdom Simulator economy not supplied")
	}
	data, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Wisdom catalog.LegacyWisdomRules `json:"wisdom_simulator"`
	}
	if err = json.Unmarshal(data, &source); err != nil {
		t.Fatal(err)
	}
	r := source.Wisdom
	if len(r.Economy.Upgrades) == 0 {
		t.Skip("old source bundle lacks Wisdom Simulator economy")
	}
	if len(r.Items) != 170 || r.InventorySize != 12 || r.Economy.StoneTemplate != 50051693 ||
		r.Economy.StonesPerDisassembly != 5 || r.Economy.CriticalMultiplier != 150 {
		t.Fatalf("wrong Wisdom source: %+v", r.Economy)
	}
	s, account, first, second := halloweenRewardRoles(t)
	ctx := context.Background()
	const season = "1796083200"
	now := time.Date(2026, 12, 1, 16, 0, 0, 0, time.UTC)
	id := r.Items[0].ID
	run := func(receipt string, mutation func(*events.WisdomState) error) (events.WisdomState, bool, error) {
		return s.MutateWisdomSimulator(ctx, account, first.ID, first.ConfigVersion, season, receipt, mutation)
	}
	must := func(receipt string, mutation func(*events.WisdomState) error) events.WisdomState {
		t.Helper()
		st, applied, err := run(receipt, mutation)
		if err != nil || !applied {
			t.Fatalf("%s: applied=%t %v", receipt, applied, err)
		}
		return st
	}
	must("period-start", func(st *events.WisdomState) error { return st.MovePeriod("2026-12-01", "2026-12-01") })
	for i := 0; i < 12; i++ {
		key := fmt.Sprintf("paid-clear%d", i)
		award := func(st *events.WisdomState) error { return st.CreditRun(r, id, 1700) }
		st := must(key, award)
		if st.DailyDrops != uint32(i+1) {
			t.Fatalf("drop %d not recorded", i)
		}
		if again, applied, err := run(key, award); err != nil || applied || again.DailyDrops != st.DailyDrops || again.Slivers != st.Slivers {
			t.Fatal("credited a duplicate Wisdom run")
		}
	}
	if _, _, err := run("retry-mythic", func(st *events.WisdomState) error { return st.Buy(r, 3, true, now) }); err == nil {
		t.Fatal("accepted a mythic purchase with a full simulator bag")
	}
	picked := must("equip-top", func(st *events.WisdomState) error { return st.Equip(r, 0, id) })
	if picked.Equipment[r.Items[0].Slot] != id || picked.Inventory[0] != 0 {
		t.Fatal("simulator equipment did not move")
	}
	picked = must("retry-mythic", func(st *events.WisdomState) error { return st.Buy(r, 3, true, now) })
	if picked.Inventory[0] == 0 || picked.Slivers != 10400 || picked.NaturalMythic {
		t.Fatal("full-bag rollback lost slivers or shop mythic counted as a natural drop")
	}
	picked = must("expansion-1", func(st *events.WisdomState) error { return st.Buy(r, 1, true, now) })
	if capacity, err := picked.Capacity(r); err != nil || capacity != 24 {
		t.Fatalf("source expansion capacity %d: %v", capacity, err)
	}
	picked = must("potion-1", func(st *events.WisdomState) error { return st.Buy(r, 0, false, now) })
	if picked.PotionUntil[0] != now.Add(10*time.Minute).Unix() || picked.Slivers != 2300 {
		t.Fatal("potion source cost/duration did not apply")
	}
	if _, _, err := run("potion-2", func(st *events.WisdomState) error { return st.Buy(r, 0, false, now) }); err == nil {
		t.Fatal("active potion could be bought twice")
	}
	must("disassemble", func(st *events.WisdomState) error { return st.Disassemble(r, 1, id) })
	picked = must("claim-daily", func(st *events.WisdomState) error { return st.Claim(r, 0) })
	if picked.Stones != 55 || !picked.Claimed[0] || picked.Inventory[1] != 0 {
		t.Fatal("source stones or claim persisted incorrectly")
	}
	if _, _, err = run("claim-again", func(st *events.WisdomState) error { return st.Claim(r, 0) }); err == nil {
		t.Fatal("repeated quest claim succeeded")
	}
	next := must("period-next", func(st *events.WisdomState) error { return st.MovePeriod("2026-12-02", "2026-12-01") })
	if next.DailyDrops != 0 || next.WeeklyDisassembly != 1 || next.Claimed[0] || next.Stones != 55 {
		t.Fatal("daily rollover lost persistent economy or weekly progress")
	}
	other, applied, err := s.MutateWisdomSimulator(ctx, account, second.ID, second.ConfigVersion, season, "", nil)
	if err != nil || applied || other.Stones != 55 || other.DailyDrops != 0 ||
		other.Equipment[r.Items[0].Slot] != id || other.Inventory != next.Inventory || other.UpgradeLevels != next.UpgradeLevels {
		t.Fatal("same-account equipment or expansions did not follow a character switch")
	}
	if _, applied, err = s.MutateWisdomSimulator(ctx, account, second.ID, second.ConfigVersion, season, "claim-daily", func(st *events.WisdomState) error {
		return fmt.Errorf("a shared receipt must not re-enter a mutation")
	}); err != nil || applied {
		t.Fatal("switching to a second role could replay the account receipt")
	}
	foreignAccount, err := s.DevelopmentAccount(ctx, "wisdom-other-account")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := s.CreateCharacter(ctx, Character{AccountID: foreignAccount, Name: "WisdomOther", ConfigVersion: first.ConfigVersion, State: first.State}, 20)
	if err != nil {
		t.Fatal(err)
	}
	empty, applied, err := s.MutateWisdomSimulator(ctx, foreignAccount, foreign.ID, foreign.ConfigVersion, season, "", nil)
	if err != nil || applied || empty.Stones != 0 || len(empty.Equipment) != 0 || empty.Inventory[0] != 0 {
		t.Fatal("simulator allocations crossed accounts")
	}
	unchanged, err := s.LiveCharacter(account, first.ID)
	if err != nil || !bytes.Equal(unchanged.State, first.State) {
		t.Fatal("simulation reached real character inventory")
	}
}
