package storage

import (
	"context"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const pixelFirstEntryTable = "us224_pixel_first_entry_candidate"

// PixelFirstEntry is a candidate-only record of source defaults. Its slot
// assignment is local to the minigame, not the ordinary character equip bag.
type PixelFirstEntry struct {
	Gold        uint32
	Starter     [2]uint32
	Slot, Equip uint32
	OwnerRole   int64
	Spawn       catalog.PixelTownSpawn
}

// PreparePixelFirstEntry records the stock entitlement once for a pristine
// activity account/season. It neither modifies the ordinary character nor
// seeds combat HP. prepare performs only local encoding; a failure leaves
// the initial entitlement unconsumed.
func (s *Store) PreparePixelFirstEntry(ctx context.Context, who PixelFatigueOwner, day string,
	rules catalog.LegacyPixelRules, town catalog.PixelTownBootstrap, prepare func(PixelFirstEntry, PixelCandidateView) error,
) error {
	key, err := pixelFatigueKey(who)
	if err != nil {
		return err
	}
	spawn, ok := town.Spawn()
	if prepare == nil || !ok || !events.ValidPixelFatigueRules(rules) || rules.DefaultGold != 500 ||
		rules.StarterStack != [2]uint32{1001, 1} || rules.StarterSlot != 0 || rules.StarterEquip != 1001 {
		return fmt.Errorf("invalid stock Pixel first-entry rules")
	}
	medicineKey, err := pixelMedicineKey(who)
	if err != nil {
		return err
	}
	entry := PixelFirstEntry{Gold: rules.DefaultGold, Starter: rules.StarterStack, Slot: rules.StarterSlot,
		Equip: rules.StarterEquip, OwnerRole: who.Role, Spawn: spawn}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		if _, exists := tx.Raw(pixelFirstEntryTable, key); exists {
			return fmt.Errorf("Pixel first-entry entitlement already recorded")
		}
		if _, exists := tx.Raw(pixelFatigueTable, key); exists {
			return fmt.Errorf("Pixel activity has prior fatigue state")
		}
		if _, exists := tx.Raw(pixelMedicineTable, medicineKey); exists {
			return fmt.Errorf("Pixel role has prior medicine state")
		}
		if _, exists := tx.Raw(pixelWeaponTable, medicineKey); exists {
			return fmt.Errorf("Pixel role has prior weapon state")
		}
		fatigue, err := readPixelCandidateFatigue(tx, who, day, rules)
		if err != nil {
			return err
		}
		if err := prepare(entry, PixelCandidateView{Fatigue: fatigue}); err != nil {
			return err
		}
		return tx.Put(pixelFirstEntryTable, key, entry)
	})
}

// ReadPixelFirstTown recovers the immutable initial town binding, not the
// latest position. The entitlement is account-gated but the chosen actor
// projection cannot be replayed onto another role of that account.
func (s *Store) ReadPixelFirstTown(ctx context.Context, who PixelFatigueOwner,
	town catalog.PixelTownBootstrap,
) (catalog.PixelTownSpawn, error) {
	key, err := pixelFatigueKey(who)
	expect, valid := town.Spawn()
	if err != nil || !valid {
		return catalog.PixelTownSpawn{}, fmt.Errorf("invalid Pixel first-town scope or source")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		var entry PixelFirstEntry
		found, err := tx.Get(pixelFirstEntryTable, key, &entry)
		if err != nil {
			return err
		}
		if !found || entry.OwnerRole != who.Role || entry.Spawn != expect {
			return fmt.Errorf("no matching verified Pixel first-town record")
		}
		return nil
	})
	if err != nil {
		return catalog.PixelTownSpawn{}, err
	}
	return expect, nil
}
