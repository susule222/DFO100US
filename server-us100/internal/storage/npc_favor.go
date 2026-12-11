package storage

import (
	"dfolan/internal/db100"
	"fmt"
	"sort"
)

const npcFavorTable = "us224_npc_favor"

// NPCFavorColor persists one dyed outfit part index (0..3) and color index for an NPC.
type NPCFavorColor struct {
	Part  byte `json:"part"`
	Color byte `json:"color"`
}

// NPCFavorRecord persists a character's favor points, daily gift counter, and outfit colors for one NPC.
type NPCFavorRecord struct {
	NPCID          uint32          `json:"npc_id"`
	FavorPoints    uint32          `json:"favor_points"`
	DailyGiftCount byte            `json:"daily_gift_count,omitempty"`
	LastGiftDay    string          `json:"last_gift_day,omitempty"`
	Colors         []NPCFavorColor `json:"colors,omitempty"`
}

// CharacterNPCFavorState stores per-character NPC favor progress and bookmarked NPC IDs.
type CharacterNPCFavorState struct {
	NPCs      map[uint32]NPCFavorRecord `json:"npcs,omitempty"`
	Bookmarks []uint32                  `json:"bookmarks,omitempty"`
}

func npcFavorKey(account, charID int64) string {
	return fmt.Sprintf("%d/%d", account, charID)
}

func normalizeNPCFavorState(st *CharacterNPCFavorState) {
	if st.NPCs == nil {
		st.NPCs = map[uint32]NPCFavorRecord{}
	}
	for npcID, rec := range st.NPCs {
		rec.NPCID = npcID
		if len(rec.Colors) > 0 {
			byPart := make(map[byte]byte, len(rec.Colors))
			for _, c := range rec.Colors {
				if c.Part < 4 {
					byPart[c.Part] = c.Color
				}
			}
			parts := make([]byte, 0, len(byPart))
			for p := range byPart {
				parts = append(parts, p)
			}
			sort.Slice(parts, func(i, j int) bool { return parts[i] < parts[j] })
			clean := make([]NPCFavorColor, 0, len(parts))
			for _, p := range parts {
				clean = append(clean, NPCFavorColor{Part: p, Color: byPart[p]})
			}
			rec.Colors = clean
		}
		st.NPCs[npcID] = rec
	}
	if len(st.Bookmarks) > 0 {
		seen := make(map[uint32]bool, len(st.Bookmarks))
		dedup := make([]uint32, 0, len(st.Bookmarks))
		for _, id := range st.Bookmarks {
			if id == 0 || seen[id] {
				continue
			}
			seen[id] = true
			dedup = append(dedup, id)
		}
		st.Bookmarks = dedup
	}
}

// NPCFavorState returns the persisted NPC favor progress and bookmarks for one character.
func (s *Store) NPCFavorState(account, charID int64) (CharacterNPCFavorState, error) {
	var st CharacterNPCFavorState
	if s == nil || s.db == nil || charID == 0 {
		normalizeNPCFavorState(&st)
		return st, nil
	}
	_, err := s.db.Get(npcFavorTable, npcFavorKey(account, charID), &st)
	if err != nil {
		return CharacterNPCFavorState{}, err
	}
	normalizeNPCFavorState(&st)
	return st, nil
}

// SaveNPCFavorState persists the character's NPC favor progress and bookmarks into db100.
func (s *Store) SaveNPCFavorState(account, charID int64, st CharacterNPCFavorState) error {
	if s == nil || s.db == nil || charID == 0 {
		return nil
	}
	normalizeNPCFavorState(&st)
	return s.db.Mutate(func(tx *db100.Tx) error {
		return tx.Put(npcFavorTable, npcFavorKey(account, charID), st)
	})
}
