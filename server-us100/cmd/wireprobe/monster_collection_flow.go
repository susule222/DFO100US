package main

import (
	"context"
	"crypto/rand"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/binary"
	"fmt"
	"math/big"
	"sort"
	"sync/atomic"
	"time"
)

var mcEventSeq uint64

func mcNextEventID() uint64 {
	return atomic.AddUint64(&mcEventSeq, 1)
}

func isMonsterCollectionMaterial(tpl uint32) bool {
	switch tpl {
	case 10325889, 10325891, 10333179, // group reward materials (Ominous Crystal, Beryl, etc.)
		10330669, 10330670, 10330671, 10330672: // refine reward materials
		return true
	}
	return false
}

// isMonsterCollectionDisguise reports whether tpl is one of the 13 reusable
// [unlimited waste] 1 disguise rewards from Monster Collection rewards.cos.
func isMonsterCollectionDisguise(tpl uint32) bool {
	if tpl >= 10332015 && tpl <= 10332024 {
		return true
	}
	switch tpl {
	case 10333958, 10335626, 10336359:
		return true
	}
	return false
}

func (w *worldSession) mcRandIntn(n int) int {
	if n <= 1 {
		return 0
	}
	if w != nil && w.mcRand != nil {
		return w.mcRand(n)
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return int(time.Now().UnixNano() % int64(n))
	}
	return int(v.Int64())
}

func (w *worldSession) mcStore() *storage.Store {
	if w == nil {
		return nil
	}
	if w.characters != nil && w.characters.Store != nil {
		return w.characters.Store
	}
	if w.loot != nil && w.loot.Store != nil {
		return w.loot.Store
	}
	return nil
}

