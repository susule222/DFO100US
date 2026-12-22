package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"dfolan/internal/db100"
)

// Town auction and its dedicated delivery outbox are updated by the same
// transaction as the character row. No packet is emitted by this layer.
const (
	townAuctionOffers      = "us224_town_auction_offers"
	townAuctionMail        = "us224_town_auction_delivery"
	townAuctionRequests    = "us224_town_auction_receipts"
	townAuctionState       = "us224_town_auction_sequence"
	townAuctionHistory     = "us224_town_auction_history"
	townAuctionCharHistory = "us224_town_auction_char_history"
	townAuctionBookmarks   = "us224_town_auction_bookmarks"
	townAuctionMailBase    = uint64(1) << 62

	TownAuctionMarketLimit    = 1200
	TownAuctionSellerLimit    = 10
	TownAuctionSellerMaxLimit = 30
	TownAuctionMailLimit      = 64
	townAuctionHistoryCap     = 20
	townAuctionCharHistoryCap = 50
	townAuctionBookmarkCap    = 20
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
	ID            uint64          `json:"id"`
	SellerAccount int64           `json:"seller_account"`
	Seller        int64           `json:"seller"`
	IsBot         bool            `json:"is_bot,omitempty"`
	BotName       string          `json:"bot_name,omitempty"`
	Template      uint32          `json:"template"`
	Category      uint16          `json:"category,omitempty"`
	ItemKind      string          `json:"item_kind,omitempty"`
	Count         uint32          `json:"count"`
	UnitPrice     uint32          `json:"unit_price"`
	Upgrade       byte            `json:"upgrade,omitempty"`
	Durability    uint16          `json:"durability,omitempty"`
	Equipment     json.RawMessage `json:"equipment,omitempty"`
	Rarity        byte            `json:"rarity,omitempty"`
	MinLevel      uint16          `json:"min_level,omitempty"`
	Deposit       uint32          `json:"deposit,omitempty"`
	CreatedAt     int64           `json:"created_at,omitempty"`
	ExpiresAt     int64           `json:"expires_at,omitempty"`
}

type TownAuctionDelivery struct {
	ID         uint64          `json:"id"`
	Account    int64           `json:"account"`
	Recipient  int64           `json:"recipient"`
	Kind       string          `json:"kind"`
	ItemKind   string          `json:"item_kind,omitempty"`
	Template   uint32          `json:"template,omitempty"`
	Count      uint32          `json:"count,omitempty"`
	Gold       uint32          `json:"gold,omitempty"`
	Upgrade    byte            `json:"upgrade,omitempty"`
	Durability uint16          `json:"durability,omitempty"`
	Equipment  json.RawMessage `json:"equipment,omitempty"`
	Collected  bool            `json:"collected,omitempty"`
}

type TownAuctionRules struct {
	CommissionBps uint32
	DepositBps    uint32
	DurationSec   int64
	SellerLimit   int
}

type TownAuctionAction struct {
	Mode                                    string // list, cancel, buy
	Key                                     string // session-frame fingerprint, never client-provided text
	ID                                      uint64
	Slot                                    uint16
	Template, Count, UnitPrice, QuotedTotal uint32
	Category                                uint16
	ItemKind                                string
	Upgrade                                 byte
	Durability                              uint16
	Equipment                               json.RawMessage
	Rarity                                  byte
	MinLevel                                uint16
	Now                                     int64
	Rules                                   TownAuctionRules
}

type AuctionHistoryEntry struct {
	Template  uint32 `json:"template"`
	UnitPrice uint32 `json:"unit_price"`
	Count     uint32 `json:"count"`
	SoldAt    int64  `json:"sold_at"`
}

type AuctionCharHistoryEntry struct {
	ID         uint64          `json:"id"`
	Account    int64           `json:"account"`
	Character  int64           `json:"character"`
	TradeKind  byte            `json:"trade_kind"` // 0=sold, 1=bought
	ItemKind   string          `json:"item_kind,omitempty"`
	Template   uint32          `json:"template"`
	Count      uint32          `json:"count"`
	UnitPrice  uint32          `json:"unit_price"`
	TotalPrice uint32          `json:"total_price"`
	Fee        uint32          `json:"fee,omitempty"`
	Upgrade    byte            `json:"upgrade,omitempty"`
	Durability uint16          `json:"durability,omitempty"`
	Equipment  json.RawMessage `json:"equipment,omitempty"`
	At         int64           `json:"at"`
}

// Inventory logic stays behind callbacks to avoid a storage/inventory import
// cycle. Return a new state or an error, never modify the store in a callback.
type TownAuctionInventory struct {
	Take               func(Character, uint16, uint32, uint32) (json.RawMessage, error)
	TakeWithMaterials  func(Character, uint16, uint32, uint32, map[uint32]uint32) (json.RawMessage, map[uint32]int64, error)
	Pay                func(Character, uint32) (json.RawMessage, error)
	Grant              func(Character, TownAuctionDelivery) (json.RawMessage, error)
	GrantWithMaterials func(Character, TownAuctionDelivery, map[uint32]uint32) (json.RawMessage, map[uint32]int64, error)
	Prepare            func(Character) error
}

