package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	_ "embed"
	"encoding/json"
	"fmt"
	"math/big"
	"sync"
	"time"
)

//go:embed magicseal_us100.json.gz
var magicSealCatalogGZ []byte

type magicSealWeightedOption struct {
	ID     uint8  `json:"id"`
	Weight uint32 `json:"w"`
}

type magicSealQuantityRule struct {
	Rarity   uint8  `json:"r"`
	Category uint8  `json:"c"`
	Level    uint16 `json:"lv"`
	Min      uint8  `json:"min"`
	Max      uint8  `json:"max"`
}

type magicSealValueBand struct {
	Min    uint8  `json:"min"`
	Max    uint8  `json:"max"`
	Weight uint32 `json:"w"`
}

type magicSealItemMeta struct {
	Rarity    uint8  `json:"r"`
	MinLevel  uint16 `json:"lv,omitempty"`
	Group     string `json:"g,omitempty"`
	EquipType string `json:"et,omitempty"`
}

type magicSealCatalog struct {
	Source        string                               `json:"source"`
	Groups        map[uint32][]magicSealWeightedOption `json:"groups"`
	Selections    map[string][3]uint32                 `json:"selections"`
	QuantityRatio map[string][3]uint32                 `json:"quantity_ratio"`
	Quantities    []magicSealQuantityRule              `json:"quantities"`
	ValueBands    []magicSealValueBand                 `json:"value_bands"`
	Items         map[uint32]magicSealItemMeta         `json:"items"`
}

var (
	magicSealCatalogOnce sync.Once
	magicSealCatalogData *magicSealCatalog
)

func loadMagicSealCatalog() *magicSealCatalog {
	magicSealCatalogOnce.Do(func() {
		r, err := gzip.NewReader(bytes.NewReader(magicSealCatalogGZ))
		if err != nil {
			panic(fmt.Errorf("open magicseal_us100.json.gz: %w", err))
		}
		defer r.Close()
		var cat magicSealCatalog
		if err := json.NewDecoder(r).Decode(&cat); err != nil {
			panic(fmt.Errorf("decode magicseal_us100.json.gz: %w", err))
		}
		magicSealCatalogData = &cat
	})
	return magicSealCatalogData
}

func (c *magicSealCatalog) lookupItem(template uint32) (magicSealItemMeta, bool) {
	if c == nil || template == 0 {
		return magicSealItemMeta{}, false
	}
	meta, ok := c.Items[template]
	return meta, ok
}

func magicSealEquipCategory(equipType string) uint8 {
	switch equipType {
	case "[coat]", "[pants]", "[shoulder]", "[waist]", "[shoes]":
		return 2
	case "[amulet]", "[wrist]", "[ring]", "[support]", "[magic stone]", "[earring]":
		return 3
	default:
		return 1
	}
}

func (c *magicSealCatalog) optionQuantityRange(rarity, category uint8, level uint16) (uint8, uint8) {
	var minC, maxC uint8
	var matched bool
	for _, r := range c.Quantities {
		if r.Rarity != rarity || r.Category != category {
			continue
		}
		if !matched || r.Level <= level {
			minC, maxC = r.Min, r.Max
			matched = true
		}
		if r.Level > level && matched {
			break
		}
	}
	if !matched {
		if rarity >= 3 {
			return 1, 3
		}
		return 1, 2
	}
	if minC < 1 {
		minC = 1
	}
	if maxC < minC {
		maxC = minC
	}
	if maxC > 3 {
		maxC = 3
	}
	return minC, maxC
}

func (c *magicSealCatalog) selectionGroups(rarity uint8, group, equipType string) [3]uint32 {
	if group != "" {
		if grp, ok := c.Selections[fmt.Sprintf("%d:%s", rarity, group)]; ok {
			return grp
		}
	}
	switch equipType {
	case "[coat]", "[pants]", "[shoulder]", "[waist]", "[shoes]":
		return [3]uint32{1002, 1002, 1002}
	case "[amulet]", "[wrist]", "[ring]":
		return [3]uint32{1003, 1003, 1003}
	case "[support]", "[magic stone]", "[earring]":
		return [3]uint32{1004, 1004, 1004}
	default:
		return [3]uint32{1000, 1000, 1000}
	}
}

type magicSealRandFunc func(n int) int

