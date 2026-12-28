package inventory

import (
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"time"
)

type BagRules struct {
	Model             string               `json:"model"`
	Source            string               `json:"source"`
	Slots             map[string][2]uint16 `json:"slots"`
	SlotAliases       map[string]string    `json:"slot_aliases,omitempty"`
	MissingStackLimit uint32               `json:"missing_stack_limit"`
	EquipmentSlots    [2]uint16            `json:"equipment_slots,omitempty"`
	// QuickSlots is the belt the client drags consumables onto, below the
	// equipment range. Live capture 20260912T004320 shows CMD19 asking to put
	// the 6003 stack from slot 65 into slot 3; every earlier build refused it
	// because list 0 modelled nothing but the equipment range, and the client
	// then showed its generic "target inventory is full" notice. Slot 0 is a
	// legal belt slot, so this range is not subject to the nonzero check the
	// type ranges use.
	QuickSlots [2]uint16 `json:"quick_slots,omitempty"`
}

// DefaultMaterialStackLimit is the US100 stack limit for [material] and
// [material expert job] items that omit an explicit [stack limit] tag in PVF
// (such as Abyss Fragment 10307438 and 50052385). The US100 client UI renders
// uint32 stack counts across 3 digit-width tiers (<10k, 10k..99999, 100k+ at
// 0x143255b72..0x143255cda).
const DefaultMaterialStackLimit uint32 = 999999

func IsMaterialCategory(cat string) bool {
	return cat == "[material]" || cat == "[material expert job]"
}

// DefaultStackLimitForCategory returns the fallback stack limit when an item
// has no explicit PVF [stack limit] (StackLimit == 0).
func (r BagRules) DefaultStackLimitForCategory(cat string) uint32 {
	if IsMaterialCategory(cat) {
		if r.MissingStackLimit > DefaultMaterialStackLimit {
			return r.MissingStackLimit
		}
		return DefaultMaterialStackLimit
	}
	return r.MissingStackLimit
}

// IsMaterialSlot reports whether slot falls inside the [material] or
// [material expert job] tab ranges configured in rules.
func (r BagRules) IsMaterialSlot(slot uint16) bool {
	for _, cat := range []string{"[material]", "[material expert job]"} {
		if rng, ok := r.Slots[cat]; ok && rng[0] != 0 && slot >= rng[0] && slot <= rng[1] {
			return true
		}
	}
	return false
}

// ConsolidateMaterialStacks merges duplicate same-template stacks inside the
// [material] and [material expert job] tabs up to each template's effective
// stack limit, preserving the primary slot and any sort/safety locks.
func (b *Bag) ConsolidateMaterialStacks(r BagRules, c catalog.LootCatalog) bool {
	if b == nil || len(b.Items) < 2 {
		return false
	}
	changed := false
	for _, cat := range []string{"[material]", "[material expert job]"} {
		rng, ok := r.Slots[cat]
		if !ok || rng[0] == 0 || rng[1] < rng[0] {
			continue
		}
		var indices []int
		for i, it := range b.Items {
			if it.Slot >= rng[0] && it.Slot <= rng[1] && it.Amount > 0 {
				indices = append(indices, i)
			}
		}
		if len(indices) < 2 {
			continue
		}
		// Order by slot ascending, preferring sort-locked stacks as primary
		// anchors when a locked and unlocked stack share a template.
		sort.Slice(indices, func(a, cIdx int) bool {
			ia, ib := b.Items[indices[a]], b.Items[indices[cIdx]]
			if ia.SortLocked != ib.SortLocked {
				return ia.SortLocked
			}
			return ia.Slot < ib.Slot
		})
		for pos := 0; pos < len(indices); pos++ {
			dstIdx := indices[pos]
			if b.Items[dstIdx].Amount == 0 {
				continue
			}
			tpl := b.Items[dstIdx].Template
			_, metaLimit, _ := ResolveStackableCategory(r, &c, tpl)
			limit := EffectiveStackLimit(r, cat, metaLimit)
			for next := pos + 1; next < len(indices); next++ {
				srcIdx := indices[next]
				if b.Items[srcIdx].Amount == 0 || b.Items[srcIdx].Template != tpl || b.Items[srcIdx].Upgrade != b.Items[dstIdx].Upgrade {
					continue
				}
				if b.Items[dstIdx].Amount >= limit {
					break
				}
				space := limit - b.Items[dstIdx].Amount
				take := b.Items[srcIdx].Amount
				if take > space {
					take = space
				}
				b.Items[dstIdx].Amount += take
				b.Items[dstIdx].SortLocked = b.Items[dstIdx].SortLocked || b.Items[srcIdx].SortLocked
				if b.Items[dstIdx].ItemLock == 0 && b.Items[srcIdx].ItemLock != 0 {
					b.Items[dstIdx].ItemLock = b.Items[srcIdx].ItemLock
					b.Items[dstIdx].UnlockAt = b.Items[srcIdx].UnlockAt
				}
				b.Items[srcIdx].Amount -= take
				changed = true
			}
		}
	}
	if !changed {
		return false
	}
	kept := b.Items[:0]
	for _, it := range b.Items {
		if it.Amount > 0 {
			kept = append(kept, it)
		}
	}
	b.Items = kept
	return true
}

// ConsolidateTabStacks merges duplicate same-template, same-upgrade stacks
// within every Space 0 tab ([throw], [material], [material expert job],
// [quest], [avatar emblem]) up to each template's authoritative stack limit,
// preserving primary slots and sort/safety locks. Quickslot belt slots (3..8)
// are never touched.
func (b *Bag) ConsolidateTabStacks(r BagRules, c catalog.LootCatalog) bool {
	if b == nil || len(b.Items) < 2 {
		return false
	}
	tabs := []string{"[throw]", "[material]", "[material expert job]", "[quest]", EmblemBagCategory}
	changed := false
	for _, cat := range tabs {
		rng, ok := r.Slots[cat]
		if !ok || rng[0] == 0 || rng[1] < rng[0] {
			continue
		}
		var indices []int
		for i, it := range b.Items {
			if it.Slot >= rng[0] && it.Slot <= rng[1] && it.Amount > 0 {
				indices = append(indices, i)
			}
		}
		if len(indices) < 2 {
			continue
		}
		sort.Slice(indices, func(a, cIdx int) bool {
			ia, ib := b.Items[indices[a]], b.Items[indices[cIdx]]
			if ia.SortLocked != ib.SortLocked {
				return ia.SortLocked
			}
			return ia.Slot < ib.Slot
		})
		for pos := 0; pos < len(indices); pos++ {
			dstIdx := indices[pos]
			if b.Items[dstIdx].Amount == 0 {
				continue
			}
			tpl := b.Items[dstIdx].Template
			_, metaLimit, _ := ResolveStackableCategory(r, &c, tpl)
			limit := EffectiveStackLimit(r, cat, metaLimit)
			for next := pos + 1; next < len(indices); next++ {
				srcIdx := indices[next]
				if b.Items[srcIdx].Amount == 0 || b.Items[srcIdx].Template != tpl || b.Items[srcIdx].Upgrade != b.Items[dstIdx].Upgrade {
					continue
				}
				if b.Items[dstIdx].Amount >= limit {
					break
				}
				space := limit - b.Items[dstIdx].Amount
				take := b.Items[srcIdx].Amount
				if take > space {
					take = space
				}
				b.Items[dstIdx].Amount += take
				b.Items[dstIdx].SortLocked = b.Items[dstIdx].SortLocked || b.Items[srcIdx].SortLocked
				if b.Items[dstIdx].ItemLock == 0 && b.Items[srcIdx].ItemLock != 0 {
					b.Items[dstIdx].ItemLock = b.Items[srcIdx].ItemLock
					b.Items[dstIdx].UnlockAt = b.Items[srcIdx].UnlockAt
				}
				b.Items[srcIdx].Amount -= take
				changed = true
			}
		}
	}
	if !changed {
		return false
	}
	kept := b.Items[:0]
	for _, it := range b.Items {
		if it.Amount > 0 {
			kept = append(kept, it)
		}
	}
	b.Items = kept
	return true
}