func cloneAccountMaterialsMap(src map[uint32]uint32) map[uint32]uint32 {
	out := make(map[uint32]uint32, len(src))
	for k, v := range src {
		if k != 0 && v > 0 {
			out[k] = v
		}
	}
	return out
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

func isOfferExpired(o TownAuctionOffer, now int64) bool {
	return o.ExpiresAt > 0 && now > 0 && o.ExpiresAt <= now
}

func computeAuctionDeposit(total uint32, rules TownAuctionRules) uint32 {
	if rules.DepositBps == 0 {
		return 0
	}
	dep := uint64(total) * uint64(rules.DepositBps) / 10000
	if dep < 100 {
		dep = 100
	}
	if dep > 100000 {
		dep = 100000
	}
	return uint32(dep)
}

func computeAuctionCommission(total uint32, commissionBps uint32) uint32 {
	if commissionBps == 0 {
		return 0
	}
	fee := uint64(total) * uint64(commissionBps) / 10000
	if fee == 0 && total >= 20 {
		fee = 1
	}
	if fee >= uint64(total) {
		return 0
	}
	return uint32(fee)
}

func recordAuctionHistoryTx(tx *db100.Tx, template, unitPrice, count uint32, soldAt int64) error {
	if template == 0 || unitPrice == 0 || count == 0 {
		return nil
	}
	if soldAt <= 0 {
		soldAt = time.Now().Unix()
	}
	key := strconv.FormatUint(uint64(template), 10)
	var list []AuctionHistoryEntry
	_, _ = tx.Get(townAuctionHistory, key, &list)
	list = append(list, AuctionHistoryEntry{
		Template:  template,
		UnitPrice: unitPrice,
		Count:     count,
		SoldAt:    soldAt,
	})
	if len(list) > townAuctionHistoryCap {
		list = list[len(list)-townAuctionHistoryCap:]
	}
	return tx.Put(townAuctionHistory, key, list)
}

func recordCharAuctionHistoryTx(tx *db100.Tx, e AuctionCharHistoryEntry) error {
	if e.Character <= 0 || e.Template == 0 || e.Count == 0 {
		return nil
	}
	if e.At <= 0 {
		e.At = time.Now().Unix()
	}
	seq, err := auctionSequence(tx)
	if err != nil {
		return err
	}
	e.ID = seq
	key := idKey(e.Character)
	var list []AuctionCharHistoryEntry
	_, _ = tx.Get(townAuctionCharHistory, key, &list)
	// Store newest-first and cap at townAuctionCharHistoryCap.
	updated := make([]AuctionCharHistoryEntry, 0, len(list)+1)
	updated = append(updated, e)
	updated = append(updated, list...)
	if len(updated) > townAuctionCharHistoryCap {
		updated = updated[:townAuctionCharHistoryCap]
	}
	return tx.Put(townAuctionCharHistory, key, updated)
}

// ApplyTownAuction validates ownership/quote inside the write lock. A partial
// purchase decrements escrow exactly once and emits two deliveries, one for
// each owner. Every asset-bearing change rolls back if a callback or flush fails.
func (s *Store) ApplyTownAuction(ctx context.Context, account, actor int64, a TownAuctionAction, inv TownAuctionInventory) (saved Character, err error) {
	if account <= 0 || actor <= 0 || len(a.Key) == 0 || len(a.Key) > 100 || inv.Prepare == nil {
		return Character{}, ErrAuctionRequest
	}
	now := a.Now
	if now <= 0 {
		now = time.Now().Unix()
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
			if (inv.Take == nil && inv.TakeWithMaterials == nil) || a.Template == 0 {
				return ErrAuctionItem
			}
			if t, ok := auctionTotal(a.Count, a.UnitPrice); !ok || t != a.QuotedTotal {
				return ErrAuctionPrice
			}
			sellerLimit := a.Rules.SellerLimit
			if sellerLimit <= 0 {
				sellerLimit = TownAuctionSellerLimit
			}
			if sellerLimit > TownAuctionSellerMaxLimit {
				sellerLimit = TownAuctionSellerMaxLimit
			}
			keys := tx.Keys(townAuctionOffers)
			playerOffers := 0
			own := 0
			for _, k := range keys {
				var o TownAuctionOffer
				if _, err := tx.Get(townAuctionOffers, k, &o); err != nil {
					return err
				}
				if !o.IsBot {
					playerOffers++
				}
				if o.Seller == actor {
					own++
				}
			}
			if playerOffers >= TownAuctionMarketLimit {
				return ErrAuctionFull
			}
			if own >= sellerLimit {
				return ErrAuctionFull
			}
			deposit := computeAuctionDeposit(a.QuotedTotal, a.Rules)
			if deposit > 0 {
				if inv.Pay == nil {
					return ErrAuctionFunds
				}
				role.State, err = inv.Pay(role, deposit)
				if err != nil {
					return err
				}
			}
			if inv.TakeWithMaterials != nil {
				var currentMat map[uint32]uint32
				if _, err := tx.Get(accountMaterialsTable, idKey(account), &currentMat); err != nil {
					return err
				}
				snapshot := cloneAccountMaterialsMap(currentMat)
				var matDeltas map[uint32]int64
				role.State, matDeltas, err = inv.TakeWithMaterials(role, a.Slot, a.Template, a.Count, snapshot)
				if err != nil {
					return err
				}
				if _, err := applyMaterialDeltasTx(tx, account, currentMat, matDeltas); err != nil {
					return ErrAuctionItem
				}
			} else {
				role.State, err = inv.Take(role, a.Slot, a.Template, a.Count)
				if err != nil {
					return err
				}
			}
			id, err := auctionSequence(tx)
			if err != nil {
				return err
			}
			var expiresAt int64
			if a.Rules.DurationSec > 0 {
				expiresAt = now + a.Rules.DurationSec
			}
			o := TownAuctionOffer{
				ID:            id,
				SellerAccount: account,
				Seller:        actor,
				Template:      a.Template,
				Category:      a.Category,
				ItemKind:      a.ItemKind,
				Count:         a.Count,
				UnitPrice:     a.UnitPrice,
				Upgrade:       a.Upgrade,
				Durability:    a.Durability,
				Equipment:     a.Equipment,
				Rarity:        a.Rarity,
				MinLevel:      a.MinLevel,
				Deposit:       deposit,
				CreatedAt:     now,
				ExpiresAt:     expiresAt,
			}
			if err := tx.Put(townAuctionOffers, auctionStoreKey(id), o); err != nil {
				return err
			}
		case "cancel", "buy":
			o, err := loadTownAuctionOffer(tx, a.ID)
			if err != nil {
				return err
			}
			if a.Mode == "cancel" {
				if o.IsBot || o.Seller != actor || o.SellerAccount != account {
					return ErrAuctionOwner
				}
				if err := queueAuctionDelivery(tx, TownAuctionDelivery{
					Account:    account,
					Recipient:  actor,
					Kind:       "return",
					ItemKind:   o.ItemKind,
					Template:   o.Template,
					Count:      o.Count,
					Upgrade:    o.Upgrade,
					Durability: o.Durability,
					Equipment:  o.Equipment,
				}); err != nil {
					return err
				}
				tx.Delete(townAuctionOffers, auctionStoreKey(o.ID))
				break
			}
			if isOfferExpired(o, now) {
				return ErrAuctionOffer
			}
			if inv.Pay == nil || (!o.IsBot && o.Seller == actor) {
				return ErrAuctionOwner
			}
			// Fail closed for a removed human seller. Bot offers have no character row.
			if !o.IsBot {
				if _, _, err := auctionCharacter(tx, o.SellerAccount, o.Seller); err != nil {
					return ErrAuctionOffer
				}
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
			if err := queueAuctionDelivery(tx, TownAuctionDelivery{
				Account:    account,
				Recipient:  actor,
				Kind:       "purchase",
				ItemKind:   o.ItemKind,
				Template:   o.Template,
				Count:      qty,
				Upgrade:    o.Upgrade,
				Durability: o.Durability,
				Equipment:  o.Equipment,
			}); err != nil {
				return err
			}
			var sellerFee uint32
			if !o.IsBot {
				sellerFee = computeAuctionCommission(total, a.Rules.CommissionBps)
				payout := uint64(total - sellerFee)
				if qty == o.Count && o.Deposit > 0 {
					payout += uint64(o.Deposit)
				}
				if payout > math.MaxUint32 {
					payout = math.MaxUint32
				}
				if payout > 0 {
					if err := queueAuctionDelivery(tx, TownAuctionDelivery{
						Account:   o.SellerAccount,
						Recipient: o.Seller,
						Kind:      "proceeds",
						Gold:      uint32(payout),
					}); err != nil {
						return err
					}
				}
				if err := recordCharAuctionHistoryTx(tx, AuctionCharHistoryEntry{
					Account:    o.SellerAccount,
					Character:  o.Seller,
					TradeKind:  0,
					ItemKind:   o.ItemKind,
					Template:   o.Template,
					Count:      qty,
					UnitPrice:  o.UnitPrice,
					TotalPrice: total,
					Fee:        sellerFee,
					Upgrade:    o.Upgrade,
					Durability: o.Durability,
					Equipment:  o.Equipment,
					At:         now,
				}); err != nil {
					return err
				}
			}
			if err := recordCharAuctionHistoryTx(tx, AuctionCharHistoryEntry{
				Account:    account,
				Character:  actor,
				TradeKind:  1,
				ItemKind:   o.ItemKind,
				Template:   o.Template,
				Count:      qty,
				UnitPrice:  o.UnitPrice,
				TotalPrice: total,
				Upgrade:    o.Upgrade,
				Durability: o.Durability,
				Equipment:  o.Equipment,
				At:         now,
			}); err != nil {
				return err
			}
			if err := recordAuctionHistoryTx(tx, o.Template, o.UnitPrice, qty, now); err != nil {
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

func validAuctionOffer(o TownAuctionOffer, id uint64) bool {
	_, valid := auctionTotal(o.Count, o.UnitPrice)
	return id != 0 && o.ID == id && o.Template != 0 && valid
}

func (s *Store) auctionCharacterLive(account, actor int64) error {
	var r characterRow
	ok, err := s.db.Get("characters", idKey(actor), &r)
	if err != nil {
		return err
	}
	if !ok || r.AccountID != account || r.DeletedAt != nil {
		return ErrAuctionOwner
	}
	return nil
}

// BotAuctionTrade describes a single bot-to-bot auction purchase for batched execution.
type BotAuctionTrade struct {
	OfferID    uint64
	BuyerBotID int64
	Qty        uint32
}

// BotAuctionTradeResult reports the per-trade outcome of BotBuyBotAuctionOffersBatch.
type BotAuctionTradeResult struct {
	OfferID   uint64
	Bought    bool
	Remaining uint32
}

func (s *Store) cachedAuctionSnapshot(ctx context.Context) ([]TownAuctionOffer, map[int64]int, uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, 0, err
	}
	rev := s.db.TableRevision(townAuctionOffers)
	s.auctionCacheMu.RLock()
	if s.auctionCacheInit && s.auctionCacheRev == rev {
		offers := s.auctionCacheOffers
		bots := s.auctionCacheBots
		s.auctionCacheMu.RUnlock()
		return offers, bots, rev, nil
	}
	s.auctionCacheMu.RUnlock()

	s.auctionCacheMu.Lock()
	defer s.auctionCacheMu.Unlock()
	rev = s.db.TableRevision(townAuctionOffers)
	if s.auctionCacheInit && s.auctionCacheRev == rev {
		return s.auctionCacheOffers, s.auctionCacheBots, rev, nil
	}
	var loopErr error
	var decoded []TownAuctionOffer
	bots := make(map[int64]int)
	s.db.Each(townAuctionOffers, func(k string, raw json.RawMessage) bool {
		if err := ctx.Err(); err != nil {
			loopErr = err
			return false
		}
		id, perr := strconv.ParseUint(k, 10, 64)
		if perr != nil {
			loopErr = perr
			return false
		}
		var o TownAuctionOffer
		if uerr := json.Unmarshal(raw, &o); uerr != nil {
			loopErr = uerr
			return false
		}
		if !validAuctionOffer(o, id) {
			loopErr = ErrAuctionOffer
			return false
		}
		decoded = append(decoded, o)
		if o.IsBot {
			bots[o.Seller]++
		}
		return true
	})
	if loopErr != nil {
		return nil, nil, 0, loopErr
	}
	sort.Slice(decoded, func(i, j int) bool { return decoded[i].ID < decoded[j].ID })
	s.auctionCacheOffers = decoded
	s.auctionCacheBots = bots
	s.auctionCacheRev = rev
	s.auctionCacheInit = true
	return decoded, bots, rev, nil
}

func (s *Store) TownAuctionOffers(ctx context.Context, account, actor int64, own bool, templates map[uint32]bool) (out []TownAuctionOffer, err error) {
	return s.TownAuctionOffersAt(ctx, account, actor, own, templates, time.Now().Unix())
}

func (s *Store) TownAuctionOffersAt(ctx context.Context, account, actor int64, own bool, templates map[uint32]bool, now int64) (out []TownAuctionOffer, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = s.auctionCharacterLive(account, actor); err != nil {
		return nil, err
	}
	cached, _, _, err := s.cachedAuctionSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	sellerValid := make(map[int64]bool)
	for _, o := range cached {
		if isOfferExpired(o, now) {
			continue
		}
		if own {
			if o.IsBot || o.Seller != actor || o.SellerAccount != account {
				continue
			}
		} else {
			if !o.IsBot && o.Seller == actor {
				continue
			}
			if templates != nil && !templates[o.Template] {
				continue
			}
		}
		if o.IsBot {
			out = append(out, o)
			continue
		}
		okSeller, hasCached := sellerValid[o.Seller]
		if !hasCached {
			serr := s.auctionCharacterLive(o.SellerAccount, o.Seller)
			if serr != nil && !errors.Is(serr, ErrAuctionOwner) {
				return nil, serr
			}
			okSeller = serr == nil
			sellerValid[o.Seller] = okSeller
		}
		if okSeller {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !own && out[i].UnitPrice != out[j].UnitPrice {
			return out[i].UnitPrice < out[j].UnitPrice
		}
		return out[i].ID < out[j].ID
	})
	return
}

func (s *Store) ListAllActiveAuctionOffers(ctx context.Context, now int64) (out []TownAuctionOffer, err error) {
	cached, _, _, err := s.cachedAuctionSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	out = make([]TownAuctionOffer, 0, len(cached))
	for _, o := range cached {
		if isOfferExpired(o, now) {
			continue
		}
		out = append(out, o)
	}
	return
}

func (s *Store) loadOfferCountsInTx(tx *db100.Tx, cachedOffers []TownAuctionOffer, cachedBots map[int64]int, cachedRev uint64) (marketCount int, botCounts map[int64]int) {
	if cachedBots != nil && tx.TableRevision(townAuctionOffers) == cachedRev {
		botCounts = make(map[int64]int, len(cachedBots))
		for k, v := range cachedBots {
			botCounts[k] = v
		}
		return len(cachedOffers), botCounts
	}
	existingKeys := tx.Keys(townAuctionOffers)
	botCounts = make(map[int64]int)
	for _, k := range existingKeys {
		var o TownAuctionOffer
		if ok, gerr := tx.Get(townAuctionOffers, k, &o); gerr == nil && ok && o.IsBot {
			botCounts[o.Seller]++
		}
	}
	return len(existingKeys), botCounts
}

func putBotOffersTx(tx *db100.Tx, ctx context.Context, offers []TownAuctionOffer, marketLimit, sellerLimit int, marketCount int, botCounts map[int64]int) (added int, err error) {
	for _, o := range offers {
		if err := ctx.Err(); err != nil {
			return added, err
		}
		if marketCount >= marketLimit {
			break
		}
		if !o.IsBot || o.Seller >= 0 || o.Template == 0 || o.Count == 0 || o.UnitPrice == 0 {
			continue
		}
		if _, ok := auctionTotal(o.Count, o.UnitPrice); !ok {
			continue
		}
		if botCounts[o.Seller] >= sellerLimit {
			continue
		}
		id, serr := auctionSequence(tx)
		if serr != nil {
			return added, serr
		}
		o.ID = id
		o.SellerAccount = -1
		if err := tx.Put(townAuctionOffers, auctionStoreKey(id), o); err != nil {
			return added, err
		}
		botCounts[o.Seller]++
		marketCount++
		added++
	}
	return added, nil
}

func (s *Store) PutBotAuctionOffers(ctx context.Context, offers []TownAuctionOffer) (added int, err error) {
	return s.PutBotAuctionOffersWithLimit(ctx, offers, TownAuctionMarketLimit, TownAuctionSellerLimit)
}

func (s *Store) PutBotAuctionOffersWithLimit(ctx context.Context, offers []TownAuctionOffer, marketLimit, sellerLimit int) (added int, err error) {
	if len(offers) == 0 {
		return 0, nil
	}
	if marketLimit <= 0 {
		marketLimit = TownAuctionMarketLimit
	}
	if sellerLimit <= 0 {
		sellerLimit = TownAuctionSellerLimit
	}
	cachedOffers, cachedBots, cachedRev, _ := s.cachedAuctionSnapshot(ctx)
	err = s.db.Mutate(func(tx *db100.Tx) error {
		marketCount, botCounts := s.loadOfferCountsInTx(tx, cachedOffers, cachedBots, cachedRev)
		var perr error
		added, perr = putBotOffersTx(tx, ctx, offers, marketLimit, sellerLimit, marketCount, botCounts)
		return perr
	})
	return added, err
}

func (s *Store) ExpireTownAuctionOffers(ctx context.Context, now int64) (expiredPlayers, expiredBots int, err error) {
	if now <= 0 {
		return 0, 0, nil
	}
	cached, _, _, cerr := s.cachedAuctionSnapshot(ctx)
	var expiredKeys []string
	if cerr == nil {
		for _, o := range cached {
			if isOfferExpired(o, now) {
				expiredKeys = append(expiredKeys, auctionStoreKey(o.ID))
			}
		}
		if len(expiredKeys) == 0 {
			return 0, 0, nil
		}
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		keys := expiredKeys
		if cerr != nil {
			keys = tx.Keys(townAuctionOffers)
		}
		for _, k := range keys {
			if err := ctx.Err(); err != nil {
				return err
			}
			var o TownAuctionOffer
			ok, gerr := tx.Get(townAuctionOffers, k, &o)
			if gerr != nil {
				return gerr
			}
			if !ok || !isOfferExpired(o, now) {
				continue
			}
			if o.IsBot {
				tx.Delete(townAuctionOffers, k)
				expiredBots++
				continue
			}
			if _, _, err := auctionCharacter(tx, o.SellerAccount, o.Seller); err == nil {
				if err := queueAuctionDelivery(tx, TownAuctionDelivery{
					Account:    o.SellerAccount,
					Recipient:  o.Seller,
					Kind:       "return",
					ItemKind:   o.ItemKind,
					Template:   o.Template,
					Count:      o.Count,
					Upgrade:    o.Upgrade,
					Durability: o.Durability,
					Equipment:  o.Equipment,
				}); err != nil {
					return err
				}
				if o.Deposit > 0 {
					if err := queueAuctionDelivery(tx, TownAuctionDelivery{
						Account:   o.SellerAccount,
						Recipient: o.Seller,
						Kind:      "proceeds",
						Gold:      o.Deposit,
					}); err != nil {
						return err
					}
				}
			}
			tx.Delete(townAuctionOffers, k)
			expiredPlayers++
		}
		return nil
	})
	return expiredPlayers, expiredBots, err
}

func (s *Store) BuyPlayerOfferByBot(ctx context.Context, offerID uint64, qty uint32, commissionBps uint32, now int64) (bought bool, err error) {
	if offerID == 0 {
		return false, nil
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		o, err := loadTownAuctionOffer(tx, offerID)
		if err != nil {
			if errors.Is(err, ErrAuctionOffer) {
				return nil
			}
			return err
		}
		if o.IsBot || isOfferExpired(o, now) {
			return nil
		}
		if _, _, err := auctionCharacter(tx, o.SellerAccount, o.Seller); err != nil {
			return nil
		}
		if qty == 0 || qty > o.Count {
			qty = o.Count
		}
		total, ok := auctionTotal(qty, o.UnitPrice)
		if !ok {
			return nil
		}
		fee := computeAuctionCommission(total, commissionBps)
		payout := uint64(total - fee)
		if qty == o.Count && o.Deposit > 0 {
			payout += uint64(o.Deposit)
		}
		if payout > math.MaxUint32 {
			payout = math.MaxUint32
		}
		if payout > 0 {
			if err := queueAuctionDelivery(tx, TownAuctionDelivery{
				Account:   o.SellerAccount,
				Recipient: o.Seller,
				Kind:      "proceeds",
				Gold:      uint32(payout),
			}); err != nil {
				return err
			}
		}
		if err := recordCharAuctionHistoryTx(tx, AuctionCharHistoryEntry{
			Account:    o.SellerAccount,
			Character:  o.Seller,
			TradeKind:  0,
			ItemKind:   o.ItemKind,
			Template:   o.Template,
			Count:      qty,
			UnitPrice:  o.UnitPrice,
			TotalPrice: total,
			Fee:        fee,
			Upgrade:    o.Upgrade,
			Durability: o.Durability,
			Equipment:  o.Equipment,
			At:         now,
		}); err != nil {
			return err
		}
		if err := recordAuctionHistoryTx(tx, o.Template, o.UnitPrice, qty, now); err != nil {
			return err
		}
		o.Count -= qty
		if o.Count == 0 {
			tx.Delete(townAuctionOffers, auctionStoreKey(o.ID))
		} else if err := tx.Put(townAuctionOffers, auctionStoreKey(o.ID), o); err != nil {
			return err
		}
		bought = true
		return nil
	})
	return bought, err
}

// DeleteTownAuctionBotOffer removes a stale or ineligible bot offer without
// touching player offers or queuing any player deliveries.
func (s *Store) DeleteTownAuctionBotOffer(ctx context.Context, id uint64) (deleted bool, err error) {
	if id == 0 {
		return false, nil
	}
	n, err := s.DeleteTownAuctionBotOffers(ctx, []uint64{id})
	return n > 0, err
}

func deleteBotOffersTx(tx *db100.Tx, ctx context.Context, ids []uint64, marketCount *int, botCounts map[int64]int) (deleted int, err error) {
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		if id == 0 {
			continue
		}
		key := auctionStoreKey(id)
		var o TownAuctionOffer
		ok, gerr := tx.Get(townAuctionOffers, key, &o)
		if gerr != nil {
			return deleted, gerr
		}
		if !ok || !o.IsBot || o.SellerAccount >= 0 {
			continue
		}
		tx.Delete(townAuctionOffers, key)
		deleted++
		if marketCount != nil && *marketCount > 0 {
			*marketCount--
		}
		if botCounts != nil && botCounts[o.Seller] > 0 {
			botCounts[o.Seller]--
		}
	}
	return deleted, nil
}

// DeleteTownAuctionBotOffers removes all specified bot offers in a single transaction.
func (s *Store) DeleteTownAuctionBotOffers(ctx context.Context, ids []uint64) (deleted int, err error) {
	if len(ids) == 0 {
		return 0, nil
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		var derr error
		deleted, derr = deleteBotOffersTx(tx, ctx, ids, nil, nil)
		return derr
	})
	return deleted, err
}

