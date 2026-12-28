package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/quest"
	"encoding/binary"
	"fmt"
	"time"
)

type tournamentRewardState struct {
	runID         string
	dungeonID     uint32
	normalCards   [4]protocol.TournamentRewardCard
	specialCards  [4]protocol.TournamentRewardCard
	normalPicked  [4]byte
	specialPicked [4]byte
	normalDone    bool
	specialDone   bool
}

var (
	tournamentNormalRewardDefs = [4]struct {
		itemID uint32
		count  uint32
	}{
		{3037, 10},    // Clear Cube Fragment
		{2680778, 5},  // Endless Eternity
		{2600014, 3},  // Demon Invitation
		{10000070, 5}, // Powerful Energy
	}
	tournamentSpecialRewardDefs = [4]struct {
		itemID uint32
		count  uint32
	}{
		{3037, 20},     // Clear Cube Fragment
		{2680778, 10},  // Endless Eternity
		{2600014, 5},   // Demon Invitation
		{10000070, 10}, // Powerful Energy
	}
)

func (w *worldSession) resolveTournamentRewardItem(preferred uint32) uint32 {
	if w != nil && w.loot != nil && w.loot.Catalog.Items != nil {
		if _, ok := w.loot.Catalog.Items[preferred]; ok {
			return preferred
		}
		if _, ok := w.loot.Catalog.Items[3037]; ok {
			return 3037
		}
	}
	return preferred
}

func (w *worldSession) buildTournamentRewardState(s *dungeon.Session) *tournamentRewardState {
	tr := &tournamentRewardState{
		runID:         s.RunID,
		dungeonID:     s.Definition.ID,
		normalPicked:  [4]byte{0xFF, 0xFF, 0xFF, 0xFF},
		specialPicked: [4]byte{0xFF, 0xFF, 0xFF, 0xFF},
	}
	for i := 0; i < 4; i++ {
		tr.normalCards[i] = protocol.TournamentRewardCard{
			ItemID: w.resolveTournamentRewardItem(tournamentNormalRewardDefs[i].itemID),
			Count:  tournamentNormalRewardDefs[i].count,
		}
		tr.specialCards[i] = protocol.TournamentRewardCard{
			ItemID: w.resolveTournamentRewardItem(tournamentSpecialRewardDefs[i].itemID),
			Count:  tournamentSpecialRewardDefs[i].count,
		}
	}
	return tr
}

func (w *worldSession) tournamentClearRewardPacket() (outboundPacket, error) {
	if w == nil || w.activeDungeon == nil {
		return outboundPacket{}, fmt.Errorf("tournament clear reward without active run")
	}
	if w.tournamentReward == nil || w.tournamentReward.runID != w.activeDungeon.RunID {
		w.tournamentReward = w.buildTournamentRewardState(w.activeDungeon)
	}
	clearExp := uint32(10000)
	if w.activeDungeon.Definition.BasisLevel > 0 {
		clearExp = w.activeDungeon.Definition.BasisLevel * 120
	}
	payload, err := protocol.TournamentClearReward(protocol.TournamentClearRewardState{
		Rank:         protocol.TournamentRankWin,
		ClearExp:     clearExp,
		NormalCards:  w.tournamentReward.normalCards[:],
		SpecialCards: w.tournamentReward.specialCards[:],
	})
	if err != nil {
		return outboundPacket{}, err
	}
	return outboundPacket{
		Name:    "tournament_clear_reward",
		Kind:    0,
		ID:      protocol.NotiTournamentClearReward,
		Payload: payload,
	}, nil
}

func (w *worldSession) tournamentRewardSelectState(p []byte) ([]outboundPacket, error) {
	if w == nil || w.activeDungeon == nil || !w.activeDungeon.Definition.Tournament || w.tournamentReward == nil {
		return nil, fmt.Errorf("tournament reward state without completed tournament")
	}
	for _, b := range p {
		if b != 0 {
			return nil, fmt.Errorf("unsupported tournament reward state option")
		}
	}
	return []outboundPacket{{
		Name:    "tournament_reward_state_ack",
		Kind:    1,
		ID:      protocol.CmdTournamentRewardSelectState,
		Payload: protocol.TournamentRewardSelectStateAck(),
	}}, nil
}