// prepareMonsterCollectionEntry builds NOTI 2207 and NOTI 2209 for character entry.
func prepareMonsterCollectionEntry(store *storage.Store, cat *catalog.MonsterCollectionCatalog, account int64) (infoPayload, rewardPayload []byte, err error) {
	if cat == nil {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec, err := store.LoadMonsterCollection(ctx, account)
	if err != nil {
		return nil, nil, err
	}
	infoPayload = protocol.MonsterCollectionInfo(storage.AllMonsterCollectionEntries(rec, cat))
	rewardPayload = protocol.MonsterCollectionGroupRewardInfo(storage.AllMonsterCollectionRewardEntries(rec))
	return infoPayload, rewardPayload, nil
}

func (w *worldSession) handleMonsterCollectionCommand(ctx context.Context, cmd uint16, payload []byte) ([]outboundPacket, error) {
	if w == nil || w.monsterCollection == nil || w.account <= 0 {
		return nil, fmt.Errorf("monster collection unavailable")
	}
	store := w.mcStore()
	if store == nil {
		return nil, fmt.Errorf("monster collection store unavailable")
	}
	switch cmd {
	case protocol.CmdMonsterCollectionConversion:
		return w.handleMonsterCollectionConversion(ctx, store, payload)
	case protocol.CmdMonsterCollectionUpgrade:
		return w.handleMonsterCollectionUpgrade(ctx, store, payload)
	case protocol.CmdMonsterCollectionGroupReward:
		return w.handleMonsterCollectionGroupReward(ctx, store, payload)
	default:
		return nil, fmt.Errorf("unexpected monster collection cmd %d", cmd)
	}
}

func (w *worldSession) handleMonsterCollectionConversion(ctx context.Context, store *storage.Store, payload []byte) ([]outboundPacket, error) {
	failAck := func() ([]outboundPacket, error) {
		return []outboundPacket{{"mc_conversion_ack", 1, protocol.CmdMonsterCollectionConversion, protocol.MonsterCollectionConversionAck(false, 0)}}, nil
	}
	req, err := protocol.DecodeMonsterCollectionConversion(payload)
	if err != nil {
		return nil, err
	}
	if req.Count == 0 || req.Count > storage.MonsterPieceMaxStack {
		return failAck()
	}
	cat := w.monsterCollection
	piece, ok := cat.PieceByNo(req.PieceNo)
	if !ok || piece.CollectionNo != req.CollectionNo {
		return failAck()
	}

	var (
		targetPiece *catalog.MonsterCollectionPiece
		gained      uint32
		reason      byte
		convResult  byte
		bonusBoxID  uint32
		bonusBoxes  uint32
		updatedRec  storage.MonsterCollectionRecord
		valid       bool
	)

	switch req.Mode {
	case protocol.MonsterCollectionModeRefine:
		if piece.RefineCost == 0 || piece.Grade >= 5 {
			return failAck()
		}
		targetPiece, ok = cat.PieceByCollectionGrade(piece.CollectionNo, piece.Grade+1)
		if !ok {
			return failAck()
		}
		totalCost := uint64(piece.RefineCost) * uint64(req.Count)
		if totalCost == 0 || totalCost > storage.MonsterPieceMaxStack {
			return failAck()
		}
		reason = protocol.MonsterPieceReasonRefine
		if req.Count == 1 {
			convResult = protocol.MonsterConvResultRefineSingle
		} else {
			convResult = protocol.MonsterConvResultMulti
		}
		if len(piece.RefineRewardItems) > 0 && piece.RefineRewardItems[0] > 0 {
			bonusBoxID = piece.RefineRewardItems[0]
			// 20% chance per refine count to grant the bonus refine reward box (10330664..10330667).
			for i := uint32(0); i < req.Count; i++ {
				if w.mcRandIntn(100) < 20 {
					bonusBoxes++
				}
			}
			if bonusBoxes > 0 {
				convResult = protocol.MonsterConvResultBonus
			}
		}
		updatedRec, err = store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
			if uint64(r.Pieces[piece.No]) < totalCost {
				return nil
			}
			added, capped := r.AddPiece(targetPiece.No, req.Count)
			if added == 0 && capped {
				return nil
			}
			r.Pieces[piece.No] -= uint32(totalCost)
			gained = added
			valid = true
			return nil
		})
		if err != nil {
			return nil, err
		}

	case protocol.MonsterCollectionModeDecompose:
		if piece.DecomposeCost == 0 || piece.Grade <= 1 {
			return failAck()
		}
		targetPiece, ok = cat.PieceByCollectionGrade(piece.CollectionNo, piece.Grade-1)
		if !ok {
			return failAck()
		}
		totalCost := uint64(piece.DecomposeCost) * uint64(req.Count)
		if totalCost == 0 || totalCost > storage.MonsterPieceMaxStack {
			return failAck()
		}
		returnPerOp := uint32(1)
		if piece.DecomposeReturnRate >= 100 {
			returnPerOp = piece.DecomposeReturnRate / 100
		}
		wantGain := uint64(returnPerOp) * uint64(req.Count)
		if wantGain > storage.MonsterPieceMaxStack {
			wantGain = storage.MonsterPieceMaxStack
		}
		reason = protocol.MonsterPieceReasonDecompose
		convResult = protocol.MonsterConvResultMulti
		updatedRec, err = store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
			if uint64(r.Pieces[piece.No]) < totalCost {
				return nil
			}
			added, capped := r.AddPiece(targetPiece.No, uint32(wantGain))
			if added == 0 && capped {
				return nil
			}
			r.Pieces[piece.No] -= uint32(totalCost)
			gained = added
			valid = true
			return nil
		})
		if err != nil {
			return nil, err
		}

	default:
		return failAck()
	}

	if !valid || gained == 0 || targetPiece == nil {
		return failAck()
	}

	// CRITICAL DFO.exe send order: NOTI 2211 -> NOTI 2208 -> (optional NOTI 14) -> CMD 2021 ACK.
	deltas := []protocol.MonsterCollectionPieceDelta{{
		CollectionNo: req.CollectionNo,
		PieceNo:      targetPiece.No,
		Delta:        gained,
		Reason:       reason,
	}}
	snap := storage.CollectionPieceSnapshot(updatedRec, cat, req.CollectionNo)
	out := []outboundPacket{
		{"mc_piece_data_updated", 0, protocol.NotiMonsterCollectionPieceUpdate, protocol.MonsterCollectionPieceUpdate(deltas, bonusBoxes)},
		{"mc_collection_updated", 0, protocol.NotiMonsterCollectionUpdate, protocol.MonsterCollectionUpdate(snap)},
	}
	if bonusBoxID > 0 && bonusBoxes > 0 {
		evKey := fmt.Sprintf("mc_refine_bonus:%d:%d:%d", w.account, time.Now().UnixNano(), mcNextEventID())
		if bonusPkts, berr := w.grantActivityReward(ctx, evKey, "us100-mc-refine-bonus-v1", 0, bonusBoxID, bonusBoxes, 0, "", 0); berr == nil {
			out = append(out, bonusPkts...)
		}
	}
	out = append(out, outboundPacket{"mc_conversion_ack", 1, protocol.CmdMonsterCollectionConversion, protocol.MonsterCollectionConversionAck(true, convResult)})
	return out, nil
}

