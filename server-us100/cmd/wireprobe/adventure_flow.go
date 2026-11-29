package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	adventureClubTable = "adventure_club_v224"

	// PVF etc/adventurersystem/adventurersystem2018.etc constants.
	adventureMaxLevel              uint32 = 50
	adventureExpRate                      = 0.30
	adventureHonorCrystalShopIdx   byte   = 0
	adventureCoinShopIdx           byte   = 3
	adventureHonorCrystalMaxPoints uint32 = 250
	adventureHonorCrystalExpUnit   uint32 = 15_000_000
	adventureCoinMaxPoints         uint32 = 10_000
	adventureCoinPerDungeonClear   uint32 = 20

	adventureCapsuleExpPerUnit uint64 = 58_457_475
	adventureCapsuleMaxCount   uint64 = 20
	adventureCapsuleGrantExp   uint64 = 5_000_000
	adventureCapsuleMinLevel   byte   = 50
	adventureCapsuleMaxLevel   byte   = 109
)

// Exact 1-indexed EXP table from PVF etc/adventurersystem/adventurersystem2018.etc
// [adventure exp table]: entry N is the EXP required to advance from level N-1 to N.
var adventureExpTable = [61]uint64{
	0, // unused index 0
	0,
	500_000_000,
	530_000_000,
	561_800_000,
	595_508_000,
	631_238_480,
	669_112_788,
	709_259_556,
	751_815_129,
	796_924_037,
	844_739_479,
	895_423_848,
	949_149_279,
	1_006_098_235,
	1_066_464_130,
	1_130_451_977,
	1_198_279_096,
	1_270_175_842,
	1_346_386_392,
	1_427_169_576,
	1_512_799_751,
	1_603_567_736,
	1_699_781_800,
	1_801_768_708,
	1_909_874_830,
	2_024_467_320,
	2_145_935_359,
	2_274_691_481,
	2_411_172_970,
	2_555_843_348,
	2_709_193_949,
	2_871_745_586,
	3_044_050_321,
	3_226_693_340,
	3_420_294_941,
	9_616_082_053,
	17_603_507_941,
	27_587_790_301,
	39_568_929_133,
	51_550_067_965,
	63_531_206_797,
	75_512_345_629,
	87_493_484_461,
	99_474_623_293,
	111_455_762_125,
	123_436_900_957,
	135_418_039_789,
	147_399_178_621,
	159_380_317_453,
	171_361_456_285,
	185_070_372_788,
	199_876_002_611,
	215_866_082_820,
	233_135_369_445,
	251_786_199_001,
	271_929_094_921,
	293_683_422_515,
	317_178_096_316,
	342_552_344_021,
	369_956_531_543,
}

type adventureShopItem struct {
	ItemTemplate uint32
	MinClubLevel uint32
	Cost         uint32
	MaxBuy       uint32
}

// Exact shop catalog from PVF etc/adventurersystem/adventurersystem2018.etc:
// Shop 0 = Honor Crystal (骁勇结晶), Shop 3 = Adventure Coin (冒险硬币).
var adventureShopCatalog = map[byte]map[uint32]adventureShopItem{
	adventureHonorCrystalShopIdx: {
		10327304: {ItemTemplate: 10327304, MinClubLevel: 2, Cost: 1, MaxBuy: 20},
		10327296: {ItemTemplate: 10327296, MinClubLevel: 4, Cost: 2, MaxBuy: 17},
		10327297: {ItemTemplate: 10327297, MinClubLevel: 8, Cost: 5, MaxBuy: 12},
		10327298: {ItemTemplate: 10327298, MinClubLevel: 12, Cost: 8, MaxBuy: 5},
		10327299: {ItemTemplate: 10327299, MinClubLevel: 20, Cost: 50, MaxBuy: 5},
		10327300: {ItemTemplate: 10327300, MinClubLevel: 25, Cost: 70, MaxBuy: 2},
		10327301: {ItemTemplate: 10327301, MinClubLevel: 15, Cost: 100, MaxBuy: 1},
		10327302: {ItemTemplate: 10327302, MinClubLevel: 20, Cost: 150, MaxBuy: 1},
		10327303: {ItemTemplate: 10327303, MinClubLevel: 25, Cost: 200, MaxBuy: 1},
		10327316: {ItemTemplate: 10327316, MinClubLevel: 10, Cost: 20, MaxBuy: 20},
	},
	adventureCoinShopIdx: {
		10316361: {ItemTemplate: 10316361, MinClubLevel: 1, Cost: 100, MaxBuy: 150},
		10332974: {ItemTemplate: 10332974, MinClubLevel: 1, Cost: 60, MaxBuy: 10},
		10327351: {ItemTemplate: 10327351, MinClubLevel: 1, Cost: 250, MaxBuy: 3},
		10327352: {ItemTemplate: 10327352, MinClubLevel: 1, Cost: 900, MaxBuy: 1},
		10332975: {ItemTemplate: 10332975, MinClubLevel: 10, Cost: 100, MaxBuy: 10},
		10332977: {ItemTemplate: 10332977, MinClubLevel: 10, Cost: 250, MaxBuy: 2},
		10327353: {ItemTemplate: 10327353, MinClubLevel: 10, Cost: 400, MaxBuy: 5},
		10332976: {ItemTemplate: 10332976, MinClubLevel: 10, Cost: 210, MaxBuy: 10},
		10327350: {ItemTemplate: 10327350, MinClubLevel: 10, Cost: 1200, MaxBuy: 3},
		10099775: {ItemTemplate: 10099775, MinClubLevel: 15, Cost: 250, MaxBuy: 3},
		10332973: {ItemTemplate: 10332973, MinClubLevel: 15, Cost: 400, MaxBuy: 3},
		10319284: {ItemTemplate: 10319284, MinClubLevel: 10, Cost: 100, MaxBuy: 5},
	},
}

