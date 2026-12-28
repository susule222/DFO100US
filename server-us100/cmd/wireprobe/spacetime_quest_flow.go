package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

type spacetimeClientWindow struct {
	start, end    time.Time
	rewardSprites bool
	candidateSHA  string
}

func loadSpacetimeClientWindow(path string) (spacetimeClientWindow, error) {
	// The shipped isolated builder generates a combined candidate, and the
	// existing validator checks the adjacent PVF's actual bytes against it.
	h, err := loadHalloweenClientCalendar(path)
	if err != nil {
		return spacetimeClientWindow{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return spacetimeClientWindow{}, err
	}
	defer f.Close()
	var c struct {
		CandidateSHA string   `json:"candidate_sha256"`
		Paths        []string `json:"paths_changed"`
		Proof        struct {
			Quests   []uint16 `json:"indexed_quests"`
			Traveler struct {
				NPC      uint32    `json:"npc"`
				TownArea [2]uint32 `json:"town_area"`
				XY       [2]uint16 `json:"candidate_xy"`
				Visible  uint16    `json:"visibility_event"`
			} `json:"traveler"`
			Period struct {
				ID    uint16 `json:"event_id"`
				Start string `json:"starts"`
				End   string `json:"ends"`
				Exact bool   `json:"unchanged_other_tokens"`
			} `json:"period"`
			Rewards *struct {
				Tickets []uint32 `json:"tickets"`
				Box     uint32   `json:"box"`
				Aura    uint32   `json:"aura"`
				Exact   bool     `json:"scripts_unchanged"`
				Images  []struct {
					IMG    string `json:"img"`
					Frames []int  `json:"frames"`
				} `json:"images"`
			} `json:"rewards"`
		} `json:"spacetime_dialogue"`
	}
	if err := json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&c); err != nil {
		return spacetimeClientWindow{}, err
	}
	n, p := c.Proof.Traveler, c.Proof.Period
	if !slices.Equal(c.Proof.Quests, []uint16{catalog.SpacetimeIntroQuestID, catalog.SpacetimeFinalQuestID}) ||
		n.NPC != catalog.SpacetimeTravelerNPC || n.TownArea != [2]uint32{39, 0} || n.XY != [2]uint16{2210, 246} ||
		n.Visible != protocol.EventIDSpacetime || p.ID != protocol.EventIDSpacetime || !p.Exact ||
		p.Start != h.start.Format(time.DateTime) || p.End != h.end.Format(time.DateTime) {
		return spacetimeClientWindow{}, fmt.Errorf("Spacetime proof does not match the native quest/NPC/window candidate")
	}
	for _, path := range []string{"list/quest.lst", "map/cataclysm/town/hendonmyre/new_hendon_main.map",
		"live/event/kor/2022/0113_spacetime/npc/100001529_event_npc_aos_dungeon_hendon.npc",
		"live/event/kor/2022/0113_spacetime/artifactofspacetime.evt"} {
		if !slices.Contains(c.Paths, path) {
			return spacetimeClientWindow{}, fmt.Errorf("Spacetime client proof missing %s", path)
		}
	}
	out := spacetimeClientWindow{start: h.start, end: h.end, candidateSHA: c.CandidateSHA}
	if r := c.Proof.Rewards; r != nil {
		const effect = "live/event/kor/2022/0113_spacetime/effect/"
		back := make([]int, 25)
		for i := range back {
			back[i] = i
		}
		wanted := map[string][]int{
			"item/stackable/consumption_event.img":     {372, 373},
			"item/iconmark.img":                        {34},
			"item/avatar/swordman/sm_aura.img":         {262},
			"interface2/aura/aura_icon.img":            {343},
			effect + "spacetime_cogwheel_bottom_n.img": back,
			effect + "spacetime_clock.img":             {5},
		}
		if !slices.Equal(r.Tickets, []uint32{catalog.SpacetimeTicketBound, catalog.SpacetimeTicketAccount}) ||
			r.Box != catalog.SpacetimeFinalReward || r.Aura != catalog.SpacetimeFinalAura || !r.Exact || len(r.Images) != len(wanted) ||
			!slices.Contains(c.Paths, "string/stackable.uv.str") {
			return spacetimeClientWindow{}, fmt.Errorf("incomplete Spacetime reward client proof")
		}
		for _, image := range r.Images {
			if frames, ok := wanted[image.IMG]; !ok || !slices.Equal(frames, image.Frames) {
				return spacetimeClientWindow{}, fmt.Errorf("missing, duplicate or changed Spacetime reward asset %s", image.IMG)
			}
			delete(wanted, image.IMG)
		}
		out.rewardSprites = true
	}
	return out, nil
}

