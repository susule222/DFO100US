package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"encoding/binary"
	"fmt"
	"time"
)

func (w *worldSession) finishQuest(r protocol.QuestSubmitRequest) ([]outboundPacket, error) {
	if w == nil || w.quests == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("quest submit before character selection")
	}
	if w.answeredQuests[r.ID] {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if isSpacetimeQuest(r.ID) {
		if r.RewardSelection != 65535 || r.Option != 1 {
			return nil, fmt.Errorf("Spacetime quest has no selectable reward")
		}
		return w.handleSpacetimeQuest(ctx, r.ID, storage.SpacetimeQuestHandIn, time.Now())
	}
	result, e := w.quests.Finish(ctx, w.role, r)
	if e != nil {
		return nil, e
	}
	result.Role.WireID = w.role.WireID
	if _, e = w.quests.RefreshLedger(ctx, result.Role); e != nil {
		return nil, e
	}
	active, e := w.quests.Active(ctx, result.Role)
	if e != nil {
		return nil, e
	}
	done, e := w.quests.Completed(ctx, result.Role)
	if e != nil {
		return nil, e
	}
	triggers, e := w.mergedQuestTriggers(active)
	if e != nil {
		return nil, e
	}
	done, e = w.mergedCompletedQuestIDs(ctx, result.Role, done)
	if e != nil {
		return nil, e
	}
	completed, e := protocol.CompletedQuests(done)
	if e != nil {
		return nil, e
	}
	experience, e := character.ExperiencePayload(result.Role)
	if e != nil {
		return nil, e
	}
	var plan []outboundPacket
	// The native terminal ACK mutates a live quest object. After a reconnect,
	// restore saved state without dereferencing that already-completed object.
	if result.Applied {
		ack, err := protocol.QuestFinishedNoItems(r.ID, result.Receipt.Experience)
		if err != nil {
			return nil, err
		}
		plan = append(plan, outboundPacket{"quest_finished", 1, 34, ack})
	}
	// Resend the ordinary bag whenever the reward changed it - items OR gold.
	// The gold balance rides the bag as the slot-0/template-0 row (Bag.Rows),
	// so a quest that pays only gold (its [job] item tuples do not match this
	// character) must still refresh it; otherwise the wallet never ticks up in
	// town even though the balance is committed. Live capture 20260911T215854
	// shows quest 3149 crediting 4300 gold with no items and no NOTI13, so the
	// on-screen number stayed put until the next relog.
	if len(result.Receipt.Items) > 0 || result.Receipt.Gold > 0 || result.Receipt.Consumed {
		prevBag, _ := inventory.ReadBag(w.role.State)
		bag, e := inventory.ReadBag(result.Role.State)
		if e != nil {
			return nil, e
		}
		var store *storage.Store
		if w.characters != nil {
			store = w.characters.Store
		} else if w.quests != nil {
			store = w.quests.Store
		}
		body, e := space0RestorePayload(store, result.Role.AccountID, bag)
		if e != nil {
			return nil, e
		}
		plan = append(plan, outboundPacket{"quest_inventory_committed", 0, 13, body})
		var touched2A []uint32
		var syncAvatars, syncCreatures, syncInsignias, syncTalismans bool
		for _, it := range result.Receipt.Items {
			tpl := it.Template
			if isAccountEventSpace2AItem(tpl) {
				touched2A = append(touched2A, tpl)
			}
			if inventory.IsAvatarTemplate(tpl) {
				syncAvatars = true
			}
			if inventory.IsCreatureTemplate(tpl) || inventory.IsCreatureArtifactTemplate(tpl) || inventory.IsCreatureStackableTemplate(tpl) {
				syncCreatures = true
			}
			if inventory.IsInsigniaTemplate(tpl) || inventory.IsFlagGemTemplate(tpl) {
				syncInsignias = true
			}
			if inventory.IsTalismanTemplate(tpl) || inventory.IsRuneTemplate(tpl) {
				syncTalismans = true
			}
		}
		changed2A := space2ADeltaTemplates(prevBag, bag)
		if len(touched2A) > 0 || len(changed2A) > 0 {
			if djUpd, djErr := danjiSpaceUpdatePayloadFor(bag, append(changed2A, touched2A...)...); djErr == nil {
				plan = append(plan, outboundPacket{"quest_space2a_updated", 0, 14, djUpd})
			}
		}
		if syncAvatars {
			if avInv, aerr := protocol.US224AvatarRestoreWithEmblems(bag.AvatarCapacity(), bag.AvatarRows(), bag.AvatarEmblemMap()); aerr == nil {
				plan = append(plan, outboundPacket{"quest_avatars_committed", 0, 13, avInv})
			}
		}
		if syncCreatures {
			if entries := bag.CreatureInfoEntries(); len(entries) > 0 {
				plan = append(plan, outboundPacket{"quest_creature_info_committed", 0, protocol.NotiCreatureInfo, protocol.CreatureInfoList(entries)})
			}
			if crInv, cerr := protocol.US224CreatureRestore(bag.CreatureRows()); cerr == nil {
				plan = append(plan, outboundPacket{"quest_creatures_committed", 0, 13, crInv})
			}
		}
		if syncInsignias {
			if insInv, ierr := protocol.US224InsigniaRestore(bag.InsigniaRows()); ierr == nil {
				plan = append(plan, outboundPacket{"quest_insignias_committed", 0, 13, insInv})
			}
		}
		if syncTalismans {
			if talInv, terr := protocol.US224TalismanRestore(bag.TalismanRows()); terr == nil {
				plan = append(plan, outboundPacket{"quest_talismans_committed", 0, 13, talInv})
			}
		}
	}
	previousLevel := w.level
	plan = append(plan, outboundPacket{"quest_experience", 0, 37, experience}, outboundPacket{"quest_triggers_updated", 0, 291, triggers}, outboundPacket{"completed_quests_updated", 0, 342, completed})
	if w.characters != nil {
		if result.Receipt.Awakening > 0 || result.Receipt.SPDiscountUnlocked || result.Receipt.TP > 0 || experience[0] > previousLevel {
			if skillsBody, serr := w.characters.EntrySkills(result.Role); serr == nil {
				plan = append(plan, outboundPacket{"quest_awakening_skills_updated", 0, 19, skillsBody})
				plan = appendDarkKnightCombos(plan, w.characters, result.Role)
			}
		}
		if result.Receipt.Awakening > 0 || result.Receipt.ExpertJob > 0 {
			if w.activeDungeon == nil && !w.selectingDungeon && result.Role.WireID != 0 && result.Role.WireID != 0xffff && result.Role.Name != "" {
				w.pendingAppearanceSync = false
				if appearanceBody, aerr := w.characters.EntryBasicProbe(result.Role, w.channelCtx); aerr == nil {
					plan = append(plan, outboundPacket{"quest_awakening_appearance_updated", 0, 2, appearanceBody})
				}
			} else {
				w.pendingAppearanceSync = true
			}
		}
		if result.Receipt.ExpertJob > 0 {
			if noti := w.expertJobPromotionNoti(result.Role, result.Receipt.ExpertJob); len(noti) > 0 {
				plan = append(plan, outboundPacket{"quest_expert_job_info_updated", 0, protocol.NotiExpertJobInfo, noti})
			}
		}
	}
	w.role, w.level = result.Role, experience[0]
	if w.level > previousLevel {
		plan = append(plan, w.onInteractiveEventLevelUp(time.Now())...)
		plan = append(plan, w.adventureSyncOverviewAndAchievements(ctx, time.Now())...)
	} else if result.Receipt.Awakening > 0 || result.Receipt.SlotExpansionMask != 0 {
		plan = append(plan, w.adventureSyncOverviewAndAchievements(ctx, time.Now())...)
		plan = append(plan, w.levelUpStatusPackets()...)
	}
	plan = append(plan, w.onInteractiveEventQuestFinish(time.Now())...)
	if len(result.Receipt.DNLConsumed) > 0 || len(result.Receipt.DNLAwards) > 0 {
		dnlSt := w.loadDNLState()
		dnlCat := w.dnlCatalog()
		var sealChanged bool
		var touched []uint32
		for _, item := range result.Receipt.DNLConsumed {
			if item.Template == protocol.DNLSealTemplate || (dnlCat != nil && dnlCat.IsSeal(item.Template)) {
				sealChanged = true
			} else {
				touched = append(touched, item.Template)
			}
		}
		for _, item := range result.Receipt.DNLAwards {
			if item.Template == protocol.DNLSealTemplate || (dnlCat != nil && dnlCat.IsSeal(item.Template)) {
				sealChanged = true
			} else {
				touched = append(touched, item.Template)
			}
		}
		if sealChanged {
			plan = append(plan, dnlSt.sealNoti())
		}
		if len(touched) > 0 {
			plan = append(plan, dnlSt.space0SyncNoti(touched...))
		}
	}
	plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
	available, e := w.availableQuestPayload(ctx)
	if e != nil {
		return nil, e
	}
	plan = append(plan, outboundPacket{"available_quests_updated", 0, 21, available})
	return plan, nil
}