// RelocateMisplacedStackables moves or merges any Space 0 stackable sitting
// outside its authoritative PVF tab (including non-consumables erroneously
// parked on the quickslot belt) into its true tab range, preserving Upgrade
// separation and sort/safety locks. Items whose target tab is full remain
// untouched with zero data loss.
func (b *Bag) RelocateMisplacedStackables(r BagRules, c catalog.LootCatalog) bool {
	if b == nil || len(b.Items) == 0 {
		return false
	}
	type moveJob struct {
		idx       int
		targetCat string
		targetRng [2]uint16
		limit     uint32
	}
	var jobs []moveJob
	for i, it := range b.Items {
		if it.Amount == 0 || it.Slot == GoldSlot || it.Slot == LifeTokenSlot || it.Slot == MedalSlot {
			continue
		}
		cat, explicitLim, known := ResolveStackableCategory(r, &c, it.Template)
		if !known {
			continue
		}
		rng, ok := r.Slots[cat]
		if !ok || rng[0] == 0 || rng[1] < rng[0] {
			continue
		}
		if it.Slot >= rng[0] && it.Slot <= rng[1] {
			continue
		}
		if r.Quick(it.Slot) && cat == "[throw]" {
			continue
		}
		jobs = append(jobs, moveJob{
			idx:       i,
			targetCat: cat,
			targetRng: rng,
			limit:     EffectiveStackLimit(r, cat, explicitLim),
		})
	}
	if len(jobs) == 0 {
		return false
	}
	sort.Slice(jobs, func(a, bIdx int) bool {
		return b.Items[jobs[a].idx].Slot < b.Items[jobs[bIdx].idx].Slot
	})
	occupied := make(map[uint16]bool, len(b.Equipment)+len(b.Items))
	for _, eq := range b.Equipment {
		occupied[eq.Slot] = true
	}
	for _, it := range b.Items {
		if it.Amount > 0 {
			occupied[it.Slot] = true
		}
	}
	changed := false
	for _, job := range jobs {
		srcIdx := job.idx
		if b.Items[srcIdx].Amount == 0 {
			continue
		}
		tpl := b.Items[srcIdx].Template
		upg := b.Items[srcIdx].Upgrade
		limit := job.limit
		rng := job.targetRng

		var dstIndices []int
		for i, it := range b.Items {
			if it.Amount > 0 && it.Template == tpl && it.Upgrade == upg && it.Slot >= rng[0] && it.Slot <= rng[1] {
				dstIndices = append(dstIndices, i)
			}
		}
		sort.Slice(dstIndices, func(a, cIdx int) bool {
			return b.Items[dstIndices[a]].Slot < b.Items[dstIndices[cIdx]].Slot
		})
		for _, dstIdx := range dstIndices {
			if b.Items[srcIdx].Amount == 0 {
				break
			}
			if b.Items[dstIdx].Amount >= limit {
				continue
			}
			space := limit - b.Items[dstIdx].Amount
			take := b.Items[srcIdx].Amount
			if take > space {
				take = space
			}
			b.Items[dstIdx].Amount += take
			b.Items[dstIdx].SortLocked = b.Items[dstIdx].SortLocked || b.Items[srcIdx].SortLocked
			if b.Items[dstIdx].ItemLock == 0 && b.Items[srcIdx].ItemLock != 0 {
				b.Items[dstIdx].ItemLock = b.Items[srcIdx].ItemLock
				b.Items[dstIdx].UnlockAt = b.Items[srcIdx].UnlockAt
			}
			b.Items[srcIdx].Amount -= take
			changed = true
		}
		if b.Items[srcIdx].Amount == 0 {
			delete(occupied, b.Items[srcIdx].Slot)
			continue
		}
		for n := uint32(rng[0]); n <= uint32(rng[1]); n++ {
			slot := uint16(n)
			if !occupied[slot] {
				delete(occupied, b.Items[srcIdx].Slot)
				b.Items[srcIdx].Slot = slot
				occupied[slot] = true
				changed = true
				break
			}
		}
	}
	if !changed {
		return false
	}
	kept := b.Items[:0]
	for _, it := range b.Items {
		if it.Amount > 0 {
			kept = append(kept, it)
		}
	}
	b.Items = kept
	return true
}

// RelocateMisplacedExpertPotions moves or merges any misplaced Space 0
// stackables (including [expert town potion] previously stored inside
// [material expert job] slots 233..288) into their authoritative tabs.
func (b *Bag) RelocateMisplacedExpertPotions(r BagRules, c catalog.LootCatalog) bool {
	return b.RelocateMisplacedStackables(r, c)
}

// Quick reports whether a slot is part of the quick-use belt.
func (r BagRules) Quick(slot uint16) bool {
	return r.QuickSlots != [2]uint16{} && slot >= r.QuickSlots[0] && slot <= r.QuickSlots[1]
}

func LoadBagRules(p string) (BagRules, error) {
	var r BagRules
	b, e := os.ReadFile(p)
	if e != nil {
		return r, e
	}
	if e = json.Unmarshal(b, &r); e != nil {
		return r, e
	}
	if (r.Model != "us100-bag-v1" && r.Model != "reference90-bag-v1") || len(r.Source) != 64 || r.MissingStackLimit == 0 {
		return r, fmt.Errorf("invalid bag policy")
	}
	seen := map[uint16]bool{}
	if r.QuickSlots != [2]uint16{} {
		v := r.QuickSlots
		if v[0] > v[1] || v[1] > 65534 {
			return r, fmt.Errorf("invalid quick slot range")
		}
		if r.EquipmentSlots != [2]uint16{} && v[1] >= r.EquipmentSlots[0] {
			return r, fmt.Errorf("quick slots overlap the equipment bag")
		}
		for n := uint32(v[0]); n <= uint32(v[1]); n++ {
			seen[uint16(n)] = true
		}
	}
	if r.EquipmentSlots != [2]uint16{} {
		v := r.EquipmentSlots
		if v[0] == 0 || v[0] > v[1] || v[1] > 65534 {
			return r, fmt.Errorf("invalid equipment bag range")
		}
		for n := uint32(v[0]); n <= uint32(v[1]); n++ {
			seen[uint16(n)] = true
		}
	}
	for _, v := range r.Slots {
		if v[0] == 0 || v[0] > v[1] || v[1] > 65534 {
			return r, fmt.Errorf("invalid bag slot range")
		}
		for n := uint32(v[0]); n <= uint32(v[1]); n++ {
			if seen[uint16(n)] {
				return r, fmt.Errorf("overlapping bag ranges")
			}
			seen[uint16(n)] = true
		}
	}
	for alias, target := range r.SlotAliases {
		if _, found := r.Slots[alias]; found || r.Slots[target][0] == 0 {
			return r, fmt.Errorf("invalid bag category alias %s", alias)
		}
	}
	return r, nil
}

const (
	AvatarBagBaseCapacity uint16 = 120 // Native client base capacity (0x78 at DFO_unpacked.exe 0x14398b0b4)
	AvatarBagCapacity     uint16 = 280 // Default server avatar capacity (120 + 160)
	MaxAvatarBagCapacity  uint16 = 560 // Maximum expanded avatar capacity (120 + 440)
)

// Talisman & Rune Inventory (space 0x2b) slot layout verified from DFO_unpacked.exe:
//
//	0..79    (0x00..0x4f): 80 Talisman bag slots (0x1416c0c90(0)=0, 0x141406ca0()=0x50)
//	80..319  (0x50..0x13f): 240 Rune bag slots (0x1416c0c90(1)=0x50, 0x1414062d0()=0xf0)
//	320..328 (0x140..0x148): 9 equipped Rune slots (3 per worn talisman 33..35, 0x1414061c0)
const (
	TalismanBagCapacity uint16 = 329 // 0x149
	TalismanSlotCount   uint16 = 80  // 0x50: slots 0..79
	RuneSlotStart       uint16 = 80  // 0x50: slots 80..319
	RuneSlotEnd         uint16 = 319 // 0x13f
	EquippedRuneStart   uint16 = 320 // 0x140: slots 320..328
	EquippedRuneEnd     uint16 = 328 // 0x148
	WornTalismanSlotMin uint16 = 33  // 0x21
	WornTalismanSlotMax uint16 = 35  // 0x23
)

// DefaultTalismanRuneSockets provides 3 valid distinct rune socket color IDs
// (2=Terracotta/Purple, 3=Circle Mage/Blue, 4=Second Pact/Red) when a talisman
// has no persisted socket roll yet.
var DefaultTalismanRuneSockets = [3]byte{2, 3, 4}

// MaxExpandedInventorySlots is the US224 client's maximum ordinary inventory
// expansion (+2 rows = +16 slots per tab, verified at DFO_unpacked.exe
// 0x1439af840 / 0x1439b0e55: stage 1=base 0, stage 2=+8, stage 3=+16).
const MaxExpandedInventorySlots uint16 = 16

// Space 0 reserved currency slots verified from DFO_unpacked.exe
// (InventorySpace::GetItem 0x143b1eb80=slot 0 Gold, 0x143b1d710=slot 1 Life Token,
// 0x143b1eb60=slot 2 Medal; NOTI 13 0x1434fcb6d & NOTI 14 0x14351125e).
const (
	GoldSlot          uint16 = 0
	GoldTemplate      uint32 = 0
	LifeTokenSlot     uint16 = 1
	LifeTokenTemplate uint32 = 1
	MedalSlot         uint16 = 2
	MedalTemplate     uint32 = 2
)

type BagItem struct {
	Slot       uint16 `json:"slot"`
	Template   uint32
	Amount     uint32
	Upgrade    byte  `json:"upgrade,omitempty"`
	SortLocked bool  `json:"sort_locked,omitempty"`
	ItemLock   byte  `json:"item_lock,omitempty"`
	UnlockAt   int64 `json:"unlock_at,omitempty"`
}

