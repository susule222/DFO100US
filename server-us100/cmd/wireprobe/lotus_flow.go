package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

type lotusRuntime struct {
	source      string
	rules       catalog.LegacyLotusRules
	rewards     catalog.LootCatalog
	pixel       catalog.LegacyPixelRules
	potion      uint16
	infiniteLab lotusNativeFinishLab
}

func loadLotusRuntime(bundle string, loot catalog.LootCatalog) (*lotusRuntime, error) {
	return loadLotusRuntimeWithMode(bundle, loot, false)
}

func loadLotusRuntimeWithMode(bundle string, loot catalog.LootCatalog, allowAtelierLoot bool) (*lotusRuntime, error) {
	b, err := os.ReadFile(filepath.Join(bundle, "source-rules.json"))
	if err != nil {
		return nil, err
	}
	var meta struct {
		Source  pvf.ArchiveSnapshot             `json:"source"`
		Lotus   catalog.LegacyLotusRules        `json:"lotus"`
		Rewards map[uint32]catalog.ScriptRecord `json:"lotus_reward_items"`
		Pixel   catalog.LegacyPixelRules        `json:"pixel_warrior"`
		Potion  catalog.ScriptRecord            `json:"pixel_fatigue_potion"`
	}
	if err = json.Unmarshal(b, &meta); err != nil {
		return nil, err
	}
	m := meta.Lotus.Normal
	if len(loot.Source.Checksum) != 64 || meta.Source.Checksum != loot.Source.Checksum ||
		m != (catalog.LegacyLotusMode{Daily: 3, Proper: 2, Max: 7, Characters: 2, Questions: 6, NPCMax: 11, MoveMS: 807, ChoiceMS: 10010}) ||
		len(meta.Lotus.NormalRewards) != events.LotusNormalRounds || len(meta.Rewards) != 2 {
		return nil, fmt.Errorf("Lotus rules do not match the active loot source")
	}
	awards := catalog.LootCatalog{Source: loot.Source, Items: map[uint32]catalog.LootItem{}}
	for i, reward := range meta.Lotus.NormalRewards {
		want := protocol.LotusTokenTemplate
		if i == events.LotusNormalRounds-1 {
			want = protocol.LotusFinalBoxTemplate
		}
		if reward.Template != want || reward.Amount != 1 {
			return nil, fmt.Errorf("Lotus normal reward row %d does not match the source", i)
		}
		if _, ok := awards.Items[want]; !ok {
			item, e := catalog.ParseLegacyLotusRewardItem(want, meta.Rewards[want])
			if e != nil {
				return nil, e
			}
			if standard, exists := loot.Items[want]; exists && !allowAtelierLoot && (standard.Script.SHA256 != item.Script.SHA256 || standard.StackableType != item.StackableType) {
				return nil, fmt.Errorf("Lotus reward %d conflicts with active loot source", want)
			}
			awards.Items[want] = item
		}
	}
	if err := catalog.ValidateLegacyLotusFinalBox(awards.Items[protocol.LotusFinalBoxTemplate].Script); err != nil {
		return nil, err
	}
	potion, amount, err := catalog.ParsePixelFatiguePotion(meta.Potion)
	if err != nil || meta.Pixel.DailyRecovery != 156 || meta.Pixel.DefaultGold != 500 || len(meta.Pixel.LevelXP) != 300 {
		return nil, fmt.Errorf("invalid Pixel Warrior fatigue rules: %v", err)
	}
	if standard, exists := loot.Items[potion.ID]; exists && !allowAtelierLoot && (standard.Script.SHA256 != potion.Script.SHA256 || standard.StackableType != potion.StackableType) {
		return nil, fmt.Errorf("Pixel fatigue potion conflicts with active loot source")
	}
	awards.Items[potion.ID] = potion
	return &lotusRuntime{source: meta.Source.Checksum, rules: meta.Lotus, rewards: awards, pixel: meta.Pixel, potion: amount}, nil
}

