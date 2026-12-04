package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"

	"dfolan/internal/db100"
)

// Town auction and its dedicated delivery outbox are updated by the same
// transaction as the character row. No packet is emitted by this layer.
const (
	townAuctionOffers   = "us224_town_auction_offers"
	townAuctionMail     = "us224_town_auction_delivery"
	townAuctionRequests = "us224_town_auction_receipts"
	townAuctionState    = "us224_town_auction_sequence"
	townAuctionMailBase = uint64(1) << 62

	TownAuctionMarketLimit = 128
	TownAuctionSellerLimit = 10
	TownAuctionMailLimit   = 64
)

var (
	ErrAuctionRequest = errors.New("invalid auction transaction")
	ErrAuctionReplay  = errors.New("auction request already committed")
	ErrAuctionOffer   = errors.New("auction offer not available")
	ErrAuctionPrice   = errors.New("auction price or quantity changed")
	ErrAuctionOwner   = errors.New("invalid auction ownership")
	ErrAuctionFull    = errors.New("auction capacity reached")
	ErrAuctionFunds   = errors.New("insufficient auction gold")
	ErrAuctionItem    = errors.New("auction material is not eligible")
)

type TownAuctionOffer struct {
	ID            uint64 `json:"id"`
	SellerAccount int64  `json:"seller_account"`
	Seller        int64  `json:"seller"`
	Template      uint32 `json:"template"`
	Count         uint32 `json:"count"`
	UnitPrice     uint32 `json:"unit_price"`
}

type TownAuctionDelivery struct {
	ID        uint64 `json:"id"`
	Account   int64  `json:"account"`
	Recipient int64  `json:"recipient"`
	Kind      string `json:"kind"`
	Template  uint32 `json:"template,omitempty"`
	Count     uint32 `json:"count,omitempty"`
	Gold      uint32 `json:"gold,omitempty"`
	Collected bool   `json:"collected,omitempty"`
}

type TownAuctionAction struct {
	Mode                                    string // list, cancel, buy
	Key                                     string // session-frame fingerprint, never client-provided text
	ID                                      uint64
	Slot                                    uint16
	Template, Count, UnitPrice, QuotedTotal uint32
}

// Inventory logic stays behind callbacks to avoid a storage/inventory import
// cycle. Return a new state or an error, never modify the store in a callback.
type TownAuctionInventory struct {
	Take    func(Character, uint16, uint32, uint32) (json.RawMessage, error)
	Pay     func(Character, uint32) (json.RawMessage, error)
	Grant   func(Character, TownAuctionDelivery) (json.RawMessage, error)
	Prepare func(Character) error
}

func auctionStoreKey(id uint64) string { return strconv.FormatUint(id, 10) }

func verifyNoPendingTownAuction(tx *db100.Tx, actor int64) error {
	for _, key := range tx.Keys(townAuctionOffers) {
		var o TownAuctionOffer
		if _, err := tx.Get(townAuctionOffers, key, &o); err != nil {
			return err
		}
		if o.Seller == actor {
			return errors.New("cancel auction offers before deleting the character")
		}
	}
	prefix := idKey(actor) + "/"
	for _, key := range tx.Keys(townAuctionMail) {
		if len(key) <= len(prefix) || key[:len(prefix)] != prefix {
			continue
		}
		var m TownAuctionDelivery
		if _, err := tx.Get(townAuctionMail, key, &m); err != nil {
			return err
		}
		if m.Recipient == actor && !m.Collected {
			return errors.New("collect auction attachments before deleting the character")
		}
	}
	return nil
}

func auctionCharacter(tx *db100.Tx, account, actor int64) (characterRow, Character, error) {
	row, ok, err := charRowTx(tx, account, actor, true)
	if err != nil {
		return row, Character{}, err
	}
	if !ok {
		return row, Character{}, ErrAuctionOwner
	}
	role, err := row.character()
	return row, role, err
}

func auctionSequence(tx *db100.Tx) (uint64, error) {
	var seq uint64
	if _, err := tx.Get(townAuctionState, "next", &seq); err != nil {
		return 0, err
	}
	if seq >= townAuctionMailBase-1 {
		return 0, ErrAuctionFull
	}
	seq++
	return seq, tx.Put(townAuctionState, "next", seq)
}

func auctionTotal(qty, unit uint32) (uint32, bool) {
	total := uint64(qty) * uint64(unit)
	return uint32(total), total > 0 && total <= math.MaxInt32
}

