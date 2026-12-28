package inventory

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
)

// Verified US100 PVF cube fragment & soul template IDs (etc/disjoint.etc,
// stackable/material/cubepiece_*.stk, DFO_unpacked.exe 0x143b13790 & 0x143b1d010).
// In US v2.24, the client tracks all 12 items inside Space 0 (aliased Space 0x23)
// at fixed slots 363..374 (0x16b..0x176).
const (
	BlackCubeFragmentID uint32 = 3033
	WhiteCubeFragmentID uint32 = 3034
	RedCubeFragmentID   uint32 = 3035
	BlueCubeFragmentID  uint32 = 3036
	ClearCubeFragmentID uint32 = 3037
	GoldCubeFragmentID  uint32 = 3262

	CommonSoulID    uint32 = 10100115
	UncommonSoulID  uint32 = 10100116
	RareSoulID      uint32 = 10099773
	UniqueSoulID    uint32 = 10099774
	LegendarySoulID uint32 = 10099775
	EpicSoulID      uint32 = 10158124

	AccountCubeSlotStart uint16 = 363 // 0x16b (3033..3037, 3262)
	AccountSoulSlotStart uint16 = 369 // 0x171 (10100115..10158124)
)

type DisjointEquipmentMeta struct {
	Level       uint32
	Rarity      int32
	ExcludeSoul bool
	Impossible  bool
}

type DisjointMetaLookup func(template uint32) (DisjointEquipmentMeta, bool)

var disjointRewardOrder = [...]uint32{
	ClearCubeFragmentID,
	BlackCubeFragmentID,
	WhiteCubeFragmentID,
	RedCubeFragmentID,
	BlueCubeFragmentID,
	GoldCubeFragmentID,
	CommonSoulID,
	UncommonSoulID,
	RareSoulID,
	UniqueSoulID,
	LegendarySoulID,
	EpicSoulID,
}

var coloredCubeIDs = [...]uint32{
	BlackCubeFragmentID,
	WhiteCubeFragmentID,
	RedCubeFragmentID,
	BlueCubeFragmentID,
}

var accountCubeSoulSlots = map[uint32]uint16{
	BlackCubeFragmentID: AccountCubeSlotStart + 0, // 363
	WhiteCubeFragmentID: AccountCubeSlotStart + 1, // 364
	RedCubeFragmentID:   AccountCubeSlotStart + 2, // 365
	BlueCubeFragmentID:  AccountCubeSlotStart + 3, // 366
	ClearCubeFragmentID: AccountCubeSlotStart + 4, // 367
	GoldCubeFragmentID:  AccountCubeSlotStart + 5, // 368
	CommonSoulID:        AccountSoulSlotStart + 0, // 369
	UncommonSoulID:      AccountSoulSlotStart + 1, // 370
	RareSoulID:          AccountSoulSlotStart + 2, // 371
	UniqueSoulID:        AccountSoulSlotStart + 3, // 372
	LegendarySoulID:     AccountSoulSlotStart + 4, // 373
	EpicSoulID:          AccountSoulSlotStart + 5, // 374
}

// AccountCubeSoulSlot returns the fixed Space 0 (0x23) slot (363..374) for any
// Cube Fragment or Soul template tracked by the Account Cube/Soul Warehouse.
func AccountCubeSoulSlot(template uint32) (uint16, bool) {
	slot, ok := accountCubeSoulSlots[template]
	return slot, ok
}

// AccountCubeSoulTemplate returns the Cube Fragment or Soul template ID mapped
// to a fixed Space 0 (0x23) slot (363..374).
func AccountCubeSoulTemplate(slot uint16) (uint32, bool) {
	for tpl, s := range accountCubeSoulSlots {
		if s == slot {
			return tpl, true
		}
	}
	return 0, false
}

// IsCubeFragment reports whether template is one of the 6 Cube Fragments.
func IsCubeFragment(template uint32) bool {
	switch template {
	case BlackCubeFragmentID, WhiteCubeFragmentID, RedCubeFragmentID,
		BlueCubeFragmentID, ClearCubeFragmentID, GoldCubeFragmentID:
		return true
	}
	return false
}

