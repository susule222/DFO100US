package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"dfolan/internal/catalog"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func TestPixelSourceFatiguePotionAndKillTransaction(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("Pixel source bundle not supplied")
	}
	raw, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	var src struct {
		Pixel  catalog.LegacyPixelRules `json:"pixel_warrior"`
		Potion catalog.ScriptRecord     `json:"pixel_fatigue_potion"`
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &src); err != nil {
		t.Fatal(err)
	}
	loot, err := catalog.LoadLoot(filepath.Join("..", "..", "configs", "us100", "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "pixel.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := store.DevelopmentAccount(ctx, "pixel-fatigue")
	if err != nil {
		t.Fatal(err)
	}
	const slot = 234
	const season, day, tomorrow = "1796083200", "2026-12-01", "2026-12-02"
	fixture, err := inventory.SaveBag(json.RawMessage(`{"fatigue":59}`), inventory.Bag{Version: "ordinary-bag-v1",
		Items: []inventory.BagItem{
			{Slot: slot, Template: catalog.PixelFatiguePotionTemplate, Amount: 2},
			{Slot: slot + 1, Template: catalog.PixelFatiguePotionTemplate, Amount: 1, ItemLock: 1},
		}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.CreateCharacter(ctx, storage.Character{AccountID: account, Name: "PixelOne", State: fixture, ConfigVersion: loot.Source.Checksum}, 20)
	if err != nil {
		t.Fatal(err)
	}
	who := storage.PixelFatigueOwner{Account: account, Role: c.ID, Source: c.ConfigVersion, Season: season}
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	if _, _, applied, err := store.UsePixelFatiguePotion(ctx, who, day, src.Pixel, id(100), src.Potion, pixelFatigueBagDebit(slot)); err == nil || applied {
		t.Fatal("full activity budget consumed a potion")
	}
	for i := range 52 {
		st, applied, err := store.SettlePixelKillFatigue(ctx, who, day, src.Pixel, id(i))
		if err != nil || !applied || st.Left != uint16(156-3*(i+1)) {
			t.Fatalf("kill %d: %+v %t %v", i, st, applied, err)
		}
	}
	if _, applied, err := store.SettlePixelKillFatigue(ctx, who, day, src.Pixel, id(52)); err == nil || applied {
		t.Fatal("zero fatigue allowed a further charge")
	}
	if _, _, applied, err := store.UsePixelFatiguePotion(ctx, who, day, src.Pixel, id(100), src.Potion, pixelFatigueBagDebit(slot+1)); err == nil || applied {
		t.Fatal("locked bag slot accepted")
	}
	if st, err := store.ReadPixelFatigue(ctx, who, day, src.Pixel); err != nil || st.Left != 0 {
		t.Fatalf("failed bag transaction credited activity fatigue: %+v %v", st, err)
	}
	st, saved, applied, err := store.UsePixelFatiguePotion(ctx, who, day, src.Pixel, id(100), src.Potion, pixelFatigueBagDebit(slot))
	if err != nil || !applied || st.Left != 156 {
		t.Fatalf("retry did not use the potion: %+v %t %v", st, applied, err)
	}
	bag, err := inventory.ReadBag(saved.State)
	var character struct{ Fatigue int }
	if err != nil || len(bag.Items) != 2 || bag.Items[0].Amount != 1 || bag.Items[1].Amount != 1 ||
		json.Unmarshal(saved.State, &character) != nil || character.Fatigue != 59 {
		t.Fatalf("potion changed the wrong fatigue pool or stack: %+v %s %v", bag, saved.State, err)
	}
	if st, applied, err := store.SettlePixelKillFatigue(ctx, who, day, src.Pixel, id(52)); err != nil || !applied || st.Left != 153 {
		t.Fatalf("old failed kill request was burned: %+v %v", st, err)
	}
	if st, _, applied, err := store.UsePixelFatiguePotion(ctx, who, day, src.Pixel, id(100), src.Potion, pixelFatigueBagDebit(slot)); err != nil || applied || st.Left != 153 {
		t.Fatal("replayed potion granted free fatigue or spent a second item")
	}
	if st, applied, err := store.SettlePixelKillFatigue(ctx, who, tomorrow, src.Pixel, id(52)); err != nil || applied || st.Left != 156 {
		t.Fatal("new-day reset did not retain settlement dedupe")
	}
	if _, err := store.ReadPixelFatigue(ctx, who, day, src.Pixel); err == nil {
		t.Fatal("stale day reopened yesterday")
	}
}
