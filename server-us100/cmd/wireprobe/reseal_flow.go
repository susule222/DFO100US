package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

const goldenBeeswaxTemplate uint32 = 14

// oneShotBeeswaxTemplates lists reusable/one-shot beeswax candles that consume
// 1 unit, ignore the reseal count limit, and do not increment ResealCount.
var oneShotBeeswaxTemplates = map[uint32]bool{
	2660238:  true,
	10098656: true,
	10157922: true,
	10164812: true,
	10315239: true,
}

// resealGrade mirrors etc/reseal.etc [grade]:
//
//	1..50 -> 1, 51..100 -> 2, 101..105 (and above) -> 3.
func resealGrade(level int32) uint32 {
	switch {
	case level <= 50:
		return 1
	case level <= 100:
		return 2
	default:
		return 3
	}
}

// resealRarityWeights mirrors etc/reseal.etc [rarity weight] for rarity 0..7.
var resealRarityWeights = [...]uint32{1, 2, 1, 2, 8, 8, 4, 8}

// resealExtendedRarityWeights mirrors etc/reseal.etc [extended rarity weight] for rarity 0..7.
var resealExtendedRarityWeights = [...]uint32{0, 0, 1, 1, 1, 1, 1, 1}

// resealGoldenBeeswaxCost computes Golden Beeswax (template 14) required to reseal
// an item per etc/reseal.etc and DFO_unpacked.exe get_reseal_cost (0x1454f6cb0):
//
//	cost = rarityWeight[rarity] * grade + max(0, upgrade - 11 + 1) * 8 * extRarityWeight[rarity]
//
// Approximation: enchant addon uses EffectiveUpgrade() against [enchant constant]'s first pair (11, 8).
func resealGoldenBeeswaxCost(rarity int32, level int32, upgrade byte) uint32 {
	rIdx := int(rarity)
	if rIdx < 0 || rIdx >= len(resealRarityWeights) {
		rIdx = 0
	}
	cost := resealRarityWeights[rIdx] * resealGrade(level)
	if upgrade >= 11 {
		enchantAddon := uint32(upgrade-11+1) * 8 * resealExtendedRarityWeights[rIdx]
		cost += enchantAddon
	}
	if cost == 0 {
		return 1
	}
	return cost
}

// resealCountLimit mirrors etc/reseal.etc [reseal count limit]:
//
//	1..85 -> 7, 86..110 (and above) -> 4.
func resealCountLimit(level int32) byte {
	if level <= 85 {
		return 7
	}
	return 4
}

type resealError struct {
	code uint16
	msg  string
}

func (e resealError) Error() string { return e.msg }

type resealReceipt struct {
	MaterialSlot uint16 `json:"material_slot"`
	Remaining    uint32 `json:"remaining"`
}

