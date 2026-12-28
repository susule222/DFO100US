package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

const (
	explorerCharacterCategory = 101
	explorerFameObjective     = 101002
	explorerJobLevelFirst     = 101003
	explorerJobFameFirst      = 101019
	explorerJobCount          = 16
)

// etc/achievements/achievements.cos ties these objective IDs to level groups
// 101002, 101001 and 101019. The -1 row in each group is the terminal tier.
var explorerLevelTargets = []uint32{20, 30, 40, 50, 60, 70, 80, 90, 100, 103, 106, 110}
var explorerFameTargets = []uint32{1000, 2000, 3000, 5000, 7500, 10000, 13000, 18000, 22000, 27000, 32000, 37000, 42000, 45000}
var explorerJobFameTargets = []uint32{1500, 3000, 5000, 7500, 10000, 13000, 16000, 19000, 22000, 25000, 28000, 32000}
var explorerTierPoints = []uint32{1, 2, 3, 5, 10, 15, 20, 25, 30, 35, 40, 45, 50, 55}

type explorerReward struct {
	template, count uint32
}

type explorerCategory struct {
	id         uint32
	thresholds []uint32
	rewards    [][]explorerReward // each tier's item rewards, in PVF order
}

// categories.cos maps 1 -> 100000, 100 -> 200100, 101 -> 300101.
var explorerCategories = []explorerCategory{
	{1, []uint32{50, 250, 500, 1000, 3000, 5000, 10000, 15000, 20000, 25000, 35000, 45000, 55000}, [][]explorerReward{
		{{10327325, 1}}, {{10327326, 1}}, {{10327327, 1}}, {{10327328, 1}, {100332381, 1}},
		{{10327329, 1}}, {{10327330, 1}}, {{10327331, 1}, {10327337, 1}},
		{{10327332, 1}, {10327337, 1}, {100332382, 1}}, {{10327333, 1}, {10327337, 1}},
		{{10327334, 1}, {10327337, 1}}, {{10327335, 1}, {10327337, 1}},
		{{10327336, 1}, {10327337, 1}, {100332383, 1}}, {{10327335, 1}, {10327337, 1}},
	}},
	{100, []uint32{150, 300, 500, 1000, 1500, 2000, 3000, 4500, 6000, 8000, 10000, 12504, 15000}, nil},
	{explorerCharacterCategory, []uint32{100, 230, 380, 700, 1100, 1500, 2000, 2750, 3500, 4500, 6000, 7728}, [][]explorerReward{
		{{10327264, 10}}, {{10327265, 5}}, {{10327266, 3}}, {{10327267, 3}}, {{10327268, 10}},
		{{10327268, 15}}, {{10327268, 20}}, {{10327268, 25}}, {{10327268, 30}},
		{{10327273, 1}}, {{10327274, 1}}, {{10327275, 2}},
	}},
}

type explorerGrowth struct {
	maxFame uint32
	levels  [explorerJobCount]uint32
	fame    [explorerJobCount]uint32
}

func readExplorerGrowth(ctx context.Context, store *storage.Store, account int64, eq *inventory.EquipmentCatalog) (explorerGrowth, error) {
	var growth explorerGrowth
	roster, err := store.Characters(ctx, account)
	if err != nil {
		return growth, err
	}
	for _, role := range roster {
		var hdr struct {
			Level byte `json:"level"`
		}
		if err := json.Unmarshal(role.State, &hdr); err != nil {
			return growth, fmt.Errorf("read achievement character %d: %w", role.ID, err)
		}
		fame := eq.AdventurerFame(role.State)
		growth.maxFame = max(growth.maxFame, fame)
		job := int(role.Profession)
		if job >= 0 && job < explorerJobCount {
			growth.levels[job] = max(growth.levels[job], uint32(hdr.Level))
			growth.fame[job] = max(growth.fame[job], fame)
		}
	}
	return growth, nil
}

func (g explorerGrowth) objective(id uint32) (uint32, []uint32) {
	switch {
	case id == explorerFameObjective:
		return g.maxFame, explorerFameTargets
	case id >= explorerJobLevelFirst && id < explorerJobLevelFirst+explorerJobCount:
		return g.levels[id-explorerJobLevelFirst], explorerLevelTargets
	case id >= explorerJobFameFirst && id < explorerJobFameFirst+explorerJobCount:
		return g.fame[id-explorerJobFameFirst], explorerJobFameTargets
	default:
		return 0, nil
	}
}

