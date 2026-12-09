package main

import (
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"strconv"
)

const guideFlagsTable = "character_guide_flags_v224"

type persistedGuideFlags struct {
	Kind0Mask      uint64 `json:"kind0_mask"`
	SkillGuideMask []byte `json:"skill_guide_mask"`
}

func recordGuideFlag(store *storage.Store, characterID int64, upd protocol.GuideFlagUpdate) error {
	if store == nil || characterID <= 0 {
		return nil
	}
	key := strconv.FormatInt(characterID, 10)
	return store.Database().Mutate(func(tx *db100.Tx) error {
		var rec persistedGuideFlags
		ok, err := tx.Get(guideFlagsTable, key, &rec)
		if err != nil {
			return err
		}
		if len(rec.SkillGuideMask) != protocol.SkillGuideBytes {
			next := make([]byte, protocol.SkillGuideBytes)
			copy(next, rec.SkillGuideMask)
			rec.SkillGuideMask = next
		}
		switch upd.Kind {
		case 0:
			if upd.Index >= protocol.GuideMaxKind0ID {
				return nil
			}
			bit := uint64(1) << upd.Index
			if ok && (rec.Kind0Mask&bit) != 0 {
				return nil
			}
			rec.Kind0Mask |= bit
		case 1:
			if upd.Index >= protocol.SkillGuideMaxID {
				return nil
			}
			byteIdx := int(upd.Index) >> 3
			bitMask := byte(1 << (upd.Index & 7))
			if ok && (rec.SkillGuideMask[byteIdx]&bitMask) != 0 {
				return nil
			}
			rec.SkillGuideMask[byteIdx] |= bitMask
		default:
			return nil
		}
		return tx.Put(guideFlagsTable, key, rec)
	})
}

// guideFlagsOnEntry builds NOTI 1362 (0x552) so the client restores both
// kind=0 guide completion bits (+0x08) and kind=1 in-dungeon skill guide
// banner bits (+0x120..+0x15F -> g_seenSkillGuide[512] at 0x14974ba90) on
// character select, preventing already-seen skill tutorial banners from
// popping up on every dungeon run or relog.
func guideFlagsOnEntry(store *storage.Store, characterID int64) ([]byte, error) {
	if store == nil || characterID <= 0 {
		return protocol.GuideFlagsPayload(0, nil), nil
	}
	var rec persistedGuideFlags
	ok, err := store.Database().Get(guideFlagsTable, strconv.FormatInt(characterID, 10), &rec)
	if err != nil {
		return nil, err
	}
	if !ok {
		return protocol.GuideFlagsPayload(0, nil), nil
	}
	return protocol.GuideFlagsPayload(rec.Kind0Mask, rec.SkillGuideMask), nil
}
