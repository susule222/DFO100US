package main

import (
	"context"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"math"
	"sort"
)

const adventureCollectionTable = "adventure_collection_representatives_v224"

func normalizeCollectionClass(c protocol.AdventureCollectionClass) protocol.AdventureCollectionClass {
	// The card lookup at 0x141cd0049 normalizes Dark Knight and Creator to grow 1.
	if c.Job == 9 || c.Job == 10 {
		c.Grow = 1
	}
	return c
}

func collectionClass(e protocol.AdventureCollectionEntry) protocol.AdventureCollectionClass {
	return protocol.AdventureCollectionClass{Job: byte(e.Job), Grow: byte(e.GrowType)}
}

func collectionClassKey(c protocol.AdventureCollectionClass) uint16 {
	return uint16(c.Job)<<8 | uint16(c.Grow)
}

func collectionEntry(ch storage.Character) (protocol.AdventureCollectionEntry, bool) {
	var st character.State
	if ch.ID <= 0 || ch.ID > math.MaxUint32 || ch.Profession > 15 ||
		ch.Name == "" || json.Unmarshal(ch.State, &st) != nil || st.Advancement > 5 {
		return protocol.AdventureCollectionEntry{}, false
	}
	c := normalizeCollectionClass(protocol.AdventureCollectionClass{Job: ch.Profession, Grow: st.Advancement})
	lv := max(uint32(st.Level), 1)
	awakening := st.Awakening
	if awakening > 3 || (c.Grow == 0 && character.MaxAdvancement(c.Job) > 0) {
		awakening = 0
	}
	return protocol.AdventureCollectionEntry{
		Job: int8(c.Job), GrowType: int8(c.Grow), Level: lv,
		CharID: uint32(ch.ID), Name: ch.Name, Awakening: awakening,
		// The local character save has no separate native Expertise rank.
		// Do not substitute character level or Expert Job (profession) EXP.
	}, true
}

func adventureCollectionCandidates(ctx context.Context, store *storage.Store, account int64, class protocol.AdventureCollectionClass) ([]protocol.AdventureCollectionEntry, error) {
	chars, err := store.Characters(ctx, account)
	if err != nil {
		return nil, err
	}
	class = normalizeCollectionClass(class)
	var candidates []protocol.AdventureCollectionEntry
	for _, ch := range chars {
		row, ok := collectionEntry(ch)
		if ok && collectionClass(row) == class {
			candidates = append(candidates, row)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Level != candidates[j].Level {
			return candidates[i].Level > candidates[j].Level
		}
		return candidates[i].CharID < candidates[j].CharID
	})
	return candidates, nil
}

func saveAdventureRepresentative(store *storage.Store, account int64, class protocol.AdventureCollectionClass, charID uint32) error {
	key := adventureClubKey(account)
	return store.Database().Mutate(func(tx *db100.Tx) error {
		var selected map[uint16]uint32
		if _, err := tx.Get(adventureCollectionTable, key, &selected); err != nil {
			return err
		}
		if selected == nil {
			selected = make(map[uint16]uint32)
		}
		selected[collectionClassKey(normalizeCollectionClass(class))] = charID
		return tx.Put(adventureCollectionTable, key, selected)
	})
}

// Representatives are presentation state; selecting a lower-level main must
// not change which character determines a class's achievement progression.
func adventureRepresentatives(store *storage.Store, account int64, unlocked []protocol.AdventureCollectionEntry) []protocol.AdventureCollectionEntry {
	if store == nil || len(unlocked) == 0 {
		return unlocked
	}
	var selected map[uint16]uint32
	if _, err := store.Database().Get(adventureCollectionTable, adventureClubKey(account), &selected); err != nil || len(selected) == 0 {
		return unlocked
	}
	chars, err := store.Characters(context.Background(), account)
	if err != nil {
		return unlocked
	}
	byID := make(map[uint32]protocol.AdventureCollectionEntry, len(chars))
	for _, ch := range chars {
		if row, ok := collectionEntry(ch); ok {
			byID[row.CharID] = row
		}
	}
	out := append([]protocol.AdventureCollectionEntry(nil), unlocked...)
	for i, row := range out {
		c := collectionClass(row)
		if id, pinned := selected[collectionClassKey(c)]; pinned {
			if id == 0 {
				// Explicit clear: preserve the unlocked portrait but no main.
				out[i] = protocol.AdventureCollectionEntry{Job: row.Job, GrowType: row.GrowType}
			} else if chosen, ok := byID[id]; ok && collectionClass(chosen) == c {
				out[i] = chosen
			}
		}
	}
	return out
}

func (w *worldSession) handleAdventureCollection(ctx context.Context, cmd uint16, p []byte, st persistedAdventureClub) ([]outboundPacket, map[string]any, error) {
	store := w.characters.Store
	serverID := aradAdventureServerID(w)
	ack := func(name string, body []byte, fields map[string]any) ([]outboundPacket, map[string]any, error) {
		return []outboundPacket{{Name: name, Kind: 1, ID: cmd, Payload: body}}, fields, nil
	}
	refuse := func(reason string) ([]outboundPacket, map[string]any, error) {
		return ack("adventure_collection_refused", adventureRefusal(3), map[string]any{"reason": reason})
	}
	switch cmd {
	case protocol.CmdAdventureCollectionQuery:
		class, err := protocol.DecodeAdventureCollectionQuery(p)
		if err != nil {
			return refuse(err.Error())
		}
		rows, err := adventureCollectionCandidates(ctx, store, w.account, class)
		if err != nil {
			return nil, nil, err
		}
		return ack("adventure_collection_query_ack", protocol.AdventureCollectionQueryAck(serverID, rows),
			map[string]any{"job": class.Job, "grow": class.Grow, "candidates": len(rows)})
	case protocol.CmdAdventureCollectionUpdate:
		sel, err := protocol.DecodeAdventureCollectionUpdate(p)
		if err != nil {
			return refuse(err.Error())
		}
		if sel.ServerID != serverID {
			return refuse("collection character is not on this server")
		}
		rows, err := adventureCollectionCandidates(ctx, store, w.account, sel.Class)
		if err != nil {
			return nil, nil, err
		}
		for _, row := range rows {
			if row.CharID != sel.CharID {
				continue
			}
			if err := saveAdventureRepresentative(store, w.account, sel.Class, sel.CharID); err != nil {
				return nil, nil, err
			}
			// The client also copies this 3-byte marker into the weekly tab.
			// Echo its existing value; selection does not change weekly pins.
			return ack("adventure_collection_update_ack", protocol.AdventureCollectionUpdateAck(st.Markers[0], row, serverID),
				map[string]any{"job": sel.Class.Job, "grow": sel.Class.Grow, "char_id": sel.CharID})
		}
		return refuse("collection character is not an owned candidate for this class")
	case protocol.CmdAdventureCollectionClear:
		class, err := protocol.DecodeAdventureCollectionClear(p)
		if err != nil {
			return refuse(err.Error())
		}
		rows, err := adventureCollectionCandidates(ctx, store, w.account, class)
		if err != nil {
			return nil, nil, err
		}
		if len(rows) == 0 {
			return refuse("no owned characters for this collection class")
		}
		if err := saveAdventureRepresentative(store, w.account, class, 0); err != nil {
			return nil, nil, err
		}
		return ack("adventure_collection_clear_ack", []byte{1}, map[string]any{"job": class.Job, "grow": class.Grow})
	}
	return refuse("unsupported character collection command")
}