func (w *worldSession) handleMonsterCollectionUpgrade(ctx context.Context, store *storage.Store, payload []byte) ([]outboundPacket, error) {
	failAck := func() ([]outboundPacket, error) {
		return []outboundPacket{{"mc_upgrade_ack", 1, protocol.CmdMonsterCollectionUpgrade, protocol.MonsterCollectionSimpleAck(false)}}, nil
	}
	collNo, err := protocol.DecodeMonsterCollectionUpgrade(payload)
	if err != nil {
		return nil, err
	}
	cat := w.monsterCollection
	coll, ok := cat.CollectionByNo(collNo)
	if !ok {
		return failAck()
	}

	var upgraded bool
	updatedRec, err := store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
		curGrade := r.Grades[collNo]
		req, canUpgrade := coll.GradeReq(curGrade)
		if !canUpgrade {
			return nil
		}
		if r.Pieces[req.PieceNo] < req.RequiredCount {
			return nil
		}
		r.Pieces[req.PieceNo] -= req.RequiredCount
		r.Grades[collNo] = curGrade + 1
		upgraded = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !upgraded {
		return failAck()
	}
	snap := storage.CollectionPieceSnapshot(updatedRec, cat, collNo)
	return []outboundPacket{
		{"mc_collection_updated", 0, protocol.NotiMonsterCollectionUpdate, protocol.MonsterCollectionUpdate(snap)},
		{"mc_upgrade_ack", 1, protocol.CmdMonsterCollectionUpgrade, protocol.MonsterCollectionSimpleAck(true)},
	}, nil
}

