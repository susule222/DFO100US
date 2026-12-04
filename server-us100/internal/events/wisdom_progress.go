package events

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"math/big"
	"time"

	"dfolan/internal/catalog"
)

var (
	ErrWisdomFunds = errors.New("insufficient Wisdom stones")
	ErrWisdomLimit = errors.New("Wisdom exchange limit reached")
)

type WisdomState struct {
	Slivers, Stones   uint32
	Channel           uint32
	DailyDrops        uint32
	WeeklyDisassembly uint32
	NaturalMythic     bool
	Day, Week         string
	Claimed           [4]bool
	Inventory         [48]catalog.WisdomItemID
	Equipment         map[string]catalog.WisdomItemID
	UpgradeLevels     [4]uint8
	PotionUntil       [4]int64
	ExchangeCounts    map[uint32]WisdomExchangeCount `json:"exchange_counts,omitempty"`
	ActiveRun         *WisdomRun                     `json:"active_run,omitempty"`
}

type WisdomExchangeCount struct {
	Period string
	Count  uint32
}

func (s WisdomState) ExchangeCount(offer catalog.WisdomExchangeOffer) uint32 {
	key := s.exchangePeriod(offer.Period)
	bought := s.ExchangeCounts[offer.Item.ID]
	if offer.Max != 0 && key != "" && bought.Period == key {
		return bought.Count
	}
	return 0
}

func (s WisdomState) exchangePeriod(period string) string {
	switch period {
	case "daily":
		return s.Day
	case "weekly":
		return s.Week
	case "accumulate":
		return "season"
	}
	return ""
}

func (s *WisdomState) SpendExchange(offer catalog.WisdomExchangeOffer, qty uint32) error {
	cost := uint64(offer.Cost) * uint64(qty)
	key := s.exchangePeriod(offer.Period)
	bought := s.ExchangeCount(offer)
	if s.Day == "" || qty == 0 || offer.Cost == 0 || offer.Item.ID == 0 ||
		(offer.Max == 0 && offer.Period != "") || (offer.Max != 0 && key == "") {
		return fmt.Errorf("invalid Wisdom exchange row or period")
	}
	if offer.Max != 0 && uint64(bought)+uint64(qty) > uint64(offer.Max) {
		return ErrWisdomLimit
	}
	if cost > uint64(s.Stones) {
		return ErrWisdomFunds
	}
	s.Stones -= uint32(cost)
	if offer.Max != 0 {
		if s.ExchangeCounts == nil {
			s.ExchangeCounts = make(map[uint32]WisdomExchangeCount)
		}
		s.ExchangeCounts[offer.Item.ID] = WisdomExchangeCount{Period: key, Count: bought + qty}
	}
	return nil
}

func (s *WisdomState) MovePeriod(day, week string) error {
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return err
	}
	if _, err := time.Parse(time.DateOnly, week); err != nil || week > day || day < s.Day || week < s.Week {
		return fmt.Errorf("invalid or stale simulator period")
	}
	if day != s.Day {
		s.Day, s.DailyDrops, s.Claimed[0] = day, 0, false
	}
	if week != s.Week {
		s.Week, s.WeeklyDisassembly, s.Claimed[1] = week, 0, false
	}
	return nil
}

func (s WisdomState) Capacity(r catalog.LegacyWisdomRules) (int, error) {
	ls := int(s.UpgradeLevels[1])
	n := r.InventorySize
	if n == 0 || n > uint32(len(s.Inventory)) || len(r.Economy.Upgrades) != 4 || ls > len(r.Economy.Upgrades[1].Value) {
		return 0, fmt.Errorf("invalid simulator economy or slot upgrade")
	}
	if ls != 0 {
		add := r.Economy.Upgrades[1].Value[ls-1]
		if add > uint32(len(s.Inventory))-n {
			return 0, fmt.Errorf("invalid simulator inventory capacity")
		}
		n += add
	}
	return int(n), nil
}

func wisdomItem(r catalog.LegacyWisdomRules, id catalog.WisdomItemID) (catalog.LegacyWisdomItem, bool) {
	for _, item := range r.Items {
		if item.ID == id && id != 0 {
			return item, true
		}
	}
	return catalog.LegacyWisdomItem{}, false
}

func (s WisdomState) freeSlot(r catalog.LegacyWisdomRules) (int, error) {
	n, err := s.Capacity(r)
	if err != nil {
		return -1, err
	}
	for i, id := range s.Inventory[:n] {
		if id == 0 {
			return i, nil
		}
	}
	return -1, fmt.Errorf("simulator inventory is full")
}

