package main

import (
	"context"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
	"encoding/binary"
	"time"
)

func (w *worldSession) partyRun() (*partyDungeonRun, bool) {
	if w == nil || w.hub == nil {
		return nil, false
	}
	snap, ok := w.hub.PartySnapshotOf(w)
	if !ok || snap.Dungeon == nil {
		return nil, false
	}
	return snap.Dungeon, true
}

func (w *worldSession) partyClearDungeonRun() {
	if w == nil || w.hub == nil {
		return
	}
	w.hub.mu.Lock()
	if w.party != nil {
		w.party.Dungeon = nil
	}
	w.hub.mu.Unlock()
}

// partyClearDungeonRunIfEmpty clears party.Dungeon on single-player CMD 42 leave
// only when no other real party member still holds an active dungeon session.
func (w *worldSession) partyClearDungeonRunIfEmpty() {
	if w == nil || w.hub == nil {
		return
	}
	w.hub.mu.Lock()
	if w.party != nil {
		stillActive := false
		for _, m := range w.party.Members {
			if !m.IsAI && m.Session != nil && m.Session != w && m.Session.activeDungeon != nil {
				stillActive = true
				break
			}
		}
		if !stillActive {
			w.party.Dungeon = nil
		}
	}
	w.hub.mu.Unlock()
}

func (w *worldSession) partyEnterDungeonSelect(gateReq []byte, leaderPlan []outboundPacket) {
	if w == nil || w.hub == nil {
		return
	}
	snap, ok := w.hub.PartySnapshotOf(w)
	if !ok || len(snap.realSessions()) <= 1 {
		return
	}
	// Strip leader ACK 15 so peers only receive notifications (NOTI 11 / NOTI 9 / NOTI 27).
	var gateNotis []outboundPacket
	for _, pkt := range leaderPlan {
		if pkt.Kind == 1 && pkt.ID == 15 {
			continue
		}
		if pkt.Kind == 0 && (pkt.ID == 9 || pkt.ID == 11) {
			continue
		}
		gateNotis = append(gateNotis, pkt)
	}
	partyPayload, perr := w.hub.buildPartyInfoPayload(snap)
	for _, m := range snap.realSessions() {
		if m == w || m.activeDungeon != nil {
			continue
		}
		oldPos := m.state.Position
		m.selectingDungeon = true
		m.setTownAIView(false, 0, 0)
		w.hub.BroadcastAreaLeave(m, m.role.WireID, m.channelCtx, oldPos.Town, oldPos.Area)
		var pkts []outboundPacket
		if p2pPkt, hasP2P, err := m.syncAndBuildP2PForSnapshot(snap); err == nil && hasP2P {
			pkts = append(pkts, p2pPkt)
		}
		if perr == nil {
			pkts = append(pkts, outboundPacket{Name: "party_info_gate", Kind: 0, ID: 9, Payload: partyPayload})
		}
		if len(gateNotis) > 0 {
			pkts = append(pkts, gateNotis...)
		} else if len(gateReq) > 0 {
			if peerGate, gerr := m.dungeonGate(gateReq); gerr == nil {
				for _, pkt := range peerGate {
					if pkt.Kind == 1 && pkt.ID == 15 {
						continue
					}
					pkts = append(pkts, pkt)
				}
			}
		}
		w.hub.pushPackets(m, pkts)
	}
}

