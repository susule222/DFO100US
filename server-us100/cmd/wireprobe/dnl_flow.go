package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/quest"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"
)

var (
	dnlLocksMu sync.Mutex
	dnlLocks   = map[int64]*sync.Mutex{}
)

func dnlAccountLock(account int64) *sync.Mutex {
	dnlLocksMu.Lock()
	defer dnlLocksMu.Unlock()
	mu := dnlLocks[account]
	if mu == nil {
		mu = &sync.Mutex{}
		dnlLocks[account] = mu
	}
	return mu
}

const (
	dnlAhYiNPCID  uint32 = 400001302 // 先锋步枪 阿伊
	dnlBBNPCID    uint32 = 400001303
	dnlCelynNPCID uint32 = 400001304

	dnlLandmarkBuildingID uint32 = 5 // verified in DFO_unpacked.exe (0x1409abdba, 0x140994f12)

	defaultDNLPlayPoints  uint32 = 100
	dnlMaxDecorations            = 30
	dnlMaxDailyNPCDonates byte   = 5
	dnlMaxDailyLikes      uint32 = 20
	dnlMaxDailyGathers    uint32 = 50
	dnlLikeRewardItem     uint32 = 10333149
	dnlPrayerSealCost     uint32 = 150
	dnlMissionRewardItem  uint32 = 10335324
)

var dnlTutorialRewards = []eventRewardItem{
	{Template: protocol.DNLSealTemplate, Count: 120},
	{Template: 10333147, Count: 1},
	{Template: 10333134, Count: 1},
}

var defaultDNLFishRewards = []uint32{
	10332531, 10332532, 10332534, 10332535, 10332536, 10332537, 10332538,
}

type dnlNPCState struct {
	NPCID        uint32 `json:"npc_id"`
	Level        byte   `json:"level"`
	Intimacy     uint16 `json:"intimacy"`
	DailyDonate  byte   `json:"daily_donate"`
	Greeted      byte   `json:"greeted"`
	Unlocked     byte   `json:"unlocked"`
	Subs         []byte `json:"subs,omitempty"`
	TutorialStep byte   `json:"tutorial_step"`
}

type dnlFarmSlotState struct {
	FieldA   byte   `json:"field_a"`
	FieldB   byte   `json:"field_b"`
	Occupied byte   `json:"occupied"`
	SeedID   uint32 `json:"seed_id,omitempty"`
}

type dnlFarmCropState struct {
	SeedID   uint32 `json:"seed_id"`
	FinishAt uint32 `json:"finish_at"`
	Watered  byte   `json:"watered,omitempty"`
}

type dnlSlotItem struct {
	ItemID uint32 `json:"id"`
	Count  uint32 `json:"c"`
}

type persistedDNLState struct {
	TownLevel         uint32                      `json:"town_level"`
	SealPoints        uint32                      `json:"seal_points"`
	PlayPoints        uint32                      `json:"play_points"`
	PlayPointsInit    bool                        `json:"play_points_init"`
	StorageTier       byte                        `json:"storage_tier"`
	BGID              uint32                      `json:"bg_id"`
	TileID            uint32                      `json:"tile_id"`
	Skin3ID           uint32                      `json:"skin3_id"`
	UnlockedBGs       []byte                      `json:"unlocked_bgs,omitempty"`
	UnlockedTiles     []byte                      `json:"unlocked_tiles,omitempty"`
	UnlockedWeathers  []byte                      `json:"unlocked_weathers,omitempty"`
	Buildings         []protocol.DNLBuilding      `json:"buildings,omitempty"`
	BuildingLevels    map[uint32]uint32           `json:"building_levels,omitempty"`
	Decos             []protocol.DNLDeco          `json:"decos,omitempty"`
	UnlockedBlocks    []byte                      `json:"unlocked_blocks,omitempty"`
	ClearedObstacles  []byte                      `json:"cleared_obstacles,omitempty"`
	FarmTier          byte                        `json:"farm_tier"`
	FarmSlots         []dnlFarmSlotState          `json:"farm_slots,omitempty"`
	FarmCrops         map[uint32]dnlFarmCropState `json:"farm_crops,omitempty"`
	BagItems          map[uint32]uint32           `json:"bag_items,omitempty"`
	StorageSlots      map[byte]dnlSlotItem        `json:"storage_slots,omitempty"`
	Recipes           []uint32                    `json:"recipes,omitempty"`
	NPCs              []dnlNPCState               `json:"npcs"`
	Missions          []protocol.DNLMission       `json:"missions"`
	TutorialStep      uint32                      `json:"tutorial_step"`
	TutorialRewarded  bool                        `json:"tutorial_rewarded"`
	MigrateSeq        uint32                      `json:"migrate_seq,omitempty"`
	LastDailyReset    string                      `json:"last_daily_reset,omitempty"`
	DailyLikes        uint32                      `json:"daily_likes,omitempty"`
	DailyLikedTargets []uint16                    `json:"daily_liked_targets,omitempty"`
	DailySkillUses    map[uint32]uint32           `json:"daily_skill_uses,omitempty"`
	DailyGatherCount  uint32                      `json:"daily_gather_count,omitempty"`
	PeaceBuffActive   bool                        `json:"peace_buff_active,omitempty"`
	PeaceBuffAt       int64                       `json:"peace_buff_at,omitempty"`
	MissionCycle      uint32                      `json:"mission_cycle,omitempty"`
	PrayerBuff        uint32                      `json:"prayer_buff,omitempty"`
	LandmarkMsg       string                      `json:"landmark_msg,omitempty"`
}

func dnlAccountStateKey(account int64) string {
	return fmt.Sprintf("dnl_acct_%d", account)
}

func dnlLegacyCharStateKey(account, charID int64) string {
	return fmt.Sprintf("dnl_char_%d_%d", account, charID)
}

func defaultDNLState() persistedDNLState {
	return persistedDNLState{
		TownLevel:      1,
		SealPoints:     500,
		PlayPoints:     defaultDNLPlayPoints,
		PlayPointsInit: true,
		BGID:           0xffff,
		TileID:         0xffff,
		Skin3ID:        0xffff,
		UnlockedBlocks: []byte{0},
		FarmTier:       1,
		BuildingLevels: map[uint32]uint32{},
		FarmCrops:      map[uint32]dnlFarmCropState{},
		BagItems:       map[uint32]uint32{},
		StorageSlots:   map[byte]dnlSlotItem{},
		NPCs: []dnlNPCState{
			{NPCID: dnlAhYiNPCID, Level: 1, Intimacy: 0, Unlocked: 1, Subs: []byte{0}, TutorialStep: 0},
			{NPCID: dnlBBNPCID, Level: 1, Intimacy: 0, Unlocked: 1, Subs: []byte{0}, TutorialStep: 0},
			{NPCID: dnlCelynNPCID, Level: 1, Intimacy: 0, Unlocked: 1, Subs: []byte{0}, TutorialStep: 0},
		},
		Missions: []protocol.DNLMission{
			{ID: 21, Progress: 0, Target: 1, Rewarded: 0},
			{ID: 22, Progress: 0, Target: 1, Rewarded: 0},
			{ID: 23, Progress: 0, Target: 1, Rewarded: 0},
		},
		LastDailyReset: time.Now().UTC().Format("2006-01-02"),
	}
}

func normalizeDNLState(st *persistedDNLState) {
	if st.TownLevel == 0 {
		st.TownLevel = 1
	}
	if !st.PlayPointsInit {
		st.PlayPoints = defaultDNLPlayPoints
		st.PlayPointsInit = true
	}
	if st.BGID == 0 {
		st.BGID = 0xffff
	}
	if st.TileID == 0 {
		st.TileID = 0xffff
	}
	if st.Skin3ID == 0 {
		st.Skin3ID = 0xffff
	}
	if len(st.UnlockedBlocks) == 0 {
		st.UnlockedBlocks = []byte{0}
	}
	if st.FarmTier == 0 {
		st.FarmTier = 1
	}
	if st.BuildingLevels == nil {
		st.BuildingLevels = map[uint32]uint32{}
	}
	for _, b := range st.Buildings {
		if b.Level > st.BuildingLevels[b.TypeID] {
			st.BuildingLevels[b.TypeID] = b.Level
		}
		if b.TypeID == dnlLandmarkBuildingID && b.Level > st.TownLevel {
			st.TownLevel = b.Level
		}
	}
	if st.FarmCrops == nil {
		st.FarmCrops = map[uint32]dnlFarmCropState{}
	}
	if st.BagItems == nil {
		st.BagItems = map[uint32]uint32{}
	}
	if st.StorageSlots == nil {
		st.StorageSlots = map[byte]dnlSlotItem{}
	}
	if st.DailySkillUses == nil {
		st.DailySkillUses = map[uint32]uint32{}
	}
	if len(st.NPCs) == 0 {
		st.NPCs = defaultDNLState().NPCs
	}
	if len(st.Missions) == 0 {
		st.Missions = defaultDNLState().Missions
	}
}

func ensureDNLCatalogNPCsAndDailyReset(st *persistedDNLState, dnlCat *catalog.DNLCatalog, now time.Time) bool {
	changed := false
	// Guarantee core NPCs exist first (so NPCs[0] stays Ah-yi).
	for _, coreID := range []uint32{dnlAhYiNPCID, dnlBBNPCID, dnlCelynNPCID} {
		if !hasDNLNPC(st.NPCs, coreID) {
			st.findOrAddNPC(coreID)
			changed = true
		}
	}
	if dnlCat != nil {
		for _, nid := range dnlCat.NPCIDs {
			if nid > 0 && !hasDNLNPC(st.NPCs, nid) {
				st.NPCs = append(st.NPCs, dnlNPCState{
					NPCID:    nid,
					Level:    1,
					Unlocked: 1,
					Subs:     []byte{0},
				})
				changed = true
			}
		}
	}
	today := now.UTC().Format("2006-01-02")
	if st.LastDailyReset != today {
		st.LastDailyReset = today
		if st.PlayPoints < defaultDNLPlayPoints {
			st.PlayPoints = defaultDNLPlayPoints
		}
		for i := range st.NPCs {
			st.NPCs[i].DailyDonate = 0
		}
		st.DailyLikes = 0
		st.DailyLikedTargets = nil
		st.DailySkillUses = map[uint32]uint32{}
		st.DailyGatherCount = 0
		st.MissionCycle++
		rotateDNLMissions(st, dnlCat, false)
		changed = true
	}
	return changed
}

