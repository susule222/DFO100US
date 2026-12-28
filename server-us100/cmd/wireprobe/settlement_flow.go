package main

import (
	"context"
	"crypto/rand"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"encoding/binary"
	"fmt"
	"math"
	"time"
)

func (w *worldSession) dungeonResult(p []byte) ([]outboundPacket, error) {
	if w.nativeWisdomEntryRun() {
		if !w.wisdomTerminalSettled() || !w.completionSent {
			return nil, fmt.Errorf("Wisdom preview requires a verified pillar settlement")
		}
		r, err := protocol.DecodePlayResult(p)
		if err != nil {
			return nil, fmt.Errorf("invalid Wisdom terminal play result")
		}
		if _, ok := r.RankForActor(w.role.WireID); !ok {
			return nil, fmt.Errorf("invalid Wisdom terminal play result")
		}
		if w.resultSent {
			return nil, nil
		}
		// The staged material remains on the ground until picked up. Never
		// pay ordinary clear EXP, FP, cards, quest credit or simulator coins.
		plan, err := w.legacyDungeonResult("wisdom")
		if err != nil {
			return nil, err
		}
		plan = append(plan, w.onPassWisdomClear(time.Now())...)
		if w.activeDungeon != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			plan = append(plan, w.onAdventureDungeonClearForRun(ctx, w.activeDungeon.Definition.ID, 0, true, time.Now())...)
		}
		return plan, nil
	}
	if w == nil || w.activeDungeon == nil || !w.activeDungeon.Completed() || !w.completionSent {
		return nil, fmt.Errorf("result before committed boss completion")
	}
	r, e := protocol.DecodePlayResult(p)
	if e != nil {
		return nil, e
	}
	rankPoint, ok := r.RankForActor(w.role.WireID)
	if !ok {
		return nil, fmt.Errorf("result actor mismatch")
	}
	if w.resultSent {
		return nil, nil
	}
	if w.nativeHalloweenRun() {
		return w.legacyDungeonResult("halloween")
	}
	if w.nativeSpacetimeRun() {
		if !w.spacetimeTerminalCleared() {
			return nil, fmt.Errorf("spacetime result before source terminal destruction")
		}
		plan, err := w.legacyDungeonResult("spacetime")
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		charge, err := w.settleSpacetimeNormal(ctx)
		if err != nil {
			return nil, err
		}
		plan = append(plan, charge...)
		if w.activeDungeon != nil {
			plan = append(plan, w.onAdventureDungeonClearForRun(ctx, w.activeDungeon.Definition.ID, 0, true, time.Now())...)
		}
		return plan, nil
	}
	if w.progression == nil {
		return nil, fmt.Errorf("normal result requires source progression")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	role, receipt, _, e := w.progression.Clear(ctx, w.role, w.activeDungeon, rankPoint, time.Now())
	if e != nil {
		return nil, e
	}
	role.WireID = w.role.WireID
	best := receipt.BestElapsed
	if best == 0 {
		best = receipt.Elapsed
	}
	notice, e := protocol.PlayResultNoticeRecord(role.WireID, receipt.Grade, receipt.Rank, receipt.Elapsed, best, receipt.AllClear, receipt.NewRecord)
	if e != nil {
		return nil, e
	}
	rewards := protocol.ClearRewardUS224State{
		BaseExperience:    receipt.Base,
		ScoreExperience:   receipt.Score,
		NeoExperience:     receipt.NeoExperience,
		GrowthExperience:  receipt.GrowthExperience,
		MonsterExperience: receipt.MonsterExperience,
		RankExperience:    receipt.RankExperience,
		MonsterKillExp:    receipt.MonsterKillExp,
	}
	if w.loot != nil && w.loot.CardPolicy != nil {
		if w.cardPlan == nil {
			var seed uint32
			if e = binary.Read(rand.Reader, binary.LittleEndian, &seed); e != nil {
				return nil, e
			}
			p, err := w.loot.FreezeCards(ctx, role, w.activeDungeon, *w.loot.CardPolicy, seed)
			if err != nil {
				return nil, err
			}
			w.cardPlan = &p
		}
		// Local player receives the frozen card plan in their actual party slot;
		// AI/other party slots mirror gold + item display rows so flipped cards render icons cleanly.
		localSlot := w.partySlotOf(role.WireID)
		if localSlot < 0 || localSlot >= len(rewards.Cards) {
			localSlot = 0
		}
		rewards.Cards[localSlot] = []protocol.CardReward{{Template: 0, Amount: w.cardPlan.Gold}}
		for _, it := range w.cardPlan.Items {
			rewards.Cards[localSlot] = append(rewards.Cards[localSlot], protocol.CardReward{Template: it.Template, Amount: it.Amount})
		}
		if memberCount := w.partyMemberCount(); memberCount > 1 {
			aiCard := make([]protocol.CardReward, 0, 1+len(w.cardPlan.Items))
			if w.cardPlan.Gold > 0 {
				aiCard = append(aiCard, protocol.CardReward{Template: 0, Amount: w.cardPlan.Gold})
			}
			for _, it := range w.cardPlan.Items {
				aiCard = append(aiCard, protocol.CardReward{Template: it.Template, Amount: it.Amount})
			}
			if len(aiCard) > 0 {
				for slot := 0; slot < memberCount && slot < len(rewards.Cards); slot++ {
					if slot == localSlot {
						continue
					}
					cp := make([]protocol.CardReward, len(aiCard))
					copy(cp, aiCard)
					rewards.Cards[slot] = cp
				}
			}
		}
		if len(w.cardPlan.PaidItems) > 0 {
			rewards.GoldCardCost = w.cardPlan.GoldCardCost
		}
		if w.cardPlan.NeoBonusGold > 0 || w.cardPlan.VIPBonusGold > 0 || len(w.cardPlan.NeoItems) > 0 {
			neoGold := uint64(w.cardPlan.NeoBonusGold) + uint64(w.cardPlan.VIPBonusGold)
			if neoGold > math.MaxUint32 {
				neoGold = math.MaxUint32
			}
			rewards.NeoCards[localSlot] = []protocol.CardReward{{Template: 0, Amount: uint32(neoGold)}}
			for _, it := range w.cardPlan.NeoItems {
				rewards.NeoCards[localSlot] = append(rewards.NeoCards[localSlot], protocol.CardReward{Template: it.Template, Amount: it.Amount})
			}
			if w.cardPlan.NeoBonusGold > 0 {
				rewards.NeoCardStyle = 1
			}
		}
	}
	reward, e := protocol.ClearRewardUS224(rewards)
	if e != nil {
		return nil, e
	}
	experience, e := character.ExperiencePayload(role)
	if e != nil {
		return nil, e
	}
	previousLevel := w.level
	w.role, w.level = role, experience[0]
	plan := []outboundPacket{{"dungeon_play_result", 0, 34, notice}, {"dungeon_clear_experience", 0, 37, experience}, {"dungeon_clear_reward", 0, 35, reward}}
	if w.level > previousLevel {
		if w.characters != nil {
			if skillsBody, serr := w.characters.EntrySkills(w.role); serr == nil {
				plan = append(plan, outboundPacket{"clear_levelup_skills_updated", 0, 19, skillsBody})
				plan = appendDarkKnightCombos(plan, w.characters, w.role)
			}
		}
		plan = append(plan, w.onInteractiveEventLevelUp(time.Now())...)
		plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
	}
	if w.quests != nil {
		available, e := w.availableQuestPayload(ctx)
		if e != nil {
			return nil, e
		}
		plan = append(plan, outboundPacket{"clear_available_quests", 0, 21, available})
	}
	plan = append(plan, w.onSummerDungeonClear(ctx, time.Now(), previousLevel)...)
	w.onLotusProperClear(ctx, time.Now(), previousLevel)
	clearSummary := dungeonClearSummary{
		DungeonID:  w.activeDungeon.Definition.ID,
		Difficulty: w.activeDungeon.Difficulty,
		Rank:       receipt.Rank,
		Grade:      receipt.Grade,
		ElapsedMS:  receipt.Elapsed,
		AllClear:   receipt.AllClear,
	}
	if receipt.UnlockedDifficultyState > 1 && w.dungeons != nil {
		if permBody, err := protocol.DungeonPermissionUS([]protocol.DungeonPermissionRow{{
			ID:    clearSummary.DungeonID,
			State: receipt.UnlockedDifficultyState,
		}}); err == nil {
			plan = append(plan, outboundPacket{"dungeon_permission_updated", 0, 5, permBody})
		}
	}
	plan = append(plan, w.onActivityClearWithResult(ctx, clearSummary)...)
	plan = append(plan, w.checkTitleBookAfterDungeonResult(clearSummary)...)
	plan = append(plan, w.onGuildDungeonClear(ctx)...)
	clearExp := uint64(receipt.Base) + uint64(receipt.Score) + uint64(receipt.NeoExperience) + uint64(receipt.GrowthExperience) + uint64(receipt.MonsterExperience)
	optimal := legacyOptimalClear(w.activeDungeon, previousLevel) || previousLevel >= 100
	plan = append(plan, w.onAdventureDungeonClearForRun(ctx, clearSummary.DungeonID, clearExp, optimal, time.Now())...)
	return plan, nil
}