// BagItemRow encodes a Space 0 ordinary/stackable BagItem into the 0xb1-byte
// US224 item row, preserving Monster Card / Bead upgrade level at +0x12 and
// Ctrl+Click sort lock at +0x55.
func BagItemRow(i BagItem) [protocol.CurrentItemRecordSize]byte {
	row := protocol.OrdinaryItem(i.Slot, i.Template, i.Amount)
	if i.Upgrade > 0 {
		row[protocol.EnchantUpgradeRowOffset] = i.Upgrade
	}
	if i.SortLocked {
		row[protocol.ItemSortLockOffset] = 1
	}
	return row
}

type Bag struct {
	Version             string            `json:"version"`
	Gold                uint32            `json:"gold"`
	Coins               uint32            `json:"coins,omitempty"`
	Space2A             map[uint32]uint32 `json:"space2a,omitempty"`
	ExpandedSlots       uint16            `json:"expanded_slots,omitempty"`
	ExpandedAvatarSlots uint16            `json:"expanded_avatar_slots,omitempty"`
	Items               []BagItem         `json:"items"`
	Equipment           []BagEquipment    `json:"equipment,omitempty"`
	Worn                []BagEquipment    `json:"worn,omitempty"`
	Avatars             []BagEquipment    `json:"avatars,omitempty"`
	WornAvatars         []BagEquipment    `json:"worn_avatars,omitempty"`
	Creatures           []BagEquipment    `json:"creatures,omitempty"`
	CreatureArtifacts   []BagEquipment    `json:"creature_artifacts,omitempty"`
	CreatureItems       []BagItem         `json:"creature_items,omitempty"`
	Insignias           []BagEquipment    `json:"insignias,omitempty"`
	Gems                []BagItem         `json:"gems,omitempty"`
	Talismans           []BagEquipment    `json:"talismans,omitempty"`
	Runes               []BagItem         `json:"runes,omitempty"`
}

// ExpandInventory upgrades the character's ordinary inventory expansion slots
// in 8-slot (1-row) steps up to MaxExpandedInventorySlots (16).
// target == 0 means "expand by one stage (+8 slots)"; target == 8 or 16
// enforces the matching sequential stage (1阶段 = 0->8, 2阶段 = 8->16).
func (b *Bag) ExpandInventory(target uint16) (uint16, error) {
	if b.ExpandedSlots >= MaxExpandedInventorySlots {
		return b.ExpandedSlots, fmt.Errorf("inventory is already at maximum capacity")
	}
	next := b.ExpandedSlots + 8
	if target != 0 {
		if target%8 != 0 || target > MaxExpandedInventorySlots {
			return b.ExpandedSlots, fmt.Errorf("invalid inventory expansion target %d", target)
		}
		if target <= b.ExpandedSlots {
			return b.ExpandedSlots, fmt.Errorf("inventory expansion stage already reached")
		}
		if target != next {
			return b.ExpandedSlots, fmt.Errorf("previous inventory expansion stage required")
		}
		next = target
	}
	b.ExpandedSlots = next
	return b.ExpandedSlots, nil
}

// AvatarCapacity returns the character's effective Avatar Inventory (space 1)
// slot capacity, starting at AvatarBagCapacity (280) and growing by
// ExpandedAvatarSlots up to MaxAvatarBagCapacity (560).
func (b Bag) AvatarCapacity() uint16 {
	capSlots := AvatarBagCapacity + b.ExpandedAvatarSlots
	if capSlots > MaxAvatarBagCapacity {
		return MaxAvatarBagCapacity
	}
	return capSlots
}

// AvatarNotiExpandedSlots returns the expanded-slot count above the client's
// 120-slot base for NOTI 66 subType 15 (0x14398b0b4: capacity = 120 + arg).
func (b Bag) AvatarNotiExpandedSlots() uint16 {
	capSlots := b.AvatarCapacity()
	if capSlots <= AvatarBagBaseCapacity {
		return 0
	}
	return capSlots - AvatarBagBaseCapacity
}

// ExpandAvatarInventory expands the character's Avatar Inventory (space 1) by
// step slots (default 8 = 1 full row matching DFO_unpacked.exe 0x14398b0b7)
// up to MaxAvatarBagCapacity, returning the NOTI 66 subType 15 value.
func (b *Bag) ExpandAvatarInventory(step uint16) (uint16, error) {
	if step == 0 {
		step = 8
	}
	maxExtra := MaxAvatarBagCapacity - AvatarBagCapacity
	if b.ExpandedAvatarSlots >= maxExtra {
		return b.AvatarNotiExpandedSlots(), fmt.Errorf("avatar inventory is already at maximum capacity")
	}
	next := b.ExpandedAvatarSlots + step
	if next > maxExtra {
		next = maxExtra
	}
	b.ExpandedAvatarSlots = next
	return b.AvatarNotiExpandedSlots(), nil
}

