package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

const (
	npcFavorMinLevel       = 20
	npcFavorDailyGiftLimit = 5

	npcFavorActionErrDailyLimit   uint16 = 14
	npcFavorActionErrInvalidLevel uint16 = 17
	npcFavorActionErrInvalidItem  uint16 = 22
	npcFavorActionErrFailed       uint16 = 23

	npcFavorBookmarkErrFailed uint16 = 19
)

type npcFavorGiftSpec struct {
	Qty       uint32
	MinPoints uint16
	MaxPoints uint16
}

type npcFavorSpecificGiftKey struct {
	NPCID    uint32
	Template uint32
}

var npcFavorCubeGifts = map[uint32]npcFavorGiftSpec{
	inventory.ClearCubeFragmentID: {Qty: 100, MinPoints: 100, MaxPoints: 100},
	inventory.BlackCubeFragmentID: {Qty: 100, MinPoints: 200, MaxPoints: 200},
	inventory.WhiteCubeFragmentID: {Qty: 100, MinPoints: 200, MaxPoints: 200},
	inventory.RedCubeFragmentID:   {Qty: 100, MinPoints: 200, MaxPoints: 200},
	inventory.BlueCubeFragmentID:  {Qty: 100, MinPoints: 200, MaxPoints: 200},
	inventory.GoldCubeFragmentID:  {Qty: 100, MinPoints: 400, MaxPoints: 400},
}

