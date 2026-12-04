package storage

import (
	"context"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
)

const (
	pixelMaterialTable    = "us224_pixel_material_vendor_candidate"
	pixelMaterialReceipts = "us224_pixel_material_vendor_candidate_receipts"
)

type PixelMaterialWallet struct {
	Gold   uint32
	Bought [4]uint16
}

type pixelMaterialReceipt struct{ Item, Count uint16 }

func (w PixelMaterialWallet) valid() bool {
	var spent uint32
	for _, n := range w.Bought {
		spent += uint32(n) * catalog.PixelMaterialPrice
	}
	return spent <= catalog.PixelMaterialWalletSeed && w.Gold == catalog.PixelMaterialWalletSeed-spent
}

func readPixelMaterialWallet(tx *db100.Tx, key string, out *PixelCandidateView) (err error) {
	out.HasMaterialWallet, err = tx.Get(pixelMaterialTable, key, &out.MaterialWallet)
	if err == nil && out.HasMaterialWallet && !out.MaterialWallet.valid() {
		return fmt.Errorf("invalid persisted isolated Pixel material wallet")
	}
	return err
}

// PreparePixelMaterialPurchase debits only the verified candidate starter
// purse. Material, spend receipt and UI frame construction are atomic. No
// original combat income, trader discount, or ordinary-character gold.
func (s *Store) PreparePixelMaterialPurchase(ctx context.Context, who PixelFatigueOwner, rules catalog.LegacyPixelRules,
	town catalog.PixelTownBootstrap, vendor catalog.PixelMaterialVendor, day, operation string, item, count uint16,
	prepare func(PixelCandidateView) error,
) (applied bool, err error) {
	roleKey, e1 := pixelMedicineKey(who)
	seasonKey, e2 := pixelFatigueKey(who)
	townSpawn, ok := town.Spawn()
	if e1 != nil || e2 != nil || !ok || !validLotusID(operation) || !vendor.Offers(item) || count == 0 || prepare == nil {
		return false, fmt.Errorf("invalid isolated Pixel material purchase")
	}
	req := pixelMaterialReceipt{item, count}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		var entry PixelFirstEntry
		found, err := tx.Get(pixelFirstEntryTable, seasonKey, &entry)
		if err != nil {
			return err
		}
		if !found || entry.OwnerRole != who.Role || entry.Spawn != townSpawn || entry.Gold != catalog.PixelMaterialWalletSeed {
			return fmt.Errorf("Pixel material shop requires the bound first-entry purse")
		}
		state, err := readPixelCandidateFatigue(tx, who, day, rules)
		if err != nil {
			return err
		}
		view := PixelCandidateView{Fatigue: state}
		if err := readPixelCandidateExtras(tx, roleKey, &view); err != nil {
			return err
		}
		var prior pixelMaterialReceipt
		receipt := roleKey + "/" + operation
		if replayed, err := tx.Get(pixelMaterialReceipts, receipt, &prior); err != nil {
			return err
		} else if replayed {
			if prior != req || !view.HasMaterialWallet {
				return fmt.Errorf("conflicting or orphaned Pixel material receipt")
			}
			return prepare(view)
		}
		if !view.HasMaterialWallet {
			view.HasMaterialWallet = true
			view.MaterialWallet.Gold = entry.Gold
		}
		cost := uint32(count) * catalog.PixelMaterialPrice
		if cost > view.MaterialWallet.Gold {
			return fmt.Errorf("insufficient Pixel material-shop gold")
		}
		view.MaterialWallet.Gold -= cost
		view.MaterialWallet.Bought[item-2] += count
		if !view.MaterialWallet.valid() {
			return fmt.Errorf("invalid staged Pixel material balance")
		}
		if err := prepare(view); err != nil {
			return err
		}
		if err := tx.Put(pixelMaterialTable, roleKey, view.MaterialWallet); err != nil {
			return err
		}
		if err := tx.Put(pixelMaterialReceipts, receipt, req); err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return
}