func loadTownAuctionOffer(tx *db100.Tx, id uint64) (TownAuctionOffer, error) {
	var x TownAuctionOffer
	ok, err := tx.Get(townAuctionOffers, auctionStoreKey(id), &x)
	if err != nil {
		return x, err
	}
	_, valid := auctionTotal(x.Count, x.UnitPrice)
	if !ok || id == 0 || x.ID != id || x.Template == 0 || !valid {
		return x, ErrAuctionOffer
	}
	return x, nil
}

func queueAuctionDelivery(tx *db100.Tx, m TownAuctionDelivery) error {
	prefix := idKey(m.Recipient) + "/"
	// Collected rows are retained so a repeated native collect can be ACKed
	// without granting again. They do not count toward pending capacity.
	pending := 0
	for _, k := range tx.Keys(townAuctionMail) {
		if len(k) <= len(prefix) || k[:len(prefix)] != prefix {
			continue
		}
		var old TownAuctionDelivery
		if _, err := tx.Get(townAuctionMail, k, &old); err != nil {
			return err
		}
		if !old.Collected {
			pending++
		}
	}
	if pending >= TownAuctionMailLimit {
		return ErrAuctionFull
	}
	next, err := auctionSequence(tx)
	if err != nil {
		return err
	}
	m.ID = townAuctionMailBase | next
	return tx.Put(townAuctionMail, prefix+auctionStoreKey(m.ID), m)
}

// ApplyTownAuction validates ownership/quote inside the write lock. A partial
// purchase decrements escrow exactly once and emits two deliveries, one for
// each owner. Every asset-bearing change rolls back if a callback or flush fails.
func (s *Store) ApplyTownAuction(ctx context.Context, account, actor int64, a TownAuctionAction, inv TownAuctionInventory) (saved Character, err error) {
	if account <= 0 || actor <= 0 || len(a.Key) == 0 || len(a.Key) > 100 || inv.Prepare == nil {
		return Character{}, ErrAuctionRequest
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, role, err := auctionCharacter(tx, account, actor)
		if err != nil {
			return err
		}
		key := fmt.Sprintf("%d/%d/%s/%s", account, actor, a.Mode, a.Key)
		if prior, err := tx.Get(townAuctionRequests, key, nil); err != nil {
			return err
		} else if prior {
			return ErrAuctionReplay
		}
		switch a.Mode {
		case "list":
			if inv.Take == nil || a.Template == 0 {
				return ErrAuctionItem
			}
			if t, ok := auctionTotal(a.Count, a.UnitPrice); !ok || t != a.QuotedTotal {
				return ErrAuctionPrice
			}
			keys := tx.Keys(townAuctionOffers)
			if len(keys) >= TownAuctionMarketLimit {
				return ErrAuctionFull
			}
			own := 0
			for _, k := range keys {
				var o TownAuctionOffer
				if _, err := tx.Get(townAuctionOffers, k, &o); err != nil {
					return err
				}
				if o.Seller == actor {
					own++
				}
			}
			if own >= TownAuctionSellerLimit {
				return ErrAuctionFull
			}
			role.State, err = inv.Take(role, a.Slot, a.Template, a.Count)
			if err != nil {
				return err
			}
			id, err := auctionSequence(tx)
			if err != nil {
				return err
			}
			o := TownAuctionOffer{id, account, actor, a.Template, a.Count, a.UnitPrice}
			if err := tx.Put(townAuctionOffers, auctionStoreKey(id), o); err != nil {
				return err
			}
		case "cancel", "buy":
			o, err := loadTownAuctionOffer(tx, a.ID)
			if err != nil {
				return err
			}
			if a.Mode == "cancel" {
				if o.Seller != actor || o.SellerAccount != account {
					return ErrAuctionOwner
				}
				if err := queueAuctionDelivery(tx, TownAuctionDelivery{Account: account, Recipient: actor, Kind: "return", Template: o.Template, Count: o.Count}); err != nil {
					return err
				}
				tx.Delete(townAuctionOffers, auctionStoreKey(o.ID))
				break
			}
			if inv.Pay == nil || o.Seller == actor {
				return ErrAuctionOwner
			}
			// Fail closed for a removed seller. Their visible offers are also
			// excluded by the read path. Never pay an uncollectable recipient.
			if _, _, err := auctionCharacter(tx, o.SellerAccount, o.Seller); err != nil {
				return ErrAuctionOffer
			}
			qty := a.Count // zero in CMD185 means purchase the whole current listing
			if qty == 0 {
				qty = o.Count
			}
			total, ok := auctionTotal(qty, o.UnitPrice)
			if !ok || qty > o.Count || a.Template != o.Template || a.QuotedTotal != total {
				return ErrAuctionPrice
			}
			role.State, err = inv.Pay(role, total)
			if err != nil {
				return err
			}
			if err := queueAuctionDelivery(tx, TownAuctionDelivery{Account: account, Recipient: actor, Kind: "purchase", Template: o.Template, Count: qty}); err != nil {
				return err
			}
			if err := queueAuctionDelivery(tx, TownAuctionDelivery{Account: o.SellerAccount, Recipient: o.Seller, Kind: "proceeds", Gold: total}); err != nil {
				return err
			}
			o.Count -= qty
			if o.Count == 0 {
				tx.Delete(townAuctionOffers, auctionStoreKey(o.ID))
			} else if err := tx.Put(townAuctionOffers, auctionStoreKey(o.ID), o); err != nil {
				return err
			}
		default:
			return ErrAuctionRequest
		}
		if !json.Valid(role.State) {
			return ErrAuctionRequest
		}
		if err := inv.Prepare(role); err != nil {
			return err
		}
		saved = role
		if a.Mode != "cancel" {
			row.State = role.State
			if err := tx.Put("characters", idKey(actor), row); err != nil {
				return err
			}
		}
		return tx.Put(townAuctionRequests, key, true)
	})
	if err != nil {
		return Character{}, err
	}
	return
}

