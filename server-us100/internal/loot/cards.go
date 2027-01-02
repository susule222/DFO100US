package loot

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"time"
)

type CardRules struct {
	Model           string    `json:"model"`
	Reference       string    `json:"reference_sha256"`
	GoldNumerator   uint32    `json:"gold_numerator"`
	GoldDenominator uint32    `json:"gold_denominator"`
	Difficulty      []float64 `json:"difficulty_bonus"`
}

func LoadCardRules(path string) (CardRules, error) {
	var r CardRules
	b, e := os.ReadFile(path)
	if e != nil {
		return r, e
	}
	if e = json.Unmarshal(b, &r); e != nil {
		return r, e
	}
	if r.Model != "reference90-free-gold-v1" || len(r.Reference) != 64 || r.GoldNumerator == 0 || r.GoldDenominator == 0 || len(r.Difficulty) != 5 {
		return r, fmt.Errorf("invalid card policy")
	}
	for _, n := range r.Difficulty {
		if n <= 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return r, fmt.Errorf("invalid card multiplier")
		}
	}
	return r, nil
}

type CardItem struct {
	Template  uint32 `json:"template"`
	Amount    uint32 `json:"amount"`
	Equipment bool   `json:"equipment,omitempty"`
}

type CardPlan struct {
	Run, Source, Model string
	Gold               uint32
	Level              byte
	NeoBonusGold       uint32     `json:"neo_bonus_gold,omitempty"`
	VIPBonusGold       uint32     `json:"vip_bonus_gold,omitempty"`
	Items              []CardItem `json:"items,omitempty"`
	GoldCardCost       uint32     `json:"gold_card_cost,omitempty"`
	PaidItems          []CardItem `json:"paid_items,omitempty"`
	NeoItems           []CardItem `json:"neo_items,omitempty"`
}

