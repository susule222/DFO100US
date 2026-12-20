package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"encoding/json"
	"fmt"
	"time"
)

func epicWishListPacket(name string, state json.RawMessage) (outboundPacket, error) {
	body, err := protocol.EpicWishList(character.EpicWishLists(state))
	if err != nil {
		return outboundPacket{}, err
	}
	return outboundPacket{name, 0, protocol.NotiEpicWishList, body}, nil
}

func epicWishDropTemplates(state json.RawMessage) []uint32 {
	lists := character.EpicWishLists(state)
	seen := map[uint32]bool{}
	var out []uint32
	for _, list := range lists {
		for _, id := range list {
			if id != 0 && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

func (w *worldSession) handleEpicWishSave(plaintext, rawFrame []byte) ([]outboundPacket, error) {
	refuse := []outboundPacket{{"epic_wish_save_refused", 1, protocol.CmdEpicWishSave, protocol.EpicWishSaveRefusal()}}
	if w == nil || w.characters == nil || w.role.ID == 0 {
		return refuse, fmt.Errorf("epic wish save requires owned selected character")
	}
	req, err := protocol.DecodeEpicWishSave(plaintext)
	if err != nil {
		return refuse, err
	}
	key := fmt.Sprintf("epic-wish/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	saved, _, err := w.characters.SaveEpicWish(ctx, w.role, key, req.List, req.Items)
	if err != nil {
		return refuse, err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	if w.drops != nil {
		w.drops.WishEpics = epicWishDropTemplates(saved.State)
	}
	noti, err := epicWishListPacket("epic_wish_list_updated", saved.State)
	if err != nil {
		return refuse, err
	}
	return []outboundPacket{
		noti,
		{"epic_wish_saved", 1, protocol.CmdEpicWishSave, protocol.EpicWishSaveSuccess()},
	}, nil
}