func (s *Store) TownAuctionOffers(ctx context.Context, account, actor int64, own bool, templates map[uint32]bool) (out []TownAuctionOffer, err error) {
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if _, _, err := auctionCharacter(tx, account, actor); err != nil {
			return err
		}
		for _, k := range tx.Keys(townAuctionOffers) {
			if err := ctx.Err(); err != nil {
				return err
			}
			id, err := strconv.ParseUint(k, 10, 64)
			if err != nil {
				return err
			}
			o, err := loadTownAuctionOffer(tx, id)
			if err != nil {
				return err
			}
			if own && (o.Seller != actor || o.SellerAccount != account) || !own && (!templates[o.Template] || o.Seller == actor) {
				continue
			}
			if _, _, err := auctionCharacter(tx, o.SellerAccount, o.Seller); err == nil {
				out = append(out, o)
			} else if !errors.Is(err, ErrAuctionOwner) {
				return err
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if !own && out[i].UnitPrice != out[j].UnitPrice {
			return out[i].UnitPrice < out[j].UnitPrice
		}
		return out[i].ID < out[j].ID
	})
	return
}

func (s *Store) TownAuctionDeliveries(ctx context.Context, account, actor int64) (out []TownAuctionDelivery, err error) {
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if _, _, err := auctionCharacter(tx, account, actor); err != nil {
			return err
		}
		prefix := idKey(actor) + "/"
		for _, k := range tx.Keys(townAuctionMail) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(k) <= len(prefix) || k[:len(prefix)] != prefix {
				continue
			}
			var m TownAuctionDelivery
			if _, err := tx.Get(townAuctionMail, k, &m); err != nil {
				return err
			}
			if m.Account == account && m.Recipient == actor && !m.Collected {
				out = append(out, m)
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return
}

func (s *Store) CollectTownAuctionDelivery(ctx context.Context, account, actor int64, ids []uint64, inv TownAuctionInventory) (saved Character, err error) {
	if len(ids) == 0 || len(ids) > TownAuctionMailLimit || inv.Grant == nil || inv.Prepare == nil {
		return Character{}, ErrAuctionRequest
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		row, role, err := auctionCharacter(tx, account, actor)
		if err != nil {
			return err
		}
		seen := make(map[uint64]bool, len(ids))
		dirty := false
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if id < townAuctionMailBase || seen[id] {
				return ErrAuctionRequest
			}
			seen[id] = true
			key := idKey(actor) + "/" + auctionStoreKey(id)
			var m TownAuctionDelivery
			if found, err := tx.Get(townAuctionMail, key, &m); err != nil {
				return err
			} else if !found || m.Account != account || m.Recipient != actor || m.ID != id {
				return ErrAuctionOwner
			}
			if m.Collected {
				continue
			}
			role.State, err = inv.Grant(role, m)
			if err != nil {
				return err
			}
			m.Collected = true
			dirty = true
			if err := tx.Put(townAuctionMail, key, m); err != nil {
				return err
			}
		}
		if !json.Valid(role.State) {
			return ErrAuctionRequest
		}
		if err := inv.Prepare(role); err != nil {
			return err
		}
		saved = role
		if dirty {
			row.State = role.State
			return tx.Put("characters", idKey(actor), row)
		}
		return nil
	})
	if err != nil {
		return Character{}, err
	}
	return
}
