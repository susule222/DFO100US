package storage

import (
	"context"
	"dfolan/internal/db100"
	"errors"
)

const (
	accountCharacterSlotsTable = "account_character_slots"

	// Client character slot capacity bounds verified from DFO_unpacked.exe:
	//   - Base slots = 23 (0x1410a9c3e / 0x1410a9dac)
	//   - Max purchasable expansion kits = 77 (0x143a735b0)
	//   - Combined cap = 100
	DefaultBaseCharacterSlots    = 23
	MaxPurchasableCharacterSlots = 77
	MaxTotalCharacterSlots       = 100
)

type accountCharacterSlotRecord struct {
	Expanded  int    `json:"expanded"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// IsCharacterSlotExpandTemplate reports whether tpl is a Character Slot
// Extension Kit grant token (2660239 Cera Shop / Event kit or 590701111 Express kit).
func IsCharacterSlotExpandTemplate(tpl uint32) bool {
	return tpl == 2660239 || tpl == 590701111
}

// AccountExpandedCharacterSlots returns the number of purchased/unlocked bonus
// character slots persisted for account.
func (s *Store) AccountExpandedCharacterSlots(account int64) (int, error) {
	if account <= 0 {
		return 0, errors.New("invalid account")
	}
	var rec accountCharacterSlotRecord
	ok, err := s.db.Get(accountCharacterSlotsTable, idKey(account), &rec)
	if err != nil {
		return 0, err
	}
	if !ok || rec.Expanded < 0 {
		return 0, nil
	}
	return rec.Expanded, nil
}

// AccountCharacterCapacity returns baseSlots + expanded slots, clamping
// expanded additions to MaxTotalCharacterSlots unless baseSlots itself exceeds it.
func (s *Store) AccountCharacterCapacity(account int64, baseSlots int) (int, error) {
	if baseSlots < 1 {
		baseSlots = DefaultBaseCharacterSlots
	}
	expanded, err := s.AccountExpandedCharacterSlots(account)
	if err != nil {
		return 0, err
	}
	if expanded <= 0 {
		return baseSlots, nil
	}
	total := baseSlots + expanded
	if total > MaxTotalCharacterSlots {
		total = max(baseSlots, MaxTotalCharacterSlots)
	}
	return total, nil
}

func expandAccountCharacterSlotsTx(tx *db100.Tx, account int64, baseSlots, delta int) (total int, expanded int, err error) {
	if account <= 0 || delta <= 0 {
		return 0, 0, errors.New("invalid character slot expansion request")
	}
	if baseSlots < 1 {
		baseSlots = DefaultBaseCharacterSlots
	}
	var rec accountCharacterSlotRecord
	if _, err = tx.Get(accountCharacterSlotsTable, idKey(account), &rec); err != nil {
		return 0, 0, err
	}
	if rec.Expanded < 0 {
		rec.Expanded = 0
	}
	curTotal := baseSlots + rec.Expanded
	if curTotal+delta > MaxTotalCharacterSlots || (baseSlots <= DefaultBaseCharacterSlots && rec.Expanded+delta > MaxPurchasableCharacterSlots) {
		return 0, 0, errors.New("character slots already at maximum")
	}
	rec.Expanded += delta
	rec.UpdatedAt = nowStamp()
	if err = tx.Put(accountCharacterSlotsTable, idKey(account), rec); err != nil {
		return 0, 0, err
	}
	return baseSlots + rec.Expanded, rec.Expanded, nil
}

// ExpandAccountCharacterSlots atomically increases an account's unlocked character
// slot count by delta, refusing if the total would exceed 100 (or +77 purchased).
func (s *Store) ExpandAccountCharacterSlots(ctx context.Context, account int64, baseSlots, delta int) (total int, expanded int, err error) {
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		var e error
		total, expanded, e = expandAccountCharacterSlotsTx(tx, account, baseSlots, delta)
		return e
	})
	return total, expanded, err
}
