package storage

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"dfolan/internal/db100"
)

const halloweenTicketsTable = "us224_halloween_tickets"
const halloweenTicketsReceipts = "us224_halloween_ticket_receipts"
const MaxHalloweenTickets = 64

func halloweenAccountKey(account int64, season string) (string, error) {
	n, err := strconv.ParseInt(season, 10, 64)
	if account <= 0 || err != nil || n <= 0 || strconv.FormatInt(n, 10) != season {
		return "", fmt.Errorf("invalid Halloween account/season")
	}
	return fmt.Sprintf("%d/%s", account, season), nil
}

func (s *Store) HalloweenTicketBalance(account int64, season string) (uint32, error) {
	key, err := halloweenAccountKey(account, season)
	if err != nil {
		return 0, err
	}
	var count uint32
	_, err = s.db.Get(halloweenTicketsTable, key, &count)
	return count, err
}

// CreditHalloweenTicket is a server-only operation for a verified event
// completion receipt. The client receives a Space 42 balance; there is no
// path for a player's packet to insert tickets or write that balance.
func (s *Store) CreditHalloweenTicket(ctx context.Context, account int64, season, receipt string) (uint32, bool, error) {
	return s.changeHalloweenTicket(ctx, account, season, "credit", receipt, true)
}

// SpendHalloweenTicket is atomic and replay-safe across characters/multiple
// sessions of one account. Use only the server-generated run ID as receipt.
func (s *Store) SpendHalloweenTicket(ctx context.Context, account int64, season, runID string) (uint32, bool, error) {
	return s.changeHalloweenTicket(ctx, account, season, "entry", runID, false)
}

func (s *Store) changeHalloweenTicket(ctx context.Context, account int64, season, prefix, id string, credit bool) (count uint32, applied bool, err error) {
	if err = ctx.Err(); err != nil {
		return
	}
	key, err := halloweenAccountKey(account, season)
	if err != nil {
		return 0, false, err
	}
	if id == "" || len(id) > 100 || strings.Contains(id, "/") {
		return 0, false, fmt.Errorf("invalid Halloween ticket receipt")
	}
	rkey := key + "/" + prefix + "/" + id
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if _, e := tx.Get(halloweenTicketsTable, key, &count); e != nil {
			return e
		}
		if _, exists := tx.Raw(halloweenTicketsReceipts, rkey); exists {
			return nil
		}
		if credit {
			if count >= MaxHalloweenTickets {
				return fmt.Errorf("Halloween ticket balance is full")
			}
			count++
		} else {
			if count == 0 {
				return fmt.Errorf("Halloween ticket required")
			}
			count--
		}
		if e := tx.Put(halloweenTicketsTable, key, count); e != nil {
			return e
		}
		if e := tx.Put(halloweenTicketsReceipts, rkey, true); e != nil {
			return e
		}
		applied = true
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return
}
