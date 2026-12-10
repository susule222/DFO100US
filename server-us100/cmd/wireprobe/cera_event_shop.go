package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

//go:embed cera_event_us100.json
var ceraEventJSON []byte

type ceraEventStack struct {
	Type  string `json:"type"`
	Limit uint32 `json:"limit"`
}

type ceraEventCatalog struct {
	Source    string                        `json:"source"`
	Products  [][4]uint32                   `json:"products"`
	Boxes     map[uint32]catalog.BoosterBox `json:"boxes"`
	Stacks    map[uint32]ceraEventStack     `json:"stacks"`
	Contracts map[uint32][2]int64           `json:"contracts"`
	Listings  map[uint32]storage.CartLine   `json:"-"`
}

var ceraEvent = func() ceraEventCatalog {
	var v ceraEventCatalog
	if e := json.Unmarshal(ceraEventJSON, &v); e != nil {
		panic(e)
	}
	v.Listings = make(map[uint32]storage.CartLine, len(v.Products))
	for _, p := range v.Products {
		q := p[2]
		if q == 1 {
			q = 0 // existing CartLine convention
		}
		v.Listings[p[0]] = storage.CartLine{Product: p[0], Template: p[1], Quantity: q, Gold: p[3]}
	}
	return v
}()

func isCeraEventBox(template uint32) bool {
	if template == ceraPlatinumTitleBoxTemplate {
		return true
	}
	_, ok := ceraEvent.Boxes[template]
	return ok
}

// Source metadata overrides the old default-to-throw and max(1000, amount)
// paths. In particular the monthly avatar wrappers are non-stackable.
func addCeraEventStack(b inventory.Bag, r inventory.BagRules, id, count uint32) (inventory.Bag, uint16, error) {
	m, ok := ceraEvent.Stacks[id]
	if !ok || r.Source != ceraEvent.Source || count == 0 || resolveBagTab(r, m.Type) == "" {
		return b, 0, fmt.Errorf("unsupported activity stackable %d", id)
	}
	limit := m.Limit
	if limit == 0 {
		limit = r.MissingStackLimit
	}
	if limit == 0 {
		return b, 0, fmt.Errorf("missing activity stack limit %d", id)
	}
	item := catalog.LootItem{ID: id, Kind: "stackable", StackableType: m.Type, StackLimit: limit}
	cat := catalog.LootCatalog{Items: map[uint32]catalog.LootItem{id: item}}
	cat.Source.Checksum = r.Source
	original := b
	typ := m.Type
	if alias, ok := r.SlotAliases[typ]; ok {
		typ = alias
	}
	if inventory.IsEmblemTemplate(id) && r.Slots[inventory.EmblemBagCategory][0] != 0 {
		typ = inventory.EmblemBagCategory
	}
	span := r.Slots[typ]
	var first uint16
	put := func(n uint32) error {
		next, slot, e := b.Add(cat, r, id, n)
		if e != nil {
			return e
		}
		if first == 0 {
			first = slot
		}
		b = next
		count -= n
		return nil
	}
	for _, row := range b.Items {
		if count != 0 && row.Template == id && row.Amount < limit && row.Slot >= span[0] && row.Slot <= span[1] {
			if e := put(min(count, limit-row.Amount)); e != nil {
				return original, 0, e
			}
		}
	}
	for count > 0 {
		if e := put(min(count, limit)); e != nil {
			return original, 0, e
		}
	}
	return b, first, nil
}

type ceraEventOpenReceipt struct {
	Slot          uint16
	Command       uint16
	Box           uint32
	Awards        []boosterAward
	Contracts     map[byte]int64
	CharSlotDelta int `json:"char_slot_delta,omitempty"`
	SyncAvatar    bool
}