var npcFavorWildcardGifts = map[uint32]npcFavorGiftSpec{
	10310267:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10310268:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10310272:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10310274:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10310275:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10310276:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10310277:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10310278:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10310279:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10310280:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10157251:  {Qty: 1, MinPoints: 10000, MaxPoints: 10000},
	10157250:  {Qty: 1, MinPoints: 1000, MaxPoints: 1000},
	10157249:  {Qty: 1, MinPoints: 100, MaxPoints: 100},
	10312109:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10315249:  {Qty: 1, MinPoints: 500, MaxPoints: 500},
	10315250:  {Qty: 1, MinPoints: 16500, MaxPoints: 16500},
	490016040: {Qty: 1, MinPoints: 500, MaxPoints: 500},
	10315958:  {Qty: 1, MinPoints: 500, MaxPoints: 500},
	10318029:  {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	10329564:  {Qty: 1, MinPoints: 1000, MaxPoints: 1000},
	10332025:  {Qty: 1, MinPoints: 1000, MaxPoints: 1000},
	50062064:  {Qty: 1, MinPoints: 1000, MaxPoints: 1000},
}

var npcFavorSpecificGifts = map[npcFavorSpecificGiftKey]npcFavorGiftSpec{
	{NPCID: 126, Template: 10310270}:       {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
	{NPCID: 346, Template: 10310271}:       {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
	{NPCID: 444, Template: 10310271}:       {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
	{NPCID: 313, Template: 10310273}:       {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
	{NPCID: 100000179, Template: 100340298}: {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
	{NPCID: 77, Template: 10312110}:        {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
	{NPCID: 58, Template: 10312108}:        {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	{NPCID: 60, Template: 10312108}:        {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	{NPCID: 57, Template: 10312108}:        {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	{NPCID: 59, Template: 10312108}:        {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	{NPCID: 481, Template: 10312108}:       {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	{NPCID: 332, Template: 10312108}:       {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	{NPCID: 336, Template: 10312108}:       {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	{NPCID: 76, Template: 10312108}:        {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	{NPCID: 77, Template: 10312108}:        {Qty: 1, MinPoints: 5000, MaxPoints: 7000},
	{NPCID: 100000326, Template: 10310269}: {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
	{NPCID: 100000327, Template: 10310269}: {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
	{NPCID: 100000328, Template: 10310269}: {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
	{NPCID: 100000329, Template: 10310269}: {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
	{NPCID: 100001425, Template: 31408}:    {Qty: 1, MinPoints: 10000, MaxPoints: 12000},
}

// npcFavorResetDay returns the daily gift reset key (rolls over at 09:00 UTC).
func npcFavorResetDay(now time.Time) string {
	return now.UTC().Add(-9 * time.Hour).Format("2006-01-02")
}

func effectiveDailyGiftCount(rec storage.NPCFavorRecord, day string) byte {
	if rec.LastGiftDay != day {
		return 0
	}
	return rec.DailyGiftCount
}

// npcFavorAccountCubeTemplate maps either the client's 0..5 cube-tab index or
// fixed Space 0 slot (363..368) to its cube fragment template and fixed slot.
func npcFavorAccountCubeTemplate(slot uint16) (uint32, uint16, bool) {
	fixedSlot := slot
	if slot < 6 {
		fixedSlot = inventory.AccountCubeSlotStart + slot
	}
	tpl, ok := inventory.AccountCubeSoulTemplate(fixedSlot)
	if !ok || !inventory.IsCubeFragment(tpl) {
		return 0, 0, false
	}
	return tpl, fixedSlot, true
}

func resolveNPCFavorGift(npcID, tpl uint32) (npcFavorGiftSpec, bool) {
	if spec, ok := npcFavorSpecificGifts[npcFavorSpecificGiftKey{NPCID: npcID, Template: tpl}]; ok {
		return spec, true
	}
	if spec, ok := npcFavorWildcardGifts[tpl]; ok {
		return spec, true
	}
	if spec, ok := npcFavorCubeGifts[tpl]; ok {
		return spec, true
	}
	return npcFavorGiftSpec{}, false
}

func rollNPCFavorPoints(minPts, maxPts uint16) uint16 {
	if maxPts <= minPts {
		return minPts
	}
	span := int64(maxPts-minPts) + 1
	n, err := rand.Int(rand.Reader, big.NewInt(span))
	if err != nil {
		return minPts
	}
	return minPts + uint16(n.Int64())
}

func consumeBagItemQty(items []inventory.BagItem, slot uint16, expectedTpl, qty uint32) ([]inventory.BagItem, uint32, uint32, error) {
	if qty == 0 {
		return items, 0, 0, fmt.Errorf("invalid zero gift quantity")
	}
	idx := -1
	for i, it := range items {
		if it.Slot == slot && it.Amount > 0 {
			idx = i
			break
		}
	}
	if idx < 0 {
		return items, 0, 0, fmt.Errorf("no stackable at slot %d", slot)
	}
	if expectedTpl != 0 && items[idx].Template != expectedTpl {
		return items, 0, 0, fmt.Errorf("slot %d template %d does not match %d", slot, items[idx].Template, expectedTpl)
	}
	if items[idx].ItemLock != 0 {
		return items, 0, 0, fmt.Errorf("locked item at slot %d cannot be gifted", slot)
	}
	if items[idx].Amount < qty {
		return items, 0, 0, fmt.Errorf("insufficient item at slot %d: have %d need %d", slot, items[idx].Amount, qty)
	}
	tpl := items[idx].Template
	if qty == 1 {
		return consumeBagItemOne(items, slot, tpl)
	}
	out := append([]inventory.BagItem(nil), items...)
	var rem uint32
	if out[idx].Amount > qty {
		out[idx].Amount -= qty
		rem = out[idx].Amount
	} else {
		out = append(out[:idx], out[idx+1:]...)
		rem = 0
	}
	return out, tpl, rem, nil
}

func (w *worldSession) npcFavorStore() *storage.Store {
	return w.titleBookStore()
}

func (w *worldSession) npcFavorCharacterLevel() int {
	if w == nil {
		return 0
	}
	if w.level > 0 {
		return int(w.level)
	}
	return characterLevelFromState(w.role.State)
}

func npcFavorPacketsOnEntry(store *storage.Store, account, charID int64, now time.Time) []outboundPacket {
	if store == nil || charID == 0 {
		return nil
	}
	st, err := store.NPCFavorState(account, charID)
	if err != nil {
		return nil
	}
	day := npcFavorResetDay(now)
	var out []outboundPacket
	if len(st.NPCs) > 0 {
		ids := make([]uint32, 0, len(st.NPCs))
		for id := range st.NPCs {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		entries := make([]protocol.NPCFavorEntry, 0, len(ids))
		for _, id := range ids {
			rec := st.NPCs[id]
			colors := make([]protocol.NPCFavorColorPart, 0, len(rec.Colors))
			for _, c := range rec.Colors {
				colors = append(colors, protocol.NPCFavorColorPart{Part: c.Part, Color: c.Color})
			}
			entries = append(entries, protocol.NPCFavorEntry{
				NPCID:          id,
				FavorPoints:    rec.FavorPoints,
				DailyGiftCount: effectiveDailyGiftCount(rec, day),
				Colors:         colors,
			})
		}
		if body, e := protocol.NPCFavorListNoti(entries); e == nil {
			out = append(out, outboundPacket{"npc_favor_list_synced", 0, protocol.NotiNPCFavorList, body})
		}
	}
	if len(st.Bookmarks) > 0 {
		out = append(out, outboundPacket{"npc_favor_bookmarks_synced", 0, protocol.NotiNPCFavorBookmarks, protocol.NPCFavorBookmarksNoti(st.Bookmarks)})
	}
	return out
}

// handleNPCFavorBookmark handles CMD 1704 (0x6a8): add or remove a favorite NPC.
func (w *worldSession) handleNPCFavorBookmark(p []byte) ([]outboundPacket, error) {
	store := w.npcFavorStore()
	if w == nil || store == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("npc favor bookmark unavailable")
	}
	req, err := protocol.DecodeNPCFavorBookmark(p)
	if err != nil {
		return nil, err
	}
	refuse := func(code uint16) []outboundPacket {
		return []outboundPacket{{"npc_favor_bookmark_refused", 1, protocol.CmdNPCFavorBookmark, protocol.NPCFavorBookmarkRefused(code)}}
	}
	if req.NPCID == 0 {
		return refuse(npcFavorBookmarkErrFailed), nil
	}
	st, err := store.NPCFavorState(w.account, w.role.ID)
	if err != nil {
		return refuse(npcFavorBookmarkErrFailed), nil
	}
	if req.Add {
		present := false
		for _, id := range st.Bookmarks {
			if id == req.NPCID {
				present = true
				break
			}
		}
		if !present {
			st.Bookmarks = append(st.Bookmarks, req.NPCID)
		}
	} else {
		filtered := make([]uint32, 0, len(st.Bookmarks))
		for _, id := range st.Bookmarks {
			if id != req.NPCID {
				filtered = append(filtered, id)
			}
		}
		st.Bookmarks = filtered
	}
	if err := store.SaveNPCFavorState(w.account, w.role.ID, st); err != nil {
		return nil, err
	}
	// Client reads NPCFavorManager+0x120 inside the ACK 1704 handler, so push NOTI 1725 first.
	return []outboundPacket{
		{"npc_favor_bookmarks_updated", 0, protocol.NotiNPCFavorBookmarks, protocol.NPCFavorBookmarksNoti(st.Bookmarks)},
		{"npc_favor_bookmark_ack", 1, protocol.CmdNPCFavorBookmark, protocol.NPCFavorBookmarkAck()},
	}, nil
}

// handleNPCFavorAction handles CMD 806 (0x326) Modes 0 (cube gift), 1 (outfit dye), and 2 (bag gift).
func (w *worldSession) handleNPCFavorAction(p, rawFrame []byte) ([]outboundPacket, error) {
	return w.handleNPCFavorActionAt(p, rawFrame, time.Now())
}

func (w *worldSession) handleNPCFavorActionAt(p, rawFrame []byte, now time.Time) ([]outboundPacket, error) {
	store := w.npcFavorStore()
	if w == nil || store == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("npc favor action unavailable")
	}
	req, err := protocol.DecodeNPCFavorAction(p)
	if err != nil {
		return nil, err
	}
	refuse := func(code uint16) []outboundPacket {
		return []outboundPacket{{"npc_favor_action_refused", 1, protocol.CmdNPCFavorAction, protocol.NPCFavorActionRefused(code)}}
	}
	if req.NPCID == 0 {
		return refuse(npcFavorActionErrFailed), nil
	}
	if w.npcFavorCharacterLevel() < npcFavorMinLevel {
		return refuse(npcFavorActionErrInvalidLevel), nil
	}

	st, err := store.NPCFavorState(w.account, w.role.ID)
	if err != nil {
		return refuse(npcFavorActionErrFailed), nil
	}

	if req.Mode == protocol.NPCFavorActionColor {
		rec := st.NPCs[req.NPCID]
		rec.NPCID = req.NPCID
		byPart := make(map[byte]byte, len(rec.Colors)+len(req.Colors))
		for _, c := range rec.Colors {
			byPart[c.Part] = c.Color
		}
		for _, c := range req.Colors {
			byPart[c.Part] = c.Color
		}
		parts := make([]byte, 0, len(byPart))
		for part := range byPart {
			parts = append(parts, part)
		}
		sort.Slice(parts, func(i, j int) bool { return parts[i] < parts[j] })
		merged := make([]storage.NPCFavorColor, 0, len(parts))
		for _, part := range parts {
			merged = append(merged, storage.NPCFavorColor{Part: part, Color: byPart[part]})
		}
		rec.Colors = merged
		st.NPCs[req.NPCID] = rec
		if err := store.SaveNPCFavorState(w.account, w.role.ID, st); err != nil {
			return nil, err
		}
		ack, aerr := protocol.NPCFavorColorAck(req.NPCID, req.Colors)
		if aerr != nil {
			return refuse(npcFavorActionErrFailed), nil
		}
		return []outboundPacket{
			{"npc_favor_color_ack", 1, protocol.CmdNPCFavorAction, ack},
		}, nil
	}

	if req.Mode == protocol.NPCFavorActionCube && req.InvSpace != protocol.NPCFavorInvSpaceCube {
		return refuse(npcFavorActionErrInvalidItem), nil
	}
	if req.Mode == protocol.NPCFavorActionBag && req.InvSpace != protocol.NPCFavorInvSpaceBag {
		return refuse(npcFavorActionErrInvalidItem), nil
	}

	day := npcFavorResetDay(now)
	rec := st.NPCs[req.NPCID]
	curDaily := effectiveDailyGiftCount(rec, day)
	if curDaily >= npcFavorDailyGiftLimit {
		return refuse(npcFavorActionErrDailyLimit), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	frameHash := sha256.Sum256(rawFrame)
	key := fmt.Sprintf("npcfavor806/%d/%x", w.role.ID, frameHash[:12])

	var emptied []uint16
	touchedAcct := map[uint16]uint32{}
	var bagAfter inventory.Bag
	var gained uint16

	saved, _, applied, err := store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-npc-favor-gift-v1", func(current storage.Character, acctMats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		emptied = nil
		touchedAcct = map[uint16]uint32{}
		matDeltas := map[uint32]int64{}

		bag, berr := inventory.ReadBag(current.State)
		if berr != nil {
			return nil, nil, nil, berr
		}

		var tpl uint32
		var spec npcFavorGiftSpec
		var nextState json.RawMessage

		if req.Mode == protocol.NPCFavorActionCube {
			var fixedSlot uint16
			var ok bool
			tpl, fixedSlot, ok = npcFavorAccountCubeTemplate(req.Slot)
			if !ok {
				return nil, nil, nil, fmt.Errorf("invalid account cube slot %d", req.Slot)
			}
			spec, ok = resolveNPCFavorGift(req.NPCID, tpl)
			if !ok || spec.Qty == 0 {
				return nil, nil, nil, fmt.Errorf("cube template %d is not a valid favor gift for npc %d", tpl, req.NPCID)
			}
			have := acctMats[tpl]
			if have < spec.Qty {
				return nil, nil, nil, fmt.Errorf("insufficient cube %d: have %d need %d", tpl, have, spec.Qty)
			}
			matDeltas[tpl] = -int64(spec.Qty)
			touchedAcct[fixedSlot] = have - spec.Qty
			nextState = current.State
		} else {
			var found bool
			for _, it := range bag.Items {
				if it.Slot == req.Slot && it.Amount > 0 {
					tpl = it.Template
					found = true
					break
				}
			}
			if !found {
				return nil, nil, nil, fmt.Errorf("no gift item at bag slot %d", req.Slot)
			}
			var ok bool
			spec, ok = resolveNPCFavorGift(req.NPCID, tpl)
			if !ok || spec.Qty == 0 {
				return nil, nil, nil, fmt.Errorf("bag template %d is not a valid favor gift for npc %d", tpl, req.NPCID)
			}
			itemsAfter, _, rem, cerr := consumeBagItemQty(bag.Items, req.Slot, tpl, spec.Qty)
			if cerr != nil {
				return nil, nil, nil, cerr
			}
			bag.Items = itemsAfter
			if rem == 0 {
				emptied = append(emptied, req.Slot)
			}
			var serr error
			nextState, serr = inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, nil, serr
			}
		}

		bagAfter = bag
		gained = rollNPCFavorPoints(spec.MinPoints, spec.MaxPoints)
		receipt, merr := json.Marshal(map[string]any{
			"npc_id":   req.NPCID,
			"mode":     req.Mode,
			"template": tpl,
			"qty":      spec.Qty,
			"gained":   gained,
			"day":      day,
		})
		return nextState, receipt, matDeltas, merr
	})
	if err != nil {
		return refuse(npcFavorActionErrInvalidItem), nil
	}
	saved.WireID = w.role.WireID
	w.role = saved

	if !applied {
		var berr error
		bagAfter, berr = inventory.ReadBag(saved.State)
		if berr != nil {
			return nil, berr
		}
		rec = st.NPCs[req.NPCID]
	} else {
		rec.NPCID = req.NPCID
		rec.FavorPoints += uint32(gained)
		rec.DailyGiftCount = curDaily + 1
		rec.LastGiftDay = day
		st.NPCs[req.NPCID] = rec
		if err := store.SaveNPCFavorState(w.account, w.role.ID, st); err != nil {
			return nil, err
		}
	}

	invUpd, ierr := buildInventoryUpdateWithEmptiedAndAccount(bagAfter, emptied, touchedAcct)
	if ierr != nil {
		return nil, ierr
	}
	// Emit NOTI 14 before ACK 806 so UI refreshes inventory/cube counts alongside the favor update.
	return []outboundPacket{
		{"npc_favor_inventory_updated", 0, 14, invUpd},
		{"npc_favor_gift_ack", 1, protocol.CmdNPCFavorAction, protocol.NPCFavorGiftAck(req.Mode, req.NPCID, gained, rec.FavorPoints, rec.DailyGiftCount)},
	}, nil
}