// CreditRun needs a server-owned final result and a unique receipt. It is not
// a wire operation; no client-provided item ID or sliver count belongs here.
func (s *WisdomState) CreditRun(r catalog.LegacyWisdomRules, id catalog.WisdomItemID, slivers uint32) error {
	if slivers > math.MaxUint32-s.Slivers || (id == 0 && slivers == 0) {
		return fmt.Errorf("invalid simulator settlement")
	}
	if id != 0 {
		item, ok := wisdomItem(r, id)
		if !ok || s.DailyDrops == math.MaxUint32 {
			return fmt.Errorf("invalid simulator reward item")
		}
		slot, err := s.freeSlot(r)
		if err != nil {
			return err
		}
		s.Inventory[slot] = id
		s.DailyDrops++
		s.NaturalMythic = s.NaturalMythic || item.Rarity == "mysthic"
	}
	s.Slivers += slivers
	return nil
}

func (s *WisdomState) Equip(r catalog.LegacyWisdomRules, slot int, expect catalog.WisdomItemID) error {
	limit, err := s.Capacity(r)
	if err != nil || slot < 0 || slot >= limit || expect == 0 || s.Inventory[slot] != expect {
		return fmt.Errorf("invalid simulator equipment move")
	}
	item, ok := wisdomItem(r, expect)
	if !ok || item.Slot == "" {
		return fmt.Errorf("unknown simulator equipment")
	}
	if s.Equipment == nil {
		s.Equipment = make(map[string]catalog.WisdomItemID)
	}
	s.Inventory[slot], s.Equipment[item.Slot] = s.Equipment[item.Slot], item.ID
	return nil
}

// WisdomNativeEquippedSlot follows the 11 branches of the original item
// parser 0x14525C930. Its caller 0x1452BE6EE stores this index at item+0x38,
// the exact value the UI sends in the equipment half of CMD681 action 2.
func WisdomNativeEquippedSlot(index uint32) (string, bool) {
	slots := [...]string{"top", "shoulder", "bottom", "shoes", "belt", "necklace", "ring", "bracelet", "sub equip", "magic stone", "earrings"}
	if index >= uint32(len(slots)) {
		return "", false
	}
	return slots[index], true
}

func (s *WisdomState) SwapEquipped(r catalog.LegacyWisdomRules, bag int, equip uint32, bagID, wornID catalog.WisdomItemID) error {
	limit, err := s.Capacity(r)
	slot, known := WisdomNativeEquippedSlot(equip)
	if err != nil || !known || bag < 0 || bag >= limit || (bagID == 0 && wornID == 0) ||
		s.Inventory[bag] != bagID || s.Equipment[slot] != wornID {
		return fmt.Errorf("invalid Wisdom equipment swap")
	}
	for _, id := range []catalog.WisdomItemID{bagID, wornID} {
		if item, ok := wisdomItem(r, id); id != 0 && (!ok || item.Slot != slot) {
			return fmt.Errorf("Wisdom item is assigned to another equipment slot")
		}
	}
	if s.Equipment == nil {
		s.Equipment = make(map[string]catalog.WisdomItemID)
	}
	s.Inventory[bag] = wornID
	if bagID == 0 {
		delete(s.Equipment, slot)
	} else {
		s.Equipment[slot] = bagID
	}
	return nil
}

func (s *WisdomState) SwapInventory(r catalog.LegacyWisdomRules, from, to int, first, second catalog.WisdomItemID) error {
	limit, err := s.Capacity(r)
	if err != nil || from < 0 || to < 0 || from >= limit || to >= limit || from == to ||
		(first == 0 && second == 0) || s.Inventory[from] != first || s.Inventory[to] != second {
		return fmt.Errorf("Wisdom inventory changed or slot is unavailable")
	}
	for _, id := range []catalog.WisdomItemID{first, second} {
		if _, ok := wisdomItem(r, id); id != 0 && !ok {
			return fmt.Errorf("unknown Wisdom inventory item")
		}
	}
	s.Inventory[from], s.Inventory[to] = second, first
	return nil
}