func (w *worldSession) lotusSeason(pol events.Policy, now time.Time) (string, bool) {
	if w == nil || w.lotus == nil || w.characters == nil || w.characters.Store == nil || w.loot == nil ||
		w.account <= 0 || w.role.ID <= 0 || w.role.AccountID != w.account ||
		w.role.ConfigVersion != w.lotus.source || w.loot.Catalog.Source.Checksum != w.lotus.source {
		return "", false
	}
	start, _, active := pol.Lotus.ActiveWindow(now)
	if !active {
		return "", false
	}
	return events.SummerSeasonKey(start), true
}

func (w *worldSession) lotusPreviewAdvertised(pol events.Policy, now time.Time) bool {
	if w == nil || !w.legacyBatchPreview || w.wisdom == nil || !w.wisdom.combinedClient || w.wisdom.pixelOpen == nil || w.eventsPath == "" {
		return false
	}
	_, active := w.lotusSeason(pol, now)
	return active
}

func (w *worldSession) lotusProgressPacket(st events.LotusNormalState) (outboundPacket, error) {
	sides, marks := st.VisibleNormal()
	p, err := protocol.LotusProgress(st.Remaining(w.lotus.rules.Normal), st.Passed, sides, marks)
	return outboundPacket{"event_618_lotus_progress", 0, protocol.NotiLotusProgress, p[:]}, err
}

func (w *worldSession) lotusMutation(ctx context.Context, season string, op storage.LotusNormalMutation, now time.Time) (events.LotusNormalState, bool, error) {
	op.Now, op.Day, op.Owner = now, w.activityDay(now), w.lotusBinding
	return w.characters.Store.MutateLotusNormal(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, w.lotus.rules.Normal, op)
}

func (w *worldSession) deliverLotusReward(ctx context.Context, season string) []outboundPacket {
	var data []byte
	award := func(role storage.Character, reward catalog.LegacyLotusReward) (json.RawMessage, error) {
		if reward.Template != protocol.LotusFinalBoxTemplate {
			return nil, fmt.Errorf("Lotus account material cannot enter the character bag")
		}
		b, err := inventory.ReadBag(role.State)
		if err != nil {
			return nil, err
		}
		b, _, err = b.Add(w.lotus.rewards, w.loot.BagRules, reward.Template, reward.Amount)
		if err != nil {
			return nil, err
		}
		data, err = protocol.US224InventoryUpdate(b.Rows())
		if err != nil {
			return nil, err
		}
		return inventory.SaveBag(role.State, b)
	}
	saved, applied, err := w.characters.Store.DeliverLotusNormalReward(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, w.lotus.rules.NormalRewards, award)
	if err != nil || !applied {
		return nil // DB retains the reward when inventory/network encoding fails.
	}
	saved.WireID = w.role.WireID
	w.role = saved
	return []outboundPacket{{"event_618_lotus_reward", 0, 14, data}}
}

func (w *worldSession) syncLotusTokens(count uint32) []outboundPacket {
	if w == nil || w.lotusTokenBalance == count {
		return nil
	}
	p, err := protocol.LotusTokenUpdate(count)
	if err != nil {
		return nil
	}
	w.lotusTokenBalance = count
	return []outboundPacket{{"event_618_lotus_account_tokens", 0, 14, p}}
}

func (w *worldSession) lotusBoxAt(slot uint16) bool {
	if w == nil || slot == 0 {
		return false
	}
	b, err := inventory.ReadBag(w.role.State)
	if err != nil {
		return false
	}
	for _, it := range b.Items {
		if it.Slot == slot && it.Template == protocol.LotusFinalBoxTemplate {
			return true
		}
	}
	return false
}