var defaultWeeklyDungeonCols = [5]byte{27, 26, 19, 22, 24}

type persistedAdventureClub struct {
	Initialized          bool                            `json:"initialized"`
	ClubName             string                          `json:"club_name,omitempty"`
	ClubLevel            uint32                          `json:"club_level"`
	ClubExp              uint64                          `json:"club_exp"`
	HonorCrystals        uint32                          `json:"honor_crystals"`
	HonorCrystalExp      uint32                          `json:"honor_crystal_exp"`
	AdventureCoins       uint32                          `json:"adventure_coins"`
	AdventureCoinExp     uint32                          `json:"adventure_coin_exp"`
	MonthKey             string                          `json:"month_key,omitempty"`
	Purchases            map[uint32]uint32               `json:"purchases,omitempty"`
	Markers              [protocol.AdventureMarkerMaxSlots][3]byte `json:"markers,omitempty"`
	GrowthCapsuleExp     uint64                          `json:"growth_capsule_exp"`
	GrowthCapsuleClaimed uint32                          `json:"growth_capsule_claimed"`
	WeeklyDungeonCols    [5]byte                         `json:"weekly_dungeon_cols,omitempty"`
	SquadRaw             []byte                          `json:"squad_raw,omitempty"`
}

func isAdventureCommand(id uint16) bool {
	switch id {
	case protocol.CmdAdventureOverview,
		protocol.CmdAdventureShopBuy,
		protocol.CmdAdventureClubNameSet,
		protocol.CmdAdventureClubNameCheck,
		protocol.CmdAdventureCollectionQuery,
		protocol.CmdAdventureCollectionUpdate,
		protocol.CmdAdventureCollectionClear,
		protocol.CmdAdventureCapsuleClaim,
		protocol.CmdAdventureSpecialShopBuy,
		protocol.CmdAdventureSpecialShopQuery,
		protocol.CmdAdventureCharOrder,
		protocol.CmdAdventureWeeklyConfig,
		protocol.CmdSquadSave,
		protocol.CmdSquadQuery,
		protocol.CmdAdventureExpeditionSet,
		protocol.CmdAdventureExpeditionRun,
		protocol.CmdAdventureExpeditionAct,
		protocol.CmdAdventureExpeditionEnd,
		protocol.CmdAdventureExpeditionSync:
		return true
	}
	return false
}

func adventureClubKey(account int64) string {
	return strconv.FormatInt(account, 10)
}

// adventureMonthKey implements the Explorer Club monthly reset rule:
// resets on the 1st of every month at 06:00.
func adventureMonthKey(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	if now.Day() == 1 && now.Hour() < 6 {
		return now.AddDate(0, -1, 0).Format("2006-01")
	}
	return now.Format("2006-01")
}

func adventureNextLevelExp(level uint32) uint64 {
	if level >= adventureMaxLevel {
		return 0
	}
	next := int(level) + 1
	if next < 2 {
		next = 2
	}
	if next >= len(adventureExpTable) {
		return adventureExpTable[len(adventureExpTable)-1]
	}
	return adventureExpTable[next]
}

// addAdventureClubExp adds EXP to ClubLevel/ClubExp using the PVF per-level table.
func addAdventureClubExp(level uint32, exp, gain uint64) (uint32, uint64) {
	if level == 0 {
		level = 1
	}
	if level >= adventureMaxLevel {
		return adventureMaxLevel, 0
	}
	exp += gain
	for level < adventureMaxLevel {
		need := adventureNextLevelExp(level)
		if need == 0 || exp < need {
			break
		}
		exp -= need
		level++
	}
	if level >= adventureMaxLevel {
		return adventureMaxLevel, 0
	}
	return level, exp
}

func accountCreatedDateYYYYMMDD(store *storage.Store, account int64, now time.Time) uint32 {
	if store != nil {
		var acct struct {
			Created time.Time `json:"created_at"`
		}
		if ok, err := store.Database().Get("accounts", strconv.FormatInt(account, 10), &acct); err == nil && ok && !acct.Created.IsZero() {
			y, m, d := acct.Created.Date()
			return uint32(y*10000 + int(m)*100 + d)
		}
	}
	if now.IsZero() {
		now = time.Now()
	}
	y, m, d := now.Date()
	return uint32(y*10000 + int(m)*100 + d)
}

