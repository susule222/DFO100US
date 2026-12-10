package storage

import (
	"context"
	"encoding/hex"
	"fmt"
	"strconv"

	"dfolan/internal/db100"
)

type mapClearRow struct {
	CharacterID   int64  `json:"character_id"`
	RunID         string `json:"run_id"`
	MapID         int64  `json:"map_id"`
	SourceVersion string `json:"source_version"`
	ClearedAt     string `json:"cleared_at"`
}

func clearKey(id int64, run string, mapID uint32) string {
	return idKey(id) + "/" + run + "/" + strconv.FormatUint(uint64(mapID), 10)
}

// Native DFO US100 CTriggerInfo (0x1454bb010 / 0x1454ba150) unpacks a uint32
// quest trigger word into up to three 9-bit (0..511) remaining-count slots:
//   slot 0 = (trigger >> 0)  & 0x1FF
//   slot 1 = (trigger >> 9)  & 0x1FF
//   slot 2 = (trigger >> 18) & 0x1FF
const (
	QuestTriggerSlotBits = 9
	QuestTriggerSlotMask = uint32((1 << QuestTriggerSlotBits) - 1)
	QuestTriggerMaxSlots = 3
)

// PackQuestTriggerSlots packs 1..3 per-objective remaining counts into the
// client's 9-bit-per-slot uint32 trigger word. Single-slot counts (<= 511)
// pack identically to their raw integer value.
func PackQuestTriggerSlots(counts []uint32) (uint32, bool) {
	if len(counts) == 0 || len(counts) > QuestTriggerMaxSlots {
		return 0, false
	}
	var packed uint32
	for i, n := range counts {
		if n == 0 || n > QuestTriggerSlotMask {
			return 0, false
		}
		packed |= n << (uint(i) * QuestTriggerSlotBits)
	}
	return packed, true
}

// QuestTriggerSlot extracts the remaining count in slot (0..2) from a packed
// trigger word.
func QuestTriggerSlot(progress uint32, slot int) uint32 {
	if slot < 0 || slot >= QuestTriggerMaxSlots {
		return 0
	}
	return (progress >> (uint(slot) * QuestTriggerSlotBits)) & QuestTriggerSlotMask
}

// QuestTriggerValidForTargets reports whether progress is a valid 9-bit packed
// trigger word for targets (no unused high bits set, and every slot remaining
// count is <= its target count). Legacy flat-summed values such as 17 for
// Q3203 [4, 6, 7] fail this check because slot 0 (17) > target 0 (4).
func QuestTriggerValidForTargets(progress uint32, targets []uint32) bool {
	if len(targets) == 0 || len(targets) > QuestTriggerMaxSlots {
		return false
	}
	usedBits := uint(len(targets)) * QuestTriggerSlotBits
	if progress>>usedBits != 0 {
		return false
	}
	for i, want := range targets {
		if want == 0 || want > QuestTriggerSlotMask {
			return false
		}
		if QuestTriggerSlot(progress, i) > want {
			return false
		}
	}
	return true
}

// DecrementQuestTriggerSlots decrements each non-zero slot selected by
// slotMask by 1 without borrowing across 9-bit slot boundaries.
func DecrementQuestTriggerSlots(progress uint32, slotMask uint8) (uint32, bool) {
	changed := false
	for slot := 0; slot < QuestTriggerMaxSlots; slot++ {
		if slotMask&(1<<uint(slot)) == 0 {
			continue
		}
		rem := QuestTriggerSlot(progress, slot)
		if rem == 0 {
			continue
		}
		shift := uint(slot) * QuestTriggerSlotBits
		progress = (progress &^ (QuestTriggerSlotMask << shift)) | ((rem - 1) << shift)
		changed = true
	}
	return progress, changed
}

// ClearQuestTriggerSlots zeroes all 9-bit slots selected by slotMask.
func ClearQuestTriggerSlots(progress uint32, slotMask uint8) uint32 {
	for slot := 0; slot < QuestTriggerMaxSlots; slot++ {
		if slotMask&(1<<uint(slot)) == 0 {
			continue
		}
		shift := uint(slot) * QuestTriggerSlotBits
		progress &^= QuestTriggerSlotMask << shift
	}
	return progress
}

// QuestKillCredit identifies an active hunt quest and the specific objective
// slot bitmask (bit k = slot k in 0..2) matched by a single confirmed kill.
// Targets and Initial allow healing a legacy flat-summed DB row before
// applying the per-slot decrement.
type QuestKillCredit struct {
	ID       uint16
	SlotMask uint8
	Targets  []uint32
	Initial  uint32
}

func (s *Store) CreditQuestKill(ctx context.Context, account, characterID int64, run string, room uint32, entity uint16, source, model string, ids []uint16) (bool, error) {
	credits := make([]QuestKillCredit, 0, len(ids))
	for _, id := range ids {
		credits = append(credits, QuestKillCredit{ID: id, SlotMask: 1})
	}
	return s.CreditQuestSlotKills(ctx, account, characterID, run, room, entity, source, model, credits)
}

