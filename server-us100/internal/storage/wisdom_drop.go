package storage

import (
	"context"
	"encoding/json"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const wisdomReplayDropTable = "us224_wisdom_replay_material_drop"

type WisdomReplayDrop struct {
	Object, Template, Amount uint32
	PickedInto               uint16 // zero means still on the ground
}

func (d WisdomReplayDrop) valid(object uint32) bool {
	return object > 0 && object < 65534 && d.Object == object && d.Template == catalog.WisdomCrystalFragment && d.Amount == 1
}

func wisdomDropOwner(tx *db100.Tx, scope events.WisdomTerminalScope) (characterRow, string, error) {
	row, ok, err := charRowTx(tx, scope.Account, scope.Role, true)
	if err != nil {
		return row, "", err
	}
	if !ok || row.ConfigVersion != scope.Source {
		return row, "", fmt.Errorf("Wisdom drop owner or source mismatch")
	}
	return row, fmt.Sprintf("%d/%d/%s", scope.Account, scope.Role, scope.Run), nil
}

// StageWisdomReplayFragment puts one explicit replay item on the ground.
// Calling it chooses a fixture amount, not a native roll or a guaranteed
// clear award. It is deliberately not called by the world gateway.
func (s *Store) StageWisdomReplayFragment(ctx context.Context, spec catalog.WisdomFragmentSpec,
	clear events.WisdomTerminalClear, object uint32,
) (out WisdomReplayDrop, err error) {
	scope, pillar, fixture, ok := clear.Facts()
	if !ok || !scope.Matches(spec.Source()) || !clear.ValidGroundObject(object) || pillar == fixture {
		return out, fmt.Errorf("invalid Wisdom fragment scene")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, key, err := wisdomDropOwner(tx, scope)
		if err != nil {
			return err
		}
		var committed wisdomReplayClearReceipt
		found, err := tx.Get(wisdomReplayClearTable, key, &committed)
		if err != nil {
			return err
		}
		if !found || committed != (wisdomReplayClearReceipt{scope.Source, scope.Room, pillar, fixture}) {
			return fmt.Errorf("Wisdom fragment has no matching settled run")
		}
		out, _, err = stageWisdomReplayFragmentTx(tx, key, object)
		return err
	})
	if err != nil {
		return WisdomReplayDrop{}, err
	}
	return out, nil
}

func stageWisdomReplayFragmentTx(tx *db100.Tx, key string, object uint32) (out WisdomReplayDrop, staged bool, err error) {
	found, err := tx.Get(wisdomReplayDropTable, key, &out)
	if err != nil {
		return out, false, err
	}
	if found {
		if !out.valid(object) {
			return out, false, fmt.Errorf("Wisdom fragment scene already assigned")
		}
		return out, false, nil
	}
	out = WisdomReplayDrop{Object: object, Template: catalog.WisdomCrystalFragment, Amount: 1}
	err = tx.Put(wisdomReplayDropTable, key, out)
	return out, err == nil, err
}

// PrepareWisdomReplayClearAndFragment records the paid-run terminal proof and
// a single explicit material fixture as one operation. A failed scene encoder
// commits neither. This is neither a loot roll nor a live drop dispatcher.
func (s *Store) PrepareWisdomReplayClearAndFragment(ctx context.Context, admission catalog.WisdomAdmissionSpec,
	spec catalog.WisdomFragmentSpec, clear events.WisdomTerminalClear, object uint32,
	encode func(WisdomReplayDrop) error,
) (bool, error) {
	scope, _, _, ok := clear.Facts()
	if !ok || !scope.Matches(spec.Source()) || !clear.ValidGroundObject(object) || encode == nil {
		return false, fmt.Errorf("invalid Wisdom combined terminal drop")
	}
	var announced bool
	_, err := s.prepareWisdomReplayClear(ctx, admission, clear, func(tx *db100.Tx, key string) error {
		out, staged, err := stageWisdomReplayFragmentTx(tx, key, object)
		if err != nil || !staged {
			return err
		}
		if err := encode(out); err != nil {
			return err
		}
		announced = true
		return nil
	})
	return announced && err == nil, err
}

// PickupWisdomReplayFragment stores the inventory update and removal of the
// exact owned ground object atomically. Failed insertion leaves it on the
// ground; a successful retry is a read, not another award.
func (s *Store) PickupWisdomReplayFragment(ctx context.Context, spec catalog.WisdomFragmentSpec,
	scope events.WisdomTerminalScope, object uint32,
	grant func(Character, catalog.LootItem, uint32) (json.RawMessage, uint16, error),
) (role Character, out WisdomReplayDrop, applied bool, err error) {
	if !scope.Matches(spec.Source()) || object == 0 || grant == nil {
		return role, out, false, fmt.Errorf("invalid Wisdom fragment pickup")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, key, err := wisdomDropOwner(tx, scope)
		if err != nil {
			return err
		}
		found, err := tx.Get(wisdomReplayDropTable, key, &out)
		if err != nil {
			return err
		}
		if !found || !out.valid(object) {
			return fmt.Errorf("no matching owned Wisdom fragment")
		}
		role, err = row.character()
		if err != nil || out.PickedInto != 0 {
			return err
		}
		next, slot, err := grant(role, spec.Item(), out.Amount)
		if err != nil {
			return err
		}
		if slot == 0 || !json.Valid(next) {
			return fmt.Errorf("invalid Wisdom fragment inventory insertion")
		}
		row.State, role.State, out.PickedInto = next, next, slot
		if err := tx.Put("characters", idKey(scope.Role), row); err != nil {
			return err
		}
		if err := tx.Put(wisdomReplayDropTable, key, out); err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err != nil {
		return Character{}, WisdomReplayDrop{}, false, err
	}
	return
}