func validQuestCheckFields(fields []byte) bool {
	if len(fields) < 2 {
		return false
	}
	allZero := func(b []byte) bool {
		for _, v := range b {
			if v != 0 {
				return false
			}
		}
		return true
	}
	switch fields[0] {
	case 0:
		return allZero(fields[1:])
	case 0x10, 0x20, 0x40:
		return fields[1] <= 1 && allZero(fields[2:])
	default:
		return false
	}
}

func (w *worldSession) availableQuestPayload(ctx context.Context) ([]byte, error) {
	ids, e := w.quests.Available(ctx, w.role)
	if e != nil {
		return nil, e
	}
	if w.spacetime != nil {
		if _, offer, err := w.readSpacetimeQuestParts(ctx, w.role, time.Now()); err == nil {
			ids = append(ids, offer...)
		}
	}
	return protocol.AvailableQuests(w.level, ids)
}

func questDefHasDungeon(d catalog.QuestDefinition, dungeonID uint32) bool {
	if dungeonID == 0 {
		return false
	}
	inSection := false
	pairIdx := 0
	for _, tok := range d.Script.Cells {
		if tok.Type == 3 {
			if inSection {
				break
			}
			if tok.Text == "[dungeon info]" {
				inSection = true
				pairIdx = 0
			}
			continue
		}
		if inSection && tok.Type == 0 {
			if pairIdx%2 == 0 && tok.Value > 0 && uint32(tok.Value) == dungeonID {
				return true
			}
			pairIdx++
		}
	}
	return false
}