func activityBoxAwards(def catalog.BoosterBox, count uint32, category uint32, chosen []uint32, random func(uint32) uint32) ([]boosterAward, error) {
	if def.Mode != "sel" {
		if category != 0 || len(chosen) != 0 || (def.Mode != "pkg" && def.Mode != "bst") {
			return nil, fmt.Errorf("unexpected activity box options")
		}
		return resolveCatalogBoosterBox(def, 0, nil, false, uint16(count), random)
	}
	pool, ok := def.Categories[category]
	if count != 1 || !ok || len(pool) == 0 || def.SelectNum < 0 {
		return nil, fmt.Errorf("invalid activity box category or count")
	}
	var awards []boosterAward
	match := func(id uint32) (catalog.BoosterAward, bool) {
		for _, a := range pool {
			if a.Template == id {
				return a, true
			}
		}
		return catalog.BoosterAward{}, false
	}
	if def.SelectNum == 0 {
		// Full set. The native client may send representative/all templates,
		// but none may name an unrelated category.
		for _, id := range chosen {
			if _, ok := match(id); !ok {
				return nil, fmt.Errorf("item does not belong to the selected set")
			}
		}
		for _, a := range pool {
			awards = append(awards, catalogToBoosterAward(a, 1))
		}
		return awards, nil
	}
	if len(chosen) == 0 && len(pool) == 1 && def.SelectNum == 1 {
		chosen = []uint32{pool[0].Template}
	}
	if len(chosen) != def.SelectNum {
		return nil, fmt.Errorf("missing or extra activity box choices")
	}
	seen := make(map[uint32]bool, len(chosen))
	for _, id := range chosen {
		a, ok := match(id)
		if !ok || seen[id] {
			return nil, fmt.Errorf("invalid or duplicate activity box choice")
		}
		seen[id] = true
		awards = append(awards, catalogToBoosterAward(a, 1))
	}
	return awards, nil
}