func (w *worldSession) tournamentRewardSelect(p []byte) ([]outboundPacket, error) {
	if w == nil || w.activeDungeon == nil || !w.activeDungeon.Definition.Tournament || w.tournamentReward == nil {
		return nil, fmt.Errorf("tournament reward select without completed tournament")
	}
	req, err := protocol.DecodeTournamentRewardSelect(p)
	if err != nil {
		return nil, err
	}
	tr := w.tournamentReward
	var grant protocol.TournamentRewardCard
	newlyPicked := false
	if req.IsSpecial {
		if !tr.specialDone {
			tr.specialPicked[req.CardIndex] = 0
			tr.specialDone = true
			grant = tr.specialCards[req.CardIndex]
			newlyPicked = true
		}
	} else {
		if !tr.normalDone {
			tr.normalPicked[req.CardIndex] = 0
			tr.normalDone = true
			grant = tr.normalCards[req.CardIndex]
			newlyPicked = true
		}
	}
	plan := []outboundPacket{{
		Name:    "tournament_reward_select_ack",
		Kind:    1,
		ID:      protocol.CmdTournamentRewardSelect,
		Payload: protocol.TournamentRewardSelectAck(tr.normalPicked[:], tr.specialPicked[:]),
	}}
	if newlyPicked && w.loot != nil && grant.ItemID != 0 && grant.Count > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		dropKey := fmt.Sprintf("tournament-card:%s:%v:%d", tr.runID, req.IsSpecial, req.CardIndex)
		invPkts, gerr := w.grantDirectQuestDrops(ctx, dropKey, []quest.QuestDropAward{{Template: grant.ItemID, Amount: grant.Count}}, "tournament_reward_inventory")
		if gerr != nil {
			return nil, gerr
		}
		plan = append(plan, invPkts...)
	}
	return plan, nil
}

// tournamentSettlementExit handles CMD 72 (F10 retry, F11 select another
// dungeon, F12 return to town) after a Shonan tournament dungeon completes via
// NOTI 374 / CMD 449 / CMD 450 instead of ordinary NOTI 31 / CMD 46..71.
func (w *worldSession) tournamentSettlementExit(r protocol.SettlementExit) (*dungeon.Session, []outboundPacket, error) {
	if w == nil || w.activeDungeon == nil || !w.activeDungeon.Definition.Tournament || !w.activeDungeon.Completed() {
		return nil, nil, fmt.Errorf("tournament exit before owned completion")
	}
	ack := outboundPacket{"settlement_focus_ack", 1, 72, protocol.SettlementExitSuccess(r)}
	if r.State == 2 {
		return nil, []outboundPacket{ack}, nil
	}
	// Capture reward state before routing because leaveDungeon clears w.tournamentReward.
	tr := w.tournamentReward
	var pending *dungeon.Session
	var nextCatalog *catalog.DungeonCatalog
	var route []outboundPacket
	var e error
	switch r.Option {
	case 0:
		copy := *w
		copy.activeDungeon = nil
		copy.activeDungeonCatalog = nil
		copy.tournamentReward = nil
		request := make([]byte, 32)
		binary.LittleEndian.PutUint32(request, w.activeDungeon.Definition.ID)
		request[4] = w.activeDungeon.Difficulty
		binary.LittleEndian.PutUint16(request[9:], 65535)
		binary.LittleEndian.PutUint32(request[16:], uint32(w.activeDungeon.Maze.Quest))
		pending, route, e = copy.selectDungeon(request)
		nextCatalog = copy.activeDungeonCatalog
		if pending != nil {
			w.role = copy.role
		}
	case 1:
		copy := *w
		copy.activeDungeon = nil
		copy.activeDungeonCatalog = nil
		copy.tournamentReward = nil
		route, e = copy.dungeonGate(make([]byte, 8))
	case 2, 3:
		route, e = w.leaveDungeon()
		if e == nil {
			route = route[1:]
		}
	default:
		return nil, nil, fmt.Errorf("unsupported tournament settlement exit option %d", r.Option)
	}
	if e != nil {
		return nil, nil, e
	}
	var plan []outboundPacket
	if tr != nil && !tr.normalDone {
		tr.normalPicked[0] = 0
		tr.normalDone = true
		card := tr.normalCards[0]
		if w.loot != nil && card.ItemID != 0 && card.Count > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			dropKey := fmt.Sprintf("tournament-card:%s:false:0", tr.runID)
			invPkts, gerr := w.grantDirectQuestDrops(ctx, dropKey, []quest.QuestDropAward{{Template: card.ItemID, Amount: card.Count}}, "tournament_reward_inventory")
			if gerr != nil {
				return nil, nil, gerr
			}
			plan = append(plan, invPkts...)
		}
	}
	if pending != nil {
		w.activeDungeonCatalog = nextCatalog
	}
	ack.Name = "settlement_exit_ack"
	plan = append(plan, ack)
	plan = append(plan, route...)
	return pending, plan, nil
}