func (w *worldSession) questAllowsActiveDungeon(questID uint16) bool {
	if w == nil || w.activeDungeon == nil || w.quests == nil {
		return false
	}
	d, ok := w.quests.Catalog.Quests[uint32(questID)]
	if !ok {
		return false
	}
	dgnID := w.activeDungeon.Definition.ID
	if questDefHasDungeon(d, dgnID) {
		return true
	}
	inMain := false
	for _, tok := range d.Script.Cells {
		if tok.Type == 3 {
			inMain = tok.Text == "[main quest]"
			continue
		}
		if inMain && tok.Type == 0 && tok.Value > 0 {
			if parent, ok := w.quests.Catalog.Quests[uint32(tok.Value)]; ok && questDefHasDungeon(parent, dgnID) {
				return true
			}
			break
		}
	}
	return false
}

func (w *worldSession) questInteraction(p []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 || w.quests == nil {
		return nil, fmt.Errorf("NPC interaction requires an owned town character")
	}
	// US100 SendQuestCheck (DFO_unpacked.exe 0x1433ec010 @ 0x1433ec076..0x1433ec0ad)
	// sends either 8 or 16 bytes:
	//   - p[4:] == 0 when r8b == 0xff (no sub-slot flag)
	//   - p[4] in {0x10, 0x20, 0x40}, p[5] in {0, 1}, p[6:] == 0 for sub-slot checks
	//     such as [seek n meet npc] (live Q3610 capture: 21001a0e10000000).
	if (len(p) != 8 && len(p) != 16) || binary.LittleEndian.Uint16(p) != 33 {
		return nil, fmt.Errorf("unsupported quest check request")
	}
	if !validQuestCheckFields(p[4:]) {
		return nil, fmt.Errorf("unsupported quest check fields")
	}
	id := binary.LittleEndian.Uint16(p[2:])
	if isSpacetimeQuest(id) {
		if id == catalog.SpacetimeFinalQuestID {
			return nil, nil // CMD33 is a display probe, not a dungeon clear.
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return w.handleSpacetimeQuest(ctx, id, storage.SpacetimeQuestMeet, time.Now())
	}
	en := w.quests.Index().Entries[uint32(id)]
	if en == nil || !en.Implemented {
		return nil, nil
	}
	npcPresentInArea := func(npc uint32) bool {
		if w.service.HasNPC(w.state.Position, npc) {
			return true
		}
		// Phase-only NPCs (spawned on alternate [phase] maps absent from the
		// base-phase world catalog, e.g. Lv.82+ and Lv.95-100 scenario NPCs)
		// cannot appear in base [NPC] lists; allow them in any valid town area.
		return !w.service.CatalogHasNPC(npc) && w.service.HasArea(w.state.Position)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	switch en.Model {
	case "single-meet-npc-remaining-v1":
		if w.activeDungeon != nil {
			if !w.questAllowsActiveDungeon(id) {
				return nil, fmt.Errorf("NPC interaction requires an owned town character")
			}
		} else if !npcPresentInArea(en.NPC) {
			return nil, fmt.Errorf("quest NPC is absent from current source area")
		}
		if e := w.quests.MeetNPC(ctx, w.role, id, en.NPC); e != nil {
			return nil, e
		}
	case "single-reach-range-remaining-v1":
		if w.activeDungeon != nil {
			if !w.questAllowsActiveDungeon(id) {
				return nil, fmt.Errorf("NPC interaction requires an owned town character")
			}
		} else if en.Range.NPC != 0 {
			if !npcPresentInArea(en.Range.NPC) {
				return nil, fmt.Errorf("quest range NPC is absent from current source area")
			}
		} else if w.state.Position.Town != en.Range.Town || w.state.Position.Area != en.Range.Area {
			return nil, fmt.Errorf("character is not in target quest area %d/%d", en.Range.Town, en.Range.Area)
		}
		if e := w.quests.SettleReachRange(ctx, w.role, id); e != nil {
			return nil, e
		}
	case "seek-items-and-meet-npc-remaining-v1":
		// Client fn 0x1431aad37 sends sub-slot flag 0x10/0x20/0x40 (live Q3269 capture
		// 2100c50c10000000 at Town 41/1; live Q3688 capture 2100680e10000000 in Dungeon 72/517)
		// as soon as required quest items are held; SettleSeekAndMeetNPC still verifies bag items.
		if w.activeDungeon != nil {
			if p[4] == 0 && !w.questAllowsActiveDungeon(id) {
				return nil, fmt.Errorf("NPC interaction requires an owned town character")
			}
		} else if p[4] == 0 && !npcPresentInArea(en.NPC) {
			return nil, fmt.Errorf("quest NPC is absent from current source area")
		}
		if e := w.quests.SettleSeekAndMeetNPC(ctx, w.role, id); e != nil {
			return nil, e
		}
	case quest.CollectItems:
		// The journal sends this check when its local counter has enough
		// items, including old saves whose material grant never refreshed 291.
		ready, err := w.quests.SettleCollection(ctx, w.role, id)
		if err != nil || !ready {
			return nil, err
		}
	case quest.ClearNamedQuest:
		if _, err := w.quests.RefreshLedger(ctx, w.role); err != nil {
			return nil, err
		}
	case quest.SingleClearMap:
		if w.activeDungeon == nil || w.dungeons == nil || w.nativeLegacyDungeonRun() {
			return nil, nil
		}
		_, changed, err := w.quests.SettleClearedRoomMaps(ctx, w.role, w.activeDungeon, w.dungeons.Source.Checksum)
		if err != nil {
			return nil, err
		}
		if !changed {
			active, aerr := w.quests.Active(ctx, w.role)
			if aerr != nil {
				return nil, aerr
			}
			ready := false
			for _, q := range active {
				if q.ID == id && q.Progress == 0 {
					ready = true
					break
				}
			}
			if !ready {
				return nil, nil
			}
		}
	case "look-cinematic-client-gated-v1", "question-client-gated-v1", "use-item-client-gated-v1", "play-only-client-gated-v1", "client-gated-v1":
		// Already ready at Progress=0 (including in-dungeon [look cinematic]
		// scenario quests); fall through to emit NOTI 291 confirmation.
	default:
		// Dungeon-tracked quests (such as [clear map] on boss/cutscene clear)
		// also emit CMD 33 as a client sync probe; ignore quietly without error.
		return nil, nil
	}
	if en.Model != quest.ClearNamedQuest {
		if _, err := w.quests.RefreshLedger(ctx, w.role); err != nil {
			return nil, err
		}
	}
	active, e := w.quests.Active(ctx, w.role)
	if e != nil {
		return nil, e
	}
	name := "quest_npc_objective"
	if en.Model == quest.CollectItems {
		name = "quest_collection_objective"
	} else if en.Model == quest.SingleClearMap {
		name = "quest_room_clear_objective"
	}
	return w.questTriggerPackets(name, active)
}

// Inventory producers call this only after they commit the real item grant.
// Return no packet when no accepted objective transitioned to ready.
func (w *worldSession) refreshInventoryQuestTriggers(ctx context.Context) ([]byte, error) {
	if w.quests == nil {
		return nil, nil
	}
	changed, err := w.quests.RefreshLedger(ctx, w.role)
	if err != nil || len(changed) == 0 {
		return nil, err
	}
	active, err := w.quests.Active(ctx, w.role)
	if err != nil {
		return nil, err
	}
	return w.mergedQuestTriggers(active)
}

type questRefusalKey struct {
	Quest  uint16
	Town   uint32
	Area   uint32
	Reason string
}

func (w *worldSession) clearQuestsByButton(cmd uint16, targetQuestID uint16, includeEpisode bool) ([]uint16, []outboundPacket, error) {
	if w == nil || w.quests == nil || w.role.ID == 0 {
		return nil, nil, fmt.Errorf("quest clear button before character selection")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := w.quests.ClearEligibleQuestsWithState(ctx, w.role, targetQuestID, includeEpisode)
	if err != nil {
		return nil, nil, err
	}
	res.Role.WireID = w.role.WireID
	w.role = res.Role
	cleared := res.Cleared
	if len(cleared) > 0 {
		if w.answeredQuests == nil {
			w.answeredQuests = map[uint16]bool{}
		}
		idx := w.quests.Index()
		for _, qid := range cleared {
			if en := idx.Entries[uint32(qid)]; en != nil && en.Repeatable != "" {
				delete(w.answeredQuests, qid)
			} else {
				w.answeredQuests[qid] = true
			}
		}
	}
	active, err := w.quests.Active(ctx, w.role)
	if err != nil {
		return nil, nil, err
	}
	done, err := w.quests.Completed(ctx, w.role)
	if err != nil {
		return nil, nil, err
	}
	triggers, err := w.mergedQuestTriggers(active)
	if err != nil {
		return nil, nil, err
	}
	done, err = w.mergedCompletedQuestIDs(ctx, w.role, done)
	if err != nil {
		return nil, nil, err
	}
	completed, err := protocol.CompletedQuests(done)
	if err != nil {
		return nil, nil, err
	}
	available, err := w.availableQuestPayload(ctx)
	if err != nil {
		return nil, nil, err
	}
	var plan []outboundPacket
	if cmd == protocol.CmdEpisodeQuestClearButton {
		plan = append(plan, outboundPacket{"episode_quest_clear_ack", 1, protocol.CmdEpisodeQuestClearButton, protocol.EpisodeQuestClearAck()})
	}
	plan = append(plan,
		outboundPacket{"quest_triggers_updated", 0, 291, triggers},
		outboundPacket{"completed_quests_updated", 0, 342, completed},
	)
	if w.characters != nil && (res.Awakening > 0 || res.SPDiscountUnlocked || res.TP > 0 || res.SlotExpansionMask != 0) {
		if skillsBody, serr := w.characters.EntrySkills(w.role); serr == nil {
			plan = append(plan, outboundPacket{"quest_awakening_skills_updated", 0, 19, skillsBody})
			plan = appendDarkKnightCombos(plan, w.characters, w.role)
		}
		if res.Awakening > 0 {
			if w.activeDungeon == nil && !w.selectingDungeon && w.role.WireID != 0 && w.role.WireID != 0xffff && w.role.Name != "" {
				w.pendingAppearanceSync = false
				if appearanceBody, aerr := w.characters.EntryBasicProbe(w.role, w.channelCtx); aerr == nil {
					plan = append(plan, outboundPacket{"quest_awakening_appearance_updated", 0, 2, appearanceBody})
				}
			} else {
				w.pendingAppearanceSync = true
			}
		}
		plan = append(plan, w.levelUpStatusPackets()...)
	}
	plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
	if res.Awakening > 0 || res.SlotExpansionMask != 0 {
		plan = append(plan, w.adventureSyncOverviewAndAchievements(ctx, time.Now())...)
	}
	plan = append(plan, outboundPacket{"available_quests_updated", 0, 21, available})
	return cleared, plan, nil
}

func recordQuestInteractionRefusal(counts map[questRefusalKey]int, key questRefusalKey) (int, bool) {
	if counts == nil {
		return 1, true
	}
	counts[key]++
	total := counts[key]
	return total, total == 1 || total%50 == 0
}