func buildAdventureCollection(ctx context.Context, store *storage.Store, account int64) ([]protocol.AdventureCollectionEntry, []storage.Character) {
	if store == nil {
		return nil, nil
	}
	chars, err := store.Characters(ctx, account)
	if err != nil || len(chars) == 0 {
		return nil, chars
	}
	type subKey struct {
		job  int8
		grow int8
	}
	best := make(map[subKey]protocol.AdventureCollectionEntry, len(chars))
	for _, ch := range chars {
		var st character.State
		_ = json.Unmarshal(ch.State, &st)
		lv := uint32(st.Level)
		if lv == 0 {
			lv = 1
		}
		entry := protocol.AdventureCollectionEntry{
			Job:       int8(ch.Profession),
			GrowType:  int8(st.Advancement),
			Level:     lv,
			CharID:    uint32(ch.ID),
			Name:      ch.Name,
			Awakening: st.Awakening,
			SubLevel:  uint16(lv),
		}
		k := subKey{job: entry.Job, grow: entry.GrowType}
		prev, exists := best[k]
		if !exists || entry.Level > prev.Level || (entry.Level == prev.Level && entry.CharID < prev.CharID) {
			best[k] = entry
		}
	}
	out := make([]protocol.AdventureCollectionEntry, 0, len(best))
	for _, e := range best {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Job != out[j].Job {
			return out[i].Job < out[j].Job
		}
		if out[i].GrowType != out[j].GrowType {
			return out[i].GrowType < out[j].GrowType
		}
		return out[i].CharID < out[j].CharID
	})
	return out, chars
}

// seedAdventureClubFromChars computes initial Explorer Club progress from
// existing characters on first initialization so pre-existing high-level
// accounts start with an authentic Club Level instead of Lv 1 / 0%.
func seedAdventureClubFromChars(chars []storage.Character) (level uint32, exp uint64, crystals uint32) {
	var totalExp uint64
	var maxLv byte
	for _, ch := range chars {
		var st character.State
		_ = json.Unmarshal(ch.State, &st)
		if st.Level > maxLv {
			maxLv = st.Level
		}
		if st.Level <= 1 {
			continue
		}
		// Cumulative historical club EXP contribution from levels 2..st.Level.
		// A single Lv.100 character contributes ~6.7B club EXP -> Club Lv 11.
		for lv := uint64(2); lv <= uint64(st.Level); lv++ {
			totalExp += lv * lv * 20_000
		}
	}
	level, exp = addAdventureClubExp(1, 0, totalExp)
	if maxLv >= 10 {
		crystals = uint32(maxLv) / 2
		if crystals > adventureHonorCrystalMaxPoints {
			crystals = adventureHonorCrystalMaxPoints
		}
	}
	return level, exp, crystals
}

func loadAdventureClub(ctx context.Context, store *storage.Store, account int64, now time.Time) (persistedAdventureClub, []protocol.AdventureCollectionEntry, error) {
	var st persistedAdventureClub
	if store == nil {
		st.ClubLevel = 1
		st.WeeklyDungeonCols = defaultWeeklyDungeonCols
		st.MonthKey = adventureMonthKey(now)
		return st, nil, nil
	}
	collection, chars := buildAdventureCollection(ctx, store, account)
	key := adventureClubKey(account)
	ok, err := store.Database().Get(adventureClubTable, key, &st)
	if err != nil {
		return st, collection, err
	}
	dirty := false
	if !ok || !st.Initialized {
		lvl, exp, crystals := seedAdventureClubFromChars(chars)
		st.Initialized = true
		st.ClubLevel = lvl
		st.ClubExp = exp
		st.HonorCrystals = crystals
		st.WeeklyDungeonCols = defaultWeeklyDungeonCols
		st.MonthKey = adventureMonthKey(now)
		for i := 0; i < protocol.AdventureMarkerMaxSlots; i++ {
			st.Markers[i] = [3]byte{byte(i), 0, 0}
		}
		dirty = true
	}
	if st.ClubLevel == 0 {
		st.ClubLevel = 1
		dirty = true
	}
	if st.WeeklyDungeonCols == ([5]byte{}) {
		st.WeeklyDungeonCols = defaultWeeklyDungeonCols
		dirty = true
	}
	curMonth := adventureMonthKey(now)
	if st.MonthKey != curMonth {
		st.MonthKey = curMonth
		st.Purchases = nil
		st.AdventureCoins = 0
		st.AdventureCoinExp = 0
		dirty = true
	}
	if dirty {
		if err := saveAdventureClub(store, account, st); err != nil {
			return st, collection, err
		}
	}
	return st, collection, nil
}

func saveAdventureClub(store *storage.Store, account int64, st persistedAdventureClub) error {
	if store == nil {
		return nil
	}
	return store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put(adventureClubTable, adventureClubKey(account), st)
	})
}

func buildAdventureOverviewPayload(store *storage.Store, account int64, actorID uint16, st persistedAdventureClub, collection []protocol.AdventureCollectionEntry, now time.Time) protocol.AdventureOverview {
	purchases := make([]protocol.AdventureShopPurchase, 0, len(st.Purchases))
	for tpl, cnt := range st.Purchases {
		if tpl == 0 || cnt == 0 {
			continue
		}
		purchases = append(purchases, protocol.AdventureShopPurchase{
			ItemTemplate: tpl,
			BoughtCount:  cnt,
		})
	}
	sort.Slice(purchases, func(i, j int) bool {
		return purchases[i].ItemTemplate < purchases[j].ItemTemplate
	})

	var shops [protocol.AdventureShopSlotCount]protocol.AdventureShopBalance
	shops[adventureHonorCrystalShopIdx] = protocol.AdventureShopBalance{
		Points: st.HonorCrystals,
		Exp:    st.HonorCrystalExp,
	}
	shops[adventureCoinShopIdx] = protocol.AdventureShopBalance{
		Points: st.AdventureCoins,
		Exp:    st.AdventureCoinExp,
	}

	return protocol.AdventureOverview{
		ActorID:              actorID,
		CreatedDate:          accountCreatedDateYYYYMMDD(store, account, now),
		ClubName:             st.ClubName,
		ClubLevel:            st.ClubLevel,
		ClubExp:              st.ClubExp,
		Collection:           collection,
		Shops:                shops,
		Purchases:            purchases,
		Markers:              st.Markers,
		GrowthCapsuleExp:     st.GrowthCapsuleExp,
		GrowthCapsuleClaimed: st.GrowthCapsuleClaimed,
	}
}