// IsAccountCubeOrSoul reports whether template belongs to the fixed Cube & Soul
// slots (363..374) in Space 0 (0x23).
func IsAccountCubeOrSoul(template uint32) bool {
	_, ok := accountCubeSoulSlots[template]
	return ok
}

// AccountCubeSoulRows builds sorted Space 0 (0x23) item rows for non-zero
// account-shared Cube Fragment and Soul balances.
func AccountCubeSoulRows(totals map[uint32]uint32) [][protocol.CurrentItemRecordSize]byte {
	if len(totals) == 0 {
		return nil
	}
	var rows [][protocol.CurrentItemRecordSize]byte
	for tpl, amt := range totals {
		if amt == 0 {
			continue
		}
		if slot, ok := AccountCubeSoulSlot(tpl); ok {
			rows = append(rows, protocol.OrdinaryItem(slot, tpl, amt))
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return binary.LittleEndian.Uint16(rows[i][:2]) < binary.LittleEndian.Uint16(rows[j][:2])
	})
	return rows
}

// MergeAccountCubeSoulRows appends non-zero Cube/Soul rows at slots 363..374 to
// base Space 0 rows while avoiding duplicate slot collisions.
func MergeAccountCubeSoulRows(base [][protocol.CurrentItemRecordSize]byte, totals map[uint32]uint32) [][protocol.CurrentItemRecordSize]byte {
	extra := AccountCubeSoulRows(totals)
	if len(extra) == 0 {
		return base
	}
	seen := make(map[uint16]bool, len(base))
	for _, r := range base {
		seen[binary.LittleEndian.Uint16(r[:2])] = true
	}
	out := append([][protocol.CurrentItemRecordSize]byte(nil), base...)
	for _, r := range extra {
		slot := binary.LittleEndian.Uint16(r[:2])
		if !seen[slot] {
			seen[slot] = true
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return binary.LittleEndian.Uint16(out[i][:2]) < binary.LittleEndian.Uint16(out[j][:2])
	})
	return out
}

func resolveDisjointMeta(c *EquipmentCatalog, lookup DisjointMetaLookup, template uint32) DisjointEquipmentMeta {
	if lookup != nil {
		if m, ok := lookup(template); ok {
			if m.Level == 0 {
				m.Level = 1
			}
			return m
		}
	}
	meta := DisjointEquipmentMeta{Level: 1}
	if c == nil {
		return meta
	}
	def, ok := c.index[template]
	if !ok {
		return meta
	}
	if m := def.Fields["[minimum level]"]; len(m) == 1 && m[0].Type == 0 && m[0].Value > 0 {
		meta.Level = uint32(m[0].Value)
	} else if g := def.Fields["[grade]"]; len(g) == 1 && g[0].Type == 0 && g[0].Value > 0 {
		meta.Level = uint32(g[0].Value)
	}
	if r := def.Fields["[rarity]"]; len(r) == 1 && r[0].Type == 0 && r[0].Value >= 0 {
		meta.Rarity = r[0].Value
	}
	if d := def.Fields["[impossible disjoint]"]; len(d) == 1 && d[0].Type == 0 && d[0].Value == 1 {
		meta.Impossible = true
	}
	return meta
}

