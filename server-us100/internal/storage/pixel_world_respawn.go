package storage

import (
	"context"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const pixelWorldRespawnTable = "us224_pixel_world_respawn_candidate"
const pixelWorldMaterialTable = "us224_pixel_world_material_candidate"

func pixelWorldSpawnKey(who PixelFatigueOwner, spawn int) (string, error) {
	base, err := pixelMedicineKey(who)
	if err != nil || spawn < 0 || spawn >= 191 {
		return "", fmt.Errorf("invalid Pixel world spawn scope")
	}
	return fmt.Sprintf("%s/%d", base, spawn), nil
}

// CheckPixelWorldSpawn is read-only. The final check also runs inside the
// KO transaction so that two separately prepared scenes cannot both credit
// the same source spawn during its cooldown.
func (s *Store) CheckPixelWorldSpawn(ctx context.Context, who PixelFatigueOwner, spawn int, at time.Time) error {
	key, err := pixelWorldSpawnKey(who, spawn)
	if err != nil || at.UnixMilli() <= 0 {
		return fmt.Errorf("invalid Pixel world spawn clock")
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		role, ok, err := charRowTx(tx, who.Account, who.Role, true)
		if err != nil {
			return err
		}
		if !ok || role.ConfigVersion != who.Source {
			return fmt.Errorf("invalid Pixel world spawn owner")
		}
		return checkPixelRespawnTx(tx, key, at)
	})
}

func checkPixelRespawnTx(tx *db100.Tx, key string, started time.Time) error {
	var readyMS int64
	found, err := tx.Get(pixelWorldRespawnTable, key, &readyMS)
	if err != nil {
		return err
	}
	if found && (readyMS <= 0 || started.UnixMilli() < readyMS) {
		return fmt.Errorf("Pixel world spawn has not refreshed")
	}
	return nil
}

// PreparePixelWorldEncounter expects times from the owning scene, never from
// a packet. Save the original spawn cooldown, EXP, fatigue, objective and
// receipt atomically and before sending any projected view.
func (s *Store) PreparePixelWorldEncounter(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules,
	roster catalog.PixelEncounterCatalog, spawn int, killID string, started, defeated, reported time.Time,
	prepare func(PixelCandidateView, bool) error,
) (events.PixelFatigue, bool, error) {
	return s.preparePixelWorldEncounter(ctx, who, day, rules, roster, spawn, killID, started, defeated, reported, catalog.PixelGoblinMaterial{}, prepare)
}

// PreparePixelWorldMaterialEncounter is for a material outcome witnessed by
// the owning server scene. A packet or a bare KO must use the no-material
// path. The same KO receipt guards both the kill and its material.
func (s *Store) PreparePixelWorldMaterialEncounter(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules,
	roster catalog.PixelEncounterCatalog, spawn int, killID string, started, defeated, reported time.Time,
	material catalog.PixelGoblinMaterial, prepare func(PixelCandidateView, bool) error,
) (events.PixelFatigue, bool, error) {
	if _, _, _, ok := material.Stack(); !ok {
		return events.PixelFatigue{}, false, fmt.Errorf("invalid 617 material proof")
	}
	return s.preparePixelWorldEncounter(ctx, who, day, rules, roster, spawn, killID, started, defeated, reported, material, prepare)
}

func (s *Store) preparePixelWorldEncounter(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules,
	roster catalog.PixelEncounterCatalog, spawn int, killID string, started, defeated, reported time.Time,
	material catalog.PixelGoblinMaterial, prepare func(PixelCandidateView, bool) error,
) (events.PixelFatigue, bool, error) {
	key, err := pixelWorldSpawnKey(who, spawn)
	if err != nil || prepare == nil || spawn >= len(roster.Spawns) ||
		started.UnixMilli() <= 0 || !defeated.After(started) || reported.Before(defeated) {
		return events.PixelFatigue{}, false, fmt.Errorf("invalid Pixel world encounter proof timing")
	}
	roleKey, err := pixelMedicineKey(who)
	if err != nil {
		return events.PixelFatigue{}, false, err
	}
	m, ok := roster.Monsters[roster.Spawns[spawn].Monster]
	if !ok || m.RespawnMS == 0 || m.RespawnMS > 86400000 {
		return events.PixelFatigue{}, false, fmt.Errorf("missing Pixel world spawn delay")
	}
	_, quantity, limit, credit := material.Stack()
	if credit && (m.ID != catalog.PixelGoblinTemplate || roster.Spawns[spawn].Monster != catalog.PixelGoblinTemplate) {
		return events.PixelFatigue{}, false, fmt.Errorf("617 material does not match the defeated template")
	}
	readyMS := defeated.Add(time.Duration(m.RespawnMS) * time.Millisecond).UnixMilli()
	return s.settlePixelEncounter(ctx, who, day, rules, roster, spawn, killID, func(tx *db100.Tx, fatigue events.PixelFatigue, applied bool) error {
		if applied {
			if err := checkPixelRespawnTx(tx, key, started); err != nil {
				return err
			}
			if err := tx.Put(pixelWorldRespawnTable, key, readyMS); err != nil {
				return err
			}
		}
		view := PixelCandidateView{Fatigue: fatigue}
		if err := readPixelCandidateExtras(tx, roleKey, &view); err != nil {
			return err
		}
		if applied && credit {
			if uint32(view.GoblinMaterial)+uint32(quantity) > uint32(limit) {
				return fmt.Errorf("617 material would exceed the authored stack limit")
			}
			view.GoblinMaterial += quantity
			if err := tx.Put(pixelWorldMaterialTable, roleKey, view.GoblinMaterial); err != nil {
				return err
			}
		}
		return prepare(view, applied)
	})
}