// adventurePacketsOnEntry emits NOTI 1331 (full Explorer Club restore) and
// NOTI 1884 (Adventure Special Shop state) on world entry so Explorer Club
// passive bonuses, level, shop balances, and collection are immediately active.
func adventurePacketsOnEntry(store *storage.Store, account int64, actorID uint16, now time.Time) []outboundPacket {
	if store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, collection, err := loadAdventureClub(ctx, store, account, now)
	if err != nil {
		return nil
	}
	overview := buildAdventureOverviewPayload(store, account, actorID, st, collection, now)
	return []outboundPacket{
		{
			Name:    "adventure_overview_restored",
			Kind:    0,
			ID:      protocol.NotiAdventureOverview,
			Payload: protocol.AdventureOverviewBody(overview),
		},
		{
			Name:    "adventure_special_shop_restored",
			Kind:    0,
			ID:      protocol.NotiAdventureSpecialShop,
			Payload: protocol.AdventureSpecialShopState(false, 0, nil),
		},
	}
}

func (w *worldSession) deliverAdventureShopItem(ctx context.Context, template, amount uint32, now time.Time) ([]outboundPacket, error) {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("missing character or loot service")
	}
	eventKey := fmt.Sprintf("adventure_shop_buy:%d:%d:%d", template, amount, now.UnixNano())
	saved, _, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "adventure_shop_buy", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case inventory.IsAvatarTemplate(template):
			ids := make([]uint32, amount)
			for i := range ids {
				ids[i] = template
			}
			bag, _, err = bag.AddAvatars(ids)
		case inventory.IsCreatureTemplate(template):
			ids := make([]uint32, amount)
			for i := range ids {
				ids[i] = template
			}
			bag, _, err = bag.AddCreatures(ids)
		case inventory.IsCreatureArtifactTemplate(template):
			ids := make([]uint32, amount)
			for i := range ids {
				ids[i] = template
			}
			bag, _, err = bag.AddCreatureArtifacts(ids)
		case inventory.IsCreatureStackableTemplate(template):
			bag, _, err = bag.AddCreatureItems(template, amount)
		case inventory.IsInsigniaTemplate(template):
			ids := make([]uint32, amount)
			for i := range ids {
				ids[i] = template
			}
			bag, _, err = bag.AddInsignias(ids)
		case inventory.IsFlagGemTemplate(template):
			bag, _, err = bag.AddGems(template, amount)
		case inventory.IsTalismanTemplate(template):
			ids := make([]uint32, amount)
			for i := range ids {
				ids[i] = template
			}
			bag, _, err = bag.AddTalismans(ids)
		case inventory.IsRuneTemplate(template):
			bag, _, err = bag.AddRunes(template, amount)
		case inventory.IsKnownOrdinaryEquipment(template):
			bag, _, err = bag.AddRawEquipment(w.loot.BagRules.EquipmentSlots, template, inventory.OrdinaryEquipmentDurability(template), amount)
		default:
			local := catalog.LootCatalog{
				Source: w.loot.Catalog.Source,
				Items: map[uint32]catalog.LootItem{
					template: localCatalogEntry(w.loot.Catalog, template, amount),
				},
			}
			bag, _, err = bag.Add(local, w.loot.BagRules, template, amount)
		}
		if err != nil {
			return nil, nil, err
		}
		nextState, err := inventory.SaveBag(current.State, bag)
		if err != nil {
			return nil, nil, err
		}
		receipt, err := json.Marshal(map[string]any{"template": template, "amount": amount})
		return nextState, receipt, err
	})
	if err != nil {
		return nil, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	var out []outboundPacket
	if bag, err := inventory.ReadBag(saved.State); err == nil {
		if upd, err := protocol.US224InventoryUpdate(bag.Rows()); err == nil {
			out = append(out, outboundPacket{"adventure_shop_inventory", 0, 14, upd})
		}
		if inventory.IsAvatarTemplate(template) {
			if avInv, err := protocol.US224AvatarRestore(inventory.AvatarBagCapacity, bag.AvatarRows()); err == nil {
				out = append(out, outboundPacket{"adventure_shop_avatars", 0, 13, avInv})
			}
		}
		if inventory.IsCreatureTemplate(template) || inventory.IsCreatureArtifactTemplate(template) || inventory.IsCreatureStackableTemplate(template) {
			if entries := bag.CreatureInfoEntries(); len(entries) > 0 {
				out = append(out, outboundPacket{"adventure_shop_creature_info", 0, protocol.NotiCreatureInfo, protocol.CreatureInfoList(entries)})
			}
			if crInv, err := protocol.US224CreatureRestore(bag.CreatureRows()); err == nil {
				out = append(out, outboundPacket{"adventure_shop_creatures", 0, 13, crInv})
			}
		}
		if inventory.IsInsigniaTemplate(template) || inventory.IsFlagGemTemplate(template) {
			if insInv, err := protocol.US224InsigniaRestore(bag.InsigniaRows()); err == nil {
				out = append(out, outboundPacket{"adventure_shop_insignias", 0, 13, insInv})
			}
		}
		if inventory.IsTalismanTemplate(template) || inventory.IsRuneTemplate(template) {
			if talInv, err := protocol.US224TalismanRestore(bag.TalismanRows()); err == nil {
				out = append(out, outboundPacket{"adventure_shop_talismans", 0, 13, talInv})
			}
		}
	}
	return out, nil
}

