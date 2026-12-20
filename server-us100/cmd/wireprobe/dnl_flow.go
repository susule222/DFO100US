package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

const (
	dnlAhYiNPCID  uint32 = 400001302 // 先锋步枪 阿伊
	dnlBBNPCID    uint32 = 400001303
	dnlCelynNPCID uint32 = 400001304

	defaultDNLPlayPoints uint32 = 100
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

type dnlSlotItem struct {
	ItemID uint32 `json:"id"`
	Count  uint32 `json:"c"`
}

type persistedDNLState struct {
	TownLevel        uint32                `json:"town_level"`
	SealPoints       uint32                `json:"seal_points"`
	PlayPoints       uint32                `json:"play_points"`
	PlayPointsInit   bool                  `json:"play_points_init"`
	StorageTier      byte                  `json:"storage_tier"`
	BGID             uint32                `json:"bg_id"`
	TileID           uint32                `json:"tile_id"`
	Skin3ID          uint32                `json:"skin3_id"`
	Buildings        []protocol.DNLBuilding `json:"buildings,omitempty"`
	Decos            []protocol.DNLDeco     `json:"decos,omitempty"`
	UnlockedBlocks   []byte                `json:"unlocked_blocks,omitempty"`
	ClearedObstacles []byte                `json:"cleared_obstacles,omitempty"`
	FarmTier         byte                  `json:"farm_tier"`
	FarmSlots        []dnlFarmSlotState    `json:"farm_slots,omitempty"`
	BagItems         map[uint32]uint32     `json:"bag_items,omitempty"`
	StorageSlots     map[byte]dnlSlotItem  `json:"storage_slots,omitempty"`
	Recipes          []uint32              `json:"recipes,omitempty"`
	NPCs             []dnlNPCState         `json:"npcs"`
	Missions         []protocol.DNLMission `json:"missions"`
	TutorialStep     uint32                `json:"tutorial_step"`
	TutorialRewarded bool                  `json:"tutorial_rewarded"`
	MigrateSeq       uint32                `json:"migrate_seq,omitempty"`
}

func dnlStateKey(account, charID int64) string {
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
	}
}

func loadDNLStateFromStore(store *storage.Store, account, charID int64) persistedDNLState {
	st := defaultDNLState()
	if store != nil && account != 0 && charID != 0 {
		var saved persistedDNLState
		if ok, _ := store.Database().Get(eventUIStateTable, dnlStateKey(account, charID), &saved); ok {
			if saved.TownLevel > 0 {
				st.TownLevel = saved.TownLevel
			}
			st.SealPoints = saved.SealPoints
			if saved.PlayPointsInit {
				st.PlayPoints = saved.PlayPoints
			} else {
				st.PlayPoints = defaultDNLPlayPoints
			}
			st.PlayPointsInit = true
			st.StorageTier = saved.StorageTier
			if saved.BGID != 0 {
				st.BGID = saved.BGID
			}
			if saved.TileID != 0 {
				st.TileID = saved.TileID
			}
			if saved.Skin3ID != 0 {
				st.Skin3ID = saved.Skin3ID
			}
			st.Buildings = saved.Buildings
			st.Decos = saved.Decos
			if len(saved.UnlockedBlocks) > 0 {
				st.UnlockedBlocks = saved.UnlockedBlocks
			}
			st.ClearedObstacles = saved.ClearedObstacles
			if saved.FarmTier > 0 {
				st.FarmTier = saved.FarmTier
			}
			st.FarmSlots = saved.FarmSlots
			if saved.BagItems != nil {
				st.BagItems = saved.BagItems
			}
			if saved.StorageSlots != nil {
				st.StorageSlots = saved.StorageSlots
			}
			st.Recipes = saved.Recipes
			if len(saved.NPCs) > 0 {
				st.NPCs = saved.NPCs
			}
			if len(saved.Missions) > 0 {
				st.Missions = saved.Missions
			}
			st.TutorialStep = saved.TutorialStep
			st.TutorialRewarded = saved.TutorialRewarded
			st.MigrateSeq = saved.MigrateSeq
		}
	}
	if st.BagItems == nil {
		st.BagItems = map[uint32]uint32{}
	}
	if st.StorageSlots == nil {
		st.StorageSlots = map[byte]dnlSlotItem{}
	}
	return st
}

