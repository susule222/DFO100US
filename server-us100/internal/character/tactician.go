package character

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"time"
)

func (s *Service) settleTactician(ctx context.Context, c storage.Character) (storage.Character, error) {
	var initial State
	if e := json.Unmarshal(c.State, &initial); e != nil {
		return c, e
	}
	hasPvE := len(initial.TacticianRanks) > 0
	hasPvP := initial.PvPSkills != nil && len(initial.PvPSkills.TacticianRanks) > 0
	if !hasPvE && !hasPvP {
		return c, nil
	}
	end, e := s.Store.TacticianEnd(c.AccountID)
	if e != nil || end > time.Now().Unix() {
		return c, e
	}
	if s.Learning == nil || s.Learning.Source.Checksum != c.ConfigVersion {
		return c, fmt.Errorf("tactician settlement missing skill catalog")
	}
	marshalLedger := func(st State) []byte {
		if st.PvPSkills == nil || len(st.PvPSkills.TacticianRanks) == 0 {
			b, _ := json.Marshal(st.TacticianRanks)
			return b
		}
		b, _ := json.Marshal(struct {
			PvE map[uint16]map[int]int `json:"pve,omitempty"`
			PvP map[uint16]map[int]int `json:"pvp,omitempty"`
		}{PvE: st.TacticianRanks, PvP: st.PvPSkills.TacticianRanks})
		return b
	}
	ledger := marshalLedger(initial)
	key := fmt.Sprintf("tactician-expiry/%d/%x", end, sha256.Sum256(ledger))
	role, _, e := s.Store.CommitCharacterEvent(ctx, c.AccountID, c.ID, c.ConfigVersion, key, "source-tactician-expiry-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		var st State
		if err := json.Unmarshal(cur.State, &st); err != nil {
			return nil, nil, err
		}
		same := marshalLedger(st)
		if string(same) != string(ledger) {
			return nil, nil, fmt.Errorf("skill state changed during settlement")
		}
		settleTree0 := func(spRef, tpRef *uint16, learned map[uint16]byte, slots map[uint16]uint16, tactRanks map[uint16]map[int]int) error {
			if len(tactRanks) == 0 {
				return nil
			}
			sp := int(*spRef)
			tp := int(*tpRef)
			for id, ranks := range tactRanks {
				d, ok := s.Learning.index[c.Profession][id]
				if !ok {
					return fmt.Errorf("missing skill for settlement")
				}
				isTP := d.IsTechnique()
				level := int(learned[id])
				for level > 0 && d.rankNeedFor(int(st.Advancement), int(st.Awakening), level) > int(st.Level) {
					cost, ok := ranks[level]
					if !ok {
						return fmt.Errorf("missing paid skill rank")
					}
					if isTP {
						tp += cost
					} else {
						sp += cost
					}
					level--
				}
				if level == 0 {
					delete(learned, id)
					delete(slots, id)
				} else {
					learned[id] = byte(level)
				}
			}
			if sp > 65535 || tp > 65535 {
				return fmt.Errorf("skill refund overflow")
			}
			*spRef = uint16(sp)
			*tpRef = uint16(tp)
			return nil
		}
		if err := settleTree0(&st.SkillPoints[0], &st.TechniquePoints[0], st.LearnedSkills[0], st.SkillSlots[0], st.TacticianRanks); err != nil {
			return nil, nil, err
		}
		st.TacticianRanks = nil
		if st.PvPSkills != nil && len(st.PvPSkills.TacticianRanks) > 0 {
			EnsurePvPSkills(&st)
			if err := settleTree0(&st.PvPSkills.SkillPoints[0], &st.PvPSkills.TechniquePoints[0], st.PvPSkills.LearnedSkills[0], st.PvPSkills.SkillSlots[0], st.PvPSkills.TacticianRanks); err != nil {
				return nil, nil, err
			}
			st.PvPSkills.TacticianRanks = nil
		}
		state, err := mergeSkillState(cur.State, st)
		return state, json.RawMessage("{}"), err
	})
	role.WireID = c.WireID
	return role, e
}
