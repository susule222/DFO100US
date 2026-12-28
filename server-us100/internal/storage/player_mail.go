package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"dfolan/internal/db100"
)

const (
	playerMailTable     = "us100_player_mails"
	playerMailSeqTable  = "us100_player_mail_seq"
	playerMailReadTable = "us100_mail_read_state"

	// PlayerMailIDBase places player/system mail IDs in their own 64-bit namespace
	// (distinct from town auction 1<<62 and legacy preview hashed IDs).
	PlayerMailIDBase uint64 = uint64(2) << 62

	DefaultPlayerMailTTL = 30 * 24 * time.Hour
	DefaultReturnMailTTL = 15 * 24 * time.Hour
)

var (
	ErrMailNotFound      = errors.New("mail not found")
	ErrMailHasAttachment = errors.New("mail still has uncollected attachments")
	ErrMailNotReturnable = errors.New("mail cannot be returned")
	ErrMailOwner         = errors.New("invalid mail ownership")
	ErrMailRecipient     = errors.New("mail recipient not found")
)

// IsPlayerMailID reports whether id belongs to the unified player/system mail namespace.
func IsPlayerMailID(id uint64) bool {
	return id > PlayerMailIDBase && id-PlayerMailIDBase < (uint64(1)<<32)
}

type PlayerMailItem struct {
	Template   uint32          `json:"template"`
	Count      uint32          `json:"count"`
	ItemKind   string          `json:"item_kind,omitempty"`
	Upgrade    byte            `json:"upgrade,omitempty"`
	Durability uint16          `json:"durability,omitempty"`
	Equipment  json.RawMessage `json:"equipment,omitempty"`
	IsCreature bool            `json:"is_creature,omitempty"`
}