// tryCeraEventOpen handles only the visible Activity roots and their own child
// boxes. A receipt is checked before slot lookup so retries still work after
// the original box has disappeared or its slot has been reused.
func tryCeraEventOpen(ctx context.Context, store *storage.Store, fatigue *character.FatigueService, svc *loot.Service, account int64, role storage.Character, cmd uint16, raw, p []byte, random func(uint32) uint32) (storage.Character, []outboundPacket, ceraEventOpenReceipt, bool, bool, error) {
	var out ceraEventOpenReceipt
	var failed = role
	if store == nil || svc == nil || len(p) < 2 || (cmd != 160 && cmd != 510) {
		return failed, nil, out, false, false, nil
	}
	slot := binary.LittleEndian.Uint16(p)
	key := fmt.Sprintf("cera-activity/%d/%x", cmd, sha256.Sum256(raw))
	refuse := func(e error) (storage.Character, []outboundPacket, ceraEventOpenReceipt, bool, bool, error) {
		return failed, nil, out, false, true, e
	}
	b, err := inventory.ReadBag(role.State)
	if err != nil {
		return refuse(err)
	}
	var box uint32
	for _, row := range b.Items {
		if row.Slot == slot {
			box = row.Template
			break
		}
	}
	if prior, e := store.CharacterEventReceipt(ctx, account, role.ID, key); e == nil {
		if json.Unmarshal(prior, &out) != nil || out.Command != cmd || out.Slot != slot || !isCeraEventBox(out.Box) {
			return refuse(fmt.Errorf("invalid activity box receipt"))
		}
		box = out.Box
	} else if !errors.Is(e, storage.ErrNoRows) {
		return refuse(e)
	}
	def, ok := ceraEvent.Boxes[box]
	if !ok && box == ceraPlatinumTitleBoxTemplate {
		def = catalog.BoosterBox{
			Mode:   "bst",
			Groups: [][]catalog.BoosterAward{{{Template: ceraPlatinumTitleEquipTemplate, Quantity: 1, Weight: 100000}}},
		}
		ok = true
	}
	if !ok {
		return failed, nil, out, false, false, nil
	}
	if len(raw) == 0 || role.ConfigVersion != ceraEvent.Source || svc.BagRules.Source != ceraEvent.Source || svc.Catalog.Source.Checksum != ceraEvent.Source {
		return refuse(fmt.Errorf("activity package source mismatch"))
	}
	var count uint32 = 1
	var category uint32
	var choices []uint32
	if cmd == 510 {
		if len(p) != 8 || !allZero(p[2:]) || def.Mode == "sel" {
			return refuse(fmt.Errorf("invalid activity package open request"))
		}
	} else {
		if len(p) < 8 || len(p) > 128 || len(p)%4 != 0 {
			return refuse(fmt.Errorf("invalid activity box request size"))
		}
		count = binary.LittleEndian.Uint32(p[2:])
		category = uint32(binary.LittleEndian.Uint16(p[6:]))
		padding := false
		for off := 8; off < len(p); off += 4 {
			id := binary.LittleEndian.Uint32(p[off:])
			if id == 0 {
				padding = true
			} else if padding {
				return refuse(fmt.Errorf("invalid activity box padding"))
			} else {
				choices = append(choices, id)
			}
		}
	}
	if count == 0 || count > 100 {
		return refuse(fmt.Errorf("invalid activity box quantity"))
	}
	if random == nil {
		random = cryptoRandUint32
	}
	days := map[byte]int64{}
	curCharCap, capErr := store.AccountCharacterCapacity(account, storage.DefaultBaseCharacterSlots)
	saved, applied, err := store.CommitCharacterEventWithContracts(ctx, account, role.ID, ceraEvent.Source, key, "us224-cera-activity-box-v1", days, func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, e := inventory.ReadBag(cur.State)
		if e != nil {
			return nil, nil, e
		}
		if e = deductBagSlot(&bag, slot, box, count); e != nil {
			return nil, nil, e
		}
		awards, e := activityBoxAwards(def, count, category, choices, random)
		if e != nil || len(awards) == 0 {
			if e == nil {
				e = fmt.Errorf("empty activity package")
			}
			return nil, nil, e
		}
		out = ceraEventOpenReceipt{Slot: slot, Command: cmd, Box: box, Awards: awards, Contracts: days}
		for _, a := range awards {
			if term, ok := ceraEvent.Contracts[a.Template]; ok {
				days[byte(term[0])] += term[1] * int64(a.Quantity)
			} else if step, ok := characterSlotExpandStep(a.Template); ok {
				qty := int(a.Quantity)
				if qty < 1 {
					qty = 1
				}
				out.CharSlotDelta += step * qty
			} else if a.Template == ceraPlatinumTitleEquipTemplate {
				bag, e = addEquipmentSlots(bag, svc.BagRules.EquipmentSlots, a.Template, a.Quantity)
			} else if a.Avatar {
				if a.Quantity > uint32(bag.AvatarCapacity()) {
					return nil, nil, fmt.Errorf("avatar bag is full")
				}
				ids := make([]uint32, a.Quantity)
				for i := range ids {
					ids[i] = a.Template
				}
				bag, _, e = bag.AddAvatars(ids)
				out.SyncAvatar = true
			} else {
				bag, _, e = addCeraEventStack(bag, svc.BagRules, a.Template, a.Quantity)
			}
			if e != nil {
				return nil, nil, e
			}
		}
		if out.CharSlotDelta > 0 {
			if capErr != nil {
				return nil, nil, capErr
			}
			if curCharCap+out.CharSlotDelta > storage.MaxTotalCharacterSlots {
				return nil, nil, fmt.Errorf("character slots already at maximum")
			}
		}
		if _, e = protocol.US224InventoryRestoreWithExpansion(bag.ExpandedSlots, bag.Rows()); e != nil {
			return nil, nil, e
		}
		if out.SyncAvatar {
			if _, e = protocol.US224AvatarRestoreWithEmblems(bag.AvatarCapacity(), bag.AvatarRows(), bag.AvatarEmblemMap()); e != nil {
				return nil, nil, e
			}
		}
		state, e := inventory.SaveBag(cur.State, bag)
		if e != nil {
			return nil, nil, e
		}
		record, e := json.Marshal(out)
		return state, record, e
	})
	if err != nil {
		return refuse(err)
	}
	if !applied {
		prior, e := store.CharacterEventReceipt(ctx, account, role.ID, key)
		if e != nil {
			return refuse(e)
		}
		if e = json.Unmarshal(prior, &out); e != nil {
			return refuse(e)
		}
	}
	if applied && out.CharSlotDelta > 0 {
		if _, _, expErr := store.ExpandAccountCharacterSlots(ctx, account, storage.DefaultBaseCharacterSlots, out.CharSlotDelta); expErr != nil {
			return refuse(expErr)
		}
	}
	changed := map[byte]bool{}
	for kind := range out.Contracts {
		changed[kind] = true
	}
	saved, plan, _, _, _, _, err := finalizeBoosterPackets(ctx, store, fatigue, account, saved, out.Box, slot, out.Awards, applied, changed, out.SyncAvatar, false, false, false)
	if err == nil && out.CharSlotDelta > 0 {
		plan = appendCharacterSlotExpandPacket(plan, store, account)
	}
	if cmd == 510 && applied && len(plan) != 0 && plan[0].ID == 160 {
		plan[0] = outboundPacket{"activity_package_open_ack", 1, 510, binary.LittleEndian.AppendUint16([]byte{1}, slot)}
	}
	return saved, plan, out, applied, true, err
}