func (w *worldSession) openLotusFinalBox(ctx context.Context, p []byte, now time.Time) ([]outboundPacket, error) {
	season, active := w.lotusSeason(w.eventPolicy(), now)
	if !active || w.activeDungeon != nil || w.inTutorial || len(p) != 8 || binary.LittleEndian.Uint32(p[2:6]) != 1 ||
		binary.LittleEndian.Uint16(p[6:8]) != 0 {
		return nil, fmt.Errorf("invalid Lotus final box request")
	}
	slot := binary.LittleEndian.Uint16(p[:2])
	if slot == 0 {
		return nil, fmt.Errorf("missing Lotus final box slot")
	}
	var update []byte
	saved, tokens, err := w.characters.Store.OpenLotusFinalBox(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, func(role storage.Character) (json.RawMessage, error) {
		bag, e := inventory.ReadBag(role.State)
		if e != nil {
			return nil, e
		}
		if !unlockedStackAt(bag, slot, protocol.LotusFinalBoxTemplate) {
			return nil, fmt.Errorf("Lotus final box is missing or locked")
		}
		bag, _, e = bag.Consume(w.lotus.rewards, slot, protocol.LotusFinalBoxTemplate)
		if e != nil {
			return nil, e
		}
		bag, added, e := bag.Add(w.lotus.rewards, w.loot.BagRules, catalog.PixelFatiguePotionTemplate, 1)
		if e != nil {
			return nil, e
		}
		update, e = stackUpdate(bag, slot, added)
		if e != nil {
			return nil, e
		}
		return inventory.SaveBag(role.State, bag)
	})
	if err != nil {
		return nil, err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	ack := binary.LittleEndian.AppendUint32([]byte{1, 0}, protocol.LotusFinalBoxTemplate)
	ack = binary.LittleEndian.AppendUint16(ack, slot)
	ack = binary.LittleEndian.AppendUint32(ack, 0)
	ack = binary.LittleEndian.AppendUint16(ack, 2)
	for _, item := range []uint32{protocol.LotusTokenTemplate, catalog.PixelFatiguePotionTemplate} {
		ack = binary.LittleEndian.AppendUint32(ack, item)
		ack = binary.LittleEndian.AppendUint32(ack, 1)
		ack = append(ack, 0, 0)
	}
	return append([]outboundPacket{{"event_618_lotus_box_opened", 1, 160, ack}, {"event_618_lotus_box_inventory", 0, 14, update}}, w.syncLotusTokens(tokens)...), nil
}

func unlockedStackAt(bag inventory.Bag, slot uint16, template uint32) bool {
	for _, row := range bag.Items {
		if row.Slot == slot && row.Template == template && row.Amount != 0 && row.ItemLock == 0 && row.UnlockAt == 0 {
			return true
		}
	}
	return false
}

func stackUpdate(bag inventory.Bag, slots ...uint16) ([]byte, error) {
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(slots))
	seen := map[uint16]bool{}
	all := bag.Rows()
	for _, slot := range slots {
		if seen[slot] {
			continue
		}
		seen[slot] = true
		chosen := protocol.EmptySlotItem(slot)
		for _, row := range all {
			if binary.LittleEndian.Uint16(row[:]) == slot {
				chosen = row
				break
			}
		}
		rows = append(rows, chosen)
	}
	return protocol.US224InventoryUpdate(rows)
}

