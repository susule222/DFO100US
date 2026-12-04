package storage

import "dfolan/internal/db100"

func applyRoomFatigueStateUpdate(tx *db100.Tx, account, id int64, spent uint16, update RoomFatigueStateUpdate) error {
	if spent == 0 || update == nil {
		return nil
	}
	r, ok, err := charRowTx(tx, account, id, true)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoRows
	}
	next, err := update(r.State, spent)
	if err != nil || next == nil {
		return err
	}
	r.State = next
	return tx.Put("characters", idKey(id), r)
}