func equalCardItems(a, b []CardItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (p CardPlan) Equal(o CardPlan) bool {
	return p.Run == o.Run &&
		p.Source == o.Source &&
		p.Model == o.Model &&
		p.Gold == o.Gold &&
		p.Level == o.Level &&
		p.NeoBonusGold == o.NeoBonusGold &&
		p.VIPBonusGold == o.VIPBonusGold &&
		p.GoldCardCost == o.GoldCardCost &&
		equalCardItems(p.Items, o.Items) &&
		equalCardItems(p.PaidItems, o.PaidItems) &&
		equalCardItems(p.NeoItems, o.NeoItems)
}

type CardReceipt struct {
	Plan  CardPlan
	Index byte
}

func rollCardRarity(rng *RNG, diff byte, paid bool) int32 {
	type weightRow struct {
		rarity int32
		weight uint32
	}
	var table []weightRow
	if paid {
		switch {
		case diff == 0:
			table = []weightRow{{2, 65}, {3, 30}, {6, 3}, {4, 2}}
		case diff == 1:
			table = []weightRow{{2, 50}, {3, 38}, {6, 8}, {4, 4}}
		case diff == 2:
			table = []weightRow{{2, 35}, {3, 45}, {6, 12}, {4, 8}}
		case diff == 3:
			table = []weightRow{{3, 55}, {6, 25}, {4, 20}}
		default:
			table = []weightRow{{3, 40}, {6, 30}, {4, 30}}
		}
	} else {
		switch {
		case diff == 0:
			table = []weightRow{{0, 20}, {1, 50}, {2, 25}, {3, 5}}
		case diff == 1:
			table = []weightRow{{1, 40}, {2, 45}, {3, 13}, {6, 1}, {4, 1}}
		case diff == 2:
			table = []weightRow{{1, 25}, {2, 50}, {3, 20}, {6, 3}, {4, 2}}
		case diff == 3:
			table = []weightRow{{2, 50}, {3, 35}, {6, 10}, {4, 5}}
		default:
			table = []weightRow{{2, 35}, {3, 40}, {6, 15}, {4, 10}}
		}
	}
	var total uint32
	for _, r := range table {
		total += r.weight
	}
	if total == 0 {
		return 1
	}
	roll := rng.Next(total)
	var acc uint32
	for _, r := range table {
		acc += r.weight
		if roll < acc {
			return r.rarity
		}
	}
	return table[len(table)-1].rarity
}

func cardRarityFallbacks(targetRarity int32) []int32 {
	order := []int32{targetRarity}
	for _, r := range []int32{4, 6, 3, 2, 1, 0} {
		if r < targetRarity || (targetRarity == 6 && r == 3) || (targetRarity == 4 && r <= 6) {
			seen := false
			for _, existing := range order {
				if existing == r {
					seen = true
					break
				}
			}
			if !seen {
				order = append(order, r)
			}
		}
	}
	return order
}

func pickCardEquipment(rng *RNG, pool []inventory.RewardDrop, cat catalog.LootCatalog, level byte, targetRarity int32) uint32 {
	if len(pool) == 0 {
		return 0
	}
	lv := int32(level)
	pickFrom := func(cands []inventory.RewardDrop) uint32 {
		if len(cands) == 0 {
			return 0
		}
		return cands[rng.Next(uint32(len(cands)))].ID
	}
	if lv > 0 {
		if id := pickFrom(filterRewardPool(pool, cat, func(d inventory.RewardDrop) bool {
			return d.Rarity == targetRarity && d.MinLevel >= lv-10 && d.MinLevel <= lv+5
		})); id != 0 {
			return id
		}
		if id := pickFrom(filterRewardPool(pool, cat, func(d inventory.RewardDrop) bool {
			return d.Rarity == targetRarity && d.MinLevel >= lv-15 && d.MinLevel <= lv+10
		})); id != 0 {
			return id
		}
		fallbacks := cardRarityFallbacks(targetRarity)
		for _, rar := range fallbacks {
			if id := pickFrom(filterRewardPool(pool, cat, func(d inventory.RewardDrop) bool {
				return d.Rarity == rar && d.MinLevel >= lv-10 && d.MinLevel <= lv+5
			})); id != 0 {
				return id
			}
		}
		for _, rar := range fallbacks {
			if id := pickFrom(filterRewardPool(pool, cat, func(d inventory.RewardDrop) bool {
				return d.Rarity == rar && d.MinLevel >= lv-20 && d.MinLevel <= lv+20
			})); id != 0 {
				return id
			}
		}
	}
	return pickFrom(filterRewardPool(pool, cat, func(inventory.RewardDrop) bool { return true }))
}

func cardGoldCost(baseGold uint32) uint32 {
	cost := uint64(baseGold) * 2
	if cost < 100 {
		return 100
	}
	if cost > 50000 {
		return 50000
	}
	return uint32(cost)
}

func CardGold(t Tables, r CardRules, seed uint32, level, difficulty byte) (uint32, error) {
	if r.GoldDenominator == 0 || int(difficulty) >= len(r.Difficulty) {
		return 0, fmt.Errorf("invalid card formula")
	}
	for i := 0; i+2 < len(t.Gold); i += 3 {
		if t.Gold[i] != float64(level) {
			continue
		}
		base, pct := t.Gold[i+1], t.Gold[i+2]
		if base <= 0 || pct < 0 || pct > 100 || math.Trunc(base) != base || math.Trunc(pct) != pct {
			return 0, fmt.Errorf("invalid source card gold row")
		}
		n := math.Floor(base * float64(r.GoldNumerator) / float64(r.GoldDenominator))
		if n < 1 {
			n = 1
		}
		n = math.Floor(n * r.Difficulty[difficulty])
		if n < 1 {
			n = 1
		}
		if n > math.MaxUint32 {
			return 0, fmt.Errorf("card gold overflow")
		}
		amount := int64(n)
		rng := RNG{seed}
		if pct > 0 {
			amount += (int64(rng.Next(uint32(pct*2+1))) - int64(pct)) * amount / 100
		}
		if amount < 1 {
			amount = 1
		}
		if amount > math.MaxUint32 {
			return 0, fmt.Errorf("card gold overflow")
		}
		return uint32(amount), nil
	}
	return 0, fmt.Errorf("source card gold level absent")
}

// Freeze is a durable plan, not an award. No reward is granted until PickCard.
func (s *Service) FreezeCards(ctx context.Context, role storage.Character, d *dungeon.Session, r CardRules, seed uint32) (CardPlan, error) {
	return s.FreezeCardsAt(ctx, role, d, r, seed, time.Now())
}

func (s *Service) FreezeCardsAt(ctx context.Context, role storage.Character, d *dungeon.Session, r CardRules, seed uint32, now time.Time) (CardPlan, error) {
	var p CardPlan
	if d == nil || !d.Completed() || role.ConfigVersion != s.Catalog.Source.Checksum {
		return p, fmt.Errorf("card plan before owned completion")
	}
	level := byte(0)
	for _, m := range d.Monsters {
		if !m.NonCombat && m.Level > level {
			level = m.Level
		}
	}
	if level == 0 {
		level = byte(d.Definition.BasisLevel)
	}
	if level == 0 {
		level = 1
	}
	diff := d.Difficulty
	if int(diff) >= len(r.Difficulty) {
		diff = byte(len(r.Difficulty) - 1)
	}
	gold, e := CardGold(s.Tables, r, seed, level, diff)
	if e != nil {
		return p, e
	}
	cardMult := events.LoadBestEffort(s.EventsPath).EffectiveCardGoldMultiplier()
	scaleCard := func(v uint32) uint32 {
		if cardMult <= 1.0 || v == 0 {
			return v
		}
		scaled := math.Floor(float64(v) * cardMult)
		if scaled > float64(math.MaxUint32) {
			return math.MaxUint32
		}
		return uint32(scaled)
	}
	gold = scaleCard(gold)
	var neoBonus, vipBonus uint32
	if active, err := s.Store.ActivePremiumKinds(role.AccountID, now); err == nil {
		if active[storage.NeoPremiumPlusKind] {
			if g, gErr := CardGold(s.Tables, r, seed^0x9e3779b9, level, diff); gErr == nil {
				neoBonus = scaleCard(g)
			}
		}
		if active[storage.VIPContractKind] {
			if g, gErr := CardGold(s.Tables, r, seed^0x517cc1b7, level, diff); gErr == nil {
				vipBonus = scaleCard(g)
			}
		}
	} else {
		return p, err
	}
	var freeItems, paidItems, neoItems []CardItem
	var goldCardCost uint32
	if s.Equipment != nil {
		if rawPool := s.Equipment.RewardPool(); len(rawPool) > 0 {
			pool := make([]inventory.RewardDrop, 0, len(rawPool))
			for _, rd := range rawPool {
				if s.Equipment.IsAbyssReward(rd.ID) {
					continue
				}
				pool = append(pool, rd)
			}
			if len(pool) > 0 {
				freeRNG := RNG{Seed: seed ^ 0x27d4eb2d}
				freeRar := rollCardRarity(&freeRNG, diff, false)
				if id := pickCardEquipment(&freeRNG, pool, s.Catalog, level, freeRar); id != 0 {
					freeItems = append(freeItems, CardItem{Template: id, Amount: 1, Equipment: true})
				}

				paidRNG := RNG{Seed: seed ^ 0x85ebca6b}
				paidRar := rollCardRarity(&paidRNG, diff, true)
				if id := pickCardEquipment(&paidRNG, pool, s.Catalog, level, paidRar); id != 0 {
					paidItems = append(paidItems, CardItem{Template: id, Amount: 1, Equipment: true})
					goldCardCost = cardGoldCost(gold)
				}

				if neoBonus > 0 || vipBonus > 0 {
					neoRNG := RNG{Seed: seed ^ 0xc2b2ae35}
					neoRar := rollCardRarity(&neoRNG, diff, false)
					if neoRar == 0 {
						neoRar = 1
					}
					if id := pickCardEquipment(&neoRNG, pool, s.Catalog, level, neoRar); id != 0 {
						neoItems = append(neoItems, CardItem{Template: id, Amount: 1, Equipment: true})
					}
				}
			}
		}
	}
	p = CardPlan{
		Run:          d.RunID,
		Source:       s.Catalog.Source.Checksum,
		Model:        r.Model,
		Gold:         gold,
		Level:        level,
		NeoBonusGold: neoBonus,
		VIPBonusGold: vipBonus,
		Items:        freeItems,
		GoldCardCost: goldCardCost,
		PaidItems:    paidItems,
		NeoItems:     neoItems,
	}
	key := "cardplan:" + d.RunID
	_, _, e = s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, p.Source, key, r.Model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, e := json.Marshal(p)
		return current.State, b, e
	})
	if e != nil {
		return CardPlan{}, e
	}
	b, e := s.Store.CharacterEventReceipt(ctx, role.AccountID, role.ID, key)
	if e != nil {
		return CardPlan{}, e
	}
	if e = json.Unmarshal(b, &p); e != nil {
		return p, e
	}
	if p.Run != d.RunID || p.Source != s.Catalog.Source.Checksum || p.Model != r.Model || p.Gold == 0 {
		return p, fmt.Errorf("card plan source conflict")
	}
	return p, nil
}