func adventureRefusal(code uint16) []byte {
	return []byte{0, byte(code), byte(code >> 8)}
}

func (w *worldSession) handleAdventureCommand(ctx context.Context, cmdID uint16, plaintext []byte, now time.Time) ([]outboundPacket, map[string]any, error) {
	if w == nil || w.characters == nil || w.role.ID == 0 {
		return nil, nil, fmt.Errorf("no active character")
	}
	store := w.characters.Store
	st, collection, err := loadAdventureClub(ctx, store, w.account, now)
	if err != nil {
		return nil, nil, err
	}

	switch cmdID {
	case protocol.CmdAdventureOverview:
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, st, collection, now)
		ack := protocol.AdventureOverviewAck(overview)
		return []outboundPacket{
				{Name: "adventure_overview_ack", Kind: 1, ID: protocol.CmdAdventureOverview, Payload: ack},
				{Name: "adventure_special_shop_sync", Kind: 0, ID: protocol.NotiAdventureSpecialShop, Payload: protocol.AdventureSpecialShopState(false, 0, nil)},
			}, map[string]any{
				"club_level":     st.ClubLevel,
				"honor_crystals": st.HonorCrystals,
				"coins":          st.AdventureCoins,
				"collection":     len(collection),
				"bytes":          len(ack),
			}, nil

	case protocol.CmdAdventureShopBuy:
		shopIdx, itemID, count, err := protocol.DecodeAdventureShopBuy(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(3)}},
				map[string]any{"reason": err.Error()}, nil
		}
		if count == 0 {
			count = 1
		}
		shopItems, ok := adventureShopCatalog[shopIdx]
		if !ok {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "unknown shop", "shop": shopIdx, "item": itemID}, nil
		}
		item, ok := shopItems[itemID]
		if !ok {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "unknown shop item", "shop": shopIdx, "item": itemID}, nil
		}
		if st.ClubLevel < item.MinClubLevel {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(4)}},
				map[string]any{"reason": "club level too low", "have": st.ClubLevel, "need": item.MinClubLevel, "item": itemID}, nil
		}
		if st.Purchases == nil {
			st.Purchases = map[uint32]uint32{}
		}
		bought := st.Purchases[itemID]
		if uint64(bought)+uint64(count) > uint64(item.MaxBuy) {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(5)}},
				map[string]any{"reason": "monthly purchase limit reached", "bought": bought, "count": count, "max": item.MaxBuy, "item": itemID}, nil
		}
		totalCost := uint64(item.Cost) * uint64(count)
		switch shopIdx {
		case adventureHonorCrystalShopIdx:
			if uint64(st.HonorCrystals) < totalCost {
				return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(6)}},
					map[string]any{"reason": "insufficient honor crystals", "have": st.HonorCrystals, "cost": totalCost}, nil
			}
		case adventureCoinShopIdx:
			if uint64(st.AdventureCoins) < totalCost {
				return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(6)}},
					map[string]any{"reason": "insufficient adventure coins", "have": st.AdventureCoins, "cost": totalCost}, nil
			}
		}

		bagPackets, err := w.deliverAdventureShopItem(ctx, itemID, count, now)
		if err != nil {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(7)}},
				map[string]any{"reason": err.Error(), "item": itemID}, nil
		}
		switch shopIdx {
		case adventureHonorCrystalShopIdx:
			st.HonorCrystals -= uint32(totalCost)
		case adventureCoinShopIdx:
			st.AdventureCoins -= uint32(totalCost)
		}
		st.Purchases[itemID] = bought + count
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, st, collection, now)
		plan := make([]outboundPacket, 0, len(bagPackets)+2)
		plan = append(plan, bagPackets...)
		plan = append(plan,
			outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			outboundPacket{Name: "adventure_shop_buy_ack", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: []byte{1}},
		)
		return plan, map[string]any{
			"shop":           shopIdx,
			"item":           itemID,
			"count":          count,
			"cost":           totalCost,
			"bought":         st.Purchases[itemID],
			"honor_crystals": st.HonorCrystals,
			"coins":          st.AdventureCoins,
		}, nil

	case protocol.CmdAdventureClubNameSet:
		name, err := protocol.DecodeAdventureClubNameSet(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_club_name_refused", Kind: 1, ID: protocol.CmdAdventureClubNameSet, Payload: adventureRefusal(1)}},
				map[string]any{"reason": err.Error()}, nil
		}
		name = strings.TrimSpace(name)
		if len(name) == 0 || len(name) > 16 {
			return []outboundPacket{{Name: "adventure_club_name_refused", Kind: 1, ID: protocol.CmdAdventureClubNameSet, Payload: adventureRefusal(2)}},
				map[string]any{"reason": "invalid club name length", "len": len(name)}, nil
		}
		st.ClubName = name
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, st, collection, now)
		return []outboundPacket{
			{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			{Name: "adventure_club_name_ack", Kind: 1, ID: protocol.CmdAdventureClubNameSet, Payload: protocol.AdventureClubNameAck(name)},
		}, map[string]any{"club_name": name}, nil

	case protocol.CmdAdventureClubNameCheck:
		name, err := protocol.DecodeAdventureClubNameCheck(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_club_name_check_refused", Kind: 1, ID: protocol.CmdAdventureClubNameCheck, Payload: adventureRefusal(1)}},
				map[string]any{"reason": err.Error()}, nil
		}
		name = strings.TrimSpace(name)
		if len(name) == 0 || len(name) > 16 {
			return []outboundPacket{{Name: "adventure_club_name_check_refused", Kind: 1, ID: protocol.CmdAdventureClubNameCheck, Payload: adventureRefusal(2)}},
				map[string]any{"reason": "invalid club name length", "len": len(name)}, nil
		}
		st.ClubName = name
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, st, collection, now)
		return []outboundPacket{
			{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			{Name: "adventure_club_name_check_ack", Kind: 1, ID: protocol.CmdAdventureClubNameCheck, Payload: protocol.AdventureClubNameCheckAck(name, 1)},
		}, map[string]any{"club_name": name}, nil

	case protocol.CmdAdventureCollectionQuery:
		reqGroup, _, _ := protocol.DecodeAdventureCollectionQuery(plaintext)
		byJob := make(map[byte][]protocol.AdventureCollectionEntry)
		for _, e := range collection {
			j := byte(e.Job)
			byJob[j] = append(byJob[j], e)
		}
		groups := make([]protocol.AdventureCollectionGroup, 0, len(byJob))
		if reqGroup != 0xff && len(byJob[reqGroup]) > 0 {
			groups = append(groups, protocol.AdventureCollectionGroup{
				GroupID: reqGroup,
				Entries: byJob[reqGroup],
			})
		} else {
			keys := make([]int, 0, len(byJob))
			for j := range byJob {
				keys = append(keys, int(j))
			}
			sort.Ints(keys)
			for _, j := range keys {
				groups = append(groups, protocol.AdventureCollectionGroup{
					GroupID: byte(j),
					Entries: byJob[byte(j)],
				})
			}
		}
		return []outboundPacket{
			{Name: "adventure_collection_query_ack", Kind: 1, ID: protocol.CmdAdventureCollectionQuery, Payload: protocol.AdventureCollectionQueryAck(groups)},
		}, map[string]any{"group": reqGroup, "groups": len(groups)}, nil

	case protocol.CmdAdventureCollectionUpdate:
		group, charID, slot, flag, err := protocol.DecodeAdventureCollectionUpdate(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_collection_update_refused", Kind: 1, ID: protocol.CmdAdventureCollectionUpdate, Payload: adventureRefusal(1)}},
				map[string]any{"reason": err.Error()}, nil
		}
		var chosen protocol.AdventureCollectionEntry
		for _, e := range collection {
			if e.CharID == charID {
				chosen = e
				break
			}
		}
		if chosen.CharID == 0 && len(collection) > 0 {
			chosen = collection[0]
		}
		marker := [3]byte{slot, group, flag}
		if int(slot) < protocol.AdventureMarkerMaxSlots {
			st.Markers[slot] = marker
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, st, collection, now)
		return []outboundPacket{
			{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			{Name: "adventure_collection_update_ack", Kind: 1, ID: protocol.CmdAdventureCollectionUpdate, Payload: protocol.AdventureCollectionUpdateAck(marker, chosen)},
		}, map[string]any{"group": group, "char_id": charID, "slot": slot}, nil

	case protocol.CmdAdventureCollectionClear:
		group, slot, err := protocol.DecodeAdventureCollectionClear(plaintext)
		if err == nil && int(slot) < protocol.AdventureMarkerMaxSlots {
			st.Markers[slot] = [3]byte{slot, 0, 0}
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, st, collection, now)
		return []outboundPacket{
			{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			{Name: "adventure_collection_clear_ack", Kind: 1, ID: protocol.CmdAdventureCollectionClear, Payload: []byte{1}},
		}, map[string]any{"group": group, "slot": slot}, nil

	case protocol.CmdAdventureCapsuleClaim:
		count, err := protocol.DecodeAdventureCapsuleClaim(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_capsule_refused", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: adventureRefusal(3)}},
				map[string]any{"reason": err.Error()}, nil
		}
		if count == 0 {
			count = 1
		}
		if w.level < adventureCapsuleMinLevel || w.level > adventureCapsuleMaxLevel {
			return []outboundPacket{{Name: "adventure_capsule_refused", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: adventureRefusal(4)}},
				map[string]any{"reason": "character level out of capsule range", "level": w.level}, nil
		}
		avail := st.GrowthCapsuleExp / adventureCapsuleExpPerUnit
		if uint64(count) > avail {
			return []outboundPacket{{Name: "adventure_capsule_refused", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: adventureRefusal(5)}},
				map[string]any{"reason": "insufficient growth capsules", "have": avail, "want": count}, nil
		}
		gainExp := uint64(count) * adventureCapsuleGrantExp
		var expNoti []byte
		if w.progression != nil {
			eventKey := fmt.Sprintf("adventure_capsule_claim:%d:%d", count, now.UnixNano())
			saved, _, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "adventure_capsule_claim", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
				updated, adv, err := w.progression.ApplyGain(current, gainExp)
				if err != nil {
					return nil, nil, err
				}
				receipt, err := json.Marshal(map[string]any{"capsules": count, "gain": gainExp, "level": adv.Level, "exp": adv.Experience})
				return updated.State, receipt, err
			})
			if err != nil {
				return []outboundPacket{{Name: "adventure_capsule_refused", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: adventureRefusal(6)}},
					map[string]any{"reason": err.Error()}, nil
			}
			saved.WireID = w.role.WireID
			if payload, perr := character.ExperiencePayload(saved); perr == nil {
				expNoti = payload
				w.level = payload[0]
			}
			w.role = saved
		}
		st.GrowthCapsuleExp -= uint64(count) * adventureCapsuleExpPerUnit
		st.GrowthCapsuleClaimed += uint32(count)
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, st, collection, now)
		plan := make([]outboundPacket, 0, 4)
		if expNoti != nil {
			plan = append(plan, outboundPacket{Name: "adventure_capsule_experience", Kind: 0, ID: 37, Payload: expNoti})
		}
		plan = append(plan,
			outboundPacket{
				Name: "adventure_level_exp_updated",
				Kind: 0,
				ID:   protocol.NotiAdventureLevelExp,
				Payload: protocol.AdventureLevelExpUpdate(
					w.role.WireID, st.ClubLevel, st.ClubExp, adventureNextLevelExp(st.ClubLevel),
					st.GrowthCapsuleExp, st.GrowthCapsuleClaimed, [4]byte{},
				),
			},
			outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			outboundPacket{Name: "adventure_capsule_claim_ack", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: []byte{1}},
		)
		return plan, map[string]any{"capsules": count, "gain_exp": gainExp, "remaining_capsule_exp": st.GrowthCapsuleExp}, nil

	case protocol.CmdAdventureSpecialShopQuery:
		return []outboundPacket{
			{Name: "adventure_special_shop_query_ack", Kind: 1, ID: protocol.CmdAdventureSpecialShopQuery, Payload: []byte{1}},
			{Name: "adventure_special_shop_sync", Kind: 0, ID: protocol.NotiAdventureSpecialShop, Payload: protocol.AdventureSpecialShopState(false, 0, nil)},
		}, map[string]any{"enabled": false}, nil

	case protocol.CmdAdventureSpecialShopBuy:
		itemID, _ := protocol.DecodeAdventureSpecialShopBuy(plaintext)
		return []outboundPacket{
			{Name: "adventure_special_shop_buy_ack", Kind: 1, ID: protocol.CmdAdventureSpecialShopBuy, Payload: []byte{1}},
			{Name: "adventure_special_shop_sync", Kind: 0, ID: protocol.NotiAdventureSpecialShop, Payload: protocol.AdventureSpecialShopState(false, 0, nil)},
		}, map[string]any{"item": itemID}, nil

	case protocol.CmdAdventureCharOrder:
		return []outboundPacket{
			{Name: "adventure_char_order_ack", Kind: 1, ID: protocol.CmdAdventureCharOrder, Payload: []byte{1}},
		}, map[string]any{"bytes": len(plaintext)}, nil

	case protocol.CmdAdventureWeeklyConfig:
		if cols, err := protocol.DecodeAdventureWeeklyConfig(plaintext); err == nil {
			st.WeeklyDungeonCols = cols
			_ = saveAdventureClub(store, w.account, st)
			return nil, map[string]any{"weekly_cols": cols}, nil
		}
		return nil, map[string]any{"bytes": len(plaintext)}, nil

	case protocol.CmdSquadQuery:
		return []outboundPacket{
			{Name: "adventure_squad_query_ack", Kind: 1, ID: protocol.CmdSquadQuery, Payload: []byte{1}},
			{Name: "adventure_squad_sync", Kind: 0, ID: protocol.NotiSquadSync, Payload: protocol.SquadSyncPayload(nil, nil)},
		}, map[string]any{}, nil

	case protocol.CmdSquadSave:
		st.SquadRaw = append([]byte(nil), plaintext...)
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		return []outboundPacket{
			{Name: "adventure_squad_save_ack", Kind: 1, ID: protocol.CmdSquadSave, Payload: []byte{1}},
			{Name: "adventure_squad_sync", Kind: 0, ID: protocol.NotiSquadSync, Payload: protocol.SquadSyncPayload(nil, nil)},
		}, map[string]any{"bytes": len(plaintext)}, nil

	case protocol.CmdAdventureExpeditionSet:
		return []outboundPacket{
			{Name: "adventure_expedition_set_ack", Kind: 1, ID: protocol.CmdAdventureExpeditionSet, Payload: adventureRefusal(1)},
		}, map[string]any{"bytes": len(plaintext)}, nil

	case protocol.CmdAdventureExpeditionRun:
		return []outboundPacket{
			{Name: "adventure_expedition_run_ack", Kind: 1, ID: protocol.CmdAdventureExpeditionRun, Payload: protocol.AdventureExpeditionRunAck(0)},
		}, map[string]any{"bytes": len(plaintext)}, nil

	case protocol.CmdAdventureExpeditionAct:
		return []outboundPacket{
			{Name: "adventure_expedition_act_ack", Kind: 1, ID: protocol.CmdAdventureExpeditionAct, Payload: []byte{1}},
		}, map[string]any{"bytes": len(plaintext)}, nil

	case protocol.CmdAdventureExpeditionEnd:
		return []outboundPacket{
			{Name: "adventure_expedition_end_ack", Kind: 1, ID: protocol.CmdAdventureExpeditionEnd, Payload: []byte{1}},
		}, map[string]any{"bytes": len(plaintext)}, nil

	case protocol.CmdAdventureExpeditionSync:
		return []outboundPacket{
			{Name: "adventure_expedition_sync_ack", Kind: 1, ID: protocol.CmdAdventureExpeditionSync, Payload: protocol.AdventureExpeditionSyncAck(0)},
		}, map[string]any{"bytes": len(plaintext)}, nil
	}
	return nil, nil, nil
}