func rotateDNLMissions(st *persistedDNLState, dnlCat *catalog.DNLCatalog, unrewardedOnly bool) {
	if dnlCat == nil || len(dnlCat.Missions) == 0 {
		for i := range st.Missions {
			if unrewardedOnly && st.Missions[i].Rewarded == 1 {
				continue
			}
			st.Missions[i].Progress = 0
			st.Missions[i].Rewarded = 0
		}
		return
	}
	var allIDs []uint32
	for id := range dnlCat.Missions {
		allIDs = append(allIDs, id)
	}
	sort.Slice(allIDs, func(i, j int) bool { return allIDs[i] < allIDs[j] })
	if len(allIDs) == 0 {
		return
	}
	// Prefer a diverse pool spanning harvest / collect / manufacture / fishing.
	pickCount := len(st.Missions)
	if pickCount == 0 {
		pickCount = 3
		st.Missions = make([]protocol.DNLMission, pickCount)
	}
	byKind := map[string][]uint32{}
	for _, id := range allIDs {
		k := dnlCat.Missions[id].Kind
		byKind[k] = append(byKind[k], id)
	}
	kindOrder := []string{"harvest", "collect", "manufacture", "fishing"}
	var pool []uint32
	seen := map[uint32]bool{}
	for _, k := range kindOrder {
		ids := byKind[k]
		if len(ids) == 0 {
			continue
		}
		idx := int(st.MissionCycle) % len(ids)
		chosen := ids[idx]
		if !seen[chosen] {
			seen[chosen] = true
			pool = append(pool, chosen)
		}
	}
	for off := 0; len(pool) < pickCount && off < len(allIDs); off++ {
		id := allIDs[(int(st.MissionCycle)+off)%len(allIDs)]
		if !seen[id] {
			seen[id] = true
			pool = append(pool, id)
		}
	}
	pIdx := 0
	for i := range st.Missions {
		if unrewardedOnly && st.Missions[i].Rewarded == 1 {
			continue
		}
		if pIdx < len(pool) {
			id := pool[pIdx]
			pIdx++
			target := uint32(1)
			if spec, ok := dnlCat.Missions[id]; ok && spec.TargetCount > 0 {
				target = spec.TargetCount
			}
			st.Missions[i] = protocol.DNLMission{
				ID:       id,
				Progress: 0,
				Target:   target,
				Rewarded: 0,
			}
		} else {
			st.Missions[i].Progress = 0
			st.Missions[i].Rewarded = 0
		}
	}
}

func hasDNLNPC(npcs []dnlNPCState, npcID uint32) bool {
	for _, n := range npcs {
		if n.NPCID == npcID {
			return true
		}
	}
	return false
}

func loadDNLStateFromStore(store *storage.Store, account, charID int64) persistedDNLState {
	st := defaultDNLState()
	if store != nil && account != 0 {
		var saved persistedDNLState
		acctKey := dnlAccountStateKey(account)
		if ok, _ := store.Database().Get(eventUIStateTable, acctKey, &saved); ok {
			st = saved
		} else if charID != 0 {
			// Seamless migration from legacy per-character key to account-shared key.
			if ok, _ := store.Database().Get(eventUIStateTable, dnlLegacyCharStateKey(account, charID), &saved); ok {
				st = saved
				normalizeDNLState(&st)
				_ = store.Database().Put(eventUIStateTable, acctKey, st)
			}
		}
	}
	normalizeDNLState(&st)
	return st
}

func saveDNLStateToStore(store *storage.Store, account, charID int64, st persistedDNLState) error {
	if store == nil || account == 0 {
		return nil
	}
	st.PlayPointsInit = true
	return store.Database().Put(eventUIStateTable, dnlAccountStateKey(account), st)
}

func (w *worldSession) loadDNLState() persistedDNLState {
	if w == nil || w.characters == nil {
		return defaultDNLState()
	}
	st := loadDNLStateFromStore(w.characters.Store, w.account, w.role.ID)
	if ensureDNLCatalogNPCsAndDailyReset(&st, w.dnlCatalog(), time.Now()) {
		_ = saveDNLStateToStore(w.characters.Store, w.account, w.role.ID, st)
	}
	return st
}

func (w *worldSession) saveDNLState(st persistedDNLState) error {
	if w == nil || w.characters == nil {
		return nil
	}
	return saveDNLStateToStore(w.characters.Store, w.account, w.role.ID, st)
}

func (w *worldSession) dnlCatalog() *catalog.DNLCatalog {
	if w != nil && w.loot != nil && w.loot.Boosters != nil {
		return w.loot.Boosters.DNL
	}
	return nil
}

// dnlQuestBridge adapts DNLInventory storage for quest turn-in validation and rewards.
type dnlQuestBridge struct {
	store *storage.Store
	cat   *catalog.DNLCatalog
}

func (b *dnlQuestBridge) IsDNLItem(template uint32) bool {
	if b == nil || template == 0 {
		return false
	}
	return template == protocol.DNLSealTemplate || (b.cat != nil && b.cat.IsDNLInventoryRouted(template))
}

func (b *dnlQuestBridge) HasItems(account, charID int64, needs []quest.ItemNeed) bool {
	if b == nil || b.store == nil || len(needs) == 0 {
		return true
	}
	st := loadDNLStateFromStore(b.store, account, charID)
	for _, n := range needs {
		if n.Template == protocol.DNLSealTemplate || (b.cat != nil && b.cat.IsSeal(n.Template)) {
			if st.SealPoints < n.Amount {
				return false
			}
			continue
		}
		if st.BagItems[n.Template] < n.Amount {
			return false
		}
	}
	return true
}

func (b *dnlQuestBridge) ConsumeAndAward(account, charID int64, consume []quest.ItemNeed, award []quest.ItemNeed) (bool, error) {
	if b == nil || b.store == nil || (len(consume) == 0 && len(award) == 0) {
		return false, nil
	}
	mu := dnlAccountLock(account)
	mu.Lock()
	defer mu.Unlock()
	st := loadDNLStateFromStore(b.store, account, charID)
	for _, n := range consume {
		if n.Template == protocol.DNLSealTemplate || (b.cat != nil && b.cat.IsSeal(n.Template)) {
			if st.SealPoints < n.Amount {
				return false, fmt.Errorf("insufficient DNL seals for quest")
			}
			st.SealPoints -= n.Amount
			continue
		}
		if !st.takeBagItem(n.Template, n.Amount) {
			return false, fmt.Errorf("insufficient DNL item %d for quest", n.Template)
		}
	}
	for _, a := range award {
		qty := a.Amount
		if qty == 0 {
			qty = 1
		}
		if a.Template == protocol.DNLSealTemplate || (b.cat != nil && b.cat.IsSeal(a.Template)) {
			st.addSealPoints(qty)
		} else {
			st.addBagItem(a.Template, qty)
		}
	}
	if err := saveDNLStateToStore(b.store, account, charID, st); err != nil {
		return false, err
	}
	return true, nil
}

func addSaturatingU32(cur, delta, limit uint32) uint32 {
	if delta == 0 || cur >= limit {
		return cur
	}
	sum := uint64(cur) + uint64(delta)
	if sum > uint64(limit) {
		return limit
	}
	return uint32(sum)
}

func (st *persistedDNLState) addSealPoints(delta uint32) {
	st.SealPoints = addSaturatingU32(st.SealPoints, delta, 0xffffffff)
}

func (st *persistedDNLState) addBagItem(itemID, qty uint32) {
	if itemID == 0 || qty == 0 {
		return
	}
	if st.BagItems == nil {
		st.BagItems = map[uint32]uint32{}
	}
	st.BagItems[itemID] = addSaturatingU32(st.BagItems[itemID], qty, 999999)
}

func (st *persistedDNLState) takeBagItem(itemID, qty uint32) bool {
	if qty == 0 {
		return true
	}
	if st.BagItems == nil || st.BagItems[itemID] < qty {
		return false
	}
	rem := st.BagItems[itemID] - qty
	if rem == 0 {
		delete(st.BagItems, itemID)
	} else {
		st.BagItems[itemID] = rem
	}
	return true
}

func (st persistedDNLState) sealNoti() outboundPacket {
	return outboundPacket{"dnl_seal_sync", 0, protocol.NotiDNLSealSync, protocol.NotiDNLSealPayload(st.SealPoints)}
}

func (st persistedDNLState) playPointNoti() outboundPacket {
	return outboundPacket{"dnl_play_point_sync", 0, protocol.NotiDNLPlayPointSync, protocol.NotiDNLPlayPointPayload(st.PlayPoints)}
}

func (st persistedDNLState) themeUnlockNoti() outboundPacket {
	return outboundPacket{"dnl_theme_unlock_sync", 0, protocol.NotiDNLThemeUnlock, protocol.NotiDNLThemeUnlockPayload(st.UnlockedBGs, st.UnlockedTiles, st.UnlockedWeathers)}
}

func (st persistedDNLState) farmCropSyncNoti() outboundPacket {
	slots := make([]uint32, 0, len(st.FarmCrops))
	for sl := range st.FarmCrops {
		slots = append(slots, sl)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	entries := make([]protocol.DNLFarmCropEntry, 0, len(slots))
	for _, sl := range slots {
		c := st.FarmCrops[sl]
		entries = append(entries, protocol.DNLFarmCropEntry{
			Slot:     sl,
			SeedID:   c.SeedID,
			FinishAt: c.FinishAt,
			Watered:  c.Watered,
		})
	}
	return outboundPacket{"dnl_farm_crop_sync", 0, protocol.NotiDNLFarmCropSync, protocol.NotiDNLFarmCropSyncPayload(entries)}
}

func (st persistedDNLState) singleFarmCropSyncNoti(slot uint32, c dnlFarmCropState) outboundPacket {
	return outboundPacket{"dnl_farm_crop_sync", 0, protocol.NotiDNLFarmCropSync, protocol.NotiDNLFarmCropSyncPayload([]protocol.DNLFarmCropEntry{{
		Slot:     slot,
		SeedID:   c.SeedID,
		FinishAt: c.FinishAt,
		Watered:  c.Watered,
	}})}
}

func (st persistedDNLState) space0AllEntries() []protocol.DNLInventoryEntry {
	ids := make([]uint32, 0, len(st.BagItems))
	for id, cnt := range st.BagItems {
		if id > 0 && cnt > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]protocol.DNLInventoryEntry, 0, len(ids))
	for _, id := range ids {
		out = append(out, protocol.DNLInventoryEntry{ItemID: id, Count: st.BagItems[id]})
	}
	return out
}

