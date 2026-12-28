package main

import (
	"context"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/game/wire"
	"dfolan/internal/inventory"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

// Only the connection owner modifies worldSession or writes inventory packets.
// The inbox worker only invalidates snapshots; one wakeup covers any number of commits.
type gmSessions struct {
	mu            sync.Mutex
	version       uint64
	lastBroadcast uint64
	lastChange    map[int64]uint64
	members       map[chan struct{}]int64
}

func (s *gmSessions) beforeSelect() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.version
}
func gmWake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
func (s *gmSessions) bind(ch chan struct{}, id int64, since uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-ch:
	default:
	}
	if id == 0 {
		delete(s.members, ch)
		return
	}
	if s.members == nil {
		s.members = make(map[chan struct{}]int64)
	}
	s.members[ch] = id
	// A grant or account-wide op can commit after the entry snapshot but before entry finishes.
	if s.lastChange[id] > since || s.lastBroadcast > since {
		gmWake(ch)
	}
}
func (s *gmSessions) committed(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version++
	if id <= 0 {
		s.lastBroadcast = s.version
		for ch := range s.members {
			gmWake(ch)
		}
		return
	}
	if s.lastChange == nil {
		s.lastChange = make(map[int64]uint64)
	}
	s.lastChange[id] = s.version
	for ch, role := range s.members {
		if role == id {
			gmWake(ch)
		}
	}
}

type gmInput struct {
	frame wire.Frame
	err   error
}