func addDisjointYield(yields map[uint32]uint32, c *EquipmentCatalog, lookup DisjointMetaLookup, space byte, item protocol.DisjointItem) {
	if space == 1 {
		yields[ClearCubeFragmentID] += 50
		yields[GoldCubeFragmentID] += 5
		return
	}
	meta := resolveDisjointMeta(c, lookup, item.Template)
	lv, rar := meta.Level, meta.Rarity
	if lv == 0 {
		lv = 1
	}
	if rar < 0 {
		rar = 0
	}

	switch rar {
	case 0: // Common
		clearAmt := lv/3 + 2
		if clearAmt < 2 {
			clearAmt = 2
		}
		yields[ClearCubeFragmentID] += clearAmt
		if !meta.ExcludeSoul {
			yields[CommonSoulID] += 1 + lv/35
		}
	case 1: // Uncommon
		clearAmt := lv/2 + 4
		if clearAmt < 3 {
			clearAmt = 3
		}
		yields[ClearCubeFragmentID] += clearAmt
		colorID := coloredCubeIDs[(item.Template+uint32(item.Slot))%uint32(len(coloredCubeIDs))]
		yields[colorID] += 1 + lv/25
		if !meta.ExcludeSoul {
			yields[UncommonSoulID] += 1 + lv/40
		}
	case 2: // Rare
		clearAmt := (lv*3)/4 + 6
		if clearAmt < 5 {
			clearAmt = 5
		}
		yields[ClearCubeFragmentID] += clearAmt
		colorID := coloredCubeIDs[(item.Template+uint32(item.Slot))%uint32(len(coloredCubeIDs))]
		yields[colorID] += 2 + lv/20
		if !meta.ExcludeSoul {
			soulAmt := 1 + lv/50
			if soulAmt > 2 {
				soulAmt = 2
			}
			yields[RareSoulID] += soulAmt
		}
	case 3: // Unique
		yields[ClearCubeFragmentID] += lv + 10
		yields[GoldCubeFragmentID] += 1 + lv/35
		if !meta.ExcludeSoul {
			yields[UniqueSoulID] += 1
		}
	case 4: // Epic
		yields[ClearCubeFragmentID] += lv + 20
		yields[GoldCubeFragmentID] += 2 + lv/25
		if !meta.ExcludeSoul {
			yields[EpicSoulID] += 1
		}
	case 5: // Chronicle (etc/disjoint.etc yields no soul)
		yields[ClearCubeFragmentID] += lv + 10
		yields[GoldCubeFragmentID] += 1 + lv/40
	case 6: // Legendary
		yields[ClearCubeFragmentID] += lv + 15
		yields[GoldCubeFragmentID] += 2 + lv/30
		if !meta.ExcludeSoul {
			yields[LegendarySoulID] += 1
		}
	default: // Mythic (7+)
		yields[ClearCubeFragmentID] += lv + 30
		yields[GoldCubeFragmentID] += 10
		if !meta.ExcludeSoul {
			yields[EpicSoulID] += 1
		}
	}
}

// DisjointBag removes all requested equipment or avatar slots atomically and
// calculates the Cube Fragment / Soul yields destined for fixed slots 363..374.
func DisjointBag(b Bag, c *EquipmentCatalog, req protocol.DisjointRequest) (Bag, []protocol.DisjointReward, map[uint32]uint32, error) {
	return DisjointBagWithMeta(b, c, nil, req)
}

// ResolveDisjointMeta resolves equipment level, rarity, and impossible flags.
func ResolveDisjointMeta(c *EquipmentCatalog, lookup DisjointMetaLookup, template uint32) DisjointEquipmentMeta {
	return resolveDisjointMeta(c, lookup, template)
}

