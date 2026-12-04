package storage

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"strings"
	"time"

	"dfolan/internal/db100"
	"dfolan/internal/events"
)

const summerMailTable = "us224_summer_attendance_candidate_mail"

type SummerMailScope struct {
	Account, Role int64
	Source        string
	Start, End    time.Time
}

func (s SummerMailScope) validAt(now time.Time) bool {
	return s.canCollect(now) && now.Before(s.End)
}

func (s SummerMailScope) canCollect(now time.Time) bool {
	return s.Account > 0 && s.Role > 0 && s.Source != "" && s.Start.Unix() > 0 && s.End.Unix() <= math.MaxInt32 &&
		s.End.After(s.Start) && !now.Before(s.Start)
}

type SummerAttendanceMail struct {
	ID                  uint64
	Recipient           int64
	Source, Title, Body string
	Template, Amount    uint32
	Created, Collected  time.Time
}

func summerMailPrefix(account, id int64, season string) string {
	return idKey(account) + "/" + season + "/" + idKey(id) + "/"
}

func summerMailID(key string) uint64 {
	sum := sha256.Sum256([]byte("summer-612-attachment/v1/" + key))
	return binary.LittleEndian.Uint64(sum[:8]) & 0x7fffffffffffffff
}

func summerMailAward(suffix string) uint32 {
	switch suffix {
	case "milestone/0", "milestone/1":
		return 10323961
	case "milestone/2", "milestone/3":
		return 10323962
	}
	if day, ok := strings.CutPrefix(suffix, "daily/"); ok {
		if _, err := time.Parse(time.DateOnly, day); err == nil {
			return events.SummerDailyBox
		}
	}
	return 0
}

func stageSummerMail(tx *db100.Tx, account, id int64, source, season, day string, now time.Time,
	before, after events.SummerAttendanceState, template uint32,
) error {
	var suffix string
	if template == events.SummerDailyBox && !before.ClaimedToday && after.ClaimedToday &&
		after.TotalDays == before.TotalDays+1 && after.WeeklyDays == before.WeeklyDays+1 {
		suffix = "daily/" + day
	} else if delta := after.Milestones ^ before.Milestones; bits.OnesCount32(delta) == 1 && after.Milestones&delta != 0 {
		suffix = fmt.Sprintf("milestone/%d", bits.TrailingZeros32(delta))
	}
	if want := summerMailAward(suffix); want == 0 || want != template {
		return fmt.Errorf("summer claim and source mail differ")
	}
	key := summerMailPrefix(account, id, season) + suffix
	msg := SummerAttendanceMail{ID: summerMailID(key), Recipient: id, Source: source,
		Title: "event_612_1_mail_title", Body: "event_612_1_mail_msg", Template: template, Amount: 1, Created: now.UTC()}
	if _, exists := tx.Raw(summerMailTable, key); msg.ID == 0 || exists {
		return fmt.Errorf("invalid or duplicate summer attachment")
	}
	return tx.Put(summerMailTable, key, msg)
}

type summerMailRecord struct {
	key string
	msg SummerAttendanceMail
}

func readSummerMailbox(tx *db100.Tx, who SummerMailScope, now time.Time) (characterRow, map[uint64]summerMailRecord, error) {
	row, ok, err := charRowTx(tx, who.Account, who.Role, true)
	if err != nil {
		return row, nil, err
	}
	if !ok || row.ConfigVersion != who.Source {
		return row, nil, ErrNoRows
	}
	prefix := summerMailPrefix(who.Account, who.Role, events.SummerSeasonKey(who.Start))
	found := map[uint64]summerMailRecord{}
	for _, k := range tx.Keys(summerMailTable) {
		suffix, match := strings.CutPrefix(k, prefix)
		if !match {
			continue
		}
		var m SummerAttendanceMail
		if ok, err := tx.Get(summerMailTable, k, &m); err != nil || !ok {
			return row, nil, fmt.Errorf("could not read summer attachment %q", suffix)
		}
		if want := summerMailAward(suffix); want == 0 || m.ID == 0 || m.ID != summerMailID(k) || found[m.ID].key != "" ||
			m.Template != want || m.Amount != 1 || m.Source != who.Source || m.Recipient != who.Role ||
			m.Title != "event_612_1_mail_title" || m.Body != "event_612_1_mail_msg" || !who.validAt(m.Created) ||
			now.Before(m.Created) || (!m.Collected.IsZero() && (m.Collected.Before(m.Created) || now.Before(m.Collected))) {
			return row, nil, fmt.Errorf("invalid summer attachment %q", suffix)
		}
		found[m.ID] = summerMailRecord{k, m}
	}
	if len(found) > events.SummerTotalLimit+4 {
		return row, nil, fmt.Errorf("summer mailbox exceeds source reward count")
	}
	return row, found, nil
}

func (s *Store) ListSummerAttendanceMail(ctx context.Context, who SummerMailScope, now time.Time) (result []SummerAttendanceMail, err error) {
	if !who.canCollect(now) {
		return nil, fmt.Errorf("invalid summer mailbox scope")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, found, err := readSummerMailbox(tx, who, now)
		if err != nil {
			return err
		}
		for _, m := range found {
			if m.msg.Collected.IsZero() {
				result = append(result, m.msg)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Created.Equal(result[j].Created) {
			return result[i].ID < result[j].ID
		}
		return result[i].Created.Before(result[j].Created)
	})
	return result, nil
}

func (s *Store) CollectSummerAttendanceMail(ctx context.Context, who SummerMailScope, now time.Time, ids []uint64,
	grant func(Character, uint32) (json.RawMessage, error), prepare func(Character) error,
) (saved Character, n int, err error) {
	if !who.canCollect(now) || len(ids) < 1 || len(ids) > events.SummerTotalLimit+4 || grant == nil || prepare == nil {
		return Character{}, 0, fmt.Errorf("invalid summer attachment request")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, found, err := readSummerMailbox(tx, who, now)
		if err != nil {
			return err
		}
		saved, err = row.character()
		if err != nil {
			return err
		}
		seen := make(map[uint64]bool, len(ids))
		for _, id := range ids {
			r, ok := found[id]
			if !ok || seen[id] {
				return fmt.Errorf("unknown or repeat summer attachment")
			}
			seen[id] = true
			if !r.msg.Collected.IsZero() {
				continue
			}
			next, err := grant(saved, r.msg.Template)
			if err != nil || !json.Valid(next) {
				return fmt.Errorf("summer attachment bag write rejected")
			}
			saved.State = next
			r.msg.Collected = now.UTC()
			if err := tx.Put(summerMailTable, r.key, r.msg); err != nil {
				return err
			}
			n++
		}
		if err := prepare(saved); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		row.State = saved.State
		return tx.Put("characters", idKey(who.Role), row)
	})
	if err != nil {
		return Character{}, 0, err
	}
	return
}
