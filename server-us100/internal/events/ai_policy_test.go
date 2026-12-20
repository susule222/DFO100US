package events

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAIPolicyDefaultsLoadAndSanitize(t *testing.T) {
	def := DefaultAIPolicy()
	if !def.Auction.Enabled || def.Auction.TargetListings != 520 || def.Auction.MaxPerTemplate != 2 ||
		!def.Auction.BuyPlayerOffers || def.Auction.BuyMaxPricePct != 120 || !def.Auction.BotTurnoverEnabled {
		t.Fatalf("unexpected auction defaults: %+v", def.Auction)
	}
	if !def.Town.Enabled || def.Town.AreaPopulation != 5 || !def.Town.MovementEnabled ||
		def.Town.MaxMovingPerTick != 2 || def.Town.MinLevel != 20 || def.Town.MaxLevel != 100 {
		t.Fatalf("unexpected town defaults: %+v", def.Town)
	}

	// Missing path returns defaults without error.
	missing, err := LoadAIPolicy(filepath.Join(t.TempDir(), "absent.json"))
	if err != nil || missing != def {
		t.Fatalf("missing LoadAIPolicy = (%+v, %v), want defaults", missing, err)
	}

	// Partial JSON preserves untouched booleans and clamps out-of-range numbers.
	p := filepath.Join(t.TempDir(), "ai_policy.json")
	raw := `{"auction":{"target_listings":99999,"max_per_template":99,"buy_max_price_pct":999},"town":{"area_population":99,"max_moving_per_tick":0,"min_level":80,"max_level":40}}`
	if err := os.WriteFile(p, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadAIPolicy(p)
	if err != nil {
		t.Fatalf("LoadAIPolicy partial failed: %v", err)
	}
	if !loaded.Auction.Enabled || !loaded.Auction.BuyPlayerOffers || !loaded.Town.Enabled || !loaded.Town.MovementEnabled {
		t.Fatalf("partial JSON zeroed omitted booleans: %+v", loaded)
	}
	if loaded.Auction.TargetListings != 20000 || loaded.Auction.MaxPerTemplate != 50 || loaded.Auction.BuyMaxPricePct != 200 {
		t.Fatalf("auction clamping failed: %+v", loaded.Auction)
	}
	if loaded.Town.AreaPopulation != 30 || loaded.Town.MaxMovingPerTick != 1 || loaded.Town.MinLevel != 80 || loaded.Town.MaxLevel != 80 {
		t.Fatalf("town clamping failed: %+v", loaded.Town)
	}
	if loaded.Signature() == def.Signature() {
		t.Fatalf("expected distinct Signature for modified policy")
	}
}
