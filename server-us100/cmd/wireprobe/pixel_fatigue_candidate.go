package main

import (
	"encoding/json"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

// pixelFatigueBagDebit is used by the isolated activity transaction, not
// generic item use. The caller plans the native acknowledgement and refresh
// in the same transaction before exposing the new state.
func pixelFatigueBagDebit(slot uint16) func(storage.Character, catalog.LootItem) (json.RawMessage, error) {
	return func(role storage.Character, item catalog.LootItem) (json.RawMessage, error) {
		if item.ID != catalog.PixelFatiguePotionTemplate || item.Kind != "stackable" {
			return nil, fmt.Errorf("invalid Pixel fatigue potion template")
		}
		bag, err := inventory.ReadBag(role.State)
		if err != nil {
			return nil, err
		}
		count := 0
		for _, row := range bag.Items {
			if row.Slot == slot {
				count++
			}
		}
		for _, row := range bag.Equipment {
			if row.Slot == slot {
				count++
			}
		}
		if count != 1 || !unlockedStackAt(bag, slot, item.ID) {
			return nil, fmt.Errorf("Pixel fatigue potion is missing or locked")
		}
		bag, _, err = bag.Consume(catalog.LootCatalog{Items: map[uint32]catalog.LootItem{item.ID: item}}, slot, item.ID)
		if err != nil {
			return nil, err
		}
		return inventory.SaveBag(role.State, bag)
	}
}
