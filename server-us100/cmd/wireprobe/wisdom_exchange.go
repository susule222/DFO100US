package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func (w *worldSession) wisdomShopScope(now time.Time) (storage.WisdomOwner, storage.WisdomRunPeriod, bool) {
	owner, when, ok := w.wisdomScope(now)
	if !ok || w.activeDungeon != nil || w.inTutorial || w.selectingDungeon || w.service == nil ||
		w.service.Catalog.Source.Checksum != owner.Source {
		return owner, when, false
	}
	p := w.state.Position
	area := w.service.Catalog.Areas[catalog.AreaKey(p.Town, p.Area)]
	if area.Kind != "[gate]" {
		return owner, when, false
	}
	for _, imp := range area.Imports {
		switch strings.ToLower(filepath.ToSlash(imp)) {
		case "common/gate_seria.map", "map/common/gate_seria.map", "map/common/(r)gate_seria.map":
			return owner, when, true
		}
	}
	return owner, when, false
}

func (w *worldSession) wisdomLimits(st events.WisdomState) []byte {
	var season, period []protocol.NPCShopLimitCount
	var ids []uint32
	for id := range w.wisdom.offers {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		offer := w.wisdom.offers[id]
		bought := st.ExchangeCount(offer)
		if bought == 0 {
			continue
		}
		row := protocol.NPCShopLimitCount{Template: id, Count: bought}
		if offer.Period == "accumulate" {
			season = append(season, row)
		} else {
			period = append(period, row)
		}
	}
	return protocol.NPCShopLimitsSuccess(nil, season, nil, period)
}

func (w *worldSession) queryWisdomShop(now time.Time, npc uint32) []outboundPacket {
	owner, when, ok := w.wisdomShopScope(now)
	empty := []outboundPacket{{"event_4165_shop_closed", 1, protocol.CmdNPCShopLimits, protocol.NPCShopLimitsSuccess(nil, nil, nil, nil)}}
	if npc != catalog.WisdomExchangeNPC || !ok {
		return empty
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st, _, err := w.characters.Store.MutateWisdomSimulator(ctx, owner.Account, owner.Role, owner.Source, owner.Season, "", nil)
	if err != nil || st.MovePeriod(when.Day, when.Week) != nil {
		return empty
	}
	wallet, err := wisdomWalletPacket(st.Stones)
	if err != nil {
		return empty
	}
	return []outboundPacket{{"event_4165_shop_limits", 1, protocol.CmdNPCShopLimits, w.wisdomLimits(st)}, wallet}
}

func (w *worldSession) exchangeWisdom(ctx context.Context, raw []byte, req protocol.NPCShopBuyRequest, now time.Time) ([]outboundPacket, uint16, error) {
	owner, when, ok := w.wisdomShopScope(now)
	if !ok || req.NPCID != catalog.WisdomExchangeNPC || req.ShopID != catalog.WisdomExchangeShop || req.TabIndex != 0 || len(raw) == 0 {
		return nil, 9, errWisdomClosed
	}
	offer, ok := w.wisdom.offers[req.ItemTemplate]
	if !ok {
		return nil, 9, fmt.Errorf("invalid Wisdom shop offer")
	}
	code := uint16(4)
	var plan []outboundPacket
	st, saved, applied, err := w.characters.Store.ExchangeWisdom(ctx, owner, when, offer, req.Quantity, fmt.Sprintf("%x", sha256.Sum256(raw)),
		func(role storage.Character, item catalog.LootItem, qty, left uint32) (json.RawMessage, error) {
			bag, err := inventory.ReadBag(role.State)
			if err != nil {
				return nil, err
			}
			projection := catalog.LootCatalog{Source: w.loot.Catalog.Source, Items: map[uint32]catalog.LootItem{item.ID: item}}
			bag, slot, err := bag.Add(projection, w.loot.BagRules, item.ID, qty)
			if err != nil {
				code = 10
				return nil, err
			}
			row, found := findRowBySlot(bag.Rows(), slot)
			if !found {
				return nil, fmt.Errorf("Wisdom exchange award has no bag row")
			}
			ack, err := protocol.NPCShopBuySuccess(bag.Gold, 0, 0, 0, row, []protocol.NPCShopMaterialUpdate{{Template: catalog.WisdomStoneTemplate, Remaining: left}})
			if err != nil {
				return nil, err
			}
			bagPkt, err := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{row})
			if err != nil {
				return nil, err
			}
			wallet, err := wisdomWalletPacket(left)
			if err != nil {
				return nil, err
			}
			plan = []outboundPacket{{"event_4165_exchange", 1, protocol.CmdNPCShopBuy, ack}, {"event_4165_exchange_bag", 0, 14, bagPkt}, wallet}
			return inventory.SaveBag(role.State, bag)
		})
	if err != nil || !applied {
		if errors.Is(err, events.ErrWisdomLimit) {
			code = 14
		}
		if err == nil {
			code = 9
			err = fmt.Errorf("duplicate Wisdom exchange")
		}
		return nil, code, err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	return append(plan, outboundPacket{"event_4165_shop_limits", 1, protocol.CmdNPCShopLimits, w.wisdomLimits(st)}), 0, nil
}
