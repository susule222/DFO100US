package storage

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"dfolan/internal/db100"
)

type eventRow struct {
	CharacterID   int64           `json:"character_id"`
	EventKey      string          `json:"event_key"`
	ConfigVersion string          `json:"config_version"`
	Model         string          `json:"model"`
	Outcome       json.RawMessage `json:"outcome"`
	CreatedAt     string          `json:"created_at"`
}

func eventKey(id int64, key string) string { return idKey(id) + "/" + key }

func (s *Store) MigrateCharacterEvents(ctx context.Context) error { return nil }

func (s *Store) CharacterEventReceipt(ctx context.Context, account, id int64, key string) (json.RawMessage, error) {
	if _, ok, e := s.charRow(account, id, false); e != nil {
		return nil, e
	} else if !ok {
		return nil, ErrNoRows
	}
	var r eventRow
	found, e := s.db.Get("character_events", eventKey(id, key), &r)
	if e != nil {
		return nil, e
	}
	if !found {
		return nil, ErrNoRows
	}
	return r.Outcome, nil
}

// MonsterRunKill summarizes a single monster kill receipt committed during a run.
type MonsterRunKill struct {
	Entity uint32
	Rank   byte
	Named  bool
	Gain   uint64
}

// MonsterRunKills returns the committed per-monster kill receipts of one run
// sorted by ascending entity id.
func (s *Store) MonsterRunKills(ctx context.Context, account, id int64, runID string) ([]MonsterRunKill, error) {
	if _, ok, e := s.charRow(account, id, false); e != nil {
		return nil, e
	} else if !ok {
		return nil, ErrNoRows
	}
	prefix := idKey(id) + "/monster:" + runID + ":"
	var kills []MonsterRunKill
	s.db.Each("character_events", func(key string, raw json.RawMessage) bool {
		if !strings.HasPrefix(key, prefix) {
			return true
		}
		var r eventRow
		if json.Unmarshal(raw, &r) != nil {
			return true
		}
		var outcome struct {
			Gain   json.Number `json:"gain"`
			Entity uint32      `json:"entity"`
			Rank   byte        `json:"rank"`
			Named  bool        `json:"named"`
		}
		if json.Unmarshal(r.Outcome, &outcome) != nil {
			return true
		}
		gain, err := outcome.Gain.Int64()
		if err != nil || gain <= 0 {
			return true
		}
		entity := outcome.Entity
		if entity == 0 {
			if idx := strings.LastIndexByte(key, ':'); idx >= 0 && idx+1 < len(key) {
				if parsed, perr := strconv.ParseUint(key[idx+1:], 10, 32); perr == nil {
					entity = uint32(parsed)
				}
			}
		}
		kills = append(kills, MonsterRunKill{
			Entity: entity,
			Rank:   outcome.Rank,
			Named:  outcome.Named,
			Gain:   uint64(gain),
		})
		return true
	})
	sort.Slice(kills, func(i, j int) bool { return kills[i].Entity < kills[j].Entity })
	return kills, nil
}

// MonsterRunExperience sums the recorded per-monster gains of one run for
// this character — the clear path's receipt total, replacing the old SQL
// SUM over the event table.
func (s *Store) MonsterRunExperience(ctx context.Context, account, id int64, runID string) (uint64, error) {
	kills, e := s.MonsterRunKills(ctx, account, id, runID)
	if e != nil {
		return 0, e
	}
	var total uint64
	for _, k := range kills {
		total += k.Gain
	}
	return total, nil
}

// CommitCharacterEvent owns atomic state/receipt persistence. Its callback is
// pure domain code and runs only under the database write lock, which
// serialises it exactly like the owning character's row lock used to.
// Retries never recompute a reward using a later level or changed rules.
func (s *Store) CommitCharacterEvent(ctx context.Context, account, id int64, version, key, model string, apply func(Character) (json.RawMessage, json.RawMessage, error)) (Character, bool, error) {
	return s.commitEvent(ctx, account, id, version, key, model, apply, nil)
}

// CommitCharacterEventWithContracts applies the contract days collected by apply
// inside the same database transaction as the inventory mutation and receipt.
// apply must not call back into the store.
func (s *Store) CommitCharacterEventWithContracts(ctx context.Context, account, id int64, version, key, model string, days map[byte]int64, apply func(Character) (json.RawMessage, json.RawMessage, error)) (Character, bool, error) {
	return s.commitEvent(ctx, account, id, version, key, model, apply, days)
}

