package inventory

import "fmt"

// MoveStackable moves one stack between bag slots, which is how the client
// fills the quick-use belt: live capture 20260912T004320 shows CMD19 asking
// to put the 6003 stack in slot 65 into slot 3, with both list fields 0.
//
// Only stacks move here. Equipment keeps its own path in wear.go, and a
// destination holding equipment is refused rather than silently swapped with
// a stack, because the two are stored in different arrays and a swap across
// them would change what each slot range means.
//
// The destination must be a quick slot or inside the range the source item's
// own type occupies, so an item can reach the belt and return to where it
// belongs, but cannot be parked in another type's range.
// MoveStackable moves, splits, merges, or swaps a stack between ordinary bag
// slots (including the quick-use belt). Dragging a stack onto another stack of
// the same template merges them up to the stack limit (leaving any overflow in
// the source slot, or swapping only if the destination stack is already full).
func (b Bag) MoveStackable(rules BagRules, from, to uint16, template uint32) (Bag, error) {
	out, _, err := b.MoveStackableWithLimit(rules, from, to, template, 0, 0)
	return out, err
}

// MoveStackableWithLimit executes a stack move/merge/split with an explicit
// requested count (0 means the whole stack) and stackLimit (0 falls back to
// rules.DefaultStackLimitForCategory based on slot tab). Returns the updated
// bag and the number of items transferred.
func (b Bag) MoveStackableWithLimit(rules BagRules, from, to uint16, template, count, stackLimit uint32) (Bag, uint32, error) {
	if from == to {
		return b, 0, fmt.Errorf("identical stack locations")
	}
	if to == GoldSlot || to == LifeTokenSlot || to == MedalSlot {
		return b, 0, fmt.Errorf("destination slot %d is a reserved currency slot", to)
	}
	source := -1
	target := -1
	for i, v := range b.Items {
		if v.Slot == from {
			source = i
		}
		if v.Slot == to {
			target = i
		}
	}
	if source < 0 {
		return b, 0, fmt.Errorf("source slot holds no stack")
	}
	if template != 0 && b.Items[source].Template != template {
		return b, 0, fmt.Errorf("stack identity does not match the request")
	}
	if b.Items[source].Amount == 0 {
		return b, 0, fmt.Errorf("source stack is empty")
	}
	for _, v := range b.Equipment {
		if v.Slot == to {
			return b, 0, fmt.Errorf("destination slot holds equipment")
		}
	}
	if !rules.Quick(to) && !returnsHome(rules, from, to) {
		return b, 0, fmt.Errorf("destination slot is outside the belt and the item's own range")
	}
	moved := append([]BagItem(nil), b.Items...)
	reqCount := count
	if reqCount == 0 || reqCount > moved[source].Amount {
		reqCount = moved[source].Amount
	}
	if target >= 0 && moved[target].Template == moved[source].Template && moved[target].Upgrade == moved[source].Upgrade {
		limit := stackLimit
		if limit == 0 {
			if rules.IsMaterialSlot(to) || rules.IsMaterialSlot(from) {
				limit = DefaultMaterialStackLimit
			} else {
				limit = rules.MissingStackLimit
				if limit == 0 {
					limit = 1000
				}
			}
		}
		if moved[target].Amount < limit {
			space := limit - moved[target].Amount
			take := reqCount
			if take > space {
				take = space
			}
			moved[target].Amount += take
			moved[target].SortLocked = moved[target].SortLocked || moved[source].SortLocked
			if moved[target].ItemLock == 0 && moved[source].ItemLock != 0 {
				moved[target].ItemLock = moved[source].ItemLock
				moved[target].UnlockAt = moved[source].UnlockAt
			}
			if take == moved[source].Amount {
				moved = append(moved[:source], moved[source+1:]...)
			} else {
				moved[source].Amount -= take
			}
			b.Items = moved
			return b, take, nil
		}
		// Destination stack is already at or above stack limit: fall through to slot swap.
	}
	if target < 0 && reqCount < moved[source].Amount {
		moved[source].Amount -= reqCount
		moved = append(moved, BagItem{
			Slot:     to,
			Template: moved[source].Template,
			Amount:   reqCount,
			Upgrade:  moved[source].Upgrade,
		})
		b.Items = moved
		return b, reqCount, nil
	}
	moved[source].Slot = to
	if target >= 0 {
		moved[target].Slot = from
	}
	b.Items = moved
	return b, moved[source].Amount, nil
}

// returnsHome reports whether a move that is not onto the belt stays inside
// the type range the stack already sits in - or, for a stack coming back off
// the belt, lands in one of the type ranges at all. The belt is outside every
// type range, so a stack on it has no range of its own to compare against;
// what keeps that case honest is that the stack has to have been placed there
// from a legal slot in the first place.
func returnsHome(rules BagRules, from, to uint16) bool {
	for _, v := range rules.Slots {
		if from >= v[0] && from <= v[1] {
			return to >= v[0] && to <= v[1]
		}
	}
	if !rules.Quick(from) {
		return false
	}
	for _, v := range rules.Slots {
		if to >= v[0] && to <= v[1] {
			return true
		}
	}
	return false
}