func (w *worldSession) partyStartDungeonRun(s *dungeon.Session, leaderPlan []outboundPacket) {
	if w == nil || w.hub == nil || s == nil {
		return
	}
	w.hub.mu.Lock()
	if w.party == nil || len(w.party.Members) <= 1 {
		w.hub.mu.Unlock()
		return
	}
	var seed uint32
	for _, pkt := range leaderPlan {
		if pkt.Kind == 0 && pkt.ID == 29 && len(pkt.Payload) >= 7 {
			// StartMapUS100 writes Seed at bytes [3:7].
			seed = binary.LittleEndian.Uint32(pkt.Payload[3:7])
			break
		}
	}
	run := newPartyDungeonRun(s, seed)
	w.party.Dungeon = run
	snap := snapshotPartyLocked(w.party)
	w.hub.mu.Unlock()

	peerTickets := w.pendingPeerHellTickets
	w.pendingPeerHellTickets = nil
	realPeers := snap.realSessions()
	if len(realPeers) <= 1 {
		return
	}
	partyPayload, perr := w.hub.buildPartyInfoPayload(snap)
	var sharedNotis []outboundPacket
	for _, pkt := range leaderPlan {
		if pkt.Kind == 0 && (pkt.ID == 28 || pkt.ID == 29 || pkt.ID == protocol.NotiTournamentInfo || pkt.ID == protocol.NotiTournamentMapInfo) {
			sharedNotis = append(sharedNotis, pkt)
		}
	}
	for _, m := range realPeers {
		if m == w {
			continue
		}
		oldPos := m.state.Position
		m.activeDungeon = s
		m.activeDungeonCatalog = w.activeDungeonCatalog
		m.selectingDungeon = false
		m.wornScenePending = true
		m.dungeonStatusSynced = false
		m.deathSent = map[uint16]bool{}
		m.drops = nil
		m.completionSent = false
		m.resultSent = false
		m.tournamentReward = nil
		m.resetCards()
		m.setTownAIView(false, 0, 0)
		m.clearDisguiseState()
		w.hub.BroadcastAreaLeave(m, m.role.WireID, m.channelCtx, oldPos.Town, oldPos.Area)

		var pkts []outboundPacket
		if p2pPkt, hasP2P, err := m.syncAndBuildP2PForSnapshot(snap); err == nil && hasP2P {
			pkts = append(pkts, p2pPkt)
		}
		if perr == nil {
			pkts = append(pkts, outboundPacket{Name: "party_info_dungeon_start", Kind: 0, ID: 9, Payload: partyPayload})
		}
		if len(peerTickets[m]) > 0 {
			pkts = append(pkts, peerTickets[m]...)
		}
		pkts = append(pkts, sharedNotis...)
		w.hub.pushPackets(m, pkts)
	}
}

func (w *worldSession) partyRoomMoved(next *dungeon.Session, movePlan []outboundPacket) {
	if w == nil || w.hub == nil || next == nil {
		return
	}
	snap, ok := w.hub.PartySnapshotOf(w)
	if !ok || len(snap.realSessions()) <= 1 {
		return
	}
	if snap.Dungeon != nil {
		snap.Dungeon.mu.Lock()
		snap.Dungeon.Shared = next
		snap.Dungeon.mu.Unlock()
	}
	var notis []outboundPacket
	for _, pkt := range movePlan {
		if pkt.Kind == 1 && pkt.ID == 45 {
			continue
		}
		notis = append(notis, pkt)
	}
	if len(notis) == 0 {
		return
	}
	for _, m := range snap.realSessions() {
		if m == w {
			continue
		}
		m.activeDungeon = next
		w.hub.pushPackets(m, notis)
	}
}