func (w *worldSession) handleMonsterCollectionGroupReward(ctx context.Context, store *storage.Store, payload []byte) ([]outboundPacket, error) {
	failAck := func() ([]outboundPacket, error) {
		return []outboundPacket{{"mc_group_reward_ack", 1, protocol.CmdMonsterCollectionGroupReward, protocol.MonsterCollectionSimpleAck(false)}}, nil
	}
	groupNo, rewardIndex, err := protocol.DecodeMonsterCollectionGroupReward(payload)
	if err != nil {
		return nil, err
	}
	cat := w.monsterCollection
	group, ok := cat.GroupByNo(groupNo)
	if !ok {
		return failAck()
	}
	tier, ok := group.RewardByIndex(rewardIndex)
	if !ok || tier.ItemID == 0 || tier.Count == 0 {
		return failAck()
	}

	var (
		claimed    bool
		updatedRec storage.MonsterCollectionRecord
	)
	updatedRec, err = store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
		if r.HasClaimedReward(groupNo, tier.Index) {
			return nil
		}
		if r.GroupStars(group) < tier.RequiredStars {
			return nil
		}
		r.MarkRewardClaimed(groupNo, tier.Index)
		claimed = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !claimed {
		return failAck()
	}

	var out []outboundPacket
	evKey := fmt.Sprintf("mc_group_reward:%d:%d:%d", w.account, groupNo, tier.Index)
	rewardPkts, rerr := w.grantActivityReward(ctx, evKey, "us100-mc-reward-v1", 0, tier.ItemID, tier.Count, 0, "", 0)
	if rerr != nil {
		// Roll back claimed mark so player can retry after freeing bag space.
		_, _ = store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
			list := r.ClaimedRewards[groupNo]
			filtered := make([]uint16, 0, len(list))
			for _, idx := range list {
				if idx != tier.Index {
					filtered = append(filtered, idx)
				}
			}
			r.ClaimedRewards[groupNo] = filtered
			return nil
		})
		return failAck()
	}
	out = append(out, rewardPkts...)
	out = append(out,
		outboundPacket{"mc_group_reward_updated", 0, protocol.NotiMonsterCollectionGroupRewardUpdate, protocol.MonsterCollectionGroupRewardUpdate(groupNo, updatedRec.ClaimedRewards[groupNo])},
		outboundPacket{"mc_group_reward_ack", 1, protocol.CmdMonsterCollectionGroupReward, protocol.MonsterCollectionSimpleAck(true)},
	)
	return out, nil
}

// grantMonsterCollectionPiece adds delta of pieceNo to the account and emits
// NOTI 2211 (reason=3) + NOTI 2208, or NOTI 2212 if already capped.
func (w *worldSession) grantMonsterCollectionPiece(ctx context.Context, piece *catalog.MonsterCollectionPiece, delta uint32, reason byte) []outboundPacket {
	if w == nil || w.monsterCollection == nil || piece == nil || delta == 0 || w.account <= 0 {
		return nil
	}
	store := w.mcStore()
	if store == nil {
		return nil
	}
	var (
		added  uint32
		capped bool
	)
	rec, err := store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
		added, capped = r.AddPiece(piece.No, delta)
		return nil
	})
	if err != nil {
		return nil
	}
	if added == 0 && capped {
		return []outboundPacket{
			{"mc_piece_failed_cap", 0, protocol.NotiMonsterCollectionPieceFailed, protocol.MonsterCollectionPieceFailed(piece.No, delta)},
		}
	}
	if added == 0 {
		return nil
	}
	deltas := []protocol.MonsterCollectionPieceDelta{{
		CollectionNo: piece.CollectionNo,
		PieceNo:      piece.No,
		Delta:        added,
		Reason:       reason,
	}}
	snap := storage.CollectionPieceSnapshot(rec, w.monsterCollection, piece.CollectionNo)
	return []outboundPacket{
		{"mc_piece_acquired", 0, protocol.NotiMonsterCollectionPieceUpdate, protocol.MonsterCollectionPieceUpdate(deltas, 0)},
		{"mc_collection_updated", 0, protocol.NotiMonsterCollectionUpdate, protocol.MonsterCollectionUpdate(snap)},
	}
}

// grantMonsterCollectionStackable handles using a linked piece stackable item via CMD 507.
func (w *worldSession) grantMonsterCollectionStackable(ctx context.Context, templateID uint32, applied bool) ([]outboundPacket, bool) {
	if w == nil || w.monsterCollection == nil || templateID == 0 {
		return nil, false
	}
	piece, ok := w.monsterCollection.PieceByStackable(templateID)
	if !ok {
		return nil, false
	}
	if !applied {
		return nil, true
	}
	return w.grantMonsterCollectionPiece(ctx, piece, 1, protocol.MonsterPieceReasonAcquire), true
}

