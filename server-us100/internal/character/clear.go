package character

import (
	"context"
	"dfolan/internal/dungeon"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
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
	NeoExperience     uint32 `json:"neo_experience,omitempty"`
	GrowthExperience  uint32 `json:"growth_experience,omitempty"`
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
	monsterTotal, e := s.Store.MonsterRunExperience(ctx, role.AccountID, role.ID, run.RunID)
	if e != nil {
		return fail(e)
	}
	if monsterTotal > math.MaxUint32 {
		return fail(fmt.Errorf("result monster experience out of range"))
	}
	activeContracts, e := s.Store.ActivePremiumKinds(role.AccountID, now)
	if e != nil {
		return fail(e)
	}
	expMult := s.expMultiplier(ctx, role, now, !run.Definition.NoFatigue)
	saved, applied, e := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, s.Catalog.Source.Checksum, key, s.Rules.Model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		gain, e := progression.DungeonClear(s.Catalog, run.Definition, 0, rank)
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
			NeoExperience:     neoBonus,
			GrowthExperience:  growthBonus,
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
