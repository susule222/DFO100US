package storage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
)

const welcomeMiningOutbox = "us224_welcome_mining_candidate_mail"

type WelcomeMiningMailScope struct {
	Account, Role int64
	Source        string
	Rules         catalog.WelcomeMiningRules
	Items         catalog.WelcomeMiningMailItems
}

func (s WelcomeMiningMailScope) valid() bool {
	_, rows := s.Rules.Row(0, 1)
	_, items := s.Items.Item(catalog.SpacetimeTicketAccount)
	return s.Account > 0 && s.Role > 0 && len(s.Source) == 64 && rows && items
}

type welcomeMiningMail struct {
	ID                 uint64
	Recipient          int64
	Source             string
	Template, Amount   uint32
	Title, Body        string
	Created, Collected time.Time
}

type welcomeMiningMailRecord struct {
	key string
	msg welcomeMiningMail
}

func (s WelcomeMiningMailScope) key(stage, node uint32) string {
	return fmt.Sprintf("%d/%d/%s/%d/%d", s.Account, s.Role, s.Source, stage, node)
}

func welcomeMiningMailID(key string) uint64 {
	sum := sha256.Sum256([]byte("welcome-mining-512-mail/v1/" + key))
	return binary.LittleEndian.Uint64(sum[:8]) & 0x7fffffffffffffff
}

// QueueWelcomeMiningMail uses the same account grid as preview direct
// delivery. The node, pickaxe and outbox entry either all commit or none do.
// Mail belongs to the issuing role, even though the delivered STK is
// account-bound and the mining progress is shared by the account.
func (s *Store) QueueWelcomeMiningMail(ctx context.Context, who WelcomeMiningMailScope,
	stage, node uint32, now time.Time,
) (Character, WelcomeMiningView, bool, error) {
	if !who.valid() || now.Unix() <= 0 {
		return Character{}, WelcomeMiningView{}, false, fmt.Errorf("invalid 512 mail issue scope")
	}
	key := who.key(stage, node)
	return s.prepareWelcomeMining(ctx, who.Account, who.Role, who.Source, who.Rules, stage, node, nil,
		func(tx *db100.Tx, reward catalog.WelcomeMiningReward) error {
			item, ok := who.Items.Item(reward.Template)
			id := welcomeMiningMailID(key)
			if _, exists := tx.Raw(welcomeMiningOutbox, key); !ok || item.ID != reward.Template || id == 0 || exists {
				return fmt.Errorf("invalid or duplicate 512 attachment")
			}
			return tx.Put(welcomeMiningOutbox, key, welcomeMiningMail{ID: id, Recipient: who.Role, Source: who.Source,
				Template: reward.Template, Amount: reward.Count, Title: catalog.WelcomeMiningMailTitle,
				Body: catalog.WelcomeMiningMailBody, Created: now.UTC()})
		})
}

func readWelcomeMiningMailbox(tx *db100.Tx, who WelcomeMiningMailScope, now time.Time, onlyPending bool,
) (map[uint64]welcomeMiningMailRecord, error) {
	found := make(map[uint64]welcomeMiningMailRecord)
	for stage := range uint32(4) {
		for node := range uint32(5) {
			key := who.key(stage, node)
			var m welcomeMiningMail
			ok, err := tx.Get(welcomeMiningOutbox, key, &m)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			reward, known := who.Rules.Row(stage, node)
			item, paired := who.Items.Item(m.Template)
			if !known || !paired || item.ID != m.Template || m.Template != reward.Template || m.Amount != reward.Count ||
				m.ID == 0 || m.ID != welcomeMiningMailID(key) || found[m.ID].key != "" ||
				m.Source != who.Source || m.Recipient != who.Role || m.Created.Unix() <= 0 || now.Before(m.Created) ||
				(!m.Collected.IsZero() && (m.Collected.Before(m.Created) || now.Before(m.Collected))) ||
				m.Title != catalog.WelcomeMiningMailTitle || m.Body != catalog.WelcomeMiningMailBody {
				return nil, fmt.Errorf("invalid 512 attachment record")
			}
			if !onlyPending || m.Collected.IsZero() {
				found[m.ID] = welcomeMiningMailRecord{key, m}
			}
		}
	}
	return found, nil
}