type PlayerMail struct {
	ID                uint64          `json:"id"`
	SenderAccount     int64           `json:"sender_account,omitempty"`
	SenderCharID      int64           `json:"sender_char_id,omitempty"`
	SenderName        string          `json:"sender_name"`
	RecipientAccount  int64           `json:"recipient_account"`
	RecipientCharID   int64           `json:"recipient_char_id"`
	RecipientName     string          `json:"recipient_name"`
	Title             string          `json:"title"`
	Body              string          `json:"body"`
	Gold              uint32          `json:"gold,omitempty"`
	Item              *PlayerMailItem `json:"item,omitempty"`
	MailType          uint16          `json:"mail_type"` // 1=normal/player, 2=system
	State             byte            `json:"state"`     // 1=unread, 2=read
	AttachedCollected bool            `json:"attached_collected,omitempty"`
	Deleted           bool            `json:"deleted,omitempty"`
	Returned          bool            `json:"returned,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
	ExpiresAt         time.Time       `json:"expires_at"`
}

func (m PlayerMail) HasUncollectedAttachment() bool {
	if m.AttachedCollected {
		return false
	}
	return m.Gold > 0 || (m.Item != nil && m.Item.Template > 0 && m.Item.Count > 0)
}

func playerMailKey(recipientID int64, mailID uint64) string {
	return idKey(recipientID) + "/" + strconv.FormatUint(mailID, 10)
}

func nextPlayerMailID(tx *db100.Tx) (uint64, error) {
	var seq uint64
	if _, err := tx.Get(playerMailSeqTable, "next", &seq); err != nil {
		return 0, err
	}
	seq++
	if seq >= (uint64(1) << 32) {
		return 0, fmt.Errorf("player mail sequence exhausted")
	}
	if err := tx.Put(playerMailSeqTable, "next", seq); err != nil {
		return 0, err
	}
	return PlayerMailIDBase + seq, nil
}

// LookupCharacterByName finds a live (non-deleted) character by exact name or
// case-insensitive fallback.
func (s *Store) LookupCharacterByName(ctx context.Context, name string) (Character, bool, error) {
	target := strings.TrimSpace(name)
	if target == "" {
		return Character{}, false, nil
	}
	var exact *characterRow
	var fold *characterRow
	err := s.db.Mutate(func(tx *db100.Tx) error {
		for _, k := range tx.Keys("characters") {
			if err := ctx.Err(); err != nil {
				return err
			}
			var r characterRow
			found, err := tx.Get("characters", k, &r)
			if err != nil {
				return err
			}
			if !found || r.DeletedAt != nil {
				continue
			}
			if r.Name == target {
				cp := r
				exact = &cp
				return nil
			}
			if fold == nil && strings.EqualFold(r.Name, target) {
				cp := r
				fold = &cp
			}
		}
		return nil
	})
	if err != nil {
		return Character{}, false, err
	}
	chosen := exact
	if chosen == nil {
		chosen = fold
	}
	if chosen == nil {
		return Character{}, false, nil
	}
	ch, err := chosen.character()
	if err != nil {
		return Character{}, false, err
	}
	return ch, true, nil
}

// SendPlayerMails atomically mutates the sender's inventory/gold via mutateSender
// (which also returns the extracted PlayerMailItems) and delivers one or more
// player mails to the recipient in a single DB transaction.
func (s *Store) SendPlayerMails(
	ctx context.Context,
	senderAccount, senderCharID int64,
	recipientAccount, recipientCharID int64,
	senderName, recipientName, body string,
	postage uint32,
	gold uint32,
	items []PlayerMailItem,
	now time.Time,
	mutateSender func(Character) (json.RawMessage, []PlayerMailItem, error),
) (savedSender Character, created []PlayerMail, err error) {
	if senderAccount <= 0 || senderCharID <= 0 || recipientAccount <= 0 || recipientCharID <= 0 {
		return Character{}, nil, ErrMailRecipient
	}
	if now.IsZero() {
		now = time.Now()
	}
	createdAt := now.UTC()
	expiresAt := createdAt.Add(DefaultPlayerMailTTL)

	err = s.db.Mutate(func(tx *db100.Tx) error {
		senderRow, ok, err := charRowTx(tx, senderAccount, senderCharID, true)
		if err != nil {
			return err
		}
		if !ok {
			return ErrMailOwner
		}
		if _, ok, err := charRowTx(tx, recipientAccount, recipientCharID, true); err != nil {
			return err
		} else if !ok {
			return ErrMailRecipient
		}
		sender, err := senderRow.character()
		if err != nil {
			return err
		}
		resolvedItems := items
		if mutateSender != nil {
			nextState, extracted, merr := mutateSender(sender)
			if merr != nil {
				return merr
			}
			if !json.Valid(nextState) {
				return fmt.Errorf("invalid mutated sender state")
			}
			if extracted != nil {
				resolvedItems = extracted
			}
			sender.State = nextState
			senderRow.State = nextState
			if err := tx.Put("characters", idKey(senderCharID), senderRow); err != nil {
				return err
			}
		}
		_ = postage

		// Build 1 mail if 0 or 1 attachment; otherwise 1 mail per attachment (gold on mail 0).
		n := len(resolvedItems)
		if n == 0 {
			n = 1
		}
		created = make([]PlayerMail, 0, n)
		for i := 0; i < n; i++ {
			id, err := nextPlayerMailID(tx)
			if err != nil {
				return err
			}
			var itemPtr *PlayerMailItem
			if i < len(resolvedItems) {
				it := resolvedItems[i]
				itemPtr = &it
			}
			mailGold := uint32(0)
			if i == 0 {
				mailGold = gold
			}
			m := PlayerMail{
				ID:               id,
				SenderAccount:    senderAccount,
				SenderCharID:     senderCharID,
				SenderName:       senderName,
				RecipientAccount: recipientAccount,
				RecipientCharID:  recipientCharID,
				RecipientName:    recipientName,
				Title:            senderName,
				Body:             body,
				Gold:             mailGold,
				Item:             itemPtr,
				MailType:         1,
				State:            1,
				CreatedAt:        createdAt,
				ExpiresAt:        expiresAt,
			}
			if err := tx.Put(playerMailTable, playerMailKey(recipientCharID, id), m); err != nil {
				return err
			}
			created = append(created, m)
		}
		savedSender = sender
		return nil
	})
	if err != nil {
		return Character{}, nil, err
	}
	return savedSender, created, nil
}

// DeliverSystemMail queues a system/GM mail (MailType=2, SenderCharID=0).
func (s *Store) DeliverSystemMail(
	ctx context.Context,
	account, charID int64,
	senderName, title, body string,
	gold uint32,
	item *PlayerMailItem,
	now time.Time,
) (PlayerMail, error) {
	if account <= 0 || charID <= 0 {
		return PlayerMail{}, ErrMailRecipient
	}
	if now.IsZero() {
		now = time.Now()
	}
	createdAt := now.UTC()
	var out PlayerMail
	err := s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, ok, err := charRowTx(tx, account, charID, true)
		if err != nil {
			return err
		}
		if !ok {
			return ErrMailRecipient
		}
		id, err := nextPlayerMailID(tx)
		if err != nil {
			return err
		}
		if senderName == "" {
			senderName = "System"
		}
		if title == "" {
			title = senderName
		}
		var itemCopy *PlayerMailItem
		if item != nil {
			cp := *item
			itemCopy = &cp
		}
		out = PlayerMail{
			ID:               id,
			SenderName:       senderName,
			RecipientAccount: account,
			RecipientCharID:  charID,
			RecipientName:    row.Name,
			Title:            title,
			Body:             body,
			Gold:             gold,
			Item:             itemCopy,
			MailType:         2,
			State:            1,
			CreatedAt:        createdAt,
			ExpiresAt:        createdAt.Add(DefaultPlayerMailTTL),
		}
		return tx.Put(playerMailTable, playerMailKey(charID, id), out)
	})
	return out, err
}

// ListPlayerMails returns non-deleted, non-expired player/system mails for (account, charID).
func (s *Store) ListPlayerMails(ctx context.Context, account, charID int64, now time.Time) ([]PlayerMail, error) {
	if account <= 0 || charID <= 0 {
		return nil, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	var out []PlayerMail
	err := s.db.Mutate(func(tx *db100.Tx) error {
		prefix := idKey(charID) + "/"
		for _, k := range tx.Keys(playerMailTable) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(k) <= len(prefix) || k[:len(prefix)] != prefix {
				continue
			}
			var m PlayerMail
			found, err := tx.Get(playerMailTable, k, &m)
			if err != nil {
				return err
			}
			if !found || m.Deleted || m.RecipientAccount != account || m.RecipientCharID != charID {
				continue
			}
			if !m.ExpiresAt.IsZero() && now.After(m.ExpiresAt) {
				continue
			}
			if m.State != 2 {
				m.State = 1
			}
			out = append(out, m)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, err
}

// MarkMailsRead persists read state (State=2) for player mails AND non-player mail IDs
// (auction/legacy) in playerMailReadTable.
func (s *Store) MarkMailsRead(ctx context.Context, account, charID int64, ids []uint64) error {
	if account <= 0 || charID <= 0 || len(ids) == 0 {
		return nil
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		if _, ok, err := charRowTx(tx, account, charID, true); err != nil {
			return err
		} else if !ok {
			return ErrMailOwner
		}
		var extRead map[string]bool
		extLoaded := false
		extDirty := false
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if IsPlayerMailID(id) {
				key := playerMailKey(charID, id)
				var m PlayerMail
				found, err := tx.Get(playerMailTable, key, &m)
				if err != nil {
					return err
				}
				if found && !m.Deleted && m.RecipientAccount == account && m.RecipientCharID == charID && m.State != 2 {
					m.State = 2
					if err := tx.Put(playerMailTable, key, m); err != nil {
						return err
					}
				}
				continue
			}
			if !extLoaded {
				extRead = map[string]bool{}
				_, _ = tx.Get(playerMailReadTable, idKey(charID), &extRead)
				if extRead == nil {
					extRead = map[string]bool{}
				}
				extLoaded = true
			}
			sk := strconv.FormatUint(id, 10)
			if !extRead[sk] {
				extRead[sk] = true
				extDirty = true
			}
		}
		if extDirty {
			return tx.Put(playerMailReadTable, idKey(charID), extRead)
		}
		return nil
	})
}

// ReadMailIDSet returns persisted read flags for non-player mail IDs (auction/legacy).
func (s *Store) ReadMailIDSet(ctx context.Context, charID int64) (map[uint64]bool, error) {
	out := map[uint64]bool{}
	if charID <= 0 {
		return out, nil
	}
	err := s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var raw map[string]bool
		if _, err := tx.Get(playerMailReadTable, idKey(charID), &raw); err != nil {
			return err
		}
		for k, v := range raw {
			if !v {
				continue
			}
			if id, err := strconv.ParseUint(k, 10, 64); err == nil {
				out[id] = true
			}
		}
		return nil
	})
	return out, err
}

// DeletePlayerMails deletes player/system mails that have no remaining uncollected attachments.
// Already-deleted mails succeed idempotently.
func (s *Store) DeletePlayerMails(ctx context.Context, account, charID int64, ids []uint64) ([]uint64, error) {
	if account <= 0 || charID <= 0 {
		return nil, ErrMailOwner
	}
	var deleted []uint64
	err := s.db.Mutate(func(tx *db100.Tx) error {
		if _, ok, err := charRowTx(tx, account, charID, true); err != nil {
			return err
		} else if !ok {
			return ErrMailOwner
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !IsPlayerMailID(id) {
				continue
			}
			key := playerMailKey(charID, id)
			var m PlayerMail
			found, err := tx.Get(playerMailTable, key, &m)
			if err != nil {
				return err
			}
			if !found {
				return ErrMailNotFound
			}
			if m.RecipientAccount != account || m.RecipientCharID != charID {
				return ErrMailOwner
			}
			if m.Deleted {
				deleted = append(deleted, id)
				continue
			}
			if m.HasUncollectedAttachment() {
				return ErrMailHasAttachment
			}
			m.Deleted = true
			if err := tx.Put(playerMailTable, key, m); err != nil {
				return err
			}
			deleted = append(deleted, id)
		}
		return nil
	})
	return deleted, err
}

// ReturnPlayerMails returns player-sent mails to their original sender with 15-day expiry.
func (s *Store) ReturnPlayerMails(ctx context.Context, account, charID int64, ids []uint64, now time.Time) ([]PlayerMail, error) {
	if account <= 0 || charID <= 0 {
		return nil, ErrMailOwner
	}
	if now.IsZero() {
		now = time.Now()
	}
	createdAt := now.UTC()
	var returned []PlayerMail
	err := s.db.Mutate(func(tx *db100.Tx) error {
		if _, ok, err := charRowTx(tx, account, charID, true); err != nil {
			return err
		} else if !ok {
			return ErrMailOwner
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !IsPlayerMailID(id) {
				return ErrMailNotReturnable
			}
			key := playerMailKey(charID, id)
			var m PlayerMail
			found, err := tx.Get(playerMailTable, key, &m)
			if err != nil {
				return err
			}
			if !found || m.Deleted || m.RecipientAccount != account || m.RecipientCharID != charID {
				return ErrMailNotFound
			}
			if m.SenderCharID <= 0 || m.SenderAccount <= 0 || m.Returned {
				return ErrMailNotReturnable
			}
			newID, err := nextPlayerMailID(tx)
			if err != nil {
				return err
			}
			var retGold uint32
			var retItem *PlayerMailItem
			if !m.AttachedCollected {
				retGold = m.Gold
				if m.Item != nil {
					cp := *m.Item
					retItem = &cp
				}
			}
			retMail := PlayerMail{
				ID:               newID,
				SenderAccount:    m.RecipientAccount,
				SenderCharID:     m.RecipientCharID,
				SenderName:       m.RecipientName,
				RecipientAccount: m.SenderAccount,
				RecipientCharID:  m.SenderCharID,
				RecipientName:    m.SenderName,
				Title:            "Return: " + m.RecipientName,
				Body:             m.Body,
				Gold:             retGold,
				Item:             retItem,
				MailType:         1,
				State:            1,
				Returned:         true,
				CreatedAt:        createdAt,
				ExpiresAt:        createdAt.Add(DefaultReturnMailTTL),
			}
			m.Deleted = true
			m.Returned = true
			if err := tx.Put(playerMailTable, key, m); err != nil {
				return err
			}
			if err := tx.Put(playerMailTable, playerMailKey(m.SenderCharID, newID), retMail); err != nil {
				return err
			}
			returned = append(returned, retMail)
		}
		return nil
	})
	return returned, err
}

// CollectPlayerMails atomically grants uncollected gold and items via grant.
// Already-collected mails are treated idempotently without re-granting.
func (s *Store) CollectPlayerMails(
	ctx context.Context,
	account, charID int64,
	ids []uint64,
	grant func(Character, PlayerMail) (json.RawMessage, error),
) (saved Character, collected []uint64, err error) {
	if account <= 0 || charID <= 0 || grant == nil {
		return Character{}, nil, ErrMailOwner
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		row, ok, err := charRowTx(tx, account, charID, true)
		if err != nil {
			return err
		}
		if !ok {
			return ErrMailOwner
		}
		role, err := row.character()
		if err != nil {
			return err
		}
		dirty := false
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			key := playerMailKey(charID, id)
			var m PlayerMail
			found, err := tx.Get(playerMailTable, key, &m)
			if err != nil {
				return err
			}
			if !found || m.Deleted || m.RecipientAccount != account || m.RecipientCharID != charID {
				return ErrMailNotFound
			}
			if !m.HasUncollectedAttachment() {
				collected = append(collected, id)
				continue
			}
			nextState, gerr := grant(role, m)
			if gerr != nil {
				return gerr
			}
			if !json.Valid(nextState) {
				return fmt.Errorf("invalid character state after mail grant")
			}
			role.State = nextState
			dirty = true
			m.AttachedCollected = true
			m.Gold = 0
			m.Item = nil
			m.State = 2
			if err := tx.Put(playerMailTable, key, m); err != nil {
				return err
			}
			collected = append(collected, id)
		}
		saved = role
		if dirty {
			row.State = role.State
			return tx.Put("characters", idKey(charID), row)
		}
		return nil
	})
	if err != nil {
		return Character{}, nil, err
	}
	return saved, collected, nil
}