// onAdventureDungeonClear awards Explorer Club EXP (30% of clear EXP),
// Honor Crystal EXP (15M per crystal, max 250), Adventure Coins (+20/clear, max 10,000),
// and Growth Capsule EXP (for Lv.100+ characters, 58,457,475/capsule, max 20).
func (w *worldSession) onAdventureDungeonClear(ctx context.Context, clearExp uint64, now time.Time) []outboundPacket {
	if w == nil || w.characters == nil || w.role.ID == 0 {
		return nil
	}
	store := w.characters.Store
	st, collection, err := loadAdventureClub(ctx, store, w.account, now)
	if err != nil {
		return nil
	}

	clubGain := uint64(float64(clearExp) * adventureExpRate)
	if clubGain < 1_000_000 {
		clubGain = 1_000_000
	}
	st.ClubLevel, st.ClubExp = addAdventureClubExp(st.ClubLevel, st.ClubExp, clubGain)

	var out []outboundPacket

	// Honor Crystal EXP accumulation (Shop 0: 15,000,000 EXP -> +1 crystal, cap 250).
	crystalExpGain := clearExp
	if crystalExpGain < 1_500_000 {
		crystalExpGain = 1_500_000
	}
	oldCrystals := st.HonorCrystals
	if st.HonorCrystals < adventureHonorCrystalMaxPoints {
		total := uint64(st.HonorCrystalExp) + crystalExpGain
		earned := total / uint64(adventureHonorCrystalExpUnit)
		rem := total % uint64(adventureHonorCrystalExpUnit)
		if uint64(st.HonorCrystals)+earned >= uint64(adventureHonorCrystalMaxPoints) {
			st.HonorCrystals = adventureHonorCrystalMaxPoints
			st.HonorCrystalExp = 0
		} else {
			st.HonorCrystals += uint32(earned)
			st.HonorCrystalExp = uint32(rem)
		}
	}
	if st.HonorCrystals > oldCrystals {
		out = append(out, outboundPacket{
			Name:    "adventure_honor_crystal_toast",
			Kind:    0,
			ID:      protocol.NotiAdventureShopToast,
			Payload: protocol.AdventureShopToast(oldCrystals, st.HonorCrystals, adventureHonorCrystalShopIdx),
		})
	}

	// Adventure Coin reward per clear (Shop 3: +20 coins, cap 10,000).
	oldCoins := st.AdventureCoins
	if st.AdventureCoins < adventureCoinMaxPoints {
		nextCoins := st.AdventureCoins + adventureCoinPerDungeonClear
		if nextCoins > adventureCoinMaxPoints {
			nextCoins = adventureCoinMaxPoints
		}
		st.AdventureCoins = nextCoins
	}
	if st.AdventureCoins > oldCoins {
		out = append(out, outboundPacket{
			Name:    "adventure_coin_toast",
			Kind:    0,
			ID:      protocol.NotiAdventureShopToast,
			Payload: protocol.AdventureShopToast(oldCoins, st.AdventureCoins, adventureCoinShopIdx),
		})
	}

	// Growth Capsule accumulation on Lv.100+ characters (58,457,475 EXP per capsule, max 20).
	if w.level >= 100 {
		capGain := clearExp
		if capGain < 2_000_000 {
			capGain = 2_000_000
		}
		maxCapExp := adventureCapsuleExpPerUnit * adventureCapsuleMaxCount
		if st.GrowthCapsuleExp+capGain > maxCapExp {
			st.GrowthCapsuleExp = maxCapExp
		} else {
			st.GrowthCapsuleExp += capGain
		}
	}

	if err := saveAdventureClub(store, w.account, st); err != nil {
		return nil
	}

	overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, st, collection, now)
	out = append(out,
		outboundPacket{
			Name: "adventure_level_exp_updated",
			Kind: 0,
			ID:   protocol.NotiAdventureLevelExp,
			Payload: protocol.AdventureLevelExpUpdate(
				w.role.WireID, st.ClubLevel, st.ClubExp, adventureNextLevelExp(st.ClubLevel),
				st.GrowthCapsuleExp, st.GrowthCapsuleClaimed, [4]byte{},
			),
		},
		outboundPacket{
			Name:    "adventure_overview_updated",
			Kind:    0,
			ID:      protocol.NotiAdventureOverview,
			Payload: protocol.AdventureOverviewBody(overview),
		},
	)
	return out
}