func isSpacetimeQuest(id uint16) bool {
	return id == catalog.SpacetimeIntroQuestID || id == catalog.SpacetimeFinalQuestID
}

func (w *worldSession) spacetimeFinaleSeason(role storage.Character, pol events.Policy, now time.Time) (string, bool) {
	if w == nil || w.spacetime == nil || w.characters == nil || w.characters.Store == nil || w.fatigue == nil || w.loot == nil ||
		w.service == nil || role.ID <= 0 || w.account <= 0 || role.AccountID != w.account || role.ConfigVersion != w.spacetime.catalog.Source.Checksum ||
		w.service.Catalog.Source.Checksum != role.ConfigVersion || w.loot.Catalog.Source.Checksum != role.ConfigVersion || w.spacetime.prize.Box != catalog.SpacetimeFinalReward {
		return "", false
	}
	x := w.spacetime.client
	start, end, ok := pol.Spacetime.ActiveWindow(now)
	if !ok || x.start.IsZero() || !x.start.Equal(start) || !x.end.Equal(end) || w.spacetime.stageAt(start, now) == 0 {
		return "", false
	}
	return events.SummerSeasonKey(start), true
}

func (w *worldSession) spacetimeAdvertised(pol events.Policy, now time.Time) bool {
	_, ok := w.spacetimeFinaleSeason(w.role, pol, now)
	return ok
}

func (w *worldSession) inHendonTravelerArea() bool {
	if w.spacetimeTown() != nil {
		return false
	}
	p := w.state.Position
	// NPC 100001529 stands in Hendon Myre main square (Town 39, Area 0, new_hendon_main.map).
	// Match ordinary quest_flow.go HasNPC area-level validation so widescreen clicks and
	// 1-second CMD 35 position heartbeats never falsely refuse Traveler interaction.
	return p.Town == 39 && p.Area == 0
}

func (w *worldSession) nearSpacetimeTraveler() bool {
	if w.selectingDungeon {
		return false
	}
	return w.inHendonTravelerArea()
}

func (w *worldSession) spacetimeQuestState(ctx context.Context, role storage.Character, season string) (events.SpacetimeQuestState, error) {
	q, _, _, err := w.characters.Store.MutateSpacetimeQuest(ctx, w.account, role.ID, role.ConfigVersion, season, w.spacetime.rules,
		storage.SpacetimeQuestRequest{Op: storage.SpacetimeQuestRead}, nil)
	return q, err
}

func (w *worldSession) readSpacetimeQuestParts(ctx context.Context, role storage.Character, now time.Time) (events.SpacetimeQuestState, []uint32, error) {
	season, ok := w.spacetimeFinaleSeason(role, w.eventPolicy(), now)
	if !ok || characterLevelFromState(role.State) < 17 {
		return events.SpacetimeQuestState{}, nil, nil
	}
	q, err := w.spacetimeQuestState(ctx, role, season)
	if err != nil {
		return q, nil, err
	}
	p, err := w.characters.Store.ReadSpacetimeProgress(w.account, role.ID, season)
	if err != nil {
		return q, nil, err
	}
	var available []uint32
	stage := w.spacetime.stageAt(w.spacetime.client.start, now)
	for _, id := range []uint16{catalog.SpacetimeIntroQuestID, catalog.SpacetimeFinalQuestID} {
		if q.CanOffer(id, p, w.spacetime.rules, stage) {
			available = append(available, uint32(id))
		}
	}
	return q, available, nil
}

func appendSpacetimeActive(active []protocol.ActiveQuest, q events.SpacetimeQuestState) []protocol.ActiveQuest {
	for _, id := range []uint16{catalog.SpacetimeIntroQuestID, catalog.SpacetimeFinalQuestID} {
		phase := q.Phase(id)
		if phase != events.SpacetimeQuestActive && phase != events.SpacetimeQuestReady {
			continue
		}
		if slices.ContainsFunc(active, func(row protocol.ActiveQuest) bool { return row.ID == id }) {
			continue
		}
		progress := uint32(0)
		if phase == events.SpacetimeQuestActive {
			progress = 1
		}
		active = append(active, protocol.ActiveQuest{ID: id, Progress: progress})
	}
	return active
}