func ReadBag(state json.RawMessage) (Bag, error) {
	var fields map[string]json.RawMessage
	var b Bag
	if e := json.Unmarshal(state, &fields); e != nil {
		return b, e
	}
	if fields == nil {
		return b, fmt.Errorf("character state is not an object")
	}
	if p, ok := fields["inventory"]; ok {
		if e := json.Unmarshal(p, &b); e != nil {
			return b, e
		}
		if b.Version != "ordinary-bag-v1" {
			return b, fmt.Errorf("unsupported saved inventory")
		}
	} else {
		b.Version = "ordinary-bag-v1"
	}
	if b.ExpandedSlots > MaxExpandedInventorySlots || b.ExpandedSlots%8 != 0 {
		return b, fmt.Errorf("invalid saved inventory expansion %d", b.ExpandedSlots)
	}
	if b.ExpandedAvatarSlots > MaxAvatarBagCapacity-AvatarBagCapacity {
		return b, fmt.Errorf("invalid saved avatar inventory expansion %d", b.ExpandedAvatarSlots)
	}
	now := time.Now().Unix()
	b.Equipment = activeLoans(b.Equipment, now)
	b.Worn = activeLoans(b.Worn, now)
	seen := map[uint16]bool{}
	for _, i := range b.Items {
		if i.Slot == 0 || i.Template == 0 || i.Amount == 0 || seen[i.Slot] {
			return b, fmt.Errorf("invalid saved inventory row")
		}
		seen[i.Slot] = true
	}
	for _, i := range b.Equipment {
		if i.Slot == 0 || i.Template == 0 || seen[i.Slot] {
			return b, fmt.Errorf("invalid saved equipment")
		}
		seen[i.Slot] = true
	}
	seen = map[uint16]bool{}
	for idx := range b.Worn {
		i := b.Worn[idx]
		validOrdinary := i.Slot >= 12 && i.Slot <= 25
		validCreature := i.Slot == WornCreatureSlot || i.Slot == WornCreatureSkinSlot || (i.Slot >= WornArtifactSlotMin && i.Slot <= WornArtifactSlotMax)
		validInsignia := i.Slot == WornInsigniaSlot
		validTalisman := i.Slot >= WornTalismanSlotMin && i.Slot <= WornTalismanSlotMax
		if (!validOrdinary && !validCreature && !validInsignia && !validTalisman) || i.Template == 0 || seen[i.Slot] {
			return b, fmt.Errorf("invalid saved worn equipment")
		}
		if validTalisman && b.Worn[idx].RuneSockets == [3]byte{} {
			b.Worn[idx].RuneSockets = DefaultTalismanRuneSockets
		}
		if i.Slot == WornCreatureSlot || i.Slot == WornCreatureSkinSlot {
			if hatched := CreatureEggOutput(b.Worn[idx].Template); hatched != 0 {
				b.Worn[idx].Template = hatched
			}
		}
		seen[i.Slot] = true
	}
	seenAvatar := map[uint16]bool{}
	avatarCap := b.AvatarCapacity()
	for idx, i := range b.Avatars {
		if i.Slot >= avatarCap || i.Template == 0 || seenAvatar[i.Slot] {
			return b, fmt.Errorf("invalid saved avatar item")
		}
		if i.CloneTemplate != 0 {
			b.Avatars[idx].CloneTemplate = 0
		}
		seenAvatar[i.Slot] = true
	}
	seen = map[uint16]bool{}
	for idx, i := range b.WornAvatars {
		if i.Slot > 11 || i.Template == 0 || seen[i.Slot] {
			return b, fmt.Errorf("invalid saved worn avatar")
		}
		if i.CloneTemplate != 0 && (!IsCloneAvatarTemplate(i.Template) || IsCloneAvatarTemplate(i.CloneTemplate)) {
			b.WornAvatars[idx].CloneTemplate = 0
		}
		seen[i.Slot] = true
	}
	seenCreature := map[uint16]bool{}
	for _, i := range b.Creatures {
		if i.Slot > CreatureSlotEnd || i.Template == 0 || seenCreature[i.Slot] {
			return b, fmt.Errorf("invalid saved creature item")
		}
		seenCreature[i.Slot] = true
	}
	for _, i := range b.CreatureArtifacts {
		if i.Slot < ArtifactSlotStart || i.Slot > ArtifactSlotEnd || i.Template == 0 || seenCreature[i.Slot] {
			return b, fmt.Errorf("invalid saved creature artifact item")
		}
		seenCreature[i.Slot] = true
	}
	for _, i := range b.CreatureItems {
		if i.Slot < CreatureItemSlotStart || i.Slot > CreatureItemSlotEnd || i.Template == 0 || i.Amount == 0 || seenCreature[i.Slot] {
			return b, fmt.Errorf("invalid saved creature consumable item")
		}
		seenCreature[i.Slot] = true
	}
	seenInsignia := map[uint16]bool{}
	for _, i := range b.Insignias {
		if i.Slot > InsigniaSlotEnd || i.Template == 0 || seenInsignia[i.Slot] {
			return b, fmt.Errorf("invalid saved insignia item")
		}
		seenInsignia[i.Slot] = true
	}
	for _, i := range b.Gems {
		if i.Slot < GemSlotStart || i.Slot > GemSlotEnd || i.Template == 0 || i.Amount == 0 || seenInsignia[i.Slot] {
			return b, fmt.Errorf("invalid saved flag gem item")
		}
		seenInsignia[i.Slot] = true
	}
	seen = map[uint16]bool{}
	for idx := range b.Talismans {
		i := b.Talismans[idx]
		if i.Slot >= TalismanSlotCount || i.Template == 0 || seen[i.Slot] {
			return b, fmt.Errorf("invalid saved talisman item")
		}
		if b.Talismans[idx].RuneSockets == [3]byte{} {
			b.Talismans[idx].RuneSockets = DefaultTalismanRuneSockets
		}
		seen[i.Slot] = true
	}
	for _, i := range b.Runes {
		if i.Slot < RuneSlotStart || i.Slot >= TalismanBagCapacity || i.Template == 0 || i.Amount == 0 || seen[i.Slot] {
			return b, fmt.Errorf("invalid saved rune item")
		}
		seen[i.Slot] = true
	}
	// Auto-migrate any specialized equipment (Avatars/Auras, Talismans, Creatures,
	// Creature Artifacts, Insignias) previously placed in the ordinary Equipment
	// tab (space 0) into their native spaces (1, 0x2b, 7, 0x25).
	if len(b.Equipment) > 0 {
		var keptEquip []BagEquipment
		var migAv, migTal, migCre, migArt, migIns []BagEquipment
		for _, eq := range b.Equipment {
			switch {
			case IsAvatarTemplate(eq.Template):
				migAv = append(migAv, eq)
			case IsTalismanTemplate(eq.Template):
				migTal = append(migTal, eq)
			case IsCreatureTemplate(eq.Template):
				migCre = append(migCre, eq)
			case IsCreatureArtifactTemplate(eq.Template):
				migArt = append(migArt, eq)
			case IsInsigniaTemplate(eq.Template):
				migIns = append(migIns, eq)
			default:
				keptEquip = append(keptEquip, eq)
			}
		}
		placeEquip := func(src []BagEquipment, dst *[]BagEquipment, occ map[uint16]bool, start, end uint16, talisman bool) {
			if len(src) == 0 {
				return
			}
			sort.Slice(src, func(i, j int) bool { return src[i].Slot < src[j].Slot })
			for _, eq := range src {
				placed := false
				for slot := start; slot <= end; slot++ {
					if !occ[slot] {
						occ[slot] = true
						eq.Slot = slot
						eq.Durability = 0
						if talisman && eq.RuneSockets == [3]byte{} {
							eq.RuneSockets = DefaultTalismanRuneSockets
						}
						*dst = append(*dst, eq)
						placed = true
						break
					}
				}
				if !placed {
					keptEquip = append(keptEquip, eq)
				}
			}
		}
		placeEquip(migAv, &b.Avatars, seenAvatar, 0, avatarCap-1, false)
		placeEquip(migTal, &b.Talismans, seen, 0, TalismanSlotCount-1, true)
		placeEquip(migCre, &b.Creatures, seenCreature, CreatureSlotStart, CreatureSlotEnd, false)
		placeEquip(migArt, &b.CreatureArtifacts, seenCreature, ArtifactSlotStart, ArtifactSlotEnd, false)
		placeEquip(migIns, &b.Insignias, seenInsignia, InsigniaSlotStart, InsigniaSlotEnd, false)
		b.Equipment = keptEquip
	}
	if len(b.Space2A) > 0 {
		cleaned := make(map[uint32]uint32, len(b.Space2A))
		for k, v := range b.Space2A {
			if k != 0 && v > 0 {
				cleaned[k] = v
			}
		}
		if len(cleaned) == 0 {
			b.Space2A = nil
		} else {
			b.Space2A = cleaned
		}
	}
	// Auto-migrate any specialized items previously placed in Space 0 stackable tabs
	// (Avatars/Auras, Talismans, Creatures/Eggs, Artifacts, Creature Consumables,
	// Insignias, Flag Gems, Runes, misaligned Emblems, and ordinary equipment/titles
	// from older booster catalogs) into their native spaces/tabs.
	if len(b.Items) > 0 {
		var keptItems []BagItem
		var migAv, migTal, migCre, migArt, migIns, migOrdEq []BagItem
		var migCreStk, migGems, migRunes, migratedEmblems, migMileage []BagItem
		occupiedSpace0 := make(map[uint16]bool, len(b.Items)+len(b.Equipment))
		for _, eq := range b.Equipment {
			occupiedSpace0[eq.Slot] = true
		}
		for _, it := range b.Items {
			switch {
			case it.Template == LifeTokenTemplate:
				if sum := uint64(b.Coins) + uint64(it.Amount); sum > math.MaxUint32 {
					b.Coins = math.MaxUint32
				} else {
					b.Coins = uint32(sum)
				}
			case IsAradAdventureSpace2ATemplate(it.Template):
				b.addSpace2ASaturating(it.Template, it.Amount)
			case IsAvatarTemplate(it.Template):
				migAv = append(migAv, it)
			case IsTalismanTemplate(it.Template):
				migTal = append(migTal, it)
			case IsCreatureTemplate(it.Template):
				migCre = append(migCre, it)
			case IsCreatureArtifactTemplate(it.Template):
				migArt = append(migArt, it)
			case IsCreatureStackableTemplate(it.Template):
				migCreStk = append(migCreStk, it)
			case IsInsigniaTemplate(it.Template):
				migIns = append(migIns, it)
			case IsFlagGemTemplate(it.Template):
				migGems = append(migGems, it)
			case IsRuneTemplate(it.Template):
				migRunes = append(migRunes, it)
			case IsEmblemTemplate(it.Template) && (it.Slot < EmblemSlotStart || it.Slot > EmblemSlotEnd):
				migratedEmblems = append(migratedEmblems, it)
			case IsKnownOrdinaryEquipment(it.Template):
				migOrdEq = append(migOrdEq, it)
			default:
				if inner, mult, ok := UnwrapMileageShopWrapper(it.Template); ok {
					count := uint64(it.Amount)
					if count == 0 {
						count = 1
					}
					amt64 := count * uint64(mult)
					if amt64 > math.MaxUint32 {
						amt64 = math.MaxUint32
					}
					it.Template = inner
					it.Amount = uint32(amt64)
					migMileage = append(migMileage, it)
					continue
				}
				keptItems = append(keptItems, it)
				occupiedSpace0[it.Slot] = true
			}
		}
		if len(migMileage) > 0 {
			sort.Slice(migMileage, func(i, j int) bool { return migMileage[i].Slot < migMileage[j].Slot })
			for _, it := range migMileage {
				merged := false
				for ki := range keptItems {
					cur := &keptItems[ki]
					if cur.Template == it.Template && cur.Slot >= 65 && cur.Slot <= 120 && uint64(cur.Amount)+uint64(it.Amount) <= 1000 {
						cur.Amount += it.Amount
						merged = true
						break
					}
				}
				if merged {
					continue
				}
				if it.Slot < 65 || it.Slot > 120 || occupiedSpace0[it.Slot] {
					for slot := uint16(65); slot <= 120; slot++ {
						if !occupiedSpace0[slot] {
							it.Slot = slot
							break
						}
					}
				}
				keptItems = append(keptItems, it)
				occupiedSpace0[it.Slot] = true
			}
		}
		placeItemAsEquip := func(src []BagItem, dst *[]BagEquipment, occ map[uint16]bool, start, end uint16) {
			if len(src) == 0 {
				return
			}
			sort.Slice(src, func(i, j int) bool { return src[i].Slot < src[j].Slot })
			for _, it := range src {
				count := it.Amount
				if count == 0 {
					count = 1
				}
				rem := uint32(0)
				for c := uint32(0); c < count; c++ {
					placed := false
					for slot := start; slot <= end; slot++ {
						if !occ[slot] {
							occ[slot] = true
							*dst = append(*dst, BagEquipment{
								Slot:       slot,
								Template:   it.Template,
								SortLocked: it.SortLocked,
								ItemLock:   it.ItemLock,
								UnlockAt:   it.UnlockAt,
							})
							placed = true
							break
						}
					}
					if !placed {
						rem++
					}
				}
				if rem > 0 {
					it.Amount = rem
					keptItems = append(keptItems, it)
				}
			}
		}
		placeItemStack := func(src []BagItem, dst *[]BagItem, occ map[uint16]bool, start, end uint16, stackable bool) {
			if len(src) == 0 {
				return
			}
			sort.Slice(src, func(i, j int) bool { return src[i].Slot < src[j].Slot })
			for _, it := range src {
				if stackable {
					placed := false
					for i := range *dst {
						cur := &(*dst)[i]
						if cur.Template == it.Template && cur.Slot >= start && cur.Slot <= end && uint64(cur.Amount)+uint64(it.Amount) <= 1000 {
							cur.Amount += it.Amount
							placed = true
							break
						}
					}
					if !placed {
						for slot := start; slot <= end; slot++ {
							if !occ[slot] {
								occ[slot] = true
								it.Slot = slot
								*dst = append(*dst, it)
								placed = true
								break
							}
						}
					}
					if !placed {
						keptItems = append(keptItems, it)
					}
					continue
				}
				// Non-stackable (one per slot, e.g., Runes)
				rem := uint32(0)
				for c := uint32(0); c < it.Amount; c++ {
					placed := false
					for slot := start; slot <= end; slot++ {
						if !occ[slot] {
							occ[slot] = true
							*dst = append(*dst, BagItem{Slot: slot, Template: it.Template, Amount: 1})
							placed = true
							break
						}
					}
					if !placed {
						rem++
					}
				}
				if rem > 0 {
					it.Amount = rem
					keptItems = append(keptItems, it)
				}
			}
		}
		placeItemAsEquip(migAv, &b.Avatars, seenAvatar, 0, avatarCap-1)
		if len(migTal) > 0 {
			before := len(b.Talismans)
			placeItemAsEquip(migTal, &b.Talismans, seen, 0, TalismanSlotCount-1)
			for i := before; i < len(b.Talismans); i++ {
				if b.Talismans[i].RuneSockets == [3]byte{} {
					b.Talismans[i].RuneSockets = DefaultTalismanRuneSockets
				}
			}
		}
		placeItemAsEquip(migCre, &b.Creatures, seenCreature, CreatureSlotStart, CreatureSlotEnd)
		placeItemAsEquip(migArt, &b.CreatureArtifacts, seenCreature, ArtifactSlotStart, ArtifactSlotEnd)
		placeItemAsEquip(migIns, &b.Insignias, seenInsignia, InsigniaSlotStart, InsigniaSlotEnd)
		if len(migOrdEq) > 0 {
			sort.Slice(migOrdEq, func(i, j int) bool { return migOrdEq[i].Slot < migOrdEq[j].Slot })
			for _, it := range migOrdEq {
				count := it.Amount
				if count == 0 {
					count = 1
				}
				dur := OrdinaryEquipmentDurability(it.Template)
				rem := uint32(0)
				for c := uint32(0); c < count; c++ {
					placed := false
					for slot := uint16(9); slot <= 64; slot++ {
						if !occupiedSpace0[slot] {
							occupiedSpace0[slot] = true
							b.Equipment = append(b.Equipment, BagEquipment{
								Slot:       slot,
								Template:   it.Template,
								Durability: dur,
								SortLocked: it.SortLocked,
								ItemLock:   it.ItemLock,
								UnlockAt:   it.UnlockAt,
							})
							placed = true
							break
						}
					}
					if !placed {
						rem++
					}
				}
				if rem > 0 {
					it.Amount = rem
					keptItems = append(keptItems, it)
				}
			}
		}
		placeItemStack(migCreStk, &b.CreatureItems, seenCreature, CreatureItemSlotStart, CreatureItemSlotEnd, true)
		placeItemStack(migGems, &b.Gems, seenInsignia, GemSlotStart, GemSlotEnd, true)
		placeItemStack(migRunes, &b.Runes, seen, RuneSlotStart, RuneSlotEnd, false)
		if len(migratedEmblems) > 0 {
			sort.Slice(migratedEmblems, func(i, j int) bool { return migratedEmblems[i].Slot < migratedEmblems[j].Slot })
			for _, em := range migratedEmblems {
				placed := false
				for i := range keptItems {
					cur := &keptItems[i]
					if cur.Template == em.Template && cur.Slot >= EmblemSlotStart && cur.Slot <= EmblemSlotEnd && uint64(cur.Amount)+uint64(em.Amount) <= 1000 {
						cur.Amount += em.Amount
						placed = true
						break
					}
				}
				if !placed {
					for slot := EmblemSlotStart; slot <= EmblemSlotEnd; slot++ {
						if !occupiedSpace0[slot] {
							occupiedSpace0[slot] = true
							em.Slot = slot
							keptItems = append(keptItems, em)
							placed = true
							break
						}
					}
				}
				if !placed {
					keptItems = append(keptItems, em)
				}
			}
		}
		b.Items = keptItems
	}
	b.ensureAvatarSockets()
	b.migrateDeadCNSocketGenerators()
	b.ensureCreatureIDs()
	return b, nil
}