// ReplaceBotAuctionOffersBatch deletes stale bot offers and inserts new bot offers
// in one atomic transaction.
func (s *Store) ReplaceBotAuctionOffersBatch(ctx context.Context, deleteIDs []uint64, addOffers []TownAuctionOffer, marketLimit, sellerLimit int) (deleted, added int, err error) {
	if len(deleteIDs) == 0 && len(addOffers) == 0 {
		return 0, 0, nil
	}
	if len(deleteIDs) == 0 {
		added, err = s.PutBotAuctionOffersWithLimit(ctx, addOffers, marketLimit, sellerLimit)
		return 0, added, err
	}
	if len(addOffers) == 0 {
		deleted, err = s.DeleteTownAuctionBotOffers(ctx, deleteIDs)
		return deleted, 0, err
	}
	if marketLimit <= 0 {
		marketLimit = TownAuctionMarketLimit
	}
	if sellerLimit <= 0 {
		sellerLimit = TownAuctionSellerLimit
	}
	cachedOffers, cachedBots, cachedRev, _ := s.cachedAuctionSnapshot(ctx)
	err = s.db.Mutate(func(tx *db100.Tx) error {
		marketCount, botCounts := s.loadOfferCountsInTx(tx, cachedOffers, cachedBots, cachedRev)
		var derr error
		deleted, derr = deleteBotOffersTx(tx, ctx, deleteIDs, &marketCount, botCounts)
		if derr != nil {
			return derr
		}
		var perr error
		added, perr = putBotOffersTx(tx, ctx, addOffers, marketLimit, sellerLimit, marketCount, botCounts)
		return perr
	})
	return deleted, added, err
}

