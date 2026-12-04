package inventory

import (
	"encoding/json"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/storage"
)

// LegacyPassBag is the inventory adapter for the isolated pass services.
// Source-specific stackables are projected for this operation only, never
// added to the ordinary generation pool or given a made-up bag category.
type LegacyPassBag struct {
	Rules BagRules
}

func (a LegacyPassBag) load(role storage.Character, proof catalog.LegacyPassItem) (Bag, catalog.LootCatalog, error) {
	var local catalog.LootCatalog
	if len(a.Rules.Source) != 64 || a.Rules.Source != role.ConfigVersion {
		return Bag{}, local, fmt.Errorf("legacy pass bag source mismatch")
	}
	i := proof.Item
	if i.ID == 0 || !i.RewardOnly || i.Weight != 0 || len(i.Script.SHA256) != 64 {
		return Bag{}, local, fmt.Errorf("unverified legacy pass inventory item")
	}
	local.Source.Checksum = role.ConfigVersion
	local.Items = map[uint32]catalog.LootItem{i.ID: i}
	bag, err := ReadBag(role.State)
	return bag, local, err
}

func (a LegacyPassBag) Grant(role storage.Character, proof catalog.LegacyPassItem, amount uint32) (json.RawMessage, error) {
	bag, local, err := a.load(role, proof)
	if err != nil {
		return nil, err
	}
	bag, _, err = bag.Add(local, a.Rules, proof.Item.ID, amount)
	if err != nil {
		return nil, err
	}
	return SaveBag(role.State, bag)
}

func (a LegacyPassBag) ConsumeOwned(slot uint16) func(storage.Character, catalog.LegacyPassItem) (json.RawMessage, error) {
	return func(role storage.Character, proof catalog.LegacyPassItem) (json.RawMessage, error) {
		bag, local, err := a.load(role, proof)
		if err != nil {
			return nil, err
		}
		bag, _, err = bag.Consume(local, slot, proof.Item.ID)
		if err != nil {
			return nil, err
		}
		return SaveBag(role.State, bag)
	}
}