// partyTryDedupeMonsterDeath returns true if another real party member already
// reported the death of entity in the shared dungeon run.
func (w *worldSession) partyTryDedupeMonsterDeath(entity uint16) bool {
	run, ok := w.partyRun()
	if !ok {
		return false
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	return run.DeadConfirmed[entity]
}

// partyBroadcastMonsterDeath marks entity dead in the shared run and pushes the
// exact same NOTI 38 drop body + XP/quest credit to all other real party members.
func (w *worldSession) partyBroadcastMonsterDeath(entity uint16, deathBody []byte, unowned, hasSourceMonster bool) {
	if w == nil || w.hub == nil {
		return
	}
	snap, ok := w.hub.PartySnapshotOf(w)
	if !ok || len(snap.realSessions()) <= 1 {
		return
	}
	if snap.Dungeon != nil {
		snap.Dungeon.mu.Lock()
		snap.Dungeon.DeadConfirmed[entity] = true
		snap.Dungeon.mu.Unlock()
	}
	for _, m := range snap.realSessions() {
		if m == w {
			continue
		}
		if m.deathSent == nil {
			m.deathSent = map[uint16]bool{}
		}
		if m.deathSent[entity] {
			continue
		}
		m.deathSent[entity] = true
		var pkts []outboundPacket
		peerDeathBody := deathBody
		isDynamicHell := m.activeDungeon != nil && m.activeDungeon.IsHellRoom() &&
			m.activeDungeon.DynamicEntities != nil && m.activeDungeon.DynamicEntities[entity]
		if m.activeDungeon != nil && m.activeDungeon.IsHellRoom() && m.loot != nil && !unowned && (hasSourceMonster || isDynamicHell) &&
			!m.nativeSpacetimeRun() && !m.activeDungeon.Definition.Tournament {
			peerDeathBody = protocol.MonsterDeathConfirmed(entity)
			if snap.Dungeon != nil {
				snap.Dungeon.mu.Lock()
			}
			if err := m.ensureDropSession(); err == nil {
				if rows, derr := m.drops.Death(m.activeDungeon, entity); derr == nil {
					if encoded, eerr := protocol.MonsterDeathDrops(entity, rows); eerr == nil {
						peerDeathBody = encoded
					}
				}
			}
			if snap.Dungeon != nil {
				snap.Dungeon.mu.Unlock()
			}
		}
		if len(peerDeathBody) > 0 {
			pkts = append(pkts, outboundPacket{Name: "monster_death_confirmed", Kind: 0, ID: 38, Payload: peerDeathBody})
		}
		if m.quests != nil && hasSourceMonster && !m.nativeLegacyDungeonRun() && m.activeDungeon != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if changed, err := m.quests.MonsterKilled(ctx, m.role, m.activeDungeon, entity); err == nil && changed {
				_, _ = m.quests.RefreshLedger(ctx, m.role)
				if active, err := m.quests.Active(ctx, m.role); err == nil {
					if qpkts, err := m.questTriggerPackets("hunt_quest_triggers", active); err == nil {
						pkts = append(pkts, qpkts...)
					}
				}
			}
			cancel()
		}
		if m.progression != nil && !unowned && hasSourceMonster && !m.nativeLegacyDungeonRun() && m.activeDungeon != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			prevLv := m.level
			if saved, _, err := m.progression.Monster(ctx, m.role, m.activeDungeon, entity); err == nil {
				saved.WireID = m.role.WireID
				if p, err := character.ExperiencePayload(saved); err == nil {
					m.role = saved
					m.level = p[0]
					pkts = append(pkts, outboundPacket{Name: "monster_experience_updated", Kind: 0, ID: 37, Payload: p})
					if m.level > prevLv {
						if m.characters != nil {
							if skillsBody, serr := m.characters.EntrySkills(m.role); serr == nil {
								pkts = append(pkts, outboundPacket{Name: "monster_levelup_skills_updated", Kind: 0, ID: 19, Payload: skillsBody})
								pkts = appendDarkKnightCombos(pkts, m.characters, m.role)
							}
						}
						pkts = append(pkts, m.onInteractiveEventLevelUp(time.Now())...)
					}
				}
			}
			cancel()
		}
		if !unowned && (hasSourceMonster || isDynamicHell) && m.monsterCollection != nil && !m.nativeLegacyDungeonRun() && m.activeDungeon != nil && !m.activeDungeon.Definition.Tournament {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			pkts = append(pkts, m.onMonsterCollectionKill(ctx, entity, isDynamicHell)...)
			cancel()
		}
		w.hub.pushPackets(m, pkts)
	}
}