func (w *worldSession) mergedActiveQuests(active []protocol.ActiveQuest) ([]protocol.ActiveQuest, error) {
	if w != nil && w.spacetime != nil {
		now := time.Now()
		if season, enabled := w.spacetimeFinaleSeason(w.role, w.eventPolicy(), now); enabled && w.level >= 17 {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			q, err := w.spacetimeQuestState(ctx, w.role, season)
			if err != nil {
				return nil, err
			}
			active = appendSpacetimeActive(active, q)
		}
	}
	return active, nil
}

// NOTI291 replaces the entire client tracker. Any unrelated quest refresh
// must carry the active account-event row along, not erase it until relog.
func (w *worldSession) mergedQuestTriggers(active []protocol.ActiveQuest) ([]byte, error) {
	merged, err := w.mergedActiveQuests(active)
	if err != nil {
		return nil, err
	}
	return protocol.QuestTriggers(merged)
}

func (w *worldSession) mergedQuestTriggerUpdate(active []protocol.ActiveQuest) ([]byte, bool, error) {
	if w == nil || w.quests == nil || !w.quests.HasReadyNonFinalSequentialSubQuest(active) {
		return nil, false, nil
	}
	merged, err := w.mergedActiveQuests(active)
	if err != nil {
		return nil, false, err
	}
	body, err := protocol.QuestTriggerUpdate(merged)
	if err != nil {
		return nil, false, err
	}
	return body, true, nil
}

func (w *worldSession) questTriggerPackets(name string, active []protocol.ActiveQuest) ([]outboundPacket, error) {
	body291, err := w.mergedQuestTriggers(active)
	if err != nil {
		return nil, err
	}
	pkts := []outboundPacket{{name, 0, 291, body291}}
	if body561, ok, err := w.mergedQuestTriggerUpdate(active); err != nil {
		return nil, err
	} else if ok {
		pkts = append(pkts, outboundPacket{"quest_subquest_auto_submit", 0, protocol.NotiQuestTriggerUpdate, body561})
	}
	return pkts, nil
}

func appendVirtualCompletedQuestIDs(role storage.Character, done []uint32) []uint32 {
	var st character.State
	if len(role.State) == 0 || json.Unmarshal(role.State, &st) != nil {
		return done
	}
	if st.Awakening >= 3 || st.SPDiscountUnlocked {
		if !slices.Contains(done, 6413) && !slices.Contains(done, 12313) {
			done = append(done, 6413)
		}
	}
	return done
}

func (w *worldSession) mergedCompletedQuestIDs(ctx context.Context, role storage.Character, done []uint32) ([]uint32, error) {
	if w == nil {
		return appendVirtualCompletedQuestIDs(role, done), nil
	}
	now := time.Now()
	if w.spacetime != nil {
		if season, enabled := w.spacetimeFinaleSeason(role, w.eventPolicy(), now); enabled && characterLevelFromState(role.State) >= 17 {
			q, err := w.spacetimeQuestState(ctx, role, season)
			if err != nil {
				return nil, err
			}
			done = appendSpacetimeDone(done, q)
		}
	}
	done = w.appendPixelIntroQuestDone(done, now)
	done = appendVirtualCompletedQuestIDs(role, done)
	return done, nil
}

func appendSpacetimeDone(done []uint32, q events.SpacetimeQuestState) []uint32 {
	for _, id := range []uint16{catalog.SpacetimeIntroQuestID, catalog.SpacetimeFinalQuestID} {
		if q.Phase(id) == events.SpacetimeQuestCompleted && !slices.Contains(done, uint32(id)) {
			done = append(done, uint32(id))
		}
	}
	return done
}

