package storage

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"fmt"
	"sort"
)

const (
	monsterCollectionTable = "monster_collection_v224"
	MonsterPieceMaxStack   = 9999
)

// MonsterCollectionRecord persists account-wide Monster Collection progress.
type MonsterCollectionRecord struct {
	Grades         map[uint32]uint32   `json:"grades,omitempty"`          // collectionNo -> grade (0..5)
	Pieces         map[uint32]uint32   `json:"pieces,omitempty"`          // pieceNo -> count (0..9999)
	ClaimedRewards map[uint32][]uint16 `json:"claimed_rewards,omitempty"` // groupNo -> sorted unique 1-based reward indices [1..3]
}

func (r *MonsterCollectionRecord) ensureMaps() {
	if r.Grades == nil {
		r.Grades = map[uint32]uint32{}
	}
	if r.Pieces == nil {
		r.Pieces = map[uint32]uint32{}
	}
	if r.ClaimedRewards == nil {
		r.ClaimedRewards = map[uint32][]uint16{}
	}
}

// AddPiece adds delta of pieceNo capped at MonsterPieceMaxStack.
// Returns the actual amount added and whether the cap blocked the addition.
func (r *MonsterCollectionRecord) AddPiece(pieceNo, delta uint32) (added uint32, capped bool) {
	if pieceNo == 0 || delta == 0 {
		return 0, false
	}
	r.ensureMaps()
	cur := r.Pieces[pieceNo]
	if cur >= MonsterPieceMaxStack {
		return 0, true
	}
	next := uint64(cur) + uint64(delta)
	if next > MonsterPieceMaxStack {
		added = MonsterPieceMaxStack - cur
		r.Pieces[pieceNo] = MonsterPieceMaxStack
		return added, true
	}
	r.Pieces[pieceNo] = uint32(next)
	return delta, false
}

// HasClaimedReward reports whether 1-based rewardIndex has been claimed for groupNo.
func (r MonsterCollectionRecord) HasClaimedReward(groupNo uint32, rewardIndex uint16) bool {
	for _, idx := range r.ClaimedRewards[groupNo] {
		if idx == rewardIndex {
			return true
		}
	}
	return false
}

// MarkRewardClaimed records a 1-based rewardIndex as claimed (sorted unique).
func (r *MonsterCollectionRecord) MarkRewardClaimed(groupNo uint32, rewardIndex uint16) bool {
	if groupNo == 0 || rewardIndex == 0 {
		return false
	}
	r.ensureMaps()
	if r.HasClaimedReward(groupNo, rewardIndex) {
		return false
	}
	list := append(r.ClaimedRewards[groupNo], rewardIndex)
	sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
	r.ClaimedRewards[groupNo] = list
	return true
}

// GroupStars returns the total star grade across all collections in group.
func (r MonsterCollectionRecord) GroupStars(group *catalog.MonsterCollectionGroup) uint32 {
	if group == nil {
		return 0
	}
	var total uint32
	for _, cid := range group.CollectionNos {
		total += r.Grades[cid]
	}
	return total
}

// LoadMonsterCollection reads the account's Monster Collection state.
func (s *Store) LoadMonsterCollection(ctx context.Context, account int64) (MonsterCollectionRecord, error) {
	var rec MonsterCollectionRecord
	if s == nil || s.db == nil || account <= 0 {
		rec.ensureMaps()
		return rec, nil
	}
	if err := ctx.Err(); err != nil {
		return rec, err
	}
	_, err := s.db.Get(monsterCollectionTable, idKey(account), &rec)
	if err != nil {
		return rec, err
	}
	rec.ensureMaps()
	return rec, nil
}

// MutateMonsterCollection atomically loads, mutates, and persists the account's
// Monster Collection state.
func (s *Store) MutateMonsterCollection(ctx context.Context, account int64, fn func(*MonsterCollectionRecord) error) (MonsterCollectionRecord, error) {
	var rec MonsterCollectionRecord
	if s == nil || s.db == nil || account <= 0 {
		return rec, fmt.Errorf("monster collection store unavailable")
	}
	if err := ctx.Err(); err != nil {
		return rec, err
	}
	err := s.db.Mutate(func(tx *db100.Tx) error {
		if _, err := tx.Get(monsterCollectionTable, idKey(account), &rec); err != nil {
			return err
		}
		rec.ensureMaps()
		if err := fn(&rec); err != nil {
			return err
		}
		// Prune zero piece counts to keep persisted state compact.
		for k, v := range rec.Pieces {
			if v == 0 {
				delete(rec.Pieces, k)
			}
		}
		return tx.Put(monsterCollectionTable, idKey(account), rec)
	})
	return rec, err
}

// CollectionPieceSnapshot builds a deterministic NOTI 2208 entry for collNo.
func CollectionPieceSnapshot(rec MonsterCollectionRecord, cat *catalog.MonsterCollectionCatalog, collNo uint32) protocol.MonsterCollectionStateEntry {
	entry := protocol.MonsterCollectionStateEntry{
		CollectionNo: collNo,
		Grade:        rec.Grades[collNo],
	}
	if cat == nil {
		return entry
	}
	var pieces []protocol.MonsterCollectionPieceCount
	for grade := uint32(1); grade <= 5; grade++ {
		p, ok := cat.PieceByCollectionGrade(collNo, grade)
		if !ok {
			continue
		}
		if cnt := rec.Pieces[p.No]; cnt > 0 {
			pieces = append(pieces, protocol.MonsterCollectionPieceCount{
				PieceNo: p.No,
				Count:   cnt,
			})
		}
	}
	sort.Slice(pieces, func(i, j int) bool { return pieces[i].PieceNo < pieces[j].PieceNo })
	entry.Pieces = pieces
	return entry
}

// AllMonsterCollectionEntries builds deterministic NOTI 2207 entries for every
// collection that has either non-zero grade or non-zero pieces.
func AllMonsterCollectionEntries(rec MonsterCollectionRecord, cat *catalog.MonsterCollectionCatalog) []protocol.MonsterCollectionStateEntry {
	if cat == nil {
		return nil
	}
	var out []protocol.MonsterCollectionStateEntry
	for _, collNo := range cat.OrderedCollectionNos() {
		snap := CollectionPieceSnapshot(rec, cat, collNo)
		if snap.Grade > 0 || len(snap.Pieces) > 0 {
			out = append(out, snap)
		}
	}
	return out
}

// AllMonsterCollectionRewardEntries builds deterministic NOTI 2209 entries for
// every group with at least one claimed milestone reward.
func AllMonsterCollectionRewardEntries(rec MonsterCollectionRecord) []protocol.MonsterCollectionGroupRewardEntry {
	if len(rec.ClaimedRewards) == 0 {
		return nil
	}
	groups := make([]uint32, 0, len(rec.ClaimedRewards))
	for gno, list := range rec.ClaimedRewards {
		if len(list) > 0 {
			groups = append(groups, gno)
		}
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i] < groups[j] })
	out := make([]protocol.MonsterCollectionGroupRewardEntry, 0, len(groups))
	for _, gno := range groups {
		claimed := append([]uint16(nil), rec.ClaimedRewards[gno]...)
		sort.Slice(claimed, func(i, j int) bool { return claimed[i] < claimed[j] })
		out = append(out, protocol.MonsterCollectionGroupRewardEntry{
			GroupNo: gno,
			Claimed: claimed,
		})
	}
	return out
}