// onMonsterCollectionKill awards Monster Collection pieces on dungeon kills.
// Prefers exact monster.cos template matches; for US100 Lv.1-100 dungeons (whose
// monster templates do not overlap Lv.110 monster.cos), rolls a balanced piece drop
// biased toward unmaxed collections matching the kill tier (boss/hell/champion/normal).
func (w *worldSession) onMonsterCollectionKill(ctx context.Context, entity uint16, isDynamicHell bool) []outboundPacket {
	if w == nil || w.monsterCollection == nil || w.activeDungeon == nil || w.account <= 0 {
		return nil
	}
	store := w.mcStore()
	if store == nil {
		return nil
	}
	cat := w.monsterCollection
	var mon *protocol.DungeonMonster
	for i := range w.activeDungeon.Monsters {
		if w.activeDungeon.Monsters[i].Entity == entity {
			mon = &w.activeDungeon.Monsters[i]
			break
		}
	}

	isBoss := false
	isElite := isDynamicHell
	var template uint32
	if mon != nil {
		template = mon.Template
		if mon.Rank == 3 || (w.activeDungeon.Room.Boss && w.activeDungeon.RoomCleared()) {
			isBoss = true
		}
		if mon.Rank == 1 || mon.Rank == 2 {
			isElite = true
		}
	} else if isDynamicHell {
		isElite = true
	}
	if w.activeDungeon.DynamicBosses != nil && w.activeDungeon.DynamicBosses[entity] {
		isBoss = true
	}

	// Determine drop count and target tags.
	var (
		dropCount int
		tags      []string
		maxGrade  uint32
	)
	switch {
	case isBoss:
		dropCount = 2
		tags = []string{"boss", "pseudoboss"}
		maxGrade = 5
	case isElite:
		if w.mcRandIntn(100) >= 40 {
			return nil
		}
		dropCount = 1
		tags = []string{"named", "pseudoboss", "normal"}
		maxGrade = 4
	default:
		if w.mcRandIntn(100) >= 20 {
			return nil
		}
		dropCount = 1
		tags = []string{"normal"}
		maxGrade = 3
	}

	type gainedItem struct {
		collNo  uint32
		pieceNo uint32
		added   uint32
	}
	var gains []gainedItem
	updatedColls := map[uint32]struct{}{}

	rec, err := store.MutateMonsterCollection(ctx, w.account, func(r *storage.MonsterCollectionRecord) error {
		for i := 0; i < dropCount; i++ {
			var chosen *catalog.MonsterCollectionEntry
			if template > 0 {
				if exact, ok := cat.CollectionByMonster(template); ok {
					chosen = exact
				}
			}
			if chosen == nil {
				chosen = w.pickMCCollection(cat, r, tags, maxGrade)
			}
			if chosen == nil {
				return nil
			}
			grade := w.pickMCPieceGrade(chosen, r.Grades[chosen.No], maxGrade)
			piece, ok := cat.PieceByCollectionGrade(chosen.No, grade)
			if !ok {
				piece, ok = cat.PieceByCollectionGrade(chosen.No, 1)
				if !ok {
					continue
				}
			}
			added, _ := r.AddPiece(piece.No, 1)
			if added > 0 {
				gains = append(gains, gainedItem{collNo: chosen.No, pieceNo: piece.No, added: added})
				updatedColls[chosen.No] = struct{}{}
			}
		}
		return nil
	})
	if err != nil || len(gains) == 0 {
		return nil
	}

	// Merge duplicate piece deltas in the same kill batch.
	merged := make([]protocol.MonsterCollectionPieceDelta, 0, len(gains))
	idxByPiece := map[uint32]int{}
	for _, g := range gains {
		if idx, exists := idxByPiece[g.pieceNo]; exists {
			merged[idx].Delta += g.added
		} else {
			idxByPiece[g.pieceNo] = len(merged)
			merged = append(merged, protocol.MonsterCollectionPieceDelta{
				CollectionNo: g.collNo,
				PieceNo:      g.pieceNo,
				Delta:        g.added,
				Reason:       protocol.MonsterPieceReasonAcquire,
			})
		}
	}

	out := []outboundPacket{
		{"mc_piece_drop", 0, protocol.NotiMonsterCollectionPieceUpdate, protocol.MonsterCollectionPieceUpdate(merged, 0)},
	}
	collNos := make([]uint32, 0, len(updatedColls))
	for cid := range updatedColls {
		collNos = append(collNos, cid)
	}
	sort.Slice(collNos, func(i, j int) bool { return collNos[i] < collNos[j] })
	for _, cid := range collNos {
		snap := storage.CollectionPieceSnapshot(rec, cat, cid)
		out = append(out, outboundPacket{"mc_collection_updated", 0, protocol.NotiMonsterCollectionUpdate, protocol.MonsterCollectionUpdate(snap)})
	}
	return out
}