func (st persistedDNLState) space1AllEntries() []protocol.DNLInventoryEntry {
	slots := make([]byte, 0, len(st.StorageSlots))
	for sl, it := range st.StorageSlots {
		if it.ItemID > 0 && it.Count > 0 {
			slots = append(slots, sl)
		}
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	out := make([]protocol.DNLInventoryEntry, 0, len(slots))
	for _, sl := range slots {
		it := st.StorageSlots[sl]
		out = append(out, protocol.DNLInventoryEntry{ItemID: it.ItemID, SlotIdx: sl, Count: it.Count})
	}
	return out
}

func (st persistedDNLState) space2AllEntries() []protocol.DNLInventoryEntry {
	out := make([]protocol.DNLInventoryEntry, 0, len(st.Recipes))
	for _, id := range st.Recipes {
		if id > 0 {
			out = append(out, protocol.DNLInventoryEntry{ItemID: id, Count: 1, Param1: 1})
		}
	}
	return out
}

func (st persistedDNLState) fullInventoryNoti() outboundPacket {
	spaces := []protocol.DNLInventorySpace{
		{SpaceType: 0, Items: st.space0AllEntries()},
		{SpaceType: 1, TierPlusOne: st.StorageTier + 1, Items: st.space1AllEntries()},
		{SpaceType: 2, Items: st.space2AllEntries()},
		{SpaceType: 3},
	}
	return outboundPacket{"dnl_inv_full_sync", 0, protocol.NotiDNLInventoryFull, protocol.NotiDNLInventoryFullPayload(spaces)}
}

func (st persistedDNLState) space0SyncNoti(itemIDs ...uint32) outboundPacket {
	entries := make([]protocol.DNLInventoryEntry, 0, len(itemIDs))
	seen := map[uint32]bool{}
	for _, id := range itemIDs {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		entries = append(entries, protocol.DNLInventoryEntry{ItemID: id, Count: st.BagItems[id]})
	}
	sp := protocol.DNLInventorySpace{SpaceType: 0, Items: entries}
	return outboundPacket{"dnl_inv_bag_sync", 0, protocol.NotiDNLInventorySync, protocol.NotiDNLInventorySyncPayload(sp)}
}

func (st persistedDNLState) space1SyncNoti(slots []byte, prevItemIDs []uint32) outboundPacket {
	var entries []protocol.DNLInventoryEntry
	for i, sl := range slots {
		it, ok := st.StorageSlots[sl]
		id := uint32(0)
		if ok && it.ItemID > 0 {
			id = it.ItemID
		} else if i < len(prevItemIDs) {
			id = prevItemIDs[i]
		}
		entries = append(entries, protocol.DNLInventoryEntry{ItemID: id, SlotIdx: sl, Count: it.Count})
	}
	sp := protocol.DNLInventorySpace{SpaceType: 1, TierPlusOne: st.StorageTier + 1, Items: entries}
	return outboundPacket{"dnl_inv_storage_sync", 0, protocol.NotiDNLInventorySync, protocol.NotiDNLInventorySyncPayload(sp)}
}

func (st persistedDNLState) space2SyncNoti(recipeID uint32) outboundPacket {
	sp := protocol.DNLInventorySpace{
		SpaceType: 2,
		Items:     []protocol.DNLInventoryEntry{{ItemID: recipeID, Count: 1, Param1: 1}},
	}
	return outboundPacket{"dnl_inv_recipe_sync", 0, protocol.NotiDNLInventorySync, protocol.NotiDNLInventorySyncPayload(sp)}
}

func creditDNLInventoryAwards(store *storage.Store, account, charID int64, dnlCat *catalog.DNLCatalog, awards []boosterAward, applied bool) ([]outboundPacket, error) {
	if store == nil || account == 0 || charID == 0 || len(awards) == 0 {
		return nil, nil
	}
	mu := dnlAccountLock(account)
	mu.Lock()
	defer mu.Unlock()
	st := loadDNLStateFromStore(store, account, charID)
	var sealChanged bool
	var bagIDs []uint32
	for _, a := range awards {
		q := a.Quantity
		if q == 0 {
			q = 1
		}
		if a.Template == protocol.DNLSealTemplate || (dnlCat != nil && dnlCat.IsSeal(a.Template)) {
			if applied {
				st.addSealPoints(q)
			}
			sealChanged = true
		} else {
			if applied {
				st.addBagItem(a.Template, q)
			}
			bagIDs = append(bagIDs, a.Template)
		}
	}
	if applied {
		if err := saveDNLStateToStore(store, account, charID, st); err != nil {
			return nil, err
		}
	}
	var out []outboundPacket
	if sealChanged {
		out = append(out, st.sealNoti())
	}
	if len(bagIDs) > 0 {
		out = append(out, st.space0SyncNoti(bagIDs...))
	}
	return out, nil
}

func (st persistedDNLState) snapshot(ownerID uint32) protocol.DNLTownSnapshot {
	farm := make([]protocol.DNLFarmSlot, len(st.FarmSlots))
	for i, fs := range st.FarmSlots {
		farm[i] = protocol.DNLFarmSlot{FieldA: fs.FieldA, FieldB: fs.FieldB, Occupied: fs.Occupied}
	}
	return protocol.DNLTownSnapshot{
		OwnerID:        ownerID,
		AreaID:         0,
		BGID:           st.BGID,
		TileID:         st.TileID,
		Skin3ID:        st.Skin3ID,
		Buildings:      st.Buildings,
		Decos:          st.Decos,
		UnlockedBlocks: st.UnlockedBlocks,
		FarmTier:       st.FarmTier,
		FarmSlots:      farm,
		NPCs:           st.protoNPCs(),
		SealPoints:     st.SealPoints,
		TownLevel:      st.TownLevel,
		Missions:       st.Missions,
	}
}

func (st persistedDNLState) protoNPCs() []protocol.DNLNPCInfo {
	out := make([]protocol.DNLNPCInfo, len(st.NPCs))
	for i, n := range st.NPCs {
		subs := append([]byte(nil), n.Subs...)
		out[i] = protocol.DNLNPCInfo{
			NPCID:        n.NPCID,
			Level:        n.Level,
			Intimacy:     n.Intimacy,
			DailyDonate:  n.DailyDonate,
			Greeted:      n.Greeted,
			Unlocked:     n.Unlocked,
			Subs:         subs,
			TutorialStep: n.TutorialStep,
		}
	}
	return out
}

func (st *persistedDNLState) findOrAddNPC(npcID uint32) *dnlNPCState {
	for i := range st.NPCs {
		if st.NPCs[i].NPCID == npcID {
			return &st.NPCs[i]
		}
	}
	st.NPCs = append(st.NPCs, dnlNPCState{
		NPCID:    npcID,
		Level:    1,
		Unlocked: 1,
		Subs:     []byte{0},
	})
	return &st.NPCs[len(st.NPCs)-1]
}

func (w *worldSession) isDNLBoosterBox(tpl uint32) bool {
	if w == nil || w.loot == nil || w.loot.Boosters == nil || tpl == 0 {
		return false
	}
	_, ok := w.loot.Boosters.Boxes[tpl]
	return ok
}

// dnlInitPackets returns initial Dungeon & Life state NOTIs on character town entry.
func (w *worldSession) dnlInitPackets() []outboundPacket {
	if w == nil || w.account == 0 || w.role.ID == 0 {
		return nil
	}
	mu := dnlAccountLock(w.account)
	mu.Lock()
	defer mu.Unlock()
	st := w.loadDNLState()
	dnlCat := w.dnlCatalog()

	// Migrate any legacy Space 0 DNL seals (490023875) or non-box DNL bag items into DNLInventory.
	var emptyRows [][protocol.CurrentItemRecordSize]byte
	if w.characters != nil && w.characters.Store != nil && len(w.role.State) > 0 {
		if bagNow, err := inventory.ReadBag(w.role.State); err == nil {
			type dnlMigOp struct {
				slot uint16
				tpl  uint32
				amt  uint32
			}
			var migOps []dnlMigOp
			for _, it := range bagNow.Items {
				if it.Amount == 0 {
					continue
				}
				if w.isDNLBoosterBox(it.Template) {
					continue
				}
				if it.Template == protocol.DNLSealTemplate || (dnlCat != nil && dnlCat.IsDNLBagItem(it.Template)) {
					migOps = append(migOps, dnlMigOp{slot: it.Slot, tpl: it.Template, amt: it.Amount})
				}
			}
			if len(migOps) > 0 {
				sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%v", w.account, w.role.ID, st.MigrateSeq, migOps)))
				migKey := fmt.Sprintf("dnl_migrate_%d_%d_%d_%x", w.account, w.role.ID, st.MigrateSeq, sum[:8])
				var migratedSeals uint64
				var migratedBag map[uint32]uint64
				var localEmptyRows [][protocol.CurrentItemRecordSize]byte

				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, migKey, "us100-dnl-migrate-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
					migratedSeals = 0
					migratedBag = map[uint32]uint64{}
					localEmptyRows = nil

					b, berr := inventory.ReadBag(cur.State)
					if berr != nil {
						return nil, nil, berr
					}
					kept := make([]inventory.BagItem, 0, len(b.Items))
					for _, it := range b.Items {
						if it.Amount > 0 && it.Template == protocol.DNLSealTemplate {
							migratedSeals += uint64(it.Amount)
							localEmptyRows = append(localEmptyRows, protocol.EmptySlotItem(it.Slot))
							continue
						}
						if it.Amount > 0 && !w.isDNLBoosterBox(it.Template) && dnlCat != nil && dnlCat.IsDNLBagItem(it.Template) {
							migratedBag[it.Template] += uint64(it.Amount)
							localEmptyRows = append(localEmptyRows, protocol.EmptySlotItem(it.Slot))
							continue
						}
						kept = append(kept, it)
					}
					b.Items = kept
					nextState, serr := inventory.SaveBag(cur.State, b)
					return nextState, json.RawMessage(`{"migrated":true}`), serr
				})
				cancel()
				if err == nil && applied && len(localEmptyRows) > 0 {
					if migratedSeals > 0 {
						if migratedSeals > 0xffffffff {
							migratedSeals = 0xffffffff
						}
						st.addSealPoints(uint32(migratedSeals))
					}
					if len(migratedBag) > 0 {
						ids := make([]uint32, 0, len(migratedBag))
						for id := range migratedBag {
							ids = append(ids, id)
						}
						sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
						for _, id := range ids {
							amt := migratedBag[id]
							if amt > 0xffffffff {
								amt = 0xffffffff
							}
							st.addBagItem(id, uint32(amt))
						}
					}
					st.MigrateSeq++
					emptyRows = localEmptyRows
					saved.WireID = w.role.WireID
					w.role = saved
					_ = w.saveDNLState(st)
				}
			}
		}
	}

	ownerID := uint32(w.role.ID)
	snap := st.snapshot(ownerID)
	out := []outboundPacket{
		{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
		{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(snap.NPCs)},
		{"dnl_tutorial_sync", 0, protocol.NotiDNLTutorialSync, protocol.NotiDNLTutorialSyncPayload(st.TownLevel, st.TutorialStep)},
		st.sealNoti(),
		st.playPointNoti(),
		st.fullInventoryNoti(),
		st.themeUnlockNoti(),
	}
	if len(st.FarmCrops) > 0 {
		out = append(out, st.farmCropSyncNoti())
	}
	if len(emptyRows) > 0 {
		if upd, err := protocol.US224InventoryUpdate(emptyRows); err == nil {
			out = append(out, outboundPacket{"dnl_migrate_bag_sync", 0, 14, upd})
		}
	}
	return out
}