func (w *worldSession) handleResetItemAttr(p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeResetItemAttr(p)
	if err != nil {
		return nil, 0x13, err
	}
	if req.Space != 0 {
		return nil, 0x13, fmt.Errorf("unsupported reseal space %d", req.Space)
	}
	if w == nil || w.characters == nil || w.characters.Store == nil || w.role.ID == 0 {
		return nil, 0x11, fmt.Errorf("character storage unavailable")
	}

	var minLevel, rarity int32 = 1, 0
	if w.characters.Equipment != nil {
		if lv, rar, ok := w.characters.Equipment.Meta(req.Template); ok {
			if lv > 0 {
				minLevel = lv
			}
			rarity = rar
		}
	}

	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("reseal:%d:%x", w.role.ID, frameHash[:12])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var rec resealReceipt
	saved, applied, err := w.characters.Store.CommitCharacterEvent(
		ctx,
		w.account,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"US224-reseal-v1",
		func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, err := inventory.ReadBag(cur.State)
			if err != nil {
				return nil, nil, resealError{code: 0x11, msg: err.Error()}
			}
			eqIdx := -1
			for i := range bag.Equipment {
				if bag.Equipment[i].Slot == req.Slot {
					eqIdx = i
					break
				}
			}
			if eqIdx < 0 {
				return nil, nil, resealError{code: 0x04, msg: fmt.Sprintf("equipment missing at slot %d", req.Slot)}
			}
			eq := &bag.Equipment[eqIdx]
			if eq.Template != req.Template {
				return nil, nil, resealError{code: 0x13, msg: fmt.Sprintf("template mismatch at slot %d", req.Slot)}
			}
			if eq.ItemLock != 0 {
				return nil, nil, resealError{code: 0x11, msg: "locked equipment cannot be resealed"}
			}
			if eq.Sealed {
				return nil, nil, resealError{code: 0x12, msg: "equipment is already sealed"}
			}

			matIdx := -1
			var cost uint32
			oneShot := false
			if req.MaterialSlot != 0 {
				for i := range bag.Items {
					if bag.Items[i].Slot == req.MaterialSlot && bag.Items[i].Amount > 0 {
						matIdx = i
						break
					}
				}
				if matIdx < 0 {
					return nil, nil, resealError{code: 0x11, msg: fmt.Sprintf("reseal material missing at slot %d", req.MaterialSlot)}
				}
				tpl := bag.Items[matIdx].Template
				if tpl == goldenBeeswaxTemplate {
					cost = resealGoldenBeeswaxCost(rarity, minLevel, eq.EffectiveUpgrade())
				} else if oneShotBeeswaxTemplates[tpl] {
					cost = 1
					oneShot = true
				} else {
					return nil, nil, resealError{code: 0x11, msg: fmt.Sprintf("unsupported reseal material %d", tpl)}
				}
				if !oneShot && eq.ResealCount >= resealCountLimit(minLevel) {
					return nil, nil, resealError{code: 0x0d, msg: "reseal count limit reached"}
				}
				if bag.Items[matIdx].Amount < cost {
					return nil, nil, resealError{code: 0x16, msg: fmt.Sprintf("need %d golden beeswax, have %d", cost, bag.Items[matIdx].Amount)}
				}
			} else {
				// NPC TransAndReseal mode: consumes Golden Beeswax (template 14).
				if eq.ResealCount >= resealCountLimit(minLevel) {
					return nil, nil, resealError{code: 0x0d, msg: "reseal count limit reached"}
				}
				cost = resealGoldenBeeswaxCost(rarity, minLevel, eq.EffectiveUpgrade())
				for i := range bag.Items {
					if bag.Items[i].Template == goldenBeeswaxTemplate && bag.Items[i].Amount >= cost {
						matIdx = i
						break
					}
				}
				if matIdx < 0 {
					return nil, nil, resealError{code: 0x16, msg: fmt.Sprintf("need %d golden beeswax", cost)}
				}
			}

			matSlot := bag.Items[matIdx].Slot
			var remaining uint32
			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			if bag.Items[matIdx].Amount > cost {
				bag.Items[matIdx].Amount -= cost
				remaining = bag.Items[matIdx].Amount
			} else {
				bag.Items = append(bag.Items[:matIdx], bag.Items[matIdx+1:]...)
				remaining = 0
			}

			bag.Equipment = append([]inventory.BagEquipment(nil), bag.Equipment...)
			bag.Equipment[eqIdx].Sealed = true
			if !oneShot {
				bag.Equipment[eqIdx].ResealCount++
			}

			nextState, err := inventory.SaveBag(cur.State, bag)
			if err != nil {
				return nil, nil, err
			}
			rec = resealReceipt{
				MaterialSlot: matSlot,
				Remaining:    remaining,
			}
			outcome, err := json.Marshal(rec)
			return nextState, outcome, err
		},
	)
	if err != nil {
		var rErr resealError
		if errors.As(err, &rErr) {
			return nil, rErr.code, err
		}
		return nil, 0x11, err
	}
	if !applied {
		if prior, rerr := w.characters.Store.CharacterEventReceipt(ctx, w.account, w.role.ID, eventKey); rerr == nil && len(prior) > 0 {
			_ = json.Unmarshal(prior, &rec)
		}
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x11, err
	}
	rows := [][protocol.CurrentItemRecordSize]byte{space0RowFromBag(bagAfter, req.Slot)}
	if rec.MaterialSlot != req.Slot {
		rows = append(rows, space0RowFromBag(bagAfter, rec.MaterialSlot))
	}
	upd0, err := protocol.US224InventoryUpdate(rows)
	if err != nil {
		return nil, 0x11, err
	}
	plan := []outboundPacket{
		{"reset_item_attr_updated", 0, 14, upd0},
		{"reset_item_attr_ack", 1, protocol.CmdResetItemAttr, protocol.ResetItemAttrSuccess(rec.MaterialSlot, rec.Remaining, 1)},
	}
	return plan, 0, nil
}
