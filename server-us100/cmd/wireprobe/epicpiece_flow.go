package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// handleEpicDictionaryCraft handles US224 CMD 780 (0x30c) — crafting an Epic
// equipment item in town from Epic Pieces (us224_account_materials / NOTI 1140),
// Legendary Souls (10099775), and Epic Souls (10158124).
//
// CRITICAL: 0/1334 recipe outputs in etc/epicpieceinfo.etc appear in the
// monster-drop equipment.generated.json pool, so this MUST use
// b.AddRawEquipment(...) rather than b.AddEquipment(...).
func (w *worldSession) handleEpicDictionaryCraft(ctx context.Context, payload, rawFrame []byte) ([]outboundPacket, error) {
	failAck := func() ([]outboundPacket, error) {
		return []outboundPacket{{"epic_dict_craft_fail", 1, protocol.CmdEpicDictionaryCraft, protocol.EpicDictionaryCraftAck(false)}}, nil
	}
	if w == nil || w.epicPiece == nil || w.loot == nil || w.loot.Store == nil || w.role.ID == 0 || w.account == 0 {
		return failAck()
	}
	// Client only allows crafting while in town (DFO_unpacked.exe 0x143a538f0 == 1).
	if w.activeDungeon != nil || w.selectingDungeon {
		return failAck()
	}
	req, err := protocol.DecodeEpicDictionaryCraft(payload)
	if err != nil {
		return nil, err
	}
	recipe, ok := w.epicPiece.RecipeForEpic(req.EpicID)
	if !ok || len(recipe.Materials) == 0 {
		return failAck()
	}

	var key string
	if len(rawFrame) > 0 {
		sum := sha256.Sum256(rawFrame)
		key = "epic-craft:" + hex.EncodeToString(sum[:12])
	} else {
		key = fmt.Sprintf("epic-craft:%d:%d:%d", w.role.ID, req.EpicID, time.Now().UnixNano())
	}

	var craftedSlot uint16
	saved, finalMats, applied, err := w.loot.Store.CommitCharacterEventWithMaterialDeltas(
		ctx,
		w.account,
		w.role.ID,
		w.role.ConfigVersion,
		key,
		"US224-epic-dict-craft-v1",
		func(current storage.Character, mats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
			deltas := make(map[uint32]int64, len(recipe.Materials))
			for _, m := range recipe.Materials {
				if m.ID == 0 || m.Amount == 0 {
					continue
				}
				if mats[m.ID] < m.Amount {
					return nil, nil, nil, fmt.Errorf("insufficient material %d: have %d need %d", m.ID, mats[m.ID], m.Amount)
				}
				deltas[m.ID] -= int64(m.Amount)
			}
			b, e := inventory.ReadBag(current.State)
			if e != nil {
				return nil, nil, nil, e
			}
			dur := inventory.OrdinaryEquipmentDurability(req.EpicID)
			var slots []uint16
			b, slots, e = b.AddRawEquipment(w.loot.BagRules.EquipmentSlots, req.EpicID, dur, 1)
			if e != nil {
				return nil, nil, nil, e
			}
			if len(slots) > 0 {
				craftedSlot = slots[0]
			}
			updated, e := inventory.SaveBag(current.State, b)
			if e != nil {
				return nil, nil, nil, e
			}
			receipt, e := json.Marshal(map[string]any{
				"epic_id": req.EpicID,
				"slot":    craftedSlot,
				"deltas":  deltas,
			})
			return updated, receipt, deltas, e
		},
	)
	if err != nil {
		return failAck()
	}
	saved.WireID = w.role.WireID
	w.role = saved

	plan := []outboundPacket{
		{"epic_dict_craft_ack", 1, protocol.CmdEpicDictionaryCraft, protocol.EpicDictionaryCraftAck(true)},
	}
	if !applied {
		// Replayed idempotent frame: still refresh client counts and bag cleanly.
	}

	pieceIDs := make([]uint32, 0, len(recipe.Materials))
	seenPiece := map[uint32]bool{}
	for _, m := range recipe.Materials {
		if m.ID != 0 && !inventory.IsAccountCubeOrSoul(m.ID) && !seenPiece[m.ID] {
			seenPiece[m.ID] = true
			pieceIDs = append(pieceIDs, m.ID)
		}
	}
	sort.Slice(pieceIDs, func(i, j int) bool { return pieceIDs[i] < pieceIDs[j] })
	if len(pieceIDs) > 0 {
		entries := make([]protocol.AccountMaterialEntry, 0, len(pieceIDs))
		for _, id := range pieceIDs {
			entries = append(entries, protocol.AccountMaterialEntry{
				Template: id,
				Amount:   finalMats[id],
			})
		}
		if matBody, e := protocol.US224AccountMaterials(false, entries); e == nil {
			plan = append(plan, outboundPacket{"epic_dict_pieces_updated", 0, 1140, matBody})
		}
	}

	if b, e := inventory.ReadBag(saved.State); e == nil {
		rows := inventory.MergeAccountCubeSoulRows(b.Rows(), finalMats)
		if invBody, e := protocol.US224InventoryUpdate(rows); e == nil {
			plan = append(plan, outboundPacket{"epic_dict_inventory_updated", 0, 14, invBody})
		}
	}
	return plan, nil
}
