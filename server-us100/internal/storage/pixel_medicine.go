package storage

import (
	"context"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const pixelMedicineTable = "us224_pixel_medicine_candidate"
const pixelMedicineReceipts = "us224_pixel_medicine_candidate_receipts"

func pixelMedicineKey(who PixelFatigueOwner) (string, error) {
	if _, err := lotusKey(who.Account, who.Role, who.Season, who.Source); err != nil ||
		!validLotusID(who.Source[:32]) || !validLotusID(who.Source[32:]) {
		return "", fmt.Errorf("invalid Pixel medicine scope")
	}
	// Candidate ownership is role-scoped; a native cross-character stock
	// policy has not been established.
	return who.Source + "/" + who.Season + "/" + idKey(who.Account) + "/" + idKey(who.Role), nil
}

func validatePixelMedicineRole(ctx context.Context, tx *db100.Tx, who PixelFatigueOwner) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	char, ok, err := charRowTx(tx, who.Account, who.Role, true)
	if err != nil {
		return err
	}
	if !ok || char.ConfigVersion != who.Source {
		return fmt.Errorf("Pixel medicine character/source mismatch")
	}
	return nil
}

// SeedPixelBattleMedicine is for an authoritative isolated battle fixture,
// not client input. It never replaces an existing state.
func (s *Store) SeedPixelBattleMedicine(ctx context.Context, who PixelFatigueOwner, r catalog.PixelMedicineRules,
	tier uint8, hp, maxHP uint32, stock uint16, now time.Time,
) error {
	key, err := pixelMedicineKey(who)
	if err != nil {
		return err
	}
	st, err := events.StartPixelMedicine(r, tier, hp, maxHP, stock, now)
	if err != nil {
		return err
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		if _, found := tx.Raw(pixelMedicineTable, key); found {
			return fmt.Errorf("Pixel medicine already seeded")
		}
		return tx.Put(pixelMedicineTable, key, st)
	})
}

// ApplyPixelBattleMedicine commits the local stock, local HP/timer and
// server-owned operation receipt atomically. It never writes the regular
// character record, and it is not registered with a network dispatcher.
func (s *Store) ApplyPixelBattleMedicine(ctx context.Context, who PixelFatigueOwner, r catalog.PixelMedicineRules,
	operation string, refill bool, localItem uint16, now time.Time,
) (events.PixelMedicine, bool, error) {
	return s.applyPixelBattleMedicine(ctx, who, r, operation, refill, localItem, now, nil)
}

// PixelCandidateView is a consistent isolated activity read, not ordinary
// character progress or authoritative live combat state.
type PixelCandidateView struct {
	Fatigue           events.PixelFatigue
	Medicine          events.PixelMedicine
	HasMedicine       bool
	Weapon            uint16
	HasWeapon         bool
	EncounterKills    uint32 // role/season; no backfill from fatigue-only or older receipts
	HasKillReward     bool   // tracked by the isolated source reward outbox
	MaterialWallet    PixelMaterialWallet
	HasMaterialWallet bool
	GoblinMaterial    uint16 // authored local ID 14; not ordinary character inventory
}

func readPixelCandidateFatigue(tx *db100.Tx, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules) (out events.PixelFatigue, err error) {
	key, err := pixelFatigueKey(who)
	if err != nil {
		return out, err
	}
	if _, err = tx.Get(pixelFatigueTable, key, &out); err != nil {
		return out, err
	}
	if err := out.MoveDay(rules, day); err != nil {
		return out, err
	}
	return out, nil
}

// ReadPixelCandidateView projects the trusted day onto a copy. Opening or
// refreshing a window never seeds a character, spends fatigue or writes a day.
func (s *Store) ReadPixelCandidateView(ctx context.Context, who PixelFatigueOwner, day string,
	rules catalog.LegacyPixelRules,
) (PixelCandidateView, error) {
	key, err := pixelMedicineKey(who)
	if err != nil {
		return PixelCandidateView{}, err
	}
	var out PixelCandidateView
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		out.Fatigue, err = readPixelCandidateFatigue(tx, who, day, rules)
		if err != nil {
			return err
		}
		return readPixelCandidateExtras(tx, key, &out)
	})
	if err != nil {
		return PixelCandidateView{}, err
	}
	return out, nil
}

// ApplyPixelBattleMedicineWithView prepares the readback from the same
// proposed commit. prepare is a local encoder: it cannot send anything or
// call storage while the transaction is running. Replays prepare from the
// latest view with applied=false so the client does not heal twice.
func (s *Store) ApplyPixelBattleMedicineWithView(ctx context.Context, who PixelFatigueOwner,
	fatigue catalog.LegacyPixelRules, r catalog.PixelMedicineRules, day, operation string, refill bool, localItem uint16, now time.Time,
	prepare func(PixelCandidateView, bool) error,
) (bool, error) {
	if prepare == nil {
		return false, fmt.Errorf("missing Pixel medicine readback encoder")
	}
	key, err := pixelMedicineKey(who)
	if err != nil {
		return false, err
	}
	_, applied, err := s.applyPixelBattleMedicine(ctx, who, r, operation, refill, localItem, now,
		func(tx *db100.Tx, medicine events.PixelMedicine, applied bool) error {
			state, err := readPixelCandidateFatigue(tx, who, day, fatigue)
			if err != nil {
				return err
			}
			view := PixelCandidateView{Fatigue: state}
			if err := readPixelCandidateExtras(tx, key, &view); err != nil {
				return err
			}
			view.Medicine, view.HasMedicine = medicine, true
			return prepare(view, applied)
		})
	return applied, err
}

func (s *Store) applyPixelBattleMedicine(ctx context.Context, who PixelFatigueOwner, r catalog.PixelMedicineRules,
	operation string, refill bool, localItem uint16, now time.Time, prepare func(*db100.Tx, events.PixelMedicine, bool) error,
) (st events.PixelMedicine, applied bool, err error) {
	key, err := pixelMedicineKey(who)
	if err != nil || !validLotusID(operation) || !r.MatchesStock() {
		return st, false, fmt.Errorf("invalid Pixel medicine scope, receipt or source")
	}
	claim := struct {
		Refill    bool
		LocalItem uint16
	}{refill, localItem}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		if found, err := tx.Get(pixelMedicineTable, key, &st); err != nil || !found {
			if err == nil {
				err = fmt.Errorf("missing authoritative Pixel battle vitals")
			}
			return err
		}
		var prior = claim
		receiptKey := key + "/" + operation
		if exists, err := tx.Get(pixelMedicineReceipts, receiptKey, &prior); err != nil {
			return err
		} else if exists {
			if prior != claim {
				return fmt.Errorf("conflicting Pixel medicine receipt")
			}
			if prepare != nil {
				return prepare(tx, st, false)
			}
			return nil
		}
		if err := st.ApplyPotion(r, refill, localItem, now); err != nil {
			return err
		}
		if prepare != nil {
			if err := prepare(tx, st, true); err != nil {
				return err
			}
		}
		if err := tx.Put(pixelMedicineTable, key, st); err != nil {
			return err
		}
		if err := tx.Put(pixelMedicineReceipts, receiptKey, claim); err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err != nil {
		return events.PixelMedicine{}, false, err
	}
	return
}