// migrateDeadCNSocketGenerators converts China-only [add equipment socket]
// items (490022744 / 490708923, which are unclickable [etc] leftovers in US224
// DFO.exe) into US100's native working Skin Avatar Socket Generator (50002361,
// [waste] `[add avatar socket] 3`, stack limit 10), splitting stacks > 10 across
// free consumable slots (65..120).
func (b *Bag) migrateDeadCNSocketGenerators() {
	if len(b.Items) == 0 {
		return
	}
	var hasDead bool
	for _, it := range b.Items {
		if IsDeadCNEquipmentSocketGenerator(it.Template) {
			hasDead = true
			break
		}
	}
	if !hasDead {
		return
	}
	occupied := make(map[uint16]bool, len(b.Items)+len(b.Equipment))
	for _, eq := range b.Equipment {
		occupied[eq.Slot] = true
	}
	for _, it := range b.Items {
		occupied[it.Slot] = true
	}
	var overflow []BagItem
	for i := range b.Items {
		if !IsDeadCNEquipmentSocketGenerator(b.Items[i].Template) {
			continue
		}
		b.Items[i].Template = USSkinAvatarSocketGenerator
		if b.Items[i].Amount > USSkinAvatarSocketGeneratorStackLimit {
			rem := b.Items[i].Amount - USSkinAvatarSocketGeneratorStackLimit
			b.Items[i].Amount = USSkinAvatarSocketGeneratorStackLimit
			for rem > 0 {
				take := rem
				if take > USSkinAvatarSocketGeneratorStackLimit {
					take = USSkinAvatarSocketGeneratorStackLimit
				}
				placed := false
				for slot := uint16(65); slot <= 120; slot++ {
					if !occupied[slot] {
						occupied[slot] = true
						overflow = append(overflow, BagItem{
							Slot:     slot,
							Template: USSkinAvatarSocketGenerator,
							Amount:   take,
						})
						placed = true
						break
					}
				}
				if !placed {
					break
				}
				rem -= take
			}
		}
	}
	if len(overflow) > 0 {
		b.Items = append(b.Items, overflow...)
	}
}

// ensureAvatarSockets backfills native US100 PVF default emblem sockets on any
// bag or worn avatar that has no persisted sockets yet (preserving already
// socketed emblems and keeping Skin Avatars / normal Weapon Avatars at 0 sockets
// so CMD 206 Skin Avatar Socket Generator remains usable on them).
func (b *Bag) ensureAvatarSockets() {
	for idx := range b.Avatars {
		if b.Avatars[idx].EmblemSockets == nil || !b.Avatars[idx].EmblemSockets.HasAny() {
			b.Avatars[idx].EmblemSockets = DefaultAvatarEmblemSocketsPtr(b.Avatars[idx].Template)
		}
	}
	for idx := range b.WornAvatars {
		if b.WornAvatars[idx].EmblemSockets == nil || !b.WornAvatars[idx].EmblemSockets.HasAny() {
			b.WornAvatars[idx].EmblemSockets = DefaultAvatarEmblemSocketsPtr(b.WornAvatars[idx].Template)
		}
	}
}

func isWornCreatureLikeSlot(slot uint16) bool {
	return slot == WornCreatureSlot || slot == WornCreatureSkinSlot
}

// ensureCreatureIDs deterministically assigns unique non-zero CreatureIDs to
// every creature in Space 3 slot 26/32 and Space 7 (0..159). US100's creature
// renderer (0x14400b150) reads ItemExtra+0x00 (decoded from raw[6:10]) and looks
// it up in the NOTI 105 CreatureMap (0x1497cf930); ID 0 causes the sprite to be
// skipped completely.
func (b *Bag) ensureCreatureIDs() {
	used := map[uint32]bool{}
	var maxID uint32
	for _, w := range b.Worn {
		if isWornCreatureLikeSlot(w.Slot) && w.CreatureID != 0 {
			used[w.CreatureID] = true
			if w.CreatureID > maxID {
				maxID = w.CreatureID
			}
		}
	}
	for _, c := range b.Creatures {
		if c.CreatureID != 0 {
			used[c.CreatureID] = true
			if c.CreatureID > maxID {
				maxID = c.CreatureID
			}
		}
	}
	seen := map[uint32]bool{}
	alloc := func() uint32 {
		maxID++
		for maxID == 0 || used[maxID] || seen[maxID] {
			maxID++
		}
		used[maxID] = true
		seen[maxID] = true
		return maxID
	}
	for idx := range b.Worn {
		if !isWornCreatureLikeSlot(b.Worn[idx].Slot) {
			continue
		}
		id := b.Worn[idx].CreatureID
		if id == 0 || seen[id] {
			b.Worn[idx].CreatureID = alloc()
		} else {
			seen[id] = true
		}
	}
	order := make([]int, len(b.Creatures))
	for i := range b.Creatures {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		return b.Creatures[order[i]].Slot < b.Creatures[order[j]].Slot
	})
	for _, idx := range order {
		id := b.Creatures[idx].CreatureID
		if id == 0 || seen[id] {
			b.Creatures[idx].CreatureID = alloc()
		} else {
			seen[id] = true
		}
	}
}