// PersonalDisassemblerYields computes Cube Fragment & Soul yields for a player
// Disassembler shop of level 1..11, scaling Clear Cubes by +(shopLevel*5)% and
// rolling deterministic bonus colored/gold cubes and souls on higher levels.
func PersonalDisassemblerYields(c *EquipmentCatalog, lookup DisjointMetaLookup, space byte, items []protocol.DisjointItem, shopLevel uint32, seed []byte) (map[uint32]uint32, []protocol.DisjointReward, uint32) {
	if shopLevel < 1 {
		shopLevel = 1
	}
	if shopLevel > 11 {
		shopLevel = 11
	}
	yields := map[uint32]uint32{}
	var expGain uint32
	for idx, it := range items {
		addDisjointYield(yields, c, lookup, space, it)
		if space == 1 {
			expGain += 3
			continue
		}
		meta := resolveDisjointMeta(c, lookup, it.Template)
		// Grant 1..3 Disassembler EXP per item based on rarity.
		switch {
		case meta.Rarity >= 4:
			expGain += 3
		case meta.Rarity >= 2:
			expGain += 2
		default:
			expGain += 1
		}
		if len(seed) == 0 {
			continue
		}
		h := sha256.New()
		h.Write(seed)
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(idx+1))
		h.Write(b[:])
		sum := h.Sum(nil)
		roll := binary.LittleEndian.Uint32(sum[:4]) % 100
		if meta.Rarity >= 2 && roll < shopLevel*3 {
			yields[GoldCubeFragmentID] += 1
		} else if meta.Rarity >= 1 && roll < shopLevel*4 {
			cid := coloredCubeIDs[sum[4]%uint8(len(coloredCubeIDs))]
			yields[cid] += 1
		}
		if shopLevel >= 5 && !meta.ExcludeSoul && meta.Rarity >= 2 {
			sroll := binary.LittleEndian.Uint32(sum[8:12]) % 100
			if sroll < (shopLevel - 3) {
				yields[RareSoulID] += 1
			}
		}
	}
	if clearAmt := yields[ClearCubeFragmentID]; clearAmt > 0 {
		yields[ClearCubeFragmentID] = (clearAmt*(100+shopLevel*5) + 99) / 100
	}
	rewards := make([]protocol.DisjointReward, 0, len(yields))
	for _, matID := range disjointRewardOrder {
		if delta := yields[matID]; delta > 0 {
			fixedSlot, ok := AccountCubeSoulSlot(matID)
			if !ok {
				continue
			}
			rewards = append(rewards, protocol.DisjointReward{
				Slot:     fixedSlot,
				Template: matID,
				Count:    delta,
			})
		}
	}
	return yields, rewards, expGain
}

// DisjointBagWithMeta removes all requested equipment or avatar slots atomically
// and calculates authentic US100 Cube Fragment & Soul yields using lookup when
// available (falling back to c).
func DisjointBagWithMeta(b Bag, c *EquipmentCatalog, lookup DisjointMetaLookup, req protocol.DisjointRequest) (Bag, []protocol.DisjointReward, map[uint32]uint32, error) {
	if (req.Space != 0 && req.Space != 1) || len(req.Items) == 0 {
		return b, nil, nil, fmt.Errorf("invalid disjoint request")
	}
	removeSlots := make(map[uint16]uint32, len(req.Items))
	for _, it := range req.Items {
		if _, dup := removeSlots[it.Slot]; dup {
			return b, nil, nil, fmt.Errorf("duplicate disjoint slot %d", it.Slot)
		}
		removeSlots[it.Slot] = it.Template
	}

	next := b
	if req.Space == 0 {
		kept := make([]BagEquipment, 0, len(b.Equipment))
		matched := 0
		for _, eq := range b.Equipment {
			wantTpl, ok := removeSlots[eq.Slot]
			if !ok {
				kept = append(kept, eq)
				continue
			}
			if eq.Template != wantTpl {
				return b, nil, nil, fmt.Errorf("stale equipment identity at slot %d", eq.Slot)
			}
			if eq.RentalUntil > 0 {
				return b, nil, nil, fmt.Errorf("rental equipment at slot %d cannot be disassembled", eq.Slot)
			}
			if eq.ItemLock == 1 || eq.ItemLock == 2 {
				return b, nil, nil, fmt.Errorf("safety-locked equipment at slot %d cannot be disassembled", eq.Slot)
			}
			if meta := resolveDisjointMeta(c, lookup, eq.Template); meta.Impossible {
				return b, nil, nil, fmt.Errorf("equipment at slot %d cannot be disassembled", eq.Slot)
			}
			matched++
		}
		if matched != len(req.Items) {
			return b, nil, nil, fmt.Errorf("disjoint equipment slot missing")
		}
		next.Equipment = kept
	} else {
		kept := make([]BagEquipment, 0, len(b.Avatars))
		matched := 0
		for _, av := range b.Avatars {
			wantTpl, ok := removeSlots[av.Slot]
			if !ok {
				kept = append(kept, av)
				continue
			}
			if av.Template != wantTpl {
				return b, nil, nil, fmt.Errorf("stale avatar identity at slot %d", av.Slot)
			}
			if av.Template == catalog.SpacetimeFinalAura {
				return b, nil, nil, fmt.Errorf("Spacetime commemorative aura cannot be disassembled")
			}
			if av.ItemLock == 1 || av.ItemLock == 2 {
				return b, nil, nil, fmt.Errorf("safety-locked avatar at slot %d cannot be disassembled", av.Slot)
			}
			matched++
		}
		if matched != len(req.Items) {
			return b, nil, nil, fmt.Errorf("disjoint avatar slot missing")
		}
		next.Avatars = kept
		next.PruneMissingCloneAppearances()
	}

	yields := map[uint32]uint32{}
	for _, it := range req.Items {
		addDisjointYield(yields, c, lookup, req.Space, it)
	}

	rewards := make([]protocol.DisjointReward, 0, len(yields))
	for _, matID := range disjointRewardOrder {
		if delta := yields[matID]; delta > 0 {
			fixedSlot, ok := AccountCubeSoulSlot(matID)
			if !ok {
				continue
			}
			rewards = append(rewards, protocol.DisjointReward{
				Slot:     fixedSlot,
				Template: matID,
				Count:    delta,
			})
		}
	}
	return next, rewards, yields, nil
}

