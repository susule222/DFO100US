package character

import (
	"context"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"
)

type ClearReceipt struct {
	progression.ClearGain
	Source, Run       string
	Elapsed           uint32
	BestElapsed       uint32
	NewRecord         bool
	AllClear          bool
	MonsterExperience uint32
	RankExperience    [4]uint32               `json:"rank_experience,omitempty"`
	MonsterKillExp    []protocol.MonsterKillExp `json:"monster_kill_exp,omitempty"`
	NeoExperience           uint32                  `json:"neo_experience,omitempty"`
	GrowthExperience        uint32                  `json:"growth_experience,omitempty"`
	UnlockedDifficultyState byte                    `json:"unlocked_difficulty_state,omitempty"`
}

func (s *ProgressionService) Clear(ctx context.Context, role storage.Character, run *dungeon.Session, rank byte, now time.Time) (storage.Character, ClearReceipt, bool, error) {
	var receipt ClearReceipt
	fail := func(e error) (storage.Character, ClearReceipt, bool, error) { return role, receipt, false, e }
	if run == nil || !run.Completed() || run.StartedAt.IsZero() || now.Before(run.StartedAt) {
		return fail(fmt.Errorf("clear reward requires completed owned run"))
	}
	b, e := hex.DecodeString(run.RunID)
	if e != nil || len(b) != 16 {
		return fail(fmt.Errorf("invalid clear run identity"))
	}
	key := "clear:" + run.RunID
	kills, e := s.Store.MonsterRunKills(ctx, role.AccountID, role.ID, run.RunID)
	if e != nil {
		return fail(e)
	}
	monsterTotal, rankExp, killExp := aggregateRunKills(kills)
	if monsterTotal > math.MaxUint32 {
		return fail(fmt.Errorf("result monster experience out of range"))
	}
	activeContracts, e := s.Store.ActivePremiumKinds(role.AccountID, now)
	if e != nil {
		return fail(e)
	}
	expMult := s.expMultiplier(ctx, role, now, !run.Definition.NoFatigue)
	saved, applied, e := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, s.Catalog.Source.Checksum, key, s.Rules.Model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		diff := run.Difficulty
		if int(diff) >= len(s.Catalog.DifficultyRates) {
			diff = 0
		}
		gain, e := progression.DungeonClear(s.Catalog, run.Definition, diff, rank)
		if e != nil {
			return nil, nil, e
		}
		if expMult > 1.0 {
			scaledBase := math.Floor(float64(gain.Base) * expMult)
			if scaledBase > float64(math.MaxUint32) {
				scaledBase = float64(math.MaxUint32)
			}
			scaledScore := math.Floor(float64(gain.Score) * expMult)
			if scaledScore > float64(math.MaxUint32) {
				scaledScore = float64(math.MaxUint32)
			}
			if scaledBase+scaledScore > float64(math.MaxUint32) {
				scaledScore = float64(math.MaxUint32) - scaledBase
			}
			gain.Base = uint32(scaledBase)
			gain.Score = uint32(scaledScore)
		}
		baseTotal := uint64(gain.Base) + uint64(gain.Score)
		var neoBonus, growthBonus uint32
		if activeContracts[storage.NeoPremiumPlusKind] {
			n := baseTotal * 10 / 100
			if n > math.MaxUint32 {
				n = math.MaxUint32
			}
			neoBonus = uint32(n)
		}
		if activeContracts[storage.GrowthContractKind] {
			g := baseTotal * 20 / 100
			if g > math.MaxUint32 {
				g = math.MaxUint32
			}
			growthBonus = uint32(g)
		}
		next, _, e := s.ApplyGain(current, baseTotal+uint64(neoBonus)+uint64(growthBonus))
		if e != nil {
			return nil, nil, e
		}
		elapsed := now.Sub(run.StartedAt).Milliseconds()
		if elapsed > math.MaxUint32 {
			return nil, nil, fmt.Errorf("clear duration out of range")
		}
		state, best, improved, e := saveClearRecord(next.State, run.Definition.ID, uint32(elapsed))
		if e != nil {
			return nil, nil, e
		}
		state, unlockedState, e := saveDungeonDifficultyUnlock(state, run.Definition.ID, diff, rank)
		if e != nil {
			return nil, nil, e
		}
		next.State = state
		all := true
		for _, room := range run.Maze.Rooms {
			monsters, visited := run.Visited[room.Map]
			if !visited {
				all = false
			}
			for _, m := range monsters {
				if !m.NonCombat && !run.Dead[m.Entity] {
					all = false
				}
			}
		}
		outcome, e := json.Marshal(ClearReceipt{
			ClearGain:         gain,
			Source:            s.Catalog.Source.Checksum,
			Run:               run.RunID,
			Elapsed:           uint32(elapsed),
			BestElapsed:       best,
			NewRecord:         improved,
			AllClear:          all,
			MonsterExperience: uint32(monsterTotal),
			RankExperience:    rankExp,
			MonsterKillExp:    killExp,
			NeoExperience:           neoBonus,
			GrowthExperience:        growthBonus,
			UnlockedDifficultyState: unlockedState,
		})
		return next.State, outcome, e
	})
	if e != nil {
		return fail(e)
	}
	raw, e := s.Store.CharacterEventReceipt(ctx, role.AccountID, role.ID, key)
	if e != nil {
		return fail(e)
	}
	if e = json.Unmarshal(raw, &receipt); e != nil {
		return fail(e)
	}
	if receipt.Source != s.Catalog.Source.Checksum || receipt.Run != run.RunID || receipt.Rank != rank {
		return fail(fmt.Errorf("clear retry conflicts with saved result"))
	}
	return saved, receipt, applied, nil
}

