package storage

import (
	"context"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
)

const pixelWeaponTable = "us224_pixel_weapon_candidate"
const pixelWeaponReceipts = "us224_pixel_weapon_candidate_receipts"

type pixelCandidateWeapons struct {
	Owned [3]bool // immutable ownership supplied by the trusted replay, not CMD681
	Item  uint16
}

func (s pixelCandidateWeapons) owns(c catalog.PixelWeaponReplay, item uint16) (uint16, bool) {
	lv, ok := c.Level(item)
	return lv, ok && s.Owned[item-1001]
}

// SeedPixelCandidateWeapon attaches one trusted local inventory sample to
// this role and season. It cannot replace an existing loadout or grant
// inventory, and is not reachable from the game dispatcher.
func (s *Store) SeedPixelCandidateWeapon(ctx context.Context, who PixelFatigueOwner,
	rules catalog.LegacyPixelRules, c catalog.PixelWeaponReplay, day string, owned [3]bool, item uint16,
) error {
	key, err := pixelMedicineKey(who)
	if err != nil {
		return err
	}
	st := pixelCandidateWeapons{Owned: owned, Item: item}
	minLevel, ok := st.owns(c, item)
	if !ok {
		return fmt.Errorf("Pixel candidate weapon lacks source-backed ownership")
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		if _, found := tx.Raw(pixelWeaponTable, key); found {
			return fmt.Errorf("Pixel candidate loadout already exists")
		}
		f, err := readPixelCandidateFatigue(tx, who, day, rules)
		if err != nil {
			return err
		}
		lv, _, err := f.LevelProgress(rules)
		if err != nil || lv < minLevel {
			return fmt.Errorf("Pixel candidate weapon exceeds isolated activity level")
		}
		return tx.Put(pixelWeaponTable, key, st)
	})
}

// PreparePixelCandidateWeapon replaces just the candidate weapon and records
// the server operation and result view atomically. A replay after another
// switch reads the latest equipment and does not equip the old selection.
func (s *Store) PreparePixelCandidateWeapon(ctx context.Context, who PixelFatigueOwner,
	rules catalog.LegacyPixelRules, c catalog.PixelWeaponReplay, day, operation string, item uint16,
	prepare func(PixelCandidateView) error,
) error {
	key, err := pixelMedicineKey(who)
	if err != nil || !validLotusID(operation) || prepare == nil {
		return fmt.Errorf("invalid Pixel weapon scope or operation")
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		var st pixelCandidateWeapons
		found, err := tx.Get(pixelWeaponTable, key, &st)
		if err != nil {
			return err
		}
		if _, ok := st.owns(c, st.Item); !found || !ok {
			return fmt.Errorf("missing trusted Pixel candidate loadout")
		}
		receipt := key + "/" + operation
		var prior uint16
		replayed, err := tx.Get(pixelWeaponReceipts, receipt, &prior)
		if err != nil {
			return err
		}
		if replayed && prior != item {
			return fmt.Errorf("conflicting Pixel weapon operation")
		}
		f, err := readPixelCandidateFatigue(tx, who, day, rules)
		if err != nil {
			return err
		}
		lv, _, err := f.LevelProgress(rules)
		if err != nil {
			return err
		}
		if minLevel, ok := st.owns(c, item); !ok || lv < minLevel {
			return fmt.Errorf("Pixel weapon not owned or activity level too low")
		}
		view := PixelCandidateView{Fatigue: f}
		if err := readPixelCandidateExtras(tx, key, &view); err != nil {
			return err
		}
		if !replayed {
			view.Weapon = item
		}
		if err := prepare(view); err != nil {
			return err
		}
		if replayed {
			return nil
		}
		if st.Item != item {
			st.Item = item
			if err := tx.Put(pixelWeaponTable, key, st); err != nil {
				return err
			}
		}
		return tx.Put(pixelWeaponReceipts, receipt, item)
	})
}

func readPixelCandidateExtras(tx *db100.Tx, key string, out *PixelCandidateView) (err error) {
	var loadout pixelCandidateWeapons
	out.HasWeapon, err = tx.Get(pixelWeaponTable, key, &loadout)
	if err != nil {
		return err
	}
	if out.HasWeapon && (loadout.Item < 1001 || loadout.Item > 1003 || !loadout.Owned[loadout.Item-1001]) {
		return fmt.Errorf("invalid persisted Pixel weapon loadout")
	}
	out.Weapon = loadout.Item
	out.HasMedicine, err = tx.Get(pixelMedicineTable, key, &out.Medicine)
	if err != nil {
		return err
	}
	_, err = tx.Get(pixelEncounterKillsTable, key, &out.EncounterKills)
	if err != nil {
		return err
	}
	out.HasKillReward, err = readPixelKillMissionMailMark(tx, key)
	if err != nil {
		return err
	}
	found, err := tx.Get(pixelWorldMaterialTable, key, &out.GoblinMaterial)
	if err != nil {
		return err
	}
	if found && (out.GoblinMaterial == 0 || out.GoblinMaterial > 9999) {
		return fmt.Errorf("invalid 617 world material balance")
	}
	return readPixelMaterialWallet(tx, key, out)
}
