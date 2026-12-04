package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const pixelFatigueTable = "us224_pixel_fatigue_candidate"
const pixelFatigueReceiptTable = "us224_pixel_fatigue_receipt_candidate"
const pixelEncounterKillsTable = "us224_pixel_encounter_kills_candidate"

type PixelFatigueOwner struct {
	Account, Role  int64
	Source, Season string
}

func pixelFatigueKey(who PixelFatigueOwner) (string, error) {
	if _, err := lotusKey(who.Account, who.Role, who.Season, who.Source); err != nil ||
		!validLotusID(who.Source[:32]) || !validLotusID(who.Source[32:]) {
		return "", fmt.Errorf("invalid Pixel fatigue scope")
	}
	return who.Source + "/" + who.Season + "/" + idKey(who.Account), nil
}

// ReadPixelFatigue refreshes the isolated account budget using the server day.
func (s *Store) ReadPixelFatigue(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules) (events.PixelFatigue, error) {
	st, _, _, err := s.mutatePixelFatigue(ctx, who, day, rules, "", 0, 0, nil, nil)
	return st, err
}

// SettlePixelKillFatigue is not a wire endpoint. The receipt must come from
// the authoritative Pixel combat settlement, never a monster ID or a count
// advertised by the client. Replaying it cannot charge fatigue twice.
func (s *Store) SettlePixelKillFatigue(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules, killID string) (events.PixelFatigue, bool, error) {
	if !validLotusID(killID) {
		return events.PixelFatigue{}, false, fmt.Errorf("invalid Pixel kill receipt")
	}
	st, _, changed, err := s.mutatePixelFatigue(ctx, who, day, rules, "kill/"+killID, 0, 0, nil, nil)
	return st, changed, err
}

// SettlePixelEncounter consumes a server-validated kill receipt and credits
// the original map spawn's source EXP in the same transaction. The caller
// must attest a kill of this owned instance, not just accept an EVT ID or a
// claimed kill from CMD681. This method is deliberately not a wire route.
func (s *Store) SettlePixelEncounter(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules,
	roster catalog.PixelEncounterCatalog, spawn int, killID string,
) (events.PixelFatigue, bool, error) {
	return s.settlePixelEncounter(ctx, who, day, rules, roster, spawn, killID, nil)
}

// PreparePixelEncounter plans the refresh inside the same isolated commit
// as an already-authorized native scene result. prepare only encodes a
// local buffer; it must not send traffic or call the store.
func (s *Store) PreparePixelEncounter(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules,
	roster catalog.PixelEncounterCatalog, spawn int, killID string, prepare func(PixelCandidateView, bool) error,
) (events.PixelFatigue, bool, error) {
	if prepare == nil {
		return events.PixelFatigue{}, false, fmt.Errorf("missing Pixel result view encoder")
	}
	key, err := pixelMedicineKey(who)
	if err != nil {
		return events.PixelFatigue{}, false, err
	}
	return s.settlePixelEncounter(ctx, who, day, rules, roster, spawn, killID, func(tx *db100.Tx, f events.PixelFatigue, changed bool) error {
		view := PixelCandidateView{Fatigue: f}
		if err := readPixelCandidateExtras(tx, key, &view); err != nil {
			return err
		}
		return prepare(view, changed)
	})
}

func (s *Store) settlePixelEncounter(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules,
	roster catalog.PixelEncounterCatalog, spawn int, killID string, prepare func(*db100.Tx, events.PixelFatigue, bool) error,
) (events.PixelFatigue, bool, error) {
	if !validLotusID(killID) || spawn < 0 || spawn >= len(roster.Spawns) || len(roster.Spawns) != 191 || len(roster.Monsters) != 26 {
		return events.PixelFatigue{}, false, fmt.Errorf("invalid Pixel encounter receipt")
	}
	id := roster.Spawns[spawn].Monster
	monster, ok := roster.Monsters[id]
	if !ok || monster.ID != id || monster.EXP == 0 {
		return events.PixelFatigue{}, false, fmt.Errorf("missing Pixel encounter definition")
	}
	st, _, changed, err := s.mutatePixelFatigue(ctx, who, day, rules, "kill/"+killID, 0, monster.EXP, nil, prepare)
	return st, changed, err
}

// UsePixelFatiguePotion changes the character bag and account event budget
// under a single transaction. A failed bag write leaves the budget and the
// server operation ID untouched, allowing a safe retry.
func (s *Store) UsePixelFatiguePotion(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules,
	operationID string, sourceItem catalog.ScriptRecord, consume func(Character, catalog.LootItem) (json.RawMessage, error),
) (events.PixelFatigue, Character, bool, error) {
	return s.usePixelFatiguePotion(ctx, who, day, rules, operationID, sourceItem, consume, nil)
}

