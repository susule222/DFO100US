package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

const halloweenShopID uint32 = 100000710
const halloweenShopNPC uint32 = 100001806

func halloweenShopItem(id uint32) bool { return id >= 10338088 && id <= 10338097 }

func loadHalloweenExchange(src catalog.LegacyHalloweenShop) (map[uint32]catalog.LegacyHalloweenShopItem, error) {
	c := loadNPCShopCatalog()
	native, ok := c.Shops[halloweenShopID]
	// loadHalloweenRuntime already checks the imported source against the
	// active PVF. The embedded shop index may have been built from a different
	// full archive; accept only if these ten specific rows are equivalent.
	if !ok || native.NPC != halloweenShopNPC || src.ID != halloweenShopID ||
		src.NPC != halloweenShopNPC || src.Coin != protocol.HalloweenCoinTemplate ||
		len(src.Items) != 10 || len(native.Items) != len(src.Items) {
		return nil, fmt.Errorf("Halloween exchange source bundle mismatch")
	}
	items := make(map[uint32]catalog.LegacyHalloweenShopItem, len(src.Items))
	// Original 10338088..10338097 STKs from the imported baseline, in ID
	// order. The old embedded catalog cannot supply a different bag type.
	sourceTypes := [...]string{"[waste]", "[waste]", "[booster]", "[booster]", "[booster]",
		"[waste]", "[waste]", "[etc]", "[booster]", "[booster selection]"}
	for i, row := range src.Items {
		if !halloweenShopItem(row.Template) || row.Template != native.Items[i] {
			return nil, fmt.Errorf("unexpected Halloween exchange template %d", row.Template)
		}
		def, ok := c.Items[row.Template]
		if !ok || def.Kind != "s" || def.StackType != sourceTypes[row.Template-10338088] || def.StackLimit != 0 ||
			def.Gold != 0 || len(def.Materials) != 1 || def.Materials[0].ID != src.Coin ||
			def.Materials[0].Count != row.Cost || len(def.VarMaterials) != 0 || (def.Limit == nil) != (row.Limit == 0) {
			return nil, fmt.Errorf("Halloween exchange price mismatch for %d", row.Template)
		}
		if def.Limit != nil && (def.Limit.Max != row.Limit || def.Limit.Period != row.Period || def.Limit.Scope != row.Scope) {
			return nil, fmt.Errorf("Halloween exchange purchase limit mismatch for %d", row.Template)
		}
		items[row.Template] = row
	}
	if len(items) != 10 {
		return nil, fmt.Errorf("Halloween exchange has duplicate rows")
	}
	return items, nil
}

func (w *worldSession) pickupHalloweenCoin(ctx context.Context, drop loot.Drop) ([]outboundPacket, error) {
	if w.halloweenRunSeason == "" || drop.Award.Amount != storage.HalloweenBossCoinAmount {
		return nil, fmt.Errorf("Halloween coin outside its billed run or fixed drop amount")
	}
	notice, err := protocol.PickupConfirmed(drop.Object, w.role.WireID, protocol.HalloweenCoinSpaceSlot, false)
	if err != nil {
		return nil, err
	}
	count, applied, err := w.characters.Store.CreditHalloweenBossCoin(ctx, w.account, w.role.ID,
		w.role.ConfigVersion, w.halloweenRunSeason, drop.Run, drop.Object)
	if err != nil {
		return nil, err
	}
	update, err := protocol.HalloweenCoinUpdate(count)
	if err != nil {
		return nil, err
	}
	out := []outboundPacket{{"halloween_coin_pickup_ack", 1, 43, []byte{1}}}
	if applied {
		out = append(out, outboundPacket{"halloween_coin_scene_removed", 0, 39, notice})
	}
	return append(out, outboundPacket{"halloween_coin_balance", 0, 14, update}), nil
}

func (w *worldSession) halloweenExchangeAvailable(now time.Time) (string, error) {
	season, active := w.halloweenSeason(now)
	if !active || w.level < 17 || w.activeDungeon != nil {
		return "", fmt.Errorf("Halloween shop unavailable")
	}
	if _, err := w.halloweenSeriaRoom(); err != nil {
		return "", err
	}
	return season, nil
}

func (w *worldSession) halloweenExchangeWeek(now time.Time) string {
	return strings.TrimPrefix(w.eventPolicy().WeeklyCycleKey(now), "week-")
}

func (w *worldSession) halloweenExchangeLimits(state storage.HalloweenExchangeState, week string) []byte {
	var accumulated, weekly []protocol.NPCShopLimitCount
	for id := uint32(10338088); id <= 10338097; id++ {
		item, ok := w.halloween.exchange[id]
		if !ok {
			continue
		}
		if count := state.Counts["season"][id]; item.Period == "accumulate" && count > 0 {
			accumulated = append(accumulated, protocol.NPCShopLimitCount{Template: id, Count: count})
		}
		if count := state.Counts[week][id]; item.Period == "weekly" && count > 0 {
			weekly = append(weekly, protocol.NPCShopLimitCount{Template: id, Count: count})
		}
	}
	return protocol.NPCShopLimitsSuccess(nil, accumulated, nil, weekly)
}