func (w *worldSession) partyBroadcastHellPillarDrops(entity uint16) {
	if w == nil || w.hub == nil {
		return
	}
	snap, ok := w.hub.PartySnapshotOf(w)
	if !ok || len(snap.realSessions()) <= 1 {
		return
	}
	for _, m := range snap.realSessions() {
		if m == w || m.activeDungeon == nil || m.loot == nil || m.nativeSpacetimeRun() || m.activeDungeon.Definition.Tournament {
			continue
		}
		var rows []protocol.SceneDrop
		var derr error
		if snap.Dungeon != nil {
			snap.Dungeon.mu.Lock()
		}
		m.activeDungeon.MarkHellPillarBroken(m.activeDungeon.Room.Map)
		if derr = m.ensureDropSession(); derr == nil {
			if m.activeDungeon.Definition.IsGuidanceOfWisdom() {
				rows, derr = m.drops.GuidancePillarBurst(m.activeDungeon)
			} else {
				rows, derr = m.drops.HellPillarBreak(m.activeDungeon, uint32(entity))
			}
		}
		if snap.Dungeon != nil {
			snap.Dungeon.mu.Unlock()
		}
		if derr != nil || len(rows) == 0 {
			continue
		}
		if body, eerr := protocol.MonsterDeathDrops(entity, rows); eerr == nil {
			w.hub.pushPackets(m, []outboundPacket{{Name: "monster_death_confirmed", Kind: 0, ID: 38, Payload: body}})
		}
	}
}

func (w *worldSession) partyBroadcastBossComplete() {
	if w == nil || w.hub == nil {
		return
	}
	snap, ok := w.hub.PartySnapshotOf(w)
	if !ok || len(snap.realSessions()) <= 1 {
		return
	}
	for _, m := range snap.realSessions() {
		if m == w || m.completionSent || m.activeDungeon == nil || !m.activeDungeon.Completed() {
			continue
		}
		if pkts, err := m.completeDungeon(); err == nil && len(pkts) > 0 {
			m.completionSent = true
			w.hub.pushPackets(m, pkts)
		}
	}
}

