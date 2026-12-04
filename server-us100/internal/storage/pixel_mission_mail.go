package storage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const pixelMissionMailTable = "us224_pixel_mission_mail_candidate"

// PixelMissionMail is the isolated lifecycle of one source attachment. It
// does not imply that the candidate is mounted in the ordinary mailbox.
type PixelMissionMail struct {
	ID               uint64
	Recipient        int64
	Template, Amount uint32
	Title, Body      string
	Created          time.Time
	Collected        time.Time
}

// PixelMissionMailScope exposes an already-earned attachment, not a claim
// producer. The standalone candidate record ID never enters this API.
type PixelMissionMailScope struct {
	Owner      PixelFatigueOwner
	Start, End time.Time
	Prize      catalog.PixelKillMissionReward
}

type previewPixelMissionMail struct {
	key  string
	msg  PixelMissionMail
	item catalog.LootItem
}

func (m PixelMissionMailScope) valid() bool {
	_, _, _, _, hasPrize := m.Prize.Attachment()
	_, err := pixelMedicineKey(m.Owner)
	return err == nil && hasPrize && m.Owner.Season == events.SummerSeasonKey(m.Start) &&
		m.Start.Unix() > 0 && m.End.Sub(m.Start) == 42*24*time.Hour
}

func readPreviewPixelMissionMail(tx *db100.Tx, m PixelMissionMailScope, now time.Time) (r previewPixelMissionMail, found bool, err error) {
	key, expect, item, _, err := pixelKillMissionMail(m.Owner, m.Prize)
	if err != nil {
		return r, false, err
	}
	old, found, err := readPixelKillMissionMail(tx, key, expect)
	if err != nil || !found {
		return r, false, err
	}
	if old.Created.Before(m.Start) || !old.Created.Before(m.End) || now.Before(old.Created) ||
		(!old.Collected.IsZero() && now.Before(old.Collected)) {
		return r, false, fmt.Errorf("617 attachment did not originate in the paired trial")
	}
	return previewPixelMissionMail{key, old, item}, true, nil
}

func pixelKillMissionMail(who PixelFatigueOwner, rules catalog.PixelKillMissionReward) (string, PixelMissionMail, catalog.LootItem, uint16, error) {
	key, err := pixelMedicineKey(who)
	award, goal, title, body, valid := rules.Attachment()
	if err != nil || !valid {
		return "", PixelMissionMail{}, catalog.LootItem{}, 0, fmt.Errorf("unverified Pixel reward scope or source")
	}
	id := pixelKillMissionMailID(key)
	if id == 0 {
		return "", PixelMissionMail{}, catalog.LootItem{}, 0, fmt.Errorf("invalid Pixel reward mail ID")
	}
	return key, PixelMissionMail{ID: id, Recipient: who.Role, Template: award.ID, Amount: 1, Title: title, Body: body}, award, goal, nil
}

func pixelKillMissionMailID(key string) uint64 {
	hash := sha256.Sum256([]byte("pixel-limited-kill-mail/v1/" + key))
	return binary.LittleEndian.Uint64(hash[:8]) & 0x7fffffffffffffff
}

func readPixelKillMissionMailMark(tx *db100.Tx, key string) (bool, error) {
	var m PixelMissionMail
	found, err := tx.Get(pixelMissionMailTable, key, &m)
	if err == nil && found && (m.ID == 0 || m.ID != pixelKillMissionMailID(key) ||
		m.Recipient <= 0 || !strings.HasSuffix(key, "/"+idKey(m.Recipient)) ||
		m.Template != catalog.PixelKillMissionRewardItem || m.Amount != 1 || m.Created.IsZero() ||
		m.Title != "event_617_mail_title_02" || m.Body != "event_617_mail_msg_02" ||
		(!m.Collected.IsZero() && m.Collected.Before(m.Created))) {
		return false, fmt.Errorf("inconsistent Pixel kill mission reward marker")
	}
	return found, err
}

func readPixelKillMissionMail(tx *db100.Tx, key string, expect PixelMissionMail) (m PixelMissionMail, found bool, err error) {
	found, err = tx.Get(pixelMissionMailTable, key, &m)
	if err == nil && found && (m.ID != expect.ID || m.Recipient != expect.Recipient || m.Template != expect.Template ||
		m.Amount != expect.Amount || m.Title != expect.Title || m.Body != expect.Body || m.Created.IsZero() ||
		(!m.Collected.IsZero() && m.Collected.Before(m.Created))) {
		err = fmt.Errorf("inconsistent Pixel reward mail")
	}
	return
}

// PreparePixelKillMissionReward is an isolated domain operation. It takes
// neither a wire record ID nor the displayed progress as proof of completion.
// The server-owned encounter count and the single outbox row are checked in
// one transaction. prepare only constructs a reply and cannot do I/O.
func (s *Store) PreparePixelKillMissionReward(ctx context.Context, who PixelFatigueOwner, rules catalog.PixelKillMissionReward,
	now time.Time, prepare func(PixelMissionMail) error,
) (PixelMissionMail, bool, error) {
	if prepare == nil {
		return PixelMissionMail{}, false, fmt.Errorf("missing Pixel reward preparation")
	}
	return s.preparePixelKillMissionReward(ctx, who, rules, now, func(_ *db100.Tx, m PixelMissionMail, created bool) error {
		if !created {
			return nil
		}
		return prepare(m)
	})
}