// The supported dungeon flow currently admits Normal solo difficulty only.
// Keep the record in the same character transaction as the clear reward.
func saveClearRecord(raw json.RawMessage, dungeonID, elapsed uint32) (json.RawMessage, uint32, bool, error) {
	if elapsed == 0 || dungeonID == 0 {
		return nil, 0, false, fmt.Errorf("invalid clear record")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, 0, false, err
	}
	records := map[string]uint32{}
	if b := fields["dungeon_best_times"]; len(b) > 0 {
		if err := json.Unmarshal(b, &records); err != nil {
			return nil, 0, false, err
		}
	}
	if records == nil {
		records = map[string]uint32{}
	}
	key := fmt.Sprintf("%d:normal:solo", dungeonID)
	best := records[key]
	improved := best == 0 || elapsed < best
	if improved {
		best = elapsed
		records[key] = best
	}
	fields["dungeon_best_times"], _ = json.Marshal(records)
	out, err := json.Marshal(fields)
	return out, best, improved, err
}

func saveDungeonDifficultyUnlock(raw json.RawMessage, dungeonID uint32, difficulty, rank byte) (json.RawMessage, byte, error) {
	if dungeonID == 0 {
		return raw, 0, nil
	}
	var candidate byte
	switch difficulty {
	case 0: // Normal A+ -> Expert (2)
		if rank >= 60 {
			candidate = 2
		}
	case 1: // Expert S+ -> Master (3)
		if rank >= 80 {
			candidate = 3
		}
	case 2: // Master SSS -> King (4)
		if rank >= 99 {
			candidate = 4
		}
	case 3: // King SSS -> Slayer (5)
		if rank >= 99 {
			candidate = 5
		}
	}
	if candidate == 0 {
		return raw, 0, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, 0, err
	}
	states := map[string]byte{}
	if b := fields["dungeon_clear_states"]; len(b) > 0 {
		if err := json.Unmarshal(b, &states); err != nil {
			return nil, 0, err
		}
	}
	if states == nil {
		states = map[string]byte{}
	}
	key := strconv.FormatUint(uint64(dungeonID), 10)
	cur := states[key]
	if cur < 1 {
		cur = 1
	}
	if candidate <= cur {
		return raw, 0, nil
	}
	states[key] = candidate
	fields["dungeon_clear_states"], _ = json.Marshal(states)
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, 0, err
	}
	return out, candidate, nil
}

func clampUint32(v uint64) uint32 {
	if v > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}

func aggregateRunKills(kills []storage.MonsterRunKill) (uint64, [4]uint32, []protocol.MonsterKillExp) {
	var total uint64
	var rankSums [4]uint64
	var bossCount uint64
	killExp := make([]protocol.MonsterKillExp, 0, len(kills))
	for _, k := range kills {
		total += k.Gain
		combatRank := protocol.CombatMonsterRank(k.Rank)
		switch {
		case combatRank == 3:
			rankSums[3] += k.Gain
			bossCount++
		case combatRank == 1:
			rankSums[1] += k.Gain
		case combatRank == 2 || k.Named:
			rankSums[2] += k.Gain
		default:
			rankSums[0] += k.Gain
		}
		if k.Entity > 0 && k.Gain > 0 {
			killExp = append(killExp, protocol.MonsterKillExp{
				Entity: k.Entity,
				Exp:    clampUint32(k.Gain),
			})
		}
	}
	if bossCount > 1 {
		rankSums[3] /= bossCount
	}
	var rankExp [4]uint32
	for i := range rankSums {
		rankExp[i] = clampUint32(rankSums[i])
	}
	return total, rankExp, killExp
}