func (w *worldSession) pickMCCollection(cat *catalog.MonsterCollectionCatalog, rec *storage.MonsterCollectionRecord, tags []string, maxGrade uint32) *catalog.MonsterCollectionEntry {
	var unmaxed []*catalog.MonsterCollectionEntry
	var fallback []*catalog.MonsterCollectionEntry
	seen := map[uint32]bool{}
	activeGroups := map[uint32]bool{}
	hasCollProgress := func(e *catalog.MonsterCollectionEntry) bool {
		if rec.Grades[e.No] > 0 {
			return true
		}
		for g := uint32(1); g <= 5; g++ {
			if p, ok := cat.PieceByCollectionGrade(e.No, g); ok && rec.Pieces[p.No] > 0 {
				return true
			}
		}
		return false
	}
	for _, tag := range tags {
		for _, e := range cat.CollectionsByTag(tag) {
			if seen[e.No] {
				continue
			}
			seen[e.No] = true
			fallback = append(fallback, e)
			if hasCollProgress(e) {
				activeGroups[e.GroupNo] = true
			}
			capGrade := e.MaxGrade()
			if maxGrade > 0 && maxGrade < capGrade {
				capGrade = maxGrade
			}
			if rec.Grades[e.No] < capGrade {
				unmaxed = append(unmaxed, e)
			}
		}
	}
	candidates := unmaxed
	if len(candidates) == 0 {
		candidates = fallback
	}
	if len(candidates) > 0 {
		var inProgress []*catalog.MonsterCollectionEntry
		for _, e := range candidates {
			if hasCollProgress(e) || activeGroups[e.GroupNo] {
				inProgress = append(inProgress, e)
			}
		}
		if len(inProgress) > 0 && w.mcRandIntn(100) < 65 {
			return inProgress[w.mcRandIntn(len(inProgress))]
		}
		return candidates[w.mcRandIntn(len(candidates))]
	}
	// Final fallback across all collections.
	all := cat.OrderedCollectionNos()
	if len(all) == 0 {
		return nil
	}
	e, _ := cat.CollectionByNo(all[w.mcRandIntn(len(all))])
	return e
}

func (w *worldSession) pickMCPieceGrade(coll *catalog.MonsterCollectionEntry, curGrade, maxGrade uint32) uint32 {
	if maxGrade < 1 {
		maxGrade = 1
	}
	if maxGrade > 5 {
		maxGrade = 5
	}
	// Scale cap slightly with dungeon level when available.
	if w.activeDungeon != nil && w.activeDungeon.Definition.BasisLevel > 0 {
		lvl := w.activeDungeon.Definition.BasisLevel
		switch {
		case lvl < 30 && maxGrade > 3:
			maxGrade = 3
		case lvl < 60 && maxGrade > 4:
			maxGrade = 4
		}
	}
	needed := curGrade + 1
	if needed >= 1 && needed <= 5 && needed <= maxGrade {
		// 70% bias toward the grade needed for the next star upgrade.
		if w.mcRandIntn(100) < 70 {
			return needed
		}
	}
	// Otherwise pick uniformly in [1..maxGrade] (or [1..5] if curGrade is high).
	hi := maxGrade
	if needed <= 5 && needed > hi {
		hi = needed
	}
	return uint32(1 + w.mcRandIntn(int(hi)))
}

// suppress unused import if binary isn't used elsewhere in this file.
var _ = binary.LittleEndian