// PreparePixelKillMissionRewardView renders from the same transaction as
// the new or replayed outbox record. The caller can prepare bytes only.
func (s *Store) PreparePixelKillMissionRewardView(ctx context.Context, who PixelFatigueOwner, rules catalog.PixelKillMissionReward,
	fatigue catalog.LegacyPixelRules, day string, now time.Time, prepare func(PixelCandidateView, bool) error,
) (PixelMissionMail, bool, error) {
	key, err := pixelMedicineKey(who)
	if err != nil || prepare == nil {
		return PixelMissionMail{}, false, fmt.Errorf("invalid isolated Pixel reward view")
	}
	return s.preparePixelKillMissionReward(ctx, who, rules, now, func(tx *db100.Tx, _ PixelMissionMail, created bool) error {
		state, err := readPixelCandidateFatigue(tx, who, day, fatigue)
		if err != nil {
			return err
		}
		out := PixelCandidateView{Fatigue: state}
		if err := readPixelCandidateExtras(tx, key, &out); err != nil {
			return err
		}
		out.HasKillReward = true // same staged outbox provides the durable mark
		return prepare(out, created)
	})
}

func (s *Store) preparePixelKillMissionReward(ctx context.Context, who PixelFatigueOwner, rules catalog.PixelKillMissionReward,
	now time.Time, prepare func(*db100.Tx, PixelMissionMail, bool) error,
) (mail PixelMissionMail, created bool, err error) {
	key, expect, _, goal, err := pixelKillMissionMail(who, rules)
	if err != nil || now.IsZero() || prepare == nil {
		return mail, false, fmt.Errorf("invalid isolated Pixel reward preparation")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		var kills uint32
		if _, err := tx.Get(pixelEncounterKillsTable, key, &kills); err != nil {
			return err
		}
		if kills < uint32(goal) {
			return fmt.Errorf("Pixel kill reward is not ready")
		}
		old, found, err := readPixelKillMissionMail(tx, key, expect)
		if err != nil {
			return err
		}
		if found {
			if now.Before(old.Created) {
				return fmt.Errorf("stale Pixel reward time")
			}
			mail = old
			return prepare(tx, old, false)
		}
		mail = expect
		mail.Created = now.UTC()
		if err := prepare(tx, mail, true); err != nil {
			return err
		}
		if err := tx.Put(pixelMissionMailTable, key, mail); err != nil {
			return err
		}
		created = true
		return nil
	})
	if err != nil {
		return PixelMissionMail{}, false, err
	}
	return
}

func (s *Store) ReadPixelKillMissionMail(ctx context.Context, who PixelFatigueOwner, rules catalog.PixelKillMissionReward,
	now time.Time,
) (mail PixelMissionMail, pending bool, err error) {
	key, expect, _, _, err := pixelKillMissionMail(who, rules)
	if err != nil || now.IsZero() {
		return mail, false, fmt.Errorf("invalid isolated Pixel mail read")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := validatePixelMedicineRole(ctx, tx, who); err != nil {
			return err
		}
		m, found, err := readPixelKillMissionMail(tx, key, expect)
		if err == nil && found && m.Collected.IsZero() && !now.Before(m.Created) {
			mail, pending = m, true
		}
		return err
	})
	return
}

// CollectPixelKillMissionMail commits an ordinary bag attachment and the
// consume mark together. It does not apply the emoticon's STK use action.
func (s *Store) CollectPixelKillMissionMail(ctx context.Context, who PixelFatigueOwner, rules catalog.PixelKillMissionReward,
	now time.Time, id uint64, grant func(Character, catalog.LootItem, uint32) (json.RawMessage, error),
) (saved Character, applied bool, err error) {
	key, expect, item, _, err := pixelKillMissionMail(who, rules)
	if err != nil || id != expect.ID || now.IsZero() || grant == nil {
		return saved, false, fmt.Errorf("invalid Pixel attachment request")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, exists, err := charRowTx(tx, who.Account, who.Role, true)
		if err != nil {
			return err
		}
		if !exists || row.ConfigVersion != who.Source {
			return fmt.Errorf("Pixel attachment actor/source mismatch")
		}
		m, found, err := readPixelKillMissionMail(tx, key, expect)
		if err != nil {
			return err
		}
		if !found || now.Before(m.Created) || (!m.Collected.IsZero() && now.Before(m.Collected)) {
			return fmt.Errorf("Pixel attachment is missing or not yet available")
		}
		saved, err = row.character()
		if err != nil || !m.Collected.IsZero() {
			return err // Valid replay reads the current bag, never pays twice.
		}
		next, err := grant(saved, item, m.Amount)
		if err != nil {
			return err
		}
		if !json.Valid(next) {
			return fmt.Errorf("invalid Pixel reward bag")
		}
		row.State, saved.State, m.Collected = next, next, now.UTC()
		if err := tx.Put("characters", idKey(who.Role), row); err != nil {
			return err
		}
		if err := tx.Put(pixelMissionMailTable, key, m); err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err != nil {
		return Character{}, false, err
	}
	return
}