func explorerPoints(claims storage.ExplorerAchievementClaims) uint32 {
	var points uint32
	for id := uint32(explorerFameObjective); id < explorerJobFameFirst+explorerJobCount; id++ {
		_, targets := (explorerGrowth{}).objective(id)
		for i := uint32(0); i < min(claims.Objectives[id], uint32(len(targets))); i++ {
			points += explorerTierPoints[i]
		}
	}
	return points
}

func explorerRecord(id, value, claimed uint32, targets []uint32) protocol.AdventureAchievementRecord {
	claimed = min(claimed, uint32(len(targets)))
	if claimed > 0 {
		value = max(value, targets[claimed-1])
	}
	return protocol.AdventureAchievementRecord{ID: id, Tier: claimed + 1, Value: value}
}

func explorerCategoryRecords(claims storage.ExplorerAchievementClaims) []protocol.AdventureAchievementRecord {
	points := explorerPoints(claims)
	rows := make([]protocol.AdventureAchievementRecord, 0, len(explorerCategories))
	for _, c := range explorerCategories {
		rows = append(rows, explorerRecord(c.id, points, claims.Categories[c.id], c.thresholds))
	}
	return rows
}

func explorerAchievementSnapshot(ctx context.Context, store *storage.Store, account int64, eq *inventory.EquipmentCatalog, pinned uint32) protocol.AdventureAchievementSnapshot {
	// MainChallengeExtra is read as signed int16 at 0x140778863; never truncate >65535 COS IDs.
	snapshot := protocol.AdventureAchievementSnapshot{MainChallengeID: pinned, MainChallengeExtra: 0}
	if store == nil {
		return snapshot
	}
	claims, err := store.ExplorerAchievementClaims(account)
	if err != nil {
		return snapshot
	}
	growth, err := readExplorerGrowth(ctx, store, account, eq)
	if err != nil {
		return snapshot
	}
	snapshot.Categories = explorerCategoryRecords(claims)
	for id := uint32(explorerFameObjective); id < explorerJobFameFirst+explorerJobCount; id++ {
		value, targets := growth.objective(id)
		snapshot.Objectives = append(snapshot.Objectives, explorerRecord(id, value, claims.Objectives[id], targets))
	}
	return snapshot
}

func (w *worldSession) explorerAchievementSnapshot(ctx context.Context, pinned uint32) protocol.AdventureAchievementSnapshot {
	return explorerAchievementSnapshot(ctx, w.characters.Store, w.account, w.characters.Equipment, pinned)
}

var errExplorerNotClaimable = errors.New("achievement is unsupported, not reached, or already claimed")

func explorerReached(value, claimed uint32, thresholds []uint32) uint32 {
	for claimed < uint32(len(thresholds)) && value >= thresholds[claimed] {
		claimed++
	}
	return claimed
}

// All reward templates below were verified against the shipped .stk/.equ
// entries; many are absent from the drop-only loot catalog.
func (w *worldSession) grantExplorerReward(state json.RawMessage, reward explorerReward) (json.RawMessage, error) {
	if w.loot == nil {
		return nil, errors.New("missing achievement reward inventory rules")
	}
	awarder := inventory.Awarder{Catalog: w.loot.Catalog, Rules: w.loot.BagRules, Equipment: w.characters.Equipment}
	if reward.template >= 100332381 && reward.template <= 100332383 {
		out, _, err := awarder.GrantTitleEquipment(state, reward.template, reward.count)
		return out, err
	}
	kind := "[etc]"
	if reward.template >= 10327325 && reward.template <= 10327337 {
		kind = "[booster]"
	}
	if _, found := awarder.Catalog.Items[reward.template]; !found {
		awarder.Catalog.Items = map[uint32]catalog.LootItem{
			reward.template: {ID: reward.template, Kind: "stackable", StackableType: kind},
		}
	}
	out, _, err := awarder.Grant(state, reward.template, reward.count)
	return out, err
}

func isValidExplorerMainChallenge(id uint32) bool {
	if id == 0 {
		return true
	}
	return id >= explorerFameObjective && id < explorerJobFameFirst+explorerJobCount
}

func isExplorerCategory(id uint32) bool {
	for i := range explorerCategories {
		if explorerCategories[i].id == id {
			return true
		}
	}
	return false
}