func (s *Store) CreditQuestSlotKills(ctx context.Context, account, characterID int64, run string, room uint32, entity uint16, source, model string, credits []QuestKillCredit) (bool, error) {
	seed, err := hex.DecodeString(run)
	if err != nil || len(seed) != 16 || room == 0 || len(source) != 64 {
		return false, fmt.Errorf("invalid quest kill evidence")
	}
	key := fmt.Sprintf("%s/%d", clearKey(characterID, run, room), entity)
	if model != "" && model != "confirmed-target-kills-v1" {
		key += "/" + model
	}
	changed := false
	err = s.db.Mutate(func(tx *db100.Tx) error {
		role, ok, e := charRowTx(tx, account, characterID, false)
		if e != nil {
			return e
		}
		if !ok || role.ConfigVersion != source {
			return ErrNoRows
		}
		if _, ok := tx.Raw("character_quest_kills", key); ok {
			return nil
		}
		for _, c := range credits {
			if c.ID == 0 || c.SlotMask == 0 {
				continue
			}
			var q questRow
			k := questKey(characterID, c.ID)
			found, e := tx.Get("character_quests", k, &q)
			if e != nil {
				return e
			}
			if !found || q.ConfigVersion != source || q.ProgressModel != model || q.Status != "accepted" || q.Progress <= 0 {
				continue
			}
			cur := uint32(q.Progress)
			repaired := false
			if len(c.Targets) > 1 && c.Initial > 0 && !QuestTriggerValidForTargets(cur, c.Targets) {
				cur = c.Initial
				repaired = true
			}
			next, dec := DecrementQuestTriggerSlots(cur, c.SlotMask)
			if dec || repaired {
				q.Progress = int64(next)
				if e = tx.Put("character_quests", k, q); e != nil {
					return e
				}
				changed = true
			}
		}
		return tx.Put("character_quest_kills", key, true)
	})
	return changed, err
}

// RepairQuestProgress migrates an accepted quest row whose stored progress was
// written under an earlier incompatible encoding (e.g. flat summed count for a
// multi-slot [hunt enemy] quest) to the verified packed trigger value.
func (s *Store) RepairQuestProgress(ctx context.Context, account, characterID int64, qid uint16, version, model string, expectedOld, repaired uint32) (bool, error) {
	if qid == 0 || qid == 65535 || len(version) != 64 || model == "" {
		return false, fmt.Errorf("invalid quest progress repair")
	}
	var applied bool
	e := s.db.Mutate(func(tx *db100.Tx) error {
		if _, ok, e := charRowTx(tx, account, characterID, true); e != nil {
			return e
		} else if !ok {
			return nil
		}
		var r questRow
		k := questKey(characterID, qid)
		found, e := tx.Get("character_quests", k, &r)
		if e != nil {
			return e
		}
		if !found || r.Status != "accepted" || r.ConfigVersion != version || r.ProgressModel != model || uint32(r.Progress) != expectedOld {
			return nil
		}
		r.Progress = int64(repaired)
		if e := tx.Put("character_quests", k, r); e != nil {
			return e
		}
		applied = true
		return nil
	})
	return applied, e
}

// ClearQuestObjectiveSlots clears the specified 9-bit trigger slots on an
// accepted multi-slot quest (for example, when clearing one dungeon of a
// cross-dungeon [hunt enemy] objective). If targets has >1 slot and the stored
// progress is a legacy flat value, it is normalized to initial before clearing.
func (s *Store) ClearQuestObjectiveSlots(ctx context.Context, account, characterID int64, qid uint16, version, model string, slotMask uint8, targets []uint32, initial uint32) (bool, error) {
	if qid == 0 || qid == 65535 || len(version) != 64 || model == "" || slotMask == 0 {
		return false, fmt.Errorf("invalid quest objective slot completion")
	}
	var applied bool
	e := s.db.Mutate(func(tx *db100.Tx) error {
		if _, ok, e := charRowTx(tx, account, characterID, true); e != nil {
			return e
		} else if !ok {
			return nil
		}
		var r questRow
		k := questKey(characterID, qid)
		found, e := tx.Get("character_quests", k, &r)
		if e != nil {
			return e
		}
		if !found || r.Status != "accepted" || r.ConfigVersion != version || r.ProgressModel != model || r.Progress == 0 {
			return nil
		}
		cur := uint32(r.Progress)
		if len(targets) > 1 && initial > 0 && !QuestTriggerValidForTargets(cur, targets) {
			cur = initial
		}
		next := ClearQuestTriggerSlots(cur, slotMask)
		if next != uint32(r.Progress) {
			r.Progress = int64(next)
			if e := tx.Put("character_quests", k, r); e != nil {
				return e
			}
		}
		applied = true
		return nil
	})
	return applied, e
}

func (s *Store) MigrateQuestObjectives(ctx context.Context) error { return nil }

