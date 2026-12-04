package storage

import (
	"context"
	"fmt"
	"time"

	"dfolan/internal/db100"
)

const pixelWorldKOTable = "us224_pixel_world_ko_candidate"
const PixelWorldStarterKOHold = 90 * time.Second

type pixelWorldKORecord struct {
	Scene string
	At    time.Time
}

func readPixelWorldKO(tx *db100.Tx, key string) (old pixelWorldKORecord, found bool, err error) {
	found, err = tx.Get(pixelWorldKOTable, key, &old)
	if err == nil && found && (!validLotusID(old.Scene) || old.At.Unix() <= 0) {
		err = fmt.Errorf("invalid 617 trusted knockout receipt")
	}
	return
}

// RecordPixelWorldKO is an isolated scene input, not a socket request. The
// resolver has already computed a lethal contact. No item, XP or fatigue is
// created by this transition.
func (s *Store) RecordPixelWorldKO(ctx context.Context, who PixelFatigueOwner, scene string, now time.Time) error {
	if !validLotusID(scene) || now.Unix() <= 0 {
		return fmt.Errorf("invalid 617 knockout scene")
	}
	key, err := pixelMedicineKey(who)
	if err != nil {
		return err
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		old, found, err := readPixelWorldKO(tx, key)
		if err != nil {
			return err
		}
		if found {
			if old.Scene == scene && now.Equal(old.At) {
				return nil
			}
			if old.Scene == scene || now.Before(old.At.Add(PixelWorldStarterKOHold)) {
				return fmt.Errorf("617 starter is still down from an earlier scene")
			}
		}
		return tx.Put(pixelWorldKOTable, key, pixelWorldKORecord{Scene: scene, At: now.UTC()})
	})
}

// An empty scene checks readiness for a trusted new fight. A nonempty scene
// verifies an already recorded knockout without treating the report as one.
func (s *Store) CheckPixelWorldKO(ctx context.Context, who PixelFatigueOwner, scene string, now time.Time) error {
	key, err := pixelMedicineKey(who)
	if err != nil || now.Unix() <= 0 || (scene != "" && !validLotusID(scene)) {
		return fmt.Errorf("invalid 617 knockout query")
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		old, found, err := readPixelWorldKO(tx, key)
		if err != nil {
			return err
		}
		switch {
		case scene != "" && (!found || old.Scene != scene || now.Before(old.At)):
			return fmt.Errorf("617 knockout has no matching scene witness")
		case scene == "" && found && now.Before(old.At.Add(PixelWorldStarterKOHold)):
			return fmt.Errorf("617 starter is still down")
		}
		return nil
	})
}
