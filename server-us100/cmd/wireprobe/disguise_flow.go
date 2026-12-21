package main

import (
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"fmt"
)

func (w *worldSession) entryBasicProbe(role storage.Character) ([]byte, error) {
	return w.characters.EntryBasicProbeWithDisguise(role, w.channelCtx, w.disguiseType, w.disguiseIndex)
}

func (w *worldSession) clearDisguiseState() {
	if w == nil {
		return
	}
	w.disguiseType = 0
	w.disguiseIndex = 0
	w.disguiseItem = 0
}

func (w *worldSession) inTownForAppearanceSync() bool {
	return w != nil &&
		w.activeDungeon == nil &&
		!w.selectingDungeon &&
		w.role.WireID != 0 &&
		w.role.WireID != 0xffff &&
		w.role.Name != ""
}

// handleDisguise answers CMD 211 (0xd3). The client has no ACK 211 handler and
// instead watches [userInfo+0x3e0] / [userInfo+0x3e4] populated by NOTI 2 mode 0.
// Do not require r.ItemTemplate to remain in the bag: 1-stack consumable disguise
// items are already removed by CMD 44 before ACK 44 triggers CMD 211.
func (w *worldSession) handleDisguise(p []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 || w.characters == nil {
		return nil, fmt.Errorf("disguise before character selection")
	}
	r, err := protocol.DecodeDisguise(p)
	if err != nil {
		return nil, err
	}
	if r.Type == 0 {
		w.clearDisguiseState()
	} else {
		w.disguiseType = r.Type
		w.disguiseIndex = r.Index
		w.disguiseItem = r.ItemTemplate
	}
	if !w.inTownForAppearanceSync() {
		return nil, nil
	}
	body, err := w.entryBasicProbe(w.role)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{{"disguise_appearance_updated", 0, 2, body}}, nil
}

// handleDisguiseEnd answers CMD 212 (0xd4) when the disguise timer expires or
// the player cancels disguise.
func (w *worldSession) handleDisguiseEnd() ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 || w.characters == nil {
		return nil, fmt.Errorf("disguise end before character selection")
	}
	w.clearDisguiseState()
	if !w.inTownForAppearanceSync() {
		return nil, nil
	}
	body, err := w.entryBasicProbe(w.role)
	if err != nil {
		return nil, err
	}
	return []outboundPacket{{"disguise_cleared_appearance_updated", 0, 2, body}}, nil
}
