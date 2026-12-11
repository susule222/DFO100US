package events

import (
	"encoding/json"
	"fmt"
	"os"
)

// AuctionAIPolicy configures background Auction Hall AI sellers and buyers.
type AuctionAIPolicy struct {
	Enabled            bool `json:"enabled"`
	TargetListings     int  `json:"target_listings"`      // 0..20000, default 520
	MaxPerTemplate     int  `json:"max_per_template"`     // 1..50, default 2
	BuyPlayerOffers    bool `json:"buy_player_offers"`    // default true
	BuyMaxPricePct     int  `json:"buy_max_price_pct"`    // 80..200, default 120
	BotTurnoverEnabled bool `json:"bot_turnover_enabled"` // default true
}

// TownAIPolicy configures ambient Town AI players per area, movement, and level bounds.
type TownAIPolicy struct {
	Enabled          bool `json:"enabled"`
	AreaPopulation   int  `json:"area_population"`     // 0..30, default 5
	MovementEnabled  bool `json:"movement_enabled"`    // default true
	MaxMovingPerTick int  `json:"max_moving_per_tick"` // 1..8, default 2
	MinLevel         int  `json:"min_level"`           // 1..100, default 20
	MaxLevel         int  `json:"max_level"`           // 1..100, default 100
}

// AIPolicy is the hot-reloaded AI policy saved by the launcher to runtime/launcher-gm/ai_policy.json.
type AIPolicy struct {
	Version int             `json:"version"`
	Auction AuctionAIPolicy `json:"auction"`
	Town    TownAIPolicy    `json:"town"`
}

// DefaultAIPolicy returns baseline US100 Auction AI and Town AI settings.
func DefaultAIPolicy() AIPolicy {
	return AIPolicy{
		Version: 1,
		Auction: AuctionAIPolicy{
			Enabled:            true,
			TargetListings:     520,
			MaxPerTemplate:     2,
			BuyPlayerOffers:    true,
			BuyMaxPricePct:     120,
			BotTurnoverEnabled: true,
		},
		Town: TownAIPolicy{
			Enabled:          true,
			AreaPopulation:   5,
			MovementEnabled:  true,
			MaxMovingPerTick: 2,
			MinLevel:         20,
			MaxLevel:         100,
		},
	}
}

// Sanitize clamps every AI policy field into safe wire bounds.
func (p AIPolicy) Sanitize() AIPolicy {
	if p.Version <= 0 {
		p.Version = 1
	}
	p.Auction.TargetListings = clampInt(p.Auction.TargetListings, 0, 20000)
	p.Auction.MaxPerTemplate = clampInt(p.Auction.MaxPerTemplate, 1, 50)
	p.Auction.BuyMaxPricePct = clampInt(p.Auction.BuyMaxPricePct, 80, 200)

	p.Town.AreaPopulation = clampInt(p.Town.AreaPopulation, 0, 30)
	p.Town.MaxMovingPerTick = clampInt(p.Town.MaxMovingPerTick, 1, 8)
	p.Town.MinLevel = clampInt(p.Town.MinLevel, 1, 100)
	p.Town.MaxLevel = clampInt(p.Town.MaxLevel, 1, 100)
	if p.Town.MinLevel > p.Town.MaxLevel {
		p.Town.MaxLevel = p.Town.MinLevel
	}
	return p
}

// Signature returns a deterministic key for change detection on live sessions.
func (p AIPolicy) Signature() string {
	s := p.Sanitize()
	return fmt.Sprintf("v%d:a(%v,%d,%d,%v,%d,%v):t(%v,%d,%v,%d,%d,%d)",
		s.Version,
		s.Auction.Enabled, s.Auction.TargetListings, s.Auction.MaxPerTemplate,
		s.Auction.BuyPlayerOffers, s.Auction.BuyMaxPricePct, s.Auction.BotTurnoverEnabled,
		s.Town.Enabled, s.Town.AreaPopulation, s.Town.MovementEnabled,
		s.Town.MaxMovingPerTick, s.Town.MinLevel, s.Town.MaxLevel,
	)
}

// LoadAIPolicy reads ai_policy.json from path. Missing files return DefaultAIPolicy() with nil error.
func LoadAIPolicy(path string) (AIPolicy, error) {
	if path == "" {
		return DefaultAIPolicy(), nil
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return DefaultAIPolicy(), nil
	}
	if err != nil {
		return DefaultAIPolicy(), err
	}
	p := DefaultAIPolicy()
	if err = json.Unmarshal(b, &p); err != nil {
		return DefaultAIPolicy(), err
	}
	return p.Sanitize(), nil
}

// LoadAIPolicyBestEffort reads ai_policy.json, falling back to DefaultAIPolicy() on any error.
func LoadAIPolicyBestEffort(path string) AIPolicy {
	p, err := LoadAIPolicy(path)
	if err != nil {
		return DefaultAIPolicy()
	}
	return p
}