func (w *worldSession) spacetimeQuestNotifications(ctx context.Context, now time.Time) ([]outboundPacket, error) {
	q, adds, err := w.readSpacetimeQuestParts(ctx, w.role, now)
	if err != nil {
		return nil, err
	}
	var active []protocol.ActiveQuest
	var done, available []uint32
	if w.quests != nil {
		if active, err = w.quests.Active(ctx, w.role); err != nil {
			return nil, err
		}
		if done, err = w.quests.Completed(ctx, w.role); err != nil {
			return nil, err
		}
		if available, err = w.quests.Available(ctx, w.role); err != nil {
			return nil, err
		}
	}
	a, ae := protocol.QuestTriggers(appendSpacetimeActive(active, q))
	d, de := protocol.CompletedQuests(w.appendPixelIntroQuestDone(appendSpacetimeDone(done, q), now))
	o, oe := protocol.AvailableQuests(w.level, append(available, adds...))
	if ae != nil || de != nil || oe != nil {
		return nil, fmt.Errorf("Spacetime quest notification encoding: %v %v %v", ae, de, oe)
	}
	return []outboundPacket{{"spacetime_quest_available", 0, 21, o}, {"spacetime_quest_triggers", 0, 291, a}, {"spacetime_quest_completed", 0, 342, d}}, nil
}

func (w *worldSession) handleSpacetimeQuest(ctx context.Context, id uint16, op storage.SpacetimeQuestOp, now time.Time) ([]outboundPacket, error) {
	if w == nil {
		return nil, fmt.Errorf("Spacetime quest requires a selected character")
	}
	season, ok := w.spacetimeFinaleSeason(w.role, w.eventPolicy(), now)
	if !ok || !isSpacetimeQuest(id) {
		return nil, fmt.Errorf("Spacetime quest requires the active Hendon Traveler")
	}
	if op == storage.SpacetimeQuestMeet {
		// [meet npc] 100001529 ("与位于亨登·迈尔的时空旅行者交谈") requires the character
		// to actually be in Hendon Myre main square (Town 39, Area 0).
		if !w.nearSpacetimeTraveler() {
			return nil, fmt.Errorf("Spacetime quest requires the active Hendon Traveler")
		}
	} else if w.spacetimeTown() != nil || w.selectingDungeon {
		// Source QST 12601 & 12602 are [special] account quests advertised across all towns
		// via NOTI 21 and carry [complete npc index] -1, so accept/abandon/hand-in are valid
		// from the F1 Quest Book in any town (e.g. West Coast) while not in a dungeon.
		return nil, fmt.Errorf("Spacetime quest requires the active Hendon Traveler")
	}
	var u []byte
	grant := func(role storage.Character, quest uint16) (json.RawMessage, error) {
		b, err := inventory.ReadBag(role.State)
		if err != nil {
			return nil, err
		}
		tpl, amount := uint32(0), uint32(100) // source QST 12601 uses reward tuple 0/100.
		if quest == catalog.SpacetimeFinalQuestID {
			tpl, amount = w.spacetime.prize.Box, 1
		}
		b, slot, err := b.Add(w.spacetime.rewardCatalog(), w.loot.BagRules, tpl, amount)
		if err != nil {
			return nil, err
		}
		u, err = stackUpdate(b, slot)
		if err != nil {
			return nil, err
		}
		return inventory.SaveBag(role.State, b)
	}
	q, role, changed, err := w.characters.Store.MutateSpacetimeQuest(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, w.spacetime.rules,
		storage.SpacetimeQuestRequest{Op: op, Quest: id, NPC: catalog.SpacetimeTravelerNPC, Stage: w.spacetime.stageAt(w.spacetime.client.start, now)}, grant)
	if err != nil {
		return nil, err
	}
	var plan []outboundPacket
	switch op {
	case storage.SpacetimeQuestAccept:
		if changed {
			p := uint32(1)
			if q.Phase(id) == events.SpacetimeQuestReady {
				p = 0
			}
			plan = append(plan, outboundPacket{"spacetime_quest_accept", 1, 31, protocol.QuestAccepted(id, p)})
		}
	case storage.SpacetimeQuestAbandon:
		plan = append(plan, outboundPacket{"spacetime_quest_abandon", 1, 32, protocol.QuestAbandoned(id)})
	case storage.SpacetimeQuestHandIn:
		role.WireID = w.role.WireID
		w.role = role
		p, err := protocol.QuestFinishedNoItems(id, 0)
		if err != nil {
			return nil, err
		}
		plan = append(plan, outboundPacket{"spacetime_quest_hand_in", 1, 34, p}, outboundPacket{"spacetime_quest_reward", 0, 14, u})
	}
	sync, err := w.spacetimeQuestNotifications(ctx, now)
	if err != nil {
		return nil, err
	}
	return append(plan, sync...), nil
}