// UpdateBotAuctionOffers updates upgrade/equipment/unit_price/category fields on
// existing bot offers in place without altering player offers or sequences.
func (s *Store) UpdateBotAuctionOffers(ctx context.Context, updates []TownAuctionOffer) (updated int, err error) {
	if len(updates) == 0 {
		return 0, nil
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		for _, u := range updates {
			if err := ctx.Err(); err != nil {
				return err
			}
			if u.ID == 0 || !u.IsBot || u.SellerAccount >= 0 {
				continue
			}
			var cur TownAuctionOffer
			ok, gerr := tx.Get(townAuctionOffers, auctionStoreKey(u.ID), &cur)
			if gerr != nil {
				return gerr
			}
			if !ok || !cur.IsBot || cur.SellerAccount >= 0 || cur.Count == 0 {
				continue
			}
			if u.UnitPrice != 0 {
				if _, ok := auctionTotal(cur.Count, u.UnitPrice); !ok {
					continue
				}
				cur.Upgrade = u.Upgrade
				cur.UnitPrice = u.UnitPrice
				cur.Equipment = u.Equipment
			}
			if u.Category != 0 {
				cur.Category = u.Category
			}
			if err := tx.Put(townAuctionOffers, auctionStoreKey(u.ID), cur); err != nil {
				return err
			}
			updated++
		}
		return nil
	})
	return updated, err
}