func (b Bag) nextCreatureID() uint32 {
	var maxID uint32
	for _, w := range b.Worn {
		if isWornCreatureLikeSlot(w.Slot) && w.CreatureID > maxID {
			maxID = w.CreatureID
		}
	}
	for _, c := range b.Creatures {
		if c.CreatureID > maxID {
			maxID = c.CreatureID
		}
	}
	return maxID + 1
}

// CreatureInfoEntries collects NOTI 105 metadata entries for every creature
// owned by the character (both Space 3 worn slots 26/32 and Space 7 bag 0..159).
func (b Bag) CreatureInfoEntries() []protocol.CreatureInfoEntry {
	seen := map[uint32]bool{}
	var out []protocol.CreatureInfoEntry
	add := func(item BagEquipment) {
		if item.CreatureID == 0 || seen[item.CreatureID] {
			return
		}
		seen[item.CreatureID] = true
		out = append(out, creatureInfoEntry(item))
	}
	for _, w := range b.Worn {
		if isWornCreatureLikeSlot(w.Slot) {
			add(w)
		}
	}
	for _, c := range b.Creatures {
		add(c)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].InstanceID < out[j].InstanceID
	})
	return out
}
func SaveBag(state json.RawMessage, b Bag) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if e := json.Unmarshal(state, &fields); e != nil {
		return nil, e
	}
	if fields == nil {
		return nil, fmt.Errorf("character state is not an object")
	}
	v, e := json.Marshal(b)
	if e != nil {
		return nil, e
	}
	fields["inventory"] = v
	return json.Marshal(fields)
}
func (b Bag) Rows() [][protocol.CurrentItemRecordSize]byte {
	items := append([]BagItem(nil), b.Items...)
	sort.Slice(items, func(i, j int) bool { return items[i].Slot < items[j].Slot })
	rows := [][protocol.CurrentItemRecordSize]byte{
		protocol.OrdinaryItem(GoldSlot, GoldTemplate, b.Gold),
		protocol.OrdinaryItem(LifeTokenSlot, LifeTokenTemplate, b.Coins),
	}
	for _, i := range items {
		rows = append(rows, BagItemRow(i))
	}
	for _, i := range b.Equipment {
		rows = append(rows, EquipmentRow(i))
	}
	sort.Slice(rows, func(i, j int) bool {
		return uint16(rows[i][0])|uint16(rows[i][1])<<8 < uint16(rows[j][0])|uint16(rows[j][1])<<8
	})
	return rows
}

// LockedItemEntries collects active item safety locks (Alt+Left-Click) across
// ordinary (space 0), avatar (space 1), and worn (space 3) slots for NOTI 251.
func (b Bag) LockedItemEntries(now int64) []protocol.ItemLockEntry {
	if now <= 0 {
		now = time.Now().Unix()
	}
	var out []protocol.ItemLockEntry
	add := func(space byte, slot uint16, state byte, unlockAt int64) {
		if state == 0 {
			return
		}
		var rem uint32
		if state == 2 {
			if unlockAt <= now {
				return
			}
			diff := unlockAt - now
			if diff > math.MaxUint32 {
				diff = math.MaxUint32
			}
			rem = uint32(diff)
		}
		out = append(out, protocol.ItemLockEntry{
			Space:            space,
			Slot:             slot,
			State:            state,
			RemainingSeconds: rem,
		})
	}
	for _, it := range b.Items {
		add(0, it.Slot, it.ItemLock, it.UnlockAt)
	}
	for _, eq := range b.Equipment {
		add(0, eq.Slot, eq.ItemLock, eq.UnlockAt)
	}
	for _, av := range b.Avatars {
		add(1, av.Slot, av.ItemLock, av.UnlockAt)
	}
	for _, eq := range b.Worn {
		add(3, eq.Slot, eq.ItemLock, eq.UnlockAt)
	}
	for _, av := range b.WornAvatars {
		add(3, av.Slot, av.ItemLock, av.UnlockAt)
	}
	for _, cr := range b.Creatures {
		add(protocol.CreatureSpace, cr.Slot, cr.ItemLock, cr.UnlockAt)
	}
	for _, ca := range b.CreatureArtifacts {
		add(protocol.CreatureSpace, ca.Slot, ca.ItemLock, ca.UnlockAt)
	}
	for _, ci := range b.CreatureItems {
		add(protocol.CreatureSpace, ci.Slot, ci.ItemLock, ci.UnlockAt)
	}
	for _, ins := range b.Insignias {
		add(protocol.InsigniaSpace, ins.Slot, ins.ItemLock, ins.UnlockAt)
	}
	for _, gm := range b.Gems {
		add(protocol.InsigniaSpace, gm.Slot, gm.ItemLock, gm.UnlockAt)
	}
	for _, tl := range b.Talismans {
		add(protocol.TalismanSpace, tl.Slot, tl.ItemLock, tl.UnlockAt)
	}
	for _, rn := range b.Runes {
		add(protocol.TalismanSpace, rn.Slot, rn.ItemLock, rn.UnlockAt)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Space != out[j].Space {
			return out[i].Space < out[j].Space
		}
		return out[i].Slot < out[j].Slot
	})
	return out
}

// CreatureRows projects the character's Creature Inventory (space 7) sorted by slot:
// creatures/eggs in 0..159, artifacts in 160..215, creature consumables in 216..271.
func (b Bag) CreatureRows() [][protocol.CurrentItemRecordSize]byte {
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(b.Creatures)+len(b.CreatureArtifacts)+len(b.CreatureItems))
	for _, c := range b.Creatures {
		rows = append(rows, EquipmentRow(c))
	}
	for _, a := range b.CreatureArtifacts {
		rows = append(rows, EquipmentRow(a))
	}
	for _, it := range b.CreatureItems {
		row := protocol.OrdinaryItem(it.Slot, it.Template, it.Amount)
		if it.SortLocked {
			row[protocol.ItemSortLockOffset] = 1
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		return uint16(rows[i][0])|uint16(rows[i][1])<<8 < uint16(rows[j][0])|uint16(rows[j][1])<<8
	})
	return rows
}

// AddCreatures places one or more creature/egg templates into free slots in space 7 (0..159).
func (b Bag) AddCreatures(ids []uint32) (Bag, []uint16, error) {
	if len(ids) == 0 {
		return b, nil, fmt.Errorf("at least one creature template is required")
	}
	occupied := map[uint16]bool{}
	for _, c := range b.Creatures {
		occupied[c.Slot] = true
	}
	slots := make([]uint16, 0, len(ids))
	for n := CreatureSlotStart; n <= CreatureSlotEnd && len(slots) < len(ids); n++ {
		if !occupied[n] {
			slots = append(slots, n)
		}
	}
	if len(slots) < len(ids) {
		return b, nil, fmt.Errorf("creature bag is full")
	}
	b.Creatures = append([]BagEquipment(nil), b.Creatures...)
	nextID := b.nextCreatureID()
	for i, id := range ids {
		if id == 0 {
			return b, nil, fmt.Errorf("invalid creature template 0")
		}
		b.Creatures = append(b.Creatures, BagEquipment{Slot: slots[i], Template: id, CreatureID: nextID})
		nextID++
	}
	return b, slots, nil
}

// AddCreatureArtifacts places one or more creature artifact templates into free slots in space 7 (160..215).
func (b Bag) AddCreatureArtifacts(ids []uint32) (Bag, []uint16, error) {
	if len(ids) == 0 {
		return b, nil, fmt.Errorf("at least one creature artifact template is required")
	}
	occupied := map[uint16]bool{}
	for _, a := range b.CreatureArtifacts {
		occupied[a.Slot] = true
	}
	slots := make([]uint16, 0, len(ids))
	for n := ArtifactSlotStart; n <= ArtifactSlotEnd && len(slots) < len(ids); n++ {
		if !occupied[n] {
			slots = append(slots, n)
		}
	}
	if len(slots) < len(ids) {
		return b, nil, fmt.Errorf("creature artifact bag is full")
	}
	b.CreatureArtifacts = append([]BagEquipment(nil), b.CreatureArtifacts...)
	for i, id := range ids {
		if id == 0 {
			return b, nil, fmt.Errorf("invalid creature artifact template 0")
		}
		b.CreatureArtifacts = append(b.CreatureArtifacts, BagEquipment{Slot: slots[i], Template: id})
	}
	return b, slots, nil
}