func (w *worldSession) partySharedCardSnapshot(localFree, localPaid int, neoExtra bool, paidRewards []protocol.CardReward) ([]byte, error) {
	snap, ok := w.partySnapshot()
	if !ok || len(snap.realSessions()) <= 1 || snap.Dungeon == nil {
		var aiPaid []protocol.CardReward
		if w.hasAIParty() {
			aiPaid = w.aiPaidCardRewards()
		}
		localSlot := w.partySlotOf(w.role.WireID)
		if localSlot < 0 || localSlot >= 4 {
			localSlot = 0
		}
		return protocol.CardSelectedPartyFullForSlot(localSlot, localFree, localPaid, w.partyMemberCount(), neoExtra, paidRewards, aiPaid)
	}
	run := snap.Dungeon
	run.mu.Lock()
	var freeOwners [8]byte
	var paidOwners [8]byte
	var neoExtras [8]bool
	var allPaid [8][]protocol.CardReward
	for i := 0; i < 8; i++ {
		freeOwners[i] = 255
		paidOwners[i] = 255
	}
	// Place each real human player's recorded pick without clobbering collisions.
	takenFree := [4]bool{}
	takenPaid := [4]bool{}
	unpickedFreeHumans := 0
	unpickedPaidHumans := 0
	for slot, m := range snap.Members {
		if slot >= 4 {
			break
		}
		if !m.IsAI {
			fc := run.FreeChoices[slot]
			placedFree := false
			if fc <= 3 {
				if !takenFree[fc] {
					freeOwners[fc] = byte(slot)
					takenFree[fc] = true
					placedFree = true
				} else {
					for c := 0; c < 4; c++ {
						if !takenFree[c] {
							freeOwners[c] = byte(slot)
							takenFree[c] = true
							placedFree = true
							break
						}
					}
				}
			}
			if !placedFree {
				unpickedFreeHumans++
			}
			pc := run.PaidChoices[slot]
			if pc <= 3 {
				target := int(pc)
				if takenPaid[target] {
					target = -1
					for c := 0; c < 4; c++ {
						if !takenPaid[c] {
							target = c
							break
						}
					}
				}
				if target >= 0 {
					paidOwners[target] = byte(slot)
					allPaid[target] = run.PaidRewards[slot]
					takenPaid[target] = true
				} else {
					unpickedPaidHumans++
				}
			} else {
				unpickedPaidHumans++
			}
			if run.NeoExtra[slot] && placedFree {
				neoExtras[slot] = true
			}
		}
	}
	// Reserve the lowest open cards for unpicked human players, then immediately
	// auto-assign AI slots to remaining cards without waiting for any human to flip.
	reservedFree := [4]bool{}
	reservedPaid := [4]bool{}
	remH := unpickedFreeHumans
	for card := 0; card < 4 && remH > 0; card++ {
		if !takenFree[card] {
			reservedFree[card] = true
			remH--
		}
	}
	aiPaid := w.aiPaidCardRewards()
	remHP := unpickedPaidHumans
	for card := 0; card < 4 && remHP > 0; card++ {
		if !takenPaid[card] {
			reservedPaid[card] = true
			remHP--
		}
	}
	for slot, m := range snap.Members {
		if slot >= 4 || !m.IsAI {
			continue
		}
		for card := 0; card < 4; card++ {
			if !takenFree[card] && !reservedFree[card] {
				freeOwners[card] = byte(slot)
				takenFree[card] = true
				break
			}
		}
		if len(aiPaid) > 0 {
			for card := 0; card < 4; card++ {
				if !takenPaid[card] && !reservedPaid[card] {
					paidOwners[card] = byte(slot)
					allPaid[card] = aiPaid
					takenPaid[card] = true
					break
				}
			}
		}
	}
	run.mu.Unlock()
	return protocol.CardSelectedPartyMulti(freeOwners, paidOwners, neoExtras, allPaid)
}

func (w *worldSession) partyRecordCardPick(side, index byte, paidRewards []protocol.CardReward, neoExtra bool) {
	if w == nil || w.hub == nil || index > 3 {
		return
	}
	snap, ok := w.hub.PartySnapshotOf(w)
	if !ok || snap.Dungeon == nil {
		return
	}
	slot := snap.slotOf(w.role.WireID)
	if slot < 0 || slot >= 4 {
		return
	}
	run := snap.Dungeon
	run.mu.Lock()
	if side == 0 {
		run.FreeChoices[slot] = index
		run.NeoExtra[slot] = neoExtra
	} else if side == 1 {
		run.PaidChoices[slot] = index
		if len(paidRewards) > 0 {
			cp := make([]protocol.CardReward, len(paidRewards))
			copy(cp, paidRewards)
			run.PaidRewards[slot] = cp
		}
	}
	run.mu.Unlock()
}

func (w *worldSession) partyBroadcastCardSnapshot() {
	if w == nil || w.hub == nil {
		return
	}
	snap, ok := w.hub.PartySnapshotOf(w)
	if !ok || len(snap.realSessions()) <= 1 || snap.Dungeon == nil {
		return
	}
	body, err := w.partySharedCardSnapshot(-1, -1, false, nil)
	if err != nil {
		return
	}
	pkt := []outboundPacket{{Name: "card_selection_peer_sync", Kind: 1, ID: 71, Payload: body}}
	for _, m := range snap.realSessions() {
		if m == w || !m.cardLayoutSent {
			continue
		}
		w.hub.pushPackets(m, pkt)
	}
}