func botBuyOfferTx(tx *db100.Tx, offerID uint64, buyerBotID int64, qty uint32, now int64) (bought bool, remaining uint32, err error) {
	if offerID == 0 || buyerBotID >= 0 {
		return false, 0, nil
	}
	o, lerr := loadTownAuctionOffer(tx, offerID)
	if lerr != nil {
		if errors.Is(lerr, ErrAuctionOffer) {
			return false, 0, nil
		}
		return false, 0, lerr
	}
	if !o.IsBot || o.SellerAccount >= 0 || o.Seller == buyerBotID || isOfferExpired(o, now) {
		return false, 0, nil
	}
	if qty == 0 || qty > o.Count {
		qty = o.Count
	}
	if _, ok := auctionTotal(qty, o.UnitPrice); !ok {
		return false, 0, nil
	}
	if err := recordAuctionHistoryTx(tx, o.Template, o.UnitPrice, qty, now); err != nil {
		return false, 0, err
	}
	o.Count -= qty
	remaining = o.Count
	if o.Count == 0 {
		tx.Delete(townAuctionOffers, auctionStoreKey(o.ID))
	} else if err := tx.Put(townAuctionOffers, auctionStoreKey(o.ID), o); err != nil {
		return false, 0, err
	}
	return true, remaining, nil
}