func (w *worldSession) advanceDNLMission(ctx context.Context, st *persistedDNLState, dnlCat *catalog.DNLCatalog, kind string, itemID uint32) []outboundPacket {
	var extra []outboundPacket
	progressed := false
	for i := range st.Missions {
		m := &st.Missions[i]
		if m.Rewarded == 1 {
			continue
		}
		if dnlCat != nil {
			spec, ok := dnlCat.Missions[m.ID]
			if !ok {
				continue
			}
			if kind != "" && spec.Kind != kind {
				continue
			}
			if spec.TargetItem != 0 && itemID != 0 && spec.TargetItem != itemID {
				continue
			}
			if m.Progress < m.Target {
				m.Progress++
				progressed = true
			}
			if m.Progress >= m.Target && m.Rewarded == 0 {
				m.Rewarded = 1
				progressed = true
				rewID := spec.RewardItem
				rewCnt := spec.RewardCount
				if rewID == 0 {
					rewID = dnlMissionRewardItem
				}
				if rewCnt == 0 {
					rewCnt = 1
				}
				if dnlCat.IsSeal(rewID) {
					st.addSealPoints(rewCnt)
					extra = append(extra, st.sealNoti())
				} else if dnlCat.IsDNLBagItem(rewID) {
					st.addBagItem(rewID, rewCnt)
					extra = append(extra, st.space0SyncNoti(rewID))
				} else {
					key := fmt.Sprintf("dnl_mission:%d:%d:%s", w.account, m.ID, st.LastDailyReset)
					if pkts, err := w.grantActivityReward(ctx, key, "us100-dnl-mission-v1", 0, rewID, rewCnt, 0, "dnl-mission", 0); err == nil && len(pkts) > 0 {
						extra = append(extra, pkts...)
					}
				}
			}
			break
		} else {
			if m.Progress < m.Target {
				m.Progress++
				progressed = true
				break
			}
		}
	}
	if progressed {
		extra = append(extra, outboundPacket{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(st.snapshot(uint32(w.role.ID)))})
	}
	return extra
}

