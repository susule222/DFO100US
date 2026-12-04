package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"dfolan/internal/catalog"
)

func TestPixelSourceEncounterEXPAndFatigueCommitTogether(t *testing.T) {
	path := os.Getenv("US100_TEST_PIXEL_ENCOUNTER_SOURCE")
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if path == "" || bundle == "" {
		t.Skip("audited Pixel encounter source not supplied")
	}
	decode := func(path string, into any) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(b, into); err != nil {
			t.Fatal(err)
		}
	}
	var src struct {
		Index, Layout catalog.ScriptRecord
		Scripts       map[string]catalog.ScriptRecord
	}
	var rules struct {
		Pixel catalog.LegacyPixelRules `json:"pixel_warrior"`
	}
	decode(path, &src)
	decode(filepath.Join(bundle, "source-rules.json"), &rules)
	roster, err := catalog.ParsePixelEncounterCatalog(src.Index, src.Layout, src.Scripts)
	if err != nil || len(roster.Spawns) != 191 || len(roster.Monsters) != 26 ||
		roster.Monsters[9].EXP != 51 || roster.Monsters[9].RespawnMS != 30000 {
		t.Fatalf("invalid Pixel source encounter roster: %+v %v", roster.Monsters[9], err)
	}
	spawn := -1
	for i, row := range roster.Spawns {
		if row.Monster == 9 {
			spawn = i
			break
		}
	}
	if spawn < 0 {
		t.Fatal("goblin source has no map spawn")
	}
	ctx := context.Background()
	s, account, ch, _ := halloweenRewardRoles(t)
	who := PixelFatigueOwner{Account: account, Role: ch.ID, Source: ch.ConfigVersion, Season: "1796169600"}
	receipt := fmt.Sprintf("%032x", 99)
	st, applied, err := s.SettlePixelEncounter(ctx, who, "2026-12-02", rules.Pixel, roster, spawn, receipt)
	if err != nil || !applied || st.Left != 153 || st.TotalEXP != 51 {
		t.Fatalf("source EXP and fatigue out of sync: %+v %t %v", st, applied, err)
	}
	st, applied, err = s.SettlePixelEncounter(ctx, who, "2026-12-03", rules.Pixel, roster, spawn, receipt)
	if err != nil || applied || st.Left != 156 || st.TotalEXP != 51 {
		t.Fatalf("replay credited EXP or charged tomorrow: %+v %t %v", st, applied, err)
	}
	if _, applied, err = s.SettlePixelEncounter(ctx, who, "2026-12-03", rules.Pixel, roster, 191, receipt); err == nil || applied {
		t.Fatal("out-of-map spawn was accepted")
	}
	saved, err := s.LiveCharacter(account, ch.ID)
	if err != nil || string(saved.State) != string(ch.State) {
		t.Fatal("a Pixel kill changed the ordinary character")
	}
}
