package quest

import (
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func (s *Service) hasRequiredItems(role storage.Character, bag inventory.Bag, acctMats map[uint32]uint32, needs []ItemNeed) bool {
	if len(needs) == 0 {
		return false
	}
	var dnlNeeds, bagNeeds []ItemNeed
	for _, n := range needs {
		if s.DNL != nil && s.DNL.IsDNLItem(n.Template) {
			dnlNeeds = append(dnlNeeds, n)
		} else {
			bagNeeds = append(bagNeeds, n)
		}
	}
	if len(dnlNeeds) > 0 && !s.DNL.HasItems(role.AccountID, role.ID, dnlNeeds) {
		return false
	}
	if len(bagNeeds) > 0 {
		if _, _, ok := takeItemsWithAccountMaterials(bag, acctMats, bagNeeds); !ok {
			return false
		}
	}
	return true
}

// Only loose bag contents can be handed in. Make a private copy so a later
// missing ingredient or a full reward bag cannot partly consume the inputs.
func takeItems(b inventory.Bag, needs []ItemNeed) (inventory.Bag, bool) {
	out, _, ok := takeItemsWithAccountMaterials(b, nil, needs)
	return out, ok
}

func takeItemsWithAccountMaterials(b inventory.Bag, acctMats map[uint32]uint32, needs []ItemNeed) (inventory.Bag, map[uint32]int64, bool) {
	b.Items = append([]inventory.BagItem(nil), b.Items...)
	b.Equipment = append([]inventory.BagEquipment(nil), b.Equipment...)
	var matsCopy map[uint32]uint32
	if len(acctMats) > 0 {
		matsCopy = make(map[uint32]uint32, len(acctMats))
		for k, v := range acctMats {
			matsCopy[k] = v
		}
	}
	var deltas map[uint32]int64
	for _, need := range needs {
		if need.Template == 0 {
			if b.Gold < need.Amount {
				return inventory.Bag{}, nil, false
			}
			b.Gold -= need.Amount
			continue
		}
		left := need.Amount
		if inventory.IsAccountCubeOrSoul(need.Template) && len(matsCopy) > 0 {
			if have := matsCopy[need.Template]; have > 0 {
				take := min(left, have)
				left -= take
				matsCopy[need.Template] = have - take
				if deltas == nil {
					deltas = map[uint32]int64{}
				}
				deltas[need.Template] -= int64(take)
			}
		}
		stacks := b.Items[:0]
		for _, v := range b.Items {
			if left > 0 && v.Template == need.Template {
				n := min(left, v.Amount)
				left -= n
				v.Amount -= n
			}
			if v.Amount > 0 {
				stacks = append(stacks, v)
			}
		}
		b.Items = stacks
		gear := b.Equipment[:0]
		for _, v := range b.Equipment {
			if left > 0 && v.Template == need.Template {
				left--
				continue
			}
			gear = append(gear, v)
		}
		b.Equipment = gear
		if left != 0 {
			return inventory.Bag{}, nil, false
		}
	}
	return b, deltas, len(needs) > 0
}