func (w *worldSession) handleDNLCommand(ctx context.Context, cmdID uint16, plaintext []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("dnl session not ready")
	}
	mu := dnlAccountLock(w.account)
	mu.Lock()
	defer mu.Unlock()
	st := w.loadDNLState()
	dnlCat := w.dnlCatalog()
	ownerID := uint32(w.role.ID)

	switch cmdID {
	case protocol.CmdDNLNPCGreeting: // 1907
		req, err := protocol.DecodeDNLGreeting(plaintext)
		if err != nil {
			return []outboundPacket{{"dnl_greeting_ack", 1, cmdID, protocol.DNLSimpleOK()}}, nil
		}
		npc := st.findOrAddNPC(req.NPCID)
		npc.Greeted = 1
		if req.Flag > npc.TutorialStep {
			npc.TutorialStep = req.Flag
		}
		_ = w.saveDNLState(st)
		return []outboundPacket{
			{"dnl_greeting_ack", 1, cmdID, protocol.DNLSimpleOK()},
			{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(st.protoNPCs())},
		}, nil

	case protocol.CmdDNLTutorialSave: // 1927
		req, err := protocol.DecodeDNLTutorialSave(plaintext)
		if err != nil {
			return nil, err
		}
		if req.Step > st.TutorialStep {
			st.TutorialStep = req.Step
		}
		var out []outboundPacket
		var sealAwarded bool
		var bagTouched []uint32
		if req.Step >= 1 && !st.TutorialRewarded {
			st.TutorialRewarded = true
			for _, item := range dnlTutorialRewards {
				if item.Template == protocol.DNLSealTemplate || (dnlCat != nil && dnlCat.IsSeal(item.Template)) {
					st.addSealPoints(item.Count)
					sealAwarded = true
					continue
				}
				if !w.isDNLBoosterBox(item.Template) && dnlCat != nil && dnlCat.IsDNLBagItem(item.Template) {
					st.addBagItem(item.Template, item.Count)
					bagTouched = append(bagTouched, item.Template)
					continue
				}
				pkts, gerr := w.grantActivityReward(ctx, fmt.Sprintf("dnl_tutorial:%d:%d", w.account, item.Template), "us100-dnl-tutorial-v1", 0, item.Template, item.Count, 0, "dnl-tutorial", 0)
				if gerr == nil && len(pkts) > 0 {
					out = append(out, pkts...)
				}
			}
		}
		_ = w.saveDNLState(st)
		snap := st.snapshot(ownerID)
		if sealAwarded {
			out = append(out, st.sealNoti())
		}
		if len(bagTouched) > 0 {
			out = append(out, st.space0SyncNoti(bagTouched...))
		}
		out = append(out,
			outboundPacket{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(snap.NPCs)},
			outboundPacket{"dnl_tutorial_sync", 0, protocol.NotiDNLTutorialSync, protocol.NotiDNLTutorialSyncPayload(st.TownLevel, st.TutorialStep)},
		)
		return out, nil

	case protocol.CmdDNLEnterTown: // 1922
		_, _ = protocol.DecodeDNLEnterTown(plaintext)
		snap := st.snapshot(ownerID)
		out := []outboundPacket{
			{"dnl_enter_town_ack", 1, cmdID, protocol.DNLEnterTownAck(snap)},
			{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
			st.sealNoti(),
			st.playPointNoti(),
			st.fullInventoryNoti(),
			st.themeUnlockNoti(),
		}
		if len(st.FarmCrops) > 0 {
			out = append(out, st.farmCropSyncNoti())
		}
		return out, nil

	case protocol.CmdDNLBuildAction: // 1921
		req, err := protocol.DecodeDNLBuildAction(plaintext)
		if err != nil {
			return nil, err
		}
		res, mutErr := applyDNLBuildMutation(&st, dnlCat, req)
		if mutErr != nil {
			return []outboundPacket{{"dnl_build_action_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		_ = w.saveDNLState(st)
		snap := st.snapshot(ownerID)
		out := []outboundPacket{
			{"dnl_build_action_ack", 1, cmdID, protocol.DNLBuildActionAck(req)},
			{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
		}
		if res.sealChanged {
			out = append(out, st.sealNoti())
		}
		if len(res.bagTouched) > 0 {
			out = append(out, st.space0SyncNoti(res.bagTouched...))
		}
		if res.themeChanged {
			out = append(out, st.themeUnlockNoti())
		}
		if res.townLevelChanged {
			out = append(out, outboundPacket{"dnl_tutorial_sync", 0, protocol.NotiDNLTutorialSync, protocol.NotiDNLTutorialSyncPayload(st.TownLevel, st.TutorialStep)})
		}
		return out, nil

	case protocol.CmdDNLBuildingInteract: // 1908: clear obstacle / area unlock
		var arg byte
		if len(plaintext) >= 1 {
			arg = plaintext[0]
		}
		already := false
		for _, c := range st.ClearedObstacles {
			if c == arg {
				already = true
				break
			}
		}
		if already {
			snap := st.snapshot(ownerID)
			return []outboundPacket{
				{"dnl_building_interact_ack", 1, cmdID, protocol.DNLBuildingInteractAck(arg)},
				{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
			}, nil
		}
		spec := catalog.DNLObstacleSpec{RewardItem: 10332523, RewardCount: 5, RequireSeal: 200}
		if dnlCat != nil {
			if s, ok := dnlCat.Obstacles[arg]; ok {
				spec = s
			}
		}
		if spec.RewardItem == 0 {
			spec.RewardItem = 10332523
		}
		if spec.RewardCount == 0 {
			spec.RewardCount = 5
		}
		if st.SealPoints < spec.RequireSeal {
			return []outboundPacket{{"dnl_building_interact_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		st.SealPoints -= spec.RequireSeal
		st.ClearedObstacles = appendUniqueByte(st.ClearedObstacles, arg)
		// Client NOTI 2089 compares each obstacle ID against UnlockedBlocks (0x1409ae638).
		// Only include spec.Group when > 0 so group 0 isn't duplicated.
		if spec.Group > 0 {
			st.UnlockedBlocks = appendUniqueByte(st.UnlockedBlocks, spec.Group)
		}
		st.UnlockedBlocks = appendUniqueByte(st.UnlockedBlocks, arg)
		st.addBagItem(spec.RewardItem, spec.RewardCount)
		_ = w.saveDNLState(st)
		snap := st.snapshot(ownerID)
		return []outboundPacket{
			{"dnl_building_interact_ack", 1, cmdID, protocol.DNLBuildingInteractAck(arg)},
			st.sealNoti(),
			st.space0SyncNoti(spec.RewardItem),
			{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
		}, nil

	case protocol.CmdDNLNPCGift: // 1912
		var npcID, itemID uint32
		if len(plaintext) >= 8 {
			npcID = binary.LittleEndian.Uint32(plaintext[0:4])
			itemID = binary.LittleEndian.Uint32(plaintext[4:8])
		}
		npc := st.findOrAddNPC(npcID)
		bagChanged := false
		delta := uint16(10)
		if itemID != 0 {
			if npc.DailyDonate >= dnlMaxDailyNPCDonates {
				return []outboundPacket{{"dnl_npc_gift_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
			}
			if !st.takeBagItem(itemID, 1) {
				return []outboundPacket{{"dnl_npc_gift_refuse", 1, cmdID, protocol.DNLRefuse(2)}}, nil
			}
			bagChanged = true
			delta = 15
			if dnlCat != nil {
				if pref := dnlCat.NPCIntimacy[npcID]; pref != nil {
					if v := pref[itemID]; v > 0 {
						delta = v
					}
				}
			}
			npc.DailyDonate++
		}
		npc.Intimacy += delta
		for npc.Intimacy >= 200 && npc.Level < 10 {
			npc.Intimacy -= 200
			npc.Level++
		}
		if npc.Level >= 10 && npc.Intimacy > 200 {
			npc.Intimacy = 200
		}
		_ = w.saveDNLState(st)
		out := []outboundPacket{
			{"dnl_npc_gift_ack", 1, cmdID, protocol.DNLNPCGiftAck(npcID, itemID, npc.Level, npc.Intimacy)},
			{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(st.protoNPCs())},
		}
		if bagChanged {
			out = append(out, st.space0SyncNoti(itemID))
		}
		return out, nil

	case protocol.CmdDNLFarmAction: // 1913: building special skill (6B: op, buildingID, param)
		var op, param byte
		var buildingID uint32
		if req, err := protocol.DecodeDNLBuildingSkillAction(plaintext); err == nil {
			op, buildingID, param = req.Op, req.BuildingID, req.Param
		} else if len(plaintext) >= 5 {
			op = plaintext[0]
			buildingID = binary.LittleEndian.Uint32(plaintext[1:5])
		}
		if st.DailySkillUses == nil {
			st.DailySkillUses = map[uint32]uint32{}
		}
		hasBuilding := func(wantID uint32) bool {
			if st.BuildingLevels[wantID] > 0 {
				return true
			}
			for _, b := range st.Buildings {
				if b.TypeID == wantID {
					return true
				}
			}
			return false
		}
		nowSec := uint32(time.Now().Unix())
		cropsChanged := false
		switch op {
		case 1:
			// Farm growth speed boost (matches client string 0x5f739e9).
			if !hasBuilding(6) && !hasBuilding(buildingID) {
				return []outboundPacket{{"dnl_farm_action_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
			}
			if st.DailySkillUses[buildingID] >= 1 {
				return []outboundPacket{{"dnl_farm_action_refuse", 1, cmdID, protocol.DNLRefuse(2)}}, nil
			}
			for sl, c := range st.FarmCrops {
				if c.FinishAt > nowSec {
					rem := c.FinishAt - nowSec
					c.FinishAt = nowSec + rem/2
					c.Watered = 1
					st.FarmCrops[sl] = c
					cropsChanged = true
				}
			}
			if !cropsChanged {
				return []outboundPacket{{"dnl_farm_action_refuse", 1, cmdID, protocol.DNLRefuse(3)}}, nil
			}
			st.DailySkillUses[buildingID]++
		case 2:
			// Archive skill: refresh uncompleted daily missions once per day.
			if !hasBuilding(8) && !hasBuilding(buildingID) {
				return []outboundPacket{{"dnl_farm_action_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
			}
			if st.DailySkillUses[buildingID] >= 1 {
				return []outboundPacket{{"dnl_farm_action_refuse", 1, cmdID, protocol.DNLRefuse(2)}}, nil
			}
			st.MissionCycle++
			rotateDNLMissions(&st, dnlCat, true)
			st.DailySkillUses[buildingID]++
		default:
			return []outboundPacket{{"dnl_farm_action_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		_ = w.saveDNLState(st)
		snap := st.snapshot(ownerID)
		out := []outboundPacket{
			{"dnl_farm_action_ack", 1, cmdID, protocol.DNLBuildingSkillAck(op, buildingID, param, nil)},
			{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
		}
		if cropsChanged {
			out = append(out, st.farmCropSyncNoti())
		}
		return out, nil

	case protocol.CmdDNLFarmCropAction: // 1924: farm crop plant / water / harvest
		req, err := protocol.DecodeDNLFarmCropAction(plaintext)
		if err != nil {
			return []outboundPacket{{"dnl_farm_crop_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		nowSec := uint32(time.Now().Unix())
		var out []outboundPacket
		var touched []uint32
		var ppChanged bool
		switch req.Op {
		case 1: // plant seed
			if req.Slot >= maxDNLFarmSlots(st) {
				return []outboundPacket{{"dnl_farm_crop_refuse", 1, cmdID, protocol.DNLRefuse(2)}}, nil
			}
			if _, occupied := st.FarmCrops[req.Slot]; occupied {
				return []outboundPacket{{"dnl_farm_crop_refuse", 1, cmdID, protocol.DNLRefuse(3)}}, nil
			}
			if req.SeedID == 0 || !st.takeBagItem(req.SeedID, 1) {
				return []outboundPacket{{"dnl_farm_crop_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
			}
			ppCost := uint32(2)
			growSec := uint32(300)
			if dnlCat != nil {
				if c := dnlCat.SeedPlayPoints[req.SeedID]; c > 0 {
					ppCost = c
				}
				if g := dnlCat.SeedGrowSec[req.SeedID]; g > 0 {
					growSec = g
				}
			}
			if st.PlayPoints < ppCost {
				st.addBagItem(req.SeedID, 1)
				return []outboundPacket{{"dnl_farm_crop_refuse", 1, cmdID, protocol.DNLRefuse(4)}}, nil
			}
			st.PlayPoints -= ppCost
			ppChanged = true
			crop := dnlFarmCropState{
				SeedID:   req.SeedID,
				FinishAt: nowSec + growSec,
				Watered:  0,
			}
			st.FarmCrops[req.Slot] = crop
			touched = append(touched, req.SeedID)
			out = append(out,
				outboundPacket{"dnl_farm_crop_ack", 1, cmdID, protocol.DNLSimpleOK()},
				st.singleFarmCropSyncNoti(req.Slot, crop),
			)

		case 2: // water / accelerate / clear
			crop, exists := st.FarmCrops[req.Slot]
			if !exists {
				return []outboundPacket{{"dnl_farm_crop_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
			}
			if req.SeedID == 0 {
				delete(st.FarmCrops, req.Slot)
				crop = dnlFarmCropState{}
			} else {
				if crop.Watered != 0 {
					return []outboundPacket{{"dnl_farm_crop_refuse", 1, cmdID, protocol.DNLRefuse(2)}}, nil
				}
				if crop.FinishAt > nowSec {
					crop.FinishAt = nowSec + (crop.FinishAt-nowSec)/2
				}
				crop.Watered = 1
				st.FarmCrops[req.Slot] = crop
			}
			out = append(out,
				outboundPacket{"dnl_farm_crop_ack", 1, cmdID, protocol.DNLSimpleOK()},
				st.singleFarmCropSyncNoti(req.Slot, crop),
			)

		case 3: // harvest
			crop, exists := st.FarmCrops[req.Slot]
			if !exists || crop.SeedID == 0 {
				return []outboundPacket{{"dnl_farm_crop_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
			}
			if crop.FinishAt > nowSec {
				return []outboundPacket{{"dnl_farm_crop_refuse", 1, cmdID, protocol.DNLRefuse(3)}}, nil
			}
			cropID := uint32(10332583)
			if dnlCat != nil {
				if mapped := dnlCat.SeedCrops[crop.SeedID]; mapped != 0 {
					cropID = mapped
				}
			}
			delete(st.FarmCrops, req.Slot)
			st.addBagItem(cropID, 1)
			touched = append(touched, cropID)
			extraMissions := w.advanceDNLMission(ctx, &st, dnlCat, "harvest", cropID)
			out = append(out,
				outboundPacket{"dnl_farm_crop_ack", 1, cmdID, protocol.DNLSimpleOK()},
				st.singleFarmCropSyncNoti(req.Slot, dnlFarmCropState{}),
			)
			out = append(out, extraMissions...)

		default:
			return []outboundPacket{{"dnl_farm_crop_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		_ = w.saveDNLState(st)
		if len(touched) > 0 {
			out = append(out, st.space0SyncNoti(touched...))
		}
		if ppChanged {
			out = append(out, st.playPointNoti())
		}
		return out, nil

	case protocol.CmdDNLFarmHarvest: // 1914: gathering object
		if st.PlayPoints < 1 {
			return []outboundPacket{{"dnl_farm_harvest_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		if st.DailyGatherCount >= dnlMaxDailyGathers {
			return []outboundPacket{{"dnl_farm_harvest_refuse", 1, cmdID, protocol.DNLRefuse(2)}}, nil
		}
		var a, b byte
		if len(plaintext) >= 2 {
			a, b = plaintext[0], plaintext[1]
		}
		itemID := uint32(10332526)
		if dnlCat != nil {
			if id := dnlCat.GatherRewards[b]; id != 0 {
				itemID = id
			} else if b > 0 {
				if id := dnlCat.GatherRewards[b+1]; id != 0 {
					itemID = id
				}
			}
		}
		st.PlayPoints--
		st.DailyGatherCount++
		st.addBagItem(itemID, 1)
		missionExtra := w.advanceDNLMission(ctx, &st, dnlCat, "collect", itemID)
		_ = w.saveDNLState(st)
		out := []outboundPacket{
			{"dnl_farm_harvest_ack", 1, cmdID, protocol.DNLFarmHarvestAck(a, b, 1)},
			st.space0SyncNoti(itemID),
			st.playPointNoti(),
		}
		out = append(out, missionExtra...)
		return out, nil

	case protocol.CmdDNLProduceAction: // 1909: BB storage move (flag=0 deposit bag->storage, else withdraw)
		req, err := protocol.DecodeDNLStorageMove(plaintext)
		if err != nil {
			return []outboundPacket{{"dnl_produce_action_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		if uint32(req.SlotIdx) >= currentDNLStorageSlots(st, dnlCat) {
			return []outboundPacket{{"dnl_produce_action_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		cnt := req.Count
		if cnt == 0 {
			cnt = 1
		}
		var touchedBag []uint32
		prevStorageItem := st.StorageSlots[req.SlotIdx].ItemID
		if req.Flag == 0 {
			have := st.BagItems[req.ItemID]
			if cnt > have {
				cnt = have
			}
			if cnt > 0 && st.takeBagItem(req.ItemID, cnt) {
				cur := st.StorageSlots[req.SlotIdx]
				if cur.ItemID == 0 || cur.ItemID == req.ItemID {
					cur.ItemID = req.ItemID
					cur.Count = addSaturatingU32(cur.Count, cnt, 999999)
					st.StorageSlots[req.SlotIdx] = cur
				} else {
					st.addBagItem(cur.ItemID, cur.Count)
					touchedBag = append(touchedBag, cur.ItemID)
					st.StorageSlots[req.SlotIdx] = dnlSlotItem{ItemID: req.ItemID, Count: cnt}
				}
				touchedBag = append(touchedBag, req.ItemID)
			}
		} else {
			cur := st.StorageSlots[req.SlotIdx]
			if cur.ItemID > 0 && cur.Count > 0 {
				if cnt > cur.Count {
					cnt = cur.Count
				}
				st.addBagItem(cur.ItemID, cnt)
				touchedBag = append(touchedBag, cur.ItemID)
				cur.Count -= cnt
				if cur.Count == 0 {
					delete(st.StorageSlots, req.SlotIdx)
				} else {
					st.StorageSlots[req.SlotIdx] = cur
				}
			}
		}
		_ = w.saveDNLState(st)
		out := []outboundPacket{
			{"dnl_produce_action_ack", 1, cmdID, protocol.DNLSimpleOK()},
			st.space1SyncNoti([]byte{req.SlotIdx}, []uint32{prevStorageItem}),
		}
		if len(touchedBag) > 0 {
			out = append(out, st.space0SyncNoti(touchedBag...))
		}
		return out, nil

	case protocol.CmdDNLProduceCancel: // 1910: withdraw/cancel slot back to DNL bag
		out := []outboundPacket{{"dnl_simple_ack", 1, cmdID, protocol.DNLSimpleOK()}}
		if len(plaintext) >= 1 {
			sl := plaintext[0]
			if uint32(sl) >= currentDNLStorageSlots(st, dnlCat) {
				return []outboundPacket{{"dnl_produce_cancel_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
			}
			if cur, ok := st.StorageSlots[sl]; ok && cur.ItemID > 0 && cur.Count > 0 {
				st.addBagItem(cur.ItemID, cur.Count)
				delete(st.StorageSlots, sl)
				_ = w.saveDNLState(st)
				out = append(out, st.space0SyncNoti(cur.ItemID), st.space1SyncNoti([]byte{sl}, []uint32{cur.ItemID}))
			}
		}
		return out, nil

	case protocol.CmdDNLProduceClaim: // 1911: BB storage tier expansion
		tiers := defaultStorageTiers
		if dnlCat != nil && len(dnlCat.StorageTiers) > 0 {
			tiers = dnlCat.StorageTiers
		}
		nextTier := int(st.StorageTier) + 1
		if nextTier >= len(tiers) {
			return []outboundPacket{{"dnl_produce_claim_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		cost := tiers[nextTier].Cost
		if st.SealPoints < cost {
			return []outboundPacket{{"dnl_produce_claim_refuse", 1, cmdID, protocol.DNLRefuse(2)}}, nil
		}
		st.SealPoints -= cost
		st.StorageTier = byte(nextTier)
		_ = w.saveDNLState(st)
		return []outboundPacket{
			{"dnl_produce_claim_ack", 1, cmdID, protocol.DNLProduceClaimAck(st.StorageTier+1, byte(tiers[nextTier].Slots))},
			st.sealNoti(),
			st.space1SyncNoti(nil, nil),
		}, nil

	case protocol.CmdDNLVisitAction: // 1917: exchange area landmark like
		var a, c byte
		var b uint16
		if len(plaintext) >= 4 {
			a = plaintext[0]
			b = binary.LittleEndian.Uint16(plaintext[1:3])
			c = plaintext[3]
		}
		if w.role.WireID != 0 && b == w.role.WireID {
			return []outboundPacket{{"dnl_visit_action_refuse", 1, cmdID, protocol.DNLRefuse(2)}}, nil
		}
		alreadyLiked := false
		for _, prev := range st.DailyLikedTargets {
			if prev == b {
				alreadyLiked = true
				break
			}
		}
		out := []outboundPacket{{"dnl_visit_action_ack", 1, cmdID, protocol.DNLVisitActionAck(a, b, c)}}
		if !alreadyLiked && st.DailyLikes < dnlMaxDailyLikes {
			st.DailyLikedTargets = append(st.DailyLikedTargets, b)
			st.DailyLikes++
			st.addBagItem(dnlLikeRewardItem, 1)
			_ = w.saveDNLState(st)
			out = append(out, st.space0SyncNoti(dnlLikeRewardItem))
		}
		out = append(out, outboundPacket{"dnl_landmark_state_sync", 0, protocol.NotiDNLLandmarkState, protocol.NotiDNLLandmarkStatePayload([]uint32{ownerID}, 1, 1)})
		return out, nil

	case protocol.CmdDNLTownList: // 1918: exchange area landmark summon
		var msg [41]byte
		if req, err := protocol.DecodeDNLLandmarkSummon(plaintext); err == nil {
			msg = req.Message
			st.LandmarkMsg = string(bytes.TrimRight(msg[:], "\x00"))
			w.dnlActiveLandmarkMsg = msg
			_ = w.saveDNLState(st)
		} else {
			copy(msg[:], st.LandmarkMsg)
		}
		entry := protocol.DNLLandmarkEntry{
			ActorID: w.role.WireID,
			F1:      ownerID,
			F2:      st.TownLevel,
			F3:      1,
			Mode:    1,
			F7:      1,
			Message: msg,
		}
		entries := []protocol.DNLLandmarkEntry{entry}
		ids := []uint32{ownerID}
		if w.hub != nil {
			entries, ids = w.hub.UpsertDNLLandmark(ownerID, entry)
			w.hub.BroadcastTown(w, 150, []outboundPacket{
				{"dnl_landmark_list_sync", 0, protocol.NotiDNLLandmarkList, protocol.NotiDNLLandmarkListPayload(entries)},
				{"dnl_landmark_state_sync", 0, protocol.NotiDNLLandmarkState, protocol.NotiDNLLandmarkStatePayload(ids, 1, 1)},
			})
		}
		return []outboundPacket{
			{"dnl_town_list_ack", 1, cmdID, protocol.DNLTownListAck(ownerID, st.TownLevel, 1, 0)},
			{"dnl_landmark_list_sync", 0, protocol.NotiDNLLandmarkList, protocol.NotiDNLLandmarkListPayload(entries)},
			{"dnl_landmark_state_sync", 0, protocol.NotiDNLLandmarkState, protocol.NotiDNLLandmarkStatePayload(ids, 1, 1)},
		}, nil

	case protocol.CmdDNLLikeTown: // 1919: fountain prayer buff (150 seals)
		if st.SealPoints < dnlPrayerSealCost {
			return []outboundPacket{{"dnl_like_town_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		st.SealPoints -= dnlPrayerSealCost
		if st.PrayerBuff < 390 || st.PrayerBuff > 392 {
			st.PrayerBuff = 390
		} else {
			st.PrayerBuff = 390 + ((st.PrayerBuff - 390 + 1) % 3)
		}
		_ = w.saveDNLState(st)
		return []outboundPacket{
			{"dnl_like_town_ack", 1, cmdID, protocol.DNLLikeTownAck(byte(st.PrayerBuff - 389))},
			st.sealNoti(),
		}, nil

	case protocol.CmdDNLLeaveVisit: // 1920: claim fountain peace / explorer club buff
		st.PeaceBuffActive = true
		st.PeaceBuffAt = time.Now().Unix()
		_ = w.saveDNLState(st)
		return []outboundPacket{{"dnl_simple_ack", 1, cmdID, protocol.DNLSimpleOK()}}, nil

	case protocol.CmdDNLCraftAction: // 1923: manufacture / craft recipe
		var a, b uint32
		if len(plaintext) >= 8 {
			a = binary.LittleEndian.Uint32(plaintext[0:4])
			b = binary.LittleEndian.Uint32(plaintext[4:8])
		}
		cnt := b
		if cnt == 0 {
			cnt = 1
		}
		if dnlCat == nil {
			return []outboundPacket{{"dnl_craft_action_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		rec, found := resolveDNLRecipe(dnlCat, a)
		if !found {
			return []outboundPacket{{"dnl_craft_action_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
		}
		if !hasLearnedDNLRecipe(st, dnlCat, rec.No) {
			return []outboundPacket{{"dnl_craft_action_refuse", 1, cmdID, protocol.DNLRefuse(2)}}, nil
		}
		ppNeed := rec.PlayPoint * cnt
		if st.PlayPoints < ppNeed {
			return []outboundPacket{{"dnl_craft_action_refuse", 1, cmdID, protocol.DNLRefuse(4)}}, nil
		}
		// Verify every material first before deducting anything.
		var sealNeed uint32
		for _, m := range rec.Materials {
			need := m.Count * cnt
			if dnlCat.IsSeal(m.ID) {
				sealNeed += need
			} else if st.BagItems[m.ID] < need {
				return []outboundPacket{{"dnl_craft_action_refuse", 1, cmdID, protocol.DNLRefuse(5)}}, nil
			}
		}
		if st.SealPoints < sealNeed {
			return []outboundPacket{{"dnl_craft_action_refuse", 1, cmdID, protocol.DNLRefuse(5)}}, nil
		}
		outQty := rec.ResultCount * cnt
		if outQty == 0 {
			outQty = cnt
		}
		var out []outboundPacket
		var rewardPkts []outboundPacket
		// For Space 0 products, deliver BEFORE deducting materials/seals/PP so bag-full never destroys ingredients.
		if !dnlCat.IsSeal(rec.ResultID) && !dnlCat.IsDNLBagItem(rec.ResultID) {
			craftKey := fmt.Sprintf("dnl_craft:%d:%d:%d:%d", w.account, rec.No, cnt, time.Now().UnixNano())
			pkts, gerr := w.grantActivityReward(ctx, craftKey, "us100-dnl-craft-v1", 0, rec.ResultID, outQty, 0, "dnl-craft", 0)
			if gerr != nil {
				return []outboundPacket{{"dnl_craft_action_refuse", 1, cmdID, protocol.DNLRefuse(3)}}, nil
			}
			rewardPkts = pkts
		}
		// Deduct materials, seals, and play points.
		st.PlayPoints -= ppNeed
		var touched []uint32
		sealChanged := sealNeed > 0
		st.SealPoints -= sealNeed
		for _, m := range rec.Materials {
			if dnlCat.IsSeal(m.ID) {
				continue
			}
			st.takeBagItem(m.ID, m.Count*cnt)
			touched = append(touched, m.ID)
		}
		if dnlCat.IsSeal(rec.ResultID) {
			st.addSealPoints(outQty)
			sealChanged = true
		} else if dnlCat.IsDNLBagItem(rec.ResultID) {
			st.addBagItem(rec.ResultID, outQty)
			touched = append(touched, rec.ResultID)
		}
		missionExtra := w.advanceDNLMission(ctx, &st, dnlCat, "manufacture", rec.ResultID)
		_ = w.saveDNLState(st)
		out = append(out, outboundPacket{"dnl_craft_action_ack", 1, cmdID, protocol.DNLCraftActionAck(a, cnt)})
		out = append(out, rewardPkts...)
		if sealChanged {
			out = append(out, st.sealNoti())
		}
		if len(touched) > 0 {
			out = append(out, st.space0SyncNoti(touched...))
		}
		if ppNeed > 0 {
			out = append(out, st.playPointNoti())
		}
		out = append(out, missionExtra...)
		return out, nil

	case protocol.CmdDNLCraftBooster: // 1925
		var a, b, c uint32
		if len(plaintext) >= 12 {
			a = binary.LittleEndian.Uint32(plaintext[0:4])
			b = binary.LittleEndian.Uint32(plaintext[4:8])
			c = binary.LittleEndian.Uint32(plaintext[8:12])
		}
		return []outboundPacket{{"dnl_craft_booster_ack", 1, cmdID, protocol.DNLCraftBoosterAck(a, b, c)}}, nil

	case protocol.CmdDNLFishingAction: // 1926
		req, err := protocol.DecodeDNLFishingAction(plaintext)
		if err != nil {
			var a, b, c uint32
			if len(plaintext) >= 12 {
				a = binary.LittleEndian.Uint32(plaintext[0:4])
				b = binary.LittleEndian.Uint32(plaintext[4:8])
				c = binary.LittleEndian.Uint32(plaintext[8:12])
			}
			return []outboundPacket{{"dnl_fishing_action_ack", 1, cmdID, protocol.DNLFishingActionAck(a, b, c)}}, nil
		}
		if req.Mode == 1 {
			rodID := req.RodID
			baitID := req.C
			if baitID == 0 {
				baitID = req.BaitID
			}
			ppCost := uint32(3)
			if dnlCat != nil && dnlCat.RodPlayPoints[rodID] > 0 {
				ppCost = dnlCat.RodPlayPoints[rodID]
			}
			if st.PlayPoints < ppCost {
				return []outboundPacket{{"dnl_fishing_action_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
			}
			if rodID != 0 && dnlCat != nil && dnlCat.IsDNLBagItem(rodID) && st.BagItems[rodID] == 0 {
				return []outboundPacket{{"dnl_fishing_action_refuse", 1, cmdID, protocol.DNLRefuse(2)}}, nil
			}
			if baitID != 0 && dnlCat != nil && dnlCat.IsDNLBagItem(baitID) && st.BagItems[baitID] == 0 {
				return []outboundPacket{{"dnl_fishing_action_refuse", 1, cmdID, protocol.DNLRefuse(3)}}, nil
			}
			w.dnlFishRod = rodID
			w.dnlFishBait = baitID
			return []outboundPacket{{"dnl_fishing_action_ack", 1, cmdID, protocol.DNLFishingStartAck(1)}}, nil
		}
		if req.Mode == 2 {
			// Real client Mode=2: RodID is result (1=ok, 2=fail), BaitID is score.
			// Legacy calls pass RodID >= 10000000 directly as rod template ID.
			if req.RodID == 2 {
				w.dnlFishRod, w.dnlFishBait = 0, 0
				return []outboundPacket{{"dnl_fishing_action_ack", 1, cmdID, protocol.DNLFishingFailAck(0)}}, nil
			}
			rodID := w.dnlFishRod
			baitID := w.dnlFishBait
			score := req.BaitID
			if req.RodID >= 10000000 {
				rodID = req.RodID
				baitID = req.BaitID
				score = 0
			} else if rodID == 0 {
				return []outboundPacket{{"dnl_fishing_action_refuse", 1, cmdID, protocol.DNLRefuse(4)}}, nil
			}
			w.dnlFishRod, w.dnlFishBait = 0, 0

			ppCost := uint32(3)
			if dnlCat != nil && dnlCat.RodPlayPoints[rodID] > 0 {
				ppCost = dnlCat.RodPlayPoints[rodID]
			}
			if st.PlayPoints < ppCost {
				return []outboundPacket{{"dnl_fishing_action_refuse", 1, cmdID, protocol.DNLRefuse(1)}}, nil
			}
			st.PlayPoints -= ppCost
			var touched []uint32
			if baitID != 0 && st.takeBagItem(baitID, 1) {
				touched = append(touched, baitID)
			}
			pool := defaultDNLFishRewards
			if dnlCat != nil && len(dnlCat.FishPool) > 0 {
				pool = dnlCat.FishPool
			}
			caught := pool[int(rodID+baitID+score+uint32(time.Now().Unix()))%len(pool)]
			size := uint32(10) + (rodID+baitID+score)%90
			st.addBagItem(caught, 1)
			touched = append(touched, caught)
			missionExtra := w.advanceDNLMission(ctx, &st, dnlCat, "fishing", caught)
			_ = w.saveDNLState(st)
			out := []outboundPacket{
				{"dnl_fishing_action_ack", 1, cmdID, protocol.DNLFishingCatchAck(caught, size)},
				st.space0SyncNoti(touched...),
				st.playPointNoti(),
			}
			out = append(out, missionExtra...)
			return out, nil
		}
		return []outboundPacket{{"dnl_fishing_action_ack", 1, cmdID, protocol.DNLFishingActionAck(req.A, req.B, req.RodID)}}, nil

	case protocol.CmdDNLStorageAction: // 1893 (companion 6-slot UI)
		return []outboundPacket{{"dnl_storage_action_ack", 1, cmdID, protocol.DNLStorageActionAck()}}, nil

	case protocol.CmdDNLStorageOpen,
		protocol.CmdDNLSimpleAck:
		return []outboundPacket{{"dnl_simple_ack", 1, cmdID, protocol.DNLSimpleOK()}}, nil

	default:
		return []outboundPacket{{"dnl_simple_ack", 1, cmdID, protocol.DNLSimpleOK()}}, nil
	}
}

func resolveDNLRecipe(dnlCat *catalog.DNLCatalog, id uint32) (catalog.DNLRecipeSpec, bool) {
	if dnlCat == nil || id == 0 {
		return catalog.DNLRecipeSpec{}, false
	}
	if rec, ok := dnlCat.Recipes[id]; ok {
		return rec, true
	}
	if no, ok := dnlCat.RecipeItemToNo[id]; ok {
		if rec, ok2 := dnlCat.Recipes[no]; ok2 {
			return rec, true
		}
	}
	for _, rec := range dnlCat.Recipes {
		if rec.ResultID == id {
			return rec, true
		}
	}
	return catalog.DNLRecipeSpec{}, false
}

var defaultStorageTiers = []catalog.DNLStorageTier{
	{Slots: 24, Cost: 500},
	{Slots: 32, Cost: 1500},
	{Slots: 40, Cost: 2500},
	{Slots: 48, Cost: 3500},
	{Slots: 56, Cost: 4500},
	{Slots: 64, Cost: 5500},
	{Slots: 72, Cost: 6500},
	{Slots: 80, Cost: 7500},
}

func appendUniqueByte(dst []byte, v byte) []byte {
	for _, x := range dst {
		if x == v {
			return dst
		}
	}
	return append(dst, v)
}

func containsByte(dst []byte, v byte) bool {
	for _, x := range dst {
		if x == v {
			return true
		}
	}
	return false
}

func (w *worldSession) applyDNLStackableAction(usedTemplate uint32, applied bool) []outboundPacket {
	dnlCat := w.dnlCatalog()
	if dnlCat == nil || usedTemplate == 0 {
		return nil
	}
	kind := dnlCat.KindOf(usedTemplate)
	if kind == "" {
		return nil
	}
	st := w.loadDNLState()
	switch kind {
	case "recipe":
		if applied {
			has := false
			for _, id := range st.Recipes {
				if id == usedTemplate {
					has = true
					break
				}
			}
			if !has {
				st.Recipes = append(st.Recipes, usedTemplate)
				_ = w.saveDNLState(st)
			}
		}
		return []outboundPacket{st.space2SyncNoti(usedTemplate)}

	case "play point":
		if applied {
			amt := dnlCat.PlayPointAmounts[usedTemplate]
			if amt == 0 {
				amt = 30
			}
			st.PlayPoints += amt
			_ = w.saveDNLState(st)
		}
		return []outboundPacket{st.playPointNoti()}

	case "npc clothes":
		spec, ok := dnlCat.Clothes[usedTemplate]
		if !ok {
			return nil
		}
		if applied {
			npc := st.findOrAddNPC(spec.NPCID)
			npc.Unlocked = 1
			npc.Subs = appendUniqueByte(npc.Subs, spec.Index)
			_ = w.saveDNLState(st)
		}
		return []outboundPacket{{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(st.protoNPCs())}}

	case "npc_a", "npc_bb", "npc_celyn":
		targetNPC := dnlAhYiNPCID
		switch kind {
		case "npc_bb":
			targetNPC = dnlBBNPCID
		case "npc_celyn":
			targetNPC = dnlCelynNPCID
		}
		if applied {
			npc := st.findOrAddNPC(targetNPC)
			npc.Unlocked = 1
			_ = w.saveDNLState(st)
		}
		return []outboundPacket{{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(st.protoNPCs())}}
	}
	return nil
}

type dnlBuildMutationResult struct {
	sealChanged      bool
	bagTouched       []uint32
	themeChanged     bool
	townLevelChanged bool
}

func hasLearnedDNLRecipe(st persistedDNLState, dnlCat *catalog.DNLCatalog, recipeNo uint32) bool {
	if dnlCat == nil || recipeNo == 0 {
		return false
	}
	needsItem := false
	for itemID, no := range dnlCat.RecipeItemToNo {
		if no != recipeNo {
			continue
		}
		needsItem = true
		for _, learned := range st.Recipes {
			if learned == itemID {
				return true
			}
		}
	}
	return !needsItem
}

func currentDNLStorageSlots(st persistedDNLState, dnlCat *catalog.DNLCatalog) uint32 {
	tiers := defaultStorageTiers
	if dnlCat != nil && len(dnlCat.StorageTiers) > 0 {
		tiers = dnlCat.StorageTiers
	}
	idx := int(st.StorageTier)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(tiers) {
		idx = len(tiers) - 1
	}
	if tiers[idx].Slots == 0 {
		return 24
	}
	return tiers[idx].Slots
}

func maxDNLFarmSlots(st persistedDNLState) uint32 {
	lv := st.BuildingLevels[6]
	if lv == 0 {
		lv = uint32(st.FarmTier)
	}
	if lv == 0 {
		lv = 1
	}
	slots := 4 + (lv-1)*4
	if slots > 16 {
		slots = 16
	}
	return slots
}

func isUniqueDNLBuilding(typeID uint32) bool {
	return typeID >= 1 && typeID <= 9
}

func hasPlacedDNLBuilding(st persistedDNLState, typeID uint32) bool {
	for _, b := range st.Buildings {
		if b.TypeID == typeID {
			return true
		}
	}
	return false
}

func deductBuildingLevelCost(st *persistedDNLState, spec catalog.DNLBuildingSpec, targetLv uint32, res *dnlBuildMutationResult) error {
	var lvSpec *catalog.DNLBuildingLevelSpec
	for i := range spec.Levels {
		if spec.Levels[i].Level == targetLv {
			lvSpec = &spec.Levels[i]
			break
		}
	}
	if lvSpec == nil {
		if len(spec.Levels) > 0 {
			return fmt.Errorf("building %d already at max level", spec.TypeID)
		}
		return nil
	}
	if st.SealPoints < lvSpec.Seal {
		return fmt.Errorf("insufficient seals: have %d need %d", st.SealPoints, lvSpec.Seal)
	}
	for _, m := range lvSpec.Materials {
		if st.BagItems[m.ID] < m.Count {
			return fmt.Errorf("insufficient material %d: have %d need %d", m.ID, st.BagItems[m.ID], m.Count)
		}
	}
	if lvSpec.Seal > 0 {
		st.SealPoints -= lvSpec.Seal
		res.sealChanged = true
	}
	for _, m := range lvSpec.Materials {
		st.takeBagItem(m.ID, m.Count)
		res.bagTouched = append(res.bagTouched, m.ID)
	}
	return nil
}

func applyDNLBuildMutation(st *persistedDNLState, dnlCat *catalog.DNLCatalog, req protocol.DNLBuildActionRequest) (dnlBuildMutationResult, error) {
	var res dnlBuildMutationResult
	if st.BuildingLevels == nil {
		st.BuildingLevels = map[uint32]uint32{}
	}
	id, x, y := req.Fields[3], req.Fields[4], req.Fields[5]
	prevX, prevY := req.Fields[6], req.Fields[7]
	switch req.Category {
	case 1: // BG / Tile / Weather theme switch & unlock
		applyTheme := func(slotKey string, val uint32, dst *uint32, unlocked *[]byte) error {
			if val == 0xffff {
				return nil
			}
			idx := byte(val)
			if val > 0 && !containsByte(*unlocked, idx) {
				if dnlCat != nil {
					if m := dnlCat.ThemeByLinked[slotKey]; m != nil {
						if ingID := m[val]; ingID > 0 {
							if !st.takeBagItem(ingID, 1) {
								return fmt.Errorf("missing theme ingredient %d", ingID)
							}
							res.bagTouched = append(res.bagTouched, ingID)
						}
					}
				}
				*unlocked = appendUniqueByte(*unlocked, idx)
				res.themeChanged = true
			}
			*dst = val
			return nil
		}
		if err := applyTheme("bg", req.Fields[0], &st.BGID, &st.UnlockedBGs); err != nil {
			return res, err
		}
		if err := applyTheme("tile", req.Fields[1], &st.TileID, &st.UnlockedTiles); err != nil {
			return res, err
		}
		if err := applyTheme("weather", req.Fields[2], &st.Skin3ID, &st.UnlockedWeathers); err != nil {
			return res, err
		}

	case 2: // Buildings
		switch req.Op {
		case 1: // Place new building
			if isUniqueDNLBuilding(id) && hasPlacedDNLBuilding(*st, id) {
				return res, fmt.Errorf("unique building %d already placed", id)
			}
			if dnlCat != nil {
				if spec, ok := dnlCat.Buildings[id]; ok {
					if spec.RequireLandmark > 0 && st.TownLevel < spec.RequireLandmark {
						return res, fmt.Errorf("landmark level %d required", spec.RequireLandmark)
					}
					if err := deductBuildingLevelCost(st, spec, 1, &res); err != nil {
						return res, err
					}
				}
			}
			st.Buildings = append(st.Buildings, protocol.DNLBuilding{TypeID: id, X: x, Y: y, Level: 1})
			if st.BuildingLevels[id] < 1 {
				st.BuildingLevels[id] = 1
			}
			if id == dnlLandmarkBuildingID && st.TownLevel < 1 {
				st.TownLevel = 1
				res.townLevelChanged = true
			}

		case 2: // Move or Upgrade existing building (never create new buildings for free)
			samePosIdx := -1
			for i := range st.Buildings {
				if st.Buildings[i].TypeID == id && st.Buildings[i].X == x && st.Buildings[i].Y == y {
					samePosIdx = i
					break
				}
			}
			if samePosIdx >= 0 && ((prevX == 0 && prevY == 0) || (prevX == x && prevY == y)) {
				nextLv := st.Buildings[samePosIdx].Level + 1
				if dnlCat != nil {
					if spec, ok := dnlCat.Buildings[id]; ok {
						if err := deductBuildingLevelCost(st, spec, nextLv, &res); err != nil {
							return res, err
						}
					}
				}
				st.Buildings[samePosIdx].Level = nextLv
				st.BuildingLevels[id] = nextLv
				if id == dnlLandmarkBuildingID && nextLv > st.TownLevel {
					st.TownLevel = nextLv
					res.townLevelChanged = true
				}
				return res, nil
			}
			for i := range st.Buildings {
				if st.Buildings[i].X == prevX && st.Buildings[i].Y == prevY && (id == 0 || st.Buildings[i].TypeID == id) {
					st.Buildings[i].X = x
					st.Buildings[i].Y = y
					return res, nil
				}
			}
			return res, fmt.Errorf("building %d not found at (%d,%d)", id, prevX, prevY)

		case 3: // Store / remove building (preserve its built level!)
			filtered := st.Buildings[:0]
			for _, b := range st.Buildings {
				if b.X == x && b.Y == y {
					if b.Level > st.BuildingLevels[b.TypeID] {
						st.BuildingLevels[b.TypeID] = b.Level
					}
					continue
				}
				filtered = append(filtered, b)
			}
			st.Buildings = filtered

		case 4: // Re-place previously stored building preserving its saved level
			lv := st.BuildingLevels[id]
			if lv == 0 {
				return res, fmt.Errorf("building %d has not been built", id)
			}
			if isUniqueDNLBuilding(id) && hasPlacedDNLBuilding(*st, id) {
				return res, fmt.Errorf("unique building %d already placed", id)
			}
			st.Buildings = append(st.Buildings, protocol.DNLBuilding{TypeID: id, X: x, Y: y, Level: lv})
		}

	case 3: // Decorations (max 30)
		switch req.Op {
		case 1:
			if len(st.Decos) >= dnlMaxDecorations {
				return res, fmt.Errorf("decoration limit reached")
			}
			if dnlCat != nil && dnlCat.IsDNLBagItem(id) {
				if !st.takeBagItem(id, 1) {
					return res, fmt.Errorf("missing decoration item %d", id)
				}
				res.bagTouched = append(res.bagTouched, id)
			}
			st.Decos = append(st.Decos, protocol.DNLDeco{DecoID: id, X: x, Y: y, Flip: req.Fields[6]})
		case 2:
			for i := range st.Decos {
				if st.Decos[i].X == prevX && st.Decos[i].Y == prevY {
					st.Decos[i].X = x
					st.Decos[i].Y = y
					st.Decos[i].Flip = req.Fields[6]
					return res, nil
				}
			}
		case 3:
			filtered := st.Decos[:0]
			for _, d := range st.Decos {
				if d.X == x && d.Y == y {
					if dnlCat != nil && dnlCat.IsDNLBagItem(d.DecoID) {
						st.addBagItem(d.DecoID, 1)
						res.bagTouched = append(res.bagTouched, d.DecoID)
					}
					continue
				}
				filtered = append(filtered, d)
			}
			st.Decos = filtered
		}
	}
	return res, nil
}