func (w *worldSession) partySettlementExitSync(r protocol.SettlementExit, pending *dungeon.Session, leaderPlan []outboundPacket) {
	if w == nil || w.hub == nil {
		return
	}
	snap, ok := w.hub.PartySnapshotOf(w)
	if !ok {
		return
	}
	realPeers := snap.realSessions()
	if r.State == 2 {
		if len(realPeers) <= 1 {
			return
		}
		focusPkt := []outboundPacket{{Name: "settlement_focus_sync", Kind: 1, ID: 72, Payload: protocol.SettlementExitSuccess(r)}}
		for _, m := range realPeers {
			if m == w {
				continue
			}
			w.hub.pushPackets(m, focusPkt)
		}
		return
	}
	if len(realPeers) <= 1 {
		// Single human + AI party still needs shared run state reset on retry/exit.
		switch r.Option {
		case 0:
			if pending != nil {
				w.partyStartDungeonRun(pending, leaderPlan)
			}
		case 1, 2, 3:
			w.partyClearDungeonRun()
		}
		return
	}
	exitAck := outboundPacket{Name: "settlement_exit_ack", Kind: 1, ID: 72, Payload: protocol.SettlementExitSuccess(r)}
	switch r.Option {
	case 0:
		if pending == nil {
			return
		}
		// Auto-grant unclaimed free cards to peer humans and send ACK 72 before transitioning.
		for _, m := range realPeers {
			if m == w {
				continue
			}
			var pkts []outboundPacket
			if m.cardsReady() == nil && m.cardReceipt == nil {
				if cpkts, err := m.grantFreeCard(0); err == nil {
					pkts = append(pkts, cpkts...)
				}
			}
			pkts = append(pkts, exitAck)
			w.hub.pushPackets(m, pkts)
		}
		w.partyStartDungeonRun(pending, leaderPlan)
	case 1:
		w.partyClearDungeonRun()
		for _, m := range realPeers {
			if m == w {
				continue
			}
			var pkts []outboundPacket
			if m.cardsReady() == nil && m.cardReceipt == nil {
				if cpkts, err := m.grantFreeCard(0); err == nil {
					pkts = append(pkts, cpkts...)
				}
			}
			pkts = append(pkts, exitAck)
			m.stopWisdomNativeArcadeTap()
			m.activeDungeon = nil
			m.activeDungeonCatalog = nil
			m.drops = nil
			m.deathSent = nil
			m.completionSent = false
			m.resultSent = false
			m.tournamentReward = nil
			m.resetCards()
			w.hub.pushPackets(m, pkts)
		}
		w.partyEnterDungeonSelect(make([]byte, 8), leaderPlan)
	case 2, 3:
		w.partyClearDungeonRun()
		for _, m := range realPeers {
			if m == w {
				continue
			}
			var pkts []outboundPacket
			if m.cardsReady() == nil && m.cardReceipt == nil {
				if cpkts, err := m.grantFreeCard(0); err == nil {
					pkts = append(pkts, cpkts...)
				}
			}
			pkts = append(pkts, exitAck)
			leavePkts, err := m.leaveDungeon()
			if err != nil {
				w.hub.pushPackets(m, pkts)
				continue
			}
			if len(leavePkts) > 0 && leavePkts[0].Kind == 1 && leavePkts[0].ID == 42 {
				leavePkts = leavePkts[1:]
			}
			pkts = append(pkts, leavePkts...)
			m.stopWisdomNativeArcadeTap()
			m.activeDungeon = nil
			m.activeDungeonCatalog = nil
			m.drops = nil
			m.deathSent = nil
			m.completionSent = false
			m.resultSent = false
			m.tournamentReward = nil
			m.resetCards()
			m.selectingDungeon = false
			w.hub.pushPackets(m, pkts)
			m.delayTownAIArrival(4 * time.Second)
			m.setTownAIView(true, m.state.Position.Town, m.state.Position.Area)
			w.hub.BroadcastAreaEnter(m)
		}
	}
}

// Helper to suppress unused import warning if loot is referenced only in types.
var _ = (*loot.CardPlan)(nil)