func (s *WisdomState) Disassemble(r catalog.LegacyWisdomRules, slot int, expect catalog.WisdomItemID) error {
	limit, err := s.Capacity(r)
	if err != nil || slot < 0 || slot >= limit || expect == 0 || s.Inventory[slot] != expect ||
		r.Economy.StonesPerDisassembly == 0 || r.Economy.StonesPerDisassembly > math.MaxUint32-s.Stones || s.WeeklyDisassembly == math.MaxUint32 {
		return fmt.Errorf("invalid simulator disassembly")
	}
	if _, ok := wisdomItem(r, expect); !ok {
		return fmt.Errorf("unknown simulator disassembly item")
	}
	s.Inventory[slot] = 0
	s.WeeklyDisassembly++
	s.Stones += r.Economy.StonesPerDisassembly
	return nil
}

func (s *WisdomState) Buy(r catalog.LegacyWisdomRules, index int, permanent bool, now time.Time) error {
	if index < 0 || index >= 4 || len(r.Economy.Upgrades) != 4 || len(r.Economy.Potions) != 4 || now.IsZero() {
		return fmt.Errorf("invalid simulator purchase")
	}
	if !permanent {
		item := r.Economy.Potions[index]
		if len(item.Price) != 1 || item.Price[0] == 0 || s.Slivers < item.Price[0] ||
			s.PotionUntil[index] > now.Unix() || item.DurationSeconds == 0 {
			return fmt.Errorf("simulator potion is active or unavailable")
		}
		s.Slivers -= item.Price[0]
		s.PotionUntil[index] = now.Unix() + int64(item.DurationSeconds)
		return nil
	}
	entry, level := r.Economy.Upgrades[index], int(s.UpgradeLevels[index])
	if level >= len(entry.Price) || len(entry.Price) != len(entry.Value) || entry.Price[level] == 0 || s.Slivers < entry.Price[level] {
		return fmt.Errorf("simulator upgrade is unavailable")
	}
	if index == 3 {
		slot, err := s.freeSlot(r)
		if err != nil {
			return err
		}
		choices := []catalog.WisdomItemID{}
		for _, i := range r.Items {
			if i.Rarity == "mysthic" && i.ID != 0 {
				choices = append(choices, i.ID)
			}
		}
		if len(choices) == 0 {
			return fmt.Errorf("no simulator mythic catalogue")
		}
		choice, err := rand.Int(rand.Reader, big.NewInt(int64(len(choices))))
		if err != nil {
			return err
		}
		s.Inventory[slot] = choices[choice.Int64()] // Never counts as a natural drop.
	}
	s.Slivers -= entry.Price[level]
	s.UpgradeLevels[index]++
	return nil
}

func (s WisdomState) GoalProgress(r catalog.LegacyWisdomRules) [4]uint32 {
	conditions := [4]uint32{s.DailyDrops, s.WeeklyDisassembly}
	if s.NaturalMythic {
		conditions[2] = 1
	}
	for i, up := range r.Economy.Upgrades {
		if len(up.Price) == 0 || int(s.UpgradeLevels[i]) != len(up.Price) {
			break
		}
		if i == len(s.UpgradeLevels)-1 {
			conditions[3] = 1
			break
		}
	}
	return conditions
}

func (s *WisdomState) Claim(r catalog.LegacyWisdomRules, goal int) error {
	amount, err := s.claimableWisdomGoal(r, goal)
	if err != nil {
		return err
	}
	if amount > math.MaxUint32-s.Stones {
		return fmt.Errorf("simulator wallet overflow")
	}
	s.Stones += amount
	s.Claimed[goal] = true
	return nil
}

// MarkQuestMailed only marks eligibility; the outbox enqueue must be in the
// same transaction. It never changes the wallet.
func (s *WisdomState) MarkQuestMailed(r catalog.LegacyWisdomRules, goal int) (uint32, error) {
	amount, err := s.claimableWisdomGoal(r, goal)
	if err != nil {
		return 0, err
	}
	s.Claimed[goal] = true
	return amount, nil
}

func (s WisdomState) claimableWisdomGoal(r catalog.LegacyWisdomRules, goal int) (uint32, error) {
	if goal < 0 || goal >= len(s.Claimed) || len(r.Economy.Goals) != 4 || len(r.Economy.Upgrades) != 4 || s.Claimed[goal] || s.Day == "" {
		return 0, fmt.Errorf("invalid simulator goal")
	}
	conditions := s.GoalProgress(r)
	g := r.Economy.Goals[goal]
	if g.Target == 0 || g.Stones == 0 || conditions[goal] < g.Target {
		return 0, fmt.Errorf("simulator goal is not claimable")
	}
	return g.Stones, nil
}