func cryptoMagicSealRand(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func (c *magicSealCatalog) rollOptionCount(meta magicSealItemMeta, rnd magicSealRandFunc) int {
	minC, maxC := c.optionQuantityRange(meta.Rarity, magicSealEquipCategory(meta.EquipType), meta.MinLevel)
	if minC >= maxC {
		return int(minC)
	}
	ratioKey := "common"
	if meta.Rarity >= 3 {
		ratioKey = "unique"
	}
	weights, ok := c.QuantityRatio[ratioKey]
	if !ok {
		return int(minC) + rnd(int(maxC-minC+1))
	}
	var total uint64
	for cnt := minC; cnt <= maxC; cnt++ {
		total += uint64(weights[cnt-1])
	}
	if total == 0 {
		return int(minC)
	}
	pick := uint64(rnd(int(total)))
	var acc uint64
	for cnt := minC; cnt <= maxC; cnt++ {
		acc += uint64(weights[cnt-1])
		if pick < acc {
			return int(cnt)
		}
	}
	return int(minC)
}

func (c *magicSealCatalog) rollOptionID(groupID uint32, used map[uint8]bool, rnd magicSealRandFunc) (uint8, bool) {
	pool := c.Groups[groupID]
	if len(pool) == 0 {
		return 0, false
	}
	var candidates []magicSealWeightedOption
	var total uint64
	for _, opt := range pool {
		if !used[opt.ID] && opt.ID != 0 && opt.Weight > 0 {
			candidates = append(candidates, opt)
			total += uint64(opt.Weight)
		}
	}
	if len(candidates) == 0 {
		for _, opt := range pool {
			if opt.ID != 0 && opt.Weight > 0 {
				candidates = append(candidates, opt)
				total += uint64(opt.Weight)
			}
		}
	}
	if len(candidates) == 0 || total == 0 {
		return 0, false
	}
	pick := uint64(rnd(int(total)))
	var acc uint64
	for _, opt := range candidates {
		acc += uint64(opt.Weight)
		if pick < acc {
			return opt.ID, true
		}
	}
	return candidates[0].ID, true
}

func (c *magicSealCatalog) rollOptionRatio(rnd magicSealRandFunc) uint8 {
	if len(c.ValueBands) == 0 {
		return 80
	}
	var total uint64
	for _, b := range c.ValueBands {
		total += uint64(b.Weight)
	}
	band := c.ValueBands[len(c.ValueBands)-1]
	if total > 0 {
		pick := uint64(rnd(int(total)))
		var acc uint64
		for _, b := range c.ValueBands {
			acc += uint64(b.Weight)
			if pick < acc {
				band = b
				break
			}
		}
	}
	span := int(band.Max) - int(band.Min) + 1
	if span <= 1 {
		return band.Min
	}
	return uint8(int(band.Min) + rnd(span))
}

func rollMagicSealOptions(cat *magicSealCatalog, meta magicSealItemMeta, rnd magicSealRandFunc) (*inventory.MagicSealState, error) {
	if cat == nil {
		return nil, fmt.Errorf("magic seal catalog unavailable")
	}
	if rnd == nil {
		rnd = cryptoMagicSealRand
	}
	count := cat.rollOptionCount(meta, rnd)
	groups := cat.selectionGroups(meta.Rarity, meta.Group, meta.EquipType)
	used := make(map[uint8]bool, count)
	opts := make([]inventory.MagicSealOption, 0, count)
	for i := 0; i < count; i++ {
		id, ok := cat.rollOptionID(groups[i], used, rnd)
		if !ok {
			return nil, fmt.Errorf("no random option candidates for group %d", groups[i])
		}
		used[id] = true
		opts = append(opts, inventory.MagicSealOption{
			ID:     id,
			Ratio1: cat.rollOptionRatio(rnd),
			Ratio2: cat.rollOptionRatio(rnd),
		})
	}
	return &inventory.MagicSealState{
		Options:     opts,
		RerollCount: 0,
	}, nil
}

// handleUnsealMagicSeal processes CMD 393 (0x189, DFO_unpacked.exe 0x143b2d310):
// unseals a Magic Sealed bag equipment piece, optionally consuming a scroll in
// ScrollSlot (!= 0xffff), persists rolled options, and sends Space 0 NOTI 14.
func (w *worldSession) handleUnsealMagicSeal(ctx context.Context, rawFrame, plaintext []byte) ([]outboundPacket, error) {
	return w.handleUnsealMagicSealWithRNG(ctx, rawFrame, plaintext, cryptoMagicSealRand)
}

func (w *worldSession) handleUnsealMagicSealWithRNG(ctx context.Context, rawFrame, plaintext []byte, rnd magicSealRandFunc) ([]outboundPacket, error) {
	if w == nil || w.characters == nil || w.characters.Store == nil {
		return nil, fmt.Errorf("character store unavailable")
	}
	req, err := protocol.DecodeUnsealMagicSealRequest(plaintext)
	if err != nil {
		return nil, err
	}
	cat := loadMagicSealCatalog()

	sumInput := rawFrame
	if len(sumInput) == 0 {
		sumInput = plaintext
	}
	sum := sha256.Sum256(sumInput)
	eventKey := fmt.Sprintf("unseal_magic_seal:%x", sum[:])

	var syncRows [][protocol.CurrentItemRecordSize]byte
	saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "us100-unseal-magic-seal-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		eqIdx := -1
		for i := range bag.Equipment {
			if bag.Equipment[i].Slot == req.TargetSlot {
				eqIdx = i
				break
			}
		}
		if eqIdx < 0 {
			return nil, nil, fmt.Errorf("equipment not found at bag slot %d", req.TargetSlot)
		}
		eq := bag.Equipment[eqIdx]
		nowUnix := time.Now().Unix()
		lockedSpace0 := make(map[uint16]bool)
		for _, lk := range bag.LockedItemEntries(nowUnix) {
			if lk.Space == 0 {
				lockedSpace0[lk.Slot] = true
			}
		}
		if lockedSpace0[req.TargetSlot] {
			return nil, nil, fmt.Errorf("safety-locked equipment cannot be unsealed")
		}
		if eq.MagicSeal != nil && len(eq.MagicSeal.Options) > 0 {
			return nil, nil, fmt.Errorf("equipment at slot %d is already unsealed", req.TargetSlot)
		}
		meta, ok := cat.lookupItem(eq.Template)
		if !ok {
			return nil, nil, fmt.Errorf("template %d is not magic-sealed equipment", eq.Template)
		}

		syncRows = syncRows[:0]
		if req.ScrollSlot != protocol.MagicSealScrollNone {
			if lockedSpace0[req.ScrollSlot] {
				return nil, nil, fmt.Errorf("safety-locked unseal scroll cannot be consumed")
			}
			itemIdx := -1
			for i := range bag.Items {
				if bag.Items[i].Slot == req.ScrollSlot {
					itemIdx = i
					break
				}
			}
			if itemIdx < 0 || bag.Items[itemIdx].Amount == 0 {
				return nil, nil, fmt.Errorf("unseal scroll not found at slot %d", req.ScrollSlot)
			}
			it := bag.Items[itemIdx]
			it.Amount--
			if it.Amount == 0 {
				bag.Items = append(bag.Items[:itemIdx], bag.Items[itemIdx+1:]...)
				syncRows = append(syncRows, protocol.EmptySlotItem(req.ScrollSlot))
			} else {
				bag.Items[itemIdx] = it
				syncRows = append(syncRows, protocol.OrdinaryItem(it.Slot, it.Template, it.Amount))
			}
		}

		rolled, err := rollMagicSealOptions(cat, meta, rnd)
		if err != nil {
			return nil, nil, err
		}
		bag.Equipment[eqIdx].MagicSeal = rolled
		syncRows = append(syncRows, inventory.EquipmentRow(bag.Equipment[eqIdx]))

		nextState, err := inventory.SaveBag(current.State, bag)
		if err != nil {
			return nil, nil, err
		}
		receipt, err := json.Marshal(map[string]any{
			"slot":        req.TargetSlot,
			"template":    eq.Template,
			"scroll_slot": req.ScrollSlot,
			"options":     rolled.Options,
		})
		return nextState, receipt, err
	})
	if err != nil {
		return nil, err
	}
	if !applied {
		return nil, fmt.Errorf("duplicate unseal magic seal event")
	}

	saved.WireID = w.role.WireID
	w.role = saved

	upd, err := protocol.US224InventoryUpdate(syncRows)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{
		{Name: "magic_seal_unseal_sync", Kind: 0, ID: 14, Payload: upd},
	}, nil
}
