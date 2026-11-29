package storage

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"dfolan/internal/db100"
)

const dungeonDailyCollection = "character_dungeon_daily"

// ErrDungeonDailyLimitReached is returned when a character has exhausted their
// allowed entries for a daily-limited dungeon on the current reset day.
var ErrDungeonDailyLimitReached = errors.New("dungeon daily entry limit reached")

type dungeonDailyRow struct {
	CharacterID int64  `json:"character_id"`
	DungeonID   uint32 `json:"dungeon_id"`
	Day         string `json:"day"`
	Used        int    `json:"used"`
	UpdatedAt   string `json:"updated_at"`
}

func dungeonDailyKey(charID int64, dungeonID uint32) string {
	return idKey(charID) + "/" + strconv.FormatUint(uint64(dungeonID), 10)
}

func loadDungeonDailyTx(tx *db100.Tx, account, charID int64, dungeonID uint32, day string) (dungeonDailyRow, bool, error) {
	var r dungeonDailyRow
	if _, ok, e := charRowTx(tx, account, charID, false); e != nil {
		return r, false, e
	} else if !ok {
		return r, false, ErrNoRows
	}
	found, e := tx.Get(dungeonDailyCollection, dungeonDailyKey(charID, dungeonID), &r)
	if e != nil {
		return r, false, e
	}
	if !found {
		return dungeonDailyRow{CharacterID: charID, DungeonID: dungeonID, Day: day, Used: 0}, false, nil
	}
	if day > r.Day {
		r.Day = day
		r.Used = 0
	}
	return r, true, nil
}

// LoadDungeonDailyUsed returns how many times charID entered dungeonID on day.
func (s *Store) LoadDungeonDailyUsed(ctx context.Context, account, charID int64, dungeonID uint32, day string) (uint16, error) {
	if s == nil || s.db == nil || day == "" || dungeonID == 0 {
		return 0, fmt.Errorf("invalid daily dungeon lookup")
	}
	var used uint16
	e := s.db.Mutate(func(tx *db100.Tx) error {
		r, _, e := loadDungeonDailyTx(tx, account, charID, dungeonID, day)
		if e != nil {
			return e
		}
		if r.Used > 0 {
			used = uint16(r.Used)
		}
		return nil
	})
	return used, e
}

// ConsumeDungeonDailyEntry atomically validates and increments daily entry usage.
func (s *Store) ConsumeDungeonDailyEntry(ctx context.Context, account, charID int64, dungeonID uint32, day string, limit uint16) (uint16, error) {
	if s == nil || s.db == nil || day == "" || dungeonID == 0 || limit == 0 {
		return 0, fmt.Errorf("invalid daily dungeon consumption")
	}
	var used uint16
	e := s.db.Mutate(func(tx *db100.Tx) error {
		r, _, e := loadDungeonDailyTx(tx, account, charID, dungeonID, day)
		if e != nil {
			return e
		}
		if r.Used >= int(limit) {
			return ErrDungeonDailyLimitReached
		}
		r.Used++
		r.UpdatedAt = nowStamp()
		if e = tx.Put(dungeonDailyCollection, dungeonDailyKey(charID, dungeonID), r); e != nil {
			return e
		}
		used = uint16(r.Used)
		return nil
	})
	return used, e
}