// AddCreatureItems places creature consumables into space 7 (216..271), merging into existing stacks up to 1000.
func (b Bag) AddCreatureItems(id, amount uint32) (Bag, uint16, error) {
	if id == 0 || amount == 0 {
		return b, 0, fmt.Errorf("invalid creature consumable award")
	}
	limit := uint32(1000)
	if amount > limit {
		limit = amount
	}
	b.CreatureItems = append([]BagItem(nil), b.CreatureItems...)
	occupied := map[uint16]bool{}
	for i, it := range b.CreatureItems {
		occupied[it.Slot] = true
		if it.Template == id && it.Slot >= CreatureItemSlotStart && it.Slot <= CreatureItemSlotEnd && uint64(it.Amount)+uint64(amount) <= uint64(limit) {
			b.CreatureItems[i].Amount += amount
			return b, it.Slot, nil
		}
	}
	for slot := CreatureItemSlotStart; slot <= CreatureItemSlotEnd; slot++ {
		if !occupied[slot] {
			b.CreatureItems = append(b.CreatureItems, BagItem{Slot: slot, Template: id, Amount: amount})
			return b, slot, nil
		}
	}
	return b, 0, fmt.Errorf("creature consumable bag is full")
}

// InsigniaRows projects the character's Insignia & Gem Inventory (space 0x25) sorted by slot:
// insignias in 0..55, gems in 56..111.
func (b Bag) InsigniaRows() [][protocol.CurrentItemRecordSize]byte {
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(b.Insignias)+len(b.Gems))
	for _, ins := range b.Insignias {
		rows = append(rows, EquipmentRow(ins))
	}
	for _, g := range b.Gems {
		row := protocol.OrdinaryItem(g.Slot, g.Template, g.Amount)
		if g.SortLocked {
			row[protocol.ItemSortLockOffset] = 1
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		return uint16(rows[i][0])|uint16(rows[i][1])<<8 < uint16(rows[j][0])|uint16(rows[j][1])<<8
	})
	return rows
}

// AddInsignias places one or more insignia ([flag]) templates into free slots in space 0x25 (0..55).
func (b Bag) AddInsignias(ids []uint32) (Bag, []uint16, error) {
	if len(ids) == 0 {
		return b, nil, fmt.Errorf("at least one insignia template is required")
	}
	occupied := map[uint16]bool{}
	for _, ins := range b.Insignias {
		occupied[ins.Slot] = true
	}
	slots := make([]uint16, 0, len(ids))
	for n := InsigniaSlotStart; n <= InsigniaSlotEnd && len(slots) < len(ids); n++ {
		if !occupied[n] {
			slots = append(slots, n)
		}
	}
	if len(slots) < len(ids) {
		return b, nil, fmt.Errorf("insignia bag is full")
	}
	b.Insignias = append([]BagEquipment(nil), b.Insignias...)
	for i, id := range ids {
		if id == 0 {
			return b, nil, fmt.Errorf("invalid insignia template 0")
		}
		b.Insignias = append(b.Insignias, BagEquipment{Slot: slots[i], Template: id})
	}
	return b, slots, nil
}

// AddGems places one or more flag gem ([flag gem]) items into free slots in space 0x25 (56..111).
func (b Bag) AddGems(id, amount uint32) (Bag, uint16, error) {
	if id == 0 || amount == 0 {
		return b, 0, fmt.Errorf("invalid flag gem award")
	}
	limit := uint32(1000)
	if amount > limit {
		limit = amount
	}
	b.Gems = append([]BagItem(nil), b.Gems...)
	occupied := map[uint16]bool{}
	for i, g := range b.Gems {
		occupied[g.Slot] = true
		if g.Template == id && g.Slot >= GemSlotStart && g.Slot <= GemSlotEnd && uint64(g.Amount)+uint64(amount) <= uint64(limit) {
			b.Gems[i].Amount += amount
			return b, g.Slot, nil
		}
	}
	for slot := GemSlotStart; slot <= GemSlotEnd; slot++ {
		if !occupied[slot] {
			b.Gems = append(b.Gems, BagItem{Slot: slot, Template: id, Amount: amount})
			return b, slot, nil
		}
	}
	return b, 0, fmt.Errorf("flag gem bag is full")
}

// TalismanRows projects the character's Talisman & Rune Inventory (space 0x2b)
// sorted by slot: talismans in 0..79 and runes in 80..328.
func (b Bag) TalismanRows() [][protocol.CurrentItemRecordSize]byte {
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(b.Talismans)+len(b.Runes))
	for _, t := range b.Talismans {
		rows = append(rows, EquipmentRow(t))
	}
	for _, r := range b.Runes {
		row := protocol.OrdinaryItem(r.Slot, r.Template, r.Amount)
		if r.SortLocked {
			row[protocol.ItemSortLockOffset] = 1
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		return uint16(rows[i][0])|uint16(rows[i][1])<<8 < uint16(rows[j][0])|uint16(rows[j][1])<<8
	})
	return rows
}

// AddTalismans places one or more talisman templates into free slots in space
// 0x2b (slots 0..79). Refuses atomically if the talisman tab is full.
func (b Bag) AddTalismans(ids []uint32) (Bag, []uint16, error) {
	if len(ids) == 0 {
		return b, nil, fmt.Errorf("at least one talisman template is required")
	}
	occupied := map[uint16]bool{}
	for _, t := range b.Talismans {
		occupied[t.Slot] = true
	}
	slots := make([]uint16, 0, len(ids))
	for n := uint16(0); n < TalismanSlotCount && len(slots) < len(ids); n++ {
		if !occupied[n] {
			slots = append(slots, n)
		}
	}
	if len(slots) < len(ids) {
		return b, nil, fmt.Errorf("talisman bag is full")
	}
	b.Talismans = append([]BagEquipment(nil), b.Talismans...)
	for i, id := range ids {
		if id == 0 {
			return b, nil, fmt.Errorf("invalid talisman template 0")
		}
		b.Talismans = append(b.Talismans, BagEquipment{
			Slot:        slots[i],
			Template:    id,
			Durability:  0,
			RuneSockets: DefaultTalismanRuneSockets,
		})
	}
	return b, slots, nil
}

// AddRunes places count copies of a rune template into free slots in space 0x2b
// (slots 80..319). Each rune occupies one slot with Amount=1.
func (b Bag) AddRunes(id, count uint32) (Bag, []uint16, error) {
	if id == 0 || count == 0 || count > uint32(RuneSlotEnd-RuneSlotStart+1) {
		return b, nil, fmt.Errorf("invalid rune award")
	}
	occupied := map[uint16]bool{}
	for _, r := range b.Runes {
		occupied[r.Slot] = true
	}
	slots := make([]uint16, 0, count)
	for n := RuneSlotStart; n <= RuneSlotEnd && len(slots) < int(count); n++ {
		if !occupied[n] {
			slots = append(slots, n)
		}
	}
	if len(slots) < int(count) {
		return b, nil, fmt.Errorf("rune bag is full")
	}
	b.Runes = append([]BagItem(nil), b.Runes...)
	for _, slot := range slots {
		b.Runes = append(b.Runes, BagItem{Slot: slot, Template: id, Amount: 1})
	}
	return b, slots, nil
}

// AvatarRows projects the character's Avatar Inventory (space 1) sorted by slot.
func (b Bag) AvatarRows() [][protocol.CurrentItemRecordSize]byte {
	avatars := append([]BagEquipment(nil), b.Avatars...)
	sort.Slice(avatars, func(i, j int) bool { return avatars[i].Slot < avatars[j].Slot })
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(avatars))
	for _, a := range avatars {
		rows = append(rows, EquipmentRow(a))
	}
	return rows
}

// AvatarEmblemMap returns per-slot emblem sockets for avatars in Space 1.
func (b Bag) AvatarEmblemMap() map[uint16]protocol.AvatarEmblemSockets {
	var m map[uint16]protocol.AvatarEmblemSockets
	for _, a := range b.Avatars {
		if em := a.AvatarEmblems(); em.HasAny() {
			if m == nil {
				m = map[uint16]protocol.AvatarEmblemSockets{}
			}
			m[a.Slot] = em
		}
	}
	return m
}

// WornAvatarEmblemMap returns per-slot emblem sockets for worn avatars in Space 3 (slots 0..11).
func (b Bag) WornAvatarEmblemMap() map[uint16]protocol.AvatarEmblemSockets {
	var m map[uint16]protocol.AvatarEmblemSockets
	for _, a := range b.WornAvatars {
		if a.Slot <= 11 {
			if em := a.AvatarEmblems(); em.HasAny() {
				if m == nil {
					m = map[uint16]protocol.AvatarEmblemSockets{}
				}
				m[a.Slot] = em
			}
		}
	}
	return m
}

// HasAvatarTemplate reports whether the character currently holds at least one
// copy of avatar template id in their Avatar Inventory (space 1).
func (b Bag) HasAvatarTemplate(id uint32) bool {
	if id == 0 {
		return false
	}
	for _, a := range b.Avatars {
		if a.Template == id {
			return true
		}
	}
	return false
}

