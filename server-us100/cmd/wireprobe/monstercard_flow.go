package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"time"

	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func cryptoRandIntn(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func cryptoRandFloat() float64 {
	const denom = 1 << 53
	v, err := rand.Int(rand.Reader, big.NewInt(denom))
	if err != nil {
		return 0
	}
	return float64(v.Int64()) / float64(denom)
}

func bagSpace0UpdatePacket(name string, bag inventory.Bag, touched map[uint16]bool, includeGold bool) (outboundPacket, error) {
	if includeGold {
		touched[inventory.GoldSlot] = true
	}
	bySlot := make(map[uint16][protocol.CurrentItemRecordSize]byte, len(touched))
	if includeGold {
		bySlot[inventory.GoldSlot] = protocol.OrdinaryItem(inventory.GoldSlot, inventory.GoldTemplate, bag.Gold)
	}
	for _, it := range bag.Items {
		if touched[it.Slot] {
			bySlot[it.Slot] = inventory.BagItemRow(it)
		}
	}
	for _, eq := range bag.Equipment {
		if touched[eq.Slot] {
			bySlot[eq.Slot] = inventory.EquipmentRow(eq)
		}
	}
	slots := make([]uint16, 0, len(touched))
	for sl := range touched {
		slots = append(slots, sl)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	rows := make([][protocol.CurrentItemRecordSize]byte, 0, len(slots))
	for _, sl := range slots {
		if row, ok := bySlot[sl]; ok {
			rows = append(rows, row)
		} else {
			rows = append(rows, protocol.EmptySlotItem(sl))
		}
	}
	upd, err := protocol.US224InventoryUpdate(rows)
	if err != nil {
		return outboundPacket{}, err
	}
	return outboundPacket{name, 0, 14, upd}, nil
}

func findBagItemIndex(items []inventory.BagItem, slot uint16) int {
	for i := range items {
		if items[i].Slot == slot {
			return i
		}
	}
	return -1
}

// handleUpgradeCard answers US v2.24 CMD 595 (0x0253, ENUM_CMDPACKET_UPGRADE_CARD).
// Verified against DFO_unpacked.exe (senders 0x14180e120 / 0x1424287ed, ACKs 0x141805270 / 0x142424e80).
func (w *worldSession) handleUpgradeCard(ctx context.Context, p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	return w.handleUpgradeCardWithRand(ctx, p, rawFrame, cryptoRandIntn)
}

func (w *worldSession) handleUpgradeCardWithRand(ctx context.Context, p, rawFrame []byte, randIntn func(int) int) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeUpgradeCard(p)
	if err != nil {
		return nil, 0x11, err
	}
	if req.Target.Space != 0 || req.Target.Slot < 9 {
		return nil, 0x11, fmt.Errorf("invalid upgrade target space=%d slot=%d", req.Target.Space, req.Target.Slot)
	}
	for _, f := range req.Fodders {
		if f.Space != 0 || f.Slot < 9 {
			return nil, 0x11, fmt.Errorf("invalid upgrade fodder space=%d slot=%d", f.Space, f.Slot)
		}
	}
	store := w.emblemStore()
	if store == nil || w.loot == nil {
		return nil, 0x11, fmt.Errorf("store/loot unavailable")
	}
	if randIntn == nil {
		randIntn = cryptoRandIntn
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("upgrade-card:%d:%x", w.role.ID, frameHash[:12])
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}

	var (
		cardTpl     uint32
		prevUpgrade byte
		newUpgrade  byte
		upgraded    bool
		touched     = map[uint16]bool{}
	)
	saved, _, err := store.CommitCharacterEvent(
		ctx,
		w.role.AccountID,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"upgrade-card-v1",
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, berr := inventory.ReadBag(current.State)
			if berr != nil {
				return nil, nil, berr
			}
			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			baseIdx := findBagItemIndex(bag.Items, req.Target.Slot)
			if baseIdx < 0 || bag.Items[baseIdx].Amount == 0 {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("target card missing at slot %d", req.Target.Slot)}
			}
			base := bag.Items[baseIdx]
			meta, ok := inventory.LookupMonsterCard(base.Template)
			if !ok {
				return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("item %d is not a monster card", base.Template)}
			}
			if meta.MaxUpgrade == 0 {
				return nil, nil, emblemFlowRefusal{code: 0x12, reason: fmt.Sprintf("card %d cannot be upgraded", base.Template)}
			}
			if base.Upgrade >= meta.MaxUpgrade {
				return nil, nil, emblemFlowRefusal{code: 0x13, reason: fmt.Sprintf("card %d already at max upgrade %d", base.Template, meta.MaxUpgrade)}
			}
			rate := inventory.MonsterCardUpgradeRate(meta.Rarity, len(req.Fodders))
			if rate == 0 {
				return nil, nil, emblemFlowRefusal{code: 0x12, reason: fmt.Sprintf("invalid upgrade rate for rarity=%d fodders=%d", meta.Rarity, len(req.Fodders))}
			}

			// Aggregate consumption counts per slot (handles stacked duplicate references).
			fodderNeed := map[uint16]uint32{}
			for _, f := range req.Fodders {
				fodderNeed[f.Slot]++
			}
			var (
				normalFodders int
				constPctTotal int
				hasConstPct   bool
			)
			for sl, need := range fodderNeed {
				idx := findBagItemIndex(bag.Items, sl)
				if idx < 0 {
					return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("fodder card missing at slot %d", sl)}
				}
				fItem := bag.Items[idx]
				fMeta, fok := inventory.LookupMonsterCard(fItem.Template)
				if !fok {
					return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("fodder item %d is not a monster card", fItem.Template)}
				}
				if fMeta.UpgradeConstPercent > 0 {
					hasConstPct = true
					constPctTotal += int(fMeta.UpgradeConstPercent) * int(need)
				} else if fMeta.Rarity != meta.Rarity {
					return nil, nil, emblemFlowRefusal{code: 0x15, reason: fmt.Sprintf("fodder rarity %d != target rarity %d", fMeta.Rarity, meta.Rarity)}
				} else {
					normalFodders += int(need)
				}
				totalNeed := need
				if sl == req.Target.Slot {
					totalNeed++ // must keep 1 copy of the target card itself
				}
				if fItem.Amount < totalNeed {
					return nil, nil, emblemFlowRefusal{code: 0x11, reason: fmt.Sprintf("insufficient cards at slot %d (have %d need %d)", sl, fItem.Amount, totalNeed)}
				}
			}
			if hasConstPct {
				effRate := constPctTotal
				if normalFodders > 0 {
					effRate += int(inventory.MonsterCardUpgradeRate(meta.Rarity, normalFodders))
				}
				if effRate > 100 {
					effRate = 100
				}
				rate = byte(effRate)
			}

			cardTpl = base.Template
			prevUpgrade = base.Upgrade
			newUpgrade = prevUpgrade
			upgraded = randIntn(100) < int(rate)

			// Consume fodder cards first.
			touched[req.Target.Slot] = true
			for sl, need := range fodderNeed {
				touched[sl] = true
				idx := findBagItemIndex(bag.Items, sl)
				if idx < 0 {
					continue
				}
				if bag.Items[idx].Amount <= need {
					bag.Items = append(bag.Items[:idx], bag.Items[idx+1:]...)
				} else {
					bag.Items[idx].Amount -= need
				}
			}

			if upgraded {
				newUpgrade = prevUpgrade + 1
				idx := findBagItemIndex(bag.Items, req.Target.Slot)
				if idx < 0 {
					return nil, nil, emblemFlowRefusal{code: 0x11, reason: "target card disappeared after fodder deduction"}
				}
				if bag.Items[idx].Amount == 1 {
					bag.Items[idx].Upgrade = newUpgrade
				} else {
					bag.Items[idx].Amount--
					var addErr error
					var resSlot uint16
					bag, resSlot, addErr = bag.AddWithUpgrade(w.loot.Catalog, w.loot.BagRules, cardTpl, 1, newUpgrade)
					if addErr != nil {
						return nil, nil, emblemFlowRefusal{code: 0x14, reason: addErr.Error()}
					}
					touched[resSlot] = true
				}
			}

			rawState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, serr
			}
			receipt, merr := json.Marshal(map[string]any{
				"card":         cardTpl,
				"prev_upgrade": prevUpgrade,
				"new_upgrade":  newUpgrade,
				"upgraded":     upgraded,
				"fodders":      len(req.Fodders),
				"rate":         rate,
			})
			if merr != nil {
				return nil, nil, merr
			}
			return rawState, receipt, nil
		},
	)
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x11, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x11, err
	}
	noti14, err := bagSpace0UpdatePacket("upgrade_card_inventory_updated", bagAfter, touched, false)
	if err != nil {
		return nil, 0x11, err
	}
	// Send NOTI 14 first, then ACK 595.
	return []outboundPacket{
		noti14,
		{"upgrade_card_ack", 1, protocol.CmdUpgradeCard, protocol.UpgradeCardSuccess(upgraded, cardTpl, newUpgrade, prevUpgrade)},
	}, 0, nil
}