// PreparePixelFatiguePotion encodes the native views in the same transaction
// that consumes the original ordinary-bag item and refills activity fatigue.
// No packets may be sent from prepare; encoding failure rolls everything back.
func (s *Store) PreparePixelFatiguePotion(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules,
	operationID string, sourceItem catalog.ScriptRecord, consume func(Character, catalog.LootItem) (json.RawMessage, error),
	prepare func(Character, PixelCandidateView, bool) error,
) (Character, bool, error) {
	if prepare == nil {
		return Character{}, false, fmt.Errorf("missing 617 fatigue item view encoder")
	}
	key, err := pixelMedicineKey(who)
	if err != nil {
		return Character{}, false, err
	}
	var saved Character
	_, _, applied, err := s.usePixelFatiguePotion(ctx, who, day, rules, operationID, sourceItem, consume,
		func(tx *db100.Tx, fatigue events.PixelFatigue, changed bool) error {
			role, ok, err := charRowTx(tx, who.Account, who.Role, true)
			if err != nil {
				return err
			}
			if !ok || role.ConfigVersion != who.Source {
				return fmt.Errorf("invalid 617 fatigue item view scope")
			}
			saved, err = role.character()
			if err != nil {
				return err
			}
			view := PixelCandidateView{Fatigue: fatigue}
			if err := readPixelCandidateExtras(tx, key, &view); err != nil {
				return err
			}
			return prepare(saved, view, changed)
		})
	if err != nil {
		return Character{}, false, err
	}
	return saved, applied, nil
}

func (s *Store) usePixelFatiguePotion(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules,
	operationID string, sourceItem catalog.ScriptRecord, consume func(Character, catalog.LootItem) (json.RawMessage, error),
	prepare func(*db100.Tx, events.PixelFatigue, bool) error,
) (events.PixelFatigue, Character, bool, error) {
	if !validLotusID(operationID) || consume == nil {
		return events.PixelFatigue{}, Character{}, false, fmt.Errorf("invalid Pixel potion receipt")
	}
	item, recovery, err := catalog.ParsePixelFatiguePotion(sourceItem)
	if err != nil {
		return events.PixelFatigue{}, Character{}, false, err
	}
	return s.mutatePixelFatigue(ctx, who, day, rules, "potion/"+operationID, recovery, 0, func(c Character) (json.RawMessage, error) {
		return consume(c, item)
	}, prepare)
}

func (s *Store) mutatePixelFatigue(ctx context.Context, who PixelFatigueOwner, day string, rules catalog.LegacyPixelRules,
	receipt string, recovery uint16, killEXP uint32, consume func(Character) (json.RawMessage, error),
	prepare func(*db100.Tx, events.PixelFatigue, bool) error,
) (st events.PixelFatigue, c Character, applied bool, err error) {
	key, err := pixelFatigueKey(who)
	if err != nil {
		return st, c, false, err
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, ok, err := charRowTx(tx, who.Account, who.Role, true)
		if err != nil {
			return err
		}
		if !ok || row.ConfigVersion != who.Source {
			return fmt.Errorf("invalid Pixel fatigue character or source")
		}
		if _, err = tx.Get(pixelFatigueTable, key, &st); err != nil {
			return err
		}
		before := st
		if err = st.MoveDay(rules, day); err != nil {
			return err
		}
		if receipt != "" {
			// Keep receipts for the season: replay after reset must not spend
			// another day's budget or consume a second item.
			receiptKey := key + "/" + receipt
			if _, exists := tx.Raw(pixelFatigueReceiptTable, receiptKey); !exists {
				if consume == nil {
					err = st.SpendKill(rules)
					if err == nil {
						if uint64(killEXP) > math.MaxUint64-st.TotalEXP {
							err = fmt.Errorf("Pixel EXP overflow")
						} else {
							st.TotalEXP += uint64(killEXP)
						}
					}
				} else {
					err = st.CreditPotion(rules, recovery)
					if err == nil {
						c, err = row.character()
						if err == nil {
							row.State, err = consume(c)
						}
						if err == nil && !json.Valid(row.State) {
							err = fmt.Errorf("invalid Pixel potion bag state")
						}
						if err == nil {
							err = tx.Put("characters", idKey(who.Role), row)
							c.State = row.State
						}
					}
				}
				if err != nil {
					return err
				}
				if killEXP != 0 {
					// Only source encounters reach this branch. Budget-only
					// receipts, potions and pre-existing receipts never qualify.
					roleKey, err := pixelMedicineKey(who)
					if err != nil {
						return err
					}
					var kills uint32
					if _, err := tx.Get(pixelEncounterKillsTable, roleKey, &kills); err != nil {
						return err
					}
					if kills == math.MaxUint32 {
						return fmt.Errorf("Pixel encounter kill counter overflow")
					}
					if err := tx.Put(pixelEncounterKillsTable, roleKey, kills+1); err != nil {
						return err
					}
				}
				if err = tx.Put(pixelFatigueReceiptTable, receiptKey, who.Role); err != nil {
					return err
				}
				applied = true
			}
		}
		if prepare != nil {
			if err := prepare(tx, st, applied); err != nil {
				return err
			}
		}
		if before == st {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return tx.Put(pixelFatigueTable, key, st)
	})
	if err != nil {
		return events.PixelFatigue{}, Character{}, false, err
	}
	return
}
