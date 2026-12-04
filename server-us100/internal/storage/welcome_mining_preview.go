package storage

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/bits"

	"dfolan/internal/catalog"
	"dfolan/internal/db100"
)

type WelcomeMiningView struct {
	Version     int       `json:"state_version"`
	Initialized bool      `json:"ev512_initialized"`
	Pickaxes    uint32    `json:"ev512_pickaxes"`
	Stages      [4]uint32 `json:"ev512_stages"`
	Serial      uint32    `json:"ev512_mining_serial,omitempty"`
}

// PrepareWelcomeMiningPreview merges only mining fields into the account
// event row. The reward, pickaxe and node are committed together. The
// callback must prepare the bag packet without writing to the store.
func (s *Store) PrepareWelcomeMiningPreview(ctx context.Context, account, actor int64, source string,
	rules catalog.WelcomeMiningRules, stage, node uint32,
	prepare func(Character, catalog.WelcomeMiningReward) (json.RawMessage, error),
) (saved Character, st WelcomeMiningView, applied bool, err error) {
	return s.prepareWelcomeMining(ctx, account, actor, source, rules, stage, node, prepare, nil)
}

func (s *Store) prepareWelcomeMining(ctx context.Context, account, actor int64, source string,
	rules catalog.WelcomeMiningRules, stage, node uint32,
	prepare func(Character, catalog.WelcomeMiningReward) (json.RawMessage, error),
	enqueue func(*db100.Tx, catalog.WelcomeMiningReward) error,
) (saved Character, st WelcomeMiningView, applied bool, err error) {
	reward, paired := rules.Row(stage, node)
	checksum, codeErr := hex.DecodeString(source)
	if !paired || account <= 0 || actor <= 0 || codeErr != nil || len(checksum) != 32 || (prepare == nil) == (enqueue == nil) {
		return saved, st, false, fmt.Errorf("invalid 512 preview claim")
	}
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, ok, err := charRowTx(tx, account, actor, true)
		if err != nil {
			return err
		}
		if !ok || row.ConfigVersion != source {
			return fmt.Errorf("512 preview character or source mismatch")
		}
		const table = "event_ui_state"
		key := fmt.Sprintf("account:%d", account)
		raw, ok := tx.Raw(table, key)
		if !ok {
			return nil
		}
		if err := json.Unmarshal(raw, &st); err != nil {
			return err
		}
		if !st.Initialized || st.Version != 2 || st.Pickaxes == 0 {
			return nil
		}
		var completed uint32
		for i, v := range st.Stages {
			if v > 31 || v&(v+1) != 0 || (i > 0 && v != 0 && st.Stages[i-1] != 31) {
				return fmt.Errorf("invalid 512 mining state")
			}
			completed += uint32(bits.OnesCount32(v))
		}
		if st.Serial > completed || st.Pickaxes > 65535 {
			return fmt.Errorf("invalid 512 mining counter")
		}
		if (stage != 0 && st.Stages[stage-1] != 31) || st.Stages[stage] != (1<<node)-1 {
			return nil
		}
		saved, err = row.character()
		if err != nil {
			return err
		}
		var next json.RawMessage
		if enqueue != nil {
			if reward.Template != 0 {
				if err := enqueue(tx, reward); err != nil {
					return err
				}
			}
		} else {
			next, err = prepare(saved, reward)
			if err != nil {
				return err
			}
			if !json.Valid(next) {
				return fmt.Errorf("invalid 512 bag state")
			}
		}
		var state map[string]json.RawMessage
		if err := json.Unmarshal(raw, &state); err != nil {
			return err
		}
		st.Pickaxes--
		st.Stages[stage] |= 1 << node
		st.Serial++
		for k, v := range map[string]any{"ev512_pickaxes": st.Pickaxes, "ev512_stages": st.Stages, "ev512_mining_serial": st.Serial} {
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			state[k] = b
		}
		if err := tx.Put(table, key, state); err != nil {
			return err
		}
		if prepare != nil && reward.Template != 0 {
			row.State, saved.State = next, next
			if err := tx.Put("characters", idKey(actor), row); err != nil {
				return err
			}
		}
		applied = true
		return nil
	})
	return saved, st, applied && err == nil, err
}