func saveDNLStateToStore(store *storage.Store, account, charID int64, st persistedDNLState) error {
	if store == nil || account == 0 || charID == 0 {
		return nil
	}
	st.PlayPointsInit = true
	return store.Database().Put(eventUIStateTable, dnlStateKey(account, charID), st)
}

func (w *worldSession) loadDNLState() persistedDNLState {
	if w == nil || w.characters == nil {
		return defaultDNLState()
	}
	return loadDNLStateFromStore(w.characters.Store, w.account, w.role.ID)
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

// dnlInitPackets returns initial Dungeon & Life state NOTIs on character town entry.
func (w *worldSession) dnlInitPackets() []outboundPacket {
	if w == nil || w.account == 0 || w.role.ID == 0 {
		return nil
	}
	st := w.loadDNLState()
	dnlCat := w.dnlCatalog()

	// Migrate any legacy Space 0 DNL seals (490023875) or DNL bag items into DNLInventory.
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
				if it.Amount > 0 && (it.Template == protocol.DNLSealTemplate || (dnlCat != nil && dnlCat.IsDNLBagItem(it.Template))) {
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
						if it.Amount > 0 && dnlCat != nil && dnlCat.IsDNLBagItem(it.Template) {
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
	}
	if len(emptyRows) > 0 {
		if upd, err := protocol.US224InventoryUpdate(emptyRows); err == nil {
			out = append(out, outboundPacket{"dnl_migrate_bag_sync", 0, 14, upd})
		}
	}
	return out
}

func (w *worldSession) handleDNLCommand(ctx context.Context, cmdID uint16, plaintext []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("dnl session not ready")
	}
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
		if req.Step >= 1 && !st.TutorialRewarded {
			st.TutorialRewarded = true
			for _, item := range dnlTutorialRewards {
				if item.Template == protocol.DNLSealTemplate || (dnlCat != nil && dnlCat.IsSeal(item.Template)) {
					st.addSealPoints(item.Count)
					sealAwarded = true
					continue
				}
				pkts, gerr := w.grantActivityReward(ctx, fmt.Sprintf("dnl_tutorial:%d:%d", w.role.ID, item.Template), "us100-dnl-tutorial-v1", 0, item.Template, item.Count, 0, "dnl-tutorial", 0)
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
		out = append(out,
			outboundPacket{"dnl_npc_list_sync", 0, protocol.NotiDNLNPCList, protocol.NotiDNLNPCListPayload(snap.NPCs)},
			outboundPacket{"dnl_tutorial_sync", 0, protocol.NotiDNLTutorialSync, protocol.NotiDNLTutorialSyncPayload(st.TownLevel, st.TutorialStep)},
		)
		return out, nil

	case protocol.CmdDNLEnterTown: // 1922
		_, _ = protocol.DecodeDNLEnterTown(plaintext)
		snap := st.snapshot(ownerID)
		return []outboundPacket{
			{"dnl_enter_town_ack", 1, cmdID, protocol.DNLEnterTownAck(snap)},
			{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
			st.sealNoti(),
			st.playPointNoti(),
			st.fullInventoryNoti(),
		}, nil

	case protocol.CmdDNLBuildAction: // 1921
		req, err := protocol.DecodeDNLBuildAction(plaintext)
		if err != nil {
			return nil, err
		}
		applyDNLBuildMutation(&st, req)
		_ = w.saveDNLState(st)
		snap := st.snapshot(ownerID)
		return []outboundPacket{
			{"dnl_build_action_ack", 1, cmdID, protocol.DNLBuildActionAck(req)},
			{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
		}, nil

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
			return []outboundPacket{{"dnl_building_interact_refuse", 1, cmdID, []byte{0}}}, nil
		}
		st.SealPoints -= spec.RequireSeal
		st.ClearedObstacles = append(st.ClearedObstacles, arg)
		st.UnlockedBlocks = appendUniqueByte(st.UnlockedBlocks, spec.Group)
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
			if !st.takeBagItem(itemID, 1) {
				return []outboundPacket{{"dnl_npc_gift_refuse", 1, cmdID, []byte{0}}}, nil
			}
			bagChanged = true
			delta = 20
			npc.DailyDonate++
		}
		npc.Intimacy += delta
		for npc.Intimacy >= 100 && npc.Level < 10 {
			npc.Intimacy -= 100
			npc.Level++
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

	case protocol.CmdDNLFarmAction: // 1913
		var op, state byte
		var slot uint32
		if len(plaintext) >= 6 {
			op = plaintext[0]
			slot = binary.LittleEndian.Uint32(plaintext[1:5])
			state = plaintext[5]
		}
		var seedID uint32
		if len(plaintext) >= 10 {
			seedID = binary.LittleEndian.Uint32(plaintext[6:10])
		}
		idx := int(slot)
		if idx < 0 || idx >= 64 {
			idx = 0
		}
		for len(st.FarmSlots) <= idx {
			st.FarmSlots = append(st.FarmSlots, dnlFarmSlotState{})
		}
		var touched []uint32
		if seedID != 0 && st.takeBagItem(seedID, 1) {
			st.FarmSlots[idx] = dnlFarmSlotState{FieldA: op, FieldB: state, Occupied: 1, SeedID: seedID}
			touched = append(touched, seedID)
		} else if op == 2 && st.FarmSlots[idx].Occupied == 1 {
			cropID := uint32(10332583)
			if st.FarmSlots[idx].SeedID != 0 && dnlCat != nil {
				if mapped := dnlCat.SeedCrops[st.FarmSlots[idx].SeedID]; mapped != 0 {
					cropID = mapped
				}
			}
			st.FarmSlots[idx] = dnlFarmSlotState{}
			st.addBagItem(cropID, 1)
			touched = append(touched, cropID)
		} else {
			st.FarmSlots[idx].FieldA = op
			st.FarmSlots[idx].FieldB = state
		}
		_ = w.saveDNLState(st)
		snap := st.snapshot(ownerID)
		out := []outboundPacket{
			{"dnl_farm_action_ack", 1, cmdID, protocol.DNLFarmActionAck(op, slot, state)},
			{"dnl_own_town_sync", 0, protocol.NotiDNLOwnTown, protocol.NotiDNLOwnTownPayload(snap)},
		}
		if len(touched) > 0 {
			out = append(out, st.space0SyncNoti(touched...))
		}
		return out, nil

	case protocol.CmdDNLFarmHarvest: // 1914: gathering object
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
		st.addBagItem(itemID, 1)
		for i := range st.Missions {
			if st.Missions[i].Progress < st.Missions[i].Target {
				st.Missions[i].Progress++
				break
			}
		}
		_ = w.saveDNLState(st)
		return []outboundPacket{
			{"dnl_farm_harvest_ack", 1, cmdID, protocol.DNLFarmHarvestAck(a, b, 1)},
			st.space0SyncNoti(itemID),
		}, nil

	case protocol.CmdDNLProduceAction: // 1909: BB storage move (flag=0 deposit bag->storage, else withdraw)
		req, err := protocol.DecodeDNLStorageMove(plaintext)
		if err != nil {
			return []outboundPacket{{"dnl_simple_ack", 1, cmdID, protocol.DNLSimpleOK()}}, nil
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
			return []outboundPacket{{"dnl_produce_claim_refuse", 1, cmdID, []byte{0}}}, nil
		}
		cost := tiers[nextTier].Cost
		if st.SealPoints < cost {
			return []outboundPacket{{"dnl_produce_claim_refuse", 1, cmdID, []byte{0}}}, nil
		}
		st.SealPoints -= cost
		st.StorageTier = byte(nextTier)
		_ = w.saveDNLState(st)
		return []outboundPacket{
			{"dnl_produce_claim_ack", 1, cmdID, protocol.DNLProduceClaimAck(st.StorageTier+1, byte(tiers[nextTier].Slots))},
			st.sealNoti(),
			st.space1SyncNoti(nil, nil),
		}, nil

	case protocol.CmdDNLVisitAction: // 1917
		var a, c byte
		var b uint16
		if len(plaintext) >= 4 {
			a = plaintext[0]
			b = binary.LittleEndian.Uint16(plaintext[1:3])
			c = plaintext[3]
		}
		return []outboundPacket{{"dnl_visit_action_ack", 1, cmdID, protocol.DNLVisitActionAck(a, b, c)}}, nil

	case protocol.CmdDNLTownList: // 1918
		return []outboundPacket{{"dnl_town_list_ack", 1, cmdID, protocol.DNLTownListAck(0, 0, 0, 0)}}, nil

	case protocol.CmdDNLLikeTown: // 1919
		return []outboundPacket{{"dnl_like_town_ack", 1, cmdID, protocol.DNLLikeTownAck(1)}}, nil

	case protocol.CmdDNLCraftAction: // 1923
		var a, b uint32
		if len(plaintext) >= 8 {
			a = binary.LittleEndian.Uint32(plaintext[0:4])
			b = binary.LittleEndian.Uint32(plaintext[4:8])
		}
		cnt := b
		if cnt == 0 {
			cnt = 1
		}
		var out []outboundPacket
		out = append(out, outboundPacket{"dnl_craft_action_ack", 1, cmdID, protocol.DNLCraftActionAck(a, b)})
		if a != 0 {
			if dnlCat == nil || dnlCat.IsDNLBagItem(a) {
				st.addBagItem(a, cnt)
				_ = w.saveDNLState(st)
				out = append(out, st.space0SyncNoti(a))
			} else if dnlCat.IsSeal(a) {
				st.addSealPoints(cnt)
				_ = w.saveDNLState(st)
				out = append(out, st.sealNoti())
			}
		}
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
		if req.Mode == 2 {
			caught := defaultDNLFishRewards[int(req.RodID+req.BaitID)%len(defaultDNLFishRewards)]
			var touched []uint32
			if req.BaitID != 0 && st.takeBagItem(req.BaitID, 1) {
				touched = append(touched, req.BaitID)
			}
			st.addBagItem(caught, 1)
			touched = append(touched, caught)
			_ = w.saveDNLState(st)
			return []outboundPacket{
				{"dnl_fishing_action_ack", 1, cmdID, protocol.DNLFishingActionAck(1, caught, 1)},
				st.space0SyncNoti(touched...),
			}, nil
		}
		return []outboundPacket{{"dnl_fishing_action_ack", 1, cmdID, protocol.DNLFishingActionAck(req.A, req.B, req.RodID)}}, nil

	case protocol.CmdDNLStorageAction: // 1893
		return []outboundPacket{{"dnl_storage_action_ack", 1, cmdID, protocol.DNLStorageActionAck()}}, nil

	case protocol.CmdDNLStorageOpen,
		protocol.CmdDNLSimpleAck,
		protocol.CmdDNLLeaveVisit:
		return []outboundPacket{{"dnl_simple_ack", 1, cmdID, protocol.DNLSimpleOK()}}, nil

	default:
		return []outboundPacket{{"dnl_simple_ack", 1, cmdID, protocol.DNLSimpleOK()}}, nil
	}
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

func applyDNLBuildMutation(st *persistedDNLState, req protocol.DNLBuildActionRequest) {
	id, x, y := req.Fields[3], req.Fields[4], req.Fields[5]
	prevX, prevY := req.Fields[6], req.Fields[7]
	switch req.Category {
	case 1:
		if req.Fields[0] != 0xffff {
			st.BGID = req.Fields[0]
		}
		if req.Fields[1] != 0xffff {
			st.TileID = req.Fields[1]
		}
		if req.Fields[2] != 0xffff {
			st.Skin3ID = req.Fields[2]
		}
	case 2:
		switch req.Op {
		case 1, 2:
			if req.Op == 2 && (prevX != 0 || prevY != 0) {
				for i := range st.Buildings {
					if st.Buildings[i].X == prevX && st.Buildings[i].Y == prevY {
						st.Buildings[i].X = x
						st.Buildings[i].Y = y
						return
					}
				}
			}
			for i := range st.Buildings {
				if st.Buildings[i].TypeID == id && st.Buildings[i].X == x && st.Buildings[i].Y == y {
					st.Buildings[i].Level++
					return
				}
			}
			st.Buildings = append(st.Buildings, protocol.DNLBuilding{TypeID: id, X: x, Y: y, Level: 1})
		case 3:
			filtered := st.Buildings[:0]
			for _, b := range st.Buildings {
				if b.X == x && b.Y == y {
					continue
				}
				filtered = append(filtered, b)
			}
			st.Buildings = filtered
		}
	case 3:
		switch req.Op {
		case 1:
			st.Decos = append(st.Decos, protocol.DNLDeco{DecoID: id, X: x, Y: y})
		case 2:
			for i := range st.Decos {
				if st.Decos[i].X == prevX && st.Decos[i].Y == prevY {
					st.Decos[i].X = x
					st.Decos[i].Y = y
					return
				}
			}
		case 3:
			filtered := st.Decos[:0]
			for _, d := range st.Decos {
				if d.X == x && d.Y == y {
					continue
				}
				filtered = append(filtered, d)
			}
			st.Decos = filtered
		}
	}
}