func (w *worldSession) queryHalloweenShop(now time.Time) ([]outboundPacket, error) {
	season, err := w.halloweenExchangeAvailable(now)
	if err != nil {
		// The native client still needs to complete its current query.
		return []outboundPacket{{"halloween_shop_unavailable", 1, protocol.CmdNPCShopLimits, protocol.NPCShopLimitsSuccess(nil, nil, nil, nil)}}, nil
	}
	state, err := w.characters.Store.HalloweenExchangeBalance(w.account, season)
	if err != nil {
		return nil, err
	}
	balance, err := protocol.HalloweenCoinUpdate(state.Coins)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{
		{"halloween_shop_limits", 1, protocol.CmdNPCShopLimits, w.halloweenExchangeLimits(state, w.halloweenExchangeWeek(now))},
		{"halloween_coin_balance", 0, 14, balance},
	}, nil
}

func (w *worldSession) exchangeHalloweenCoin(ctx context.Context, raw []byte, req protocol.NPCShopBuyRequest, now time.Time) ([]outboundPacket, uint16, error) {
	season, err := w.halloweenExchangeAvailable(now)
	if err != nil {
		return nil, 9, err
	}
	rule, ok := w.halloween.exchange[req.ItemTemplate]
	if !ok || req.ShopID != halloweenShopID || req.NPCID != halloweenShopNPC || req.TabIndex != 0 || len(raw) == 0 {
		return nil, 9, fmt.Errorf("Halloween exchange requires the source NPC, shop, tab and template")
	}
	def := loadNPCShopCatalog().Items[req.ItemTemplate]
	c := catalog.LootCatalog{
		Source: w.loot.Catalog.Source,
		Items: map[uint32]catalog.LootItem{
			req.ItemTemplate: shopCatalogLootEntry(w.loot.Catalog, w.loot.BagRules, req.ItemTemplate, def, 1),
		},
	}
	week := w.halloweenExchangeWeek(now)
	order := storage.HalloweenExchangeOrder{
		Template: req.ItemTemplate, Quantity: req.Quantity, UnitPrice: rule.Cost, Maximum: rule.Limit,
		Receipt: fmt.Sprintf("%x", sha256.Sum256(raw)),
	}
	switch rule.Period {
	case "weekly":
		order.Cycle = week
	case "accumulate":
		order.Cycle = "season"
	}
	var plan []outboundPacket
	code := uint16(9)
	saved, state, applied, err := w.characters.Store.CommitHalloweenExchange(ctx, w.account, w.role.ID, w.role.ConfigVersion, season, order,
		func(role storage.Character, remaining uint32) (json.RawMessage, error) {
			bag, err := inventory.ReadBag(role.State)
			if err != nil {
				return nil, err
			}
			bag, slot, err := bag.Add(c, w.loot.BagRules, req.ItemTemplate, req.Quantity)
			if err != nil {
				code = 10
				return nil, err
			}
			row, ok := findRowBySlot(bag.Rows(), slot)
			if !ok {
				return nil, fmt.Errorf("Halloween exchange item missing from committed bag")
			}
			ack, err := protocol.NPCShopBuySuccess(bag.Gold, 0, 0, 0, row,
				[]protocol.NPCShopMaterialUpdate{{Template: protocol.HalloweenCoinTemplate, Remaining: remaining}})
			if err != nil {
				return nil, err
			}
			out, err := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{row})
			if err != nil {
				return nil, err
			}
			coins, err := protocol.HalloweenCoinUpdate(remaining)
			if err != nil {
				return nil, err
			}
			plan = []outboundPacket{
				{"halloween_shop_buy_ack", 1, protocol.CmdNPCShopBuy, ack},
				{"halloween_shop_item_sync", 0, 14, out},
				{"halloween_coin_balance", 0, 14, coins},
			}
			return inventory.SaveBag(role.State, bag)
		})
	if err != nil {
		if errors.Is(err, storage.ErrHalloweenInsufficientCoins) {
			code = 4
		} else if errors.Is(err, storage.ErrHalloweenExchangeLimit) {
			code = 14
		}
		return nil, code, err
	}
	if !applied {
		return nil, 9, fmt.Errorf("duplicate Halloween exchange")
	}
	saved.WireID = w.role.WireID
	w.role = saved
	return append(plan, outboundPacket{"halloween_shop_limits", 1, protocol.CmdNPCShopLimits, w.halloweenExchangeLimits(state, week)}), 0, nil
}