func (s *Service) grantCardItems(bag inventory.Bag, items []CardItem, skipWhenFull bool) (inventory.Bag, error) {
	for _, it := range items {
		if it.Template == 0 || it.Amount == 0 {
			continue
		}
		var err error
		if it.Equipment || (s.Equipment != nil && s.Catalog.Items[it.Template].Kind != "stackable") {
			bag, _, err = bag.AddEquipment(s.Equipment, s.BagRules.EquipmentSlots, it.Template, it.Amount)
			if err != nil && it.Equipment && !strings.Contains(err.Error(), "is full") {
				bag, _, err = bag.AddRawEquipment(s.BagRules.EquipmentSlots, it.Template, inventory.OrdinaryEquipmentDurability(it.Template), it.Amount)
			}
		} else {
			bag, _, err = bag.Add(s.Catalog, s.BagRules, it.Template, it.Amount)
		}
		if err != nil {
			if skipWhenFull && strings.Contains(err.Error(), "is full") {
				continue
			}
			return bag, err
		}
	}
	return bag, nil
}

func (s *Service) PickCard(ctx context.Context, role storage.Character, d *dungeon.Session, p CardPlan, index byte) (storage.Character, CardReceipt, bool, error) {
	var receipt CardReceipt
	if index > 3 || d == nil || !d.Completed() || p.Run != d.RunID || p.Source != s.Catalog.Source.Checksum {
		return role, receipt, false, fmt.Errorf("invalid owned card selection")
	}
	// Re-read frozen server plan; values received from the transport never
	// choose an item, amount or reward formula.
	b, e := s.Store.CharacterEventReceipt(ctx, role.AccountID, role.ID, "cardplan:"+p.Run)
	if e != nil {
		return role, receipt, false, e
	}
	var stored CardPlan
	if e = json.Unmarshal(b, &stored); e != nil {
		return role, receipt, false, e
	}
	if !stored.Equal(p) {
		return role, receipt, false, fmt.Errorf("unfrozen card plan")
	}
	key := "cardpick:" + p.Run
	saved, applied, e := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, p.Source, key, p.Model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, e := inventory.ReadBag(current.State)
		if e != nil {
			return nil, nil, e
		}
		totalGold := uint64(p.Gold) + uint64(p.NeoBonusGold) + uint64(p.VIPBonusGold)
		if totalGold > math.MaxUint32 {
			totalGold = math.MaxUint32
		}
		if totalGold > 0 {
			bag, _, e = bag.Add(s.Catalog, s.BagRules, 0, uint32(totalGold))
			if e != nil {
				return nil, nil, e
			}
		}
		bag, e = s.grantCardItems(bag, p.Items, true)
		if e != nil {
			return nil, nil, e
		}
		bag, e = s.grantCardItems(bag, p.NeoItems, true)
		if e != nil {
			return nil, nil, e
		}
		state, e := inventory.SaveBag(current.State, bag)
		if e != nil {
			return nil, nil, e
		}
		receipt = CardReceipt{p, index}
		data, e := json.Marshal(receipt)
		return state, data, e
	})
	if e != nil {
		return role, receipt, false, e
	}
	b, e = s.Store.CharacterEventReceipt(ctx, role.AccountID, role.ID, key)
	if e != nil {
		return role, receipt, false, e
	}
	if e = json.Unmarshal(b, &receipt); e != nil {
		return role, receipt, false, e
	}
	if !receipt.Plan.Equal(p) || receipt.Index > 3 {
		return role, receipt, false, fmt.Errorf("card receipt conflict")
	}
	saved.WireID = role.WireID
	return saved, receipt, applied, nil
}