// handleMonsterCardBind answers US v2.24 CMD 406 (0x0196, ENUM_CMDPACKET_MONSTERCARD_BIND).
// CRITICAL: ACK 406 MUST be sent BEFORE NOTI 14 because DFO_unpacked.exe (0x142412e50..0x142412ec7)
// reads the consumed material cards from Space 0 during ACK 406 handling.
func (w *worldSession) handleMonsterCardBind(ctx context.Context, p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	return w.handleMonsterCardBindWithRand(ctx, p, rawFrame, cryptoRandFloat, cryptoRandIntn)
}

func (w *worldSession) handleMonsterCardBindWithRand(
	ctx context.Context,
	p, rawFrame []byte,
	randFloat func() float64,
	randIntn func(int) int,
) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeMonsterCardBind(p)
	if err != nil {
		return nil, 0x05, err
	}
	for _, sl := range req.CardSlots {
		if sl < 9 {
			return nil, 0x05, fmt.Errorf("invalid monster card bind slot %d", sl)
		}
	}
	if req.BindItemSlot != protocol.MonsterCardBindNPCSlot && req.BindItemSlot < 9 {
		return nil, 0x05, fmt.Errorf("invalid bind sphere slot %d", req.BindItemSlot)
	}
	store := w.emblemStore()
	if store == nil || w.loot == nil {
		return nil, 0x05, fmt.Errorf("store/loot unavailable")
	}
	if randFloat == nil {
		randFloat = cryptoRandFloat
	}
	if randIntn == nil {
		randIntn = cryptoRandIntn
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("monstercard-bind:%d:%x", w.role.ID, frameHash[:12])
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}

	var (
		resultSlot     uint16
		resultTpl      uint32
		upgradedRarity bool
		touched        = map[uint16]bool{}
	)
	saved, _, err := store.CommitCharacterEvent(
		ctx,
		w.role.AccountID,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"monstercard-bind-v1",
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, berr := inventory.ReadBag(current.State)
			if berr != nil {
				return nil, nil, berr
			}
			bag.Items = append([]inventory.BagItem(nil), bag.Items...)

			var bindSphere *inventory.CardBindSphereMeta
			if req.BindItemSlot != protocol.MonsterCardBindNPCSlot {
				bIdx := findBagItemIndex(bag.Items, req.BindItemSlot)
				if bIdx < 0 || bag.Items[bIdx].Amount == 0 {
					return nil, nil, emblemFlowRefusal{code: 0x05, reason: fmt.Sprintf("bind sphere missing at slot %d", req.BindItemSlot)}
				}
				bTpl := bag.Items[bIdx].Template
				if sp, ok := inventory.LookupCardBindSphere(bTpl); ok {
					cp := sp
					bindSphere = &cp
				} else {
					bindSphere = &inventory.CardBindSphereMeta{ID: bTpl, Kind: inventory.CardBindSphereStandard}
				}
			}

			consumeNeed := map[uint16]uint32{}
			for _, sl := range req.CardSlots {
				consumeNeed[sl]++
			}
			var commonRarity byte
			raritySet := false
			for sl, need := range consumeNeed {
				idx := findBagItemIndex(bag.Items, sl)
				if idx < 0 || bag.Items[idx].Amount < need {
					return nil, nil, emblemFlowRefusal{code: 0x05, reason: fmt.Sprintf("card missing/insufficient at slot %d", sl)}
				}
				meta, ok := inventory.LookupMonsterCard(bag.Items[idx].Template)
				if !ok {
					return nil, nil, emblemFlowRefusal{code: 0x05, reason: fmt.Sprintf("item %d at slot %d is not a monster card", bag.Items[idx].Template, sl)}
				}
				if meta.Uncompoundable {
					return nil, nil, emblemFlowRefusal{code: 0x0b, reason: fmt.Sprintf("card %d cannot be compounded", meta.ID)}
				}
				if !raritySet {
					commonRarity = meta.Rarity
					raritySet = true
				} else if meta.Rarity != commonRarity {
					return nil, nil, emblemFlowRefusal{code: 0x06, reason: fmt.Sprintf("card rarity mismatch: %d != %d", meta.Rarity, commonRarity)}
				}
			}

			var rerr error
			resultTpl, upgradedRarity, rerr = inventory.RollMonsterCardCompound(commonRarity, len(req.CardSlots), bindSphere, randFloat, randIntn)
			if rerr != nil {
				return nil, nil, emblemFlowRefusal{code: 0x06, reason: rerr.Error()}
			}

			// Consume bind sphere if used.
			if req.BindItemSlot != protocol.MonsterCardBindNPCSlot {
				touched[req.BindItemSlot] = true
				bIdx := findBagItemIndex(bag.Items, req.BindItemSlot)
				if bIdx >= 0 {
					if bag.Items[bIdx].Amount <= 1 {
						bag.Items = append(bag.Items[:bIdx], bag.Items[bIdx+1:]...)
					} else {
						bag.Items[bIdx].Amount--
					}
				}
			}

			// Consume input cards.
			for sl, need := range consumeNeed {
				touched[sl] = true
				idx := findBagItemIndex(bag.Items, sl)
				if idx < 0 {
					continue
				}
				if bag.Items[idx].Amount <= need {
					bag.Items = append(bag.Items[:idx], bag.Items[idx+1:]...)
				} else {
					bag.Items[idx].Amount -= need
				}
			}

			// Award result card (always +0 upgrade).
			var addErr error
			bag, resultSlot, addErr = bag.AddWithUpgrade(w.loot.Catalog, w.loot.BagRules, resultTpl, 1, 0)
			if addErr != nil {
				return nil, nil, emblemFlowRefusal{code: 0x04, reason: addErr.Error()}
			}
			touched[resultSlot] = true

			rawState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, serr
			}
			receipt, merr := json.Marshal(map[string]any{
				"bind_slot":       req.BindItemSlot,
				"input_rarity":    commonRarity,
				"input_count":     len(req.CardSlots),
				"result_slot":     resultSlot,
				"result_template": resultTpl,
				"upgraded_rarity": upgradedRarity,
			})
			if merr != nil {
				return nil, nil, merr
			}
			return rawState, receipt, nil
		},
	)
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x05, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x05, err
	}
	noti14, err := bagSpace0UpdatePacket("monstercard_bind_inventory_updated", bagAfter, touched, false)
	if err != nil {
		return nil, 0x05, err
	}
	ack := protocol.MonsterCardBindSuccess(
		req.BindItemSlot,
		req.CardSlots,
		[]protocol.MonsterCardBindResult{{
			Slot:     resultSlot,
			Template: resultTpl,
			Amount:   1,
			Upgrade:  0,
		}},
		upgradedRarity,
	)
	// CRITICAL: ACK 406 MUST precede NOTI 14!
	return []outboundPacket{
		{"monstercard_bind_ack", 1, protocol.CmdMonsterCardBind, ack},
		noti14,
	}, 0, nil
}

