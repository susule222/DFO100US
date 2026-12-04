package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func (w *worldSession) wisdomTicketBoxAt(slot uint16) uint32 {
	if w == nil || slot == 0 {
		return 0
	}
	b, err := inventory.ReadBag(w.role.State)
	if err != nil {
		return 0
	}
	for _, it := range b.Items {
		if it.Slot == slot && it.Amount != 0 && catalog.WisdomTicketBox(it.Template) {
			return it.Template
		}
	}
	return 0
}

func (w *worldSession) openWisdomTicketBox(ctx context.Context, frame, body []byte, now time.Time) ([]outboundPacket, error) {
	who, _, ok := w.wisdomScope(now)
	if !ok || w.activeDungeon != nil || w.inTutorial || w.selectingDungeon || len(frame) == 0 || len(body) != 8 ||
		binary.LittleEndian.Uint32(body[2:6]) != 1 || binary.LittleEndian.Uint16(body[6:]) != 0 {
		return nil, fmt.Errorf("Wisdom ticket box not available")
	}
	slot := binary.LittleEndian.Uint16(body)
	box := w.wisdomTicketBoxAt(slot)
	count := w.wisdom.ticketBoxes[box]
	if count == 0 || w.wisdom.ticket.ID != catalog.WisdomTicketTemplate {
		return nil, fmt.Errorf("Wisdom ticket box or source not known")
	}
	src := catalog.LootCatalog{Source: w.loot.Catalog.Source, Items: map[uint32]catalog.LootItem{
		box: w.wisdom.offers[box].Item, catalog.WisdomTicketTemplate: w.wisdom.ticket,
	}}
	var update []byte
	key := fmt.Sprintf("wisdom160/%s/%x", who.Season, sha256.Sum256(frame))
	saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, who.Account, who.Role, who.Source, key, "us224-wisdom-ticket-box", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, err := inventory.ReadBag(c.State)
		if err != nil || !unlockedStackAt(bag, slot, box) {
			return nil, nil, fmt.Errorf("Wisdom ticket box missing or locked")
		}
		bag, _, err = bag.Consume(src, slot, box)
		if err != nil {
			return nil, nil, err
		}
		bag, prize, err := bag.Add(src, w.loot.BagRules, catalog.WisdomTicketTemplate, count)
		if err != nil {
			return nil, nil, err
		}
		update, err = stackUpdate(bag, slot, prize)
		if err != nil {
			return nil, nil, err
		}
		next, err := inventory.SaveBag(c.State, bag)
		return next, json.RawMessage(`{}`), err
	})
	if err != nil || !applied {
		if err == nil {
			err = fmt.Errorf("Wisdom ticket box already opened")
		}
		return nil, err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	ack := binary.LittleEndian.AppendUint32([]byte{1, 0}, box)
	ack = binary.LittleEndian.AppendUint16(ack, slot)
	ack = binary.LittleEndian.AppendUint32(ack, 0)
	ack = binary.LittleEndian.AppendUint16(ack, 1)
	ack = binary.LittleEndian.AppendUint32(ack, catalog.WisdomTicketTemplate)
	ack = binary.LittleEndian.AppendUint32(ack, count)
	ack = append(ack, 0, 0)
	return []outboundPacket{{"event_4165_ticket_box", 1, 160, ack}, {"event_4165_ticket_inventory", 0, 14, update}}, nil
}