func gmReadFrames(r io.Reader, stop <-chan struct{}) <-chan gmInput {
	out := make(chan gmInput)
	go func() {
		defer close(out)
		for {
			frame, err := wire.ReadClient(r)
			select {
			case out <- gmInput{frame, err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return out
}

func (w *worldSession) syncGrantedBag(account, id int64, send func(byte, uint16, []byte) error, event func(map[string]any)) error {
	if w == nil || w.loot == nil || w.role.ID != id || w.role.AccountID != account {
		return fmt.Errorf("no matching active role")
	}
	role, err := w.loot.Store.LiveCharacter(account, id)
	if err != nil {
		return err
	}
	if role.ConfigVersion != w.loot.Catalog.Source.Checksum {
		return fmt.Errorf("inventory source mismatch")
	}
	var acctMats map[uint32]uint32
	if w.loot.Store != nil {
		ctxM, cancelM := context.WithTimeout(context.Background(), 5*time.Second)
		migratedRole, mats, merr := inventory.MigrateBagCubes(ctxM, w.loot.Store, role)
		cancelM()
		if merr == nil {
			role = migratedRole
			acctMats = mats
		}
	}
	prevBag, _ := inventory.ReadBag(w.role.State)
	bag, err := inventory.ReadBag(role.State)
	if err != nil {
		return err
	}
	rows := bag.Rows()
	if len(acctMats) > 0 {
		rows = inventory.MergeAccountCubeSoulRows(rows, acctMats)
	}
	presentSpace0 := make(map[uint16]bool, len(rows))
	for _, r := range rows {
		presentSpace0[binary.LittleEndian.Uint16(r[:])] = true
	}
	for _, old := range prevBag.Items {
		if !presentSpace0[old.Slot] {
			rows = append(rows, protocol.EmptySlotItem(old.Slot))
			presentSpace0[old.Slot] = true
		}
	}
	for _, old := range prevBag.Equipment {
		if !presentSpace0[old.Slot] {
			rows = append(rows, protocol.EmptySlotItem(old.Slot))
			presentSpace0[old.Slot] = true
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
	})
	payload, err := protocol.US224InventoryUpdate(rows)
	if err != nil {
		return err
	}
	if err = send(0, 14, payload); err != nil {
		return err
	}
	if bag.ExpandedSlots != prevBag.ExpandedSlots && bag.ExpandedSlots > 0 {
		if err = send(0, 66, protocol.InventoryExpandNoti(bag.ExpandedSlots)); err != nil {
			return err
		}
		event(map[string]any{"kind": "gm_inventory_expanded_sent", "character_id": id, "expanded_slots": bag.ExpandedSlots})
	}
	if len(bag.Worn) != len(prevBag.Worn) {
		presentWorn := make(map[uint16]bool, len(bag.Worn))
		var wornRows [][protocol.CurrentItemRecordSize]byte
		for _, eq := range bag.Worn {
			presentWorn[eq.Slot] = true
			wornRows = append(wornRows, inventory.EquipmentRow(eq))
		}
		for _, old := range prevBag.Worn {
			if !presentWorn[old.Slot] {
				wornRows = append(wornRows, protocol.EmptySlotItem(old.Slot))
			}
		}
		if len(wornRows) > 0 {
			sort.Slice(wornRows, func(i, j int) bool {
				return binary.LittleEndian.Uint16(wornRows[i][:]) < binary.LittleEndian.Uint16(wornRows[j][:])
			})
			if wp, werr := protocol.US224WornUpdateWithEmblems(wornRows, bag.WornAvatarEmblemMap()); werr == nil {
				if err = send(0, 14, wp); err != nil {
					return err
				}
				event(map[string]any{"kind": "gm_worn_update_sent", "character_id": id, "rows": len(wornRows)})
			}
		}
	}
	if changed2A := space2ADeltaTemplates(prevBag, bag); len(changed2A) > 0 {
		if djUpd, djErr := danjiSpaceUpdatePayloadFor(bag, changed2A...); djErr == nil {
			if err = send(0, 14, djUpd); err != nil {
				return err
			}
			event(map[string]any{"kind": "gm_space2a_update_sent", "character_id": id})
		}
	}
	if len(bag.Avatars) > 0 || len(prevBag.Avatars) > 0 {
		avatarRows := bag.AvatarRows()
		// Clear any previously occupied avatar slots that were removed
		present := make(map[uint16]bool, len(bag.Avatars))
		for _, a := range bag.Avatars {
			present[a.Slot] = true
		}
		for _, old := range prevBag.Avatars {
			if !present[old.Slot] {
				avatarRows = append(avatarRows, protocol.EmptySlotItem(old.Slot))
			}
		}
		if len(avatarRows) > 0 {
			ap, aerr := protocol.US224AvatarUpdateWithEmblems(avatarRows, bag.AvatarEmblemMap())
			if aerr != nil {
				return aerr
			}
			if err = send(0, 14, ap); err != nil {
				return err
			}
			event(map[string]any{"kind": "gm_avatar_update_sent", "character_id": id, "rows": len(avatarRows)})
		}
	}
	if len(bag.Creatures) > 0 || len(prevBag.Creatures) > 0 || len(bag.CreatureArtifacts) > 0 || len(prevBag.CreatureArtifacts) > 0 || len(bag.CreatureItems) > 0 || len(prevBag.CreatureItems) > 0 {
		if entries := bag.CreatureInfoEntries(); len(entries) > 0 {
			if err = send(0, protocol.NotiCreatureInfo, protocol.CreatureInfoList(entries)); err != nil {
				return err
			}
		}
		crRows := bag.CreatureRows()
		present := make(map[uint16]bool, len(crRows))
		for _, r := range crRows {
			present[binary.LittleEndian.Uint16(r[:])] = true
		}
		for _, old := range prevBag.Creatures {
			if !present[old.Slot] {
				crRows = append(crRows, protocol.EmptySlotItem(old.Slot))
				present[old.Slot] = true
			}
		}
		for _, old := range prevBag.CreatureArtifacts {
			if !present[old.Slot] {
				crRows = append(crRows, protocol.EmptySlotItem(old.Slot))
				present[old.Slot] = true
			}
		}
		for _, old := range prevBag.CreatureItems {
			if !present[old.Slot] {
				crRows = append(crRows, protocol.EmptySlotItem(old.Slot))
				present[old.Slot] = true
			}
		}
		if len(crRows) > 0 {
			sort.Slice(crRows, func(i, j int) bool {
				return binary.LittleEndian.Uint16(crRows[i][:]) < binary.LittleEndian.Uint16(crRows[j][:])
			})
			cp, cerr := protocol.US224CreatureUpdate(crRows)
			if cerr != nil {
				return cerr
			}
			if err = send(0, 14, cp); err != nil {
				return err
			}
			event(map[string]any{"kind": "gm_creature_update_sent", "character_id": id, "rows": len(crRows)})
		}
	}
	if len(bag.Insignias) > 0 || len(prevBag.Insignias) > 0 || len(bag.Gems) > 0 || len(prevBag.Gems) > 0 {
		insRows := bag.InsigniaRows()
		present := make(map[uint16]bool, len(insRows))
		for _, r := range insRows {
			present[binary.LittleEndian.Uint16(r[:])] = true
		}
		for _, old := range prevBag.Insignias {
			if !present[old.Slot] {
				insRows = append(insRows, protocol.EmptySlotItem(old.Slot))
				present[old.Slot] = true
			}
		}
		for _, old := range prevBag.Gems {
			if !present[old.Slot] {
				insRows = append(insRows, protocol.EmptySlotItem(old.Slot))
				present[old.Slot] = true
			}
		}
		if len(insRows) > 0 {
			sort.Slice(insRows, func(i, j int) bool {
				return binary.LittleEndian.Uint16(insRows[i][:]) < binary.LittleEndian.Uint16(insRows[j][:])
			})
			ip, ierr := protocol.US224InsigniaUpdate(insRows)
			if ierr != nil {
				return ierr
			}
			if err = send(0, 14, ip); err != nil {
				return err
			}
			event(map[string]any{"kind": "gm_insignia_update_sent", "character_id": id, "rows": len(insRows)})
		}
	}
	if len(bag.Talismans) > 0 || len(prevBag.Talismans) > 0 || len(bag.Runes) > 0 || len(prevBag.Runes) > 0 {
		talRows := bag.TalismanRows()
		present := make(map[uint16]bool, len(bag.Talismans)+len(bag.Runes))
		for _, t := range bag.Talismans {
			present[t.Slot] = true
		}
		for _, r := range bag.Runes {
			present[r.Slot] = true
		}
		for _, old := range prevBag.Talismans {
			if !present[old.Slot] {
				talRows = append(talRows, protocol.EmptySlotItem(old.Slot))
			}
		}
		for _, old := range prevBag.Runes {
			if !present[old.Slot] {
				talRows = append(talRows, protocol.EmptySlotItem(old.Slot))
			}
		}
		if len(talRows) > 0 {
			tp, terr := protocol.US224TalismanUpdate(talRows)
			if terr != nil {
				return terr
			}
			if err = send(0, 14, tp); err != nil {
				return err
			}
			event(map[string]any{"kind": "gm_talisman_update_sent", "character_id": id, "rows": len(talRows)})
		}
	}
	var prevState, nextState character.State
	_ = json.Unmarshal(w.role.State, &prevState)
	_ = json.Unmarshal(role.State, &nextState)
	role.WireID = w.role.WireID
	w.role = role
	if nextState.Level > 0 {
		w.level = nextState.Level
	}
	event(map[string]any{"kind": "gm_inventory_update_sent", "character_id": id, "rows": len(rows)})
	if w.progression != nil && (nextState.Level != prevState.Level || nextState.Experience != prevState.Experience || nextState.SkillPoints != prevState.SkillPoints || nextState.TechniquePoints != prevState.TechniquePoints) {
		if expPayload, err := character.ExperiencePayload(role); err == nil {
			if err = send(0, 37, expPayload); err != nil {
				return err
			}
			event(map[string]any{"kind": "gm_experience_update_sent", "character_id": id, "level": nextState.Level})
		}
	}
	if nextState.Level > prevState.Level {
		for _, pkt := range w.onInteractiveEventLevelUp(time.Now()) {
			if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
				return err
			}
			event(map[string]any{"kind": pkt.Name, "character_id": id, "id": pkt.ID})
		}
		if w.characters != nil && w.characters.Store != nil {
			if prevDigest, perr := storyDigestLevelOnEntry(w.characters.Store, account, id, int(prevState.Level)); perr == nil {
				if nextDigest, nerr := storyDigestLevelOnEntry(w.characters.Store, account, id, int(nextState.Level)); nerr == nil && string(nextDigest) != string(prevDigest) {
					if err = send(0, protocol.NotiStoryDigestLevel, nextDigest); err != nil {
						return err
					}
					event(map[string]any{"kind": "story_digest_level_synced", "character_id": id, "level": binary.LittleEndian.Uint32(nextDigest)})
				}
			}
		}
	} else if nextState.Level != prevState.Level || nextState.Advancement != prevState.Advancement || nextState.Awakening != prevState.Awakening || nextState.SlotExpansionMask != prevState.SlotExpansionMask {
		for _, pkt := range w.levelUpStatusPackets() {
			if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
				return err
			}
			event(map[string]any{"kind": pkt.Name, "character_id": id, "id": pkt.ID})
		}
	}
	if nextState.Level != prevState.Level && w.characters != nil && role.WireID != 0 && role.WireID != 0xffff {
		fame := w.characters.Equipment.AdventurerFame(role.State)
		if fameBody, ferr := protocol.AdventurerFameUpdate(role.WireID, fame); ferr == nil {
			if err = send(0, protocol.AdventurerFameNotiID, fameBody); err != nil {
				return err
			}
			event(map[string]any{"kind": "gm_fame_update_sent", "character_id": id, "fame": fame})
		}
	}
	if w.characters != nil && (nextState.Level != prevState.Level || nextState.Advancement != prevState.Advancement || nextState.Awakening != prevState.Awakening || nextState.SkillPoints != prevState.SkillPoints || nextState.TechniquePoints != prevState.TechniquePoints) {
		if skillPayload, err := w.characters.EntrySkills(role); err == nil {
			if err = send(0, 19, skillPayload); err != nil {
				return err
			}
			event(map[string]any{"kind": "gm_skills_update_sent", "character_id": id, "advancement": nextState.Advancement, "awakening": nextState.Awakening})
			if pkt, ok := darkKnightComboPacket(w.characters, role); ok {
				if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
					return err
				}
				event(map[string]any{"kind": pkt.Name, "character_id": id, "id": pkt.ID})
			}
		}
		if (nextState.Advancement != prevState.Advancement || nextState.Awakening != prevState.Awakening) && w.activeDungeon == nil && !w.selectingDungeon && role.WireID != 0 && role.WireID != 0xffff && role.Name != "" {
			if appearanceBody, aerr := w.characters.EntryBasicProbe(role, w.channelCtx); aerr == nil {
				if err = send(0, 2, appearanceBody); err != nil {
					return err
				}
				event(map[string]any{"kind": "town_appearance_updated", "character_id": id, "advancement": nextState.Advancement, "awakening": nextState.Awakening})
			}
		}
	}
	if w.quests != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := w.quests.RefreshLedger(ctx, role); err != nil {
			event(map[string]any{"kind": "gm_quest_refresh_error", "character_id": id, "error": err.Error()})
			return nil
		}
		if active, err := w.quests.Active(ctx, role); err == nil {
			if p, err := w.mergedQuestTriggers(active); err == nil {
				if err = send(0, 291, p); err != nil {
					return err
				}
			}
		}
		if done, err := w.quests.Completed(ctx, role); err == nil {
			idx := w.quests.Index()
			doneSet := make(map[uint16]bool, len(done))
			for _, qid := range done {
				doneSet[uint16(qid)] = true
			}
			if w.answeredQuests == nil {
				w.answeredQuests = map[uint16]bool{}
			}
			for qid := range w.answeredQuests {
				if !doneSet[qid] {
					delete(w.answeredQuests, qid)
				}
			}
			for qid := range doneSet {
				if en := idx.Entries[uint32(qid)]; en != nil && en.Repeatable != "" {
					delete(w.answeredQuests, qid)
				} else {
					w.answeredQuests[qid] = true
				}
			}
			if merged, mer := w.mergedCompletedQuestIDs(ctx, role, done); mer == nil {
				if p, err := protocol.CompletedQuests(merged); err == nil {
					if err = send(0, 342, p); err != nil {
						return err
					}
				}
			}
			if w.lastSyncedCompletedInit && len(done) > w.lastSyncedCompletedQuests {
				for _, pkt := range w.onInteractiveEventQuestFinish(time.Now()) {
					if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
						return err
					}
					event(map[string]any{"kind": pkt.Name, "character_id": id, "id": pkt.ID})
				}
			}
			w.lastSyncedCompletedQuests = len(done)
			w.lastSyncedCompletedInit = true
		}
		if nextState.Level != prevState.Level || nextState.Advancement != prevState.Advancement || nextState.Awakening != prevState.Awakening || nextState.SlotExpansionMask != prevState.SlotExpansionMask {
			for _, pkt := range w.adventureSyncOverviewAndAchievements(ctx, time.Now()) {
				if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
					return err
				}
				event(map[string]any{"kind": pkt.Name, "character_id": id, "id": pkt.ID})
			}
			for _, pkt := range w.checkTitleBookServerConditions(ctx) {
				if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
					return err
				}
				event(map[string]any{"kind": pkt.Name, "character_id": id, "id": pkt.ID})
			}
		}
		if w.level > 0 {
			if p, err := w.availableQuestPayload(ctx); err == nil {
				if err = send(0, 21, p); err != nil {
					return err
				}
			}
		}
	}
	// Sync account CERA (NOTI 53), Mileage (NOTI 413), active contracts (NOTI 66), and live fatigue (NOTI 36)
	// only when values changed so ordinary item grants keep minimal packet traffic while
	// launcher activity/contract/mileage changes take effect immediately without relogging.
	if w.loot != nil && w.loot.Store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cera, mileage, berr := w.loot.Store.AccountBalances(ctx, account)
		var daily uint32
		if berr == nil && mileage != w.lastSyncedMileage {
			daily = w.dailyMileage(ctx, time.Now())
		}
		cancel()
		if berr == nil {
			if cera != w.lastSyncedCera {
				if err = send(0, 53, fundsPayload(cera)); err != nil {
					return err
				}
				w.lastSyncedCera = cera
			}
			if mileage != w.lastSyncedMileage {
				if err = send(0, protocol.NotiMileageRestore, protocol.MileageRestore(clampU32(mileage), daily)); err != nil {
					return err
				}
				w.lastSyncedMileage = mileage
			}
		}
		if entries, perr := w.loot.Store.NeoPremiumSeconds(account); perr == nil {
			cur := make(map[byte]uint64, len(entries))
			for _, v := range entries {
				cur[v.Kind] = v.Seconds
			}
			var changedKinds []byte
			if !w.lastSyncedPremiumInit {
				for k := range cur {
					changedKinds = append(changedKinds, k)
				}
			} else {
				for k, sec := range cur {
					if prevSec, ok := w.lastSyncedPremium[k]; !ok || prevSec != sec {
						changedKinds = append(changedKinds, k)
					}
				}
				for k, prevSec := range w.lastSyncedPremium {
					if prevSec > 0 && cur[k] == 0 {
						changedKinds = append(changedKinds, k)
					}
				}
			}
			if len(changedKinds) > 0 {
				sort.Slice(changedKinds, func(i, j int) bool { return changedKinds[i] < changedKinds[j] })
				for _, k := range changedKinds {
					msg := binary.LittleEndian.AppendUint64([]byte{2, 0, k}, cur[k])
					if err = send(0, 66, msg); err != nil {
						return err
					}
				}
			}
			w.lastSyncedPremium = cur
			w.lastSyncedPremiumInit = true
		}
	}
	if w.fatigue != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		fp, ferr := w.fatigue.State(ctx, account, id, time.Now())
		cancel()
		if ferr == nil {
			cur := [3]uint16{fp.Used, fp.Limit, fp.UsedMax}
			if cur != w.lastSyncedFatigue {
				if fpBody, e := protocol.Fatigue(fp.Used, fp.Limit, fp.UsedMax); e == nil {
					if err = send(0, 36, fpBody); err != nil {
						return err
					}
					w.lastSyncedFatigue = cur
				}
			}
		}
	}
	// Hot-push active events (CMD 1959 server time + NOTI 108 calendar/HUD icons)
	// and settle newly enabled operational activity perks whenever events.json changes.
	if w.eventsPath != "" || w.wisdom != nil {
		now := time.Now()
		pol := w.eventPolicy()
		if evPayload, evErr := buildActiveEventsPayload(pol, now, w.halloweenCalendarActive(pol, now), w.spacetimeAdvertised(pol, now), w.wisdomAdvertised(now), w.pixelTrialAdvertised(now), w.lotusPreviewAdvertised(pol, now)); evErr == nil && string(evPayload) != w.lastSyncedEvents {
			if err = send(1, 1959, protocol.UserInfoTimeSyncUS100(uint32(now.Unix()))); err != nil {
				return err
			}
			if err = send(0, 108, evPayload); err != nil {
				return err
			}
			w.lastSyncedEvents = string(evPayload)
			event(map[string]any{"kind": "gm_active_events_synced", "character_id": id, "bytes": len(evPayload)})
			for _, pkt := range w.interactiveEventInitPackets(pol, now) {
				if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
					return err
				}
				event(map[string]any{"kind": pkt.Name, "character_id": id, "id": pkt.ID})
			}
			if w.spacetime != nil && !w.spacetime.client.start.IsZero() && w.quests != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				qpkts, qe := w.spacetimeQuestNotifications(ctx, now)
				cancel()
				if qe == nil {
					for _, pkt := range qpkts {
						if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
							return err
						}
					}
				}
			}
		}
		if pol.Extra.ExtendedEventsEnabled {
			st := w.loadEventUIState(now)
			sig := passSyncSignature(st.Ext)
			if w.lastSyncedPassSig != "" && sig != w.lastSyncedPassSig {
				for _, pkt := range []outboundPacket{
					ev516StatusPacket(st.Ext),
					ev516AuxPacket(st.Ext),
					ev802StatusPacket(st.Ext),
				} {
					if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
						return err
					}
					event(map[string]any{"kind": pkt.Name, "character_id": id, "id": pkt.ID})
				}
				event(map[string]any{"kind": "gm_battle_pass_synced", "character_id": id, "sig": sig})
				w.lastSyncedPassSig = sig
			} else if w.lastSyncedPassSig == "" {
				w.lastSyncedPassSig = sig
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		autoPkts := w.onActivityLogin(ctx)
		cancel()
		for _, pkt := range autoPkts {
			if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
				return err
			}
			event(map[string]any{"kind": pkt.Name, "character_id": id, "id": pkt.ID})
		}
		if err = w.tickInteractiveEvents(now, send, event); err != nil {
			return err
		}
	}
	if w.aiPolicyPath != "" {
		now := time.Now()
		aiPol := w.aiPolicy()
		aiSig := aiPol.Signature()
		if aiSig != w.lastSyncedAISig {
			if w.townAuctionAI != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				_, _ = w.townAuctionAI.Tick(ctx, now)
				cancel()
			}
			inTownView := w.activeDungeon == nil && !w.selectingDungeon && w.ai != nil && w.ai.viewActive && w.role.WireID != 0 && w.role.WireID != 0xffff
			if inTownView {
				if aiInfos, aerr := w.townAIUserInfoPackets(); aerr == nil {
					for _, pkt := range aiInfos {
						if err = send(pkt.Kind, pkt.ID, pkt.Payload); err != nil {
							return err
						}
					}
				}
				if areaBody, aerr := w.areaPayload(); aerr == nil {
					if err = send(0, 24, areaBody); err != nil {
						return err
					}
				}
			}
			w.lastSyncedAISig = aiSig
			event(map[string]any{"kind": "gm_ai_policy_synced", "character_id": id, "sig": aiSig})
		}
	}
	return nil
}