func resolveCardAndEquip(bag *inventory.Bag, refs []protocol.CardSlotRef) (
	equipSpace byte, equipIdx int, cardIdx int, err error,
) {
	equipIdx = -1
	cardIdx = -1
	for _, ref := range refs {
		if ref.Space == 3 {
			for i := range bag.Worn {
				if bag.Worn[i].Slot == ref.Slot {
					equipSpace = 3
					equipIdx = i
					break
				}
			}
			continue
		}
		if ref.Space == 0 {
			for i := range bag.Equipment {
				if bag.Equipment[i].Slot == ref.Slot {
					equipSpace = 0
					equipIdx = i
					break
				}
			}
			if idx := findBagItemIndex(bag.Items, ref.Slot); idx >= 0 {
				if inventory.IsMonsterCardTemplate(bag.Items[idx].Template) {
					cardIdx = idx
				} else if _, ok := inventory.LookupMonsterCard(bag.Items[idx].Template); ok {
					cardIdx = idx
				}
			}
		}
	}
	if equipIdx < 0 {
		return 0, -1, -1, fmt.Errorf("equipment target not found")
	}
	if cardIdx < 0 {
		return 0, -1, -1, fmt.Errorf("monster card not found")
	}
	return equipSpace, equipIdx, cardIdx, nil
}