// CompleteQuestObjective marks one accepted objective satisfied. The caller
// must have verified the source condition itself; this only owns the durable
// transition and refuses a quest that is not this character's accepted quest
// under the same source and progress model.
func (s *Store) CompleteQuestObjective(ctx context.Context, account, characterID int64, qid uint16, version, model string) (bool, error) {
	return s.settleObjective(ctx, account, characterID, qid, version, model, true)
}

// SettleQuestObjective is CompleteQuestObjective without the pending-progress
// requirement: an idempotent objective (meeting a source NPC) settles to
// satisfied even when a retry finds it already settled, while a kill credit
// must observe the 1->0 transition to pay out exactly once.
func (s *Store) SettleQuestObjective(ctx context.Context, account, characterID int64, qid uint16, version, model string) (bool, error) {
	return s.settleObjective(ctx, account, characterID, qid, version, model, false)
}

func (s *Store) settleObjective(ctx context.Context, account, characterID int64, qid uint16, version, model string, requirePending bool) (bool, error) {
	if qid == 0 || qid == 65535 || len(version) != 64 || model == "" {
		return false, fmt.Errorf("invalid quest objective completion")
	}
	var applied bool
	e := s.db.Mutate(func(tx *db100.Tx) error {
		if _, ok, e := charRowTx(tx, account, characterID, true); e != nil {
			return e
		} else if !ok {
			return nil
		}
		var r questRow
		found, e := tx.Get("character_quests", questKey(characterID, qid), &r)
		if e != nil {
			return e
		}
		if !found || r.Status != "accepted" || r.ConfigVersion != version || r.ProgressModel != model {
			return nil
		}
		if requirePending && r.Progress == 0 {
			return nil
		}
		if r.Progress != 0 {
			r.Progress = 0
			if e := tx.Put("character_quests", questKey(characterID, qid), r); e != nil {
				return e
			}
		}
		applied = true
		return nil
	})
	return applied, e
}

// A server-owned run supplies the map and matching source objective IDs.
// A duplicate clear must not complete a newly accepted/reaccepted quest.
func (s *Store) RecordQuestMapClear(ctx context.Context, account, characterID int64, run string, mapID uint32, version, model string, matching []uint16) (bool, error) {
	return s.recordClear(account, characterID, run, mapID, version, model, matching, "character_map_clears")
}

func (s *Store) RecordQuestDungeonClear(ctx context.Context, account, characterID int64, run string, dungeonID uint32, version, model string, matching []uint16) (bool, error) {
	return s.recordClear(account, characterID, run, dungeonID, version, model, matching, "character_dungeon_clears")
}

// RecordQuestHuntDungeonClear decrements accepted [hunt monster] quests bound to
// dungeonID once per (character, run, dungeon) when a scenario clear did not kill
// the normal boss template directly. It uses a separate ledger table so it does not
// collide with [clear a dungeon] clears on the same run.
func (s *Store) RecordQuestHuntDungeonClear(ctx context.Context, account, characterID int64, run string, dungeonID uint32, version, model string, matching []uint16) (bool, error) {
	return s.recordClear(account, characterID, run, dungeonID, version, model, matching, "character_hunt_dungeon_clears")
}

// A distinct ledger: a scene object's removal is not a monster kill or a
// clear of the whole room. One instance of this object per authored run.
func (s *Store) RecordMirkwoodScene(ctx context.Context, role Character, run, model string) (bool, error) {
	return s.recordClear(role.AccountID, role.ID, run, 13099, role.ConfigVersion, model, []uint16{3157}, "character_scene_objects")
}

func (s *Store) recordClear(account, characterID int64, run string, mapID uint32, version, model string, matching []uint16, table string) (bool, error) {
	seed, err := hex.DecodeString(run)
	if err != nil || len(seed) != 16 || mapID == 0 || len(version) != 64 || model == "" {
		return false, fmt.Errorf("invalid map clear evidence")
	}
	var recorded bool
	err = s.db.Mutate(func(tx *db100.Tx) error {
		if _, ok, e := charRowTx(tx, account, characterID, false); e != nil {
			return e
		} else if !ok {
			return ErrNoRows
		}
		key := clearKey(characterID, run, mapID)
		if ok, err := tx.Get(table, key, nil); err != nil {
			return err
		} else if ok {
			return nil // duplicate evidence: idempotent no-op
		}
		rec := mapClearRow{CharacterID: characterID, RunID: run, MapID: int64(mapID), SourceVersion: version, ClearedAt: nowStamp()}
		if e := tx.Put(table, key, rec); e != nil {
			return e
		}
		for _, qid := range matching {
			if qid == 0 || qid == 65535 {
				return fmt.Errorf("invalid quest identity")
			}
			var q questRow
			found, e := tx.Get("character_quests", questKey(characterID, qid), &q)
			if e != nil {
				return e
			}
			if !found || q.Status != "accepted" || q.Progress <= 0 || (table == "character_map_clears" && q.Progress != 1) || q.ConfigVersion != version || q.ProgressModel != model {
				continue
			}
			q.Progress--
			if e = tx.Put("character_quests", questKey(characterID, qid), q); e != nil {
				return e
			}
		}
		recorded = true
		return nil
	})
	return recorded, err
}