// Disjoint persists an equipment/avatar disassembly transaction and credits the
// resulting cube fragments and souls into account materials atomically.
func (s *WearService) Disjoint(ctx context.Context, role storage.Character, key string, req protocol.DisjointRequest) (storage.Character, []protocol.DisjointReward, map[uint32]uint32, bool, error) {
	if s == nil || s.Store == nil {
		return role, nil, nil, false, fmt.Errorf("disjoint storage unavailable")
	}
	if s.BagRules.Source != role.ConfigVersion {
		return role, nil, nil, false, fmt.Errorf("disjoint bag rules source mismatch")
	}
	var rewards []protocol.DisjointReward
	saved, totals, applied, err := s.Store.CommitCharacterEventWithMaterials(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "equipment-disjoint-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, map[uint32]uint32, error) {
		b, e := ReadBag(current.State)
		if e != nil {
			return nil, nil, nil, e
		}
		updated, got, deltas, e := DisjointBagWithMeta(b, s.Catalog, s.DisjointMeta, req)
		if e != nil {
			return nil, nil, nil, e
		}
		state, e := SaveBag(current.State, updated)
		if e != nil {
			return nil, nil, nil, e
		}
		rewards = got
		receipt, e := json.Marshal(map[string]any{
			"space":           req.Space,
			"disassembler_id": req.DisassemblerID,
			"items":           req.Items,
			"rewards":         got,
		})
		return state, receipt, deltas, e
	})
	saved.WireID = role.WireID
	return saved, rewards, totals, applied, err
}

// MigrateBagCubes atomically moves any Cube Fragments or Souls left in a
// character's ordinary Material bag into account-shared storage (slots 363..374).
func MigrateBagCubes(ctx context.Context, store *storage.Store, role storage.Character) (storage.Character, map[uint32]uint32, error) {
	if store == nil {
		return role, nil, fmt.Errorf("storage unavailable")
	}
	saved, totals, err := store.MigrateCharacterMaterials(ctx, role.AccountID, role.ID, func(current storage.Character) (json.RawMessage, map[uint32]uint32, error) {
		b, e := ReadBag(current.State)
		if e != nil {
			return nil, nil, e
		}
		deltas := map[uint32]uint32{}
		kept := make([]BagItem, 0, len(b.Items))
		for _, it := range b.Items {
			if IsAccountCubeOrSoul(it.Template) {
				deltas[it.Template] += it.Amount
				continue
			}
			kept = append(kept, it)
		}
		if len(deltas) == 0 {
			return current.State, nil, nil
		}
		b.Items = kept
		state, e := SaveBag(current.State, b)
		return state, deltas, e
	})
	saved.WireID = role.WireID
	return saved, totals, err
}
