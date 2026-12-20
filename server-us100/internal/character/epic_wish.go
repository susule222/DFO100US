package character

import (
	"context"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"strconv"
)

func EpicWishLists(state json.RawMessage) [protocol.EpicWishLists][]uint32 {
	var out [protocol.EpicWishLists][]uint32
	if len(state) == 0 {
		return out
	}
	var root struct {
		EpicWish map[string][]uint32 `json:"epic_wish"`
	}
	if err := json.Unmarshal(state, &root); err != nil || root.EpicWish == nil {
		return out
	}
	for k := 0; k < protocol.EpicWishLists; k++ {
		raw := root.EpicWish[strconv.Itoa(k)]
		var cleaned []uint32
		for _, id := range raw {
			if id == 0 {
				continue
			}
			cleaned = append(cleaned, id)
			if len(cleaned) == protocol.EpicWishMaxItems {
				break
			}
		}
		out[k] = cleaned
	}
	return out
}

func (s *Service) SaveEpicWish(ctx context.Context, role storage.Character, key string, list byte, items []uint32) (storage.Character, bool, error) {
	if s == nil || s.Store == nil || role.ID == 0 {
		return role, false, fmt.Errorf("epic wish save requires owned character")
	}
	if list >= protocol.EpicWishLists {
		return role, false, fmt.Errorf("invalid epic wish list %d", list)
	}
	if len(items) > protocol.EpicWishMaxItems {
		return role, false, fmt.Errorf("too many epic wish items %d", len(items))
	}
	copied := make([]uint32, len(items))
	copy(copied, items)
	saved, applied, err := s.Store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, key, "us100-epic-wish-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		lists := EpicWishLists(cur.State)
		lists[list] = copied
		stored := make(map[string][]uint32, protocol.EpicWishLists)
		for k := 0; k < protocol.EpicWishLists; k++ {
			if lists[k] == nil {
				stored[strconv.Itoa(k)] = []uint32{}
			} else {
				stored[strconv.Itoa(k)] = lists[k]
			}
		}
		var obj map[string]json.RawMessage
		if e := json.Unmarshal(cur.State, &obj); e != nil {
			return nil, nil, e
		}
		wb, e := json.Marshal(stored)
		if e != nil {
			return nil, nil, e
		}
		obj["epic_wish"] = wb
		raw, e := json.Marshal(obj)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{
			"list":  list,
			"items": stored[strconv.Itoa(int(list))],
		})
		return raw, receipt, e
	})
	if err != nil {
		return role, false, err
	}
	saved.WireID = role.WireID
	return saved, applied, nil
}
