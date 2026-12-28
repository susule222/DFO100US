package inventory

import (
	"dfolan/internal/catalog"
	"fmt"
)

// Consume removes one unit of a stackable from an exact bag slot.
//
// The slot, the identity and the amount are all checked against what the bag
// actually holds: a request cannot name a slot it does not own, an item that
// is not there, or spend a stack it has already emptied. An emptied slot is
// removed rather than left at zero, which is how every other bag path here
// represents "absent".
func (b Bag) Consume(c catalog.LootCatalog, slot uint16, template uint32) (Bag, uint32, error) {
	if slot == GoldSlot || slot == LifeTokenSlot || slot == MedalSlot || template == 0 {
		return b, 0, fmt.Errorf("invalid consume request")
	}
	var rawType string
	if item, known := c.Items[template]; known {
		if item.Kind != "stackable" {
			return b, 0, fmt.Errorf("only a source stackable can be consumed")
		}
		rawType = item.StackableType
	}
	if meta, ok := LookupStackableMeta(template); ok && meta.Type != "" {
		rawType = meta.Type
	}
	unlimited := IsUnlimitedStackableType(rawType)
	rows := append([]BagItem(nil), b.Items...)
	for i, row := range rows {
		if row.Slot != slot {
			continue
		}
		if row.Template != template {
			return b, 0, fmt.Errorf("slot holds a different item")
		}
		if row.Amount == 0 {
			return b, 0, fmt.Errorf("slot stack is already empty")
		}
		if unlimited {
			return b, row.Amount, nil
		}
		remaining := row.Amount - 1
		if remaining == 0 {
			rows = append(rows[:i:i], rows[i+1:]...)
		} else {
			rows[i].Amount = remaining
		}
		b.Items = rows
		return b, remaining, nil
	}
	return b, 0, fmt.Errorf("no such owned bag slot")
}

// ConsumeUsable removes one unit of a player-usable consumable via raw CMD 44.
// It rejects non-consumable tab items (materials, profession materials/cards,
// quest items, emblems, specialized space items) and unopened booster/package
// boxes so they cannot be destroyed accidentally. Unlimited-use items succeed
// without decrementing Amount.
func (b Bag) ConsumeUsable(c catalog.LootCatalog, slot uint16, template uint32) (Bag, uint32, error) {
	if slot == GoldSlot || slot == LifeTokenSlot || slot == MedalSlot || template == 0 {
		return b, 0, fmt.Errorf("invalid consume request")
	}
	var rawType string
	if item, known := c.Items[template]; known {
		if item.Kind != "stackable" {
			return b, 0, fmt.Errorf("only a source stackable can be consumed")
		}
		rawType = item.StackableType
	}
	if meta, ok := LookupStackableMeta(template); ok && meta.Type != "" {
		rawType = meta.Type
	}
	if IsRawConsumableForbiddenType(rawType) {
		return b, 0, fmt.Errorf("item %d (%s) cannot be consumed directly", template, rawType)
	}
	return b.Consume(c, slot, template)
}