// BotBuyBotAuctionOffer lets one AI dummy buyer purchase part or all of
// another AI dummy seller's listing, recording market trade history cleanly.
func (s *Store) BotBuyBotAuctionOffer(ctx context.Context, offerID uint64, buyerBotID int64, qty uint32, now int64) (bought bool, remaining uint32, err error) {
	if offerID == 0 || buyerBotID >= 0 {
		return false, 0, nil
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var berr error
		bought, remaining, berr = botBuyOfferTx(tx, offerID, buyerBotID, qty, now)
		return berr
	})
	return bought, remaining, err
}

// BotBuyBotAuctionOffersBatch executes a batch of AI bot-to-bot trades in a single
// transaction instead of locking and flushing per trade.
func (s *Store) BotBuyBotAuctionOffersBatch(ctx context.Context, trades []BotAuctionTrade, now int64) ([]BotAuctionTradeResult, error) {
	if len(trades) == 0 {
		return nil, nil
	}
	results := make([]BotAuctionTradeResult, len(trades))
	err := s.db.Mutate(func(tx *db100.Tx) error {
		for i, tr := range trades {
			if err := ctx.Err(); err != nil {
				return err
			}
			bought, rem, err := botBuyOfferTx(tx, tr.OfferID, tr.BuyerBotID, tr.Qty, now)
			if err != nil {
				return err
			}
			results[i] = BotAuctionTradeResult{
				OfferID:   tr.OfferID,
				Bought:    bought,
				Remaining: rem,
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func (s *Store) SeedAuctionTradeHistory(ctx context.Context, entries map[uint32][]AuctionHistoryEntry) error {
	if len(entries) == 0 {
		return nil
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		for tmpl, rows := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if tmpl == 0 || len(rows) == 0 {
				continue
			}
			key := strconv.FormatUint(uint64(tmpl), 10)
			if exists, err := tx.Get(townAuctionHistory, key, nil); err != nil {
				return err
			} else if exists {
				continue
			}
			if len(rows) > townAuctionHistoryCap {
				rows = rows[len(rows)-townAuctionHistoryCap:]
			}
			if err := tx.Put(townAuctionHistory, key, rows); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) AuctionPriceStats(ctx context.Context, template uint32) (refPrice uint32, priceHist, volHist [6]uint32, hasData bool, err error) {
	if template == 0 {
		return 0, priceHist, volHist, false, nil
	}
	if err = ctx.Err(); err != nil {
		return 0, priceHist, volHist, false, err
	}
	key := strconv.FormatUint(uint64(template), 10)
	var rows []AuctionHistoryEntry
	ok, gerr := s.db.Get(townAuctionHistory, key, &rows)
	if gerr != nil {
		return 0, priceHist, volHist, false, gerr
	}
	if !ok || len(rows) == 0 {
		return 0, priceHist, volHist, false, nil
	}
	hasData = true
	var sumPrice uint64
	var sumVol uint64
	for _, r := range rows {
		sumPrice += uint64(r.UnitPrice) * uint64(r.Count)
		sumVol += uint64(r.Count)
	}
	if sumVol > 0 {
		avg := sumPrice / sumVol
		if avg > math.MaxUint32 {
			avg = math.MaxUint32
		}
		refPrice = uint32(avg)
	}
	start := 0
	if len(rows) > 6 {
		start = len(rows) - 6
	}
	recent := rows[start:]
	for i, r := range recent {
		idx := 6 - len(recent) + i
		priceHist[idx] = r.UnitPrice
		volHist[idx] = r.Count
	}
	return refPrice, priceHist, volHist, hasData, nil
}

func (s *Store) AllAuctionTradeHistory(ctx context.Context) (out map[uint32][]AuctionHistoryEntry, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	out = make(map[uint32][]AuctionHistoryEntry)
	var loopErr error
	s.db.Each(townAuctionHistory, func(k string, raw json.RawMessage) bool {
		if cerr := ctx.Err(); cerr != nil {
			loopErr = cerr
			return false
		}
		var rows []AuctionHistoryEntry
		if uerr := json.Unmarshal(raw, &rows); uerr != nil {
			loopErr = fmt.Errorf("db100: %s[%s]: %w", townAuctionHistory, k, uerr)
			return false
		}
		if len(rows) == 0 {
			return true
		}
		id, perr := strconv.ParseUint(k, 10, 32)
		if perr != nil {
			return true
		}
		out[uint32(id)] = rows
		return true
	})
	if loopErr != nil {
		return nil, loopErr
	}
	return out, nil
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
	if len(ids) == 0 || len(ids) > TownAuctionMailLimit || (inv.Grant == nil && inv.GrantWithMaterials == nil) || inv.Prepare == nil {
		return Character{}, ErrAuctionRequest
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		row, role, err := auctionCharacter(tx, account, actor)
		if err != nil {
			return err
		}
		var currentMat map[uint32]uint32
		if inv.GrantWithMaterials != nil {
			if _, err := tx.Get(accountMaterialsTable, idKey(account), &currentMat); err != nil {
				return err
			}
			if currentMat == nil {
				currentMat = map[uint32]uint32{}
			}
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
			if inv.GrantWithMaterials != nil {
				snapshot := cloneAccountMaterialsMap(currentMat)
				var matDeltas map[uint32]int64
				role.State, matDeltas, err = inv.GrantWithMaterials(role, m, snapshot)
				if err != nil {
					return err
				}
				currentMat, err = applyMaterialDeltasTx(tx, account, currentMat, matDeltas)
				if err != nil {
					return ErrAuctionFull
				}
			} else {
				role.State, err = inv.Grant(role, m)
				if err != nil {
					return err
				}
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

func (s *Store) TownAuctionCharHistory(ctx context.Context, account, actor int64) (out []AuctionCharHistoryEntry, err error) {
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, _, err := auctionCharacter(tx, account, actor); err != nil {
			return err
		}
		var rows []AuctionCharHistoryEntry
		if _, gerr := tx.Get(townAuctionCharHistory, idKey(actor), &rows); gerr != nil {
			return gerr
		}
		for _, r := range rows {
			if r.Account == account && r.Character == actor {
				out = append(out, r)
			}
		}
		return nil
	})
	return out, err
}

func (s *Store) TownAuctionCharHistoryByID(ctx context.Context, account, actor int64, id uint64) (out AuctionCharHistoryEntry, found bool, err error) {
	if id == 0 {
		return out, false, nil
	}
	rows, err := s.TownAuctionCharHistory(ctx, account, actor)
	if err != nil {
		return out, false, err
	}
	for _, r := range rows {
		if r.ID == id {
			return r, true, nil
		}
	}
	return out, false, nil
}

func (s *Store) UpdateTownAuctionBookmark(ctx context.Context, account, actor int64, template uint32, add bool) error {
	if template == 0 {
		return ErrAuctionRequest
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, _, err := auctionCharacter(tx, account, actor); err != nil {
			return err
		}
		key := idKey(actor)
		var items []uint32
		_, _ = tx.Get(townAuctionBookmarks, key, &items)
		filtered := make([]uint32, 0, len(items)+1)
		for _, id := range items {
			if id != 0 && id != template {
				filtered = append(filtered, id)
			}
		}
		if add {
			if len(filtered) >= townAuctionBookmarkCap {
				filtered = filtered[1:]
			}
			filtered = append(filtered, template)
		}
		return tx.Put(townAuctionBookmarks, key, filtered)
	})
}

func (s *Store) TownAuctionBookmarks(ctx context.Context, account, actor int64) (out []uint32, err error) {
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, _, err := auctionCharacter(tx, account, actor); err != nil {
			return err
		}
		_, gerr := tx.Get(townAuctionBookmarks, idKey(actor), &out)
		return gerr
	})
	return out, err
}

// DeliverDMarketGoldMail queues gold proceeds into a character's town-auction
// mailbox when another player or an AI buyer purchases an Avatar Market listing.
func (s *Store) DeliverDMarketGoldMail(ctx context.Context, account, actor int64, gold uint32) error {
	if account <= 0 || actor <= 0 || gold == 0 {
		return ErrAuctionRequest
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, _, err := auctionCharacter(tx, account, actor); err != nil {
			return err
		}
		return queueAuctionDelivery(tx, TownAuctionDelivery{
			Account:   account,
			Recipient: actor,
			Kind:      "proceeds",
			Gold:      gold,
		})
	})
}
