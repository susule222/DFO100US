package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"dfolan/internal/db100"
)

const halloweenCoinTable = "us224_halloween_exchange"
const halloweenCoinDrops = "us224_halloween_coin_drops"
const halloweenPurchases = "us224_halloween_exchange_receipts"
const HalloweenBossCoinAmount uint32 = 10

var (
	ErrHalloweenInsufficientCoins = errors.New("insufficient Halloween account currency")
	ErrHalloweenExchangeLimit     = errors.New("Halloween exchange limit reached")
)

type HalloweenExchangeState struct {
	Coins  uint32                       `json:"coins"`
	Counts map[string]map[uint32]uint32 `json:"counts,omitempty"`
}

func (s *Store) HalloweenExchangeBalance(account int64, season string) (HalloweenExchangeState, error) {
	var state HalloweenExchangeState
	key, err := halloweenAccountKey(account, season)
	if err != nil {
		return state, err
	}
	_, err = s.db.Get(halloweenCoinTable, key, &state)
	return state, err
}

func checkHalloweenCharacter(tx *db100.Tx, account, character int64, version string) (Character, error) {
	if account <= 0 || character <= 0 || len(version) != 64 {
		return Character{}, fmt.Errorf("invalid Halloween character")
	}
	row, ok, err := charRowTx(tx, account, character, true)
	if err != nil {
		return Character{}, err
	}
	if !ok {
		return Character{}, ErrNoRows
	}
	if row.ConfigVersion != version {
		return Character{}, fmt.Errorf("Halloween character source mismatch")
	}
	return row.character()
}

// CreditHalloweenBossCoin is called only after the run-owned scene drop has
// passed loot validation. The same paid run can credit its one coin stack once.
func (s *Store) CreditHalloweenBossCoin(ctx context.Context, account, character int64, version, season, run string, object uint32) (balance uint32, applied bool, err error) {
	key, err := halloweenAccountKey(account, season)
	if err != nil {
		return 0, false, err
	}
	if run == "" || len(run) > 100 || strings.Contains(run, "/") || object == 0 {
		return 0, false, fmt.Errorf("invalid Halloween coin pickup receipt")
	}
	dropKey := key + "/" + run
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if _, e := checkHalloweenCharacter(tx, account, character, version); e != nil {
			return e
		}
		if _, paid := tx.Raw(halloweenTicketsReceipts, key+"/entry/"+run); !paid {
			return fmt.Errorf("Halloween coin drop has no matching paid run")
		}
		var state HalloweenExchangeState
		if _, e := tx.Get(halloweenCoinTable, key, &state); e != nil {
			return e
		}
		balance = state.Coins
		var prior uint32
		if seen, e := tx.Get(halloweenCoinDrops, dropKey, &prior); e != nil {
			return e
		} else if seen {
			if prior != object {
				return fmt.Errorf("Halloween coin already credited for this run")
			}
			return nil
		}
		if state.Coins > math.MaxInt32-HalloweenBossCoinAmount {
			return fmt.Errorf("Halloween coin balance exceeds space capacity")
		}
		state.Coins += HalloweenBossCoinAmount
		if e := tx.Put(halloweenCoinTable, key, state); e != nil {
			return e
		}
		if e := tx.Put(halloweenCoinDrops, dropKey, object); e != nil {
			return e
		}
		balance, applied = state.Coins, true
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return balance, applied, nil
}

type HalloweenExchangeOrder struct {
	Template, Quantity, UnitPrice, Maximum uint32
	// Cycle is "season" for accumulate, YYYY-MM-DD (server weekly reset
	// date) for weekly, or empty for an unlimited item.
	Cycle, Receipt string
}

func (s *Store) CommitHalloweenExchange(
	ctx context.Context, account, character int64, version, season string, order HalloweenExchangeOrder,
	grant func(Character, uint32) (json.RawMessage, error),
) (role Character, state HalloweenExchangeState, applied bool, err error) {
	key, err := halloweenAccountKey(account, season)
	if err != nil {
		return role, state, false, err
	}
	if order.Template < 10338088 || order.Template > 10338097 || order.Quantity == 0 || order.Quantity > 1000 ||
		order.UnitPrice == 0 || order.UnitPrice > 4 || order.Receipt == "" || len(order.Receipt) > 100 ||
		strings.Contains(order.Receipt, "/") || (order.Maximum == 0) != (order.Cycle == "") || grant == nil {
		return role, state, false, fmt.Errorf("invalid Halloween exchange order")
	}
	if order.Cycle != "" && order.Cycle != "season" {
		if _, e := time.Parse(time.DateOnly, order.Cycle); e != nil {
			return role, state, false, fmt.Errorf("invalid Halloween exchange cycle")
		}
	}
	cost := order.UnitPrice * order.Quantity
	rkey := fmt.Sprintf("%s/%d/%s", key, character, order.Receipt)
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		role, err = checkHalloweenCharacter(tx, account, character, version)
		if err != nil {
			return err
		}
		if _, e := tx.Get(halloweenCoinTable, key, &state); e != nil {
			return e
		}
		if _, exists := tx.Raw(halloweenPurchases, rkey); exists {
			return nil
		}
		used := state.Counts[order.Cycle][order.Template]
		if order.Maximum > 0 && (used >= order.Maximum || order.Quantity > order.Maximum-used) {
			return ErrHalloweenExchangeLimit
		}
		if state.Coins < cost {
			return ErrHalloweenInsufficientCoins
		}
		remaining := state.Coins - cost
		next, e := grant(role, remaining)
		if e != nil {
			return e
		}
		if !json.Valid(next) {
			return fmt.Errorf("invalid Halloween exchange inventory state")
		}
		row, ok, e := charRowTx(tx, account, character, true)
		if e != nil {
			return e
		}
		if !ok {
			return ErrNoRows
		}
		row.State = next
		if e = tx.Put("characters", idKey(character), row); e != nil {
			return e
		}
		state.Coins = remaining
		if order.Maximum > 0 {
			if state.Counts == nil {
				state.Counts = map[string]map[uint32]uint32{}
			}
			if state.Counts[order.Cycle] == nil {
				state.Counts[order.Cycle] = map[uint32]uint32{}
			}
			state.Counts[order.Cycle][order.Template] = used + order.Quantity
		}
		if e = tx.Put(halloweenCoinTable, key, state); e != nil {
			return e
		}
		if e = tx.Put(halloweenPurchases, rkey, order); e != nil {
			return e
		}
		role.State, applied = next, true
		return nil
	})
	if err != nil {
		return Character{}, HalloweenExchangeState{}, false, err
	}
	return role, state, applied, nil
}