func (v *spacetimeRuntime) rewardCatalog() catalog.LootCatalog {
	box := v.prize.Box
	return catalog.LootCatalog{Source: v.catalog.Source, Items: map[uint32]catalog.LootItem{
		box: {ID: box, Kind: "stackable", StackableType: "[booster selection]", RewardOnly: true, Script: v.prize.BoxAsset},
	}}
}

func (w *worldSession) spacetimeBoxAt(slot uint16) bool {
	if w == nil || slot == 0 {
		return false
	}
	b, err := inventory.ReadBag(w.role.State)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(b.Items, func(row inventory.BagItem) bool {
		return row.Slot == slot && row.Template == catalog.SpacetimeFinalReward && row.Amount > 0
	})
}

func decodeSpacetimeAuraBox(p []byte) (uint16, error) {
	if (len(p) != 8 && len(p) != 14 && len(p) != 16) || binary.LittleEndian.Uint32(p[2:6]) != 1 || binary.LittleEndian.Uint16(p[6:]) != 0 {
		return 0, fmt.Errorf("invalid Spacetime box quantity, category or envelope")
	}
	slot := binary.LittleEndian.Uint16(p)
	if slot == 0 {
		return 0, fmt.Errorf("missing Spacetime box slot")
	}
	if len(p) > 8 {
		id := binary.LittleEndian.Uint32(p[8:12])
		if (id != 0 && id != catalog.SpacetimeFinalAura) || slices.ContainsFunc(p[12:], func(b byte) bool { return b != 0 }) {
			return 0, fmt.Errorf("invalid Spacetime box selection")
		}
	}
	return slot, nil
}

func (w *worldSession) openSpacetimeAura(ctx context.Context, p []byte, now time.Time) ([]outboundPacket, error) {
	if w == nil {
		return nil, fmt.Errorf("missing Spacetime box character")
	}
	season, enabled := w.spacetimeFinaleSeason(w.role, w.eventPolicy(), now)
	if !enabled || !w.spacetime.client.rewardSprites || w.selectingDungeon || w.spacetimeTown() != nil {
		return nil, fmt.Errorf("Spacetime aura box requires the verified active client candidate in town")
	}
	slot, err := decodeSpacetimeAuraBox(p)
	if err != nil {
		return nil, err
	}
	var bagUpdate, avatarUpdate []byte
	saved, err := w.characters.Store.OpenSpacetimeAuraBox(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, func(role storage.Character) (json.RawMessage, error) {
		b, err := inventory.ReadBag(role.State)
		if err != nil {
			return nil, err
		}
		if !unlockedStackAt(b, slot, catalog.SpacetimeFinalReward) {
			return nil, fmt.Errorf("Spacetime aura box is missing or locked")
		}
		b, _, err = b.Consume(w.spacetime.rewardCatalog(), slot, catalog.SpacetimeFinalReward)
		if err != nil {
			return nil, err
		}
		b, _, err = b.AddAvatars([]uint32{catalog.SpacetimeFinalAura})
		if err != nil {
			return nil, err
		}
		bagUpdate, err = stackUpdate(b, slot)
		if err != nil {
			return nil, err
		}
		avatarUpdate, err = protocol.US224AvatarRestoreWithEmblems(b.AvatarCapacity(), b.AvatarRows(), b.AvatarEmblemMap())
		if err != nil {
			return nil, err
		}
		return inventory.SaveBag(role.State, b)
	})
	if err != nil {
		return nil, err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	ack := binary.LittleEndian.AppendUint32([]byte{1, 0}, catalog.SpacetimeFinalReward)
	ack = binary.LittleEndian.AppendUint16(ack, slot)
	ack = binary.LittleEndian.AppendUint32(ack, 0)
	ack = binary.LittleEndian.AppendUint16(ack, 1)
	ack = binary.LittleEndian.AppendUint32(ack, catalog.SpacetimeFinalAura)
	ack = binary.LittleEndian.AppendUint32(ack, 1)
	ack = append(ack, 0, 0)
	return []outboundPacket{{"spacetime_aura_box_opened", 1, 160, ack}, {"spacetime_aura_box_spent", 0, 14, bagUpdate}, {"spacetime_aura_bag_refresh", 0, 13, avatarUpdate}}, nil
}
