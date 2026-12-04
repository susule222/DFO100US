package storage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const wisdomQuestOutbox = "us224_wisdom_quest_candidate_mail"
const wisdomQuestMailLimit = 40 // <=32 date buckets, <=6 weeks, and 2 season goals

type WisdomQuestMailScope struct {
	Owner      WisdomOwner
	Start, End time.Time
	Rules      catalog.WisdomQuestMailRules
}

func (m WisdomQuestMailScope) valid() bool {
	_, hasGoals := m.Rules.Goal(3)
	o := m.Owner
	digest, err := hex.DecodeString(o.Source)
	return hasGoals && err == nil && len(digest) == 32 && o.Account > 0 && o.Role > 0 &&
		o.Season == events.SummerSeasonKey(m.Start) && m.Start.Unix() > 0 && m.End.After(m.Start) &&
		m.End.Sub(m.Start) <= 31*24*time.Hour
}

func (m WisdomQuestMailScope) active(t time.Time) bool {
	return !t.Before(m.Start) && t.Before(m.End)
}

func (m WisdomQuestMailScope) walletKey() string {
	return m.Owner.Source + "/" + m.Owner.Season + "/" + idKey(m.Owner.Account)
}

func (m WisdomQuestMailScope) prefix() string {
	return m.walletKey() + "/" + idKey(m.Owner.Role) + "/"
}

type wisdomQuestMail struct {
	ID                 uint64
	Goal               int
	Period             string
	Amount             uint32
	Created, Collected time.Time
}

type wisdomQuestMailRecord struct {
	key string
	msg wisdomQuestMail
}

func wisdomQuestMailID(key string) uint64 {
	d := sha256.Sum256([]byte("wisdom-4165-quest-mail/v1/" + key))
	return binary.LittleEndian.Uint64(d[:8]) & 0x7fffffffffffffff
}

func wisdomQuestMailSuffix(goal int, period string) (string, bool) {
	switch goal {
	case 0, 1:
		d, err := time.Parse(time.DateOnly, period)
		if err != nil || goal == 1 && d.Weekday() != time.Tuesday {
			return "", false
		}
	case 2, 3:
		if period != "season" {
			return "", false
		}
	default:
		return "", false
	}
	return fmt.Sprintf("%d/%s", goal, period), true
}

// PrepareWisdomQuestMail marks the goal and creates the role's attachment in
// the account transaction. It cannot directly credit the wallet.
func (s *Store) PrepareWisdomQuestMail(ctx context.Context, m WisdomQuestMailScope, when WisdomRunPeriod, now time.Time,
	r catalog.LegacyWisdomRules, goal int, prepare func(events.WisdomState) error,
) (events.WisdomState, bool, error) {
	want, paired := m.Rules.Goal(goal)
	if !m.valid() || !m.active(now) || !paired || goal >= len(r.Economy.Goals) || r.Economy.Goals[goal] != want || prepare == nil {
		return events.WisdomState{}, false, fmt.Errorf("unpaired 4165 quest attachment")
	}
	period := "season"
	if goal == 0 {
		period = when.Day
	} else if goal == 1 {
		period = when.Week
	}
	suffix, ok := wisdomQuestMailSuffix(goal, period)
	if !ok {
		return events.WisdomState{}, false, fmt.Errorf("invalid 4165 quest mail reset period")
	}
	key, o := m.prefix()+suffix, m.Owner
	msg := wisdomQuestMail{ID: wisdomQuestMailID(key), Goal: goal, Period: period, Amount: want.Stones, Created: now.UTC()}
	return s.mutateWisdomAccount(ctx, o.Account, o.Role, o.Source, o.Season,
		fmt.Sprintf("quest-mail-%d-%s", goal, period), func(tx *db100.Tx, _ characterRow, st *events.WisdomState) error {
			if err := st.MovePeriod(when.Day, when.Week); err != nil {
				return err
			}
			amount, err := st.MarkQuestMailed(r, goal)
			if _, exists := tx.Raw(wisdomQuestOutbox, key); err != nil || exists || msg.ID == 0 || amount != msg.Amount {
				return fmt.Errorf("invalid or duplicate 4165 quest mail")
			}
			if err := prepare(*st); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			return tx.Put(wisdomQuestOutbox, key, msg)
		})
}

func readWisdomQuestMailbox(tx *db100.Tx, m WisdomQuestMailScope, now time.Time) (map[uint64]wisdomQuestMailRecord, error) {
	out := make(map[uint64]wisdomQuestMailRecord)
	for _, key := range tx.Keys(wisdomQuestOutbox) {
		suffix, own := strings.CutPrefix(key, m.prefix())
		if !own {
			continue
		}
		var msg wisdomQuestMail
		if ok, err := tx.Get(wisdomQuestOutbox, key, &msg); !ok || err != nil {
			return nil, fmt.Errorf("could not read 4165 quest attachment")
		}
		want, goalOK := m.Rules.Goal(msg.Goal)
		tag, periodOK := wisdomQuestMailSuffix(msg.Goal, msg.Period)
		if !goalOK || !periodOK || tag != suffix || msg.Amount != want.Stones || msg.ID == 0 ||
			msg.ID != wisdomQuestMailID(key) || out[msg.ID].key != "" || !m.active(msg.Created) || now.Before(msg.Created) ||
			(!msg.Collected.IsZero() && (now.Before(msg.Collected) || msg.Collected.Before(msg.Created))) {
			return nil, fmt.Errorf("invalid 4165 quest attachment")
		}
		out[msg.ID] = wisdomQuestMailRecord{key, msg}
		if len(out) > wisdomQuestMailLimit {
			return nil, fmt.Errorf("4165 quest mail exceeds the reset bound")
		}
	}
	return out, nil
}

func collectWisdomQuestAttachment(tx *db100.Tx, m WisdomQuestMailScope, mail wisdomQuestMailRecord, now time.Time) (uint32, bool, error) {
	var row wisdomAccountRow
	if ok, err := tx.Get(wisdomAccountTable, m.walletKey(), &row); err != nil || !ok ||
		row.RunRole < 0 || (row.State.ActiveRun != nil) != (row.RunRole > 0) {
		return 0, false, fmt.Errorf("missing 4165 account wallet")
	}
	if !mail.msg.Collected.IsZero() {
		return row.State.Stones, false, nil
	}
	if mail.msg.Amount > math.MaxUint32-row.State.Stones {
		return 0, false, fmt.Errorf("4165 wallet overflow")
	}
	row.State.Stones += mail.msg.Amount
	mail.msg.Collected = now.UTC()
	if err := tx.Put(wisdomAccountTable, m.walletKey(), row); err != nil {
		return 0, false, err
	}
	if err := tx.Put(wisdomQuestOutbox, mail.key, mail.msg); err != nil {
		return 0, false, err
	}
	return row.State.Stones, true, nil
}