func (w *worldSession) handleExplorerAchievementClaim(ctx context.Context, payload []byte) ([]outboundPacket, map[string]any, error) {
	refuse := func(err error) ([]outboundPacket, map[string]any, error) {
		return []outboundPacket{{"adventure_achievement_claim_refused", 1, protocol.CmdAdventureAchievementClaim, adventureRefusal(1)}},
			map[string]any{"reason": err.Error()}, nil
	}
	mode, id, err := protocol.DecodeAdventureAchievementClaim(payload)
	if err != nil {
		return refuse(err)
	}
	store := w.characters.Store
	if store == nil {
		return nil, nil, errors.New("missing achievement store")
	}
	growth, err := readExplorerGrowth(ctx, store, w.account, w.characters.Equipment)
	if err != nil {
		return nil, nil, err
	}
	var objectives, categories []protocol.AdventureAchievementRecord
	var inventoryUpdate []byte
	var points uint32
	var stageAdvanced bool
	saved, err := store.CommitExplorerAchievement(w.account, w.role.ID, func(current storage.Character, claims *storage.ExplorerAchievementClaims) (json.RawMessage, error) {
		objectives = nil
		categories = nil
		inventoryUpdate = nil
		points = 0
		stageAdvanced = false
		var state json.RawMessage
		if mode == 2 {
			value, targets := growth.objective(id)
			prev := claims.Objectives[id]
			reached := explorerReached(value, prev, targets)
			if reached == prev {
				return nil, errExplorerNotClaimable
			}
			if claims.Objectives == nil {
				claims.Objectives = make(map[uint32]uint32)
			}
			claims.Objectives[id] = reached
			objectives = []protocol.AdventureAchievementRecord{explorerRecord(id, value, reached, targets)}
		} else {
			if !isExplorerCategory(id) {
				return nil, errExplorerNotClaimable
			}
			// Parent categories 1 (Total) and 100 (Growth) roll up child 101 (Character).
			if id == 1 || id == 100 || id == explorerCharacterCategory {
				for objID := uint32(explorerFameObjective); objID < explorerJobFameFirst+explorerJobCount; objID++ {
					value, targets := growth.objective(objID)
					prev := claims.Objectives[objID]
					reached := explorerReached(value, prev, targets)
					if reached == prev {
						continue
					}
					if claims.Objectives == nil {
						claims.Objectives = make(map[uint32]uint32)
					}
					claims.Objectives[objID] = reached
					objectives = append(objectives, explorerRecord(objID, value, reached, targets))
				}
			}
		}
		points = explorerPoints(*claims)
		var pendingRewards []explorerReward
		for _, c := range explorerCategories {
			prevCat := claims.Categories[c.id]
			reachedCat := explorerReached(points, prevCat, c.thresholds)
			if reachedCat == prevCat {
				continue
			}
			stageAdvanced = true
			if claims.Categories == nil {
				claims.Categories = make(map[uint32]uint32)
			}
			claims.Categories[c.id] = reachedCat
			if len(c.rewards) != 0 {
				for _, tier := range c.rewards[prevCat:reachedCat] {
					pendingRewards = append(pendingRewards, tier...)
				}
			}
		}
		if mode == 1 && len(objectives) == 0 && !stageAdvanced {
			return nil, errExplorerNotClaimable
		}
		if len(pendingRewards) != 0 {
			state = current.State
			for _, item := range pendingRewards {
				var grantErr error
				state, grantErr = w.grantExplorerReward(state, item)
				if grantErr != nil {
					return nil, fmt.Errorf("%w: reward %d: %v", errExplorerNotClaimable, item.template, grantErr)
				}
			}
			bag, bagErr := inventory.ReadBag(state)
			if bagErr != nil {
				return nil, bagErr
			}
			inventoryUpdate, bagErr = protocol.US224InventoryUpdate(bag.Rows())
			if bagErr != nil {
				return nil, bagErr
			}
		}
		categories = explorerCategoryRecords(*claims)
		return state, nil
	})
	if errors.Is(err, errExplorerNotClaimable) {
		return refuse(err)
	}
	if err != nil {
		return nil, nil, err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	plan := []outboundPacket{{"adventure_achievement_claim_ack", 1, protocol.CmdAdventureAchievementClaim, protocol.AdventureAchievementClaimAck(categories, objectives)}}
	if stageAdvanced {
		stagePts := uint16(min(points, 0xffff))
		plan = append(plan, outboundPacket{"adventure_achievement_stage", 0, protocol.NotiAdventureAchievementStage, protocol.AdventureAchievementStageNoti(1, stagePts)})
	}
	if len(inventoryUpdate) != 0 {
		plan = append(plan, outboundPacket{"adventure_achievement_reward_inventory", 0, 14, inventoryUpdate})
	}
	return plan, map[string]any{"mode": mode, "target_id": id, "points": points}, nil
}