// EffectiveCloneTemplate returns the cloned appearance template ID for a worn
// Clone Avatar, or 0 if the item is not a Clone Avatar, has no valid cloned
// look, or the cloned source avatar is no longer present in the Avatar Bag
// (matching the native client rule: "如被复制的装扮消失，则重新登录后外观恢复透明").
func (b Bag) EffectiveCloneTemplate(item BagEquipment) uint32 {
	if item.CloneTemplate == 0 || item.CloneTemplate == 0xffffffff || item.CloneTemplate == 0xfffffffe {
		return 0
	}
	if !IsCloneAvatarTemplate(item.Template) || IsCloneAvatarTemplate(item.CloneTemplate) {
		return 0
	}
	if !b.HasAvatarTemplate(item.CloneTemplate) {
		return 0
	}
	return item.CloneTemplate
}

// PruneMissingCloneAppearances clears CloneTemplate on any worn Clone Avatar
// whose copied source avatar is no longer present in the Avatar Bag (space 1),
// preventing stale clone IDs from resurrecting if the template is re-acquired.
// Returns true if any worn Clone Avatar was modified.
func (b *Bag) PruneMissingCloneAppearances() bool {
	changed := false
	for idx := range b.WornAvatars {
		if b.WornAvatars[idx].CloneTemplate != 0 && !b.HasAvatarTemplate(b.WornAvatars[idx].CloneTemplate) {
			b.WornAvatars[idx].CloneTemplate = 0
			changed = true
		}
	}
	return changed
}

// AddAvatars places one or more avatar templates into free slots in space 1
// (slots 0..AvatarBagCapacity-1). Refuses atomically if the avatar bag is full.
func (b Bag) AddAvatars(ids []uint32) (Bag, []uint16, error) {
	if len(ids) == 0 {
		return b, nil, fmt.Errorf("at least one avatar template is required")
	}
	occupied := map[uint16]bool{}
	for _, a := range b.Avatars {
		occupied[a.Slot] = true
	}
	slots := make([]uint16, 0, len(ids))
	avatarCap := b.AvatarCapacity()
	for n := uint16(0); n < avatarCap && len(slots) < len(ids); n++ {
		if !occupied[n] {
			slots = append(slots, n)
		}
	}
	if len(slots) < len(ids) {
		return b, nil, fmt.Errorf("avatar bag is full")
	}
	b.Avatars = append([]BagEquipment(nil), b.Avatars...)
	for i, id := range ids {
		if id == 0 {
			return b, nil, fmt.Errorf("invalid avatar template 0")
		}
		b.Avatars = append(b.Avatars, BagEquipment{
			Slot:          slots[i],
			Template:      id,
			Durability:    0,
			EmblemSockets: DefaultAvatarEmblemSocketsPtr(id),
		})
	}
	return b, slots, nil
}

// Add updates the whole bag in the caller's character transaction. It does
// not silently spill, drop or partially grant a stack when the bag is full.
func (b Bag) Add(c catalog.LootCatalog, r BagRules, id, amount uint32) (Bag, uint16, error) {
	return b.AddWithUpgrade(c, r, id, amount, 0)
}

// AddWithUpgrade adds amount units of template id (with Monster Card / Bead
// upgrade level at 0xb1[+0x12]) into the bag, never merging stacks that have
// different upgrade levels.
func (b Bag) AddWithUpgrade(c catalog.LootCatalog, r BagRules, id, amount uint32, upgrade byte) (Bag, uint16, error) {
	if amount == 0 || r.Source != c.Source.Checksum {
		return b, 0, fmt.Errorf("invalid inventory award/source")
	}
	b.Items = append([]BagItem(nil), b.Items...)
	if id == GoldTemplate {
		if uint64(b.Gold)+uint64(amount) > math.MaxUint32 {
			return b, 0, fmt.Errorf("gold overflow")
		}
		b.Gold += amount
		return b, GoldSlot, nil
	}
	if id == LifeTokenTemplate {
		if uint64(b.Coins)+uint64(amount) > math.MaxUint32 {
			return b, 0, fmt.Errorf("life token overflow")
		}
		b.Coins += amount
		return b, LifeTokenSlot, nil
	}
	if slot, ok := AradAdventureSpace2ASlot(id); ok {
		cur := uint64(0)
		if b.Space2A != nil {
			cur = uint64(b.Space2A[id])
		}
		if cur+uint64(amount) > math.MaxUint32 {
			return b, 0, fmt.Errorf("account space 0x2a item overflow")
		}
		nextMap := cloneUint32Map(b.Space2A)
		nextMap[id] = uint32(cur + uint64(amount))
		b.Space2A = nextMap
		return b, slot, nil
	}
	if IsDeadCNEquipmentSocketGenerator(id) {
		id = USSkinAvatarSocketGenerator
	}
	item, ok := c.Items[id]
	if (!ok || item.Kind != "stackable") && id == USSkinAvatarSocketGenerator {
		item = catalog.LootItem{
			ID:            USSkinAvatarSocketGenerator,
			Kind:          "stackable",
			StackableType: "[waste]",
			StackLimit:    USSkinAvatarSocketGeneratorStackLimit,
		}
		ok = true
	}
	if !ok || item.Kind != "stackable" {
		if meta, isPVF := LookupStackableMeta(id); isPVF && meta.Type != "" {
			item = catalog.LootItem{
				ID:            id,
				Kind:          "stackable",
				StackableType: meta.Type,
				StackLimit:    meta.StackLimit,
			}
			ok = true
		} else if cardMeta, isCard := LookupMonsterCard(id); isCard || IsMonsterCardTemplate(id) {
			lim := cardMeta.StackLimit
			if lim == 0 {
				lim = 1000
			}
			item = catalog.LootItem{
				ID:            id,
				Kind:          "stackable",
				StackableType: "[material expert job]",
				StackLimit:    lim,
			}
			ok = true
		} else if IsEnchantBeadTemplate(id) {
			item = catalog.LootItem{
				ID:            id,
				Kind:          "stackable",
				StackableType: "[enchant waste]",
				StackLimit:    1000,
			}
			ok = true
		}
	}
	if !ok || item.Kind != "stackable" {
		return b, 0, fmt.Errorf("unsupported source item")
	}
	category := item.StackableType
	if IsEmblemTemplate(id) && r.Slots[EmblemBagCategory][0] != 0 {
		category = EmblemBagCategory
	}
	if resolved := ResolveCategoryAlias(r, category); resolved != "" {
		category = resolved
	}
	slots, ok := r.Slots[category]
	if !ok {
		return b, 0, fmt.Errorf("unmapped source stackable type")
	}
	limit := item.StackLimit
	if limit == 0 {
		if meta, isPVF := LookupStackableMeta(id); isPVF && meta.StackLimit > 0 {
			limit = meta.StackLimit
		}
	}
	if limit == 0 {
		limit = r.DefaultStackLimitForCategory(category)
	}
	if limit == 0 {
		limit = 1000
	}
	occupied := map[uint16]bool{}
	for _, i := range b.Equipment {
		occupied[i.Slot] = true
	}
	for i, row := range b.Items {
		occupied[row.Slot] = true
		if row.Template == id && row.Upgrade == upgrade && row.Slot >= slots[0] && row.Slot <= slots[1] && uint64(row.Amount)+uint64(amount) <= uint64(limit) {
			b.Items[i].Amount += amount
			return b, row.Slot, nil
		}
	}
	// Atomically top up existing partial stacks (if any) and split any
	// remainder (including awards with amount > limit) into free slots in
	// ascending slot order so visible slots fill before expanded rows.
	var partialIdx []int
	var partialCap uint64
	for i, row := range b.Items {
		if row.Template == id && row.Upgrade == upgrade && row.Slot >= slots[0] && row.Slot <= slots[1] && row.Amount < limit {
			partialIdx = append(partialIdx, i)
			partialCap += uint64(limit - row.Amount)
		}
	}
	if len(partialIdx) > 0 || amount > limit {
		var freeSlots []uint16
		for n := uint32(slots[0]); n <= uint32(slots[1]); n++ {
			slot := uint16(n)
			if !occupied[slot] {
				freeSlots = append(freeSlots, slot)
			}
		}
		if partialCap+uint64(len(freeSlots))*uint64(limit) < uint64(amount) {
			return b, 0, fmt.Errorf("bag category is full")
		}
		rem := amount
		var lastSlot uint16
		for _, i := range partialIdx {
			if rem == 0 {
				break
			}
			space := limit - b.Items[i].Amount
			take := rem
			if take > space {
				take = space
			}
			b.Items[i].Amount += take
			rem -= take
			lastSlot = b.Items[i].Slot
		}
		for _, slot := range freeSlots {
			if rem == 0 {
				break
			}
			take := rem
			if take > limit {
				take = limit
			}
			b.Items = append(b.Items, BagItem{Slot: slot, Template: id, Amount: take, Upgrade: upgrade})
			rem -= take
			lastSlot = slot
		}
		return b, lastSlot, nil
	}
	for n := uint32(slots[0]); n <= uint32(slots[1]); n++ {
		slot := uint16(n)
		if !occupied[slot] {
			b.Items = append(b.Items, BagItem{Slot: slot, Template: id, Amount: amount, Upgrade: upgrade})
			return b, slot, nil
		}
	}
	return b, 0, fmt.Errorf("bag category is full")
}