// handleUsePortableEnchant answers US v2.24 CMD 1928 (0x0788, ENUM_CMDPACKET_USE_PORTABLE_ENCHANT).
func (w *worldSession) handleUsePortableEnchant(ctx context.Context, p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeUsePortableEnchant(p)
	if err != nil {
		return nil, 0x05, err
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x05, fmt.Errorf("store unavailable")
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("portable-enchant:%d:%x", w.role.ID, frameHash[:12])
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}

	var (
		equipSpace byte
		equipSlot  uint16
		cardSlot   uint16
		cardTpl    uint32
		cardUpg    byte
		cardRemain uint32
	)
	saved, _, err := store.CommitCharacterEvent(
		ctx,
		w.role.AccountID,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"portable-enchant-v1",
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, berr := inventory.ReadBag(current.State)
			if berr != nil {
				return nil, nil, berr
			}
			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			bag.Equipment = append([]inventory.BagEquipment(nil), bag.Equipment...)
			bag.Worn = append([]inventory.BagEquipment(nil), bag.Worn...)

			if findBagItemIndex(bag.Items, uint16(req.PortableSlot)) < 0 {
				return nil, nil, emblemFlowRefusal{code: 0x05, reason: fmt.Sprintf("portable enchant tool missing at slot %d", req.PortableSlot)}
			}

			refs := []protocol.CardSlotRef{
				{Space: 0, Slot: uint16(req.SlotA)},
				{Space: 0, Slot: uint16(req.SlotB)},
			}
			var eqIdx, cIdx int
			equipSpace, eqIdx, cIdx, err = resolveCardAndEquip(&bag, refs)
			if err != nil {
				// Also check if equipment slot is in worn Space 3.
				refs[0].Space = 3
				if e2, eq2, c2, err2 := resolveCardAndEquip(&bag, refs); err2 == nil {
					equipSpace, eqIdx, cIdx = e2, eq2, c2
				} else {
					refs[0].Space = 0
					refs[1].Space = 3
					if e3, eq3, c3, err3 := resolveCardAndEquip(&bag, refs); err3 == nil {
						equipSpace, eqIdx, cIdx = e3, eq3, c3
					} else {
						return nil, nil, emblemFlowRefusal{code: 0x05, reason: err.Error()}
					}
				}
			}

			cardTpl = bag.Items[cIdx].Template
			cardUpg = bag.Items[cIdx].Upgrade
			cardSlot = bag.Items[cIdx].Slot

			var targetEq *inventory.BagEquipment
			if equipSpace == 3 {
				targetEq = &bag.Worn[eqIdx]
			} else {
				targetEq = &bag.Equipment[eqIdx]
			}
			equipSlot = targetEq.Slot
			targetEq.EnchantCard = cardTpl
			targetEq.EnchantUpgrade = cardUpg

			if bag.Items[cIdx].Amount <= 1 {
				cardRemain = 0
				bag.Items = append(bag.Items[:cIdx], bag.Items[cIdx+1:]...)
			} else {
				bag.Items[cIdx].Amount--
				cardRemain = bag.Items[cIdx].Amount
			}

			rawState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, serr
			}
			rec, merr := json.Marshal(map[string]any{
				"equip_space":  equipSpace,
				"equip_slot":   equipSlot,
				"card_slot":    cardSlot,
				"card":         cardTpl,
				"card_upgrade": cardUpg,
				"portable":     req.PortableSlot,
			})
			if merr != nil {
				return nil, nil, merr
			}
			return rawState, rec, nil
		},
	)
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x05, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x05, err
	}

	var plan []outboundPacket
	if equipSpace == 3 {
		for _, eq := range bagAfter.Worn {
			if eq.Slot == equipSlot {
				if upd3, uerr := protocol.US224WornUpdateWithEmblems([][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(eq)}, bagAfter.WornAvatarEmblemMap()); uerr == nil {
					plan = append(plan, outboundPacket{"portable_enchant_worn_updated", 0, 14, upd3})
				}
				break
			}
		}
		if noti0, uerr := bagSpace0UpdatePacket("portable_enchant_inventory_updated", bagAfter, map[uint16]bool{cardSlot: true}, false); uerr == nil {
			plan = append(plan, noti0)
		}
		plan = append(plan, statusRecalcPacket("portable_enchant_status_recalculated"))
		if w.characters != nil && w.characters.Equipment != nil && saved.WireID != 0 && saved.WireID != 0xffff {
			if fameBody, ferr := protocol.AdventurerFameUpdate(saved.WireID, w.characters.Equipment.AdventurerFame(saved.State)); ferr == nil {
				plan = append(plan, outboundPacket{"portable_enchant_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
			}
		}
	} else {
		touched := map[uint16]bool{equipSlot: true, cardSlot: true}
		if noti0, uerr := bagSpace0UpdatePacket("portable_enchant_inventory_updated", bagAfter, touched, false); uerr == nil {
			plan = append(plan, noti0)
		}
	}
	targets := []protocol.PortableEnchantTarget{
		{Slot: equipSlot, Space: equipSpace, Amount: 1},
		{Slot: cardSlot, Space: 0, Amount: cardRemain},
	}
	plan = append(plan, outboundPacket{"portable_enchant_ack", 1, protocol.CmdUsePortableEnchant, protocol.UsePortableEnchantSuccess(targets)})
	return plan, 0, nil
}

// handleUseEnchantStore answers US v2.24 CMD 593 (0x0251, ENUM_CMDPACKET_USE_ENCHANT_STORE).
func (w *worldSession) handleUseEnchantStore(ctx context.Context, p, rawFrame []byte) ([]outboundPacket, uint16, error) {
	req, err := protocol.DecodeUseEnchantStore(p)
	if err != nil {
		return nil, 0x08, err
	}
	store := w.emblemStore()
	if store == nil {
		return nil, 0x08, fmt.Errorf("store unavailable")
	}
	frameHash := sha256.Sum256(rawFrame)
	eventKey := fmt.Sprintf("use-enchant-store:%d:%x", w.role.ID, frameHash[:12])
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}

	var (
		equipSpace byte
		equipSlot  uint16
		cardSlot   uint16
		cardTpl    uint32
		cardUpg    byte
		shopEndur  uint32 = 300
		shopLevel  uint32 = 1
	)
	saved, _, err := store.CommitCharacterEvent(
		ctx,
		w.role.AccountID,
		w.role.ID,
		w.role.ConfigVersion,
		eventKey,
		"use-enchant-store-v1",
		func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, berr := inventory.ReadBag(current.State)
			if berr != nil {
				return nil, nil, berr
			}
			bag.Items = append([]inventory.BagItem(nil), bag.Items...)
			bag.Equipment = append([]inventory.BagEquipment(nil), bag.Equipment...)
			bag.Worn = append([]inventory.BagEquipment(nil), bag.Worn...)

			if req.Fee > 0 && bag.Gold < req.Fee {
				return nil, nil, emblemFlowRefusal{code: 0x0a, reason: fmt.Sprintf("insufficient gold for enchant fee: need %d have %d", req.Fee, bag.Gold)}
			}
			var eqIdx, cIdx int
			equipSpace, eqIdx, cIdx, err = resolveCardAndEquip(&bag, req.Items)
			if err != nil {
				return nil, nil, emblemFlowRefusal{code: 0x08, reason: err.Error()}
			}
			bag.Gold -= req.Fee
			cardTpl = bag.Items[cIdx].Template
			cardUpg = bag.Items[cIdx].Upgrade
			cardSlot = bag.Items[cIdx].Slot

			var targetEq *inventory.BagEquipment
			if equipSpace == 3 {
				targetEq = &bag.Worn[eqIdx]
			} else {
				targetEq = &bag.Equipment[eqIdx]
			}
			equipSlot = targetEq.Slot
			targetEq.EnchantCard = cardTpl
			targetEq.EnchantUpgrade = cardUpg

			if bag.Items[cIdx].Amount <= 1 {
				bag.Items = append(bag.Items[:cIdx], bag.Items[cIdx+1:]...)
			} else {
				bag.Items[cIdx].Amount--
			}

			rawState, serr := inventory.SaveBag(current.State, bag)
			if serr != nil {
				return nil, nil, serr
			}
			if st, serr2 := readExpertJobState(rawState); serr2 == nil {
				if st.ExpertJobShopLevel > 0 {
					shopLevel = st.ExpertJobShopLevel
				}
				if st.ExpertJobShopEndurance > 0 {
					shopEndur = st.ExpertJobShopEndurance
				}
			}
			rec, merr := json.Marshal(map[string]any{
				"shop_owner":   req.ShopOwnerWireID,
				"fee":          req.Fee,
				"equip_space":  equipSpace,
				"equip_slot":   equipSlot,
				"card_slot":    cardSlot,
				"card":         cardTpl,
				"card_upgrade": cardUpg,
			})
			if merr != nil {
				return nil, nil, merr
			}
			return rawState, rec, nil
		},
	)
	if err != nil {
		var ref emblemFlowRefusal
		if errors.As(err, &ref) {
			return nil, ref.code, ref
		}
		return nil, 0x08, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	bagAfter, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, 0x08, err
	}
	var plan []outboundPacket
	if equipSpace == 3 {
		for _, eq := range bagAfter.Worn {
			if eq.Slot == equipSlot {
				if upd3, uerr := protocol.US224WornUpdateWithEmblems([][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(eq)}, bagAfter.WornAvatarEmblemMap()); uerr == nil {
					plan = append(plan, outboundPacket{"enchant_store_worn_updated", 0, 14, upd3})
				}
				break
			}
		}
		if noti0, uerr := bagSpace0UpdatePacket("enchant_store_inventory_updated", bagAfter, map[uint16]bool{cardSlot: true}, req.Fee > 0); uerr == nil {
			plan = append(plan, noti0)
		}
		plan = append(plan, statusRecalcPacket("enchant_store_status_recalculated"))
		if w.characters != nil && w.characters.Equipment != nil && saved.WireID != 0 && saved.WireID != 0xffff {
			if fameBody, ferr := protocol.AdventurerFameUpdate(saved.WireID, w.characters.Equipment.AdventurerFame(saved.State)); ferr == nil {
				plan = append(plan, outboundPacket{"enchant_store_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
			}
		}
	} else {
		touched := map[uint16]bool{equipSlot: true, cardSlot: true}
		if noti0, uerr := bagSpace0UpdatePacket("enchant_store_inventory_updated", bagAfter, touched, req.Fee > 0); uerr == nil {
			plan = append(plan, noti0)
		}
	}
	plan = append(plan, outboundPacket{
		"enchant_store_ack",
		1,
		protocol.CmdUseEnchantStore,
		protocol.UseEnchantStoreSuccess(true, cardTpl, cardUpg, req.Fee, shopEndur, shopLevel),
	})
	return plan, 0, nil
}