func (w *worldSession) handleLotus(ctx context.Context, cmd uint16, body []byte, now time.Time) ([]outboundPacket, error) {
	season, active := w.lotusSeason(w.eventPolicy(), now)
	refused := []outboundPacket{{"event_618_lotus_refused", 1, cmd, protocol.EventCommandRefused(cmd, 2, protocol.EventIDLotus)}}
	if !active || cmd != protocol.CmdEventQuery || w.activeDungeon != nil || w.inTutorial || w.selectingDungeon {
		return refused, nil
	}
	r, err := protocol.DecodeLotusUIAction(body)
	if err != nil || r.Selection > 1 {
		return refused, nil
	}
	if r.Mode == 2 {
		if !w.lotusLabEnabled() {
			return refused, nil
		}
		out, e := w.handleLotusWorldLab(ctx, season, r, body, now)
		if e != nil {
			return refused, nil
		}
		return out, nil
	}
	if r.Op != protocol.LotusStart && w.lotusLabOwns(w.lotusLab, season) && w.lotusLab.phase != lotusLabHome {
		return refused, nil // cannot replace the running mode-2 or result view
	}
	var op storage.LotusNormalMutation
	switch r.Op {
	case protocol.LotusStart:
		op.Action = storage.LotusBegin
		if w.lotusBinding == "" {
			var id [16]byte
			if _, err = rand.Read(id[:]); err != nil {
				return nil, err
			}
			w.lotusBinding = hex.EncodeToString(id[:])
		}
		if _, err = rand.Read(op.Seed[:]); err != nil {
			return nil, err
		}
	case protocol.LotusChoice:
		op.Action, op.Side = storage.LotusChoose, r.Selection
	case protocol.LotusLeave:
		op.Action = storage.LotusLeave
	}
	st, passed, err := w.lotusMutation(ctx, season, op, now)
	if err != nil {
		return refused, nil
	}
	ack, err := protocol.LotusAck(r, passed)
	if err != nil {
		return nil, err
	}
	plan := []outboundPacket{{"event_618_lotus_ack", 1, cmd, ack}}
	if r.Op != protocol.LotusChoice {
		// The start callback snapshots cached state, so send NOTI2160 before
		// ACK681 starts the popup. Don't replace it mid-choice animation.
		if r.Op == protocol.LotusStart && w.lotusLabOwns(w.lotusLab, season) {
			// Successful normal begin already checked that no active mode-2
			// attempt can still run. The old result popup is no longer active.
			w.lotusLab = nil
		}
		status, e := w.lotusHomePacket(ctx, season, st, now)
		if e != nil {
			return nil, e
		}
		w.lotusLastProgress = string(status.Payload)
		plan = append([]outboundPacket{status}, plan...)
	}
	plan = append(plan, w.syncLotusTokens(st.Tokens)...)
	if _, ready := st.Pending(w.role.ID); ready {
		plan = append(plan, w.deliverLotusReward(ctx, season)...)
	}
	return plan, nil
}

func (w *worldSession) syncLotus(pol events.Policy, now time.Time, force bool) []outboundPacket {
	season, active := w.lotusSeason(pol, now)
	if !active {
		return w.syncLotusTokens(0)
	}
	if w.lotusLabOwns(w.lotusLab, season) && w.lotusLab.phase != lotusLabHome {
		return nil // do not overwrite the native running or result scene
	}
	if (!force && now.Before(w.lotusPollAt)) || w.activeDungeon != nil || w.inTutorial {
		return nil
	}
	w.lotusPollAt = now.Add(10 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st, _, err := w.lotusMutation(ctx, season, storage.LotusNormalMutation{Action: storage.LotusRead}, now)
	if err != nil {
		return nil
	}
	var out []outboundPacket
	if force || st.Active.Actor == 0 || now.UnixMilli() >= st.Active.ExpiryMS {
		if p, e := w.lotusHomePacket(ctx, season, st, now); e == nil && (force || w.lotusLastProgress != string(p.Payload)) {
			w.lotusLastProgress = string(p.Payload)
			out = append(out, p)
		}
	}
	if _, ready := st.Pending(w.role.ID); ready {
		out = append(out, w.deliverLotusReward(ctx, season)...)
	}
	out = append(out, w.syncLotusTokens(st.Tokens)...)
	return out
}

func (w *worldSession) onLotusProperClear(ctx context.Context, now time.Time, level byte) {
	season, active := w.lotusSeason(w.eventPolicy(), now)
	if !active || w.nativeLegacyDungeonRun() || !legacyOptimalClear(w.activeDungeon, level) {
		return
	}
	op := storage.LotusNormalMutation{Action: storage.LotusProperClear, RunID: w.activeDungeon.RunID}
	if w.lotusLabEnabled() {
		op.InfiniteMode = &w.lotus.rules.Infinite
	}
	_, _, _ = w.lotusMutation(ctx, season, op, now)
}