// Contract kind IDs from US100 etc/premiumlist_new.etc (checked by HasPremium 0x143a56b00).
const (
	ConquerorContractKind byte = 22
	TacticianContractKind byte = 27
	GrowthContractKind    byte = 79
	CubeContractKind      byte = 92
	VIPContractKind       byte = 120
)

// Types and seven-day terms are from etc/premiumlist_new.etc (items 45,33,10000389,2660410).
var neoKinds = [...]byte{ConquerorContractKind, TacticianContractKind, GrowthContractKind, CubeContractKind}

type NeoPremium struct {
	Kind    byte
	Seconds uint64
}

func (s *Store) ActivePremiumKinds(account int64, now time.Time) (map[byte]bool, error) {
	if s == nil || account <= 0 {
		return nil, nil
	}
	var times map[byte]int64
	_, e := s.db.Get("us224_account_premium", idKey(account), &times)
	if e != nil {
		return nil, e
	}
	ts := now.Unix()
	active := make(map[byte]bool, len(times))
	for k, end := range times {
		if end > ts {
			active[k] = true
		}
	}
	return active, nil
}

func (s *Store) NeoPremiumSeconds(account int64) ([]NeoPremium, error) {
	var times map[byte]int64
	_, e := s.db.Get("us224_account_premium", idKey(account), &times)
	if e != nil {
		return nil, e
	}
	now := time.Now().Unix()
	var rows []NeoPremium
	for _, k := range shopPremiumKinds {
		if end := times[k]; end > now {
			rows = append(rows, NeoPremium{k, uint64(end - now)})
		}
	}
	return rows, nil
}
func (s *Store) CommitNeoContractBox(ctx context.Context, account, id int64, version, key string, apply func(Character) (json.RawMessage, json.RawMessage, error)) (Character, bool, error) {
	return s.commitEvent(ctx, account, id, version, key, "US224-neo-bonus-v1", apply, map[byte]int64{
		ConquerorContractKind: 7, TacticianContractKind: 7, GrowthContractKind: 7, CubeContractKind: 7,
	})
}
func (s *Store) commitEvent(ctx context.Context, account, id int64, version, key, model string, apply func(Character) (json.RawMessage, json.RawMessage, error), days map[byte]int64) (Character, bool, error) {
	var role Character
	decoded, e := hex.DecodeString(version)
	if e != nil || len(decoded) != 32 || key == "" || len(key) > 200 || model == "" || len(model) > 100 || apply == nil {
		return role, false, fmt.Errorf("invalid character event")
	}
	var applied bool
	e = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, ok, e := charRowTx(tx, account, id, true)
		if e != nil {
			return e
		}
		if !ok {
			return ErrNoRows
		}
		if row.ConfigVersion != version {
			return fmt.Errorf("character event source mismatch")
		}
		var prior eventRow
		found, e := tx.Get("character_events", eventKey(id, key), &prior)
		if e != nil {
			return e
		}
		if found {
			if prior.Model != model {
				return fmt.Errorf("character event model mismatch")
			}
			role, e = row.character()
			return e
		}
		role, e = row.character()
		if e != nil {
			return e
		}
		state, outcome, e := apply(role)
		if e != nil {
			return e
		}
		if !json.Valid(state) || !json.Valid(outcome) {
			return fmt.Errorf("invalid event JSON")
		}
		if len(days) != 0 {
			var times map[byte]int64
			_, err := tx.Get("us224_account_premium", idKey(account), &times)
			if err != nil {
				return err
			}
			if times == nil {
				times = map[byte]int64{}
			}
			now := time.Now().UTC().Unix()
			for k, count := range days {
				if k == 0 || k >= 126 || count <= 0 || count > 36500 {
					return fmt.Errorf("invalid premium duration")
				}
				base := times[k]
				if base < now {
					base = now
				}
				if base > 1<<62 {
					return fmt.Errorf("invalid premium end time")
				}
				times[k] = base + count*86400
			}
			if err = tx.Put("us224_account_premium", idKey(account), times); err != nil {
				return err
			}
		}
		rec := eventRow{CharacterID: id, EventKey: key, ConfigVersion: version, Model: model, Outcome: outcome, CreatedAt: nowStamp()}
		if e = tx.Put("character_events", eventKey(id, key), rec); e != nil {
			return e
		}
		row.State = state
		if e = tx.Put("characters", idKey(id), row); e != nil {
			return e
		}
		role.State = state
		applied = true
		return nil
	})
	if e != nil {
		return role, false, e
	}
	return role, applied, nil
}