// PickPaidCard deducts the frozen gold-card cost and atomically grants the
// frozen bottom-row card items for the completed run.
func (s *Service) PickPaidCard(ctx context.Context, role storage.Character, d *dungeon.Session, p CardPlan, index byte) (storage.Character, CardReceipt, bool, error) {
	var receipt CardReceipt
	if index > 3 || d == nil || !d.Completed() || p.Run != d.RunID || p.Source != s.Catalog.Source.Checksum || len(p.PaidItems) == 0 {
		return role, receipt, false, fmt.Errorf("invalid owned paid card selection")
	}
	b, e := s.Store.CharacterEventReceipt(ctx, role.AccountID, role.ID, "cardplan:"+p.Run)
	if e != nil {
		return role, receipt, false, e
	}
	var stored CardPlan
	if e = json.Unmarshal(b, &stored); e != nil {
		return role, receipt, false, e
	}
	if !stored.Equal(p) {
		return role, receipt, false, fmt.Errorf("unfrozen paid card plan")
	}
	key := "cardpick_paid:" + p.Run
	saved, applied, e := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, p.Source, key, p.Model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, e := inventory.ReadBag(current.State)
		if e != nil {
			return nil, nil, e
		}
		if bag.Gold < p.GoldCardCost {
			return nil, nil, fmt.Errorf("insufficient gold for paid card")
		}
		bag.Gold -= p.GoldCardCost
		bag, e = s.grantCardItems(bag, p.PaidItems, false)
		if e != nil {
			return nil, nil, e
		}
		state, e := inventory.SaveBag(current.State, bag)
		if e != nil {
			return nil, nil, e
		}
		receipt = CardReceipt{p, index}
		data, e := json.Marshal(receipt)
		return state, data, e
	})
	if e != nil {
		return role, receipt, false, e
	}
	b, e = s.Store.CharacterEventReceipt(ctx, role.AccountID, role.ID, key)
	if e != nil {
		return role, receipt, false, e
	}
	if e = json.Unmarshal(b, &receipt); e != nil {
		return role, receipt, false, e
	}
	if !receipt.Plan.Equal(p) || receipt.Index > 3 {
		return role, receipt, false, fmt.Errorf("paid card receipt conflict")
	}
	saved.WireID = role.WireID
	return saved, receipt, applied, nil
}
